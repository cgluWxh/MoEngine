package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func tarGz(t *testing.T, entries []tar.Header, bodies map[string]string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	zipped := gzip.NewWriter(&buf)
	w := tar.NewWriter(zipped)
	for _, h := range entries {
		h := h
		h.Size = int64(len(bodies[h.Name]))
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(bodies[h.Name]))
	}
	w.Close()
	zipped.Close()
	return bytes.NewReader(buf.Bytes())
}

func TestExtractSource(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	archive := tarGz(t, []tar.Header{
		{Name: "moe.yaml", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "src/a.txt", Typeflag: tar.TypeReg, Mode: 0o755},
		{Name: "ok", Typeflag: tar.TypeSymlink, Linkname: "src/a.txt"},
		{Name: "escape", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"},
		{Name: "abs", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
	}, map[string]string{"moe.yaml": "name: a", "src/a.txt": "hi"})
	count, err := extractSource(archive, dir)
	// Windows without Developer Mode may require elevated symlink privileges.
	if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
		t.Skip("creating symlinks requires Developer Mode or elevated privileges")
	}
	if err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Errorf("count = %d, want 3 (two files and one safe link)", count)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "ok")); string(data) != "hi" {
		t.Errorf("safe symlink content = %q", data)
	}
	for _, name := range []string{"escape", "abs"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s should not have been created", name)
		}
	}
}

func TestExtractSourceRejectsEscape(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	archive := tarGz(t, []tar.Header{{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644}}, map[string]string{"../evil": "x"})
	if _, err := extractSource(archive, dir); err == nil {
		t.Fatal("expected an error for a path outside the directory")
	}
}
