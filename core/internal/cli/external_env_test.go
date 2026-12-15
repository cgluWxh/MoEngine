//go:build !windows

package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 外部应用（core 自己运行的）也能用 moe env：密钥放在 moe env 里，run 命令里用 $变量；
// moe_external.yaml 的 env 放不是密钥的配置，同名时 moe env 的覆盖它。
func TestExternalEnv(t *testing.T) {
	origin, core := startPlatform(t)
	ctx := context.Background()
	for name, admin := range map[string]bool{"boss": true, "ann": false} {
		_, err := core.Auth.CreateUser(ctx, name, "password-123", admin)
		must(t, err)
	}
	boss, bossOut := login(t, core, origin, "boss")
	ann, _ := login(t, core, origin, "ann")
	value, _ := roots.Load(core)
	root := value.(string)

	write(t, root, map[string]string{
		"apps/tunnel/moe_external.yaml": "run: exec sh -c 'printf \"%s|%s\" \"$TOKEN\" \"$MODE\" > \"$DATA_DIR/seen\"; exec sleep 300'\nenv:\n  MODE: from-yaml\n  TOKEN: from-yaml\n",
		"apps/ctl/moe_external.yaml":    "control:\n  start: 'true'\n  stop: 'true'\n",
		"apps/bare/moe_external.yaml":   "port: 45999\n",
	})
	core.Apps.Reload(ctx)
	seen := filepath.Join(root, "data", "apps", "tunnel", "seen")
	read := func(want string) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			if data, _ := os.ReadFile(seen); string(data) == want {
				return
			} else if time.Now().After(deadline) {
				t.Fatalf("seen = %q, want %q", data, want)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	read("from-yaml|from-yaml") // 还没设置 moe env

	// 设置后进程重启，moe env 的覆盖 yaml 里同名的，yaml 里别的照常生效。
	os.Remove(seen)
	bossOut.take()
	must(t, boss.EnvSet(ctx, "tunnel", map[string]string{"TOKEN": "s3cret"}))
	if got := bossOut.take(); !strings.Contains(got, "进程已重启") {
		t.Errorf("env set: %s", got)
	}
	read("s3cret|from-yaml")
	must(t, boss.EnvList(ctx, "tunnel"))
	if got := bossOut.take(); !strings.Contains(got, "TOKEN") || strings.Contains(got, "s3cret") {
		t.Errorf("env list: %s", got)
	}
	os.Remove(seen)
	must(t, boss.EnvRemove(ctx, "tunnel", []string{"TOKEN"}))
	read("from-yaml|from-yaml")

	// 不由 core 运行的（脚本方式、只代理）没有进程可以带环境变量；外部应用只有管理员能管。
	for _, id := range []string{"ctl", "bare"} {
		if err := boss.EnvSet(ctx, id, map[string]string{"A": "1"}); err == nil || !strings.Contains(err.Error(), "run") {
			t.Errorf("env set on %s: %v", id, err)
		}
	}
	if err := ann.EnvSet(ctx, "tunnel", map[string]string{"TOKEN": "x"}); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Errorf("a non-admin set env on an external app: %v", err)
	}
}
