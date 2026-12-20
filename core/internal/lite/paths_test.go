package lite

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPathRanking(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "zoo"), 0700); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"zoo/foo", "food", "afoo", "foo"} {
		p := filepath.Join(cwd, name)
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	query := func(q string) string {
		w := httptest.NewRecorder()
		metadata{}.paths(w, httptest.NewRequest("GET", "/?cwd="+url.QueryEscape(cwd)+"&q="+q, nil))
		return strings.TrimSpace(w.Body.String())
	}
	if got := query("foo"); got != `["foo","zoo/foo","food","afoo"]` {
		t.Fatal(got)
	}
	if got := query(""); got != `["zoo/","foo","afoo","food"]` {
		t.Fatal(got)
	}
	for i := range 55 {
		if err := os.WriteFile(filepath.Join(cwd, fmt.Sprint(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := query(""); !strings.HasPrefix(got, `["zoo/",`) || strings.Count(got, ",") != 49 {
		t.Fatal(got)
	}
}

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
