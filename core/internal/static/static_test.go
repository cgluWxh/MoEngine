package static

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func setup(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"index.html":                  "home",
		"assets/app-1a2b3c4d.js":      "js",
		"assets/index-BxY3kZ9q.css":   "css",
		"lib/my-component-library.js": "lib",
		"docs/index.html":             "docs",
		".env":                        "secret",
		".well-known/security.txt":    "contact",
		"sub/.hidden/file.txt":        "hidden",
	}
	for name, body := range files {
		path := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("outside"), 0o644)
	os.Symlink(outside, filepath.Join(root, "escape.txt"))
	return root
}

func TestLookup(t *testing.T) {
	root := setup(t)
	cases := []struct {
		path string
		spa  bool
		want string // 相对 root；空表示找不到
	}{
		{"/", false, "index.html"},
		{"/assets/app-1a2b3c4d.js", false, "assets/app-1a2b3c4d.js"},
		{"/docs", false, "docs/index.html"},
		{"/docs/", false, "docs/index.html"},
		{"/todos/42", true, "index.html"},
		{"/todos/42", false, ""},
		{"/missing.js", true, ""},
		{"/.env", true, ""},
		{"/sub/.hidden/file.txt", false, ""},
		{"/.well-known/security.txt", false, ".well-known/security.txt"},
		{"/../../etc/passwd", false, ""},
		{"/escape.txt", false, ""},
	}
	for _, c := range cases {
		got, ok := Lookup(root, c.path, c.spa)
		if c.want == "" {
			if ok {
				t.Errorf("Lookup(%q, spa=%v) = %q, want not found", c.path, c.spa, got)
			}
			continue
		}
		want, _ := filepath.EvalSymlinks(filepath.Join(root, c.want))
		if !ok || got != want {
			t.Errorf("Lookup(%q, spa=%v) = %q, %v; want %q", c.path, c.spa, got, ok, want)
		}
	}
}

func TestServeFileCacheHeaders(t *testing.T) {
	root := setup(t)
	for path, want := range map[string]string{
		"index.html":                  "no-cache",
		"assets/app-1a2b3c4d.js":      "public, max-age=31536000, immutable",
		".well-known/security.txt":    "public, max-age=300",
		"assets/index-BxY3kZ9q.css":   "public, max-age=31536000, immutable",
		"lib/my-component-library.js": "public, max-age=300",
	} {
		rec := httptest.NewRecorder()
		ServeFile(rec, httptest.NewRequest(http.MethodGet, "/x", nil), filepath.Join(root, path))
		if got := rec.Header().Get("Cache-Control"); got != want {
			t.Errorf("%s: Cache-Control = %q, want %q", path, got, want)
		}
	}
	rec := httptest.NewRecorder()
	ServeFile(rec, httptest.NewRequest(http.MethodPost, "/", nil), filepath.Join(root, "index.html"))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d", rec.Code)
	}
}
