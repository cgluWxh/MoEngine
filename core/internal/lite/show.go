package lite

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"moengine/core/internal/lite/claude"
)

const refreshNotice = "Refresh requested, not applied. The user must accept the update in the workspace. Reloading invalidates old state references. Do not chain state set, poll, or wait for approval."

type showTarget struct {
	tab    presentation
	stream chan []byte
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
	handler := fileHandler(q.Name)
	if len(q.State) > 0 {
		// PDF navigation is independent of the reader's automatic file updates.
		if handler == pdfReader {
			q.Refresh = false
		}
		var fields map[string]json.RawMessage
		if handler == markdownEditor || len(q.State) > 4<<20 || json.Unmarshal(q.State, &fields) != nil || fields == nil || fields["__proto__"] != nil || fields["constructor"] != nil || fields["prototype"] != nil {
			commandError(w, "--state requires a safe JSON object and a compatible web app or PDF reader.", 400)
			return
		}
	}
	var target *showTarget
	s := h.states
	if s != nil && (!q.Refresh || len(q.State) > 0) && validID.MatchString(q.Page) {
		s.mu.Lock()
		stream := s.pages[q.Page]
		s.mu.Unlock()
		if stream != nil {
			target = &showTarget{stream: stream}
		}
	}
	if q.Refresh && len(q.State) > 0 && target == nil {
		commandError(w, "Refresh with initial state requires a connected originating workspace. No update offered.", 409)
		return
	}
	if err := h.presentRequest(q.Session, q.Name, q.Refresh, q.With, target); err != nil {
		commandError(w, err.Error(), 400)
		return
	}
	if target == nil {
		if q.Refresh && handler != "" {
			msg := "Markdown updates automatically while visible in reading mode. Editing pauses updates. No approval needed."
			if handler == pdfReader {
				msg = `Visible PDFs update automatically. No approval needed. To direct the user to a page, use show with --state '{"page":N}' instead of --refresh.`
			}
			respond(w, map[string]string{"message": msg})
			return
		}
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
			commandError(w, "Request recorded; state unconfirmed. Browser report: "+claude.Short(result.Error, 200), 409)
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
		msg := "Opened: " + target.tab.Title
		if a := result.Snapshot; a != nil {
			a.Page = q.Page
			a.Title = target.tab.Title
			var prompt claude.Prompt
			if err := s.admit(h.store.home, q.Session, []stateSnapshot{*a}, &prompt, nil); err != nil {
				commandError(w, err.Error(), 400)
				return
			}
			msg += "\n" + strings.TrimSuffix(prompt.Text, "\n\n---\n\n")
		} else if len(q.State) > 0 {
			commandError(w, "Opened, but the app did not confirm the initial state.", 409)
			return
		}
		respond(w, map[string]string{"message": msg})
	}
}
