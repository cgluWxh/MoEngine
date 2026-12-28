//go:build !windows

package agent

import (
	"os/exec"
	"syscall"
)

// Start runs a command in its own group: a stop also ends tools still holding
// the stdout pipe. Call the result after the process has ended.
func Start(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return func() {}, cmd.Start()
}

// GitBash matters only on Windows.
func GitBash() string { return "" }

func Locate(name, _ string) ([]string, error) {
	exe, err := exec.LookPath(name)
	return []string{exe}, err
}
