package lite

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"moengine/core/internal/moeapi"
)

func serviceServer(t *testing.T, name string) (*httptest.Server, int) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "script-src 'none'")
		io.WriteString(w, "<!doctype html><title>"+name+"</title><p>"+name)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=5")
		http.SetCookie(w, &http.Cookie{Name: "moe_local_app", Value: "stolen"})
		http.SetCookie(w, &http.Cookie{Name: "own", Value: "1"})
		io.WriteString(w, r.Host+" "+r.Header.Get("Origin")+" "+r.Header.Get("Cookie"))
	})
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/there?x=1", 302)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil) // Rejects a foreign Origin.
		if err != nil {
			return
		}
		defer ws.CloseNow()
		kind, data, err := ws.Read(r.Context())
		if err == nil {
			_ = ws.Write(r.Context(), kind, append([]byte("echo "), data...))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return srv, port
}

func TestLocalService(t *testing.T) {
	home := canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	stores := moeapi.NewStores(home)
	defer stores.Close()
	h := newHosts(metadata{db, home}, &loginGate{login: t.Context()}, http.NewServeMux(), stores)
	h.workspace = func(string) string { return home }
	entry := filepath.Join(home, "start.sh")
	if err = os.WriteFile(entry, []byte("python3 app.py\n"), 0600); err != nil {
		t.Fatal(err)
	}
	show := func(path string, port any, status int) string {
		t.Helper()
		body := map[string]any{"session": testID, "name": path, "path": path}
		if port != nil {
			body["port"] = port
		}
		return post(t, h.showCommand, "", "", body, status).Body.String()
	}
	first, port := serviceServer(t, "Robot")
	show(entry, nil, 204)
	show(entry, port, 204)
	tab := h.panel(testID)
	if tab.Handler != "" || tab.Title != "Robot :"+strconv.Itoa(port) {
		t.Fatalf("%+v", tab)
	}
	count(t, db, 1, `SELECT count(*) FROM node_resources`)
	count(t, db, 2, `SELECT count(*) FROM workspace_resources`)
	show(filepath.Join(filepath.Dir(home), "outside.sh"), port, 400)
	show(home, port, 400)
	show(filepath.Join(home, "page.html"), port, 400)
	show(entry, 4533, 400)

	// The real entrance: a grant, its ticket, then the cookie.
	r := httptest.NewRequest("POST", "/?embed=1&tab="+tab.ID, nil)
	r.SetPathValue("name", tab.Name)
	w := httptest.NewRecorder()
	h.launch(w, r)
	_, ticket, ok := strings.Cut(w.Body.String(), "ticket=")
	if !ok {
		t.Fatal(w.Body.String())
	}
	site := tab.AppID + "." + host
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.Host = site; h.ServeHTTP(w, r) }))
	defer front.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var cookie string
	get := func(path string, headers ...string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest("GET", front.URL+path, nil)
		req.Header.Set("Cookie", cookie)
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		return res, string(data)
	}
	if res, _ := get("/"); res.StatusCode != 401 {
		t.Fatal("served without a grant", res.StatusCode)
	}
	res, _ := get("/_moe/launch?ticket=" + strings.TrimRight(ticket, "\"}\n"))
	cookie = strings.Split(res.Header.Get("Set-Cookie"), ";")[0] + "; own=1"
	res, body := get("/", "Sec-Fetch-Dest", "iframe")
	if !strings.HasPrefix(body, `<!doctype html><script src="/_moe/diagnostics.js"`) || res.Header.Get("X-Frame-Options") != "" || len(res.Header.Values("Content-Security-Policy")) != 1 || !strings.HasPrefix(res.Header.Get("Content-Security-Policy"), "frame-ancestors") {
		t.Fatal(body, res.Header)
	}
	if _, body = get("/"); strings.Contains(body, "diagnostics") {
		t.Fatal("changed a page read by fetch")
	}
	addr := "localhost:" + strconv.Itoa(port)
	res, body = get("/echo", "Origin", "http://"+site)
	if body != addr+" http://"+addr+" own=1" || res.Header.Get("Cache-Control") != "max-age=5" || len(res.Cookies()) != 1 {
		t.Fatal(body, res.Header)
	}
	if res, _ = get("/echo", "Origin", "http://evil.test"); res.StatusCode != 403 {
		t.Fatal(res.StatusCode)
	}
	if res, _ = get("/away"); res.Header.Get("Location") != "/there?x=1" {
		t.Fatal(res.Header)
	}
	// The page and the CLI share one KV.
	put := httptest.NewRequest("PUT", "/api/v1/apps/"+tab.Name+"/moe/kv/user/a?user=%40current", strings.NewReader("42"))
	put.Header.Set("Authorization", "Bearer "+h.secret)
	w = httptest.NewRecorder()
	h.command(w, put)
	if res, body = get("/_moe/v1/kv/user/a"); w.Code != 200 || res.StatusCode != 200 || !strings.Contains(body, "42") {
		t.Fatal(w.Code, res.StatusCode, body)
	}
	if _, body = get("/_moe/localfiles/start.sh"); body != "python3 app.py\n" {
		t.Fatal(body)
	}
	if _, body = get("/_moe/diagnostics.js"); !strings.Contains(body, "globalThis.moe") || !strings.Contains(body, "\n;(() => {\nconst Moe") && !strings.Contains(body, "\n;(() => {\n//") {
		t.Fatal("no window.moe")
	}
	ws, _, err := websocket.Dial(t.Context(), front.URL+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie}, "Origin": {"http://" + site}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = ws.Write(t.Context(), websocket.MessageText, []byte("hi"))
	if _, data, err := ws.Read(t.Context()); err != nil || string(data) != "echo hi" {
		t.Fatal(string(data), err)
	}
	ws.CloseNow()

	// Another port is the same resource, tab and origin.
	first.Close()
	if res, body = get("/", "Sec-Fetch-Dest", "iframe"); res.StatusCode != 502 || res.Header.Get("X-Moe-Offline") == "" || !strings.Contains(body, entry) {
		t.Fatal(res.StatusCode, body)
	}
	show(entry, port, 400)
	_, second := serviceServer(t, "Again")
	show(entry, second, 204)
	if next := h.panel(testID); next.Resource != tab.Resource || next.AppID != tab.AppID || next.Title != "Again :"+strconv.Itoa(second) {
		t.Fatalf("%+v", next)
	}
	if _, body = get("/"); !strings.Contains(body, "Again") {
		t.Fatal(body)
	}
	count(t, db, 2, `SELECT count(*) FROM workspace_resources`)
	var out strings.Builder
	items, err := h.contextResources(testID, &out)
	if err != nil || len(items) != 2 || !strings.HasSuffix(items[1].open, "start.sh' --port "+strconv.Itoa(second)) {
		t.Fatal(items, err)
	}

	moved := filepath.Join(home, "run.sh")
	if err = os.Rename(entry, moved); err != nil {
		t.Fatal(err)
	}
	p, _ := h.bySource(entry)
	if err = h.migrateSource(p, moved); err != nil {
		t.Fatal(err)
	}
	if p, ok = h.bySource(moved); !ok || p.Port != second || p.Title != "Again :"+strconv.Itoa(second) {
		t.Fatalf("%+v", p)
	}
}

func TestScriptImage(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	out, err := scriptOutput(`"data:image/jpeg;base64,` + base64.StdEncoding.EncodeToString([]byte("pixels")) + `"`)
	if err != nil || !strings.HasSuffix(out, ".jpg") {
		t.Fatal(out, err)
	}
	path := out[strings.Index(out, ": ")+2:]
	defer os.Remove(path)
	if data, err := os.ReadFile(path); err != nil || string(data) != "pixels" {
		t.Fatal(string(data), err)
	}
	if out, _ = scriptOutput(`"data:image/png;base64,???"`); !strings.HasPrefix(out, "data:") {
		t.Fatal(out)
	}
}
