package lite

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTextEditor(t *testing.T) {
	home, dir := canonicalTempDir(t), canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	join(t, db, testID)
	h := &hosts{store: metadata{db, home}, workspace: func(string) string { return dir }}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"empty", "results.typ", "README.md", "raw.html"} {
		content := "\ufeff你好\r\nworld"
		if name == "empty" {
			content = ""
		}
		write(name, content)
		handler := ""
		if name == "README.md" || name == "raw.html" {
			handler = textEditor
		}
		if err = h.presentWith(testID, name, false, handler); err != nil {
			t.Fatal(err)
		}
		tab := h.panel(testID)
		if tab.Handler != textEditor {
			t.Fatal(tab)
		}
		request := func(method, path, body, tag string, want int) *httptest.ResponseRecorder {
			t.Helper()
			r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
			r.Header.Set("If-Match", tag)
			w := httptest.NewRecorder()
			serveDocument(w, r, tab)
			if w.Code != want {
				t.Fatal(name, w.Code, w.Body.String())
			}
			return w
		}
		got := request("GET", "/", "", "", 200)
		if got.Body.String() != content || got.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatal(got.Body.String())
		}
		tag := got.Header().Get("ETag")
		request("GET", "/?image=a.png", "", "", 404)
		request("PUT", "/", "a\x00b", tag, 400)
		request("PUT", "/", content+"!", tag, 204)
		request("PUT", "/", content, tag, 412)
		if name == "README.md" {
			if err = h.show(testID, name); err != nil {
				t.Fatal(err)
			}
			md := h.panel(testID)
			if md.Resource != tab.Resource || md.Handler != markdownEditor || md.Editor != markdownEditor {
				t.Fatal(md)
			}
		}
	}
	for _, content := range []string{"a\x00b", "\xff\xfe", "%PDF-test", string(bytes.Repeat([]byte("x"), documentLimit+1))} {
		write("bad.txt", content)
		if h.show(testID, "bad.txt") == nil {
			t.Fatal("accepted unsupported content")
		}
	}
	if !mixedLines([]byte("a\r\nb\n")) || mixedLines([]byte("a\r\nb\r\n")) {
		t.Fatal("line endings")
	}
}
