// Package platform 处理平台域名上的请求：登录、SSO、token 交换、账号设置、控制台及其接口。
//
// 改变状态的请求要求 Origin 等于平台 origin（会话 cookie 的 CSRF 防护）；
// /api/v1/auth/exchange 由各 App 跨域调用，凭一次性授权码，不需要 cookie。
package platform

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"moengine/core/internal/version"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"moengine/core/internal/access"
	"moengine/core/internal/applog"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/console"
	"moengine/core/internal/cron"
	"moengine/core/internal/deploy"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
	"moengine/core/internal/moeapi"
	"moengine/core/internal/notify"
	"moengine/core/internal/store"
	"moengine/core/internal/supervisor"
)

//go:embed templates/*.html
var templateFiles embed.FS

// pwa 是 /console/ 下的 service worker 和 manifest。路径不能变：已有的 WebPush 订阅绑在 /console/sw.js 上。
//
//go:embed pwa
var pwaFiles embed.FS

var templates = template.Must(template.ParseFS(templateFiles, "templates/*.html"))

type Options struct {
	Apps     *apps.Manager
	Access   *access.Store
	Auth     *auth.Service
	Identity *identity.Resolver
	Logger   *slog.Logger
	Crons    *cron.Store      // 可为 nil
	Runner   *cron.Runner     // 可为 nil
	Notify   *notify.Service  // 可为 nil：通知不可用
	Deploys  *deploy.Deployer // 可为 nil：不提供部署
	// DeleteApp 删除 App 的代码、数据和各处记录（server.Core.DeleteApp）；为 nil 时不提供删除。
	DeleteApp func(ctx context.Context, id string) error
	// DB 提供 moe env 的存储；为 nil 时不提供环境变量接口。
	DB *store.Store
	// Moe 提供 moe kv / moe files（/api/v1/apps/<id>/moe/...）；为 nil 时不提供。
	Moe MoeAPI
}

type Handler struct {
	remote http.HandlerFunc
	opts   Options
	mux    *http.ServeMux
}

func New(opts Options) *Handler {
	h := &Handler{opts: opts, mux: http.NewServeMux()}
	m := h.mux
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/console/", http.StatusFound) })
	m.HandleFunc("GET /_moe/client.js", moeapi.ServeClient)
	m.HandleFunc("GET /_moe/client.mjs", moeapi.ServeClient)
	m.HandleFunc("GET /login", h.loginPage)
	m.HandleFunc("POST /login", h.loginSubmit)
	m.HandleFunc("POST /logout", h.logout)
	m.HandleFunc("GET /auth/sso", h.sso)
	m.HandleFunc("GET /auth/sso-callback", h.ssoRelay)
	m.HandleFunc("GET /auth/account", h.accountPage)
	m.HandleFunc("POST /api/v1/auth/account-code/check", h.accountCheck)
	m.HandleFunc("POST /api/v1/auth/account-code/consume", h.accountConsume)
	m.HandleFunc("POST /api/v1/auth/exchange", h.exchange)
	m.HandleFunc("OPTIONS /api/v1/auth/", h.preflight)
	m.HandleFunc("GET /api/v1/auth/me", h.authMe)

	// 控制台（React，yarn build 的产物）在 /console/。
	m.HandleFunc("GET /console", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/console/", http.StatusFound) })
	m.Handle("GET /console/", h.requirePage(console.Handler()))
	m.HandleFunc("GET /api/v1/console", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"mode": "core"})
	})
	m.HandleFunc("GET /console/sw.js", servePWA("sw.js", "text/javascript; charset=utf-8"))
	m.HandleFunc("GET /console/manifest.webmanifest", servePWA("manifest.webmanifest", "application/manifest+json"))
	m.HandleFunc("GET /console/maskable-icon.png", console.Icon)
	m.HandleFunc("GET /favicon.ico", console.Icon)

	// 通知、渠道、inbound：这里校验身份，处理在 notify 包。
	m.HandleFunc("/api/v1/notifications/", h.user(h.notifications))
	m.HandleFunc("/api/push/{token}", h.publicNotify)
	m.HandleFunc("/inbound/wechat", h.publicNotify)

	h.workbenchRoutes()
	m.HandleFunc("GET /api/v1/me", h.cliUser(h.me))
	m.HandleFunc("GET /cli/device", h.devicePage)
	m.HandleFunc("POST /cli/device", h.deviceApprove)
	m.HandleFunc("POST /api/v1/cli/device", h.deviceStart)
	m.HandleFunc("POST /api/v1/cli/device/token", h.deviceToken)
	m.HandleFunc("POST /api/v1/cli/logout", h.cliUser(h.cliLogout))
	m.HandleFunc("POST /api/v1/me/notify", h.cliUser(h.notifySelf))
	m.HandleFunc("PUT /api/v1/me/timezone", h.user(h.setTimezone))
	m.HandleFunc("GET /api/v1/me/tokens", h.user(h.tokens))
	m.HandleFunc("DELETE /api/v1/me/tokens/{id}", h.user(h.revokeToken))

	// 应用接口：/api/v1/apps/...
	{
		const base = "/api/v1/apps"
		m.HandleFunc("GET "+base, h.cliUser(h.listApps))
		m.HandleFunc("GET "+base+"/{id}", h.appOwner(h.appDetail))
		m.HandleFunc("POST "+base+"/{id}/restart", h.appOwner(h.restartApp))
		m.HandleFunc("POST "+base+"/{id}/start", h.appOwner(h.appAction(opts.Apps.Start)))
		m.HandleFunc("POST "+base+"/{id}/stop", h.appOwner(h.appAction(opts.Apps.Stop)))
		m.HandleFunc("POST "+base+"/{id}/enable", h.appOwner(h.appAction(func(ctx context.Context, id string) error {
			return opts.Apps.SetEnabled(ctx, id, true)
		})))
		m.HandleFunc("POST "+base+"/{id}/disable", h.appOwner(h.appAction(func(ctx context.Context, id string) error {
			return opts.Apps.SetEnabled(ctx, id, false)
		})))
		m.HandleFunc("PUT "+base+"/{id}/port", h.appOwner(h.setPort))
		m.HandleFunc("GET "+base+"/{id}/logs", h.appOwner(h.logs))
		m.HandleFunc("GET "+base+"/{id}/cron", h.appOwner(h.cronList))
		m.HandleFunc("PUT "+base+"/{id}/cron/{job}/enabled", h.appOwner(h.cronEnabled))
		m.HandleFunc("POST "+base+"/{id}/cron/{job}/run", h.appOwner(h.cronRun))
		m.HandleFunc("PUT "+base+"/{id}/access", h.appOwner(h.setAccess))
		m.HandleFunc("POST "+base+"/{id}/members", h.appOwner(h.addMember))
		m.HandleFunc("DELETE "+base+"/{id}/members/{user}", h.appOwner(h.removeMember))
		m.HandleFunc("DELETE "+base+"/{id}", h.appOwner(h.deleteApp))
		m.HandleFunc("PUT "+base+"/{id}/owner", h.appAdmin(h.setOwner))
		m.HandleFunc("POST "+base+"/{id}/token", h.appOwner(h.appToken))
		m.HandleFunc("GET "+base+"/{id}/data", h.appOwner(h.dataList))
		m.HandleFunc("GET "+base+"/{id}/data/file", h.appOwner(h.dataDownload))
		m.HandleFunc("POST "+base+"/{id}/data/sql", h.appOwner(h.dataSQL))
		if opts.Moe != nil {
			m.HandleFunc(base+"/{id}/moe/{rest...}", h.appOwner(h.moeProxy))
		}
		if opts.DB != nil {
			m.HandleFunc("GET "+base+"/{id}/env", h.appOwner(h.envList))
			m.HandleFunc("PUT "+base+"/{id}/env/{name}", h.appOwner(h.envSet))
			m.HandleFunc("DELETE "+base+"/{id}/env/{name}", h.appOwner(h.envDelete))
		}
		if opts.Deploys != nil {
			// 部署的权限在处理函数里判断：还不存在的 App 名任何人都可以认领。
			m.HandleFunc("POST "+base+"/{id}/deploy", h.cliUser(h.deployApp))
			m.HandleFunc("GET "+base+"/{id}/deploys", h.appOwner(h.deployList))
			m.HandleFunc("GET "+base+"/{id}/source", h.appOwner(h.sourceDownload))
		}
	}
	m.HandleFunc("POST /api/v1/admin/reload-apps", h.appAdmin(h.reloadApps))
	if opts.Deploys != nil {
		m.HandleFunc("GET /api/v1/deploys/{deploy}", h.cliUser(h.deployStatus))
		m.HandleFunc("GET /api/v1/git-key", h.cliUser(h.gitKey))
	}
	m.HandleFunc("GET /api/v1/admin/notify", h.admin(h.notifyStatus))
	m.HandleFunc("GET /api/v1/admin/users", h.admin(h.listUsers))
	m.HandleFunc("PUT /api/v1/admin/users/{id}/admin", h.admin(h.setUserAdmin))
	m.HandleFunc("POST /api/v1/admin/account-codes", h.admin(h.createAccountCode))
	return h
}

func (h *Handler) ServeRemote(w http.ResponseWriter, r *http.Request) {
	if h.remote == nil {
		http.NotFound(w, r)
		return
	}
	h.remote(w, r)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	// /api/v1/auth/exchange 凭授权码跨域调用；其余改变状态的请求必须来自平台自己的页面。
	if !identity.Safe(r.Method) && !crossOriginAllowed(r.URL.Path) && !hasToken(r) && !h.opts.Identity.SameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross_origin"})
		return
	}
	h.mux.ServeHTTP(w, r)
}

// crossOriginAllowed 列出可以跨域（或没有 Origin）调用的改变状态的接口：
// 授权码兑换，以及给外部系统用的快速通知 URL 和微信公众号回调（自己校验 token / 签名）。
func crossOriginAllowed(path string) bool {
	return path == "/api/v1/auth/exchange" || path == "/inbound/wechat" || strings.HasPrefix(path, "/api/push/") ||
		path == "/api/v1/cli/device" || path == "/api/v1/cli/device/token"
}

func servePWA(name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := pwaFiles.ReadFile("pwa/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(data)
	}
}

// ---- 通知 ----

func (h *Handler) notifications(w http.ResponseWriter, r *http.Request, user *auth.User) {
	if h.opts.Notify == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications_unavailable"})
		return
	}
	h.opts.Notify.ServeUser(w, r, user.ID)
}

func (h *Handler) publicNotify(w http.ResponseWriter, r *http.Request) {
	if h.opts.Notify == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications_unavailable"})
		return
	}
	h.opts.Notify.ServePublic(w, r)
}

// ---- 会话 ----

// session 返回当前浏览器会话的用户（只认 cookie，控制台不接受 token）。
func (h *Handler) session(w http.ResponseWriter, r *http.Request) (*auth.User, identity.Identity) {
	id, err := h.opts.Identity.Resolve(r.Context(), r, "")
	if err != nil {
		h.opts.Logger.Error("resolve session", "error", err)
		return nil, identity.Identity{}
	}
	if id.Source != identity.Cookie {
		return nil, identity.Identity{}
	}
	h.opts.Identity.Refresh(w, id)
	return id.User, id
}

func (h *Handler) requirePage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, _ := h.session(w, r); user == nil {
			http.Redirect(w, r, "/login?return_to="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

type userHandler func(w http.ResponseWriter, r *http.Request, user *auth.User)

func (h *Handler) user(next userHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, _ := h.session(w, r)
		if user == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login_required"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r, user)
	}
}

// cliUser 接受浏览器会话或命令行 token。带了平台 token 的请求只按 token 认身份。
func (h *Handler) cliUser(next userHandler) http.HandlerFunc {
	browser := h.user(next)
	return func(w http.ResponseWriter, r *http.Request) {
		if !hasToken(r) {
			browser(w, r)
			return
		}
		user, err := h.opts.Auth.TokenUser(r.Context(), bearerToken(r), auth.CLIApp)
		if err != nil {
			h.fail(w, err)
			return
		}
		if user == nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "login_required"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r, user)
	}
}

// appAdmin 是 App 和部署的管理接口：管理员的浏览器会话或命令行 token。
func (h *Handler) appAdmin(next userHandler) http.HandlerFunc { return h.cliUser(requireAdmin(next)) }

// canManage 表示用户能管理这个 App：管理员，或这个 App 的 owner。外部应用只有管理员能管。
func (h *Handler) canManage(ctx context.Context, id string, user *auth.User) (bool, error) {
	if user.IsAdmin {
		return true, nil
	}
	if app := h.opts.Apps.Get(id); app != nil && app.External != nil {
		return false, nil
	}
	owner, err := h.opts.Access.Owner(ctx, id)
	return owner != 0 && owner == user.ID, err
}

// appOwner 是单个 App 的管理接口（路径里的 {id}）：管理员或这个 App 的 owner。
// 别人的 App 返回 404，不泄露它存在。
func (h *Handler) appOwner(next userHandler) http.HandlerFunc {
	return h.cliUser(func(w http.ResponseWriter, r *http.Request, user *auth.User) {
		ok, err := h.canManage(r.Context(), r.PathValue("id"), user)
		if err != nil {
			h.fail(w, err)
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": apps.ErrUnknownApp.Error()})
			return
		}
		next(w, r, user)
	})
}

// admin 是账号管理接口：只认管理员的浏览器会话，命令行 token 泄露也不能改账号。
func (h *Handler) admin(next userHandler) http.HandlerFunc { return h.user(requireAdmin(next)) }

func requireAdmin(next userHandler) userHandler {
	return func(w http.ResponseWriter, r *http.Request, user *auth.User) {
		if !user.IsAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
			return
		}
		next(w, r, user)
	}
}

// safeReturn 只允许跳回平台自己的相对路径，或已注册 App 的地址。
func (h *Handler) safeReturn(raw string) string {
	if raw == "" {
		return "/console/"
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.HasPrefix(raw, "/\\") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != h.opts.Identity.PublicOrigin.Scheme || u.User != nil {
		return "/console/"
	}
	host := strings.ToLower(u.Hostname())
	if host == h.opts.Identity.PublicOrigin.Hostname() || h.opts.Apps.ForHost(host) != nil {
		return u.String()
	}
	return "/console/"
}

type loginView struct {
	ReturnTo string
	Username string
	Error    string
	AppName  string
}

func (h *Handler) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := templates.ExecuteTemplate(w, name, data); err != nil {
		h.opts.Logger.Error("render template", "name", name, "error", err)
	}
}

func (h *Handler) loginPage(w http.ResponseWriter, r *http.Request) {
	returnTo := h.safeReturn(r.URL.Query().Get("return_to"))
	if user, _ := h.session(w, r); user != nil {
		http.Redirect(w, r, returnTo, http.StatusFound)
		return
	}
	h.render(w, http.StatusOK, "login.html", loginView{ReturnTo: returnTo, AppName: h.appNameFor(returnTo)})
}

// appNameFor 在 SSO 登录页上显示是哪个 App 请求登录。
func (h *Handler) appNameFor(returnTo string) string {
	u, err := url.Parse(returnTo)
	if err != nil {
		return ""
	}
	if u.Path == "/auth/sso" {
		return u.Query().Get("app_id")
	}
	if app := h.opts.Apps.ForHost(strings.ToLower(u.Hostname())); app != nil {
		return app.ID
	}
	return ""
}

func (h *Handler) loginSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	returnTo := h.safeReturn(r.PostForm.Get("return_to"))
	username := r.PostForm.Get("username")
	user, err := h.opts.Auth.VerifyPassword(r.Context(), username, r.PostForm.Get("password"))
	if err != nil {
		view := loginView{ReturnTo: returnTo, Username: username, AppName: h.appNameFor(returnTo), Error: "用户名或密码不正确。"}
		status := http.StatusUnauthorized
		switch {
		case errors.Is(err, auth.ErrTooManyAttempts):
			view.Error, status = "失败次数过多，请 10 分钟后再试。", http.StatusTooManyRequests
		case !errors.Is(err, auth.ErrInvalidCredentials):
			h.opts.Logger.Error("login", "error", err)
			view.Error, status = "登录失败，请稍后再试。", http.StatusInternalServerError
		}
		h.render(w, status, "login.html", view)
		return
	}
	secret, expires, err := h.opts.Auth.CreateSession(r.Context(), user.ID, r.UserAgent())
	if err != nil {
		h.opts.Logger.Error("create session", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	h.opts.Identity.SetCookie(w, secret, expires)
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if _, id := h.session(w, r); id.Secret() != "" {
		h.opts.Auth.DeleteSession(r.Context(), id.Secret())
	}
	h.opts.Identity.ClearCookie(w)
	r.ParseForm()
	http.Redirect(w, r, "/login?return_to="+url.QueryEscape(h.safeReturn(r.PostForm.Get("return_to"))), http.StatusSeeOther)
}

// ---- SSO ----

// relayCallback 是平台为每个 App 提供的中继回调页地址（用户脚本等无法自带回调页的客户端使用）。
func (h *Handler) relayCallback(appID string) string {
	return h.opts.Identity.PublicOrigin.String() + "/auth/sso-callback?app=" + url.QueryEscape(appID)
}

// appOrigins 是 App 自己域名的 origin 列表。
func (h *Handler) appOrigins(app *apps.App) []string {
	origins := make([]string, 0, len(app.Hosts))
	for _, host := range app.Hosts {
		origins = append(origins, h.opts.Identity.PublicOrigin.Scheme+"://"+host+portSuffix(h.opts.Identity.PublicOrigin))
	}
	return origins
}

// callbackAllowed：平台中继页、App 各域名的 /_moe/auth/callback（gateway 用它建立 App 会话）、moe.yaml 的 callbacks。
func (h *Handler) callbackAllowed(app *apps.App, callback string) bool {
	if callback == h.relayCallback(app.ID) || slices.Contains(app.Manifest.Callbacks, callback) {
		return true
	}
	const path = "/_moe/auth/callback"
	for _, origin := range h.appOrigins(app) {
		if callback == origin+path {
			return true
		}
	}
	return false
}

// sso：已登录时立即签发授权码跳回 App；否则先登录再回到这里。
func (h *Handler) sso(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	appID, callback, state := q.Get("app_id"), q.Get("callback_url"), q.Get("state")
	app := h.opts.Apps.Get(appID)
	switch {
	case app == nil || app.Manifest == nil:
		h.render(w, http.StatusNotFound, "error.html", "未知应用。")
		return
	case !h.callbackAllowed(app, callback):
		h.render(w, http.StatusBadRequest, "error.html", "回调地址未注册。")
		return
	case state == "" || len(state) > 1024:
		h.render(w, http.StatusBadRequest, "error.html", "无效的登录 state。")
		return
	}
	user, id := h.session(w, r)
	if user == nil {
		http.Redirect(w, r, "/login?return_to="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	code, err := h.opts.Auth.IssueAuthCode(r.Context(), user.ID, appID, callback, id.Secret())
	if err != nil {
		h.opts.Logger.Error("issue auth code", "error", err)
		h.render(w, http.StatusInternalServerError, "error.html", "登录失败，请稍后再试。")
		return
	}
	target, _ := url.Parse(callback)
	values := target.Query()
	values.Set("code", code)
	values.Set("state", state)
	target.RawQuery = values.Encode()
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

// ssoRelay 把授权码通过 postMessage 交给打开登录窗口的页面，只发给该 App 的来源。
func (h *Handler) ssoRelay(w http.ResponseWriter, r *http.Request) {
	app := h.opts.Apps.Get(r.URL.Query().Get("app"))
	if app == nil || app.Manifest == nil {
		h.render(w, http.StatusNotFound, "error.html", "未知应用。")
		return
	}
	origins := append(slices.Clone(app.Manifest.Origins), h.appOrigins(app)...)
	encoded, _ := json.Marshal(origins)
	h.render(w, http.StatusOK, "relay.html", template.JS(encoded))
}

func portSuffix(u *url.URL) string {
	if p := u.Port(); p != "" {
		return ":" + p
	}
	return ""
}

// preflight 允许已注册 App 的来源跨域调用 /api/v1/auth/exchange 和 /api/v1/auth/me。
func (h *Handler) preflight(w http.ResponseWriter, r *http.Request) {
	if !h.corsAllowed(w, r) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) corsAllowed(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	ok := h.opts.Apps.ForHost(strings.ToLower(u.Hostname())) != nil
	for _, app := range h.opts.Apps.List() {
		if ok {
			break
		}
		ok = app.Manifest != nil && slices.Contains(app.Manifest.Origins, origin)
	}
	if ok {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
	}
	return ok
}

func (h *Handler) exchange(w http.ResponseWriter, r *http.Request) {
	h.corsAllowed(w, r)
	var body struct {
		AppID       string `json:"app_id"`
		Code        string `json:"code"`
		CallbackURL string `json:"callback_url"`
		DeviceName  string `json:"device_name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	app := h.opts.Apps.Get(body.AppID)
	if app == nil || app.Manifest == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown_app"})
		return
	}
	if !h.callbackAllowed(app, body.CallbackURL) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_callback"})
		return
	}
	secret, tok, err := h.opts.Auth.ExchangeAuthCode(r.Context(), body.Code, body.AppID, body.CallbackURL, body.DeviceName)
	if errors.Is(err, auth.ErrInvalidCode) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_code"})
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": secret,
		"token_type":   "Bearer",
		"expires_at":   tok.ExpiresAt.Unix(),
		"app_id":       body.AppID,
		"user":         tok.User,
	})
}

// authMe 返回 token 或会话对应的用户，供跨域客户端确认登录状态。
func (h *Handler) authMe(w http.ResponseWriter, r *http.Request) {
	h.corsAllowed(w, r)
	id, err := h.opts.Identity.Resolve(r.Context(), r, "")
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if id.User == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": id.User})
}

// ---- 账号码：注册或重设密码 ----

func (h *Handler) accountPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	h.render(w, http.StatusOK, "account.html", nil)
}

func (h *Handler) accountCheck(w http.ResponseWriter, r *http.Request) {
	var body struct{ Code, Username string }
	if !readJSON(w, r, &body) {
		return
	}
	exists, err := h.opts.Auth.CheckAccountCode(r.Context(), body.Code, body.Username)
	if h.accountError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"user_exists": exists})
}

func (h *Handler) accountConsume(w http.ResponseWriter, r *http.Request) {
	var body struct{ Code, Username, Password string }
	if !readJSON(w, r, &body) {
		return
	}
	op, err := h.opts.Auth.ConsumeAccountCode(r.Context(), body.Code, body.Username, body.Password)
	if h.accountError(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"operation": op})
}

func (h *Handler) accountError(w http.ResponseWriter, err error) bool {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case err == nil:
		return false
	case errors.Is(err, auth.ErrInvalidCode):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_code"})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_input", "message": err.Error()})
	}
	return true
}

// ---- 当前用户 ----

func (h *Handler) me(w http.ResponseWriter, r *http.Request, user *auth.User) {
	writeJSON(w, http.StatusOK, map[string]any{"user": user, "server_version": version.Version})
}

func (h *Handler) setTimezone(w http.ResponseWriter, r *http.Request, user *auth.User) {
	var body struct{ Timezone string }
	if !readJSON(w, r, &body) {
		return
	}
	if err := h.opts.Auth.SetTimezone(r.Context(), user.ID, body.Timezone); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"timezone": body.Timezone})
}

func (h *Handler) tokens(w http.ResponseWriter, r *http.Request, user *auth.User) {
	list, err := h.opts.Auth.Tokens(r.Context(), user.ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	if list == nil {
		list = []auth.Token{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": list})
}

func (h *Handler) revokeToken(w http.ResponseWriter, r *http.Request, user *auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	ok, err := h.opts.Auth.RevokeToken(r.Context(), user.ID, id)
	if err != nil {
		h.fail(w, err)
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 管理：App ----

type appView struct {
	ID           string            `json:"id"`
	URL          string            `json:"url"`
	Hosts        []string          `json:"hosts"`
	Kind         string            `json:"kind"` // static | backend | static+backend | api | external
	Access       string            `json:"access"`
	AccessSource string            `json:"access_source"` // manifest | database | default
	Members      []access.Member   `json:"members"`
	Port         int               `json:"port"`
	Status       supervisor.Status `json:"status"`
	Error        string            `json:"error,omitempty"`
	Command      string            `json:"command,omitempty"`
	Dir          string            `json:"dir"`
	DataDir      string            `json:"data_dir"`
	LoadFailed   bool              `json:"load_failed"`
	Owner        string            `json:"owner,omitempty"` // 用户名；没有 = 平台的 App
	OwnerID      int64             `json:"owner_id,omitempty"`
	Enabled      bool              `json:"enabled"`
	Stopped      bool              `json:"stopped"`  // 被手动 stop
	External     bool              `json:"external"` // 外部应用（moe_external.yaml）
	// 有 core 能启停的进程（run 或 control）。
	Managed bool `json:"managed"`

	// 代码来源和最近一次部署；不提供部署时为空。
	Source     *deploy.SourceInfo `json:"source,omitempty"`
	LastDeploy *deploy.Deploy     `json:"last_deploy,omitempty"`
}

func (h *Handler) view(ctx context.Context, app *apps.App, fresh bool) (appView, error) {
	v := appView{ID: app.ID, Hosts: app.Hosts, Dir: app.Dir, DataDir: app.DataDir, Error: app.Error,
		URL: h.opts.Apps.AppURL(app), Port: h.opts.Apps.Port(ctx, app.ID), LoadFailed: app.Manifest == nil,
		Enabled: h.opts.Apps.Enabled(app.ID), Stopped: h.opts.Apps.Stopped(app.ID), External: app.External != nil}
	mf := app.Manifest
	if v.OwnerID, _ = h.opts.Access.Owner(ctx, app.ID); v.OwnerID != 0 {
		if u, err := h.opts.Auth.UserByID(ctx, v.OwnerID); err == nil {
			v.Owner = u.Username
		}
	}
	mode, source, err := h.opts.Access.Effective(ctx, app.ID, mf)
	if err != nil {
		return v, err
	}
	v.Access, v.AccessSource = string(mode), source
	if app.External != nil {
		v.Source = &deploy.SourceInfo{Type: "external"}
	} else if d := h.opts.Deploys; d != nil {
		info := d.Source(ctx, app.ID, fresh)
		v.Source = &info
		deploys, err := d.List(ctx, app.ID)
		if err != nil {
			return v, err
		}
		if len(deploys) > 0 {
			v.LastDeploy = &deploys[0]
		}
	}
	if v.Members, err = h.opts.Access.Members(ctx, app.ID); err != nil {
		return v, err
	}
	if mf == nil {
		return v, nil
	}
	v.Command = mf.Run
	if ext := app.External; ext != nil {
		v.Kind, v.Managed = "external", ext.Run != "" || ext.Control != nil
		if ext.Control != nil {
			v.Command = ext.Control.Start
		}
		if v.Managed || ext.Port != 0 {
			v.Status = h.opts.Apps.Status(app.ID)
		}
		return v, nil
	}
	v.Managed = mf.HasBackend()
	switch {
	case mf.HasBackend() && mf.Static != "":
		v.Kind = "static+backend"
	case mf.HasBackend():
		v.Kind = "backend"
	case mf.Static != "":
		v.Kind = "static"
	default:
		v.Kind = "api"
	}
	if mf.HasBackend() {
		v.Status = h.opts.Apps.Status(app.ID)
	}
	return v, nil
}

func (h *Handler) listApps(w http.ResponseWriter, r *http.Request, user *auth.User) {
	list := h.opts.Apps.List()
	views := make([]appView, 0, len(list))
	for _, app := range list {
		if ok, err := h.canManage(r.Context(), app.ID, user); err != nil {
			h.fail(w, err)
			return
		} else if !ok {
			continue
		}
		v, err := h.view(r.Context(), app, false)
		if err != nil {
			h.fail(w, err)
			return
		}
		views = append(views, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": views})
}

// appDetail 返回单个 App 的完整信息；来源信息现取（列表用的是缓存）。
func (h *Handler) appDetail(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil {
		h.appError(w, apps.ErrUnknownApp)
		return
	}
	v, err := h.view(r.Context(), app, true)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app": v})
}

func (h *Handler) reloadApps(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	writeJSON(w, http.StatusOK, h.opts.Apps.Reload(r.Context()))
}

func (h *Handler) restartApp(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	if err := h.opts.Apps.Restart(r.Context(), r.PathValue("id")); err != nil {
		h.appError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// appAction 是启用、禁用、启动、停止。
func (h *Handler) appAction(run func(ctx context.Context, id string) error) userHandler {
	return func(w http.ResponseWriter, r *http.Request, _ *auth.User) {
		if err := run(r.Context(), r.PathValue("id")); err != nil {
			h.appError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (h *Handler) setPort(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	var body struct{ Port int }
	if !readJSON(w, r, &body) {
		return
	}
	if err := h.opts.Apps.SetPort(r.Context(), r.PathValue("id"), body.Port); err != nil {
		h.appError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"port": body.Port})
}

func (h *Handler) logs(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	id := r.PathValue("id")
	if h.opts.Apps.Get(id) == nil {
		h.appError(w, apps.ErrUnknownApp)
		return
	}
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || n <= 0 {
		n = 200
	}
	lines, err := h.opts.Apps.TailLog(id, min(n, 5000))
	if err != nil {
		h.fail(w, err)
		return
	}
	if lines == nil {
		lines = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

// notifyStatus 返回通知模块是否启用、是否轮询渠道，以及日志末尾。
func (h *Handler) notifyStatus(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	if h.opts.Notify == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	n, err := strconv.Atoi(r.URL.Query().Get("n"))
	if err != nil || n <= 0 {
		n = 200
	}
	lines, err := applog.Tail(h.opts.Apps.LogPath(notify.LogID), min(n, 5000))
	if err != nil {
		h.fail(w, err)
		return
	}
	if lines == nil {
		lines = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "polling": h.opts.Notify.Polling(), "lines": lines})
}

func (h *Handler) setAccess(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil {
		h.appError(w, apps.ErrUnknownApp)
		return
	}
	var body struct{ Access string }
	if !readJSON(w, r, &body) {
		return
	}
	if err := h.opts.Access.Set(r.Context(), app.ID, app.Manifest, manifest.Access(body.Access)); err != nil {
		h.appError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"access": body.Access})
}

func (h *Handler) addMember(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil {
		h.appError(w, apps.ErrUnknownApp)
		return
	}
	var body struct{ Username string }
	if !readJSON(w, r, &body) {
		return
	}
	user, err := h.opts.Auth.UserByName(r.Context(), strings.TrimSpace(body.Username))
	if err != nil {
		h.appError(w, err)
		return
	}
	if err := h.opts.Access.AddMember(r.Context(), app.ID, user.ID); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": user.ID, "username": user.Username})
}

func (h *Handler) removeMember(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	userID, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid user id"})
		return
	}
	if err := h.opts.Access.RemoveMember(r.Context(), r.PathValue("id"), userID); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- 管理：用户 ----

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	users, err := h.opts.Auth.Users(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (h *Handler) setUserAdmin(w http.ResponseWriter, r *http.Request, me *auth.User) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	var body struct{ Admin bool }
	if !readJSON(w, r, &body) {
		return
	}
	if id == me.ID && !body.Admin {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "you cannot remove your own admin rights"})
		return
	}
	if err := h.opts.Auth.SetAdmin(r.Context(), id, body.Admin); err != nil {
		h.appError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"admin": body.Admin})
}

func (h *Handler) createAccountCode(w http.ResponseWriter, r *http.Request, me *auth.User) {
	code, expires, err := h.opts.Auth.CreateAccountCode(r.Context(), me.ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	link := h.opts.Identity.PublicOrigin.String() + "/auth/account#code=" + url.QueryEscape(code)
	writeJSON(w, http.StatusOK, map[string]any{"url": link, "expires_at": expires.Unix()})
}

// ---- 工具 ----

func (h *Handler) appError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	var taken store.ErrPortTaken
	switch {
	case errors.Is(err, apps.ErrUnknownApp), errors.Is(err, auth.ErrUnknownUser):
		status = http.StatusNotFound
	case errors.As(err, &taken), errors.Is(err, access.ErrManifestOwned), errors.Is(err, apps.ErrDisabled), errors.Is(err, apps.ErrNoProcess):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	h.opts.Logger.Error("platform", "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := decoder.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// ---- cron ----

func (h *Handler) cronJob(w http.ResponseWriter, r *http.Request) (cron.Job, bool) {
	if h.opts.Crons == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "cron_disabled"})
		return cron.Job{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("job"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_job_id"})
		return cron.Job{}, false
	}
	job, err := h.opts.Crons.Get(r.Context(), r.PathValue("id"), id)
	if errors.Is(err, cron.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return job, false
	}
	if err != nil {
		h.opts.Logger.Error("cron", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return job, false
	}
	return job, true
}

func (h *Handler) cronList(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	if h.opts.Crons == nil {
		writeJSON(w, http.StatusOK, map[string]any{"jobs": []any{}})
		return
	}
	jobs, err := h.opts.Crons.List(r.Context(), r.PathValue("id"))
	if err != nil {
		h.opts.Logger.Error("cron", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (h *Handler) cronEnabled(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	job, ok := h.cronJob(w, r)
	if !ok {
		return
	}
	var body struct{ Enabled bool }
	if !readJSON(w, r, &body) {
		return
	}
	job, err := h.opts.Crons.SetEnabled(r.Context(), job.AppID, job.ID, body.Enabled)
	if err != nil {
		h.opts.Logger.Error("cron", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// cronRun 立即执行一次，不改变计划和失败计数。
func (h *Handler) cronRun(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	job, ok := h.cronJob(w, r)
	if !ok || h.opts.Runner == nil {
		return
	}
	status, success := h.opts.Runner.RunNow(r.Context(), job)
	h.opts.Apps.Log(job.AppID, "cron "+job.Key+" run manually: "+status)
	writeJSON(w, http.StatusOK, map[string]any{"ok": success, "status": status})
}
