# 工作台数据库（版本 1）

`~/.moe/lite.db` 用 `PRAGMA user_version` 标记版本，定义见 [schema.go](schema.go)，虚构样例见 [testdata/workbench-v1.sql](testdata/workbench-v1.sql)。程序只接受不存在的文件、空库和版本 1。其他非空库在只读打开后报错退出，不写入、不清空、不补列。

| 表 | 一行的含义 | 主要约束 |
|---|---|---|
| `node_resources` | 节点上的一个本体及共用说明 | `(kind, locator)` 唯一。单文件应用是 `file`，多文件应用是 `app` |
| `workspaces` | 一项工作，ID 是首个被接受的会话 ID | |
| `workspace_sessions` | 首条消息已被接受的会话 | 每个会话只属于一项工作。草稿、待发送分支、仅被发现的 Claude 历史都不在此表 |
| `workspace_resources` | 对本体的一次使用，浏览器标签以它的 ID 定位 | `scope` 为空表示独立打开；`project` 为空表示查看文件，否则是运行应用，数据身份在 `data_id` |
| `presentation_intents` | 一次展示，以及选用的打开器 | `seq` 是投递游标；`origin` 为空表示不是由对话展示 |
| `maintenance` | 某工作负责维护哪个登记项目 | 同时核对项目 ID 和登记目录 |
| `message_resources` | 一条消息明确引用了什么 | 只是引用，不授予数据访问，也不改变路由 |
| `pending_forks` | 尚未发送首条消息的分支 | 首次发送后转为正式成员 |
| `topic_bindings`、`ask_receipts`、`chat_attachments`、`drafts`、`metadata` | 主题去向、提问去重、附件、草稿、节点设置 | |

## 旧库转换时的映射

转换是另一项任务，应在副本上离线进行。以下只列对应关系：

- `workspace_resources` 原先没有 `resource_id`：按规范化路径或登记项目找到、必要时新建 `node_resources`，再填入。单文件应用的文件记录和应用记录合并为同一个本体，说明不同时需人工选择。
- 原先「会话 ID 即工作 ID」的隐式工作：确有已发送消息的会话写成 `workspaces` 加成员；只有草稿或预览的不写。
- 独立打开的文件原先放在共享工作里：改为 `scope` 为空。
- `file_openers` 并入该次展示的 `presentation_intents.opener`。
- `reuse_refs`、`resource_links`、`text_intents`、`promoted`、`legacy_closed` 没有对应项。旧引用不能推断成授权，也不应改写成 `message_resources`。
- 浏览器布局使用新键 `moe.workbench.layout.v1:<viewer>`，不读取 `zergit.tabs.v1`，也不需要转换。
