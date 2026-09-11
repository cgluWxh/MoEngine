# MoEngine 开发手册

本目录是供 AI 编码代理使用的实现手册。代码是最终事实来源；文档只描述当前已经实现的公共能力。

## 选择入口

| 需求 | 使用能力 | 文档 |
| --- | --- | --- |
| 注册 App、提供业务后端 | `Application`、Action、HTTP、投影、生命周期 | [app.md](app.md) |
| 登录、SSO、初始化 TS SDK | Auth、bootstrap、Bearer token | [auth.md](auth.md) |
| 保存和同步数据 | Records、Space、KV、Files | [data.md](data.md) |
| 定时执行、通知、消息接入、实时通信 | Jobs、Notifications、Inbound、Realtime | [background.md](background.md) |
| 托管静态站点或 SPA、部署和更新 App | Host、`file_server`、`MoEngine_reload.sh` | [hosting.md](hosting.md) |

## 最小 App

MoEngine 扫描 `apps/` 下所有包含 `app.py` 的直接子目录。`app.py` 必须导出名为 `app` 的 `Application`；目录必须有 `__init__.py`。

```text
apps/demo/
├── __init__.py
└── app.py
```

```python
from server.app_base import AppConfig, Application

app = Application(AppConfig(id="demo", display_name="Demo"))
```

## 后端能力选择

| 需求 | 使用 | 不要使用 |
| --- | --- | --- |
| 登录前端调用一个 JSON 业务函数 | `@app.action` | 自建 HTTP RPC |
| 处理 App hostname 的路径、方法、Webhook | `@app.http` | 修改平台 Flask routes |
| 延迟、周期或 cron 执行 | `@app.job` | App 自建 scheduler 线程 |
| 接收聊天渠道消息 | `@app.inbound` | HTTP handler |
| Records 写入时同步维护派生状态 | `@app.project_records` | 前端补偿逻辑 |
| 短暂的房间广播 | `@app.realtime` | Records 持久化消息 |
| 加载或卸载 App 资源 | lifecycle handler | import 时启动不可回收线程 |

## 已实现能力

- App 自动发现、hostname claim、热加载、Git 更新和 GitHub 安装。
- 直接登录、SSO、长期 opaque access token、bootstrap。
- Records 增量同步、Space 权限、KV、匿名 Paste。
- 文件上传、元数据、下载、删除和基于 access key 的读取。
- `once`、`interval`、`cron` Job 和内置通知 Job。
- 通知、投递状态、终端管理、Inbound 路由。
- Web Push、企业微信、微信公众号、iLink、Telegram 渠道。
- Socket.IO App 隔离房间。
- 已构建静态文件和 SPA 托管；App 更新脚本可执行构建命令。

## 全局边界

- MoEngine 是单机、第一方应用基础设施，不提供多租户沙箱。
- App Python 代码和 `MoEngine_reload.sh` 具有服务主机上的代码执行能力，只安装可信 App。
- 平台 API 只在 `EngineConfig.public_origin` 的 hostname 上提供；App hostname 不暴露平台 API。
- Runtime 必须只启动一个进程，否则 scheduler、delivery worker 和渠道轮询会重复。
- `context.services` 暴露进程内对象；除本文明确说明的入口外，不视为稳定 SDK。
- `shares` 当前是业务特化服务，不作为通用公共能力。
