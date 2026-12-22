package lite

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// Node paths are for the authenticated workbench only, never application grants.
func (h *hosts) nodePath(path string) (string, string, bool) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", "", false
	}
	root := filepath.Dir(path)
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root || !h.readableRoot(root) || root == "/proc" || root == "/sys" || strings.HasPrefix(root, "/proc/") || strings.HasPrefix(root, "/sys/") {
		return "", "", false
	}
	for dir := root; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		if strings.HasPrefix(filepath.Base(dir), ".") && dir != filepath.Join(h.store.home, ".moe") {
			return "", "", false
		}
	}
	name := filepath.Base(path)
	if strings.HasPrefix(name, ".") || strings.ContainsAny(name, "\\:\x00") {
		return "", "", false
	}
	return root, name, true
}
func (h *hosts) nodeFiles(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		http.Error(w, "仅允许工作台浏览文件", 403)
		return
	}
	path, err := h.store.directory(r.URL.Query().Get("path"))
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		http.Error(w, "目录不可用", 400)
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	dirs := []string{}
	files := []map[string]any{}
	_, _, readable := h.nodePath(filepath.Join(path, "file"))
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(path, e.Name()))
			continue
		}
		if !readable || strings.HasPrefix(e.Name(), ".") || !e.Type().IsRegular() {
			continue
		}
		if st, err := e.Info(); err == nil && st.Mode().IsRegular() {
			files = append(files, map[string]any{"name": e.Name(), "size": st.Size(), "handler": fileHandler(e.Name())})
		}
	}
	host, _ := os.Hostname()
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]any{"path": path, "parent": filepath.Dir(path), "dirs": dirs, "drives": driveRoots(), "files": files, "node": host, "instance": h.fileInstance})
}
func (h *hosts) nodeDownload(w http.ResponseWriter, r *http.Request) {
	// GET navigations may omit Origin. A sibling app must not trigger these.
	if r.Header.Get("Sec-Fetch-Site") != "same-origin" || r.URL.Query().Get("instance") != h.fileInstance || h.fileInstance == "" {
		http.Error(w, "节点已切换或来源无效，请重新选择文件", 403)
		return
	}
	root, name, ok := h.nodePath(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "文件不可用", 404)
		return
	}
	serveFile(w, r, root, name, false, true)
}

func validNodeName(name string) bool {
	return filepath.IsLocal(name) && filepath.Base(name) == name && name != "." && !strings.ContainsAny(name, "/\\:\x00") && strings.TrimSpace(name) != ""
}

func (h *hosts) nodeUpload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path, name := q.Get("path"), q.Get("name")
	if q.Get("instance") != h.fileInstance || h.fileInstance == "" {
		http.Error(w, "节点已切换，请重新选择目录", 409)
		return
	}
	if !filepath.IsAbs(path) || !validNodeName(name) {
		http.Error(w, "文件名或目录无效", 400)
		return
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		http.Error(w, "目录已变化", 409)
		return
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	defer dir.Close()
	if _, err = dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		http.Error(w, "同名文件已存在或无法访问", 409)
		return
	}
	tmp := ".moe-upload-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	defer dir.Remove(tmp)
	_, err = io.Copy(f, r.Body)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = r.Context().Err()
	}
	// Link publishes only a complete file and never replaces a racing writer.
	if err == nil {
		err = dir.Link(tmp, name)
		if err != nil && !errors.Is(err, os.ErrExist) {
			// Removable volumes such as exFAT may not support hard links.
			src, e := dir.Open(tmp)
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			defer src.Close()
			dst, e := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				http.Error(w, e.Error(), 409)
				return
			}
			_, err = io.Copy(dst, src)
			if e = dst.Close(); err == nil {
				err = e
			}
			if err == nil {
				err = r.Context().Err()
			}
			if err != nil {
				dir.Remove(name)
			}
		}
	}
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	w.WriteHeader(204)
}
func (h *hosts) discussionDir(root string) string {
	for dir := root; h.readableRoot(dir); dir = filepath.Dir(dir) {
		if st, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && (st.IsDir() || st.Mode().IsRegular()) {
			return dir
		}
	}
	return root
}
func (h *hosts) openNode(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Path, Instance, Handler, Session string
		Open                             []string
	}
	if !decode(w, r, &q) {
		return
	}
	if q.Instance != h.fileInstance || h.fileInstance == "" {
		http.Error(w, "节点已切换，请重新选择文件", 409)
		return
	}
	root, name, ok := h.nodePath(q.Path)
	if !ok || q.Handler == "" || fileHandler(name) != q.Handler && (q.Handler != textEditor || binaryViewer(fileHandler(name))) {
		http.Error(w, "文件或打开方式不可用", 400)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.presentationWith(root, filepath.Join(root, name), q.Handler)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if q.Session != "" {
		if !validID.MatchString(q.Session) {
			http.Error(w, "无效会话", 400)
			return
		}
		h.bindFile(w, q.Session, t)
		return
	}
	// Reuse the exact running resource (including one originally shown by AI).
	var original presentation
	for _, id := range q.Open {
		if old, ok := h.findTab(id); ok && old.Handler != "" && filepath.Join(old.Root, old.Name) == filepath.Join(root, name) {
			if old.Handler != q.Handler {
				original = old
				break
			}
			respond(w, map[string]string{"resource": old.Resource})
			return
		}
	}
	tx, err := h.store.db.Begin()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer tx.Rollback()
	var scope, resource string
	if original.Resource != "" {
		scope = original.Scope
		t.Root = original.Root
		t.Name = original.Name
		t.AppID = original.AppID
	} else {
		err = tx.QueryRow(`SELECT r.scope FROM workspace_resources r JOIN presentation_intents i ON i.resource=r.id WHERE r.asset=? AND i.origin='' ORDER BY i.seq DESC LIMIT 1`, t.AppID).Scan(&scope)
		if err == sql.ErrNoRows {
			scope = uuid.NewString()
			err = nil
		}
	}
	if err == nil {
		err = recordShow(tx, scope, "", t, false)
	}
	if err == nil {
		// A reserved scope is not a conversation. Empty origin distinguishes a
		// user-opened file until an actual discussion is created.
		err = tx.QueryRow(`UPDATE presentation_intents SET origin=?,source=? WHERE id=? RETURNING resource`, original.Origin, original.Origin, t.ID).Scan(&resource)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	h.revision++
	respond(w, map[string]string{"resource": resource})
}
