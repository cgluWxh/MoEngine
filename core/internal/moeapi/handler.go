// Package moeapi 实现 App 域名上的 /_moe/v1（KV、Files）和浏览器客户端 /_moe/client.js。
//
// 作用域：
//   - user：当前登录用户私有，只有本人能读写。
//   - app：整个 App 共享。按 key 读取 / 按 ID 下载：能访问 App 的人都可以；
//     列举：owner 和成员；写入和删除：按 moe.yaml 的 kv.app_write（anyone / login / members）。
//     所以随机 key 或文件 ID 可以当作分享链接使用。
package moeapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"moengine/core/internal/access"
	"moengine/core/internal/appctx"
	"moengine/core/internal/manifest"
)

type Handler struct {
	KV     *KV
	Files  *Files
	Logger *slog.Logger
}

type scope struct {
	name  string
	owner int64
}

func (h *Handler) ServeMoe(w http.ResponseWriter, r *http.Request, call *appctx.Call) {
	w.Header().Set("Cache-Control", "no-store")
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), "/_moe/v1/")
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "unknown platform path")
		return
	}
	switch {
	case rest == "events":
		h.events(w, r, call)
	case rest == "events/invalidate":
		h.invalidate(w, r, call)
	case rest == "kv/user" || rest == "kv/app":
		h.kvList(w, r, call, strings.TrimPrefix(rest, "kv/"))
	case strings.HasPrefix(rest, "kv/user/") || strings.HasPrefix(rest, "kv/app/"):
		name, rawKey, _ := strings.Cut(strings.TrimPrefix(rest, "kv/"), "/")
		key, err := url.PathUnescape(rawKey)
		if err != nil || !validKey(key) {
			writeError(w, http.StatusBadRequest, "invalid_key", "keys are 1-512 bytes of UTF-8 without control characters")
			return
		}
		h.kvItem(w, r, call, name, key)
	case rest == "files":
		switch r.Method {
		case http.MethodGet:
			h.filesList(w, r, call)
		case http.MethodPost:
			h.upload(w, r, call)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case strings.HasPrefix(rest, "files/") && !strings.Contains(strings.TrimPrefix(rest, "files/"), "/"):
		h.fileItem(w, r, call, strings.TrimPrefix(rest, "files/"))
	default:
		writeError(w, http.StatusNotFound, "not_found", "unknown platform path")
	}
}

// resolveScope 把作用域名换成存储主人；user 作用域要求登录。
func resolveScope(w http.ResponseWriter, call *appctx.Call, name string) (scope, bool) {
	switch name {
	case "app":
		return scope{name: "app"}, true
	case "user":
		if call.Identity.User == nil {
			if call.Internal {
				writeError(w, http.StatusBadRequest, "user_id_required", "the user scope needs ?user_id=")
				return scope{}, false
			}
			writeError(w, http.StatusUnauthorized, "login_required", "the user scope needs a signed-in user")
			return scope{}, false
		}
		return scope{name: "user", owner: call.Identity.User.ID}, true
	}
	writeError(w, http.StatusBadRequest, "invalid_scope", "scope must be user or app")
	return scope{}, false
}

func isMember(role access.Role) bool { return role == access.RoleOwner || role == access.RoleMember }

// canList：owner、成员和内部调用可以列举 app 作用域。
func canList(call *appctx.Call) bool { return call.Internal || isMember(call.Role) }

// canWriteApp 按 kv.app_write 判断能否写 app 作用域。
func canWriteApp(call *appctx.Call) bool {
	if call.Internal {
		return true
	}
	switch call.App.Manifest.KV.AppWrite {
	case manifest.KVAnyone:
		return true
	case manifest.KVLogin:
		return call.Identity.User != nil
	default:
		return isMember(call.Role)
	}
}

func denyAppWrite(w http.ResponseWriter, call *appctx.Call) bool {
	if canWriteApp(call) {
		return false
	}
	if call.Identity.User == nil {
		writeError(w, http.StatusUnauthorized, "login_required", "sign in to change shared data")
	} else {
		writeError(w, http.StatusForbidden, "forbidden", "only members can change shared data")
	}
	return true
}

// ---- KV ----

func (h *Handler) kvList(w http.ResponseWriter, r *http.Request, call *appctx.Call, name string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	sc, ok := resolveScope(w, call, name)
	if !ok {
		return
	}
	if sc.name == "app" && !canList(call) {
		writeError(w, http.StatusForbidden, "forbidden", "only members can list shared keys")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	var after int64
	if q.Has("updated_after") {
		v, err := strconv.ParseInt(q.Get("updated_after"), 10, 64)
		if err != nil || v < 0 {
			writeError(w, 400, "invalid_updated_after", "updated_after must be Unix milliseconds")
			return
		}
		after = v
	}
	items, next, err := h.KV.ListAfter(r.Context(), call.App.ID, sc.owner, q.Get("prefix"), q.Get("cursor"), limit, q.Get("values") == "1", after)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

// versionCondition 读取 If-Match（版本号）或 If-None-Match: *（只在不存在时写入）。
func versionCondition(r *http.Request) (int64, bool) {
	if r.Header.Get("If-None-Match") == "*" {
		return -1, true
	}
	value := strings.Trim(r.Header.Get("If-Match"), `" `)
	if value == "" {
		return 0, true
	}
	v, err := strconv.ParseInt(value, 10, 64)
	return v, err == nil && v > 0
}

func (h *Handler) kvItem(w http.ResponseWriter, r *http.Request, call *appctx.Call, name, key string) {
	sc, ok := resolveScope(w, call, name)
	if !ok {
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		e, err := h.KV.Get(ctx, call.App.ID, sc.owner, key)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "no such key")
			return
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		w.Header().Set("ETag", `"`+strconv.FormatInt(e.Version, 10)+`"`)
		writeJSON(w, http.StatusOK, e)
	case http.MethodPut:
		if sc.name == "app" && denyAppWrite(w, call) {
			return
		}
		cond, ok := versionCondition(r)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_if_match", "If-Match must be a version number")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxValueBytes))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "values are limited to 1 MiB")
			return
		}
		if !json.Valid(body) {
			writeError(w, http.StatusBadRequest, "invalid_json", "the request body must be a JSON value")
			return
		}
		e, err := h.KV.Put(ctx, call.App.ID, sc.owner, key, body, cond)
		if errors.Is(err, ErrVersionMismatch) {
			writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "version_mismatch", "version": e.Version})
			return
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		w.Header().Set("ETag", `"`+strconv.FormatInt(e.Version, 10)+`"`)
		writeJSON(w, http.StatusOK, e)
	case http.MethodDelete:
		if sc.name == "app" && denyAppWrite(w, call) {
			return
		}
		cond, ok := versionCondition(r)
		if !ok || cond < 0 {
			writeError(w, http.StatusBadRequest, "invalid_if_match", "If-Match must be a version number")
			return
		}
		err := h.KV.Delete(ctx, call.App.ID, sc.owner, key, cond)
		switch {
		case errors.Is(err, ErrVersionMismatch):
			writeJSON(w, http.StatusPreconditionFailed, map[string]any{"error": "version_mismatch"})
		case err != nil && !errors.Is(err, ErrNotFound):
			h.fail(w, err)
		default:
			w.WriteHeader(http.StatusNoContent) // 删除不存在的 key 也算成功
		}
	default:
		methodNotAllowed(w, "GET, HEAD, PUT, DELETE")
	}
}

// ---- Files ----

func (h *Handler) filesList(w http.ResponseWriter, r *http.Request, call *appctx.Call) {
	q := r.URL.Query()
	sc, ok := resolveScope(w, call, defaultScope(q.Get("scope")))
	if !ok {
		return
	}
	if sc.name == "app" && !canList(call) {
		writeError(w, http.StatusForbidden, "forbidden", "only members can list shared files")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, next, err := h.Files.List(r.Context(), call.App.ID, sc.owner, q.Get("cursor"), limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	for i := range list {
		list[i].Scope = sc.name
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": list, "next_cursor": next})
}

func defaultScope(s string) string {
	if s == "" {
		return "user"
	}
	return s
}

// upload 接受 multipart（字段名 file，流式读取不进内存）或原始请求体（?name= 指定文件名）。
func (h *Handler) upload(w http.ResponseWriter, r *http.Request, call *appctx.Call) {
	sc, ok := resolveScope(w, call, defaultScope(r.URL.Query().Get("scope")))
	if !ok {
		return
	}
	if sc.name == "app" && denyAppWrite(w, call) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.Files.maxBytes+1<<20)
	var (
		body        io.Reader
		name        = r.URL.Query().Get("name")
		contentType = r.Header.Get("Content-Type")
	)
	if mt, _, _ := mime.ParseMediaType(contentType); mt == "multipart/form-data" {
		reader, err := r.MultipartReader()
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_multipart", err.Error())
			return
		}
		for {
			part, err := reader.NextPart()
			if err != nil {
				writeError(w, http.StatusBadRequest, "missing_file", "multipart body needs a part named file")
				return
			}
			if part.FormName() == "file" {
				if name == "" {
					name = part.FileName()
				}
				contentType, body = part.Header.Get("Content-Type"), part
				break
			}
			part.Close()
		}
	} else {
		body = r.Body
	}
	var userID int64
	if call.Identity.User != nil {
		userID = call.Identity.User.ID
	}
	file, err := h.Files.Save(r.Context(), call.App.ID, sc.owner, userID, name, contentType, body)
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, ErrTooLarge) || errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the file is too large")
		return
	case err != nil:
		h.fail(w, err)
		return
	}
	file.Scope = sc.name
	writeJSON(w, http.StatusCreated, file)
}

// inlineTypes 可以在浏览器里直接显示的类型；其余一律作为附件下载。
func inline(mt string) bool {
	switch {
	case mt == "image/svg+xml":
		return false
	case strings.HasPrefix(mt, "image/"), strings.HasPrefix(mt, "audio/"), strings.HasPrefix(mt, "video/"),
		mt == "application/pdf", mt == "text/plain":
		return true
	}
	return false
}

func (h *Handler) fileItem(w http.ResponseWriter, r *http.Request, call *appctx.Call, id string) {
	ctx := r.Context()
	file, err := h.Files.Get(ctx, call.App.ID, id)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	file.Scope = "app"
	if file.owner != 0 {
		file.Scope = "user"
		if call.Internal {
			file.UserID = file.owner
		}
		// 别人的私有文件按不存在处理，不暴露 ID 是否有效。
		if !call.Internal && (call.Identity.User == nil || call.Identity.User.ID != file.owner) {
			writeError(w, http.StatusNotFound, "not_found", "no such file")
			return
		}
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if r.URL.Query().Get("meta") == "1" {
			writeJSON(w, http.StatusOK, file)
			return
		}
		f, err := h.Files.Open(file)
		if err != nil {
			h.fail(w, err)
			return
		}
		defer f.Close()
		hd := w.Header()
		hd.Set("Content-Type", file.Mime)
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'")
		hd.Set("Cache-Control", "private, max-age=31536000, immutable")
		hd.Set("ETag", `"`+file.sha+`"`)
		disposition := "attachment"
		if inline(file.Mime) && r.URL.Query().Get("download") != "1" {
			disposition = "inline"
		}
		hd.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": file.Name}))
		http.ServeContent(w, r, "", timeFromMillis(file.CreatedAt), f)
	case http.MethodDelete:
		if file.owner == 0 && denyAppWrite(w, call) {
			return
		}
		if err := h.Files.Delete(ctx, file); err != nil {
			h.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		methodNotAllowed(w, "GET, HEAD, DELETE")
	}
}

func timeFromMillis(ms int64) time.Time { return time.UnixMilli(ms) }

func (h *Handler) fail(w http.ResponseWriter, err error) {
	h.Logger.Error("moe api", "error", err)
	writeError(w, http.StatusInternalServerError, "internal_error", "internal error")
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
