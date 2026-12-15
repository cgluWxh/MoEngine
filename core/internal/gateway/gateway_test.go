package gateway_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/cron"
	"moengine/core/internal/gateway"
	"moengine/core/internal/identity"
	"moengine/core/internal/internalapi"
	"moengine/core/internal/manifest"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/notify"
	"moengine/core/internal/platform"
	"moengine/core/internal/ports"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

// echo.py 把收到的请求以 JSON 返回，用来检查 gateway 转发了什么。
const echoServer = `
import json, os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
class H(BaseHTTPRequestHandler):
    def reply(self):
        body = json.dumps({"method": self.command, "path": self.path, "headers": dict(self.headers), "data_dir": os.environ.get("DATA_DIR"), "app_url": os.environ.get("MOE_APP_URL")}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    do_GET = do_POST = do_DELETE = reply
    def log_message(self, *a): pass
ThreadingHTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
`

const platformOrigin = "https://app.test.local"

type env struct {
	t           *testing.T
	appsDir     string
	manager     *apps.Manager
	auth        *auth.Service
	access      *access.Store
	server      *httptest.Server
	users       map[string]auth.User
	internalURL string
	notify      *notify.Service
	// App 域名会话 cookie 的缓存，见 on。
	appCookies map[string]string
	ext        externalApps
}

func writeApp(t *testing.T, appsDir, id, manifestText string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(appsDir, id, apps.CurrentDir)
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "moe.yaml"), []byte(manifestText), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
}

type setupConfig struct {
	notify   bool
	external bool
}

// withExternal 加上三个外部应用，见 external_test.go。
func withExternal(c *setupConfig) { c.external = true }

// withNotify 让 setup 启用通知模块（不轮询渠道，配置里没有真实密钥）。
func withNotify(c *setupConfig) { c.notify = true }

func setup(t *testing.T, options ...func(*setupConfig)) *env {
	t.Helper()
	var cfg setupConfig
	for _, o := range options {
		o(&cfg)
	}
	root := t.TempDir()
	appsDir, dataDir := filepath.Join(root, "apps"), filepath.Join(root, "data")
	os.MkdirAll(dataDir, 0o755)

	writeApp(t, appsDir, "site", "name: site\naccess: public\nstatic: dist\nspa: true\n",
		map[string]string{"dist/index.html": "site home", "dist/app.js": "js"})
	writeApp(t, appsDir, "api", "name: api\naccess: public\nhosts: [api, api.example.test]\nrun: exec python3 echo.py\n",
		map[string]string{"echo.py": echoServer})
	writeApp(t, appsDir, "mixed", "name: mixed\naccess: public\nstatic: dist\nspa: true\nrun: exec python3 echo.py\n",
		map[string]string{"echo.py": echoServer, "dist/index.html": "mixed home"})
	writeApp(t, appsDir, "priv", "name: priv\nrun: exec python3 echo.py\npublic_paths: [/open/*]\n",
		map[string]string{"echo.py": echoServer})
	writeApp(t, appsDir, "members", "name: members\naccess: login\nstatic: dist\n", map[string]string{"dist/index.html": "for users"})
	writeApp(t, appsDir, "script", "name: script\naccess: private\norigins: [https://chat.example]\ncallbacks: [https://script.example/cb]\n", nil)
	writeApp(t, appsDir, "worker", workerManifest, map[string]string{"worker.py": workerServer})
	writeApp(t, appsDir, "zclash", "name: zclash\naccess: public\nhosts: [site]\nstatic: dist\n",
		map[string]string{"dist/index.html": "clash"})

	var ext externalApps
	if cfg.external {
		ext = writeExternalApps(t, appsDir)
	}

	db, err := store.Open(filepath.Join(dataDir, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	allocator, err := ports.New(db, 41000, 41999, map[int]string{41000: "reserved for test"})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	origin, _ := url.Parse(platformOrigin)
	// 内部接口：先占好地址注入给 App，manager 建好后再装上处理器。
	internal := &delegate{}
	internalServer := httptest.NewServer(internal)
	t.Cleanup(internalServer.Close)
	cronStore := cron.NewStore(db.DB(), "Asia/Shanghai")
	manager := apps.New(apps.Options{
		AppsDir: appsDir, DataDir: dataDir, LogDir: filepath.Join(dataDir, "logs"),
		PublicOrigin: origin, PlatformHost: "app.test.local", AppSuffix: "test.local", Logger: logger,
		InternalURL: internalServer.URL, Crons: cronStore, State: db,
	}, allocator, supervisor.New("gateway-test-"+t.Name()))
	t.Cleanup(manager.Shutdown)
	cronRunner := cron.NewRunner(cronStore, manager, logger)
	cronCtx, stopCron := context.WithCancel(context.Background())
	cronDone := make(chan struct{})
	go func() { cronRunner.Run(cronCtx); close(cronDone) }()
	t.Cleanup(func() { stopCron(); <-cronDone })

	authService := auth.New(db.DB())
	accessStore := access.New(db.DB())
	resolver := &identity.Resolver{Auth: authService, PublicOrigin: origin}
	stores := moeapi.NewStores(dataDir)
	t.Cleanup(func() { stores.Close() })
	moeAPI := &moeapi.Handler{KV: moeapi.NewKV(stores), Files: moeapi.NewFiles(stores, 1<<20), Logger: logger}
	var notifier *notify.Service
	if cfg.notify {
		notifier = startNotify(t, dataDir, manager, authService)
	}
	internalOptions := internalapi.Options{Apps: manager, Auth: authService, Moe: moeAPI, Crons: cronStore, Logger: logger}
	if notifier != nil {
		internalOptions.Notify = notifier
	}
	internal.h = internalapi.New(internalOptions)
	handler := gateway.New(gateway.Options{
		Apps: manager, Access: accessStore, Auth: authService, Identity: resolver, PlatformHost: "app.test.local",
		Platform: platform.New(platform.Options{Apps: manager, Access: accessStore, Auth: authService, Identity: resolver, Logger: logger,
			Crons: cronStore, Runner: cronRunner, Notify: notifier}),
		Moe:    moeAPI,
		Logger: logger,
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	e := &env{t: t, notify: notifier, internalURL: internalServer.URL, appsDir: appsDir, manager: manager, auth: authService, access: accessStore, server: server, users: map[string]auth.User{}, appCookies: map[string]string{}, ext: ext}
	ctx := context.Background()
	for name, admin := range map[string]bool{"alice": true, "bob": false, "carol": false} {
		u, err := authService.CreateUser(ctx, name, "password-"+name, admin)
		if err != nil {
			t.Fatal(err)
		}
		e.users[name] = u
	}
	result := manager.Reload(ctx)
	if result.Errors["zclash"] == "" || len(result.Errors) != 1 {
		t.Fatalf("expected only zclash to fail, got %v", result.Errors)
	}
	if err := accessStore.AddMember(ctx, "priv", e.users["carol"].ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"api", "mixed", "priv", "worker"} {
		e.waitRunning(id)
	}
	if cfg.external {
		e.waitRunning("ext-open")
		e.waitRunning("ext-login")
		e.waitUp("ext-ctl")
	}
	return e
}

func (e *env) waitRunning(id string) {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, ok := e.manager.Running(id); ok {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%s not running: %+v", id, e.manager.Status(id))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type req struct {
	method, host, path string
	header             map[string]string
	body               string
}

type resp struct {
	status int
	body   string
	header http.Header
}

func (e *env) do(r req) resp {
	e.t.Helper()
	if r.method == "" {
		r.method = http.MethodGet
	}
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	hr, _ := http.NewRequest(r.method, e.server.URL+r.path, body)
	hr.Host = r.host
	for k, v := range r.header {
		hr.Header.Set(k, v)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(hr)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: string(data), header: res.Header}
}

// login 用表单登录平台，返回会话 cookie 值。
func (e *env) login(username, password string) string {
	e.t.Helper()
	form := url.Values{"username": {username}, "password": {password}, "return_to": {"/console/"}}
	r := e.do(req{method: "POST", host: "app.test.local", path: "/login", body: form.Encode(),
		header: map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": platformOrigin}})
	if r.status != http.StatusSeeOther {
		e.t.Fatalf("login %s: %d %s", username, r.status, r.body)
	}
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == identity.CookieName {
			if c.Domain != "" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
				e.t.Errorf("cookie attributes: %+v", c)
			}
			return c.Value
		}
	}
	e.t.Fatal("no session cookie")
	return ""
}

func cookie(value string) map[string]string {
	return map[string]string{"Cookie": identity.CookieName + "=" + value}
}

func TestRouting(t *testing.T) {
	e := setup(t)
	cases := []struct {
		host, path string
		status     int
		contains   string
	}{
		{"site.test.local", "/", 200, "site home"},
		{"SITE.test.local:443", "/app.js", 200, "js"},
		{"site.test.local", "/some/route", 200, "site home"},
		{"site.test.local", "/missing.css", 404, ""},
		{"site.test.local", "/_moe/v1/kv/user/x", 401, "login_required"},
		{"site.test.local", "/_moe/v1/kv/app/missing", 404, "not_found"},
		{"priv.test.local", "/_moe/client.js", 200, "globalThis.Moe = Moe"},
		{"priv.test.local", "/_moe/client.mjs", 200, "export default Moe"},
		{"app.test.local", "/_moe/client.js", 200, "createClient"},
		{"api.test.local", "/anything", 200, `"path": "/anything"`},
		{"api.example.test", "/full-host", 200, `"path": "/full-host"`},
		{"mixed.test.local", "/", 200, "mixed home"},
		{"mixed.test.local", "/dashboard", 200, "mixed home"},
		{"mixed.test.local", "/api/items", 200, `"path": "/api/items"`},
		{"unknown.test.local", "/", 421, ""},
		{"app.test.local", "/", 302, ""},
	}
	for _, c := range cases {
		r := e.do(req{host: c.host, path: c.path})
		if r.status != c.status || !strings.Contains(r.body, c.contains) {
			t.Errorf("GET %s%s = %d %q; want %d containing %q", c.host, c.path, r.status, r.body, c.status, c.contains)
		}
	}
}

func TestAccessControl(t *testing.T) {
	e := setup(t)
	alice, bob, carol := e.login("alice", "password-alice"), e.login("bob", "password-bob"), e.login("carol", "password-carol")
	html := map[string]string{"Accept": "text/html"}

	// private（默认）：未登录跳转或 401，非成员 403，成员和管理员可以访问。
	r := e.do(req{host: "priv.test.local", path: "/page", header: html})
	if r.status != http.StatusFound || !strings.HasPrefix(r.header.Get("Location"), "/auth/login?return_to=%2Fpage") {
		t.Errorf("guest page: %d %s", r.status, r.header.Get("Location"))
	}
	if r := e.do(req{host: "priv.test.local", path: "/api"}); r.status != 401 || !strings.Contains(r.body, `"login_url":"/auth/login?return_to=%2Fapi"`) {
		t.Errorf("guest api: %d %s", r.status, r.body)
	}
	if r := e.do(req{host: "priv.test.local", path: "/", header: e.on("priv.test.local", bob)}); r.status != 403 {
		t.Errorf("non-member: %d", r.status)
	}
	if r := e.do(req{host: "priv.test.local", path: "/", header: e.on("priv.test.local", carol)}); r.status != 200 || !strings.Contains(r.body, `"X-Moe-Role": "member"`) {
		t.Errorf("member: %d %s", r.status, r.body)
	}
	if r := e.do(req{host: "priv.test.local", path: "/", header: e.on("priv.test.local", alice)}); r.status != 200 || !strings.Contains(r.body, `"X-Moe-Role": "owner"`) {
		t.Errorf("admin: %d %s", r.status, r.body)
	}
	// public_paths 不检查访问，但仍然带上身份。
	if r := e.do(req{host: "priv.test.local", path: "/open/share", header: e.on("priv.test.local", bob)}); r.status != 200 || !strings.Contains(r.body, `"X-Moe-Role": "user"`) {
		t.Errorf("public path: %d %s", r.status, r.body)
	}
	if r := e.do(req{host: "priv.test.local", path: "/open/share"}); r.status != 200 || !strings.Contains(r.body, `"X-Moe-Role": "guest"`) {
		t.Errorf("public path as guest: %d %s", r.status, r.body)
	}
	// login：登录即可。
	if r := e.do(req{host: "members.test.local", path: "/"}); r.status != 401 {
		t.Errorf("login app as guest: %d", r.status)
	}
	if r := e.do(req{host: "members.test.local", path: "/", header: e.on("members.test.local", bob)}); r.status != 200 {
		t.Errorf("login app as user: %d", r.status)
	}
	// 数据库设置访问模式；moe.yaml 写了 access 时拒绝。
	ctx := context.Background()
	if err := e.access.Set(ctx, "priv", e.manager.Get("priv").Manifest, manifest.AccessPublic); err != nil {
		t.Fatal(err)
	}
	if r := e.do(req{host: "priv.test.local", path: "/"}); r.status != 200 {
		t.Errorf("after setting public: %d", r.status)
	}
	if err := e.access.Set(ctx, "site", e.manager.Get("site").Manifest, manifest.AccessPrivate); err != access.ErrManifestOwned {
		t.Errorf("manifest-owned access changed: %v", err)
	}
	// 无效或伪造的 cookie 等于未登录。
	if r := e.do(req{host: "members.test.local", path: "/", header: cookie("mos_forged")}); r.status != 401 {
		t.Errorf("forged cookie: %d", r.status)
	}
}

func TestCredentialsAndHeaders(t *testing.T) {
	e := setup(t)
	carol := e.login("carol", "password-carol")
	h := e.on("priv.test.local", carol)
	h["Cookie"] += "; app_pref=dark"
	h["X-Moe-User-Id"] = "1"
	h["X-Moe-Role"] = "owner"
	r := e.do(req{host: "priv.test.local", path: "/", header: h})
	var got struct {
		Headers map[string]string `json:"headers"`
		DataDir string            `json:"data_dir"`
		AppURL  string            `json:"app_url"`
	}
	if err := json.Unmarshal([]byte(r.body), &got); err != nil {
		t.Fatalf("%v: %s", err, r.body)
	}
	hd := got.Headers
	if hd["X-Moe-User-Id"] != itoa(e.users["carol"].ID) {
		t.Errorf("user id = %q", hd["X-Moe-User-Id"])
	}
	if hd["X-Moe-User-Name"] != "carol" || hd["X-Moe-Role"] != "member" || hd["X-Moe-Timezone"] != "UTC" || hd["X-Moe-Request-Id"] == "" {
		t.Errorf("trusted headers: %v", hd)
	}
	if strings.Contains(hd["Cookie"], identity.CookieName) || hd["Cookie"] != "app_pref=dark" {
		t.Errorf("cookie forwarded to app: %q", hd["Cookie"])
	}
	if hd["Host"] != "priv.test.local" {
		t.Errorf("Host = %q", hd["Host"])
	}
	if !strings.HasSuffix(got.DataDir, filepath.Join("data", "apps", "priv")) || got.AppURL != "https://priv.test.local" {
		t.Errorf("env: %q %q", got.DataDir, got.AppURL)
	}

	// 带 cookie 的写请求必须同源。
	post := func(origin string) int {
		hh := e.on("priv.test.local", carol)
		if origin != "" {
			hh["Origin"] = origin
		}
		return e.do(req{method: "POST", host: "priv.test.local", path: "/x", header: hh, body: "{}"}).status
	}
	if s := post("https://priv.test.local"); s != 200 {
		t.Errorf("same-origin POST: %d", s)
	}
	for _, origin := range []string{"https://evil.example", "https://site.test.local", ""} {
		if s := post(origin); s != 403 {
			t.Errorf("POST with Origin %q: %d", origin, s)
		}
	}
	// 非平台 token 的 Authorization 原样交给 App。
	r = e.do(req{host: "api.test.local", path: "/", header: map[string]string{"Authorization": "Bearer app-own-key"}})
	if !strings.Contains(r.body, "Bearer app-own-key") {
		t.Errorf("app's own Authorization header was not forwarded: %s", r.body)
	}
}

func TestLoginPage(t *testing.T) {
	e := setup(t)
	form := url.Values{"username": {"alice"}, "password": {"password-alice"}}.Encode()
	ct := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	if r := e.do(req{method: "POST", host: "app.test.local", path: "/login", body: form, header: ct}); r.status != 403 {
		t.Errorf("login without Origin: %d", r.status)
	}
	ct["Origin"] = platformOrigin
	bad := url.Values{"username": {"alice"}, "password": {"nope"}}.Encode()
	if r := e.do(req{method: "POST", host: "app.test.local", path: "/login", body: bad, header: ct}); r.status != 401 || !strings.Contains(r.body, "不正确") {
		t.Errorf("wrong password: %d", r.status)
	}
	// 只能跳回平台或已注册 App 的地址。
	for returnTo, want := range map[string]string{
		"https://priv.test.local/x": "https://priv.test.local/x",
		"https://evil.example/":     "/console/",
		"//evil.example/":           "/console/",
		"/console/#tokens":          "/console/#tokens",
	} {
		f := url.Values{"username": {"alice"}, "password": {"password-alice"}, "return_to": {returnTo}}.Encode()
		r := e.do(req{method: "POST", host: "app.test.local", path: "/login", body: f, header: ct})
		if r.header.Get("Location") != want {
			t.Errorf("return_to %q -> %q, want %q", returnTo, r.header.Get("Location"), want)
		}
	}
	if r := e.do(req{host: "app.test.local", path: "/console/"}); r.status != 302 {
		t.Errorf("console without login: %d", r.status)
	}
	alice := e.login("alice", "password-alice")
	// 旧控制台在 /console/legacy/；新控制台是构建产物（没构建时是 503 提示页，构建后是 index.html）。
	if r := e.do(req{host: "app.test.local", path: "/console/legacy/", header: cookie(alice)}); r.status != 200 || !strings.Contains(r.body, "MoEngine") {
		t.Errorf("legacy console: %d", r.status)
	}
	if r := e.do(req{host: "app.test.local", path: "/console/apps/notekit", header: cookie(alice)}); r.status != 200 && r.status != 503 {
		t.Errorf("console route: %d", r.status)
	}
	if r := e.do(req{host: "app.test.local", path: "/console/missing.js", header: cookie(alice)}); r.status != 404 {
		t.Errorf("missing asset: %d", r.status)
	}
	bob := e.login("bob", "password-bob")
	// 应用列表对普通用户开放（只列自己的，这里一个也没有）；账号管理仍然只给管理员。
	if r := e.do(req{host: "app.test.local", path: "/api/v1/admin/apps", header: cookie(bob)}); r.status != 200 || r.body != "{\"apps\":[]}\n" {
		t.Errorf("non-admin app list: %d %q", r.status, r.body)
	}
	if r := e.do(req{host: "app.test.local", path: "/api/v1/admin/users", header: cookie(bob)}); r.status != 403 {
		t.Errorf("non-admin admin api: %d", r.status)
	}
	if r := e.do(req{host: "app.test.local", path: "/api/v1/admin/apps", header: cookie(alice)}); r.status != 200 || !strings.Contains(r.body, `"access_source":"default"`) {
		t.Errorf("admin api: %d %s", r.status, r.body)
	}
	// 退出后会话失效。
	h := cookie(alice)
	h["Origin"] = platformOrigin
	e.do(req{method: "POST", host: "app.test.local", path: "/logout", header: h})
	if r := e.do(req{host: "app.test.local", path: "/api/v1/me", header: cookie(alice)}); r.status != 401 {
		t.Errorf("after logout: %d", r.status)
	}
}

func TestSSO(t *testing.T) {
	e := setup(t)
	carol := e.login("carol", "password-carol")
	relay := platformOrigin + "/auth/sso-callback?app=priv"
	q := url.Values{"app_id": {"priv"}, "callback_url": {relay}, "state": {"s1"}}

	// 未登录：先去登录页。
	r := e.do(req{host: "app.test.local", path: "/auth/sso?" + q.Encode()})
	if r.status != 302 || !strings.HasPrefix(r.header.Get("Location"), "/login?return_to=%2Fauth%2Fsso") {
		t.Fatalf("sso as guest: %d %s", r.status, r.header.Get("Location"))
	}
	// 未登记的回调地址拒绝。
	bad := url.Values{"app_id": {"priv"}, "callback_url": {"https://evil.example/cb"}, "state": {"s"}}
	if r := e.do(req{host: "app.test.local", path: "/auth/sso?" + bad.Encode(), header: cookie(carol)}); r.status != 400 {
		t.Errorf("unregistered callback: %d", r.status)
	}
	r = e.do(req{host: "app.test.local", path: "/auth/sso?" + q.Encode(), header: cookie(carol)})
	loc, _ := url.Parse(r.header.Get("Location"))
	code := loc.Query().Get("code")
	if r.status != 303 || loc.Query().Get("state") != "s1" || code == "" || loc.Query().Get("app") != "priv" {
		t.Fatalf("sso redirect: %d %s", r.status, loc)
	}
	exchange := func(code, callback string) resp {
		body, _ := json.Marshal(map[string]string{"app_id": "priv", "code": code, "callback_url": callback, "device_name": "test"})
		return e.do(req{method: "POST", host: "app.test.local", path: "/api/v1/auth/exchange", body: string(body),
			header: map[string]string{"Content-Type": "application/json", "Origin": "https://priv.test.local"}})
	}
	if r := exchange(code, "https://other/cb"); r.status != 400 {
		t.Errorf("exchange with wrong callback: %d", r.status)
	}
	r = exchange(code, relay)
	var grant struct {
		AccessToken string `json:"access_token"`
		User        struct{ Username string }
	}
	json.Unmarshal([]byte(r.body), &grant)
	if r.status != 200 || grant.User.Username != "carol" || !strings.HasPrefix(grant.AccessToken, "mot_") {
		t.Fatalf("exchange: %d %s", r.status, r.body)
	}
	if r.header.Get("Access-Control-Allow-Origin") != "https://priv.test.local" {
		t.Errorf("exchange CORS: %q", r.header.Get("Access-Control-Allow-Origin"))
	}
	if r := exchange(code, relay); r.status != 400 {
		t.Errorf("code reused: %d", r.status)
	}
	// token 用于签发它的 App，转发前删掉 Authorization。
	bearer := map[string]string{"Authorization": "Bearer " + grant.AccessToken}
	r = e.do(req{host: "priv.test.local", path: "/", header: bearer})
	if r.status != 200 || !strings.Contains(r.body, `"X-Moe-User-Name": "carol"`) || strings.Contains(r.body, "mot_") {
		t.Errorf("bearer on priv: %d %s", r.status, r.body)
	}
	// token 跨域写请求不受 Origin 限制。
	bearer["Origin"] = "https://anywhere.example"
	if r := e.do(req{method: "POST", host: "priv.test.local", path: "/x", header: bearer}); r.status != 200 {
		t.Errorf("bearer POST: %d", r.status)
	}
	// 别的 App 不认这个 token。
	if r := e.do(req{host: "members.test.local", path: "/", header: map[string]string{"Authorization": "Bearer " + grant.AccessToken}}); r.status != 401 {
		t.Errorf("token used on another app: %d", r.status)
	}
	// 中继页只把授权码发给 App 自己的来源。
	r = e.do(req{host: "app.test.local", path: "/auth/sso-callback?app=script"})
	if !strings.Contains(r.body, `["https://chat.example","https://script.test.local"]`) {
		t.Errorf("relay origins: %s", r.body)
	}
	// App 域名上的 /auth/me 和退出。
	r = e.do(req{host: "priv.test.local", path: "/auth/me", header: map[string]string{"Authorization": "Bearer " + grant.AccessToken}})
	if !strings.Contains(r.body, `"username":"carol"`) || !strings.Contains(r.body, `"role":"member"`) {
		t.Errorf("/auth/me: %s", r.body)
	}
	e.do(req{method: "POST", host: "priv.test.local", path: "/auth/logout", header: map[string]string{"Authorization": "Bearer " + grant.AccessToken}})
	if r := e.do(req{host: "priv.test.local", path: "/", header: map[string]string{"Authorization": "Bearer " + grant.AccessToken}}); r.status != 401 {
		t.Errorf("token after logout: %d", r.status)
	}
}

func TestCORS(t *testing.T) {
	e := setup(t)
	r := e.do(req{method: "OPTIONS", host: "script.test.local", path: "/_moe/v1/kv/user/x", header: map[string]string{
		"Origin": "https://chat.example", "Access-Control-Request-Method": "PUT", "Access-Control-Request-Headers": "authorization,content-type"}})
	if r.status != 204 || r.header.Get("Access-Control-Allow-Origin") != "https://chat.example" || r.header.Get("Access-Control-Allow-Headers") != "authorization,content-type" {
		t.Errorf("preflight: %d %v", r.status, r.header)
	}
	r = e.do(req{method: "OPTIONS", host: "script.test.local", path: "/x", header: map[string]string{
		"Origin": "https://evil.example", "Access-Control-Request-Method": "PUT"}})
	if r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Error("CORS allowed for unlisted origin")
	}
}

func TestAccountCodeAndLegacyPassword(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	code, _, err := e.auth.CreateAccountCode(ctx, e.users["alice"].ID)
	if err != nil {
		t.Fatal(err)
	}
	post := func(path string, body map[string]string) resp {
		data, _ := json.Marshal(body)
		return e.do(req{method: "POST", host: "app.test.local", path: path, body: string(data),
			header: map[string]string{"Content-Type": "application/json", "Origin": platformOrigin}})
	}
	if r := post("/api/v1/auth/account-code/check", map[string]string{"code": code, "username": "dave"}); !strings.Contains(r.body, `"user_exists":false`) {
		t.Errorf("check: %s", r.body)
	}
	if r := post("/api/v1/auth/account-code/consume", map[string]string{"code": code, "username": "dave", "password": "short"}); r.status != 400 {
		t.Errorf("short password accepted: %d", r.status)
	}
	if r := post("/api/v1/auth/account-code/consume", map[string]string{"code": code, "username": "dave", "password": "password-dave"}); !strings.Contains(r.body, "registered") {
		t.Errorf("consume: %s", r.body)
	}
	if r := post("/api/v1/auth/account-code/consume", map[string]string{"code": code, "username": "eve", "password": "password-eve"}); r.status != 400 {
		t.Errorf("code reused: %d", r.status)
	}
	e.login("dave", "password-dave")

	// 重设密码会注销已有会话。
	bobApp := e.on("members.test.local", e.login("bob", "password-bob"))
	code2, _, _ := e.auth.CreateAccountCode(ctx, 0)
	post("/api/v1/auth/account-code/consume", map[string]string{"code": code2, "username": "bob", "password": "new-password"})
	if r := e.do(req{host: "members.test.local", path: "/", header: bobApp}); r.status != 401 {
		t.Errorf("session survived password reset: %d", r.status)
	}

	// 迁移来的旧哈希（套了一层 scrypt）可以登录，登录后改存普通 scrypt；裸的旧哈希和明文不再被接受。
	u, _ := e.auth.CreateUser(ctx, "legacy", "placeholder-pw", false)
	wrapped, err := auth.WrapLegacyHash(legacyHash("legacy-password"))
	if err != nil {
		t.Fatal(err)
	}
	setHash(t, e, u.ID, wrapped)
	form := func(pw string) string { return url.Values{"username": {"legacy"}, "password": {pw}}.Encode() }
	ct := map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Origin": platformOrigin}
	if r := e.do(req{method: "POST", host: "app.test.local", path: "/login", body: form("wrong-password"), header: ct}); r.status != 401 {
		t.Errorf("wrong password on wrapped hash: %d", r.status)
	}
	e.login("legacy", "legacy-password")
	if h := getHash(t, e, u.ID); !strings.HasPrefix(h, "scrypt$") {
		t.Errorf("hash not upgraded: %q", h)
	}
	e.login("legacy", "legacy-password")
	for _, stored := range []string{legacyHash("legacy-password"), "legacy-password"} {
		setHash(t, e, u.ID, stored)
		if r := e.do(req{method: "POST", host: "app.test.local", path: "/login", body: form("legacy-password"), header: ct}); r.status != 401 {
			t.Errorf("raw legacy format %q still accepted: %d", stored[:8], r.status)
		}
	}
}

func TestPortsAndReload(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	old := e.manager.Port(ctx, "api")
	if old < 41001 || old > 41999 {
		t.Fatalf("auto port %d outside range or reserved", old)
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	newPort := l.Addr().(*net.TCPAddr).Port
	l.Close()
	if err := e.manager.SetPort(ctx, "api", newPort); err != nil {
		t.Fatal(err)
	}
	e.waitRunning("api")
	if port, _ := e.manager.Running("api"); port != newPort {
		t.Fatalf("running on %d, want %d", port, newPort)
	}
	if r := e.do(req{host: "api.test.local", path: "/"}); r.status != 200 {
		t.Fatalf("after port change status = %d", r.status)
	}
	if err := e.manager.SetPort(ctx, "mixed", newPort); err == nil {
		t.Error("expected conflict when reusing api's port")
	}
	if err := e.manager.SetPort(ctx, "mixed", 41000); err == nil {
		t.Error("expected error for reserved port")
	}
	os.WriteFile(filepath.Join(e.appsDir, "api", apps.CurrentDir, "moe.yaml"), []byte("name: api\nbogus: 1\n"), 0o644)
	if result := e.manager.Reload(ctx); result.Errors["api"] == "" {
		t.Error("broken manifest not reported")
	}
	if r := e.do(req{host: "api.test.local", path: "/"}); r.status != 200 {
		t.Errorf("broken manifest took the app down: %d", r.status)
	}
	os.RemoveAll(filepath.Join(e.appsDir, "mixed"))
	result := e.manager.Reload(ctx)
	if len(result.Stopped) != 1 || result.Stopped[0] != "mixed" {
		t.Errorf("stopped = %v", result.Stopped)
	}
	if r := e.do(req{host: "mixed.test.local", path: "/"}); r.status != 421 {
		t.Errorf("removed app still served: %d", r.status)
	}
}

// App 的 owner 在自己的 App 里是 owner（不是管理员也一样）。
func TestAppOwnerRole(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	bob := e.login("bob", "password-bob")
	// priv 是 private，bob 不是成员：403。
	if r := e.do(req{host: "priv.test.local", path: "/", header: e.on("priv.test.local", bob)}); r.status != 403 {
		t.Fatalf("before: %d", r.status)
	}
	if claimed, err := e.access.Claim(ctx, "priv", e.users["bob"].ID); err != nil || !claimed {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if claimed, _ := e.access.Claim(ctx, "priv", e.users["carol"].ID); claimed {
		t.Error("a second user claimed an owned app")
	}
	r := e.do(req{host: "priv.test.local", path: "/", header: e.on("priv.test.local", bob)})
	if r.status != 200 || !strings.Contains(r.body, `"X-Moe-Role": "owner"`) {
		t.Fatalf("owner: %d %s", r.status, r.body)
	}
	// 管理员改掉 owner 后失效。
	if err := e.access.SetOwner(ctx, "priv", e.users["carol"].ID); err != nil {
		t.Fatal(err)
	}
	if role, _ := e.access.RoleOf(ctx, "priv", &auth.User{ID: e.users["bob"].ID}); role == access.RoleOwner {
		t.Error("the previous owner kept the owner role")
	}
}
