# MoEngine

自托管的小应用平台，跑在一台和朋友共用的服务器上。一个应用就是一个带 `moe.yaml` 的目录，用 `moe` 命令行发布到 `<名字>.<平台域名>`。

平台提供：账号和登录、访问控制（公开 / 登录用户 / 仅成员）、静态托管、KV 和文件存储、定时任务、通知和消息接入。后端是可选的：需要时是一个独立进程，由平台启动、重启、收日志并转发请求。已有的非 MoEngine 服务也能挂进来（`moe_external.yaml`，反向代理加启停）。

## 组成

| 目录 | 内容 |
| --- | --- |
| `core/` | Go 写的核心。`moe-core` 是服务端（网关、进程管理、账号、存储、定时任务、通知），`moe` 是命令行。详见 [core/README.md](core/README.md) |
| `web/` | 控制台前端（React + Vite + Tailwind），同一份构建产物嵌进 `moe-core` 和 `moe`，在 `/console/` |
| `apps/` | 平台上跑的应用，每个是独立仓库（不进本仓库） |
| `data/` | 运行时数据：SQLite、应用数据、日志 |
| `plans/` | 设计和进度记录 |

开发指南是 `moe guide`。`requirements.txt` 是服务器上共享 `.venv` 的依赖清单，Python 应用默认用它。

## 本地运行

需要 Go、Node 和 yarn。

```bash
./run.sh             # 构建前端、moe-core、moe，然后在本机运行（默认不轮询 iLink / Telegram）
./run.sh test        # go vet、go test、前端类型检查和测试
./run.sh build arm64 # 只构建，并交叉编译 linux/arm64（服务器用）
```

第一次要建管理员：`printf '%s\n' "$PASSWORD" | core/bin/moe-core --root . user add <名字> --admin`。配置从 `config.example.json` 复制成 `data/config.json`。控制台前端开发用 `cd web && yarn dev`。

## 本机工作台（Lite，试用）

先在终端登录 Claude Code，确认 `claude` 在 PATH 中且支持 Auto。运行 `./run.sh build` 后执行 `./core/bin/moe zerg`，不需要启动 Core 或配置云端账号。浏览器打开后从「应用」进入「对话」；如果 WSL 没有自动打开浏览器，复制终端的一次性登录链接，过期后在终端按回车重新生成。不要分享这个链接。

Enter 换行，Ctrl+Enter 或点箭头发送。生成期间再次发送会排队，停止只打断当前轮并暂停队列。关闭网页不会停止任务；退出 `moe zerg` 则不恢复运行中的进程或排队消息。默认在 `~/.moe/scratch/` 新建对话，可以在本机设置中选 `~/Projects/` 等已有目录。**Claude 能在本机执行命令，请只在可信目录中使用，不要将 Lite 暴露到网络。** 详见 [Lite 的数据与安全边界](core/README.md#moengine-lite)。

### 将静态应用托管到 Lite

保持 `moe zerg` 运行。在另一个终端进入带 `moe.yaml` 的项目，先自行构建 `static` 指定的目录，再执行下面的命令。未安装新版 CLI 时，用仓库里 `core/bin/moe` 的绝对路径代替 `moe`。

```bash
moe host                                      # 也可指定项目目录：moe host ./my-app
moe kv set preview/1 '{"ready":true}' --local
moe kv ls --local --prefix preview/ --updated-after 1700000000000 --values
moe invalidate analysis --local --current-user      # 提示当前用户的页面重读 analysis
moe unhost my-app                             # 参数是清单里的 name；不删除项目和数据
```

从工作台「应用」的展示记录中打开应用。`moe host` 不执行项目脚本、不上传文件、不启动后端。应用用 `/_moe/client.mjs` 访问本机 KV、Files 和订阅；见 `moe guide data`。**`kv`、`files`、`invalidate` 不加 `--local` 仍然访问云端**，默认作用域是 `app`，本机私有数据加 `--current-user`。

在全局「应用」列表中，点应用右侧的星标可收藏到首页。取消收藏不关闭运行中的标签，不删除文件、KV 或关联对话，也不撤销授权；要停止托管请使用 `moe unhost`。

### 试用对话与应用分栏

单文件可直接 `./core/bin/moe show ./quiz.html --session UUID`。首页只显示收藏，展示记录按应用最近展示时间排列；取消收藏不撤销托管。应用侧「更多」可刷新、外部打开或收藏。应用新建对话的交接说明是可删改的引用，不是系统提示。

从 Lite 打开一个对话，复制地址栏 `/console/chat/` 后的 UUID。从仓库根目录在另一个终端运行下面的命令（把 UUID 换成真实值）。[实时便笺](examples/live-note/web/index.html) 无需安装依赖。

```bash
./core/bin/moe host ./examples/live-note --show --session UUID
./core/bin/moe kv set text '"你好，来自本地 KV。"' --local --app live-note
./core/bin/moe kv set text '"第二条消息，不刷新页面。"' --local --app live-note
```

也可以直接在 Lite 里让 Claude 生成这样的页面。Lite 会告诉它如何通过 `"$MOE_CLI" host <目录> --show` 展示应用，无需手填 UUID。桌面导航的「应用」「对话」打开全局浮窗，手机底栏先切换到对应一侧，再点一次打开列表。左右两组标签独立：新建、切换或关闭对话不会重置右侧页面，关闭标签也不会停止后台任务。点对话栏「+」直接新建空白对话。应用栏的「关联对话」始终打开浮层，可继续已有对话、新建相关讨论、在项目目录修改应用，或在新任务中使用应用。新任务默认选中当前工作目录，可重新选择。先只读参考来源数据，AI 根据需求决定是否绑定空白、共享或复制的数据空间，也可派生新应用。首页和展示记录右键或长按应用，可选择从已绑定的工作区打开。并排显示不会自动建立关联或改变应用可读目录；单独展示 Markdown 不创建工作区。仅改数据不用重复 show。

### 应用样式与公式

在静态页面引入 `<link rel="stylesheet" href="/_moe/ui.css">` 即可使用原生表单样式、`button.primary`、`button.secondary` 和 `.page`、`.stack`、`.grid`、`.row`、`.card`、`.stage`。仅需要共享配色时用 `/_moe/theme.css`。参考 `moe guide lite`，或运行 `./core/bin/moe host ./examples/pid-lab --show --session UUID` 体验可拖动调参的三段式布局。

对话和 Markdown 文档都使用本地 KaTeX 排版 `$…$`、`$$…$$`、`\(…\)`、`\[…\]`。代码块和行内代码保持原文。应用内的 HTML 不会自动插入公式脚本。

### 文档与本地素材

用 `moe show ./notes/plan.md --session UUID` 把只读 Markdown 放在对话旁，路径相对于该会话工作目录，修改原文件会自动刷新。可以同时打开多个网页和文档标签。图片照常写 `![图](../images/a.png)`，无需改写原文。

本地应用可直接播放 `<video controls src="/_moe/localfiles/video/a.mp4"></video>`，支持拖动进度。**仅打开可信应用**：网页脚本无需逐文件确认即可读取展示时工作目录内的普通文件（独立从应用页打开时为项目目录），包括源码。隐藏路径、符号链接、目录枚举及越界访问不支持。网页自己的相对路径不会被改写。

### 试用题库 Ask AI

保持 `moe zerg` 运行，在仓库根目录执行 `./core/bin/moe host ./examples/quiz --show --session UUID`，把 UUID 替换成当前对话地址栏里的会话 ID。选择答案后点 **Ask AI**，会打开带题目资料卡的输入框。桌面可以拖动浮窗，继续从对话或 Markdown 划词「引用」或「回复」，手机使用模态窗。点附件卡片可查看或编辑，点图片放大，单独点 × 移除。底部选择目标对话、模型和思考强度。确认才会调用 Claude，忙时进入原队列；取消不会提交。题库保存本机个人 KV 作答，不读取对话历史或 AI 回复。从 Lite 应用入口打开也能提问，优先推荐关联对话；无关联时，确认新建才创建对话。另开浏览器标签、脱离 Lite 宿主的网页只能做题。SDK 用法见 `moe guide data`。

## 发布应用

```bash
curl -fsSL https://raw.githubusercontent.com/cgluWxh/MoEngine/main/install.sh | sh   # 安装 moe
moe login <平台地址>
moe init <名字>      # 生成项目
moe dev              # 本机运行
moe deploy           # 发布
```

写应用最省事的办法是交给 AI 助手：让它先运行 `moe guide`，里面有完整的开发指南。`./release.sh patch` 发布 `moe` 和 `moe-core`（打标签，由 GitHub Actions 出 release）。
