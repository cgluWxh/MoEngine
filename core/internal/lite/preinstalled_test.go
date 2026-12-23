package lite

import (
	"archive/zip"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"moengine/core/internal/moeapi"
)

func TestPreinstalledTextApp(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	stores := moeapi.NewStores(home)
	defer stores.Close()
	mux := http.NewServeMux()
	h := newHosts(metadata{db, home}, &loginGate{next: mux, login: t.Context(), cookie: "console"}, mux, stores)
	h.workspace = func(string) string { return home }
	install := func(name string) {
		t.Helper()
		err := h.installApp(name, fstest.MapFS{
			"moe.yaml":       {Data: []byte("name: " + name + "\nstatic: web\nopen: text\n")},
			"web/index.html": {Data: []byte("original")},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	install(textEditor)
	p := h.projects[textEditor]
	if p.Open != "text" {
		t.Fatal(p)
	}
	index := filepath.Join(p.Dir, "web", "index.html")
	if err := os.WriteFile(index, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	install(textEditor)
	if content, err := os.ReadFile(index); err != nil || string(content) != "modified" {
		t.Fatal(string(content), err)
	}
	z, err := zip.OpenReader(filepath.Join(home, ".moe", "preinstalled-base", textEditor+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	if content, err := fs.ReadFile(z, "web/index.html"); err != nil || string(content) != "original" {
		t.Fatal(string(content), err)
	}
	if err := os.WriteFile(filepath.Join(home, "demo.typ"), []byte("= Hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := h.show(testID, "demo.typ"); err != nil {
		t.Fatal(err)
	}
	tab := h.panel(testID)
	if tab.Editor != textEditor {
		t.Fatal(tab)
	}
	install("other")
	if err := h.presentWith(testID, "demo.typ", false, "other"); err != nil {
		t.Fatal(err)
	}
	other := h.panel(testID)
	if other.Resource != tab.Resource || other.Editor != "other" {
		t.Fatal(other)
	}
	request := func(method, url, cookie, from, version string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader("updated"))
		r.Header.Set("Cookie", cookie)
		r.Header.Set("Origin", from)
		r.Header.Set("If-Match", version)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d %s", r.URL.Path, w.Code, w.Body.String())
		}
		return w
	}
	request("POST", origin+"/api/lite/apps/other/open?tab="+tab.ID, "moe_zergit=console", origin, "", 404)
	launch := request("POST", origin+"/api/lite/apps/other/open?tab="+other.ID, "moe_zergit=console", origin, "", 303).Header().Get("Location")
	cookie := request("GET", launch, "", "", "", 200).Result().Cookies()[0]
	auth := cookie.Name + "=" + cookie.Value
	site, _, _ := strings.Cut(launch, "/_moe/")
	url := site + "/_moe/document"
	get := request("GET", url, auth, "", "", 200)
	if get.Body.String() != "= Hello" {
		t.Fatal(get.Body.String())
	}
	tag := get.Header().Get("ETag")
	request("PUT", url, auth, site, tag, 204)
	request("PUT", url, auth, site, tag, 412)
	if err := os.RemoveAll(p.Dir); err != nil {
		t.Fatal(err)
	}
	install(textEditor)
	if _, err := os.Stat(index); !os.IsNotExist(err) {
		t.Fatal("deleted app reinstated")
	}
}

// Every kind goes through a registered app.
func TestPreinstalledViewers(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	stores := moeapi.NewStores(home)
	defer stores.Close()
	mux := http.NewServeMux()
	h := newHosts(metadata{db, home}, &loginGate{next: mux, login: t.Context(), cookie: "console"}, mux, stores)
	h.workspace = func(string) string { return home }
	app := func(name, kind string) fstest.MapFS {
		return fstest.MapFS{
			"moe.yaml":       {Data: []byte("name: " + name + "\nstatic: web\nopen: " + kind + "\n")},
			"web/index.html": {Data: []byte(name)},
		}
	}
	for kind, name := range openKinds {
		if err := h.installApp(name, app(name, kind)); err != nil {
			t.Fatal(err)
		}
		if h.show(testID, name) == nil {
			t.Fatal("opened without a file:", name)
		}
	}
	if err := h.installApp("my-pdf", app("my-pdf", "pdf")); err != nil {
		t.Fatal(err)
	}
	// A Markdown file opens with a Markdown or a text app, and reopens the same.
	if err := h.installApp("my-md", app("my-md", "markdown")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "d.md"), []byte("# x"), 0600); err != nil {
		t.Fatal(err)
	}
	for with, want := range map[string]string{"": markdownEditor, "my-md": markdownEditor, textEditor: textEditor} {
		if err := h.presentWith(testID, "d.md", false, with); err != nil {
			t.Fatal(err)
		}
		tab := h.panel(testID)
		if tab.Handler != want || with != "" && tab.Editor != with {
			t.Fatal(tab)
		}
		r := httptest.NewRequest("POST", origin+"/api/lite/apps/"+tab.Editor+"/open?tab="+tab.ID, nil)
		r.Header.Set("Cookie", "moe_zergit=console")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		if h.ServeHTTP(w, r); w.Code != 303 {
			t.Fatal(with, w.Code)
		}
	}
	for name, want := range map[string]string{"a.pdf": pdfReader, "b.png": imageViewer, "c.mp4": mediaPlayer} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("0123456789"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.presentWith(testID, name, false, textEditor); err == nil {
			t.Fatal("binary opened as text:", name)
		}
		if err := h.show(testID, name); err != nil {
			t.Fatal(err)
		}
		tab := h.panel(testID)
		if tab.Handler != want || tab.Editor != want {
			t.Fatal(tab)
		}
		if name == "a.pdf" {
			if err := h.presentWith(testID, name, false, "my-pdf"); err != nil {
				t.Fatal(err)
			}
			first := tab.Resource
			tab = h.panel(testID)
			if tab.Handler != pdfReader || tab.Editor != "my-pdf" || tab.Resource != first {
				t.Fatal(tab)
			}
		} else if err := h.presentWith(testID, name, false, "my-pdf"); err == nil {
			t.Fatal("PDF app opened", name)
		}
		r := httptest.NewRequest("POST", origin+"/api/lite/apps/"+tab.Editor+"/open?tab="+tab.ID, nil)
		r.Header.Set("Cookie", "moe_zergit=console")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		launch := w.Header().Get("Location")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", launch, nil))
		if w.Code != 200 {
			t.Fatal(name, w.Code)
		}
		cookie := w.Result().Cookies()[0]
		site, _, _ := strings.Cut(launch, "/_moe/")
		for method, status := range map[string]int{"GET": 206, "PUT": 405} {
			r = httptest.NewRequest(method, site+"/_moe/document", nil)
			r.AddCookie(cookie)
			r.Header.Set("Range", "bytes=2-5")
			r.Header.Set("Origin", site)
			w = httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != status || method == "GET" && w.Body.String() != "2345" {
				t.Fatal(name, method, w.Code, w.Body.String())
			}
		}
	}
}

func TestWatchDocumentReplacement(t *testing.T) {
	var watches documentWatches
	dir := canonicalTempDir(t)
	name := filepath.Join(dir, "demo.typ")
	if err := os.WriteFile(name, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	events, stop := watches.subscribe(name)
	other, release := watches.subscribe(filepath.Join(dir, "another.typ"))
	if len(watches.dirs) != 1 {
		t.Fatal("expected one shared directory watch")
	}
	for _, value := range []string{"replaced", "again"} {
		if err := os.WriteFile(name+".tmp", []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(name+".tmp", name); err != nil {
			t.Fatal(err)
		}
		select {
		case kind := <-events:
			if kind != "document-changed" {
				t.Fatal(kind)
			}
		case <-other:
			t.Fatal("unrelated file invalidated")
		case <-time.After(4 * time.Second):
			t.Fatal("no change notification")
		}
	}
	stop()
	release()
	if len(watches.dirs) != 0 || len(other) != 0 {
		t.Fatal("leaked watch or cross-file notification")
	}
}
