# 给平台管理员

普通应用开发者不需要读这一篇。管理员能管所有应用、外部应用、用户，以及转移 owner。

## 权限

| | 管理员 | 应用的 owner | 其他人 |
|---|---|---|---|
| 部署、重启、启停、启用/禁用、日志、访问模式和成员、端口、环境变量、删除 | 所有应用 | 自己的 | 看不到 |
| 转移 owner：`moe owner <用户> [--app 名字]`（`--none` 变回没有 owner） | 可以 | 不可以 | 不可以 |
| 外部应用、用户和账号链接、通知服务状态、重新扫描应用目录 | 可以 | 不可以 | 不可以 |

没有 owner 的应用（平台自己的）只有管理员能管。**平台没有沙箱**：用户的后端和 `moe-core` 以同一个系统用户运行，能碰到服务器上的一切，靠大家遵守约定。

## 外部应用

不属于 MoEngine 体系的程序（navidrome、filebrowser、frpc、sshd 等）也能由 core 反向代理、启停、收日志。放在 `apps/<名字>/`，配置文件叫 `moe_external.yaml`（和 `current/moe.yaml` 二选一）；目录里放程序本身，没有部署、git 刷新和 `build`，更新程序就是自己替换文件再重启。只有管理员能管，`moe delete` 也删不了。

```yaml moe_external.yaml
port: 4533            # 程序占用的端口；core 不分配。只写 port 不会反向代理
access: public        # 写了才反向代理：public | login | private（需要 port）
hosts: [music]        # 反向代理时的域名，默认目录名，拼 .<平台域名>
health: /ping         # 反向代理时启动和状态检查的路径，默认 GET /
run: ./navidrome      # 方式 A：core 直接管（前台运行）
dir: .                # 工作目录，默认应用目录
env:
  TZ: Asia/Shanghai
stop:
  timeout: 20s
```

```yaml moe_external.yaml
control:              # 方式 B：调用现有脚本，core 不监督进程，core 重启时服务不会断
  start: /etc/init.d/frpc start
  stop: /etc/init.d/frpc stop
  status: /etc/init.d/frpc status   # 可选；退出码 0 = 运行中；没有就看端口能不能连上
autostart: false      # core 启动时不自己执行 start（默认 true）
log_file: /var/log/frpc.log         # 供控制台和 moe logs 读取
```

字段：

| 字段 | 说明 |
|---|---|
| `port` | 程序占用的端口（`127.0.0.1`）。写了就显示在控制台、参与端口排序和冲突检查（不能和平台、其他应用重复，也不会被自动分配占用），没有 `status` 时用它判断是否在运行；core 不分配。**只写 `port` 不会反向代理** |
| `access` | 写了才反向代理，需要同时写 `port`：`public`、`login`、`private` |
| `hosts` | 反向代理的域名前缀列表，默认目录名；不含点的拼上平台的应用域名后缀；需要 `access` |
| `health` | 反向代理时启动和状态检查的路径，默认 `/`；需要 `access` |
| `run` / `control` | 进程管理方式，见下，不能同时写 |
| `dir` | 工作目录，默认应用目录；相对路径从应用目录算 |
| `env` | 环境变量，只用于 `run`；不能设 `PORT`、`DATA_DIR`、`MOE_*` |
| `stop` | `timeout`：收到 SIGTERM 后等多久再强杀，只用于 `run`，默认 10 秒 |
| `log_file` | 只用于 `control`：控制台和 `moe logs` 读这个文件的末尾（core 不管轮转） |
| `autostart` | 只用于 `control`：`false` 时 core 启动时不自己执行 `start`，默认 `true` |

未知字段会报错。三种进程管理，三选一（都不写 = 只反向代理，进程由别的东西管）：

- **`run`（A）：** core 直接管。前台进程；日志进 `data/logs/<名字>.log`；崩溃自动重启；core 退出时一起停（core 更新重启时它也会重启）。有 `DATA_DIR`（`data/apps/<名字>/`，权限 700）：在 `run` 里用 `$DATA_DIR` 告诉程序把数据放这里，就随整个 `data/` 备份，例如 `run: exec ./fb -d "$DATA_DIR/filebrowser.db"`；占空间又能重新生成的缓存不要放进去。环境变量只有 `PATH` 等白名单加 `env` 里写的。**密钥用 `moe env set` 设置，在 `run` 里写成 `$变量`，不要把密钥写进 `run` 命令行或 `env`：core 会把完整命令写进日志，`moe_external.yaml` 也可能进仓库。** 例如：

```yaml moe_external.yaml
run: exec cloudflared tunnel run --token $CFD_TOKEN --protocol http2
env:
  PATH: /sbin:/usr/sbin:/bin:/usr/bin     # 不是密钥的配置写在这里
```

```bash
printf %s "$TOKEN" | moe env set CFD_TOKEN --app cloudflared
```

`moe env` 设置的变量在 `env` 之后生效（同名时覆盖它），设置或删除后进程自动重启；值读不出来，只列名字，存在 `core.sqlite` 里（备份要当心）。只对 core 自己运行的外部应用（`run`）有效，脚本方式（`control`）和只代理的没有进程可带环境变量，会返回错误。
- **`control`（B）：** 调用脚本。core 只执行三条命令，进程由脚本守护，所以 core 重启服务不断。适合隧道（frpc）、带密钥的服务和系统服务。core 只在启动时和 `enable` 时，状态不是运行就执行 `start`（`autostart: false` 时启动时不执行，开机顺序仍由原来的启动脚本负责）；崩了不会拉起；core 退出时不执行 `stop`。脚本的输出写临时文件而不是管道（start-stop-daemon 留下的后台进程会占着管道），命令最多等 60 秒。
- **只代理：** 什么都不写（`run` 和 `control` 都没有）。

没写 `access` 的（frpc、sshd）是纯进程管理：没有域名和访问控制；程序占着端口的话写上 `port` 即可，会显示出来并避免被别的应用占用。

网关对外部应用**原样透传**：不拦截 `/_moe`（除登录接口外；navidrome 自己用 `/auth/login`），不写 `X-Moe-*` 头。`access` 不是 `public` 时前面加 MoEngine 登录，登录接口在 `/_moe/auth/` 下。反向代理必须显式写 `access`（只写 `port` 不会公开），避免把原本只在本机的服务误公开；手机客户端走不了浏览器登录，这类只能 `public`。有访问控制的程序必须只监听 `127.0.0.1`。端口不能和平台、其他应用冲突，也不会被自动分配占用。

## 启动、停止、启用、禁用

- `moe start` / `moe stop`：临时，平台重启后恢复；停止后重新扫描应用不会又拉起它。
- `moe enable` / `moe disable`：**持久**，同时立刻生效；禁用的应用网关返回 503，域名仍然占着；它的定时任务直接跳过，不算失败。
- 脚本方式的服务，`stop` 是执行 `control.stop`，所以对 `sshd`、`caddy` 这类用它要小心：停掉会让你连不上服务器或访问不了控制台。

## 用户

登录用的账号在平台自己的数据库里。管理命令在服务器上用 `moe-core` 执行：

```bash
printf '%s\n' "$PASSWORD" | moe-core --root .. user add <用户名> --admin   # 第一次：建管理员；不带 --admin 是普通用户
moe-core --root .. user admin <用户名> [--off]                            # 设置或取消管理员
moe-core --root .. account-code                                           # 生成一次性的注册或改密链接
```

控制台里也能生成账号链接、设置管理员。用户自己的设置（时区、通知渠道、已授权设备）也在控制台里。

## 运行 moe-core

```bash
moe-core --root /root/Programs/MoEngine
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `--root` | 当前目录 | 包含 `apps/`、`data/`；配置文件是 `data/config.json` |
| `--listen` | `127.0.0.1:4532` | HTTP 入口；前面的反向代理提供 TLS，并保留原始 `Host` |
| `--internal-listen` | `127.0.0.1:4531` | 内部接口，只能是本机地址 |
| `--app-ports` | `20000-20999` | 自动分配给应用的端口范围 |
| `--notifications` | `true` | 通知、渠道、inbound；`false` 时相关接口返回 503 |
| `--channel-polling` | `true` | 是否轮询 iLink / Telegram。**用线上数据的副本测试时必须设成 `false`**，否则会抢走线上机器人的消息 |
| `--default-tz` | `config.json` 的 `default_timezone` | `moe.yaml` 里 cron 没写 `tz` 时用的时区 |

`data/config.json`（含密钥，不要提交；随 `data/` 一起备份）里 core 读 `public_origin`（平台地址，决定登录跳转和应用域名的协议）、`app_hostname_suffix`（应用域名后缀，默认是平台域名去掉 `app.`）、`default_timezone`，以及通知渠道的密钥。改了要重启 core。

**反向代理的前提**：把平台域名和所有应用域名（通常是 `*.<后缀>` 通配）转给 `127.0.0.1:4532`，**保留原始 `Host`**，证书和 DNS 也是通配的。core 自己不处理 TLS。

**更新 core**：`moe-core update`（`--check` 只看有没有新版本）下载最新的 GitHub release，校验后原地覆盖自己；要能写它所在的目录。更新后要自己重启 core 才生效。发布的包有 linux amd64 / arm64 和 macOS arm64。重启会重启它直接管的进程（所有 `run` 方式的应用，包括外部应用），有几秒不可用；脚本方式的外部服务不受影响。启动时会自动升级自己的数据库结构。

## 服务器要求

- 时区数据（tzdata）：core 的二进制没有内置。
- `git` 和一个能访问仓库的 SSH key（给 git 部署用，`moe git key` 显示公钥）。
- 平台根目录的共享 `.venv`（Python 应用默认用它，`run` 里是 `../../../.venv/bin/python`）。装包要管理员来，装的版本是所有应用共用的。
- 构建需要的工具链（Node、yarn 等），构建在服务器上跑。
- 部署前至少 500 MiB 空闲磁盘；nginx 或 caddy 要允许至少 200 MiB 的上传。

## 备份

整个 `data/` 目录：`core.sqlite`（账号、访问设置、定时任务、环境变量）、`services.sqlite`（通知）、`moe/<应用>/`（KV 和文件）、`apps/<应用>/`（`DATA_DIR`）、`logs/`。`apps/` 里的代码可以重新部署，不算数据。`moe env` 设置的值在 `core.sqlite` 里，**是明文的密钥**，备份要当心。

## 排错

- 应用起不来：`moe logs <应用>`，控制台里也能看；5 分钟内连续失败 5 次会标记 `failed`，需要 `moe restart`。
- 手动改过文件系统（直接丢了应用目录）：在控制台里重新扫描应用，或重启 core。
- 通知和 inbound 的日志在 `data/logs/moe-notify.log`。
