package platform

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"moengine/core/internal/auth"
	"moengine/core/internal/manifest"
)

type deviceView struct {
	Code, Name, User, Error string
	Done                    bool
}

// devicePage 是 moe login 打开的确认页。
func (h *Handler) devicePage(w http.ResponseWriter, r *http.Request) {
	user, _ := h.session(w, r)
	if user == nil {
		http.Redirect(w, r, "/login?return_to="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	view := deviceView{User: user.Username}
	if code := r.URL.Query().Get("code"); code != "" {
		device, err := h.opts.Auth.PendingDevice(r.Context(), code)
		switch {
		case errors.Is(err, auth.ErrInvalidCode) || (err == nil && device.Approved):
			view.Error = "这个登录码无效或已过期，请重新运行 moe login。"
		case err != nil:
			h.opts.Logger.Error("device page", "error", err)
			view.Error = "出错了，请稍后再试。"
		default:
			view.Code, view.Name = device.UserCode, device.Name
		}
	}
	h.render(w, http.StatusOK, "device.html", view)
}

// deviceApprove 处理确认表单；来源检查在 ServeHTTP 里。
func (h *Handler) deviceApprove(w http.ResponseWriter, r *http.Request) {
	user, _ := h.session(w, r)
	if user == nil {
		http.Error(w, "login required", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	view := deviceView{User: user.Username, Done: true}
	if err := h.opts.Auth.ApproveDevice(r.Context(), r.PostFormValue("code"), user.ID); err != nil {
		view = deviceView{User: user.Username, Error: "这个登录码无效或已过期，请重新运行 moe login。"}
	}
	h.render(w, http.StatusOK, "device.html", view)
}

func (h *Handler) deviceStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceName string `json:"device_name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	deviceCode, userCode, err := h.opts.Auth.StartDevice(r.Context(), body.DeviceName)
	if errors.Is(err, auth.ErrTooManyCodes) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	verify := *h.opts.Identity.PublicOrigin
	verify.Path, verify.RawQuery = "/cli/device", url.Values{"code": {userCode}}.Encode()
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code": deviceCode, "user_code": userCode, "verify_url": verify.String(),
		"interval": 2, "expires_in": int(auth.DeviceCodeTTL.Seconds()),
	})
}

func (h *Handler) deviceToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceCode string `json:"device_code"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	secret, tok, err := h.opts.Auth.ExchangeDevice(r.Context(), body.DeviceCode)
	switch {
	case errors.Is(err, auth.ErrDevicePending):
		writeJSON(w, http.StatusAccepted, map[string]string{"error": "authorization_pending"})
	case errors.Is(err, auth.ErrInvalidCode):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the login code expired"})
	case err != nil:
		h.fail(w, err)
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"token": secret, "username": tok.User.Username, "expires_at": tok.ExpiresAt})
	}
}

// cliLogout 吊销当前使用的命令行 token。
func (h *Handler) cliLogout(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	if !hasToken(r) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "only for command line tokens"})
		return
	}
	if err := h.opts.Auth.RevokeTokenSecret(r.Context(), bearerToken(r)); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// notifySelf 给调用者自己发一条通知（moe dev --notify）。
func (h *Handler) notifySelf(w http.ResponseWriter, r *http.Request, user *auth.User) {
	if h.opts.Notify == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "notifications_unavailable"})
		return
	}
	var body struct {
		App, Title, Body, URL string
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !manifest.ValidName(body.App) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid app name"})
		return
	}
	data := map[string]any{}
	if body.URL != "" {
		data["url"] = body.URL
	}
	if _, err := h.opts.Notify.Send(r.Context(), user.ID, body.App, body.Title, body.Body, data); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func bearerToken(r *http.Request) string {
	value := r.Header.Get("Authorization")
	if len(value) > 7 && strings.EqualFold(value[:7], "bearer ") {
		return strings.TrimSpace(value[7:])
	}
	return ""
}

// hasToken 表示请求带了平台 token。浏览器跨站请求带不上 Authorization 头（需要预检），
// 所以这种请求不做 Origin 检查；身份解析时也只认 token，不会退回到 cookie。
func hasToken(r *http.Request) bool { return auth.LooksLikeToken(bearerToken(r)) }
