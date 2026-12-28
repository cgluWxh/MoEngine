package claude

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"moengine/core/internal/lite/agent"
)

func claudeExecutable() (string, error) {
	if exe, err := exec.LookPath("claude.exe"); err == nil {
		return exe, nil
	}
	// npm exposes a .cmd shim on PATH. Launch the packaged binary directly
	// so prompts and other arguments never pass through cmd.exe expansion.
	npmExe := func(prefix string) string {
		return filepath.Join(prefix, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	}
	var candidates []string
	if shim, err := exec.LookPath("claude.cmd"); err == nil && filepath.IsAbs(shim) {
		candidates = append(candidates, npmExe(filepath.Dir(shim)))
	}
	candidates = append(candidates,
		filepath.Join(os.Getenv("USERPROFILE"), ".local", "bin", "claude.exe"),
		npmExe(filepath.Join(os.Getenv("APPDATA"), "npm")))
	for _, exe := range candidates {
		if !filepath.IsAbs(exe) {
			continue
		}
		if info, err := os.Stat(exe); err == nil && info.Mode().IsRegular() {
			return exe, nil
		}
	}
	return "", errors.New("找不到 claude.exe，请将原生安装目录或 npm 全局目录加入 PATH，确认 npm 包内有 bin\\claude.exe 后重启 moe zergit")
}

func claudeCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	exe, err := claudeExecutable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	// Without Git Bash, Claude Code runs commands in PowerShell.
	if bash := agent.GitBash(); bash != "" {
		cmd.Env = append(cmd.Environ(), "CLAUDE_CODE_GIT_BASH_PATH="+bash)
	}
	return cmd, nil
}

func installed() bool {
	_, err := claudeExecutable()
	return err == nil
}
