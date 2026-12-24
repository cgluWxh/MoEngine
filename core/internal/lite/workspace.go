package lite

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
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

const markdownEditor = "markdown-editor"
const pdfReader = "pdf-reader"

func fileHandler(name string) string {
	if imagePath(name) {
		return imageViewer
	}
	if mediaTypes[strings.ToLower(filepath.Ext(name))] != "" {
		return mediaPlayer
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		return pdfReader
	case ".md", ".markdown":
		return markdownEditor
	}
	return ""
}

func (h *hosts) presentation(root, name string) (presentation, error) {
	return h.presentationWith(root, name, "")
}
func (h *hosts) presentationWith(root, name, handler string) (presentation, error) {
	var t presentation
	if root != "" {
		real, err := filepath.EvalSymlinks(root)
		if err != nil || !h.readableRoot(real) {
			return t, errors.New("工作目录不可用或是磁盘根目录")
		}
		root = real
	}
	t = presentation{ID: rand.Text(), Root: root, Name: name}
	if p, ok := h.projects[name]; ok && handler == "" {
		t.Title = p.Title
		t.AppID = siteID(p, root)
		t.project = p.id()
		return t, nil
	}
	t.Handler = fileHandler(name)
	if handler == textEditor || t.Handler == "" && !htmlSource(name) {
		t.Handler = textEditor
	}
	if root == "" || t.Handler == "" || handler != "" && handler != t.Handler {
		return t, errors.New("请指定已登记的应用或支持的工作目录文件")
	}
	if filepath.IsAbs(name) {
		// The root is resolved, so the folder must be too: Windows short names and
		// linked folders spell one place differently. The file itself is still
		// opened within the root.
		if dir, err := filepath.EvalSymlinks(filepath.Dir(name)); err == nil {
			name = filepath.Join(dir, filepath.Base(name))
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return t, err
		}
		name = rel
	}
	name = filepath.ToSlash(filepath.Clean(name))
	f, err := openLocal(root, name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return t, fmt.Errorf("File not found: %s", filepath.Join(root, filepath.FromSlash(name)))
		}
		return t, fmt.Errorf("Access denied. Only regular files inside the working directory %s can be opened, not links or hidden paths.", root)
	}
	defer f.Close()
	t.Editor = t.Handler
	if t.Handler == textEditor {
		if _, err = readText(f); err != nil {
			if handler == "" && (errors.Is(err, errTextEncoding) || errors.Is(err, errTextSize)) {
				return t, unsupportedViewer(name, err)
			}
			return t, err
		}
	}
	sum := sha256.Sum256([]byte(root + "\x00" + name))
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

// Chat links resolve against the conversation directory. A document tab can
// download only the file it already displays, even after switching conversations.
func (c *chat) download(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var root, name string
	if validID.MatchString(id) {
		var local bool
		name, local = strings.CutPrefix(r.URL.Query().Get("path"), "/_moe/localfiles/")
		if !local {
			http.NotFound(w, r)
			return
		}
		root, _ = filepath.EvalSymlinks(c.sessionDir(id))
		if !c.hosts.readableRoot(root) {
			http.NotFound(w, r)
			return
		}
	} else {
		c.hosts.mu.Lock()
		t, ok := c.hosts.findTab(id)
		if !ok && strings.HasPrefix(id, "app:") {
			for _, p := range c.hosts.projects {
				if id == "app:"+p.id() && p.File != "" {
					root, name, _ = c.hosts.nodePath(p.File)
					break
				}
			}
		} else if ok && t.Handler == "" {
			if p := c.hosts.projects[t.Name]; p.File != "" {
				root, name, _ = c.hosts.nodePath(p.File)
			}
		}
		c.hosts.mu.Unlock()
		if ok && t.Handler != "" {
			root, name = t.Root, t.Name
		}
	}
	if root == "" || name == "" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Has("inline") {
		if !validID.MatchString(id) || !imagePath(name) && fileHandler(name) != mediaPlayer {
			http.NotFound(w, r)
			return
		}
		serveLocal(w, r, root, name)
		return
	}
	serveFile(w, r, root, name, true)
}

// Only a successful Read with an image result can reach this handler. The
// path comes from the transcript, never from a browser-supplied filename.
func (h *hosts) serveReadImage(w http.ResponseWriter, r *http.Request, cwd, path string) {
	if !filepath.IsAbs(path) && filepath.IsAbs(cwd) {
		path = filepath.Join(cwd, path)
	}
	// Native transcripts may use a directory alias (e.g. the OS temp root).
	if filepath.IsAbs(path) && filepath.Clean(path) == path {
		if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			path = filepath.Join(dir, filepath.Base(path))
		}
	}
	if root, name, ok := h.nodePath(path); ok && imagePath(name) {
		serveLocal(w, r, root, name)
		return
	}
	http.NotFound(w, r)
}

func imagePath(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp", ".svg", ".ico":
		return true
	}
	return false
}

func serveDocument(w http.ResponseWriter, r *http.Request, t presentation) {
	if binaryViewer(t.Handler) && (r.URL.RawQuery == "" || t.Handler == imageViewer && r.URL.Query().Has("v") && len(r.URL.Query()) == 1) {
		if t.Handler == pdfReader {
			w.Header().Set("Content-Type", "application/pdf")
		}
		serveLocal(w, r, t.Root, t.Name)
		return
	}
	if r.URL.RawQuery != "" || t.Handler != textEditor && t.Handler != markdownEditor {
		http.NotFound(w, r)
		return
	}
	if r.Method == "PUT" {
		saveDocument(w, r, t)
		return
	}
	f, err := openLocal(t.Root, t.Name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	b, err := readText(f)
	if err != nil {
		http.Error(w, err.Error(), 415)
		return
	}
	w.Header().Set("ETag", documentTag(b))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, t.Name, time.Time{}, bytes.NewReader(b))
}

const documentLimit = 4 << 20

var documentWrites sync.Mutex

func documentTag(data []byte) string { return fmt.Sprintf(`"%x"`, sha256.Sum256(data)) }

func saveDocument(w http.ResponseWriter, r *http.Request, t presentation) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, documentLimit))
	if err != nil {
		http.Error(w, "文件过大或传输中断", 413)
		return
	}
	if !validText(data) || mixedLines(data) {
		http.Error(w, "仅支持 UTF-8", 400)
		return
	}
	documentWrites.Lock()
	defer documentWrites.Unlock()
	dir, err := os.OpenRoot(t.Root)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer dir.Close()
	name := filepath.FromSlash(t.Name)
	f, err := openLocal(t.Root, t.Name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	st, err := f.Stat()
	f.Close()
	if err != nil || st.Mode().Perm()&0222 == 0 {
		http.Error(w, "只读文档", 403)
		return
	}
	tmp := filepath.Join(filepath.Dir(name), ".moe-"+rand.Text())
	out, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		http.Error(w, "无法创建临时文件", 403)
		return
	}
	defer dir.Remove(tmp)
	_, err = out.Write(data)
	if err == nil {
		err = out.Chmod(st.Mode().Perm())
	}
	if e := out.Close(); err != nil || e != nil {
		http.Error(w, "无法保存", 500)
		return
	}
	// Recheck the on-disk content immediately before the atomic replacement.
	f, err = openLocal(t.Root, t.Name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	old, err := io.ReadAll(io.LimitReader(f, documentLimit+1))
	f.Close()
	if err != nil || len(old) > documentLimit || documentTag(old) != r.Header.Get("If-Match") {
		http.Error(w, "文档已被其他人或 AI 修改", 412)
		return
	}
	if t.Handler == textEditor && (!validText(old) || mixedLines(old)) {
		http.Error(w, "该文件不是可安全写回的单一换行格式文本", 409)
		return
	}
	if dir.Rename(tmp, name) != nil {
		http.Error(w, "无法替换文档", 500)
		return
	}
	w.Header().Set("ETag", documentTag(data))
	w.WriteHeader(204)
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
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fs.ErrNotExist
		}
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
func serveLocal(w http.ResponseWriter, r *http.Request, root, name string) {
	serveFile(w, r, root, name, false)
}

func serveFile(w http.ResponseWriter, r *http.Request, root, name string, download bool) {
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
	if download {
		header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(name)}))
		header.Set("Content-Type", "application/octet-stream")
	}
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("Cache-Control", "private, no-cache")
	header.Set("ETag", fmt.Sprintf(`"%x-%x"`, st.ModTime().UnixNano(), st.Size()))
	if header.Get("Content-Type") == "" {
		ext := strings.ToLower(filepath.Ext(name))
		kind := mediaTypes[ext]
		if kind == "" {
			kind = mime.TypeByExtension(ext)
		}
		if !strings.HasPrefix(kind, "image/") && !strings.HasPrefix(kind, "audio/") && !strings.HasPrefix(kind, "video/") && kind != "application/pdf" {
			kind = "application/octet-stream"
		}
		header.Set("Content-Type", kind)
	}
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}
