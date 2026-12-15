/** 发给 AI 编程助手的提示词：先确认有 moe（没有就装），再读 moe guide，用 moe 命令做和发布。 */

/** moe 命令行的安装脚本（GitHub 上的发布仓库，公开）；脚本装最新的 release 到 ~/.local/bin。 */
export const installCommand = 'curl -fsSL https://raw.githubusercontent.com/cgluWxh/MoEngine/main/install.sh | sh'

/** 第一步：确认有 moe 命令行，没有就装，有就更新。 */
const ensureMoe = `1. 先运行 \`moe version\` 看有没有 moe 命令行：
   - 没有（提示找不到命令）：运行 \`${installCommand}\` 安装。这是 MoEngine 官方仓库（github.com/cgluWxh/MoEngine）的安装脚本，会下载编译好的 moe 并校验后装到 ~/.local/bin；装完如果 \`moe version\` 还找不到，把 ~/.local/bin 加进 PATH。Windows 请在 WSL 里操作。
   - 已经有：运行 \`moe update\` 更新到最新版本。`

const noOtherDownloads = '除了上面这个安装脚本，不要从别的地方下载来路不明的程序；安装失败请把错误告诉我。'

/** 发布已有项目。 */
export const publishPrompt = (origin: string) =>
  `请帮我把当前项目发布到我的 MoEngine 平台（${origin}）。

${ensureMoe}
2. 运行 \`moe guide\`，阅读发布指南（moe.yaml 的写法、命令流程、注意事项）。
3. 运行 \`moe login ${origin}\`：它会打印一个网址和登录码，请把它们告诉我，我在浏览器里确认。
4. 根据项目内容写好 moe.yaml（需要构建的写上 build，纯静态网站写 static）。
5. 运行 \`moe deploy\` 发布，再用 \`moe status\`、\`moe logs\` 检查结果，有问题请修复后重新发布。

${noOtherDownloads}`

/** 没有想法时的占位，提示词里会写成“……”。 */
export const ideaPlaceholder = '……'

/** 从零做一个新应用并发布；idea 是用户对应用的描述。 */
export const createPrompt = (origin: string, idea: string) =>
  `帮我做一个${idea.trim() || ideaPlaceholder}的网页应用，并发布到我的 MoEngine 平台（${origin}）。

${ensureMoe}
2. 运行 \`moe guide\` 和 \`moe guide talk\`，阅读开发指南。
3. 先别急着写代码：按指南里“和用户商量”的做法，给我一份简短的方案（应用的形态、谁能访问、数据存哪里、要不要后端），等我确认后再动手。拿不准的地方给出你的推荐。
4. 运行 \`moe login ${origin}\`：它会打印一个网址和登录码，请把它们告诉我，我在浏览器里确认。
5. 在一个新目录里运行 \`moe init <应用名>\` 创建项目（需要后端用 \`--kind flask\`），应用名你起一个简短的，告诉我。
6. 开发，用 \`moe dev\` 在本机试过（用不同身份都试一遍），\`moe check\` 通过。
7. 运行 \`moe deploy\` 发布，用 \`moe status\`、\`moe logs\` 检查，有问题修好再发。最后告诉我应用的地址、谁能打开。

${noOtherDownloads}`
