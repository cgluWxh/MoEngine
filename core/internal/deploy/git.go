package deploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/+-]{0,200}$`)
	// scpPattern 匹配 git@github.com:user/repo 这种写法。
	scpPattern = regexp.MustCompile(`^([A-Za-z0-9._-]+@)?([A-Za-z0-9._-]+):([^/].*|/.*)$`)
	// secretPattern 匹配 URL 里的账号和密码。
	secretPattern = regexp.MustCompile(`(https?://)[^/@\s]+@`)
)

// redact 去掉 https 地址里的账号、密码或 token，避免进入记录和日志。
func redact(s string) string { return secretPattern.ReplaceAllString(s, "$1") }

func (d *Deployer) checkGitRequest(req Request) error {
	switch {
	case req.Repo == "" || strings.HasPrefix(req.Repo, "-") || strings.ContainsAny(req.Repo, " \t\r\n"):
		return invalid("invalid repository URL")
	case strings.Contains(req.Repo, "::"):
		return invalid("unsupported repository URL")
	case !branchPattern.MatchString(req.Branch) || strings.Contains(req.Branch, ".."):
		return invalid("invalid branch %q", req.Branch)
	case !commitPattern.MatchString(req.Commit):
		return invalid("commit must be a full hash")
	}
	if _, ok := repoKey(req.Repo); !ok && !(d.opts.AllowFileProtocol && filepath.IsAbs(req.Repo)) {
		return invalid("repository must be an https or ssh URL")
	}
	return nil
}

// repoKey 把同一个仓库的 https、ssh 和 scp 写法归成一个值。
func repoKey(repo string) (string, bool) {
	var host, path string
	if u, err := url.Parse(repo); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "ssh") {
		host, path = u.Hostname(), u.Path
	} else if m := scpPattern.FindStringSubmatch(repo); m != nil && !strings.Contains(repo, "://") {
		host, path = m[2], m[3]
	} else {
		return "", false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	return strings.ToLower(host) + "/" + path, path != ""
}

func sameRepo(a, b string) bool {
	if a == b {
		return true
	}
	x, ok := repoKey(a)
	y, ok2 := repoKey(b)
	return ok && ok2 && x == y
}

// git 在 dir 里执行一条命令。out 为 nil 时返回标准输出，否则输出写进 out。
func (d *Deployer) git(ctx context.Context, dir string, out io.Writer, args ...string) (string, error) {
	options := []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always"}
	if d.opts.AllowFileProtocol {
		options = append(options, "-c", "protocol.file.allow=always")
	}
	cmd := processGroup(ctx, dir, "git", append(options, args...)...)
	// 需要输入密码时直接失败，不卡住。
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	var stdout, stderr bytes.Buffer
	if out != nil {
		cmd.Stdout, cmd.Stderr = out, io.MultiWriter(out, &stderr)
	} else {
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
	}
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(message, '\n'); i >= 0 {
			message = message[i+1:]
		}
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, redact(message))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// isCheckout 表示 dir 是自带 .git 目录的检出（.git 是文件的 worktree 不算）。
func isCheckout(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// prepareGit 在 staging 里准备好要部署的 commit。current 是同一个仓库的检出时先复制它，
// 保留依赖和构建缓存；否则重新 clone。
func (d *Deployer) prepareGit(ctx context.Context, id int64, req Request, current, staging string, log *deployLog) error {
	reuse := isCheckout(current)
	var origin string
	if reuse {
		var err error
		if origin, err = d.git(ctx, current, nil, "remote", "get-url", "origin"); err != nil {
			return err
		}
		if req.Source == SourceGit && !sameRepo(origin, req.Repo) {
			log.step("the repository changed, cloning again")
			reuse = false
		}
	}

	branch, commit := req.Branch, req.Commit
	if req.Source == SourcePull {
		var err error
		if branch, err = d.git(ctx, current, nil, "symbolic-ref", "--short", "HEAD"); err != nil {
			return errors.New("the checkout on the server is not on a branch")
		}
	}

	if reuse {
		if !req.Force {
			changed, err := d.git(ctx, current, nil, "status", "--porcelain", "--untracked-files=no")
			if err != nil {
				return err
			}
			if changed != "" {
				fmt.Fprintln(log, changed)
				return errors.New("the checkout on the server has local changes (listed above); use force to discard them")
			}
		}
		log.step("copying the current code")
		if err := copyTree(current, staging); err != nil {
			return fmt.Errorf("copy the current code: %w", err)
		}
		log.step("git fetch %s %s", redact(origin), branch)
		if _, err := d.git(ctx, staging, log, "fetch", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch); err != nil {
			return err
		}
	} else {
		log.step("git clone %s", redact(req.Repo))
		if _, err := d.git(ctx, filepath.Dir(staging), log, "clone", "--no-checkout", "--", req.Repo, staging); err != nil {
			return err
		}
	}

	if req.Source == SourcePull {
		var err error
		if commit, err = d.git(ctx, staging, nil, "rev-parse", "refs/remotes/origin/"+branch); err != nil {
			return err
		}
		// 和 git pull --ff-only 一样：服务器上有远端没有的提交时不覆盖。
		if _, err := d.git(ctx, staging, nil, "merge-base", "--is-ancestor", "HEAD", commit); err != nil && !req.Force {
			return errors.New("the branch on the server cannot fast-forward to origin; use force to reset it")
		}
	}
	log.step("checking out %s %s", branch, commit)
	if _, err := d.git(ctx, staging, log, "checkout", "-f", "-B", branch, commit, "--"); err != nil {
		return err
	}
	if _, err := d.git(ctx, staging, nil, "branch", "--set-upstream-to=origin/"+branch, branch); err != nil {
		return err
	}
	if exists(filepath.Join(staging, ".gitmodules")) {
		log.step("updating submodules")
		if _, err := d.git(ctx, staging, log, "submodule", "update", "--init", "--recursive"); err != nil {
			return err
		}
	}
	repo := req.Repo
	if repo == "" {
		repo = origin
	}
	_, err := d.opts.DB.ExecContext(ctx, `UPDATE deploys SET repo=?, branch=?, commit_hash=? WHERE id=?`, redact(repo), branch, commit, id)
	return err
}

// SourceInfo 说明 current 里的代码从哪里来。
type SourceInfo struct {
	Type   string `json:"type"` // git、upload 或 local（手动放的）
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// sourceTTL 是列表里来源信息的缓存时间：来源要运行几次 git，列表又在轮询。
const sourceTTL = 30 * time.Second

// Source 返回 current 里的代码来源。fresh 为 false 时可以用最近 30 秒内的缓存；部署结束时缓存会作废。
func (d *Deployer) Source(ctx context.Context, appID string, fresh bool) SourceInfo {
	d.sourceMu.Lock()
	cached, ok := d.sources[appID]
	d.sourceMu.Unlock()
	if ok && !fresh && time.Since(cached.at) < sourceTTL {
		return cached.info
	}
	info := d.readSource(ctx, appID)
	d.sourceMu.Lock()
	d.sources[appID] = cachedSource{info, time.Now()}
	d.sourceMu.Unlock()
	return info
}

func (d *Deployer) forgetSource(appID string) {
	d.sourceMu.Lock()
	delete(d.sources, appID)
	d.sourceMu.Unlock()
}

type cachedSource struct {
	info SourceInfo
	at   time.Time
}

func (d *Deployer) readSource(ctx context.Context, appID string) SourceInfo {

	current := filepath.Join(d.opts.AppsDir, appID, "current")
	if isCheckout(current) {
		info := SourceInfo{Type: SourceGit}
		repo, _ := d.git(ctx, current, nil, "remote", "get-url", "origin")
		info.Repo = redact(repo)
		info.Branch, _ = d.git(ctx, current, nil, "symbolic-ref", "--short", "-q", "HEAD")
		info.Commit, _ = d.git(ctx, current, nil, "rev-parse", "HEAD")
		return info
	}
	list, err := d.query(ctx, `WHERE app_id=? AND status=? ORDER BY id DESC LIMIT 1`, appID, StatusSuccess)
	if err == nil && len(list) > 0 && list[0].Source == SourceUpload {
		return SourceInfo{Type: SourceUpload}
	}
	return SourceInfo{Type: "local"}
}

// PublicKey 返回运行 core 的用户的 SSH 公钥（加到 git 托管服务上）。
func PublicKey() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	for _, name := range []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"} {
		data, err := os.ReadFile(filepath.Join(home, ".ssh", name))
		if err == nil {
			return strings.TrimSpace(string(data)), nil
		}
	}
	return "", invalid("no SSH public key in %s; create one with ssh-keygen -t ed25519", filepath.Join(home, ".ssh"))
}
