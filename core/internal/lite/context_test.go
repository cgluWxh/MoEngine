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

func TestDocumentContext(t *testing.T) {
	home, root := canonicalTempDir(t), canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}, states: newStateRouter(), workspace: func(string) string { return root }}
	if err = os.WriteFile(filepath.Join(root, "main.pdf"), []byte("pdf"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, err := h.presentation(root, "main.pdf")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = recordShow(tx, testID, "", doc, false); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	resource := h.panel(testID).Resource
	const review = "00000000-0000-4000-a000-000000000002"
	const blank = "00000000-0000-4000-a000-000000000003"
	create := func(id, kind, res string, want int) {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"id": id, "kind": kind, "resource": res})
		r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
		r.SetPathValue("session", testID)
		w := httptest.NewRecorder()
		h.member(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	create(review, "development", resource, 409)
	create(review, "reuse", resource, 409)
	create(review, "discussion", resource, 204)
	create(blank, "discussion", "", 204)
	for id, label := range map[string]string{review: "文档 · main.pdf", blank: "工作区 · "} {
		var body string
		if err = db.QueryRow(`SELECT body FROM drafts WHERE id=?`, id).Scan(&body); err != nil || !strings.Contains(body, label) || strings.Contains(body, "main.pdf") != (id == review) || scopeFor(db, id) != testID {
			t.Fatal(err, body)
		}
	}
	if h.panel(review).Resource != resource {
		t.Fatal("document identity changed")
	}
	stream, closePage := h.states.connect(blank)
	defer closePage()
	other, closeOther := h.states.connect(testID)
	defer closeOther()
	inspect := func(page string) string {
		b, _ := json.Marshal(map[string]string{"session": review, "page": page})
		w := httptest.NewRecorder()
		h.contextCommand(w, httptest.NewRequest("POST", "/", bytes.NewReader(b)))
		var out struct{ Text string }
		json.Unmarshal(w.Body.Bytes(), &out)
		return out.Text
	}
	if out := inspect(""); !strings.Contains(out, "unavailable") || !strings.Contains(out, filepath.Join(root, "main.pdf")) {
		t.Fatal(out)
	}
	done := make(chan string, 1)
	go func() { done <- inspect(blank) }()
	var event struct {
		ID, Op    string
		Resources []string
	}
	select {
	case data := <-stream:
		if json.Unmarshal(data, &event) != nil || event.Op != "context" || len(event.Resources) != 1 || event.Resources[0] != resource {
			t.Fatal(string(data))
		}
	case <-other:
		t.Fatal("queried another page")
	case <-time.After(time.Second):
		t.Fatal("missing context query")
	}
	a := stateSnapshot{Page: blank, Instance: review, Writable: true, Version: 4, JSON: `{"page":52}`}
	b := a
	b.Instance = testID
	b.JSON = `{"page":37}`
	body, _ := json.Marshal(patchReply{Page: blank, Snapshots: []contextSnapshot{{"unrelated", b}, {resource, a}}})
	r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
	r.SetPathValue("id", event.ID)
	w := httptest.NewRecorder()
	h.states.reply(w, r)
	out := <-done
	if !strings.Contains(out, a.JSON) || strings.Contains(out, b.JSON) || !strings.Contains(out, "state set") || !strings.Contains(w.Body.String(), review) {
		t.Fatal(out, w.Body.String())
	}
	if len(h.states.refs) != 1 {
		t.Fatal(h.states.refs)
	}
	for key, ref := range h.states.refs {
		lines := strings.Split(out, "\n")
		last := lines[len(lines)-1]
		for _, want := range []string{"main.pdf", `"$MOE_CLI" show`, "state get " + key, "state set " + key + ` '{"page":N}'`, "state=" + a.JSON} {
			if !strings.Contains(last, want) {
				t.Fatalf("tail -1 missing %q: %s", want, out)
			}
		}
		if ref.session != review || ref.page != blank || ref.version != 4 {
			t.Fatal(ref)
		}
	}
}
