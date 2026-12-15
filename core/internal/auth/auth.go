// Package auth 管理账号、浏览器会话、App token、SSO 授权码和账号设置码。
//
// 所有凭证（会话、token、授权码、账号码）在数据库里只存 SHA-256。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	SessionTTL      = 31 * 24 * time.Hour
	sessionRenewAt  = 15 * 24 * time.Hour // 剩余有效期少于这个值时续期
	TokenTTL        = 365 * 24 * time.Hour
	AuthCodeTTL     = 2 * time.Minute
	AccountCodeTTL  = 24 * time.Hour
	maxLoginFailure = 10
	failureWindow   = 10 * time.Minute
)

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrTooManyAttempts    = errors.New("too many failed attempts, try again later")
	ErrInvalidCode        = errors.New("invalid or expired code")
	ErrUnknownUser        = errors.New("unknown user")
)

type User struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	IsAdmin  bool   `json:"is_admin"`
	Timezone string `json:"timezone"`
}

// Session 是一次解析出的浏览器会话。Renewed 为 true 时，调用方应重新设置 cookie 的过期时间。
type Session struct {
	User      User
	ExpiresAt time.Time
	Renewed   bool
}

// ErrNoSession 表示授权码不是由浏览器的平台会话签发的，不能用来建立 App 会话。
var ErrNoSession = errors.New("auth code was not issued from a browser session")

type Service struct {
	db  *sql.DB
	now func() time.Time

	mu       sync.Mutex
	failures map[string][]time.Time
}

func New(db *sql.DB) *Service {
	return &Service{db: db, now: time.Now, failures: map[string][]time.Time{}}
}

// DB 供测试和迁移脚本直接访问。
func (s *Service) DB() *sql.DB { return s.db }

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func newSecret(prefix string) string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// ValidateUsername 规范化用户名：去掉首尾空白，1–64 个字符，不含控制字符。
func ValidateUsername(username string) (string, error) {
	username = strings.TrimSpace(username)
	if username == "" || len([]rune(username)) > 64 {
		return "", errors.New("username must be 1 to 64 characters")
	}
	for _, r := range username {
		if unicode.IsControl(r) {
			return "", errors.New("username must not contain control characters")
		}
	}
	return username, nil
}

func ValidatePassword(password string) error {
	if len(password) < 8 || len(password) > 1024 {
		return errors.New("password must be 8 to 1024 characters")
	}
	return nil
}

const userColumns = `id, username, is_admin, timezone`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var admin int
	err := row.Scan(&u.ID, &u.Username, &admin, &u.Timezone)
	u.IsAdmin = admin == 1
	return u, err
}

func (s *Service) UserByID(ctx context.Context, id int64) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUnknownUser
	}
	return u, err
}

func (s *Service) UserByName(ctx context.Context, username string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrUnknownUser
	}
	return u, err
}

func (s *Service) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// CreateUser 新建账号，用于命令行初始化和账号码注册。
func (s *Service) CreateUser(ctx context.Context, username, password string, admin bool) (User, error) {
	username, err := ValidateUsername(username)
	if err != nil {
		return User{}, err
	}
	if err := ValidatePassword(password); err != nil {
		return User{}, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	flag := 0
	if admin {
		flag = 1
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO users(username, password_hash, is_admin, created_at) VALUES (?, ?, ?, ?)`,
		username, hash, flag, s.now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return User{}, fmt.Errorf("username %q is taken", username)
		}
		return User{}, err
	}
	id, _ := res.LastInsertId()
	return s.UserByID(ctx, id)
}

func (s *Service) SetAdmin(ctx context.Context, id int64, admin bool) error {
	flag := 0
	if admin {
		flag = 1
	}
	res, err := s.db.ExecContext(ctx, `UPDATE users SET is_admin = ? WHERE id = ?`, flag, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUnknownUser
	}
	return nil
}

func (s *Service) SetTimezone(ctx context.Context, id int64, tz string) error {
	if _, err := time.LoadLocation(tz); err != nil || tz == "" || tz == "Local" {
		return fmt.Errorf("unknown time zone %q", tz)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE users SET timezone = ? WHERE id = ?`, tz, id)
	return err
}

// SetPassword 修改密码，并注销该用户所有会话和 token。
func (s *Service) SetPassword(ctx context.Context, id int64, password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUnknownUser
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// tooMany 记录或检查登录失败次数，按用户名限制，防止在线猜密码。
func (s *Service) tooMany(username string, record bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	key := strings.ToLower(username)
	list := s.failures[key]
	for len(list) > 0 && now.Sub(list[0]) > failureWindow {
		list = list[1:]
	}
	if record {
		list = append(list, now)
	}
	if len(list) == 0 {
		delete(s.failures, key)
	} else {
		s.failures[key] = list
	}
	return len(list) >= maxLoginFailure
}

// VerifyPassword 校验用户名和密码，旧格式的哈希校验通过后升级为 scrypt。
func (s *Service) VerifyPassword(ctx context.Context, username, password string) (User, error) {
	username = strings.TrimSpace(username)
	if s.tooMany(username, false) {
		return User{}, ErrTooManyAttempts
	}
	var stored string
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id, password_hash FROM users WHERE username = ?`, username).Scan(&id, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		// 用户不存在时也算一次哈希，避免通过响应时间判断用户名是否存在。
		CheckPassword("scrypt$32768$8$1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", password)
		s.tooMany(username, true)
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, err
	}
	ok, upgrade := CheckPassword(stored, password)
	if !ok {
		s.tooMany(username, true)
		return User{}, ErrInvalidCredentials
	}
	if upgrade {
		if hash, err := HashPassword(password); err == nil {
			s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
		}
	}
	return s.UserByID(ctx, id)
}

// CreateSession 新建浏览器会话，返回 cookie 值。
// CreateSession 创建平台域名的会话。
func (s *Service) CreateSession(ctx context.Context, userID int64, userAgent string) (string, time.Time, error) {
	return s.createSession(ctx, s.db, userID, "", "", userAgent)
}

func (s *Service) createSession(ctx context.Context, db execer, userID int64, appID, parentHash, userAgent string) (string, time.Time, error) {
	secret := newSecret("mos_")
	now := s.now()
	expires := now.Add(SessionTTL)
	if len(userAgent) > 300 {
		userAgent = userAgent[:300]
	}
	var parent any
	if parentHash != "" {
		parent = parentHash
	}
	_, err := db.ExecContext(ctx, `INSERT INTO sessions(token_hash, user_id, created_at, expires_at, last_seen_at, user_agent, app_id, parent_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		hashSecret(secret), userID, now.Unix(), expires.Unix(), now.Unix(), userAgent, appID, parent)
	return secret, expires, err
}

// Session 查找会话。appID 为空表示平台域名；App 会话只在所属 App 上有效，并且要求它的平台会话仍然有效。
// 快过期时续期（App 会话续期时连同平台会话一起续期，常用 App 的人不会被平台登出）。
func (s *Service) Session(ctx context.Context, secret, appID string) (*Session, error) {
	if secret == "" {
		return nil, nil
	}
	now := s.now()
	key := hashSecret(secret)
	row := s.db.QueryRowContext(ctx, `SELECT u.id, u.username, u.is_admin, u.timezone, s.expires_at, s.last_seen_at, COALESCE(s.parent_hash, '')
		FROM sessions s JOIN users u ON u.id = s.user_id
		LEFT JOIN sessions p ON p.token_hash = s.parent_hash
		WHERE s.token_hash = ? AND s.app_id = ? AND s.expires_at > ?
		  AND (s.parent_hash IS NULL OR p.expires_at > ?)`, key, appID, now.Unix(), now.Unix())
	var u User
	var admin int
	var expires, lastSeen int64
	var parent string
	if err := row.Scan(&u.ID, &u.Username, &admin, &u.Timezone, &expires, &lastSeen, &parent); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	u.IsAdmin = admin == 1
	sess := &Session{User: u, ExpiresAt: time.Unix(expires, 0)}
	if time.Until(sess.ExpiresAt) < sessionRenewAt {
		sess.ExpiresAt, sess.Renewed = now.Add(SessionTTL), true
		s.db.ExecContext(ctx, `UPDATE sessions SET expires_at = ?, last_seen_at = ? WHERE token_hash IN (?, ?)`, sess.ExpiresAt.Unix(), now.Unix(), key, parent)
	} else if now.Unix()-lastSeen > 3600 {
		s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, now.Unix(), key)
	}
	return sess, nil
}

// DeleteSession 退出登录：删除这个会话所属的平台会话，以及挂在它下面的所有 App 会话。
func (s *Service) DeleteSession(ctx context.Context, secret string) error {
	key := hashSecret(secret)
	var root string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(parent_hash, token_hash) FROM sessions WHERE token_hash = ?`, key).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ? OR parent_hash = ?`, root, root)
	return err
}

// IssueAuthCode 签发一次性授权码。sessionSecret 是签发时的平台会话，用于之后建立 App 会话；可为空。
func (s *Service) IssueAuthCode(ctx context.Context, userID int64, appID, callbackURL, sessionSecret string) (string, error) {
	code := newSecret("moc_")
	now := s.now()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM auth_codes WHERE expires_at <= ?`, now.Unix()); err != nil {
		return "", err
	}
	var sessionHash any
	if sessionSecret != "" {
		sessionHash = hashSecret(sessionSecret)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO auth_codes(code_hash, user_id, app_id, callback_url, expires_at, session_hash) VALUES (?, ?, ?, ?, ?, ?)`,
		hashSecret(code), userID, appID, callbackURL, now.Add(AuthCodeTTL).Unix(), sessionHash)
	return code, err
}

// Token 是换取或解析得到的 App token。
type Token struct {
	ID        int64     `json:"id"`
	User      User      `json:"-"`
	AppID     string    `json:"app_id"`
	Device    string    `json:"device_name"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	LastUsed  time.Time `json:"last_used_at,omitzero"`
}

// ExchangeAuthCode 用授权码换 App token。授权码只能用一次，App 和回调地址必须与签发时一致。
func (s *Service) ExchangeAuthCode(ctx context.Context, code, appID, callbackURL, device string) (string, Token, error) {
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", Token{}, err
	}
	defer tx.Rollback()
	var userID int64
	err = tx.QueryRowContext(ctx, `DELETE FROM auth_codes WHERE code_hash = ? AND app_id = ? AND callback_url = ? AND expires_at > ? RETURNING user_id`,
		hashSecret(code), appID, callbackURL, now.Unix()).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", Token{}, ErrInvalidCode
	}
	if err != nil {
		return "", Token{}, err
	}
	secret, tok, err := s.createToken(ctx, tx, userID, appID, device)
	if err != nil {
		return "", Token{}, err
	}
	if err := tx.Commit(); err != nil {
		return "", Token{}, err
	}
	tok.User, err = s.UserByID(ctx, userID)
	return secret, tok, err
}

// CreateToken 直接给用户签发某个 App 的 token（控制台“生成 token”）。
// ExchangeAuthCodeForSession 用授权码建立 App 域名的会话，挂在签发授权码的平台会话下面。
func (s *Service) ExchangeAuthCodeForSession(ctx context.Context, code, appID, callbackURL, userAgent string) (string, time.Time, error) {
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	defer tx.Rollback()
	var userID int64
	var parent sql.NullString
	err = tx.QueryRowContext(ctx, `DELETE FROM auth_codes WHERE code_hash = ? AND app_id = ? AND callback_url = ? AND expires_at > ? RETURNING user_id, session_hash`,
		hashSecret(code), appID, callbackURL, now.Unix()).Scan(&userID, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, ErrInvalidCode
	}
	if err != nil {
		return "", time.Time{}, err
	}
	var alive int
	if parent.Valid {
		tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE token_hash = ? AND app_id = '' AND expires_at > ?`, parent.String, now.Unix()).Scan(&alive)
	}
	if alive == 0 {
		tx.Commit() // 授权码仍然作废
		return "", time.Time{}, ErrNoSession
	}
	secret, expires, err := s.createSession(ctx, tx, userID, appID, parent.String, userAgent)
	if err != nil {
		return "", time.Time{}, err
	}
	return secret, expires, tx.Commit()
}

func (s *Service) CreateToken(ctx context.Context, userID int64, appID, device string) (string, Token, error) {
	secret, tok, err := s.createToken(ctx, s.db, userID, appID, device)
	if err != nil {
		return "", Token{}, err
	}
	tok.User, err = s.UserByID(ctx, userID)
	return secret, tok, err
}

// ShortTokenDevice 是 moe curl 铸的短期 App token 的设备名；铸新的时候顺便清掉已过期的。
const ShortTokenDevice = "moe curl"

// CreateShortToken 给 userID 在 appID 上铸一个只活 ttl 的 token（moe curl 用）。
func (s *Service) CreateShortToken(ctx context.Context, userID int64, appID string, ttl time.Duration) (string, Token, error) {
	s.db.ExecContext(ctx, `DELETE FROM tokens WHERE app_id = ? AND device_name = ? AND expires_at <= ?`, appID, ShortTokenDevice, s.now().Unix())
	return s.issueToken(ctx, s.db, userID, appID, ShortTokenDevice, ttl)
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Service) createToken(ctx context.Context, db execer, userID int64, appID, device string) (string, Token, error) {
	return s.issueToken(ctx, db, userID, appID, device, TokenTTL)
}

func (s *Service) issueToken(ctx context.Context, db execer, userID int64, appID, device string, ttl time.Duration) (string, Token, error) {
	secret := newSecret("mot_")
	now := s.now()
	if len(device) > 120 {
		device = device[:120]
	}
	tok := Token{AppID: appID, Device: device, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	res, err := db.ExecContext(ctx, `INSERT INTO tokens(token_hash, user_id, app_id, device_name, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		hashSecret(secret), userID, appID, device, now.Unix(), tok.ExpiresAt.Unix())
	if err != nil {
		return "", Token{}, err
	}
	tok.ID, _ = res.LastInsertId()
	return secret, tok, nil
}

// LooksLikeToken 判断 Bearer 值是否是平台 token（否则原样转发给 App 自己处理）。
func LooksLikeToken(value string) bool { return strings.HasPrefix(value, "mot_") }

// TokenUser 解析 Bearer token。token 只对签发时的 App 有效；appID 为空表示不限 App（平台域名上的接口）。
func (s *Service) TokenUser(ctx context.Context, secret, appID string) (*User, error) {
	now := s.now()
	key := hashSecret(secret)
	row := s.db.QueryRowContext(ctx, `SELECT u.id, u.username, u.is_admin, u.timezone, t.last_used_at
		FROM tokens t JOIN users u ON u.id = t.user_id WHERE t.token_hash = ? AND (? = '' OR t.app_id = ?) AND t.expires_at > ?`, key, appID, appID, now.Unix())
	var u User
	var admin int
	var lastUsed sql.NullInt64
	if err := row.Scan(&u.ID, &u.Username, &admin, &u.Timezone, &lastUsed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	u.IsAdmin = admin == 1
	if !lastUsed.Valid || now.Unix()-lastUsed.Int64 > 300 {
		s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE token_hash = ?`, now.Unix(), key)
	}
	return &u, nil
}

func (s *Service) Tokens(ctx context.Context, userID int64) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, app_id, device_name, created_at, expires_at, last_used_at FROM tokens
		WHERE user_id = ? AND expires_at > ? ORDER BY id DESC`, userID, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Token
	for rows.Next() {
		var t Token
		var created, expires int64
		var used sql.NullInt64
		if err := rows.Scan(&t.ID, &t.AppID, &t.Device, &created, &expires, &used); err != nil {
			return nil, err
		}
		t.CreatedAt, t.ExpiresAt = time.Unix(created, 0), time.Unix(expires, 0)
		if used.Valid {
			t.LastUsed = time.Unix(used.Int64, 0)
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// RevokeToken 吊销 token，只能吊销自己的。
func (s *Service) RevokeToken(ctx context.Context, userID, tokenID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE id = ? AND user_id = ?`, tokenID, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RevokeTokenSecret 吊销当前使用的 token（App 的退出登录）。
func (s *Service) RevokeTokenSecret(ctx context.Context, secret string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE token_hash = ?`, hashSecret(secret))
	return err
}

// CreateAccountCode 生成一次性账号设置码：持有者可以注册新账号，或重设已有账号的密码。
func (s *Service) CreateAccountCode(ctx context.Context, createdBy int64) (string, time.Time, error) {
	code := newSecret("moa_")
	now := s.now()
	expires := now.Add(AccountCodeTTL)
	var creator any
	if createdBy > 0 {
		creator = createdBy
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM account_codes WHERE expires_at <= ?`, now.Unix()); err != nil {
		return "", time.Time{}, err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO account_codes(code_hash, created_by, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hashSecret(code), creator, now.Unix(), expires.Unix())
	return code, expires, err
}

// CheckAccountCode 校验账号码并返回用户名是否已存在。
func (s *Service) CheckAccountCode(ctx context.Context, code, username string) (exists bool, err error) {
	username, err = ValidateUsername(username)
	if err != nil {
		return false, err
	}
	var one int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM account_codes WHERE code_hash = ? AND expires_at > ?`, hashSecret(code), s.now().Unix()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrInvalidCode
	}
	if err != nil {
		return false, err
	}
	_, err = s.UserByName(ctx, username)
	if errors.Is(err, ErrUnknownUser) {
		return false, nil
	}
	return err == nil, err
}

// ConsumeAccountCode 用账号码注册或重设密码，返回 "registered" 或 "password_changed"。
func (s *Service) ConsumeAccountCode(ctx context.Context, code, username, password string) (string, error) {
	username, err := ValidateUsername(username)
	if err != nil {
		return "", err
	}
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return "", err
	}
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM account_codes WHERE code_hash = ? AND expires_at > ?`, hashSecret(code), now.Unix())
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", ErrInvalidCode
	}
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&id)
	operation := "password_changed"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		operation = "registered"
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(username, password_hash, created_at) VALUES (?, ?, ?)`, username, hash, now.Unix()); err != nil {
			return "", err
		}
	case err != nil:
		return "", err
	default:
		// 重设密码时注销该用户所有会话和 token。
		if _, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, id); err != nil {
			return "", err
		}
	}
	return operation, tx.Commit()
}

// Cleanup 删除过期的会话、token 和各种码，定期调用。
func (s *Service) Cleanup(ctx context.Context) error {
	now := s.now().Unix()
	for _, table := range []string{"sessions", "tokens", "auth_codes", "account_codes"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+table+` WHERE expires_at <= ?`, now); err != nil {
			return err
		}
	}
	// 平台会话已删除或过期的 App 会话。
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE parent_hash IS NOT NULL AND parent_hash NOT IN (SELECT token_hash FROM sessions)`)
	return err
}

// DeleteAppCredentials 删除某个 App 的全部会话、token 和授权码（App 被删除时）。
func (s *Service) DeleteAppCredentials(ctx context.Context, appID string) error {
	for _, stmt := range []string{
		`DELETE FROM sessions WHERE app_id = ?`,
		`DELETE FROM tokens WHERE app_id = ?`,
		`DELETE FROM auth_codes WHERE app_id = ?`,
	} {
		if _, err := s.db.ExecContext(ctx, stmt, appID); err != nil {
			return err
		}
	}
	return nil
}
