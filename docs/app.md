# App 与 Python 后端

## 注册

```python
from server.app_base import AppConfig, Application, CollectionConfig, RealtimeConfig

app = Application(AppConfig(
    id="demo",
    display_name="Demo",
    hosts=("demo",),
    origins=("http://demo.localhost:4532",),
    callback_urls=("http://demo.localhost:4532/auth/callback",),
    client_config={"feature": True},
    collections=(CollectionConfig(name="item", tombstone_ttl_days=30),),
    realtime=RealtimeConfig(enabled=True),
))
```

- `id`：稳定标识，用于 token、API 和数据隔离；只允许字母、数字、`-`、`_`。
- `display_name`：用户可见名称，1–120 字符。
- `hosts`：裸名称会拼接 `app_hostname_suffix`；含点名称视为完整 hostname。
- `origins`：允许跨域调用平台 API 的精确 origin。
- `callback_urls`：允许的 SSO 回调完整 URL；其 origin 必须同时出现在 `origins`。
- `client_config`：原样进入登录 bootstrap，不能放密钥。
- `collections`：声明 collection 及墓碑保留天数。
- `realtime`：默认关闭，注册 realtime handler 前必须开启。

## Action

用于前端调用 JSON 业务函数。

```python
from server.app_base import ActionContext

@app.action("item/create")
def create_item(context: ActionContext, payload: dict):
    return {"id": "x", "name": str(payload["name"])}
```

```ts
const result = await client.actions.call<{id: string}>(
  'item/create',
  {name: 'Example'},
)
```

`auth` 可为 `user`（默认）、`user_or_public`、`public`、`system`。普通浏览器业务使用默认值。`context` 提供 `app_id`、`user_id`、可选 `space_id` 和 `services`。payload 必须是 JSON object。

## HTTP handler

一个 App 只能注册一个 handler。它接管该 App 所有已申领 hostname 的全部 path 和 method。

```python
from flask import jsonify
from server.app_base import HttpContext

@app.http
def http(context: HttpContext):
    if context.request.path == "/api/status":
        return jsonify(ok=True)
    return jsonify(error="not_found"), 404
```

`context.principal` 仅在请求包含 Bearer token 时解析，否则为 `None`。handler 可返回 Flask-compatible response；`HTTPException` 保留状态码，其他异常转为带 request ID 的 500。

不要从 App 向平台 Flask 实例注册 route。普通 JSON RPC 优先使用 Action；HTTP handler 用于自定义路径、Webhook 或静态/动态组合。

## Record projector

```python
@app.project_records("item")
def project(context, record):
    # 使用 context.connection 在当前事务中维护派生数据或 Job。
    pass
```

projector 在 Records 写事务内同步执行。必须幂等；不能执行慢网络请求、启动后台线程或提交独立事务。失败会使原 Records 写入失败。

## 生命周期

生命周期函数接收 `services` mapping：

```python
def prepare(services): ...
def activate(services): ...
def deactivate(services): ...

app.prepare = prepare
app.activate = activate
app.deactivate = deactivate
```

- `prepare`：激活前检查或准备资源。
- `activate`：开始使用资源。
- `deactivate`：reload、移除或失败回滚时释放资源。

import 阶段应只声明 App。需要关闭的线程、连接和监听器必须由生命周期管理。

## `context.services`

当前包含：`config`、`database`、`records`、`files`、`shares`、`spaces`、`grants`、`notifications`、`jobs`、`user_settings`、`realtime`、`app_reloader`、`app_reload_flows`。

App 可直接使用 `records`、`files`、`spaces`、`notifications`、`jobs`、`user_settings`、`realtime`。`database` 可用于 App 自有表，但 schema、事务和迁移由 App 自己负责。`shares` 是业务特化能力；`grants`、reload 服务和内部 store 方法不是稳定公共 API。

## Reload

热加载替换整个 `Application` 实例：新 App 依次 `prepare`、`activate`，成功替换后旧 App `deactivate`。失败时保留旧 App。成功 reload 会断开旧 generation 的 realtime 连接，SDK 可自动重连。
