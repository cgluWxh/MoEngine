package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary stands in for moe, run by each real shell.
func TestMain(m *testing.M) {
	if os.Getenv("SHELL_TEST_CHILD") == "" {
		os.Exit(m.Run())
	}
	if Check() != nil {
		fmt.Printf("%d refused", current())
		return
	}
	value, err := Value(os.Args[len(os.Args)-1], 1<<20)
	fmt.Printf("%d %s %v", current(), strings.TrimSpace(value), err)
}

func TestRealShells(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const json = `{"find":"积分 饱和"}`
	const pipe = "@'\n" + json + "\n'@ | & $env:MOE_CLI -"
	for _, c := range []struct {
		shell, script, want string
	}{
		{"pwsh.exe", `& $env:MOE_CLI '` + json + `'`, "1 " + json + " <nil>"},
		{"pwsh.exe", pipe, "1 " + json + " <nil>"},
		{"powershell.exe", `& $env:MOE_CLI '` + json + `'`, "2 refused"},
		// 5.1 can split even escaped JSON at spaces. Test the short form
		// separately and pass the full Chinese search phrase through stdin.
		{"powershell.exe", `& $env:MOE_CLI '{\"find\":\"积分\"}'`, `2 {"find":"积分"} <nil>`},
		{"powershell.exe", utf8Pipe + "\n" + pipe, "2 " + json + " <nil>"},
	} {
		path, err := exec.LookPath(c.shell)
		if err != nil {
			t.Log("skipped:", err)
			continue
		}
		script := filepath.Join(t.TempDir(), "run.ps1")
		// Windows PowerShell needs the mark to read a script as UTF-8.
		if err := os.WriteFile(script, []byte("\ufeff"+c.script), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), path, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script)
		cmd.Env = append(cmd.Environ(), "SHELL_TEST_CHILD=1", "MOE_CLI="+filepath.ToSlash(exe))
		out, err := cmd.Output()
		if err != nil || strings.TrimSpace(string(out)) != c.want {
			t.Errorf("%s %s:\n got %s %v\nwant %s", c.shell, c.script, out, err, c.want)
		}
	}
}
