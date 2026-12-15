package gateway

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"moengine/core/internal/access"
	"moengine/core/internal/apps"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
)

// externalAuthPrefix 是外部应用的登录接口前缀。/auth 留给程序自己（navidrome 就有 /auth/login）。
const externalAuthPrefix = "/_moe/auth"

// serveExternal 处理外部应用的请求：基本是原样的反向代理。
// 和 MoEngine App 不同：不拦截 /auth 和 /_moe（除了 access 不是 public 时的登录接口），
// 不写 X-Moe-* 可信头，没有静态文件、KV、cron。
func (g *Gateway) serveExternal(w http.ResponseWriter, r *http.Request, app *apps.App) {
	mode, _, err := g.opts.Access.Effective(r.Context(), app.ID, app.Manifest)
	if err != nil {
		g.internalError(w, err)
		return
	}
	var id identity.Identity
	if mode != manifest.AccessPublic {
		if id, err = g.opts.Identity.Resolve(r.Context(), r, app.ID); err != nil {
			g.internalError(w, err)
			return
		}
		g.opts.Identity.Refresh(w, id)
		if id.Source == identity.Cookie && !identity.Safe(r.Method) && !g.opts.Identity.SameOrigin(r) {
			writeError(w, r, http.StatusForbidden, "cross_origin", "cross-origin request with a session cookie; use a token instead")
			return
		}
		role, err := g.opts.Access.RoleOf(r.Context(), app.ID, id.User)
		if err != nil {
			g.internalError(w, err)
			return
		}
		if strings.HasPrefix(r.URL.Path, externalAuthPrefix+"/") {
			g.serveAuth(w, r, app, id, role, externalAuthPrefix)
			return
		}
		switch access.Check(mode, role) {
		case access.LoginRequired:
			g.loginRequired(w, r, externalAuthPrefix)
			return
		case access.Forbidden:
			writeError(w, r, http.StatusForbidden, "forbidden", "you do not have access to this app")
			return
		}
	}
	port, up := g.opts.Apps.Upstream(app)
	if !app.External.HasProxy() {
		http.NotFound(w, r)
		return
	}
	if !up {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "app is not running", http.StatusServiceUnavailable)
		return
	}
	identity.StripCredentials(r, id)
	g.backend.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, "127.0.0.1:"+strconv.Itoa(port))))
}
