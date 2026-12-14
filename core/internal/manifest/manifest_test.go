package manifest

import (
	"strings"
	"testing"
	"time"
)

func TestParseDefaults(t *testing.T) {
	m, err := Parse([]byte("name: notes\nrun: uv run app.py\nstatic: web/dist\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.Hosts, ","); got != "notes" {
		t.Errorf("hosts = %q", got)
	}
	if m.Health != "/" || m.KV.AppWrite != KVMembers || time.Duration(m.Stop.Timeout) != 10*time.Second {
		t.Errorf("defaults not applied: %+v", m)
	}
	if strings.Join(m.BackendPaths, ",") != "/api/*" {
		t.Errorf("backend_paths = %v", m.BackendPaths)
	}
	if m.Access != "" {
		t.Errorf("access should stay empty (owned by the database), got %q", m.Access)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"unknown field":      "name: a\nstatic: d\nport: 3000\n",
		"bad name":           "name: Bad_Name\nstatic: d\n",
		"bad callback":       "name: a\ncallbacks: ['/relative']\n",
		"bad access":         "name: a\nstatic: d\naccess: everyone\n",
		"static escapes":     "name: a\nstatic: ../x\n",
		"reserved path":      "name: a\nrun: x\nbackend_paths: [/_moe/*]\n",
		"star in middle":     "name: a\nrun: x\npublic_paths: [/a/*/b]\n",
		"cron without run":   "name: a\nstatic: d\ncron: [{schedule: '* * * * *', path: /x}]\n",
		"cron 6 fields":      "name: a\nrun: x\ncron: [{schedule: '0 * * * * *', path: /x}]\n",
		"cron bad tz":        "name: a\nrun: x\ncron: [{schedule: '0 * * * *', tz: Mars/Base, path: /x}]\n",
		"two fallbacks":      "name: a\nrun: x\ninbound: [{fallback: true, path: /a}, {fallback: true, path: /b}]\n",
		"duplicate prefix":   "name: a\nrun: x\ninbound: [{prefix: 'x ', path: /a}, {prefix: 'x ', path: /b}]\n",
		"origin with path":   "name: a\nrun: x\norigins: [https://a.com/x]\n",
		"health without run": "name: a\nstatic: d\nhealth: /h\n",
		"bad host":           "name: a\nstatic: d\nhosts: ['bad host']\n",
		"empty":              "",
	}
	for name, text := range cases {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAPIOnlyApp(t *testing.T) {
	m, err := Parse([]byte("name: gptweb\norigins: [https://chatgpt.com]\ncallbacks: [https://app.831.moe/auth/sso-callback.html]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.HasBackend() || m.Static != "" {
		t.Errorf("unexpected: %+v", m)
	}
}

func TestMatchPath(t *testing.T) {
	patterns := []string{"/api/*", "/healthz"}
	for path, want := range map[string]bool{
		"/api":       true,
		"/api/":      true,
		"/api/todos": true,
		"/apix":      false,
		"/healthz":   true,
		"/healthz/x": false,
		"/":          false,
	} {
		if got := MatchPath(patterns, path); got != want {
			t.Errorf("MatchPath(%q) = %v", path, got)
		}
	}
}
