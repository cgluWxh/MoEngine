package platform

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"moengine/core/internal/auth"
	"moengine/core/internal/relay"
)

type tunnel struct {
	session   *yamux.Session
	directory relay.Directory
	proxy     *httputil.ReverseProxy
}

func (h *Handler) tunnelRoutes(mu *sync.Mutex, nodes map[string]*localNode) {
	core := h.opts.Identity.PublicOrigin
	h.remote = func(w http.ResponseWriter, r *http.Request) {
		label, id := relay.Parse((&url.URL{Host: r.Host}).Hostname(), relay.Domain(core))
		if id == "" || r.Host != relay.Host(core, label, id) || r.Method == "CONNECT" || r.Header.Get("Upgrade") != "" && !appSocket(r, label) {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		var t *tunnel
		if n := nodes[id]; n != nil && time.Now().Before(n.until) {
			t = n.link
		}
		mu.Unlock()
		if t == nil {
			http.Error(w, "Lite offline", 503)
			return
		}
		t.proxy.ServeHTTP(w, r)
	}
	h.mux.HandleFunc("GET "+relay.Path, h.cliUser(func(w http.ResponseWriter, r *http.Request, u *auth.User) {
		key := r.Header.Get(relay.Proof)
		id := relay.ID(u.ID, key)
		device := sha256.Sum256([]byte(bearerToken(r)))
		mu.Lock()
		n := nodes[id]
		ok := n != nil && n.owner == u.ID && n.device == device && time.Now().Before(n.until)
		mu.Unlock()
		if !ok || !hasToken(r) || len(key) != 26 || r.Header.Get("Origin") != "" {
			http.Error(w, "unregistered node", 403)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		session, err := relay.Mux(r.Context(), ws, false)
		if err != nil {
			return
		}
		defer session.Close()
		timeout := time.AfterFunc(10*time.Second, func() { session.Close() })
		control, err := session.Accept()
		timeout.Stop()
		if err != nil {
			return
		}
		defer control.Close()
		link := &tunnel{session: session, proxy: tunnelProxy(session)}
		installed := false
		defer func() {
			mu.Lock()
			if n.link == link {
				n.link = nil
			}
			mu.Unlock()
		}()
		for {
			control.SetReadDeadline(time.Now().Add(40 * time.Second))
			var size uint32
			if binary.Read(control, binary.BigEndian, &size) != nil || size > 4<<20 {
				return
			}
			buf := make([]byte, size)
			if _, err := io.ReadFull(control, buf); err != nil {
				return
			}
			var d relay.Directory
			if json.Unmarshal(buf, &d) != nil || len(d.Name) > 256 {
				return
			}
			mu.Lock()
			if nodes[id] != n || time.Now().After(n.until) || (installed && n.link != link) {
				mu.Unlock()
				return
			}
			old := n.link
			link.directory = d
			n.link = link
			installed = true
			mu.Unlock()
			if old != nil && old != link {
				old.session.Close()
			}
		}
	}))
}

// Only an app may hold a WebSocket, never the workbench itself.
func appSocket(r *http.Request, label string) bool {
	return label != "w" && r.Method == "GET" && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// A request gets its own stream. No host lookup, local TCP dial or retries.
func tunnelProxy(s *yamux.Session) *httputil.ReverseProxy {
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, ResponseHeaderTimeout: 60 * time.Second, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return s.Open()
	}}
	return &httputil.ReverseProxy{Transport: tr, FlushInterval: -1, Rewrite: func(p *httputil.ProxyRequest) {
		p.Out.URL.Scheme = "http"
		p.Out.URL.Host = p.In.Host
		p.Out.Host = p.In.Host
		p.Out.Header.Del("Authorization")
		p.Out.Header.Del(relay.Proof)
		p.Out.Header.Del("Cookie")
		for _, c := range p.In.Cookies() {
			if c.Name == "__Host-moe-remote" || c.Name == "__Host-moe-app" {
				p.Out.AddCookie(c)
			}
		}
	}, ModifyResponse: func(res *http.Response) error {
		if res.StatusCode == 101 && !strings.EqualFold(res.Request.Header.Get("Upgrade"), "websocket") {
			return errors.New("unexpected upgrade")
		}
		cookies := res.Cookies()
		res.Header.Del("Set-Cookie")
		res.Header.Del("Clear-Site-Data")
		res.Header.Del("Service-Worker-Allowed")
		for _, c := range cookies {
			if c.Domain == "" && c.Secure && c.HttpOnly && c.Path == "/" && (c.Name == "__Host-moe-remote" || c.Name == "__Host-moe-app") {
				res.Header.Add("Set-Cookie", c.String())
			}
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
		if !errors.Is(err, context.Canceled) {
			http.Error(w, "Lite unavailable", 502)
		}
	}}
}
