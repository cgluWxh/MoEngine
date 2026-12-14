package gateway_test

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/applog"
	"moengine/core/internal/identity"
	"moengine/core/internal/services"
	"moengine/core/internal/supervisor"
)

const testWechatToken = "test-wechat-token"

// startServices 用仓库里的 services/ 和 .venv 拉起 moe-services（不轮询渠道，配置里没有真实密钥）。
func startServices(t *testing.T, root, dataDir, internalURL string) *services.Services {
	t.Helper()
	repo, _ := filepath.Abs("../../..")
	python := filepath.Join(repo, ".venv", "bin", "python")
	if _, err := os.Stat(python); err != nil {
		t.Skip("no .venv at the repository root; moe-services tests need it")
	}
	config := filepath.Join(root, "config.json")
	os.WriteFile(config, []byte(`{"wechat_token": "`+testWechatToken+`"}`), 0o644)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := l.Addr().String()
	l.Close()
	logPath := filepath.Join(dataDir, "logs", "moe-services.log")
	log, err := applog.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := services.Start(services.Options{
		Dir: filepath.Join(repo, "services"), Python: python, Listen: listen, DataDir: dataDir,
		ConfigPath: config, InternalURL: internalURL, Polling: false, Marker: "gateway-test-svc-" + t.Name(),
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	deadline := time.Now().Add(20 * time.Second)
	for svc.Status().State != supervisor.StateRunning {
		if time.Now().After(deadline) {
			data, _ := os.ReadFile(logPath)
			t.Fatalf("moe-services not running: %+v\n%s", svc.Status(), data)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return svc
}

func wechatQuery(timestamp, nonce string) string {
	parts := []string{testWechatToken, timestamp, nonce}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return url.Values{"signature": {hex.EncodeToString(sum[:])}, "timestamp": {timestamp}, "nonce": {nonce}}.Encode()
}

func TestServices(t *testing.T) {
	e := setup(t, withServices)
	cookie := map[string]string{"Cookie": identity.CookieName + "=" + e.login("carol", "password-carol")}
	write := map[string]string{"Cookie": cookie["Cookie"], "Origin": platformOrigin, "Content-Type": "application/json"}
	call := func(method, path, body string, header map[string]string, want int) map[string]any {
		t.Helper()
		r := e.do(req{method: method, host: "app.test.local", path: path, body: body, header: header})
		if r.status != want {
			t.Fatalf("%s %s: %d (want %d) %s", method, path, r.status, want, r.body)
		}
		var out map[string]any
		json.Unmarshal([]byte(r.body), &out)
		return out
	}

	// 登录和 Origin 由 core 检查；services 不接受绕过 core 的请求。
	call("GET", "/api/v1/notifications/endpoints", "", nil, http.StatusUnauthorized)
	call("POST", "/api/v1/notifications/endpoints", `{}`, map[string]string{"Cookie": cookie["Cookie"], "Origin": "https://evil.example"}, http.StatusForbidden)
	direct, err := http.Get(e.services.URL.String() + "/api/v1/notifications/endpoints")
	if err != nil {
		t.Fatal(err)
	}
	direct.Body.Close()
	if direct.StatusCode != http.StatusForbidden {
		t.Fatalf("direct request to services: %d", direct.StatusCode)
	}
	spoofed := map[string]string{"Cookie": cookie["Cookie"], "X-Moe-User-Id": itoa(e.users["alice"].ID)}
	if list := call("GET", "/api/v1/notifications/endpoints", "", spoofed, http.StatusOK)["endpoints"].([]any); len(list) != 0 {
		t.Fatalf("carol sees endpoints: %v", list)
	}

	// 登记微信公众号 openid；声明了 inbound 的 App 自动得到路由。
	ep := call("POST", "/api/v1/notifications/endpoints",
		`{"channel":"wechat","device_name":"微信","endpoint":{"openid":"o-carol"}}`, write, http.StatusCreated)["endpoint"].(map[string]any)
	epID := ep["id"].(string)
	routes := call("GET", "/api/v1/notifications/endpoints/"+epID+"/routes", "", cookie, http.StatusOK)["routes"].([]any)
	if len(routes) != 1 || routes[0].(map[string]any)["handler_name"] != "/inbound" || routes[0].(map[string]any)["prefix"] != "w " {
		t.Fatalf("declared routes: %v", routes)
	}
	call("POST", "/api/v1/notifications/endpoints/"+epID+"/routes",
		`{"prefix":"x ","target_app_id":"worker","path":"/not-declared"}`, write, http.StatusBadRequest)

	// 微信公众号回调：签名错误 403；正确时交给 worker 的 /inbound，回复写进 XML。
	xml := `<xml><ToUserName>gh_test</ToUserName><FromUserName>o-carol</FromUserName><MsgType>text</MsgType><Content>w hello</Content><MsgId>m1</MsgId></xml>`
	if r := e.do(req{method: "POST", host: "app.test.local", path: "/inbound/wechat?signature=bad&timestamp=1&nonce=2", body: xml}); r.status != http.StatusForbidden {
		t.Fatalf("bad signature: %d %s", r.status, r.body)
	}
	r := e.do(req{method: "POST", host: "app.test.local", path: "/inbound/wechat?" + wechatQuery("1700000000", "n1"), body: xml})
	want := "inbound@" + itoa(e.users["carol"].ID) + ": hello"
	if r.status != http.StatusOK || !strings.Contains(r.body, want) {
		logs, _ := os.ReadFile(filepath.Join(e.appsDir, "..", "data", "logs", "moe-services.log"))
		t.Fatalf("wechat inbound: %d %s (want %q)\n%s", r.status, r.body, want, logs)
	}
	// 同一条消息重复投递不再处理。
	if r := e.do(req{method: "POST", host: "app.test.local", path: "/inbound/wechat?" + wechatQuery("1700000001", "n2"), body: xml}); strings.Contains(r.body, want) {
		t.Fatalf("duplicate message handled again: %s", r.body)
	}

	// 快速通知 URL：外部系统没有 Origin，也不带 cookie。
	quick := call("GET", "/api/v1/notifications/quick-endpoint", "", cookie, http.StatusOK)["endpoint"].(map[string]any)
	if r := e.do(req{method: "POST", host: "app.test.local", path: quick["path"].(string), body: `{"title":"Ping","body":"from curl"}`,
		header: map[string]string{"Content-Type": "application/json"}}); r.status != http.StatusOK {
		t.Fatalf("quick push: %d %s", r.status, r.body)
	}
	call("POST", "/api/push/mqp_nope", `{}`, map[string]string{"Content-Type": "application/json"}, http.StatusNotFound)

	// App 通过内部接口发通知，标题前加 App 的显示名。
	token := e.do(req{host: "worker.test.local", path: "/token"})
	var tok struct{ Token string }
	json.Unmarshal([]byte(token.body), &tok)
	notify, _ := http.NewRequest("POST", e.internalURL+"/v1/notify",
		strings.NewReader(`{"user_id":`+itoa(e.users["carol"].ID)+`,"title":"Done","body":"job finished"}`))
	notify.Header.Set("Authorization", "Bearer "+tok.Token)
	notify.Header.Set("Content-Type", "application/json")
	notify.Header.Set("X-Moe-App-Id", "spoofed")
	res, err := http.DefaultClient.Do(notify)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("notify: %d", res.StatusCode)
	}
	history := call("GET", "/api/v1/notifications/history", "", cookie, http.StatusOK)["notifications"].([]any)
	var titles []string
	for _, item := range history {
		n := item.(map[string]any)
		titles = append(titles, n["app_id"].(string)+"|"+n["title"].(string))
	}
	sort.Strings(titles)
	if strings.Join(titles, ",") != "default|Ping,worker|Worker: Done" {
		t.Fatalf("history: %v", titles)
	}

	// 内部接口里 services 专用的部分，App 的 token 用不了。
	apps, _ := http.NewRequest("GET", e.internalURL+"/v1/services/apps", nil)
	apps.Header.Set("Authorization", "Bearer "+tok.Token)
	if res, err := http.DefaultClient.Do(apps); err != nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("app token on services api: %v %v", res, err)
	}

	// PWA 资源不需要登录（service worker 更新时可能没有会话）。
	if r := e.do(req{host: "app.test.local", path: "/console/sw.js"}); r.status != http.StatusOK || !strings.Contains(r.body, "showNotification") {
		t.Fatalf("sw.js: %d", r.status)
	}
	if r := e.do(req{host: "app.test.local", path: "/console/manifest.webmanifest"}); r.status != http.StatusOK || !strings.Contains(r.body, `"scope": "/console/"`) {
		t.Fatalf("manifest: %d %s", r.status, r.body)
	}
}
