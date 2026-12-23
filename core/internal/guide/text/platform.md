# 平台怎么工作

## 项目布局

```
moe.yaml            应用的全部配置（只有 name 必填）
web/                静态前端（目录名随便，在 moe.yaml 的 static 里指定）
backend/            后端代码（可选，语言随便）
```

服务器上每个应用在 `apps/<名字>/current/`；部署时在旁边的 `staging/` 里准备和构建，成功后整个换成 `current/`。所以**应用目录是只读的代码**，运行时要写的数据放 `DATA_DIR`（`moe guide data`）。

应用名（`name`）是 1–40 位小写字母、数字、`-`，同时是目录名和默认域名前缀。`moe-notify`、`moengine-console` 被平台占用。

## moe.yaml

```yaml moe.yaml
name: demo                  # 必填
title: Demo                 # 显示名（通知标题前缀等），默认等于 name
hosts: [demo]               # 域名前缀，默认 [name]
access: login               # public | login | private
public_paths: [/share/*]    # access 限制之外仍公开的路径
static: web                 # 静态文件目录
spa: true                   # 无扩展名的路径回退到 index.html
run: python3 -u -m backend  # 后端启动命令
build: yarn install --frozen-lockfile && yarn build   # 部署时在服务器上执行
health: /healthz            # 启动检查路径
backend_paths: [/api/*]     # 同时有 static 和 run 时转给后端的路径
kv:
  app_write: members        # 应用作用域 KV 的写权限
cron:
  - {name: tick, schedule: "*/5 * * * *", tz: Asia/Shanghai, path: /api/tick}
inbound:
  - {prefix: "demo ", path: /api/inbound}
  - {fallback: true, path: /api/inbound}
notify: true                # 会发通知就要声明
origins: [https://example.com]
callbacks: [https://example.com/callback]
stop:
  timeout: 20s
dev: yarn dev --port $PORT --host 127.0.0.1   # 只在 moe dev 里用
```

未知字段会报错。每个字段：

| 字段 | 说明 |
|---|---|
| `name` | 应用名，同时是服务器上的目录名；规则见上 |
| `title` | 显示名；默认 `name` |
| `hosts` | 域名前缀的列表；不含点的是前缀，拼上平台的应用域名后缀（`<前缀>.<后缀>`）；含点的当完整域名，要管理员配好 DNS 和反向代理。不能和别的应用或平台域名重复 |
| `access` | `public` 任何人；`login` 任何登录用户；`private` 只有 owner 和成员。**不写就由数据库决定，默认 `private`**，这时 `moe access` 能改；写了就以文件为准，`moe access` 会报错（`moe guide auth`） |
| `public_paths` | 精确路径或结尾 `*` 的前缀，不受 `access` 限制；仍会解析身份。不能用 `/_moe/` |
| `static` | 静态文件目录，相对项目根；不能指到项目外 |
| `open` | Lite only: `text`, `markdown`, `image`, `media` or `pdf` lets a registered static app open that kind of file via `moe.document`. Text and Markdown can be written back. `moe.document.resolve(ref)` turns a relative image or link in the document into a loadable URL. Use `--with <app-name>` to choose it. |
| `spa` | 为 true 时，没有扩展名又找不到文件的路径回退到 `index.html` |
| `run` | 后端启动命令，用 `/bin/sh -c` 在应用目录里执行；写了才有后端进程 |
| `build` | 部署时在服务器的 `staging/` 里执行；上传时被 `.gitignore` 排除的构建产物不会带上，所以前端要么写 `build`，要么确保产物没被忽略 |
| `health` | 启动检查的路径，默认 `/`；返回状态码小于 500 就算启动成功，最多等 30 秒 |
| `backend_paths` | 同时有 `static` 和 `run` 时，这些路径转给后端，默认 `/api/*` |
| `kv` | `app_write` 决定应用作用域 KV 谁能写：`members`（默认）、`login`、`anyone`（`moe guide data`） |
| `cron` | 定时任务，到点 POST 到 `path`；需要 `run`（`moe guide background`） |
| `inbound` | 接收用户从微信、Telegram 等渠道发来的消息；需要 `run` |
| `notify` | `true` 表示应用会给用户发通知（`POST /v1/notify`）。**不声明就不能发**（返回 403），也不会出现在用户的通知来源列表里，用户没法单独设置它的通知发到哪；需要 `run`（`moe guide background`） |
| `origins` | 允许带 token 跨域调用的来源，用于用户脚本和外部前端（`moe guide auth`） |
| `callbacks` | SSO 回调的完整 URL（`moe guide auth`） |
| `stop` | `timeout` 是收到 SIGTERM 后等多久再强杀，默认 10 秒，最长 5 分钟 |
| `dev` | 前端开发服务器的命令，只在 `moe dev` 用，线上忽略（`moe guide deploy`） |

只有 `name` 必填。纯静态应用写 `name`、`access`、`static`（以及 `build`）就够了。没有 `run` 也没有 `static` 的应用只有平台接口（KV、Files、登录），例如用户脚本的数据存储。

## 请求怎么到应用

按应用的域名转发。进来之后：

1. `/_moe/*` 归平台（登录 `/_moe/auth/*`、KV、Files、客户端脚本），**应用不能占用这个前缀**；其余路径包括 `/auth` 都归应用自己。
2. 按 `access` 和 `public_paths` 做访问检查；不通过，页面请求跳去登录，其他请求返回 401 或 403。
3. 只有 `static`：找文件，找不到是 404。`spa: true` 时无扩展名的路径回退 `index.html`。以点开头的文件（除了 `.well-known`）不会提供。
4. 只有 `run`：全部转给后端。
5. 同时有 `static` 和 `run`：命中 `backend_paths` 的转给后端；其余先找静态文件，找不到再转给后端。**注意 `spa: true` 会让无扩展名的路径总能找到 `index.html`**，所以不在 `/api/*` 下的后端路由要写进 `backend_paths`。

静态文件的缓存：`.html`、`sw.js`、`.webmanifest` 不缓存；`assets/` 下带哈希的文件长期缓存；其余缓存 5 分钟。

转给后端的请求，平台删掉会话 cookie 和平台 token，再写入 `X-Moe-*` 头（`moe guide auth`）。WebSocket 和流式响应会原样透传。

## 后端的运行约定

- **工作目录**是应用目录（`apps/<名字>/current/`），`run` 里的相对路径从这里算。
- **监听 `127.0.0.1:$PORT`。** 端口由平台在 20000–20999 里分配并记住，不要写死，也不要监听 `0.0.0.0`（否则别人能绕过平台的访问控制）。
- **环境变量**只有这些：`PATH`、`HOME`、`LANG` 等少数系统变量，加上
  - `PORT`、`MOE_APP_ID`
  - `DATA_DIR`：持久数据目录（`data/apps/<名字>/`），平台建好，权限 700，部署不会动它
  - `MOE_APP_URL`：应用的完整地址
  - `MOE_INTERNAL_URL`、`MOE_INTERNAL_TOKEN`：调用平台内部接口（发通知、建定时任务等，见 `moe guide background`）；token 每次启动重新生成
  - 用 `moe env set` 设置的变量（密钥放这里）
- **健康检查**：启动后平台反复请求 `health`，30 秒内没有就杀掉重启。
- **关闭**：收到 SIGTERM 后要在 `stop.timeout`（默认 10 秒）内退出，否则被强杀。
- **崩溃自动重启**，间隔 1 秒起翻倍，最长 30 秒；5 分钟内连续失败 5 次标记为 `failed`，需要 `moe restart` 或重新部署。
- **日志**：标准输出和标准错误带时间戳写进 `data/logs/<名字>.log`（10 MiB 滚动，保留 3 份），`moe logs -f` 看。**Python 的 `print` 在管道里是块缓冲，日志会延迟很久**：用 `python -u`、`print(..., flush=True)`，或 `moe env set PYTHONUNBUFFERED=1`。

## 构建

`build` 在服务器的 `staging/` 里用 `/bin/sh -c` 执行，最多 20 分钟，输出实时显示在 `moe deploy` 里；失败就不会换版本，线上不受影响。构建的环境变量和后端进程一样走白名单（再加上 `http_proxy` 等代理变量和 `CI=true`），**没有** `moe env` 设置的变量。构建产物要放在 `static` 指向的目录，或后端需要的位置。
