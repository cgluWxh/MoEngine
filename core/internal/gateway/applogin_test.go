package gateway_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"moengine/core/internal/identity"
)

func TestAppLogin(t *testing.T) {
	e := setup(t)

	// 平台未登录：平台先显示登录页，登录后回到 /auth/sso，再回到 App。
	r := e.do(req{host: "members.test.local", path: "/_moe/auth/login?return_to=/notes%3Fid%3D1"})
	state := responseCookie(r, "moe_login_state")
	if state == nil || state.Path != "/_moe/auth/" || !state.HttpOnly {
		t.Fatalf("state cookie: %+v", state)
	}
	sso, _ := url.Parse(r.header.Get("Location"))
	r = e.do(req{host: "app.test.local", path: sso.RequestURI()})
	if r.status != 302 || !strings.HasPrefix(r.header.Get("Location"), "/login?return_to=%2Fauth%2Fsso") {
		t.Fatalf("sso without platform session: %d %s", r.status, r.header.Get("Location"))
	}
	bob := e.login("bob", "password-bob")
	r = e.do(req{host: "app.test.local", path: sso.RequestURI(), header: cookie(bob)})
	callback, _ := url.Parse(r.header.Get("Location"))
	// state 不对（例如攻击者把自己的授权码链接发给你）：拒绝，并且不种 cookie。
	bad := e.do(req{host: "members.test.local", path: callback.RequestURI(), header: map[string]string{"Cookie": "moe_login_state=other.Lw"}})
	if bad.status != 400 || responseCookie(bad, identity.CookieName) != nil {
		t.Errorf("state mismatch: %d", bad.status)
	}
	if bad := e.do(req{host: "members.test.local", path: callback.RequestURI()}); bad.status != 400 {
		t.Errorf("no state cookie: %d", bad.status)
	}
	// 上面两次失败没有消耗授权码；正确的 state 完成登录并回到原地址。
	r = e.do(req{host: "members.test.local", path: callback.RequestURI(), header: map[string]string{"Cookie": "moe_login_state=" + state.Value}})
	session := responseCookie(r, identity.CookieName)
	if r.status != 303 || r.header.Get("Location") != "/notes?id=1" || session == nil {
		t.Fatalf("callback: %d %s", r.status, r.header.Get("Location"))
	}
	membersCookie := map[string]string{"Cookie": identity.CookieName + "=" + session.Value}
	if r := e.do(req{host: "members.test.local", path: "/_moe/auth/me", header: membersCookie}); !strings.Contains(r.body, `"username":"bob"`) {
		t.Errorf("me after login: %s", r.body)
	}
	// 授权码只能用一次。
	r = e.do(req{host: "members.test.local", path: callback.RequestURI(), header: map[string]string{"Cookie": "moe_login_state=" + state.Value}})
	if r.status != 400 {
		t.Errorf("code reused: %d", r.status)
	}

	// App 会话只在自己的域名上有效，也不能当平台会话用。
	if r := e.do(req{host: "site.test.local", path: "/_moe/v1/kv/user/x", header: membersCookie}); r.status != 401 {
		t.Errorf("members cookie accepted on site: %d", r.status)
	}
	if r := e.do(req{host: "app.test.local", path: "/api/v1/me", header: membersCookie}); r.status != 401 {
		t.Errorf("app cookie accepted on platform: %d", r.status)
	}
	if r := e.do(req{host: "members.test.local", path: "/", header: cookie(bob)}); r.status != 401 {
		t.Errorf("platform cookie accepted on app: %d", r.status)
	}

	// 只能跳回本域名下的路径。
	for _, returnTo := range []string{"https://evil.example/", "//evil.example/", "/\\evil.example"} {
		if _, loc := e.appLogin("members.test.local", bob, returnTo); loc != "/" {
			t.Errorf("return_to %q -> %q", returnTo, loc)
		}
	}

	// 在任一 App 退出 = 退出全部：平台会话和其他 App 的会话一起失效。
	site := e.on("site.test.local", bob)
	logout := map[string]string{"Cookie": membersCookie["Cookie"], "Origin": "https://members.test.local"}
	if r := e.do(req{method: "POST", host: "members.test.local", path: "/_moe/auth/logout", header: logout}); r.status != 204 {
		t.Fatalf("logout: %d", r.status)
	}
	for _, check := range []struct {
		host string
		h    map[string]string
		path string
	}{
		{"members.test.local", membersCookie, "/_moe/auth/me"},
		{"site.test.local", site, "/_moe/auth/me"},
	} {
		if r := e.do(req{host: check.host, path: check.path, header: check.h}); !strings.Contains(r.body, `"user":null`) {
			t.Errorf("%s still signed in after logout: %s", check.host, r.body)
		}
	}
	if r := e.do(req{host: "app.test.local", path: "/api/v1/me", header: cookie(bob)}); r.status != 401 {
		t.Errorf("platform still signed in: %d", r.status)
	}

	// 平台退出也会让 App 会话失效。
	carol := e.login("carol", "password-carol")
	priv := e.on("priv.test.local", carol)
	h := cookie(carol)
	h["Origin"] = platformOrigin
	e.do(req{method: "POST", host: "app.test.local", path: "/logout", header: h})
	if r := e.do(req{host: "priv.test.local", path: "/", header: priv}); r.status != 401 {
		t.Errorf("app session survived platform logout: %d", r.status)
	}
	// 退出后的 cookie 已被清除。
	if r := e.do(req{method: "POST", host: "priv.test.local", path: "/_moe/auth/logout", header: map[string]string{"Origin": "https://priv.test.local"}}); r.status != http.StatusNoContent {
		t.Errorf("logout without session: %d", r.status)
	}
}
