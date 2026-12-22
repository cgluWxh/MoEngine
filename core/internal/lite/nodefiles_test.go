package lite

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateDirectory(t *testing.T) {
	parent := canonicalTempDir(t)
	mux := http.NewServeMux()
	metadata{home: parent}.routes(mux, "node")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/chat/dirs?path=~", nil))
	var listing struct{ Path, Instance string }
	if json.Unmarshal(w.Body.Bytes(), &listing) != nil || listing.Instance != "node" || listing.Path != parent {
		t.Fatal(w.Body.String())
	}
	create := func(name, instance string, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"path": listing.Path, "name": name, "instance": instance})
		r := httptest.NewRequest("POST", "/api/chat/dirs", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(name, w.Code, w.Body.String())
		}
		if want == 200 {
			var child string
			if json.Unmarshal(w.Body.Bytes(), &child) != nil || child != filepath.Join(parent, name) {
				t.Fatal(w.Body.String())
			}
			if st, err := os.Stat(child); err != nil || !st.IsDir() {
				t.Fatal(child, err)
			}
		}
	}
	for _, name := range []string{"", " ", ".", "..", "../outside", `a\b`, "a/b"} {
		create(name, listing.Instance, 400)
	}
	create("新项目 1", "other", 409)
	create("新项目 1", listing.Instance, 200)
	create("新项目 1", listing.Instance, 409)
}

func TestNodeFiles(t *testing.T) {
	home, root := canonicalTempDir(t), canonicalTempDir(t)
	db, err := openDB(filepath.Join(home, "files.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &hosts{store: metadata{db, home}, fileInstance: "laptop"}
	dir := filepath.Join(root, "build")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: ../repo"), 0600); err != nil {
		t.Fatal(err)
	}
	if h.discussionDir(dir) != root {
		t.Fatal("worktree not found")
	}
	if err = os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if h.discussionDir(dir) != dir {
		t.Fatal("missed nearest git root")
	}
	upload := func(name string, cancel bool, want int) {
		t.Helper()
		q := url.Values{"path": {dir}, "name": {name}, "instance": {"laptop"}}
		r := httptest.NewRequest("POST", "/?"+q.Encode(), strings.NewReader("saved"))
		if cancel {
			ctx, stop := context.WithCancel(r.Context())
			stop()
			r = r.WithContext(ctx)
		}
		w := httptest.NewRecorder()
		h.nodeUpload(w, r)
		if w.Code != want {
			t.Fatal(name, w.Code, w.Body.String())
		}
	}
	upload("../bad", false, 400)
	upload("..\\bad", false, 400)
	upload("未完成", true, 409)
	upload("结果.csv", false, 204)
	upload("结果.csv", false, 409)
	upload("main.pdf", false, 204)
	upload(".env", false, 204)
	entries, _ := os.ReadDir(dir)
	if len(entries) != 4 {
		t.Fatal(entries)
	}
	req := httptest.NewRequest("GET", "/?path="+url.QueryEscape(dir), nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h.nodeFiles(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "结果.csv") || strings.Contains(w.Body.String(), ".env") {
		t.Fatal(w.Body.String())
	}
	get := func(name, instance, site string, want int) {
		t.Helper()
		q := url.Values{"path": {filepath.Join(dir, name)}, "instance": {instance}}
		r := httptest.NewRequest("GET", "/?"+q.Encode(), nil)
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("Range", "bytes=1-3")
		w := httptest.NewRecorder()
		h.nodeDownload(w, r)
		if w.Code != want {
			t.Fatal(name, w.Code, w.Body.String())
		}
		if want == 206 && (w.Body.String() != "ave" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment")) {
			t.Fatal(w.Header(), w.Body.String())
		}
	}
	get("结果.csv", "laptop", "same-origin", 206)
	get("结果.csv", "other", "same-origin", 403)
	get("结果.csv", "laptop", "same-site", 403)
	get("结果.csv", "laptop", "", 403)
	get(".env", "laptop", "same-origin", 404)
	if os.Symlink(filepath.Join(dir, "结果.csv"), filepath.Join(dir, "alias.csv")) == nil {
		get("alias.csv", "laptop", "same-origin", 404)
	}
	if err = os.Remove(filepath.Join(dir, "结果.csv")); err != nil {
		t.Fatal(err)
	}
	get("结果.csv", "laptop", "same-origin", 404)
	open := func() string {
		b, _ := json.Marshal(map[string]string{"instance": "laptop", "path": filepath.Join(dir, "main.pdf"), "handler": pdfReader})
		r := httptest.NewRequest("POST", "/", strings.NewReader(string(b)))
		w := httptest.NewRecorder()
		h.openNode(w, r)
		var out struct{ Resource string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Resource == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		return out.Resource
	}
	if open() != open() {
		t.Fatal("recreated resource")
	}
	var count int
	if err = db.QueryRow(`SELECT (SELECT count(*) FROM workspaces)+(SELECT count(*) FROM workspace_sessions)+(SELECT count(*) FROM drafts)`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
