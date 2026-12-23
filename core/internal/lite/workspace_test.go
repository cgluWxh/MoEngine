package lite

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"moengine/core/internal/moeapi"
)

func TestReadImageRootAlias(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, alias := filepath.Join(home, "work"), filepath.Join(home, "alias")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	image := filepath.Join(root, "a.png")
	if err := os.WriteFile(image, []byte("picture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(image, filepath.Join(root, "link.png")); err != nil {
		t.Fatal(err)
	}
	h := &hosts{store: metadata{home: home}}
	for path, want := range map[string]int{"a.png": 200, filepath.Join(alias, "a.png"): 200, image: 200, "link.png": 404} {
		w := httptest.NewRecorder()
		h.serveReadImage(w, httptest.NewRequest("GET", "/", nil), alias, path)
		if w.Code != want {
			t.Errorf("%s: got %d, want %d", path, w.Code, want)
		}
	}
}

func TestWorkspaceTabsAndStreams(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "work")
	for name, body := range map[string]string{"app/moe.yaml": "name: player\nstatic: web\n", "app/web/index.html": "player", "app/web/localfiles/a.txt": "static", "work/notes/a.md": "![图](../a%20b.png)", "work/a b.png": "picture", "work/clips/a.mp4": "0123456789", "work/.env": "secret", "outside.png": "private"} {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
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
	h := newHosts(metadata{db, home}, &loginGate{next: mux, login: t.Context(), cookie: "console"}, mux, stores)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	stop := routes(t.Context(), mux, db, home, h)
	defer stop()
	h.workspace = func(string) string { return root }
	transcripts := filepath.Join(home, ".claude", "projects", "work")
	if err := os.MkdirAll(transcripts, 0700); err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(map[string]string{"cwd": root})
	line = append(line, []byte(`
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"pic","name":"Read","input":{"file_path":"a b.png"}},{"type":"tool_use","id":"plain","name":"Read","input":{"file_path":"a b.png"}},{"type":"tool_use","id":"failed","name":"Read","input":{"file_path":"a b.png"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"pic","content":[{"type":"image"}]},{"type":"tool_result","tool_use_id":"plain","content":"text"},{"type":"tool_result","tool_use_id":"failed","is_error":true,"content":[{"type":"image"}]}]}}
`)...)
	if err := os.WriteFile(filepath.Join(transcripts, testID+".jsonl"), line, 0600); err != nil {
		t.Fatal(err)
	}
	p, err := h.register(filepath.Join(home, "app"))
	if err != nil {
		t.Fatal(err)
	}
	if err = h.update(p, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"player", "notes/a.md", "./notes/a.md"} {
		if err = h.show(testID, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range [][2]string{{markdownEditor, ""}, {"player", markdownEditor}, {"notes/a.md", "missing"}, {"clips/a.mp4", markdownEditor}} {
		if err := h.presentWith(testID, invalid[0], false, invalid[1]); err == nil {
			t.Fatalf("unexpected launch: %v", invalid)
		}
	}
	before := h.panel(testID)
	if err := h.presentWith(testID, "notes/a.md", false, markdownEditor); err != nil {
		t.Fatal(err)
	}
	doc, tabs, _ := h.snapshot(testID)
	if before.Handler != markdownEditor || before.Resource != doc.Resource || doc.Handler != markdownEditor || tabs[0].Handler != "" {
		t.Fatal("handler changed file identity or attached to an application", tabs)
	}
	if len(tabs) != 2 || doc.Editor != markdownEditor || tabs[0].AppID == p.id() {
		t.Fatal(tabs)
	}
	request := func(method, path, cookie, span string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Cookie", cookie)
		if method != "GET" && method != "HEAD" {
			req.Header.Set("Origin", origin)
		}
		if span != "" {
			req.Header.Set("Range", span)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	const console = "moe_zergit=console"
	tool := origin + "/api/chat/tool/" + testID + "/"
	request("GET", tool+"pic?image=1", "", "", 401)
	request("GET", tool+"plain?image=1", console, "", 404)
	request("GET", tool+"failed?image=1", console, "", 404)
	if got := request("GET", tool+"pic?image=1&path=outside.png", console, "", 200); got.Body.String() != "picture" {
		t.Fatal(got)
	}
	download := origin + "/api/chat/download/"
	base := download + testID + "?path="
	for _, invalid := range []string{"notes/a.md", "./notes/a.md", "/notes/a.md", "/_moe/localfiles/.env", "/_moe/localfiles/%2e%2e/outside.png"} {
		request("GET", base+invalid, console, "", 404)
	}
	link := base + "/_moe/localfiles/"
	inline := link + "a%20b.png&inline=1"
	request("GET", inline, "", "", 401)
	request("GET", link+"notes/a.md&inline=1", console, "", 404)
	img := request("GET", inline, console, "", 200)
	if img.Header().Get("Content-Type") != "image/png" || img.Header().Get("Content-Disposition") != "" || img.Body.String() != "picture" {
		t.Fatal(img)
	}
	request("GET", link+"notes/a.md", "", "", 401)
	request("GET", link+"../outside.png", console, "", 404)
	request("GET", link+"notes", console, "", 404)
	request("GET", link+"a%20b.png", console, "bytes=0-2", 206)
	for _, u := range []string{link + "notes/a.md", download + doc.ID} {
		got := request("GET", u, console, "", 200)
		if got.Body.String() != "![图](../a%20b.png)" || got.Header().Get("Content-Disposition") != "attachment; filename=a.md" {
			t.Fatal(got)
		}
	}
	app := tabs[0]
	w := request("POST", origin+"/api/lite/apps/player/open?tab="+app.ID+"&appId="+app.AppID, console, "", 200)
	var launch struct{ URL string }
	if err = json.Unmarshal(w.Body.Bytes(), &launch); err != nil {
		t.Fatal(err)
	}
	cookie := request("GET", launch.URL, "", "", 200).Result().Cookies()[0]
	auth := cookie.Name + "=" + cookie.Value
	site := "http://" + app.AppID + "." + host
	files := site + "/_moe/localfiles/"
	request("GET", files+"clips/a.mp4", "", "", 401)
	w = request("GET", files+"clips/a.mp4", auth, "bytes=2-5", 206)
	if w.Body.String() != "2345" || w.Header().Get("Content-Range") != "bytes 2-5/10" {
		t.Fatal(w)
	}
	request("HEAD", files+"clips/a.mp4", auth, "", 200)
	for _, path := range []string{"clips/", "%2e%2e/outside.png", ".env", "app/web/index.html"} {
		request("GET", files+path, auth, "", 404)
	}
	if os.Symlink(filepath.Join(home, "outside.png"), filepath.Join(root, "link.png")) == nil {
		request("GET", files+"link.png", auth, "", 404)
	}
	if w = request("GET", site+"/localfiles/a.txt", auth, "", 200); w.Body.String() != "static" {
		t.Fatal("reserved ordinary app path")
	}
	// Closing is a browser matter. After a restart both uses still resolve, but
	// an unregistered or replaced project no longer does.
	mux = http.NewServeMux()
	h = newHosts(metadata{db, home}, &loginGate{next: mux, login: t.Context(), cookie: "console"}, mux, stores)
	stopAfterRestart := routes(t.Context(), mux, db, home, h)
	defer stopAfterRestart()
	if latest, entries, _ := h.snapshot(testID); latest.ID != doc.ID || len(entries) != 2 {
		t.Fatal(entries)
	}
	reopen := origin + "/api/lite/apps/player/open?embed=1&tab=" + app.ID
	request("POST", reopen, console, "", 200)
	if err = h.update(p, true); err != nil {
		t.Fatal(err)
	}
	request("POST", reopen, console, "", 404)
	replacement := p
	replacement.Dir = root
	if err = h.update(replacement, false); err != nil {
		t.Fatal(err)
	}
	request("POST", reopen, console, "", 404)
	h.workspace = func(string) string { return root }
	for _, dir := range []string{"notes", "clips"} {
		name := dir + "/paper.PDF"
		if err := os.WriteFile(filepath.Join(root, name), []byte("%PDF-"+dir), 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.show(testID, name); err != nil {
			t.Fatal(err)
		}
		pdf := h.panel(testID)
		if pdf.Handler != pdfReader {
			t.Fatal(pdf)
		}
		file := request("GET", download+pdf.ID, console, "", 200)
		if file.Body.String() != "%PDF-"+dir || file.Header().Get("Content-Disposition") != "attachment; filename=paper.PDF" {
			t.Fatal(file)
		}
	}
	if h.show(testID, pdfReader) == nil {
		t.Fatal("direct PDF launch")
	}
}
