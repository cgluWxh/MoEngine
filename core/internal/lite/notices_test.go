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
	n.mu.Lock()
	for k := range n.pending {
		id = k
	}
	n.mu.Unlock()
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
	n.publish(t.Context(), testID, "Title", completionStatus(fmt.Errorf("secret error"), true))
	select {
	case payload := <-sent:
		if payload["status"] != "任务失败，队列已暂停" || payload["title"] != "Title" || len(payload) != 4 || payload["id"] == id {
			t.Fatal(payload)
		}
	case <-time.After(noticeDelay + 2*time.Second):
		t.Fatal("missing fallback")
	}
}
