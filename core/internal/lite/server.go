// Package lite serves the local console independently of Core.
package lite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
	"moengine/core/internal/console"
	"moengine/core/internal/moeapi"
)

const host = "app.localhost:4533"
const origin = "http://" + host

func Serve(ctx context.Context, open func(string), options ...string) error {
	revoke := len(options) > 0 && (options[0] == "--revoke-core" || options[0] == "--revoke-devices")
	var ln net.Listener
	if !revoke {
		listener, err := net.Listen("tcp4", "127.0.0.1:4533")
		if err != nil {
			return fmt.Errorf("moe zergit 已运行或 4533 端口已被占用: %w", err)
		}
		ln = listener
		defer ln.Close()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".moe")
	if err = os.MkdirAll(filepath.Join(dir, "scratch"), 0700); err != nil {
		return err
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return err
	}
	db, err := openDB(filepath.Join(dir, "lite.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	if revoke {
		if options[0] == "--revoke-devices" {
			_, err = db.Exec(`DELETE FROM metadata WHERE owner=1 AND key LIKE 'remote-device:%'`)
			return err
		}
		return (metadata{db, home}).put(approvalKey, "")
	}
	mux := http.NewServeMux()
	mux.Handle("GET /console/", console.Handler())
	mux.HandleFunc("GET /console/maskable-icon.png", console.Icon)
	mux.HandleFunc("GET /console/manifest.webmanifest", func(w http.ResponseWriter, _ *http.Request) {
		respond(w, map[string]string{"name": "MoEngine Lite", "start_url": "/console/", "scope": "/console/", "display": "standalone"})
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/console/", 302) })
	mux.HandleFunc("GET /api/v1/console", func(w http.ResponseWriter, _ *http.Request) { respond(w, map[string]any{"mode": "lite", "owner": 1}) })
	gate := &loginGate{next: mux}
	stores := moeapi.NewStores(filepath.Join(dir, "data"))
	defer stores.Close()
	gateway := newHosts(metadata{db, home}, gate, mux, stores)
	lines := terminal()
	gateway.bridge, gateway.username = connect(ctx, gateway.store, mux, lines, len(options) > 0)
	if ctx.Err() != nil {
		return nil
	}
	stop := routes(ctx, mux, db, home, gateway)
	defer stop()
	tokenPath := filepath.Join(dir, "zergit.token")
	if err := os.WriteFile(tokenPath, []byte(gateway.secret), 0600); err != nil {
		return err
	}
	defer os.Remove(tokenPath)
	if gateway.bridge != nil {
		gateway.startTunnel(ctx)
	}
	launch := func() {
		link := gate.issue()
		fmt.Printf("MoEngine Lite · %s/console/\n一次性登录（两分钟内有效）: %s\n按回车重新生成链接，Ctrl+C 退出。\n", origin, link)
		open(link)
	}
	server := &http.Server{Handler: gateway, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 90 * time.Second}
	go func() {
		// 等服务实际响应后再打开浏览器。
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://"+ln.Addr().String()+"/", nil)
		if err != nil {
			return
		}
		req.Host = host
		client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Lite 服务就绪检查失败:", err)
			return
		}
		resp.Body.Close()
		if b := gateway.bridge; b != nil {
			link := b.config.Server + "/console/workbench"
			fmt.Printf("Core 工作台 · %s\n按回车打开独立 Lite，Ctrl+C 退出。\n", link)
		} else {
			launch()
		}
		if lines == nil {
			return
		}
		for lines.Scan() && ctx.Err() == nil {
			if lines.Text() == "" {
				launch()
			} else if b := gateway.bridge; b != nil {
				b.confirm(lines.Text())
			}
		}
	}()
	go func() { <-ctx.Done(); _ = server.Close() }()
	if err = server.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	return nil
}

func openDB(path string) (*sql.DB, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS metadata(owner INTEGER NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY(owner,key));
 CREATE TABLE IF NOT EXISTS drafts(owner INTEGER NOT NULL, id TEXT NOT NULL, rev INTEGER NOT NULL, body TEXT NOT NULL, PRIMARY KEY(owner,id));`)
	if err == nil {
		err = migrateRelations(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type loginGate struct {
	next          http.Handler
	mu            sync.Mutex
	token, cookie string
	until         time.Time
	login         context.Context
	revoke        context.CancelFunc
}

func (g *loginGate) issue() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.token = rand.Text()
	g.until = time.Now().Add(2 * time.Minute)
	return origin + "/login#" + g.token
}
func (g *loginGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// Same-origin launch forms need a non-null Origin. Never send the
	// console path to the app host on the subsequent redirect.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-src http://*.app.localhost:4533; frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
	if r.Host != host || (r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Origin") != "") && r.Header.Get("Origin") != origin {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.URL.Path == "/login" && r.Method == "GET" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		fmt.Fprint(w, `<!doctype html><meta charset=utf-8><title>MoEngine Lite</title><p>请在运行 moe zergit 的终端按回车获取新的登录链接。</p><script>
const token=location.hash.slice(1); history.replaceState(null,'','/login');
if(token) fetch('/login',{method:'POST',body:token}).then(r=>{if(r.ok) location.replace('/console/')})
</script>`)
		return
	}
	g.mu.Lock()
	if r.URL.Path == "/login" && r.Method == "POST" {
		defer g.mu.Unlock()
		if g.token == "" || time.Now().After(g.until) || r.ContentLength != int64(len(g.token)) {
			http.Error(w, "expired", 401)
			return
		}
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Second))
		token, err := io.ReadAll(r.Body)
		if err != nil || string(token) != g.token {
			http.Error(w, "invalid", 401)
			return
		}
		g.token = ""
		if g.cookie == "" {
			g.cookie = rand.Text()
			g.login, g.revoke = context.WithCancel(context.Background())
		}
		http.SetCookie(w, &http.Cookie{Name: "moe_zergit", Value: g.cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400 * 30})
		w.WriteHeader(204)
		return
	}
	cookie, err := r.Cookie("moe_zergit")
	ok := err == nil && g.cookie != "" && cookie.Value == g.cookie
	if ok && r.Method == "POST" && r.URL.Path == "/logout" {
		g.cookie = ""
		g.revoke()
		g.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	login := g.login
	g.mu.Unlock()
	if !ok {
		if r.Method == "GET" && r.Header.Get("Sec-Fetch-Mode") == "navigate" {
			http.Redirect(w, r, "/login", 302)
		} else {
			http.Error(w, "login required", 401)
		}
		return
	}
	// Revoke open event streams on logout, without cancelling accepted Claude jobs.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(login, cancel)
	defer stop()
	g.next.ServeHTTP(w, r.WithContext(ctx))
}
