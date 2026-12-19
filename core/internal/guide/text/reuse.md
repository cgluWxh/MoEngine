# Lite：在新任务中使用已有应用

用户选择的是想参考的应用，不是数据模式。先理解用户要保留哪些能力。可以直接复用、兼容性地完善原应用，或只借鉴一部分交互。修改共享代码和数据前考虑旧任务；不确定哪些用法必须保留时，向用户确认业务需求，而非让用户选 CLI 参数。工程根目录若有 `APP_USAGE_CONTEXT.md`，可按需参考。

用 `"$MOE_CLI" context` 确认当前状态。尚未绑定时，本会话下的本地 CLI 只读访问来源任务的 KV 和 Files，不一定是默认空间。不要换会话、清除环境变量或直接访问数据库绕过。示例：

```bash
"$MOE_CLI" kv ls --local --app ./quiz.html --current-user
"$MOE_CLI" files ls --local --app ./quiz.html
```

决定沿用同一应用时，只执行以下之一（普通终端：`moe use <应用名或路径> --fresh|--share|--copy --session UUID`）。路径换成实际源码路径；在 Lite 中保持原会话。

```bash
"$MOE_CLI" use ./quiz.html --fresh  # 新内容，从空白开始；按需初始化题库等必需数据
"$MOE_CLI" use ./quiz.html --share  # 需要继续维护同一份记录，双方写入互相可见
"$MOE_CLI" use ./quiz.html --copy   # 沿用已有资料，此后各自修改；保留文件 ID
```

成功即绑定并展示，不需要再 show。不能重复绑定。之后 `kv`、`files`、`invalidate` 加 `--local` 以及网页 SDK 自动使用当前任务绑定；`--current-user` 选择私有作用域，不加默认 app。两种作用域都随空间切换。源码仍然共享，工作目录的普通文件不在复制范围。仅更新数据时无需重载，修改代码后 `"$MOE_CLI" show ./quiz.html --refresh`。

不打算共享代码，就复制到新路径后修改并 show 新的 HTML，或为新工程使用独立清单名再 host --show。不必对原应用执行 use。`migrate` 是同一应用改地址，会影响所有任务，不是派生。无需复用时可保留参考关系，不必清理。
