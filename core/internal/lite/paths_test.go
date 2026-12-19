package lite

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathSuggestions(t *testing.T) {
	cwd := t.TempDir()
	for _, dir := range []string{"src", ".git", "node_modules"} {
		if err := os.Mkdir(filepath.Join(cwd, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, dir, "main.go"), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string]string{"": `["src/"]`, "MAIN": `["src/main.go"]`, "src/": `["src/main.go"]`, "../": "无效路径"} {
		r := httptest.NewRequest("GET", "/api/chat/paths?cwd="+url.QueryEscape(cwd)+"&q="+url.QueryEscape(query), nil)
		w := httptest.NewRecorder()
		metadata{}.paths(w, r)
		if got := strings.TrimSpace(w.Body.String()); got != want {
			t.Errorf("query %q: got %q, want %q", query, got, want)
		}
	}
}
