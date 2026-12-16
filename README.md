# MoEngine

自托管的小应用平台，跑在一台和朋友共用的服务器上。一个应用就是一个带 `moe.yaml` 的目录，用 `moe` 命令行发布到 `<名字>.<平台域名>`。

平台提供：账号和登录、访问控制（公开 / 登录用户 / 仅成员）、静态托管、KV 和文件存储、定时任务、通知和消息接入。后端是可选的：需要时是一个独立进程，由平台启动、重启、收日志并转发请求。已有的非 MoEngine 服务也能挂进来（`moe_external.yaml`，反向代理加启停）。

## 组成

| 目录 | 内容 |
| --- | --- |
| `core/` | Go 写的核心。`moe-core` 是服务端（网关、进程管理、账号、存储、定时任务、通知），`moe` 是命令行。详见 [core/README.md](core/README.md) |
| `web/` | 控制台前端（React + Vite + Tailwind），构建后嵌进 `moe-core`，在 `/console/` |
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

## 发布应用

```bash
curl -fsSL https://raw.githubusercontent.com/cgluWxh/MoEngine/main/install.sh | sh   # 安装 moe
moe login <平台地址>
moe init <名字>      # 生成项目
moe dev              # 本机运行
moe deploy           # 发布
```

写应用最省事的办法是交给 AI 助手：让它先运行 `moe guide`，里面有完整的开发指南。`./release.sh patch` 发布 `moe` 和 `moe-core`（打标签，由 GitHub Actions 出 release）。
