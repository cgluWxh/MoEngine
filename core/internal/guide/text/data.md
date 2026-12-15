# 数据放哪里

三种存储，按需选：

| 存储 | 适合 | 限制 |
|---|---|---|
| **KV** | 小块 JSON：设置、草稿、每个用户一条记录 | 值 ≤ 1 MiB，key ≤ 512 字节；按 key 存取，只能按前缀列举，没有查询和关联 |
| **Files** | 用户上传的文件、图片、附件 | 单个 ≤ 200 MiB；按内容去重 |
| **`DATA_DIR`（后端自己的数据）** | 要查询、排序、关联的结构化数据；SQLite；后端生成的文件 | 需要写后端；没有平台提供的迁移工具 |

KV 和 Files 不需要后端，前端直接用；后端也能用。选择的依据是数据长什么样：一堆“每个用户一份”的小文档用 KV；开始要“找出所有满足某条件的记录”时，换成后端加 SQLite。

## KV

两个作用域：

- `user`：当前用户私有，需要登录，别人读不到。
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

## 备份和删除

整个 `data/` 目录（`DATA_DIR`、KV 和文件、通知的数据库等）是备份的对象，由管理员负责。`moe delete <应用>` 会删除这个应用的代码、`DATA_DIR`、KV、文件、日志和各种记录，**找不回**，先让用户确认。
