# 数据放哪里

Lite 网页直接用内置浏览器 SDK：在 `<script type="module">` 中写 `import { createClient } from '/_moe/client.mjs'` 和 `const moe = createClient()`，后续复用该实例。普通脚本可改用 `<script src="/_moe/client.js"></script>` 和 `const moe = Moe.createClient()`。这些 URL 由运行中的服务提供，不是本机文件；无需项目源码、安装包或搜索磁盘。网页向对话提问或提交结果用 `moe.chat.compose()`，见下方「应用内 Ask AI」。

三种存储，按需选：

| 存储 | 适合 | 限制 |
|---|---|---|
| **KV** | 小块 JSON：设置、草稿、每个用户一条记录 | 值 ≤ 1 MiB，key ≤ 512 字节；按 key 存取，支持前缀和更新时间过滤，不支持关联 |
| **Files** | 用户上传的文件、图片、附件 | 单个 ≤ 200 MiB；按内容去重 |
| **`DATA_DIR`（后端自己的数据）** | 要查询、排序、关联的结构化数据；SQLite；后端生成的文件 | 需要写后端；没有平台提供的迁移工具 |

KV 和 Files 不需要后端，前端直接用；后端也能用。选择的依据是数据长什么样：一堆“每个用户一份”的小文档用 KV；开始要“找出所有满足某条件的记录”时，换成后端加 SQLite。

## KV

两个作用域：

- `user`：当前用户私有，需要登录，别人读不到。用当前用户作用域区分数据，不把用户名或固定用户 ID 写入键名。Lite 独立与嵌入模式共享本机身份，显示名可随 Core 登录变化；云端部署使用真实云端身份。
- `app`：整个应用共享。**能访问应用的人都能按 key 读**，所以随机 key 可以当作分享链接；只有 owner 和成员能列举所有 key；谁能写由 `moe.yaml` 的 `kv.app_write` 决定：`members`（默认）、`login`、`anyone`。

```js
const moe = Moe.createClient()
await moe.ensureLogin()
const kv = moe.kv('user')                 // 或 moe.kv('app')
await kv.set('draft', { text: 'hi' })     // 值是任意 JSON
await kv.get('draft')                     // 不存在返回 undefined
```

HTTP 接口（前端用 `/_moe/v1`，同样的接口后端用 `$MOE_INTERNAL_URL/v1`）：

| 请求 | 说明 |
|---|---|
| `GET / PUT / DELETE /_moe/v1/kv/{user,app}/<key>` | key 可以含 `/` |
| `GET /_moe/v1/kv/{user,app}?prefix=&cursor=&limit=&values=1` | 按 key 排序分页，每页最多 1000 条；`values=1` 带上值 |

每个值有版本号。条件写：`If-Match: <version>` 只在版本没变时写（防止覆盖别人的改动），`If-None-Match: *` 只在不存在时写，冲突返回 412。

`kv.list({ updatedAfter: ms })` 和 `kv.all({ prefix, updatedAfter: ms })` 对应 HTTP `updated_after`、CLI `moe kv ls --updated-after MS`。筛选 `updated_at > ms`（Unix 毫秒）的现存记录，仍按 key 翻页。没有删除历史；并发修改、同毫秒更新都可能漏掉，不能当作同步游标。

### 订阅变更

登录后同源网页共用一条 `GET /_moe/v1/events` SSE。先订阅再读取；初次连接、重连、恢复前台及事件积压时都会收到 `{type:'sync'}`，需要重新读数据。不主动调用模型、不重载整个页面。事件不持久化，可能合并或重复，不要根据通知直接增减计数。

```js
let generation = 0
const stop = kv.subscribe(async event => {
  const current = ++generation
  const draft = await kv.get('draft')
  if (current === generation) renderPreview(draft) // 不覆盖正在编辑的输入框
}, { key: 'draft' }) // 也可用 { prefix: 'note/' } 或省略条件
const off = moe.subscribe('analysis', loadAnalysis) // 默认 user
await moe.invalidate('analysis') // 文件或其他数据库已提交后，显式通知重读
// 页面卸载时 stop(); off()
```

KV 事件仅包含 `{type:'kv', scope, key, op:'put'|'delete'}`，主题事件为 `{type:'topic',scope,topic}`。`user` 只通知本人；`app` 事件只给能列举共享键的成员和 owner，普通访客即使能按 key 读也不能订阅共享键名。主题可传 `{scope:'app'}`，发送共享主题还要求写权限。后端可 `POST $MOE_INTERNAL_URL/v1/events/invalidate?user_id=1`，JSON 为 `{"scope":"user","topic":"analysis"}`，带内部 token；共享主题不传 user_id。跨域 token SDK 不支持订阅。

### 前端写 KV 要注意

- **不要给带数据的 `fetch` 加 `keepalive: true`（`navigator.sendBeacon` 同理）。** 浏览器规定所有进行中的 keepalive 请求的请求体加起来不能超过 64 KiB：超过的请求会一直 pending 或直接失败，而且是整个页面共用这个额度，所以会表现成“只有第一次写成功，后面的都卡住”。`client.js` 自己不用 keepalive，用 `kv.set` 就没事。想在关页面前保存，在 `visibilitychange`（变成 hidden）时用普通 `kv.set` 写，值要小；值大就平时多存几次，不要靠关页面那一下。`sendBeacon` 只能发 POST 也带不了请求头，写 KV（PUT）本来就用不了。
- **值 ≤ 1 MiB**，超过返回 413。一个大文档整个重写成本高：按内容拆成多个 key（例如一条记录一个 key），列举用前缀。
- **频繁写入要防抖。** 输入框每敲一个字就写不如停 0.5–1 秒再写，同一个 key 连续写也不要并发多个请求（等上一个返回再发下一个，或只发最新的）。
- **多个标签页、多台设备写同一个 key 是后写覆盖先写。** 要避免就读出 `version`，写的时候带 `ifVersion`，遇到 412 时重新读、合并再写。
- **写失败要处理，不要吞掉。** 常见的：401（登录过期，调 `ensureLogin()`）、403（`app` 作用域你没有写权限，见 `kv.app_write`）、412（版本冲突）、413（值太大）。界面上要让用户看到“没保存成功”。
- key 最长 512 字节、不能含控制字符；`undefined` 会被存成 `null`。

后端通过内部接口读写任意用户的数据：`user` 作用域用 `?user_id=<ID>` 指定用户，不受访问控制限制。内部接口要带 `Authorization: Bearer $MOE_INTERNAL_TOKEN`。

## Files

```js
const f = await moe.files.upload(file, { onProgress: (p) => console.log(p.percent) })
img.src = moe.files.url(f.id)
```

`POST /_moe/v1/files?scope=&name=`（请求体是文件内容，或 multipart 的 `file` 字段）上传；`GET /_moe/v1/files/<id>` 下载，支持 Range；`?meta=1` 只取信息；`DELETE` 删除；`GET /_moe/v1/files?scope=` 按上传时间倒序列出。作用域和读写规则与 KV 相同。HTML、SVG 等一律作为附件下载，不会在应用的域名下执行。

## 后端自己的数据（`DATA_DIR`）

`DATA_DIR`（`data/apps/<名字>/`）是后端的持久目录：平台建好，权限 700，**部署不会动它**。SQLite 数据库、后端生成的文件放这里。

- 一个应用只有一个后端进程，SQLite 就够用。打开时用 WAL 模式和 busy timeout；部署时旧进程会先停再启新的，不会有两个进程同时写。
- **表结构的变更要自己写迁移**：平台没有这个功能。用 `PRAGMA user_version` 记版本，启动时按顺序执行还没执行的（示例见 `moe guide recipes`）。
- 每条数据存**用户 ID**（`X-Moe-User-Id`）作为归属，不要存用户名。
- 缓存和能重新生成的临时文件不要放进 `DATA_DIR`，它整个被备份。放应用目录里的 `cache/` 之类（部署换目录时会丢，没关系）。
- 应用目录是只读的代码，部署会整个换掉；往那里写的东西会丢。

## 本地工作台

先运行 `moe zergit`，再从已构建的静态应用目录执行 `moe host`，在应用页打开。`moe kv`、`moe files` 和 `moe invalidate` 加 `--local` 才会走 Lite；它与 `moe dev`、云端数据分开。CLI 默认是共享 app 作用域，JS SDK 默认是私有 user 作用域。对应 `moe.kv('user')` 要用 `moe kv set draft '"hello"' --local --app ./quiz.html --current-user`。非 KV 数据更新后可以 `moe invalidate analysis --local --app ./quiz.html --current-user` 提示网页重读。`--current-user` 仅限 Lite，不与 `--user` 混用；云端用 `--user` 指定真实用户。大 JSON 先确认输出格式再用管道或重定向交给脚本处理，只把必要样本和摘要带入对话。不要把敏感内容放在主题名里。

### 在 Lite 对话旁展示应用

Lite 启动的 Claude 进程会收到 `MOE_CLI`（当前 moe 可执行文件路径）和 `MOE_CHAT_SESSION`（当前会话 ID）。优先使用 `"$MOE_CLI" show ./quiz.html`，单文件无需 host。需要多文件时，在独立目录写 `moe.yaml` 和 `web/index.html`，例如 `name: live-note`、`static: web`。不要把整个工作目录当作静态根目录。

```bash
"$MOE_CLI" host ./live-note --show                # 登记并请求当前会话展示
"$MOE_CLI" kv set text '"新的内容"' --local --app live-note
"$MOE_CLI" show live-note                          # 已登记的应用可再次展示
```

普通终端用 `moe context --session <UUID>` 查看工作目录与关联应用，`moe migrate <旧路径> <新路径>` 将应用登记迁移到已准备的新来源，保留数据。

普通终端可用 `moe show <name> --session <UUID>` 或 `moe host <dir> --show --session <UUID>`，UUID 取自 `/console/chat/<UUID>`。未指定会话时不猜最近活跃的对话。`moe host` 不加 `--show` 仍只登记；`moe unhost <name>` 取消登记。数据更新只写 KV，不要每次再 show。程序改动后可再次 show，已打开的同一应用会提示用户选择是否刷新。应用本身只用同源 SDK，不传递会话 ID、CLI 凭证或聊天内容。

### 应用内 Ask AI（Lite 工作台）

只在用户主动操作时调用 `moe.chat.compose`（旧名 `moe.chat.request` 是同一函数）。应用提交问题与当时的必要资料，不要把整个题库、凭证或无关个人数据发过去。宿主展示可编辑的确认窗，用户可以选择当前、已有或新建对话和模型。取消不会调用 Claude；确认后若 Claude 正忙，消息会插入正在进行的任务，回答只显示在 Chat。不要在应用里再实现聊天记录或运行管理。

```js
const moe = createClient() // 从 /_moe/client.mjs 导入 createClient
const receipt = await moe.chat.compose({
  message: '为什么不能选 B？',
  target: 'topic', topic: 'chapter:3', title: '第三章讨论',
  context: { question: '…', choices: ['…', '…'], answer: 'B' },
})
// receipt.status: accepted / cancelled / busy / unknown
```

`message` 和 `context` 至少提供一项。正文 `message` 上限 8000 个 UTF-16 代码单元，资料附件 `context` 支持文本、JSON 对象或数组，UTF-8 上限 4 MiB。超过 16 KiB 时，确认后宿主自动生成本机附件，不必自行落盘。`target` 只是推荐：默认 `new`，确认发送后才创建讨论。`current` 优先推荐已关联的当前对话，无关的并排对话不会自动接收资料，`return` 交回发起展示的对话，`new` 建相关讨论，`topic` 按稳定的 `topic` 键（最多 128 个 UTF-16 单元）续聊，`title` 可给建议标题。首次确认新建主题讨论才绑定；改选已有对话只转发本次。accepted 只代表已提交，不代表执行完成。unknown 或连接失败时先检查对话，不自动重发。从 Lite 的应用列表独立打开也能提问；无关联时建议新建对话。脱离工作台的独立浏览器页面不能提问，捕获 `panel_required` 并提示用户从 Lite 打开。示例见 `examples/quiz`。

## 查看和修改线上数据（调试用）

应用的 owner 和管理员能用命令行直接看、改线上的数据。**要改之前先让用户同意**；能在本地复现的问题，先把线上数据拉到本地再试（见下）。

KV 和 Files（平台管的）：

```bash
moe kv ls [--prefix P] [--values]                 # 默认看 app 作用域
moe kv get config/theme
moe kv set config/theme '{"dark":true}'           # 值必须是 JSON；写 - 从标准输入读
moe kv rm config/theme
moe kv ls --user alice --values                   # 加 --user 看某个用户的 user 作用域（用户名或 ID）
moe files ls [--user alice]
moe files get <id> [-o 文件]                      # 默认存成原文件名，已存在就报错
moe files put ./a.png [--user alice] [--as 文件名]
moe files rm <id>
```

`user` 作用域的数据本来只有本人能读，这里 owner 和管理员不受这个限制，所以只在调试需要时看，不要把别人的数据贴到别处。

`DATA_DIR`（应用自己管的）：

```bash
moe data ls                                       # 列出文件，标出 SQLite 数据库
moe data pull app.sqlite                          # 下载一份快照到 .moe/dev/apps/<名字>/，之后 moe dev 就用线上的数据
moe sql "SELECT id, body FROM notes LIMIT 20"     # 只读；只有一个数据库时自动选它，多个用 --db
moe sql --write "UPDATE notes SET body = 'x' WHERE id = 3"
```

- **应用正开着数据库也没关系。** `moe sql` 和 `moe data pull` 依赖 SQLite 的 WAL（应用要按本指南的写法开 WAL 和 busy timeout）：读不会挡住应用；快照是一致的，应用正在写也不会拷出半截。
- `moe sql` 默认只读，会改数据的语句要加 `--write`；一次只能一条语句；`ATTACH`、`DETACH`、`VACUUM` 不允许。写入会被记进平台日志。结果最多 1000 行（`--limit` 最多 10000），`--json` 输出原始 JSON。
- 写入和应用自己的缓存、迁移版本号可能不一致：改完让应用重启或确认它不依赖被改的数据。表结构变更不要用 `moe sql` 做，写进应用的迁移。
- `moe data pull` 只能下载 `DATA_DIR` 里的普通文件，符号链接和 `..` 都会被拒绝。

**调用应用自己的接口：** 有些数据只有应用自己知道怎么读（不是 SQLite，或要经过它的逻辑）。可以让应用提供一个只给 owner 的调试接口（检查 `X-Moe-Role` 是 `owner`），用 `moe curl` 调用：

```bash
moe curl /api/admin/stats
moe curl -X POST -d '{"id": 3}' -H 'X-Debug: 1' -i /api/admin/rebuild
```

`moe curl` 先向平台要一个只活几分钟的 token，再以你自己的身份请求应用的域名（应用看到的是一个普通的 owner 请求）。路径要以 `/` 开头；不跟随跳转。

## 备份和删除

整个 `data/` 目录（`DATA_DIR`、KV 和文件、通知的数据库等）是备份的对象，由管理员负责。`moe delete <应用>` 会删除这个应用的代码、`DATA_DIR`、KV、文件、日志和各种记录，**找不回**，先让用户确认。
