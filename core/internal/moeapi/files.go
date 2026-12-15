package moeapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultMaxFileBytes 是单个文件的默认上限。
const DefaultMaxFileBytes = 200 << 20

var ErrTooLarge = errors.New("file is too large")

// Files 保存 App 上传的文件。内容按 SHA-256 存在 <DataDir>/moe/<app>/blobs/ 下，登记在同目录的 moe.sqlite，同一 App 内相同内容只存一份。
type Files struct {
	stores   *Stores
	maxBytes int64
	// 保护“内容是否存在 / 还有没有引用”的判断，避免并发上传相同内容时内容被删除。
	mu sync.Mutex
}

func NewFiles(stores *Stores, maxBytes int64) *Files {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFileBytes
	}
	return &Files{stores: stores, maxBytes: maxBytes}
}

type File struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mime      string `json:"mime"`
	Size      int64  `json:"size"`
	Scope     string `json:"scope"`
	CreatedAt int64  `json:"created_at"`
	UserID    int64  `json:"user_id,omitempty"` // 只在内部接口返回
	owner     int64
	sha       string
	app       string
}

// 文件放在 data/moe/<app>/blobs，不放进 App 自己的 DATA_DIR，App 进程不该碰它。
func (f *Files) dir(app string) string { return f.stores.blobDir(app) }

func (f *Files) blobPath(app, sum string) string { return filepath.Join(f.dir(app), sum[:2], sum) }

func newFileID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return "f_" + base64.RawURLEncoding.EncodeToString(b)
}

// cleanName 只保留文件名部分，去掉控制字符，限制长度。
func cleanName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "." || name == "/" || name == "" {
		name = "file"
	}
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	return name
}

// Save 从 r 读取内容并登记文件。
func (f *Files) Save(ctx context.Context, app string, owner, createdBy int64, name, contentType string, r io.Reader) (File, error) {
	db, err := f.stores.DB(app)
	if err != nil {
		return File{}, err
	}
	dir := f.dir(app)
	incoming := filepath.Join(dir, ".incoming")
	if err := os.MkdirAll(incoming, 0o700); err != nil {
		return File{}, err
	}
	tmp, err := os.CreateTemp(incoming, "upload-*")
	if err != nil {
		return File{}, err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(r, f.maxBytes+1))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return File{}, err
	}
	if n > f.maxBytes {
		return File{}, ErrTooLarge
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	name = cleanName(name)
	file := File{ID: newFileID(), Name: name, Mime: detectMime(name, contentType, tmp.Name()), Size: n,
		CreatedAt: time.Now().UnixMilli(), owner: owner, sha: sum, app: app}
	blob := f.blobPath(app, sum)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := os.Stat(blob); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(blob), 0o700); err != nil {
			return File{}, err
		}
		if err := os.Rename(tmp.Name(), blob); err != nil {
			return File{}, err
		}
	}
	var creator any
	if createdBy > 0 {
		creator = createdBy
	}
	_, err = db.ExecContext(ctx, `INSERT INTO files(id, owner_id, name, mime, size, sha256, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		file.ID, owner, file.Name, file.Mime, file.Size, sum, creator, file.CreatedAt)
	return file, err
}

func detectMime(name, declared, path string) string {
	if declared != "" && declared != "application/octet-stream" {
		if mt, _, err := mime.ParseMediaType(declared); err == nil {
			return mt
		}
	}
	if byExt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); byExt != "" {
		if mt, _, err := mime.ParseMediaType(byExt); err == nil {
			return mt
		}
	}
	if fh, err := os.Open(path); err == nil {
		defer fh.Close()
		head := make([]byte, 512)
		n, _ := fh.Read(head)
		mt, _, _ := mime.ParseMediaType(http.DetectContentType(head[:n]))
		return mt
	}
	return "application/octet-stream"
}

func (f *Files) Get(ctx context.Context, app, id string) (File, error) {
	file := File{ID: id, app: app}
	db, err := f.stores.DB(app)
	if err != nil {
		return file, err
	}
	err = db.QueryRowContext(ctx, `SELECT owner_id, name, mime, size, sha256, created_at FROM files WHERE id = ?`, id).
		Scan(&file.owner, &file.Name, &file.Mime, &file.Size, &file.sha, &file.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return file, ErrNotFound
	}
	return file, err
}

// Open 打开文件内容。
func (f *Files) Open(file File) (*os.File, error) { return os.Open(f.blobPath(file.app, file.sha)) }

// Delete 删除登记，没有其他登记引用同一内容时删除内容。
func (f *Files) Delete(ctx context.Context, file File) error {
	db, err := f.stores.DB(file.app)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, file.ID); err != nil {
		return err
	}
	var refs int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE sha256 = ?`, file.sha).Scan(&refs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if refs == 0 {
		os.Remove(f.blobPath(file.app, file.sha))
	}
	return nil
}

// List 按创建时间倒序列出，cursor 是上一页最后一个文件的 ID。
func (f *Files) List(ctx context.Context, app string, owner int64, cursor string, limit int) ([]File, string, error) {
	if limit <= 0 || limit > maxListLimit {
		limit = 100
	}
	db, err := f.stores.DB(app)
	if err != nil {
		return nil, "", err
	}
	query := `SELECT id, name, mime, size, created_at FROM files WHERE owner_id = ?`
	args := []any{owner}
	if cursor != "" {
		query += ` AND (created_at, id) < (SELECT created_at, id FROM files WHERE id = ?)`
		args = append(args, cursor)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	list := []File{}
	for rows.Next() {
		var file File
		if err := rows.Scan(&file.ID, &file.Name, &file.Mime, &file.Size, &file.CreatedAt); err != nil {
			return nil, "", err
		}
		list = append(list, file)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(list) > limit {
		list = list[:limit]
		next = list[limit-1].ID
	}
	return list, next, nil
}
