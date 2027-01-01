package lite

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"moengine/core/internal/lite/agent"
)

const refreshNotice = "Refresh requested. The user must accept it first. The current instance remains active until reload; then use the new ref. No need to wait or poll."

var errOfflineRefresh = errors.New("Refresh with initial state requires a connected originating workspace. No update offered.")

type showTarget struct {
	path        string // The name as a file in the caller's directory.
	tab         presentation
	stream      chan []byte
	hasState    bool
	description string
	noteResult  string
	port        int    // Shows the service that path started, not the file.
	title       string // From that service's page.
}

// Fill only empty notes in the same transaction as the presentation. A plain
// document refresh has no new usage and must not register an unseen file.
func (t *showTarget) describe(tx *sql.Tx) error {
	var id string
	var err error
	if t.tab.Resource != "" {
		err = tx.QueryRow(`SELECT resource_id FROM workspace_resources WHERE id=?`, t.tab.Resource).Scan(&id)
	} else {
		id, err = resourceID(tx, "file", filepath.Join(t.tab.Root, t.tab.Name))
		if errors.Is(err, sql.ErrNoRows) {
			t.noteResult = "Notes not saved: document not registered. Show it without --refresh first."
			return nil
		}
	}
	if err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE node_resources SET description=?,revision=revision+1 WHERE id=? AND description=''`, t.description, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	t.noteResult = "Initial notes saved."
	if n == 0 {
		t.noteResult = `New notes not appended or saved. Existing notes unchanged. Read before updating: "$MOE_CLI" describe ` + id
	}
	return nil
}

// What a refresh means for a file, which needs no reload.
func refreshHint(handler string) string {
	switch handler {
	case imageViewer:
		return "The visible image updates automatically."
	case mediaPlayer:
		return "Reopen the player to load a changed media file."
	case textEditor:
		return "Visible text updates automatically unless there are unsaved edits. No approval needed."
	case pdfReader:
		return `Visible PDFs update automatically. No approval needed. To navigate, use show with --state '{"page":N}' instead.`
	case markdownEditor:
		return "Markdown updates automatically while reading. Editing pauses updates. No approval needed."
	}
	return ""
}

// The app's own reason, without the wrapping meant for state set.
func stateFailure(report string) string {
	report = strings.Join(strings.Fields(report), " ")
	report = strings.TrimPrefix(report, "Error: ")
	report = strings.TrimPrefix(report, "The app could not apply this state: ")
	report = strings.TrimSuffix(report, " | Check it before further changes.")
	return agent.Short(report, 200)
}

func (h *hosts) showCommand(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session, Name, Path, With, Page, Describe string
		Refresh                                   bool
		State                                     json.RawMessage
		Port                                      *int
	}
	if !decode(w, r, &q) {
		return
	}
	if len(q.Describe) > 16384 {
		commandError(w, "--describe accepts at most 16384 UTF-8 bytes", 400)
		return
	}
	target := showTarget{path: q.Path, hasState: len(q.State) > 0, description: strings.TrimSpace(q.Describe)}
	if target.hasState {
		var fields map[string]json.RawMessage
		if len(q.State) > 4<<20 || json.Unmarshal(q.State, &fields) != nil || fields == nil || fields["__proto__"] != nil || fields["constructor"] != nil || fields["prototype"] != nil {
			commandError(w, "--state requires a safe JSON object and a compatible web app or document.", 400)
			return
		}
	}
	if q.Port != nil {
		// Before taking any lock: the service may be slow to answer.
		title, err := probeService(r.Context(), *q.Port)
		if err != nil {
			commandError(w, err.Error(), 400)
			return
		}
		target.port, target.title = *q.Port, title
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
	// Notes are committed before the browser acknowledges any state change.
	reply := func(msg string, status int) {
		if target.noteResult != "" {
			msg += " | " + target.noteResult
		}
		if status != 200 {
			commandError(w, msg, status)
			return
		}
		respond(w, map[string]string{"message": msg})
	}
	if target.tab.Handler != "" && q.Refresh {
		if !target.hasState {
			reply(refreshHint(target.tab.Handler), 200)
			return
		}
		q.Refresh = false
	}
	if target.stream == nil {
		if q.Page == "" && len(q.State) == 0 && target.noteResult == "" {
			w.WriteHeader(204)
			return
		}
		msg := "Presentation recorded. No originating browser connected; no state delivered or reference issued."
		if q.Refresh {
			msg = refreshNotice
		}
		reply(msg, 200)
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
			reply("Refresh recorded, but the browser did not confirm staging the initial state. Do not retry automatically.", 409)
			return
		}
		reply("Request recorded. Browser confirmation timed out; state unconfirmed, no reference issued.", 200)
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
		if result.Error != "" && (q.Refresh || result.Snapshot == nil) {
			reply("Request recorded; state unconfirmed. Browser report: "+agent.Short(strings.Join(strings.Fields(result.Error), " "), 200), 409)
			return
		}
		if q.Refresh {
			if !result.Staged {
				reply("Refresh recorded but initial state not staged.", 409)
				return
			}
			reply(refreshNotice+" Initial values staged for this update only, subject to the new app's writable fields.", 200)
			return
		}
		msg, status := "Opened: "+strings.Join(strings.Fields(target.tab.Title), " "), 200
		if result.Error != "" {
			msg += ", but the requested state was not applied: " + stateFailure(result.Error)
			status = 409
		}
		if a := result.Snapshot; a != nil {
			a.Page = q.Page
			a.Resource = target.tab.Resource
			a.Title = target.tab.Title
			if target.tab.Handler != "" {
				a.Fields = "" // A viewer's description already names them.
			}
			line, err := s.receipt(q.Session, *a, target.tab.Handler)
			if err != nil {
				reply(err.Error(), 400)
				return
			}
			msg += " | " + line
		} else if len(q.State) > 0 {
			reply("Opened, but the app did not confirm the initial state.", 409)
			return
		}
		reply(msg, status)
	}
}
