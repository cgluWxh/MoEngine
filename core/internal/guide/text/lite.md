# 在 MoEngine Lite 中展示内容（Present）与双向交互

展示不只是打开页面。你可以通过 KV 更新正在运行的网页；用户可以从网页把问题、选中内容或结果发回对话。只需展示时不必接入 SDK。需要「问这题」「把结果交给 AI 分析」时，用下面的原生接口，不要让用户复制粘贴。

优先写一份自包含的 HTML，使用简短语义文件名，先检查是否重名。`"$MOE_CLI" show ./particles.html` 自动登记并展示，不需要工程、Manifest 或 host。只提供指定 HTML，不发布相邻文件。业务数据优先用 KV。改代码后 `"$MOE_CLI" show ./particles.html --refresh`；只改数据不刷新。`"$MOE_CLI" context` 可查询当前目录及关联应用。移动或升级时先准备未登记的新文件或工程，用 `"$MOE_CLI" migrate ./particles.html ./particles/` 延续身份和数据，再 show 新路径。迁移不移动源码。

## 当前页面状态与长期数据

以后要保留的业务数据用 KV。用户可能直接回对话问「为什么现在这样」的页面，把当前题目、选择、滑块等少量有意义的 JSON 放进 `sharedState`，不需要另做提问按钮。两者独立，不自动同步。

```js
import { createClient } from '/_moe/client.mjs'
const moe = createClient()
const state = moe.sharedState({ kp: 1, ki: 0 }, () => {
  slider.value = state.kp
  render()
})
slider.oninput = () => { state.kp = Number(slider.value); render() }
```

每个页面只初始化一次，初始值不自动附带。通过返回对象改字段（含嵌套对象、数组），不要改原始引用。关联对话发送时自动取最新状态；划词提问、`compose` 在点击时固定，不必重复传同样的资料。不要放凭证、整页或无关数据。省略回调表示只提供上下文；提供回调则允许 Agent 按快照定向修改顶层字段，嵌套字段整体替换，回调只在远端修改后触发一次，用于更新界面。不要把补丁当作代码执行。

## 网页与对话通信

浏览器 SDK 和本指南都已编入 MoEngine。`/_moe/client.mjs` 是 Lite 在应用同源提供的 **HTTP 路径**，不是磁盘路径。直接按以下接口写代码，无需安装依赖、查找源码、搜索本机目录或复制 SDK。单文件网页也可以这样写：

```html
<button id="ask">问这题</button><output id="receipt"></output>
<script type="module">
  import { createClient } from '/_moe/client.mjs'
  const moe = createClient()
  const ask = document.querySelector('#ask'), receipt = document.querySelector('#receipt')
  ask.onclick = async () => {
    ask.disabled = true
    try {
      const { status } = await moe.chat.compose({
        message: '为什么这里用 に？',
        context: { question: '机の上＿本があります。', selected: 'で', correct: 'に' },
        target: 'topic', topic: 'particles:q7', title: '日语助词 · 存在句',
      })
      receipt.textContent = { accepted: '已提交，请在对话查看', cancelled: '已取消',
        busy: '请稍后再试', unknown: '请先检查对话' }[status]
    } catch (e) { receipt.textContent = e.message }
    finally { ask.disabled = false }
  }
</script>
```

`compose` 为用户准备消息，不直接调用模型。`message` 是可编辑正文，`context` 是独立资料卡，至少提供一项。让用户自己写问题时只传 `context` 即可。实际使用时读取点击时的题目、用户选择及必要解释。随机排序时 `topic` 用稳定题目 ID，不用当前序号。省略 `target` 默认推荐新建讨论，追问当前对话用 `target: 'current'`，提交整份结果用 `target: 'return'`，另起讨论用 `'new'`。宿主负责让用户编辑和确认，每次确认后才发送。应用只收状态，不收模型回复，不自动重试。

用当前用户作用域存个人数据，不要硬编码用户 ID 或用显示名分区。即使是从 Core 打开的 Lite，数据仍在本机，CLI 仍要用 `--local`。

反向更新：在同一个模块里用 `const kv = moe.kv('user')`，`await kv.set('answer', value)` 保存，`await kv.get('answer')` 读取。要实时接收你从 CLI 写入的数据，用 `kv.subscribe(async () => render(await kv.get('hint')), { key: 'hint' })`（`render` 由页面实现，首次连接也会通知）。例如 `"$MOE_CLI" kv set hint '"注意存在的位置"' --local --app ./particles.html --current-user`，把路径换成实际 HTML 或已登记的工程路径。无需刷新页面。

## 展示文档与网页

文档直接用 `"$MOE_CLI" show ./notes/plan.md`。路径相对于对话工作目录。用户可在面板编辑并手动保存，你可以直接修改源文件；本地图片如 `![图](../assets/a.png)` 相对文档解析。文档和网页可以同时打开，关闭标签不删除文件或注销应用。

已有合适的本地应用时优先复用。若 `"$MOE_CLI" context` 显示仅参考，先读 `"$MOE_CLI" guide reuse`，决定复用后用 use 绑定并展示，不要直接 show 原应用。静态图文、动画演示和可操作的工具都可以；只做任务需要的部分。比如展示 PID 调参时，直接用浏览器计算并绘制响应曲线即可，不必为滑块建数据库。

将单文件升级为完整应用时，建议在工程根目录（与 `moe.yaml` 同级）写一份简短的 `APP_USAGE_CONTEXT.md`，让后续讨论知道应用用途、常用操作、KV 作用域和键名、Files 引用及可用脚本。不复制用户记录或凭证。构建、修改和验证方式另写在 `AGENTS.md` 或 `CLAUDE.md`。单文件应用无需额外说明文件。

只有需要多文件静态资源或构建时才建工程。将工程放在独立目录（例如 `./pid-demo/`），写 `web/index.html` 和同级于 `web/` 的 `moe.yaml`：

```yaml
name: pid-demo
title: PID 调参演示
static: web
```

默认在 `<head>` 引入 `<meta name="viewport" content="width=device-width, initial-scale=1">` 和 `<link rel="stylesheet" href="/_moe/ui.css">`。无需 Tailwind、构建或 JS。普通按钮默认次要，主按钮用 `class="primary"`，切换按钮用 `aria-pressed`。输入框、滑块、复选框、焦点和悬停已有基础样式。只想复用配色则单独引 `/_moe/theme.css`，可用 `--bg`、`--surface`、`--ink`、`--muted`、`--line`、`--brand-strong`、`--ok` 等变量。

页面通常在可拖动的窄分栏中。一般内容用 `.page`，垂直排列用 `.stack`，行内排列用 `.row`，可换行工具栏用 `.toolbar`，自动分列用 `.grid`，局部容器用 `.card`。图表演示优先用下面的三段式 `.stage`，让操作与结果同屏，避免大标题、固定画布高度和顶部大段说明。用 `ResizeObserver` 按实际可用宽高重绘，详细说明留给对话。

```html
<main class="stage">
  <header class="toolbar"><button class="primary">运行</button><button>重置</button></header>
  <section class="card viewport"><svg viewBox="0 0 300 300"></svg></section>
  <footer class="row"><small>图例或关键数值</small></footer>
</main>
```

`.stage` 只放三个直接子元素：上方控件、中间绘图区、下方简短读数。`.viewport` 需要父布局分配高度。两幅图（如单位圆和波形）直接并列写在 `<section class="card viewport split">` 内，绘图区宽时左右、窄时上下；不要给每幅图设置 `height:auto`、固定像素高度或 `vh`。SVG 指定 `viewBox` 即可，独立媒体可用 `.fit` 等比适配；需要单独滚动的列表用 `.scroll`。详细解释不要挤占绘图区。

在 Lite 启动的 Claude 中运行：

```bash
"$MOE_CLI" host ./pid-demo --show  # 登记并展示；静态文件需已构建
"$MOE_CLI" show pid-demo          # 邀请用户使用已登记的应用
"$MOE_CLI" show pid-demo --refresh # 改代码后仅提示刷新，不改变结果返回的对话
```

当前对话由环境确定，不猜测其他会话。只把可公开给页面的资源放在静态目录，不放凭证、对话或整个工作目录。无需另开服务器，不要为本地展示部署到云端。

本机已有的文件不必复制、上传或自建后端。分栏网页通过同源 `/_moe/localfiles/` 只读访问展示时的对话工作目录，例如 `<video controls src="/_moe/localfiles/clips/a.mp4"></video>`，也可用 `fetch` 读取具体文件。分段编码路径，支持 Range。不允许隐藏路径、符号链接、越界和目录列表。独立从应用页打开时根目录是应用项目目录。只展示可信应用，页面脚本也能读这些文件，不要引入不可信脚本。

业务数据必须保存在 Go 端的 KV、Files 或明确选定的本机文件，不用 localStorage 或 IndexedDB 保存。浏览器只保留丢失也无妨的视图状态。相关讨论与开发对话可共用正在运行的应用；切换对话不会改变应用获准读取的原任务目录。

需要更多 KV、Files、订阅或提问接口细节时，再读 `"$MOE_CLI" guide data` 的本地工作台章节。本机数据命令必须带 `--local`；CLI 默认 app 作用域，浏览器 SDK 默认 user。只更新数据时用订阅，不重复 show。
