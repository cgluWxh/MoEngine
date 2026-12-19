package lite

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRecentDirectories(t *testing.T) {
	home := t.TempDir()
	mux := testRoutes(t, home)
	update := func(path string, remove bool, status int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"path": path, "remove": remove})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/chat/recent-directory", bytes.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	read := func() directoryHistory {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/chat/sessions", nil))
		var result struct {
			Dirs      directoryHistory
			Directory string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Directory != filepath.Join(home, ".moe", "scratch") {
			t.Fatalf("unexpected sessions: %s", w.Body.String())
		}
		return result.Dirs
	}
	var paths []string
	for range 13 {
		p, err := os.MkdirTemp(home, "project")
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
		update(p, false, 200)
	}
	update(paths[1], false, 200)
	if got := read().Recent; len(got) != 12 || got[0] != paths[1] || got[1] != paths[12] || slices.Contains(got, paths[0]) {
		t.Fatal(got)
	}
	if err := os.Remove(paths[1]); err != nil {
		t.Fatal(err)
	}
	update(paths[1], false, 400)
	update(paths[1], true, 200)
	if got := read(); len(got.Recent) != 11 || !slices.Equal(got.Hidden, paths[1:2]) {
		t.Fatal(got)
	}
}
