package manifest

import (
	"strings"
	"testing"
)

func TestParseExternal(t *testing.T) {
	e, err := ParseExternal([]byte("hosts: [Music]\nport: 4533\naccess: public\nrun: ./navidrome\nenv: {ND_ADDRESS: 127.0.0.1}\n"), "navidrome")
	if err != nil {
		t.Fatal(err)
	}
	if e.Hosts[0] != "music" || e.Health != "/" || !e.HasProxy() {
		t.Errorf("%+v", e)
	}
	m := e.Synthesize("navidrome")
	if !m.HasBackend() || m.Access != AccessPublic {
		t.Errorf("%+v", m)
	}

	// 没有端口：纯进程管理，没有域名。
	e, err = ParseExternal([]byte("control:\n  start: /etc/init.d/frpc start\n  stop: /etc/init.d/frpc stop\n"), "frpc")
	if err != nil || e.HasProxy() || e.Hosts != nil || e.Synthesize("frpc").HasBackend() {
		t.Errorf("%+v %v", e, err)
	}
	// autostart 只用于 control，默认 true。
	if e, err = ParseExternal([]byte("autostart: false\ncontrol: {start: a, stop: b}\n"), "ssh"); err != nil || e.StartOnBoot() {
		t.Errorf("autostart false: %+v %v", e, err)
	}
	if e, _ = ParseExternal([]byte("control: {start: a, stop: b}\n"), "ssh"); !e.StartOnBoot() {
		t.Error("autostart should default to true")
	}
	if _, err = ParseExternal([]byte("autostart: false\nrun: x\n"), "ssh"); err == nil {
		t.Error("autostart with run accepted")
	}
	// 只代理。
	if e, err = ParseExternal([]byte("port: 8080\naccess: login\n"), "web"); err != nil || e.Hosts[0] != "web" {
		t.Errorf("%+v %v", e, err)
	}

	// 只占端口：没有代理、域名和健康检查。
	if e, err = ParseExternal([]byte("port: 1080\nrun: ./ss\n"), "ss"); err != nil || e.HasProxy() || e.Port != 1080 || len(e.Hosts) != 0 || e.Health != "" {
		t.Errorf("port only: %+v %v", e, err)
	}
	if e, err = ParseExternal([]byte("port: 8080\naccess: login\n"), "web"); err != nil || !e.HasProxy() {
		t.Errorf("proxy: %+v %v", e, err)
	}

	for name, bad := range map[string]string{
		"hosts no access":   "port: 1000\nhosts: [a]\n",
		"health no access":  "port: 1000\nhealth: /x\n",
		"bad access":        "port: 1000\naccess: maybe\n",
		"hosts no port":     "hosts: [a]\nrun: x\n",
		"access no port":    "access: public\nrun: x\n",
		"run and control":   "run: x\ncontrol: {start: a, stop: b}\n",
		"control no stop":   "control: {start: a}\n",
		"env without run":   "env: {A: b}\n",
		"reserved env":      "run: x\nenv: {PORT: '1'}\n",
		"log_file with run": "run: x\nlog_file: /tmp/x\n",
		"unknown field":     "port: 1000\naccess: public\nbuild: make\n",
		"bad port":          "port: 70000\naccess: public\n",
		"bad host":          "port: 1000\naccess: public\nhosts: ['a b']\n",
	} {
		if _, err := ParseExternal([]byte(bad), "app"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseExternal([]byte("run: x\n"), "Bad_Name"); err == nil || !strings.Contains(err.Error(), "directory name") {
		t.Errorf("bad directory name: %v", err)
	}
}
