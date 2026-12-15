// Package access 保存数据库负责的访问设置（moe.yaml 没写 access 时）和 App 成员，并计算请求者的角色。
package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"moengine/core/internal/auth"
	"moengine/core/internal/manifest"
)

type Role string

const (
	RoleOwner  Role = "owner"  // 平台管理员，或这个 App 的 owner
	RoleMember Role = "member" // App 成员
	RoleUser   Role = "user"   // 已登录的其他用户
	RoleGuest  Role = "guest"  // 未登录
)

// DefaultAccess 是 moe.yaml 和数据库都没有设置时的访问模式。
const DefaultAccess = manifest.AccessPrivate

var ErrManifestOwned = errors.New("access is set in moe.yaml; change it there and redeploy")

type Store struct{ db *sql.DB }

// Owner 返回 App 的 owner 的用户 ID；没有 owner（平台的 App）时为 0。
func (s *Store) Owner(ctx context.Context, appID string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id FROM app_owners WHERE app_id = ?`, appID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// Owners 返回所有 App 的 owner（App ID → 用户 ID）。
func (s *Store) Owners(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app_id, user_id FROM app_owners`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[string]int64{}
	for rows.Next() {
		var id string
		var user int64
		if err := rows.Scan(&id, &user); err != nil {
			return nil, err
		}
		owners[id] = user
	}
	return owners, rows.Err()
}

// Claim 把还没有 owner 的 App 记在用户名下。已经有 owner（不管是谁）时返回 false。
func (s *Store) Claim(ctx context.Context, appID string, userID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO app_owners(app_id, user_id, created_at) VALUES (?, ?, ?)`, appID, userID, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SetOwner 修改 owner；userID 为 0 表示改成平台的 App（没有 owner）。
func (s *Store) SetOwner(ctx context.Context, appID string, userID int64) error {
	if userID == 0 {
		_, err := s.db.ExecContext(ctx, `DELETE FROM app_owners WHERE app_id = ?`, appID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_owners(app_id, user_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT(app_id) DO UPDATE SET user_id = excluded.user_id`, appID, userID, time.Now().Unix())
	return err
}

// DeleteApp 删除 App 在这里的全部记录：访问设置、成员、owner。
func (s *Store) DeleteApp(ctx context.Context, appID string) error {
	for _, table := range []string{"app_access", "app_members", "app_owners"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE app_id = ?`, appID); err != nil {
			return err
		}
	}
	return nil
}

func New(db *sql.DB) *Store { return &Store{db: db} }

// Effective 返回 App 生效的访问模式和它的来源（manifest 或 database）。
func (s *Store) Effective(ctx context.Context, appID string, mf *manifest.Manifest) (manifest.Access, string, error) {
	if mf != nil && mf.Access != "" {
		return mf.Access, "manifest", nil
	}
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT access FROM app_access WHERE app_id = ?`, appID).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAccess, "default", nil
	}
	if err != nil {
		return "", "", err
	}
	return manifest.Access(value), "database", nil
}

// Set 修改数据库里的访问模式。moe.yaml 写了 access 时拒绝。
func (s *Store) Set(ctx context.Context, appID string, mf *manifest.Manifest, value manifest.Access) error {
	if mf != nil && mf.Access != "" {
		return ErrManifestOwned
	}
	switch value {
	case manifest.AccessPublic, manifest.AccessLogin, manifest.AccessPrivate:
	default:
		return fmt.Errorf("access must be public, login or private")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO app_access(app_id, access, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(app_id) DO UPDATE SET access = excluded.access, updated_at = excluded.updated_at`, appID, string(value), time.Now().Unix())
	return err
}

func (s *Store) IsMember(ctx context.Context, appID string, userID int64) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM app_members WHERE app_id = ? AND user_id = ?`, appID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

type Member struct {
	UserID   int64  `json:"user_id"`
	Username string `json:"username"`
}

func (s *Store) Members(ctx context.Context, appID string) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.id, u.username FROM app_members m JOIN users u ON u.id = m.user_id WHERE m.app_id = ? ORDER BY u.username`, appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.UserID, &m.Username); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

func (s *Store) AddMember(ctx context.Context, appID string, userID int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO app_members(app_id, user_id, created_at) VALUES (?, ?, ?)`, appID, userID, time.Now().Unix())
	return err
}

func (s *Store) RemoveMember(ctx context.Context, appID string, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM app_members WHERE app_id = ? AND user_id = ?`, appID, userID)
	return err
}

// RoleOf 计算用户对 App 的角色。user 为 nil 表示未登录。
func (s *Store) RoleOf(ctx context.Context, appID string, user *auth.User) (Role, error) {
	switch {
	case user == nil:
		return RoleGuest, nil
	case user.IsAdmin:
		return RoleOwner, nil
	}
	if owner, err := s.Owner(ctx, appID); err != nil {
		return "", err
	} else if owner == user.ID {
		return RoleOwner, nil
	}
	member, err := s.IsMember(ctx, appID, user.ID)
	if err != nil {
		return "", err
	}
	if member {
		return RoleMember, nil
	}
	return RoleUser, nil
}

// Decision 是访问检查的结果。
type Decision int

const (
	Allow         Decision = iota
	LoginRequired          // 未登录
	Forbidden              // 已登录但不是成员
)

// Check 按访问模式判断角色能否访问。
func Check(mode manifest.Access, role Role) Decision {
	switch mode {
	case manifest.AccessPublic:
		return Allow
	case manifest.AccessLogin:
		if role == RoleGuest {
			return LoginRequired
		}
		return Allow
	default:
		switch role {
		case RoleOwner, RoleMember:
			return Allow
		case RoleGuest:
			return LoginRequired
		default:
			return Forbidden
		}
	}
}
