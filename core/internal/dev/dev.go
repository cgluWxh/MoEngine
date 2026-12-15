//go:build !windows

// Package dev 在本机运行一个项目目录（moe dev）。
//
// 用的是和 moe-core 同一套 gateway、账号、KV/Files、内部接口和 supervisor，区别只有：
// 身份是固定的假用户、定时任务不自动触发、通知打印在终端、inbound 由命令模拟。
// 所有数据放在项目的 .moe/dev/ 里。
package dev

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"moengine/core/internal/applog"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/manifest"
	"moengine/core/internal/server"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

const (
	platformHost = "platform.localhost" // 本地没有平台页面，只用来拼登录跳转
	stateFile    = "server.json"
	guest        = "guest"
)

// users 是固定的假用户：owner 是管理员，alice 是 App 成员，bob 是普通登录用户。
var users = []struct {
	name  string
	admin bool
}{{"owner", true}, {"alice", false}, {"bob", false}}

type Options struct {
	Dir     string // 项目目录（含 moe.yaml）
	Port    int
	User    string // 默认身份
	NoBuild bool
	Reset   bool
	In      io.Reader // 读 r / q 命令；可为 nil
	Out     io.Writer
	// Forward 非 nil 时，App 发的通知同时发给开发者自己（moe dev --notify）。
	Forward func(ctx context.Context, app, title, body, url string) error
}

type devServer struct {
	opts Options
	out  io.Writer
	core *server.Core

	users map[string]auth.User

	sessionsMu sync.Mutex
	sessions   map[string]string // 用户 + App → App 会话

	frontendMu   sync.Mutex
	frontend     *supervisor.Supervisor
	frontendCmd  string
	frontendID   string
	frontendPort int
	frontendLog  *applog.File
}

func validUser(name string) bool {
	if name == guest {
		return true
	}
	for _, u := range users {
		if u.name == name {
			return true
		}
	}
	return false
}

// Run 启动项目并阻塞到 ctx 取消。
func Run(ctx context.Context, opts Options) error {
	if !validUser(opts.User) {
		return fmt.Errorf("unknown user %q; use owner, alice, bob or guest", opts.User)
	}
	dir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return err
	}
	opts.Dir = dir
	mf, err := manifest.Load(dir, "")
	if err != nil {
		return err
	}
	out := &syncWriter{w: opts.Out}

	moeDir := filepath.Join(dir, ".moe")
	devDir := filepath.Join(moeDir, "dev")
	if err := os.MkdirAll(moeDir, 0o700); err != nil {
		return err
	}
	// 本地数据不进版本库。
	if err := os.WriteFile(filepath.Join(moeDir, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		return err
	}
	unlock, err := lock(filepath.Join(moeDir, "lock"))
	if err != nil {
		return err
	}
	defer unlock()
	if opts.Reset {
		if err := os.RemoveAll(devDir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(devDir, 0o700); err != nil {
		return err
	}

	// 先占住端口，端口被占时直接失败。
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(opts.Port)))
	if err != nil {
		return fmt.Errorf("%w (use --port to pick another one)", err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	internalListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer internalListener.Close()

	if mf.Build != "" && !opts.NoBuild {
		fmt.Fprintf(out, "==> build: %s\n", mf.Build)
		if err := build(ctx, dir, mf.Build, out); err != nil {
			return fmt.Errorf("build failed: %w", err)
		}
	}

	sum := sha256.Sum256([]byte(devDir))
	marker := "dev-" + hex.EncodeToString(sum[:8])
	supervisor.KillStale(marker)
	supervisor.KillStale(marker + "-frontend")
	db, err := store.Open(filepath.Join(devDir, "core.sqlite"))
	if err != nil {
		return err
	}
	defer db.Close()
	// 端口每次重新分配：上次用过的可能已经被别的项目占了。
	assigned, err := db.Ports(ctx)
	if err != nil {
		return err
	}
	for id := range assigned {
		if err := db.DeletePort(ctx, id); err != nil {
			return err
		}
	}

	logger := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelWarn}))
	origin := &url.URL{Scheme: "http", Host: net.JoinHostPort(platformHost, strconv.Itoa(port))}
	core, err := server.New(server.Options{
		DB: db, ProjectDir: dir, DataDir: devDir, PublicOrigin: origin, AppSuffix: "localhost",
		DefaultTZ: "Local", InternalURL: "http://" + internalListener.Addr().String(), Marker: marker,
		// 和本机可能在跑的 moe-core（20000 起）错开。
		PortMin: 21000, PortMax: 21999, Reserved: map[int]string{port: "moe dev"}, Logger: logger, LogEcho: out,
		Env: envFile{filepath.Join(moeDir, "env")},
	})
	if err != nil {
		return err
	}
	defer core.Close()
	d := &devServer{opts: opts, out: out, core: core, users: map[string]auth.User{}, sessions: map[string]string{},
		frontend: supervisor.New(marker + "-frontend")}
	if err := d.ensureUsers(ctx); err != nil {
		return err
	}
	defer core.Apps.Shutdown()
	defer d.stopFrontend()

	internalServer := &http.Server{Handler: core.InternalAPI(d), ReadHeaderTimeout: 10 * time.Second}
	go internalServer.Serve(internalListener)
	defer internalServer.Close()

	d.reload(ctx)
	app := d.app()
	if app == nil || app.Manifest == nil {
		return errors.New("could not load the app")
	}

	httpServer := &http.Server{Handler: d.handler(), ReadHeaderTimeout: 10 * time.Second}
	errs := make(chan error, 1)
	go func() { errs <- httpServer.Serve(listener) }()
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		httpServer.Shutdown(shutdown)
		httpServer.Close()
	}()

	state, _ := json.Marshal(map[string]string{"url": "http://" + listener.Addr().String()})
	statePath := filepath.Join(devDir, stateFile)
	if err := os.WriteFile(statePath, state, 0o600); err != nil {
		return err
	}
	defer os.Remove(statePath)
	d.banner(ctx, app)

	lines := make(chan string)
	if opts.In != nil {
		go func() {
			scanner := bufio.NewScanner(opts.In)
			for scanner.Scan() {
				lines <- strings.TrimSpace(scanner.Text())
			}
		}()
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	manifestPath := filepath.Join(dir, manifest.FileName)
	seen := stamp(manifestPath)
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errs:
			return err
		case <-ticker.C:
			if now := stamp(manifestPath); now != seen {
				seen = now
				fmt.Fprintln(out, "==> moe.yaml changed, reloading")
				d.reload(ctx)
			}
		case line := <-lines:
			switch line {
			case "r":
				if app := d.app(); app != nil && app.Manifest != nil && app.Manifest.HasBackend() {
					if err := core.Apps.Restart(ctx, app.ID); err != nil {
						fmt.Fprintln(out, "restart:", err)
					}
				}
			case "q":
				return nil
			}
		}
	}
}

func (d *devServer) banner(ctx context.Context, app *apps.App) {
	mode, _, _ := d.core.Access.Effective(ctx, app.ID, app.Manifest)
	fmt.Fprintf(d.out, "\n  %s  %s\n", app.ID, d.core.Apps.AppURL(app))
	fmt.Fprintf(d.out, "  access: %s，当前身份: %s（切换: /__dev/user）\n", mode, d.opts.User)
	fmt.Fprintf(d.out, "  数据: .moe/dev/    r + 回车重启后端，Ctrl+C 退出\n")
	if len(app.Manifest.Cron) > 0 {
		fmt.Fprintf(d.out, "  定时任务不自动触发: moe dev cron list | run <name|path>\n")
	}
	if len(app.Manifest.Inbound) > 0 {
		fmt.Fprintf(d.out, "  模拟收消息: moe dev inbound \"文本\"\n")
	}
	fmt.Fprintln(d.out)
}

// app 返回项目对应的 App。
func (d *devServer) app() *apps.App {
	list := d.core.Apps.List()
	if len(list) == 0 {
		return nil
	}
	return list[0]
}

func (d *devServer) ensureUsers(ctx context.Context) error {
	for _, u := range users {
		user, err := d.core.Auth.UserByName(ctx, u.name)
		if err != nil {
			password := make([]byte, 24)
			rand.Read(password)
			// 没有密码登录页，密码随机即可。
			user, err = d.core.Auth.CreateUser(ctx, u.name, hex.EncodeToString(password), u.admin)
		}
		if err != nil {
			return fmt.Errorf("create dev user %s: %w", u.name, err)
		}
		d.users[u.name] = user
	}
	return nil
}

func (d *devServer) reload(ctx context.Context) {
	result := d.core.Apps.Reload(ctx)
	for id, message := range result.Errors {
		fmt.Fprintf(d.out, "error: %s %s\n", id, message)
	}
	app := d.app()
	if app == nil || app.Manifest == nil {
		return
	}
	if err := d.core.Access.AddMember(ctx, app.ID, d.users["alice"].ID); err != nil {
		fmt.Fprintln(d.out, "error:", err)
	}
	if err := d.startFrontend(app); err != nil {
		fmt.Fprintln(d.out, "error: dev server:", err)
	}
}

// startFrontend 按 moe.yaml 的 dev 启动、重启或停止前端开发服务器。
func (d *devServer) startFrontend(app *apps.App) error {
	d.frontendMu.Lock()
	defer d.frontendMu.Unlock()
	command := app.Manifest.Dev
	if command == d.frontendCmd && app.ID == d.frontendID {
		return nil
	}
	if d.frontendCmd != "" {
		d.frontend.Stop(d.frontendID)
	}
	d.frontendCmd, d.frontendID = command, app.ID
	if command == "" {
		return nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	d.frontendPort = l.Addr().(*net.TCPAddr).Port
	l.Close()
	if d.frontendLog == nil {
		log, err := applog.Open(d.core.Apps.LogPath(app.ID + "-frontend"))
		if err != nil {
			return err
		}
		log.Echo = prefixWriter{d.out, "[dev] "}
		d.frontendLog = log
	}
	fmt.Fprintf(d.out, "==> dev server: %s\n", command)
	d.frontend.Start(supervisor.Spec{
		AppID: app.ID, Dir: app.Dir, Command: command, Port: d.frontendPort, HealthHost: "localhost",
		Env: map[string]string{"MOE_APP_URL": d.core.Apps.AppURL(app)}, Log: d.frontendLog,
	})
	return nil
}

func (d *devServer) frontendFor(appID string) (int, bool) {
	d.frontendMu.Lock()
	defer d.frontendMu.Unlock()
	return d.frontendPort, d.frontendCmd != "" && appID == d.frontendID
}

func (d *devServer) stopFrontend() {
	d.frontendMu.Lock()
	defer d.frontendMu.Unlock()
	d.frontend.StopAll()
	if d.frontendLog != nil {
		d.frontendLog.Close()
	}
}

// build 在项目目录执行 moe.yaml 的 build，使用当前终端的环境变量。
func build(ctx context.Context, dir, command string, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = out, out
	// 取消时结束整个进程组。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Run()
}

// lock 保证一个项目同时只有一个 moe dev。
func lock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("moe dev is already running for this project")
	}
	return func() { f.Close() }, nil
}

func stamp(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d/%d", info.ModTime().UnixNano(), info.Size())
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// prefixWriter 给每次写入（一行日志）加前缀。
type prefixWriter struct {
	w      io.Writer
	prefix string
}

func (p prefixWriter) Write(line []byte) (int, error) {
	if _, err := p.w.Write(append([]byte(p.prefix), line...)); err != nil {
		return 0, err
	}
	return len(line), nil
}
