//go:build !windows

package dev

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"moengine/core/internal/manifest"
)

const testApp = `
import json, os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
class H(BaseHTTPRequestHandler):
    def reply(self, value):
        data = json.dumps(value).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    def do_GET(self):
        self.reply({"role": self.headers.get("X-Moe-Role"), "cookie": self.headers.get("Cookie"), "greeting": os.environ.get("GREETING")})
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or "{}")
        self.reply({"reply": "got " + body.get("text", "")})
ThreadingHTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
`

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("moe.yaml", `name: demo
hosts: [d, demo.example.com]
run: exec python3 app.py
cron:
  - {name: tick, schedule: "0 3 * * *", path: /api/tick}
inbound:
  - {prefix: "d ", path: /api/in}
`)
	write("app.py", testApp)
	// .moe/env 模拟线上的 moe env。
	if err := os.MkdirAll(filepath.Join(dir, ".moe"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(".moe/env", "# 注释\nGREETING=hello world\n\n")

	port := freePort(t)
	out := &buffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Dir: dir, Port: port, User: "owner", Out: out}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Run: %v", err)
		}
		if t.Failed() {
			t.Log(out.String())
		}
	})

	base := "http://127.0.0.1:" + strconv.Itoa(port)
	host := "d.localhost:" + strconv.Itoa(port)
	do := func(method, path, host string, headers map[string]string) (int, string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader("{}"))
		req.Host = host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if status, _ := do("GET", "/api/x", host, nil); status == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("app did not start:\n" + out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}

	if _, body := do("GET", "/api/x", host, nil); !strings.Contains(body, `"greeting": "hello world"`) {
		t.Errorf(".moe/env not applied: %s", body)
	}
	for user, want := range map[string]int{"owner": 200, "alice": 200, "bob": 403, "guest": 401} {
		status, body := do("GET", "/api/x", host, map[string]string{userHeader: user})
		if status != want {
			t.Errorf("%s: status %d, want %d (%s)", user, status, want, body)
		}
		// 后端拿不到任何会话 cookie。
		if status == 200 && !strings.Contains(body, `"cookie": null`) {
			t.Errorf("%s: backend saw a cookie: %s", user, body)
		}
	}
	// 完整域名在本地加上 .localhost 后缀。
	if status, _ := do("GET", "/api/x", "demo.example.com.localhost", nil); status != 200 {
		t.Errorf("full domain host: status %d", status)
	}
	if status, _ := do("GET", "/api/x", "evil.example", nil); status != 403 {
		t.Errorf("non-local host: status %d", status)
	}
	// 写请求的 Origin 检查和线上一致。
	if status, _ := do("POST", "/api/w", host, map[string]string{"Origin": "http://evil.example"}); status != 403 {
		t.Errorf("cross-origin POST: status %d", status)
	}
	if status, _ := do("POST", "/api/w", host, map[string]string{userHeader: "alice"}); status != 200 {
		t.Errorf("POST with %s: status %d", userHeader, status)
	}
	if status, _ := do("POST", "/__dev/cron/run?ref=tick", host, nil); status != 403 {
		t.Errorf("control POST without header: status %d", status)
	}

	jobs, err := CronList(ctx, dir)
	if err != nil || len(jobs) != 1 || jobs[0].Name != "tick" {
		t.Fatalf("CronList = %+v, %v", jobs, err)
	}
	if status, ok, err := CronRun(ctx, dir, "/api/tick"); err != nil || !ok {
		t.Errorf("CronRun = %q, %v, %v", status, ok, err)
	}
	if path, reply, err := Inbound(ctx, dir, "", "d hi"); err != nil || path != "/api/in" || reply != "got hi" {
		t.Errorf("Inbound = %q, %q, %v", path, reply, err)
	}
	if _, _, err := Inbound(ctx, dir, "", "nothing"); err == nil {
		t.Error("unrouted inbound should fail")
	}
}

func TestMatch(t *testing.T) {
	declared := []manifest.Inbound{{Fallback: true, Path: "/f"}, {Prefix: "a ", Path: "/a"}, {Prefix: "a b ", Path: "/ab"}}
	for text, want := range map[string][2]string{"a x": {"/a", "x"}, "a b x": {"/ab", "x"}, "zzz": {"/f", "zzz"}} {
		got, rest, found := match(declared, text)
		data, _ := json.Marshal(got)
		if !found || got.Path != want[0] || rest != want[1] {
			t.Errorf("match(%q) = %s, %q, %v", text, data, rest, found)
		}
	}
}
