package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"moengine/core/internal/apps"
	"moengine/core/internal/auth"
)

// Declaration 是 moe.yaml 里的一条 inbound：prefix 路由或 fallback，到点 POST 到 Path。
type Declaration struct {
	AppID    string
	Prefix   string
	Path     string
	Fallback bool
}

// AppInfo 是一个已安装的 App。
type AppInfo struct {
	ID   string
	Name string
	// Notify 是 moe.yaml 里的 notify: true：只有声明了的 App 才是通知来源。
	Notify  bool
	Inbound []Declaration
}

// Apps 是通知模块对已安装 App 的全部依赖。
type Apps interface {
	List() []AppInfo
	// Invoke 把一条 inbound 消息 POST 给 App 后端，返回它的回复（空串表示不回复）。
	Invoke(ctx context.Context, appID, path string, userID int64, message []byte) (string, error)
}

// inboundTimeout 是 App 处理一条 inbound 消息的最长时间。
const inboundTimeout = 30 * time.Second

// CoreApps 用 core 的 App 管理器和账号实现 Apps。
type CoreApps struct {
	Manager *apps.Manager
	Auth    *auth.Service
}

func (c CoreApps) List() []AppInfo {
	var list []AppInfo
	for _, a := range c.Manager.List() {
		if a.Manifest == nil || a.External != nil {
			continue
		}
		info := AppInfo{ID: a.ID, Name: a.Manifest.DisplayName(), Notify: a.Manifest.Notify}
		for _, in := range a.Manifest.Inbound {
			info.Inbound = append(info.Inbound, Declaration{AppID: a.ID, Prefix: in.Prefix, Path: in.Path, Fallback: in.Fallback})
		}
		list = append(list, info)
	}
	return list
}

func (c CoreApps) Invoke(ctx context.Context, appID, path string, userID int64, message []byte) (string, error) {
	declared := false
	for _, a := range c.List() {
		for _, d := range a.Inbound {
			declared = declared || (a.ID == appID && d.Path == path)
		}
	}
	if !declared {
		return "", fmt.Errorf("%s does not declare the inbound path %s", appID, path)
	}
	user, err := c.Auth.UserByID(ctx, userID)
	if err != nil {
		return "", err
	}
	addr, ok := c.Manager.Backend(appID)
	if !ok {
		return "", fmt.Errorf("the backend of %s is not running", appID)
	}
	ctx, cancel := context.WithTimeout(ctx, inboundTimeout)
	defer cancel()
	// bytes.Reader 让请求带 Content-Length（不少简单的 HTTP 服务器不支持 chunked 请求体）。
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+path, bytes.NewReader(message))
	if err != nil {
		return "", err
	}
	id := make([]byte, 8)
	rand.Read(id)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Moe-Trigger", "inbound")
	req.Header.Set("X-Moe-Request-Id", hex.EncodeToString(id))
	req.Header.Set("X-Moe-Role", "user")
	req.Header.Set("X-Moe-User-Id", strconv.FormatInt(user.ID, 10))
	req.Header.Set("X-Moe-User-Name", url.PathEscape(user.Username))
	req.Header.Set("X-Moe-Timezone", user.Timezone)
	started := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.Manager.Log(appID, "inbound "+path+" error: "+err.Error())
		return "", err
	}
	defer res.Body.Close()
	c.Manager.Log(appID, "inbound "+path+" "+res.Status+" ("+time.Since(started).Round(time.Millisecond).String()+")")
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode >= 300 {
		return "", fmt.Errorf("%s%s returned %d: %s", appID, path, res.StatusCode, truncate(string(body), 300))
	}
	return replyText(res.Header.Get("Content-Type"), body), nil
}

// replyText：JSON 的 reply 字段，或 text/plain 的正文；其他视为不回复。
func replyText(contentType string, body []byte) string {
	kind, _, _ := mime.ParseMediaType(contentType)
	switch kind {
	case "application/json":
		var payload struct {
			Reply any `json:"reply"`
		}
		if json.Unmarshal(body, &payload) == nil {
			s, _ := payload.Reply.(string)
			return s
		}
	case "text/plain":
		return string(body)
	}
	return ""
}

// truncate 按字符数截断。
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
