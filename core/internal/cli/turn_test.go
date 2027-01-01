package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// An agent kept between turns has no page in its environment.
func TestShowOnCurrentPage(t *testing.T) {
	var page any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/lite/turn/") {
			_, _ = w.Write([]byte(`{"page":"now-` + strings.TrimPrefix(r.URL.Path, "/api/lite/turn/") + `","turn":"t"}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		page = body["page"]
		_, _ = w.Write([]byte(`{"message":"Opened"}`))
	}))
	defer srv.Close()
	t.Setenv("MOE_CHAT_SESSION", "s")
	show := func(session string) {
		t.Helper()
		page = nil
		c := New(Config{Server: srv.URL, Token: "x"}, &bytes.Buffer{})
		if err := c.Show(t.Context(), "app", session, false, "", "", "", 0); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MOE_CHAT_PAGE", "")
	t.Setenv("MOE_CHAT_TURN", "")
	if show("s"); page != "now-s" {
		t.Fatal(page)
	}
	if show("other"); page != nil {
		t.Fatal("sent this page for another conversation: ", page)
	}
	t.Setenv("MOE_CHAT_PAGE", "fixed")
	t.Setenv("MOE_CHAT_TURN", "t")
	if show("s"); page != "fixed" {
		t.Fatal(page)
	}
}
