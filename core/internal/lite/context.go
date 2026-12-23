package lite

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (h *hosts) getState(w http.ResponseWriter, r *http.Request) {
	var q struct{ Session, Page, Ref string }
	if !decode(w, r, &q) {
		return
	}
	s := h.states
	s.mu.Lock()
	ref, ok := s.refs[q.Ref]
	s.mu.Unlock()
	if !ok || !ref.readable || ref.session != q.Session || ref.page != q.Page || time.Now().After(ref.until) {
		commandError(w, "State unavailable. Use context for current instances.", 409)
		return
	}
	text, replaced := h.currentInstance(r.Context(), ref)
	if replaced {
		commandError(w, replacementNotice+text, 409)
		return
	}
	if text == "" {
		commandError(w, "Instance unavailable. Use context for current instances.", 409)
		return
	}
	respond(w, map[string]string{"text": text})
}

const replacementNotice = "Instance replaced. Command not executed. Review the current state; if still appropriate, use the new ref directly. | "

// Resolve only the same authorized resource on the original page. Never forward the command.
func (h *hosts) currentInstance(ctx context.Context, ref instanceRef) (string, bool) {
	if ref.invitation != "" {
		if !h.validInvitation(ref) {
			return "", false
		}
		items := []contextResource{{title: ref.title, keys: []string{ref.resource}}}
		return h.liveContext(ctx, ref.session, ref.page, items, &instanceQuery{ref: ref})[ref.resource], false
	}
	h.mu.Lock()
	tabs, err := h.localResources(ref.session)
	h.mu.Unlock()
	if err != nil {
		return "", false
	}
	for _, t := range tabs {
		if t.Unavailable || (t.Resource != ref.resource && !(t.DefaultData && "app:"+t.ProjectID == ref.resource)) {
			continue
		}
		items := []contextResource{{title: t.Title, handler: t.Handler, keys: []string{ref.resource}}}
		target := instanceQuery{ref: ref}
		text := h.liveContext(ctx, ref.session, ref.page, items, &target)[ref.resource]
		return text, text != "" && target.replaced
	}
	return "", false
}

type instanceQuery struct {
	ref      instanceRef
	replaced bool
}

func (h *hosts) instanceGone(w http.ResponseWriter, r *http.Request, ref instanceRef) {
	if text, replaced := h.currentInstance(r.Context(), ref); replaced {
		commandError(w, replacementNotice+text, 409)
		return
	}
	commandError(w, "Instance closed or reloading. Command not executed. Use context for current instances.", 409)
}

// Query only the sending page, in one round trip. No workspace lock, SQL
// cursor or application grant is held while waiting for a browser.
func (h *hosts) liveContext(ctx context.Context, session, page string, items []contextResource, target *instanceQuery) map[string]string {
	s := h.states
	if s == nil || !validID.MatchString(page) {
		return nil
	}
	allowed := map[string]contextResource{}
	for _, item := range items {
		for i, key := range item.keys {
			entry := item
			if i > 0 {
				entry.title += " (standalone)"
			}
			allowed[key] = entry
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	id := rand.Text()
	key := page + ":" + id
	replies := make(chan patchReply, 1)
	s.mu.Lock()
	stream := s.pages[page]
	if stream != nil {
		s.replies[key] = replies
	}
	s.mu.Unlock()
	if stream == nil {
		return nil
	}
	defer func() { s.mu.Lock(); delete(s.replies, key); s.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	keys := make([]string, 0, len(allowed))
	for k := range allowed {
		keys = append(keys, k)
	}
	token := ""
	if target != nil {
		token = target.ref.invitation
	}
	event, _ := json.Marshal(map[string]any{"op": "context", "invitation": token, "resources": keys, "id": id, "session": session, "deadline": time.Now().Add(4500 * time.Millisecond).UnixMilli()})
	select {
	case stream <- event:
	case <-ctx.Done():
		return nil
	}
	var result patchReply
	select {
	case result = <-replies:
	case <-ctx.Done():
		return nil
	}
	accepted := []string{}
	if result.accepted != nil {
		defer func() { result.accepted <- accepted }()
	}
	out := map[string]string{}
	seen := map[string]bool{}
	remaining := 12 << 20
	for _, item := range result.Snapshots {
		a := item.State
		entry, ok := allowed[item.Resource]
		if !ok || a.Page != page || seen[a.Instance] || out[item.Resource] != "" || len(a.JSON) > remaining || len(accepted) >= 64 {
			continue
		}
		if token != "" {
			if a.Instance == target.ref.instance && a.Document == target.ref.document && a.JSON != "" && json.Valid([]byte(a.JSON)) && h.validInvitation(target.ref) {
				out[item.Resource] = "state=" + promptJSON(a.JSON)
				accepted = append(accepted, a.Instance)
			}
			continue
		}
		if target != nil {
			target.replaced = a.Instance != target.ref.instance || a.Document != target.ref.document
			if !target.replaced && a.JSON == "" {
				continue
			}
			a.Reloaded = a.Reloaded || target.replaced
		}
		a.Title = entry.title
		a.Resource = item.Resource
		if entry.handler != "" {
			a.Document = ""
		}
		line, err := s.receipt(session, a, entry.handler, "")
		if err != nil {
			continue
		}
		remaining -= len(a.JSON)
		seen[a.Instance] = true
		accepted = append(accepted, a.Instance)
		if target != nil {
			line = strings.Join(strings.Fields(entry.title), " ") + " | " + line
		}
		out[item.Resource] = line
	}
	return out
}
