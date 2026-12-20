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
	m := metadata{home: home}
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
	if a == b || filepath.Base(a) != "项目 1.pdf" || filepath.Dir(filepath.Dir(a)) != filepath.Join(home, ".moe", "attachments", testID) {
		t.Fatal(a, b)
	}
	if data, err := os.ReadFile(a); err != nil || string(data) != "file" {
		t.Fatal(err, string(data))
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
