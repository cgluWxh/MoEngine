# notekit 数据库迁移计划

2026-12-15。属于总计划（`2026-12-14-moe-v2.md`）第 5、6 步里 notekit 的数据部分。这里只写数据：旧 `engine.db` 里 notekit 的数据搬到 notekit 自己的 SQLite 和 `DATA_DIR`。后端接口的移植（同 URL）另做。

## 旧库里属于 notekit 的数据

只读统计，来源是本地的 `data/engine.db`（线上最新库）。

| 表 | 条件 | 数量 | 说明 |
|---|---|---|---|
| `spaces` | `app_id='notekit'` | 98 | `user:<id>` 29 个（private），`share:<id>` 69 个（public_read，`public_key` = share id） |
| `records` | `app_id='notekit'` | 约 9.2 万行 | `namespace` 是文档库（`db-<x>-v2main`、`HOME-<x>`、`document`，share 都在 `document`）；`collection` 为 node / prefer / file；`status` 有 0、-1、1（客户端语义），没有 -2；`server_seq` 1…91874 |
| `sync_clock` | 全局 | 91874 | 与 notekit 最大 `server_seq` 相同（gugu、gptweb 的 seq 夹在中间） |
| `files` | `created_by_app_id='notekit'` | 712 | 全部在 `user:*` 空间；610 个有 `legacy_path`（`data/images/...`，旧版 notekit 的路径） |
| `file_objects` | 被上面引用的 | 706 | 本地存储，共约 1.64 GB，`storage_key` = `objects/<sha 前两位>/<sha>` |
| `access_grants` / `access_grant_rules` | `app_id='notekit'` | 69 / 177 | 每个 share 一个 grant（`key_hash` = sha256(share id)，没有服务器密钥），规则都是 file read |
| `jobs` | `app_id='notekit'` | 59 | 全部是 `reminder.fire`、`once`、整分钟，由 records 投影出来（`source_key` / `source_slot`）；当前没有 `pomo.fire` |

`spaces` 和 `files` 引用的 29 个用户都已在 `core.sqlite` 里，ID 相同。

**本地的 `data/objects` 只有 3 个文件（4 MB），线上有全部 1.64 GB。** 文件内容只能在服务器上迁移和校验。

不属于这一步：

- 通知、inbound 路由：已由 `moe_services.migrate` 处理（`rpost` → `/api/inbound/rpost`）。
- 用户时区：已在 `core.sqlite`。
- 旧 SSO token（`access_tokens`）：不迁移。notekit 改用 cookie，用户打开 notekit 时静默登录一次。

## 目标

`data/apps/notekit/`（notekit 的 `DATA_DIR`）：

```
notekit.sqlite        spaces、sync_clock、records、files、file_objects、access_grants、access_grant_rules、jobs
objects/<xx>/<sha>    文件内容（从 data/objects 整个搬过来）
```

### 表结构：沿用旧表，保留 `app_id` 列

把旧 `server/` 的 `records.py`、`files.py`、`shares.py`、`grants.py`、`spaces.py`、`jobs.py` 基本原样搬进 notekit 后端（和 moe-services 搬通知代码的做法一致）。表结构照旧，`app_id` 列保留且值固定为 `notekit`。这样搬来的 SQL 几乎不用改。只做以下调整：

- 去掉对 `users` 表的外键（用户在 core）。
- 去掉 `files.owner_user_id` / `uploaded_by_user_id` 的 `REFERENCES users`。
- `storage_key` 保持 `objects/xx/sha`，相对 `DATA_DIR`。旧代码相对 `data/`，改成相对 `DATA_DIR` 后，行不用改写。

不并入 core 的 Files：

- notekit 的文件 ID（`mf_...`）、share 授权、`legacy_path` 解析、下载 URL 都绑在这套表上，并到 core 就要改前端和全部 share 数据。
- core Files 的配额和 HTML/SVG 处理和这里也不一样。

### 同步游标

- `server_seq` 原样复制。
- 新库的 `sync_clock.current_seq` 设成旧库的全局值（91874）。

客户端手里的游标仍然有效：迁移后第一次同步不会重拉全部数据，也不会漏数据。gugu / gptweb 占用的 seq 留下空洞，不影响。

### 定时任务：notekit 自己的 `jobs` 表加进程内调度

建议偏离总计划里“提醒改用 `/v1/cron`”的写法，原因：

- 提醒是 records 投影出来的：每次同步写入 node 时，在**同一个事务**里 upsert / 删除对应的 job（`upsert_managed` / `delete_managed_except`）。改成调 core 的 HTTP 接口就做不到原子，还要处理 cron 名字的限制（`source_key` 是 JSON，超过 64 字符）。
- 番茄钟是前端调 `jobs.create` 建的一次性任务，精确到秒（结束时间 + 10 秒）。

做法：

- 59 行 `jobs` 原样复制，`running_since` 置空。
- notekit 后端起一个线程，每秒执行 `claim_due` / `finish`（照搬 `server/jobs.py` 和旧 `runtime._scheduler_loop`）。
- 到点用 `/v1/notify` 发通知，用户时区通过 `/v1/users/{id}` 查（带缓存）。
- `moe.yaml` 加 `title: Notekit`：services 会给标题加前缀，旧代码只用前缀长度做截断，所以显示和以前一致。

另一种做法是用 core cron：每分钟 tick 一次 `/api/cron/reminders`，由 notekit 扫自己的表。这样不用自己写线程，但番茄钟最多晚一分钟。

### 墓碑清理

`records` / `files` 里 `status=-2` 的行 30 天后删除，`files` 删除时一并清掉不再被引用的 `objects`。用 `moe.yaml` 的 cron 每天跑一次（`0 4 * * *`，`path: /api/maintenance`），调用搬来的 `purge_expired_tombstones`。

## 迁移脚本

`apps/notekit/migrate_from_engine.py <engine.db> <DATA_DIR> [--objects <旧 data/objects>]`，放在 notekit 仓库里（数据结构归 notekit）。

1. 目标里 `notekit.sqlite` 已有数据就拒绝（和其他迁移脚本一样只跑一次）。
2. 用新 schema 建库，以只读方式 `ATTACH` 旧库（`mode=ro`），逐表 `INSERT … SELECT … WHERE app_id='notekit'`：
   - `spaces`、`records`、`access_grants`
   - `access_grant_rules`：经 `grant_id` 关联
   - `files`：按 `created_by_app_id` 筛选
   - `file_objects`：只要被这些 `files` 引用的
   - `jobs`：`running_since` 置空
3. `sync_clock` 写旧库的 `current_seq`。
4. 校验，任何一项不符就删掉新库并报错：
   - 每张表的行数与旧库按条件统计的相同；
   - `max(server_seq)` 相同；
   - `PRAGMA integrity_check` 和 `foreign_key_check` 通过。
5. 文件内容：给了 `--objects` 时，对每个 `file_objects` 检查 `<objects>/<xx>/<sha>` 存在、大小相同、sha256 相同，并列出缺失的（本地演练时会报 703 个缺失，属于正常）。复制本身不在脚本里做，见下面的上线步骤。

本地演练：用 `engine.db` 的副本跑，确认行数和 seq，再起 notekit 后端读这份数据。

## 上线时的顺序（服务器上）

1. 停旧引擎（已停）。备份 `engine.db` 和 `data/objects`。
2. 运行 `migrate_from_engine.py data/engine.db data/apps/notekit`。
3. `mv data/objects data/apps/notekit/objects`（同一文件系统，不占额外空间；`file_objects` 只属于 notekit）。再运行一次脚本的 `--objects data/apps/notekit/objects` 校验，要求 0 缺失、0 hash 不符。
4. 启动 core 和 notekit，抽查：
   - 打开 notekit，用旧客户端缓存同步：不应重新下载全部数据；
   - 打开一个 share 链接（`/share/<id>` → `/v2/?share=`），确认图片和 PDF 能下载；
   - 用一个 `legacy_path` 的图片测试 `/files/resolve`；
   - 新建一条一分钟后的提醒和一个番茄钟，确认收到通知；
   - 发一条 `nk ` 的微信消息。

## 需要你决定

1. 提醒和番茄钟用 notekit 自己的 jobs 表加进程内调度（推荐，原子、秒级），还是改用 core cron 每分钟 tick？
2. 文件内容搬到 `data/apps/notekit/objects`（推荐），还是并进 core Files（要改前端和 share 数据）？
3. 表结构保留 `app_id` 列（推荐，搬来的代码少改），还是借这次去掉？
