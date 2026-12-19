package platform

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/appctx"
	"moengine/core/internal/auth"
	"moengine/core/internal/identity"
)

// MoeAPI 是 /_moe/v1 的实现（KV、Files）。
type MoeAPI interface {
	ServeMoe(w http.ResponseWriter, r *http.Request, call *appctx.Call)
}

// shortTokenTTL 是 moe curl 用的 App token 的有效期。
const shortTokenTTL = 5 * time.Minute

// moeProxy 让 App 的 owner 和管理员用命令行读写这个 App 的 KV 和 Files（moe kv、moe files）：
// /api/v1/apps/<id>/moe/<path> 对应 App 域名上的 /_moe/v1/<path>，但不受访问限制，
// user 作用域用 ?user=<用户名> 或 ?user_id=<ID> 指定用户，和后端的内部接口一样。
func (h *Handler) moeProxy(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil || app.Manifest == nil || app.External != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown_app"})
		return
	}
	var id identity.Identity
	q := r.URL.Query()
	var target auth.User
	var err error
	switch {
	case q.Get("user_id") != "":
		uid, perr := strconv.ParseInt(q.Get("user_id"), 10, 64)
		if perr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "user_id must be a number"})
			return
		}
		target, err = h.opts.Auth.UserByID(r.Context(), uid)
	case q.Get("user") != "":
		target, err = h.opts.Auth.UserByName(r.Context(), q.Get("user"))
	}
	if err != nil {
		if err == auth.ErrUnknownUser {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such user"})
			return
		}
		h.fail(w, err)
		return
	}
	if target.ID != 0 {
		id.User = &target
	}
	prefix := "/api/v1/apps/" + app.ID + "/moe/"
	escaped, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	plain, err := url.PathUnescape(escaped)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path, r2.URL.RawPath = "/_moe/v1/"+plain, "/_moe/v1/"+escaped
	h.opts.Moe.ServeMoe(w, r2, &appctx.Call{App: appctx.App{ID: app.ID, Manifest: app.Manifest}, Identity: id, Role: access.RoleOwner, Internal: true})
}

// appToken 铸一个这个 App 上的短期 token，身份是调用者自己（moe curl 用它请求 App 的域名）。
// 网关照常解析它：owner 和管理员在 App 里的角色是 owner。
func (h *Handler) appToken(w http.ResponseWriter, r *http.Request, user *auth.User) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil || app.Manifest == nil || app.External != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown_app"})
		return
	}
	secret, tok, err := h.opts.Auth.CreateShortToken(r.Context(), user.ID, app.ID, shortTokenTTL)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": secret, "url": h.opts.Apps.AppURL(app), "expires_at": tok.ExpiresAt.Unix()})
}
