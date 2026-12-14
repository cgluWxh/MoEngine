package moeapi

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
	"time"
)

//go:embed client/client.js
var clientSource []byte

type asset struct {
	body []byte
	etag string
}

func newAsset(suffix string) asset {
	body := append(bytes.Clone(clientSource), []byte(suffix)...)
	sum := sha256.Sum256(body)
	return asset{body: body, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
}

var (
	scriptAsset = newAsset("\nglobalThis.Moe = Moe;\n")
	moduleAsset = newAsset("\nexport default Moe;\nexport const { createClient, ssoLogin, gmFetch, MoeError } = Moe;\n")
)

// IsClientPath 报告 path 是否是浏览器客户端。客户端不需要登录也能下载。
func IsClientPath(path string) bool { return path == "/_moe/client.js" || path == "/_moe/client.mjs" }

// ServeClient 提供 /_moe/client.js（脚本，全局 Moe）和 /_moe/client.mjs（ES 模块）。
func ServeClient(w http.ResponseWriter, r *http.Request) {
	a := scriptAsset
	if r.URL.Path == "/_moe/client.mjs" {
		a = moduleAsset
	}
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", a.etag)
	h.Set("Access-Control-Allow-Origin", "*")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(a.body))
}
