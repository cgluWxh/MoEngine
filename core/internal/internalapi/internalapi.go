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
//	POST   /v1/notify                       转发给 moe-services：{user_id, title, body, url?, data?}
//
// moe-services 用自己的 token，只能调：
//
//	GET    /v1/services/apps                         App 列表：id、显示名、moe.yaml 的 inbound
//	POST   /v1/services/apps/{id}/inbound?path=&user_id=   把一条 inbound 消息 POST 给 App 后端，原样返回响应
package internalapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/appctx"
	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
	"moengine/core/internal/cron"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
	"moengine/core/internal/services"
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
	// Services 为 nil 表示通知暂不可用。
	Services *services.Services
}

type Handler struct {
	opts     Options
	mux      *http.ServeMux
	services *http.ServeMux // moe-services 能调的接口
	client   *http.Client
}

type ctxKey struct{}

func New(opts Options) *Handler {
	h := &Handler{opts: opts, mux: http.NewServeMux()}
	m := h.mux
	m.HandleFunc("GET /v1/app", h.app)
	m.HandleFunc("GET /v1/users/{id}", h.user)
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
	h.services = http.NewServeMux()
	h.services.HandleFunc("GET /v1/services/apps", h.servicesApps)
	h.services.HandleFunc("POST /v1/services/apps/{id}/inbound", h.servicesInbound)
	h.client = &http.Client{Timeout: inboundTimeout}
	return h
}

// inboundTimeout 是 App 处理一条 inbound 消息的最长时间。
const inboundTimeout = 60 * time.Second

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	value := r.Header.Get("Authorization")
	var app *apps.App
	if len(value) > 7 && strings.EqualFold(value[:7], "bearer ") {
		token := strings.TrimSpace(value[7:])
		if h.opts.Services.IsInternalToken(token) {
			h.services.ServeHTTP(w, r)
			return
		}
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
	h.opts.Moe.ServeMoe(w, r2, &appctx.Call{App: appOf(r), Identity: id, Role: access.RoleOwner, Internal: true})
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
	if h.opts.Services == nil {
		writeError(w, http.StatusServiceUnavailable, "notifications_unavailable", "moe-services is not configured")
		return
	}
	h.opts.Services.Forward(w, r, map[string]string{"X-Moe-App-Id": appOf(r).ID})
}

// ---- 给 moe-services 的接口 ----

func (h *Handler) servicesApps(w http.ResponseWriter, r *http.Request) {
	type inbound struct {
		Prefix   string `json:"prefix,omitempty"`
		Fallback bool   `json:"fallback,omitempty"`
		Path     string `json:"path"`
	}
	type app struct {
		ID      string    `json:"id"`
		Name    string    `json:"name"`
		Inbound []inbound `json:"inbound"`
	}
	list := []app{}
	for _, a := range h.opts.Apps.List() {
		if a.Manifest == nil {
			continue
		}
		item := app{ID: a.ID, Name: a.Manifest.DisplayName(), Inbound: []inbound{}}
		for _, in := range a.Manifest.Inbound {
			item.Inbound = append(item.Inbound, inbound{Prefix: in.Prefix, Fallback: in.Fallback, Path: in.Path})
		}
		list = append(list, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": list})
}

// servicesInbound 把消息交给 App 后端：POST path，带 X-Moe-Trigger: inbound 和用户信息。
func (h *Handler) servicesInbound(w http.ResponseWriter, r *http.Request) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	path := r.URL.Query().Get("path")
	if app == nil || app.Manifest == nil || !slices.ContainsFunc(app.Manifest.Inbound, func(in manifest.Inbound) bool { return in.Path == path }) {
		writeError(w, http.StatusNotFound, "unknown_inbound", "the app does not declare this inbound path")
		return
	}
	uid, err := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id must be a number")
		return
	}
	user, err := h.opts.Auth.UserByID(r.Context(), uid)
	if errors.Is(err, auth.ErrUnknownUser) {
		writeError(w, http.StatusNotFound, "not_found", "no such user")
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	addr, ok := h.opts.Apps.Backend(app.ID)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "app_not_running", "the app backend is not running")
		return
	}
	// 读完再发，带上 Content-Length（不少简单的 HTTP 服务器不支持 chunked 请求体）。
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", err.Error())
		return
	}
	out, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://"+addr+path, bytes.NewReader(body))
	if err != nil {
		h.fail(w, err)
		return
	}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set("X-Moe-Trigger", "inbound")
	out.Header.Set("X-Moe-Request-Id", requestID())
	out.Header.Set("X-Moe-Role", "user")
	out.Header.Set("X-Moe-User-Id", strconv.FormatInt(user.ID, 10))
	out.Header.Set("X-Moe-User-Name", url.PathEscape(user.Username))
	out.Header.Set("X-Moe-Timezone", user.Timezone)
	started := time.Now()
	res, err := h.client.Do(out)
	if err != nil {
		h.opts.Apps.Log(app.ID, "inbound "+path+" error: "+err.Error())
		writeError(w, http.StatusBadGateway, "app_error", err.Error())
		return
	}
	defer res.Body.Close()
	h.opts.Apps.Log(app.ID, "inbound "+path+" "+res.Status+" ("+time.Since(started).Round(time.Millisecond).String()+")")
	if ct := res.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(res.StatusCode)
	io.Copy(w, io.LimitReader(res.Body, 1<<20))
}

func requestID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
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
