package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"moengine/core/internal/supervisor"
)

// StateStore 保存哪些 App 被禁用（没有记录 = 启用）。
type StateStore interface {
	DisabledApps(ctx context.Context) (map[string]bool, error)
	SetAppEnabled(ctx context.Context, id string, enabled bool) error
}

var (
	ErrDisabled  = errors.New("the app is disabled; enable it first")
	ErrNoProcess = errors.New("the app has no process managed by moe")
)

// 状态的含义（照 systemd）：
//
//	enable / disable  持久：core 启动时拉不拉起它；同时立刻生效
//	start / stop      临时：只改现在的运行状态，core 重启后恢复
//
// 被禁用的 App 网关返回 503，cron 跳过。

func (m *Manager) refreshState(ctx context.Context) {
	if m.opts.State == nil {
		return
	}
	disabled, err := m.opts.State.DisabledApps(ctx)
	if err != nil {
		m.opts.Logger.Error("read app state", "error", err)
		return
	}
	m.stateMu.Lock()
	m.disabled = disabled
	m.stateMu.Unlock()
}

// Enabled 表示 App 没有被禁用。
func (m *Manager) Enabled(id string) bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return !m.disabled[id]
}

// Stopped 表示 App 被手动停止（stop）。
func (m *Manager) Stopped(id string) bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.stopped[id]
}

// wanted 表示 core 应该让它运行。
func (m *Manager) wanted(id string) bool { return m.Enabled(id) && !m.Stopped(id) }

// Paused 表示 App 被禁用或手动停止；cron 这时直接跳过，不算失败。
func (m *Manager) Paused(id string) bool { return !m.wanted(id) }

func (m *Manager) setStopped(id string, stopped bool) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if stopped {
		m.stopped[id] = true
	} else {
		delete(m.stopped, id)
	}
}

// hasProcess 表示这个 App 有 core 能启停的进程。
func (m *Manager) hasProcess(app *App) bool {
	return app.Manifest != nil && (app.Manifest.HasBackend() || (app.External != nil && app.External.Control != nil))
}

func (m *Manager) lookup(id string) (*App, error) {
	app := m.Get(id)
	if app == nil || app.Manifest == nil {
		return nil, ErrUnknownApp
	}
	return app, nil
}

// launch 现在就让进程运行起来。
func (m *Manager) launch(ctx context.Context, app *App) error {
	if app.Manifest.HasBackend() {
		return m.start(ctx, app)
	}
	if c := m.controller(app.ID); c != nil && app.External.Control != nil {
		return c.ensureRunning(ctx)
	}
	return nil
}

// halt 现在就停止进程。
func (m *Manager) halt(ctx context.Context, app *App) error {
	if app.Manifest.HasBackend() {
		m.sup.Stop(app.ID)
		m.setToken(app.ID, "")
		return nil
	}
	if c := m.controller(app.ID); c != nil && app.External.Control != nil {
		return c.stop(ctx)
	}
	return nil
}

// Start 启动 App（临时）。
func (m *Manager) Start(ctx context.Context, id string) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	app, err := m.lookup(id)
	if err != nil {
		return err
	}
	switch {
	case !m.Enabled(id):
		return ErrDisabled
	case !m.hasProcess(app):
		return ErrNoProcess
	}
	m.setStopped(id, false)
	return m.launch(ctx, app)
}

// Stop 停止 App（临时）。
func (m *Manager) Stop(ctx context.Context, id string) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	app, err := m.lookup(id)
	if err != nil {
		return err
	}
	if !m.hasProcess(app) {
		return ErrNoProcess
	}
	m.setStopped(id, true)
	return m.halt(ctx, app)
}

// Restart 重启：core 直接管的重新拉起（包括 failed 状态的），脚本方式的先 stop 再 start。
func (m *Manager) Restart(ctx context.Context, id string) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	app, err := m.lookup(id)
	if err != nil {
		return err
	}
	switch {
	case !m.Enabled(id):
		return ErrDisabled
	case !m.hasProcess(app):
		return ErrNoProcess
	}
	m.setStopped(id, false)
	if !app.Manifest.HasBackend() {
		if err := m.halt(ctx, app); err != nil {
			return err
		}
	}
	return m.launch(ctx, app)
}

// SetEnabled 启用或禁用 App，并立刻生效：启用时启动，禁用时停止。
func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	app, err := m.lookup(id)
	if err != nil {
		return err
	}
	if m.opts.State != nil {
		if err := m.opts.State.SetAppEnabled(ctx, id, enabled); err != nil {
			return fmt.Errorf("save state: %w", err)
		}
	}
	m.stateMu.Lock()
	if enabled {
		delete(m.disabled, id)
	} else {
		m.disabled[id] = true
	}
	delete(m.stopped, id)
	m.stateMu.Unlock()
	if !m.hasProcess(app) {
		return nil
	}
	if enabled {
		return m.launch(ctx, app)
	}
	return m.halt(ctx, app)
}

// ErrExternalApp 表示这是外部应用：程序文件是手动放的，不能通过接口删除。
var ErrExternalApp = errors.New("this is an external app; its files are managed by hand")

// AppDirExists 表示 apps/<id> 已经存在（不管里面是不是有效的 App）。
func (m *Manager) AppDirExists(id string) bool {
	_, err := os.Lstat(filepath.Join(m.opts.AppsDir, id))
	return err == nil
}

// Remove 删除 App：停止进程，执行 cleanup（删除目录和各处记录），然后重新加载。
// id 必须已经检查过是合法的 App 名。整个过程持有加载锁。App 不存在（例如只剩 owner 记录）时也可以调用。
func (m *Manager) Remove(ctx context.Context, id string, cleanup func() error) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	if app := m.Get(id); app != nil && app.External != nil {
		return ErrExternalApp
	}
	m.sup.Stop(id)
	m.setToken(id, "")
	m.dropLog(id)
	err := cleanup()
	if m.opts.State != nil {
		if e := m.opts.State.SetAppEnabled(ctx, id, true); e != nil {
			err = errors.Join(err, e)
		}
	}
	m.stateMu.Lock()
	delete(m.disabled, id)
	delete(m.stopped, id)
	m.stateMu.Unlock()
	if e := m.ports.Release(ctx, id); e != nil {
		err = errors.Join(err, e)
	}
	m.reload(ctx)
	return err
}

// dropLog 关闭并删除 App 的日志文件（包括滚动的）。
func (m *Manager) dropLog(id string) {
	m.logsMu.Lock()
	if f := m.logs[id]; f != nil {
		f.Close()
		delete(m.logs, id)
	}
	m.logsMu.Unlock()
	for _, suffix := range []string{"", ".1", ".2", ".3"} {
		os.Remove(m.LogPath(id) + suffix)
	}
}

// RestartIfRunning 在进程正在运行（或在等待重启）时重启它，让新的环境变量生效；
// 停止、禁用或没有进程的 App 什么也不做，下次启动时自然生效。返回是否重启了。
func (m *Manager) RestartIfRunning(ctx context.Context, id string) (bool, error) {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	app, err := m.lookup(id)
	if err != nil {
		return false, err
	}
	if !app.Manifest.HasBackend() || !m.wanted(id) {
		return false, nil
	}
	if m.sup.Status(id).State == supervisor.StateStopped {
		return false, nil
	}
	return true, m.start(ctx, app)
}
