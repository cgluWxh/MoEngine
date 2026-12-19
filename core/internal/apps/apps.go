// Package apps 发现 apps/<id>/current/moe.yaml，维护 hostname 到 App 的映射，
// 并让 supervisor 按 manifest 运行有后端的 App。
package apps

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"moengine/core/internal/applog"
	"moengine/core/internal/manifest"
	"moengine/core/internal/ports"
	"moengine/core/internal/relay"
	"moengine/core/internal/supervisor"
)

// CurrentDir 是 App 目录下正在运行的代码所在的子目录。
const CurrentDir = "current"

type Options struct {
	AppsDir      string
	DataDir      string // 每个 App 的 DATA_DIR 是 <DataDir>/apps/<id>
	LogDir       string
	PublicOrigin *url.URL // 平台地址，用来决定 App 地址的协议和端口
	PlatformHost string
	AppSuffix    string // 裸 hostname 拼接的后缀，如 831.moe
	Logger       *slog.Logger
	// ProjectDir 非空时只加载这一个项目目录（moe dev），忽略 AppsDir；App ID 取 moe.yaml 的 name。
	// 这时所有 host 都拼上 AppSuffix，完整域名也能在本地访问。
	ProjectDir string
	// LogEcho 非 nil 时，App 日志同时写到这里。
	LogEcho io.Writer
	// InternalURL 是内部接口地址，注入为 MOE_INTERNAL_URL；空表示不提供。
	InternalURL string
	// Crons 在每次加载后接收 moe.yaml 的 cron；可为 nil。
	Crons CronReconciler
	// State 保存哪些 App 被禁用；为 nil 时只在内存里记。
	State StateStore
	// Env 提供 moe env 设置的环境变量，启动进程时注入；可为 nil。
	Env EnvStore
}

// EnvStore 提供 App 的环境变量。
type EnvStore interface {
	AppEnv(ctx context.Context, appID string) (map[string]string, error)
}

// CronReconciler 让数据库里的 manifest 定时任务与 moe.yaml 一致。
type CronReconciler interface {
	Reconcile(ctx context.Context, appID string, crons []manifest.Cron) error
}

// App 是一次扫描得到的 App。Manifest 为 nil 表示从未成功加载过。
type App struct {
	ID       string
	Dir      string
	DataDir  string
	Manifest *manifest.Manifest
	Hosts    []string // 完整 hostname
	Error    string   // 最近一次加载失败的原因；加载失败时沿用上一次成功的 Manifest
	// External 非 nil 表示这是外部应用（apps/<id>/moe_external.yaml）：Manifest 是据此合成的，
	// 只有 run 方式才有 Run。
	External *manifest.External
}

type state struct {
	apps  map[string]*App
	hosts map[string]string
}

type Manager struct {
	opts  Options
	ports *ports.Allocator
	sup   *supervisor.Supervisor

	reloadMu sync.Mutex // 串行化 Reload、SetPort、Restart
	state    atomic.Pointer[state]

	logsMu sync.Mutex
	logs   map[string]*applog.File

	// 内部接口 token：每次启动进程重新生成，token → App ID。
	tokensMu sync.Mutex
	tokens   map[string]string
	tokenOf  map[string]string // App ID → 当前 token

	// 启用 / 停止状态。disabled 持久化，stopped 只在内存里（core 重启后恢复）。
	stateMu  sync.Mutex
	disabled map[string]bool
	stopped  map[string]bool

	// 脚本方式的外部应用。
	ctlMu    sync.RWMutex
	controls map[string]*controller
}

func New(opts Options, allocator *ports.Allocator, sup *supervisor.Supervisor) *Manager {
	m := &Manager{opts: opts, ports: allocator, sup: sup, logs: map[string]*applog.File{},
		tokens: map[string]string{}, tokenOf: map[string]string{},
		disabled: map[string]bool{}, stopped: map[string]bool{}, controls: map[string]*controller{}}
	m.state.Store(&state{apps: map[string]*App{}, hosts: map[string]string{}})
	return m
}

// ResolveHost 把 moe.yaml 里的 host 变成完整 hostname。
func (m *Manager) ResolveHost(claim string) string {
	if strings.Contains(claim, ".") && m.opts.ProjectDir == "" {
		return claim
	}
	return claim + "." + m.opts.AppSuffix
}

// ForHost 返回 hostname 对应的 App。hostname 已去掉端口并转为小写。
func (m *Manager) ForHost(hostname string) *App {
	st := m.state.Load()
	if id, ok := st.hosts[hostname]; ok {
		return st.apps[id]
	}
	return nil
}

func (m *Manager) Get(id string) *App { return m.state.Load().apps[id] }

// List 按 ID 排序返回所有 App。
func (m *Manager) List() []*App {
	st := m.state.Load()
	list := make([]*App, 0, len(st.apps))
	for _, app := range st.apps {
		list = append(list, app)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list
}

// ReloadResult 汇总一次扫描的变化。
type ReloadResult struct {
	Started []string          `json:"started"`
	Stopped []string          `json:"stopped"`
	Errors  map[string]string `json:"errors"`
}

// Reload 重新扫描 apps 目录：新增的启动，删除的停止，manifest 变化的重启。
// 加载失败的 App 保持旧版本运行。
func (m *Manager) Reload(ctx context.Context) ReloadResult {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	return m.reload(ctx)
}

// CheckHosts 检查 mf 声明的 hostname 能否给 App id 使用。
func (m *Manager) CheckHosts(id string, mf *manifest.Manifest) error {
	st := m.state.Load()
	taken := map[string]string{}
	for host, owner := range st.hosts {
		if owner != id {
			taken[host] = owner
		}
	}
	if _, conflict := m.claimHosts(&App{ID: id, Manifest: mf}, taken); conflict != "" {
		return errors.New(conflict)
	}
	return nil
}

// Replace 停掉 App 的进程，执行 swap（换掉代码目录），然后重新加载并启动它。部署用。
// 整个过程持有加载锁，其他的重新扫描和重启插不进来。swap 失败时旧代码照常启动。
// 返回值是 swap 或加载这个 App 的错误。
func (m *Manager) Replace(ctx context.Context, id string, swap func() error) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	m.sup.Stop(id)
	m.setToken(id, "")
	swapErr := swap()
	result := m.reload(ctx)
	if swapErr != nil {
		return swapErr
	}
	if message := result.Errors[id]; message != "" {
		return errors.New(message)
	}
	return nil
}

func (m *Manager) reload(ctx context.Context) ReloadResult {
	result := ReloadResult{Errors: map[string]string{}}
	old := m.state.Load()

	next, err := m.discover(old)
	if err != nil {
		m.opts.Logger.Error("scan apps", "error", err)
		result.Errors[""] = err.Error()
		return result
	}

	m.refreshState(ctx)
	ids := make([]string, 0, len(next))
	for id := range next {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	m.claimExternalPorts(ctx, old, next, ids)

	// hostname 冲突：按 ID 顺序先到先得，后来的 App 报错。
	hosts := map[string]string{}
	for _, id := range ids {
		app := next[id]
		if app.Manifest == nil {
			continue
		}
		resolved, conflict := m.claimHosts(app, hosts)
		if conflict != "" {
			app.Error = conflict
			// 有旧版本时继续用旧版本的 hostname（如果它们没被别人占走）。
			prev := old.apps[id]
			if prev == nil || prev.Manifest == nil {
				app.Manifest = nil
				continue
			}
			app.Manifest = prev.Manifest
			if resolved, conflict = m.claimHosts(app, hosts); conflict != "" {
				app.Manifest = nil
				continue
			}
		}
		app.Hosts = resolved
		for _, host := range resolved {
			hosts[host] = id
		}
	}
	for id, app := range next {
		if app.Error != "" {
			result.Errors[id] = app.Error
			m.opts.Logger.Warn("app load failed", "app", id, "error", app.Error)
		}
	}

	m.state.Store(&state{apps: next, hosts: hosts})

	if m.opts.Crons != nil {
		for id := range old.apps {
			if next[id] == nil {
				if err := m.opts.Crons.Reconcile(ctx, id, nil); err != nil {
					m.opts.Logger.Error("remove cron jobs", "app", id, "error", err)
				}
			}
		}
		for _, id := range ids {
			if app := next[id]; app.Manifest != nil {
				if err := m.opts.Crons.Reconcile(ctx, id, app.Manifest.Cron); err != nil {
					result.Errors[id] = "cron: " + err.Error()
					m.opts.Logger.Warn("cron reconcile failed", "app", id, "error", err)
				}
			}
		}
	}

	for id, prev := range old.apps {
		if now := next[id]; now == nil || now.Manifest == nil || !now.Manifest.HasBackend() {
			if prev.Manifest != nil && prev.Manifest.HasBackend() {
				m.sup.Stop(id)
				m.setToken(id, "")
				result.Stopped = append(result.Stopped, id)
			}
		}
	}
	m.syncControllers(next, &result)
	for _, id := range ids {
		app := next[id]
		if app.Manifest == nil || !app.Manifest.HasBackend() {
			continue
		}
		if !m.wanted(id) { // 被禁用或手动停止的不拉起
			if m.sup.Status(id).State != supervisor.StateStopped {
				m.sup.Stop(id)
				m.setToken(id, "")
				result.Stopped = append(result.Stopped, id)
			}
			continue
		}
		prev := old.apps[id]
		unchanged := prev != nil && prev.Manifest != nil && reflect.DeepEqual(prev.Manifest, app.Manifest) && reflect.DeepEqual(prev.External, app.External)
		if unchanged && m.sup.Status(id).State != supervisor.StateStopped {
			continue
		}
		if err := m.start(ctx, app); err != nil {
			result.Errors[id] = err.Error()
			continue
		}
		result.Started = append(result.Started, id)
	}
	sort.Strings(result.Started)
	sort.Strings(result.Stopped)
	return result
}

// discover 读取每个 App 的 moe.yaml。加载失败的沿用上一次成功的 Manifest。
func (m *Manager) discover(old *state) (map[string]*App, error) {
	if m.opts.ProjectDir != "" {
		return m.discoverProject(old)
	}
	entries, err := os.ReadDir(m.opts.AppsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	next := map[string]*App{}
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(id, ".") || strings.HasPrefix(id, "_") {
			continue
		}
		base := filepath.Join(m.opts.AppsDir, id)
		dir := filepath.Join(base, CurrentDir)
		_, errMoe := os.Stat(filepath.Join(dir, manifest.FileName))
		_, errExternal := os.Stat(filepath.Join(base, manifest.ExternalFileName))
		switch {
		case errMoe == nil && errExternal == nil:
			app := &App{ID: id, Dir: dir, Error: "both current/moe.yaml and " + manifest.ExternalFileName + " exist; keep only one"}
			keepPrevious(app, old)
			next[id] = app
		case errExternal == nil:
			next[id] = m.loadExternal(base, id, old)
		case errMoe == nil:
			app := &App{ID: id, Dir: dir, DataDir: filepath.Join(m.opts.DataDir, "apps", id)}
			loaded, err := manifest.Load(dir, id)
			if err != nil {
				app.Error = err.Error()
				keepPrevious(app, old)
			} else {
				app.Manifest = loaded
			}
			next[id] = app
		}
	}
	return next, nil
}

// keepPrevious 加载失败时沿用上一次成功的配置。
func keepPrevious(app *App, old *state) {
	if prev := old.apps[app.ID]; prev != nil {
		app.Manifest, app.Hosts, app.External = prev.Manifest, prev.Hosts, prev.External
		app.Dir, app.DataDir = prev.Dir, prev.DataDir
	}
}

func (m *Manager) discoverProject(old *state) (map[string]*App, error) {
	loaded, err := manifest.Load(m.opts.ProjectDir, "")
	if err != nil {
		if len(old.apps) == 0 {
			return nil, err
		}
		next := map[string]*App{}
		for id, prev := range old.apps {
			app := *prev
			app.Error = err.Error()
			next[id] = &app
		}
		return next, nil
	}
	id := loaded.Name
	return map[string]*App{id: {ID: id, Dir: m.opts.ProjectDir, DataDir: filepath.Join(m.opts.DataDir, "apps", id), Manifest: loaded}}, nil
}

func (m *Manager) claimHosts(app *App, taken map[string]string) ([]string, string) {
	resolved := make([]string, 0, len(app.Manifest.Hosts))
	for _, claim := range app.Manifest.Hosts {
		host := m.ResolveHost(claim)
		if relay.Reserved(host, m.opts.PlatformHost) {
			return nil, fmt.Sprintf("host %s is reserved for Lite", host)
		}
		if host == m.opts.PlatformHost {
			return nil, fmt.Sprintf("host %s is the platform hostname", host)
		}
		if owner, ok := taken[host]; ok {
			return nil, fmt.Sprintf("host %s is already used by %s", host, owner)
		}
		resolved = append(resolved, host)
	}
	return resolved, ""
}

func (m *Manager) start(ctx context.Context, app *App) error {
	if app.External != nil {
		return m.startExternal(ctx, app)
	}
	port, err := m.ports.Ensure(ctx, app.ID)
	if err != nil {
		return fmt.Errorf("allocate port: %w", err)
	}
	if err := os.MkdirAll(app.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	logFile, err := m.logFile(app.ID)
	if err != nil {
		return err
	}
	mf := app.Manifest
	env := map[string]string{}
	if m.opts.Env != nil {
		vars, err := m.opts.Env.AppEnv(ctx, app.ID)
		if err != nil {
			return fmt.Errorf("read env: %w", err)
		}
		for name, value := range vars {
			env[name] = value
		}
	}
	// 平台的变量放在后面，覆盖同名的（moe env 不允许设置它们，这里再保险一次）。
	env["DATA_DIR"], env["MOE_APP_URL"] = app.DataDir, m.AppURL(app)
	if m.opts.InternalURL != "" {
		token := newToken()
		m.setToken(app.ID, token)
		env["MOE_INTERNAL_URL"] = m.opts.InternalURL
		env["MOE_INTERNAL_TOKEN"] = token
	}
	m.sup.Start(supervisor.Spec{
		AppID:       app.ID,
		Dir:         app.Dir,
		Command:     mf.Run,
		Port:        port,
		HealthPath:  mf.Health,
		StopTimeout: time.Duration(mf.Stop.Timeout),
		Env:         env,
		Log:         logFile,
	})
	return nil
}

// AppURL 是 App 第一个 hostname 的完整地址。
func (m *Manager) AppURL(app *App) string {
	if len(app.Hosts) == 0 {
		return ""
	}
	u := url.URL{Scheme: m.opts.PublicOrigin.Scheme, Host: app.Hosts[0]}
	if port := m.opts.PublicOrigin.Port(); port != "" {
		u.Host += ":" + port
	}
	return u.String()
}

func (m *Manager) logFile(id string) (*applog.File, error) {
	m.logsMu.Lock()
	defer m.logsMu.Unlock()
	if f := m.logs[id]; f != nil {
		return f, nil
	}
	f, err := applog.Open(m.LogPath(id))
	if err != nil {
		return nil, err
	}
	f.Echo = m.opts.LogEcho
	m.logs[id] = f
	return f, nil
}

func (m *Manager) LogPath(id string) string { return filepath.Join(m.opts.LogDir, id+".log") }

// TailLog 读日志末尾 n 行。脚本方式的外部应用配了 log_file 时读那个文件。
func (m *Manager) TailLog(id string, n int) ([]string, error) {
	path := m.LogPath(id)
	if app := m.Get(id); app != nil && app.External != nil && app.External.LogFile != "" {
		path = app.External.LogFile
	}
	return applog.Tail(path, n)
}

var ErrUnknownApp = errors.New("unknown app")

// SetPort 修改 App 的端口，正在运行的进程用新端口重启。
func (m *Manager) SetPort(ctx context.Context, id string, port int) error {
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	app := m.Get(id)
	if app == nil {
		return ErrUnknownApp
	}
	if app.External != nil {
		return errors.New("the port of an external app is set in " + manifest.ExternalFileName)
	}
	current := 0
	if st := m.sup.Status(id); st.State != supervisor.StateStopped {
		current = st.Port
	}
	if err := m.ports.Set(ctx, id, port, current); err != nil {
		return err
	}
	if app.Manifest != nil && app.Manifest.HasBackend() {
		if f, err := m.logFile(id); err == nil {
			f.Printf("port changed to %d", port)
		}
		return m.start(ctx, app)
	}
	return nil
}

// Port 返回 App 的端口：外部应用是配置里的，其余在数据库里；没有时为 0。
func (m *Manager) Port(ctx context.Context, id string) int {
	if app := m.Get(id); app != nil && app.External != nil {
		return app.External.Port
	}
	port, _ := m.ports.Get(ctx, id)
	return port
}

// Status 返回进程状态：core 直接管的来自 supervisor，脚本方式的来自状态检查。
func (m *Manager) Status(id string) supervisor.Status {
	if c := m.controller(id); c != nil {
		return c.status()
	}
	return m.sup.Status(id)
}

// Running 返回可以转发请求的端口。
func (m *Manager) Running(id string) (int, bool) { return m.sup.Running(id) }

// Shutdown 停止所有进程并关闭日志文件。
func (m *Manager) Shutdown() {
	m.sup.StopAll()
	// 脚本方式的服务不随 core 停止，只停止状态检查。
	m.ctlMu.Lock()
	for id, c := range m.controls {
		c.close()
		delete(m.controls, id)
	}
	m.ctlMu.Unlock()
	m.logsMu.Lock()
	defer m.logsMu.Unlock()
	for _, f := range m.logs {
		f.Close()
	}
}

func newToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return "moi_" + base64.RawURLEncoding.EncodeToString(b)
}

// setToken 记录 App 当前进程的内部 token；空字符串表示撤销。
func (m *Manager) setToken(id, token string) {
	m.tokensMu.Lock()
	defer m.tokensMu.Unlock()
	if old, ok := m.tokenOf[id]; ok {
		delete(m.tokens, old)
		delete(m.tokenOf, id)
	}
	if token != "" {
		m.tokens[token] = id
		m.tokenOf[id] = token
	}
}

// AppForToken 返回内部 token 所属的 App（进程正在运行时）。
func (m *Manager) AppForToken(token string) *App {
	m.tokensMu.Lock()
	id, ok := m.tokens[token]
	m.tokensMu.Unlock()
	if !ok {
		return nil
	}
	return m.Get(id)
}

// Backend 返回 App 后端的地址（cron 使用）。
func (m *Manager) Backend(id string) (string, bool) {
	port, ok := m.sup.Running(id)
	if !ok {
		return "", false
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), true
}

// Log 往 App 的日志写一行平台消息（cron 使用）。
func (m *Manager) Log(id, text string) {
	if f, err := m.logFile(id); err == nil {
		f.Line("moe", text)
	}
}
