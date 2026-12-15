package cli

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"moengine/core/internal/manifest"
)

// CheckResult 是 moe check 的结果：错误会让部署失败，警告只是提醒。
type CheckResult struct {
	Name     string
	Errors   []string
	Warnings []string
}

func (r *CheckResult) errorf(format string, args ...any) {
	r.Errors = append(r.Errors, fmt.Sprintf(format, args...))
}
func (r *CheckResult) warnf(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

var pythonModule = regexp.MustCompile(`(?:^|\s)-m\s+([A-Za-z_][A-Za-z0-9_.]*)`)

// Check 在本地检查项目：moe.yaml 能不能加载，以及常见的部署后才会发现的问题。
func Check(ctx context.Context, dir string) *CheckResult {
	r := &CheckResult{}
	mf, err := manifest.Load(dir, "")
	if err != nil {
		r.errorf("%v", err)
		return r
	}
	r.Name = mf.Name

	if mf.Static != "" {
		static := filepath.Join(dir, filepath.FromSlash(mf.Static))
		info, err := os.Stat(static)
		switch {
		case err != nil && mf.Build == "":
			r.errorf("static: %s 不存在，也没有 build 命令来生成它", mf.Static)
		case err != nil:
			r.warnf("static: %s 现在不存在，要靠 build 生成（moe dev 和部署都会先执行 build）", mf.Static)
		case !info.IsDir():
			r.errorf("static: %s 不是目录", mf.Static)
		default:
			if _, err := os.Stat(filepath.Join(static, "index.html")); err != nil && mf.Build == "" {
				r.warnf("static: %s 里没有 index.html，访问根路径会是 404", mf.Static)
			}
			// 被 .gitignore 排除的静态目录不会进 git 部署，上传时也只有 build 能补上。
			if mf.Build == "" && ignored(ctx, dir, mf.Static) {
				r.errorf("static: %s 被 .gitignore 排除了，部署后会是空的；去掉忽略规则，或者写 build 在服务器上生成", mf.Static)
			}
		}
	}

	if mf.Run != "" {
		if first := strings.Fields(mf.Run); len(first) > 0 && strings.HasPrefix(first[0], "./") {
			if _, err := os.Stat(filepath.Join(dir, first[0])); err != nil {
				r.errorf("run: %s 不存在", first[0])
			}
		}
		if m := pythonModule.FindStringSubmatch(mf.Run); m != nil {
			path := filepath.Join(dir, filepath.FromSlash(strings.Split(m[1], ".")[0]))
			_, dirErr := os.Stat(path)
			_, fileErr := os.Stat(path + ".py")
			if dirErr != nil && fileErr != nil {
				r.warnf("run: 找不到 Python 模块 %s（%s/ 或 %s.py）", m[1], m[1], m[1])
			}
		}
		if strings.Contains(mf.Run, ".venv") && !strings.Contains(mf.Run, "../../../.venv") && !strings.Contains(mf.Build, "venv") {
			r.warnf("run 用了应用目录里的 .venv，但 build 里没有创建它（上传时 .venv 不会被打包）")
		}
	}
	if mf.Dev != "" && mf.Static == "" && mf.Run == "" {
		r.warnf("dev 只在 moe dev 里用；这个应用没有 static 和 run，线上什么也不会提供")
	}

	if _, err := os.Stat(filepath.Join(dir, ".env")); err == nil && !ignored(ctx, dir, ".env") {
		r.warnf(".env 存在但没有被 .gitignore 排除，小心提交了密钥；线上用 moe env set 设置")
	}
	if size, files := packSize(ctx, dir); size > maxPackBytes {
		r.errorf("要上传的文件共 %d MiB（%d 个），超过上限 %d MiB；用 .moeignore 排除不需要的文件", size>>20, files, maxPackBytes>>20)
	} else if size > maxPackBytes/2 {
		r.warnf("要上传的文件共 %d MiB，接近上限 %d MiB（压缩后算）", size>>20, maxPackBytes>>20)
	}
	return r
}

// ignored 判断 path 是否被 git 忽略；不在 git 仓库里时返回 false。
func ignored(ctx context.Context, dir, path string) bool {
	_, err := git(ctx, dir, "check-ignore", "-q", "--", path)
	return err == nil
}

// packSize 返回上传时会打包的文件总大小和个数（没压缩的）。
func packSize(ctx context.Context, dir string) (int64, int) {
	list, err := files(ctx, dir)
	if err != nil {
		return 0, 0
	}
	var total int64
	count := 0
	for _, name := range list {
		if info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); err == nil && info.Mode().Type() == fs.FileMode(0) {
			total += info.Size()
			count++
		}
	}
	return total, count
}

// Print 打印检查结果；有错误时返回非 nil。
func (r *CheckResult) Print(out io.Writer) error {
	for _, e := range r.Errors {
		fmt.Fprintln(out, "✗", e)
	}
	for _, w := range r.Warnings {
		fmt.Fprintln(out, "!", w)
	}
	if len(r.Errors) > 0 {
		return fmt.Errorf("moe check: %d 个错误", len(r.Errors))
	}
	if r.Name != "" {
		fmt.Fprintf(out, "✓ %s 的配置没有问题（%d 个提醒）\n", r.Name, len(r.Warnings))
	}
	return nil
}
