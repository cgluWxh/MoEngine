package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Login 用设备码登录 server，成功后写配置。open 为 false 时不尝试打开浏览器。
func (c *Client) Login(ctx context.Context, server string, open bool) error {
	server, err := NormalizeServer(server)
	if err != nil {
		return err
	}
	c.Config = Config{Server: server}
	name, _ := os.Hostname()
	body, _ := json.Marshal(map[string]string{"device_name": "moe @ " + name})
	var start struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		VerifyURL  string `json:"verify_url"`
		Interval   int    `json:"interval"`
		ExpiresIn  int    `json:"expires_in"`
	}
	if _, err := c.do(ctx, http.MethodPost, "/api/v1/cli/device", bytes.NewReader(body), "application/json", &start); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "打开这个地址，确认页面上的码是 %s：\n\n  %s\n\n", start.UserCode, start.VerifyURL)
	// 只打开服务器自己的页面。
	if open && strings.HasPrefix(start.VerifyURL, server+"/") {
		openBrowser(start.VerifyURL)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(max(start.ExpiresIn, 60))*time.Second)
	defer cancel()
	interval := max(time.Duration(start.Interval)*time.Second, c.PollInterval)
	poll, _ := json.Marshal(map[string]string{"device_code": start.DeviceCode})
	for {
		select {
		case <-ctx.Done():
			return errors.New("login timed out or was cancelled")
		case <-time.After(interval):
		}
		var result struct{ Token, Username string }
		status, err := c.do(ctx, http.MethodPost, "/api/v1/cli/device/token", bytes.NewReader(poll), "application/json", &result)
		if err != nil {
			return err
		}
		if status == http.StatusOK && result.Token != "" {
			c.Config.Token, c.Config.Username = result.Token, result.Username
			if err := saveConfig(c.Config); err != nil {
				return err
			}
			fmt.Fprintf(c.Out, "已登录：%s @ %s\n", result.Username, server)
			return nil
		}
	}
}

func openBrowser(url string) {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = [][]string{{"open", url}}
	case "windows":
		candidates = [][]string{{"rundll32", "url.dll,FileProtocolHandler", url}}
	default:
		candidates = [][]string{{"wslview", url}, {"xdg-open", url}}
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c[0]); err == nil {
			cmd := exec.Command(path, c[1:]...)
			if cmd.Start() == nil {
				go cmd.Wait()
				return
			}
		}
	}
}

// Logout 吊销 token 并删掉本地配置里的凭证。
func (c *Client) Logout(ctx context.Context) error {
	if c.Config.Token == "" {
		return ErrNotLoggedIn
	}
	err := c.call(ctx, http.MethodPost, "/api/v1/cli/logout", nil, nil)
	var api *APIError
	if err != nil && !(errors.As(err, &api) && api.Status == http.StatusUnauthorized) {
		return err
	}
	if err := saveConfig(Config{Server: c.Config.Server}); err != nil {
		return err
	}
	fmt.Fprintln(c.Out, "已退出登录")
	return nil
}

func (c *Client) WhoAmI(ctx context.Context) error {
	var me struct {
		User struct {
			Username string `json:"username"`
			IsAdmin  bool   `json:"is_admin"`
		} `json:"user"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/v1/me", nil, &me); err != nil {
		return err
	}
	role := ""
	if me.User.IsAdmin {
		role = "（管理员）"
	}
	fmt.Fprintf(c.Out, "%s%s @ %s\n", me.User.Username, role, c.Config.Server)
	return nil
}

// ServerVersion 返回服务器（moe-core）的版本；没登录或服务器太旧时返回空。
func (c *Client) ServerVersion(ctx context.Context) string {
	var me struct {
		Version string `json:"server_version"`
	}
	if c.Config.Token == "" || c.call(ctx, http.MethodGet, "/api/v1/me", nil, &me) != nil {
		return ""
	}
	return me.Version
}

// Notify 给自己发一条通知（moe dev --notify）。
func (c *Client) Notify(ctx context.Context, app, title, body, link string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return c.call(ctx, http.MethodPost, "/api/v1/me/notify", map[string]string{"app": app, "title": title, "body": body, "url": link}, nil)
}
