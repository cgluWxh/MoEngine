package lite

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScriptOutput(t *testing.T) {
	dir := resultTempDir(t)
	for raw, want := range map[string]string{`"foo\nbar"`: `"foo\nbar"`, "[1,\n2]": "[1,2]", `""`: "Command Executed", `null`: "null", `false`: "false", `{"n":1}`: `{"n":1}`} {
		if got, err := scriptOutput(raw); err != nil || got != want {
			t.Fatal(raw, got, err)
		}
	}
	for _, ext := range []string{".json", ".txt"} {
		raw := `"` + strings.Repeat("x", 17000) + `"`
		if ext == ".json" {
			raw = "[" + raw + "]"
		}
		out, err := scriptOutput(raw)
		if err != nil || !strings.HasSuffix(out, ext) || strings.ContainsAny(out, "\r\n") || len(out) > 500 {
			t.Fatal(err, out)
		}
		_, path, _ := strings.Cut(out, "bytes: ")
		if !filepath.IsAbs(path) || filepath.Dir(path) != dir || !strings.HasPrefix(filepath.Base(path), "moe-js-") {
			t.Fatal(path)
		}
		if ext == ".txt" {
			raw = strings.Trim(raw, `"`)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != raw {
			t.Fatal(path, err)
		}
	}
}

func TestJSInstance(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	p := project{Name: "pid", Title: "PID", Dir: home}
	s := newStateRouter()
	h := &hosts{store: metadata{db, home}, projects: map[string]project{"pid": p}, states: s, workspace: func(string) string { return home }, secret: "secret"}
	if err := h.show(testID, p.Name); err != nil {
		t.Fatal(err)
	}
	resource := h.panel(testID).Resource
	const other = "12345678-1234-4567-8000-123456789012"
	ref := "live"
	s.refs[ref] = instanceRef{session: testID, page: testID, resource: resource, document: other, until: time.Now().Add(stateTTL)}
	missing := s.refs[ref]
	missing.resource = "missing"
	s.refs["missing"] = missing
	stream, disconnect := s.connect(testID)
	defer disconnect()
	request := func(session, page, ref, origin string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(map[string]string{"session": session, "page": page, "ref": ref, "code": "document.title", "turn": other})
		req := httptest.NewRequest("POST", "/api/lite/js", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.command(w, req)
		return w
	}
	if request(testID, testID, ref, "https://app.example").Code != 403 || request(other, testID, ref, "").Code != 409 || request(testID, other, ref, "").Code != 409 || request(testID, testID, "missing", "").Code != 409 {
		t.Fatal("accepted invalid caller or target")
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(testID, testID, ref, "") }()
	select {
	case msg := <-stream:
		var event struct{ ID, Op, Resource, Document, Code string }
		if json.Unmarshal(msg, &event) != nil || event.Op != "js" || event.Document != other || event.Resource != resource || event.Code != "document.title" {
			t.Fatal(string(msg))
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"page":"`+testID+`","result":"42"}`))
		r.SetPathValue("id", event.ID)
		s.reply(httptest.NewRecorder(), r)
	case w := <-done:
		t.Fatal(w.Body.String())
	case <-time.After(2 * time.Second):
		t.Fatal("no script request")
	}
	if w := <-done; w.Code != 200 || !strings.Contains(w.Body.String(), `"42"`) {
		t.Fatal(w.Body.String())
	}
	disconnect()
	if request(testID, testID, ref, "").Code != 409 {
		t.Fatal("offline instance")
	}
}
