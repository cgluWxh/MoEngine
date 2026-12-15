// Package supervisor 启动、守护和停止 App 进程。
//
//   - 每个 App 用 /bin/sh -c 运行 moe.yaml 的 run，放在自己的进程组里，停止时对整个组发信号。
//   - 子进程设置 Pdeathsig，core 异常退出时直接子进程也会被杀。孙进程（如 uv 拉起的 python）
//     不受 Pdeathsig 影响，所以每个子进程的环境里都带一个标记，core 启动时先清理带同一标记的残留进程。
//   - 进程启动后轮询健康检查路径，有响应（状态码 < 500）才算 running，gateway 只转发给 running 的 App。
//   - 意外退出自动重启，指数退避；5 分钟内失败 5 次标记 failed，等待手动重启。
package supervisor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"moengine/core/internal/applog"
)

const (
	MarkerEnv = "MOE_SUPERVISOR"

	healthInterval  = 200 * time.Millisecond
	failureWindow   = 5 * time.Minute
	maxFailures     = 5
	defaultStopWait = 10 * time.Second
)

// 测试中会调小。
var (
	healthTimeout = 30 * time.Second
	backoffUnit   = time.Second
	maxBackoff    = 30 * time.Second
)

// 传给 App 的系统环境变量白名单。core 自己的其他环境变量（可能含密钥）不传下去。
var inheritedEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "SHELL"}

type State string

const (
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateBackoff  State = "backoff"
	StateFailed   State = "failed"
	StateStopping State = "stopping"
	StateStopped  State = "stopped"
	StateUnknown  State = "unknown" // 脚本方式的外部应用，无法判断
)

// Spec 描述怎样运行一个 App。
type Spec struct {
	AppID       string
	Dir         string
	Command     string
	Port        int // 0 = 没有端口，不做健康检查
	HealthPath  string
	HealthHost  string // 健康检查访问的主机，默认 127.0.0.1
	StopTimeout time.Duration
	Env         map[string]string // 额外的环境变量，如 DATA_DIR
	Log         *applog.File
}

type Status struct {
	State     State     `json:"state"`
	PID       int       `json:"pid,omitempty"`
	Port      int       `json:"port"`
	StartedAt time.Time `json:"started_at,omitzero"`
	Restarts  int       `json:"restarts"`
	LastExit  string    `json:"last_exit,omitempty"`
}

type Supervisor struct {
	marker string
	spawn  chan func()

	mu    sync.Mutex
	procs map[string]*proc
}

// New 创建 Supervisor。marker 区分同一台机器上的不同 core 实例（如开发和线上）。
func New(marker string) *Supervisor {
	s := &Supervisor{marker: marker, spawn: make(chan func()), procs: map[string]*proc{}}
	go s.spawner()
	return s
}

// spawner 在一个固定的系统线程上启动所有子进程。Pdeathsig 在“创建子进程的线程”退出时触发，
// Go 会回收空闲线程，所以必须锁定一个永不退出的线程。
func (s *Supervisor) spawner() {
	runtime.LockOSThread()
	for fn := range s.spawn {
		fn()
	}
}

func (s *Supervisor) startCmd(cmd *exec.Cmd) error {
	done := make(chan error, 1)
	s.spawn <- func() { done <- cmd.Start() }
	return <-done
}

// Start 按 spec 运行 App。已在运行时先停掉旧进程。
func (s *Supervisor) Start(spec Spec) {
	if spec.StopTimeout <= 0 {
		spec.StopTimeout = defaultStopWait
	}
	if spec.HealthPath == "" {
		spec.HealthPath = "/"
	}
	s.Stop(spec.AppID)
	ctx, cancel := context.WithCancel(context.Background())
	p := &proc{sup: s, spec: spec, cancel: cancel, done: make(chan struct{}), status: Status{State: StateStarting, Port: spec.Port}}
	s.mu.Lock()
	s.procs[spec.AppID] = p
	s.mu.Unlock()
	go p.loop(ctx)
}

// Stop 停止 App 并等待进程退出。没有在运行时什么也不做。
func (s *Supervisor) Stop(appID string) {
	s.mu.Lock()
	p := s.procs[appID]
	delete(s.procs, appID)
	s.mu.Unlock()
	if p != nil {
		p.cancel()
		<-p.done
	}
}

// StopAll 并行停止所有 App。
func (s *Supervisor) StopAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.procs))
	for id := range s.procs {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Go(func() { s.Stop(id) })
	}
	wg.Wait()
}

// Status 返回 App 的状态；没有被管理的 App 返回 stopped。
func (s *Supervisor) Status(appID string) Status {
	s.mu.Lock()
	p := s.procs[appID]
	s.mu.Unlock()
	if p == nil {
		return Status{State: StateStopped}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

// Running 返回 App 当前是否可以接收请求，以及它的端口。
func (s *Supervisor) Running(appID string) (int, bool) {
	st := s.Status(appID)
	return st.Port, st.State == StateRunning
}

type proc struct {
	sup    *Supervisor
	spec   Spec
	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	status   Status
	failures []time.Time
}

func (p *proc) set(fn func(*Status)) {
	p.mu.Lock()
	fn(&p.status)
	p.mu.Unlock()
}

func (p *proc) loop(ctx context.Context) {
	defer close(p.done)
	log := p.spec.Log
	for {
		exitErr, stopped := p.runOnce(ctx)
		if stopped {
			p.set(func(st *Status) { st.State, st.PID = StateStopped, 0 })
			return
		}
		now := time.Now()
		p.failures = append(p.failures, now)
		for len(p.failures) > 0 && now.Sub(p.failures[0]) > failureWindow {
			p.failures = p.failures[1:]
		}
		if len(p.failures) >= maxFailures {
			log.Printf("failed %d times within %s, giving up until restarted: %v", len(p.failures), failureWindow, exitErr)
			p.set(func(st *Status) { st.State, st.PID = StateFailed, 0 })
			<-ctx.Done()
			p.set(func(st *Status) { st.State = StateStopped })
			return
		}
		wait := min(backoffUnit<<(len(p.failures)-1), maxBackoff)
		log.Printf("restarting in %s", wait)
		p.set(func(st *Status) { st.State, st.PID = StateBackoff, 0 })
		select {
		case <-ctx.Done():
			p.set(func(st *Status) { st.State = StateStopped })
			return
		case <-time.After(wait):
		}
		p.set(func(st *Status) { st.Restarts++ })
	}
}

// runOnce 运行一次进程直到退出。stopped 表示是因为 ctx 取消（主动停止）而退出。
func (p *proc) runOnce(ctx context.Context) (exitErr error, stopped bool) {
	spec, log := p.spec, p.spec.Log
	cmd := exec.Command("/bin/sh", "-c", NormalizeCommand(spec.Dir, spec.Command))
	cmd.Dir = spec.Dir
	cmd.Env = p.sup.env(spec)
	stdout, stderr := log.Stream("out"), log.Stream("err")
	defer stdout.Close()
	defer stderr.Close()
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = procAttr()

	p.set(func(st *Status) { st.State, st.Port = StateStarting, spec.Port })
	if err := p.sup.startCmd(cmd); err != nil {
		log.Printf("start failed: %v", err)
		return err, false
	}
	pid := cmd.Process.Pid
	log.Printf("started pid %d on port %d: %s", pid, spec.Port, spec.Command)
	p.set(func(st *Status) { st.PID, st.StartedAt, st.LastExit = pid, time.Now(), "" })

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	healthCtx, stopHealth := context.WithCancel(ctx)
	defer stopHealth()
	healthy := make(chan error, 1)
	if spec.Port == 0 {
		healthy <- nil // 没有端口的进程（外部应用）：启动了就算正常
	} else {
		go func() { healthy <- waitHealthy(healthCtx, spec.HealthHost, spec.Port, spec.HealthPath) }()
	}

	for {
		select {
		case err := <-healthy:
			healthy = nil
			if err != nil {
				if ctx.Err() != nil {
					continue // 正在停止，交给下面的 ctx.Done 分支
				}
				log.Printf("not healthy after %s (GET %s on port %d): %v; killing", healthTimeout, spec.HealthPath, spec.Port, err)
				p.signal(pid, syscall.SIGKILL)
				err := <-exited
				p.recordExit(err)
				return fmt.Errorf("health check: %w", err), false
			}
			log.Printf("healthy")
			p.set(func(st *Status) { st.State = StateRunning })
		case err := <-exited:
			p.recordExit(err)
			// 主进程退出后组里可能还有子进程，一并清理，避免端口被占。
			p.signal(pid, syscall.SIGKILL)
			if ctx.Err() != nil {
				return err, true
			}
			return err, false
		case <-ctx.Done():
			p.set(func(st *Status) { st.State = StateStopping })
			log.Printf("stopping pid %d", pid)
			p.signal(pid, syscall.SIGTERM)
			select {
			case err := <-exited:
				p.recordExit(err)
			case <-time.After(spec.StopTimeout):
				log.Printf("did not exit within %s; killing", spec.StopTimeout)
				p.signal(pid, syscall.SIGKILL)
				p.recordExit(<-exited)
			}
			p.signal(pid, syscall.SIGKILL)
			return nil, true
		}
	}
}

func (p *proc) recordExit(err error) {
	text := "exit 0"
	if err != nil {
		text = err.Error()
	}
	p.spec.Log.Printf("process exited: %s", text)
	p.set(func(st *Status) { st.LastExit, st.PID = text, 0 })
}

// signal 给整个进程组发信号。进程组 ID 等于 sh 的 PID（Setpgid）。
func (p *proc) signal(pid int, sig syscall.Signal) {
	if err := syscall.Kill(-pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		p.spec.Log.Printf("signal %s to group %d: %v", sig, pid, err)
	}
}

// BaseEnv 返回白名单里的系统环境变量。
func BaseEnv() []string {
	env := make([]string, 0, len(inheritedEnv))
	for _, name := range inheritedEnv {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func (s *Supervisor) env(spec Spec) []string {
	env := BaseEnv()
	for name, value := range spec.Env {
		env = append(env, name+"="+value)
	}
	if spec.Port != 0 {
		env = append(env, "PORT="+strconv.Itoa(spec.Port))
	}
	return append(env, "MOE_APP_ID="+spec.AppID, MarkerEnv+"="+s.marker)
}

// waitHealthy 轮询健康检查路径，直到返回状态码小于 500。
func waitHealthy(ctx context.Context, host string, port int, healthPath string) error {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	client := &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	url := "http://" + net.JoinHostPort(cmp.Or(host, "127.0.0.1"), strconv.Itoa(port)) + healthPath
	var lastErr error
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		req.Header.Set("User-Agent", "moe-core-health")
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			if lastErr == nil {
				lastErr = ctx.Err()
			}
			return lastErr
		case <-time.After(healthInterval):
		}
	}
}

// KillStale 杀掉上一次运行留下的、带有相同标记的进程（core 被 kill -9 时孙进程会残留）。
// 返回被杀的 PID。
func KillStale(marker string) []int {
	want := []byte(MarkerEnv + "=" + marker)
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var killed []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == self {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if err != nil {
			continue
		}
		for _, item := range strings.Split(string(data), "\x00") {
			if item == string(want) {
				if syscall.Kill(pid, syscall.SIGKILL) == nil {
					killed = append(killed, pid)
				}
				break
			}
		}
	}
	return killed
}

var plainPath = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// NormalizeCommand 把命令里第一个词的相对路径（如 ../../../.venv/bin/python）展开成绝对路径。
// 不展开的话 Python 3.14 会按字面路径算 sys.prefix，带着 ".." 和 pyvenv.cfg 所在目录对不上，
// 每次启动都在 stderr 打 RuntimeWarning。只处理第一个词，且只处理没有引号、变量等 shell 语法的纯路径。
func NormalizeCommand(dir, command string) string {
	trimmed := strings.TrimLeft(command, " \t")
	end := strings.IndexAny(trimmed, " \t")
	if end < 0 {
		end = len(trimmed)
	}
	word, rest := trimmed[:end], trimmed[end:]
	if !strings.Contains(word, "/") || !strings.Contains(word, "..") || filepath.IsAbs(word) || !plainPath.MatchString(word) {
		return command
	}
	abs, err := filepath.Abs(filepath.Join(dir, word))
	if err != nil {
		return command
	}
	return abs + rest
}
