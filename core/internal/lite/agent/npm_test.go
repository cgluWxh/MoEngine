package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNpmScript(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "中文 npm")
	root := filepath.Join(dir, "node_modules", "@openai", "codex")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := npmScript(dir, "codex", "@openai/codex"); err == nil {
		t.Fatal("found a missing package")
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"bin":{"codex":"bin/codex.js"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := npmScript(dir, "codex", "@openai/codex"); err != nil || got != filepath.Join(root, "bin", "codex.js") {
		t.Fatal(got, err)
	}
	if _, err := npmScript(dir, "pi", "@openai/codex"); err == nil {
		t.Fatal("wrong command")
	}
}
