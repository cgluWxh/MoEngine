package deploy

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/apps"
	"moengine/core/internal/ports"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

const server = `
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
VERSION = "%s"
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        data = VERSION.encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
ThreadingHTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
`

const backendYAML = "name: api\nrun: exec python3 app.py\n"

type env struct {
	t       *testing.T
	root    string
	apps    *apps.Manager
	deploys *Deployer
}

func newEnv(t *testing.T) *env {
	root := t.TempDir()
	db, err := store.Open(filepath.Join(root, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	allocator, err := ports.New(db, 42000, 42999, nil)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	origin, _ := url.Parse("http://app.test.local")
	manager := apps.New(apps.Options{
		AppsDir: filepath.Join(root, "apps"), DataDir: root, LogDir: filepath.Join(root, "logs"),
		PublicOrigin: origin, PlatformHost: "app.test.local", AppSuffix: "test.local", Logger: logger,
	}, allocator, supervisor.New("deploy-test-"+t.Name()))
	t.Cleanup(manager.Shutdown)
	d := New(Options{Apps: manager, DB: db.DB(), AppsDir: filepath.Join(root, "apps"), DataDir: root, Logger: logger, AllowFileProtocol: true})
	t.Cleanup(d.Close)
	return &env{t: t, root: root, apps: manager, deploys: d}
}

func (e *env) app(id string, parts ...string) string {
	return filepath.Join(append([]string{e.root, "apps", id}, parts...)...)
}

// deploy 执行一次部署并等它结束。
func (e *env) deploy(req Request) (Deploy, string) {
	e.t.Helper()
	id, err := e.deploys.Start(context.Background(), req)
	if err != nil {
		e.t.Fatalf("start %+v: %v", req, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		v, err := e.deploys.Get(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		if v.Status != StatusRunning {
			log, _, err := e.deploys.ReadLog(v, 0)
			if err != nil {
				e.t.Fatal(err)
			}
			return v, log
		}
		if time.Now().After(deadline) {
			e.t.Fatal("deploy did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) ok(req Request) Deploy {
	e.t.Helper()
	v, log := e.deploy(req)
	if v.Status != StatusSuccess {
		e.t.Fatalf("deploy failed: %s\n%s", v.Error, log)
	}
	return v
}

func (e *env) fails(req Request, want string) string {
	e.t.Helper()
	v, log := e.deploy(req)
	if v.Status != StatusFailed || !strings.Contains(v.Error, want) {
		e.t.Fatalf("status %s, error %q, want failure containing %q\n%s", v.Status, v.Error, want, log)
	}
	return log
}

func (e *env) file(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(data)
}

// served 返回 App 后端现在的回应。
func (e *env) served(id string) string {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if addr, ok := e.apps.Backend(id); ok {
			res, err := http.Get("http://" + addr + "/")
			if err == nil {
				defer res.Body.Close()
				body, _ := io.ReadAll(res.Body)
				return string(body)
			}
		}
		if time.Now().After(deadline) {
			return "<not running>"
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo 是一个裸仓库和它的工作副本。
type repo struct {
	t          *testing.T
	bare, work string
}

func newRepo(t *testing.T) repo {
	r := repo{t: t, bare: t.TempDir(), work: t.TempDir()}
	git(t, r.bare, "init", "--bare", "-b", "main")
	git(t, r.work, "init", "-b", "main")
	git(t, r.work, "remote", "add", "origin", r.bare)
	return r
}

// push 提交 files 并推送，返回部署这个 commit 的请求。
func (r repo) push(app string, files map[string]string) Request {
	write(r.t, r.work, files)
	git(r.t, r.work, "add", "-A")
	git(r.t, r.work, "commit", "-m", "change")
	git(r.t, r.work, "push", "origin", "main")
	return Request{AppID: app, Source: SourceGit, Repo: r.bare, Branch: "main", Commit: git(r.t, r.work, "rev-parse", "HEAD")}
}

func TestGitDeployAndPull(t *testing.T) {
	e, r := newEnv(t), newRepo(t)
	first := r.push("site", map[string]string{
		"moe.yaml": "name: site\nstatic: dist\nbuild: mkdir -p dist && cp page.txt dist/index.html\n",
		"page.txt": "one", ".gitignore": "dist/\nnode_modules/\n",
	})
	e.ok(first)
	if got := e.file(e.app("site", "current", "dist", "index.html")); got != "one" {
		t.Fatalf("page = %q", got)
	}
	if a := e.apps.Get("site"); a == nil || a.Manifest == nil {
		t.Fatal("app not loaded after deploy")
	}
	// 依赖硬链接过去，其他文件是副本。
	write(t, e.app("site", "current"), map[string]string{"node_modules/dep/index.js": "dep", "local.txt": "untracked"})
	dep := e.app("site", "current", "node_modules", "dep", "index.js")
	before, _ := os.Stat(dep)

	second := r.push("site", map[string]string{"page.txt": "two"})
	v := e.ok(second)
	if v.Commit != second.Commit || e.file(e.app("site", "current", "dist", "index.html")) != "two" {
		t.Fatalf("second deploy: %+v", v)
	}
	after, _ := os.Stat(dep)
	if !os.SameFile(before, after) {
		t.Error("node_modules should be hard-linked")
	}
	if e.file(e.app("site", "current", "local.txt")) != "untracked" {
		t.Error("untracked files should be kept")
	}
	for _, dir := range []string{"staging", "previous"} {
		if exists(e.app("site", dir)) {
			t.Errorf("%s left behind", dir)
		}
	}

	third := r.push("site", map[string]string{"page.txt": "three"})
	v = e.ok(Request{AppID: "site", Source: SourcePull})
	if v.Commit != third.Commit || e.file(e.app("site", "current", "dist", "index.html")) != "three" {
		t.Fatalf("pull: %+v", v)
	}
	if info := e.deploys.Source(context.Background(), "site", true); info.Type != SourceGit || info.Commit != third.Commit || info.Branch != "main" {
		t.Errorf("source = %+v", info)
	}

	// 构建失败：当前版本不变，改写过的依赖也不影响当前目录。
	bad := r.push("site", map[string]string{"moe.yaml": "name: site\nstatic: dist\nbuild: rm node_modules/dep/index.js && echo new > node_modules/dep/index.js && echo boom && false\n"})
	if log := e.fails(bad, "build failed"); !strings.Contains(log, "boom") {
		t.Errorf("log: %s", log)
	}
	if e.file(dep) != "dep" || e.file(e.app("site", "current", "dist", "index.html")) != "three" || exists(e.app("site", "staging")) {
		t.Error("a failed build must not touch the current code")
	}

	// 服务器上改过已跟踪文件时拒绝，force 才丢弃。
	good := r.push("site", map[string]string{"moe.yaml": "name: site\nstatic: dist\nbuild: mkdir -p dist && cp page.txt dist/index.html\n", "page.txt": "four"})
	write(t, e.app("site", "current"), map[string]string{"page.txt": "edited on the server"})
	e.fails(good, "local changes")
	good.Force = true
	e.ok(good)
	if got := e.file(e.app("site", "current", "dist", "index.html")); got != "four" {
		t.Errorf("after force: %q", got)
	}

	// 服务器上有远端没有的提交时，pull 不覆盖。
	git(t, e.app("site", "current"), "commit", "--allow-empty", "-m", "local only")
	e.fails(Request{AppID: "site", Source: SourcePull}, "fast-forward")
}

func TestBackendRollback(t *testing.T) {
	e, r := newEnv(t), newRepo(t)
	e.ok(r.push("api", map[string]string{"moe.yaml": backendYAML, "app.py": strings.Replace(server, "%s", "v1", 1)}))
	if got := e.served("api"); got != "v1" {
		t.Fatalf("served %q", got)
	}

	log := e.fails(r.push("api", map[string]string{"app.py": "raise SystemExit('broken on start')\n"}), "did not start")
	if !strings.Contains(log, "broken on start") || !strings.Contains(log, "rolling back") {
		t.Errorf("log: %s", log)
	}
	if got := e.served("api"); got != "v1" {
		t.Fatalf("after rollback served %q", got)
	}

	// manifest 一样的更新也要重启进程。
	e.ok(r.push("api", map[string]string{"app.py": strings.Replace(server, "%s", "v2", 1)}))
	if got := e.served("api"); got != "v2" {
		t.Fatalf("served %q", got)
	}

	// 名字不对、hostname 冲突在停旧进程之前就失败。
	e.fails(r.push("api", map[string]string{"moe.yaml": "name: other\n"}), "does not match")
	if got := e.served("api"); got != "v2" {
		t.Fatalf("served %q", got)
	}

	// 新装失败时不留下目录。
	other := newRepo(t)
	e.fails(other.push("broken", map[string]string{"moe.yaml": "name: broken\nrun: exit 1\n"}), "did not start")
	if exists(e.app("broken")) || e.apps.Get("broken") != nil {
		t.Error("a failed install should leave nothing behind")
	}
	e.fails(other.push("thief", map[string]string{"moe.yaml": "name: thief\nhosts: [api]\n"}), "already used")
}

type entry struct {
	name, body, link string
	typ              byte
}

func (e *env) upload(app string, entries []entry) Request {
	e.t.Helper()
	file, err := e.deploys.TempFile()
	if err != nil {
		e.t.Fatal(err)
	}
	defer file.Close()
	zipped := gzip.NewWriter(file)
	w := tar.NewWriter(zipped)
	for _, item := range entries {
		header := &tar.Header{Name: item.name, Mode: 0o644, Size: int64(len(item.body)), Typeflag: tar.TypeReg, Linkname: item.link}
		if item.typ != 0 {
			header.Typeflag, header.Size = item.typ, 0
		}
		if err := w.WriteHeader(header); err != nil {
			e.t.Fatal(err)
		}
		if header.Size > 0 {
			w.Write([]byte(item.body))
		}
	}
	w.Close()
	zipped.Close()
	return Request{AppID: app, Source: SourceUpload, Archive: file.Name()}
}

func TestUpload(t *testing.T) {
	e := newEnv(t)
	manifest := entry{name: "moe.yaml", body: "name: up\nstatic: dist\n"}
	e.ok(e.upload("up", []entry{manifest, {name: "./dist/index.html", body: "hello"}, {name: "dist/alias.html", typ: tar.TypeSymlink, link: "index.html"}}))
	if e.file(e.app("up", "current", "dist", "alias.html")) != "hello" {
		t.Fatal("upload not installed")
	}
	if info := e.deploys.Source(context.Background(), "up", true); info.Type != SourceUpload {
		t.Errorf("source = %+v", info)
	}
	outside := filepath.Join(e.root, "outside")
	for name, bad := range map[string][]entry{
		"parent path":      {{name: "../escape", body: "x"}},
		"absolute path":    {{name: outside, body: "x"}},
		"absolute link":    {{name: "l", typ: tar.TypeSymlink, link: "/etc/passwd"}},
		"escaping link":    {{name: "l", typ: tar.TypeSymlink, link: "../.."}},
		"chained link":     {{name: "m", typ: tar.TypeSymlink, link: "."}, {name: "n", typ: tar.TypeSymlink, link: "m/.."}},
		"through a link":   {{name: "m", typ: tar.TypeSymlink, link: "."}, {name: "m/l", typ: tar.TypeSymlink, link: ".."}},
		"hard link":        {{name: "h", typ: tar.TypeLink, link: "moe.yaml"}},
		"device":           {{name: "d", typ: tar.TypeChar}},
		"file over a link": {{name: "f", body: "x"}, {name: "f", typ: tar.TypeSymlink, link: "moe.yaml"}},
	} {
		v, log := e.deploy(e.upload("up", append([]entry{manifest}, bad...)))
		if v.Status != StatusFailed {
			t.Errorf("%s: accepted\n%s", name, log)
		}
	}
	if exists(outside) || exists(e.app("up", "escape")) || e.file(e.app("up", "current", "dist", "index.html")) != "hello" {
		t.Error("a rejected upload changed something")
	}

	old := maxExtractBytes
	maxExtractBytes = 10
	defer func() { maxExtractBytes = old }()
	e.fails(e.upload("up", []entry{manifest}), "larger than")
}

func TestRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	commit := strings.Repeat("a", 40)
	d := e.deploys
	d.opts.AllowFileProtocol = false
	for _, repo := range []string{"/tmp/repo", "file:///tmp/repo", "ext::sh -c id", "--upload-pack=id", "http://example.com/x.git"} {
		if _, err := d.Start(ctx, Request{AppID: "a", Source: SourceGit, Repo: repo, Branch: "main", Commit: commit}); err == nil {
			t.Errorf("repo %q accepted", repo)
		}
	}
	for _, req := range []Request{
		{AppID: "a", Source: SourceGit, Repo: "git@github.com:u/r.git", Branch: "-x", Commit: commit},
		{AppID: "a", Source: SourceGit, Repo: "git@github.com:u/r.git", Branch: "main", Commit: "HEAD"},
		{AppID: "../a", Source: SourceUpload, Archive: "x"},
		{AppID: "a", Source: SourcePull},
		{AppID: "a", Source: "other"},
	} {
		if _, err := d.Start(ctx, req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
	// 外部应用的文件自己管，不能部署。
	write(t, e.app("ext"), map[string]string{"moe_external.yaml": "port: 9\naccess: public\n"})
	if _, err := d.Start(ctx, Request{AppID: "ext", Source: SourceUpload, Archive: "x"}); err == nil || !strings.Contains(err.Error(), "external") {
		t.Errorf("deploying an external app: %v", err)
	}
	// current 是软链接。
	os.MkdirAll(e.app("linked"), 0o755)
	if err := os.Symlink(t.TempDir(), e.app("linked", "current")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Start(ctx, Request{AppID: "linked", Source: SourceUpload, Archive: "x"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("symlinked current: %v", err)
	}
}

func TestBusyAndRecover(t *testing.T) {
	e := newEnv(t)
	slow := e.upload("slow", []entry{{name: "moe.yaml", body: "name: slow\nbuild: sleep 30\n"}})
	id, err := e.deploys.Start(context.Background(), slow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.deploys.Start(context.Background(), e.upload("slow", nil)); err != ErrBusy {
		t.Errorf("second deploy: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	e.deploys.Close() // 取消构建
	v, err := e.deploys.Get(context.Background(), id)
	if err != nil || v.Status != StatusFailed || v.Finished == nil {
		t.Errorf("after close: %+v %v", v, err)
	}

	write(t, e.app("half", "previous"), map[string]string{"moe.yaml": "name: half\n"})
	write(t, e.app("half", "staging"), map[string]string{"x": "x"})
	if err := e.deploys.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !exists(e.app("half", "current", "moe.yaml")) || exists(e.app("half", "previous")) || exists(e.app("half", "staging")) {
		t.Error("recover did not restore the previous code")
	}
}

func TestSameRepo(t *testing.T) {
	for _, other := range []string{"https://github.com/u/r", "https://github.com/u/r.git", "ssh://git@github.com/u/r.git", "git@GitHub.com:u/r"} {
		if !sameRepo("git@github.com:u/r.git", other) {
			t.Errorf("%s should be the same repository", other)
		}
	}
	for _, other := range []string{"git@github.com:u/r2.git", "git@gitlab.com:u/r.git", "/u/r"} {
		if sameRepo("git@github.com:u/r.git", other) {
			t.Errorf("%s should differ", other)
		}
	}
	if got := redact("fatal: https://user:tok@github.com/u/r.git"); got != "fatal: https://github.com/u/r.git" {
		t.Errorf("redact = %q", got)
	}
}
