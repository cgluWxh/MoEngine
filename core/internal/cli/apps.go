package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

type AppInfo struct {
	ID           string   `json:"id"`
	URL          string   `json:"url"`
	Hosts        []string `json:"hosts"`
	Kind         string   `json:"kind"`
	Access       string   `json:"access"`
	AccessSource string   `json:"access_source"`
	Members      []struct {
		UserID   int64  `json:"user_id"`
		Username string `json:"username"`
	} `json:"members"`
	Owner    string `json:"owner"`
	Enabled  bool   `json:"enabled"`
	Stopped  bool   `json:"stopped"`
	External bool   `json:"external"`
	Managed  bool   `json:"managed"`
	Port     int    `json:"port"`
	Status   struct {
		State    string `json:"state"`
		LastExit string `json:"last_exit"`
	} `json:"status"`
	Error  string `json:"error"`
	Source *struct {
		Type, Repo, Branch, Commit string
	} `json:"source"`
	LastDeploy *Deploy `json:"last_deploy"`
}

func short(commit string) string { return commit[:min(len(commit), 7)] }

func (a AppInfo) sourceText() string {
	switch s := a.Source; {
	case s == nil:
		return "-"
	case s.Type == "git":
		return fmt.Sprintf("git %s@%s", s.Branch, short(s.Commit))
	case s.Type == "upload":
		return "上传（未对应 commit）"
	case s.Type == "external":
		return "外部应用"
	default:
		return "手动"
	}
}

func (a AppInfo) state() string {
	if a.Error != "" {
		return "error"
	}
	if !a.Enabled {
		return "disabled"
	}
	if a.Status.State == "" {
		return a.Kind
	}
	return a.Status.State
}

func appPath(id, suffix string) string { return "/api/v1/apps/" + url.PathEscape(id) + suffix }

func (c *Client) list(ctx context.Context) ([]AppInfo, error) {
	var out struct{ Apps []AppInfo }
	err := c.call(ctx, http.MethodGet, "/api/v1/apps", nil, &out)
	return out.Apps, err
}

// find 返回指定的 App；没有时返回 nil。
// find 返回指定的 App 的详情；没有（或不是你的）时返回 nil。
func (c *Client) find(ctx context.Context, id string) (*AppInfo, error) {
	var out struct{ App AppInfo }
	err := c.call(ctx, http.MethodGet, appPath(id, ""), nil, &out)
	var api *APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &out.App, nil
}

func (c *Client) get(ctx context.Context, id string) (*AppInfo, error) {
	app, err := c.find(ctx, id)
	if err == nil && app == nil {
		err = fmt.Errorf("no app named %q on the server", id)
	}
	return app, err
}

func (c *Client) table() *tabwriter.Writer { return tabwriter.NewWriter(c.Out, 0, 4, 2, ' ', 0) }

func (c *Client) Apps(ctx context.Context) error {
	apps, err := c.list(ctx)
	if err != nil {
		return err
	}
	w := c.table()
	fmt.Fprintln(w, "APP\tOWNER\tSTATE\tSOURCE\tURL")
	for _, a := range apps {
		owner := a.Owner
		if owner == "" {
			owner = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", a.ID, owner, a.state(), a.sourceText(), a.URL)
	}
	return w.Flush()
}

func (c *Client) Status(ctx context.Context, id string) error {
	a, err := c.get(ctx, id)
	if err != nil {
		return err
	}
	w := c.table()
	row := func(name, value string) {
		if value != "" {
			fmt.Fprintf(w, "%s\t%s\n", name, value)
		}
	}
	row("app", a.ID)
	row("url", a.URL)
	row("hosts", strings.Join(a.Hosts, ", "))
	row("kind", a.Kind)
	row("owner", a.Owner)
	if !a.Enabled {
		row("enabled", "no (disabled)")
	}
	row("access", fmt.Sprintf("%s (%s)", a.Access, a.AccessSource))
	members := make([]string, len(a.Members))
	for i, m := range a.Members {
		members[i] = m.Username
	}
	row("members", strings.Join(members, ", "))
	if a.Status.State != "" {
		row("state", a.Status.State)
		row("port", strconv.Itoa(a.Port))
		row("last exit", a.Status.LastExit)
	}
	row("error", a.Error)
	row("source", a.sourceText())
	if a.Source != nil {
		row("repo", a.Source.Repo)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	deploys, err := c.deploys(ctx, id)
	if err != nil || len(deploys) == 0 {
		return err
	}
	fmt.Fprintln(c.Out)
	return c.printDeploys(deploys[:min(len(deploys), 3)])
}

func (c *Client) Restart(ctx context.Context, id string) error { return c.Action(ctx, id, "restart") }

// actions 是 moe <动词> <app>：动词、接口名、完成后的提示。
var actions = map[string]string{
	"restart": "已重启", "start": "已启动", "stop": "已停止",
	"enable": "已启用（core 启动时会拉起，现在已经启动）", "disable": "已禁用（core 启动时不拉起，现在已经停止）",
}

// Action 启用、禁用、启动、停止、重启。enable / disable 是持久的，start / stop 只管现在。
func (c *Client) Action(ctx context.Context, id, verb string) error {
	done, ok := actions[verb]
	if !ok {
		return fmt.Errorf("unknown action %q", verb)
	}
	if err := c.call(ctx, http.MethodPost, appPath(id, "/"+verb), nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s %s\n", id, done)
	return nil
}

func (c *Client) logLines(ctx context.Context, id string, n int) ([]string, error) {
	var out struct{ Lines []string }
	err := c.call(ctx, http.MethodGet, appPath(id, "/logs?n="+strconv.Itoa(n)), nil, &out)
	return out.Lines, err
}

// newLines 返回 current 里接在 previous 后面的部分。两次取的行数可以不同：
// 在 current 里从后往前找 previous 结尾出现的位置。
func newLines(previous, current []string) []string {
	if len(previous) == 0 {
		return current
	}
	for end := len(current); end > 0; end-- {
		n := min(len(previous), end)
		if slices.Equal(current[end-n:end], previous[len(previous)-n:]) {
			return current[end:]
		}
	}
	return current
}

func (c *Client) Logs(ctx context.Context, id string, n int, follow bool) error {
	lines, err := c.logLines(ctx, id, n)
	if err != nil {
		return err
	}
	for _, line := range lines {
		fmt.Fprintln(c.Out, line)
	}
	for follow {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(c.PollInterval):
		}
		next, err := c.logLines(ctx, id, 500)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		for _, line := range newLines(lines, next) {
			fmt.Fprintln(c.Out, line)
		}
		if len(next) > 0 {
			lines = next
		}
	}
	return nil
}

// Access 查看或修改访问模式和成员。
func (c *Client) Access(ctx context.Context, id, mode string, add, remove []string) error {
	app, err := c.get(ctx, id)
	if err != nil {
		return err
	}
	if mode != "" {
		if err := c.call(ctx, http.MethodPut, appPath(id, "/access"), map[string]string{"access": mode}, nil); err != nil {
			return err
		}
	}
	for _, name := range add {
		if err := c.call(ctx, http.MethodPost, appPath(id, "/members"), map[string]string{"username": name}, nil); err != nil {
			return fmt.Errorf("add %s: %w", name, err)
		}
	}
	for _, name := range remove {
		i := -1
		for j, m := range app.Members {
			if m.Username == name {
				i = j
			}
		}
		if i < 0 {
			return fmt.Errorf("%s is not a member of %s", name, id)
		}
		if err := c.call(ctx, http.MethodDelete, appPath(id, "/members/"+strconv.FormatInt(app.Members[i].UserID, 10)), nil, nil); err != nil {
			return err
		}
	}
	if app, err = c.get(ctx, id); err != nil {
		return err
	}
	members := make([]string, len(app.Members))
	for i, m := range app.Members {
		members[i] = m.Username
	}
	fmt.Fprintf(c.Out, "access: %s (%s)\nmembers: %s\n", app.Access, app.AccessSource, strings.Join(members, ", "))
	return nil
}

// Port 查看（port 为 0）或修改端口。
func (c *Client) Port(ctx context.Context, id string, port int) error {
	if port == 0 {
		app, err := c.get(ctx, id)
		if err != nil {
			return err
		}
		if app.Port == 0 {
			return errors.New("this app has no port")
		}
		fmt.Fprintln(c.Out, app.Port)
		return nil
	}
	if err := c.call(ctx, http.MethodPut, appPath(id, "/port"), map[string]int{"port": port}, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s 的端口改为 %d\n", id, port)
	return nil
}

func (c *Client) GitKey(ctx context.Context) error {
	var out struct {
		PublicKey string `json:"public_key"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/v1/git-key", nil, &out); err != nil {
		return err
	}
	fmt.Fprintln(c.Out, out.PublicKey)
	return nil
}

// Delete 删除 App 的代码、数据、KV 和文件，删除后找不回。confirm 必须等于 App 名。
func (c *Client) Delete(ctx context.Context, id, confirm string) error {
	if confirm != id {
		return fmt.Errorf("to delete %s, confirm by typing its name", id)
	}
	if err := c.call(ctx, http.MethodDelete, appPath(id, "?confirm="+url.QueryEscape(confirm)), nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s 已删除\n", id)
	return nil
}

// SetOwner 修改 App 的 owner（只有管理员）；username 为空表示改成平台的 App。
func (c *Client) SetOwner(ctx context.Context, id, username string) error {
	if err := c.call(ctx, http.MethodPut, appPath(id, "/owner"), map[string]string{"username": username}, nil); err != nil {
		return err
	}
	if username == "" {
		fmt.Fprintf(c.Out, "%s 现在是平台的 App，只有管理员能管\n", id)
	} else {
		fmt.Fprintf(c.Out, "%s 的 owner 改为 %s\n", id, username)
	}
	return nil
}
