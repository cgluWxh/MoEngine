package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitBashOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Git Bash", "bash.exe")
	t.Setenv("CLAUDE_CODE_GIT_BASH_PATH", path)
	if got := GitBash(); got != "" {
		t.Fatal("missing override accepted", got)
	}
	put(t, path, "")
	if got := GitBash(); got != path {
		t.Fatal(got)
	}
}

func TestGitBashWorkspace(t *testing.T) {
	bash := GitBash()
	if bash == "" {
		t.Skip("no Git Bash")
	}
	dir := filepath.Join(t.TempDir(), "中文 project")
	put(t, filepath.Join(dir, "here.txt"), "selected")
	cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc", "-c", `"$MOE_CLI" --version && cat here.txt`)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "MOE_CLI="+filepath.ToSlash(bash))
	if out, err := cmd.CombinedOutput(); err != nil || !strings.HasSuffix(string(out), "selected") {
		t.Fatalf("Git Bash cwd: %v %s", err, out)
	}
}

func TestLocate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 npm")
	t.Setenv("PATH", dir)
	put(t, filepath.Join(dir, "codex.cmd"), "")
	if _, err := Locate("codex", "@openai/codex"); err == nil {
		t.Fatal("a shim alone must not be executed")
	}
	root := filepath.Join(dir, "node_modules", "@openai", "codex")
	put(t, filepath.Join(root, "package.json"), `{"bin":{"codex":"bin/codex.js"}}`)
	put(t, filepath.Join(dir, "node.exe"), "")
	want := []string{filepath.Join(dir, "node.exe"), filepath.Join(root, "bin", "codex.js")}
	if got, err := Locate("codex", "@openai/codex"); err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	put(t, filepath.Join(dir, "codex.exe"), "")
	if got, err := Locate("codex", "@openai/codex"); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
