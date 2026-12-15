package notify

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	bindCodeTTL        = 15 * time.Minute
	telegramMaxMessage = 4096
	telegramSweep      = time.Minute
	telegramPollWait   = 50 // getUpdates 长轮询秒数
)

type pendingBind struct {
	userID     int64
	deviceName string
	expires    time.Time
}

// telegramBot 是一个 bot token 的状态。多个账号可以绑定同一个 bot，共用一个轮询。
type telegramBot struct {
	token    string
	username string
	chats    map[int64]int64 // user id → chat id
	bound    map[int64]bool
	pending  map[string]pendingBind // 绑定码 → 待绑定
	cancel   context.CancelFunc     // 非 nil 表示正在轮询
}

func (b *telegramBot) shouldPoll() bool { return len(b.bound) > 0 || len(b.pending) > 0 }

type telegramRuntime struct {
	s    *Service
	mu   sync.Mutex
	bots map[string]*telegramBot
}

func newTelegram(s *Service) *telegramRuntime {
	return &telegramRuntime{s: s, bots: map[string]*telegramBot{}}
}

func (t *telegramRuntime) name() string           { return "telegram" }
func (t *telegramRuntime) capabilities() []string { return []string{"outbound", "inbound"} }

type telegramEndpoint struct {
	BotToken    string `json:"bot_token"`
	BotUsername string `json:"bot_username"`
	ChatID      *int64 `json:"chat_id"`
}

func (t *telegramRuntime) deliver(ctx context.Context, endpoint []byte, n notification) (deliveryResult, error) {
	var e telegramEndpoint
	if err := json.Unmarshal(endpoint, &e); err != nil || e.BotToken == "" || e.ChatID == nil {
		return deliveryResult{}, permanent("Telegram endpoint is not bound to a chat")
	}
	response, err := t.send(ctx, e.BotToken, *e.ChatID, textContent(n, "*"))
	var h httpError
	if errors.As(err, &h) && (h.status == 403 || (h.status == 400 && strings.Contains(string(h.body), "chat not found"))) {
		return deliveryResult{}, permanent("Telegram chat unreachable (%d)", h.status)
	}
	return deliveryResult{response: response}, err
}

// api 调一个 Bot API 方法，返回整个回应；ok=false 时返回错误。
func (t *telegramRuntime) api(ctx context.Context, token, method string, body any, timeout time.Duration) (map[string]any, error) {
	if token == "" {
		return nil, errors.New("Telegram bot token is missing")
	}
	verb := http.MethodGet
	if body != nil {
		verb = http.MethodPost
	}
	var result map[string]any
	if err := t.s.call(ctx, timeout, verb, t.s.config.TelegramAPIBase+"/bot"+token+method, nil, body, &result); err != nil {
		return nil, fmt.Errorf("Telegram: %w", err)
	}
	if ok, _ := result["ok"].(bool); !ok {
		return nil, fmt.Errorf("Telegram: %v", result["description"])
	}
	return result, nil
}

func (t *telegramRuntime) send(ctx context.Context, token string, chatID int64, text string) (map[string]any, error) {
	var response map[string]any
	for _, part := range chunks(text, telegramMaxMessage) {
		var err error
		response, err = t.api(ctx, token, "/sendMessage", map[string]any{
			"chat_id": chatID, "text": part, "parse_mode": "Markdown", "disable_web_page_preview": true,
		}, 20*time.Second)
		if err != nil {
			return nil, err
		}
	}
	return response, nil
}

// chunks 按字符数切分长消息。
func chunks(text string, size int) []string {
	runes := []rune(text)
	var parts []string
	for start := 0; start < len(runes); start += size {
		parts = append(parts, string(runes[start:min(start+size, len(runes))]))
	}
	return parts
}

type botInfo struct {
	ID        any    `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

func (t *telegramRuntime) getMe(ctx context.Context, token string) (botInfo, error) {
	var info botInfo
	result, err := t.api(ctx, token, "/getMe", nil, 20*time.Second)
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(marshal(result["result"]), &info)
	return info, err
}

// botLocked 返回 token 对应的状态，没有时创建。调用时持有 t.mu。
func (t *telegramRuntime) botLocked(token, username string) *telegramBot {
	bot := t.bots[token]
	if bot == nil {
		bot = &telegramBot{token: token, chats: map[int64]int64{}, bound: map[int64]bool{}, pending: map[string]pendingBind{}}
		t.bots[token] = bot
	}
	if bot.username == "" {
		bot.username = username
	}
	return bot
}

func (t *telegramRuntime) start() error {
	rows, err := query(t.s.ctx, t.s.db, `SELECT id, user_id, endpoint_json, enabled FROM notification_endpoints WHERE channel = 'telegram'`)
	if err != nil {
		return err
	}
	t.mu.Lock()
	for _, r := range rows {
		var e telegramEndpoint
		if err := json.Unmarshal([]byte(r.str("endpoint_json")), &e); err != nil {
			t.s.log.Error("could not initialize Telegram bot", "endpoint", r.str("id"), "error", err)
			continue
		}
		if e.BotToken == "" {
			continue
		}
		bot := t.botLocked(e.BotToken, e.BotUsername)
		userID := r.int("user_id")
		bot.bound[userID] = true
		if e.ChatID != nil {
			bot.chats[userID] = *e.ChatID
		}
		if r.int("enabled") != 0 {
			t.startPollLocked(bot)
		}
	}
	t.mu.Unlock()
	t.s.goRun(t.sweepLoop)
	return nil
}

// startPollLocked 在没有轮询时启动一个；关闭了轮询的实例什么也不做。调用时持有 t.mu。
func (t *telegramRuntime) startPollLocked(bot *telegramBot) {
	if !t.s.polling || bot.cancel != nil || t.s.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(t.s.ctx)
	bot.cancel = cancel
	t.s.goRun(func() { t.pollLoop(ctx, bot) })
}

// dropIdleLocked 停掉并删除没有用户、也没有待绑定码的 bot。调用时持有 t.mu。
func (t *telegramRuntime) dropIdleLocked(bot *telegramBot) {
	if bot.shouldPoll() {
		return
	}
	if bot.cancel != nil {
		bot.cancel()
		bot.cancel = nil
	}
	delete(t.bots, bot.token)
}

// issueBindCode 生成绑定码：用户把它发给 bot 即完成绑定。
func (t *telegramRuntime) issueBindCode(ctx context.Context, token string, userID int64, deviceName string) (map[string]any, error) {
	info, err := t.getMe(ctx, token)
	if err != nil {
		return nil, err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	t.mu.Lock()
	defer t.mu.Unlock()
	bot := t.botLocked(token, info.Username)
	for existing, p := range bot.pending {
		if p.userID == userID {
			delete(bot.pending, existing)
		}
	}
	bot.pending[code] = pendingBind{userID: userID, deviceName: deviceName, expires: time.Now().Add(bindCodeTTL)}
	t.startPollLocked(bot)
	return map[string]any{"code": code, "expires_in": int(bindCodeTTL.Seconds()), "username": info.Username, "bot_id": info.ID}, nil
}

func (t *telegramRuntime) removeUser(userID int64, token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if bot := t.bots[token]; bot != nil {
		delete(bot.bound, userID)
		delete(bot.chats, userID)
		t.dropIdleLocked(bot)
	}
}

// sync 在 endpoint 修改后确保需要轮询的 bot 正在轮询。
func (t *telegramRuntime) sync(token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if bot := t.bots[token]; bot != nil && bot.shouldPoll() {
		t.startPollLocked(bot)
	}
}

type telegramUpdate struct {
	ID      int64           `json:"update_id"`
	Message json.RawMessage `json:"message"`
}

type telegramMessage struct {
	ID   *int64 `json:"message_id"`
	Text string `json:"text"`
	Chat struct {
		ID *int64 `json:"id"`
	} `json:"chat"`
}

func (t *telegramRuntime) pollLoop(ctx context.Context, bot *telegramBot) {
	offset := int64(0)
	delay := time.Second
	label := truncate(bot.token, 12)
	for ctx.Err() == nil {
		var result struct {
			OK          bool             `json:"ok"`
			Description string           `json:"description"`
			Result      []telegramUpdate `json:"result"`
		}
		target := fmt.Sprintf("%s/bot%s/getUpdates?timeout=%d&offset=%d", t.s.config.TelegramAPIBase, bot.token, telegramPollWait, offset)
		err := t.s.call(ctx, (telegramPollWait+15)*time.Second, http.MethodGet, target, nil, nil, &result)
		if err == nil && !result.OK {
			err = errors.New(result.Description)
		}
		if err != nil {
			if ctx.Err() == nil {
				t.s.log.Error("Telegram poll failed", "bot", label, "error", err)
			}
			sleep(ctx, delay)
			delay = min(delay*2, 30*time.Second)
			continue
		}
		delay = time.Second
		for _, update := range result.Result {
			offset = max(offset, update.ID+1)
			if err := t.process(ctx, bot, update.Message); err != nil {
				t.s.log.Error("Telegram message failed", "bot", label, "error", err)
			}
		}
	}
}

func (t *telegramRuntime) process(ctx context.Context, bot *telegramBot, raw json.RawMessage) error {
	var message telegramMessage
	if len(raw) == 0 || json.Unmarshal(raw, &message) != nil || message.Chat.ID == nil || message.Text == "" {
		return nil
	}
	chatID := *message.Chat.ID
	text := strings.TrimSpace(message.Text)
	externalID := fmt.Sprintf("tg-%d-%d", chatID, time.Now().UnixMilli())
	if message.ID != nil {
		externalID = strconv.FormatInt(*message.ID, 10)
	}

	t.mu.Lock()
	pending, isCode := bot.pending[text]
	delete(bot.pending, text)
	var userID int64
	found := false
	for user, chat := range bot.chats {
		if chat == chatID {
			userID, found = user, true
			break
		}
	}
	t.mu.Unlock()

	if isCode && pending.expires.After(time.Now()) {
		return t.bind(ctx, bot, pending, chatID)
	}
	if !found {
		_, err := t.send(ctx, bot.token, chatID, "绑定码无效或已过期,请在 MoEngine 控制台重新生成。")
		return err
	}
	endpoint, err := queryOne(ctx, t.s.db, `SELECT id FROM notification_endpoints
		WHERE user_id = ? AND channel = 'telegram' AND channel_instance_id = ? AND enabled = 1`, userID, bot.token)
	if err != nil || endpoint == nil {
		return err
	}
	reply, err := t.s.dispatch(ctx, inboundMessage{
		endpointID: endpoint.str("id"), channel: "telegram", externalID: externalID,
		text: text, senderID: strconv.FormatInt(chatID, 10), raw: raw,
	})
	if err != nil {
		t.s.log.Error("Telegram inbound dispatch failed", "error", err)
		reply = inboundFailedReply
	}
	if reply != "" {
		_, err = t.send(ctx, bot.token, chatID, reply)
		return err
	}
	return nil
}

func (t *telegramRuntime) bind(ctx context.Context, bot *telegramBot, pending pendingBind, chatID int64) error {
	t.mu.Lock()
	username := bot.username
	t.mu.Unlock()
	id, created, err := t.s.upsertBotEndpoint(ctx, botEndpoint{
		userID: pending.userID, channel: "telegram", instanceID: bot.token, deviceName: pending.deviceName,
		endpoint: telegramEndpoint{BotToken: bot.token, BotUsername: username, ChatID: &chatID}, enabled: true,
	})
	if err != nil {
		return err
	}
	t.mu.Lock()
	bot.bound[pending.userID] = true
	bot.chats[pending.userID] = chatID
	t.mu.Unlock()
	if created {
		if err := t.s.ensureRoutes(ctx, id); err != nil {
			return err
		}
	}
	_, err = t.send(ctx, bot.token, chatID, "绑定成功,可以开始使用 Telegram 收发消息了。")
	return err
}

// sweepLoop 清掉过期的绑定码和空闲的 bot。
func (t *telegramRuntime) sweepLoop() {
	for sleep(t.s.ctx, telegramSweep) {
		t.sweep(time.Now())
	}
}

func (t *telegramRuntime) sweep(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, bot := range t.bots {
		for code, p := range bot.pending {
			if !p.expires.After(now) {
				delete(bot.pending, code)
			}
		}
		t.dropIdleLocked(bot)
	}
}

// botEndpoint 是 bot 类渠道（iLink、Telegram）绑定产生的 endpoint，按 (用户, bot) 唯一。
type botEndpoint struct {
	userID     int64
	channel    string
	instanceID string
	deviceName string
	endpoint   any
	enabled    bool
	keepAlive  bool
}

func (s *Service) upsertBotEndpoint(ctx context.Context, e botEndpoint) (id string, created bool, err error) {
	serialized := string(marshal(e.endpoint))
	now := time.Now().Unix()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		r, err := queryOne(ctx, tx, `SELECT id FROM notification_endpoints WHERE user_id = ? AND channel = ? AND channel_instance_id = ?`,
			e.userID, e.channel, e.instanceID)
		if err != nil {
			return err
		}
		if r != nil {
			id = r.str("id")
			_, err = exec(ctx, tx, `UPDATE notification_endpoints SET endpoint_json = ?, device_name = ?, keep_alive = ?, enabled = ?, updated_at = ? WHERE id = ?`,
				serialized, e.deviceName, boolInt(e.keepAlive), boolInt(e.enabled), now, id)
			return err
		}
		id, created = newID("me_", 18), true
		_, err = exec(ctx, tx, `INSERT INTO notification_endpoints(
				id, user_id, app_id, channel, channel_instance_id, device_name,
				capabilities_json, endpoint_json, enabled, keep_alive, created_at, updated_at
			) VALUES (?, ?, 'moengine-console', ?, ?, ?, '["outbound","inbound"]', ?, ?, ?, ?, ?)`,
			id, e.userID, e.channel, e.instanceID, e.deviceName, serialized, boolInt(e.enabled), boolInt(e.keepAlive), now, now)
		return err
	})
	return id, created, err
}
