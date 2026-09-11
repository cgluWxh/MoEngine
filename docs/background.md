# Job、通知、Inbound 与 Realtime

## 定时任务

先注册自定义 handler：

```python
from server.app_base import JobContext

@app.job("refresh")
def refresh(context: JobContext, payload: dict):
    return {"updated": True}
```

再由登录用户通过 SDK 管理自己的任务：

```ts
const once = await client.jobs.create({
  handlerName: 'refresh',
  schedule: {type: 'once', runAt: Math.floor(Date.now() / 1000) + 60},
  payload: {scope: 'all'},
})

const interval = await client.jobs.create({
  handlerName: 'refresh',
  schedule: {type: 'interval', seconds: 3600, startAt: 1800000000},
})

const cron = await client.jobs.create({
  handlerName: 'refresh',
  schedule: {type: 'cron', expression: '0 9 * * *', timezone: 'Asia/Shanghai'},
})

await client.jobs.list()
await client.jobs.update(cron.id, {enabled: false})
await client.jobs.delete(once.id)
```

`once` 执行完成后删除；`interval` 和 `cron` 计算下一次时间。handler 和返回值必须可 JSON 序列化。任务按当前 `appId + user` 隔离。自定义 handler 必须在创建任务前注册。

直接计划通知无需自定义 handler：

```ts
await client.jobs.scheduleNotification(
  {title: 'Reminder', body: 'Review now', data: {url: '/'}},
  {type: 'once', runAt},
)
```

Runtime 必须单进程运行。Job 不是并行任务队列；当前 scheduler 逐个 claim 和执行，长任务会阻塞后续任务。

## 通知

```ts
const notification = await client.notifications.send({
  title: 'Title',
  body: 'Body',
  data: {url: 'https://example.test'},
})
const history = await client.notifications.list(100)
```

创建通知只表示进入投递流程，不表示已经送达。通过 `deliveries` 查看 `pending`、`sending`、`delivered`、`retrying`、`failed`、`skipped`。

SDK还支持列出、注册、更新和删除 endpoint，注册 Web Push，配置每个来源的投递偏好，以及取得或轮换 Bark 风格 quick push URL。Quick push URL 不需要 Bearer token，URL 本身就是凭证；轮换后旧 URL 立即失效。

渠道密钥来自项目根 `config.json`，用户绑定和 endpoint 存数据库。当前渠道包括 Web Push、企业微信、微信公众号、iLink 和 Telegram。用户时区通过 `client.settings.get()` / `set({timezone})` 管理。

## Inbound

```python
@app.inbound("message", prefix="demo ", strip_prefix=True)
def message(context, incoming):
    return f"received: {incoming.text}"

@app.inbound("fallback", is_fallback=True)
def fallback(context, incoming):
    return "unknown command"
```

路由按最长 prefix 优先；可剥离 prefix；一个 endpoint 可有多个 prefix 和一个 fallback。`InboundMessage` 提供 `text`、`channel`、`endpoint_id`、`sender_id`、`external_message_id`、`raw`。返回字符串作为渠道回复；支持额外回复的渠道会提供 `context.extra_reply`。

Inbound 是聊天渠道二次分发，不是 hostname HTTP handler。微信公众号和轮询渠道会先记录 receipt 去重。

## Realtime

App 必须显式启用：

```python
from server.app_base import RealtimeConfig

app = Application(AppConfig(
    id="demo", display_name="Demo",
    realtime=RealtimeConfig(enabled=True),
))

@app.realtime("message")
def message(context, payload):
    context.room.emit("message", payload, include_sender=False)
```

```ts
const room = client.realtime.join('room-1')
const off = room.on('message', value => console.log(value))
room.emit('message', {text: 'hello'})
off()
room.leave()
```

服务端其他入口可用：

```python
services["realtime"].for_app("demo").room("room-1").emit("status", {"ok": True})
```

房间按 `app_id + room_id` 隔离。协议 v1 仅支持 public access；消息、成员和连接状态都不持久化。默认 payload 上限 64 KiB、每连接每秒 30 条，可在 `RealtimeConfig` 调整。
