package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitBashOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Git Bash", "bash.exe")
	t.Setenv("CLAUDE_CODE_GIT_BASH_PATH", path)
	if _, err := gitBash(); err == nil {
		t.Fatal("invalid override silently ignored")
	}
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := gitBash(); err != nil || got != path {
		t.Fatalf("got %q: %v", got, err)
	}
}

func TestGitBashWorkspace(t *testing.T) {
	bash, err := gitBash()
	if err != nil {
		t.Skip(err)
	}
	dir := filepath.Join(t.TempDir(), "中文 project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "here.txt"), []byte("selected"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", "-c", `"$MOE_CLI" --version && cat here.txt`)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "MOE_CLI="+filepath.ToSlash(bash))
	if out, err := cmd.CombinedOutput(); err != nil || !strings.HasSuffix(string(out), "selected") {
		t.Fatalf("Git Bash cwd: %v %s", err, out)
	}
}
