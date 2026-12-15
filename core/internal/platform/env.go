package platform

import (
	"net/http"
	"slices"
	"strings"

	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/manifest"
	"moengine/core/internal/store"
)

// 环境变量（moe env）：给 App 进程的配置和密钥，不进代码仓库。值只在启动进程时读出，接口不会返回。
// 改动后正在运行的进程会重启，让它生效。外部应用只有 core 自己运行的（moe_external.yaml 的 run）能用；
// 它的 moe_external.yaml 里的 env 先生效，moe env 设置的覆盖同名的。

func (h *Handler) envApp(w http.ResponseWriter, r *http.Request) (*apps.App, bool) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	switch {
	case app == nil || app.Manifest == nil:
		h.appError(w, apps.ErrUnknownApp)
	case app.External != nil && !app.Manifest.HasBackend():
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "moe env only works for external apps that core runs itself (run in moe_external.yaml); a control script or a proxy-only app manages its own environment"})
	case !app.Manifest.HasBackend():
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "this app has no backend process (no run in moe.yaml)"})
	default:
		return app, true
	}
	return nil, false
}

func (h *Handler) envList(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app, ok := h.envApp(w, r)
	if !ok {
		return
	}
	names, err := h.opts.DB.AppEnvNames(r.Context(), app.ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	type item struct {
		Name      string `json:"name"`
		UpdatedAt int64  `json:"updated_at"`
	}
	list := make([]item, 0, len(names))
	for name, at := range names {
		list = append(list, item{name, at})
	}
	slices.SortFunc(list, func(a, b item) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, map[string]any{"env": list})
}

func (h *Handler) envSet(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app, ok := h.envApp(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var body struct{ Value string }
	if err := manifest.CheckEnvName(name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, store.MaxAppEnvValue+4096)
	if !readJSON(w, r, &body) {
		return
	}
	if len(body.Value) > store.MaxAppEnvValue || strings.ContainsRune(body.Value, 0) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the value is too long (16 KiB at most) or contains a NUL byte"})
		return
	}
	if err := h.opts.DB.SetAppEnv(r.Context(), app.ID, name, body.Value); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	h.envApplied(w, r, app.ID)
}

func (h *Handler) envDelete(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app, ok := h.envApp(w, r)
	if !ok {
		return
	}
	deleted, err := h.opts.DB.DeleteAppEnv(r.Context(), app.ID, r.PathValue("name"))
	if err != nil {
		h.fail(w, err)
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such variable"})
		return
	}
	h.envApplied(w, r, app.ID)
}

// envApplied 让改动生效：正在运行的进程重启。
func (h *Handler) envApplied(w http.ResponseWriter, r *http.Request, id string) {
	restarted, err := h.opts.Apps.RestartIfRunning(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "restarted": restarted})
}
