// Package manifest 读取并检查 App 的 moe.yaml。
//
// 未知字段一律报错，方便 Agent 写错时立刻发现。字段的含义见 plans/2026-12-14-moe-v2.md。
package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const FileName = "moe.yaml"

var (
	namePattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	hostPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)
	cronKeyPattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)
)

// 平台占用的路径前缀，App 不能把它们声明为 backend_paths 或 public_paths 之外的用途。
var reservedPrefixes = []string{"/_moe/"}

type Access string

const (
	AccessPublic  Access = "public"
	AccessLogin   Access = "login"
	AccessPrivate Access = "private"
)

type KVWrite string

const (
	KVAnyone  KVWrite = "anyone"
	KVLogin   KVWrite = "login"
	KVMembers KVWrite = "members"
)

type Manifest struct {
	Name        string   `yaml:"name"`
	Title       string   `yaml:"title"` // 显示名，如通知标题前缀；默认用 name
	Hosts       []string `yaml:"hosts"`
	Access      Access   `yaml:"access"` // 空表示由数据库决定
	PublicPaths []string `yaml:"public_paths"`
	Run         string   `yaml:"run"`
	Health      string   `yaml:"health"`
	Build       string   `yaml:"build"`
	// Dev 是 moe dev 用的前端开发服务器命令（监听 $PORT）；线上忽略。
	Dev          string    `yaml:"dev"`
	Static       string    `yaml:"static"`
	Open         string    `yaml:"open"` // Lite file handler: text, image, media or pdf.
	SPA          bool      `yaml:"spa"`
	BackendPaths []string  `yaml:"backend_paths"`
	KV           KV        `yaml:"kv"`
	Cron         []Cron    `yaml:"cron"`
	Inbound      []Inbound `yaml:"inbound"`
	// Notify 声明这个 App 会发通知：只有声明了才能调用 /v1/notify，也才会出现在用户的通知来源列表里。
	Notify    bool       `yaml:"notify"`
	Origins   []string   `yaml:"origins"`
	Callbacks []string   `yaml:"callbacks"`
	Stop      StopConfig `yaml:"stop"`
}

type KV struct {
	AppWrite KVWrite `yaml:"app_write"`
}

type Cron struct {
	Name     string `yaml:"name"`
	Schedule string `yaml:"schedule"`
	TZ       string `yaml:"tz"`
	Path     string `yaml:"path"`
}

type Inbound struct {
	Prefix   string `yaml:"prefix"`
	Fallback bool   `yaml:"fallback"`
	Path     string `yaml:"path"`
}

type StopConfig struct {
	Timeout Duration `yaml:"timeout"`
}

// Duration 接受 "10s"、"1m" 这样的写法。
type Duration time.Duration

func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var text string
	if err := node.Decode(&text); err != nil {
		return err
	}
	value, err := time.ParseDuration(text)
	if err != nil {
		return fmt.Errorf("invalid duration %q", text)
	}
	*d = Duration(value)
	return nil
}

// HasBackend 表示 App 有需要常驻的进程。
func (m *Manifest) HasBackend() bool { return m.Run != "" }

// Load 读取目录下的 moe.yaml。dirName 是 App 目录名，必须和 name 一致。
func Load(dir, dirName string) (*Manifest, error) {
	data, err := os.ReadFile(dir + "/" + FileName)
	if err != nil {
		return nil, err
	}
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if dirName != "" && m.Name != dirName {
		return nil, fmt.Errorf("name %q does not match directory %q", m.Name, dirName)
	}
	return m, nil
}

// Parse 解析并检查 moe.yaml，填好默认值。
func Parse(data []byte) (*Manifest, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var m Manifest
	if err := decoder.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("moe.yaml is empty")
		}
		return nil, fmt.Errorf("moe.yaml: %w", err)
	}
	if err := m.normalize(); err != nil {
		return nil, fmt.Errorf("moe.yaml: %w", err)
	}
	return &m, nil
}

// ValidName 表示 name 可以用作 App ID。
func ValidName(name string) bool { return namePattern.MatchString(name) && !reserved(name) }

func reserved(name string) bool { return name == "moe-notify" || name == "moengine-console" }

func (m *Manifest) normalize() error {
	if !namePattern.MatchString(m.Name) {
		return fmt.Errorf("name %q must be 1-40 lowercase letters, digits or '-'", m.Name)
	}
	if reserved(m.Name) {
		return fmt.Errorf("name %q is reserved by the platform", m.Name)
	}
	if len(m.Hosts) == 0 {
		m.Hosts = []string{m.Name}
	}
	seen := map[string]bool{}
	for i, host := range m.Hosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if !hostPattern.MatchString(host) {
			return fmt.Errorf("invalid host %q", host)
		}
		if seen[host] {
			return fmt.Errorf("duplicate host %q", host)
		}
		seen[host] = true
		m.Hosts[i] = host
	}
	switch m.Access {
	case "", AccessPublic, AccessLogin, AccessPrivate:
	default:
		return fmt.Errorf("access must be public, login or private")
	}
	for i, pattern := range m.PublicPaths {
		clean, err := checkPathPattern(pattern)
		if err != nil {
			return fmt.Errorf("public_paths: %w", err)
		}
		m.PublicPaths[i] = clean
	}
	// 既没有 run 也没有 static 的 App 只有平台接口（/_moe/v1、/_moe/auth/*），例如用户脚本的数据存储。
	if m.Run == "" {
		if m.Health != "" || len(m.BackendPaths) > 0 || m.Stop.Timeout != 0 {
			return errors.New("health, backend_paths and stop need run")
		}
		if len(m.Cron) > 0 || len(m.Inbound) > 0 {
			return errors.New("cron and inbound need run")
		}
	}
	if m.Health == "" {
		m.Health = "/"
	} else if !strings.HasPrefix(m.Health, "/") {
		return fmt.Errorf("health must start with /")
	}
	if m.Static != "" {
		clean := path.Clean(m.Static)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("static must be a path inside the app")
		}
		m.Static = clean
	}
	if m.Run != "" && m.Static != "" && len(m.BackendPaths) == 0 {
		m.BackendPaths = []string{"/api/*"}
	}
	for i, pattern := range m.BackendPaths {
		clean, err := checkPathPattern(pattern)
		if err != nil {
			return fmt.Errorf("backend_paths: %w", err)
		}
		m.BackendPaths[i] = clean
	}
	switch m.KV.AppWrite {
	case "":
		m.KV.AppWrite = KVMembers
	case KVAnyone, KVLogin, KVMembers:
	default:
		return fmt.Errorf("kv.app_write must be anyone, login or members")
	}
	for i := range m.Cron {
		c := &m.Cron[i]
		if strings.TrimSpace(c.Schedule) == "" || !strings.HasPrefix(c.Path, "/") {
			return fmt.Errorf("cron[%d]: schedule and a path starting with / are required", i)
		}
		if len(strings.Fields(c.Schedule)) != 5 {
			return fmt.Errorf("cron[%d]: schedule must have 5 fields", i)
		}
		if c.Name != "" && !cronKeyPattern.MatchString(c.Name) {
			return fmt.Errorf("cron[%d]: invalid name %q", i, c.Name)
		}
		if c.TZ != "" {
			if _, err := time.LoadLocation(c.TZ); err != nil {
				return fmt.Errorf("cron[%d]: unknown tz %q", i, c.TZ)
			}
		}
	}
	fallbacks := 0
	prefixes := map[string]bool{}
	for i, in := range m.Inbound {
		if !strings.HasPrefix(in.Path, "/") {
			return fmt.Errorf("inbound[%d]: path must start with /", i)
		}
		switch {
		case in.Fallback && in.Prefix != "":
			return fmt.Errorf("inbound[%d]: a fallback cannot have a prefix", i)
		case in.Fallback:
			fallbacks++
		case in.Prefix == "":
			return fmt.Errorf("inbound[%d]: prefix or fallback is required", i)
		case prefixes[in.Prefix]:
			return fmt.Errorf("inbound[%d]: duplicate prefix %q", i, in.Prefix)
		default:
			prefixes[in.Prefix] = true
		}
	}
	if fallbacks > 1 {
		return errors.New("inbound: at most one fallback")
	}
	for _, origin := range m.Origins {
		if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") || strings.Count(origin, "/") != 2 {
			return fmt.Errorf("origins: %q must look like https://example.com", origin)
		}
	}
	for _, callback := range m.Callbacks {
		u, err := url.Parse(callback)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Fragment != "" || u.User != nil {
			return fmt.Errorf("callbacks: %q must be an absolute http(s) URL without fragment", callback)
		}
	}
	if m.Stop.Timeout < 0 || time.Duration(m.Stop.Timeout) > 5*time.Minute {
		return errors.New("stop.timeout must be between 0 and 5m")
	}
	if m.Stop.Timeout == 0 {
		m.Stop.Timeout = Duration(10 * time.Second)
	}
	return nil
}

// checkPathPattern 接受 "/exact" 或 "/prefix/*"。
func checkPathPattern(pattern string) (string, error) {
	if !strings.HasPrefix(pattern, "/") {
		return "", fmt.Errorf("%q must start with /", pattern)
	}
	body := strings.TrimSuffix(pattern, "*")
	if strings.Contains(body, "*") {
		return "", fmt.Errorf("%q: * is only allowed at the end", pattern)
	}
	for _, reserved := range reservedPrefixes {
		if strings.HasPrefix(body, reserved) || body+"/" == reserved {
			return "", fmt.Errorf("%q is reserved by the platform", pattern)
		}
	}
	return pattern, nil
}

// MatchPath 判断请求路径是否匹配一组 checkPathPattern 接受的模式。
func MatchPath(patterns []string, requestPath string) bool {
	for _, pattern := range patterns {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(requestPath, prefix) || requestPath+"/" == prefix {
				return true
			}
		} else if requestPath == pattern {
			return true
		}
	}
	return false
}

// DisplayName 返回 title，没有时返回 name。
func (m *Manifest) DisplayName() string {
	if m.Title != "" {
		return m.Title
	}
	return m.Name
}
