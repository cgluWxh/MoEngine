package main

import (
	"archive/zip"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPreinstalledDiff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := filepath.Join(home, ".moe")
	local := filepath.Join(root, "preinstalled", "text-editor")
	base := filepath.Join(root, "preinstalled-base")
	for _, dir := range []string{local, base, filepath.Join(local, "vendor"), filepath.Join(local, ".git")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	args := []string{"diff", "text-editor"}
	if err := runPreinstalled(args, &out); err == nil || !strings.Contains(err.Error(), "--base") {
		t.Fatalf("unknown baseline: %v", err)
	}
	if err := runPreinstalled([]string{"diff", "../escape"}, &out); err == nil {
		t.Fatal("accepted invalid name")
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	if err := z.AddFS(fstest.MapFS{
		"editor.js": {Data: []byte("old\n")},
		"old.css":   {Data: []byte("removed\n")},
		"same":      {Data: []byte("same")},
	}); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "text-editor.zip"), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"editor.js": "new\n", "new.css": "added\n", "vendor/lib.js": "minified", "same": "same", ".git/config": "ignored"} {
		if err := os.WriteFile(filepath.Join(local, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(extra ...string) string {
		t.Helper()
		out.Reset()
		if err := runPreinstalled(append(args, extra...), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := check("--base", local); got != "No changes.\n" {
		t.Fatal(got)
	}
	const summary = "M\teditor.js\nA\tnew.css\nD\told.css\nA\tvendor/lib.js\n"
	if got := check("--stat"); got != summary {
		t.Fatal(got)
	}
	if _, err := exec.LookPath("git"); err == nil {
		got := check()
		for _, s := range []string{summary, "-old\n+new", "+added", "-removed"} {
			if !strings.Contains(got, s) {
				t.Fatalf("missing %q in %s", s, got)
			}
		}
		if strings.Contains(got, "minified") {
			t.Fatal(got)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if got := check(); !strings.HasPrefix(got, summary+"Git unavailable") {
		t.Fatal(got)
	}
}
