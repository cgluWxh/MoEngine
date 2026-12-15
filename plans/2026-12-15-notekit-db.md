# notekit 数据库迁移计划

2026-12-15。属于总计划（`2026-12-14-moe-v2.md`）第 5、6 步里 notekit 的数据部分：旧 `engine.db` 里 notekit 的数据搬到 notekit 自己的 SQLite 和 `DATA_DIR`。

**状态（2026-12-15）：代码已完成，数据在上线时迁移。** notekit 仓库现在在 `apps/NoteKit`，`apps/notekit/current` 指向它：

- `backend/`：独立的 Flask 进程（`python -m backend`），URL 与旧引擎相同；身份取自 core 的 `X-Moe-User-Id`；`/api/cron/*`、`/api/inbound/*`、`/api/maintenance` 只接受 core 直接发来的请求（`X-Moe-Trigger`）。
- `backend/schema.sql`、`migrate_from_engine.py`：按下文实现；用 `engine.db` 副本演练通过（行数、`server_seq`、177 条 share 文件授权都对上）。
- 前端：`@moengine/sdk` 用到的部分复制到 `frontend/src/moengine/sdk/`（同域 + cookie），去掉 `bootstrap.html` 和 SSO grant，未登录时跳 `/auth/login`；`MoEngineSDK/` 目录已删除。
- `tests/`：33 个测试；另用真实 moe-core（临时目录、复制的数据）跑通了登录、全量同步、share 页、share 管理页、文件下载、退出和每分钟 cron。

## 旧库里属于 notekit 的数据

只读统计，来源是本地的 `data/engine.db`（线上最新库）。

| 表 | 条件 | 数量 | 说明 |
|---|---|---|---|
| `spaces` | `app_id='notekit'` | 98 | `user:<id>` 29 个（private），`share:<id>` 69 个（public_read，`public_key` = share id） |
| `records` | `app_id='notekit'` | 70355 行 | `namespace` 是文档库（`db-<x>-v2main`、`HOME-<x>`、`document`，share 都在 `document`）；`collection` 为 node / prefer / file；`status` 有 0、-1、1（客户端语义），没有 -2；`server_seq` 1…91874 |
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
notekit.sqlite        spaces、sync_clock、records、files、file_objects、share_files、jobs
objects/<xx>/<sha>    文件内容（从 data/objects 整个搬过来）
```

### 表结构：沿用旧表，去掉 `app_id`

把旧 `server/` 的 `records.py`、`files.py`、`shares.py`、`grants.py`、`spaces.py`、`jobs.py` 搬进 notekit 后端（和 moe-services 搬通知代码的做法一致），表结构照旧，只做以下调整（2026-12-15 定）：

- 去掉 `app_id` 列（`spaces`、`records`、`jobs`）和 `files.created_by_app_id`。库只属于 notekit，这一列没有意义。搬来的 SQL 里 `app_id = ?` 条件和参数一并删掉，相关的唯一约束 / 索引去掉这一列。
- 去掉对 `users` 表的外键（用户在 core），包括 `files.owner_user_id` / `uploaded_by_user_id` 的 `REFERENCES users`。
- `storage_key` 保持 `objects/xx/sha`，相对 `DATA_DIR`。旧代码相对 `data/`，改成相对 `DATA_DIR` 后，行不用改写。

不并入 core 的 Files：

- notekit 的文件 ID（`mf_...`）、share 授权、`legacy_path` 解析、下载 URL 都绑在这套表上，并到 core 就要改前端和全部 share 数据。
- core Files 的配额和 HTML/SVG 处理和这里也不一样。

文件内容由 notekit 自己管理，放在它的 `DATA_DIR` 里，也就是平台统一的 `data/` 下面，备份整个 `data/` 的脚本照常覆盖（2026-12-15 定）。不并入 core Files，原因：share 的权限判断不管文件存在哪都得由 notekit 做；`legacy_path`、宽高、墓碑等元数据 core 没有；删除要和 records 在同一个事务里。

### share 权限简化成 `share_files`（2026-12-15 定）

旧库每个 share 恰好一个 grant（`key_hash` = sha256(share id)，无过期、无吊销），规则全是 `file` + `read`，所以两张表合成一张，不丢信息：

```sql
CREATE TABLE share_files (
    share_id TEXT NOT NULL,   -- 即 share:<id> 空间的 public_key
    file_id  TEXT NOT NULL REFERENCES files(id) ON DELETE CASCADE,
    PRIMARY KEY (share_id, file_id)
);
```

- 看 share 里的文件：`share_id` 对应的 share 存在，且 `(share_id, file_id)` 在表里，就允许读。
- 发布 / 更新 share 时整组替换这个 share 的行（原来写 grant rules 的地方），删除 share 时删掉它的行。
- `grants.py` 不搬；`shares.py`、`files.py` 里读写 grant 的部分改成读写 `share_files`。前端和 share URL 不变。
- 迁移：`INSERT INTO share_files SELECT <share id>, r.resource_id FROM access_grant_rules r JOIN access_grants g …`。share id 从 `key_hash` 反查：对每个 `share:<id>` 空间算 sha256(id) 匹配；匹配不上的 grant 报错停止。迁移后核对：177 条规则 → 177 行，24 个 share 有文件。

### 同步游标

- `server_seq` 原样复制。
- 新库的 `sync_clock.current_seq` 设成旧库的全局值（91874）。

客户端手里的游标仍然有效：迁移后第一次同步不会重拉全部数据，也不会漏数据。gugu / gptweb 占用的 seq 留下空洞，不影响。

### 定时任务：notekit 自己的 `jobs` 表，core cron 每分钟触发（2026-12-15 定）

- 提醒仍由 records 投影：同步写入 node 时在同一个事务里 upsert / 删除 job（`upsert_managed` / `delete_managed_except`），保持原子。
- 番茄钟仍由前端建一次性 job。前端在页面开着时自己提醒，并取消后端的 job；页面没开时由后端发，晚到一分钟以内可以接受。
- `moe.yaml`：

  ```yaml
  cron:
    - {name: jobs, schedule: "* * * * *", path: /api/cron/jobs}
  ```

  `/api/cron/jobs` 循环 `claim_due` / `finish`，直到没有到期任务（照搬 `server/jobs.py` 和旧 `runtime._scheduler_loop` 的循环体），不起线程。core 对周期任务不补跑，所以 notekit 停机期间到期的 job 会在恢复后的第一次触发里一起发出。
- 59 行 `jobs` 原样复制（去掉 `app_id`），`running_since` 置空。
- 到点用 `/v1/notify` 发通知，用户时区通过 `/v1/users/{id}` 查（带缓存）。
- `moe.yaml` 加 `title: Notekit`：services 会给标题加前缀，旧代码只用前缀长度做截断，所以显示和以前一致。

### 墓碑清理

`records` / `files` 里 `status=-2` 的行 30 天后删除，`files` 删除时一并清掉不再被引用的 `objects`。用 `moe.yaml` 的 cron 每天跑一次（`0 4 * * *`，`path: /api/maintenance`），调用搬来的 `purge_expired_tombstones`。

## 迁移脚本

`apps/notekit/migrate_from_engine.py <engine.db> <DATA_DIR> [--objects <旧 data/objects>]`，放在 notekit 仓库里（数据结构归 notekit）。

1. 目标里 `notekit.sqlite` 已有数据就拒绝（和其他迁移脚本一样只跑一次）。
2. 用新 schema 建库，以只读方式 `ATTACH` 旧库（`mode=ro`），逐表 `INSERT … SELECT <除 app_id 外的列> … WHERE app_id='notekit'`：
   - `spaces`、`records`
   - `share_files`：由 `access_grants` / `access_grant_rules` 转换，见上
   - `files`：按 `created_by_app_id` 筛选
   - `file_objects`：只要被这些 `files` 引用的
   - `jobs`：`running_since` 置空
3. `sync_clock` 写旧库的 `current_seq`。
4. 校验，任何一项不符就删掉新库并报错：
   - 每张表的行数与旧库按条件统计的相同；
   - `max(server_seq)` 相同；
   - `PRAGMA integrity_check` 和 `foreign_key_check` 通过。
5. 文件内容：给了 `--objects` 时，对每个 `file_objects` 检查 `<objects>/<xx>/<sha>` 存在、大小相同、sha256 相同，并列出缺失的（本地演练时会报 704 个缺失，属于正常）。复制本身不在脚本里做，见下面的上线步骤。

本地演练：用 `engine.db` 的副本跑，确认行数和 seq，再起 notekit 后端读这份数据。

## 上线时的顺序（服务器上）

1. 停旧引擎（已停）。备份 `engine.db` 和 `data/objects`。
2. 运行 `migrate_from_engine.py data/engine.db data/apps/notekit`。
3. `mv data/objects data/apps/notekit/objects`（同一文件系统，不占额外空间；`file_objects` 只属于 notekit）。再运行一次脚本的 `--objects data/apps/notekit/objects` 校验，要求 0 缺失、0 hash 不符。
4. 准备 notekit 运行环境：
   - `.venv` 里装 `apps/NoteKit/requirements.txt`（Flask、requests，以及读取图片 / PDF 元数据用的 Pillow、pypdf）；
   - 构建前端：`cd apps/NoteKit/frontend && yarn install --frozen-lockfile && yarn build`（`dist/` 不进仓库）；
   - AI 记录（`nkai `、`use_ai`）用的 `global_api_url` / `global_api_key` / `global_api_model` 从旧 `config.json` 复制到 `data/apps/notekit/config.json`（只读这三个键，没有也能运行）。
5. 启动 core 和 notekit，抽查：
   - 打开 notekit，用旧客户端缓存同步：不应重新下载全部数据；
   - 打开一个 share 链接（`/share/<id>` → `/v2/?share=`），确认图片和 PDF 能下载；
   - 用一个 `legacy_path` 的图片测试 `/files/resolve`；
   - 新建一条两分钟后的提醒和一个番茄钟（关掉页面），确认一分钟内收到通知；
   - 发一条 `nk ` 的微信消息。

## 已定 / 待定

1. 定时任务：notekit 自己的 jobs 表，core cron 每分钟触发（已定）。
2. 去掉 `app_id` 列（已定）。
3. 文件内容放 notekit 自己的 `DATA_DIR`（`data/apps/notekit/objects`），不并入 core Files（已定）。
4. share 权限简化成 `share_files` 一张表（已定）。
