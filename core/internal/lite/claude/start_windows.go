package claude

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Never resolve bare bash.exe: Windows may route it to WSL. A custom
// installation can be selected with Claude Code's own override.
func gitBash() (string, error) {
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
				return filepath.Clean(path), nil
			}
		}
	}
	return "", errors.New("请安装 Git for Windows，或将 CLAUDE_CODE_GIT_BASH_PATH 设置为 Git Bash 的 bash.exe 绝对路径")
}

func claudeCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	exe, err := exec.LookPath("claude.exe")
	if err != nil {
		return nil, errors.New("找不到 Windows 版 claude.exe，请安装原生 Claude Code 并加入 PATH 后重启 moe zergit")
	}
	bash, err := gitBash()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(cmd.Environ(), "CLAUDE_CODE_GIT_BASH_PATH="+bash)
	return cmd, nil
}

// Claude 的子进程可能继承 stdout，单独结束 Claude 会让读取端一直等待。
func startIsolated(cmd *exec.Cmd) (func(), error) {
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
