//go:build !windows

package claude

import (
	"context"
	"os/exec"
)

func claudeCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, "claude", args...), nil
}

func startIsolated(cmd *exec.Cmd) (func(), error) {
	isolate(cmd)
	return func() {}, cmd.Start()
}
