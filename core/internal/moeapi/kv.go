package moeapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"
)

const (
	MaxValueBytes = 1 << 20
	maxKeyBytes   = 512
	maxListLimit  = 1000
)

var (
	ErrNotFound        = errors.New("not found")
	ErrVersionMismatch = errors.New("version mismatch")
)

// KV 是按 (App, 作用域主人) 隔离的键值存储。值是任意 JSON。
type KV struct{ db *sql.DB }

func NewKV(db *sql.DB) *KV { return &KV{db: db} }

type Entry struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value,omitempty"`
	Version   int64           `json:"version"`
	UpdatedAt int64           `json:"updated_at"`
}

func validKey(key string) bool {
	if key == "" || len(key) > maxKeyBytes || !utf8.ValidString(key) {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func (k *KV) Get(ctx context.Context, app string, owner int64, key string) (Entry, error) {
	e := Entry{Key: key}
	var value string
	err := k.db.QueryRowContext(ctx, `SELECT value, version, updated_at FROM kv WHERE app_id = ? AND owner_id = ? AND key = ?`,
		app, owner, key).Scan(&value, &e.Version, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	e.Value = json.RawMessage(value)
	return e, err
}

// Put 写入值。ifVersion > 0 时只在当前版本相同时写入；ifVersion == -1 表示只在不存在时写入。
func (k *KV) Put(ctx context.Context, app string, owner int64, key string, value json.RawMessage, ifVersion int64) (Entry, error) {
	now := time.Now().UnixMilli()
	tx, err := k.db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRowContext(ctx, `SELECT version FROM kv WHERE app_id = ? AND owner_id = ? AND key = ?`, app, owner, key).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Entry{}, err
	}
	if (ifVersion > 0 && ifVersion != current) || (ifVersion == -1 && current != 0) {
		return Entry{Key: key, Version: current}, ErrVersionMismatch
	}
	e := Entry{Key: key, Version: current + 1, UpdatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO kv(app_id, owner_id, key, value, version, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(app_id, owner_id, key) DO UPDATE SET value = excluded.value, version = excluded.version, updated_at = excluded.updated_at`,
		app, owner, key, string(value), e.Version, now)
	if err != nil {
		return Entry{}, err
	}
	return e, tx.Commit()
}

func (k *KV) Delete(ctx context.Context, app string, owner int64, key string, ifVersion int64) error {
	query := `DELETE FROM kv WHERE app_id = ? AND owner_id = ? AND key = ?`
	args := []any{app, owner, key}
	if ifVersion > 0 {
		query += ` AND version = ?`
		args = append(args, ifVersion)
	}
	res, err := k.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if ifVersion > 0 {
			if _, err := k.Get(ctx, app, owner, key); err == nil {
				return ErrVersionMismatch
			}
		}
		return ErrNotFound
	}
	return nil
}

// List 按 key 排序列出，cursor 是上一页最后一个 key。
func (k *KV) List(ctx context.Context, app string, owner int64, prefix, cursor string, limit int, values bool) ([]Entry, string, error) {
	if limit <= 0 || limit > maxListLimit {
		limit = 100
	}
	cols := `key, version, updated_at`
	if values {
		cols += `, value`
	}
	query := `SELECT ` + cols + ` FROM kv WHERE app_id = ? AND owner_id = ? AND key > ?`
	args := []any{app, owner, cursor}
	if prefix != "" {
		// 前缀范围：[prefix, prefix + U+10FFFF)，避免 LIKE 的转义问题。
		query += ` AND key >= ? AND key < ?`
		args = append(args, prefix, prefix+"\U0010FFFF")
	}
	query += ` ORDER BY key LIMIT ?`
	args = append(args, limit+1)
	rows, err := k.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	list := []Entry{}
	for rows.Next() {
		var e Entry
		var value string
		dest := []any{&e.Key, &e.Version, &e.UpdatedAt}
		if values {
			dest = append(dest, &value)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, "", err
		}
		if values {
			e.Value = json.RawMessage(value)
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(list) > limit {
		list = list[:limit]
		next = list[limit-1].Key
	}
	return list, next, nil
}
