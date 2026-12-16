package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// DefaultReleaseAPI 是发布 moe 和 moe-core 的 GitHub 仓库（公开）。
const DefaultReleaseAPI = "https://api.github.com/repos/cgluWxh/MoEngine"

const maxBinaryBytes = 200 << 20

// Updater 从 GitHub release 更新 moe 或 moe-core 自己。发布的文件是 <name>_<os>_<arch>.tar.gz
// （里面只有一个同名的可执行文件）和 checksums.txt。
type Updater struct {
	Name    string // 更新哪个程序："moe"（默认）或 "moe-core"
	API     string // release 接口的基地址；默认 DefaultReleaseAPI
	Current string // 当前版本；"dev" 表示本地构建
	GOOS    string
	GOARCH  string
	Exe     string // 要替换的可执行文件；默认当前进程的
	Out     io.Writer
	HTTP    *http.Client
}

type release struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (u *Updater) defaults() error {
	if u.Name == "" {
		u.Name = "moe"
	}
	if u.API == "" {
		u.API = DefaultReleaseAPI
	}
	if u.GOOS == "" {
		u.GOOS = runtime.GOOS
	}
	if u.GOARCH == "" {
		u.GOARCH = runtime.GOARCH
	}
	if u.HTTP == nil {
		u.HTTP = &http.Client{Timeout: 5 * time.Minute}
	}
	if u.Exe == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		u.Exe = exe
	}
	return nil
}

func (u *Updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "moe-cli")
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := u.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", url, res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: the response is too large", url)
	}
	return data, nil
}

// Latest 返回最新 release 的标签。
func (u *Updater) Latest(ctx context.Context) (string, error) {
	if err := u.defaults(); err != nil {
		return "", err
	}
	rel, err := u.latest(ctx)
	return rel.Tag, err
}

func (u *Updater) latest(ctx context.Context) (release, error) {
	var rel release
	data, err := u.get(ctx, u.API+"/releases/latest", 4<<20)
	if err != nil {
		return rel, fmt.Errorf("could not look up the latest release: %w", err)
	}
	if err := json.Unmarshal(data, &rel); err != nil || rel.Tag == "" {
		return rel, errors.New("unexpected response from the release API")
	}
	return rel, nil
}

// Update 更新到最新版本。check 为 true 时只看有没有新版本。force 允许在本地构建（dev）上更新，或重装同一个版本。
func (u *Updater) Update(ctx context.Context, check, force bool) error {
	if err := u.defaults(); err != nil {
		return err
	}
	if u.GOOS == "windows" {
		return fmt.Errorf("%s update does not support Windows; download the new version from the releases page (or use WSL)", u.Name)
	}
	rel, err := u.latest(ctx)
	if err != nil {
		return err
	}
	same := rel.Tag == u.Current
	switch {
	case check:
		if same {
			fmt.Fprintf(u.Out, "已经是最新版本（%s）\n", rel.Tag)
		} else {
			fmt.Fprintf(u.Out, "有新版本：%s（当前 %s），运行 %s update 更新\n", rel.Tag, u.Current, u.Name)
		}
		return nil
	case same && !force:
		fmt.Fprintf(u.Out, "已经是最新版本（%s）\n", rel.Tag)
		return nil
	case u.Current == "dev" && !force:
		return fmt.Errorf("this is a local build (dev); use %s update --force to replace it with %s", u.Name, rel.Tag)
	}

	archive := fmt.Sprintf("%s_%s_%s.tar.gz", u.Name, u.GOOS, u.GOARCH)
	var archiveURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case archive:
			archiveURL = a.URL
		case "checksums.txt":
			sumsURL = a.URL
		}
	}
	if archiveURL == "" || sumsURL == "" {
		return fmt.Errorf("release %s has no %s (or no checksums.txt)", rel.Tag, archive)
	}
	fmt.Fprintf(u.Out, "下载 %s %s ...\n", rel.Tag, archive)
	sums, err := u.get(ctx, sumsURL, 1<<20)
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == archive {
			want = f[0]
		}
	}
	if want == "" {
		return fmt.Errorf("checksums.txt has no entry for %s", archive)
	}
	data, err := u.get(ctx, archiveURL, maxBinaryBytes)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != strings.ToLower(want) {
		return errors.New("the checksum of the download does not match; not installing")
	}
	binary, err := extractBinary(data, u.Name)
	if err != nil {
		return err
	}
	if err := replaceExecutable(u.Exe, binary); err != nil {
		return err
	}
	fmt.Fprintf(u.Out, "已更新到 %s\n", rel.Tag)
	return nil
}

// extractBinary 从 tar.gz 里取出名叫 name 的文件。
func extractBinary(archive []byte, name string) ([]byte, error) {
	gz, err := gzipReader(archive)
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("the archive has no %s binary", name)
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == name {
			data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
			if err != nil {
				return nil, err
			}
			if len(data) == 0 || int64(len(data)) > maxBinaryBytes {
				return nil, fmt.Errorf("the %s binary in the archive has an unexpected size", name)
			}
			return data, nil
		}
	}
}

func gzipReader(data []byte) (*gzip.Reader, error) {
	return gzip.NewReader(bytes.NewReader(data))
}

// replaceExecutable 先写到同目录的临时文件，再 rename 覆盖；正在运行的程序也能这样替换，失败时原文件不动。
func replaceExecutable(exe string, binary []byte) error {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".moe-update-")
	if err != nil {
		return fmt.Errorf("cannot write next to %s (%w); run with enough permission, or download it from the releases page", exe, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(binary); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), exe)
}
