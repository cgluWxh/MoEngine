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

先在终端登录 Claude Code，确认 `claude` 在 PATH 中且支持 Auto。运行 `./run.sh build` 后执行 `./core/bin/moe zergit`，不需要启动 Core 或配置云端账号。浏览器打开后从「应用」进入「对话」；如果 WSL 没有自动打开浏览器，复制终端的一次性登录链接，过期后在终端按回车重新生成。不要分享这个链接。

应用、Markdown 和 PDF 的「关联对话 → 新建相关讨论」从空白历史开始，附上所选资源的说明和当前实例可用的状态卡。工作区内「新建对话」只附工作目录说明；全局 `+` 仍完全独立。AI 可以执行 `"$MOE_CLI" context` 查看工作区资源及发消息页面的实时状态，不会切换或打开页面。终端中 `moe context --session UUID` 只列静态信息。

在主对话框执行 `/fork` 从最后一个已完成轮次创建分支。即使正在生成，也不会继承本轮、队列或未发送草稿。分支与原对话共享工作目录和工作区资源，后续消息独立。首次发送前，待发送分支显示在对话列表顶部，可从另一台设备连接同一 Lite 继续编辑文字草稿。首次发送由 Claude Code 按固定消息 UUID 原生分叉，之前请保留原会话历史。\n\n电脑默认 Enter 换行、Shift+Enter 发送，可在机器面板的「本机对话设置」切换为 Enter 发送、Shift+Enter 换行。电脑也支持 Ctrl+Enter 发送。手机回车始终换行，点箭头发送。生成期间再次发送会排队，停止只打断当前轮并暂停队列。关闭网页不会停止任务；退出 `moe zergit` 则不恢复运行中的进程或排队消息。默认在 `~/.moe/scratch/` 新建对话，可以在本机设置中选 `~/Projects/` 等已有目录。**Claude 能在本机执行命令，请只在可信目录中使用，不要将 Lite 暴露到网络。** 详见 [Lite 的数据与安全边界](core/README.md#moengine-lite)。

### 通过 Core 打开同机工作台

先构建两个程序，在仓库根目录分别执行（首次创建账号见上文）：

```bash
# 终端一。显式指定独立域名，避免与 Lite 跨端口共享 Cookie。
./core/bin/moe-core --root . --public-origin http://app.core.localhost:4532 --channel-polling=false
# 终端二。浏览器和 CLI 使用同一个账号。
./core/bin/moe login http://app.core.localhost:4532
./core/bin/moe zergit
```

普通 CLI 登录不会自动授权。只在信任该 Core 服务及账号时输入 `yes`：同机浏览器能操作本机对话、应用、文件和 Claude，并启用在线应用目录同步和远程隧道。换账号或重新签发 CLI 凭证需重新确认，**本地数据不会按云端账号分开**。接入 Core 后终端只显示工作台地址，不自动打开浏览器。用已安装的 PWA 或浏览器打开 `/console/workbench`，允许本地网络访问后优先直连同机 Lite。独立模式（包括 `--local`）仍自动打开本机页面。云端应用另开，部署和设置不卸载工作台。

输入 `/pwd` 显示可关闭的当前工作目录，不发送给 Claude。新对话仍可用文件夹按钮切换目录。选择引用或添加回复后会切回接收它的对话；手机弹出软键盘时尝试收起整个底栏。

用回形针选择或直接粘贴文件，单文件上限 100 MiB。12 MiB 以内的 PNG、JPEG、GIF、WebP 仍作为图片发送，其余文件上传到运行 Lite 的电脑 `~/.moe/attachments/<会话>/<随机目录>/`，保留文件名，消息里附上绝对路径供 Claude 按需读取。选择文件即开始上传；移除卡片或取消发送不会删除已上传文件。不会在项目或 Scratch 下创建附件副本。

### 从手机或另一台电脑访问

服务器与电脑都需使用支持转发的新版程序，先完成 [远端网关配置](core/README.md#远端网关)。在电脑执行 `moe login app.831.moe`、`moe zergit`，保持终端和电脑在线。手机浏览器打开 `https://app.831.moe/console/workbench`，登录同一账号。测试远程时断开 ADB 反向转发，否则可能走同机直连。

账号可查看云端和本人在线节点已同步的应用目录。首次远程连接某台电脑，**把手机显示的六位码输入这台电脑的 zergit 终端**，两分钟内有效。只确认本人发起的请求。此后同一浏览器可自动验证，清除站点数据、换浏览器或连接另一台电脑需重新配对。多台在线时点额度环选工作台，或直接从「应用」选择目标节点的应用；切机前会确认。「展示记录」只在连接当前节点后读取。

```bash
moe zergit --local           # 本次只运行独立 Lite
moe zergit --revoke-devices  # 清除本机所有远程设备授权，不影响同机直连和目录同步
moe zergit --revoke-core     # 撤销本机 Core 接入，停止同步、直连和隧道，不删除配对记录
```

两个撤销命令都可在另一个终端执行。要彻底清除两种授权，分别执行两个命令。Core 退出登录或撤销 CLI 设备后，Lite 在下次校验时关闭对应会话和应用授权（约 10 秒），不停止已接受的任务。Core 不可用时启动会回退；在运行终端按回车可获取独立入口。以下需要从地址栏复制 UUID 的例子使用独立入口。

### AI Chat 任务通知

首次发送消息时，如本站尚未决定通知权限，浏览器会尝试请求授权。Core 内打开的工作台复用 Core 的通知权限，不会自动创建 Web Push 订阅。需要离线推送时，在 Core「设置」添加渠道，并在「通知分配 → AI Chat」配置。独立 Lite 和 Core 是不同站点，权限各自独立。

队列全部完成、任务失败或额度受限时，通知只显示对话标题和状态。没有正式标题或工作区成员标题时，通知会显示工作目录末级名称和首条消息的前 10 个字符（包括锁屏及外部推送），通知不摘取回答或错误详情。主动停止和队列中间轮不通知。正在看目标对话时静默处理，前台其他页面显示可点击提示；后台优先尝试浏览器系统通知。约 5 秒内 Lite 没有收到成功回执时，才通过已授权的 Core 记录通知并按渠道投递。未连接 Core 的独立模式没有服务器兜底。浏览器确认显示不代表用户已读；回执丢失仍可能触发兜底。

### 将静态应用托管到 Lite

保持 `moe zergit` 运行。在另一个终端进入带 `moe.yaml` 的项目，先自行构建 `static` 指定的目录，再执行下面的命令。未安装新版 CLI 时，用仓库里 `core/bin/moe` 的绝对路径代替 `moe`。

```bash
moe host                                      # 也可指定项目目录：moe host ./my-app
moe kv set preview/1 '{"ready":true}' --local
moe kv ls --local --prefix preview/ --updated-after 1700000000000 --values
moe invalidate analysis --local --current-user      # 提示当前用户的页面重读 analysis
moe unhost my-app                             # 参数是清单里的 name；不删除项目和数据
```

从工作台「应用」列表打开应用，Core 中选择「全部应用」。`moe host` 不执行项目脚本、不上传文件、不启动后端。应用用 `/_moe/client.mjs` 访问本机 KV、Files 和订阅；见 `moe guide data`。**`kv`、`files`、`invalidate` 不加 `--local` 仍然访问云端**，默认作用域是 `app`，本机私有数据加 `--current-user`。

在全局「应用」列表中，点应用右侧的星标可收藏应用。取消收藏不关闭运行中的标签，不删除文件、KV 或关联对话，也不撤销授权；要停止托管请使用 `moe unhost`。

### 试用对话与应用分栏

单文件可直接 `./core/bin/moe show ./quiz.html --session UUID`。工作台首页的「最近展示」取当前节点展示记录前五项，包括应用、单文件 HTML 和 Markdown，不另记浏览历史；取消收藏不撤销托管。应用侧「更多」可刷新、外部打开或收藏。应用新建对话的交接说明是可删改的引用，不是系统提示。

从 Lite 打开一个对话，复制地址栏 `/console/chat/` 后的 UUID。从仓库根目录在另一个终端运行下面的命令（把 UUID 换成真实值）。[实时便笺](examples/live-note/web/index.html) 无需安装依赖。

```bash
./core/bin/moe host ./examples/live-note --show --session UUID
./core/bin/moe kv set text '"你好，来自本地 KV。"' --local --app live-note
./core/bin/moe kv set text '"第二条消息，不刷新页面。"' --local --app live-note
```

也可以直接在 Lite 里让 Claude 生成这样的页面。Lite 会告诉它如何通过 `"$MOE_CLI" host <目录> --show` 展示应用，无需手填 UUID。桌面导航的「资源库」「对话」打开全局浮窗，手机底栏先切换到对应一侧，再点一次打开列表。左右两组标签独立：新建、切换或关闭对话不会重置右侧页面，关闭标签也不会停止后台任务。点对话栏「+」直接新建空白对话。应用栏的「关联对话」始终打开浮层，可继续已有对话、新建相关讨论、在项目目录修改应用，或在新任务中使用应用。新任务默认选中当前工作目录，可重新选择。先只读参考来源数据，AI 根据需求决定是否绑定空白、共享或复制的数据空间，也可派生新应用。在独立 Lite 应用列表里右键或长按应用，可选择从已绑定的工作区打开。并排显示不会自动建立关联或改变应用可读目录；单独展示 Markdown 不创建工作区。仅改数据不用重复 show。

资源库的「打开文件」浏览当前 Lite 节点。「全部应用」中点击带 `Built-in Apps` 标签的 PDF 阅读器或 Markdown 编辑器，同样调起选择器，只列出匹配文件和目录。选择前不创建 Tab 或对话，不固定内置应用。打开的是节点原文件；首次发起相关讨论时，默认使用最近含 `.git` 的祖先目录，否则使用文件父目录，可从「关联对话」调整。已有对话的目录不变。

在通用选择器中选中文件可以直接下载，即使没有打开方式。资源库文件及单文件 HTML 的更多菜单也可下载已保存的原件，不含未保存编辑或注入的脚本。选择器的「上传到此目录」或桌面拖入将文件写到该节点的实际目录，支持多选、取消，不覆盖同名文件。上传按 `moe zergit` 进程的系统权限执行，**包括项目之外的可写目录**，不要以管理员或 root 身份运行，不要给不可信设备配对。读取仍限制隐藏文件、凭据目录等；上传到受限目录的文件可能不会在列表中显示。Chat 拖放仍是私有附件。普通网页应用没有节点选择器和上传权限。

`moe show notes.md` 和 `moe show notes.md --with builtin:markdown` 都会用内置 Markdown 编辑器打开文档，也支持 `.markdown`。标签、工作区关联和历史记录属于文件，不属于编辑器。

资源库收录已登记的应用，包括 AI 展示过的单文件 HTML，不需要先收藏。独立 Lite 可按应用、文件筛选；Core 的「全部应用」聚合各节点应用，「展示记录」可找回当前节点的文件和应用。

工作区只组织相关资源和对话，不限定当前能打开什么。默认沿用第一个应用的名称，不调用模型生成标题。点对话栏的「查看工作区」或聊天分组旁的图标，可找回已关闭的资源、查看初始对话和后续讨论或开发对话、重命名工作区或新建相关讨论。查看其他组不会切换当前对话或重载页面。

`moe show paper.pdf --session UUID` 使用内置 PDF.js 阅读器（`builtin:pdf`），支持连续滚动、缩放、跳页、带页码的划词引用，不写回 PDF。没有文字层的扫描件不做 OCR。对话中的 Claude 可用 `"$MOE_CLI" show ./paper.pdf --state '{"page":5}'` 定位。页码从 1 开始，`totalPages` 只读。

### Shared State：把当前操作带进对话

每条消息携带发起页面的临时标识，Lite 通过 `MOE_CHAT_PAGE` 传给这一轮 Claude，不写入数据库。`show` 优先向该页面展示，最多等约 5 秒，返回完整 Shared State 和可写时的操作引用。`--state` 为 JSON 对象，新应用在首次渲染前合并，已打开的应用走远端回调。普通终端仅有 `--session` 时仍可展示，但不向任意页面分发初始状态或索取状态。断线或超时仍保留资源记录，不把控制权转到其他设备。

可用 `./core/bin/moe host ./examples/pid-lab --show --session UUID` 试用。调整滑块后，在关联对话里直接问「为什么现在这样？」。输入框的「应用状态」是可预览、可移除的活引用，发送时才取值，排队后固定。各关联对话（包括开发对话和稍后打开的对话）分别消费；仅把应用与无关对话并排不会交付状态。应用内划词点「引用并提问」或调用 `moe.chat.compose()` 时则立即固定该页面的状态，不附加其他页面的状态，仍需用户确认发送。

通过 `moe.sharedState(initial, onRemoteChange)` 声明一个 JSON 对象，详见 `moe guide lite`。没有回调即只读。提供回调意味着允许收到快照的 Agent 用 `"$MOE_CLI" state set <ref> '{"kp":2}'` 直接更新该页面，无需再次确认；仅替换指定顶层字段，不自动保存至 KV。回写只到原页面，用户或另一对话修改后旧引用失效。同一引用可连续使用，最后成功使用后 30 分钟过期。刷新、关闭原页面或重启 Lite 后不能凭旧引用恢复状态。未发送状态仅在页面内；**发送的快照会成为对话资料**，单份最多 4 MiB，超过 16 KiB 时以私有 JSON 文件提供。不要把密钥或无关内容放进共享对象。

### 应用样式与公式

在静态页面引入 `<link rel="stylesheet" href="/_moe/ui.css">` 即可使用原生表单样式、`button.primary`、`button.secondary` 和 `.page`、`.stack`、`.grid`、`.row`、`.card`、`.stage`。仅需要共享配色时用 `/_moe/theme.css`。参考 `moe guide lite`，或运行 `./core/bin/moe host ./examples/pid-lab --show --session UUID` 体验可拖动调参的三段式布局。

对话和 Markdown 文档都使用本地 KaTeX 排版 `$…$`、`$$…$$`、`\(…\)`、`\[…\]`。代码块和行内代码保持原文。应用内的 HTML 不会自动插入公式脚本。

### 文档与本地素材

用 `moe show ./notes/plan.md --session UUID` 把 Markdown 放在对话旁，路径相对于该会话工作目录。阅读和编辑共用同一个 Milkdown 实例。阅读时自动刷新，支持划词引用；点「编辑」原地解锁，Ctrl/Cmd+S 或点「保存」写回原文件（上限 4 MiB）。不自动保存；原文件在编辑期间被修改时会拒绝覆盖，请先复制需要保留的改动。可视化保存可能调整 Markdown 排版或不支持的语法。可以同时打开多个网页和文档标签。图片照常写 `![图](../images/a.png)`，无需改写原文。

本地应用可直接播放 `<video controls src="/_moe/localfiles/video/a.mp4"></video>`，支持拖动进度。**仅打开可信应用**：网页脚本无需逐文件确认即可读取展示时工作目录内的普通文件（独立从应用页打开时为项目目录），包括源码。隐藏路径、符号链接、目录枚举及越界访问不支持。网页自己的相对路径不会被改写。

### 应用异常与修复

在 Lite 工作台打开应用时，宿主在 iframe 的 HTML 响应中加入异常监听，不改写源文件，也无需应用导入 SDK。已加载的后台标签也会报告脚本异常、未处理的 Promise 拒绝和本地脚本加载失败。常见网络、取消及外部脚本加载故障尽量过滤；这不是布局或逻辑正确性检查。错误按标签限频、去重计数，保留最近六种摘要，不采集整个控制台。报告会尽量移除 URL 参数和常见凭证，发送前仍请检查敏感内容。

右上角的任务、更新和异常提示相互独立。应用提示只在当前工作台显示，不走系统推送。提示消失后可以点标签上的图标再次查看异常或刷新应用。刷新会重新加载页面，未保存的页面状态可能丢失。

点「让 AI 修复」或应用的「更多 → 让 AI 修复」，可以编辑报告、补充复现步骤、改选已有对话。只有确认发送后才会调用 Claude；默认在应用源码目录创建开发对话，改选已有对话则保留其工作目录。不会自动修复。普通 `moe.chat.compose()` 省略 `target` 时也默认推荐新建讨论，发送前不会创建对话。

### 试用题库 Ask AI

保持 `moe zergit` 运行，在仓库根目录执行 `./core/bin/moe host ./examples/quiz --show --session UUID`，把 UUID 替换成当前对话地址栏里的会话 ID。选择答案后点 **Ask AI**，会打开带题目资料卡的输入框。桌面可以拖动浮窗，继续从对话或 Markdown 划词「引用」或「回复」，手机使用模态窗。点附件卡片可查看或编辑，点图片放大，单独点 × 移除。底部选择目标对话、模型和思考强度。确认才会调用 Claude，忙时进入原队列；取消不会提交。题库保存本机个人 KV 作答，不读取对话历史或 AI 回复。从 Lite 应用入口打开也能提问，优先推荐关联对话；无关联时，确认新建才创建对话。另开浏览器标签、脱离 Lite 宿主的网页只能做题。SDK 用法见 `moe guide data`。

## 发布应用

```bash
curl -fsSL https://raw.githubusercontent.com/cgluWxh/MoEngine/main/install.sh | sh   # 安装 moe
moe login <平台地址>
moe init <名字>      # 生成项目
moe dev              # 本机运行
moe deploy           # 发布
```

写应用最省事的办法是交给 AI 助手：让它先运行 `moe guide`，里面有完整的开发指南。`./release.sh patch` 发布 `moe` 和 `moe-core`（打标签，由 GitHub Actions 出 release）。
