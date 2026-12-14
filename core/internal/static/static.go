// Package static 从磁盘目录提供 App 的前端文件。
package static

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// 构建工具输出的带哈希文件名：Vite 是 name-BxY3kZ9q.js（base64url），webpack 常见 name.1a2b3c4d.js。
// 只有放在 assets 目录下、且文件名带哈希段的才长期缓存，避免把普通文件误判为不可变。
var hashedName = regexp.MustCompile(`[.-][A-Za-z0-9_-]{8,}\.[a-z0-9]+$`)

func immutable(file string) bool {
	return filepath.Base(filepath.Dir(file)) == "assets" && hashedName.MatchString(filepath.Base(file))
}

// Lookup 找到请求路径对应的文件。spa 为 true 时，无扩展名且找不到的路径回退 index.html。
// 返回的是 root 内的绝对路径。
func Lookup(root, requestPath string, spa bool) (string, bool) {
	name := path.Clean("/" + requestPath)
	if strings.HasSuffix(requestPath, "/") && name != "/" {
		name += "/"
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") && part != ".well-known" {
			return "", false
		}
	}
	if strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if file, ok := regular(root, name); ok {
		return file, true
	}
	// 目录名没有带斜杠，如 /docs → /docs/index.html
	if file, ok := regular(root, name+"/index.html"); ok && path.Ext(name) == "" {
		return file, true
	}
	if spa && path.Ext(name) == "" {
		return regular(root, "/index.html")
	}
	return "", false
}

// regular 返回 root 下的普通文件，拒绝经符号链接逃出 root 的路径。
func regular(root, name string) (string, bool) {
	full := filepath.Join(root, filepath.FromSlash(name))
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", false
	}
	rootResolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	if resolved != rootResolved && !strings.HasPrefix(resolved, rootResolved+string(filepath.Separator)) {
		return "", false
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return resolved, true
}

// ServeFile 返回一个已由 Lookup 找到的文件，设置缓存头。只接受 GET 和 HEAD。
func ServeFile(w http.ResponseWriter, r *http.Request, file string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	f, err := os.Open(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := filepath.Base(file)
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	switch {
	case strings.HasSuffix(base, ".html") || base == "sw.js" || base == "service-worker.js" || strings.HasSuffix(base, ".webmanifest"):
		header.Set("Cache-Control", "no-cache")
	case immutable(file):
		header.Set("Cache-Control", "public, max-age=31536000, immutable")
	default:
		header.Set("Cache-Control", "public, max-age=300")
	}
	http.ServeContent(w, r, base, info.ModTime(), f)
}
