package lite

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"

	"moengine/core/internal/lite/claude"
)

// Query only the sending page, in one round trip. No workspace lock, SQL
// cursor or application grant is held while waiting for a browser.
func (h *hosts) liveContext(ctx context.Context, session, page string, items []contextResource) map[string]string {
	s := h.states
	if s == nil || !validID.MatchString(page) {
		return nil
	}
	allowed := map[string]string{}
	for _, item := range items {
		for i, key := range item.keys {
			title := item.title
			if i > 0 {
				title += " (standalone)"
			}
			allowed[key] = title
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
	event, _ := json.Marshal(map[string]any{"op": "context", "resources": keys, "id": id, "session": session, "deadline": time.Now().Add(4500 * time.Millisecond).UnixMilli()})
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
		title, ok := allowed[item.Resource]
		if !ok || a.Page != page || seen[a.Instance] || out[item.Resource] != "" || len(a.JSON) > remaining || len(accepted) >= 64 {
			continue
		}
		a.Title = title
		var p claude.Prompt
		if err := s.admit(h.store.home, session, []stateSnapshot{a}, &p, nil); err != nil {
			continue
		}
		remaining -= len(a.JSON)
		seen[a.Instance] = true
		accepted = append(accepted, a.Instance)
		out[item.Resource] = strings.TrimSuffix(p.Text, "\n\n---\n\n")
	}
	return out
}
