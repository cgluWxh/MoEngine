package lite

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"moengine/core/internal/lite/claude"
)

func projectTitle(cwd, first string) string {
	first = strings.TrimSpace(strings.ReplaceAll(first, "[图片]", ""))
	if first == "" {
		first = "图片"
	}
	text := []rune(strings.Join(strings.Fields(first), " "))
	if len(text) > 10 {
		text = append(text[:10], '…')
	}
	return "[" + filepath.Base(cwd) + "] " + string(text)
}

const noticeDelay = 5 * time.Second

// Once a system notification is up, leave time to come back to a page.
var seenDelay = 15 * time.Second

type notice struct {
	ID      string `json:"id"`
	Session string `json:"session"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Node    string `json:"node"`
	until   time.Time
	claim   string
	// A system notification proves nothing until someone looks at a page.
	shown, seen bool
}
type notices struct {
	states  *stateRouter
	mu      sync.Mutex
	pending map[string]*notice
	changed chan struct{}
	bridge  *hosted
	store   metadata
}

func (n *notices) signal() { close(n.changed); n.changed = make(chan struct{}) }
func (n *notices) routes(mux *http.ServeMux) {
	n.pending = map[string]*notice{}
	n.changed = make(chan struct{})
	mux.HandleFunc("GET /api/chat/notices", n.stream)
	mux.HandleFunc("POST /api/chat/notices/{id}/{action}", n.action)
	mux.HandleFunc("GET /api/chat/notices/{id}", func(w http.ResponseWriter, r *http.Request) {
		var session string
		n.store.get("notice:"+r.PathValue("id"), &session)
		if !validID.MatchString(session) {
			http.NotFound(w, r)
			return
		}
		respond(w, map[string]string{"session": session})
	})
}
func (n *notices) publish(ctx context.Context, session, title, status string) {
	if title == "" {
		title = "未命名对话"
	}
	e := &notice{ID: rand.Text(), Session: session, Title: claude.Short(title, 110), Status: status, until: time.Now().Add(noticeDelay)}
	if n.bridge != nil {
		e.Node = n.bridge.node
	}
	if n.bridge != nil {
		if err := n.store.put("notice:"+e.ID, session); err != nil {
			fmt.Fprintln(os.Stderr, "无法保存通知跳转目标", err)
		}
	}
	n.mu.Lock()
	n.pending[e.ID] = e
	n.signal()
	n.mu.Unlock()
	go func() {
		n.mu.Lock()
		// Showing it moves the deadline.
		for n.pending[e.ID] == e && time.Now().Before(e.until) {
			wait := time.Until(e.until)
			n.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			n.mu.Lock()
		}
		if n.pending[e.ID] != e {
			n.mu.Unlock()
			return
		}
		delete(n.pending, e.ID)
		n.signal()
		n.mu.Unlock()
		if n.bridge == nil {
			return
		}
		payload := map[string]string{"id": e.ID, "node": e.Node, "title": e.Title, "status": e.Status}
		for i := 0; i < 3; i++ {
			_, err := n.bridge.corePost(ctx, "notify", payload)
			if err == nil || ctx.Err() != nil {
				return
			}
			if i == 2 {
				fmt.Fprintln(os.Stderr, "AI Chat 通知未投递：", err)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(i+1) * time.Second):
			}
		}
	}()
}
func (n *notices) action(w http.ResponseWriter, r *http.Request) {
	var q struct{ Claim string }
	if !decode(w, r, &q) {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	e := n.pending[r.PathValue("id")]
	if e == nil || time.Now().After(e.until) {
		w.WriteHeader(410)
		return
	}
	switch r.PathValue("action") {
	case "claim":
		if e.claim != "" || time.Until(e.until) < 500*time.Millisecond {
			w.WriteHeader(409)
			return
		}
		e.claim = rand.Text()
		respond(w, map[string]string{"claim": e.claim})
		return
	case "ack", "release":
		if e.claim == "" || q.Claim != e.claim {
			w.WriteHeader(409)
			return
		}
		if r.PathValue("action") == "ack" {
			delete(n.pending, e.ID)
			n.signal()
		} else {
			e.claim, e.shown, e.seen = "", false, false
		}
		w.WriteHeader(204)
	case "shown", "seen":
		// Any page may report seen: a click can focus another one than the claimer.
		// It may also arrive before the claimer reports shown.
		if r.PathValue("action") == "seen" {
			if e.claim == "" {
				w.WriteHeader(409)
				return
			}
			e.seen = true
		} else {
			if e.claim == "" || q.Claim != e.claim {
				w.WriteHeader(409)
				return
			}
			if !e.shown {
				e.shown = true
				e.until = e.until.Add(seenDelay - noticeDelay)
			}
		}
		if e.shown && e.seen {
			delete(n.pending, e.ID)
			n.signal()
		}
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}
func (n *notices) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Cache-Control", "no-store")
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	patches, disconnect := n.states.connect(r.URL.Query().Get("page"))
	defer disconnect()
	sent := map[string]bool{}
	for {
		n.mu.Lock()
		changed := n.changed
		var out strings.Builder
		for id := range sent {
			if n.pending[id] == nil {
				delete(sent, id)
			}
		}
		for id, e := range n.pending {
			if !sent[id] {
				data, _ := json.Marshal(e)
				fmt.Fprintf(&out, "data: %s\n\n", data)
				sent[id] = true
			}
		}
		n.mu.Unlock()
		if _, err := fmt.Fprint(w, ": sync\n\n", out.String()); err != nil {
			return
		}
		if http.NewResponseController(w).Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case patch := <-patches:
			if _, err := fmt.Fprintf(w, "event: patch\ndata: %s\n\n", patch); err != nil {
				return
			}
		case <-changed:
		case <-ticker.C:
		}
	}
}
func completionStatus(err error) string {
	if err == nil {
		return "任务已完成"
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "rate_limit") || strings.Contains(msg, "usage limit") || strings.Contains(msg, "you've hit your limit") {
		return "额度受限"
	}
	return "任务失败"
}
