package notify

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

// openDB 打开通知数据库并建表。它和 core.sqlite 分开，高频的投递和轮询不占 core 的写锁。
func openDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// 只用一个连接。因此遍历查询结果、或处在事务里时，不能再通过 db 发起另一个查询。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// row 是一行查询结果，列名到值（int64、string 或 nil）。接口直接把整行返回给控制台。
type row map[string]any

func (r row) str(key string) string {
	s, _ := r[key].(string)
	return s
}

func (r row) int(key string) int64 {
	n, _ := r[key].(int64)
	return n
}

func query(ctx context.Context, q querier, stmt string, args ...any) ([]row, error) {
	rows, err := q.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := []row{}
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		item := row{}
		for i, name := range columns {
			item[name] = values[i]
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// queryOne 返回第一行，没有时返回 nil。
func queryOne(ctx context.Context, q querier, stmt string, args ...any) (row, error) {
	rows, err := query(ctx, q, stmt, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func exec(ctx context.Context, q querier, stmt string, args ...any) (int64, error) {
	res, err := q.ExecContext(ctx, stmt, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// tx 在一个 BEGIN IMMEDIATE 事务里执行 fn。
func (s *Service) tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// newID 返回带前缀的随机 ID（格式与旧实现的 token_urlsafe 相同）。
func newID(prefix string, size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}
