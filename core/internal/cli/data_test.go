//go:build !windows

package cli_test

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"moengine/core/internal/cli"
)

func TestDataCommands(t *testing.T) {
	origin, core := startPlatform(t)
	ctx := context.Background()
	for name, admin := range map[string]bool{"boss": true, "ann": false, "bob": false} {
		_, err := core.Auth.CreateUser(ctx, name, "password-123", admin)
		must(t, err)
	}
	ann, annOut := login(t, core, origin, "ann")
	bob, bobOut := login(t, core, origin, "bob")
	boss, bossOut := login(t, core, origin, "boss")
	must(t, ann.Deploy(ctx, cli.DeployOptions{Dir: project(t, "annsite", "access: login\n"), Upload: true, Yes: true}))
	annOut.take()

	// ---- KV：app 作用域，以及任意用户的 user 作用域 ----
	must(t, ann.KVSet(ctx, "annsite", cli.DataScope{}, "config/theme", `{"dark":true}`))
	must(t, ann.KVSet(ctx, "annsite", cli.DataScope{User: "bob"}, "draft", `"hello"`))
	annOut.take()
	must(t, ann.KVGet(ctx, "annsite", cli.DataScope{}, "config/theme"))
	if got := annOut.take(); !strings.Contains(got, `"dark": true`) {
		t.Errorf("kv get: %s", got)
	}
	must(t, ann.KVGet(ctx, "annsite", cli.DataScope{User: "bob"}, "draft"))
	if got := annOut.take(); !strings.Contains(got, `"hello"`) {
		t.Errorf("kv get user scope: %s", got)
	}
	must(t, ann.KVList(ctx, "annsite", cli.DataScope{}, "", true))
	if got := annOut.take(); !strings.Contains(got, "config/theme") || strings.Contains(got, "draft") {
		t.Errorf("kv ls app scope: %s", got)
	}
	if err := ann.KVGet(ctx, "annsite", cli.DataScope{Scope: "user"}, "draft"); err == nil || !strings.Contains(err.Error(), "--user") {
		t.Errorf("user scope without a user: %v", err)
	}
	if err := ann.KVSet(ctx, "annsite", cli.DataScope{}, "bad", `not json`); err == nil {
		t.Error("invalid JSON accepted")
	}
	must(t, ann.KVDelete(ctx, "annsite", cli.DataScope{User: "bob"}, "draft"))
	if err := ann.KVGet(ctx, "annsite", cli.DataScope{User: "bob"}, "draft"); err == nil {
		t.Error("deleted key still readable")
	}

	// ---- Files ----
	upload := filepath.Join(t.TempDir(), "note.txt")
	must(t, os.WriteFile(upload, []byte("file body"), 0o644))
	must(t, ann.FilesPut(ctx, "annsite", cli.DataScope{}, upload, ""))
	annOut.take()
	must(t, ann.FilesList(ctx, "annsite", cli.DataScope{}))
	listing := annOut.take()
	fields := strings.Fields(strings.Split(strings.TrimSpace(listing), "\n")[1])
	if len(fields) < 2 || fields[1] != "note.txt" {
		t.Fatalf("files ls: %s", listing)
	}
	saved := filepath.Join(t.TempDir(), "saved.txt")
	must(t, ann.FilesGet(ctx, "annsite", fields[0], saved))
	if data, _ := os.ReadFile(saved); string(data) != "file body" {
		t.Errorf("downloaded: %q", data)
	}
	if err := ann.FilesGet(ctx, "annsite", fields[0], saved); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("overwrite: %v", err)
	}
	must(t, ann.FilesDelete(ctx, "annsite", fields[0]))

	// ---- DATA_DIR 里的 SQLite：App 开着它的时候也能读写 ----
	app := core.Apps.Get("annsite")
	must(t, os.MkdirAll(app.DataDir, 0o700))
	appDB, err := sql.Open("sqlite", "file:"+filepath.Join(app.DataDir, "app.sqlite")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	must(t, err)
	defer appDB.Close()
	_, err = appDB.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT, blob BLOB); INSERT INTO notes(body) VALUES ('one'), ('two')`)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(app.DataDir, "plain.txt"), []byte("hi"), 0o644))

	must(t, ann.DataList(ctx, "annsite"))
	if got := annOut.take(); !strings.Contains(got, "app.sqlite") || !strings.Contains(got, "plain.txt") || !strings.Contains(got, "sqlite") {
		t.Errorf("data ls: %s", got)
	}
	must(t, ann.SQL(ctx, "annsite", "", "SELECT id, body FROM notes ORDER BY id", false, 0, false))
	if got := annOut.take(); !strings.Contains(got, "one") || !strings.Contains(got, "two") || !strings.Contains(got, "（2 行）") {
		t.Errorf("sql select: %s", got)
	}
	must(t, ann.SQL(ctx, "annsite", "app.sqlite", "SELECT body FROM notes", false, 1, false))
	if got := annOut.take(); !strings.Contains(got, "截断") {
		t.Errorf("sql limit: %s", got)
	}
	for _, bad := range []string{
		"INSERT INTO notes(body) VALUES ('x')",
		"DELETE FROM notes",
		"PRAGMA query_only = 0",
		"ATTACH DATABASE '/etc/passwd' AS x",
		"SELECT 1; DROP TABLE notes",
		"",
	} {
		if err := ann.SQL(ctx, "annsite", "", bad, false, 0, false); err == nil {
			t.Errorf("read-only accepted %q", bad)
		}
	}
	for _, bad := range []string{"ATTACH DATABASE '/tmp/x' AS x", "VACUUM INTO '/tmp/x'", "SELECT 1; DROP TABLE notes"} {
		if err := ann.SQL(ctx, "annsite", "", bad, true, 0, false); err == nil {
			t.Errorf("write mode accepted %q", bad)
		}
	}
	var count int
	must(t, appDB.QueryRow("SELECT COUNT(*) FROM notes").Scan(&count))
	if count != 2 {
		t.Fatalf("read-only SQL changed the data: %d rows", count)
	}
	annOut.take()
	must(t, ann.SQL(ctx, "annsite", "", "INSERT INTO notes(body) VALUES ('three')", true, 0, false))
	if got := annOut.take(); !strings.Contains(got, "1 行受影响") {
		t.Errorf("sql write: %s", got)
	}
	must(t, appDB.QueryRow("SELECT COUNT(*) FROM notes").Scan(&count)) // App 自己的连接看得到
	if count != 3 {
		t.Errorf("rows after write: %d", count)
	}
	must(t, ann.SQL(ctx, "annsite", "", "INSERT INTO notes(body) VALUES ('four') RETURNING id", true, 0, true))
	if got := annOut.take(); !strings.Contains(got, `"columns":["id"]`) {
		t.Errorf("sql returning (json): %s", got)
	}

	// 下载：SQLite 是一份能直接打开的快照；别的文件原样。
	snapshot := filepath.Join(t.TempDir(), "snap.sqlite")
	must(t, ann.DataPull(ctx, "annsite", "app.sqlite", snapshot, false))
	if got := annOut.take(); !strings.Contains(got, "SQLite 快照") {
		t.Errorf("pull: %s", got)
	}
	snap, err := sql.Open("sqlite", "file:"+snapshot)
	must(t, err)
	must(t, snap.QueryRow("SELECT COUNT(*) FROM notes").Scan(&count))
	snap.Close()
	if count != 4 {
		t.Errorf("snapshot rows: %d", count)
	}
	plain := filepath.Join(t.TempDir(), "plain.txt")
	must(t, ann.DataPull(ctx, "annsite", "plain.txt", plain, false))
	if data, _ := os.ReadFile(plain); string(data) != "hi" {
		t.Errorf("plain pull: %q", data)
	}
	for _, path := range []string{"../core.sqlite", "/etc/passwd", "../../config.json", "missing.db"} {
		if err := ann.DataPull(ctx, "annsite", path, filepath.Join(t.TempDir(), "x"), false); err == nil {
			t.Errorf("pulled %q", path)
		}
	}
	// 符号链接不能指到 DATA_DIR 外面。
	outside := filepath.Join(t.TempDir(), "secret.txt")
	must(t, os.WriteFile(outside, []byte("secret"), 0o644))
	must(t, os.Symlink(outside, filepath.Join(app.DataDir, "link.txt")))
	if err := ann.DataPull(ctx, "annsite", "link.txt", filepath.Join(t.TempDir(), "x"), false); err == nil {
		t.Error("pulled through a symlink")
	}

	// ---- 别人（bob）什么都看不到；管理员可以 ----
	for name, err := range map[string]error{
		"kv":    bob.KVList(ctx, "annsite", cli.DataScope{}, "", false),
		"files": bob.FilesList(ctx, "annsite", cli.DataScope{}),
		"data":  bob.DataList(ctx, "annsite"),
		"sql":   bob.SQL(ctx, "annsite", "", "SELECT 1", false, 0, false),
		"curl":  bob.Curl(ctx, "annsite", cli.CurlOptions{Path: "/"}),
	} {
		if err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Errorf("bob %s: %v", name, err)
		}
	}
	bobOut.take()
	must(t, boss.DataList(ctx, "annsite"))
	must(t, boss.KVList(ctx, "annsite", cli.DataScope{}, "", false))
	if got := bossOut.take(); !strings.Contains(got, "app.sqlite") || !strings.Contains(got, "config/theme") {
		t.Errorf("admin: %s", got)
	}
}

// 后端读到的 X-Moe-Role 是 owner：moe curl 就是以 owner 的身份请求 App 自己的接口。
func TestCurl(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	origin, core := startPlatform(t)
	ctx := context.Background()
	for name, admin := range map[string]bool{"ann": false, "bob": false} {
		_, err := core.Auth.CreateUser(ctx, name, "password-123", admin)
		must(t, err)
	}
	ann, annOut := login(t, core, origin, "ann")
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"moe.yaml": "name: echo\naccess: private\nrun: python3 -u backend.py\nhealth: /healthz\n",
		"backend.py": `import json, os
from http.server import BaseHTTPRequestHandler, HTTPServer

class H(BaseHTTPRequestHandler):
    def reply(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n).decode() if n else ""
        out = json.dumps({"method": self.command, "path": self.path, "role": self.headers.get("X-Moe-Role"),
                          "user": self.headers.get("X-Moe-User-Name"), "body": body, "x": self.headers.get("X-Test")})
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(out.encode())
    do_GET = do_POST = do_PUT = reply
    def log_message(self, *a): pass

HTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
`,
	})
	must(t, ann.Deploy(ctx, cli.DeployOptions{Dir: dir, Upload: true, Yes: true}))
	annOut.take()

	// App 的域名在测试里解析不了：把所有连接接到本机的平台上。
	addr := strings.TrimPrefix(origin, "http://")
	ann.SetTransport(&http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}})
	must(t, ann.Curl(ctx, "echo", cli.CurlOptions{Path: "/hello?a=1", Headers: []string{"X-Test: yes"}}))
	got := annOut.take()
	for _, want := range []string{`"role": "owner"`, `"user": "ann"`, `"path": "/hello?a=1"`, `"x": "yes"`, `"method": "GET"`} {
		if !strings.Contains(got, want) {
			t.Errorf("curl GET: missing %s in %s", want, got)
		}
	}
	must(t, ann.Curl(ctx, "echo", cli.CurlOptions{Path: "/p", Method: "PUT", Body: strings.NewReader("data"), Include: true}))
	got = annOut.take()
	if !strings.Contains(got, "200") || !strings.Contains(got, `"body": "data"`) || !strings.Contains(got, `"method": "PUT"`) {
		t.Errorf("curl PUT: %s", got)
	}
	if err := ann.Curl(ctx, "echo", cli.CurlOptions{Path: "api"}); err == nil {
		t.Error("a path without a leading slash was accepted")
	}
	if err := ann.Curl(ctx, "echo", cli.CurlOptions{Path: "/", Headers: []string{"Authorization: Bearer x"}}); err == nil {
		t.Error("Authorization override accepted")
	}
}
