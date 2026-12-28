package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// GitBash is empty when there is none. Never resolve bare bash.exe: Windows may
// route it to WSL. Claude Code's own override selects a custom installation.
func GitBash() string {
	var candidates []string
	if override := os.Getenv("CLAUDE_CODE_GIT_BASH_PATH"); override != "" {
		candidates = append(candidates, override)
	} else {
		if git, err := exec.LookPath("git.exe"); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(git), "..", "bin", "bash.exe"))
		}
		candidates = append(candidates,
			filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"))
	}
	for _, path := range candidates {
		if filepath.IsAbs(path) {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return filepath.Clean(path)
			}
		}
	}
	return ""
}

// Locate returns what starts an agent. npm puts a .cmd shim on PATH; run the
// script behind it, so that prompts never pass through cmd.exe expansion.
func Locate(name, pkg string) ([]string, error) {
	if exe, err := exec.LookPath(name + ".exe"); err == nil {
		return []string{exe}, nil
	}
	shim, err := exec.LookPath(name + ".cmd")
	if err != nil {
		return nil, err
	}
	script, err := npmScript(filepath.Dir(shim), name, pkg)
	if err != nil {
		return nil, err
	}
	node := filepath.Join(filepath.Dir(shim), "node.exe")
	if _, err := os.Stat(node); err != nil {
		if node, err = exec.LookPath("node.exe"); err != nil {
			return nil, err
		}
	}
	return []string{node, script}, nil
}

// Start 把进程放进 Job：子进程可能继承 stdout，单独结束主进程会让读取端一直等待。
// 返回的函数在进程结束后调用。
func Start(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	closeJob := func() { windows.CloseHandle(job) }
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		closeJob()
		return nil, err
	}
	// CommandContext 可能在 Start 返回前调用 Cancel，等待绑定完成。
	ready := make(chan struct{})
	cmd.Cancel = func() error {
		<-ready
		if err := windows.TerminateJobObject(job, 1); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	if err = cmd.Start(); err != nil {
		closeJob()
		return nil, err
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, process)
		windows.CloseHandle(process)
	}
	close(ready)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		closeJob()
		return nil, err
	}
	return closeJob, nil
}
