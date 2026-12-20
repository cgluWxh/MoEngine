package lite

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWindowsDirectoryPicker(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "中文 project")
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	mux := testRoutes(t, home)
	for _, input := range []string{`~\中文 project`, "~/中文 project", dir, filepath.ToSlash(dir)} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/chat/dirs?path="+url.QueryEscape(input), nil))
		var got struct {
			Path, Parent string
			Drives, Dirs []string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Path != dir || got.Parent != home ||
			!slices.Contains(got.Drives, filepath.VolumeName(home)+`\`) || !slices.Contains(got.Dirs, filepath.Join(dir, "docs")) {
			t.Fatalf("%q: %s", input, w.Body.String())
		}
	}
}
