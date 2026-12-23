package lite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

const testID = "00000000-0000-4000-a000-000000000001"

func testRoutes(t *testing.T, home string) *http.ServeMux {
	t.Helper()
	db, err := openDB(filepath.Join(home, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	mux := http.NewServeMux()
	stop := routes(ctx, mux, db, home, &hosts{store: metadata{db, home}})
	t.Cleanup(func() { cancel(); stop(); db.Close() })
	return mux
}
func TestLoginAndDraft(t *testing.T) {
	g := &loginGate{next: testRoutes(t, t.TempDir())}
	_, token, _ := strings.Cut(g.issue(), "#")
	var session *http.Cookie
	request := func(method, path, from, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		r.Header.Set("Origin", from)
		if session != nil {
			r.AddCookie(session)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		if cookies := w.Result().Cookies(); len(cookies) > 0 {
			session = cookies[0]
		}
	}
	request("GET", "/api/chat/sessions", "", "", 401)
	request("GET", "/api/chat/events/"+testID, "", "", 401)
	request("POST", "/login", "http://other.localhost:4533", token, 403)
	request("POST", "/login", origin, token, 204)
	request("POST", "/login", origin, token, 401)
	if session == nil || !session.HttpOnly || session.Domain != "" {
		t.Fatal("expected host-only HttpOnly session")
	}
	path := "/api/chat/draft/" + testID
	request("PUT", path, "", `{}`, 403)
	request("PUT", path, origin, `{"text":"hello","quote":"excerpt"}`, 200)
	request("PUT", path, origin, `{"text":"stale"}`, 409)
	request("GET", "/api/chat/sessions", "", "", 200)
	request("POST", "/logout", origin, "", 204)
	request("GET", path, "", "", 401)
}
