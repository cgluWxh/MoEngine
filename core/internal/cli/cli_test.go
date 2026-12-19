//go:build !windows

package cli_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"moengine/core/internal/cli"
	"moengine/core/internal/deploy"
	"moengine/core/internal/platform"
	"moengine/core/internal/server"
	"moengine/core/internal/store"
)

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

// take 返回并清空已经写入的内容。
func (b *buffer) take() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.b.String()
	b.b.Reset()
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		must(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// roots 记下每个测试平台的根目录（apps/ 和 data/ 在里面），测试里要手动放外部应用时用。
var roots sync.Map

// startPlatform 起一个真实的平台：账号、App 管理、部署器和平台接口。
func startPlatform(t *testing.T) (origin string, core *server.Core) {
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "core.sqlite"))
	must(t, err)
	t.Cleanup(func() { db.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	u := &url.URL{Scheme: "http", Host: listener.Addr().String()}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	core, err = server.New(server.Options{
		DB: db, AppsDir: filepath.Join(root, "apps"), DataDir: filepath.Join(root, "data"), PublicOrigin: u, AppSuffix: "test.local",
		DefaultTZ: "UTC", Marker: "cli-test", PortMin: 43000, PortMax: 43999, Logger: logger,
	})
	must(t, err)
	t.Cleanup(core.Apps.Shutdown)
	roots.Store(core, root)
	deployer := deploy.New(deploy.Options{Apps: core.Apps, DB: db.DB(), AppsDir: filepath.Join(root, "apps"), DataDir: filepath.Join(root, "data"), Logger: logger, AllowFileProtocol: true})
	t.Cleanup(deployer.Close)
	handler := core.Gateway(platform.New(platform.Options{
		Apps: core.Apps, Access: core.Access, Auth: core.Auth, Identity: core.Identity, Logger: logger,
		Crons: core.Crons, Runner: core.Runner, Deploys: deployer, DeleteApp: core.DeleteApp, DB: db, Moe: core.Moe,
	}), nil)
	srv := &http.Server{Handler: handler}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	return u.String(), core
}

// approve 模拟浏览器：用 user 的会话确认登录码。
func approve(t *testing.T, core *server.Core, origin, code, username, from string) int {
	user, err := core.Auth.UserByName(context.Background(), username)
	must(t, err)
	secret, _, err := core.Auth.CreateSession(context.Background(), user.ID, "test")
	must(t, err)
	req, _ := http.NewRequest("POST", origin+"/cli/device", strings.NewReader(url.Values{"code": {code}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", from)
	req.AddCookie(&http.Cookie{Name: "moe_session", Value: secret})
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	return res.StatusCode
}

func login(t *testing.T, core *server.Core, origin, username string) (*cli.Client, *buffer) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MOE_SERVER", "")
	t.Setenv("MOE_TOKEN", "")
	out := &buffer{}
	client := cli.New(cli.Config{}, out)
	client.PollInterval = 30 * time.Millisecond
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	go func() { done <- client.Login(ctx, origin, false) }()
	var code string
	seen := ""
	for code == "" {
		select {
		case err := <-done:
			t.Fatalf("login ended early: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		seen += out.take()
		if m := regexp.MustCompile(`code=([A-Z]{4}-[A-Z]{4})`).FindStringSubmatch(seen); m != nil {
			code = m[1]
		}
	}
	// 别的网站发起的确认被拒绝。
	if status := approve(t, core, origin, code, username, "http://evil.example"); status != 403 {
		t.Fatalf("cross-origin approve: %d", status)
	}
	if status := approve(t, core, origin, code, username, origin); status != 200 {
		t.Fatalf("approve: %d", status)
	}
	must(t, <-done)
	out.take()
	return client, out
}

func TestCommands(t *testing.T) {
	origin, core := startPlatform(t)
	ctx := context.Background()
	for _, name := range []string{"boss", "guest1"} {
		_, err := core.Auth.CreateUser(ctx, name, "password-123", name == "boss")
		must(t, err)
	}
	client, out := login(t, core, origin, "boss")
	saved, err := cli.LoadConfig()
	must(t, err)
	if saved.Server != origin || saved.Token == "" || saved.Username != "boss" {
		t.Fatalf("saved config: %+v", saved)
	}
	must(t, client.WhoAmI(ctx))
	if got := out.take(); !strings.Contains(got, "boss（管理员）") {
		t.Errorf("whoami: %q", got)
	}

	// 不是 git 仓库：上传。新装要确认。
	upload := t.TempDir()
	write(t, upload, map[string]string{
		"moe.yaml": "name: site\nstatic: dist\n", "dist/index.html": "hi", ".env": "SECRET=1",
		"node_modules/x/i.js": "x", "notes.md": "n", ".moeignore": "*.md\n",
	})
	if err := client.Deploy(ctx, cli.DeployOptions{Dir: upload}); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("deploy without confirmation: %v", err)
	}
	must(t, client.Deploy(ctx, cli.DeployOptions{Dir: upload, Yes: true}))
	if got := out.take(); !strings.Contains(got, "上传部署 site") || !strings.Contains(got, "==> done") {
		t.Errorf("upload output: %s", got)
	}
	installed := core.Apps.Get("site").Dir
	for _, name := range []string{".env", "node_modules", "notes.md"} {
		if _, err := os.Stat(filepath.Join(installed, name)); err == nil {
			t.Errorf("%s should not be uploaded", name)
		}
	}

	// git 仓库：没提交、没推送时拒绝；推送后按 commit 部署。
	bare, work := t.TempDir(), t.TempDir()
	git(t, bare, "init", "--bare", "-b", "main")
	git(t, work, "init", "-b", "main")
	git(t, work, "remote", "add", "origin", bare)
	write(t, work, map[string]string{"moe.yaml": "name: web\nstatic: .\nbuild: echo building\n", "index.html": "v1"})
	opts := cli.DeployOptions{Dir: work, Yes: true}
	if err := client.Deploy(ctx, opts); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("dirty: %v", err)
	}
	git(t, work, "add", "-A")
	git(t, work, "commit", "-m", "one")
	if err := client.Deploy(ctx, opts); err == nil || !strings.Contains(err.Error(), "not pushed") {
		t.Fatalf("unpushed: %v", err)
	}
	git(t, work, "push", "origin", "main")
	out.take()
	must(t, client.Deploy(ctx, opts))
	if got := out.take(); !strings.Contains(got, "从 git 部署 web") || !strings.Contains(got, "building") {
		t.Errorf("git output: %s", got)
	}

	write(t, work, map[string]string{"index.html": "v2"})
	git(t, work, "commit", "-am", "two")
	git(t, work, "push", "origin", "main")
	head := git(t, work, "rev-parse", "HEAD")
	must(t, client.Pull(ctx, "web", false))
	out.take()
	must(t, client.Status(ctx, "web"))
	if got := out.take(); !strings.Contains(got, "git main@"+head[:7]) || !strings.Contains(got, "pull") {
		t.Errorf("status: %s", got)
	}
	must(t, client.Apps(ctx))
	if got := out.take(); !strings.Contains(got, "web") || !strings.Contains(got, "上传") {
		t.Errorf("apps: %s", got)
	}

	// 构建失败让命令失败。
	write(t, work, map[string]string{"moe.yaml": "name: web\nstatic: .\nbuild: exit 3\n"})
	git(t, work, "commit", "-am", "broken")
	git(t, work, "push", "origin", "main")
	if err := client.Deploy(ctx, opts); err == nil || !strings.Contains(err.Error(), "build failed") {
		t.Fatalf("broken build: %v", err)
	}

	out.take()
	must(t, client.Access(ctx, "web", "login", []string{"guest1"}, nil))
	if got := out.take(); !strings.Contains(got, "access: login") || !strings.Contains(got, "members: guest1") {
		t.Errorf("access: %s", got)
	}
	must(t, client.Access(ctx, "web", "", nil, []string{"guest1"}))
	if got := out.take(); strings.Contains(got, "guest1") {
		t.Errorf("remove member: %s", got)
	}
	must(t, client.Deploys(ctx, "web"))
	if got := out.take(); !strings.Contains(got, "failed: build failed") {
		t.Errorf("deploys: %s", got)
	}

	// 启用 / 禁用：持久，立刻生效；静态应用没有进程，不能 start / stop。
	must(t, client.Action(ctx, "site", "disable"))
	must(t, client.Apps(ctx))
	if got := out.take(); !strings.Contains(got, "disabled") {
		t.Errorf("apps after disable: %s", got)
	}
	if err := client.Action(ctx, "site", "stop"); err == nil || !strings.Contains(err.Error(), "no process") {
		t.Errorf("stop a static app: %v", err)
	}
	must(t, client.Action(ctx, "site", "enable"))
	must(t, client.Status(ctx, "site"))
	if got := out.take(); strings.Contains(got, "disabled") {
		t.Errorf("status after enable: %s", got)
	}

	// 命令行 token 不能管理账号。
	req, _ := http.NewRequest("POST", origin+"/api/v1/admin/account-codes", nil)
	req.Header.Set("Authorization", "Bearer "+saved.Token)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("account codes with a CLI token: %d", res.StatusCode)
	}

	must(t, client.Logout(ctx))
	stale := cli.New(saved, out)
	if err := stale.Apps(ctx); err == nil || !strings.Contains(err.Error(), "moe login") {
		t.Errorf("revoked token: %v", err)
	}

	// 普通用户能登录；自己没有 App 时列表是空的，也管不了别人的（见 TestOwners）。
	other, otherOut := login(t, core, origin, "guest1")
	must(t, other.Apps(ctx))
	if got := otherOut.take(); strings.Contains(got, "web") || strings.Contains(got, "site") {
		t.Errorf("a non-admin sees other apps: %s", got)
	}
}

func TestNormalizeServer(t *testing.T) {
	for in, want := range map[string]string{"app.example.com": "https://app.example.com", "https://a.b/console/": "https://a.b", "http://app.localhost:1": "http://app.localhost:1"} {
		if got, err := cli.NormalizeServer(in); err != nil || got != want {
			t.Errorf("%q → %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"http://app.example.com", "ftp://x", "https://u:p@x", ""} {
		if got, err := cli.NormalizeServer(bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}
