package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"time"
)

// 环境变量（moe env）：给后端进程的配置和密钥。值写进去之后读不出来（接口只返回名字），
// 改动后正在运行的进程会自动重启。

func envPath(id, name string) string {
	return appPath(id, "/env/"+url.PathEscape(name))
}

func (c *Client) EnvList(ctx context.Context, id string) error {
	var out struct {
		Env []struct {
			Name      string `json:"name"`
			UpdatedAt int64  `json:"updated_at"`
		}
	}
	if err := c.call(ctx, http.MethodGet, appPath(id, "/env"), nil, &out); err != nil {
		return err
	}
	if len(out.Env) == 0 {
		fmt.Fprintln(c.Out, "没有设置环境变量")
		return nil
	}
	w := c.table()
	fmt.Fprintln(w, "NAME\tUPDATED")
	for _, v := range out.Env {
		fmt.Fprintf(w, "%s\t%s\n", v.Name, time.Unix(v.UpdatedAt, 0).Local().Format("01-02 15:04"))
	}
	return w.Flush()
}

func (c *Client) envDone(id string, changed int, restarted bool) {
	note := "进程没有在运行，下次启动时生效"
	if restarted {
		note = "进程已重启，已生效"
	}
	fmt.Fprintf(c.Out, "%s：%d 个变量已更新，%s\n", id, changed, note)
}

// EnvSet 设置环境变量。值不会再显示出来。
func (c *Client) EnvSet(ctx context.Context, id string, vars map[string]string) error {
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	sort.Strings(names)
	restarted := false
	for _, name := range names {
		var out struct{ Restarted bool }
		if err := c.call(ctx, http.MethodPut, envPath(id, name), map[string]string{"value": vars[name]}, &out); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		restarted = restarted || out.Restarted
	}
	c.envDone(id, len(names), restarted)
	return nil
}

func (c *Client) EnvRemove(ctx context.Context, id string, names []string) error {
	restarted := false
	for _, name := range names {
		var out struct{ Restarted bool }
		if err := c.call(ctx, http.MethodDelete, envPath(id, name), nil, &out); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		restarted = restarted || out.Restarted
	}
	c.envDone(id, len(names), restarted)
	return nil
}
