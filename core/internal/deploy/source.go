package deploy

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// maxSourceBytes 是 moe clone 下载包（压缩后）的上限。
const maxSourceBytes = 1 << 30

// neverCloned 是任何情况下都不放进 clone 包的名字：密钥（环境变量由 moe env 管）和版本库、本地数据目录。
func neverCloned(name string) bool {
	return name == ".git" || name == ".moe" || name == ".env" || strings.HasPrefix(name, ".env.")
}

// skippedByDefault 是默认不放进包的构建产物和依赖目录（和 moe deploy 上传时一致）。
func skippedByDefault(name string) bool {
	return neverCloned(name) || name == "node_modules" || name == ".venv" || name == "__pycache__"
}

// sourceFiles 列出 dir 里要放进包的文件（相对路径，/ 分隔）。
// all 为 false 时遵守 dir 里的 .gitignore 并跳过依赖目录；为 true 时除了 neverCloned 的都要。
func sourceFiles(ctx context.Context, dir string, all bool) ([]string, error) {
	var list []string
	if all {
		err := filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
			if err != nil || p == dir {
				return err
			}
			if neverCloned(entry.Name()) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if !entry.IsDir() {
				rel, err := filepath.Rel(dir, p)
				if err != nil {
					return err
				}
				list = append(list, filepath.ToSlash(rel))
			}
			return nil
		})
		return list, err
	}

	// dir 不是仓库：借一个空的 git 目录，让 git 按工作区里的 .gitignore 判断。
	gitDir, err := os.MkdirTemp("", "moe-gitignore-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(gitDir)
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return nil, fmt.Errorf("git %s: %s", args[len(args)-1], strings.TrimSpace(string(exit.Stderr)))
			}
			return nil, err
		}
		return out, nil
	}
	if _, err := run("init", "--bare", "-q", gitDir); err != nil {
		return nil, err
	}
	out, err := run("--git-dir="+gitDir, "--work-tree="+dir, "ls-files", "-o", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(string(out), "\x00") {
		if name == "" || strings.HasSuffix(name, "/") { // 以 / 结尾的是嵌套的仓库
			continue
		}
		skip := false
		for part := range strings.SplitSeq(name, "/") {
			if skippedByDefault(part) {
				skip = true
				break
			}
		}
		if !skip {
			list = append(list, name)
		}
	}
	return list, nil
}

// SourceArchive 把 App 的代码目录打成 tar.gz 临时文件（调用者用完删除），返回文件数。
func (d *Deployer) SourceArchive(ctx context.Context, dir string, all bool) (path string, count int, err error) {
	list, err := sourceFiles(ctx, dir, all)
	if err != nil {
		return "", 0, err
	}
	file, err := d.TempFile()
	if err != nil {
		return "", 0, err
	}
	defer func() {
		file.Close()
		if err != nil {
			os.Remove(file.Name())
		}
	}()
	zipped := gzip.NewWriter(file)
	w := tar.NewWriter(zipped)
	for _, name := range list {
		full := filepath.Join(dir, filepath.FromSlash(name))
		info, err := os.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", 0, err
		}
		link := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(full); err != nil {
				return "", 0, err
			}
		case !info.Mode().IsRegular():
			continue
		}
		header, err := tar.FileInfoHeader(info, filepath.ToSlash(link))
		if err != nil {
			return "", 0, err
		}
		header.Name, header.Uid, header.Gid, header.Uname, header.Gname = name, 0, 0, "", ""
		if err := w.WriteHeader(header); err != nil {
			return "", 0, err
		}
		if link == "" {
			f, err := os.Open(full)
			if err != nil {
				return "", 0, err
			}
			_, err = io.Copy(w, f)
			f.Close()
			if err != nil {
				return "", 0, fmt.Errorf("%s: %w", name, err)
			}
		}
		count++
	}
	if err := errors.Join(w.Close(), zipped.Close()); err != nil {
		return "", 0, err
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return "", 0, err
	}
	if size > maxSourceBytes {
		return "", 0, InvalidError(fmt.Sprintf("the package is %d MiB; the limit is %d MiB", size>>20, maxSourceBytes>>20))
	}
	return file.Name(), count, nil
}
