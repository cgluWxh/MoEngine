//go:build !unix

package claude

import "os/exec"

func isolate(cmd *exec.Cmd) { cmd.Cancel = func() error { return cmd.Process.Kill() } }
