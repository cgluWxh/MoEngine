package lite

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUpload(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".moe"), 0700); err != nil {
		t.Fatal(err)
	}
	tmp := canonicalTempDir(t)
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, tmp)
	}
	db, err := openDB(filepath.Join(home, "lite.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := metadata{home: home, db: db}
	send := func(name string, length int64, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/chat/upload/"+testID+"?name="+url.QueryEscape(name), strings.NewReader("file"))
		req.SetPathValue("id", testID)
		req.ContentLength = length
		w := httptest.NewRecorder()
		m.upload(w, req)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
		var result struct{ Path string }
		if want == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result.Path
	}
	for _, name := range []string{"../a", "..", "a\\b", "a\nb", "/a", ""} {
		send(name, 4, 400)
	}
	send("a", uploadLimit+1, 413)
	a := send("项目 1.pdf", 4, 200)
	b := send("项目 1.pdf", -1, 200)
	if a == b || filepath.Base(a) != "项目 1.pdf" || filepath.Dir(filepath.Dir(filepath.Dir(a))) != tmp {
		t.Fatal(a, b)
	}
	if data, err := os.ReadFile(a); err != nil || string(data) != "file" {
		t.Fatal(err, string(data))
	}
	get := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		m.attachment(w, httptest.NewRequest("GET", "/api/chat/download/attachment?path="+url.QueryEscape(path), nil))
		if w.Code != status {
			t.Fatal(path, w.Code, w.Body.String())
		}
		return w
	}
	get(filepath.Join(home, "lite.db"), 404)
	image := send("图.png", 4, 200)
	if w := get(image, 200); !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal(w.Header())
	}
	if err := os.WriteFile(image, []byte("\x89PNG\r\n\x1a\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if w := get(image, 200); w.Header().Get("Content-Type") != "image/png" {
		t.Fatal(w.Header())
	}
	legacy := filepath.Join(home, ".moe", "attachments", testID, filepath.Base(filepath.Dir(image)), "old.png")
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	get(legacy, 200)
	if err := os.Remove(image); err != nil {
		t.Fatal(err)
	}
	get(image, 404)
	if os.Symlink(a, image) == nil {
		get(image, 404)
	}
	// Windows reports writable files as 0666 regardless of Unix permission bits.
	wantPerm := os.FileMode(0600)
	if runtime.GOOS == "windows" {
		wantPerm = 0666
	}
	if st, err := os.Stat(a); err != nil || st.Mode().Perm() != wantPerm {
		t.Fatal(st, err)
	}
}
