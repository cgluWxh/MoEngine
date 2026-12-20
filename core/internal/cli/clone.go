package cli

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type CloneOptions struct {
	App string
	Dir string // 默认 ./<App>
	// IncludeIgnored 连 .gitignore 里的文件一起下载（只对上传和手动部署的应用有意义）。
	IncludeIgnored bool
}

// Clone 把线上应用的代码取到本地：git 部署的 clone 仓库，上传和手动放的由服务器打包下载。
func (c *Client) Clone(ctx context.Context, opts CloneOptions) error {
	info, err := c.find(ctx, opts.App)
	if err != nil {
		return err
	}
	if info == nil {
		return fmt.Errorf("no app named %q on the server", opts.App)
	}
	if info.External || info.Source == nil || info.Source.Type == "external" {
		return fmt.Errorf("%s is an external app; its files are managed by hand on the server", opts.App)
	}
	dir := opts.Dir
	if dir == "" {
		dir = opts.App
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not empty", dir)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if info.Source.Type == "git" {
		return c.cloneGit(ctx, info.Source.Repo, info.Source.Branch, info.Source.Commit, dir, opts.IncludeIgnored)
	}

	res, err := c.stream(ctx, http.MethodGet, appPath(opts.App, "/source?all="+boolDigit(opts.IncludeIgnored)), nil, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body := &countReader{r: res.Body}
	count, err := extractSource(body, dir)
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	fmt.Fprintf(c.Out, "已下载 %s 的线上代码到 %s（%d 个文件）\n", opts.App, dir, count)
	if _, err := os.Stat(filepath.Join(dir, "moe.yaml")); err != nil {
		fmt.Fprintln(c.Out, "! 没有找到 moe.yaml")
	}
	if body.n > gitAdviceBytes {
		fmt.Fprintf(c.Out, "! 压缩包有 %s，已经不小了；建议改用 git 部署（moe guide deploy 里有步骤），不用每次上传整个目录\n", humanSize(body.n))
	}
	fmt.Fprintln(c.Out, "注意：这是服务器上当前运行的代码，不一定是完整的源码——上传部署只包含当时打进包的文件")
	if opts.IncludeIgnored {
		fmt.Fprintln(c.Out, "已包含 .gitignore 里的文件（构建产物、缓存等）；.git、.env、.moe 不会下载")
	} else {
		fmt.Fprintln(c.Out, "默认没有下载 .gitignore 里的文件和 node_modules 等；需要的话加 --include-ignored")
	}
	fmt.Fprintf(c.Out, "之后：cd %s && moe dev；想改用 git 部署：git init，推送到仓库，再 moe deploy（moe guide deploy）\n", dir)
	return nil
}

// gitAdviceBytes 是压缩包超过它就建议改用 git 部署的大小（只提示，不拒绝）。
const gitAdviceBytes = 10 << 20

type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func boolDigit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (c *Client) cloneGit(ctx context.Context, repo, branch, commit, dir string, includeIgnored bool) error {
	if repo == "" {
		return errors.New("the server did not report a repository for this app")
	}
	if includeIgnored {
		fmt.Fprintln(c.Out, "! --include-ignored 只对上传部署的应用有用，已忽略")
	}
	fmt.Fprintf(c.Out, "git clone %s\n", redactURL(repo))
	args := []string{"clone"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "--", repo, dir)...)
	cmd.Stdout, cmd.Stderr, cmd.Stdin = c.Out, os.Stderr, os.Stdin
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git clone failed: %w; this machine needs its own access to %s (the server's key is not used here)", err, redactURL(repo))
	}
	if head, err := git(ctx, dir, "rev-parse", "HEAD"); err == nil && commit != "" && head != commit {
		fmt.Fprintf(c.Out, "线上运行的是 %s，分支最新是 %s（git checkout %s 回到线上的版本）\n", short(commit), short(head), short(commit))
	}
	fmt.Fprintf(c.Out, "之后：cd %s && moe dev\n", dir)
	return nil
}

// extractSource 把 tar.gz 解到 dir。拒绝跳出 dir 的路径；软链接最后创建，且只收指向 dir 内的相对链接。
func extractSource(r io.Reader, dir string) (int, error) {
	zipped, err := gzip.NewReader(r)
	if err != nil {
		return 0, fmt.Errorf("the download is not a tar.gz: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	type link struct{ name, target string }
	var links []link
	reader := tar.NewReader(zipped)
	count := 0
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("read the download: %w", err)
		}
		name := filepath.FromSlash(strings.TrimPrefix(header.Name, "./"))
		if !filepath.IsLocal(name) {
			return 0, fmt.Errorf("unsafe path in the download: %q", header.Name)
		}
		to := filepath.Join(dir, name)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(to, 0o755); err != nil {
				return 0, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return 0, err
			}
			f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fs.FileMode(header.Mode).Perm()|0o600)
			if err != nil {
				return 0, err
			}
			_, err = io.Copy(f, reader)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return 0, fmt.Errorf("%s: %w", header.Name, err)
			}
			count++
		case tar.TypeSymlink:
			links = append(links, link{name, header.Linkname})
		}
	}
	for _, l := range links {
		// Windows 上无盘符的根路径（如 /etc/passwd）不满足 filepath.IsAbs。
		if l.target == "" || os.IsPathSeparator(l.target[0]) || filepath.VolumeName(l.target) != "" ||
			!filepath.IsLocal(filepath.Join(filepath.Dir(l.name), l.target)) {
			continue // 指向目录外的链接没有意义，也不安全
		}
		to := filepath.Join(dir, l.name)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return 0, err
		}
		if err := os.Symlink(l.target, to); err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}
