# moe-core

MoEngine v2 的核心进程，设计见 `../plans/2026-12-14-moe-v2.md`。已完成第 0–4 步：

- 按 Host 分发：平台域名（登录、SSO、控制台）；App 域名（静态文件、后端进程、`/auth/*`）。
- 管理 App 进程：随 core 启动和停止，崩溃自动重启，日志写入 `data/logs/<id>.log`。端口存在 `data/core.sqlite`，默认从 20000–20999 分配，可在控制台修改。
- 存储：App 域名上的 `/_moe/v1` KV 和 Files，浏览器客户端 `/_moe/client.js`。
- 定时任务和内部接口：App 后端通过 `MOE_INTERNAL_URL` 创建定时任务、读写任意用户的 KV/Files、查用户、发通知。
- 通知（`internal/notify`）：通知设置、快速通知 URL、微信公众号回调、Web Push / 企业微信 / iLink / Telegram；App 用 `POST /v1/notify` 发通知，用 `moe.yaml` 的 `inbound` 接收消息。
- 控制台：通知中心、设置中心（时区、快速通知、渠道、通知分配、已授权设备）、系统管理（用户、通知服务、App 状态 / 访问 / 成员 / 端口 / 定时任务 / 日志、代码来源、git 刷新并重启、部署记录）。
- 账号：浏览器会话 cookie（每个域名各一个，App 会话靠静默跳转建立）和 SSO 换 token（跨域、原生 App、用户脚本）两种方式；访问模式 public / login / private 加成员。

## 构建和运行

```bash
cd core
go build -o bin/moe-core ./cmd/moe-core
printf '%s\n' "$PASSWORD" | bin/moe-core --root .. user add <name> --admin   # 第一次：建管理员
bin/moe-core --root ..
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `--root` | 当前目录 | 包含 `apps/`、`data/`、`config.json` |
| `--listen` | `127.0.0.1:4532` | HTTP 入口，前面由反向代理提供 TLS 并保留原始 Host |
| `--public-origin` / `--app-suffix` | 读 `config.json` | 平台地址、裸 hostname 的后缀 |
| `--app-ports` | `20000-20999` | 自动分配端口的范围 |
| `--internal-listen` | `127.0.0.1:4531` | 内部接口，只能是本机地址 |
| `--notifications` | `true` | 是否启用通知、渠道和 inbound；`false` 时相关接口返回 503 |
| `--channel-polling` | `true` | 是否轮询 iLink / Telegram。**用线上数据的副本在本地测试时必须设成 `false`**，否则会抢走线上机器人的消息 |
| `--default-tz` | `config.json` 的 `default_timezone`，否则 UTC | `moe.yaml` 里没写 `tz` 的 cron 用的时区 |

子命令：`user add <name> [--admin]`（从标准输入读密码）、`user admin <name> [--off]`、`account-code`（一次性注册 / 改密链接）。

从旧引擎迁移（只在新的 `data/core.sqlite` 上执行一次）：

```bash
bin/moe-core --root .. migrate-users ../data/engine.db        # 全部用户，保留 ID；管理员取 config.json 的 admin_user_ids
bin/moe-core --root .. migrate-kv ../data/engine.db gugu gptweb  # 旧 records 里的 kv 记录
bin/moe-core --root .. migrate-notifications ../data/engine.db  # 通知渠道、偏好、快速通知 URL、inbound 路由
```

控制台：`<平台地址>/console/`。

## 登录

- 会话 cookie 只属于当前域名。App 域名第一次访问时 `/auth/login` 静默跳到平台 `/auth/sso` 再回到 `/auth/callback`，已在平台登录时不需要输入密码。本地 `*.localhost` 和线上逻辑完全一样。
- App 会话挂在平台会话下面；在任何 App 或平台退出 = 退出全部。
- 转发给 App 前删除会话 cookie 和平台 token；App 只能看到 `X-Moe-User-Id`、`X-Moe-User-Name`（percent-encode）、`X-Moe-Role`（owner / member / user / guest）、`X-Moe-Timezone`、`X-Moe-Request-Id`、`X-Moe-Trigger`。
- 带会话 cookie 的写请求，`Origin` 必须等于当前站点，App 不用处理 CSRF token。
- App 域名上：`GET /auth/me`、`GET /auth/login?return_to=/path`、`GET /auth/callback`（登录流程内部使用）、`POST /auth/logout`。需要登录时，页面请求 302 到 `/auth/login`，其他请求返回 401 和 `login_url`。
- SSO：`/auth/sso?app_id=&callback_url=&state=` → 回调带 `code` → `POST /api/v1/auth/exchange {app_id, code, callback_url, device_name}` 换 `mot_` token。回调地址必须写在 `moe.yaml` 的 `callbacks` 里；平台为每个 App 提供中继回调 `<平台>/auth/sso-callback?app=<id>`，只把授权码 postMessage 给该 App 的域名和 `origins`。
- 从旧引擎迁移来的密码：SHA-256 哈希迁移时套了一层 scrypt（`scrypt-legacy$`），登录成功后改存普通 scrypt；明文密码迁移时直接转成 scrypt。

## KV、Files 和浏览器客户端

两个作用域：`user`（当前用户私有，需要登录）和 `app`（App 共享）。`app` 作用域里，能访问 App 的人都能按 key 读、按 ID 下载，所以随机 key 或文件 ID 可以当分享链接；只有 owner 和成员能列举；写入和删除由 `moe.yaml` 的 `kv.app_write` 决定（`members` 默认 / `login` / `anyone`）。

| 请求 | 说明 |
|---|---|
| `GET/PUT/DELETE /_moe/v1/kv/{user,app}/<key>` | 值是任意 JSON，≤ 1 MiB；key 可以含 `/`。`If-Match: <version>` 条件写，`If-None-Match: *` 只在不存在时写，冲突返回 412 |
| `GET /_moe/v1/kv/{user,app}?prefix=&cursor=&limit=&values=1` | 按 key 排序分页 |
| `POST /_moe/v1/files?scope=&name=` | 请求体是文件内容，或 multipart 的 `file` 字段；默认上限 200 MiB |
| `GET /_moe/v1/files/<id>[?download=1 \| ?meta=1]`、`DELETE` | 支持 Range；HTML、SVG 等一律作为附件下载 |
| `GET /_moe/v1/files?scope=&cursor=&limit=` | 按上传时间倒序 |

KV 和文件登记按 App 分库，存在 `data/moe/<app>/moe.sqlite`，文件内容在同目录 `blobs/`（按 SHA-256 去重），不在 App 的 `DATA_DIR` 里，备份要连 `data/moe/` 一起带上。旧版放在 `core.sqlite` 里的 kv/files 表会在 core 启动时自动搬过去并删除旧表。

客户端不需要登录就能下载，App 域名和平台域名上都有：`/_moe/client.mjs`（ES 模块）、`/_moe/client.js`（脚本，全局变量 `Moe`）。

```js
import { createClient } from '/_moe/client.mjs';
const moe = createClient();                 // 同源：用登录 cookie
const user = await moe.ensureLogin();       // 未登录时跳去登录，回来后继续；{ redirect: false } 只检查
await moe.me();                             // { user, role }
const kv = moe.kv('user');
await kv.set('draft', { text: 'hi' });
await kv.get('draft');                      // 不存在时返回 undefined
const f = await moe.files.upload(file, { onProgress: (p) => console.log(p.percent) });
img.src = moe.files.url(f.id);
```

跨域（用户脚本）：写法相同，`ensureLogin()` 改为弹窗换 token 并存进 localStorage（失效时自动清掉）：

```js
const moe = Moe.createClient({
  baseUrl: 'https://<app>.831.moe',
  sso: { platformOrigin: 'https://app.831.moe', appId: '<app>' },   // 可加 storage: { get, set, remove }
  fetch: Moe.gmFetch(GM_xmlhttpRequest),                            // 页面 CSP 挡住请求时
});
await moe.ensureLogin();   // 弹窗需要由点击触发
```

## 内部接口和定时任务

App 进程启动时拿到 `MOE_INTERNAL_URL` 和 `MOE_INTERNAL_TOKEN`（每次启动重新生成，用来识别是哪个 App），请求带 `Authorization: Bearer $MOE_INTERNAL_TOKEN`。

| 请求 | 说明 |
|---|---|
| `GET /v1/app`、`GET /v1/users/<id>` | 当前 App；用户名和时区 |
| `/v1/kv/...`、`/v1/files...` | 和浏览器的 `/_moe/v1` 一样，但不受访问限制；`user` 作用域用 `?user_id=` 指定用户 |
| `POST /v1/cron` | `{name?, at, path, data?}` 一次性，或 `{name?, schedule, tz, path, data?}` 周期。同名的运行时任务整个替换，所以可以用 `remind:<id>` 这样的名字做幂等 |
| `GET /v1/cron`、`GET/PATCH/DELETE /v1/cron/<id 或 name>` | PATCH 只改 `{"enabled": bool}`；`moe.yaml` 里的任务不能删 |
| `POST /v1/notify` | `{user_id, title, body, url?, data?}`，标题前自动加 App 的 `title`（没有时用 `name`），按用户的通知分配投递 |

到点时 core `POST` 到 App 后端的 `path`，请求体是 `data`（没有时是 `{}`），请求头有 `X-Moe-Trigger: cron`、`X-Moe-Cron-Name`、`X-Moe-Scheduled-At`。2xx 算成功。

- `moe.yaml` 的 `cron` 每次加载时同步：同名的保留（连同暂停状态），删掉的删除。没写 `name` 时按 `(path, schedule, tz)` 识别。
- 错过的周期任务不补跑；一次性任务 24 小时内补跑，成功后删除。handler 要能接受迟到和重复执行（core 在执行中途退出时会再执行一次）。
- 连续 5 次失败自动停用；一次性任务失败后按 1、2、4、8 分钟重试。结果写进 App 日志。
- 控制台 API：`GET /api/v1/admin/apps/<id>/cron`、`PUT .../cron/<job>/enabled`、`POST .../cron/<job>/run`。

## 通知和 inbound

数据在 `data/services.sqlite`（和 `core.sqlite` 分开，备份要一起带上），日志在 `data/logs/moe-notify.log`，渠道密钥读 `config.json`（改了要重启 core）。平台域名上的入口：

| 路径 | 说明 |
|---|---|
| `/api/v1/notifications/...` | 当前用户的通知设置，要求平台会话，写请求检查 Origin |
| `/api/push/<token>` | 快速通知 URL（GET / POST，不需要登录） |
| `/inbound/wechat` | 微信公众号回调（签名校验用 `config.json` 的 `wechat_token`） |
| `/console/sw.js`、`/console/manifest.webmanifest` | WebPush 的 service worker；路径不能变，已有订阅绑在上面 |

inbound：用户在微信 / iLink / Telegram 发的消息按前缀（或 fallback）路由到 App。App 在 `moe.yaml` 声明：

```yaml
inbound:
  - {prefix: "nk ", path: /api/inbound}
  - {fallback: true, path: /api/inbound}
```

用户添加支持 inbound 的渠道时自动建好这些路由（之后可在设置里删改）。消息到达时 core `POST` 到 App 的 `path`，请求头 `X-Moe-Trigger: inbound`、`X-Moe-User-Id`、`X-Moe-User-Name`、`X-Moe-Timezone`，请求体：

```json
{"text": "去掉前缀后的正文", "channel": "wechat", "prefix": "nk ", "sender_id": "...", "endpoint_id": "...", "external_message_id": "...", "raw": {}}
```

返回 `{"reply": "..."}`（或 `text/plain`）就把这段文字回复给用户；返回其他内容不回复。同一条消息只投递一次；处理失败时用户收到“消息处理失败”。

## App 目录

```
apps/<id>/current/moe.yaml     目录名必须等于 name
data/apps/<id>/                DATA_DIR，部署不会动它
data/logs/<id>.log             进程输出
```

App 后端必须监听 `127.0.0.1:$PORT`。进程拿到的环境变量只有 `PATH`、`HOME`、`LANG` 等少数系统变量，加上 `PORT`、`DATA_DIR`、`MOE_APP_ID`、`MOE_APP_URL`、`MOE_INTERNAL_URL`、`MOE_INTERNAL_TOKEN`。

## 部署

三种来源走同一流程：在 `apps/<id>/staging/` 准备代码并执行 `build`，停旧进程，与 `current/` 交换，启动后通过健康检查才删掉旧代码，否则换回。只有管理员能调用（浏览器会话或 `moe` 的 token）；`current` 是软链接的 App 不能部署。

| 请求（平台域名） | 说明 |
|---|---|
| `POST /api/v1/admin/apps/<id>/deploy` | JSON `{"source":"git","repo","branch","commit"}` 或 `{"source":"pull"}`；或 `Content-Type: application/gzip` 的项目包（根目录有 `moe.yaml`，≤ 200 MiB）。返回 `{"deploy_id"}` |
| `GET /api/v1/admin/deploys/<deploy_id>?offset=N` | `{deploy, log, offset}`，每秒轮询到 `deploy.status` 不是 `running` |
| `GET /api/v1/admin/apps/<id>/deploys` | 最近 20 次部署 |
| `GET /api/v1/admin/git-key` | 运行 core 的用户的 SSH 公钥 |

- git 只接受 https 和 ssh 地址，用运行 core 的用户的 SSH key 和 git 配置；需要输入密码时直接失败。
- 服务器检出里已跟踪的文件被改过时拒绝部署，`pull` 还要求能快进；请求加 `"force": true` 丢弃。
- 已有检出时复制一份再 fetch，`node_modules` 和 `.git/objects` 用硬链接。重新 clone 和上传会丢掉 `current/` 里未跟踪的文件，运行数据要放 `DATA_DIR`。
- `build` 的环境变量和 App 进程一样走白名单（另带代理变量和 `CI=true`），超时 20 分钟。
- 在 `staging/` 里建的 venv，命令行脚本的 shebang 指向 `staging/`，交换后失效；`run` 里用 `.venv/bin/python -m ...`。
- 反向代理要放宽上传大小（nginx 的 `client_max_body_size 200m`）。

## moe 命令行

```bash
cd core && go build -o bin/moe ./cmd/moe
moe login app.example.com          # 打开浏览器确认登录码
cd <项目目录> && moe deploy        # 或 moe pull <app>、moe logs -f
```

`moe help` 列出全部命令。`moe deploy` 在仓库根目录且改动已提交、推送时走 git 部署；有没提交或没推送的改动时退出，`--upload` 改为上传；不是仓库根目录时直接上传。上传遵守 `.gitignore` 和 `.moeignore`，`.env*`、`node_modules`、`.venv`、`.git`、`.moe` 总是不传。

登录凭证在 `~/.config/moe/config.json`（权限 600），也可以用环境变量 `MOE_SERVER`、`MOE_TOKEN`。token 有效期 90 天，在控制台“已授权设备”里可以吊销；它只能管理应用和部署，不能管理账号。

## moe dev（本地开发）

```bash
cd core && go build -o bin/moe ./cmd/moe
cd <项目目录> && moe dev           # 目录里要有 moe.yaml
```

在进程内启动和线上同一套 gateway、账号、KV/Files、内部接口和 supervisor，不需要服务器。地址是 `http://<host>.localhost:3000`（完整域名的 host 也加 `.localhost`），数据在项目的 `.moe/dev/`。启动时执行一次 `build`，改 `moe.yaml` 自动重新加载，输入 `r` 回车重启后端。

| 参数 / 命令 | 说明 |
|---|---|
| `--port`、`--no-build`、`--reset` | 端口、跳过构建、清空本地数据 |
| `--notify` | App 发的通知同时发到你自己的设备（要先 `moe login`） |
| `--user owner\|alice\|bob\|guest` | 默认身份：管理员（默认）、成员、其他登录用户、未登录 |
| `/__dev/user?name=alice` | 在浏览器里切换身份；`curl` 用 `-H 'X-Dev-User: alice'` |
| `moe dev cron list` / `run <name\|path>` | 定时任务不自动触发，手动执行 |
| `moe dev inbound [--user U] "文本"` | 按 `inbound` 声明投递给本地后端，打印回复 |

通知（`/v1/notify`）默认只打印在终端。和线上一样，带会话的写请求要有正确的 `Origin`；`curl` 带上 `X-Dev-User` 即可。

前端热更新：`moe.yaml` 加 `dev`，写前端开发服务器的命令，它要监听 `$PORT`，例如 `cd frontend && vite --port $PORT --strictPort --host 127.0.0.1`。`backend_paths`（默认 `/api/*`）交给后端，其余请求（含 WebSocket）交给它。线上忽略 `dev`，但**服务器上的 core 要先更新到认识这个字段的版本**，否则加载 `moe.yaml` 会报未知字段。

## 测试

```bash
go test ./...
```

supervisor 和 gateway 的测试会用 `python3 -m http.server` 等起真实进程；`internal/notify` 的测试用本机的假服务器代替推送服务和机器人接口，不联网。
