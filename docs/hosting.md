# 静态托管、Host 与部署

## MoEngine 托管纯静态 App

```text
apps/demo/
├── __init__.py
├── app.py
└── dist/
    └── index.html
```

```python
from pathlib import Path
from server.app_base import AppConfig, Application
from server.file_server import file_server

app = Application(AppConfig(
    id="demo",
    display_name="Demo",
    hosts=("demo",),
))

app.http(file_server(root=Path(__file__).parent / "dist"))
```

本地默认访问 `http://demo.localhost:4532/`。纯静态 App 仍必须有 Python 注册文件，因为 hostname 由 `AppConfig.hosts` 申领。

## SPA

```python
app.http(file_server(
    root=Path(__file__).parent / "dist",
    mount="/web/",
    index="index.html",
    spa_fallback="index.html",
    root_redirect=True,
))
```

- `mount`：URL 前缀。
- `root_redirect=True`：`/` 以 308 跳到 mount。
- `spa_fallback`：仅接受 HTML 的 GET/HEAD 导航回退入口；缺失静态资源仍返回 404。
- HTML 和 service worker 默认 `no-cache`；名称带至少 8 位 hex hash 的 asset 默认 immutable；其他文件默认缓存 300 秒。

`file_server` 只响应 GET/HEAD，不列目录，不写文件，阻止路径穿越和逃逸 symlink，默认拒绝 dotfile。`.well-known` 必须显式开启。

## 静态内容加动态 HTTP

一个 App 只能有一个 HTTP handler，因此先处理动态路径，再转给静态 handler：

```python
from flask import jsonify

static = file_server(root=Path(__file__).parent / "dist", spa_fallback="index.html")

@app.http
def http(context):
    if context.request.path == "/webhook" and context.request.method == "POST":
        return jsonify(ok=True)
    return static(context)
```

前端调用普通 JSON 业务函数时使用 `@app.action`，不必占用 HTTP handler。Jobs、Inbound、projector 和 realtime 也可与静态托管同时注册。

## 构建与 `MoEngine_reload.sh`

`file_server` 服务已存在的构建目录，本身不触发构建。App 安装或 `git` reload 时，如果 App 仓库根目录存在 `MoEngine_reload.sh`，MoEngine 会用 `/bin/sh` 执行它，再加载 Python App。

```sh
#!/bin/sh
set -eu
npm install
npm run build
```

脚本可以执行任意 shell 命令，包括安装依赖、构建 SPA、生成 `dist/`、运行迁移或切换产物。脚本失败则安装/reload 失败，旧 App 保持运行。脚本运行权限等同 MoEngine 服务用户，因此只安装可信仓库，脚本应非交互、可重复执行并在失败时返回非零状态。

首次进程启动只扫描和 import App，不自动执行 `MoEngine_reload.sh`。需要初次构建时，应通过安装/reload 流程触发脚本，或在启动前由部署系统执行。

## 外部静态托管

外部 Pages/CDN 托管时不声明 `hosts`，只注册前端 origin 和 SSO callback：

```python
app = Application(AppConfig(
    id="demo",
    display_name="Demo",
    origins=("https://demo.example",),
    callback_urls=("https://demo.example/auth/callback",),
))
```

前端 SDK 的 `baseUrl` 指向 MoEngine `public_origin`。App 无需静态 handler；Actions、Jobs 等后端能力仍可使用。

## Host 边界

- `public_origin` hostname：平台 SSO、Console、`/api/v1/*`、push 和 webhook。
- 已申领 hostname：只进入对应 App 的 HTTP handler。
- 未申领 hostname：421。
- 已申领但未注册 handler：404。
- 同一 hostname 只能属于一个 App，冲突导致启动或 reload 失败。
- Host 匹配忽略端口；CORS origin 和 callback URL 不忽略端口。
- 反向代理必须保留原始 `Host`，平台不信任 `X-Forwarded-Host`。

生产环境配置 `public_origin=https://...`、DNS、TLS 和可选 wildcard 域名。本地默认平台地址是 `http://app.localhost:4532`。修改 Python 注册配置后需要 reload 或重启；只替换磁盘静态文件通常不需要 reload。

## 运行

```bash
python -m server.app
```

该入口同时启动 Flask、一个 scheduler、通知 delivery workers，以及已配置渠道的轮询 runtime。不要使用 Flask reloader，也不要启动多个包含 Runtime 的服务进程。
