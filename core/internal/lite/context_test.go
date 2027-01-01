package lite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContextConversations(t *testing.T) {
	h, _, home := testApp(t)
	join(t, h.store.db, testID, thirdID)
	c := pausedChat(t, h)
	defer c.index.close()
	h.conversations = c.contextConversations
	if lines, err := c.contextConversations(testID, home); err != nil || lines != "" {
		t.Fatal(lines, err)
	}
	commit(t, h.store.db, func(tx *sql.Tx) error { return addMember(tx, testID, secondID, "discussion", home, "Plan\nreview") })
	c.index.links[secondID] = link{Agent: "pi", Native: thirdID}
	w := post(t, h.contextCommand, "", "", map[string]string{"session": testID}, 200)
	var result struct{ Text string }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	want := "Conversation: Plan review | session=" + secondID + " | agent=pi | native=" + thirdID
	if !strings.HasSuffix(result.Text, want) || strings.Count(result.Text, "Conversation:") != 1 {
		t.Fatal(result.Text)
	}
}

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
	join(t, db, testID)
	if err = h.show(testID, "main.pdf"); err != nil {
		t.Fatal(err)
	}
	resource := h.panel(testID).Resource
	const review = "00000000-0000-4000-a000-000000000002"
	const blank = "00000000-0000-4000-a000-000000000003"
	post(t, h.discussionDraft, "", "", map[string]string{"id": review, "resource": resource}, 204)
	var body string
	if err = db.QueryRow(`SELECT body FROM drafts WHERE id=?`, review).Scan(&body); err != nil || !strings.Contains(body, "文档 · main.pdf") {
		t.Fatal(err, body)
	}
	if _, err = memberScope(db, review); err != errNotMember {
		t.Fatal("a draft joined the work", err)
	}
	commit(t, db, func(tx *sql.Tx) error { return addMember(tx, testID, review, "discussion", root, "") })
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
	a := stateSnapshot{ActiveAtQuery: true, Page: blank, Instance: review, Writable: true, Version: 4, JSON: `{"page":52}`}
	b := a
	b.Instance = testID
	b.JSON = `{"page":37}`
	raw, _ := json.Marshal(patchReply{Page: blank, Snapshots: []contextSnapshot{{"unrelated", b}, {resource, a}}})
	r := httptest.NewRequest("POST", "/", bytes.NewReader(raw))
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
		for _, want := range []string{"main.pdf", `"$MOE_CLI" show`, "state get " + key, "state set " + key + ` '{"page":N}'`, "state=" + a.JSON, "Active resource at query time"} {
			if !strings.Contains(last, want) {
				t.Fatalf("tail -1 missing %q: %s", want, out)
			}
		}
		if ref.session != review || ref.page != blank || ref.version != 4 {
			t.Fatal(ref)
		}
	}
}
