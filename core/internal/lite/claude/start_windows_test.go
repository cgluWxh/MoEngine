package claude

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeExecutable(t *testing.T) {
	root := t.TempDir()
	npm := filepath.Join(root, "中文 npm")
	native := filepath.Join(root, "native")
	appData := filepath.Join(root, "AppData", "Roaming")
	t.Setenv("USERPROFILE", root)
	t.Setenv("APPDATA", appData)
	t.Setenv("PATH", npm+";"+native)
	put := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(npm, "claude.cmd"))
	if _, err := claudeExecutable(); err == nil {
		t.Fatal("a shim alone must not be executed")
	}
	packaged := filepath.Join(npm, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	// Add candidates from lowest to highest priority, keeping previous ones.
	for _, want := range []string{
		filepath.Join(appData, "npm", "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe"),
		filepath.Join(root, ".local", "bin", "claude.exe"),
		packaged,
		filepath.Join(native, "claude.exe"),
	} {
		put(want)
		if got, err := claudeExecutable(); err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
}
