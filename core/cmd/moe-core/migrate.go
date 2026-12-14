package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"moengine/core/internal/auth"
)

var legacyHexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// migrateUsers 从旧引擎的 engine.db 导入全部用户：保留 ID（App 数据按用户 ID 归属）、用户名、创建时间和时区；
// 管理员取 config.json 的 admin_user_ids。旧 SHA-256 哈希套一层 scrypt，明文密码直接转成 scrypt。
// 只在 core.sqlite 还没有用户时执行。
func migrateUsers(ctx context.Context, c *config, a *auth.Service, enginePath string) error {
	var cfg struct {
		AdminUserIDs []int64 `json:"admin_user_ids"`
	}
	if data, err := os.ReadFile(filepath.Join(c.root, "config.json")); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("config.json: %w", err)
		}
	}
	if len(cfg.AdminUserIDs) == 0 {
		return errors.New("config.json has no admin_user_ids")
	}
	if _, err := os.Stat(enginePath); err != nil {
		return err
	}
	old, err := sql.Open("sqlite", "file:"+enginePath+"?mode=ro")
	if err != nil {
		return err
	}
	defer old.Close()

	type user struct {
		id         int64
		name, hash string
		created    int64
		tz         string
	}
	rows, err := old.QueryContext(ctx, `SELECT u.id, u.username, u.password_hash, u.created_at, COALESCE(s.timezone, 'UTC')
		FROM users u LEFT JOIN user_settings s ON s.user_id = u.id ORDER BY u.id`)
	if err != nil {
		return err
	}
	var users []user
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.id, &u.name, &u.hash, &u.created, &u.tz); err != nil {
			rows.Close()
			return err
		}
		users = append(users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	db := a.DB()
	var existing int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return fmt.Errorf("core.sqlite already has %d users; migrate into a fresh data directory", existing)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	counts := map[string]int{}
	for _, u := range users {
		var hash string
		switch {
		case legacyHexHash.MatchString(u.hash):
			hash, err = auth.WrapLegacyHash(u.hash)
			counts["sha256 wrapped"]++
		case u.hash != "":
			hash, err = auth.HashPassword(u.hash) // 旧数据里的明文密码
			counts["plaintext rehashed"]++
		default:
			hash = "!" // 不可登录，需要用 account-code 重设
			counts["no password"]++
		}
		if err != nil {
			return err
		}
		admin := 0
		if slices.Contains(cfg.AdminUserIDs, u.id) {
			admin = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(id, username, password_hash, is_admin, timezone, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			u.id, u.name, hash, admin, u.tz, u.created); err != nil {
			return fmt.Errorf("user %d: %w", u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	var admins []string
	for _, u := range users {
		if slices.Contains(cfg.AdminUserIDs, u.id) {
			admins = append(admins, u.name)
		}
	}
	fmt.Printf("imported %d users %v; admins: %v\n", len(users), counts, admins)
	return nil
}

// migrateKV 把旧引擎 records 表里某个 App 的 kv 记录导入 /_moe/v1 KV：
// user:<id> 空间进入该用户的 user 作用域，其他空间（如 GuGu 的 paste 空间）进入 app 作用域。key 保持不变。
func migrateKV(ctx context.Context, a *auth.Service, enginePath, appID string) error {
	if _, err := os.Stat(enginePath); err != nil {
		return err
	}
	old, err := sql.Open("sqlite", "file:"+enginePath+"?mode=ro")
	if err != nil {
		return err
	}
	defer old.Close()
	rows, err := old.QueryContext(ctx, `SELECT space_id, collection, record_key, value_json, synced_at FROM records
		WHERE app_id = ? AND namespace = 'kv' AND deleted_at IS NULL AND value_json IS NOT NULL ORDER BY server_seq`, appID)
	if err != nil {
		return err
	}
	defer rows.Close()
	tx, err := a.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM kv WHERE app_id = ?`, appID).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return fmt.Errorf("%s already has %d KV entries", appID, existing)
	}
	counts := map[string]int{}
	collections := map[string]bool{}
	for rows.Next() {
		var space, collection, key, value string
		var synced int64
		if err := rows.Scan(&space, &collection, &key, &value, &synced); err != nil {
			return err
		}
		collections[collection] = true
		var owner int64
		scope := "app"
		if rest, ok := strings.CutPrefix(space, "user:"); ok {
			if owner, err = strconv.ParseInt(rest, 10, 64); err != nil {
				return fmt.Errorf("space %q: %w", space, err)
			}
			scope = "user " + rest
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO kv(app_id, owner_id, key, value, version, updated_at) VALUES (?, ?, ?, ?, 1, ?)`,
			appID, owner, key, value, synced*1000); err != nil {
			return fmt.Errorf("%s/%s: %w", space, key, err)
		}
		counts[scope]++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(collections) > 1 {
		return fmt.Errorf("%s has several collections %v; keys could collide", appID, collections)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("%s: imported %v\n", appID, counts)
	return nil
}
