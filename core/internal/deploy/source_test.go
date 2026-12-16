package deploy

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSourceFiles(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"moe.yaml":              "name: a",
		".gitignore":            "dist/\n*.log\n",
		"src/main.js":           "x",
		"dist/app.js":           "built",
		"debug.log":             "log",
		"sub/.gitignore":        "secret.txt\n",
		"sub/secret.txt":        "s",
		"sub/keep.txt":          "k",
		"node_modules/a/i.js":   "m",
		".env":                  "KEY=1",
		".env.local":            "KEY=2",
		".git/config":           "x",
		".moe/dev/data":         "x",
		"pkg/__pycache__/a.pyc": "x",
	})
	ctx := context.Background()

	got, err := sourceFiles(ctx, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	want := []string{".gitignore", "moe.yaml", "src/main.js", "sub/.gitignore", "sub/keep.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("default files = %v, want %v", got, want)
	}

	all, err := sourceFiles(ctx, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dist/app.js", "debug.log", "sub/secret.txt", "node_modules/a/i.js", "pkg/__pycache__/a.pyc"} {
		if !slices.Contains(all, name) {
			t.Errorf("--all is missing %s: %v", name, all)
		}
	}
	for _, name := range []string{".env", ".env.local", ".git/config", ".moe/dev/data"} {
		if slices.Contains(all, name) {
			t.Errorf("--all must not include %s", name)
		}
	}
}

func TestSourceArchive(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"moe.yaml": "name: a", "a.txt": "hello", ".gitignore": "x\n", "x": "y"})
	if err := os.Symlink("a.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	d := New(Options{DataDir: t.TempDir()})
	path, count, err := d.SourceArchive(context.Background(), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zipped, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	reader := tar.NewReader(zipped)
	for {
		h, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	slices.Sort(names)
	if want := []string{".gitignore", "a.txt", "link", "moe.yaml"}; !slices.Equal(names, want) || count != len(want) {
		t.Fatalf("archive = %v (count %d), want %v", names, count, want)
	}
}
