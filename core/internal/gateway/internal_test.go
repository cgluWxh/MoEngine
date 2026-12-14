package gateway_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/apps"
)

const workerManifest = `name: worker
title: Worker
access: public
run: exec python3 worker.py
inbound:
  - {prefix: "w ", path: /inbound}
cron:
  - {name: nightly, schedule: "0 3 * * *", path: /hook}
`

// worker.py 用内部接口做事：/setup 创建一秒后执行的一次性任务、写当前用户的 KV、查用户；/hook 记录 cron 回调。
const workerServer = `
import json, os, urllib.request
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
BASE, TOKEN, DATA = os.environ["MOE_INTERNAL_URL"], os.environ["MOE_INTERNAL_TOKEN"], os.environ["DATA_DIR"]

def call(method, path, body=None):
    req = urllib.request.Request(BASE + path, method=method, data=None if body is None else json.dumps(body).encode(),
        headers={"Authorization": "Bearer " + TOKEN, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, json.loads(r.read() or b"null")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"null")

class H(BaseHTTPRequestHandler):
    def reply(self, obj):
        body = json.dumps(obj, separators=(",", ":")).encode()
        self.send_response(200); self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def do_GET(self):
        if self.path == "/setup":
            uid = self.headers["X-Moe-User-Id"]
            at = (datetime.now(timezone.utc) + timedelta(seconds=1)).isoformat()
            out = {
                "cron": call("POST", "/v1/cron", {"name": "remind:1", "at": at, "path": "/hook", "data": {"user": uid}}),
                "kv": call("PUT", "/v1/kv/user/pref?user_id=" + uid, {"theme": "dark"}),
                "kv_no_user": call("PUT", "/v1/kv/user/pref", 1),
                "user": call("GET", "/v1/users/" + uid),
                "app": call("GET", "/v1/app"),
                "jobs": call("GET", "/v1/cron"),
                "delete_manifest": call("DELETE", "/v1/cron/nightly"),
                "notify": call("POST", "/v1/notify", {"user_id": uid, "title": "x"}),
            }
            self.reply(out)
        elif self.path == "/token":
            self.reply({"token": TOKEN})
        else:
            self.reply({})
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        if self.path == "/inbound":
            msg = json.loads(body)
            self.reply({"reply": "%s@%s: %s" % (self.headers["X-Moe-Trigger"], self.headers["X-Moe-User-Id"], msg["text"])})
            return
        with open(os.path.join(DATA, "hooks.log"), "a") as f:
            f.write(json.dumps({"path": self.path, "body": body, "trigger": self.headers["X-Moe-Trigger"], "name": self.headers["X-Moe-Cron-Name"]}, separators=(",", ":")) + "\n")
        self.reply({})
    def log_message(self, *a): pass
ThreadingHTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
`

func TestInternalAPI(t *testing.T) {
	e := setup(t)
	carol := e.on("worker.test.local", e.login("carol", "password-carol"))
	r := e.do(req{host: "worker.test.local", path: "/setup", header: carol})
	var out map[string][2]json.RawMessage
	if err := json.Unmarshal([]byte(r.body), &out); err != nil {
		t.Fatalf("%v: %s", err, r.body)
	}
	expect := func(name string, status int, contains string) {
		t.Helper()
		got := out[name]
		if string(got[0]) != itoa(int64(status)) || !strings.Contains(string(got[1]), contains) {
			t.Errorf("%s = %s %s; want %d containing %q", name, got[0], got[1], status, contains)
		}
	}
	expect("cron", 200, `"name":"remind:1"`)
	expect("kv", 200, `"version":1`)
	expect("kv_no_user", 400, "user_id_required")
	expect("user", 200, `"username":"carol"`)
	expect("app", 200, `"url":"https://worker.test.local"`)
	expect("jobs", 200, `"source":"manifest"`)
	expect("delete_manifest", 409, "defined_in_manifest")
	expect("notify", 503, "notifications_unavailable")

	// 后端写的 user KV，浏览器里同一个用户能读到。
	if r := e.moe("GET", "worker.test.local", "/_moe/v1/kv/user/pref", "", "", carol); !strings.Contains(r.body, `"theme":"dark"`) {
		t.Errorf("kv written by backend: %s", r.body)
	}
	// 一次性任务到点回调后端。
	hooks := filepath.Join(filepath.Dir(e.appsDir), "data", "apps", "worker", "hooks.log")
	deadline := time.Now().Add(8 * time.Second)
	var data []byte
	for time.Now().Before(deadline) {
		if data, _ = os.ReadFile(hooks); len(data) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var hook struct{ Path, Body, Trigger, Name string }
	json.Unmarshal([]byte(strings.SplitN(string(data), "\n", 2)[0]), &hook)
	var payload struct{ User string }
	json.Unmarshal([]byte(hook.Body), &payload)
	if hook.Path != "/hook" || hook.Trigger != "cron" || hook.Name != "remind:1" || payload.User != itoa(e.users["carol"].ID) {
		t.Fatalf("cron callback: %q", data)
	}

	// 控制台 API：列出任务、手动运行、暂停。
	alice := cookie(e.login("alice", "password-alice"))
	r = e.do(req{host: "app.test.local", path: "/api/v1/admin/apps/worker/cron", header: alice})
	var list struct {
		Jobs []struct {
			ID     int64
			Name   string
			Source string
		}
	}
	json.Unmarshal([]byte(r.body), &list)
	if len(list.Jobs) != 1 || list.Jobs[0].Name != "nightly" {
		t.Fatalf("admin cron list (one-off should be gone): %s", r.body)
	}
	alice["Origin"] = platformOrigin
	path := "/api/v1/admin/apps/worker/cron/" + itoa(list.Jobs[0].ID)
	if r := e.do(req{method: "POST", host: "app.test.local", path: path + "/run", header: alice}); !strings.Contains(r.body, `"ok":true`) {
		t.Errorf("run now: %s", r.body)
	}
	if r := e.do(req{method: "PUT", host: "app.test.local", path: path + "/enabled", body: `{"enabled":false}`, header: alice}); !strings.Contains(r.body, `"enabled":false`) {
		t.Errorf("disable: %s", r.body)
	}
	if data, _ := os.ReadFile(hooks); !strings.Contains(string(data), `"name":"nightly"`) {
		t.Errorf("manual run did not reach the app: %s", data)
	}

	// token 无效时 401；重启后旧 token 失效。
	internal := func(token string) int {
		hr, _ := http.NewRequest("GET", e.internalURL+"/v1/app", nil)
		hr.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(hr)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	var tok struct{ Token string }
	json.Unmarshal([]byte(e.do(req{host: "worker.test.local", path: "/token"}).body), &tok)
	if internal(tok.Token) != 200 || internal("moi_forged") != 401 {
		t.Errorf("token check")
	}
	if err := e.manager.Restart(t.Context(), "worker"); err != nil {
		t.Fatal(err)
	}
	e.waitRunning("worker")
	if internal(tok.Token) != 401 {
		t.Error("old token still valid after restart")
	}

	// moe.yaml 去掉 cron 后，manifest 任务被删除；运行时任务不受影响。
	os.WriteFile(filepath.Join(e.appsDir, "worker", apps.CurrentDir, "moe.yaml"), []byte("name: worker\naccess: public\nrun: exec python3 worker.py\n"), 0o644)
	e.manager.Reload(t.Context())
	r = e.do(req{host: "app.test.local", path: "/api/v1/admin/apps/worker/cron", header: alice})
	if strings.Contains(r.body, "nightly") {
		t.Errorf("manifest job survived removal from moe.yaml: %s", r.body)
	}
}
