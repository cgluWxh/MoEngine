package gateway_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"moengine/core/internal/identity"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func legacyHash(password string) string {
	sum := sha256.Sum256([]byte("nodkitSalt" + password + "233" + password + "nodkitSalt"))
	return hex.EncodeToString(sum[:])
}

func setHash(t *testing.T, e *env, id int64, hash string) {
	t.Helper()
	if _, err := e.auth.DB().Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, id); err != nil {
		t.Fatal(err)
	}
}

func getHash(t *testing.T, e *env, id int64) string {
	t.Helper()
	var h string
	if err := e.auth.DB().QueryRow(`SELECT password_hash FROM users WHERE id = ?`, id).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// on 用平台会话走一遍 App 域名的登录流程，返回带 App 会话 cookie 的请求头。同一用户和域名只走一次。
func (e *env) on(host, platformCookie string) map[string]string {
	e.t.Helper()
	key := host + "|" + platformCookie
	if v, ok := e.appCookies[key]; ok {
		return map[string]string{"Cookie": identity.CookieName + "=" + v}
	}
	value, _ := e.appLogin(host, platformCookie, "/")
	e.appCookies[key] = value
	return map[string]string{"Cookie": identity.CookieName + "=" + value}
}

// appLogin 模拟浏览器：App /_moe/auth/login → 平台 /auth/sso → App /_moe/auth/callback。返回 App 会话 cookie 和最终跳转地址。
func (e *env) appLogin(host, platformCookie, returnTo string) (string, string) {
	e.t.Helper()
	r := e.do(req{host: host, path: "/_moe/auth/login?return_to=" + url.QueryEscape(returnTo)})
	state := responseCookie(r, "moe_login_state")
	sso, _ := url.Parse(r.header.Get("Location"))
	if r.status != http.StatusFound || state == nil || sso.Host != "app.test.local" || sso.Path != "/auth/sso" {
		e.t.Fatalf("login start on %s: %d %s", host, r.status, sso)
	}
	r = e.do(req{host: sso.Host, path: sso.RequestURI(), header: cookie(platformCookie)})
	callback, _ := url.Parse(r.header.Get("Location"))
	if r.status != http.StatusSeeOther || callback.Host != host || callback.Path != "/_moe/auth/callback" {
		e.t.Fatalf("sso on platform for %s: %d %s", host, r.status, callback)
	}
	r = e.do(req{host: host, path: callback.RequestURI(), header: map[string]string{"Cookie": "moe_login_state=" + state.Value}})
	session := responseCookie(r, identity.CookieName)
	if r.status != http.StatusSeeOther || session == nil {
		e.t.Fatalf("callback on %s: %d %s", host, r.status, r.body)
	}
	if session.Domain != "" || !session.HttpOnly || !session.Secure {
		e.t.Errorf("app cookie attributes: %+v", session)
	}
	return session.Value, r.header.Get("Location")
}

func responseCookie(r resp, name string) *http.Cookie {
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == name && c.MaxAge >= 0 {
			return c
		}
	}
	return nil
}

// delegate 让 httptest 服务器先启动、处理器稍后再装上。
type delegate struct{ h http.Handler }

func (d *delegate) ServeHTTP(w http.ResponseWriter, r *http.Request) { d.h.ServeHTTP(w, r) }
