package cli_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"moengine/core/internal/cli"
)

func tarball(t *testing.T, name, content string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	must(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}))
	_, err := tw.Write([]byte(content))
	must(t, err)
	must(t, tw.Close())
	must(t, gz.Close())
	return buf.Bytes()
}

func releaseServer(t *testing.T, tag string, archive []byte, checksum string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":"moe_linux_amd64.tar.gz","browser_download_url":"%s/dl/moe_linux_amd64.tar.gz"},{"name":"checksums.txt","browser_download_url":"%s/dl/checksums.txt"}]}`, tag, srv.URL, srv.URL)
		case "/dl/moe_linux_amd64.tar.gz":
			w.Write(archive)
		case "/dl/checksums.txt":
			fmt.Fprintf(w, "%s  moe_linux_amd64.tar.gz\n%s  moe_darwin_arm64.tar.gz\n", checksum, strings.Repeat("0", 64))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestUpdate(t *testing.T) {
	archive := tarball(t, "moe", "NEW BINARY")
	exe := filepath.Join(t.TempDir(), "moe")
	must(t, os.WriteFile(exe, []byte("OLD BINARY"), 0o755))
	out := &buffer{}
	updater := func(srv *httptest.Server, current string) *cli.Updater {
		return &cli.Updater{API: srv.URL, Current: current, GOOS: "linux", GOARCH: "amd64", Exe: exe, Out: out}
	}
	read := func() string { data, _ := os.ReadFile(exe); return string(data) }
	good := releaseServer(t, "v0.2.0", archive, sum(archive))

	// 只检查：不改文件。
	must(t, updater(good, "v0.1.0").Update(context.Background(), true, false))
	if got := out.take(); !strings.Contains(got, "有新版本：v0.2.0") || read() != "OLD BINARY" {
		t.Errorf("check: %q, exe %q", got, read())
	}
	// 本地构建（dev）不会被悄悄换掉。
	if err := updater(good, "dev").Update(context.Background(), false, false); err == nil || !strings.Contains(err.Error(), "--force") || read() != "OLD BINARY" {
		t.Errorf("dev build: %v", err)
	}
	// 校验和不对：不安装。
	bad := releaseServer(t, "v0.2.0", archive, strings.Repeat("a", 64))
	if err := updater(bad, "v0.1.0").Update(context.Background(), false, false); err == nil || !strings.Contains(err.Error(), "checksum") || read() != "OLD BINARY" {
		t.Errorf("bad checksum: %v, exe %q", err, read())
	}
	// 平台没有对应的包。
	other := updater(good, "v0.1.0")
	other.GOARCH = "riscv64"
	if err := other.Update(context.Background(), false, false); err == nil || !strings.Contains(err.Error(), "riscv64") {
		t.Errorf("missing asset: %v", err)
	}
	// 更新成功，文件可执行。
	must(t, updater(good, "v0.1.0").Update(context.Background(), false, false))
	info, err := os.Stat(exe)
	must(t, err)
	if read() != "NEW BINARY" || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		t.Errorf("after update: %q %v", read(), info.Mode())
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
	// 已是最新：不动；--force 重装。
	out.take()
	must(t, updater(good, "v0.2.0").Update(context.Background(), false, false))
	if got := out.take(); !strings.Contains(got, "已经是最新版本") {
		t.Errorf("latest: %q", got)
	}
	// 压缩包里没有 moe。
	empty := tarball(t, "README", "x")
	noBinary := releaseServer(t, "v0.3.0", empty, sum(empty))
	if err := updater(noBinary, "v0.2.0").Update(context.Background(), false, false); err == nil || !strings.Contains(err.Error(), "no moe binary") {
		t.Errorf("no binary: %v", err)
	}
	// Windows 不支持。
	win := updater(good, "v0.1.0")
	win.GOOS = "windows"
	if err := win.Update(context.Background(), false, false); err == nil {
		t.Error("windows accepted")
	}
}

// moe-core 用自己名字的包和包里的文件，不会装成 moe。
func TestUpdateCore(t *testing.T) {
	archive := tarball(t, "moe-core", "NEW CORE")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			fmt.Fprintf(w, `{"tag_name":"v0.2.0","assets":[{"name":"moe-core_linux_arm64.tar.gz","browser_download_url":"%s/core"},{"name":"checksums.txt","browser_download_url":"%s/sums"}]}`, srv.URL, srv.URL)
		case "/core":
			w.Write(archive)
		case "/sums":
			fmt.Fprintf(w, "%s  moe_linux_arm64.tar.gz\n%s  moe-core_linux_arm64.tar.gz\n", strings.Repeat("0", 64), sum(archive))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	exe := filepath.Join(t.TempDir(), "moe-core")
	must(t, os.WriteFile(exe, []byte("OLD CORE"), 0o755))
	u := &cli.Updater{Name: "moe-core", API: srv.URL, Current: "v0.1.0", GOOS: "linux", GOARCH: "arm64", Exe: exe, Out: &buffer{}}
	must(t, u.Update(context.Background(), false, false))
	if data, _ := os.ReadFile(exe); string(data) != "NEW CORE" {
		t.Errorf("after update: %q", data)
	}
}
