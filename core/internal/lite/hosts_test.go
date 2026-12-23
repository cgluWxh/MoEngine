package lite

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moengine/core/internal/moeapi"
)

func TestHostGrantAndStorage(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "demo")
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"moe.yaml": "name: demo\nstatic: web\n", "web/index.html": "hello"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	stores := moeapi.NewStores(home)
	defer stores.Close()
	mux := http.NewServeMux()
	gate := &loginGate{next: mux, login: t.Context(), cookie: "console"}
	h := newHosts(metadata{db, home}, gate, mux, stores)
	p, err := h.register(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	if err := h.show(testID, p.Name); err != nil {
		t.Fatal(err)
	}
	shown := h.panel(testID)
	if shown.ID == "" || shown.AppID != p.id() || h.panel("other").ID != "" {
		t.Fatal("presentation not scoped to session")
	}
	restored := newHosts(metadata{db, home}, gate, http.NewServeMux(), stores)
	if restored.panel(testID) != shown {
		t.Fatal("lost presentation on restart")
	}
	if err := h.show(testID, "unknown"); err == nil || h.panel(testID) != shown {
		t.Fatal("unregistered app replaced the current presentation")
	}
	request := func(method, url, cookie, from string, status int) *http.Response {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(`1`))
		r.Header.Set("Cookie", cookie)
		r.Header.Set("Origin", from)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d %s", method, r.URL.Path, w.Code, w.Body.String())
		}
		return w.Result()
	}
	app := "http://" + p.host()
	launch := request("POST", origin+"/api/lite/apps/demo/open", "moe_zergit=console", origin, 303).Header.Get("Location")
	request("GET", app+"/", "moe_zergit=console", "", 401)
	cookie := request("GET", launch, "", "", 200).Cookies()[0]
	auth := cookie.Name + "=" + cookie.Value
	request("GET", launch, "", "", 401)
	request("GET", app+"/", auth, "", 200)
	for _, path := range []string{"/_moe/theme.css", "/_moe/ui.css"} {
		style := request("GET", app+path, auth, "", 200)
		if !strings.HasPrefix(style.Header.Get("Content-Type"), "text/css") || style.Header.Get("ETag") == "" {
			t.Fatalf("missing CSS metadata for %s", path)
		}
		style.Body.Close()
	}
	request("GET", origin+"/api/lite/apps", auth, "", 401)
	key := app + "/_moe/v1/kv/user/one"
	request("PUT", key, auth, origin, 403)
	request("PUT", key, auth, app, 200)
	favorite := func(id, value string, status int) {
		t.Helper()
		r := httptest.NewRequest("PUT", origin+"/api/lite/apps/demo/favorite", strings.NewReader(`{"projectId":"`+id+`","favorite":`+value+`}`))
		r.Header.Set("Cookie", "moe_zergit=console")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	favorite(p.id(), "true", 204)
	request("GET", key, auth, "", 200)
	checkLibrary := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		restored.library(w, httptest.NewRequest("GET", origin+"/api/lite/library", nil))
		if w.Code != 200 || strings.Count(w.Body.String(), `"favorite":true`) != want || restored.panel(testID) != shown {
			t.Fatal(w.Body.String())
		}
	}
	checkLibrary(2) // Both launcher and usage entries, without invalidating the grant.
	favorite("stale-project", "false", 409)
	checkLibrary(2)
	favorite(p.id(), "false", 204)
	checkLibrary(0)
	if err = h.update(p, true); err != nil {
		t.Fatal(err)
	}
	request("GET", key, auth, "", 404)
	if h.panel(testID).ID != "" {
		t.Fatal("unhost must remove the presentation")
	}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	request("GET", key, auth, "", 401)
	if _, err = h.api.KV.Get(t.Context(), p.id(), 1, "one"); err != nil {
		t.Fatal(err)
	}
}
