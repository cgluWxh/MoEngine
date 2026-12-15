package gateway_test

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/identity"
	"moengine/core/internal/notify"
)

const testWechatToken = "test-wechat-token"

func startNotify(t *testing.T, dataDir string, manager *apps.Manager, authService *auth.Service) *notify.Service {
	t.Helper()
	svc, err := notify.New(notify.Options{
		Database: filepath.Join(dataDir, "services.sqlite"),
		Config:   notify.Config{WeChatToken: testWechatToken},
		Apps:     notify.CoreApps{Manager: manager, Auth: authService},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	return svc
}

func wechatQuery(timestamp, nonce string) string {
	parts := []string{testWechatToken, timestamp, nonce}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "")))
	return url.Values{"signature": {hex.EncodeToString(sum[:])}, "timestamp": {timestamp}, "nonce": {nonce}}.Encode()
}

func TestNotifications(t *testing.T) {
	e := setup(t, withNotify)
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

	// 登录和 Origin 在平台层检查。
	call("GET", "/api/v1/notifications/endpoints", "", nil, http.StatusUnauthorized)
	call("POST", "/api/v1/notifications/endpoints", `{}`, map[string]string{"Cookie": cookie["Cookie"], "Origin": "https://evil.example"}, http.StatusForbidden)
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
		t.Fatalf("wechat inbound: %d %s (want %q)", r.status, r.body, want)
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
	// 没有声明 notify: true 的 App 不能发通知，也不在通知来源里。
	mute := e.do(req{host: "mute.test.local", path: "/token"})
	var muteTok struct{ Token string }
	json.Unmarshal([]byte(mute.body), &muteTok)
	denied, _ := http.NewRequest("POST", e.internalURL+"/v1/notify", strings.NewReader(`{"user_id":`+itoa(e.users["carol"].ID)+`,"title":"x","body":"y"}`))
	denied.Header.Set("Authorization", "Bearer "+muteTok.Token)
	denied.Header.Set("Content-Type", "application/json")
	res, err = http.DefaultClient.Do(denied)
	if err != nil {
		t.Fatal(err)
	}
	deniedBody, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(deniedBody), "notify_not_declared") {
		t.Fatalf("notify without declaring it: %d %s", res.StatusCode, deniedBody)
	}
	delivery := call("GET", "/api/v1/notifications/delivery-settings", "", cookie, http.StatusOK)
	var sourceIDs []string
	for _, item := range delivery["sources"].([]any) {
		sourceIDs = append(sourceIDs, item.(map[string]any)["app_id"].(string))
	}
	if !slices.Contains(sourceIDs, "worker") || slices.Contains(sourceIDs, "mute") || slices.Contains(sourceIDs, "api") {
		t.Errorf("sources = %v", sourceIDs)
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

	// PWA 资源不需要登录（service worker 更新时可能没有会话）。
	if r := e.do(req{host: "app.test.local", path: "/console/sw.js"}); r.status != http.StatusOK || !strings.Contains(r.body, "showNotification") {
		t.Fatalf("sw.js: %d", r.status)
	}
	if r := e.do(req{host: "app.test.local", path: "/console/manifest.webmanifest"}); r.status != http.StatusOK || !strings.Contains(r.body, `"scope": "/console/"`) {
		t.Fatalf("manifest: %d %s", r.status, r.body)
	}
}
