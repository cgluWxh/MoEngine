//go:build !windows

package claude

import "os/exec"

func startIsolated(cmd *exec.Cmd) (func(), error) {
	isolate(cmd)
	return func() {}, cmd.Start()
}
