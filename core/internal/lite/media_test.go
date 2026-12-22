package lite

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaLinksAndWorkspace(t *testing.T) {
	home, dir := canonicalTempDir(t), canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}, fileInstance: "here", workspace: func(string) string { return dir }}
	mux := http.NewServeMux()
	wait := routes(t.Context(), mux, db, home, h)
	defer wait()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	const child = "00000000-0000-4000-a000-000000000055"
	if _, err = ensureScope(tx, testID, "Study", dir); err != nil {
		t.Fatal(err)
	}
	if err = addMember(tx, testID, child, "general", dir, ""); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"sub/a.MP4": "0123456789", "图.svg": "<svg/>", "no.html": "hi", "a (1).xlsx": "\x00", ".hidden.png": "secret", "bad.txt": "\xff"} {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const prefix = "/_moe/localfiles/"
	post := func(name string, probe bool, status int) string {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"session": child, "path": prefix + name, "probe": probe})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/chat/files/link", bytes.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		var res struct{ Resource, Handler string }
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
		}
		if probe {
			return res.Handler
		}
		return res.Resource
	}
	if post("sub/a.MP4", true, 200) != mediaPlayer || post("图.svg", true, 200) != imageViewer || post("no.html", true, 200) != "" {
		t.Fatal("handler")
	}
	post("../outside.png", false, 404)
	post(".hidden.png", false, 404)
	post("no.html", false, 400)
	if _, tabs, _ := h.snapshot(child); len(tabs) != 0 {
		t.Fatal("probe created a tab")
	}
	res := post("sub/a.MP4", false, 200)
	tab, ok := h.findTab(res)
	if !ok || tab.Scope != testID || tab.Origin != child || tab.Handler != mediaPlayer {
		t.Fatal(tab)
	}
	body, _ := json.Marshal(map[string]string{"session": child, "path": filepath.Join(dir, "sub", "a.MP4"), "handler": mediaPlayer, "instance": "here"})
	w := httptest.NewRecorder()
	h.openNode(w, httptest.NewRequest("POST", "/", bytes.NewReader(body)))
	if w.Code != 200 || !strings.Contains(w.Body.String(), res) {
		t.Fatal(w.Body.String())
	}
	for _, inline := range []bool{false, true} {
		r := httptest.NewRequest("GET", "/api/chat/download/"+child+"?path="+prefix+"sub/a.MP4&inline=1", nil)
		r.Header.Set("Range", "bytes=2-5")
		w = httptest.NewRecorder()
		if inline {
			mux.ServeHTTP(w, r)
		} else {
			r.URL.RawQuery = ""
			r.SetPathValue("id", res)
			h.document(w, r)
		}
		if w.Code != 206 || w.Body.String() != "2345" || w.Header().Get("Content-Type") != "video/mp4" || w.Header().Get("Content-Disposition") != "" {
			t.Fatal(w)
		}
	}
	h.workspace = func(string) string { return dir }
	for name, want := range map[string]string{"a (1).xlsx": "[a (1).xlsx](/_moe/localfiles/a%20%281%29.xlsx)", "missing.txt": "not found", ".hidden.png": "denied", "bad.txt": "UTF-8"} {
		err = h.show(child, name)
		if err == nil || !strings.Contains(err.Error(), want) || name != "a (1).xlsx" && strings.Contains(err.Error(), prefix) {
			t.Fatal(name, err)
		}
	}
}
