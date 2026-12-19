// Package internalapi 是只给 App 后端进程用的内部接口（MOE_INTERNAL_URL，只监听本机）。
// 请求带 Authorization: Bearer $MOE_INTERNAL_TOKEN，token 由 core 在每次启动进程时生成，用来识别是哪个 App。
//
//	GET    /v1/app                          当前 App 的信息
//	GET    /v1/users/{id}                   用户名、时区
//	*      /v1/kv/...、/v1/files...          与浏览器 /_moe/v1 相同；user 作用域用 ?user_id= 指定用户
//	GET    /v1/cron                         全部任务（含 moe.yaml 的）
//	POST   /v1/cron                         创建；同名（name）的运行时任务整个替换
//	GET    /v1/cron/{id|name}
//	PATCH  /v1/cron/{id|name}               {"enabled": bool}
//	DELETE /v1/cron/{id|name}               只能删运行时任务
//	POST   /v1/notify                       发通知：{user_id, title, body, url?, data?}
package internalapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"moengine/core/internal/access"
	"moengine/core/internal/appctx"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/cron"
	"moengine/core/internal/identity"
)

// MoeAPI 是 /_moe/v1 的实现（KV、Files）。
type MoeAPI interface {
	ServeMoe(w http.ResponseWriter, r *http.Request, call *appctx.Call)
}

type Options struct {
	Apps   *apps.Manager
	Auth   *auth.Service
	Moe    MoeAPI
	Crons  *cron.Store
	Logger *slog.Logger
	// Notify 为 nil 表示通知不可用。
	Notify Notifier
}

// Notifier 处理 POST /v1/notify。线上是 notify.Service，moe dev 打印到终端。
type Notifier interface {
	ServeNotify(w http.ResponseWriter, r *http.Request, appID string)
}

type Handler struct {
	opts Options
	mux  *http.ServeMux
}

type ctxKey struct{}

func New(opts Options) *Handler {
	h := &Handler{opts: opts, mux: http.NewServeMux()}
	m := h.mux
	m.HandleFunc("GET /v1/app", h.app)
	m.HandleFunc("GET /v1/users/{id}", h.user)
	m.HandleFunc("/v1/events", h.moe)
	m.HandleFunc("/v1/events/invalidate", h.moe)
	m.HandleFunc("/v1/kv/", h.moe)
	m.HandleFunc("/v1/kv/{scope}", h.moe)
	m.HandleFunc("/v1/files", h.moe)
	m.HandleFunc("/v1/files/", h.moe)
	m.HandleFunc("GET /v1/cron", h.cronList)
	m.HandleFunc("POST /v1/cron", h.cronPut)
	m.HandleFunc("GET /v1/cron/{ref}", h.cronGet)
	m.HandleFunc("PATCH /v1/cron/{ref}", h.cronPatch)
	m.HandleFunc("DELETE /v1/cron/{ref}", h.cronDelete)
	m.HandleFunc("POST /v1/notify", h.notify)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	value := r.Header.Get("Authorization")
	var app *apps.App
	if len(value) > 7 && strings.EqualFold(value[:7], "bearer ") {
		token := strings.TrimSpace(value[7:])
		app = h.opts.Apps.AppForToken(token)
	}
	if app == nil || app.Manifest == nil {
		writeError(w, http.StatusUnauthorized, "invalid_token", "use Authorization: Bearer $MOE_INTERNAL_TOKEN")
		return
	}
	// X-Moe-App-Id 只由 core 设置。
	r.Header.Del("X-Moe-App-Id")
	h.mux.ServeHTTP(w, r.WithContext(contextWithApp(r, app)))
}

func appOf(r *http.Request) *apps.App { return r.Context().Value(ctxKey{}).(*apps.App) }

func (h *Handler) app(w http.ResponseWriter, r *http.Request) {
	app := appOf(r)
	writeJSON(w, http.StatusOK, map[string]any{"id": app.ID, "url": h.opts.Apps.AppURL(app), "hosts": app.Hosts})
}

func (h *Handler) user(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_user_id", "user id must be a number")
		return
	}
	user, err := h.opts.Auth.UserByID(r.Context(), id)
	if errors.Is(err, auth.ErrUnknownUser) {
		writeError(w, http.StatusNotFound, "not_found", "no such user")
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// moe 把 /v1/kv、/v1/files 交给 /_moe/v1 的实现，身份是 ?user_id= 指定的用户。
func (h *Handler) moe(w http.ResponseWriter, r *http.Request) {
	var id identity.Identity
	if raw := r.URL.Query().Get("user_id"); raw != "" {
		uid, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id must be a number")
			return
		}
		user, err := h.opts.Auth.UserByID(r.Context(), uid)
		if errors.Is(err, auth.ErrUnknownUser) {
			writeError(w, http.StatusNotFound, "unknown_user", "no such user")
			return
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		id.User = &user
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/_moe" + r.URL.Path
	r2.URL.RawPath = ""
	if r.URL.RawPath != "" {
		r2.URL.RawPath = "/_moe" + r.URL.RawPath
	}
	app := appOf(r)
	h.opts.Moe.ServeMoe(w, r2, &appctx.Call{App: appctx.App{ID: app.ID, Manifest: app.Manifest}, Identity: id, Role: access.RoleOwner, Internal: true})
}

// ---- cron ----

func (h *Handler) cronList(w http.ResponseWriter, r *http.Request) {
	jobs, err := h.opts.Crons.List(r.Context(), appOf(r).ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (h *Handler) cronPut(w http.ResponseWriter, r *http.Request) {
	var spec cron.Spec
	dec := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	app := appOf(r)
	if !app.Manifest.HasBackend() {
		writeError(w, http.StatusBadRequest, "no_backend", "cron jobs need an app with run")
		return
	}
	job, err := h.opts.Crons.Put(r.Context(), app.ID, spec)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_job", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// find 按数字 ID 或运行时任务的名字查找。
func (h *Handler) find(w http.ResponseWriter, r *http.Request) (cron.Job, bool) {
	appID, ref := appOf(r).ID, r.PathValue("ref")
	var job cron.Job
	var err error
	if id, perr := strconv.ParseInt(ref, 10, 64); perr == nil {
		job, err = h.opts.Crons.Get(r.Context(), appID, id)
	} else {
		job, err = h.opts.Crons.FindByKey(r.Context(), appID, ref)
	}
	if errors.Is(err, cron.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such cron job")
		return job, false
	}
	if err != nil {
		h.fail(w, err)
		return job, false
	}
	return job, true
}

func (h *Handler) cronGet(w http.ResponseWriter, r *http.Request) {
	if job, ok := h.find(w, r); ok {
		writeJSON(w, http.StatusOK, job)
	}
}

func (h *Handler) cronPatch(w http.ResponseWriter, r *http.Request) {
	job, ok := h.find(w, r)
	if !ok {
		return
	}
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || body.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_json", `body must be {"enabled": true|false}; to change a job, POST it again with the same name`)
		return
	}
	job, err := h.opts.Crons.SetEnabled(r.Context(), job.AppID, job.ID, *body.Enabled)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (h *Handler) cronDelete(w http.ResponseWriter, r *http.Request) {
	job, ok := h.find(w, r)
	if !ok {
		return
	}
	if job.Source == cron.SourceManifest {
		writeError(w, http.StatusConflict, "defined_in_manifest", "this job comes from moe.yaml; remove it there (or PATCH enabled=false)")
		return
	}
	if err := h.opts.Crons.Delete(r.Context(), job.AppID, job.ID); err != nil && !errors.Is(err, cron.ErrNotFound) {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- notify ----

func (h *Handler) notify(w http.ResponseWriter, r *http.Request) {
	if h.opts.Notify == nil {
		writeError(w, http.StatusServiceUnavailable, "notifications_unavailable", "notifications are disabled")
		return
	}
	app := appOf(r)
	if !app.Manifest.Notify {
		writeError(w, http.StatusForbidden, "notify_not_declared", "add notify: true to moe.yaml before sending notifications")
		return
	}
	h.opts.Notify.ServeNotify(w, r, app.ID)
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	h.opts.Logger.Error("internal api", "error", err)
	writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func contextWithApp(r *http.Request, app *apps.App) context.Context {
	return context.WithValue(r.Context(), ctxKey{}, app)
}
