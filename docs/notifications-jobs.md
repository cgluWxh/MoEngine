# MoEngine 通知、Inbound 与定时任务

## 配置边界

渠道级密钥保存在项目根目录的 `config.json`，不会写入 SQLite：

- `vapid_private`、`vapid_public`、`vapid_subject`
- `webpush_fcm_proxy`
- `wecom_corp_id`、`wecom_corp_secret`、`wecom_agent_id`（企业级密钥，统一配置）
- `wechat_token`（公众号服务器验证 token）
- `ilink_base_url`
- `global_api_url`、`global_api_key`、`global_api_model`（NoteKit RPost AI）

数据库保存用户的渠道绑定、时区、endpoint、设备名、通知、delivery、任务和 inbound
路由。用户自己的标识进库，可在控制台添加/删除：

- 企业微信成员 `userid`（outbound）
- 微信公众号 `openid`（inbound，先给公众号发消息取 openid）
- iLink bot（inbound + outbound，网页扫码登录绑定，支持保活开关）
- Web Push 浏览器订阅（outbound）

每个用户的时区保存在 `user_settings` 表，可在控制台设置页修改；未设置时回退到
`config.json` 的 `default_timezone`。

Google FCM endpoint 投递时会通过 `webpush_fcm_proxy` 改写请求地址，但 VAPID
`aud` 仍为 `https://fcm.googleapis.com`。数据库内的原始 PushSubscription 不会被修改。

## 单入口运行

```bash
python -m server.app
```

入口启动：

- Flask HTTP 服务
- 一个持久化 scheduler 线程
- 两个固定 notification delivery worker
- 每个已配置 iLink bot 的长轮询线程

不要使用 Flask reloader，也不要启动多个包含 Runtime 的进程，否则会重复启动后台运行时。

## 控制台

访问 `/` 会重定向到 `/console/`。控制台使用现有 SSO，提供：

- 最近100条通知及每个 endpoint 的 delivery 状态
- 用户名和登出
- 时区设置
- 通知渠道向导：企业微信（userid）、微信公众号（openid）、Web Push（浏览器）、
  iLink（扫码登录）；可启用、停用、删除，iLink 支持保活开关
- inbound endpoint 的 prefix/fallback 路由管理

Web Push 由 `/console/sw.js` 接收。通知数据由应用原样提供；`data.url` 指定点击后打开的
HTTP(S) 地址，`data.ignoreClick` 为 `true` 时点击不跳转。

通知 `title` 可选。Web Push 在应用没有提供标题时使用应用名兜底；默认来源使用
`Notification`，不会显示 `default`。企业微信等纯文本渠道省略标题，iLink 和 Telegram
则会分别用各自支持的 Markdown 语法加粗应用提供的完整标题。非默认来源没有标题时，
聊天渠道仍在同一行显示来源，例如 `Notekit: 正文`；默认来源则只显示正文。

每个用户还会自动获得一个 Bark 风格的快速入口：

```text
GET|POST /api/push/<random-token>
```

参数支持 `title`、`body` 或 `msg`、`url`、`tag`、`icon` 和可选 `app_id`；未传
`app_id` 时使用 `default`。快速入口不需要 Bearer Token，URL 本身就是凭证，可在设置
中心复制或重新生成。重新生成后旧 URL 立即失效。

## 定时任务

SDK 支持 `once`、`interval`、`cron` 三种调度：

```ts
await client.jobs.scheduleNotification(
  { title: 'Reminder', body: 'Time to review', data: { url: '/console/' } },
  { type: 'once', runAt: Math.floor(Date.now() / 1000) + 60 }
)
```

普通应用只能管理当前 `appId`、当前登录用户的任务。应用自定义 handler 必须在应用
Python package 中通过 `@app.job(...)` 注册；`notification.send` 是平台内置 handler。

## NoteKit 提醒投影

NoteKit 的 node record 是提醒的唯一事实来源。私有空间中的 `node` 写入同步成功时，
NoteKit projector 会在同一个 SQLite transaction 中，根据 `reminder.plans[0]` 幂等创建、
更新或删除来源 Job。每个合法的 `timeDelta` 对应一个 Job；重复计划由 NoteKit 的日历
算法计算下一次时间，不使用“月等于30天、年等于365天”的近似值。

Job 执行前会重新读取节点并核对 plan fingerprint。节点被删除、提醒被清除、状态变为
`done`/`discard`、设为 `never` 或 `timeSensitive=false` 时，派生 Job 会在下次同步中删除。
Job 只负责向 MoEngine NotificationService 创建通知，NoteKit 前端不注册或处理通知。

旧 `tasks.db`、`reminderNotificationKey` 和 ICS 接口均不迁移。已有 records 可用下面的
幂等命令重建派生 Job：

```bash
python -m server.apps.notekit.maintenance --data-dir data --dry-run
python -m server.apps.notekit.maintenance --data-dir data
```

当前实际数据已扫描 61,522 条 NoteKit node records，并生成 37 个活动 Reminder Job。

## Inbound 路由

支持 inbound 的 endpoint 可以注册多个 prefix 和一个 fallback。匹配顺序为最长 prefix
优先，命中后可剥离 prefix，再调用目标应用通过 `@app.inbound(...)` 注册的 handler。

iLink 长轮询和微信公众号 callback 都会先写入 `inbound_receipts` 去重，再执行二次分发。
微信公众号入口为 `/inbound/wechat`，按数据库中的 wechat endpoint（`endpoint_json.openid`）
路由；未绑定 openid 时回复提示到控制台绑定。

NoteKit 声明了固定的 `nk ` prefix。MoEngine 会为已有及之后新增的所有 Inbound endpoint
自动补齐这条路由；消息正文去掉 prefix 后交给 NoteKit RPost AI，分类为普通笔记或提醒。
提醒节点写入 records 后会由上述 projector 自动创建 Job。

登录应用也可以直接调用同一套写入逻辑：

```text
POST /api/v1/apps/notekit/actions/rpost
Authorization: Bearer <access-token>
```

```json
{"content":"一条快速笔记"}
```

直接创建提醒时可传 `dateInfo` 与 `notify`；AI 分类时传 `useAI: true`。还可传 `pky`
指定父节点、传 `dbname` 指定 NoteKit 数据库。未指定父节点时，内容会写入默认数据库当天的
“快速笔记”节点下。服务端写入与客户端 sync 使用相同的全局序号和 reminder projector。
