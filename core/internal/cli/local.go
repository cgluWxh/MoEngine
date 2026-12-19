package cli

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

// LocalConfig never loads or modifies the user's Core credentials.
func LocalConfig() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, err
	}
	token, err := os.ReadFile(filepath.Join(home, ".moe", "zerg.token"))
	if err != nil {
		return Config{}, fmt.Errorf("请先启动 moe zerg: %w", err)
	}
	return Config{Server: "http://127.0.0.1:4533", Token: string(token)}, nil
}
func (c *Client) Show(ctx context.Context, name, session string, refresh bool) error {
	if session == "" {
		return fmt.Errorf("请在 Lite 会话中执行，或用 --session UUID 指定目标会话")
	}
	if err := c.call(ctx, http.MethodPost, "/api/lite/show", map[string]any{"name": name, "session": session, "refresh": refresh}, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "已向对话发送 %s 的展示请求。\n", name)
	return nil
}

func (c *Client) Host(ctx context.Context, arg string, remove bool, showIn string) error {
	method := http.MethodPost
	body := map[string]string{}
	if remove {
		method = http.MethodDelete
		body["name"] = arg
	} else {
		dir, err := filepath.Abs(arg)
		if err != nil {
			return err
		}
		body["dir"] = dir
	}
	var out struct{ Name string }
	if err := c.call(ctx, method, "/api/lite/hosts", body, &out); err != nil {
		return err
	}
	if showIn != "" {
		return c.Show(ctx, out.Name, showIn, false)
	}
	if remove {
		fmt.Fprintf(c.Out, "已取消托管 %s，保留本地数据。\n", out.Name)
	} else {
		fmt.Fprintf(c.Out, "已托管 %s，从 MoEngine Lite 的应用页打开。\n", out.Name)
	}
	return nil
}
func (c *Client) Invalidate(ctx context.Context, id string, scope DataScope, topic string) error {
	sc, err := scope.normalized()
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodPost, appPath(id, "/moe/events/invalidate")+sc.query(nil), map[string]string{"scope": sc.Scope, "topic": topic}, nil)
}
