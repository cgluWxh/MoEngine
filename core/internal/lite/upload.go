package lite

import (
	"crypto/rand"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const uploadLimit = 100 << 20

var uploadMu sync.Mutex
var uploadID = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// Remember only the private directory, not a permanent index of temporary files.
// Never recreate a missing directory at its old name in a shared temp space.
func (m metadata) uploadRoot(create bool) (string, error) {
	uploadMu.Lock()
	defer uploadMu.Unlock()
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", err
	}
	var root string
	m.get("uploadRoot", &root)
	if filepath.Dir(root) == tmp && strings.HasPrefix(filepath.Base(root), "moe-attachments-") {
		if st, e := os.Lstat(root); e == nil && st.IsDir() {
			return root, nil
		}
	}
	if !create {
		return "", os.ErrNotExist
	}
	root, err = os.MkdirTemp(tmp, "moe-attachments-")
	if err != nil {
		return "", err
	}
	if err = m.put("uploadRoot", root); err != nil {
		_ = os.Remove(root)
		return "", err
	}
	return root, nil
}

func uploadName(name string) bool {
	return utf8.ValidString(name) && len(name) <= 255 && filepath.IsLocal(name) && filepath.Base(name) == name && name != "." && !strings.ContainsAny(name, `\/:`) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (m metadata) upload(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.URL.Query().Get("name")
	if !validID.MatchString(id) || !uploadName(name) {
		http.Error(w, "文件名无效", 400)
		return
	}
	if r.ContentLength > uploadLimit {
		http.Error(w, "单个文件不能超过 100 MiB", 413)
		return
	}
	base, err := m.uploadRoot(true)
	if err != nil {
		http.Error(w, "临时附件目录不可用", 500)
		return
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		http.Error(w, "附件目录不可用", 500)
		return
	}
	defer root.Close()
	dir := rand.Text()
	if err = root.Mkdir(dir, 0700); err != nil {
		http.Error(w, "无法创建附件目录", 500)
		return
	}
	path := filepath.Join(dir, name)
	f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		_ = root.Remove(dir)
		http.Error(w, "无法创建附件", 500)
		return
	}
	size, err := io.Copy(f, io.LimitReader(r.Body, uploadLimit+1))
	closed := f.Close()
	if err != nil || closed != nil || size > uploadLimit || r.Context().Err() != nil {
		_ = root.Remove(path)
		_ = root.Remove(dir)
		if size > uploadLimit {
			http.Error(w, "单个文件不能超过 100 MiB", 413)
		} else {
			http.Error(w, "文件上传中断", 500)
		}
		return
	}
	respond(w, map[string]any{"path": filepath.Join(base, path), "temporary": true})
}

// Only serve files inside this node's upload directories, never arbitrary paths
// copied into a message. Non-images are downloads, even with an image suffix.
func (m metadata) attachment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	path := r.URL.Query().Get("path")
	dir, name := filepath.Dir(path), filepath.Base(path)
	base := filepath.Dir(dir)
	rel := filepath.Base(dir) + "/" + name
	if validID.MatchString(filepath.Base(base)) && filepath.Dir(base) == filepath.Join(m.home, ".moe", "attachments") {
		// Older messages point into ~/.moe/attachments/<session>/<random>/.
		rel = filepath.Base(base) + "/" + rel
		// Windows may return an 8.3 spelling of the home directory. Resolve
		// only that trusted prefix; openLocal still checks .moe and attachments.
		home, err := filepath.EvalSymlinks(m.home)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		base = filepath.Join(home, ".moe", "attachments")
	} else if current, err := m.uploadRoot(false); err != nil || current != base {
		http.NotFound(w, r)
		return
	}
	if filepath.Clean(path) != path || !uploadName(name) || !uploadID.MatchString(filepath.Base(dir)) {
		http.NotFound(w, r)
		return
	}
	f, err := openLocal(base, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() > uploadLimit {
		http.NotFound(w, r)
		return
	}
	var buf [512]byte
	n, _ := f.ReadAt(buf[:], 0)
	kind := http.DetectContentType(buf[:n])
	switch kind {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp":
		w.Header().Set("Content-Type", kind)
	default:
		if r.URL.Query().Get("image") == "1" {
			http.Error(w, "不是可预览图片", http.StatusUnsupportedMediaType)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}
