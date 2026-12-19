// Package store 是 core 自己的 SQLite（data/core.sqlite）。
//
// 表结构用按顺序编号的迁移维护，启动时执行未执行过的部分。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// migrations 只能追加，不能修改已有条目。
var migrations = []string{
	// 0001：App 端口。端口归数据库所有，不写在 moe.yaml 里。
	`CREATE TABLE app_ports (
		app_id     TEXT PRIMARY KEY,
		port       INTEGER NOT NULL UNIQUE CHECK (port BETWEEN 1 AND 65535),
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	)`,
	// 0002：账号与登录。时区属于用户，也放在这里，moe-services 通过 core 读取。
	`CREATE TABLE users (
		id            INTEGER PRIMARY KEY,
		username      TEXT NOT NULL UNIQUE,
		password_hash TEXT NOT NULL,
		is_admin      INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
		timezone      TEXT NOT NULL DEFAULT 'UTC',
		created_at    INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		token_hash   TEXT PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at   INTEGER NOT NULL,
		expires_at   INTEGER NOT NULL,
		last_seen_at INTEGER NOT NULL,
		user_agent   TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX sessions_user ON sessions(user_id);
	CREATE TABLE tokens (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash   TEXT NOT NULL UNIQUE,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		app_id       TEXT NOT NULL,
		device_name  TEXT NOT NULL DEFAULT '',
		created_at   INTEGER NOT NULL,
		expires_at   INTEGER NOT NULL,
		last_used_at INTEGER
	);
	CREATE INDEX tokens_user ON tokens(user_id);
	CREATE TABLE auth_codes (
		code_hash    TEXT PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		app_id       TEXT NOT NULL,
		callback_url TEXT NOT NULL,
		expires_at   INTEGER NOT NULL
	);
	CREATE TABLE account_codes (
		code_hash  TEXT PRIMARY KEY,
		created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE TABLE app_access (
		app_id     TEXT PRIMARY KEY,
		access     TEXT NOT NULL CHECK (access IN ('public', 'login', 'private')),
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE app_members (
		app_id     TEXT NOT NULL,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (app_id, user_id)
	)`,
	// 0003：曾经是 kv 和 files 表，现在每个 App 一个库（moeapi.Stores），旧库启动时由 MigrateLegacy 搬走并删表。
	`SELECT 1`,
	// 0004：App 域名的会话挂在平台会话下面（parent_hash），平台会话删除时一起删除。
	// 授权码记录签发它的平台会话，用来建立 App 会话。
	`ALTER TABLE sessions ADD COLUMN app_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE sessions ADD COLUMN parent_hash TEXT;
	CREATE INDEX sessions_parent ON sessions(parent_hash);
	ALTER TABLE auth_codes ADD COLUMN session_hash TEXT`,
	// 0005：定时任务。source = manifest（moe.yaml，部署时协调）或 app（App 通过内部接口创建）。
	// 周期任务有 schedule + tz；一次性任务有 run_at。时间都是 Unix 毫秒。
	`CREATE TABLE crons (
		id          INTEGER PRIMARY KEY,
		app_id      TEXT NOT NULL,
		source      TEXT NOT NULL CHECK (source IN ('manifest', 'app')),
		key         TEXT NOT NULL,
		schedule    TEXT NOT NULL DEFAULT '',
		tz          TEXT NOT NULL DEFAULT '',
		run_at      INTEGER,
		path        TEXT NOT NULL,
		payload     TEXT,
		enabled     INTEGER NOT NULL DEFAULT 1,
		failures    INTEGER NOT NULL DEFAULT 0,
		next_run_at INTEGER,
		last_run_at INTEGER,
		last_status TEXT NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		UNIQUE (app_id, source, key)
	);
	CREATE INDEX crons_due ON crons(enabled, next_run_at)`,
	// 0006：部署记录。日志在 data/logs/deploys/。
	`CREATE TABLE deploys (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		app_id      TEXT NOT NULL,
		source      TEXT NOT NULL CHECK (source IN ('git', 'upload', 'pull')),
		repo        TEXT NOT NULL DEFAULT '',
		branch      TEXT NOT NULL DEFAULT '',
		commit_hash TEXT NOT NULL DEFAULT '',
		status      TEXT NOT NULL CHECK (status IN ('running', 'success', 'failed')),
		error       TEXT NOT NULL DEFAULT '',
		user_id     INTEGER NOT NULL,
		created_at  INTEGER NOT NULL,
		finished_at INTEGER
	);
	CREATE INDEX deploys_app ON deploys(app_id, id)`,
	// 0007：命令行的设备码登录。确认后 user_id 非空，领走 token 时删除。
	`CREATE TABLE device_codes (
		device_hash TEXT PRIMARY KEY,
		user_code   TEXT NOT NULL UNIQUE,
		name        TEXT NOT NULL DEFAULT '',
		user_id     INTEGER REFERENCES users(id) ON DELETE CASCADE,
		created_at  INTEGER NOT NULL,
		expires_at  INTEGER NOT NULL
	)`,
	// 0008：被禁用的 App（没有记录 = 启用）。
	`CREATE TABLE app_disabled (
		app_id      TEXT PRIMARY KEY,
		disabled_at INTEGER NOT NULL
	)`,
	// 0009：App 的 owner（一个 App 一个）。没有记录 = 平台的 App，只有管理员能管。
	`CREATE TABLE app_owners (
		app_id     TEXT PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX app_owners_user ON app_owners(user_id)`,
	// 0010：App 的环境变量（moe env）。值可能是密钥，只在启动进程时读出，接口不返回。
	`CREATE TABLE app_env (
		app_id     TEXT NOT NULL,
		name       TEXT NOT NULL,
		value      TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (app_id, name)
	)`,
	// 0011: personal launcher pins are separate from deployment permissions.
	`CREATE TABLE workbench_pins(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, app_id TEXT NOT NULL, PRIMARY KEY(user_id,app_id))`,
}

type Store struct {
	db *sql.DB
}

var ErrNotFound = errors.New("not found")

// Open 打开数据库并执行迁移。
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 同一时间只有一个写者；一个连接最简单，也避免 database is locked。
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// DB 给同属 core 的其他包（auth 等）直接执行 SQL。
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	if current > len(migrations) {
		return fmt.Errorf("core.sqlite is at version %d, newer than this binary (%d)", current, len(migrations))
	}
	for version := current + 1; version <= len(migrations); version++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, migrations[version-1]); err != nil {
			tx.Rollback()
			return fmt.Errorf("core migration %d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, version, time.Now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Ports 返回所有已分配的端口，键是 App ID。
func (s *Store) Ports(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app_id, port FROM app_ports`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]int{}
	for rows.Next() {
		var id string
		var port int
		if err := rows.Scan(&id, &port); err != nil {
			return nil, err
		}
		result[id] = port
	}
	return result, rows.Err()
}

// Port 返回 App 的端口，没有分配时返回 ErrNotFound。
func (s *Store) Port(ctx context.Context, appID string) (int, error) {
	var port int
	err := s.db.QueryRowContext(ctx, `SELECT port FROM app_ports WHERE app_id = ?`, appID).Scan(&port)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return port, err
}

// ErrPortTaken 表示端口已分配给另一个 App。
type ErrPortTaken struct{ Owner string }

func (e ErrPortTaken) Error() string { return fmt.Sprintf("port is assigned to %s", e.Owner) }

// SetPort 设置或修改 App 的端口。端口被其他 App 占用时返回 ErrPortTaken。
func (s *Store) SetPort(ctx context.Context, appID string, port int) error {
	var owner string
	err := s.db.QueryRowContext(ctx, `SELECT app_id FROM app_ports WHERE port = ?`, port).Scan(&owner)
	switch {
	case err == nil && owner != appID:
		return ErrPortTaken{Owner: owner}
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return err
	}
	now := time.Now().Unix()
	_, err = s.db.ExecContext(ctx, `INSERT INTO app_ports(app_id, port, created_at, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(app_id) DO UPDATE SET port = excluded.port, updated_at = excluded.updated_at`,
		appID, port, now, now)
	return err
}

// DeletePort 释放 App 的端口。
func (s *Store) DeletePort(ctx context.Context, appID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM app_ports WHERE app_id = ?`, appID)
	return err
}

// DisabledApps 返回被禁用的 App。
func (s *Store) DisabledApps(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app_id FROM app_disabled`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	disabled := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		disabled[id] = true
	}
	return disabled, rows.Err()
}

// SetAppEnabled 启用或禁用 App。
func (s *Store) SetAppEnabled(ctx context.Context, appID string, enabled bool) error {
	var err error
	if enabled {
		_, err = s.db.ExecContext(ctx, `DELETE FROM app_disabled WHERE app_id = ?`, appID)
	} else {
		_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO app_disabled(app_id, disabled_at) VALUES (?, ?)`, appID, time.Now().Unix())
	}
	return err
}

// MaxAppEnv 是一个 App 最多能设置的环境变量个数；值最长 16 KiB。
const (
	MaxAppEnv      = 64
	MaxAppEnvValue = 16 << 10
)

// AppEnv 返回 App 的全部环境变量（启动进程时用）。
func (s *Store) AppEnv(ctx context.Context, appID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, value FROM app_env WHERE app_id = ?`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	env := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		env[name] = value
	}
	return env, rows.Err()
}

// AppEnvNames 返回环境变量名和最后修改时间（Unix 秒），按名字排序；不返回值。
func (s *Store) AppEnvNames(ctx context.Context, appID string) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, updated_at FROM app_env WHERE app_id = ?`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]int64{}
	for rows.Next() {
		var name string
		var at int64
		if err := rows.Scan(&name, &at); err != nil {
			return nil, err
		}
		names[name] = at
	}
	return names, rows.Err()
}

// SetAppEnv 设置一个环境变量；超过个数上限时返回错误。
func (s *Store) SetAppEnv(ctx context.Context, appID, name, value string) error {
	var exists, count int
	s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_env WHERE app_id = ? AND name = ?`, appID, name).Scan(&exists)
	s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_env WHERE app_id = ?`, appID).Scan(&count)
	if exists == 0 && count >= MaxAppEnv {
		return fmt.Errorf("at most %d environment variables per app", MaxAppEnv)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_env(app_id, name, value, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(app_id, name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, appID, name, value, time.Now().Unix())
	return err
}

// DeleteAppEnv 删除一个环境变量；name 为空表示删除 App 的全部（App 被删除时）。返回是否删掉了东西。
func (s *Store) DeleteAppEnv(ctx context.Context, appID, name string) (bool, error) {
	var res sql.Result
	var err error
	if name == "" {
		res, err = s.db.ExecContext(ctx, `DELETE FROM app_env WHERE app_id = ?`, appID)
	} else {
		res, err = s.db.ExecContext(ctx, `DELETE FROM app_env WHERE app_id = ? AND name = ?`, appID, name)
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
