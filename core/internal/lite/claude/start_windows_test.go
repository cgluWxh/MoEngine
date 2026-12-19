package claude

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestCancelProcessTree(t *testing.T) {
	const key = "MOE_TEST_PROCESS_ROLE"
	const run = "-test.run=^TestCancelProcessTree$"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	switch os.Getenv(key) {
	case "child":
		fmt.Println(os.Getpid())
		time.Sleep(30 * time.Second)
		return
	case "parent":
		t.Setenv(key, "child")
		child := exec.Command(exe, run)
		child.Stdout = os.Stdout
		if err := child.Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Setenv(key, "parent")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, run)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cleanup, err := startIsolated(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var pid uint32
	_, err = fmt.Fscan(bufio.NewReader(out), &pid)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	cancel()
	_ = cmd.Wait()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if status, err := windows.WaitForSingleObject(h, 3000); err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatalf("child still running: status=%d err=%v", status, err)
	}
}
