package lite

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/lite/claude"
)

func TestSharedRoute(t *testing.T) {
	s := newStateRouter()
	home := t.TempDir()
	snap := stateSnapshot{Page: testID, Instance: testID, Version: 3, JSON: `{"x":1}`, Title: "PID"}
	p := claude.Prompt{Text: "question"}
	if err := s.admit(home, testID, []stateSnapshot{snap}, &p, nil); err != nil || len(s.refs) != 0 || !strings.Contains(p.Text, snap.JSON) {
		t.Fatal(p, err)
	}
	snap.Writable = true
	snap.JSON = `{"large":"` + strings.Repeat("x", 17000) + `"}`
	if err := s.admit(home, testID, []stateSnapshot{snap}, &p, nil); err != nil || len(s.refs) != 1 || len(p.Text) > 1000 {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(home, ".moe", "attachments", testID, "*.json"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	if data, err := os.ReadFile(files[0]); err != nil || string(data) != snap.JSON {
		t.Fatal(err)
	}
	var key string
	for k := range s.refs {
		key = k
	}
	if !strings.Contains(p.Text, "state set "+key) {
		t.Fatal(p.Text)
	}
	call := func(session string) int {
		w := httptest.NewRecorder()
		s.set(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"session":"`+session+`","ref":"`+key+`","patch":{"x":2}}`)))
		return w.Code
	}
	stream, closePage := s.connect(testID)
	if call("other") != 409 {
		t.Fatal("session mismatch")
	}
	for v := int64(3); v < 5; v++ {
		result := make(chan int, 1)
		go func() { result <- call(testID) }()
		select {
		case body := <-stream:
			var m struct {
				ID, Instance string
				Version      int64
			}
			if err := json.Unmarshal(body, &m); err != nil || m.Instance != testID || m.Version != v {
				t.Fatal(string(body))
			}
			b, _ := json.Marshal(patchReply{Page: testID, Version: v + 1})
			r := httptest.NewRequest("POST", "/", strings.NewReader(string(b)))
			r.SetPathValue("id", m.ID)
			s.reply(httptest.NewRecorder(), r)
			if <-result != 204 {
				t.Fatal("patch not accepted")
			}
		case <-time.After(time.Second):
			t.Fatal("no patch")
		}
	}
	closePage()
	if call(testID) != 409 {
		t.Fatal("closed page")
	}
}
