// Package scaffold 生成 moe init 的新项目：moe.yaml、示例代码、AGENTS.md 和 CLAUDE.md。
package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"moengine/core/internal/manifest"
)

// Kinds 是可选的项目类型。
var Kinds = []string{"static", "flask"}

// DefaultName 从目录名得到合法的应用名（小写字母、数字、-）；得不到时返回空串。
func DefaultName(dir string) string {
	name := strings.ToLower(filepath.Base(dir))
	name = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if len(name) > 40 {
		name = strings.Trim(name[:40], "-")
	}
	if !manifest.ValidName(name) {
		return ""
	}
	return name
}

func agents(name string) string {
	return fmt.Sprintf(`# %s

这是一个 MoEngine 应用。MoEngine 是自托管的小应用平台：登录、KV/文件存储、定时任务、通知和域名都由平台提供。

动手之前先运行 `+"`moe guide`"+`，再按里面的主题表读需要的部分（`+"`moe guide talk`、`moe guide platform`"+` 等）。它们讲了怎么和用户商量、平台怎么工作、发布前要检查什么。

- 本地运行：`+"`moe dev`"+`（地址是 http://%s.localhost:3000）
- 检查配置：`+"`moe check`"+`
- 发布：`+"`moe deploy`"+`
- 配置文件：`+"`moe.yaml`"+`
`, name, name)
}

const claude = "@AGENTS.md\n"

const gitignore = `.moe/
.env
.env.*
.venv/
__pycache__/
node_modules/
`

const staticPage = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>__NAME__</title>
</head>
<body>
  <h1>__NAME__</h1>
  <p id="who">…</p>
  <p>访问次数（存在平台的 KV 里，按用户分开）：<b id="count">0</b></p>
  <button id="add">+1</button>
  <script src="/_moe/client.js"></script>
  <script>
    const moe = Moe.createClient()
    const kv = moe.kv('user')
    async function main() {
      const user = await moe.ensureLogin() // 没登录会跳去登录，回来后继续
      document.getElementById('who').textContent = '你好，' + user.username
      const saved = await kv.get('count')
      let count = saved ? saved.n : 0
      document.getElementById('count').textContent = count
      document.getElementById('add').onclick = async () => {
        count += 1
        await kv.set('count', { n: count })
        document.getElementById('count').textContent = count
      }
    }
    main()
  </script>
</body>
</html>
`

const flaskPage = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>__NAME__</title>
</head>
<body>
  <h1>__NAME__</h1>
  <p id="hello">…</p>
  <script>
    // /api/* 由 Flask 后端处理；登录和会话由平台处理，后端从请求头里拿到用户。
    fetch('/api/hello').then((r) => r.json()).then((d) => {
      document.getElementById('hello').textContent = d.message + '（角色：' + d.role + '）'
    })
  </script>
</body>
</html>
`

const flaskMain = `"""后端：Flask。平台在启动时给 PORT（要监听 127.0.0.1）、DATA_DIR（持久数据目录）等环境变量。"""
import os
from urllib.parse import unquote

from flask import Flask, jsonify, request

app = Flask(__name__)


def current_user():
    """平台写入的可信请求头；没登录时没有用户头，角色是 guest。"""
    name = request.headers.get("X-Moe-User-Name")
    if not name:
        return None
    return {"id": int(request.headers["X-Moe-User-Id"]), "name": unquote(name)}


@app.get("/healthz")
def healthz():
    return "ok"


@app.get("/api/hello")
def hello():
    user = current_user()
    return jsonify(
        message=f"你好，{user['name']}" if user else "你好，游客",
        role=request.headers.get("X-Moe-Role", "guest"),
    )


if __name__ == "__main__":
    app.run(host="127.0.0.1", port=int(os.environ["PORT"]))
`

// Files 返回新项目的全部文件（相对路径 → 内容）。kind 是 Kinds 之一。
func Files(name, kind string) (map[string]string, error) {
	if !manifest.ValidName(name) {
		return nil, fmt.Errorf("invalid app name %q: use 1-40 lowercase letters, digits or -", name)
	}
	files := map[string]string{"AGENTS.md": agents(name), "CLAUDE.md": claude, ".gitignore": gitignore}
	page := func(tpl string) string { return strings.ReplaceAll(tpl, "__NAME__", name) }
	switch kind {
	case "static", "":
		files["moe.yaml"] = "name: " + name + `
access: login        # public | login | private；private（默认）只有你和成员能打开
static: web
`
		files["web/index.html"] = page(staticPage)
	case "flask":
		files["moe.yaml"] = "name: " + name + `
access: login        # public | login | private；private（默认）只有你和成员能打开
static: web
# 前端在 web/，/api/* 转给后端。
# 依赖用服务器上共享的 .venv（已装 Flask 等）；本地没有它时退回系统的 python3。
# 需要共享 venv 里没有的包时，改用自己的 venv：
#   build: python3 -m venv .venv && .venv/bin/pip install -r requirements.txt
#   run: exec .venv/bin/python -u -m backend
run: if [ -x ../../../.venv/bin/python ]; then exec ../../../.venv/bin/python -u -m backend; else exec python3 -u -m backend; fi
health: /healthz
`
		files["backend/__init__.py"] = ""
		files["backend/__main__.py"] = flaskMain
		files["requirements.txt"] = "Flask==3.1.2\n"
		files["web/index.html"] = page(flaskPage)
	default:
		return nil, fmt.Errorf("unknown kind %q; use %s", kind, strings.Join(Kinds, " or "))
	}
	return files, nil
}

// Write 在 dir 下写入 files，已经存在的文件不覆盖。返回写入的和跳过的路径。
// 目录里已经有 moe.yaml 时拒绝：那已经是一个项目了。
func Write(dir string, files map[string]string) (written, skipped []string, err error) {
	if _, err := os.Stat(filepath.Join(dir, manifest.FileName)); err == nil {
		return nil, nil, errors.New(manifest.FileName + " already exists in this directory")
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Lstat(path); err == nil {
			skipped = append(skipped, name)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return written, skipped, err
		}
		if err := os.WriteFile(path, []byte(files[name]), 0o644); err != nil {
			return written, skipped, err
		}
		written = append(written, name)
	}
	return written, skipped, nil
}
