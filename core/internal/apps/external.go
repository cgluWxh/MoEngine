package apps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"moengine/core/internal/manifest"
	"moengine/core/internal/supervisor"
)

// 外部应用：apps/<id>/moe_external.yaml，不属于 MoEngine 体系的程序。
// core 为它们反向代理、可选地启停进程（run 由 core 直接管，control 调用现有脚本）、收日志。

func (m *Manager) loadExternal(base, id string, old *state) *App {
	app := &App{ID: id, Dir: base}
	ext, err := manifest.LoadExternal(base, id)
	if err != nil {
		app.Error = err.Error()
		keepPrevious(app, old)
		return app
	}
	app.External, app.Dir, app.Manifest = ext, ext.Dir, ext.Synthesize(id)
	if ext.Run != "" {
		// run 方式的程序和 MoEngine 应用一样有 DATA_DIR（data/apps/<id>），数据放这里会被整个 data/ 的备份带上。
		app.DataDir = filepath.Join(m.opts.DataDir, "apps", id)
	}
	return app
}

// claimExternalPorts 检查外部应用的固定端口不和平台、其他外部应用、已分配给 App 的端口冲突，
// 并让自动分配避开它们。冲突的应用报错、不加载。
func (m *Manager) claimExternalPorts(ctx context.Context, old *state, next map[string]*App, ids []string) {
	claimed := map[int]string{}
	// 已经在用这个端口的应用优先，新加的应用不能把它挤掉。
	holders := func(id string) bool {
		prev := old.apps[id]
		return prev != nil && prev.Manifest != nil && prev.External != nil && next[id].External != nil && prev.External.Port == next[id].External.Port
	}
	ordered := make([]string, 0, len(ids))
	for _, id := range ids {
		if holders(id) {
			ordered = append(ordered, id)
		}
	}
	for _, id := range ids {
		if !holders(id) {
			ordered = append(ordered, id)
		}
	}
	for _, id := range ordered {
		app := next[id]
		if app.Manifest == nil || app.External == nil || app.External.Port == 0 {
			continue
		}
		port := app.External.Port
		conflict := ""
		if owner, ok := claimed[port]; ok {
			conflict = "the external app " + owner
		} else if who, err := m.ports.Conflict(ctx, port, id); err != nil {
			conflict = err.Error()
		} else {
			conflict = who
		}
		if conflict != "" {
			app.Error = fmt.Sprintf("port %d is already used by %s", port, conflict)
			app.Manifest, app.Hosts = nil, nil
			continue
		}
		claimed[port] = id
	}
	m.ports.SetExternal(claimed)
}

// startExternal 用 supervisor 运行 run 方式的外部应用。有 DATA_DIR，没有内部接口 token。
// 环境变量依次是：moe_external.yaml 的 env，moe env 设置的（密钥放这里，后者覆盖前者），最后是平台的 DATA_DIR。
func (m *Manager) startExternal(ctx context.Context, app *App) error {
	logFile, err := m.logFile(app.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(app.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	ext := app.External
	env := map[string]string{}
	for name, value := range ext.Env {
		env[name] = value
	}
	if m.opts.Env != nil {
		vars, err := m.opts.Env.AppEnv(ctx, app.ID)
		if err != nil {
			return fmt.Errorf("read env: %w", err)
		}
		for name, value := range vars {
			env[name] = value
		}
	}
	env["DATA_DIR"] = app.DataDir
	m.sup.Start(supervisor.Spec{
		AppID:       app.ID,
		Dir:         ext.Dir,
		Command:     ext.Run,
		Port:        proxyPort(ext), // 只占端口、不代理的程序不一定是 HTTP，不做 HTTP 健康检查
		HealthPath:  ext.Health,
		StopTimeout: time.Duration(ext.Stop.Timeout),
		Env:         env,
		Log:         logFile,
	})
	return nil
}

func proxyPort(ext *manifest.External) int {
	if ext.HasProxy() {
		return ext.Port
	}
	return 0
}

// Upstream 返回外部应用要反向代理到的端口，以及现在能不能转发。
// run 方式要等通过健康检查；脚本方式和只代理的不判断，连不上时由代理返回 502。
func (m *Manager) Upstream(app *App) (port int, up bool) {
	ext := app.External
	switch {
	case ext == nil || !ext.HasProxy():
		return 0, false
	case app.Manifest != nil && app.Manifest.HasBackend():
		return m.sup.Running(app.ID)
	}
	return ext.Port, true
}

// ---- 脚本方式 ----

const (
	checkInterval  = 10 * time.Second
	controlTimeout = 60 * time.Second
	statusTimeout  = 15 * time.Second
	outputTail     = 4096
)

// controller 调用外部应用的 start / stop / status 命令，并定期检查状态。
// 它不监督进程：崩了不会拉起，core 退出时也不会停止它。
type controller struct {
	m   *Manager
	id  string
	ext *manifest.External

	cmdMu sync.Mutex // 同一时间只执行一条命令

	mu      sync.Mutex
	state   supervisor.State
	message string

	cancel context.CancelFunc
	done   chan struct{}
}

func (m *Manager) controller(id string) *controller {
	m.ctlMu.RLock()
	defer m.ctlMu.RUnlock()
	return m.controls[id]
}

// syncControllers 让控制器和当前的外部应用一致：新增的创建，配置变了的重建，没有了的关闭。
// 新建的控制器在 App 应该运行而它没在运行时执行 start（core 启动时和新加应用时）。
func (m *Manager) syncControllers(next map[string]*App, result *ReloadResult) {
	m.ctlMu.Lock()
	defer m.ctlMu.Unlock()
	for id, c := range m.controls {
		app := next[id]
		if app != nil && app.Manifest != nil && app.External != nil && reflect.DeepEqual(app.External, c.ext) {
			continue
		}
		c.close()
		delete(m.controls, id)
	}
	for id, app := range next {
		ext := app.External
		if app.Manifest == nil || ext == nil || ext.Run != "" || m.controls[id] != nil {
			continue
		}
		if ext.Control == nil && ext.Port == 0 {
			continue // 没有可管的，也没有可查的
		}
		c := newController(m, id, ext)
		m.controls[id] = c
		if ext.Control != nil && ext.StartOnBoot() && m.wanted(id) {
			result.Started = append(result.Started, id)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), controlTimeout+statusTimeout)
				defer cancel()
				if err := c.ensureRunning(ctx); err != nil {
					m.Log(id, "start on boot failed: "+err.Error())
				}
			}()
		}
	}
}

func newController(m *Manager, id string, ext *manifest.External) *controller {
	ctx, cancel := context.WithCancel(context.Background())
	c := &controller{m: m, id: id, ext: ext, state: supervisor.StateUnknown, cancel: cancel, done: make(chan struct{})}
	go c.poll(ctx)
	return c
}

func (c *controller) close() {
	c.cancel()
	<-c.done
}

func (c *controller) poll(ctx context.Context) {
	defer close(c.done)
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		// 正在执行 start / stop 时这一轮跳过，命令结束后会自己检查。
		if c.cmdMu.TryLock() {
			c.check(ctx)
			c.cmdMu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *controller) status() supervisor.Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return supervisor.Status{State: c.state, LastExit: c.message}
}

func (c *controller) set(state supervisor.State, message string) {
	c.mu.Lock()
	c.state, c.message = state, message
	c.mu.Unlock()
}

// check 更新状态：有 status 命令看退出码（0 = 运行中），没有就看端口能不能连上。
func (c *controller) check(ctx context.Context) supervisor.State {
	switch {
	case c.ext.Control != nil && c.ext.Control.Status != "":
		out, code, err := execute(ctx, c.ext.Dir, c.ext.Control.Status, statusTimeout)
		switch {
		case err != nil:
			c.set(supervisor.StateUnknown, "status: "+err.Error())
		case code == 0:
			c.set(supervisor.StateRunning, "")
		default:
			c.set(supervisor.StateStopped, firstLine(out))
		}
	case c.ext.Port != 0:
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(c.ext.Port)), 2*time.Second)
		if err != nil {
			c.set(supervisor.StateStopped, "")
		} else {
			conn.Close()
			c.set(supervisor.StateRunning, "")
		}
	default:
		c.set(supervisor.StateUnknown, "")
	}
	return c.status().State
}

// run 执行 start 或 stop。命令的输出和结果写进 App 的日志。
func (c *controller) run(ctx context.Context, label, command string) error {
	out, code, err := execute(ctx, c.ext.Dir, command, controlTimeout)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			c.m.Log(c.id, label+": "+line)
		}
	}
	switch {
	case err != nil:
		c.m.Log(c.id, fmt.Sprintf("%s failed: %v", label, err))
		return fmt.Errorf("%s: %w", label, err)
	case code != 0:
		c.m.Log(c.id, fmt.Sprintf("%s exited with status %d", label, code))
		return fmt.Errorf("%s exited with status %d: %s", label, code, firstLine(out))
	}
	c.m.Log(c.id, label+" ok")
	return nil
}

// settle 命令返回后，等状态变成 want（最多 5 秒）。
func (c *controller) settle(ctx context.Context, want supervisor.State) {
	for range 10 {
		if c.check(ctx) == want || ctx.Err() != nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// ensureRunning 没在运行时执行 start。
func (c *controller) ensureRunning(ctx context.Context) error {
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()
	if c.check(ctx) == supervisor.StateRunning {
		return nil
	}
	if err := c.run(ctx, "start", c.ext.Control.Start); err != nil {
		c.check(ctx)
		return err
	}
	c.settle(ctx, supervisor.StateRunning)
	return nil
}

func (c *controller) stop(ctx context.Context) error {
	c.cmdMu.Lock()
	defer c.cmdMu.Unlock()
	err := c.run(ctx, "stop", c.ext.Control.Stop)
	c.settle(ctx, supervisor.StateStopped)
	return err
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// execute 用 /bin/sh -c 执行命令，返回输出末尾和退出码；超时或无法启动时 err 非空。
//
// 输出写到临时文件而不是管道：start-stop-daemon 之类留下的后台进程会一直占着管道，
// 用管道的话命令永远不会返回。命令在自己的会话里运行；超时才杀整个进程组。
func execute(ctx context.Context, dir, command string, timeout time.Duration) (output string, code int, err error) {
	file, err := os.CreateTemp("", "moe-control-*.log")
	if err != nil {
		return "", -1, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = supervisor.BaseEnv()
	cmd.Stdout, cmd.Stderr = file, file
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", -1, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-exited:
	case <-time.After(timeout):
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-exited
		err = fmt.Errorf("timed out after %s", timeout)
	case <-ctx.Done():
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-exited
		err = ctx.Err()
	}
	output = tailOf(file)
	if err != nil {
		return output, -1, err
	}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		return output, exit.ExitCode(), nil
	}
	return output, 0, waitErr
}

func tailOf(file *os.File) string {
	info, err := file.Stat()
	if err != nil {
		return ""
	}
	offset := max(info.Size()-outputTail, 0)
	buf := make([]byte, info.Size()-offset)
	n, _ := file.ReadAt(buf, offset)
	return string(bytes.ToValidUTF8(buf[:n], []byte("?")))
}
