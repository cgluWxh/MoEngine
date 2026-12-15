package platform

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
)

// 后端自己的数据（moe data、moe sql）：App 的 DATA_DIR 里的文件和 SQLite 数据库。
// 平台不知道里面的表结构，只提供：列文件、下载（SQLite 给一份一致的快照）、执行一条 SQL。
// App 可能正开着这个数据库：靠 SQLite 的 WAL 和 busy_timeout 共存；默认只读（query_only），写要显式 write。

const (
	dataListLimit    = 5000
	sqlTimeout       = 30 * time.Second
	sqlDefaultLimit  = 1000
	sqlMaxLimit      = 10000
	sqlMaxCellBytes  = 64 << 10
	sqlBusyTimeoutMS = 5000
)

type dataFile struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	SQLite   bool   `json:"sqlite"`
}

func (h *Handler) dataApp(w http.ResponseWriter, r *http.Request) (*apps.App, bool) {
	app := h.opts.Apps.Get(r.PathValue("id"))
	if app == nil || app.Manifest == nil || app.External != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown_app"})
		return nil, false
	}
	return app, true
}

// dataPath 把 DATA_DIR 里的相对路径换成真实路径；不许跳出 DATA_DIR（包括经由符号链接）。
func dataPath(app *apps.App, rel string) (string, error) {
	rel = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(rel, "\\", "/")), "/")
	if rel == "" {
		return "", errors.New("a file path is required")
	}
	root, err := filepath.EvalSymlinks(app.DataDir)
	if err != nil {
		return "", errors.New("the app has no data directory yet")
	}
	full, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", fmt.Errorf("no such file %q", rel)
	}
	if full != root && !strings.HasPrefix(full, root+string(filepath.Separator)) {
		return "", errors.New("the path points outside the data directory")
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%q is not a regular file", rel)
	}
	return full, nil
}

func isSQLiteFile(full string, size int64) bool {
	if size < 100 {
		return false
	}
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 16)
	_, err = io.ReadFull(f, head)
	return err == nil && bytes.Equal(head, []byte("SQLite format 3\x00"))
}

func (h *Handler) dataList(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app, ok := h.dataApp(w, r)
	if !ok {
		return
	}
	files := []dataFile{}
	truncated := false
	root := app.DataDir
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.Type().IsRegular() { // 目录继续走；符号链接和特殊文件跳过
			return nil
		}
		if len(files) >= dataListLimit {
			truncated = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, dataFile{Path: filepath.ToSlash(rel), Size: info.Size(), Modified: info.ModTime().Unix(), SQLite: isSQLiteFile(p, info.Size())})
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files, "truncated": truncated, "dir": root})
}

// dataDownload 下载一个文件。SQLite 数据库用 VACUUM INTO 取一份一致的快照（App 正在写也没事），其余原样发送。
func (h *Handler) dataDownload(w http.ResponseWriter, r *http.Request, _ *auth.User) {
	app, ok := h.dataApp(w, r)
	if !ok {
		return
	}
	full, err := dataPath(app, r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	info, err := os.Stat(full)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such file"})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+url.PathEscape(filepath.Base(full))+`"`)
	if isSQLiteFile(full, info.Size()) {
		snapshot, cleanup, err := snapshotSQLite(r.Context(), full)
		if err != nil {
			h.opts.Logger.Error("data snapshot", "app", app.ID, "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not snapshot the database: " + err.Error()})
			return
		}
		defer cleanup()
		w.Header().Set("X-Moe-Snapshot", "1")
		serveFile(w, r, snapshot)
		return
	}
	serveFile(w, r, full)
}

func serveFile(w http.ResponseWriter, r *http.Request, full string) {
	f, err := os.Open(full)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no such file"})
		return
	}
	defer f.Close()
	info, _ := f.Stat()
	http.ServeContent(w, r, "", info.ModTime(), f)
}

func snapshotSQLite(ctx context.Context, full string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "moe-snapshot-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	out := filepath.Join(dir, "snapshot.sqlite")
	db, err := openSQLite(full, false)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if _, err := db.ExecContext(ctx, "VACUUM INTO '"+strings.ReplaceAll(out, "'", "''")+"'"); err != nil {
		cleanup()
		return "", nil, err
	}
	return out, cleanup, nil
}

// openSQLite 打开 App 的数据库。readOnly 用 query_only：任何写入都会失败，但 WAL 的读写文件照常可用。
func openSQLite(full string, readOnly bool) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", sqlBusyTimeoutMS))
	if readOnly {
		q.Add("_pragma", "query_only(1)")
	}
	u := url.URL{Scheme: "file", Path: full, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

type sqlRequest struct {
	File  string `json:"file"`
	SQL   string `json:"sql"`
	Write bool   `json:"write"`
	Limit int    `json:"limit"`
}

type sqlResponse struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
	RowsAffected *int64   `json:"rows_affected,omitempty"`
}

func (h *Handler) dataSQL(w http.ResponseWriter, r *http.Request, user *auth.User) {
	app, ok := h.dataApp(w, r)
	if !ok {
		return
	}
	var req sqlRequest
	if !readJSON(w, r, &req) {
		return
	}
	fail := func(status int, msg string) { writeJSON(w, status, map[string]string{"error": msg}) }
	full, err := dataPath(app, req.File)
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	if info, err := os.Stat(full); err != nil || !isSQLiteFile(full, info.Size()) {
		fail(http.StatusBadRequest, fmt.Sprintf("%q is not a SQLite database", req.File))
		return
	}
	stmt, kind, err := checkStatement(req.SQL, req.Write)
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	limit := req.Limit
	if limit <= 0 {
		limit = sqlDefaultLimit
	}
	limit = min(limit, sqlMaxLimit)
	if req.Write {
		h.opts.Logger.Info("data sql write", "app", app.ID, "user", user.Username, "file", req.File, "sql", truncateText(stmt, 500))
	}
	db, err := openSQLite(full, !req.Write)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(r.Context(), sqlTimeout)
	defer cancel()

	if kind == stmtExec {
		res, err := db.ExecContext(ctx, stmt)
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		n, _ := res.RowsAffected()
		writeJSON(w, http.StatusOK, sqlResponse{RowsAffected: &n})
		return
	}
	rows, err := db.QueryContext(ctx, stmt)
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	out := sqlResponse{Columns: cols, Rows: [][]any{}}
	for rows.Next() {
		if len(out.Rows) >= limit {
			out.Truncated = true
			break
		}
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		for i, v := range values {
			values[i] = jsonValue(v)
		}
		out.Rows = append(out.Rows, values)
	}
	if err := rows.Err(); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// jsonValue 把数据库的值换成能放进 JSON 的：二进制不是 UTF-8 的只给长度，过长的文本截断。
func jsonValue(v any) any {
	switch x := v.(type) {
	case []byte:
		if utf8.Valid(x) {
			return truncateText(string(x), sqlMaxCellBytes)
		}
		return fmt.Sprintf("<blob %d bytes>", len(x))
	case string:
		return truncateText(x, sqlMaxCellBytes)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	}
	return v
}

type stmtKind int

const (
	stmtQuery stmtKind = iota
	stmtExec
)

// checkStatement 只接受一条语句，拒绝会碰到别的文件的 ATTACH / DETACH / VACUUM；
// 只读模式下还拒绝会关掉 query_only 的 PRAGMA。返回要执行的语句和执行方式。
func checkStatement(sqlText string, write bool) (string, stmtKind, error) {
	stmt, err := singleStatement(sqlText)
	if err != nil {
		return "", 0, err
	}
	word := firstWord(stmt)
	switch word {
	case "ATTACH", "DETACH", "VACUUM":
		return "", 0, fmt.Errorf("%s is not allowed", word)
	}
	readsOnly := word == "SELECT" || word == "WITH" || word == "PRAGMA" || word == "VALUES" || word == "EXPLAIN"
	returnsRows := readsOnly || strings.Contains(strings.ToUpper(stmt), "RETURNING")
	if !write {
		if !readsOnly {
			return "", 0, fmt.Errorf("%s changes data; pass --write to allow it", word)
		}
		if word == "PRAGMA" && strings.Contains(strings.ToLower(stmt), "query_only") {
			return "", 0, errors.New("query_only cannot be changed in read-only mode")
		}
		return stmt, stmtQuery, nil
	}
	if returnsRows {
		return stmt, stmtQuery, nil
	}
	return stmt, stmtExec, nil
}

// singleStatement 去掉末尾的分号，并确认只有一条语句（引号和注释里的分号不算）。
func singleStatement(text string) (string, error) {
	s := text
	end := -1 // 第一个语句结束分号的位置
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'' || c == '"' || c == '`':
			for i++; ; i++ {
				if i >= len(s) {
					return "", errors.New("unterminated quote")
				}
				if s[i] == c {
					if i+1 < len(s) && s[i+1] == c { // 连写两个引号是转义
						i++
						continue
					}
					break
				}
			}
		case c == '[':
			j := strings.IndexByte(s[i+1:], ']')
			if j < 0 {
				return "", errors.New("unterminated [identifier]")
			}
			i += 1 + j
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				i = len(s)
			} else {
				i += j
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				i = len(s)
			} else {
				i += 2 + j + 1
			}
		case c == ';':
			if end < 0 {
				end = i
			} else if hasCode(s[end+1:]) {
				return "", errors.New("run one statement at a time")
			}
		}
	}
	if end >= 0 {
		if hasCode(s[end+1:]) {
			return "", errors.New("run one statement at a time")
		}
		s = s[:end]
	}
	s = strings.TrimSpace(s)
	if !hasCode(s) {
		return "", errors.New("the SQL is empty")
	}
	return s, nil
}

// hasCode 报告 s 里除了空白、分号和注释外还有没有内容。
func hasCode(s string) bool {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ';':
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return false
			}
			i += j
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return false
			}
			i += 2 + j + 1
		default:
			return true
		}
	}
	return false
}

// firstWord 是语句的第一个关键字（大写），跳过前面的空白和注释。
func firstWord(s string) string {
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t\r\n(")
		switch {
		case strings.HasPrefix(s, "--"):
			if j := strings.IndexByte(s, '\n'); j >= 0 {
				s = s[j:]
			} else {
				return ""
			}
		case strings.HasPrefix(s, "/*"):
			if j := strings.Index(s[2:], "*/"); j >= 0 {
				s = s[2+j+2:]
			} else {
				return ""
			}
		default:
			end := 0
			for end < len(s) && (s[end] >= 'a' && s[end] <= 'z' || s[end] >= 'A' && s[end] <= 'Z') {
				end++
			}
			return strings.ToUpper(s[:end])
		}
	}
	return ""
}
