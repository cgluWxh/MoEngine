package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStreamRotateTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.log")
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	f.maxBytes = 2000
	w := f.Stream("out")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(w, "line %03d\n", i)
	}
	w.Write([]byte("partial"))
	w.Close()
	f.Close()
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatal("log was not rotated")
	}
	lines, err := Tail(path, 5)
	if err != nil || len(lines) != 5 {
		t.Fatalf("tail = %v, %v", lines, err)
	}
	if !strings.HasSuffix(lines[4], "out partial") || !strings.HasSuffix(lines[3], "out line 099") {
		t.Errorf("unexpected tail: %q", lines)
	}
	// 跨越滚动文件读取
	lines, _ = Tail(path, 40)
	if len(lines) != 40 || !strings.HasSuffix(lines[39], "partial") {
		t.Errorf("tail across rotation: %d lines", len(lines))
	}
}
