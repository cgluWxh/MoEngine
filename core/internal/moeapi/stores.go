package moeapi

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// 每个 App 的 KV 和文件元数据放在 <DataDir>/moe/<app>/moe.sqlite，文件内容放在同目录的 blobs/。
// 这个目录归 core 管，不在 App 的 DATA_DIR 里，App 进程不应该直接读写它。
//
// 库在第一次用到时才打开，空闲一段时间后连接自动关闭，所以 App 再多也不会同时占着很多连接。

var appIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// 按 PRAGMA user_version 依次执行。
var appMigrations = []string{
	`CREATE TABLE kv (
		owner_id   INTEGER NOT NULL,
		key        TEXT NOT NULL,
		value      TEXT NOT NULL,
		version    INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (owner_id, key)
	);
	CREATE TABLE files (
		id         TEXT PRIMARY KEY,
		owner_id   INTEGER NOT NULL,
		name       TEXT NOT NULL,
		mime       TEXT NOT NULL,
		size       INTEGER NOT NULL,
		sha256     TEXT NOT NULL,
		created_by INTEGER,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX files_owner ON files(owner_id, created_at);
	CREATE INDEX files_blob ON files(sha256)`,
}

const idleConnTimeout = 5 * time.Minute

type Stores struct {
	events broker
	root   string
	mu     sync.Mutex
	dbs    map[string]*sql.DB
}

func NewStores(dataDir string) *Stores {
	return &Stores{root: filepath.Join(dataDir, "moe"), dbs: map[string]*sql.DB{}}
}

// Dir 是 App 在 core 这边的数据目录。
func (s *Stores) Dir(app string) string { return filepath.Join(s.root, app) }

func (s *Stores) blobDir(app string) string { return filepath.Join(s.Dir(app), "blobs") }

// DB 返回 App 的库，必要时创建并迁移。
func (s *Stores) DB(app string) (*sql.DB, error) {
	if !appIDPattern.MatchString(app) {
		return nil, fmt.Errorf("invalid app id %q", app)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if db, ok := s.dbs[app]; ok {
		return db, nil
	}
	if err := os.MkdirAll(s.Dir(app), 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.Join(s.Dir(app), "moe.sqlite") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(idleConnTimeout)
	if err := migrateApp(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("app %s: %w", app, err)
	}
	s.dbs[app] = db
	return db, nil
}

func migrateApp(db *sql.DB) error {
	ctx := context.Background()
	var current int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&current); err != nil {
		return err
	}
	if current > len(appMigrations) {
		return fmt.Errorf("moe.sqlite is at version %d, newer than this binary (%d)", current, len(appMigrations))
	}
	for version := current + 1; version <= len(appMigrations); version++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, appMigrations[version-1]); err != nil {
			tx.Rollback()
			return err
		}
		// PRAGMA 不能用参数，version 是内部数字。
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Drop 关闭并删除 App 的 KV、文件库和文件内容（App 被删除时）。
func (s *Stores) Drop(app string) error {
	if !appIDPattern.MatchString(app) {
		return fmt.Errorf("invalid app id %q", app)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if db, ok := s.dbs[app]; ok {
		db.Close()
		delete(s.dbs, app)
	}
	return os.RemoveAll(s.Dir(app))
}

func (s *Stores) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for app, db := range s.dbs {
		errs = append(errs, db.Close())
		delete(s.dbs, app)
	}
	return errors.Join(errs...)
}

// MigrateLegacy 把旧版放在 core.sqlite 里的 kv、files 表搬到各 App 的库，成功后删除旧表；
// 旧的文件目录 <DataDir>/files/<app> 改名为 moe/<app>/blobs。已经搬过（没有旧表）时什么也不做。
func (s *Stores) MigrateLegacy(ctx context.Context, core *sql.DB, dataDir string) error {
	var legacy int
	if err := core.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('kv', 'files')`).Scan(&legacy); err != nil {
		return err
	}
	if legacy == 0 {
		return nil
	}
	apps := map[string]bool{}
	for _, table := range []string{"kv", "files"} {
		rows, err := core.QueryContext(ctx, `SELECT DISTINCT app_id FROM `+table)
		if err != nil {
			// 只有一张旧表时另一张不存在。
			continue
		}
		for rows.Next() {
			var app string
			if err := rows.Scan(&app); err != nil {
				rows.Close()
				return err
			}
			apps[app] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	for app := range apps {
		if err := s.copyLegacyApp(ctx, core, app); err != nil {
			return fmt.Errorf("migrate kv/files of %s: %w", app, err)
		}
		old := filepath.Join(dataDir, "files", app)
		if _, err := os.Stat(old); err == nil {
			if _, err := os.Stat(s.blobDir(app)); err == nil {
				return fmt.Errorf("both %s and %s exist", old, s.blobDir(app))
			}
			if err := os.Rename(old, s.blobDir(app)); err != nil {
				return err
			}
		}
	}
	os.Remove(filepath.Join(dataDir, "files")) // 空了才会删掉
	for _, table := range []string{"kv", "files"} {
		if _, err := core.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return err
		}
	}
	return nil
}

func (s *Stores) copyLegacyApp(ctx context.Context, core *sql.DB, app string) error {
	db, err := s.DB(app)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var wantKV, wantFiles int
	copyRows := func(table, columns string, count *int) error {
		rows, err := core.QueryContext(ctx, `SELECT `+columns+` FROM `+table+` WHERE app_id = ?`, app)
		if err != nil {
			return nil // 旧表不存在
		}
		defer rows.Close()
		n := len(splitColumns(columns))
		for rows.Next() {
			values := make([]any, n)
			ptrs := make([]any, n)
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO `+table+`(`+columns+`) VALUES (`+placeholders(n)+`)`, values...); err != nil {
				return err
			}
			*count++
		}
		return rows.Err()
	}
	if err := copyRows("kv", "owner_id, key, value, version, updated_at", &wantKV); err != nil {
		return err
	}
	if err := copyRows("files", "id, owner_id, name, mime, size, sha256, created_by, created_at", &wantFiles); err != nil {
		return err
	}
	var gotKV, gotFiles int
	if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM kv), (SELECT COUNT(*) FROM files)`).Scan(&gotKV, &gotFiles); err != nil {
		return err
	}
	if gotKV < wantKV || gotFiles < wantFiles {
		return fmt.Errorf("row count mismatch: kv %d/%d, files %d/%d", gotKV, wantKV, gotFiles, wantFiles)
	}
	return tx.Commit()
}

func splitColumns(columns string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(columns); i++ {
		if i == len(columns) || columns[i] == ',' {
			out = append(out, columns[start:i])
			start = i + 1
		}
	}
	return out
}

func placeholders(n int) string {
	b := make([]byte, 0, n*3)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}
