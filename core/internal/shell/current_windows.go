package shell

import (
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func commandLine() string { return windows.UTF16PtrToString(windows.GetCommandLine()) }

// current is the nearest shell above this process. One conversation can use
// several, and environment variables pass from one to the next.
var current = sync.OnceValue(func() Kind {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return Bash
	}
	defer windows.CloseHandle(snapshot)
	parents := map[uint32]windows.ProcessEntry32{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		parents[entry.ProcessID] = entry
	}
	pid := parents[uint32(os.Getpid())].ParentProcessID
	for range 4 {
		p, ok := parents[pid]
		if !ok {
			break
		}
		switch strings.ToLower(windows.UTF16ToString(p.ExeFile[:])) {
		case "pwsh.exe":
			return PowerShell
		case "powershell.exe":
			return Legacy
		case "bash.exe", "sh.exe", "zsh.exe", "cmd.exe":
			return Bash
		}
		pid = p.ParentProcessID
	}
	return Bash
})
