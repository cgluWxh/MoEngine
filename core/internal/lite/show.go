package lite

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"moengine/core/internal/lite/claude"
)

const refreshNotice = "Refresh requested. The user must accept it first. The current instance remains active until reload; then use the new ref. No need to wait or poll."

var errOfflineRefresh = errors.New("Refresh with initial state requires a connected originating workspace. No update offered.")

type showTarget struct {
	tab      presentation
	stream   chan []byte
	hasState bool
}

func documentHint(handler string, refresh, positioned bool) string {
	switch handler {
	case imageViewer:
		if refresh {
			return "The visible image updates automatically."
		}
	case mediaPlayer:
		if refresh {
			return "Reopen the player to load a changed media file."
		}
		if positioned {
			return "Playback position selected."
		}
	case textEditor:
		if positioned {
			return "Source line revealed. The cursor stays in place."
		}
		if refresh {
			return "Visible text updates automatically unless there are unsaved edits. No approval needed."
		}
		return `To point out a specific line, use show with --state '{"line":N}' (1-based).`
	case pdfReader:
		if positioned {
			return "PDF location selected."
		}
		if refresh {
			return `Visible PDFs update automatically. No approval needed. To navigate, use show with --state '{"page":N}' instead.`
		}
		return `Navigate with --state '{"page":N}' (1-based file order) or --state '{"find":"short phrase"}'.`
	case markdownEditor:
		if positioned {
			return "Matching Markdown block revealed."
		}
		if refresh {
			return "Markdown updates automatically while reading. Editing pauses updates. No approval needed."
		}
		return `Milkdown: reveal a heading or phrase with --state '{"find":"short phrase"}'.`
	}
	return ""
}

func (h *hosts) showCommand(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session, Name, With, Page string
		Refresh                   bool
		State                     json.RawMessage
	}
	if !decode(w, r, &q) {
		return
	}
	target := showTarget{hasState: len(q.State) > 0}
	if target.hasState {
		var fields map[string]json.RawMessage
		if len(q.State) > 4<<20 || json.Unmarshal(q.State, &fields) != nil || fields == nil || fields["__proto__"] != nil || fields["constructor"] != nil || fields["prototype"] != nil {
			commandError(w, "--state requires a safe JSON object and a compatible web app or document.", 400)
			return
		}
	}
	s := h.states
	if s != nil && (!q.Refresh || target.hasState) && validID.MatchString(q.Page) {
		s.mu.Lock()
		target.stream = s.pages[q.Page]
		s.mu.Unlock()
	}
	if err := h.presentRequest(q.Session, q.Name, q.Refresh, q.With, &target); err != nil {
		status := 400
		if errors.Is(err, errOfflineRefresh) {
			status = 409
		}
		commandError(w, err.Error(), status)
		return
	}
	if target.tab.Handler != "" && q.Refresh {
		if !target.hasState {
			respond(w, map[string]string{"message": documentHint(target.tab.Handler, true, false)})
			return
		}
		q.Refresh = false
	}
	if target.stream == nil {
		if q.Page == "" && len(q.State) == 0 {
			w.WriteHeader(204)
			return
		}
		msg := "Presentation recorded. No originating browser connected; no state delivered or reference issued."
		if q.Refresh {
			msg = refreshNotice
		}
		respond(w, map[string]string{"message": msg})
		return
	}
	// Never wait for a browser under the hosts or database lock.
	id := rand.Text()
	key := q.Page + ":" + id
	replies := make(chan patchReply, 1)
	s.mu.Lock()
	s.replies[key] = replies
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.replies, key); s.mu.Unlock() }()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	op := "show"
	if q.Refresh {
		op = "refresh"
	}
	event, _ := json.Marshal(map[string]any{"op": op, "id": id, "session": q.Session, "resource": target.tab.Resource, "intent": target.tab.ID, "initial": q.State, "deadline": time.Now().Add(4500 * time.Millisecond).UnixMilli()})
	timeout := func() {
		if q.Refresh {
			commandError(w, "Refresh recorded, but the browser did not confirm staging the initial state. Do not retry automatically.", 409)
			return
		}
		respond(w, map[string]string{"message": "Request recorded. Browser confirmation timed out; state unconfirmed, no reference issued."})
	}
	select {
	case target.stream <- event:
	case <-timer.C:
		timeout()
		return
	case <-r.Context().Done():
		return
	}
	select {
	case <-r.Context().Done():
		return
	case <-timer.C:
		timeout()
	case result := <-replies:
		if result.Error != "" {
			commandError(w, "Request recorded; state unconfirmed. Browser report: "+claude.Short(strings.Join(strings.Fields(result.Error), " "), 200), 409)
			return
		}
		if q.Refresh {
			if !result.Staged {
				commandError(w, "Refresh recorded but initial state not staged.", 409)
				return
			}
			respond(w, map[string]string{"message": refreshNotice + " Initial values staged for this update only, subject to the new app's writable fields."})
			return
		}
		msg := "Opened: " + strings.Join(strings.Fields(target.tab.Title), " ")
		hint := documentHint(target.tab.Handler, false, target.hasState)
		if a := result.Snapshot; a != nil {
			a.Page = q.Page
			a.Resource = target.tab.Resource
			if target.tab.Handler != "" {
				a.Document = ""
			}
			a.Title = target.tab.Title
			line, err := s.receipt(q.Session, *a, target.tab.Handler, hint)
			if err != nil {
				commandError(w, err.Error(), 400)
				return
			}
			msg += " | " + line
		} else if len(q.State) > 0 {
			commandError(w, "Opened, but the app did not confirm the initial state.", 409)
			return
		} else if hint != "" {
			msg += " | " + hint
		}
		respond(w, map[string]string{"message": msg})
	}
}
