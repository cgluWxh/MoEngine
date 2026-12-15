//go:build !windows

package cli_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"moengine/core/internal/cli"
	"moengine/core/internal/manifest"
	"moengine/core/internal/scaffold"
)

func contains(list []string, part string) bool {
	for _, s := range list {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

func TestCheck(t *testing.T) {
	ctx := context.Background()
	check := func(files map[string]string) *cli.CheckResult {
		dir := t.TempDir()
		write(t, dir, files)
		return cli.Check(ctx, dir)
	}
	if r := check(map[string]string{"moe.yaml": "name: ok\nstatic: web\n", "web/index.html": "x"}); len(r.Errors)+len(r.Warnings) != 0 || r.Name != "ok" {
		t.Errorf("a good project: %+v", r)
	}
	// moe.yaml 本身的错误。
	if r := check(map[string]string{"moe.yaml": "name: Bad_Name\n"}); len(r.Errors) != 1 {
		t.Errorf("bad name: %+v", r)
	}
	if r := check(map[string]string{}); len(r.Errors) != 1 {
		t.Errorf("no moe.yaml: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nbogus: 1\n"}); !contains(r.Errors, "bogus") {
		t.Errorf("unknown field: %+v", r)
	}
	// static：不存在又没有 build 是错误；有 build 是提醒。
	if r := check(map[string]string{"moe.yaml": "name: a\nstatic: dist\n"}); !contains(r.Errors, "dist") {
		t.Errorf("missing static: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nstatic: dist\nbuild: make\n"}); len(r.Errors) != 0 || !contains(r.Warnings, "build") {
		t.Errorf("static from build: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nstatic: web\n", "web/app.js": "x"}); !contains(r.Warnings, "index.html") {
		t.Errorf("no index.html: %+v", r)
	}
	// 被 .gitignore 排除的静态目录：部署后是空的。
	ignoredDir := t.TempDir()
	write(t, ignoredDir, map[string]string{"moe.yaml": "name: a\nstatic: dist\n", "dist/index.html": "x", ".gitignore": "dist/\n"})
	if out, err := exec.Command("git", "-C", ignoredDir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if r := cli.Check(ctx, ignoredDir); !contains(r.Errors, ".gitignore") {
		t.Errorf("ignored static dir: %+v", r)
	}
	// run：缺文件、Python 模块、venv。
	if r := check(map[string]string{"moe.yaml": "name: a\nrun: ./server\n"}); !contains(r.Errors, "./server") {
		t.Errorf("missing run file: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nrun: python3 -m backend\n"}); !contains(r.Warnings, "backend") {
		t.Errorf("missing python module: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nrun: .venv/bin/python -m app\n", "app.py": "x"}); !contains(r.Warnings, ".venv") {
		t.Errorf("venv without build: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nrun: .venv/bin/python -m app\nbuild: python3 -m venv .venv\n", "app.py": "x"}); contains(r.Warnings, ".venv") {
		t.Errorf("venv with build: %+v", r)
	}
	if r := check(map[string]string{"moe.yaml": "name: a\nrun: ../../../.venv/bin/python -m app\n", "app.py": "x"}); contains(r.Warnings, ".venv") {
		t.Errorf("shared venv: %+v", r)
	}
	// .env 没被忽略。
	if r := check(map[string]string{"moe.yaml": "name: a\n", ".env": "SECRET=1"}); !contains(r.Warnings, ".env") {
		t.Errorf(".env: %+v", r)
	}
}

func TestScaffold(t *testing.T) {
	for _, kind := range scaffold.Kinds {
		files, err := scaffold.Files("demo-app", kind)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		written, skipped, err := scaffold.Write(dir, files)
		if err != nil || len(skipped) != 0 || len(written) != len(files) {
			t.Fatalf("%s: %v %v %v", kind, written, skipped, err)
		}
		// 生成的项目自己通过检查，moe.yaml 能解析，AGENTS.md 指向 moe guide，CLAUDE.md 指向 AGENTS.md。
		if r := cli.Check(context.Background(), dir); len(r.Errors)+len(r.Warnings) != 0 {
			t.Errorf("%s: moe check on a fresh project: %+v", kind, r)
		}
		if mf, err := manifest.Load(dir, "demo-app"); err != nil || mf.Static != "web" || (kind == "flask") != mf.HasBackend() {
			t.Errorf("%s: %+v %v", kind, mf, err)
		}
		agents, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
		claude, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
		if !strings.Contains(string(agents), "moe guide") || string(claude) != "@AGENTS.md\n" {
			t.Errorf("%s: AGENTS.md / CLAUDE.md: %q %q", kind, agents, claude)
		}
		if _, _, err := scaffold.Write(dir, files); err == nil {
			t.Errorf("%s: wrote into an existing project", kind)
		}
	}
	// Flask 后端是合法的 Python。
	files, _ := scaffold.Files("demo", "flask")
	dir := t.TempDir()
	scaffold.Write(dir, files)
	if out, err := exec.Command("python3", "-m", "py_compile", filepath.Join(dir, "backend", "__main__.py")).CombinedOutput(); err != nil {
		t.Errorf("backend/__main__.py does not compile: %v %s", err, out)
	}

	// 已有文件不覆盖。
	partial := t.TempDir()
	write(t, partial, map[string]string{"AGENTS.md": "mine"})
	files, _ = scaffold.Files("demo", "static")
	written, skipped, err := scaffold.Write(partial, files)
	if err != nil || len(skipped) != 1 || skipped[0] != "AGENTS.md" || len(written) != len(files)-1 {
		t.Errorf("partial: %v %v %v", written, skipped, err)
	}
	if got, _ := os.ReadFile(filepath.Join(partial, "AGENTS.md")); string(got) != "mine" {
		t.Error("an existing file was overwritten")
	}

	for in, want := range map[string]string{"/x/My App": "my-app", "/x/blog_2": "blog-2", "/x/---": "", "/x/日本語": ""} {
		if got := scaffold.DefaultName(in); got != want {
			t.Errorf("DefaultName(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := scaffold.Files("Bad", "static"); err == nil {
		t.Error("bad name accepted")
	}
	if _, err := scaffold.Files("ok", "rails"); err == nil {
		t.Error("unknown kind accepted")
	}
}
