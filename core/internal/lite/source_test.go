package lite

import (
	"moengine/core/internal/moeapi"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Match stored paths even when Windows TEMP uses an 8.3 alias.
func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSingleSourceAndHandoff(t *testing.T) {
	home := canonicalTempDir(t)
	db, e := openDB(filepath.Join(home, "lite.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	join(t, db, testID)
	stores := moeapi.NewStores(home)
	defer stores.Close()
	h := newHosts(metadata{db, home}, nil, http.NewServeMux(), stores)
	h.workspace = func(string) string { return home }
	file := filepath.Join(home, "a b.html")
	write := func(path, value string) {
		t.Helper()
		if e := os.WriteFile(path, []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(file, `<title>Q &amp; A</title>`)
	if e = h.show(testID, file); e != nil {
		t.Fatal(e)
	}
	p, ok := h.bySource(file)
	if !ok || p.Title != "Q & A" {
		t.Fatal(p)
	}
	for path, code := range map[string]int{"/": 200, "/lite.db": 404} {
		w := httptest.NewRecorder()
		serveSingle(w, httptest.NewRequest("GET", path, nil), p)
		if w.Code != code {
			t.Fatal(path, w.Code)
		}
	}
	for _, s := range []string{"PUT", "GET"} {
		r := httptest.NewRequest(s, "/api/v1/apps/"+p.Name+"/moe/kv/user/one?user=%40current", strings.NewReader(`42`))
		r.Header.Set("Authorization", "Bearer "+h.secret)
		w := httptest.NewRecorder()
		h.command(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	prompt, e := h.handoff(p, "discussion", home)
	if e != nil || strings.Contains(prompt, "--current-user") || strings.Contains(prompt, "grep ") || strings.Contains(prompt, "scratch directory") || !strings.Contains(prompt, file) || !strings.Contains(prompt, "source unless explicitly requested") {
		t.Fatal(prompt)
	}
	if prompt, e = h.handoff(p, "development", filepath.Join(home, ".moe", "scratch")); e != nil || !strings.Contains(prompt, "scratch directory") {
		t.Fatal("missing scratch hint")
	}
	resource := h.panel(testID).Resource
	write(file, "new")
	if e = h.present(testID, file, true); e != nil {
		t.Fatal(e)
	}
	dst := filepath.Join(home, "demo")
	if e = os.MkdirAll(filepath.Join(dst, "web"), 0700); e != nil {
		t.Fatal(e)
	}
	write(filepath.Join(dst, "moe.yaml"), "name: demo\nstatic: web\n")
	write(filepath.Join(dst, "web", "index.html"), "new")
	if e = h.migrateSource(p, dst); e != nil {
		t.Fatal(e)
	}
	next, ok := h.bySource(dst)
	if !ok || next.id() != p.id() || h.panel(testID).Resource != resource || h.panel(testID).Name != "demo" {
		t.Fatal(next, h.panel(testID))
	}
	if _, e = h.api.KV.Get(t.Context(), next.id(), 1, "one"); e != nil {
		t.Fatal(e)
	}
}
