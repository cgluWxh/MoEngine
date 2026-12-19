package lite

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// A workspace can live inside ~/.moe/scratch, but must not itself be a
// credential directory. Hidden descendants are excluded separately on open.
func (h *hosts) readableRoot(root string) bool {
	if !filepath.IsAbs(root) || filepath.Dir(root) == root {
		return false
	}
	rel, err := filepath.Rel(h.store.home, root)
	if err != nil {
		return true
	}
	parts := strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/")
	switch parts[0] {
	case ".moe":
		return len(parts) > 1 && parts[1] == "scratch"
	case ".claude", ".ssh", ".gnupg", ".aws", ".config":
		return false
	}
	return true
}

func (h *hosts) presentation(root, name string) (presentation, error) {
	var t presentation
	if root != "" {
		real, err := filepath.EvalSymlinks(root)
		if err != nil || !h.readableRoot(real) {
			return t, errors.New("工作目录不可用或是磁盘根目录")
		}
		root = real
	}
	t = presentation{ID: rand.Text(), Root: root, Name: name}
	if p, ok := h.projects[name]; ok {
		t.Title = p.Title
		t.AppID = siteID(p, root)
		t.project = p.id()
		return t, nil
	}
	ext := strings.ToLower(filepath.Ext(name))
	if root == "" || (ext != ".md" && ext != ".markdown") {
		return t, errors.New("请指定已登记的应用或工作目录中的 Markdown 文件")
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return t, err
		}
		name = rel
	}
	name = filepath.ToSlash(filepath.Clean(name))
	f, err := openLocal(root, name)
	if err != nil {
		return t, errors.New("无法读取工作目录中的 Markdown 文件")
	}
	f.Close()
	sum := sha256.Sum256([]byte(root + "\x00" + name))
	t.Markdown = true
	t.Name = name
	t.Title = filepath.Base(name)
	t.AppID = fmt.Sprintf("doc-%x", sum[:12])
	return t, nil
}

func siteID(p project, root string) string {
	if root == "" || root == p.Dir {
		return p.id()
	}
	sum := sha256.Sum256([]byte(p.id() + "\x00" + root))
	return fmt.Sprintf("m-%x", sum[:12])
}
func (h *hosts) document(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	t, ok := h.findTab(r.PathValue("id"))
	h.mu.Unlock()
	if !ok || !t.Markdown {
		http.NotFound(w, r)
		return
	}
	name := t.Name
	if r.URL.Query().Has("image") {
		// Resolve as a Markdown editor would, without rewriting the file or
		// treating the console's URL as the document directory.
		ref, err := url.Parse(strings.ReplaceAll(r.URL.Query().Get("image"), `\`, "/"))
		if err != nil || ref.Host != "" || (ref.Scheme != "" && ref.Scheme != "file") {
			http.NotFound(w, r)
			return
		}
		path := filepath.FromSlash(ref.Path)
		if filepath.IsAbs(path) {
			path, err = filepath.Rel(t.Root, path)
			if err != nil {
				http.NotFound(w, r)
				return
			}
		} else {
			path = filepath.Join(filepath.Dir(t.Name), path)
		}
		name = filepath.ToSlash(path)
		switch strings.ToLower(filepath.Ext(name)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".svg", ".ico":
		default:
			http.NotFound(w, r)
			return
		}
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	serveLocal(w, r, t.Root, name, true)
}

// No directory listings or hidden components. os.Root also confines opens if
// another process swaps a path component between the checks and Open.
func openLocal(root, name string) (*os.File, error) {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || !filepath.IsLocal(name) {
		return nil, fs.ErrPermission
	}
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root {
		return nil, fs.ErrPermission
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	path := ""
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return nil, fs.ErrPermission
		}
		path = filepath.Join(path, part)
		st, err := dir.Lstat(path)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || (!st.IsDir() && !st.Mode().IsRegular()) {
			return nil, fs.ErrPermission
		}
	}
	f, err := dir.Open(path)
	if err != nil {
		return nil, err
	}
	if st, e := f.Stat(); e != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, fs.ErrPermission
	}
	return f, nil
}
func serveLocal(w http.ResponseWriter, r *http.Request, root, name string, console bool) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	f, err := openLocal(root, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("Cache-Control", "private, no-cache")
	header.Set("ETag", fmt.Sprintf(`"%x-%x"`, st.ModTime().UnixNano(), st.Size()))
	if header.Get("Content-Type") == "" {
		kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
		if !strings.HasPrefix(kind, "image/") && !strings.HasPrefix(kind, "audio/") && !strings.HasPrefix(kind, "video/") && kind != "application/pdf" {
			kind = "application/octet-stream"
		}
		header.Set("Content-Type", kind)
	} else if console && st.Size() > 4<<20 {
		http.Error(w, "Markdown 文件超过 4 MiB", 413)
		return
	}
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}
