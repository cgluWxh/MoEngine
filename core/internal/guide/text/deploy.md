# 本地运行、发布和管理

## 本地运行：`moe dev`

```bash
moe dev                      # 在项目目录里运行；默认端口 3000
moe dev --port 3001 --user alice --no-build --reset
```

- 地址是 `http://<名字>.localhost:3000`（`hosts` 里含点的也加上 `.localhost`）。启动时先执行一次 `build`（`--no-build` 跳过），再运行 `run`。数据在项目的 `.moe/dev/`（自带 `.gitignore`，不会提交），`--reset` 清空。
- 用的是和线上同一套网关、登录、KV/Files 和访问控制，所以本地试出来的权限问题线上也会有。`moe.yaml` 改了自动重新加载；输入 `r` 回车重启后端。
- **假用户**：`owner`（管理员，默认）、`alice`（应用成员）、`bob`（普通登录用户）、`guest`（没登录）。浏览器里访问 `/__dev/user` 切换；`curl` 用 `-H 'X-Dev-User: alice'`（写请求带上它也行，不用再加 `Origin`）。用它们分别试一遍，别只用 owner。
- **环境变量**：写在项目的 `.moe/env`（每行 `KEY=value`，`#` 开头是注释），模拟线上的 `moe env`；改了按 `r` 生效。
- **定时任务和消息**不会自动触发：`moe dev cron list`、`moe dev cron run <名字或路径>`、`moe dev inbound [--user alice] "nk 你好"`。通知默认只打印在终端，加 `--notify`（要先 `moe login`）才真的发给你自己。
- **前端热更新**：`moe.yaml` 里写 `dev: yarn dev --port $PORT --host 127.0.0.1`（命令要监听 `$PORT`）。`backend_paths`（默认 `/api/*`）转给后端，其余请求（包括 WebSocket）转给它；没有 `run` 时全部转给它。线上忽略这个字段。
- 本地没有的东西：平台的控制台、通知渠道、跨域 SSO 弹窗。
- 本地后端的 `run` 在项目目录执行。用共享 `.venv` 的写法是 `if [ -x ../../../.venv/bin/python ]; then ...; else exec python3 ...; fi`（`moe init --kind flask` 生成的就是），本地没有那个路径时退回系统的 `python3`，所以本地要自己装好依赖。

## 发布：`moe deploy`

```bash
moe check                    # 先在本地检查（deploy 也会先做一遍，有错误就不发布）
moe deploy                   # 新名字会询问是否新建；非交互用 --yes
moe deploy --upload          # 强制上传整个目录
```

**两种方式**，`moe deploy` 自动选：

- **git 部署**：项目在 git 仓库的根目录、有 `origin`、没有未提交的改动、当前提交已经推送——只把仓库地址、分支和提交号发给服务器，服务器自己拉取。服务器用**它自己的 SSH key**（`moe git key` 显示公钥；私有仓库要把它加为 deploy key），公开的 https 仓库不用配。
- **上传**：不是仓库根目录，或者加了 `--upload`。上传遵守 `.gitignore` 和 `.moeignore`（每行一个 glob），**总是不打包** `.env*`、`node_modules`、`.venv`、`.git`、`.moe`、`__pycache__`；压缩后不超过 200 MiB。

有未提交或未推送的改动时 `moe deploy` 会说明原因并退出，让用户决定先提交还是 `--upload`。

**服务器上发生什么**（同一个应用同时只能有一个部署）：

1. 在 `apps/<名字>/staging/` 准备新代码。git 更新时复制当前目录再拉取，`node_modules` 用硬链接，不占双倍空间。
2. 在 `staging/` 里执行 `build`（输出实时显示；失败就停在这里，线上不受影响）。
3. 停掉旧进程，把 `staging/` 换成 `current/`，启动新进程，等健康检查通过（最多 45 秒）。
4. 起不来就换回旧代码、重启旧进程，并把应用日志的末尾附在输出里。

纯静态应用没有停顿；有后端的会停几秒。

**要记住的后果**：

- **应用目录整个被替换。** 上传和重新 clone 会丢掉目录里不在包里的文件；运行时要写的数据放 `DATA_DIR`。
- **venv 的坑（实测）：** 在 `build` 里创建的 venv，换目录之后 `.venv/bin/python -m 模块` 仍然能用，但 venv 里的命令行脚本（`pip`、`flask`、`gunicorn` 等）第一行写死了创建时的绝对路径，换目录后会坏。所以 `run` 一律写 `.venv/bin/python -m ...`，不要直接用 `.venv/bin/gunicorn`。
- **前端构建产物**如果在 `.gitignore` 里，部署后是空的，除非写了 `build`。`moe check` 会提醒。
- 服务器上的 git 检出里**已跟踪的文件被手动改过**时，部署会拒绝（别丢掉改动），确认要丢弃才加 `--force`。
- `moe pull [应用]`：让服务器从已有的检出拉取最新提交并重启，本地不用有代码；要求能快进。

部署失败时：`moe deploys show <编号>` 看构建输出（健康检查失败时附着应用日志），`moe logs` 看启动错误；最常见的是没监听 `127.0.0.1:$PORT`。

## 管理应用

| 命令 | 作用 |
|---|---|
| `moe apps` | 列出你能管的应用（管理员看到全部） |
| `moe status [应用]` | 地址、访问模式、状态、来源、最近的部署 |
| `moe logs [应用] [-n 200] [-f]` | 应用日志 |
| `moe deploys [应用]`、`moe deploys show <编号>` | 部署记录和日志 |
| `moe restart`、`start`、`stop` | 临时改变运行状态；平台重启后恢复 |
| `moe enable`、`disable` | **持久**：禁用后平台启动时不拉起，同时立刻停止；网关返回 503 |
| `moe access [public\|login\|private] [--add 用户] [--remove 用户]` | 访问模式和成员（`moe.yaml` 写了 `access` 时不能改模式） |
| `moe port [N]` | 查看或修改端口 |
| `moe delete [应用]` | 删除代码、数据、KV、文件和所有记录，**找不回**；要输入应用名确认，非交互用 `--confirm <名字>` |

`[应用]` 默认取 `moe.yaml` 里的名字，也可以 `--app <名字>`。

**owner**：第一次部署一个不存在的名字，应用就归你；只能管自己的，别人的名字会返回 "already taken"，也看不到它存在。管理员能管所有应用和转移 owner。第一次部署失败时名字仍然是你的，可以重试，或 `moe delete` 放掉。

## 环境变量：`moe env`

```bash
moe env set API_KEY=xxxx OTHER=yyyy
printf %s "$SECRET" | moe env set SECRET      # 不带 = 时从标准输入读值，密钥不留在 shell 历史里
moe env                                        # 只列出名字，值写进去之后读不出来
moe env rm API_KEY
```

给后端进程的配置和密钥。设置或删除后，**正在运行的进程自动重启**才能生效；进程没在运行就在下次启动时生效。只对有后端的应用（有 `run`）可用。不能设置 `PORT`、`DATA_DIR`、`MOE_*`；最多 64 个，每个值 ≤ 16 KiB。`build` 里看不到它们。本地对应 `.moe/env`。

## 常见问题

- **应用显示 "app is not running"：** `moe logs` 看启动错误；确认监听的是 `127.0.0.1:$PORT`。
- **改了 `access` 不生效：** `moe.yaml` 写了 `access` 时以文件为准，改文件重新部署。
- **日志没有 `print` 的输出：** Python 的块缓冲，见 `moe guide platform`。
- **构建在服务器上很慢或失败：** 服务器的网络和架构不一定和本机一样；`moe deploys show` 看输出。
