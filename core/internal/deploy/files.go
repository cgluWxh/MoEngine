package deploy

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// 上传包解压后的上限。测试中会调小。
var (
	maxExtractBytes int64 = 1 << 30
	maxEntries            = 50000
)

// hardlinked 表示复制时这个文件建硬链接：node_modules 和 git 对象体积大，
// 包管理器和 git 更新它们时都是换新文件，不改原内容。
func hardlinked(relative string) bool {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	if slices.Contains(parts[:len(parts)-1], "node_modules") {
		return true
	}
	return parts[0] == ".git" && slices.Contains(parts[:len(parts)-1], "objects")
}

// copyTree 复制一个目录，保留权限、修改时间和软链接。
func copyTree(source, target string) error {
	return filepath.WalkDir(source, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, p)
		if err != nil {
			return err
		}
		to := filepath.Join(target, relative)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return os.MkdirAll(to, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, to)
		case !info.Mode().IsRegular():
			return nil // socket、管道等运行时文件
		case hardlinked(relative):
			if os.Link(p, to) == nil {
				return nil
			}
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		return os.Chtimes(to, info.ModTime(), info.ModTime())
	})
}

// extract 把 tar.gz 解到空目录 target。拒绝绝对路径、..、指向目录外的软链接和设备文件。
func extract(archive, target string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	zipped, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("the upload is not a tar.gz: %w", err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	reader := tar.NewReader(zipped)
	var total int64
	entries := 0
	type link struct{ name, target string }
	var links []link // 最后创建，写文件时目录树里没有任何软链接
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read the upload: %w", err)
		}
		if entries++; entries > maxEntries {
			return fmt.Errorf("the upload has more than %d files", maxEntries)
		}
		name := path.Clean(strings.TrimPrefix(header.Name, "./"))
		if name == "." {
			continue
		}
		if !filepath.IsLocal(name) {
			return fmt.Errorf("unsafe path in the upload: %q", header.Name)
		}
		to := filepath.Join(target, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(to, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += header.Size; total > maxExtractBytes {
				return fmt.Errorf("the upload is larger than %d MiB when extracted", maxExtractBytes>>20)
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fs.FileMode(header.Mode)&0o777|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, reader)
			if closeErr := out.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if path.IsAbs(header.Linkname) {
				return fmt.Errorf("unsafe symlink in the upload: %q", header.Name)
			}
			links = append(links, link{name, header.Linkname})
		default:
			return fmt.Errorf("unsupported entry in the upload: %q", header.Name)
		}
	}
	for _, l := range links {
		// 路径上不能经过另一个软链接。
		for dir := path.Dir(l.name); dir != "."; dir = path.Dir(dir) {
			if info, err := os.Lstat(filepath.Join(target, filepath.FromSlash(dir))); err == nil && !info.IsDir() {
				return fmt.Errorf("unsafe symlink in the upload: %q", l.name)
			}
		}
		to := filepath.Join(target, filepath.FromSlash(l.name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(filepath.FromSlash(l.target), to); err != nil {
			return err
		}
	}
	// 软链接全部建好后按实际指向检查，链式的也挡得住。
	root, err := filepath.EvalSymlinks(target)
	if err != nil {
		return err
	}
	for _, l := range links {
		resolved, err := filepath.EvalSymlinks(filepath.Join(target, filepath.FromSlash(l.name)))
		if err != nil {
			return fmt.Errorf("broken symlink in the upload: %q", l.name)
		}
		if relative, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("symlink points outside the project: %q", l.name)
		}
	}
	return nil
}
