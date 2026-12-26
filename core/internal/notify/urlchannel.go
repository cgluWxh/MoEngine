package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ---- 自定义 URL（Bark、ntfy、Server酱 等）：填好占位符后发一个 GET ----

const (
	maxURLTemplate = 2000
	// 正文放在 URL 里，编码后中文每字 9 字节，太长会被对方拒绝。
	maxURLBody = 1000
)

var (
	placeholder     = regexp.MustCompile(`\{[^{}]*\}`)
	urlPlaceholders = map[string]bool{"{title}": true, "{body}": true, "{app}": true, "{app_id}": true, "{url}": true}
)

type urlChannel struct{ service *Service }

func (c *urlChannel) name() string           { return "url" }
func (c *urlChannel) capabilities() []string { return []string{"outbound"} }

type urlEndpoint struct {
	URL string `json:"url"`
}

func validURLEndpoint(endpoint []byte) error {
	var e urlEndpoint
	json.Unmarshal(endpoint, &e)
	if len(e.URL) > maxURLTemplate {
		return invalid("url must not exceed %d characters", maxURLTemplate)
	}
	for _, name := range placeholder.FindAllString(e.URL, -1) {
		if !urlPlaceholders[name] {
			return invalid("Unknown placeholder %s; use {title}, {body}, {app}, {app_id} or {url}", name)
		}
	}
	// 占位符不能出现在协议和域名里：发到哪里由用户决定，不由通知内容决定。
	u, err := url.Parse(placeholder.ReplaceAllString(e.URL, "{"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.Contains(u.Host, "{") {
		return invalid("url must be an http(s) URL with a fixed host")
	}
	return nil
}

// maskURL 只留协议和域名，key 通常在路径或参数里。
func maskURL(raw string) string {
	u, err := url.Parse(placeholder.ReplaceAllString(raw, ""))
	if err != nil || u.Host == "" {
		return hidden
	}
	return u.Scheme + "://" + u.Host + "/" + hidden
}

// link 把通知的点击目标补成完整地址；没有时指向控制台（和 Web Push 一致）。
func (c *urlChannel) link(n notification) string {
	target, _ := n.data["url"].(string)
	if target == "" {
		target = "/console/"
	}
	ref, err := url.Parse(target)
	if err != nil {
		return ""
	}
	if c.service.publicOrigin == nil {
		return target
	}
	return c.service.publicOrigin.ResolveReference(ref).String()
}

func (c *urlChannel) expand(template string, n notification) string {
	body := n.body
	if runes := []rune(body); len(runes) > maxURLBody {
		body = string(runes[:maxURLBody]) + "…"
	}
	values := map[string]string{
		"{title}": requiredTitle(n), "{body}": body,
		"{app}": n.appName, "{app_id}": n.appID, "{url}": c.link(n),
	}
	// 空格编码成 %20：放在路径和参数里都成立。
	return placeholder.ReplaceAllStringFunc(template, func(name string) string {
		return strings.ReplaceAll(url.QueryEscape(values[name]), "+", "%20")
	})
}

// deliver 只看状态码。错误里不带 URL 和回应内容，两者都可能含 key。
func (c *urlChannel) deliver(ctx context.Context, endpoint []byte, n notification) (deliveryResult, error) {
	if err := validURLEndpoint(endpoint); err != nil {
		return deliveryResult{}, permanent("%s", err)
	}
	var e urlEndpoint
	json.Unmarshal(endpoint, &e)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.expand(e.URL, n), nil)
	if err != nil {
		return deliveryResult{}, permanent("invalid request URL")
	}
	res, err := c.service.client.Do(req)
	if err != nil {
		return deliveryResult{}, fmt.Errorf("URL: %w", withoutURL(err))
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return deliveryResult{}, fmt.Errorf("URL: HTTP %d", res.StatusCode)
	}
	return deliveryResult{}, nil
}
