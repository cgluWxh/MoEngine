package lite

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"moengine/core/internal/cli"
)

func TestNoticeReceiptAndFallback(t *testing.T) {
	defer func(d time.Duration) { seenDelay = d }(seenDelay)
	seenDelay = noticeDelay + time.Second
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sent := make(chan map[string]string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/workbench/notify" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("unexpected request")
		}
		var data map[string]string
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Error(err)
		}
		sent <- data
		respond(w, struct{}{})
	}))
	defer server.Close()
	t.Setenv("MOE_SERVER", server.URL)
	t.Setenv("MOE_TOKEN", "test")
	config, err := cli.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	n := &notices{store: metadata{db, home}, bridge: &hosted{config: config, node: "node"}}
	mux := http.NewServeMux()
	n.routes(mux)
	n.publish(t.Context(), testID, "Title", "任务已完成")
	var id string
	latest := func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		for k := range n.pending {
			id = k
		}
	}
	latest()
	act := func(action, claim string, want int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/chat/notices/"+id+"/"+action, strings.NewReader(fmt.Sprintf(`{"claim":%q}`, claim)))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d", action, w.Code)
		}
		var result struct{ Claim string }
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result.Claim
	}
	claim := act("claim", "", 200)
	act("claim", "", 409)
	act("ack", "other", 409)
	act("ack", claim, 204)
	act("claim", "", 410)
	// Shown and seen settle it in either order; seen needs no claim.
	for _, order := range [][]string{{"shown", "seen"}, {"seen", "shown"}} {
		n.publish(t.Context(), testID, "Title", "任务已完成")
		latest()
		act("seen", "", 409)
		claim = act("claim", "", 200)
		act("shown", "other", 409)
		for _, step := range order {
			act(step, map[string]string{"shown": claim}[step], 204)
		}
		act("seen", "", 410)
	}
	n.publish(t.Context(), testID, "Title", completionStatus(fmt.Errorf("secret error")))
	old := id
	latest()
	act("shown", act("claim", "", 200), 204) // Never seen: still falls back, but later.
	shown := time.Now()
	select {
	case payload := <-sent:
		if time.Since(shown) < noticeDelay+500*time.Millisecond {
			t.Fatal("fell back before the longer deadline")
		}
		if payload["status"] != "任务失败" || payload["title"] != "Title" || len(payload) != 4 || payload["id"] != id || id == old {
			t.Fatal(payload)
		}
	case <-time.After(seenDelay + 2*time.Second):
		t.Fatal("missing fallback")
	}
}
