//go:build !linux && !windows

package supervisor

import "syscall"

// procAttr 让子进程自成进程组。这些系统没有 Pdeathsig。
func procAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
