package lite

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moengine/core/internal/lite/claude"
)

func TestPendingFork(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	root := filepath.Join(home, ".claude", "projects", "paper")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(root, testID+".jsonl")
	cwd, _ := json.Marshal(home)
	prefix := fmt.Sprintf(`{"cwd":%s,"type":"user","message":{"content":"first"}}
{"type":"assistant","uuid":"cut","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"complete"}]}}
`, cwd)
	suffix := `{"type":"user","message":{"content":"later"}}
{"type":"assistant","uuid":"later","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"later"}]}}
`
	if err := os.WriteFile(parent, []byte(prefix+suffix), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := openDB(filepath.Join(home, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}}
	c := &chat{hosts: h, metadata: h.store, index: claude.NewIndex(home), sessions: map[string]*run{testID: {ID: "running", Cut: int64(len(prefix))}}}
	const child = "00000000-0000-4000-a000-000000000002"
	mux := testRoutes(t, home)
	request := func(method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/chat/"+path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	request("PUT", "draft/"+testID, `{"text":"parent draft","quote":"{\"quotes\":[{\"text\":\"original quote\"}]}"}`, 200)
	fork := func(rev, code int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"child":%q,"rev":%d}`, child, rev)))
		req.SetPathValue("id", testID)
		w := httptest.NewRecorder()
		c.fork(w, req)
		if w.Code != code {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	fork(0, 409)
	if p, _ := c.pendingFork(child); p != nil {
		t.Fatal("partial fork")
	}
	fork(1, 204)
	point, err := c.pendingFork(child)
	if err != nil || point == nil || point.Boundary != "cut" || point.End != int64(len(prefix)) {
		t.Fatal(point, err)
	}
	count(t, db, 0, `SELECT count(*) FROM workspace_sessions`)
	if got := request("GET", "draft/"+testID, "", 200); !strings.Contains(got, "original quote") || !strings.Contains(got, "parent draft") || !strings.Contains(got, "已创建分支") {
		t.Fatal(got)
	}
	if got := request("GET", "draft/"+child, "", 200); strings.Contains(got, "parent draft") || !strings.Contains(got, "来自分支") {
		t.Fatal(got)
	}
	request("PUT", "draft/"+child, `{"text":"half written","rev":1}`, 200)
	mux = testRoutes(t, home)
	if got := request("GET", "draft/"+child, "", 200); !strings.Contains(got, "half written") {
		t.Fatal(got)
	}
	var listing struct{ Items []summary }
	if err := json.Unmarshal([]byte(request("GET", "sessions", "", 200)), &listing); err != nil || len(listing.Items) < 2 || listing.Items[0].ID != child || !listing.Items[0].PendingFork {
		t.Fatal(listing, err)
	}
	if got := request("GET", "history/"+child, "", 200); strings.Contains(got, "later") || !strings.Contains(got, "complete") {
		t.Fatal(got)
	}
	// Including the first send of an external parent, both sides join one work.
	if dir := c.sessionDir(child); dir != home {
		t.Fatal(dir)
	}
	for range 2 {
		if err := c.accept(child, cidOne, "继续", claude.Session{ID: child, Cwd: home}, joinRequest{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	count(t, db, 2, `SELECT count(*) FROM workspace_sessions WHERE workspace=?`, testID)
	count(t, db, 1, `SELECT count(*) FROM workspace_sessions WHERE session=? AND kind='fork'`, child)
	if err := os.Truncate(parent, 0); err != nil {
		t.Fatal(err)
	}
	request("GET", "history/"+child, "", 409)
	childPath := filepath.Join(root, child+".jsonl")
	if err := os.WriteFile(childPath, []byte(prefix), 0600); err != nil {
		t.Fatal(err)
	}
	c.reconcileForks()
	if p, _ := c.pendingFork(child); p == nil {
		t.Fatal("lost pending fork before first child message")
	}
	if err := os.WriteFile(childPath, []byte(prefix+suffix), 0600); err != nil {
		t.Fatal(err)
	}
	c.reconcileForks()
	if p, _ := c.pendingFork(child); p != nil {
		t.Fatal("materialized branch still pending")
	}
}
