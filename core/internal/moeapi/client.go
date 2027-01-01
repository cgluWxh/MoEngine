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

//go:embed client/region.js
var regionSource []byte

//go:embed client/theme.css
var themeSource []byte

//go:embed client/ui.css
var uiSource []byte

type asset struct {
	body []byte
	etag string
}

func newAsset(body []byte) asset {
	sum := sha256.Sum256(body)
	return asset{body: body, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
}

var (
	scriptAsset = newAsset(append(bytes.Clone(clientSource), "\nglobalThis.Moe = Moe;\n"...))
	moduleAsset = newAsset(append(bytes.Clone(clientSource), "\nexport default Moe;\nexport const { createClient, ssoLogin, gmFetch, MoeError } = Moe;\n"...))
	regionAsset = newAsset(regionSource)
	themeAsset  = newAsset(themeSource)
	uiAsset     = newAsset(append(bytes.Clone(themeSource), uiSource...))
)

// ClientSource declares Moe, for a caller that wraps it in its own scope.
func ClientSource() string { return string(clientSource) }

// SDKSource returns the embedded browser asset, never a file from disk.
func SDKSource(name string) (string, bool) {
	switch name {
	case "client.mjs":
		return string(moduleAsset.body), true
	case "ui.css":
		return string(uiAsset.body), true
	case "theme.css":
		return string(themeAsset.body), true
	}
	return "", false
}

// IsClientPath 报告 path 是否是浏览器客户端。客户端不需要登录也能下载。
func IsClientPath(path string) bool {
	switch path {
	case "/_moe/client.js", "/_moe/client.mjs", "/_moe/region.mjs", "/_moe/theme.css", "/_moe/ui.css":
		return true
	}
	return false
}

// ServeClient provides the SDK, shared theme and opt-in native UI styles.
func ServeClient(w http.ResponseWriter, r *http.Request) {
	a := scriptAsset
	kind := "text/javascript; charset=utf-8"
	switch r.URL.Path {
	case "/_moe/client.mjs":
		a = moduleAsset
	case "/_moe/region.mjs":
		a = regionAsset
	case "/_moe/theme.css":
		a, kind = themeAsset, "text/css; charset=utf-8"
	case "/_moe/ui.css":
		a, kind = uiAsset, "text/css; charset=utf-8"
	}
	h := w.Header()
	h.Set("Content-Type", kind)
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", a.etag)
	// Public immutable SDK bytes are also imported by external ESM clients.
	// Wildcard CORS is deliberately anonymous; never enable credentials here.
	const publicAssetsOrigin = "*"
	h.Del("Access-Control-Allow-Credentials")
	h.Set("Access-Control-Allow-Origin", publicAssetsOrigin)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(a.body))
}
