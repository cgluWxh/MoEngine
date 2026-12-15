package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// 命令行工具用设备码登录：CLI 申请一对码，用户在已登录的浏览器里确认 user_code，
// CLI 用 device_code 轮询换取 token。

const (
	// CLIApp 是命令行 token 的 app_id。下划线开头，不会和任何 App 重名，在 App 域名上也不生效。
	CLIApp        = "_cli"
	CLITokenTTL   = 90 * 24 * time.Hour
	DeviceCodeTTL = 10 * time.Minute

	maxPendingDevices = 100
	userCodeAlphabet  = "BCDFGHJKLMNPQRSTVWXZ" // 不含元音和容易认错的字母
)

var (
	ErrDevicePending = errors.New("authorization pending")
	ErrTooManyCodes  = errors.New("too many pending logins; try again in a few minutes")
)

type Device struct {
	UserCode string
	Name     string
	Created  time.Time
	Approved bool
}

func newUserCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	code := make([]byte, 0, 9)
	for i, v := range b {
		if i == 4 {
			code = append(code, '-')
		}
		code = append(code, userCodeAlphabet[int(v)%len(userCodeAlphabet)])
	}
	return string(code)
}

// NormalizeUserCode 接受小写和没写连字符的输入。
func NormalizeUserCode(code string) string {
	code = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if len(code) != 8 {
		return ""
	}
	return code[:4] + "-" + code[4:]
}

// StartDevice 开始一次设备码登录。
func (s *Service) StartDevice(ctx context.Context, name string) (deviceCode, userCode string, err error) {
	now := s.now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM device_codes WHERE expires_at <= ?`, now.Unix()); err != nil {
		return "", "", err
	}
	var pending int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_codes`).Scan(&pending); err != nil {
		return "", "", err
	}
	if pending >= maxPendingDevices {
		return "", "", ErrTooManyCodes
	}
	if r := []rune(strings.TrimSpace(name)); len(r) > 100 {
		name = string(r[:100])
	}
	deviceCode, userCode = newSecret("mod_"), newUserCode()
	_, err = s.db.ExecContext(ctx, `INSERT INTO device_codes(device_hash, user_code, name, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		hashSecret(deviceCode), userCode, strings.TrimSpace(name), now.Unix(), now.Add(DeviceCodeTTL).Unix())
	return deviceCode, userCode, err
}

// PendingDevice 查找还没过期的设备码登录；没有时返回 ErrInvalidCode。
func (s *Service) PendingDevice(ctx context.Context, userCode string) (Device, error) {
	d := Device{UserCode: NormalizeUserCode(userCode)}
	var created int64
	var user sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT name, created_at, user_id FROM device_codes WHERE user_code = ? AND expires_at > ?`,
		d.UserCode, s.now().Unix()).Scan(&d.Name, &created, &user)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrInvalidCode
	}
	d.Created, d.Approved = time.Unix(created, 0), user.Valid
	return d, err
}

// ApproveDevice 由已登录的用户确认。一个码只能确认一次。
func (s *Service) ApproveDevice(ctx context.Context, userCode string, userID int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE device_codes SET user_id = ? WHERE user_code = ? AND expires_at > ? AND user_id IS NULL`,
		userID, NormalizeUserCode(userCode), s.now().Unix())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrInvalidCode, err)
	}
	return nil
}

// ExchangeDevice 在确认后返回 token（只能领一次）；还没确认时返回 ErrDevicePending。
func (s *Service) ExchangeDevice(ctx context.Context, deviceCode string) (string, Token, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", Token{}, err
	}
	defer tx.Rollback()
	var user sql.NullInt64
	var name string
	hash := hashSecret(deviceCode)
	err = tx.QueryRowContext(ctx, `SELECT user_id, name FROM device_codes WHERE device_hash = ? AND expires_at > ?`, hash, s.now().Unix()).Scan(&user, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", Token{}, ErrInvalidCode
	}
	if err != nil {
		return "", Token{}, err
	}
	if !user.Valid {
		return "", Token{}, ErrDevicePending
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM device_codes WHERE device_hash = ?`, hash); err != nil {
		return "", Token{}, err
	}
	secret, tok, err := s.issueToken(ctx, tx, user.Int64, CLIApp, name, CLITokenTTL)
	if err != nil {
		return "", Token{}, err
	}
	if err := tx.Commit(); err != nil {
		return "", Token{}, err
	}
	tok.User, err = s.UserByID(ctx, user.Int64)
	return secret, tok, err
}
