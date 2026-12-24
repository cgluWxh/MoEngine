package lite

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/lite/claude"
)

func TestStableInstanceControl(t *testing.T) {
	s := newStateRouter()
	snap := stateSnapshot{Page: testID, Instance: testID, Resource: "game", JSON: `{"generation":90}`, Version: 90, Writable: true}
	observe := func(session string, n int64, queued bool) (string, claude.Prompt) {
		t.Helper()
		snap.ControlVersion = &n
		p := claude.Prompt{}
		if queued {
			p.CID = testID
		}
		if err := s.admit(session, []stateSnapshot{snap}, &p, nil); err != nil {
			t.Fatal(err)
		}
		for id := range s.refs {
			if strings.Contains(p.Text, "Instance: "+id) {
				return id, p
			}
		}
		t.Fatal(p.Text)
		return "", p
	}
	id, _ := observe(testID, 0, false)
	snap.Version = 120
	same, q := observe(testID, 2, true)
	if same != id || s.refs[id].version != 0 {
		t.Fatal("queued snapshot changed active controls")
	}
	s.activate(q.Controls)
	if s.refs[id].version != 2 {
		t.Fatal("queued controls not activated")
	}
	same, _ = observe(testID, 1, false)
	if same != id || s.refs[id].version != 2 {
		t.Fatal("late read regressed controls")
	}
	other, _ := observe("another", 3, false)
	if other == id {
		t.Fatal("different session reused reference")
	}
	snap.Instance = "12345678-1234-4567-8000-123456789012"
	fresh, _ := observe(testID, 0, false)
	if fresh == id {
		t.Fatal("reloaded document reused reference")
	}
}

func resultTempDir(t *testing.T) string {
	dir := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
	return dir
}

func TestAppReceiptOrder(t *testing.T) {
	s := newStateRouter()
	a := stateSnapshot{Page: testID, Instance: testID, Resource: "quiz", JSON: `{"current":"c15"}`, Writable: true, Fields: "current", Description: "Question ID"}
	line, err := s.receipt(testID, a, "", "")
	if err != nil || len(s.refs) != 1 {
		t.Fatal(err, line)
	}
	for key := range s.refs {
		want := `ref=` + key + ` | state={"current":"c15"} | Writable: current | Data: Question ID | Action: "$MOE_CLI" state get ` + key + ` | "$MOE_CLI" state set ` + key + ` '<json>'`
		if line != want {
			t.Fatal(line)
		}
	}
}

func TestReceiptCapabilities(t *testing.T) {
	resultTempDir(t)
	s := newStateRouter()
	a := stateSnapshot{Page: testID, Instance: testID, Resource: "app", JSON: `{"x":"` + strings.Repeat("x", 17000) + `"}`}
	line, err := s.receipt(testID, a, "", "")
	if err != nil || strings.ContainsAny(line, "\n\r") || !strings.Contains(line, "Local attachment:") || !strings.Contains(line, "state get ") || strings.Contains(line, "state set") || strings.Contains(line, " js ") {
		t.Fatal(line, err)
	}
	a.JSON, a.Document = "", testID
	line, err = s.receipt(testID, a, "", "")
	if err != nil || !strings.Contains(line, `"$MOE_CLI" js `) || strings.Contains(line, "state ") || strings.Contains(line, " REF") {
		t.Fatal(line, err)
	}
}

func TestSharedRoute(t *testing.T) {
	s := newStateRouter()
	dir := resultTempDir(t)
	snap := stateSnapshot{Page: testID, Instance: testID, Version: 3, JSON: `{"x":1}`, Title: "PID"}
	p := claude.Prompt{Text: "question"}
	if err := s.admit(testID, []stateSnapshot{snap}, &p, nil); err != nil || len(s.refs) != 1 || !strings.Contains(p.Text, snap.JSON) {
		t.Fatal(p, err)
	}
	for _, ref := range s.refs {
		if !ref.readable || ref.writable {
			t.Fatal(ref)
		}
	}
	snap.Writable = true
	snap.JSON = `{"large":"` + strings.Repeat("x", 17000) + `"}`
	if err := s.admit(testID, []stateSnapshot{snap}, &p, nil); err != nil || len(s.refs) != 1 || len(p.Text) > 1000 {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "moe-state-*.json"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	if st, err := os.Stat(files[0]); err != nil || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		t.Fatal(st, err)
	}
	if data, err := os.ReadFile(files[0]); err != nil || string(data) != snap.JSON {
		t.Fatal(err)
	}
	var key string
	for k, ref := range s.refs {
		if ref.writable {
			key = k
		}
	}
	if !strings.Contains(p.Text, "Instance: "+key+" (state get, state set)") {
		t.Fatal(p.Text)
	}
	call := func(session string) int {
		w := httptest.NewRecorder()
		(&hosts{states: s}).setState(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"session":"`+session+`","page":"`+testID+`","ref":"`+key+`","patch":{"x":2}}`)))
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

func TestBriefSnapshot(t *testing.T) {
	s := newStateRouter()
	p := claude.Prompt{Text: "这里呢？"}
	big := `{"x":"` + strings.Repeat("x", 17000) + `"}`
	a := stateSnapshot{Page: testID, Instance: testID, Resource: "doc", Title: "B.pdf", JSON: big, Writable: true, Fields: "page", Description: "PDF", Active: true, Brief: true}
	if err := s.admit(testID, []stateSnapshot{a}, &p, nil); err != nil {
		t.Fatal(err)
	}
	head, body, _ := strings.Cut(p.Text, "]\n\n---\n\n")
	if body != "这里呢？" || strings.Contains(head, "\n") || !strings.HasSuffix(head, "(state get, state set) | Active resource at send time | No new changes, state omitted") {
		t.Fatal(p.Text)
	}
	if claude.Title(p.Text) != "这里呢？" {
		t.Fatal(claude.Title(p.Text))
	}
}
