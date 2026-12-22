package lite

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"

	"moengine/core/internal/relay"
)

//go:embed pair.html
var pairPage string

type pairRequest struct {
	lease, device, code string
	until               time.Time
}

func (b *hosted) paired(device string) bool { var ok bool; b.store.get(device, &ok); return ok }

// This is deliberately not an HTTP operation. Only the foreground terminal
// can authorize a key. A six-digit code is never itself a session credential.
func (b *hosted) confirm(code string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.pending {
		if len(code) == 6 && p.code == code && time.Now().Before(p.until) {
			if err := b.store.put(p.device, true); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return
			}
			p.code = ""
			fmt.Println("已授权此远程设备。")
			return
		}
	}
	fmt.Println("配对码不正确或已过期。")
}

func (b *hosted) watchDevices(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var key string
		b.store.get(approvalKey, &key)
		revoked := key != b.approval
		b.mu.Lock()
		for id, s := range b.sessions {
			if revoked || s.device != "" && !b.paired(s.device) {
				s.cancel()
				delete(b.sessions, id)
			}
		}
		if revoked {
			clear(b.pending)
			b.cancelTunnel()
		}
		b.mu.Unlock()
		if revoked {
			return
		}
	}
}

func (b *hosted) remoteConsole(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	if (r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Origin") != "") && r.Header.Get("Origin") != relay.Origin(b.core, b.node) {
		http.Error(w, "forbidden", 403)
		return
	}
	core := b.config.Server
	if r.URL.Path == "/connect" && r.Method == "GET" {
		nonce := rand.Text()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; frame-ancestors "+core)
		data, _ := json.Marshal([]string{core, b.node})
		io.WriteString(w, strings.NewReplacer("NONCE", nonce, "CONFIG", string(data)).Replace(pairPage))
		return
	}
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-src "+b.core.Scheme+"://*."+strings.TrimPrefix(b.core.Host, "app.")+" "+downloadFrames(relay.Origin(b.core, b.node))+"; frame-ancestors "+core+"; base-uri 'none'; object-src 'none'")
	if strings.HasPrefix(r.URL.Path, "/connect/") && r.Method == "POST" {
		b.pair(w, r)
		return
	}
	c, err := r.Cookie("__Host-moe-remote")
	var s *hostedSession
	if err == nil {
		b.mu.Lock()
		s = b.sessions[c.Value]
		b.mu.Unlock()
	}
	if s == nil || s.device == "" || s.ctx.Err() != nil || !b.paired(s.device) {
		http.Error(w, "device login required", 401)
		return
	}
	b.serveSession(w, r, s)
}

func (b *hosted) pair(w http.ResponseWriter, r *http.Request) {
	var q struct{ Ticket, Challenge, Pub, Signature, ID string }
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if !decode(w, r, &q) {
		return
	}
	reject := func() { http.Error(w, "invalid or expired pairing", 403) }
	if r.URL.Path == "/connect/challenge" {
		if len(q.Ticket) != 26 {
			reject()
			return
		}
		reply, err := b.request(r.Context(), q.Ticket, nil, true)
		if err != nil || reply.Lease == "" {
			reject()
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if len(b.pending) >= 32 {
			reject()
			return
		}
		if b.pending == nil {
			b.pending = make(map[string]*pairRequest)
		}
		token := "moe-device-v1:" + b.node + ":" + rand.Text()
		b.pending[token] = &pairRequest{lease: reply.Lease, until: time.Now().Add(30 * time.Second)}
		respond(w, map[string]string{"challenge": token})
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var p *pairRequest
	switch r.URL.Path {
	case "/connect/verify":
		p = b.pending[q.Challenge]
		if p == nil || p.device != "" || time.Now().After(p.until) {
			reject()
			return
		}
		delete(b.pending, q.Challenge)
		raw, err := base64.StdEncoding.DecodeString(q.Pub)
		if err != nil {
			reject()
			return
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
		if err != nil {
			reject()
			return
		}
		sig, err := base64.StdEncoding.DecodeString(q.Signature)
		sum := sha256.Sum256([]byte(q.Challenge))
		if err != nil || len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
			reject()
			return
		}
		p.device = fmt.Sprintf("remote-device:%s:%x", b.node, sha256.Sum256(raw))
		if !b.paired(p.device) {
			num, err := rand.Int(rand.Reader, big.NewInt(1000000))
			if err != nil {
				reject()
				return
			}
			p.code = fmt.Sprintf("%06d", num)
			for _, other := range b.pending {
				if other.code == p.code {
					reject()
					return
				}
			}
			id := rand.Text()
			p.until = time.Now().Add(2 * time.Minute)
			b.pending[id] = p
			name, _ := os.Hostname()
			fmt.Println("\n收到远程设备配对请求。仅在本人发起连接时，在此输入六位码（两分钟有效）：")
			respond(w, map[string]string{"id": id, "code": p.code, "name": name})
			return
		}
	case "/connect/poll":
		p = b.pending[q.ID]
		if p == nil || p.device == "" || time.Now().After(p.until) {
			reject()
			return
		}
		if p.code != "" {
			respond(w, map[string]bool{"ok": false})
			return
		}
		delete(b.pending, q.ID)
		if !b.paired(p.device) {
			reject()
			return
		}
	default:
		reject()
		return
	}
	for _, s := range b.sessions {
		if s.device == p.device && s.lease == p.lease {
			http.SetCookie(w, partitionCookie("__Host-moe-remote", s.cookie))
			respond(w, map[string]bool{"ok": true})
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &hostedSession{lease: p.lease, device: p.device, cookie: rand.Text(), ctx: ctx, cancel: cancel}
	b.sessions[s.cookie] = s
	http.SetCookie(w, partitionCookie("__Host-moe-remote", s.cookie))
	respond(w, map[string]bool{"ok": true})
}
