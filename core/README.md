# moe-core

MoEngine v2 的核心进程，设计见 `../plans/2026-12-14-moe-v2.md`。已完成第 0–4 步：

- 按 Host 分发：平台域名（登录、SSO、控制台）；App 域名（静态文件、后端进程、`/_moe/auth/*`）。
- 管理 App 进程：随 core 启动和停止，崩溃自动重启，日志写入 `data/logs/<id>.log`。端口存在 `data/core.sqlite`，默认从 20000–20999 分配，可在控制台修改。
- 存储：App 域名上的 `/_moe/v1` KV 和 Files，浏览器客户端 `/_moe/client.js`。
- 定时任务和内部接口：App 后端通过 `MOE_INTERNAL_URL` 创建定时任务、读写任意用户的 KV/Files、查用户、发通知。
- 通知（`internal/notify`）：通知设置、快速通知 URL、微信公众号回调、Web Push / 企业微信 / iLink / Telegram / 自定义 URL（GET，`{title}` `{body}` `{app}` `{app_id}` `{url}` 占位）；App 在 `moe.yaml` 里声明 `notify: true` 后才能用 `POST /v1/notify` 发通知（没声明返回 403，也不在用户的通知来源列表里），用 `inbound` 接收消息。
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
| `--root` | 当前目录 | 包含 `apps/`、`data/`；配置文件是 `data/config.json`（含密钥，随 `data/` 一起备份），没有时用默认值并在日志里警告 |
| `--listen` | `127.0.0.1:4532` | HTTP 入口，前面由反向代理提供 TLS 并保留原始 Host |
| `--public-origin` / `--app-suffix` | 读 `config.json` | 平台地址、裸 hostname 的后缀 |
| `--app-ports` | `20000-20999` | 自动分配端口的范围 |
| `--internal-listen` | `127.0.0.1:4531` | 内部接口，只能是本机地址 |
| `--notifications` | `true` | 是否启用通知、渠道和 inbound；`false` 时相关接口返回 503 |
| `--channel-polling` | `true` | 是否轮询 iLink / Telegram。**用线上数据的副本在本地测试时必须设成 `false`**，否则会抢走线上机器人的消息 |
| `--default-tz` | `config.json` 的 `default_timezone`，否则 UTC | `moe.yaml` 里没写 `tz` 的 cron 用的时区 |

子命令：`update [--check] [--force]`（从 GitHub 最新 release 原地更新自己，重启后生效）、`user add <name> [--admin]`（从标准输入读密码）、`user admin <name> [--off]`、`account-code`（一次性注册 / 改密链接）。

从旧引擎迁移（只在新的 `data/core.sqlite` 上执行一次）：

```bash
bin/moe-core --root .. migrate-users ../data/engine.db        # 全部用户，保留 ID；管理员取 data/config.json 的 admin_user_ids
bin/moe-core --root .. migrate-kv ../data/engine.db gugu gptweb  # 旧 records 里的 kv 记录
bin/moe-core --root .. migrate-notifications ../data/engine.db  # 通知渠道、偏好、快速通知 URL、inbound 路由
```

控制台：`<平台地址>/console/`（新界面，React，源码在 `web/`，见下面“控制台前端”）。通知、应用、设置、管理四页都在新界面里。

## MoEngine Lite

`moe zergit` 只在回环地址监听，独立入口为 `http://app.localhost:4533`，端口被占用即退出。它与 Core 共用 `internal/console` 的静态资源与图标，通过 `/api/v1/console` 选择入口；Lite 不启动平台数据库、管理员登录、Web Push 或应用后端。调试 Lite 用构建后的控制台，不把会重写 Origin 的 Vite 开发代理指向 Lite。

**认证与内容。** 一次性凭证在登录 URL 的 fragment 中，两分钟内有效，页面先清除地址栏再 POST 交换。登录态只在当前进程中有效，使用 host-only、HttpOnly、SameSite=Strict Cookie，校验 Host 与写请求 Origin。退出本机登录会使所有本机控制台登录失效，断开 SSE，不中断 Claude。Cookie 不按端口隔离，勿在同一主机名的其他端口运行不可信服务。后续生成应用必须使用独立 Host，不能继承控制台权限。前端使用 agent-mini 的 MIT Markdown 渲染器（`web/src/chat/vendor/`，许可证随控制台分发），用 DOMPurify 按白名单净化后插入 DOM；不直接访问模型回复里的本机路径、不自动加载远程媒体。

**状态与执行。** `~/.moe/lite.db` 以本机 owner 1 保存文本草稿、引用、目录设置、置顶归档、模型窗口和订阅额度快照。草稿带版本号，冲突不覆盖；图片仅留在当前页面，提交后由 Claude 保管。模型与强度偏好、上次会话 ID 保存在当前浏览器。额度仅取最近一次 CLI 上报，首版假定一个官方订阅，不主动请求模型刷新，切换账号后快照可能过时。历史从 `CLAUDE_CONFIG_DIR`（默认 `~/.claude`）的 `projects` 读取，不改写 JSONL。仅管理本服务发起的轮次，不检测终端同时写入，切回原生 CLI 前请等当前任务结束。每次运行保持 stdin 打开，运行中发来的消息直接写入，以 CLI 回显的 UUID 确认 Claude 已读到；没有后台任务时，一轮结束即关闭 stdin，此后的消息由下一次运行接手。

每轮用独立的 `claude -p`，新建传 `--session-id`，继续传 `--resume`，始终使用 `--permission-mode auto`。Auto 不是操作系统沙箱，首版无网页审批或自动放宽权限。同一会话串行，服务内用消息 ID 去重。启动时固定历史文件偏移，SSE 最多每 90ms 发送一次可替换的当前轮快照，重连重新取得快照，结束后切回落盘历史。未实现服务崩溃恢复或本机多用户隔离。

**其他助手。** `internal/lite/agent` 定义共同接口，`claude`、`codex`、`pi` 各自实现，`agents.go` 按会话选择。Codex 使用 `codex app-server`，pi 使用 `pi --mode rpc`，Claude 和 Codex 每次运行启动一个进程。pi 要加载用户的扩展，一轮结束后进程保留 15 分钟、最多 3 个（`agent.Warm`，其他后端也可接入），会话文件被别处改动、扩展自行开始新一轮或运行出错时放弃复用。跨轮的进程无法用环境变量携带当前页面和轮次，`$MOE_CLI` 改向 `/api/lite/turn/<id>` 查询。pi 扩展的 `select`、`confirm`、`input`、`editor` 弹窗转为 `Progress.Asks`，由用户在对话中回答；仅限终端的界面不支持。历史仍只读各自的原生文件（`CODEX_HOME`、`PI_CODING_AGENT_DIR`），会话 ID 与原生 ID 的对应存在 `metadata` 的 `agent:<id>`。Codex 固定为 `workspace-write`、开启网络且不询问，因为 `$MOE_CLI` 要访问本机 4533 端口。自动压缩窗口只作用于 Claude。平台差异集中在 `lite/agent/launch_*.go`：Windows 上绕过 npm 的 `.cmd` 外壳，并用 Job 结束全部子进程。没有 Git Bash 时 Claude Code 自动改用 PowerShell，pi 改用 `powershell` 工具。真实 CLI 的端到端测试需要指定程序目录：`MOE_AGENT_BIN=<目录> go test ./internal/lite -run TestRealAgents`，模型由本地假服务代替。

**Shell 写法。** 指令、guide 和命令输出都按 Bash 书写 `"$MOE_CLI" …`，由 `internal/shell` 在 moe 打印时按父进程改成 PowerShell 写法；新增输出经过 `shell.Text` 即可，不必写两份。JSON 和 JS 参数用 `shell.Value` 读取，`-` 表示标准输入。

### 远端网关

以 `public_origin=https://app.831.moe` 为例，工作台是 `w-<节点ID>-lite.831.moe`，应用是 `a-<隔离标识>-<节点ID>-lite.831.moe`。都只占一个 DNS 标签，复用 `*.831.moe` 解析和 HTTPS 证书。Core 保留这两类 Host，普通部署不能注册。**主域和通配符域名都要把原始 Host 转给同一个 Core 实例**，不能仅转发 app 域名或把所有 Host 改写为 app 域名。开发时 `http://app.core.localhost:4532` 对应 `*.core.localhost:4532`。

- Lite 主动连接 `wss://app.831.moe/api/v1/remote/tunnel`。边缘代理需允许 HTTP/1.1 WebSocket Upgrade，保留 Authorization、X-Moe-Node-Key，读写超时应长于心跳。通配符站点关闭响应缓存和 SSE 缓冲，允许 Range 和所需上传大小。不要在网关统一添加阻止嵌入的 `X-Frame-Options` 或更严格的 `frame-ancestors`。不要记录 Cookie、凭据、请求正文或包含启动票据的查询串。
- `internal/relay` 定义单层域名和 WebSocket/yamux 协议。Lite 首流发送节点名称和已固定应用的 ID、标题；Core 按账号在内存聚合。未固定的应用、展示历史、会话、文件（包括已固定的文件）不随目录上报。Core 没有自己的资源库，只把云端和其他节点的固定应用用 `moe.pins` 交给当前节点页面显示；固定状态仍各存在原处：云端在 Core，资源在各自节点。其他 stream 每条承载一个 HTTP 请求，直接交给 Lite 浏览器入口，不能拨任意 TCP 地址、访问 127.0.0.1 CLI 路由或使用独立登录凭据。传输中断后主动重连，不重放写入请求。重建会话可能丢失未保存的页面内存状态。
- Core 从已登录的浏览器会话签发一次性票据（20 秒），绑定目标节点和直连/隧道模式，管理员不能代替所有者。同机浏览器探测 `hosted.localhost:4533` 并匹配节点 ID，优先直连。隧道还需 Lite 验证设备：Core 控制台顶层页面的 IndexedDB 按节点存不可导出 Web Crypto 私钥，代工作台 iframe 签名（Safari 不持久化跨源 iframe 的 IndexedDB；旧版存在 iframe 里的密钥会自动移交），Lite 验证一次性挑战的签名，未识别的公钥须通过终端六位码确认（两分钟）。Lite 存公钥指纹，Core 不保存设备配对关系。配对与账号登录是两道独立检查。`moe zergit --revoke-devices` 使本机全部远程设备重新配对；`--revoke-core` 关闭 Core 接入，二者均不终止 Claude 任务。
- **信任边界**：HTTPS 在服务器终止，并非浏览器到 Lite 的端到端加密。Core 和前置代理能够看到经过它们的内容；只接入可信服务器。Lite 元数据中的节点密钥决定长期域名，不要让两台同时在线的电脑共用同一份 `lite.db`。

### Lite 本地托管与实时事件

`moe host [目录]` 将已构建的静态项目登记到运行中的 `moe zergit`，清单需要 `name` 和 `static`，可选 `spa: true`。只读取显式登记的目录，忽略公网 hosts 和访问模式，不运行 build、dev、run；带 run 的项目暂不支持。文件变化直接从磁盘读取，修改清单后需重新登记。`moe unhost <name>` 撤销授权和登记，但不删除项目或业务数据。同名不同目录需先取消旧登记；普通工程默认按清单名和规范化目录生成本机身份。`moe show ./quiz.html` 隐式登记单文件并分配独立身份；`moe migrate <旧路径> <新路径>` 将身份和数据关联转到已准备好的 HTML 或静态工程，不搬动文件。`--local --current-user` 使用 Lite 当前身份访问私有数据。新对话交接引用的文案见 `internal/lite/handoff.go`。

登记表在 `~/.moe/lite.db`，KV 和 Files 使用 `~/.moe/data/moe/<本机身份>/`。控制台通过 POST 为指定 Host 签发 30 秒一次性票据，应用在独立的 `m-<标识>.app.localhost:4533` 下换取自己的 HttpOnly Cookie。注销控制台或取消登记会断开旧订阅。应用无权访问 Chat 和控制台 API，不能假定 Host 本身代表已授权。只把可信项目的公开构建目录作为 static，应用代码以该应用本地 owner 身份读写数据。

CLI 的 `--local` 显式使用 `127.0.0.1:4533` 与进程级 `~/.moe/zergit.token`，不读取云端配置，不把控制凭据下发到网页。所有支持的写入都经过同一服务实例的 `moeapi.Stores`。Core、Lite 和 `moe dev` 的订阅各自独立，直接操作 SQLite 或另一进程的写入不会广播。`/_moe/v1/events` 只传变更提示，慢客户端积压时改发 `sync`。15 秒心跳，约两分钟后正常断开并由 EventSource 重连鉴权，Core 应用网关在实际投递变更时还会复核身份和角色。反向代理要禁用 SSE 缓冲。用法见 `moe guide data`。

### 预装应用

`internal/lite/preinstalled/` 有文本编辑器、Markdown 编辑器、图片查看器、音视频播放器和 PDF 阅读器，都是不需要构建的原生 HTML、CSS、JS，直接随 `moe` 嵌入。第三方库由 `web/build-preinstalled.mjs`（`yarn build` 的一步）写入各应用的 `web/vendor/`（不进 git），文件名固定：CodeMirror 编译成 IIFE，`codemirror.js` 以 `window.CM` 完整导出各个包，`languages.js` 在首屏后加载并复用同一份实例；`milkdown.js` 以 `window.Milkdown` 导出 Crepe、Milkdown kit、ProseMirror 和代码块所用的 CodeMirror；PDF.js 直接复制官方发布文件。首次启动 Lite 时解出普通静态项目并登记，将安装原版保存在 `~/.moe/preinstalled-base/<name>.zip`。再次启动时，若内置版本与安装原版不同：每个文件都等于原版或新版的应用自动更新（原版 zip 最后替换，中断后可重来），有个人修改的在终端询问，默认不更新，同意后先备份再覆盖；没有终端时只提示。不复活已删除或取消登记的应用。`moe preinstalled diff <name>` 查看个人修改。

其他静态项目也可以在 `moe.yaml` 声明 `open: text`（或 `markdown`、`image`、`media`、`pdf`），`moe host` 后用 `moe show ./notes.txt --with <项目名>` 或在资源库选择该应用打开文件。`createClient()` 返回的 `moe.document` 在无文档时为 `null`，否则提供节点 `path`、`cwd`、`name`、`url`、`readText({ifNoneMatch}?)`（返回 `{text,version}` 或未变化时 `null`）、`writeText(text,{ifMatch})`（返回新版本，冲突抛出 `status: 412`）及 `watch(callback)`（返回停止函数）。后者复用应用 SSE；初次和重连时收到 `sync`，`document-changed` 提示条件重读，`watch-error` 提示手动刷新。读取其他工作文件仍用 `/_moe/localfiles/`，写回仅针对打开的文档。`moe.lifecycle.setDirty(bool)` 提醒工作台关闭前确认。`resolve(ref)` 把文档里的相对图片或链接换算成页面可读取的地址，范围不超出已授权的工作目录。二进制文件的 `writable` 为 false，直接用 `url` 读取，支持 Range 和条件请求。只用可信的应用打开文件。

应用内划词默认显示「引用并提问」，打开 composer。应用调用 `moe.chat.selection(selector, read)` 后，`selector` 内的选区改由工作台显示「引用 / 回复 / 发送到」浮层。选中时只传坐标；用户点按钮后才调用 `read(range, text)`，返回 `{text, location}`，`location` 是「L12」「第 3 页」这样的短标签。该接口对所有应用一样，预装应用没有特例。

`moe.sharedState` 的远端回调可以返回 Promise。拒绝时，错误会返回给发起修改的 AI，不会在工作台弹出运行异常。

### Chat 展示请求

`moe host --show` 先登记，再和 `moe show` 走同一个只允许本机 CLI 调用的展示接口。`--session` 优先，否则取 Claude 子进程的 `MOE_CHAT_SESSION`。`lite.db` 只接受空库或当前版本，其他旧库会拒绝启动且不做修改，见 [DATABASE.md](internal/lite/DATABASE.md)。会话在首条消息被接受时才成为工作区成员；草稿和仅被发现的历史不是成员，`show` 会提示先发送消息。工作区键沿用首个会话 UUID，成员关系独立于归档。每次展示记录来源，`show --refresh` 仅提示更新并沿用上一次邀请的返回目标。应用使用记录绑定项目、原工作目录和数据身份；消息引用只说明用户指的是什么，不改变默认路由；`moe kv|files … --local --from <usageId>` 单次只读来源。`moe use <路径或应用名> --fresh`、`--share --from <usageId>` 或 `--copy --from <usageId>` 一次性绑定空白、来源或复制的数据空间并展示。复制保留文件 ID、KV 版本以及 app/user 作用域；代码和本机目录文件不在快照内。会话内自动路由，本地终端可以加 `--session UUID`，省略则访问默认数据。详见 `moe guide reuse`。

`/_moe/localfiles/<路径>` 是认证应用的只读文件流（GET、HEAD、Range），不占用普通网站路径。独立启动使用项目目录；从对话展示时绑定展示当时的工作目录，按应用数据空间和目录隔离浏览器来源与授权，KV、Files 和事件走该空间。目录本身、隐藏路径、符号链接及越界请求不可读。应用脚本可读普通源码和数据，不只媒体；只对可信应用使用，避免把敏感文件放在工作目录。关闭标签不是撤权；注销或 unhost 撤销相应授权。Markdown 从受认证的控制台文档接口读取，图片相对源文件解析，不把网页代码托管在控制台来源。

控制台重新向服务申请单次票据再挂载 iframe。应用在控制台下级域名上独立成源，与控制台同站以便嵌入时使用 Strict Cookie；旧的 `m-<标识>.localhost` 地址不再使用。控制台 CSP 限制可嵌入来源，应用仅允许控制台作为祖先，iframe sandbox 不开放顶层导航。应用页不接收 Chat 订阅、不参与会话鉴权。应用数据变更只走自身 SSE，同一应用的新展示请求只提示刷新。所有运行视图在同一父节点下、以固定顺序排列，左右移动和手机切换只改 CSS 位置，不重新加载 iframe；不要把它们移进面板子树。没有通用 RPC、自动执行回调或 HMR。

Chat 中独占一行的本地文件链接保留下载入口，支持的音视频可用浏览器原生控件直接播放。内联图片和播放器不注册 Shared State。点「在工作台打开」或从聊天附件菜单的「文件管理」打开文件时，文件加入发起会话的工作区；仅浏览、上传或从全局资源库选文件不会绑定并排的对话。图片查看器支持缩放、平移和可见时自动更新；音视频交接保留时间，不自动播放，解码能力取决于浏览器。`moe show ./clip.mp4 --state '{"currentTime":83.4}'` 以秒定位，`duration` 和 `paused` 只读。

### 消息编辑与应用交互

普通输入框与应用共用 Composer。未发送的引用列表以 JSON 字符串保存到原草稿的 quote 字段，图片只留在当前页面。发送时将引用、评论逐行加 `> `、`→ ` 前缀，来源用 `[标题]`，结构化资料用 JSON 代码块或本地文件引用，附件区以独立的 `---` 结束。历史只读 Claude 原生消息，完整匹配才折叠成卡片，否则显示原文。SQLite 不另存已发送消息结构。

`moe.chat.compose({message, context, images})`（至少一项，`images` 最多 4 张 PNG/JPEG/GIF/WebP 的 `Blob` 或 data URL，每张 12 MiB，用户确认发送后才上传，`request` 为兼容别名） 通过 `moe.chat.request.v1` 向精确的 Lite 控制台 Origin 发提议。父页面核对 iframe 的实际窗口和签发票据的 Origin，不接受子页面提供的会话 ID、模型、身份或批准标志。一次只打开一份临时草稿，桌面为可拖动的非模态窗、手机为模态窗；用户确认后宿主生成独立 CID，把编辑后的问题和引用资料作为一条普通消息交给已有的 Chat 发送接口，保留原有草稿。子页面只能收到匹配请求 ID 的 `moe.chat.receipt.v1` 状态，不回传目标、编辑内容、历史或模型输出。请求不自动重试，回执去重只在当前面板生命周期内保留最近 128 个 ID。`/api/lite/ask/resolve` 只读推荐 current（默认）、return、topic 或 new；submit 复用 Chat 发送接口，按 CID 去重。首次确认新建主题讨论才写入 `(resource,topic)` 绑定，改选既有对话不合并工作区。资料超过 16 KiB 时以私有文件保留在 `~/.moe/attachments/<session>/`，消息只写文件引用，不自动清理。没有独立页面弹窗、后台提问权限或自动执行授权。

## 控制台前端

源码在仓库根的 `web/`（React + Vite + TypeScript + Tailwind v4 + Radix + TanStack Query + motion）。产物输出到 `core/internal/console/webdist/`（不进 git），由 `go:embed` 打进 `moe-core` 和 `moe`；没构建时 `/console/` 提示“前端还没构建”，`go build` 和 `go test` 照常能过。

```bash
./run.sh              # 构建前端、moe-core 和 moe，然后在本机运行 moe-core（本地测试）
./run.sh test         # go vet、go test、前端的类型检查和测试
./run.sh build        # 只构建
./run.sh build arm64  # 同时编译 linux/arm64（前端和架构无关，只构建一次）
./release.sh patch    # 发布 moe 和 moe-core：检查、测试、打 v* 标签并推送，GitHub Actions 发布 release
cd web && yarn dev    # 本地开发：Vite 在 :5173，/api 等代理到本机 moe-core（MOE_DEV_TARGET / MOE_DEV_HOST 可改）
yarn typecheck && yarn test
```

- 路由是路径路由（`/console/apps/<名字>/logs`），未知路径回退到 `index.html`；带 hash 的资源永久缓存，构建时预压缩成 gzip，core 按 `Accept-Encoding` 直接返回。
- service worker、manifest 和图标仍由 core 在 `/console/sw.js` 等固定路径提供（已有的 Web Push 订阅绑在上面），前端不能改这几个路径。
- 登录、设备确认、账号设置这几个页面仍是后端渲染（`templates/`）。
- 控制台与应用共享 `core/internal/moeapi/client/theme.css`，控制台通过 `web/src/index.css` 对接 Tailwind；应用按需引入 `/_moe/theme.css`（仅变量）或 `/_moe/ui.css`（含主题、原生控件、分栏布局），无需构建。Chat 和 Markdown 文档共用本地 KaTeX，在 Markdown 净化后排版，禁用可信 HTML。
- Lite 的 Chat SSE 只携带工作区版本号，资源另行读取。浏览器全局保存左右两组标签、选中项、布局和处理过的展示序号。`/api/lite/library` 返回已登记项目和历史使用记录，不含目录授权或启动票据。应用标签按使用记录区分，同一项目可以在不同任务目录打开；从应用入口独立打开仍使用项目目录。切换任意对话只重建左侧；两边列表均为浮层，手机底栏切换应用和对话。并排不建立关联，Ask 优先使用已关联的当前对话，否则推荐原展示来源或新建。关闭标签不删除资源，不影响其他设备。业务数据必须落在 Go 端 KV、Files 或明确选定的文件，不用浏览器持久化。
- 页面出错时会直接显示错误和堆栈，可以一键复制。
- 电脑：左侧栏 + 应用列表/详情分栏；手机：底部标签栏、列表和详情各占一页，弹窗和“更多操作”变成底部抽屉。

## 接口路径

应用相关接口在 `/api/v1/apps/...`（`GET /api/v1/apps` 列表、`GET /api/v1/apps/<id>` 详情、`/deploys/<id>`、`/git-key`）；真正只给管理员的在 `/api/v1/admin/...`（用户、账号链接、通知服务状态、`POST /api/v1/admin/reload-apps`）。旧路径 `/api/v1/apps/...` 在旧控制台删除前继续可用。

调试线上数据的接口（App 的 owner 和管理员，命令行 token 即可）：`/api/v1/apps/<id>/moe/kv/...`、`/moe/files...`（和 `/_moe/v1` 同一套，不受访问限制，`?user=<名字>` 或 `?user_id=` 指定 user 作用域的用户）；`GET .../data`（列 `DATA_DIR`）、`GET .../data/file?path=`（下载，SQLite 用 `VACUUM INTO` 取一致的快照）、`POST .../data/sql`（`{file, sql, write, limit}`，一次一条语句，默认 `query_only`，拒绝 ATTACH / DETACH / VACUUM，写入记日志）；`POST .../token` 铸一个 5 分钟的 App token（`moe curl` 用）。对应命令 `moe kv|files|data|sql|curl`。列表里的“代码来源”是服务器缓存 30 秒的，详情现取。

## 登录

- 会话 cookie 只属于当前域名。App 域名第一次访问时 `/_moe/auth/login` 静默跳到平台 `/auth/sso` 再回到 `/_moe/auth/callback`，已在平台登录时不需要输入密码。本地 `*.localhost` 和线上逻辑完全一样。
- App 会话挂在平台会话下面；在任何 App 或平台退出 = 退出全部。
- 转发给 App 前删除会话 cookie 和平台 token；App 只能看到 `X-Moe-User-Id`、`X-Moe-User-Name`（percent-encode）、`X-Moe-Role`（owner / member / user / guest）、`X-Moe-Timezone`、`X-Moe-Request-Id`、`X-Moe-Trigger`。
- 带会话 cookie 的写请求，`Origin` 必须等于当前站点，App 不用处理 CSRF token。
- App 域名上：`GET /_moe/auth/me`、`GET /_moe/auth/login?return_to=/path`、`GET /_moe/auth/callback`（登录流程内部使用）、`POST /_moe/auth/logout`。需要登录时，页面请求 302 到 `/_moe/auth/login`，其他请求返回 401 和 `login_url`。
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
- 控制台 API：`GET /api/v1/apps/<id>/cron`、`PUT .../cron/<job>/enabled`、`POST .../cron/<job>/run`。

## 通知和 inbound

数据在 `data/services.sqlite`（和 `core.sqlite` 分开，备份要一起带上），日志在 `data/logs/moe-notify.log`，渠道密钥读 `data/config.json`（改了要重启 core）。平台域名上的入口：

| 路径 | 说明 |
|---|---|
| `/api/v1/notifications/...` | 当前用户的通知设置，要求平台会话，写请求检查 Origin |
| `/api/push/<token>` | 快速通知 URL（GET / POST，不需要登录） |
| `/inbound/wechat` | 微信公众号回调（签名校验用 `data/config.json` 的 `wechat_token`） |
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

## 每人自己的应用

任何有账号的人都可以发布应用，管理员管所有应用。这是“君子协定”式的：平台只在接口层面挡住“操作别人的应用”，**不限制应用能做什么**——同学的后端和你的服务以同一个系统用户运行，技术上碰得到服务器上的一切，靠约定不去碰。

| | 管理员 | App 的 owner | 其他人 |
|---|---|---|---|
| 部署（git / 上传 / git 刷新）、重启、启停、启用 / 禁用、日志、部署记录 | 所有应用 | 自己的 | 看不到（404） |
| 访问模式、成员、端口、定时任务 | 所有应用 | 自己的 | 看不到 |
| 删除 | 所有应用（外部应用除外） | 自己的 | 看不到 |
| 转移 owner（`moe owner`）、检测 App 变化、用户和账号链接、通知服务状态 | 可以 | 不可以 | 不可以 |
| 外部应用 | 可以 | 不可以 | 不可以 |

- **一个 App 一个 owner**，没有 developer。owner 在自己的应用里的角色是 `owner`（`X-Moe-Role`、KV 的 app 作用域写权限都按这个算）。现有应用没有 owner，只有管理员能管。
- **认领：** 部署一个还不存在的名字（磁盘上没有目录、也没人认领），这个应用就记在部署者名下；名字已被占用返回 409。管理员部署新名字也一样归自己（想让它变成没有 owner 的平台应用，用 `moe owner --none`）；管理员部署已经存在、没有 owner 的应用，owner 不变。第一次部署失败时认领保留，可以重试，或用 `moe delete` 放掉。
- **`moe delete <app>`**（`DELETE /api/v1/apps/<id>?confirm=<id>`）：停进程，删除代码目录、`data/apps/<id>/`、KV 和文件（`data/moe/<id>/`）、日志、部署记录、端口、定时任务、访问设置、成员、会话和 token、通知里指向它的 inbound 路由。**找不回。** 需要输入应用名确认（或 `--confirm <名字>`）。外部应用不能删。
- **`moe owner <user> [--app 名字]`**（`PUT .../owner`）：只有管理员；`--none` 变回没有 owner 的平台应用。
- `moe apps` 只列自己能管的，多一列 owner。

## 外部应用

不属于 MoEngine 体系的程序（navidrome、filebrowser、frpc 等）也能让 core 反向代理、启停、收日志。放在 `apps/<id>/` 下，配置文件叫 `moe_external.yaml`（和 `current/moe.yaml` 二选一）；目录里放程序本身即可，没有部署、git 刷新和 `build`，更新程序就是自己替换文件再重启。

```yaml
port: 4533            # 可选。程序占用的端口，core 不分配；显示、排序、冲突检查都用它。只写 port 不反向代理
access: public        # 可选。写了才反向代理（需要 port）：public | login | private
hosts: [music]        # 反向代理时的域名，默认目录名，拼 .831.moe
health: /ping         # 反向代理时的检查路径，默认 GET /

# 进程管理，三选一；都不写 = 只反向代理，进程由别的东西管
run: ./navidrome      # A：core 直接管（前台运行），日志进 data/logs/<id>.log，崩溃自动重启，core 退出时一起停
control:              # B：调用现有脚本，core 不监督进程，core 重启时服务不会断
  start:  /etc/init.d/navidrome start
  stop:   /etc/init.d/navidrome stop
  status: /etc/init.d/navidrome status   # 可选；退出码 0 = 运行中，没有就看端口能不能连上
autostart: false      # 仅 B：core 启动时不自己执行 start（默认 true），只有手动 start / enable 才会
log_file: /root/Programs/navidrome/navidrome.log   # 仅 B：供控制台和 moe logs 读取
dir: .                # 可选，工作目录，默认应用目录
env: {ND_ADDRESS: 127.0.0.1}   # 仅 A
```

- 没写 `access` 的（frpc、ssserver）是纯进程管理：没有域名和访问控制；写了 `port` 的会显示端口、参与冲突检查，没有 `status` 脚本时也用它判断运行状态。
- 网关原样透传：**不拦截 `/_moe`**（除登录接口 `/_moe/auth/` 外；navidrome 自己用 `/auth/login`），不写 `X-Moe-*` 头。`access` 不是 public 时前面加 MoEngine 登录，登录接口在 `/_moe/auth/` 下。反向代理必须显式写 `access`（只写 `port` 不会公开），避免误公开。
- 有访问控制时程序必须只监听 `127.0.0.1`，否则直接访问端口就绕过了。
- 方式 A 的程序有 `DATA_DIR`（`data/apps/<id>/`，core 建好，权限 700），在 `run` 里用 `$DATA_DIR` 告诉程序把数据放这里，就会随整个 `data/` 一起备份；占空间又能重新生成的缓存不要放进去。例：`run: exec ./fb -d "$DATA_DIR/filebrowser.db"`。没有 `MOE_APP_URL`、内部接口 token 等 MoEngine 的东西。
- 方式 B：core 只在启动时和 `enable` 时，状态不是运行就执行 `start`（`autostart: false` 时启动时不执行，开机顺序仍由原来的启动脚本负责）；崩了不会拉起。脚本输出写临时文件而不是管道（start-stop-daemon 留下的后台进程会占着管道），命令最多等 60 秒。
- **不要把密钥写进 A 的 `run` 命令行或 `env`**：core 会把完整命令写进日志。密钥用 `moe env set` 设置，在 `run` 里写成 `$变量`，例如 `run: exec cloudflared tunnel run --token $CFD_TOKEN --protocol http2`，`env: {PATH: ...}` 放不是密钥的配置。`moe env` 的变量在 `env` 之后生效（同名覆盖），设置或删除后进程自动重启；值存在 `core.sqlite`（明文），读不出来。方式 B 和只代理的没有 core 管的进程，不能用 `moe env`。
- 外部应用写了 `port`（不管代理与否）就不会被自动分配占用，也不能和平台或其他应用的端口冲突。

## 启用、禁用、启动、停止

所有应用（MoEngine 应用和外部应用）都适用，意思照 systemd：

| 命令 | 持久 | 效果 |
|---|---|---|
| `moe enable <app>` | 是 | core 启动时拉起它；并且现在就启动 |
| `moe disable <app>` | 是 | core 启动时不拉起；并且现在就停止 |
| `moe start / stop <app>` | 否 | 只改现在的状态，core 重启后恢复；停止后“检测 App 变化”不会又拉起它 |

被禁用的应用网关返回 503，域名仍然占着。被禁用或停止的应用，定时任务直接跳过，不算失败。控制台每个应用有“启用”开关和启动 / 停止按钮。

## 部署

三种来源走同一流程：在 `apps/<id>/staging/` 准备代码并执行 `build`，停旧进程，与 `current/` 交换，启动后通过健康检查才删掉旧代码，否则换回。管理员或这个 App 的 owner 能调用（浏览器会话或 `moe` 的 token），见下一节；`current` 是软链接的 App 不能部署。

| 请求（平台域名） | 说明 |
|---|---|
| `POST /api/v1/apps/<id>/deploy` | JSON `{"source":"git","repo","branch","commit"}` 或 `{"source":"pull"}`；或 `Content-Type: application/gzip` 的项目包（根目录有 `moe.yaml`，≤ 200 MiB）。返回 `{"deploy_id"}` |
| `GET /api/v1/deploys/<deploy_id>?offset=N` | `{deploy, log, offset}`，每秒轮询到 `deploy.status` 不是 `running` |
| `GET /api/v1/apps/<id>/deploys` | 最近 20 次部署 |
| `GET /api/v1/git-key` | 运行 core 的用户的 SSH 公钥 |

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

`moe` 或 `moe help` 显示本地工作台帮助。`moe help publish` 列出发布和服务器管理命令，包括 `enable / disable / start / stop`。`moe guide publish` 介绍发布流程和相关指南。`moe deploy` 在仓库根目录且改动已提交、推送时走 git 部署；有没提交或没推送的改动时退出，`--upload` 改为上传；不是仓库根目录时直接上传。上传遵守 `.gitignore` 和 `.moeignore`，`.env*`、`node_modules`、`.venv`、`.git`、`.moe` 总是不传。

登录凭证在 `~/.moe/config.json` 的 `login` 字段中（权限 600）。不读取旧路径或旧版平铺配置，升级后请重新 `moe login`。也可以用环境变量 `MOE_SERVER`、`MOE_TOKEN`。token 有效期 90 天，在控制台“已授权设备”里可以吊销；它只能管理应用和部署，不能管理账号。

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
