package gateway_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

// moeReq 发一个带身份的 /_moe 请求；who 为空表示未登录。
func (e *env) moe(method, host, path, who, body string, extra map[string]string) resp {
	e.t.Helper()
	h := map[string]string{}
	if who != "" {
		h = e.on(host, who)
	}
	if method != "GET" && method != "HEAD" {
		h["Origin"] = "https://" + host
	}
	for k, v := range extra {
		h[k] = v
	}
	return e.do(req{method: method, host: host, path: path, header: h, body: body})
}

func TestKV(t *testing.T) {
	e := setup(t)
	carol, bob, alice := e.login("carol", "password-carol"), e.login("bob", "password-bob"), e.login("alice", "password-alice")
	const host = "members.test.local" // access: login，app_write 默认 members

	// user 作用域：每个用户各自一份。
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/notes%2Ftodo", bob, `{"items":[1,2]}`, nil); r.status != 200 || !strings.Contains(r.body, `"version":1`) {
		t.Fatalf("put: %d %s", r.status, r.body)
	}
	if r := e.moe("GET", host, "/_moe/v1/kv/user/notes/todo", bob, "", nil); r.status != 200 || !strings.Contains(r.body, `"value":{"items":[1,2]}`) || r.header.Get("ETag") != `"1"` {
		t.Errorf("get (slash in key): %d %s", r.status, r.body)
	}
	if r := e.moe("GET", host, "/_moe/v1/kv/user/notes/todo", carol, "", nil); r.status != 404 {
		t.Errorf("other user's key visible: %d", r.status)
	}
	// 同一个 key 在另一个 App 下不可见。
	if r := e.moe("GET", "site.test.local", "/_moe/v1/kv/user/notes/todo", bob, "", nil); r.status != 404 {
		t.Errorf("key leaked across apps: %d", r.status)
	}
	// 条件写。
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/notes/todo", bob, `2`, map[string]string{"If-Match": "7"}); r.status != 412 || !strings.Contains(r.body, `"version":1`) {
		t.Errorf("stale If-Match: %d %s", r.status, r.body)
	}
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/notes/todo", bob, `2`, map[string]string{"If-Match": `"1"`}); r.status != 200 || !strings.Contains(r.body, `"version":2`) {
		t.Errorf("matching If-Match: %d %s", r.status, r.body)
	}
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/notes/todo", bob, `3`, map[string]string{"If-None-Match": "*"}); r.status != 412 {
		t.Errorf("If-None-Match on existing key: %d", r.status)
	}
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/x", bob, `not json`, nil); r.status != 400 {
		t.Errorf("invalid json: %d", r.status)
	}
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/big", bob, `"`+strings.Repeat("a", 1<<20)+`"`, nil); r.status != 413 {
		t.Errorf("oversized value: %d", r.status)
	}
	for _, k := range []string{"a", "b/1", "b/2", "b/3", "c"} {
		e.moe("PUT", host, "/_moe/v1/kv/user/"+k, bob, `"`+k+`"`, nil)
	}
	r := e.moe("GET", host, "/_moe/v1/kv/user?prefix=b/&limit=2&values=1", bob, "", nil)
	var page struct {
		Items []struct {
			Key   string
			Value json.RawMessage
		}
		NextCursor string `json:"next_cursor"`
	}
	json.Unmarshal([]byte(r.body), &page)
	if len(page.Items) != 2 || page.Items[0].Key != "b/1" || string(page.Items[1].Value) != `"b/2"` || page.NextCursor != "b/2" {
		t.Errorf("list page 1: %s", r.body)
	}
	r = e.moe("GET", host, "/_moe/v1/kv/user?prefix=b/&limit=2&cursor=b/2", bob, "", nil)
	if !strings.Contains(r.body, `"key":"b/3"`) || !strings.Contains(r.body, `"next_cursor":""`) || strings.Contains(r.body, `"value"`) {
		t.Errorf("list page 2: %s", r.body)
	}
	if r := e.moe("DELETE", host, "/_moe/v1/kv/user/a", bob, "", nil); r.status != 204 {
		t.Errorf("delete: %d", r.status)
	}
	if r := e.moe("DELETE", host, "/_moe/v1/kv/user/notes/todo", bob, "", map[string]string{"If-Match": "1"}); r.status != 412 {
		t.Errorf("conditional delete: %d", r.status)
	}

	// app 作用域：成员写，登录用户可按 key 读，只有成员能列举。
	if r := e.moe("PUT", host, "/_moe/v1/kv/app/board", bob, `"x"`, nil); r.status != 403 {
		t.Errorf("non-member app write: %d", r.status)
	}
	if r := e.moe("PUT", host, "/_moe/v1/kv/app/board", alice, `"hello"`, nil); r.status != 200 {
		t.Errorf("owner app write: %d", r.status)
	}
	if r := e.moe("GET", host, "/_moe/v1/kv/app/board", bob, "", nil); r.status != 200 || !strings.Contains(r.body, "hello") {
		t.Errorf("app read: %d", r.status)
	}
	if r := e.moe("GET", host, "/_moe/v1/kv/app", bob, "", nil); r.status != 403 {
		t.Errorf("non-member list: %d", r.status)
	}
	// 未登录访问 login 应用的 /_moe 被访问控制挡住。
	if r := e.moe("GET", host, "/_moe/v1/kv/app/board", "", "", nil); r.status != 401 {
		t.Errorf("guest on login app: %d", r.status)
	}
	// 跨站写被 Origin 检查拦截。
	if r := e.moe("PUT", host, "/_moe/v1/kv/user/x", bob, `1`, map[string]string{"Origin": "https://evil.example"}); r.status != 403 {
		t.Errorf("cross-site write: %d", r.status)
	}
}

func TestKVAnyoneWrite(t *testing.T) {
	e := setup(t)
	writeApp(t, e.appsDir, "paste", "name: paste\naccess: public\nstatic: dist\nkv:\n  app_write: anyone\n", map[string]string{"dist/index.html": "x"})
	e.manager.Reload(t.Context())
	if r := e.moe("PUT", "paste.test.local", "/_moe/v1/kv/app/p-123", "", `{"text":"hi"}`, nil); r.status != 200 {
		t.Fatalf("guest write with anyone: %d %s", r.status, r.body)
	}
	if r := e.moe("GET", "paste.test.local", "/_moe/v1/kv/app/p-123", "", "", nil); !strings.Contains(r.body, `"hi"`) {
		t.Errorf("guest read: %s", r.body)
	}
	if r := e.moe("GET", "paste.test.local", "/_moe/v1/kv/app", "", "", nil); r.status != 403 {
		t.Errorf("guest list: %d", r.status)
	}
}

func TestFiles(t *testing.T) {
	e := setup(t)
	bob, carol, alice := e.login("bob", "password-bob"), e.login("carol", "password-carol"), e.login("alice", "password-alice")
	const host = "members.test.local"
	upload := func(who, scope, name, contentType, content string) (resp, map[string]any) {
		r := e.moe("POST", host, "/_moe/v1/files?scope="+scope+"&name="+name, who, content, map[string]string{"Content-Type": contentType})
		var f map[string]any
		json.Unmarshal([]byte(r.body), &f)
		return r, f
	}
	r, f := upload(bob, "user", "notes.txt", "text/plain", "hello world")
	if r.status != 201 || f["mime"] != "text/plain" || f["size"] != float64(11) || f["scope"] != "user" {
		t.Fatalf("upload: %d %s", r.status, r.body)
	}
	id := f["id"].(string)
	r = e.moe("GET", host, "/_moe/v1/files/"+id, bob, "", nil)
	if r.body != "hello world" || !strings.HasPrefix(r.header.Get("Content-Disposition"), "inline") || r.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("download: %d %q %v", r.status, r.body, r.header)
	}
	if r := e.moe("GET", host, "/_moe/v1/files/"+id, carol, "", nil); r.status != 404 {
		t.Errorf("other user's file: %d", r.status)
	}
	// HTML 不允许内联显示，避免在 App 域名下执行脚本。
	_, html := upload(bob, "user", "x.html", "text/html", "<script>alert(1)</script>")
	if r := e.moe("GET", host, "/_moe/v1/files/"+html["id"].(string), bob, "", nil); !strings.HasPrefix(r.header.Get("Content-Disposition"), "attachment") || !strings.Contains(r.header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("html served inline: %v", r.header)
	}
	// 文件名去掉路径。
	_, odd := upload(bob, "user", "..%2F..%2Fetc%2Fpasswd", "", "x")
	if odd["name"] != "passwd" {
		t.Errorf("name = %v", odd["name"])
	}
	// multipart 上传到 app 作用域：成员可以，非成员不行。
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("note", "ignored")
	fw, _ := mw.CreateFormFile("file", "photo.png")
	fw.Write([]byte("\x89PNG\r\n\x1a\nfake"))
	mw.Close()
	if r, _ := upload(bob, "app", "", mw.FormDataContentType(), buf.String()); r.status != 403 {
		t.Errorf("non-member app upload: %d", r.status)
	}
	r, shared := upload(alice, "app", "", mw.FormDataContentType(), buf.String())
	if r.status != 201 || shared["name"] != "photo.png" || shared["mime"] != "image/png" {
		t.Fatalf("multipart: %d %s", r.status, r.body)
	}
	sharedID := shared["id"].(string)
	if r := e.moe("GET", host, "/_moe/v1/files/"+sharedID, bob, "", nil); r.status != 200 {
		t.Errorf("app file read by user: %d", r.status)
	}
	if r := e.moe("DELETE", host, "/_moe/v1/files/"+sharedID, bob, "", nil); r.status != 403 {
		t.Errorf("non-member app delete: %d", r.status)
	}
	// 相同内容只存一份，删掉一个不影响另一个。
	_, dup := upload(bob, "user", "copy.txt", "text/plain", "hello world")
	if r := e.moe("DELETE", host, "/_moe/v1/files/"+id, bob, "", nil); r.status != 204 {
		t.Errorf("delete: %d", r.status)
	}
	if r := e.moe("GET", host, "/_moe/v1/files/"+dup["id"].(string), bob, "", nil); r.body != "hello world" {
		t.Errorf("dedup copy lost after delete: %d %q", r.status, r.body)
	}
	if r := e.moe("GET", host, "/_moe/v1/files/"+id, bob, "", nil); r.status != 404 {
		t.Errorf("deleted file: %d", r.status)
	}
	r = e.moe("GET", host, "/_moe/v1/files?limit=2", bob, "", nil)
	var list struct {
		Files      []map[string]any
		NextCursor string `json:"next_cursor"`
	}
	json.Unmarshal([]byte(r.body), &list)
	if len(list.Files) != 2 || list.Files[0]["name"] != "copy.txt" || list.NextCursor == "" {
		t.Errorf("list: %s", r.body)
	}
	r = e.moe("GET", host, "/_moe/v1/files?limit=2&cursor="+list.NextCursor, bob, "", nil)
	if !strings.Contains(r.body, "x.html") || !strings.Contains(r.body, `"next_cursor":""`) {
		t.Errorf("list page 2: %s", r.body)
	}
	// 超过上限（测试里是 1 MiB）。
	if r, _ := upload(bob, "user", "big.bin", "application/octet-stream", strings.Repeat("x", 1<<20+1)); r.status != 413 {
		t.Errorf("oversized upload: %d", r.status)
	}
	// Range 请求。
	r = e.moe("GET", host, "/_moe/v1/files/"+dup["id"].(string), bob, "", map[string]string{"Range": "bytes=0-4"})
	if r.status != http.StatusPartialContent || r.body != "hello" {
		t.Errorf("range: %d %q", r.status, r.body)
	}
	_ = io.EOF
}
