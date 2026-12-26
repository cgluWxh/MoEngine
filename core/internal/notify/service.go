// Package notify 是通知、渠道和 inbound：App 和快速通知 URL 发来的通知进投递队列，
// 按用户的 endpoint 和偏好发到 Web Push、企业微信、iLink、Telegram、自定义 URL；
// 渠道收到的消息按路由交给 App 在 moe.yaml 里声明的 inbound path。
package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var (
	// ErrInvalid 是请求内容的问题，ErrNotFound 是对象不存在；两者的文字返回给调用方。
	ErrInvalid  = errors.New("invalid request")
	ErrNotFound = errors.New("not found")
)

type messageError struct {
	kind    error
	message string
}

func (e messageError) Error() string { return e.message }
func (e messageError) Unwrap() error { return e.kind }

func invalid(format string, args ...any) error {
	return messageError{ErrInvalid, fmt.Sprintf(format, args...)}
}
func notFound(what string) error { return messageError{ErrNotFound, what} }

// Config 是 config.json 里的渠道密钥。
type Config struct {
	VAPIDPublic     string `json:"vapid_public"`
	VAPIDPrivate    string `json:"vapid_private"`
	VAPIDSubject    string `json:"vapid_subject"`
	FCMProxy        string `json:"webpush_fcm_proxy"`
	WeComCorpID     string `json:"wecom_corp_id"`
	WeComCorpSecret string `json:"wecom_corp_secret"`
	WeComAgentID    int64  `json:"wecom_agent_id"`
	WeChatToken     string `json:"wechat_token"`
	ILinkBaseURL    string `json:"ilink_base_url"`
	TelegramAPIBase string `json:"telegram_api_base"`
}

func (c *Config) setDefaults() {
	def := func(value *string, fallback string) {
		if *value == "" {
			*value = fallback
		}
		*value = strings.TrimRight(*value, "/")
	}
	def(&c.FCMProxy, "https://proxy.realtvop.top/any/fcm.googleapis.com")
	def(&c.ILinkBaseURL, "https://ilinkai.weixin.qq.com")
	def(&c.TelegramAPIBase, "https://api.telegram.org")
	if c.VAPIDSubject == "" {
		c.VAPIDSubject = "mailto:admin@example.com"
	}
}

// LoadConfig 读 config.json；path 为空时返回空配置。
func LoadConfig(path string) (Config, error) {
	var c Config
	if path == "" {
		return c, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("config.json: %w", err)
	}
	return c, nil
}

// LogID 是通知模块的日志名（data/logs/moe-notify.log），App 不能用这个名字。
const LogID = "moe-notify"

type Options struct {
	Database string // data/services.sqlite
	Config   Config
	Apps     Apps
	Logger   *slog.Logger
	// PublicOrigin 是平台地址，用来把通知里的相对链接补全；可为 nil。
	PublicOrigin *url.URL
	// Polling 为 false 时不接收 iLink / Telegram 消息（本地调试时避免抢走线上机器人的消息）。
	Polling bool
}

type Service struct {
	db      *sql.DB
	config  Config
	apps    Apps
	log     *slog.Logger
	polling bool
	client  *http.Client
	// publicOrigin 可为 nil。
	publicOrigin *url.URL
	channels     []channel
	ilink        *ilinkRuntime
	telegram     *telegramRuntime
	user         *http.ServeMux
	public       *http.ServeMux

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New 打开数据库；调用 Start 之后才开始投递和接收消息。
func New(opts Options) (*Service, error) {
	db, err := openDB(opts.Database)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	opts.Config.setDefaults()
	s := &Service{db: db, config: opts.Config, apps: opts.Apps, log: logger, polling: opts.Polling, client: &http.Client{}, publicOrigin: opts.PublicOrigin}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.ilink = newILink(s)
	s.telegram = newTelegram(s)
	s.channels = []channel{
		&webPush{service: s},
		&weCom{service: s, apiBase: "https://qyapi.weixin.qq.com"},
		s.ilink,
		s.telegram,
		&urlChannel{service: s},
		inboundOnly("wechat"),
	}
	s.routes()
	return s, nil
}

const (
	deliveryWorkers = 2
	deliveryPoll    = time.Second
	cleanupInterval = time.Hour
)

// Start 应在 App 加载之后调用（要给已有的 inbound 渠道补上 moe.yaml 声明的路由）。
func (s *Service) Start() error {
	// 上次退出时发到一半的投递不会再被认领，改回重试。
	if _, err := s.db.Exec(`UPDATE notification_deliveries SET status='retrying', locked_at=NULL WHERE status='sending'`); err != nil {
		return err
	}
	if err := s.ensureDeclaredRoutes(s.ctx); err != nil {
		s.log.Error("could not create declared inbound routes", "error", err)
	}
	if s.polling {
		if err := s.ilink.start(); err != nil {
			return err
		}
		if err := s.telegram.start(); err != nil {
			return err
		}
	} else {
		s.log.Warn("channel polling disabled: iLink / Telegram messages are not received")
	}
	for range deliveryWorkers {
		s.goRun(s.deliveryLoop)
	}
	s.goRun(s.cleanupLoop)
	return nil
}

func (s *Service) goRun(fn func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn()
	}()
}

// sleep 等待 d；模块停止时返回 false。
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// Stop 停止后台任务并关闭数据库。
func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.cancel()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		s.log.Warn("notification workers did not stop in time")
	}
	s.db.Close()
}

// Polling 报告是否在接收 iLink / Telegram 消息。
func (s *Service) Polling() bool { return s.polling }

func (s *Service) cleanupLoop() {
	for sleep(s.ctx, cleanupInterval) {
		if err := s.purge(s.ctx, time.Now()); err != nil {
			s.log.Error("notification history cleanup failed", "error", err)
		}
	}
}

// purge 删除 3 天前的 inbound 回执和 14 天前的通知（投递记录级联删除）。
func (s *Service) purge(ctx context.Context, now time.Time) error {
	if _, err := exec(ctx, s.db, `DELETE FROM inbound_receipts WHERE received_at < ?`, now.Unix()-3*86400); err != nil {
		return err
	}
	_, err := exec(ctx, s.db, `DELETE FROM notifications WHERE created_at < ?`, now.Unix()-14*86400)
	return err
}

// ---- App 信息 ----

// RemoveApp 删除指向这个 App 的 inbound 路由和它的投递设置（App 被删除时）；通知历史保留。
func (s *Service) RemoveApp(ctx context.Context, appID string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := exec(ctx, tx, `DELETE FROM inbound_routes WHERE target_app_id = ?`, appID); err != nil {
			return err
		}
		_, err := exec(ctx, tx, `DELETE FROM notification_endpoint_preferences WHERE app_id = ?`, appID)
		return err
	})
}

func (s *Service) appIDs() map[string]bool {
	ids := map[string]bool{}
	for _, a := range s.apps.List() {
		if a.Notify {
			ids[a.ID] = true
		}
	}
	return ids
}

const ChatSource = "_chat"

func (s *Service) displayName(appID string) string {
	if appID == ChatSource {
		return "AI Chat"
	}
	for _, a := range s.apps.List() {
		if a.ID == appID && a.Notify && a.Name != "" {
			return a.Name
		}
	}
	return appID
}

func (s *Service) declarations() []Declaration {
	var result []Declaration
	for _, a := range s.apps.List() {
		result = append(result, a.Inbound...)
	}
	return result
}

func (s *Service) declaresPath(appID, path string) bool {
	for _, d := range s.declarations() {
		if d.AppID == appID && d.Path == path {
			return true
		}
	}
	return false
}

// ---- 通知 ----

// marshal 编码 JSON，不转义 <、>、&（存进库里、发给渠道的内容保持原样）。
func marshal(value any) []byte {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return []byte("null")
	}
	return []byte(strings.TrimSuffix(b.String(), "\n"))
}

// Send 记录一条通知，并为用户每个启用的 outbound endpoint 排一次投递。
func (s *Service) Send(ctx context.Context, userID int64, appID, title, body string, data map[string]any) (map[string]any, error) {
	if appID == ChatSource {
		return nil, invalid("reserved notification source")
	}
	return s.send(ctx, userID, appID, title, body, data, newID("mn_", 18))
}

func (s *Service) SendChat(ctx context.Context, userID int64, event, title, status, target string) error {
	_, err := s.send(ctx, userID, ChatSource, title, status, map[string]any{"url": target, "tag": "chat-" + event}, fmt.Sprintf("chat_%d_%s", userID, event))
	return err
}

func (s *Service) send(ctx context.Context, userID int64, appID, title, body string, data map[string]any, id string) (map[string]any, error) {
	title = strings.TrimSpace(title)
	if title != "" && appID != "default" {
		title = s.displayName(appID) + ": " + title
	}
	if utf8.RuneCountInString(title) > 300 {
		return nil, invalid("title must not exceed 300 characters")
	}
	if strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > 10000 {
		return nil, invalid("body must be between 1 and 10000 characters")
	}
	if data == nil {
		data = map[string]any{}
	}
	now := time.Now().Unix()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if n, err := exec(ctx, tx, `INSERT INTO notifications(id, user_id, app_id, title, body, data_json, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`, id, userID, appID, title, body, string(marshal(data)), now); err != nil || n == 0 {
			return err
		}
		endpoints, err := query(ctx, tx, `
			SELECT e.id FROM notification_endpoints e
			LEFT JOIN notification_endpoint_preferences exact_pref
			  ON exact_pref.user_id = e.user_id AND exact_pref.endpoint_id = e.id AND exact_pref.app_id = ?
			LEFT JOIN notification_endpoint_preferences default_pref
			  ON default_pref.user_id = e.user_id AND default_pref.endpoint_id = e.id AND default_pref.app_id = 'default'
			WHERE e.user_id = ? AND e.enabled = 1
			  AND EXISTS (SELECT 1 FROM json_each(e.capabilities_json) WHERE value = 'outbound')
			  AND COALESCE(exact_pref.enabled, default_pref.enabled, 1) = 1`, appID, userID)
		if err != nil {
			return err
		}
		for _, endpoint := range endpoints {
			if _, err := exec(ctx, tx, `INSERT INTO notification_deliveries(
				id, notification_id, endpoint_id, status, attempt_count, next_attempt_at, created_at, updated_at
			) VALUES (?, ?, ?, 'pending', 0, ?, ?, ?)`, newID("md_", 18), id, endpoint.str("id"), now, now, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	item, err := queryOne(ctx, s.db, `SELECT * FROM notifications WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	return s.notification(ctx, item)
}

func (s *Service) notification(ctx context.Context, item row) (map[string]any, error) {
	deliveries, err := query(ctx, s.db, `
		SELECT d.*, e.channel, e.device_name FROM notification_deliveries d
		JOIN notification_endpoints e ON e.id=d.endpoint_id
		WHERE d.notification_id=? ORDER BY d.created_at`, item.str("id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": item["id"], "user_id": item["user_id"], "app_id": item["app_id"],
		"title": item["title"], "body": item["body"], "data": json.RawMessage(item.str("data_json")),
		"created_at": item["created_at"], "deliveries": deliveries,
	}, nil
}

func (s *Service) history(ctx context.Context, userID int64, limit int) ([]map[string]any, error) {
	if limit < 1 || limit > 100 {
		return nil, invalid("limit must be between 1 and 100")
	}
	rows, err := query(ctx, s.db, `SELECT * FROM notifications WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		item, err := s.notification(ctx, r)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, nil
}

// ---- 快速通知 URL ----

func quickToken() string { return newID("mqp_", 24) }

func (s *Service) quickEndpoint(ctx context.Context, userID int64) (map[string]any, error) {
	now := time.Now().Unix()
	if _, err := exec(ctx, s.db, `INSERT OR IGNORE INTO notification_quick_endpoints(user_id, token, created_at, updated_at)
		VALUES (?, ?, ?, ?)`, userID, quickToken(), now, now); err != nil {
		return nil, err
	}
	r, err := queryOne(ctx, s.db, `SELECT token, created_at, updated_at, last_used_at FROM notification_quick_endpoints WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, notFound(fmt.Sprintf("quick endpoint for user %d", userID))
	}
	r["path"] = "/api/push/" + r.str("token")
	return r, nil
}

func (s *Service) rotateQuickEndpoint(ctx context.Context, userID int64) (map[string]any, error) {
	now := time.Now().Unix()
	err := s.tx(ctx, func(tx *sql.Tx) error {
		n, err := exec(ctx, tx, `UPDATE notification_quick_endpoints SET token=?, updated_at=?, last_used_at=NULL WHERE user_id=?`, quickToken(), now, userID)
		if err != nil || n > 0 {
			return err
		}
		_, err = exec(ctx, tx, `INSERT INTO notification_quick_endpoints(user_id, token, created_at, updated_at) VALUES (?, ?, ?, ?)`, userID, quickToken(), now, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.quickEndpoint(ctx, userID)
}

func (s *Service) sendQuick(ctx context.Context, token, appID, title, body string, data map[string]any) (map[string]any, error) {
	r, err := queryOne(ctx, s.db, `UPDATE notification_quick_endpoints SET last_used_at=? WHERE token=? RETURNING user_id`, time.Now().Unix(), token)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, notFound("Unknown quick notification endpoint")
	}
	return s.Send(ctx, r.int("user_id"), appID, title, body, data)
}
