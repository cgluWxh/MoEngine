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
	// values=1 的列举一页最多返回这么多字节的值，超过就提前结束并给出 next_cursor。
	maxListBytes = 8 << 20
)

var (
	ErrNotFound        = errors.New("not found")
	ErrVersionMismatch = errors.New("version mismatch")
)

// KV 是按 (App, 作用域主人) 隔离的键值存储，每个 App 一个库（见 Stores）。值是任意 JSON。
type KV struct{ stores *Stores }

func NewKV(stores *Stores) *KV { return &KV{stores: stores} }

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
	db, err := k.stores.DB(app)
	if err != nil {
		return e, err
	}
	var value string
	err = db.QueryRowContext(ctx, `SELECT value, version, updated_at FROM kv WHERE owner_id = ? AND key = ?`,
		owner, key).Scan(&value, &e.Version, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	e.Value = json.RawMessage(value)
	return e, err
}

// Put 写入值。ifVersion > 0 时只在当前版本相同时写入；ifVersion == -1 表示只在不存在时写入。
func (k *KV) Put(ctx context.Context, app string, owner int64, key string, value json.RawMessage, ifVersion int64) (Entry, error) {
	now := time.Now().UnixMilli()
	db, err := k.stores.DB(app)
	if err != nil {
		return Entry{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRowContext(ctx, `SELECT version FROM kv WHERE owner_id = ? AND key = ?`, owner, key).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Entry{}, err
	}
	if (ifVersion > 0 && ifVersion != current) || (ifVersion == -1 && current != 0) {
		return Entry{Key: key, Version: current}, ErrVersionMismatch
	}
	e := Entry{Key: key, Version: current + 1, UpdatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO kv(owner_id, key, value, version, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(owner_id, key) DO UPDATE SET value = excluded.value, version = excluded.version, updated_at = excluded.updated_at`,
		owner, key, string(value), e.Version, now)
	if err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	k.stores.events.publish(app, owner, change{Type: "kv", Key: key, Op: "put"})
	return e, nil
}

func (k *KV) Delete(ctx context.Context, app string, owner int64, key string, ifVersion int64) error {
	db, err := k.stores.DB(app)
	if err != nil {
		return err
	}
	query := `DELETE FROM kv WHERE owner_id = ? AND key = ?`
	args := []any{owner, key}
	if ifVersion > 0 {
		query += ` AND version = ?`
		args = append(args, ifVersion)
	}
	res, err := db.ExecContext(ctx, query, args...)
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
	k.stores.events.publish(app, owner, change{Type: "kv", Key: key, Op: "delete"})
	return nil
}

// List 按 key 排序列出，cursor 是上一页最后一个 key。
func (k *KV) List(ctx context.Context, app string, owner int64, prefix, cursor string, limit int, values bool) ([]Entry, string, error) {
	return k.ListAfter(ctx, app, owner, prefix, cursor, limit, values, 0)
}

// ListAfter keeps key pagination; updatedAfter is an exclusive Unix millisecond cutoff.
func (k *KV) ListAfter(ctx context.Context, app string, owner int64, prefix, cursor string, limit int, values bool, updatedAfter int64) ([]Entry, string, error) {
	if limit <= 0 || limit > maxListLimit {
		limit = 100
	}
	db, err := k.stores.DB(app)
	if err != nil {
		return nil, "", err
	}
	cols := `key, version, updated_at`
	if values {
		cols += `, value`
	}
	query := `SELECT ` + cols + ` FROM kv WHERE owner_id = ? AND key > ?`
	args := []any{owner, cursor}
	if updatedAfter > 0 {
		query += ` AND updated_at > ?`
		args = append(args, updatedAfter)
	}
	if prefix != "" {
		// 前缀范围：[prefix, prefix + U+10FFFF)，避免 LIKE 的转义问题。
		query += ` AND key >= ? AND key < ?`
		args = append(args, prefix, prefix+"\U0010FFFF")
	}
	query += ` ORDER BY key LIMIT ?`
	args = append(args, limit+1)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	list := []Entry{}
	more, total := false, 0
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
		if len(list) == limit || (values && len(list) > 0 && total+len(value) > maxListBytes) {
			more = true
			break
		}
		if values {
			e.Value = json.RawMessage(value)
			total += len(value)
		}
		list = append(list, e)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if more {
		next = list[len(list)-1].Key
	}
	return list, next, nil
}
