package console

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// webdist 是 web/ 里 yarn build 的产物（见 run.sh），不进 git，目录里只有一个占位文件，
// 保证没构建前 go build 和 go test 也能通过。
//
//go:embed all:webdist
var webFiles embed.FS

//go:embed maskable-icon.png
var icon []byte

func Icon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "maskable-icon.png", timeZero, bytes.NewReader(icon))
}

// webHandler 提供 /console/ 下的单页应用：存在的文件原样返回（有 .gz 且客户端接受时返回预压缩版本），
// 没有扩展名的路径回退到 index.html（前端路由），有扩展名但不存在的返回 404。
type webHandler struct{ dist fs.FS }

func Handler() http.Handler {
	dist, _ := fs.Sub(webFiles, "webdist")
	return &webHandler{dist: dist}
}

func (h *webHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := path.Clean(strings.TrimPrefix(r.URL.Path, "/console/"))
	if name == "." || name == "/" {
		name = "index.html"
	}
	data, err := fs.ReadFile(h.dist, name)
	if err != nil {
		if path.Ext(name) != "" && name != "index.html" {
			http.NotFound(w, r)
			return
		}
		name = "index.html"
		if data, err = fs.ReadFile(h.dist, name); err != nil {
			http.Error(w, "控制台前端还没有构建：在仓库根目录运行 ./run.sh build（或 cd web && yarn build）后重新编译 moe 或 moe-core。", http.StatusServiceUnavailable)
			return
		}
	}
	// 带 hash 的资源可以永久缓存；入口页每次都要重新验证。
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		if zipped, err := fs.ReadFile(h.dist, name+".gz"); err == nil {
			data = zipped
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	http.ServeContent(w, r, name, timeZero, bytes.NewReader(data))
}

var timeZero time.Time
