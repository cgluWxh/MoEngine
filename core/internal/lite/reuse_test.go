package lite

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"moengine/core/internal/moeapi"
)

func TestReuseSpaces(t *testing.T) {
	ctx := t.Context()
	const fresh, shared, copied = cidTwo, secondID, thirdID
	home := t.TempDir()
	db, e := openDB(filepath.Join(home, "lite.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	stores := moeapi.NewStores(home)
	defer stores.Close()
	mux := http.NewServeMux()
	gate := &loginGate{next: mux, login: ctx, cookie: "console"}
	h := newHosts(metadata{db, home}, gate, mux, stores)
	file := filepath.Join(home, "quiz.html")
	if e = os.WriteFile(file, []byte("quiz"), 0600); e != nil {
		t.Fatal(e)
	}
	h.workspace = func(string) string { return home }
	join(t, db, testID, fresh, shared, copied)
	if e = h.show(testID, file); e != nil {
		t.Fatal(e)
	}
	p, _ := h.bySource(file)
	sources := map[string]string{}
	reference := func(session, from string) {
		t.Helper()
		row := h.panel(from)
		refs, e := h.freezeReferences([]resourceTarget{{row.ResourceID, row.Resource, row.ReferenceVersion}})
		if e != nil {
			t.Fatal(e)
		}
		commit(t, db, func(tx *sql.Tx) error { return storeReferences(tx, session, "message", refs) })
		sources[session] = row.Resource
	}
	explicit := ""
	request := func(session, method string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "http://127.0.0.1:4533/api/v1/apps/"+p.Name+"/moe/kv/user/one?user=%40current", strings.NewReader(`42`))
		r.Header.Set("Authorization", "Bearer "+h.secret)
		r.Header.Set("X-Moe-Session", session)
		r.Header.Set("X-Moe-From", explicit)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(session, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	bind := func(session, mode string) {
		t.Helper()
		w := httptest.NewRecorder()
		body, _ := json.Marshal(map[string]string{"session": session, "mode": mode, "source": file, "from": sources[session]})
		r := httptest.NewRequest("POST", "/api/lite/use", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+h.secret)
		h.command(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Bound and shown") {
			t.Fatal(w.Code, w.Body.String())
		}
		if h.use(ctx, session, file, "fresh", "") == nil {
			t.Fatal("unexpected rebind")
		}
	}
	reference(fresh, testID)
	delete(sources, fresh)
	bind(fresh, "fresh")
	request(fresh, "PUT", 200)
	request(testID, "GET", 404)
	d, e := h.route(fresh, p)
	if e != nil || d.data == p.id() {
		t.Fatal(d, e)
	}
	f, e := h.api.Files.Save(ctx, d.data, 0, 1, "lesson.txt", "text/plain", strings.NewReader("lesson"))
	if e != nil {
		t.Fatal(e)
	}
	reference(copied, fresh)
	request(copied, "GET", 404) // A reference alone selects no data.
	explicit = sources[copied]
	request(copied, "GET", 200)
	request(copied, "PUT", 400)
	request(copied, "DELETE", 400)
	request(shared, "GET", 400) // Not referenced in that conversation.
	explicit = ""
	if h.use(ctx, copied, file, "copy", "") == nil {
		t.Fatal("copied an unnamed source")
	}
	bind(copied, "copy")
	request(copied, "GET", 200)
	reference(shared, fresh)
	bind(shared, "share")
	request(shared, "DELETE", 204)
	request(fresh, "GET", 404)
	request(copied, "GET", 200)
	if e = h.api.Files.Delete(ctx, f); e != nil {
		t.Fatal(e)
	}
	dest, e := h.route(copied, p)
	if e != nil {
		t.Fatal(e)
	}
	dup, e := h.api.Files.Get(ctx, dest.data, f.ID)
	if e != nil {
		t.Fatal(e)
	}
	reader, e := h.api.Files.Open(dup)
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	if b, e := io.ReadAll(reader); e != nil || string(b) != "lesson" {
		t.Fatal(string(b), e)
	}
	tab := h.panel(copied)
	if tab.AppID == h.panel(fresh).AppID || tab.AppID == p.id() {
		t.Fatal("same origin for isolated data")
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/lite/apps/"+p.Name+"/open?tab="+tab.ID, nil))
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	launch := w.Header().Get("Location")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", launch, nil))
	r := httptest.NewRequest("GET", "http://"+tab.AppID+"."+host+"/_moe/v1/kv/user/one", nil)
	r.AddCookie(w.Result().Cookies()[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "42") {
		t.Fatal(w.Code, w.Body.String())
	}
	dst := filepath.Join(home, "new.html")
	if e = os.Rename(file, dst); e != nil {
		t.Fatal(e)
	}
	if e = h.migrateSource(p, dst); e != nil {
		t.Fatal(e)
	}
	if e = h.present(copied, dst, true); e != nil {
		t.Fatal(e)
	}
	if got := h.panel(copied); got.Resource != tab.Resource || got.AppID != tab.AppID {
		t.Fatal(got)
	}
}
