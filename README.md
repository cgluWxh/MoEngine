# MoEngine

个人第一方应用使用的 Python/Flask 后端与轻量 TypeScript SDK 项目。

当前已经实现第一段后端基础：

- Python dataclass 应用注册。
- SQLite schema、事务和全局同步序号。
- 应用内直接登录、统一 SSO 登录页、一次性 callback code、opaque access token 与注销。
- records 增量同步 API。
- `status=-2` 的 30 天墓碑清理能力。
- 旧数据 dry-run、正式 importer 和迁移验证器。
- 文件 metadata enrichment、上传下载、列表、Range 读取、旧路径解析和软删除。
- 持久化一次性、interval、cron 定时任务与固定 scheduler worker。
- Web Push、WeCom、iLink 通知渠道、持久化 delivery、重试和投递状态。
- iLink/微信公众号 inbound 去重、prefix/fallback 二次分发。
- `/console/` 通知中心和设置中心。
- NoteKit `parse-task`、`rpost` actions，`nk ` Inbound 快速记录，以及 node reminder 到持久化 Job 的原子投影。

`MoEngineSDK` 的 auth、records、sync、files、actions 与多格式构建已经实现。NoteKit 的 SSO/bootstrap、`Sync2`、文件上传进度、私有文件缓存、文件管理器和 reminder 文本解析均已接入 SDK。NoteKit 前端不承担通知注册或投递；提醒通知统一由 MoEngine 发送。

SDK 位于 [`MoEngineSDK/`](MoEngineSDK/)，包名为 `@moengine/sdk`，没有第三方运行时依赖。

## 本地环境

```bash
python3 -m venv .venv
.venv/bin/pip install -r requirements.txt
```

## 测试

```bash
.venv/bin/python -m unittest discover -v
```

## 启动开发后端

默认数据库位置是 `data/engine.db`：

```bash
.venv/bin/python -m server.app
```

## 历史数据迁移记录

以下命令记录了已经完成的迁移过程；旧 SQLite 源库现已从工作目录删除，只有从备份恢复后才能重新执行 dry-run/import：

```bash
.venv/bin/python scripts/migrate_legacy.py --source data --dry-run
```

迁移源曾存在两组会映射成相同整数用户 ID 的数据库，执行规则为：

- 用户 `1`：按 `updated` 合并 `00001.db`、`1.db`，相同时间以 `1.db` 为准。
- 用户 `70809`：只采用 `070809.db`，忽略 `70809.db`。

正式迁移已完成，实际执行命令为：

```bash
.venv/bin/python scripts/migrate_legacy.py \
  --source data \
  --target data/engine.db \
  --merge-user-db 1=00001.db,1.db \
  --prefer-user-db 70809=070809.db
```

验证迁移结果：

```bash
.venv/bin/python scripts/verify_migration.py \
  --source data \
  --target data/engine.db
```

Importer 不覆盖已有目标数据库，先写入 `.partial` 文件；验证写入完成后才切换成目标文件。

当前 `data/engine.db` 包含 29 个用户、95 个空间、62,196 条 records 和 610 条文件 metadata。用户 `1` 合并为 436 条 records（处理 14 个重复 identity），用户 `70809` 有 16 条 records；所有用户 ID、`user:<id>` 空间、对象目录和存储路径均已去除前导零。正式迁移后，旧 SQLite 数据库已从工作目录删除；`data/files/` 与 `data/images/` 是新引擎仍在使用的本地对象存储，不是可删除的迁移副本。

详细计划见 [docs/implementation-plan.md](docs/implementation-plan.md)。

Auth/SSO 接口和 NoteKit callback 接法见 [docs/auth-sso.md](docs/auth-sso.md)。

通知、任务、渠道配置和 Inbound 路由见 [docs/notifications-jobs.md](docs/notifications-jobs.md)。
