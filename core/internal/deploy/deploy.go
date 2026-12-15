// Package deploy 把新代码装进 apps/<id>/current：在 staging/ 里准备和构建，成功后与 current 交换，
// 启动失败时换回旧代码。三种来源：git（指定 commit）、upload（tar.gz）、pull（已有检出的跟踪分支）。
package deploy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"moengine/core/internal/applog"
	"moengine/core/internal/apps"
	"moengine/core/internal/manifest"
	"moengine/core/internal/supervisor"
)

const (
	SourceGit    = "git"
	SourceUpload = "upload"
	SourcePull   = "pull"

	StatusRunning = "running"
	StatusSuccess = "success"
	StatusFailed  = "failed"

	stagingDir  = "staging"
	previousDir = "previous"

	keepDeploys  = 20
	buildTimeout = 20 * time.Minute
	healthWait   = 45 * time.Second
	minFreeBytes = 500 << 20
	logChunk     = 256 << 10
)

var (
	ErrBusy     = errors.New("a deploy of this app is already running")
	ErrNotFound = errors.New("deploy not found")
)

// InvalidError 是请求本身的问题（参数不对、当前状态不允许）。
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

func invalid(format string, args ...any) error { return InvalidError(fmt.Sprintf(format, args...)) }

type Options struct {
	Apps    *apps.Manager
	DB      *sql.DB
	AppsDir string
	DataDir string // 部署日志在 <DataDir>/logs/deploys，上传的临时文件在 <DataDir>/tmp
	Logger  *slog.Logger
	// AllowFileProtocol 只用于测试：默认只允许 https 和 ssh 仓库。
	AllowFileProtocol bool
}

type Request struct {
	AppID  string `json:"-"`
	Source string `json:"source"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Commit string `json:"commit"`
	// Force 丢弃服务器检出里已跟踪文件的改动。
	Force   bool   `json:"force"`
	Archive string `json:"-"` // 上传的 tar.gz，部署结束后删除
	UserID  int64  `json:"-"`
}

type Deploy struct {
	ID       int64      `json:"id"`
	AppID    string     `json:"app_id"`
	Source   string     `json:"source"`
	Repo     string     `json:"repo,omitempty"`
	Branch   string     `json:"branch,omitempty"`
	Commit   string     `json:"commit,omitempty"`
	Status   string     `json:"status"`
	Error    string     `json:"error,omitempty"`
	UserID   int64      `json:"user_id"`
	Created  time.Time  `json:"created_at"`
	Finished *time.Time `json:"finished_at,omitempty"`
}

type Deployer struct {
	opts Options

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu   sync.Mutex
	busy map[string]bool

	sourceMu sync.Mutex
	sources  map[string]cachedSource
}

func New(opts Options) *Deployer {
	d := &Deployer{opts: opts, busy: map[string]bool{}, sources: map[string]cachedSource{}}
	d.ctx, d.cancel = context.WithCancel(context.Background())
	return d
}

// Recover 处理上一次运行中断的部署。要在第一次加载 App 之前调用。
func (d *Deployer) Recover(ctx context.Context) error {
	if _, err := d.opts.DB.ExecContext(ctx, `UPDATE deploys SET status=?, error='interrupted by a restart', finished_at=? WHERE status=?`,
		StatusFailed, time.Now().Unix(), StatusRunning); err != nil {
		return err
	}
	os.RemoveAll(filepath.Join(d.opts.DataDir, "tmp"))
	entries, err := os.ReadDir(d.opts.AppsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		base := filepath.Join(d.opts.AppsDir, entry.Name())
		if !exists(filepath.Join(base, apps.CurrentDir)) && exists(filepath.Join(base, previousDir)) {
			if err := os.Rename(filepath.Join(base, previousDir), filepath.Join(base, apps.CurrentDir)); err != nil {
				return err
			}
			d.opts.Logger.Warn("restored the previous code after an interrupted deploy", "app", entry.Name())
		}
		if err := os.RemoveAll(filepath.Join(base, stagingDir)); err != nil {
			d.opts.Logger.Warn("remove staging", "app", entry.Name(), "error", err)
		}
	}
	return nil
}

// Busy 表示 App 有部署正在进行。
func (d *Deployer) Busy(appID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.busy[appID]
}

// Forget 删除 App 的全部部署记录和日志（App 被删除时）。
func (d *Deployer) Forget(ctx context.Context, appID string) error {
	d.forgetSource(appID)
	list, err := d.query(ctx, `WHERE app_id=?`, appID)
	if err != nil {
		return err
	}
	for _, v := range list {
		os.Remove(d.logPath(v.AppID, v.ID))
	}
	_, err = d.opts.DB.ExecContext(ctx, `DELETE FROM deploys WHERE app_id=?`, appID)
	return err
}

// Close 取消进行中的部署并等它们结束。
func (d *Deployer) Close() {
	d.cancel()
	d.wg.Wait()
}

// TempFile 建一个放上传包的临时文件。
func (d *Deployer) TempFile() (*os.File, error) {
	dir := filepath.Join(d.opts.DataDir, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.CreateTemp(dir, "upload-*.tar.gz")
}

// Start 检查请求并在后台开始部署，返回记录 ID。出错时 req.Archive 由调用方删除。
func (d *Deployer) Start(ctx context.Context, req Request) (int64, error) {
	if !manifest.ValidName(req.AppID) {
		return 0, invalid("invalid app name %q", req.AppID)
	}
	current := filepath.Join(d.opts.AppsDir, req.AppID, apps.CurrentDir)
	if exists(filepath.Join(d.opts.AppsDir, req.AppID, manifest.ExternalFileName)) {
		return 0, invalid("%s is an external app (%s); its files are managed by hand", req.AppID, manifest.ExternalFileName)
	}
	if info, err := os.Lstat(current); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return 0, invalid("%s is a symlink; replace it with a real directory before deploying", current)
	}
	switch req.Source {
	case SourceGit:
		if err := d.checkGitRequest(req); err != nil {
			return 0, err
		}
	case SourceUpload:
		if req.Archive == "" {
			return 0, invalid("upload needs an application/gzip body")
		}
		req.Repo, req.Branch, req.Commit = "", "", ""
	case SourcePull:
		if !isCheckout(current) {
			return 0, invalid("%s is not a git checkout; deploy it from git first", req.AppID)
		}
		req.Repo, req.Branch, req.Commit = "", "", ""
	default:
		return 0, invalid("source must be git, upload or pull")
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy[req.AppID] {
		return 0, ErrBusy
	}
	if d.ctx.Err() != nil {
		return 0, errors.New("shutting down")
	}
	res, err := d.opts.DB.ExecContext(ctx, `INSERT INTO deploys(app_id, source, repo, branch, commit_hash, status, user_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, req.AppID, req.Source, redact(req.Repo), req.Branch, req.Commit, StatusRunning, req.UserID, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	log, err := d.createLog(req.AppID, id)
	if err != nil {
		d.finish(req.AppID, id, err)
		return 0, err
	}
	d.busy[req.AppID] = true
	d.wg.Go(func() {
		defer log.Close()
		defer func() {
			d.mu.Lock()
			delete(d.busy, req.AppID)
			d.mu.Unlock()
		}()
		if req.Archive != "" {
			defer os.Remove(req.Archive)
		}
		err := d.run(d.ctx, id, req, log)
		if err != nil {
			log.step("failed: %v", err)
		} else {
			log.step("done")
		}
		d.finish(req.AppID, id, err)
	})
	return id, nil
}

func (d *Deployer) finish(appID string, id int64, failure error) {
	d.forgetSource(appID)
	status, message := StatusSuccess, ""
	if failure != nil {
		status, message = StatusFailed, redact(failure.Error())
		d.opts.Logger.Warn("deploy failed", "app", appID, "deploy", id, "error", message)
	}
	ctx := context.Background()
	if _, err := d.opts.DB.ExecContext(ctx, `UPDATE deploys SET status=?, error=?, finished_at=? WHERE id=?`, status, message, time.Now().Unix(), id); err != nil {
		d.opts.Logger.Error("record deploy", "error", err)
	}
	old, err := d.query(ctx, `WHERE app_id=? ORDER BY id DESC LIMIT -1 OFFSET ?`, appID, keepDeploys)
	if err != nil {
		d.opts.Logger.Error("list old deploys", "error", err)
		return
	}
	for _, o := range old {
		os.Remove(d.logPath(o.AppID, o.ID))
		d.opts.DB.ExecContext(ctx, `DELETE FROM deploys WHERE id=?`, o.ID)
	}
}

// run 执行一次部署。交换目录之前失败时，current 不受任何影响。
func (d *Deployer) run(ctx context.Context, id int64, req Request, log *deployLog) error {
	base := filepath.Join(d.opts.AppsDir, req.AppID)
	current := filepath.Join(base, apps.CurrentDir)
	staging := filepath.Join(base, stagingDir)
	previous := filepath.Join(base, previousDir)
	fresh := !exists(current)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	// 新装失败时不留下空目录。
	defer os.Remove(base)
	for _, dir := range []string{staging, previous} {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	defer os.RemoveAll(staging)
	if free, err := freeBytes(base); err == nil && free < minFreeBytes {
		return fmt.Errorf("only %d MiB free on the disk; at least %d MiB are required", free>>20, minFreeBytes>>20)
	}

	switch req.Source {
	case SourceUpload:
		log.step("extracting the upload")
		if err := extract(req.Archive, staging); err != nil {
			return err
		}
	default:
		if err := d.prepareGit(ctx, id, req, current, staging, log); err != nil {
			return err
		}
	}

	mf, err := manifest.Load(staging, req.AppID)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s not found at the root of the project", manifest.FileName)
	}
	if err != nil {
		return err
	}
	if err := d.opts.Apps.CheckHosts(req.AppID, mf); err != nil {
		return err
	}
	if mf.Build != "" {
		log.step("build: %s", mf.Build)
		if err := build(ctx, staging, req.AppID, mf.Build, log); err != nil {
			return fmt.Errorf("build failed: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	log.step("switching to the new code")
	err = d.opts.Apps.Replace(ctx, req.AppID, func() error {
		if !fresh {
			if err := os.Rename(current, previous); err != nil {
				return err
			}
		}
		if err := os.Rename(staging, current); err != nil {
			if !fresh {
				os.Rename(previous, current)
			}
			return err
		}
		return nil
	})
	if err == nil && mf.HasBackend() {
		log.step("waiting for the app to become healthy")
		err = d.waitHealthy(ctx, req.AppID)
	}
	if ctx.Err() != nil {
		// core 正在退出：保留现状，不在这时再启停进程。
		return errors.New("interrupted")
	}
	if err == nil {
		if err := os.RemoveAll(previous); err != nil {
			log.step("warning: could not remove the previous code: %v", err)
		}
		return nil
	}

	log.step("%v; rolling back", err)
	if lines, e := applog.Tail(d.opts.Apps.LogPath(req.AppID), 30); e == nil && len(lines) > 0 {
		fmt.Fprintf(log, "---- app log ----\n%s\n-----------------\n", strings.Join(lines, "\n"))
	}
	rollback := d.opts.Apps.Replace(context.WithoutCancel(ctx), req.AppID, func() error {
		if err := os.Rename(current, staging); err != nil {
			return err
		}
		if fresh {
			return nil
		}
		return os.Rename(previous, current)
	})
	if rollback != nil && !fresh {
		return fmt.Errorf("%w; rollback also failed: %v", err, rollback)
	}
	return err
}

// waitHealthy 等 App 进程通过健康检查；第一次异常退出就算失败。
func (d *Deployer) waitHealthy(ctx context.Context, appID string) error {
	ctx, cancel := context.WithTimeout(ctx, healthWait)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		switch st := d.opts.Apps.Status(appID); st.State {
		case supervisor.StateRunning:
			return nil
		case supervisor.StateBackoff, supervisor.StateFailed, supervisor.StateStopped:
			return fmt.Errorf("the app did not start (%s)", st.LastExit)
		}
		select {
		case <-ctx.Done():
			return errors.New("the app did not become healthy in time")
		case <-ticker.C:
		}
	}
}

// build 执行 moe.yaml 的 build。环境变量和 App 进程一样走白名单，另外带上代理设置。
func build(ctx context.Context, dir, appID, command string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	env := supervisor.BaseEnv()
	for _, name := range []string{"http_proxy", "https_proxy", "no_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	cmd := processGroup(ctx, dir, "/bin/sh", "-c", supervisor.NormalizeCommand(dir, command))
	cmd.Env = append(env, "MOE_APP_ID="+appID, "CI=true")
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// processGroup 建一个取消时结束整个进程组的命令。
func processGroup(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	// 子进程留下后台进程占着输出时，不要一直等。
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// ---- 记录和日志 ----

func (d *Deployer) query(ctx context.Context, where string, args ...any) ([]Deploy, error) {
	rows, err := d.opts.DB.QueryContext(ctx, `SELECT id, app_id, source, repo, branch, commit_hash, status, error, user_id, created_at, finished_at FROM deploys `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Deploy{}
	for rows.Next() {
		var v Deploy
		var created int64
		var finished sql.NullInt64
		if err := rows.Scan(&v.ID, &v.AppID, &v.Source, &v.Repo, &v.Branch, &v.Commit, &v.Status, &v.Error, &v.UserID, &created, &finished); err != nil {
			return nil, err
		}
		v.Created = time.Unix(created, 0)
		if finished.Valid {
			t := time.Unix(finished.Int64, 0)
			v.Finished = &t
		}
		list = append(list, v)
	}
	return list, rows.Err()
}

func (d *Deployer) Get(ctx context.Context, id int64) (Deploy, error) {
	list, err := d.query(ctx, `WHERE id=?`, id)
	if err != nil {
		return Deploy{}, err
	}
	if len(list) == 0 {
		return Deploy{}, ErrNotFound
	}
	return list[0], nil
}

// List 返回 App 最近的部署，新的在前。
func (d *Deployer) List(ctx context.Context, appID string) ([]Deploy, error) {
	return d.query(ctx, `WHERE app_id=? ORDER BY id DESC LIMIT ?`, appID, keepDeploys)
}

func (d *Deployer) logPath(appID string, id int64) string {
	return filepath.Join(d.opts.DataDir, "logs", "deploys", fmt.Sprintf("%s-%d.log", appID, id))
}

// ReadLog 返回部署日志从 offset 开始的一段（不切断字符）和下一次的 offset。
func (d *Deployer) ReadLog(v Deploy, offset int64) (string, int64, error) {
	f, err := os.Open(d.logPath(v.AppID, v.ID))
	if errors.Is(err, os.ErrNotExist) {
		return "", offset, nil
	}
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	buf := make([]byte, logChunk)
	n, err := f.ReadAt(buf, max(offset, 0))
	if err != nil && err != io.EOF {
		return "", 0, err
	}
	buf = buf[:n]
	for cut := 0; cut < utf8.UTFMax && len(buf) > 0; cut++ {
		if r, size := utf8.DecodeLastRune(buf); r != utf8.RuneError || size != 1 {
			break
		}
		buf = buf[:len(buf)-1]
	}
	return string(buf), max(offset, 0) + int64(len(buf)), nil
}

type deployLog struct {
	mu   sync.Mutex
	file *os.File
}

func (d *Deployer) createLog(appID string, id int64) (*deployLog, error) {
	path := d.logPath(appID, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &deployLog{file: f}, nil
}

func (l *deployLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Write(p)
}

// step 写一行平台自己的进度。
func (l *deployLog) step(format string, args ...any) {
	fmt.Fprintf(l, "==> %s\n", redact(fmt.Sprintf(format, args...)))
}

func (l *deployLog) Close() error { return l.file.Close() }

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func freeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}
