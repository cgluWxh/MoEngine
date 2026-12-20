package lite

import (
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const uploadLimit = 100 << 20

// Files stay private to Lite. Only an ordinary path is added to the editable
// draft; changing the floating composer's destination never moves that file.
func (m metadata) upload(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.URL.Query().Get("name")
	if !validID.MatchString(id) || !utf8.ValidString(name) || len(name) > 255 || !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || strings.ContainsAny(name, `\/:`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		http.Error(w, "文件名无效", 400)
		return
	}
	if r.ContentLength > uploadLimit {
		http.Error(w, "单个文件不能超过 100 MiB", 413)
		return
	}
	root, err := os.OpenRoot(filepath.Join(m.home, ".moe"))
	if err != nil {
		http.Error(w, "附件目录不可用", 500)
		return
	}
	defer root.Close()
	dir := filepath.Join("attachments", id, rand.Text())
	if err = root.MkdirAll(dir, 0700); err != nil {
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
	respond(w, map[string]string{"path": filepath.Join(root.Name(), path)})
}
