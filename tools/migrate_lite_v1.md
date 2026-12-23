# 两台 Linux 节点的 Lite v0 → v1 离线转换

一次性工具，使用 Python 3 标准库和同一份仓库里的 `core/internal/lite/schema.go`。不属于 `moe` 启动流程。只支持已盘点的旧表结构，含有或没有 `file_openers` 的两个变体；不接受中间版资源库、待分叉、主题绑定或尚未分配的旧复用引用。新版结构见 [DATABASE.md](../core/internal/lite/DATABASE.md)。

**仅转换一致的离线快照，绝不直接安装。** 本机和小服务器分别执行，不能互换文件。服务器在 Windows 桌面的目录只是旧副本，演练可以用它，正式转换请从服务器原机重新取库。DB 含配对信息和草稿，放在私有目录，不要上传、提交或放在共享盘；输出使用同目录硬链接发布，请用支持硬链接的本地 Linux 文件系统。

## 演练与正式切换

1. 正式切换前保存编辑器内容、排空队列，停止这个节点的旧 Lite 和其他工作台写入者，保留旧程序。备份该节点的 `.moe`，至少包括完整数据库、配置与配对、附件、应用数据和个人项目。VS Code 和独立 Claude Code CLI 可以继续使用，避免同时写同一会话。演练期间旧库仍在变化的，切换前必须重取快照。
2. 在仓库根目录执行。以下代码用 SQLite backup 取得一致快照，不直接复制可能有 WAL 的主文件。每次使用新目录；如果失败先停下排查。不要手动删除源库的 WAL、SHM 或 journal。

```sh
umask 077
stage=$(mktemp -d "$HOME/moe-upgrade.XXXXXXXX")
printf '保留此路径以便回退：%s\n' "$stage"
python3 - "$HOME/.moe/lite.db" "$stage/original.db" <<'PY'
from pathlib import Path
import sqlite3, sys
src, dest = map(Path, sys.argv[1:])
a = sqlite3.connect(src.resolve(strict=True).as_uri() + '?mode=ro', uri=True)
b = sqlite3.connect(dest)
a.backup(b)
b.close()
a.close()
PY
python3 tools/migrate_lite_v1.py "$stage/original.db"
python3 tools/migrate_lite_v1.py "$stage/original.db" --output "$stage/converted.db"
```

3. 无 `--output` 只在内存试转换。指定输出时文件必须不存在，也不能直接叫 `lite.db`。工具检查输入版本、表结构、登记与数据路由、展示归属、外键和库完整性；遇到未覆盖的情况直接停止。输出与原库的工作区、成员数可能不同，使用和展示总数应一致。核对下述差异后再切换。
4. 确认原节点仍已停写、源库未再变化、旧库旁无残留 SQLite 事务文件。保留可恢复的原件，**仅把该节点已验收的 `converted.db` 以 0600 权限安装到原 `lite.db` 位置**，不要覆盖其余目录。先验证本机，再单独切服务器。新版检查资源列表、最近的讨论、独立文件、单文件应用、编辑器和应用 KV，浏览器布局重新开始。验证失败先停新版，保留失败库及新写入，恢复该节点匹配的旧库和程序。不要用历史备份回滚整个工作目录、应用数据或 Claude 历史。

## 映射和限制

- 原工作改用创始会话 ID，旧独立文件随后开始讨论的保留 scope 也会重新映射；成员 ID 和历史类型保留。无对应工作区的文件按旧展示证据处理：只有独立打开则新 scope 为 NULL，有明确原会话则用原草稿中的 cwd 补工作与成员。仅有草稿或外部 JSONL 绝不自动建组。旧 development 不推断维护归属。
- 文件按原 Linux 路径、多文件应用按项目 ID 建资源；独立 HTML 的运行和源码指向同一资源。项目保持名称、Stable 和目录，补缺失的登记版本。旧文本展示默认使用 `text-editor`，明确打开器优先。未在目标机检查文件是否仍存在。保留展示序号、使用 ID、数据 ID，旧关闭标记和浏览器布局不转换。
- 原样保留草稿、附件索引、回执及其他节点元数据。应用的 `data/moe/`、文件系统、配对文件和 Claude 历史均不读取或搬迁。已绑定的独立测试数据沿用普通数据键即可，无兼容分支，也不删除任何 KV。不要将测试库的输出当成可同时上线的第二个节点。
