package lite

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/auth"
	"moengine/core/internal/cli"
	"moengine/core/internal/relay"
)

const hostedHost = "hosted.localhost:4533"
const hostedOrigin = "http://" + hostedHost
const approvalKey = "core-access-v1"

type hostedSession struct {
	lease, cookie string
	device        string
	ctx           context.Context
	cancel        context.CancelFunc
}
type sessionKey struct{}
type hosted struct {
	config       cli.Config
	store        metadata
	approval     string
	node         string
	key          string
	core         *url.URL
	cancelTunnel context.CancelFunc
	next         http.Handler
	mu           sync.Mutex
	sessions     map[string]*hostedSession
	pending      map[string]*pairRequest
}
type nodeReply struct {
	User  auth.User
	Valid []string
	Lease string
}

func (b *hosted) request(ctx context.Context, ticket string, leases []string, remote bool) (nodeReply, error) {
	return b.corePost(ctx, "node", map[string]any{"node": b.node, "ticket": ticket, "leases": leases, "remote": remote})
}
func (b *hosted) corePost(ctx context.Context, path string, payload any) (nodeReply, error) {
	var reply nodeReply
	if b.approval != "" {
		var key string
		b.store.get(approvalKey, &key)
		if key != b.approval {
			return reply, fmt.Errorf("本机授权已撤销")
		}
	}
	config, err := cli.LoadConfig()
	if err != nil || config != b.config {
		return reply, fmt.Errorf("登录配置变更")
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", config.Server+"/api/v1/workbench/"+path, bytes.NewReader(body))
	if err != nil {
		return reply, err
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(relay.Proof, b.key)
	client := http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return reply, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return reply, fmt.Errorf("Core: %s", res.Status)
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&reply)
	return reply, err
}

func (b *hosted) watch(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		b.mu.Lock()
		leases := []string{}
		for k, p := range b.pending {
			if time.Now().After(p.until) {
				delete(b.pending, k)
			} else if !slices.Contains(leases, p.lease) {
				leases = append(leases, p.lease)
			}
		}
		for _, s := range b.sessions {
			if !slices.Contains(leases, s.lease) {
				leases = append(leases, s.lease)
			}
		}
		b.mu.Unlock()
		reply, err := b.request(ctx, "", leases, false)
		if err != nil && b.cancelTunnel != nil {
			var approval string
			b.store.get(approvalKey, &approval)
			config, _ := cli.LoadConfig()
			if approval != b.approval || config != b.config {
				b.cancelTunnel()
			}
		}
		b.mu.Lock()
		for k, p := range b.pending {
			if slices.Contains(leases, p.lease) && (err != nil || !slices.Contains(reply.Valid, p.lease)) {
				delete(b.pending, k)
			}
		}
		for k, s := range b.sessions {
			if slices.Contains(leases, s.lease) && (err != nil || !slices.Contains(reply.Valid, s.lease)) {
				s.cancel()
				delete(b.sessions, k)
			}
		}
		b.mu.Unlock()
	}
}

func connect(ctx context.Context, m metadata, next http.Handler, lines *bufio.Scanner, local bool) (*hosted, string) {
	c, err := cli.LoadConfig()
	if err != nil || c.Token == "" {
		return nil, ""
	}
	server, err := cli.NormalizeServer(c.Server)
	if err != nil || server != c.Server || strings.ContainsAny(server, ";* '\"\t") || server == "http://app.localhost:4532" {
		fmt.Println("请使用独立 Core 域名，如 http://app.core.localhost:4532")
		return nil, ""
	}
	if local {
		return nil, c.Username
	}
	b := &hosted{config: c, next: next, sessions: map[string]*hostedSession{}}
	info, err := b.request(ctx, "", nil, false)
	if err != nil || info.User.ID <= 0 {
		fmt.Println("无法验证 Core 登录，使用独立 Lite。", err)
		return nil, ""
	}
	name := info.User.Username
	// A new CLI device credential requires fresh local consent even for the same username.
	key := fmt.Sprintf("relay:%s/%d/%x", server, info.User.ID, sha256.Sum256([]byte(c.Token)))
	var previous string
	m.get(approvalKey, &previous)
	if key != previous {
		if lines == nil {
			return nil, name
		}
		fmt.Printf("允许 %s 的账号 %q (#%d) 在本机访问已有对话、文件、应用数据并调用本机 Claude，同时向 Core 同步应用目录并允许配对后远程访问？\n这将替换先前授权。输入 yes 确认，回车仅使用独立 Lite：", server, name, info.User.ID)
		answer := make(chan bool, 1)
		go func() { answer <- lines.Scan() && lines.Text() == "yes" }()
		select {
		case <-ctx.Done():
			return nil, name
		case approved := <-answer:
			if !approved {
				return nil, name
			}
		}
		if ctx.Err() != nil {
			return nil, name
		}
		if err = m.put(approvalKey, key); err != nil {
			fmt.Println(err)
			return nil, name
		}
	}
	b.approval, b.store = key, m
	b.core, _ = url.Parse(server)
	nodeKey := fmt.Sprintf("node-key:%s:%d", server, info.User.ID)
	m.get(nodeKey, &b.key)
	if b.key == "" {
		b.key = rand.Text()
		if err = m.put(nodeKey, b.key); err != nil {
			return nil, name
		}
	}
	b.node = relay.ID(info.User.ID, b.key)
	if _, err = b.request(ctx, "", nil, false); err != nil {
		fmt.Println(err)
		return nil, name
	}
	return b, name
}

// Only allow the two attachment routes to be navigated in the download frame.
func downloadFrames(origin string) string {
	base := origin + "/api/chat/download"
	return base + " " + base + "/"
}

func partitionCookie(name, value string) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: true, Partitioned: true, SameSite: http.SameSiteNoneMode}
}
func (b *hosted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	if (r.Method != "GET" && r.Method != "HEAD" || r.Header.Get("Origin") != "") && r.Header.Get("Origin") != hostedOrigin {
		http.Error(w, "forbidden", 403)
		return
	}
	core := b.config.Server
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; font-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-src http://*."+hostedHost+" "+downloadFrames(hostedOrigin)+"; frame-ancestors "+core+"; base-uri 'none'; object-src 'none'")
	if r.URL.Path == "/connect" && r.Method == "GET" {
		nonce := rand.Text()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'nonce-"+nonce+"'; frame-ancestors "+core)
		data, _ := json.Marshal([]string{core, b.node})
		fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><script nonce="%s">
 const [core,node]=%s;
 addEventListener('message',async e=>{if(e.source!==parent||e.origin!==core||e.data?.type!=='moe.ticket'||e.data.node!==node)return;
 const r=await fetch('/connect',{method:'POST',body:JSON.stringify({ticket:e.data.ticket})});if(r.ok)location.replace('/console/');else parent.postMessage({type:'moe.failed'},core)});
 if(parent!==window)parent.postMessage({type:'moe.challenge',node},core)
 </script>`, nonce, data)
		return
	}
	if r.URL.Path == "/connect" && r.Method == "POST" {
		var q struct{ Ticket string }
		if !decode(w, r, &q) {
			return
		}
		if len(q.Ticket) != 26 {
			http.Error(w, "invalid ticket", 403)
			return
		}
		reply, err := b.request(r.Context(), q.Ticket, nil, false)
		if err != nil || reply.Lease == "" {
			http.Error(w, "invalid ticket", 403)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, s := range b.sessions {
			if s.device == "" && s.lease == reply.Lease {
				http.SetCookie(w, partitionCookie("moe_hosted", s.cookie))
				w.WriteHeader(204)
				return
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		s := &hostedSession{lease: reply.Lease, cookie: rand.Text(), ctx: ctx, cancel: cancel}
		b.sessions[s.cookie] = s
		http.SetCookie(w, partitionCookie("moe_hosted", s.cookie))
		w.WriteHeader(204)
		return
	}
	c, err := r.Cookie("moe_hosted")
	var s *hostedSession
	if err == nil {
		b.mu.Lock()
		s = b.sessions[c.Value]
		b.mu.Unlock()
	}
	if s == nil || s.device != "" {
		http.Error(w, "Core login required", 401)
		return
	}
	b.serveSession(w, r, s)
}
func (b *hosted) serveSession(w http.ResponseWriter, r *http.Request, s *hostedSession) {
	core := b.config.Server
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if r.URL.Path == "/api/v1/console" {
		respond(w, map[string]any{"mode": "lite", "owner": 1, "core": core})
		return
	}
	b.next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, sessionKey{}, s)))
}

func terminal() *bufio.Scanner {
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		return bufio.NewScanner(os.Stdin)
	}
	return nil
}
