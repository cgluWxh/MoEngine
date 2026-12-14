// Package services 管理 moe-services 进程（通知、渠道、inbound），并把请求转发给它。
//
// 两个方向各有一个 token，都在 core 每次启动时随机生成：
//   - core → services：请求头 X-Moe-Services-Token（services 拒绝没有它的请求）；
//   - services → core：Authorization: Bearer $MOE_INTERNAL_TOKEN，只能调 /v1/services/...。
package services

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"moengine/core/internal/applog"
	"moengine/core/internal/supervisor"
)

// ProcessID 是 services 在 supervisor 和日志里的名字（日志：data/logs/moe-services.log）。
const ProcessID = "moe-services"

const TokenHeader = "X-Moe-Services-Token"

type Options struct {
	Dir         string // services/ 目录（含 moe_services 包）
	Python      string // Python 解释器
	Listen      string // 127.0.0.1:端口
	DataDir     string
	ConfigPath  string // config.json（渠道密钥）；不存在时为空
	InternalURL string
	Polling     bool // 是否轮询 iLink / Telegram
	Marker      string
}

type Services struct {
	URL           *url.URL
	token         string // core → services
	internalToken string // services → core
	sup           *supervisor.Supervisor
	proxy         *httputil.ReverseProxy
}

// New 只准备转发，不启动进程（测试或外部启动的 services 也用它）。
func New(target *url.URL, token, internalToken string) *Services {
	s := &Services{URL: target, token: token, internalToken: internalToken}
	s.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			h := pr.Out.Header
			// 浏览器和外部调用方的凭证、伪造的 X-Moe-* 都不转发；可信的头在 Forward 里设置。
			h.Del("Authorization")
			h.Del("Cookie")
			for name := range pr.In.Header {
				if strings.HasPrefix(http.CanonicalHeaderKey(name), "X-Moe-") {
					h.Del(name)
				}
			}
			for name, value := range trusted(pr.In) {
				h.Set(name, value)
			}
			h.Set(TokenHeader, s.token)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			w.Write([]byte(`{"error":"services_unavailable","message":"moe-services is not running"}` + "\n"))
		},
	}
	return s
}

// Start 生成 token、拉起 python -m moe_services，进程退出时由 supervisor 重启。
func Start(opts Options, log *applog.File) (*Services, error) {
	_, port, err := net.SplitHostPort(opts.Listen)
	if err != nil {
		return nil, err
	}
	portNum, err := strconv.Atoi(port)
	if err != nil {
		return nil, err
	}
	s := New(&url.URL{Scheme: "http", Host: opts.Listen}, NewToken("mos_"), NewToken("moi_"))
	polling := "1"
	if !opts.Polling {
		polling = "0"
	}
	s.sup = supervisor.New(opts.Marker)
	s.sup.Start(supervisor.Spec{
		AppID:      ProcessID,
		Dir:        opts.Dir,
		Command:    shellQuote(opts.Python) + " -m moe_services",
		Port:       portNum,
		HealthPath: "/healthz",
		Env: map[string]string{
			"DATA_DIR":            opts.DataDir,
			"MOE_CONFIG":          opts.ConfigPath,
			"MOE_SERVICES_TOKEN":  s.token,
			"MOE_INTERNAL_URL":    opts.InternalURL,
			"MOE_INTERNAL_TOKEN":  s.internalToken,
			"MOE_CHANNEL_POLLING": polling,
			"PYTHONUNBUFFERED":    "1",
		},
		Log: log,
	})
	return s, nil
}

// Stop 停止进程（New 创建的什么也不做）。
func (s *Services) Stop() {
	if s != nil && s.sup != nil {
		s.sup.StopAll()
	}
}

// Status 返回进程状态（New 创建的返回空）。
func (s *Services) Status() supervisor.Status {
	if s == nil || s.sup == nil {
		return supervisor.Status{}
	}
	return s.sup.Status(ProcessID)
}

// IsInternalToken 判断内部接口收到的 token 是不是 services 的。
func (s *Services) IsInternalToken(token string) bool {
	return s != nil && s.internalToken != "" && token == s.internalToken
}

type trustedKey struct{}

// Forward 把请求转给 services，并附上可信的头（X-Moe-User-Id、X-Moe-App-Id 等，由调用方决定）。
func (s *Services) Forward(w http.ResponseWriter, r *http.Request, headers map[string]string) {
	s.proxy.ServeHTTP(w, r.WithContext(withTrusted(r.Context(), headers)))
}

// NewToken 生成带前缀的随机 token。
func NewToken(prefix string) string {
	b := make([]byte, 24)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
