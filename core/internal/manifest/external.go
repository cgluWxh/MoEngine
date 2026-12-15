package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// ExternalFileName 是外部应用（不属于 MoEngine 体系的程序）的配置，放在 apps/<id>/ 下。
const ExternalFileName = "moe_external.yaml"

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// CheckEnvName 检查环境变量名：合法，并且不和平台注入的变量冲突（PORT、DATA_DIR、MOE_*）。
func CheckEnvName(name string) error {
	if !envNamePattern.MatchString(name) {
		return fmt.Errorf("invalid env name %q", name)
	}
	if name == "PORT" || name == "DATA_DIR" || strings.HasPrefix(name, "MOE_") {
		return fmt.Errorf("env %s is reserved", name)
	}
	return nil
}

// External 描述一个外部应用：core 只负责反向代理，可选地启停进程。
type External struct {
	Hosts  []string `yaml:"hosts"`
	Port   int      `yaml:"port"`
	Access Access   `yaml:"access"`
	Health string   `yaml:"health"`

	// 进程管理（都不写 = 只反向代理）：Run 由 core 直接管；Control 调用现有脚本。
	Run     string   `yaml:"run"`
	Control *Control `yaml:"control"`
	// AutoStart 只用于 control：false 时 core 启动时不自己执行 start（开机顺序由原来的启动脚本负责），
	// 只有手动 start / enable 才会。默认 true。
	AutoStart *bool             `yaml:"autostart"`
	Dir       string            `yaml:"dir"`
	Env       map[string]string `yaml:"env"`
	LogFile   string            `yaml:"log_file"`
	Stop      StopConfig        `yaml:"stop"`
}

// Control 是脚本方式的三条命令。
type Control struct {
	Start  string `yaml:"start"`
	Stop   string `yaml:"stop"`
	Status string `yaml:"status"`
}

// StartOnBoot 表示 core 启动时，脚本方式的服务没在运行就执行 start。
func (e *External) StartOnBoot() bool { return e.AutoStart == nil || *e.AutoStart }

// HasProxy 表示要反向代理：写了 access。只写 port 的应用只是占着这个端口（显示、冲突检查、状态检查），
// 没有域名，也不对外转发；要对外暴露必须显式写 access，避免把原本只在本机的服务误公开。
func (e *External) HasProxy() bool { return e.Access != "" }

// LoadExternal 读取 dir 下的 moe_external.yaml。id 是目录名。
func LoadExternal(dir, id string) (*External, error) {
	data, err := os.ReadFile(filepath.Join(dir, ExternalFileName))
	if err != nil {
		return nil, err
	}
	e, err := ParseExternal(data, id)
	if err != nil {
		return nil, err
	}
	// 相对路径按应用目录解析。
	if e.Dir == "" {
		e.Dir = dir
	} else if !filepath.IsAbs(e.Dir) {
		e.Dir = filepath.Join(dir, e.Dir)
	}
	if e.LogFile != "" && !filepath.IsAbs(e.LogFile) {
		e.LogFile = filepath.Join(dir, e.LogFile)
	}
	return e, nil
}

// ParseExternal 解析并检查配置。未知字段报错。
func ParseExternal(data []byte, id string) (*External, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var e External
	if err := decoder.Decode(&e); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", ExternalFileName, err)
	}
	if err := e.normalize(id); err != nil {
		return nil, fmt.Errorf("%s: %w", ExternalFileName, err)
	}
	return &e, nil
}

func (e *External) normalize(id string) error {
	if !ValidName(id) {
		return fmt.Errorf("directory name %q must be 1-40 lowercase letters, digits or '-'", id)
	}
	if e.Run != "" && e.Control != nil {
		return errors.New("run and control cannot be used together")
	}
	if e.AutoStart != nil && e.Control == nil {
		return errors.New("autostart is only for control")
	}
	if e.Control != nil && (strings.TrimSpace(e.Control.Start) == "" || strings.TrimSpace(e.Control.Stop) == "") {
		return errors.New("control needs both start and stop")
	}
	if e.Port != 0 && (e.Port < 1 || e.Port > 65535) {
		return errors.New("port must be between 1 and 65535")
	}
	if e.Access != "" || len(e.Hosts) > 0 || e.Health != "" {
		if e.Access == "" {
			return errors.New("hosts and health need access (public, login or private)")
		}
		if e.Port == 0 {
			return errors.New("access needs port")
		}
		switch e.Access {
		case AccessPublic, AccessLogin, AccessPrivate:
		default:
			return errors.New("access must be public, login or private")
		}
		if len(e.Hosts) == 0 {
			e.Hosts = []string{id}
		}
		seen := map[string]bool{}
		for i, host := range e.Hosts {
			host = strings.ToLower(strings.TrimSpace(host))
			if !hostPattern.MatchString(host) {
				return fmt.Errorf("invalid host %q", host)
			}
			if seen[host] {
				return fmt.Errorf("duplicate host %q", host)
			}
			seen[host] = true
			e.Hosts[i] = host
		}
		switch {
		case e.Health == "":
			e.Health = "/"
		case !strings.HasPrefix(e.Health, "/"):
			return errors.New("health must start with /")
		}
	}
	if e.Run == "" && len(e.Env) > 0 {
		return errors.New("env needs run")
	}
	for name := range e.Env {
		if err := CheckEnvName(name); err != nil {
			return err
		}
	}
	if e.LogFile != "" && e.Run != "" {
		return errors.New("log_file is for control; run writes data/logs/<id>.log")
	}
	if e.Stop.Timeout < 0 || time.Duration(e.Stop.Timeout) > 5*time.Minute {
		return errors.New("stop.timeout must be between 0 and 5m")
	}
	if e.Stop.Timeout == 0 {
		e.Stop.Timeout = Duration(10 * time.Second)
	}
	return nil
}

// Synthesize 把外部应用表示成 Manifest，让访问控制、域名占用和 supervisor 沿用同一套代码。
// 只有 run 方式才有 Run（也就是 HasBackend）。
func (e *External) Synthesize(id string) *Manifest {
	m := &Manifest{Name: id, Hosts: e.Hosts, Access: e.Access, Health: e.Health, Run: e.Run, Stop: e.Stop, KV: KV{AppWrite: KVMembers}}
	if m.Health == "" {
		m.Health = "/"
	}
	return m
}
