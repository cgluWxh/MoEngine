package moeapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"moengine/core/internal/appctx"
)

// Events are invalidations, not a durable log. Never send values or owner IDs.
type change struct {
	Type  string `json:"type"`
	Scope string `json:"scope,omitempty"`
	Key   string `json:"key,omitempty"`
	Op    string `json:"op,omitempty"`
	Topic string `json:"topic,omitempty"`
}
type subscription struct {
	app     string
	user    int64
	shared  bool
	changes chan change
}
type broker struct {
	mu   sync.Mutex
	subs map[*subscription]struct{}
}

func (b *broker) subscribe(app string, user int64, shared bool) (<-chan change, func()) {
	s := &subscription{app, user, shared, make(chan change, 32)}
	b.mu.Lock()
	if b.subs == nil {
		b.subs = make(map[*subscription]struct{})
	}
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	return s.changes, func() { b.mu.Lock(); delete(b.subs, s); b.mu.Unlock() }
}
func (b *broker) publish(app string, owner int64, event change) {
	event.Scope = "user"
	if owner == 0 {
		event.Scope = "app"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.subs {
		if s.app != app || (owner == 0 && !s.shared) || (owner != 0 && owner != s.user) {
			continue
		}
		select {
		case s.changes <- event:
		default:
			// A slow reader needs a fresh snapshot instead of an incomplete list of keys.
			for len(s.changes) > 0 {
				select {
				case <-s.changes:
				default:
				}
			}
			s.changes <- change{Type: "sync"}
		}
	}
}
func (h *Handler) events(w http.ResponseWriter, r *http.Request, call *appctx.Call) {
	if r.Method != "GET" {
		methodNotAllowed(w, "GET")
		return
	}
	var user int64
	if call.Identity.User != nil {
		user = call.Identity.User.ID
	}
	if user == 0 && !canList(call) {
		writeError(w, 401, "login_required", "sign in to subscribe")
		return
	}
	updates, unsubscribe := h.KV.stores.events.subscribe(call.App.ID, user, canList(call))
	defer unsubscribe()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	send := func(ev change) error {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		var err error
		if ev.Type == "" {
			_, err = fmt.Fprint(w, ": heartbeat\n\n")
		} else {
			data, _ := json.Marshal(ev)
			_, err = fmt.Fprintf(w, "data: %s\n\n", data)
		}
		if err == nil {
			err = rc.Flush()
		}
		_ = rc.SetWriteDeadline(time.Time{})
		return err
	}
	if send(change{Type: "sync"}) != nil {
		return
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	// Re-enter normal gateway authentication periodically, including membership checks.
	renew := time.NewTimer(2 * time.Minute)
	defer renew.Stop()
	for {
		var ev change
		select {
		case <-r.Context().Done():
			return
		case <-renew.C:
			return
		case <-tick.C:
		case ev.Type = <-call.DocumentEvents:
		case ev = <-updates:
			if call.StreamValid != nil && !call.StreamValid() {
				return
			}
		}
		if send(ev) != nil {
			return
		}
	}
}
func (h *Handler) invalidate(w http.ResponseWriter, r *http.Request, call *appctx.Call) {
	if r.Method != "POST" {
		methodNotAllowed(w, "POST")
		return
	}
	var body struct{ Scope, Topic string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || !validKey(body.Topic) {
		writeError(w, 400, "invalid_topic", "expected a scope and topic")
		return
	}
	sc, ok := resolveScope(w, call, body.Scope)
	if !ok {
		return
	}
	if sc.name == "app" && (!canList(call) || !canWriteApp(call)) {
		writeError(w, 403, "forbidden", "only members can invalidate shared topics")
		return
	}
	h.KV.stores.events.publish(call.App.ID, sc.owner, change{Type: "topic", Topic: body.Topic})
	w.WriteHeader(204)
}
