// Package identity 从请求里解析当前用户（会话 cookie 或 Bearer token），并负责会话 cookie 的读写、
// （cookie 一律只属于当前域名：平台和每个 App 各有自己的会话，App 会话通过静默 SSO 建立）、
// 防 CSRF 的 Origin 检查，以及转发给 App 前删除平台凭证。
package identity

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"moengine/core/internal/auth"
)

const CookieName = "moe_session"

// Source 表示身份来自哪里。
type Source int

const (
	None   Source = iota
	Cookie        // 浏览器会话，需要做 Origin 检查
	Bearer        // 平台 token
)

type Identity struct {
	User   *auth.User
	Source Source
	// cookie 续期后的新过期时间；非零时应重新下发 cookie。
	renewed time.Time
	secret  string
}

type Resolver struct {
	Auth         *auth.Service
	PublicOrigin *url.URL
}

// Resolve 解析请求的身份。appID 为空表示平台域名（token 不限 App，cookie 只认平台会话）。
// Bearer 值不是平台 token 时忽略它（留给 App 自己处理）。
func (r *Resolver) Resolve(ctx context.Context, req *http.Request, appID string) (Identity, error) {
	if value, ok := bearer(req); ok && auth.LooksLikeToken(value) {
		user, err := r.Auth.TokenUser(ctx, value, appID)
		if err != nil || user == nil {
			return Identity{}, err
		}
		return Identity{User: user, Source: Bearer, secret: value}, nil
	}
	cookie, err := req.Cookie(CookieName)
	if err != nil || cookie.Value == "" {
		return Identity{}, nil
	}
	sess, err := r.Auth.Session(ctx, cookie.Value, appID)
	if err != nil || sess == nil {
		return Identity{}, err
	}
	id := Identity{User: &sess.User, Source: Cookie, secret: cookie.Value}
	if sess.Renewed {
		id.renewed = sess.ExpiresAt
	}
	return id, nil
}

// Secret 返回本次请求使用的会话或 token 值（用于退出登录）。
func (id Identity) Secret() string { return id.secret }

// Refresh 在会话续期后重新下发 cookie。
func (r *Resolver) Refresh(w http.ResponseWriter, id Identity) {
	if !id.renewed.IsZero() {
		r.SetCookie(w, id.secret, id.renewed)
	}
}

func bearer(req *http.Request) (string, bool) {
	value := req.Header.Get("Authorization")
	if len(value) > 7 && strings.EqualFold(value[:7], "bearer ") {
		return strings.TrimSpace(value[7:]), true
	}
	return "", false
}

func (r *Resolver) SetCookie(w http.ResponseWriter, secret string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    secret,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		Secure:   r.PublicOrigin.Scheme == "https",
		SameSite: http.SameSiteLaxMode,
	})
}

func (r *Resolver) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: r.PublicOrigin.Scheme == "https", SameSite: http.SameSiteLaxMode,
	})
}

// OriginOf 返回请求所在站点的 origin（协议取平台地址的协议，主机取请求的 Host）。
func (r *Resolver) OriginOf(req *http.Request) string {
	return r.PublicOrigin.Scheme + "://" + strings.ToLower(req.Host)
}

// Safe 表示请求方法不改变状态。
func Safe(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// SameOrigin 检查改变状态的请求来自同一个站点。浏览器对 POST/PUT/DELETE 等请求总会带 Origin；
// 没有 Origin 的请求（非浏览器）不能用 cookie 写数据，应改用 token。
func (r *Resolver) SameOrigin(req *http.Request) bool {
	return req.Header.Get("Origin") == r.OriginOf(req)
}

// StripCredentials 删除平台凭证，App 后端只能看到可信的 X-Moe-* 头。
func StripCredentials(req *http.Request, id Identity) {
	if id.Source == Bearer {
		req.Header.Del("Authorization")
	}
	cookies := req.Cookies()
	if len(cookies) == 0 {
		return
	}
	kept := make([]string, 0, len(cookies))
	for _, c := range cookies {
		if c.Name != CookieName {
			kept = append(kept, c.Name+"="+c.Value)
		}
	}
	if len(kept) == len(cookies) {
		return
	}
	req.Header.Del("Cookie")
	if len(kept) > 0 {
		req.Header.Set("Cookie", strings.Join(kept, "; "))
	}
}
