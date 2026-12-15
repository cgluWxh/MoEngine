package cli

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
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// maxPackBytes 是服务器接受的压缩包上限。
const maxPackBytes = 200 << 20

var credentials = regexp.MustCompile(`(https?://)[^/@\s]+@`)

func redactURL(s string) string { return credentials.ReplaceAllString(s, "$1") }

type gitSource struct{ Repo, Branch, Commit string }

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %s", args[0], redactURL(strings.TrimSpace(string(exit.Stderr))))
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// detectGit 判断能否用 git 部署。返回 nil, nil 表示 dir 不是仓库根目录，应该上传；
// 是仓库但有没提交、没推送的改动时返回错误。
func detectGit(ctx context.Context, dir string) (*gitSource, error) {
	// --show-prefix 为空表示 dir 就是工作区根目录。
	prefix, err := git(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil || prefix != "" {
		return nil, nil
	}
	const hint = "; use --upload to deploy the files in this directory instead"
	repo, err := git(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return nil, errors.New("this repository has no origin remote" + hint)
	}
	branch, err := git(ctx, dir, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return nil, errors.New("HEAD is not on a branch" + hint)
	}
	changed, err := git(ctx, dir, "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	if changed != "" {
		return nil, fmt.Errorf("there are uncommitted changes:\n%s\ncommit and push them%s", changed, hint)
	}
	head, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	remote, err := git(ctx, dir, "ls-remote", "origin", "refs/heads/"+branch)
	if err != nil {
		return nil, err
	}
	remoteHead, _, _ := strings.Cut(remote, "\t")
	if remoteHead != head {
		if _, err := git(ctx, dir, "merge-base", "--is-ancestor", head, remoteHead); err != nil || remoteHead == "" {
			return nil, fmt.Errorf("HEAD is not pushed to origin/%s; push it%s", branch, hint)
		}
	}
	return &gitSource{Repo: repo, Branch: branch, Commit: head}, nil
}

// skipped 是任何情况下都不上传的文件和目录。
func skipped(name string) bool {
	return name == ".git" || name == ".moe" || name == "node_modules" || name == ".venv" || name == "__pycache__" ||
		name == ".env" || strings.HasPrefix(name, ".env.")
}

// ignoreRules 读 .moeignore：每行一个 glob，匹配文件名或相对路径；# 开头是注释。
func ignoreRules(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".moeignore"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rules []string
	for line := range strings.Lines(string(data)) {
		line = strings.Trim(strings.TrimSpace(line), "/")
		if line != "" && !strings.HasPrefix(line, "#") {
			rules = append(rules, line)
		}
	}
	return rules, nil
}

func excluded(relative string, rules []string) bool {
	parts := strings.Split(relative, "/")
	if slices.ContainsFunc(parts, skipped) {
		return true
	}
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		for _, rule := range rules {
			byName, _ := path.Match(rule, parts[i])
			byPath, _ := path.Match(rule, prefix)
			if byName || byPath {
				return true
			}
		}
	}
	return false
}

// files 列出要上传的文件（相对路径，/ 分隔）。在 git 仓库里遵守 .gitignore，包含未提交的文件。
func files(ctx context.Context, dir string) ([]string, error) {
	rules, err := ignoreRules(dir)
	if err != nil {
		return nil, err
	}
	var list []string
	if _, err := git(ctx, dir, "rev-parse", "--show-prefix"); err == nil {
		out, err := git(ctx, dir, "ls-files", "-co", "--exclude-standard", "-z", "--", ".")
		if err != nil {
			return nil, err
		}
		for name := range strings.SplitSeq(out, "\x00") {
			if name != "" && !excluded(name, rules) {
				list = append(list, name)
			}
		}
		return list, nil
	}
	err = filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		relative, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if excluded(relative, rules) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.IsDir() {
			list = append(list, relative)
		}
		return nil
	})
	return list, err
}

// pack 打成 tar.gz 临时文件，读写位置回到开头。
func pack(ctx context.Context, dir string) (archive *os.File, count int, err error) {
	list, err := files(ctx, dir)
	if err != nil {
		return nil, 0, err
	}
	if !slices.Contains(list, "moe.yaml") {
		return nil, 0, errors.New("moe.yaml is excluded from the upload")
	}
	archive, err = os.CreateTemp("", "moe-upload-*.tar.gz")
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		if err != nil {
			archive.Close()
			os.Remove(archive.Name())
		}
	}()
	zipped := gzip.NewWriter(archive)
	w := tar.NewWriter(zipped)
	for _, name := range list {
		full := filepath.Join(dir, filepath.FromSlash(name))
		info, err := os.Lstat(full)
		if errors.Is(err, os.ErrNotExist) {
			continue // git 里还记着、工作区已经删掉的文件
		}
		if err != nil {
			return nil, 0, err
		}
		link := ""
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			if link, err = os.Readlink(full); err != nil {
				return nil, 0, err
			}
		case info.IsDir():
			return nil, 0, fmt.Errorf("%s is a submodule or nested repository; deploy from git instead", name)
		case !info.Mode().IsRegular():
			continue
		}
		header, err := tar.FileInfoHeader(info, filepath.ToSlash(link))
		if err != nil {
			return nil, 0, err
		}
		header.Name, header.Uid, header.Gid, header.Uname, header.Gname = name, 0, 0, "", ""
		if err := w.WriteHeader(header); err != nil {
			return nil, 0, err
		}
		if link == "" {
			f, err := os.Open(full)
			if err != nil {
				return nil, 0, err
			}
			_, err = io.Copy(w, f)
			f.Close()
			if err != nil {
				return nil, 0, fmt.Errorf("%s: %w", name, err)
			}
		}
		count++
	}
	if err := errors.Join(w.Close(), zipped.Close()); err != nil {
		return nil, 0, err
	}
	size, err := archive.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, 0, err
	}
	if size > maxPackBytes {
		return nil, 0, fmt.Errorf("the package is %d MiB; the limit is %d MiB (add .moeignore rules)", size>>20, maxPackBytes>>20)
	}
	_, err = archive.Seek(0, io.SeekStart)
	return archive, count, err
}
