// Package cli 是 moe 命令行访问服务器的部分：登录、打包、部署和应用管理。
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config 保存在 ~/.moe/config.json 的 login 字段中（权限 600）。
type Config struct {
	Server   string `json:"server"`
	Token    string `json:"token"`
	Username string `json:"username"`
}

var ErrNotLoggedIn = errors.New("not logged in; run: moe login <server>")

type configFile struct {
	Login Config `json:"login"`
}

func configPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".moe", "config.json"), nil
}

// LoadConfig 读配置；环境变量 MOE_SERVER、MOE_TOKEN 优先。没有配置时返回空值。
func LoadConfig() (Config, error) {
	var c Config
	path, err := configPath()
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(path)
	if err == nil {
		var file configFile
		if err := json.Unmarshal(data, &file); err != nil {
			return c, fmt.Errorf("%s: %w", path, err)
		}
		c = file.Login
	} else if !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if server := os.Getenv("MOE_SERVER"); server != "" {
		if server, err = NormalizeServer(server); err != nil {
			return c, err
		}
		// 换了服务器时不要把原来的 token 发过去。
		if server != c.Server {
			c = Config{Server: server}
		}
	}
	if token := os.Getenv("MOE_TOKEN"); token != "" {
		c.Token = token
	}
	return c, nil
}

func saveConfig(c Config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(configFile{Login: c}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".login-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// NormalizeServer 接受 "app.example.com" 或完整地址，返回 origin。只有本机地址允许 http。
func NormalizeServer(server string) (string, error) {
	server = strings.TrimSpace(server)
	if !strings.Contains(server, "://") {
		server = "https://" + server
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("invalid server %q", server)
	}
	host := u.Hostname()
	if u.Scheme == "http" && host != "localhost" && host != "127.0.0.1" && !strings.HasSuffix(host, ".localhost") {
		return "", errors.New("the server must use https")
	}
	return u.Scheme + "://" + u.Host, nil
}

type Client struct {
	Config Config
	Out    io.Writer
	http   *http.Client
	local  bool // Workspace data, where both scopes belong to the same person.
	// PollInterval 是查询部署进度和跟踪日志的间隔。
	PollInterval time.Duration
}

func New(config Config, out io.Writer) *Client {
	return &Client{Config: config, Out: out, PollInterval: time.Second, http: &http.Client{
		// 不跟随跳转：避免把 token 带到别的地址。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// SetTransport 换掉发请求用的 RoundTripper（测试里把 App 的域名接到本机的服务上）。
func (c *Client) SetTransport(rt http.RoundTripper) { c.http.Transport = rt }

// APIError 是服务器返回的错误。
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	switch {
	case e.Status == http.StatusUnauthorized:
		return "the login has expired or was revoked; run moe login again"
	case e.Message == "admin_required":
		return "this needs an administrator account"
	}
	return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
}

// do 发请求；out 非 nil 时解析返回的 JSON。返回状态码。
func (c *Client) do(ctx context.Context, method, path string, body io.Reader, contentType string, out any) (int, error) {
	if c.Config.Server == "" {
		return 0, ErrNotLoggedIn
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Config.Server+path, body)
	if err != nil {
		return 0, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Config.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Config.Token)
	}
	if file, ok := body.(*os.File); ok {
		if info, err := file.Stat(); err == nil {
			req.ContentLength = info.Size()
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return res.StatusCode, err
	}
	if res.StatusCode >= 300 {
		var failure struct{ Error string }
		if json.Unmarshal(data, &failure) != nil || failure.Error == "" {
			failure.Error = http.StatusText(res.StatusCode)
		}
		return res.StatusCode, &APIError{Status: res.StatusCode, Message: failure.Error}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return res.StatusCode, fmt.Errorf("unexpected response from the server: %w", err)
		}
	}
	return res.StatusCode, nil
}

// call 发需要登录的请求，body 按 JSON 编码。
func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	if c.Config.Token == "" {
		return ErrNotLoggedIn
	}
	var reader io.Reader
	contentType := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader, contentType = bytes.NewReader(data), "application/json"
	}
	_, err := c.do(ctx, method, path, reader, contentType, out)
	return err
}
