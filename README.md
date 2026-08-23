# MoEngine

## Realtime

应用需要先显式开启内存房间：

```python
from server.app_base import AppConfig, Application, RealtimeConfig

app = Application(AppConfig(
    id="whiteboard",
    display_name="Whiteboard",
    realtime=RealtimeConfig(enabled=True),
))

@app.realtime("message")
def message(context, payload):
    context.room.emit("message", payload, include_sender=False)
```

应用后端也可以从 lifecycle、action、job 或 HTTP handler 中主动广播：

```python
services["realtime"].for_app("whiteboard").room("meeting-123").emit(
    "server-status", {"ready": True}
)
```

房间使用 `(app_id, room_id)` 隔离，没有成员时自然消失，所有消息和连接状态均不进数据库。应用 hot reload 成功后，平台会按旧 `loaded_at` generation 断开连接，SDK 自动连入新版本。

个人第一方应用使用的 Python/Flask 后端与轻量 TypeScript SDK 项目。
