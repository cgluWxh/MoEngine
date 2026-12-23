package lite

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (h *hosts) canScript(ref instanceRef) bool {
	if ref.invitation != "" {
		return h.validInvitation(ref)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.HasPrefix(ref.resource, "app:") {
		tabs, err := h.localResources(ref.session)
		if err != nil {
			return false
		}
		for _, t := range tabs {
			if !t.Unavailable && t.Handler == "" && t.DefaultData && "app:"+t.ProjectID == ref.resource {
				return true
			}
		}
		return false
	}
	tab, ok := h.findTab(ref.resource)
	return ok && tab.Handler == "" && tab.Resource == ref.resource && tab.Scope == scopeFor(h.store.db, ref.session)
}

func scriptOutput(raw string) (string, error) {
	ext := ".json"
	if strings.HasPrefix(raw, `"`) {
		var text string
		if err := json.Unmarshal([]byte(raw), &text); err != nil {
			return "", err
		}
		raw = text
		ext = ".txt"
	}
	if strings.TrimSpace(raw) == "" {
		return "Command Executed", nil
	}
	if len(raw) <= 16<<10 {
		if ext == ".json" {
			return promptJSON(raw), nil
		}
		if strings.ContainsAny(raw, "\r\n") {
			encoded, err := json.Marshal(raw)
			return string(encoded), err
		}
		return raw, nil
	}
	path, err := temporaryResult("moe-js-*"+ext, raw)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Command Executed | %d bytes: %s", len(raw), path), nil
}

func (h *hosts) javascript(w http.ResponseWriter, r *http.Request) {
	var q struct{ Session, Page, Turn, Ref, Code string }
	if !decode(w, r, &q) {
		return
	}
	if !validID.MatchString(q.Session) || !validID.MatchString(q.Page) || len(q.Code) > 256<<10 || strings.TrimSpace(q.Code) == "" || len(q.Turn) > 128 {
		commandError(w, "Expected a Lite turn and JavaScript (up to 256 KiB).", 400)
		return
	}
	s := h.states
	s.mu.Lock()
	ref, ok := s.refs[q.Ref]
	stream := s.pages[q.Page]
	s.mu.Unlock()
	if !ok || ref.document == "" || ref.session != q.Session || ref.page != q.Page || time.Now().After(ref.until) || stream == nil {
		commandError(w, "Instance expired, offline or not available to this conversation.", 409)
		return
	}
	if !h.canScript(ref) {
		commandError(w, "Application is no longer in this workspace.", 409)
		return
	}
	id := rand.Text()
	key := q.Page + ":" + id
	reply := make(chan patchReply, 1)
	s.mu.Lock()
	s.replies[key] = reply
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.replies, key); s.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{"op": "js", "id": id, "session": ref.session, "instance": ref.instance, "invitation": ref.invitation, "document": ref.document, "resource": ref.resource, "turn": q.Turn, "code": q.Code, "deadline": time.Now().Add(9 * time.Second).UnixMilli()})
	select {
	case stream <- body:
	case <-ctx.Done():
		commandError(w, "JavaScript not delivered.", 409)
		return
	}
	select {
	case res := <-reply:
		if res.Missing {
			h.instanceGone(w, r, ref)
			return
		}
		if res.Error != "" {
			commandError(w, "JavaScript: "+strconv.Quote(res.Error), 409)
			return
		}
		if len(res.Result) > 4<<20 || !json.Valid([]byte(res.Result)) {
			commandError(w, "Invalid JavaScript result.", 409)
			return
		}
		s.mu.Lock()
		if latest, ok := s.refs[q.Ref]; ok {
			latest.until = time.Now().Add(stateTTL)
			s.refs[q.Ref] = latest
		}
		s.mu.Unlock()
		text, err := scriptOutput(res.Result)
		if err != nil {
			commandError(w, "Command executed, but the result could not be saved.", 500)
			return
		}
		respond(w, map[string]string{"result": text})
	case <-ctx.Done():
		commandError(w, "No confirmation. JavaScript may already have run; do not retry automatically.", 409)
	}
}
