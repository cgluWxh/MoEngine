# 定时任务、通知、消息接入、实时通信

这些都需要后端（`moe.yaml` 里有 `run`）。后端调用平台的内部接口：`$MOE_INTERNAL_URL`，请求头 `Authorization: Bearer $MOE_INTERNAL_TOKEN`（token 识别你是哪个应用，每次启动进程重新生成）。

## 内部接口一览

| 请求 | 说明 |
|---|---|
| `GET /v1/app` | 当前应用：`{id, url, hosts}` |
| `GET /v1/users/<id>` | 按用户 ID 查用户：用户名、时区等；不存在返回 404。通知、提醒里要显示名字或按用户时区算时间时用 |
| `/v1/kv/...`、`/v1/files...` | 和浏览器的 `/_moe/v1` 同一套，不受访问控制限制；`user` 作用域用 `?user_id=<ID>` 指定用户（`moe guide data`） |
| `/v1/cron...` | 运行时创建和管理定时任务（见下） |
| `POST /v1/notify` | 给用户发通知（见下） |

## 定时任务

写在 `moe.yaml`（每次加载时同步）：

```yaml moe.yaml
name: demo
run: python3 -u -m backend
cron:
  - {name: cleanup, schedule: "0 3 * * *", tz: Asia/Shanghai, path: /api/cleanup}
```

`schedule` 是 5 位 cron 表达式；`tz` 默认取平台的默认时区；`name` 不写就按 `(path, schedule, tz)` 识别。也可以运行时创建，适合“提醒”这类按数据决定的任务：

```python
import os
import requests

def internal(method, path, **kwargs):
    return requests.request(
        method, os.environ["MOE_INTERNAL_URL"] + path, timeout=10,
        headers={"Authorization": "Bearer " + os.environ["MOE_INTERNAL_TOKEN"]}, **kwargs)

# 一次性：到点 POST 到 /api/remind；同名（name）会整个替换，所以可以用 remind:<id> 做幂等
internal("POST", "/v1/cron", json={"name": "remind:42", "at": "2026-12-20T09:00:00+08:00", "path": "/api/remind", "data": {"id": 42}})
# 周期：{"name": ..., "schedule": "*/10 * * * *", "tz": "UTC", "path": ...}
```

`GET /v1/cron`、`GET/PATCH/DELETE /v1/cron/<id 或 name>`（PATCH 只改 `{"enabled": bool}`）；`moe.yaml` 里的任务不能删，删了文件里的条目才会删。

**到点时平台 POST 到 `path`**，请求体是 `data`（没有就是 `{}`），请求头 `X-Moe-Trigger: cron`、`X-Moe-Cron-Name`、`X-Moe-Cron-Id`（任务的数字 ID）、`X-Moe-Scheduled-At`；返回 2xx 算成功。处理函数要注意：

- **检查 `X-Moe-Trigger` 是 `cron`。** 这个路径同时也能被浏览器经网关访问到（那时是 `http`），不检查的话任何能打开应用的人都能手动触发任务。
- **能接受重复和迟到。** 平台在执行中途退出时重启后会再执行一次；一次性任务错过后 24 小时内补跑；周期任务错过的不补，直接排下一次。
- 连续失败 5 次自动停用（`moe` 控制台能看到）；一次性任务失败后按 1、2、4、8 分钟重试。应用被停止或禁用时任务直接跳过，不算失败。
- 请求超时 2 分钟；长任务拆小，或者先返回再后台做。

```python
from flask import Flask, abort, request

app = Flask(__name__)

@app.post("/api/cleanup")
def cleanup():
    if request.headers.get("X-Moe-Trigger") != "cron":
        abort(403)
    # ... 清理过期数据，重复执行不会出问题 ...
    return "ok"
```

本地用 `moe dev cron list` 和 `moe dev cron run <名字或路径>` 手动触发。

## 通知

**要先在 `moe.yaml` 里声明 `notify: true`**，否则 `/v1/notify` 返回 403 `notify_not_declared`；声明了的应用才会出现在用户的“通知来源”里，用户才能给它单独选渠道。

```python
internal("POST", "/v1/notify", json={"user_id": 1, "title": "到时间了", "body": "该喝水了", "url": "/"})
```

`user_id` 是接收人，`body` 必填（≤ 10000 字），标题前会自动加应用的 `title`。通知按用户在控制台里的设置，投递到他配置的渠道（Web Push、企业微信、微信 iLink、Telegram、自定义 URL 等）。用户没配渠道就只在控制台的通知中心里有。本地 `moe dev` 里通知只打印在终端，加 `--notify` 才会真的发给你自己。

## 消息接入（inbound）

用户在微信、Telegram 等渠道给机器人发消息，可以按前缀路由到应用：

```yaml moe.yaml
name: demo
run: python3 -u -m backend
inbound:
  - {prefix: "nk ", path: /api/inbound}
  - {fallback: true, path: /api/inbound}
```

用户添加支持 inbound 的渠道时，平台自动建好这些路由（用户之后能在设置里改）。收到消息时 POST 到 `path`，请求头 `X-Moe-Trigger: inbound`、`X-Moe-User-Id`、`X-Moe-User-Name`、`X-Moe-Timezone`，请求体：

```json
{"text": "去掉前缀后的正文", "channel": "wechat", "prefix": "nk ", "sender_id": "...", "endpoint_id": "...", "external_message_id": "...", "raw": {}}
```

返回 `{"reply": "..."}`（或 `text/plain`）就把这段文字回复给用户，其他内容不回复。同一条消息只投递一次；处理失败（非 2xx）用户会收到“消息处理失败”。本地用 `moe dev inbound "nk 你好"` 模拟。同一个 `fallback` 可以有多个应用声明，由用户选用哪个。

## 实时通信

平台不提供房间或广播。需要 WebSocket 或 Socket.IO 时，后端自己跑（共享 `.venv` 里有 Flask-SocketIO），网关会透传 WebSocket 升级请求，并同样写入 `X-Moe-*` 头，所以连接建立时就知道是谁。注意只有一个后端进程，不要依赖多个进程之间共享内存状态以外的东西。
