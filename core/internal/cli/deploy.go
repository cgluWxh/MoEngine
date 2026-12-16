package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"moengine/core/internal/manifest"
)

type Deploy struct {
	ID      int64     `json:"id"`
	AppID   string    `json:"app_id"`
	Source  string    `json:"source"`
	Branch  string    `json:"branch"`
	Commit  string    `json:"commit"`
	Status  string    `json:"status"`
	Error   string    `json:"error"`
	Created time.Time `json:"created_at"`
}

type DeployOptions struct {
	Dir    string // 项目目录
	App    string // 非空时要和 moe.yaml 的 name 一致
	Upload bool   // 强制上传
	Yes    bool   // 新装时不询问
	Force  bool   // 丢弃服务器检出里的改动
	// Confirm 询问用户；为 nil 表示不能交互。
	Confirm func(question string) bool
}

// Deploy 部署项目目录并跟踪到结束。
func (c *Client) Deploy(ctx context.Context, opts DeployOptions) error {
	mf, err := manifest.Load(opts.Dir, "")
	if err != nil {
		return err
	}
	if opts.App != "" && opts.App != mf.Name {
		return fmt.Errorf("moe.yaml is for %q, not %q", mf.Name, opts.App)
	}
	// 本地先检查：错误不用等到服务器上才发现。
	if check := Check(ctx, opts.Dir); len(check.Errors)+len(check.Warnings) > 0 {
		for _, w := range check.Warnings {
			fmt.Fprintln(c.Out, "!", w)
		}
		if len(check.Errors) > 0 {
			check.Warnings = nil
			check.Print(c.Out)
			return fmt.Errorf("moe check found %d problem(s); fix them and deploy again", len(check.Errors))
		}
	}
	var git *gitSource
	if !opts.Upload {
		if git, err = detectGit(ctx, opts.Dir); err != nil {
			return err
		}
	}
	existing, err := c.find(ctx, mf.Name)
	if err != nil {
		return err
	}
	if existing == nil && !opts.Yes {
		question := fmt.Sprintf("服务器上还没有 %s，新建吗？", mf.Name)
		if opts.Confirm == nil {
			return fmt.Errorf("%s does not exist on the server yet; pass --yes to create it", mf.Name)
		}
		if !opts.Confirm(question) {
			return errors.New("cancelled")
		}
	}

	var started struct {
		ID int64 `json:"deploy_id"`
	}
	if git != nil {
		fmt.Fprintf(c.Out, "从 git 部署 %s：%s %s@%s\n", mf.Name, redactURL(git.Repo), git.Branch, short(git.Commit))
		err = c.call(ctx, http.MethodPost, appPath(mf.Name, "/deploy"),
			map[string]any{"source": "git", "repo": git.Repo, "branch": git.Branch, "commit": git.Commit, "force": opts.Force}, &started)
	} else {
		var archive *os.File
		var count int
		if archive, count, err = pack(ctx, opts.Dir); err != nil {
			return err
		}
		defer os.Remove(archive.Name())
		defer archive.Close()
		info, statErr := archive.Stat()
		if statErr != nil {
			return statErr
		}
		fmt.Fprintf(c.Out, "上传部署 %s：%d 个文件，%.1f MiB\n", mf.Name, count, float64(info.Size())/(1<<20))
		if info.Size() > gitAdviceBytes {
			fmt.Fprintln(c.Out, "! 压缩包超过 10 MiB；建议改用 git 部署（推送到仓库后 moe deploy 自动走 git，见 moe guide deploy）")
		}
		if c.Config.Token == "" {
			return ErrNotLoggedIn
		}
		_, err = c.do(ctx, http.MethodPost, appPath(mf.Name, "/deploy"), archive, "application/gzip", &started)
	}
	if err != nil {
		return err
	}
	return c.follow(ctx, started.ID)
}

// Pull 让服务器从已有的 git 检出更新并重启。
func (c *Client) Pull(ctx context.Context, id string, force bool) error {
	var started struct {
		ID int64 `json:"deploy_id"`
	}
	if err := c.call(ctx, http.MethodPost, appPath(id, "/deploy"), map[string]any{"source": "pull", "force": force}, &started); err != nil {
		return err
	}
	return c.follow(ctx, started.ID)
}

// follow 打印部署日志直到结束；失败时返回错误。
func (c *Client) follow(ctx context.Context, id int64) error {
	resume := fmt.Sprintf("the deploy keeps running on the server; see: moe deploys show %d", id)
	var offset int64
	failures := 0
	for {
		var out struct {
			Deploy Deploy `json:"deploy"`
			Log    string `json:"log"`
			Offset int64  `json:"offset"`
		}
		err := c.call(ctx, http.MethodGet, "/api/v1/deploys/"+strconv.FormatInt(id, 10)+"?offset="+strconv.FormatInt(offset, 10), nil, &out)
		switch {
		case ctx.Err() != nil:
			return errors.New(resume)
		case err != nil:
			// 部署时反向代理偶尔会出错，多试几次。
			var api *APIError
			if errors.As(err, &api) && api.Status < 500 {
				return err
			}
			if failures++; failures >= 10 {
				return fmt.Errorf("%w; %s", err, resume)
			}
		default:
			failures, offset = 0, out.Offset
			io.WriteString(c.Out, out.Log)
			// 日志还没取完时继续取。
			if out.Log != "" {
				continue
			}
			switch out.Deploy.Status {
			case "success":
				return nil
			case "failed":
				return fmt.Errorf("deploy %d failed: %s", id, out.Deploy.Error)
			}
		}
		select {
		case <-ctx.Done():
			return errors.New(resume)
		case <-time.After(c.PollInterval):
		}
	}
}

func (c *Client) deploys(ctx context.Context, id string) ([]Deploy, error) {
	var out struct{ Deploys []Deploy }
	err := c.call(ctx, http.MethodGet, appPath(id, "/deploys"), nil, &out)
	return out.Deploys, err
}

func (c *Client) printDeploys(list []Deploy) error {
	w := c.table()
	fmt.Fprintln(w, "ID\tTIME\tSOURCE\tCOMMIT\tSTATUS")
	for _, d := range list {
		status := d.Status
		if d.Error != "" {
			status += ": " + d.Error
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", d.ID, d.Created.Local().Format("01-02 15:04"), d.Source, short(d.Commit), status)
	}
	return w.Flush()
}

func (c *Client) Deploys(ctx context.Context, id string) error {
	list, err := c.deploys(ctx, id)
	if err != nil {
		return err
	}
	return c.printDeploys(list)
}

// ShowDeploy 打印一次部署的日志；还在进行时一直跟到结束。
func (c *Client) ShowDeploy(ctx context.Context, id int64) error { return c.follow(ctx, id) }
