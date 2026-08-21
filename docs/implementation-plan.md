# MoEngine 实施计划

状态：实施中（records、首轮数据迁移、Auth/SSO 与 MoEngineSDK 同步核心已完成）
范围：新后端、Cloud JavaScript SDK、NoteKit 接入、现有数据迁移  
原则：保持简单、单机优先、第一方应用、允许停机迁移

## 1. 已确定的方向

1. 新后端命名为 MoEngine，放在 `MoEngine/`，继续使用 Python、Flask 和 SQLite。
2. 不兼容 NoteKit 旧 API；NoteKit 前端改为使用新的 MoEngineSDK。
3. MoEngineSDK 统一处理 API 地址、Bearer token、同步传输、文件上传下载、actions、任务和通知调用。
4. NoteKit 现有的对象合并策略保留，但从 `Sync2` 中拆出网络传输和通用同步队列。
5. 不记录 mutation 历史，不创建 changes/event log；服务端只保存每条 record 的最新状态。
6. 使用全局递增的 `server_seq` 作为新同步协议的游标。
7. `status = -2` 的墓碑保留 30 天；NoteKit 已有的 29 天强制 full sync 逻辑继续使用。
8. `status = -1` 是 NoteKit 的业务状态，不当作可清理墓碑。
9. 每个应用都是一个 Python 模块，使用 dataclass 风格的 Python 配置；需要自定义逻辑时，在同一模块中显式注册 actions 和 jobs。
10. 第一阶段使用模块化单体，不做微服务、代码沙箱、通用 SQL、CRDT 或分布式任务系统。

## 2. 第一版目标

第一版完成后，一个新应用只需要注册 `app_id` 和允许的前端 origin，就可以获得：

- 用户登录与 SSO。
- 私有、公开只读、公开读写的数据空间。
- KV/JSON records 和增量同步。
- 文件上传、下载、删除与 metadata。
- 应用 actions。
- 持久化定时任务。
- Web Push、WeCom、iLink 等通知通道。
- 微信公众号和 iLink 消息入口。

NoteKit 应能：

- 从 GitHub Pages 等静态站点运行。
- 通过配置连接不同的后端 API 地址。
- 使用新 SDK 完成同步和文件访问。
- 保持现有的客户端合并、pending queue、墓碑和 full sync 行为。
- 使用应用 actions 完成 `rpost`、分享、提醒、Pomodoro 和消息处理等领域功能。

## 3. 暂不实现

- 旧 `/api/get-server-data`、`/api/handle-sync2` 等接口的兼容层。
- mutation/history/audit log。
- 任意远程 Python 代码上传或热加载。
- 应用之间的强安全隔离和 OAuth scopes。
- 通用查询语言和任意 SQL。
- 多机部署、消息队列和分布式 scheduler。
- 自动合并同一个 JSON record 内部的并发修改。
- 跨用户文件去重；第一版只在用户自己的空间内识别重复文件。

## 4. 建议目录结构

```text
MoEngine/
  server/
    app.py
    config.py
    db.py
    schema.sql
    auth.py
    records.py
    files.py
    jobs.py
    notifications.py
    messages.py
    actions.py
    apps/
      notekit.py
  MoEngineSDK/
    package.json
    src/
      client.ts
      auth.ts
      records.ts
      sync.ts
      files.ts
      jobs.ts
      notifications.ts
      actions.ts
  scripts/
    migrate_legacy.py
    verify_migration.py
  tests/
  docs/
  data/
```

Python 模块可以先保持小文件；只有实际变大时再拆 package。

## 5. 应用注册

所有应用统一使用 Python 文件和 dataclass 配置。没有自定义逻辑的应用只有配置，有自定义逻辑的应用在同一个模块中继续注册函数：

```python
app = Application(AppConfig(
    id="bookmarks",
    display_name="Bookmarks",
    origins=("https://example.github.io",),
    collections=(
        CollectionConfig(name="items", tombstone_ttl_days=30),
    ),
))

@app.action("note.rpost", auth="user")
def rpost(ctx, payload):
    ...

@app.job("reminder.fire")
def fire_reminder(ctx, payload):
    ...
```

只需要通用能力的应用省略装饰器函数即可。部署时由 `server/apps/__init__.py` 导入并注册这些 Python 应用模块；不读取 TOML、YAML 或数据库中的可执行配置。

不允许客户端传任意 Python 函数名；只有注册表中的 action/job 可以执行。

## 6. 数据模型

### 6.1 users 与 access_tokens

```text
users
- id
- username
- password_hash
- created_at

access_tokens
- id
- user_id
- token_hash
- device_name
- created_at
- expires_at
- last_used_at
- revoked_at
```

Token 使用随机 opaque token，数据库只保存哈希。不做 refresh token；过期后重新走 SSO。

### 6.2 spaces

```text
spaces
- id
- app_id
- owner_user_id nullable
- access_mode: private | public_read | public_rw
- public_key nullable
- metadata_json
- created_at
- updated_at
```

- 私有数据使用 `private`。
- NoteKit 分享使用不可预测的 `public_key`，读取不要求登录。
- 真正匿名读写的应用空间使用 `public_rw`，同时配置限流和容量上限。

### 6.3 records

```text
records
- app_id
- space_id
- namespace
- collection
- record_key
- value_json
- status
- server_seq
- created_at
- synced_at
- deleted_at nullable

UNIQUE(app_id, space_id, namespace, collection, record_key)
```

字段含义：

- `namespace`：应用内部逻辑数据库；NoteKit 初次迁移时保留完整旧 dbid，例如 `db-fdfa-v2main`。
- `collection`：例如 `node`、`prefer`、`file` 或普通应用的 `kv`。
- `record_key`：NoteKit 的 `ky/prky` 或其他应用自己的 key。
- `value_json`：完整业务 JSON；平台不解释 NoteKit 节点结构。
- `server_seq`：服务端分配的全局唯一递增序号，作为同步游标。
- `synced_at`：服务端接收该版本的 Unix 时间，供诊断和展示，不作为新同步游标。
- `deleted_at`：只在真正墓碑时设置，用于 TTL 清理。

SQLite 配置：

- 启用 WAL。
- 启用 foreign keys。
- 设置 busy timeout。
- 每个请求独立 connection，不共享全局 cursor。
- record upsert、sequence 分配和相关领域处理使用明确事务。

### 6.4 sync_clock

```text
sync_clock
- id = 1
- current_seq
```

批量写 N 条 records 时，在一个事务中领取 N 个连续序号。每条 record 的序号必须唯一，避免分页跨过同一序号的一部分数据。

### 6.5 files

```text
files
- id
- created_by_app_id
- owner_user_id
- uploaded_by_user_id nullable
- space_id
- storage_backend
- storage_key
- legacy_path nullable
- original_name
- extension
- mime_type
- size_bytes
- hash_algorithm
- content_hash
- width nullable
- height nullable
- created_at
- modified_at nullable
- source_created_at nullable
- source_modified_at nullable
- imported_at nullable
- metadata_json
- status
```

这些字段需要支持：

- 按用户统计 `SUM(size_bytes)`。
- 按应用统计存储使用量。
- 判断文件由哪个应用创建。
- 判断文件属于哪个用户和空间。
- 后续切换 LocalFS、S3 或其他对象存储，而不修改 record 内容。

数据库只保存相对 `storage_key`，不保存依赖部署目录的绝对路径。

### 6.6 jobs

```text
jobs
- id
- app_id
- handler_name
- owner_user_id nullable
- schedule_type
- schedule_json
- payload_json
- next_run_at
- enabled
- running_since nullable
- last_run_at nullable
- last_result_json nullable
- created_at
- updated_at
```

第一版部署使用一个 Web 进程和一个 scheduler/worker 进程。worker 根据 `app_id + handler_name` 查找已注册函数。

### 6.7 notification_endpoints

```text
notification_endpoints
- id
- user_id
- channel
- endpoint_json
- enabled
- created_at
- last_success_at nullable
- last_failure_at nullable
```

通用通知 payload：

```json
{
  "app_id": "calendar",
  "user_id": "505322",
  "title": "Reminder",
  "body": "...",
  "target_url": "https://example.github.io/calendar/item/1",
  "data": {}
}
```

NoteKit Service Worker 继续承担 Web Push 展示；点击时优先打开 `target_url`。

## 7. 同步 API

```http
POST /api/v1/apps/{app_id}/sync
Authorization: Bearer <token>
Content-Type: application/json
```

请求：

```json
{
  "space_id": "user:505322",
  "cursor": 18271,
  "limit": 300,
  "items": [
    {
      "namespace": "db-fdfa-v2main",
      "collection": "node",
      "key": "iAbc123",
      "value": {},
      "status": 0
    }
  ]
}
```

响应：

```json
{
  "saved": [
    {
      "namespace": "db-fdfa-v2main",
      "collection": "node",
      "key": "iAbc123",
      "server_seq": 18272
    }
  ],
  "changes": [],
  "next_cursor": 18272,
  "has_more": false,
  "server_time": 1787270000
}
```

这里的 `changes` 只是“当前 records 中 `server_seq > cursor` 的最新版本集合”，不是 changes 表或历史 mutation。

同步规则：

1. 服务端不理解或合并 JSON 内部字段。
2. 同一个 key 的后一次成功 upsert 成为服务端当前状态。
3. NoteKit 继续使用 payload 内的 `updated` 完成客户端冲突选择。
4. `status=-2` 写入墓碑并设置服务端 `deleted_at`。
5. 墓碑保留 30 天后由平台维护任务物理删除。
6. 客户端超过 29 天未同步时执行 full sync，保持 NoteKit 当前行为。

## 8. 文件 API

```text
POST   /api/v1/apps/{app_id}/files
GET    /api/v1/files/{file_id}
GET    /api/v1/files/{file_id}/content
DELETE /api/v1/files/{file_id}
```

上传响应返回稳定的 `file_id` 和 metadata。SDK 负责构造下载 URL，业务数据中不再拼接服务器磁盘路径。

旧 NoteKit 节点中的 `data/files/...` 和 `data/images/...` 第一阶段不批量改写：

1. 迁移 files 表时保存 `legacy_path -> file_id` 映射。
2. NoteKit 增加一个集中式文件 URL resolver。
3. SDK 的 `files.resolveUrl(ref)` 同时接受新 `file_id` 和旧路径。
4. 新上传只产生 `file_id`。
5. 等所有客户端稳定后，再决定是否离线重写旧节点引用。

这样可以避免一次性修改大量笔记 JSON，同时确保 GitHub Pages 能访问后端文件。

## 9. 文件 metadata 补全规则

现有数据初步盘点：

- 普通文件 220 个。
- 图片 390 个。
- 文件 metadata 610 条。
- 610 个 metadata 路径全部存在，没有重复路径。
- 文件和图片总量约 1.3GB。

迁移时对每个文件补齐：

1. `created_by_app_id = notekit`。
2. `owner_user_id` 从 `data/files/{user_id}` 或 `data/images/{user_id}` 提取。
3. `space_id = user:{user_id}`。
4. `size_bytes` 从文件系统实际 stat 获取，不信任旧 JSON。
5. `storage_key` 保存为相对路径，例如 `files/505322/abc.pdf`。
6. `content_hash` 优先使用已有文件名中的 MD5；格式不符合时重新计算 SHA-256。
7. `mime_type` 综合旧 metadata、文件扩展名和内容探测确定。
8. `original_name` 优先使用旧 `fileInfo.name`，否则使用磁盘文件名。
9. 图片读取 width/height；读取失败只记录 warning，不中止迁移。
10. `modified_at` 使用文件系统 mtime。
11. 支持 `st_birthtime` 的文件系统将其作为一个候选创建时间。
12. 能低成本读取时，补充嵌入时间：
    - 图片 EXIF `DateTimeOriginal/DateTimeDigitized`。
    - PDF metadata CreationDate/ModDate。
    - Office Open XML `docProps/core.xml` 中的 created/modified。
    - 视频在可用 `ffprobe` 时读取 `creation_time`，不可用则跳过。
13. `source_created_at` 选择最可信的嵌入创建时间；没有时使用 filesystem birthtime，再没有则留空，不伪装成精确上传时间。
14. 所有时间来源和解析 warning 写入 `metadata_json`，例如 `time_source=exif`。
15. `created_at` 表示新平台文件记录的创建时间；迁移数据同时设置 `imported_at`，不与原文件创建时间混用。

metadata 扫描必须是 best-effort：单个损坏文件不能阻止整个迁移。

## 10. MoEngineSDK

包名：`@moengine/sdk`。

入口：

```ts
const cloud = createCloudClient({
  baseUrl: import.meta.env.VITE_CLOUD_API_URL,
  appId: 'notekit',
  tokenStore: localStorage,
})
```

公开模块：

```text
cloud.auth
cloud.records
cloud.sync
cloud.files
cloud.jobs
cloud.notifications
cloud.actions
```

职责划分：

- SDK 负责 HTTP、API base URL、Bearer token、CORS 错误、批量分页、重试、上传进度和统一错误类型。
- SDK 的 sync 模块负责 pending queue、批量 push、cursor pull 和传输状态。
- 应用 adapter 负责本地数据库读写、主键获取、数据 normalize 和冲突合并。
- SDK 不依赖 Slate、React、NoteKit DOM 或 NoteKit IndexedDB schema。

建议的同步 adapter：

```ts
interface CloudSyncAdapter<T> {
  identity(item: T): string
  normalize(item: T): T | null
  readLocal(): Promise<T[]>
  writeLocal(items: T[]): Promise<void>
  merge(local: T[], remote: T[]): Promise<SyncMergeResult<T>>
}
```

NoteKit 实现 `NoteKitSyncAdapter`，把当前 `Sync2.smartMergeRefresh`、墓碑处理和本地刷新逻辑迁入该 adapter。最终 `Sync2` 只保留 UI 生命周期和同步状态展示。

pending queue 第一版可以保持与现在类似的内存合并方式；是否持久化 pending 不作为首版阻塞项。

## 11. 鉴权与 SSO

静态前端不依赖跨站 Flask session 做 API 鉴权。

流程：

1. App 跳转到后端统一登录页。
2. 后端登录域保留 HttpOnly SSO session。
3. 后端用一次性短期 code 跳转回已注册 redirect URI。
4. App 使用 code 换取长期 opaque access token。
5. SDK 使用 `Authorization: Bearer`。
6. 不提供 refresh token；token 过期后重新跳转，已有 SSO session 时无需再次输入密码。

必须校验：

- 精确 origin allowlist。
- 精确 redirect URI。
- state。
- 一次性 code 和短过期时间。
- token revoke。

Engine 端已经实现上述流程。NoteKit 本地开发注册为 `http://localhost:3000`，callback 为 `http://localhost:3000/v2/bootstrap.html`；exchange 会一次返回 token、用户信息、Engine URL 和包含 VAPID public key 的应用 client config。

## 12. NoteKit 拆分

### 保留在 NoteKit

- `updated` 字段比较。
- node/prefer 的业务结构。
- `smartMergeRefresh` 的冲突选择。
- IndexedDB 写入与内存树刷新。
- 29 天过期后 full sync。
- 同步 UI、Snackbar 和图标状态。

### 移入 SDK

- API base URL。
- token 附加。
- FormData/JSON transport。
- pending 合并和批次切分。
- push/pull 分页。
- cursor 保存接口。
- 网络错误规范化。
- 文件上传、下载 URL 和 metadata。

### 移入 NoteKit 后端应用模块

- reminder 从 node 派生和注册 job。
- `rpost` 与 AI 快速笔记。
- 分享发布和分享 metadata。
- Pomodoro job。
- 微信/iLink 消息到 NoteKit action 的映射。
- NoteKit 通知内容生成。

## 13. 数据迁移

现有数据源位于 `MoEngine/data/`，迁移期间视为只读。

当前只读盘点：

- 29 个用户。
- 94 张用户数据表。
- 原始数据库共 55,161 条用户 records；按标准化用户 ID 合并后为 55,147 条。
- 10,290 条 `status=-1` 业务记录。
- 当前 0 条 `status=-2` 墓碑。
- 用户表中所有 JSON 有效。
- 67 张分享数据表，共 7,049 条记录。
- 66 条分享 metadata。
- 一张无 metadata 的空分享表，可记录为 skipped orphan。
- 23 条 reminder。
- 610 个文件/图片及 610 条一一对应的文件 metadata。

迁移程序分为 dry-run 和 execute：

```text
python scripts/migrate_legacy.py --source data --dry-run
python scripts/migrate_legacy.py --source data --target data/engine.db \
  --merge-user-db 1=00001.db,1.db \
  --prefer-user-db 70809=070809.db
python scripts/verify_migration.py --source data --target data/engine.db
```

迁移顺序：

1. 扫描源文件并生成 inventory，不写数据库。
2. 创建新的临时目标数据库，不覆盖已有 `engine.db`。
3. 导入 users，保留现有用户 ID 和密码哈希。
4. 导入 spaces。
5. 导入用户 records。
6. 导入分享 spaces、metadata 和 records。
7. 扫描并导入 files metadata，不移动 1.3GB 文件内容。
8. 导入 notification endpoints。
9. 导入 reminder/job 定义，但保持 worker disabled。
10. 运行完整验证。
11. 验证成功后原子性地将临时数据库切换为目标数据库。
12. 启动 worker，从 jobs 表重建运行状态。

用户表迁移映射：

```text
数据库文件名                  -> owner_user_id
表名去掉 -node/-prefer/-file -> namespace
表名后缀                     -> collection
第一列                       -> record_key
data                         -> value_json
status                       -> status
updated                      -> synced_at
```

用户 ID 先按十进制整数标准化，不保留文件名中的前导零。重复文件的确定规则：

- 用户 `1` 合并 `00001.db` 和 `1.db`；同一 `(namespace, collection, record_key)` 取 `updated` 较新的版本，相同时间取 `1.db`。
- 用户 `70809` 只读取 `070809.db`，完全忽略 `70809.db`。
- 规范化结果写入 `data/engine.db`。正式迁移验证完成且外部备份确认后，旧 SQLite 数据库已从工作目录删除；文件对象没有复制，`data/files/` 与 `data/images/` 继续作为新引擎的 LocalFS 存储。
- 历史 `files/00001/`、`images/00001/` 目录已改为 `files/1/`、`images/1/`，对应的 `storage_key`、legacy path 和文件 record JSON 同步更新。

首次正式迁移结果为 29 个用户、95 个空间、62,196 条 records（55,147 条用户 records 与 7,049 条分享 records）和 610 条文件 metadata。用户 `1` 的 14 个重复 identity 已合并为 436 条最终 records；用户 `70809` 为 16 条。SQLite integrity、外键、JSON、文件存在性及文件大小校验均通过。

不从 namespace 反推用户，并完整保留跨 namespace 数据。

`server_seq` 在迁移时按用户 ID、表名、旧 `updated` 和 record key 确定性排序后分配。

## 14. 验证标准

### Records

- 源表与目标 records 按用户、namespace、collection 的数量一致。
- 主键集合一致。
- JSON 全部有效。
- `status=-1` 数量一致。
- `status=-2` 只被标记为墓碑，没有误把 `-1` 清理。
- cursor 分页无遗漏、无死循环。
- 同一 record 多次更新后，旧 cursor 只拿到最新状态。

### 墓碑

- 29 天内墓碑可被客户端拉取。
- 30 天后维护任务可物理删除。
- 超过 29 天未同步的 NoteKit 客户端执行 full sync。
- full sync 能删除已经过期且从服务端消失的本地对象。

### Files

- 610 条旧 metadata 均导入。
- 每条记录的文件存在且 `size_bytes` 与 stat 一致。
- owner、app、space 和 storage key 完整。
- 新旧路径 resolver 均能下载。
- 损坏或无法解析 metadata 的文件只产生 warning。
- 按用户和应用聚合的总大小可查询。

### Jobs

- 23 条 reminder 定义可导入。
- 迁移验证期间不会实际发送通知。
- worker 启用后每个 job 只执行一次。
- 进程重启后 job 可恢复。

### SDK 与 GitHub Pages

- API base URL 不依赖页面 origin。
- CORS 只允许注册的静态站点。
- 登录、token、同步和文件上传下载在跨 origin 环境工作。
- NoteKit 首次 full sync、增量同步、删除、上传图片和附件均通过。

## 15. 实施阶段

### 阶段 A：后端骨架

- 建立 Flask application factory。
- 建立配置、错误格式、request context 和健康检查。
- 建立 SQLite connection/transaction 管理和 schema migration。
- 完成 users、tokens、spaces、records、sync_clock、files、jobs 表。

完成标准：测试数据库可初始化；事务和 sequence 测试通过。

### 阶段 B：Records 与同步

- 实现 record get/list/upsert/delete。
- 实现 sync push/pull 合并接口。
- 实现 30 天墓碑维护 job。
- 实现 private/public_read/public_rw 空间访问检查。

完成标准：分页、重试、批量写、墓碑和 full sync 场景测试通过。

### 阶段 C：鉴权与 SSO（Engine 端已完成）

- 迁移用户验证。
- 实现 opaque token。
- 实现 SSO code exchange。
- 实现 CORS origin 注册。

完成标准：两个不同静态 origin 可通过 SSO 获得 token 并访问同一用户数据。

### 阶段 D：文件能力

- 实现 LocalFS backend。
- 实现文件上传、metadata、内容读取和删除。
- 实现旧路径 resolver。
- 实现 metadata enrichment 和存储聚合查询。

完成标准：现有 610 个文件全部可解析和下载，新文件可上传并计入用户空间。

### 阶段 E：MoEngineSDK（传输与同步核心已完成）

- 建立 TypeScript package。
- 实现 auth、records、sync、files、actions。
- 建立统一错误和上传进度。
- 建立可测试的 sync adapter 接口。

完成标准：独立测试页面可以登录、同步 KV、上传文件并重新下载。

### 阶段 F：NoteKit 接入（Auth 与 records sync 已完成）

- 从 `Sync2` 拆出 transport/pending/pagination。（已完成）
- 实现 NoteKit 与 MoEngineSDK 的 adapter。（records 已完成）
- 改用 SDK token 和 API base URL。（已完成）
- 集中处理文件 URL。
- 接入 NoteKit actions。

完成标准：本地开发和静态部署下完成全量同步、增量同步、删除与文件操作。

### 阶段 G：Jobs、通知和消息

- 实现单独 worker。
- 迁移 reminder 和 Pomodoro。
- 实现 Web Push、WeCom、iLink adapter。
- 实现微信/iLink inbound event 到 app action 的分发。

完成标准：重启恢复、单次执行和多通道通知测试通过。

### 阶段 H：迁移与切换

- 运行 dry-run。
- 生成并审阅 inventory/report。
- 执行正式迁移。
- 完成 records/files/jobs 验证。
- 部署后端和静态 NoteKit。
- 首次只对一个测试用户启用。
- 完成 full sync 后再启用其他用户和 worker。

## 16. 开工顺序

实际编码按以下顺序进行，避免同时改动过多层：

1. 后端目录、schema 和数据库事务层。
2. records + sync API。
3. dry-run migration 与 records 迁移。
4. auth/token。
5. files schema、metadata enrichment 和文件 API。
6. MoEngineSDK 的 client/records/sync/files。
7. NoteKit Sync2 接入。
8. actions。
9. jobs/notifications/messages。
10. 正式迁移与部署。

第一段可交付工作应止于第 3 步：先证明新 records 模型能够无损容纳现有数据，再继续修改 NoteKit 前端。
