//go:build !windows

package cli_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const envApp = `
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        body = (os.environ.get("GREETING", "unset") + "|" + os.environ.get("PORT", "") + "|" + os.environ.get("DATA_DIR", "")).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a): pass
ThreadingHTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
`

func TestEnv(t *testing.T) {
	origin, core := startPlatform(t)
	ctx := context.Background()
	for name, admin := range map[string]bool{"boss": true, "ann": false, "bob": false} {
		_, err := core.Auth.CreateUser(ctx, name, "password-123", admin)
		must(t, err)
	}
	boss, _ := login(t, core, origin, "boss")
	ann, annOut := login(t, core, origin, "ann")
	bob, _ := login(t, core, origin, "bob")

	dir := t.TempDir()
	write(t, dir, map[string]string{"moe.yaml": "name: greeter\nrun: exec python3 app.py\n", "app.py": envApp})
	must(t, ann.Deploy(ctx, deployOptions(dir)))
	annOut.take()

	served := func() string {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			if addr, ok := core.Apps.Backend("greeter"); ok {
				if res, err := http.Get("http://" + addr + "/"); err == nil {
					defer res.Body.Close()
					body, _ := io.ReadAll(res.Body)
					return string(body)
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("greeter is not serving")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if got := served(); !strings.HasPrefix(got, "unset|") {
		t.Fatalf("before: %s", got)
	}

	// 设置后进程重启，新值生效；平台自己的变量不受影响。
	must(t, ann.EnvSet(ctx, "greeter", map[string]string{"GREETING": "hello world"}))
	if got := annOut.take(); !strings.Contains(got, "已重启") {
		t.Errorf("set output: %s", got)
	}
	got := served()
	if !strings.HasPrefix(got, "hello world|") || strings.Count(got, "|") != 2 || strings.HasSuffix(got, "|") {
		t.Errorf("after set: %s", got)
	}

	// 列表只有名字，值（密钥）读不出来。
	must(t, ann.EnvList(ctx, "greeter"))
	if list := annOut.take(); !strings.Contains(list, "GREETING") || strings.Contains(list, "hello") {
		t.Errorf("list: %s", list)
	}
	if _, body := call(t, ann, http.MethodGet, "/api/v1/admin/apps/greeter/env"); strings.Contains(body, "hello") {
		t.Errorf("the API returned a value: %s", body)
	}

	// 保留名、非法名、别人的 App、没有后端的 App、不存在的变量。
	for _, name := range []string{"PORT", "DATA_DIR", "MOE_INTERNAL_TOKEN", "1BAD", "a-b"} {
		if err := ann.EnvSet(ctx, "greeter", map[string]string{name: "x"}); err == nil {
			t.Errorf("env %s accepted", name)
		}
	}
	if err := bob.EnvSet(ctx, "greeter", map[string]string{"GREETING": "hacked"}); err == nil {
		t.Error("bob set ann's env")
	}
	if status, _ := call(t, bob, http.MethodGet, "/api/v1/admin/apps/greeter/env"); status != 404 {
		t.Errorf("bob lists ann's env: %d", status)
	}
	must(t, boss.Deploy(ctx, deployOptions(project(t, "plain", ""))))
	if err := boss.EnvSet(ctx, "plain", map[string]string{"A": "b"}); err == nil || !strings.Contains(err.Error(), "no backend") {
		t.Errorf("env on a static app: %v", err)
	}
	if err := ann.EnvRemove(ctx, "greeter", []string{"NOPE"}); err == nil {
		t.Error("removed a variable that does not exist")
	}

	// 删除后恢复，进程停止时设置只记下来、下次启动生效。
	must(t, ann.EnvRemove(ctx, "greeter", []string{"GREETING"}))
	if got := served(); !strings.HasPrefix(got, "unset|") {
		t.Errorf("after rm: %s", got)
	}
	must(t, ann.Action(ctx, "greeter", "stop"))
	annOut.take()
	must(t, ann.EnvSet(ctx, "greeter", map[string]string{"GREETING": "later"}))
	if got := annOut.take(); !strings.Contains(got, "下次启动时生效") {
		t.Errorf("env while stopped: %s", got)
	}
	must(t, ann.Action(ctx, "greeter", "start"))
	if got := served(); !strings.HasPrefix(got, "later|") {
		t.Errorf("after start: %s", got)
	}

	// 删除应用时环境变量一起删掉。
	must(t, ann.Delete(ctx, "greeter", "greeter"))
	if names, _ := core.DB.AppEnvNames(ctx, "greeter"); len(names) != 0 {
		t.Errorf("env left after delete: %v", names)
	}
}
