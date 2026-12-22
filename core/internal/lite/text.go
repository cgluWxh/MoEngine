package lite

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const textEditor = "builtin:text"

func fileKey(root, name string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Join(root, name))))
}
func validText(b []byte) bool {
	if !utf8.Valid(b) || bytes.HasPrefix(b, []byte("%PDF-")) {
		return false
	}
	for _, c := range b {
		if c < 32 && c != '\n' && c != '\r' && c != '\t' && c != '\f' {
			return false
		}
	}
	return true
}
func readText(f *os.File) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, documentLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > documentLimit {
		return nil, errors.New("文本文件超过 4 MiB")
	}
	if !validText(data) {
		return nil, errors.New("不是支持的 UTF-8 纯文本")
	}
	return data, nil
}
func mixedLines(b []byte) bool {
	pairs := bytes.Count(b, []byte("\r\n"))
	return bytes.Count(b, []byte("\r")) != pairs || pairs > 0 && bytes.Count(b, []byte("\n")) != pairs
}
func (h *hosts) probeText(w http.ResponseWriter, r *http.Request) {
	var q struct{ Instance, Path string }
	if !decode(w, r, &q) {
		return
	}
	root, name, ok := h.nodePath(q.Path)
	if !ok || q.Instance != h.fileInstance || h.fileInstance == "" {
		http.Error(w, "节点或文件不可用，请重新选择", 409)
		return
	}
	f, err := openLocal(root, name)
	if err != nil {
		http.Error(w, "文件已移动或不可读", 404)
		return
	}
	defer f.Close()
	_, err = readText(f)
	respond(w, map[string]bool{"text": err == nil && fileHandler(name) != pdfReader})
}
func appSource(path string) bool {
	if htmlSource(path) {
		return true
	}
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}
func htmlSource(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".html" || ext == ".htm"
}
