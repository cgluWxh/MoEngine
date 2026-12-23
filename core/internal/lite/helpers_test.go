package lite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"moengine/core/internal/lite/claude"
)

const (
	secondID = "ae967a56-279e-475c-a2d0-a606473dce5c"
	thirdID  = "c3c9eb8e-6f5e-4985-a483-121a9d281199"
	cidOne   = "df9c05e6-f873-451d-9129-610ed789c3e5"
	cidTwo   = "70af405b-6e96-4f58-aad7-53e2b78ec6ef"
)

// Each session becomes the first member of its own work, as a first send would.
func join(t *testing.T, db *sql.DB, sessions ...string) {
	t.Helper()
	commit(t, db, func(tx *sql.Tx) error {
		for _, id := range sessions {
			if err := createWork(tx, id, "Work", "", "general", ""); err != nil {
				return err
			}
		}
		return nil
	})
}
func commit(t *testing.T, db *sql.DB, fn func(*sql.Tx) error) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = fn(tx); err == nil {
		err = tx.Commit()
	}
	if err != nil {
		t.Fatal(err)
	}
}
func count(t *testing.T, db *sql.DB, want int, query string, args ...any) {
	t.Helper()
	var got int
	if err := db.QueryRow(query, args...).Scan(&got); err != nil || got != want {
		t.Fatalf("%s: got %d want %d: %v", query, got, want, err)
	}
}

// The latest presentation of a conversation's work, then all of its uses.
func (h *hosts) snapshot(session string) (presentation, []presentation, error) {
	tabs, err := h.sessionUses(session)
	var latest presentation
	for _, t := range tabs {
		if !t.Unavailable {
			latest = t
		}
	}
	return latest, tabs, err
}
func (h *hosts) panel(session string) presentation {
	latest, _, _ := h.snapshot(session)
	return latest
}

// Paused queues exercise real admission without launching a model.
func pausedChat(t *testing.T, h *hosts, sessions ...string) *chat {
	c := &chat{metadata: h.store, hosts: h, index: claude.NewIndex(h.store.home), ctx: t.Context(), sessions: map[string]*run{}, seen: map[string]time.Time{}, states: newStateRouter()}
	h.states = c.states
	for _, id := range sessions {
		c.sessions[id] = &run{Queue: []claude.Prompt{{Text: "paused"}}}
	}
	return c
}
func jsonBody(t *testing.T, data any) io.Reader {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}
func post(t *testing.T, handler http.HandlerFunc, key, value string, data any, status int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/", jsonBody(t, data))
	r.SetPathValue(key, value)
	w := httptest.NewRecorder()
	handler(w, r)
	if w.Code != status {
		t.Fatalf("got %d want %d: %s", w.Code, status, w.Body.String())
	}
	return w
}
func (c *chat) testSend(t *testing.T, id, cid string, extra map[string]any, status int) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"cwd": c.home, "cid": cid, "model": "sonnet", "effort": "high", "text": "继续"}
	for k, v := range extra {
		body[k] = v
	}
	return post(t, c.send, "id", id, body, status)
}
