package supervisor

import "syscall"

// procAttr 让子进程自成进程组，core 异常退出时内核会杀掉它。
func procAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
