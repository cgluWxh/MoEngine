//go:build unix

package claude

import (
	"os/exec"
	"syscall"
)

// A stop also terminates tools still holding the stdout pipe.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
