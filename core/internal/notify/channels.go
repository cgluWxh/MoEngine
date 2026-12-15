package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// notification 是交给渠道发送的内容。
type notification struct {
	id, appID, appName, title, body string
	data                            map[string]any
}

type deliveryResult struct {
	messageID string
	response  map[string]any
}

type channel interface {
	name() string
	capabilities() []string
	// deliver 把通知发到 endpoint（endpoint_json）。返回 permanentError 时停用 endpoint，其他错误重试。
	deliver(ctx context.Context, endpoint []byte, n notification) (deliveryResult, error)
}

type permanentError struct{ message string }

func (e permanentError) Error() string { return e.message }

func permanent(format string, args ...any) error {
	return permanentError{fmt.Sprintf(format, args...)}
}

func (s *Service) channel(name string) channel {
	for _, c := range s.channels {
		if c.name() == name {
			return c
		}
	}
	return nil
}

// textContent 是发给纯文本渠道的内容。
func textContent(n notification, wrapper string) string {
	title := strings.TrimSpace(n.title)
	if title == "" {
		app := strings.TrimSpace(n.appID)
		if app != "" && app != "default" {
			name := strings.TrimSpace(n.appName)
			if name == "" {
				name = app
			}
			return name + ": " + n.body
		}
		return n.body
	}
	return wrapper + title + wrapper + "\n\n" + n.body
}

// requiredTitle 给必须有标题的渠道（Web Push）补一个。
func requiredTitle(n notification) string {
	if title := strings.TrimSpace(n.title); title != "" {
		return title
	}
	fallback := strings.TrimSpace(n.appName)
	if fallback == "" {
		fallback = strings.TrimSpace(n.appID)
	}
	if fallback == "" || strings.EqualFold(fallback, "default") {
		return "Notification"
	}
	return fallback
}

type httpError struct {
	status int
	body   []byte
}

func (e httpError) Error() string {
	return "HTTP " + strconv.Itoa(e.status) + ": " + truncate(strings.TrimSpace(string(e.body)), 300)
}

// call 发一个 HTTP 请求并解析 JSON 回应。body 为 nil 时不带请求体。
// 错误里不带 URL：Telegram 和企业微信把密钥放在 URL 里。
func (s *Service) call(ctx context.Context, timeout time.Duration, method, target string, headers map[string]string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(marshal(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return errors.New("invalid request URL")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		// 不用 Set：iLink 的头按原样大小写发送。
		req.Header[name] = []string{value}
	}
	res, err := s.client.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return withoutURL(err)
	}
	if res.StatusCode >= 400 {
		return httpError{res.StatusCode, data}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("invalid JSON response: %w", err)
	}
	return nil
}

func withoutURL(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

// ---- 只接收的渠道（公众号） ----

type inboundOnly string

func (c inboundOnly) name() string           { return string(c) }
func (c inboundOnly) capabilities() []string { return []string{"inbound"} }
func (c inboundOnly) deliver(context.Context, []byte, notification) (deliveryResult, error) {
	return deliveryResult{}, permanent("%s does not support outbound notifications", string(c))
}

// ---- 企业微信 ----

type weCom struct {
	service *Service
	apiBase string

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (c *weCom) name() string           { return "wecom" }
func (c *weCom) capabilities() []string { return []string{"outbound"} }

func (c *weCom) deliver(ctx context.Context, endpoint []byte, n notification) (deliveryResult, error) {
	var target struct {
		UserID any `json:"user_id"`
	}
	json.Unmarshal(endpoint, &target)
	userID := ""
	if target.UserID != nil {
		userID = fmt.Sprint(target.UserID)
	}
	cfg := c.service.config
	if cfg.WeComCorpID == "" || cfg.WeComCorpSecret == "" || cfg.WeComAgentID == 0 || userID == "" {
		return deliveryResult{}, permanent("WeCom channel or endpoint is not configured")
	}
	message := map[string]any{
		"touser": userID, "msgtype": "text", "agentid": cfg.WeComAgentID,
		"text":                   map[string]any{"content": textContent(n, "")},
		"enable_duplicate_check": 1, "duplicate_check_interval": 1800,
	}
	var result map[string]any
	for attempt := 0; ; attempt++ {
		token, err := c.accessToken(ctx)
		if err != nil {
			return deliveryResult{}, err
		}
		result = nil
		if err := c.service.call(ctx, 20*time.Second, http.MethodPost,
			c.apiBase+"/cgi-bin/message/send?access_token="+url.QueryEscape(token), nil, message, &result); err != nil {
			return deliveryResult{}, fmt.Errorf("WeCom: %w", err)
		}
		// token 失效时换一个再试一次。
		code, _ := result["errcode"].(float64)
		if attempt == 0 && (code == 40014 || code == 42001) {
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			continue
		}
		break
	}
	if code, ok := result["errcode"].(float64); !ok || code != 0 {
		return deliveryResult{}, fmt.Errorf("WeCom: %v", result["errmsg"])
	}
	id, _ := result["msgid"].(string)
	return deliveryResult{messageID: id, response: result}, nil
}

func (c *weCom) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expires) {
		return c.token, nil
	}
	var result struct {
		ErrCode   int    `json:"errcode"`
		ErrMsg    string `json:"errmsg"`
		Token     string `json:"access_token"`
		ExpiresIn int    `json:"expires_in"`
	}
	query := url.Values{"corpid": {c.service.config.WeComCorpID}, "corpsecret": {c.service.config.WeComCorpSecret}}
	if err := c.service.call(ctx, 20*time.Second, http.MethodGet, c.apiBase+"/cgi-bin/gettoken?"+query.Encode(), nil, nil, &result); err != nil {
		return "", fmt.Errorf("WeCom token: %w", err)
	}
	if result.ErrCode != 0 || result.Token == "" {
		return "", fmt.Errorf("WeCom token: %s", result.ErrMsg)
	}
	if result.ExpiresIn == 0 {
		result.ExpiresIn = 7200
	}
	c.token = result.Token
	c.expires = time.Now().Add(time.Duration(result.ExpiresIn-120) * time.Second)
	return c.token, nil
}
