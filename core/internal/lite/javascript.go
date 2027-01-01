package lite

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// An agent can look at an image file, but not at its base64.
var imageURL = regexp.MustCompile(`^data:image/(png|jpeg|webp|gif);base64,`)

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
	if m := imageURL.FindStringSubmatch(raw); m != nil {
		if data, err := base64.StdEncoding.DecodeString(raw[len(m[0]):]); err == nil {
			path, err := temporaryResult("moe-js-*."+strings.Replace(m[1], "jpeg", "jpg", 1), string(data))
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Image saved | %d bytes: %s", len(data), path), nil
		}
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
	if !h.workspaceAccess(ref) {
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
