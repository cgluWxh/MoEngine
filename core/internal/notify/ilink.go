package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 会话上下文在最后一条来信约 24 小时后过期，提前约 2 小时提醒续期；安静时段改到晚上 9 点。
const (
	ilinkContextTTL      = 24 * time.Hour
	ilinkRenewBefore     = 2 * time.Hour
	ilinkQuietStart      = 23
	ilinkQuietEnd        = 8
	ilinkSafeRenewalHour = 21
	ilinkKeepaliveCheck  = 10 * time.Minute
	ilinkMaxMessage      = 2000
)

type ilinkEndpoint struct {
	BotUserID string `json:"bot_user_id"`
	Token     string `json:"token"`
	BaseURL   string `json:"base_url"`
	AccountID string `json:"account_id"`
}

type ilinkBot struct {
	ilinkEndpoint
	endpointID string
	cancel     context.CancelFunc

	// 以下由 ilinkRuntime.mu 保护。
	keepAlive    bool
	recipient    string // 最近一次来信的发送者和上下文；没有来信时发不出消息
	contextToken string
	cached       []string // 没有上下文时暂存的消息
	lastMessage  time.Time
	renewalSent  bool
}

type ilinkRuntime struct {
	s    *Service
	mu   sync.Mutex
	bots map[string]*ilinkBot // bot_user_id → bot
}

func newILink(s *Service) *ilinkRuntime { return &ilinkRuntime{s: s, bots: map[string]*ilinkBot{}} }

func (l *ilinkRuntime) name() string           { return "ilink" }
func (l *ilinkRuntime) capabilities() []string { return []string{"outbound", "inbound"} }

func (l *ilinkRuntime) deliver(ctx context.Context, endpoint []byte, n notification) (deliveryResult, error) {
	var e ilinkEndpoint
	json.Unmarshal(endpoint, &e)
	response, err := l.send(ctx, e.BotUserID, textContent(n, "**"))
	return deliveryResult{response: response}, err
}

// post 调一个需要 bot token 的 iLink 接口。
func (l *ilinkRuntime) post(ctx context.Context, bot *ilinkBot, path string, body any, timeout time.Duration) (json.RawMessage, error) {
	if bot.Token == "" {
		return nil, errors.New("iLink token is missing")
	}
	var n [4]byte
	rand.Read(n[:])
	uin := base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(binary.BigEndian.Uint32(n[:])), 10)))
	var raw json.RawMessage
	if err := l.s.call(ctx, timeout, http.MethodPost, bot.BaseURL+path, map[string]string{
		"AuthorizationType": "ilink_bot_token",
		"Authorization":     "Bearer " + bot.Token,
		"X-WECHAT-UIN":      uin,
	}, body, &raw); err != nil {
		return nil, fmt.Errorf("iLink: %w", err)
	}
	var status struct {
		Ret     int    `json:"ret"`
		Message string `json:"errmsg"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return nil, fmt.Errorf("iLink: invalid response: %w", err)
	}
	if status.Ret != 0 {
		if status.Message == "" {
			status.Message = truncate(string(raw), 300)
		}
		return nil, fmt.Errorf("iLink: %s", status.Message)
	}
	return raw, nil
}

var ilinkBaseInfo = map[string]any{"channel_version": "1.0.0"}

func (l *ilinkRuntime) send(ctx context.Context, botUserID, text string) (map[string]any, error) {
	l.mu.Lock()
	bot := l.bots[botUserID]
	if bot == nil {
		l.mu.Unlock()
		return nil, fmt.Errorf("unknown iLink bot: %s", botUserID)
	}
	recipient, contextToken := bot.recipient, bot.contextToken
	if contextToken == "" {
		defer l.mu.Unlock()
		if bot.keepAlive {
			bot.cached = append(bot.cached, text)
			return map[string]any{"cached": true}, nil
		}
		return map[string]any{"dropped": true}, nil
	}
	l.mu.Unlock()
	var result json.RawMessage
	for _, part := range chunks(text, ilinkMaxMessage) {
		var id [16]byte
		rand.Read(id[:])
		id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80 // UUID v4
		var err error
		result, err = l.post(ctx, bot, "/ilink/bot/sendmessage", map[string]any{
			"msg": map[string]any{
				"from_user_id": "", "to_user_id": recipient,
				"client_id":    fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
				"message_type": 2, "message_state": 2, "context_token": contextToken,
				"item_list": []any{map[string]any{"type": 1, "text_item": map[string]any{"text": part}}},
			},
			"base_info": ilinkBaseInfo,
		}, 20*time.Second)
		if err != nil {
			return nil, err
		}
	}
	var response map[string]any
	json.Unmarshal(result, &response)
	return response, nil
}

// ---- 扫码登录 ----

func (l *ilinkRuntime) fetchQR(ctx context.Context) (map[string]string, error) {
	var result struct {
		QRCode string `json:"qrcode"`
		Image  string `json:"qrcode_img_content"`
	}
	if err := l.s.call(ctx, 20*time.Second, http.MethodGet, l.s.config.ILinkBaseURL+"/ilink/bot/get_bot_qrcode?bot_type=3", nil, nil, &result); err != nil {
		return nil, fmt.Errorf("iLink: %w", err)
	}
	if result.QRCode == "" || result.Image == "" {
		return nil, errors.New("iLink QR API returned an invalid payload")
	}
	return map[string]string{"qrcode": result.QRCode, "qrcode_img_content": result.Image}, nil
}

func (l *ilinkRuntime) pollQR(ctx context.Context, qrcode string) (map[string]string, error) {
	var result struct {
		Status  string `json:"status"`
		Token   string `json:"bot_token"`
		BotID   string `json:"ilink_bot_id"`
		UserID  string `json:"ilink_user_id"`
		BaseURL string `json:"baseurl"`
	}
	target := l.s.config.ILinkBaseURL + "/ilink/bot/get_qrcode_status?qrcode=" + url.QueryEscape(qrcode)
	if err := l.s.call(ctx, 20*time.Second, http.MethodGet, target, map[string]string{"iLink-App-ClientVersion": "1"}, nil, &result); err != nil {
		return nil, fmt.Errorf("iLink: %w", err)
	}
	payload := map[string]string{"status": result.Status}
	if result.Status == "confirmed" {
		if result.Token == "" || result.BotID == "" || result.UserID == "" {
			return nil, errors.New("iLink QR login confirmed but bot credentials are missing")
		}
		if result.BaseURL == "" {
			result.BaseURL = l.s.config.ILinkBaseURL
		}
		payload["bot_token"], payload["ilink_bot_id"] = result.Token, result.BotID
		payload["ilink_user_id"], payload["base_url"] = result.UserID, result.BaseURL
	}
	return payload, nil
}

// ---- bot 的生命周期 ----

// add 保存并启用一个 bot。同一个 bot 已在运行时先停掉旧的。
func (l *ilinkRuntime) add(ctx context.Context, e ilinkEndpoint, userID int64, deviceName string) (id string, created bool, err error) {
	if e.BotUserID == "" || e.Token == "" {
		return "", false, errors.New("iLink bot_user_id and token are required")
	}
	id, created, err = l.s.upsertBotEndpoint(ctx, botEndpoint{
		userID: userID, channel: "ilink", instanceID: e.BotUserID, deviceName: deviceName,
		endpoint: e, enabled: true, keepAlive: true,
	})
	if err != nil {
		return "", false, err
	}
	l.run(e, id, true, true)
	return id, created, nil
}

func (l *ilinkRuntime) run(e ilinkEndpoint, endpointID string, keepAlive, enabled bool) {
	l.remove(e.BotUserID)
	e.BaseURL = strings.TrimRight(e.BaseURL, "/")
	if e.BaseURL == "" {
		e.BaseURL = l.s.config.ILinkBaseURL
	}
	bot := &ilinkBot{ilinkEndpoint: e, endpointID: endpointID, keepAlive: keepAlive}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bots[e.BotUserID] = bot
	if enabled {
		l.startPollLocked(bot)
	}
}

func (l *ilinkRuntime) startPollLocked(bot *ilinkBot) {
	if !l.s.polling || bot.cancel != nil || l.s.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(l.s.ctx)
	bot.cancel = cancel
	l.s.goRun(func() { l.pollLoop(ctx, bot) })
}

func (l *ilinkRuntime) remove(botUserID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if bot := l.bots[botUserID]; bot != nil && bot.cancel != nil {
		bot.cancel()
	}
	delete(l.bots, botUserID)
}

// sync 把控制台对 endpoint 的修改（启用、续期提醒）应用到正在运行的 bot。
func (l *ilinkRuntime) sync(botUserID string, keepAlive, enabled bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	bot := l.bots[botUserID]
	if bot == nil {
		return
	}
	bot.keepAlive = keepAlive
	switch {
	case enabled:
		l.startPollLocked(bot)
	case bot.cancel != nil:
		bot.cancel()
		bot.cancel = nil
	}
}

func (l *ilinkRuntime) start() error {
	rows, err := query(l.s.ctx, l.s.db, `SELECT id, endpoint_json, keep_alive, enabled FROM notification_endpoints WHERE channel = 'ilink'`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		var e ilinkEndpoint
		if err := json.Unmarshal([]byte(r.str("endpoint_json")), &e); err != nil || e.BotUserID == "" || e.Token == "" {
			l.s.log.Error("could not initialize iLink bot: incomplete endpoint", "endpoint", r.str("id"))
			continue
		}
		l.run(e, r.str("id"), r.int("keep_alive") != 0, r.int("enabled") != 0)
	}
	l.s.goRun(l.keepaliveLoop)
	return nil
}

// ---- 接收消息 ----

type ilinkMessage struct {
	Type         json.Number `json:"message_type"`
	ID           any         `json:"message_id"`
	ClientID     string      `json:"client_id"`
	From         string      `json:"from_user_id"`
	ContextToken string      `json:"context_token"`
	Items        []struct {
		Text struct {
			Text string `json:"text"`
		} `json:"text_item"`
	} `json:"item_list"`
}

func (m ilinkMessage) externalID() string {
	switch id := m.ID.(type) {
	case string:
		if id != "" {
			return id
		}
	case json.Number:
		if id != "0" {
			return id.String()
		}
	}
	if m.ClientID != "" {
		return m.ClientID
	}
	return newID("", 12)
}

func (l *ilinkRuntime) pollLoop(ctx context.Context, bot *ilinkBot) {
	cursor := ""
	delay := time.Second
	for ctx.Err() == nil {
		var updates struct {
			Cursor   string            `json:"get_updates_buf"`
			Messages []json.RawMessage `json:"msgs"`
		}
		result, err := l.post(ctx, bot, "/ilink/bot/getupdates", map[string]any{
			"get_updates_buf": cursor, "base_info": ilinkBaseInfo,
		}, 45*time.Second)
		if err == nil {
			err = json.Unmarshal(result, &updates)
		}
		if err != nil {
			if ctx.Err() == nil {
				l.s.log.Error("iLink poll failed", "bot", bot.BotUserID, "error", err)
			}
			sleep(ctx, delay)
			delay = min(delay*2, 30*time.Second)
			continue
		}
		if updates.Cursor != "" {
			cursor = updates.Cursor
		}
		delay = time.Second
		for _, message := range updates.Messages {
			if err := l.process(ctx, bot, message); err != nil {
				l.s.log.Error("iLink message failed", "bot", bot.BotUserID, "error", err)
			}
		}
	}
}

func (l *ilinkRuntime) process(ctx context.Context, bot *ilinkBot, raw []byte) error {
	var message ilinkMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&message); err != nil || message.Type.String() != "1" {
		return nil
	}
	var text strings.Builder
	for _, item := range message.Items {
		text.WriteString(item.Text.Text)
	}

	l.mu.Lock()
	if message.From != "" && message.ContextToken != "" {
		bot.recipient, bot.contextToken = message.From, message.ContextToken
		bot.lastMessage, bot.renewalSent = time.Now(), false
	}
	trimmed := strings.TrimSpace(text.String())
	isRenewal := bot.keepAlive && (trimmed == "1" || trimmed == "." || trimmed == "。")
	var cached []string
	if isRenewal {
		cached, bot.cached = bot.cached, nil
	}
	l.mu.Unlock()

	if isRenewal {
		reply := "续期成功，暂无未送达的提醒"
		if len(cached) > 0 {
			reply = fmt.Sprintf("有 %d 条未即时送达的提醒\n\n%s", len(cached), strings.Join(cached, "\n"))
		}
		_, err := l.send(ctx, bot.BotUserID, reply)
		return err
	}
	reply, err := l.s.dispatch(ctx, inboundMessage{
		endpointID: bot.endpointID, channel: "ilink", externalID: message.externalID(),
		text: text.String(), senderID: message.From, raw: raw,
	})
	if err != nil {
		l.s.log.Error("iLink inbound dispatch failed", "bot", bot.BotUserID, "error", err)
		reply = inboundFailedReply
	}
	if reply != "" {
		_, err = l.send(ctx, bot.BotUserID, reply)
		return err
	}
	return nil
}

// ---- 续期提醒 ----

func (l *ilinkRuntime) keepaliveLoop() {
	for sleep(l.s.ctx, ilinkKeepaliveCheck) {
		l.promptRenewals(l.s.ctx, time.Now())
	}
}

func (l *ilinkRuntime) promptRenewals(ctx context.Context, now time.Time) {
	var due []*ilinkBot
	l.mu.Lock()
	for _, bot := range l.bots {
		if bot.keepAlive && !bot.renewalSent && !bot.lastMessage.IsZero() && !now.Before(renewalTime(bot.lastMessage)) {
			due = append(due, bot)
		}
	}
	l.mu.Unlock()
	for _, bot := range due {
		result, err := l.send(ctx, bot.BotUserID, "iLink 会话即将过期，请回复 1 续期")
		if err != nil {
			l.s.log.Error("iLink keep-alive prompt failed", "bot", bot.BotUserID, "error", err)
			continue
		}
		if cached, _ := result["cached"].(bool); !cached {
			l.mu.Lock()
			bot.renewalSent = true
			l.mu.Unlock()
		}
	}
}

// renewalTime 是该发续期提醒的时刻（本地时间）。
func renewalTime(last time.Time) time.Time {
	renewal := last.Add(ilinkContextTTL - ilinkRenewBefore)
	safe := time.Date(renewal.Year(), renewal.Month(), renewal.Day(), ilinkSafeRenewalHour, 0, 0, 0, renewal.Location())
	switch {
	case renewal.Hour() >= ilinkQuietStart:
		return safe
	case renewal.Hour() < ilinkQuietEnd:
		return safe.AddDate(0, 0, -1)
	}
	return renewal
}
