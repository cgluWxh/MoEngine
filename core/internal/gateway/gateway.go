// Package gateway 按 Host 分发请求：平台域名交给平台处理器，App 域名先做身份解析和访问控制，
// 再交给平台接口（/_moe/*，含 /_moe/auth/*）、静态文件或 App 后端。
package gateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"moengine/core/internal/access"
	"moengine/core/internal/appctx"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/relay"
	"moengine/core/internal/static"
)

// 平台写给 App 的可信请求头前缀。客户端传入的同名头一律删除。
const trustedPrefix = "X-Moe-"

// MoeAPI 处理 App 域名上的 /_moe/ 请求（KV、Files 等）。
type MoeAPI interface {
	ServeMoe(w http.ResponseWriter, r *http.Request, call *appctx.Call)
}

type Options struct {
	Apps         *apps.Manager
	Access       *access.Store
	Auth         *auth.Service
	Identity     *identity.Resolver
	PlatformHost string
	Platform     http.Handler // 平台域名上的请求
	Moe          MoeAPI       // 可为 nil
	Logger       *slog.Logger
	// Frontend 返回 App 的前端开发服务器端口（moe dev）。有它时，backend_paths（默认 /api/*）以外的请求都交给它，
	// 不再读静态文件。线上为 nil。
	Frontend func(appID string) (port int, ok bool)
}

type Gateway struct {
	opts    Options
	backend *httputil.ReverseProxy
}

type ctxKey struct{}

func New(opts Options) *Gateway {
	g := &Gateway{opts: opts}
	g.backend = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			addr := pr.In.Context().Value(ctxKey{}).(string)
			pr.SetURL(&url.URL{Scheme: "http", Host: addr})
			pr.Out.Host = pr.In.Host
			// core 在反向代理（nginx）后面：保留它写的客户端地址链，协议按对外地址写。
			pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Forwarded-Proto", opts.Identity.PublicOrigin.Scheme)
		},
		FlushInterval: -1, // SSE 和流式响应立即转发
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() != nil {
				return // 客户端已断开
			}
			opts.Logger.Warn("proxy error", "host", r.Host, "path", r.URL.Path, "error", err)
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		},
	}
	return g
}

// Hostname 去掉端口并转成小写。
func Hostname(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := Hostname(r.Host)
	if host == g.opts.PlatformHost {
		g.opts.Platform.ServeHTTP(w, r)
		return
	}
	if relay.Reserved(host, g.opts.PlatformHost) {
		if p, ok := g.opts.Platform.(interface {
			ServeRemote(http.ResponseWriter, *http.Request)
		}); ok {
			p.ServeRemote(w, r)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	app := g.opts.Apps.ForHost(host)
	if app == nil || app.Manifest == nil {
		http.Error(w, "unknown host", http.StatusMisdirectedRequest)
		return
	}
	g.serveApp(w, r, app)
}

func (g *Gateway) serveApp(w http.ResponseWriter, r *http.Request, app *apps.App) {
	mf := app.Manifest
	for name := range r.Header {
		if strings.HasPrefix(name, trustedPrefix) {
			delete(r.Header, name)
		}
	}
	if !g.opts.Apps.Enabled(app.ID) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "app is disabled", http.StatusServiceUnavailable)
		return
	}
	if app.External != nil {
		g.serveExternal(w, r, app)
		return
	}
	if g.cors(w, r, mf) {
		return
	}
	ctx := r.Context()
	id, err := g.opts.Identity.Resolve(ctx, r, app.ID)
	if err != nil {
		g.internalError(w, err)
		return
	}
	g.opts.Identity.Refresh(w, id)
	if id.Source == identity.Cookie && !identity.Safe(r.Method) && !g.opts.Identity.SameOrigin(r) {
		writeError(w, r, http.StatusForbidden, "cross_origin", "cross-origin request with a session cookie; use a token instead")
		return
	}
	role, err := g.opts.Access.RoleOf(ctx, app.ID, id.User)
	if err != nil {
		g.internalError(w, err)
		return
	}
	requestPath := r.URL.Path
	if strings.HasPrefix(requestPath, authPrefix+"/") {
		g.serveAuth(w, r, app, id, role, authPrefix)
		return
	}

	if moeapi.IsClientPath(requestPath) && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		moeapi.ServeClient(w, r)
		return
	}

	mode, _, err := g.opts.Access.Effective(ctx, app.ID, mf)
	if err != nil {
		g.internalError(w, err)
		return
	}
	if !manifest.MatchPath(mf.PublicPaths, requestPath) {
		switch access.Check(mode, role) {
		case access.LoginRequired:
			g.loginRequired(w, r, authPrefix)
			return
		case access.Forbidden:
			writeError(w, r, http.StatusForbidden, "forbidden", "you do not have access to this app")
			return
		}
	}

	if requestPath == "/_moe" || strings.HasPrefix(requestPath, "/_moe/") {
		if g.opts.Moe == nil {
			http.NotFound(w, r)
			return
		}
		call := &appctx.Call{App: appctx.App{ID: app.ID, Manifest: mf}, Identity: id, Role: role}
		if requestPath == "/_moe/v1/events" {
			call.StreamValid = func() bool {
				if !g.opts.Apps.Enabled(app.ID) || id.User == nil {
					return false
				}
				current, err := g.opts.Identity.Resolve(ctx, r, app.ID)
				if err != nil || current.User == nil || current.User.ID != id.User.ID {
					return false
				}
				currentRole, err := g.opts.Access.RoleOf(ctx, app.ID, current.User)
				if err != nil || currentRole != role {
					return false
				}
				mode, _, err := g.opts.Access.Effective(ctx, app.ID, mf)
				return err == nil && (access.Check(mode, role) == access.Allow || manifest.MatchPath(mf.PublicPaths, requestPath))
			}
		}
		g.opts.Moe.ServeMoe(w, r, call)
		return
	}

	if g.opts.Frontend != nil {
		if port, ok := g.opts.Frontend(app.ID); ok {
			backendPaths := mf.BackendPaths
			if len(backendPaths) == 0 {
				backendPaths = []string{"/api/*"}
			}
			if !mf.HasBackend() || !manifest.MatchPath(backendPaths, requestPath) {
				// 用 localhost：有些开发服务器只监听 ::1。
				g.proxy(w, r, "localhost:"+strconv.Itoa(port), id, role)
				return
			}
		}
	}

	toBackend := mf.HasBackend() && (mf.Static == "" || manifest.MatchPath(mf.BackendPaths, requestPath))
	if !toBackend {
		if mf.Static != "" {
			root := filepath.Join(app.Dir, filepath.FromSlash(mf.Static))
			if file, ok := static.Lookup(root, requestPath, mf.SPA); ok {
				static.ServeFile(w, r, file)
				return
			}
		}
		if !mf.HasBackend() {
			http.NotFound(w, r)
			return
		}
	}

	port, ok := g.opts.Apps.Running(app.ID)
	if !ok {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "app is not running", http.StatusServiceUnavailable)
		return
	}
	g.proxy(w, r, "127.0.0.1:"+strconv.Itoa(port), id, role)
}

// proxy 删除平台凭证、写可信头，然后转发。
func (g *Gateway) proxy(w http.ResponseWriter, r *http.Request, addr string, id identity.Identity, role access.Role) {
	identity.StripCredentials(r, id)
	setTrustedHeaders(r, id.User, role)
	g.backend.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, addr)))
}

func setTrustedHeaders(r *http.Request, user *auth.User, role access.Role) {
	h := r.Header
	h.Set("X-Moe-Request-Id", requestID())
	h.Set("X-Moe-Trigger", "http")
	h.Set("X-Moe-Role", string(role))
	if user != nil {
		h.Set("X-Moe-User-Id", strconv.FormatInt(user.ID, 10))
		h.Set("X-Moe-User-Name", url.PathEscape(user.Username))
		h.Set("X-Moe-Timezone", user.Timezone)
	}
}

// cors 处理 moe.yaml origins 里的跨域来源（用户脚本、外部前端，使用 Bearer token）。
// 返回 true 表示是预检请求，已经响应。
func (g *Gateway) cors(w http.ResponseWriter, r *http.Request, mf *manifest.Manifest) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || !slices.Contains(mf.Origins, origin) {
		return false
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Add("Vary", "Origin")
	if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
		return false
	}
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE")
	if requested := r.Header.Get("Access-Control-Request-Headers"); requested != "" {
		h.Set("Access-Control-Allow-Headers", requested)
	}
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
	return true
}

// 登录流程（每个 App 域名各有自己的会话 cookie）：
//
//	App /_moe/auth/login?return_to=/x
//	  → 平台 /auth/sso（已登录则立即签发授权码，否则先显示登录页）
//	  → App /_moe/auth/callback?code&state：核对 state cookie，建立挂在平台会话下的 App 会话，跳回 /x
const (
	stateCookie = "moe_login_state"
	// authPrefix 是 App / 外部应用域名上的登录接口前缀；平台只占用 /_moe/，其余路径都归程序自己。
	authPrefix = "/_moe/auth"
)

// loginPath 是 App 域名上的登录入口，登录后回到 returnTo（本域名下的路径）。
// prefix 是登录接口的路径前缀，即 authPrefix。
func loginPath(prefix, returnTo string) string {
	return prefix + "/login?return_to=" + url.QueryEscape(returnTo)
}

// localPath 只接受本域名下的路径，防止跳转到别的网站。
func localPath(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") || strings.ContainsAny(p, "\r\n") {
		return "/"
	}
	return p
}

func (g *Gateway) loginRequired(w http.ResponseWriter, r *http.Request, prefix string) {
	login := loginPath(prefix, r.URL.RequestURI())
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, login, http.StatusFound)
		return
	}
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login_required", "login_url": login})
}

func (g *Gateway) serveAuth(w http.ResponseWriter, r *http.Request, app *apps.App, id identity.Identity, role access.Role, prefix string) {
	w.Header().Set("Cache-Control", "no-store")
	switch strings.TrimPrefix(r.URL.Path, prefix) {
	case "/me":
		writeJSON(w, http.StatusOK, map[string]any{"user": id.User, "role": role})
	case "/login":
		g.startLogin(w, r, app, prefix)
	case "/callback":
		g.finishLogin(w, r, app, prefix)
	case "/logout":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()
		switch id.Source {
		case identity.Cookie:
			// 退出全部：删除平台会话和所有 App 会话。
			g.opts.Auth.DeleteSession(ctx, id.Secret())
			g.opts.Identity.ClearCookie(w)
		case identity.Bearer:
			g.opts.Auth.RevokeTokenSecret(ctx, id.Secret())
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (g *Gateway) stateCookie(w http.ResponseWriter, prefix, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: stateCookie, Value: value, Path: prefix + "/", MaxAge: maxAge, HttpOnly: true,
		Secure: g.opts.Identity.PublicOrigin.Scheme == "https", SameSite: http.SameSiteLaxMode,
	})
}

func (g *Gateway) startLogin(w http.ResponseWriter, r *http.Request, app *apps.App, prefix string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	returnTo := localPath(r.URL.Query().Get("return_to"))
	b := make([]byte, 18)
	rand.Read(b)
	state := base64.RawURLEncoding.EncodeToString(b)
	// state cookie 同时记住登录后回到哪里；多个标签页同时登录时以最后一个为准。
	g.stateCookie(w, prefix, state+"."+base64.RawURLEncoding.EncodeToString([]byte(returnTo)), 600)
	q := url.Values{
		"app_id":       {app.ID},
		"callback_url": {g.opts.Identity.OriginOf(r) + prefix + "/callback"},
		"state":        {state},
	}
	target := *g.opts.Identity.PublicOrigin
	target.Path, target.RawQuery = "/auth/sso", q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (g *Gateway) finishLogin(w http.ResponseWriter, r *http.Request, app *apps.App, prefix string) {
	q := r.URL.Query()
	var state, returnTo string
	if c, err := r.Cookie(stateCookie); err == nil {
		s, encoded, _ := strings.Cut(c.Value, ".")
		if raw, err := base64.RawURLEncoding.DecodeString(encoded); err == nil {
			state, returnTo = s, localPath(string(raw))
		}
	}
	g.stateCookie(w, prefix, "", -1)
	retry := `<p><a href="` + html.EscapeString(loginPath(prefix, returnTo)) + `">重新登录</a></p>`
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(q.Get("state"))) != 1 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>登录失败</title><p>登录已过期或不是从这个页面发起的。</p>`+retry)
		return
	}
	secret, expires, err := g.opts.Auth.ExchangeAuthCodeForSession(r.Context(), q.Get("code"), app.ID, g.opts.Identity.OriginOf(r)+prefix+"/callback", r.UserAgent())
	if err != nil {
		if !errors.Is(err, auth.ErrInvalidCode) && !errors.Is(err, auth.ErrNoSession) {
			g.internalError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>登录失败</title><p>授权码无效或已过期。</p>`+retry)
		return
	}
	g.opts.Identity.SetCookie(w, secret, expires)
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

func (g *Gateway) internalError(w http.ResponseWriter, err error) {
	g.opts.Logger.Error("gateway", "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Error(w, message, status)
		return
	}
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func requestID() string {
	var b [12]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
