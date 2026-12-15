package platform

import (
	"errors"
	"net/http"
	"strings"

	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/deploy"
)

// deleteApp 删除 App 的代码、数据、KV 和文件、日志和各处记录，删除后找不回。
// 要求 ?confirm=<App 名>，避免手滑。owner 和管理员都可以；外部应用不能删。
func (h *Handler) deleteApp(w http.ResponseWriter, r *http.Request, user *auth.User) {
	id := r.PathValue("id")
	if h.opts.DeleteApp == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "deleting apps is not available"})
		return
	}
	if r.URL.Query().Get("confirm") != id {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "add ?confirm=" + id + " to confirm; deleting cannot be undone"})
		return
	}
	// 管理员删一个不存在、也没有 owner 的名字：404。
	if owner, err := h.opts.Access.Owner(r.Context(), id); err != nil {
		h.fail(w, err)
		return
	} else if h.opts.Apps.Get(id) == nil && !h.opts.Apps.AppDirExists(id) && owner == 0 {
		h.appError(w, apps.ErrUnknownApp)
		return
	}
	if h.opts.Deploys != nil && h.opts.Deploys.Busy(id) {
		h.deployError(w, deploy.ErrBusy)
		return
	}
	if err := h.opts.DeleteApp(r.Context(), id); err != nil {
		if errors.Is(err, apps.ErrExternalApp) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		h.fail(w, err)
		return
	}
	var cleanup []error
	if h.opts.Deploys != nil {
		cleanup = append(cleanup, h.opts.Deploys.Forget(r.Context(), id))
	}
	if h.opts.Notify != nil {
		cleanup = append(cleanup, h.opts.Notify.RemoveApp(r.Context(), id))
	}
	if err := errors.Join(cleanup...); err != nil {
		h.fail(w, err)
		return
	}
	h.opts.Logger.Info("app deleted", "app", id, "by", user.Username)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// setOwner 修改 App 的 owner（只有管理员）。username 为空表示改成平台的 App（没有 owner）。
func (h *Handler) setOwner(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	id := r.PathValue("id")
	app := h.opts.Apps.Get(id)
	if app == nil {
		h.appError(w, apps.ErrUnknownApp)
		return
	}
	if app.External != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": apps.ErrExternalApp.Error()})
		return
	}
	var body struct{ Username string }
	if !readJSON(w, r, &body) {
		return
	}
	var userID int64
	if name := strings.TrimSpace(body.Username); name != "" {
		user, err := h.opts.Auth.UserByName(r.Context(), name)
		if err != nil {
			h.appError(w, err)
			return
		}
		userID = user.ID
	}
	if err := h.opts.Access.SetOwner(r.Context(), id, userID); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"owner_id": userID})
}
