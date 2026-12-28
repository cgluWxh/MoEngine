package lite

import (
	"encoding/json"
	"moengine/core/internal/lite/claude"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenameSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	c := &chat{metadata: metadata{db, home}, index: newAgents(metadata{db, home}), sessions: map[string]*run{}}
	rename := func(title string, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"title": title})
		r := httptest.NewRequest("PATCH", "/", strings.NewReader(string(body)))
		r.SetPathValue("id", testID)
		w := httptest.NewRecorder()
		c.rename(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	rename("无历史", 409)
	rename(" \n", 400)
	dir := filepath.Join(claude.NewIndex(home).Root, "work")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, testID+".jsonl")
	original := `{"type":"user","cwd":"work","message":{"content":"hello"}}` + "\n"
	if err = os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	c.sessions[testID] = &run{ID: "busy"}
	rename("忙", 409)
	delete(c.sessions, testID)
	rename("第一次", 204)
	rename(" 第二次 ", 204)
	raw, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(raw), original) || strings.Count(string(raw), "\n") != 3 {
		t.Fatal(string(raw))
	}
	data, err := os.ReadFile(filepath.Join(dir, testID, "custom-title.json"))
	var side struct{ CustomTitle, By, At string }
	if err != nil || json.Unmarshal(data, &side) != nil || side.CustomTitle != "第二次" || side.By != "user" || side.At == "" {
		t.Fatal(err, string(data))
	}
	if err = os.WriteFile(path, append(raw, []byte(`{"type":"ai-title","aiTitle":"ignored"}`+"\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if s := c.index.Find(testID); s.Title != "第二次" || s.NamedTitle != s.Title {
		t.Fatal(s)
	}
	if _, err = db.Exec(`UPDATE workspace_sessions SET kind='fork' WHERE session=?`, testID); err != nil {
		t.Fatal(err)
	}
	rename("分支", 409)
}
