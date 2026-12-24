package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 看和改线上的数据：KV 和 Files（平台管的）、DATA_DIR 里的文件和 SQLite（App 自己管的）、
// 以及 moe curl（用 owner 的身份请求 App 自己的接口）。都只给 App 的 owner 和管理员。

// raw 发请求并返回响应，调用者负责关闭。token 为空时不带身份；失败状态码也原样返回。
func (c *Client) raw(ctx context.Context, method, target, token string, body io.Reader, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if file, ok := body.(*os.File); ok {
		if info, err := file.Stat(); err == nil {
			req.ContentLength = info.Size()
		}
	}
	return c.http.Do(req)
}

// apiError 把失败的响应换成错误（读掉并关闭 body）。
func apiError(res *http.Response) error {
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var failure struct{ Error, Message string }
	if json.Unmarshal(data, &failure) != nil || failure.Error == "" {
		failure.Error = http.StatusText(res.StatusCode)
	}
	if failure.Message != "" {
		failure.Error += ": " + failure.Message
	}
	return &APIError{Status: res.StatusCode, Message: failure.Error}
}

// stream 请求平台接口，成功时返回 body。
func (c *Client) stream(ctx context.Context, method, path string, body io.Reader, header http.Header) (*http.Response, error) {
	if c.Config.Server == "" {
		return nil, ErrNotLoggedIn
	}
	if c.Config.Token == "" {
		return nil, ErrNotLoggedIn
	}
	res, err := c.raw(ctx, method, c.Config.Server+path, c.Config.Token, body, header)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		return nil, apiError(res)
	}
	return res, nil
}

// ---- KV ----

// DataScope 是 moe kv / moe files 的作用域：不写 scope 时，写了 user 就是 user 作用域，否则是 app。
type DataScope struct {
	Scope string // app | user
	User  string // 用户名或数字 ID；user 作用域必填
}

func (s DataScope) normalized() (DataScope, error) {
	if s.Scope == "" {
		s.Scope = "app"
		if s.User != "" {
			s.Scope = "user"
		}
	}
	switch {
	case s.Scope != "app" && s.Scope != "user":
		return s, errors.New("--scope must be app or user")
	case s.Scope == "user" && s.User == "":
		return s, errors.New("the user scope needs --user <name|id>")
	}
	return s, nil
}

func (s DataScope) label() string {
	switch {
	case s.Scope != "user":
		return "shared app data"
	case s.User == "@current":
		return "the current user's data"
	}
	return "user " + s.User + "'s data"
}

// other is the workspace scope a page or command may have used instead: pages
// default to the user's data and the CLI to shared data.
func (c *Client) other(s DataScope) (scope DataScope, flag string, ok bool) {
	switch {
	case !c.local:
	case s.Scope == "app":
		return DataScope{"user", "@current"}, "add --current-user", true
	case s.User == "@current":
		return DataScope{Scope: "app"}, "omit --current-user", true
	}
	return s, "", false
}

// empty reports an empty listing. has looks for one entry in the other scope.
func (c *Client) empty(s DataScope, none string, has func(DataScope) (bool, error)) error {
	other, flag, ok := c.other(s)
	if !ok {
		_, err := fmt.Fprintln(c.Out, none)
		return err
	}
	line := "Empty: " + s.label()
	found, err := has(other)
	if err != nil {
		return err
	}
	if found {
		line += " | " + capital(other.label()) + " has entries: " + flag
	} else {
		line += " and " + other.label()
	}
	_, err = fmt.Fprintln(c.Out, line)
	return err
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (s DataScope) query(extra url.Values) string {
	q := url.Values{}
	for k, v := range extra {
		q[k] = v
	}
	if s.User != "" {
		if _, err := strconv.ParseInt(s.User, 10, 64); err == nil {
			q.Set("user_id", s.User)
		} else {
			q.Set("user", s.User)
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func kvPath(id, scope, key string) string {
	p := "/moe/kv/" + scope
	if key != "" {
		p += "/" + strings.ReplaceAll(url.PathEscape(key), "%2F", "/")
	}
	return appPath(id, p)
}

type kvItem struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Version   int64           `json:"version"`
	UpdatedAt int64           `json:"updated_at"`
}

func (c *Client) KVList(ctx context.Context, id string, scope DataScope, prefix string, values bool) error {
	return c.KVListAfter(ctx, id, scope, prefix, values, 0)
}

func (c *Client) KVListAfter(ctx context.Context, id string, scope DataScope, prefix string, values bool, after int64) error {
	if after < 0 {
		return fmt.Errorf("--updated-after must be Unix milliseconds")
	}
	scope, err := scope.normalized()
	if err != nil {
		return err
	}
	cursor := ""
	n := 0
	w := c.table()
	for {
		extra := url.Values{"limit": {"1000"}}
		if prefix != "" {
			extra.Set("prefix", prefix)
		}
		if after > 0 {
			extra.Set("updated_after", strconv.FormatInt(after, 10))
		}
		if values {
			extra.Set("values", "1")
		}
		if cursor != "" {
			extra.Set("cursor", cursor)
		}
		var out struct {
			Items      []kvItem `json:"items"`
			NextCursor string   `json:"next_cursor"`
		}
		if err := c.call(ctx, http.MethodGet, kvPath(id, scope.Scope, "")+scope.query(extra), nil, &out); err != nil {
			return err
		}
		for _, item := range out.Items {
			n++
			if values {
				fmt.Fprintf(w, "%s\t%s\n", item.Key, compactJSON(item.Value))
			} else {
				fmt.Fprintf(w, "%s\tv%d\t%s\n", item.Key, item.Version, time.UnixMilli(item.UpdatedAt).Local().Format("2006-01-02 15:04"))
			}
		}
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
	}
	if n == 0 {
		return c.empty(scope, "没有数据", func(s DataScope) (bool, error) {
			extra := url.Values{"limit": {"1"}}
			if prefix != "" {
				extra.Set("prefix", prefix)
			}
			if after > 0 {
				extra.Set("updated_after", strconv.FormatInt(after, 10))
			}
			var out struct{ Items []kvItem }
			err := c.call(ctx, http.MethodGet, kvPath(id, s.Scope, "")+s.query(extra), nil, &out)
			return len(out.Items) > 0, err
		})
	}
	return w.Flush()
}

func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

func (c *Client) KVGet(ctx context.Context, id string, scope DataScope, key string) error {
	scope, err := scope.normalized()
	if err != nil {
		return err
	}
	var item kvItem
	if err := c.call(ctx, http.MethodGet, kvPath(id, scope.Scope, key)+scope.query(nil), nil, &item); err != nil {
		other, flag, ok := c.other(scope)
		if !ok || !notFound(err) {
			return err
		}
		err = c.call(ctx, http.MethodGet, kvPath(id, other.Scope, key)+other.query(nil), nil, nil)
		if err == nil {
			return fmt.Errorf("Not found: %q in %s | Exists in %s: %s", key, scope.label(), other.label(), flag)
		}
		if !notFound(err) {
			return err
		}
		return fmt.Errorf("Not found: %q in %s or %s", key, scope.label(), other.label())
	}
	var buf bytes.Buffer
	if json.Indent(&buf, item.Value, "", "  ") != nil {
		buf.Reset()
		buf.Write(item.Value)
	}
	fmt.Fprintln(c.Out, buf.String())
	return nil
}

func notFound(err error) bool {
	var failure *APIError
	return errors.As(err, &failure) && failure.Message == "not_found"
}

// KVSet 写入一个 JSON 值。
func (c *Client) KVSet(ctx context.Context, id string, scope DataScope, key, value string) error {
	scope, err := scope.normalized()
	if err != nil {
		return err
	}
	if !json.Valid([]byte(value)) {
		return fmt.Errorf("the value is not valid JSON (strings need quotes, e.g. '\"hello\"')")
	}
	var item kvItem
	if _, err := c.do(ctx, http.MethodPut, kvPath(id, scope.Scope, key)+scope.query(nil), strings.NewReader(value), "application/json", &item); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s: 已写入 %s（版本 %d）\n", scope.Scope, key, item.Version)
	return nil
}

func (c *Client) KVDelete(ctx context.Context, id string, scope DataScope, key string) error {
	scope, err := scope.normalized()
	if err != nil {
		return err
	}
	if err := c.call(ctx, http.MethodDelete, kvPath(id, scope.Scope, key)+scope.query(nil), nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "%s: 已删除 %s\n", scope.Scope, key)
	return nil
}

// ---- Files ----

type fileInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	Scope     string `json:"scope"`
	CreatedAt int64  `json:"created_at"`
	UserID    int64  `json:"user_id"`
}

func filesPath(id, file string) string {
	if file == "" {
		return appPath(id, "/moe/files")
	}
	return appPath(id, "/moe/files/"+url.PathEscape(file))
}

func (c *Client) FilesList(ctx context.Context, id string, scope DataScope) error {
	scope, err := scope.normalized()
	if err != nil {
		return err
	}
	cursor := ""
	n := 0
	w := c.table()
	fmt.Fprintln(w, "ID\tNAME\tSIZE\tTYPE\tUPLOADED")
	for {
		extra := url.Values{"scope": {scope.Scope}, "limit": {"200"}}
		if cursor != "" {
			extra.Set("cursor", cursor)
		}
		var out struct {
			Files      []fileInfo `json:"files"`
			NextCursor string     `json:"next_cursor"`
		}
		if err := c.call(ctx, http.MethodGet, filesPath(id, "")+scope.query(extra), nil, &out); err != nil {
			return err
		}
		for _, f := range out.Files {
			n++
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", f.ID, f.Name, humanSize(f.Size), f.Mime, time.UnixMilli(f.CreatedAt).Local().Format("2006-01-02 15:04"))
		}
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
	}
	if n == 0 {
		return c.empty(scope, "没有文件", func(s DataScope) (bool, error) {
			var out struct{ Files []fileInfo }
			err := c.call(ctx, http.MethodGet, filesPath(id, "")+s.query(url.Values{"scope": {s.Scope}, "limit": {"1"}}), nil, &out)
			return len(out.Files) > 0, err
		})
	}
	return w.Flush()
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// FilesGet 下载一个文件到 out（默认是当前目录里的原文件名，已存在就报错；"-" 写到标准输出）。
func (c *Client) FilesGet(ctx context.Context, id, fileID, out string) error {
	var meta fileInfo
	if err := c.call(ctx, http.MethodGet, filesPath(id, fileID)+"?meta=1", nil, &meta); err != nil {
		return err
	}
	res, err := c.stream(ctx, http.MethodGet, filesPath(id, fileID)+"?download=1", nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == "-" {
		_, err := io.Copy(c.Out, res.Body)
		return err
	}
	if out == "" {
		out = filepath.Base(meta.Name)
		if out == "" || out == "." || out == string(filepath.Separator) {
			out = meta.ID
		}
	}
	n, err := writeNew(out, res.Body)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "已保存 %s（%s）\n", out, humanSize(n))
	return nil
}

// writeNew 把 r 写进一个新文件；已存在就报错，不覆盖。
func writeNew(path string, r io.Reader) (int64, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return 0, fmt.Errorf("%s already exists; use -o to choose another name", path)
		}
		return 0, err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
	}
	return n, err
}

func (c *Client) FilesPut(ctx context.Context, id string, scope DataScope, file, name string) error {
	scope, err := scope.normalized()
	if err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if name == "" {
		name = filepath.Base(file)
	}
	contentType := mime.TypeByExtension(filepath.Ext(name))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	extra := url.Values{"scope": {scope.Scope}, "name": {name}}
	var out fileInfo
	if _, err := c.do(ctx, http.MethodPost, filesPath(id, "")+scope.query(extra), f, contentType, &out); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "已上传 %s（%s），ID：%s\n", out.Name, humanSize(out.Size), out.ID)
	return nil
}

func (c *Client) FilesDelete(ctx context.Context, id, fileID string) error {
	if err := c.call(ctx, http.MethodDelete, filesPath(id, fileID), nil, nil); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "已删除 %s\n", fileID)
	return nil
}

// ---- DATA_DIR ----

type dataFile struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	SQLite   bool   `json:"sqlite"`
}

func (c *Client) dataFiles(ctx context.Context, id string) ([]dataFile, bool, error) {
	var out struct {
		Files     []dataFile `json:"files"`
		Truncated bool       `json:"truncated"`
	}
	err := c.call(ctx, http.MethodGet, appPath(id, "/data"), nil, &out)
	return out.Files, out.Truncated, err
}

func (c *Client) DataList(ctx context.Context, id string) error {
	files, truncated, err := c.dataFiles(ctx, id)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Fprintln(c.Out, "DATA_DIR 里没有文件")
		return nil
	}
	w := c.table()
	fmt.Fprintln(w, "PATH\tSIZE\tMODIFIED\tTYPE")
	for _, f := range files {
		kind := ""
		if f.SQLite {
			kind = "sqlite"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", f.Path, humanSize(f.Size), time.Unix(f.Modified, 0).Local().Format("2006-01-02 15:04"), kind)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if truncated {
		fmt.Fprintln(c.Out, "（文件太多，只列出了前面一部分）")
	}
	return nil
}

// DataPull 下载 DATA_DIR 里的一个文件到 out；SQLite 数据库是一份一致的快照。
func (c *Client) DataPull(ctx context.Context, id, file, out string, overwrite bool) error {
	res, err := c.stream(ctx, http.MethodGet, appPath(id, "/data/file?path="+url.QueryEscape(file)), nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == "-" {
		_, err := io.Copy(c.Out, res.Body)
		return err
	}
	if overwrite {
		os.Remove(out)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	n, err := writeNew(out, res.Body)
	if err != nil {
		return err
	}
	note := ""
	if res.Header.Get("X-Moe-Snapshot") == "1" {
		note = "，SQLite 快照"
	}
	fmt.Fprintf(c.Out, "已保存 %s（%s%s）\n", out, humanSize(n), note)
	return nil
}

// SQL 在 DATA_DIR 里的 SQLite 数据库上执行一条语句；write 为 false 时只读。file 为空时，只有一个数据库就用它。
func (c *Client) SQL(ctx context.Context, id, file, query string, write bool, limit int, asJSON bool) error {
	if file == "" {
		files, _, err := c.dataFiles(ctx, id)
		if err != nil {
			return err
		}
		var dbs []string
		for _, f := range files {
			if f.SQLite {
				dbs = append(dbs, f.Path)
			}
		}
		switch len(dbs) {
		case 0:
			return errors.New("no SQLite database in DATA_DIR")
		case 1:
			file = dbs[0]
		default:
			return fmt.Errorf("several databases (%s); choose one with --db", strings.Join(dbs, ", "))
		}
	}
	res, err := c.stream(ctx, http.MethodPost, appPath(id, "/data/sql"), jsonBody(map[string]any{"file": file, "sql": query, "write": write, "limit": limit}), http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	if asJSON {
		fmt.Fprintln(c.Out, strings.TrimSpace(string(data)))
		return nil
	}
	var out struct {
		Columns      []string `json:"columns"`
		Rows         [][]any  `json:"rows"`
		Truncated    bool     `json:"truncated"`
		RowsAffected *int64   `json:"rows_affected"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return fmt.Errorf("unexpected response from the server: %w", err)
	}
	if out.RowsAffected != nil {
		fmt.Fprintf(c.Out, "%d 行受影响\n", *out.RowsAffected)
		return nil
	}
	w := c.table()
	fmt.Fprintln(w, strings.Join(out.Columns, "\t"))
	for _, row := range out.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = cell(v)
		}
		fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(c.Out, "（%d 行）\n", len(out.Rows))
	if out.Truncated {
		fmt.Fprintln(c.Out, "结果被截断了；用 --limit 要更多，或在 SQL 里加 LIMIT / WHERE")
	}
	return nil
}

func jsonBody(v any) io.Reader {
	data, _ := json.Marshal(v)
	return bytes.NewReader(data)
}

func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case string:
		return strings.NewReplacer("\t", `\t`, "\n", `\n`, "\r", `\r`).Replace(x)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

// ---- moe curl ----

// CurlOptions 是 moe curl 的参数。
type CurlOptions struct {
	Method  string
	Path    string // 以 / 开头的路径（可带查询）
	Body    io.Reader
	Headers []string // "Name: value"
	Include bool     // 先输出状态行和响应头
}

// Curl 用 owner 的身份请求 App 自己的接口：先向平台要一个只活几分钟的 App token，再带着它请求 App 的域名。
// App 看到的就是一个 owner 的普通请求（X-Moe-Role: owner）。
func (c *Client) Curl(ctx context.Context, id string, o CurlOptions) error {
	if !strings.HasPrefix(o.Path, "/") || strings.HasPrefix(o.Path, "//") {
		return fmt.Errorf("the path must start with a single /, e.g. /api/items (got %q)", o.Path)
	}
	var minted struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	if err := c.call(ctx, http.MethodPost, appPath(id, "/token"), nil, &minted); err != nil {
		return err
	}
	header := http.Header{}
	for _, line := range o.Headers {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			return fmt.Errorf("invalid header %q; use 'Name: value'", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Authorization") {
			return errors.New("the Authorization header is set by moe curl")
		}
		header.Add(strings.TrimSpace(name), strings.TrimSpace(value))
	}
	method := o.Method
	if method == "" {
		method = http.MethodGet
		if o.Body != nil {
			method = http.MethodPost
		}
	}
	res, err := c.raw(ctx, strings.ToUpper(method), strings.TrimRight(minted.URL, "/")+o.Path, minted.Token, o.Body, header)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if o.Include {
		fmt.Fprintf(c.Out, "%s %s\n", res.Proto, res.Status)
		names := make([]string, 0, len(res.Header))
		for name := range res.Header {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			for _, v := range res.Header[name] {
				fmt.Fprintf(c.Out, "%s: %s\n", name, v)
			}
		}
		fmt.Fprintln(c.Out)
	}
	if _, err := io.Copy(c.Out, res.Body); err != nil {
		return err
	}
	if res.StatusCode >= 400 {
		return fmt.Errorf("HTTP %s", res.Status)
	}
	return nil
}
