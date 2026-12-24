package lite

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDocumentRefreshKeepsPresentation(t *testing.T) {
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	h := &hosts{store: metadata{db, home}, workspace: func(string) string { return home }}
	for _, name := range []string{"report.pdf", "notes.md", "notes.markdown", "results.typ", "no_extension"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("draft"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.show(testID, name); err != nil {
			t.Fatal(err)
		}
		before := h.panel(testID)
		w := httptest.NewRecorder()
		body := `{"session":"` + testID + `","name":"` + name + `","refresh":true}`
		h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "No approval needed") || h.panel(testID).ID != before.ID {
			t.Fatal(name, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	body := `{"session":"` + testID + `","name":"report.pdf","refresh":true,"state":{"page":13}}`
	h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
	if tab := h.panel(testID); w.Code != 200 || tab.Refresh || tab.Name != "report.pdf" || !strings.Contains(w.Body.String(), "No originating browser") {
		t.Fatal(tab, w.Code, w.Body.String())
	}
}

func TestShowDescribe(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	h := &hosts{store: metadata{db, home}, workspace: func(string) string { return home }}
	if err := os.WriteFile(filepath.Join(home, "clip.mp4"), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	show := func(note string, refresh bool, status int) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"name": "clip.mp4", "session": testID, "describe": note, "refresh": refresh})
		w := httptest.NewRecorder()
		h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		if status != 200 {
			return ""
		}
		var result struct{ Message string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(result.Message, "\r\n") {
			t.Fatalf("show receipt must survive head -1 and tail -1: %q", result.Message)
		}
		return result.Message
	}
	show(strings.Repeat("字", 5500), false, 400)
	if msg := show("not registered", true, 200); !strings.Contains(msg, "Notes not saved") {
		t.Fatal(msg)
	}
	count(t, db, 0, `SELECT count(*) FROM node_resources`)
	if msg := show("STT: 测试", false, 200); !strings.Contains(msg, "Initial notes saved") {
		t.Fatal(msg)
	}
	id := h.panel(testID).ResourceID
	for _, refresh := range []bool{true, false} {
		msg := show("new notes\nsecond line", refresh, 200)
		if !strings.Contains(msg, "New notes not appended or saved") || !strings.Contains(msg, `"$MOE_CLI" describe `+id) {
			t.Fatal(msg)
		}
	}
	count(t, db, 1, `SELECT count(*) FROM node_resources WHERE id=? AND description='STT: 测试' AND revision=1`, id)
	count(t, db, 2, `SELECT count(*) FROM presentation_intents`)
}

func TestMarkdownShowSingleLine(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	if err := os.WriteFile(filepath.Join(home, "复习计划.md"), []byte("# 复习"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &hosts{store: metadata{db, home}, states: newStateRouter(), workspace: func(string) string { return home }}
	stream, closePage := h.states.connect(testID)
	defer closePage()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		body := `{"session":"` + testID + `","page":"` + testID + `","name":"复习计划.md","describe":"study notes"}`
		h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		done <- w
	}()
	select {
	case b := <-stream:
		var event struct{ ID string }
		if err := json.Unmarshal(b, &event); err != nil {
			t.Fatal(err)
		}
		snap := stateSnapshot{Instance: testID, Document: testID, Description: "one\ntwo", Writable: true, JSON: "{\n  \"section\": [\"a  b\"]\n}"}
		body, _ := json.Marshal(patchReply{Page: testID, Snapshot: &snap})
		r := httptest.NewRequest("POST", "/", strings.NewReader(string(body)))
		r.SetPathValue("id", event.ID)
		h.states.reply(httptest.NewRecorder(), r)
	case w := <-done:
		t.Fatal(w.Body.String())
	case <-time.After(2 * time.Second):
		t.Fatal("missing show event")
	}
	w := <-done
	var result struct{ Message string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(h.states.refs) != 1 {
		t.Fatal(w.Body.String())
	}
	line := result.Message
	if strings.ContainsAny(line, "\r\n") || !strings.Contains(line, `"$MOE_CLI" js`) {
		t.Fatal(line)
	}
	for key := range h.states.refs {
		for _, want := range []string{"Opened: 复习计划.md", "Initial notes saved.", "ref=" + key, "state get " + key, "state set " + key + ` '{"find":`, `state={"section":["a  b"]}`} {
			if !strings.Contains(line, want) {
				t.Fatalf("missing %q in %s", want, line)
			}
		}
	}
}

func TestRefreshStagesWithoutPatching(t *testing.T) {
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	p := project{Name: "pid", Title: "PID", Dir: home}
	h := &hosts{store: metadata{db, home}, projects: map[string]project{p.Name: p}, states: newStateRouter(), workspace: func(string) string { return home }}
	if err := h.show(testID, p.Name); err != nil {
		t.Fatal(err)
	}
	before := h.panel(testID)
	request := func() *httptest.ResponseRecorder {
		body := `{"session":"` + testID + `","page":"` + testID + `","name":"pid","refresh":true,"state":{"delay":200},"describe":"PID example"}`
		w := httptest.NewRecorder()
		h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		return w
	}
	if w := request(); w.Code != 409 || h.panel(testID).ID != before.ID {
		t.Fatal("offline request must not queue a stateless refresh", w.Body.String())
	}
	count(t, db, 0, `SELECT count(*) FROM node_resources WHERE description<>''`)
	stream, closePage := h.states.connect(testID)
	defer closePage()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request() }()
	select {
	case b := <-stream:
		var event struct {
			Op, ID, Resource, Intent string
			Initial                  json.RawMessage
		}
		if json.Unmarshal(b, &event) != nil || event.Op != "refresh" || event.Resource != before.Resource || event.Intent == before.ID || string(event.Initial) != `{"delay":200}` {
			t.Fatal(string(b))
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"page":"`+testID+`","staged":true}`))
		r.SetPathValue("id", event.ID)
		h.states.reply(httptest.NewRecorder(), r)
	case w := <-done:
		t.Fatal(w.Body.String())
	case <-time.After(2 * time.Second):
		t.Fatal("no refresh event")
	}
	w := <-done
	if w.Code != 200 || !strings.Contains(w.Body.String(), "user must accept") || !strings.Contains(w.Body.String(), "staged") || !strings.Contains(w.Body.String(), "Initial notes saved") || len(h.states.refs) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestShowUsesCallerDirectory(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	sub := filepath.Join(home, "review")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{home, sub} {
		if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("#"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := project{Name: "pid", Title: "PID", Dir: home}
	h := &hosts{store: metadata{db, home}, projects: map[string]project{"pid": app}, workspace: func(string) string { return home }}
	show := func(name, path string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"session": testID, "name": name, "path": path})
		w := httptest.NewRecorder()
		h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
		return w
	}
	if w := show("notes.md", filepath.Join(sub, "notes.md")); w.Code != 204 || h.panel(testID).Name != "review/notes.md" {
		t.Fatal(w.Code, w.Body, h.panel(testID).Name)
	}
	if w := show("missing.md", filepath.Join(sub, "missing.md")); w.Code != 400 || !strings.Contains(w.Body.String(), "File not found") {
		t.Fatal(w.Code, w.Body)
	}
	if w := show("pid", filepath.Join(sub, "pid")); w.Code != 204 || h.panel(testID).Name != "pid" {
		t.Fatal("a registered name must win over a path", w.Code, w.Body)
	}
}

// A place that cannot be found leaves the file open: one line says so and still
// carries the ref and where the file is now.
func TestShowReportsOpenFileOnBadState(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	if err := os.WriteFile(filepath.Join(home, "a.pdf"), []byte("%PDF-"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &hosts{store: metadata{db, home}, states: newStateRouter(), workspace: func(string) string { return home }}
	stream, closePage := h.states.connect(testID)
	defer closePage()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		body := `{"session":"` + testID + `","page":"` + testID + `","name":"a.pdf","state":{"find":"x"}}`
		h.showCommand(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		done <- w
	}()
	var event struct{ ID string }
	select {
	case b := <-stream:
		if err := json.Unmarshal(b, &event); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing show event")
	}
	snap := stateSnapshot{Instance: testID, Document: testID, Writable: true, Fields: "page, find", JSON: `{"page":3}`}
	body, _ := json.Marshal(patchReply{Page: testID, Snapshot: &snap, Error: "Error: The app could not apply this state: 未找到匹配文字 | Check it before further changes."})
	r := httptest.NewRequest("POST", "/", strings.NewReader(string(body)))
	r.SetPathValue("id", event.ID)
	h.states.reply(httptest.NewRecorder(), r)
	w := <-done
	var result struct{ Error string }
	if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(h.states.refs) != 1 {
		t.Fatal(w.Code, w.Body)
	}
	for key, ref := range h.states.refs {
		// The browser matches the loaded page, so the ref must keep its identity.
		if len(key) != 6 || ref.document != testID {
			t.Fatal(key, ref)
		}
		want := `Opened: a.pdf, but the requested state was not applied: 未找到匹配文字 | ref=` + key + ` | state={"page":3} | Action: `
		if !strings.HasPrefix(result.Error, want) || strings.Contains(result.Error, "\n") {
			t.Fatal(result.Error)
		}
	}
}
