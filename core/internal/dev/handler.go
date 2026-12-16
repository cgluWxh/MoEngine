//go:build !windows

package dev

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"moengine/core/internal/apps"
	"moengine/core/internal/cron"
	"moengine/core/internal/gateway"
	"moengine/core/internal/identity"
	"moengine/core/internal/manifest"
	"moengine/core/internal/notify"
)

const (
	userCookie    = "moe_dev_user"
	userHeader    = "X-Dev-User" // curl 等非浏览器请求用它指定身份
	controlHeader = "X-Moe-Dev"  // 控制接口的写请求必须带；跨站页面带不上自定义头
)

// local 表示请求的 Host 是本机地址，挡住 DNS rebinding。
func local(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost")
}

// localPath 只接受本站路径。
func localPath(p string) string {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.HasPrefix(p, "/\\") {
		return "/"
	}
	return p
}

func (d *devServer) handler() http.Handler {
	platform := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "moe dev has no platform pages", http.StatusNotFound)
	})
	next := d.core.Gateway(platform, d.frontendFor)
	control := d.control()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := gateway.Hostname(r.Host)
		if !local(host) {
			http.Error(w, "moe dev only serves local hostnames", http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/__dev/") {
			control.ServeHTTP(w, r)
			return
		}
		app := d.core.Apps.ForHost(host)
		if app == nil {
			// http://localhost:3000 之类的地址跳到 App 的域名。
			if a := d.app(); a != nil && r.Method == http.MethodGet && host != platformHost {
				http.Redirect(w, r, d.core.Apps.AppURL(a)+r.URL.RequestURI(), http.StatusFound)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		name := d.userOf(r)
		if r.Header.Get(userHeader) != "" {
			r.Header.Del(userHeader)
			if r.Header.Get("Origin") == "" {
				r.Header.Set("Origin", d.core.Identity.OriginOf(r))
			}
		}
		switch r.URL.Path {
		case "/_moe/auth/login":
			returnTo := localPath(r.URL.Query().Get("return_to"))
			if name == guest {
				picker(w, returnTo)
				return
			}
			http.Redirect(w, r, returnTo, http.StatusFound)
			return
		case "/_moe/auth/logout":
			if r.Method == http.MethodPost {
				setUser(w, guest)
			}
		}
		if err := d.sign(r, app, name); err != nil {
			fmt.Fprintln(d.out, "dev session:", err)
			http.Error(w, "dev session failed", http.StatusInternalServerError)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (d *devServer) userOf(r *http.Request) string {
	if name := r.Header.Get(userHeader); validUser(name) {
		return name
	}
	if c, err := r.Cookie(userCookie); err == nil && validUser(c.Value) {
		return c.Value
	}
	return d.opts.User
}

// sign 把请求里的会话换成 name 在这个 App 上的会话，之后 gateway 按正常流程处理。
func (d *devServer) sign(r *http.Request, app *apps.App, name string) error {
	var cookies []string
	for _, c := range r.Cookies() {
		if c.Name != identity.CookieName && c.Name != userCookie {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
	}
	// 自带 Bearer token 的请求按 token 认身份。
	if name != guest && r.Header.Get("Authorization") == "" {
		secret, err := d.session(r.Context(), app, name, d.core.Identity.OriginOf(r))
		if err != nil {
			return err
		}
		cookies = append(cookies, identity.CookieName+"="+secret)
	}
	r.Header.Del("Cookie")
	if len(cookies) > 0 {
		r.Header.Set("Cookie", strings.Join(cookies, "; "))
	}
	return nil
}

// session 返回有效的 App 会话，没有就按线上的流程建一个（平台会话 → 授权码 → App 会话）。
func (d *devServer) session(ctx context.Context, app *apps.App, name, origin string) (string, error) {
	d.sessionsMu.Lock()
	defer d.sessionsMu.Unlock()
	key := name + "\x00" + app.ID
	a := d.core.Auth
	if secret := d.sessions[key]; secret != "" {
		if s, err := a.Session(ctx, secret, app.ID); err != nil {
			return "", err
		} else if s != nil {
			return secret, nil
		}
	}
	user := d.users[name]
	platform, _, err := a.CreateSession(ctx, user.ID, "moe dev")
	if err != nil {
		return "", err
	}
	callback := origin + "/_moe/auth/callback"
	code, err := a.IssueAuthCode(ctx, user.ID, app.ID, callback, platform)
	if err != nil {
		return "", err
	}
	secret, _, err := a.ExchangeAuthCodeForSession(ctx, code, app.ID, callback, "moe dev")
	if err != nil {
		return "", err
	}
	d.sessions[key] = secret
	return secret, nil
}

func setUser(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: userCookie, Value: name, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func picker(w http.ResponseWriter, returnTo string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>moe dev</title><h3>选择身份</h3><ul>`)
	for _, name := range []string{"owner", "alice", "bob", guest} {
		link := "/__dev/user?name=" + name + "&return_to=" + url.QueryEscape(returnTo)
		fmt.Fprintf(w, `<li><a href="%s">%s</a></li>`, html.EscapeString(link), name)
	}
	io.WriteString(w, `</ul>`)
}

// control 是 /__dev/ 下的控制接口：切换身份、触发定时任务、模拟 inbound。
func (d *devServer) control() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /__dev/user", func(w http.ResponseWriter, r *http.Request) {
		name, returnTo := r.URL.Query().Get("name"), localPath(r.URL.Query().Get("return_to"))
		if !validUser(name) {
			picker(w, returnTo)
			return
		}
		setUser(w, name)
		http.Redirect(w, r, returnTo, http.StatusFound)
	})
	m.HandleFunc("GET /__dev/cron", d.cronList)
	m.HandleFunc("POST /__dev/cron/run", d.cronRun)
	m.HandleFunc("POST /__dev/inbound", d.inbound)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !identity.Safe(r.Method) && r.Header.Get(controlHeader) == "" {
			http.Error(w, controlHeader+" header required", http.StatusForbidden)
			return
		}
		m.ServeHTTP(w, r)
	})
}

func (d *devServer) jobs(ctx context.Context) ([]cron.Job, error) {
	app := d.app()
	if app == nil {
		return nil, nil
	}
	return d.core.Crons.List(ctx, app.ID)
}

func (d *devServer) cronList(w http.ResponseWriter, r *http.Request) {
	jobs, err := d.jobs(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"jobs": jobs})
}

func (d *devServer) cronRun(w http.ResponseWriter, r *http.Request) {
	ref := r.URL.Query().Get("ref")
	jobs, err := d.jobs(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 先按名字找，再按路径找。
	i := slices.IndexFunc(jobs, func(j cron.Job) bool { return j.Key == ref })
	if i < 0 {
		i = slices.IndexFunc(jobs, func(j cron.Job) bool { return j.Path == ref })
	}
	if i < 0 {
		writeError(w, http.StatusNotFound, "no cron job named "+strconv.Quote(ref))
		return
	}
	status, ok := d.core.Runner.RunNow(r.Context(), jobs[i])
	d.core.Apps.Log(jobs[i].AppID, fmt.Sprintf("cron %s %s %s", jobs[i].Key, jobs[i].Path, status))
	writeJSON(w, map[string]any{"status": status, "ok": ok})
}

// match 按平台的规则选 inbound 声明：最长的匹配前缀，其次 fallback。返回去掉前缀后的正文。
func match(declared []manifest.Inbound, text string) (manifest.Inbound, string, bool) {
	var best manifest.Inbound
	found := false
	for _, in := range declared {
		switch {
		case in.Fallback:
			if !found {
				best, found = in, true
			}
		case strings.HasPrefix(text, in.Prefix):
			if !found || best.Fallback || len(in.Prefix) > len(best.Prefix) {
				best, found = in, true
			}
		}
	}
	return best, strings.TrimPrefix(text, best.Prefix), found
}

func (d *devServer) inbound(w http.ResponseWriter, r *http.Request) {
	var body struct{ Text, User string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	name := body.User
	if name == "" {
		name = d.opts.User
	}
	user, ok := d.users[name]
	if !ok {
		writeError(w, http.StatusBadRequest, "inbound needs a signed-in user: owner, alice or bob")
		return
	}
	app := d.app()
	if app == nil || app.Manifest == nil {
		writeError(w, http.StatusServiceUnavailable, "app not loaded")
		return
	}
	declared, text, found := match(app.Manifest.Inbound, body.Text)
	if !found {
		writeError(w, http.StatusNotFound, "no inbound route matches this text")
		return
	}
	var prefix any
	if !declared.Fallback {
		prefix = declared.Prefix
	}
	message, _ := json.Marshal(map[string]any{
		"text": text, "channel": "dev", "prefix": prefix, "sender_id": "dev", "endpoint_id": "dev",
		"external_message_id": strconv.FormatInt(time.Now().UnixNano(), 10), "raw": map[string]any{},
	})
	reply, err := notify.CoreApps{Manager: d.core.Apps, Auth: d.core.Auth}.Invoke(r.Context(), app.ID, declared.Path, user.ID, message)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]any{"path": declared.Path, "reply": reply})
}

// ServeNotify 处理 App 的 POST /v1/notify：校验和线上一致，内容打印在终端。
func (d *devServer) ServeNotify(w http.ResponseWriter, r *http.Request, appID string) {
	var body struct {
		UserID json.Number    `json:"user_id"`
		Title  string         `json:"title"`
		Body   string         `json:"body"`
		URL    string         `json:"url"`
		Data   map[string]any `json:"data"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.UseNumber()
	decodeErr := decoder.Decode(&body)
	userID, err := strconv.ParseInt(body.UserID.String(), 10, 64)
	if decodeErr != nil || err != nil {
		writeError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	if strings.TrimSpace(body.Body) == "" {
		writeError(w, http.StatusBadRequest, "body must be between 1 and 10000 characters")
		return
	}
	user, err := d.core.Auth.UserByID(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusNotFound, "unknown user")
		return
	}
	if d.opts.Forward != nil {
		// 服务器会给标题加 App 名，这里传原标题。
		if err := d.opts.Forward(r.Context(), appID, strings.TrimSpace(body.Title), body.Body, body.URL); err != nil {
			fmt.Fprintln(d.out, "notify: forwarding failed:", err)
		}
	}
	title := strings.TrimSpace(body.Title)
	if app := d.app(); title != "" && app != nil && app.Manifest != nil {
		title = app.Manifest.DisplayName() + ": " + title
	}
	line := fmt.Sprintf("notify → %s: %s | %s", user.Username, title, body.Body)
	if body.URL != "" {
		line += " (" + body.URL + ")"
	}
	fmt.Fprintln(d.out, line)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{"notification": map[string]any{
		"user_id": userID, "app_id": appID, "title": title, "body": body.Body, "created_at": time.Now().Unix(),
	}})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
