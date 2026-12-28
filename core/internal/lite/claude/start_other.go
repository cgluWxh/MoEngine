//go:build !windows

package claude

import (
	"context"
	"os/exec"
)

func claudeCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "claude", args...), nil
}

func installed() bool {
	_, err := exec.LookPath("claude")
	return err == nil
}
