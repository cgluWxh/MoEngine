//go:build !windows

package dev

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"moengine/core/internal/manifest"
)

// envFile 读项目里的 .moe/env（KEY=value，每行一个，# 开头是注释），模拟线上 moe env 设置的环境变量。
// .moe/ 自带 .gitignore，不会被提交；每次启动进程时重新读，改了之后按 r 重启就生效。
type envFile struct{ path string }

func (e envFile) AppEnv(context.Context, string) (map[string]string, error) {
	file, err := os.Open(e.path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	env := map[string]string{}
	scanner := bufio.NewScanner(file)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		name, value, found := strings.Cut(text, "=")
		name = strings.TrimSpace(name)
		if !found {
			return nil, fmt.Errorf("%s:%d: expected KEY=value", e.path, line)
		}
		if err := manifest.CheckEnvName(name); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", e.path, line, err)
		}
		env[name] = value
	}
	return env, scanner.Err()
}
