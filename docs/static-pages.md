# MoEngine Infra：Host 路由与静态应用托管计划

## 1. 目标

MoEngine 从“带若干通用 API 的 NoteKit 后端”继续收敛成一套单机、自用、第一方应用基础设施：

- 平台入口从 `engine.831.moe` 统一迁移到 `app.831.moe`。
- `app.831.moe` 只承载 MoEngine 平台能力：SSO、Console、通用 API、通知入口和平台 webhook。
- 每个应用可在 Python 配置中申领一个或多个 hostname claim。
- 应用 hostname 上的所有请求交给该应用唯一的 HTTP handler；平台 API 不在应用 hostname 暴露。
- 提供一个安全、无目录浏览的 `file_server` handler，用于托管已经构建好的静态站点和 SPA。
- 本地平台使用 `app.localhost`，应用使用 `*.localhost`，仍由同一个 `4532` 端口提供服务。
- 继续保留外部静态托管模式：应用可以放在 GitHub Pages、Cloudflare Pages 等平台，只把 MoEngine 当 API/SSO 后端。

第一版不做多租户隔离、在线构建、静态文件上传、域名所有权验证、自动签发证书或在线修改应用配置。应用仍由 Python 文件注册，修改配置后重启单个 MoEngine 服务即可。

## 2. 当前结构与需要改变的边界

当前 `create_app()` 创建一个 Flask 应用，所有 URL rule 都只按 path 匹配，没有 Host 边界。`/api/v1/*`、`/auth/*`、`/console/*`、`/api/push/*` 和 webhook 因而会响应任何能到达进程的 Host。

`AppConfig` 当前包含 `id`、`display_name`、CORS origins、SSO callback URLs、client config 和 collections，但没有 hostname、HTTP handler 或静态站点配置。`AppRegistry` 也只按 App ID 索引。

SSO/bootstrap 生成平台 URL 的部分目前会使用请求自身的 host。引入应用域名后，这一点必须改掉：从 `notes.831.moe` 发起的应用请求不能让 bootstrap 错误地把它当成 MoEngine API 根地址。所有平台绝对 URL 必须来自一个可信的 canonical platform origin，而不是 Host header。

NoteKit 的 Vite 构建目前以 `/v2/` 为 base，并包含主页面、bootstrap 和 share manager 多入口。内置静态托管必须支持把一个 dist 根目录挂载到 `/v2/`，不能假设所有应用都部署在 `/`。

## 3. 域名模型

### 3.1 平台 canonical origin

给 `EngineConfig` 增加：

```python
public_origin: str
```

生产配置：

```text
public_origin = https://app.831.moe
app_hostname_suffix = 831.moe
```

本地配置：

```text
public_origin = http://app.localhost:4532
app_hostname_suffix = localhost
```

从 `public_origin` 派生：

- platform hostname：忽略端口后的 hostname，例如 `app.localhost`。
- bare app claim suffix：独立的 `app_hostname_suffix`，例如 `831.moe` 或 `localhost`。
- SSO URL、API base URL、Console URL 等平台绝对地址。

`public_origin` 必须包含 `http` 或 `https` scheme，不得包含 path、query、fragment 或用户信息。生产配置不允许 `http`，本地 `.localhost` 允许。

### 3.2 应用 hostname claim

`AppConfig` 增加：

```python
hosts: tuple[str, ...] = ()
```

归一化规则：

1. 解析并丢弃端口，匹配只使用 hostname。
2. hostname 转小写、去掉末尾的点，并做 IDNA 归一化。
3. claim 不含点时视为 prefix：
   - 生产 `notekit` -> `notekit.831.moe`
   - 本地 `notekit` -> `notekit.localhost`
4. claim 含点时视为完整 hostname，直接使用：
   - `notes.example.com` -> `notes.example.com`
5. 不检查 DNS 所有权，也不建立业务 allowlist；但仍拒绝无效 hostname 语法、scheme/path、空值、通配符、平台 hostname 和重复申领。
6. 同一个 hostname 只能属于一个应用；冲突在启动时立即失败，不能按注册顺序静默覆盖。

“忽略端口”只适用于 Host 分发。CORS origin 和 SSO callback 仍必须包含完整 scheme、hostname 和端口，因为浏览器 origin 会区分端口。

完整域名在本地不会自动产生别名。需要调试自定义域名时，可以给应用同时申领一个 bare prefix，或使用本机 DNS/`Host` header 指向该完整域名。

示例：

```python
app = Application(AppConfig(
    id="notekit",
    display_name="Notekit",
    hosts=("notekit",),
    origins=(
        "http://notekit.localhost:4532",
        "https://notekit.831.moe",
    ),
    callback_urls=(
        "http://notekit.localhost:4532/v2/bootstrap.html",
        "https://notekit.831.moe/v2/bootstrap.html",
    ),
    ...,
))
```

Console 应用不需要申领 hostname；它继续位于平台 host 的 `/console/`。

### 3.3 Host 路由结果

| 请求 hostname | 处理者 | 结果 |
|---|---|---|
| `app.831.moe` / `app.localhost` | 平台 Flask routes | SSO、Console、通用 API、push、webhook |
| 已注册 bare claim | 对应 Application HTTP handler | handler 管理该 hostname 的全部 path |
| 已注册完整域名 | 对应 Application HTTP handler | 同上 |
| 未注册 hostname | Host dispatcher | `421 Misdirected Request`，不落入平台 API |
| `engine.831.moe` | 不再由应用代码支持 | 切换期可在边缘做短期迁移，最终删除 DNS |

应用 hostname 上访问 `/api/v1/...` 时也不会落入平台 API。它只是应用 handler 收到的普通 path；handler 不处理就返回 404。这一条是平台面和应用面的主要安全边界。

## 4. Host dispatcher

### 4.1 推荐实现

第一版不拆成多个 Flask 实例，也不依赖 Flask 的 `host_matching`。在同一个 Flask app 上增加最早执行的 `before_request` dispatcher：

1. 从 Werkzeug request 取得 Host，并用统一函数提取 hostname，绝不直接 `split(':')`。
2. hostname 等于 canonical platform hostname 时返回 `None`，继续现有 Flask route dispatch。
3. hostname 命中 `AppRegistry` 的 host index 时，调用应用 HTTP handler并直接返回其 Response。
4. 未命中时返回 421。

虽然 Flask 已经完成 path rule 匹配，`before_request` 仍会在 view function 前运行，因此能拦截应用 hostname 上所有现有平台 path。为了让未被现有 path map 命中的静态文件也建立 request context并进入 dispatcher，再增加一组最低优先级的 `/` 与 `/<path:path>` catch-all；platform hostname 在 catch-all 中返回普通 404，app hostname 已经在 `before_request` 返回应用响应。这样 handler、auth service、异常处理和测试都继续使用同一个 Flask request context，不引入第二套 WSGI 生命周期。

### 4.2 Host header 信任

- canonical URL 永远来自 `EngineConfig.public_origin`，不从 Host header 拼接。
- Host 只用于在已注册的精确 hostname 中查表。
- 未注册 Host 返回 421，防止 Host header poisoning 和错误生成密码重置/SSO 链接。
- 默认不信任 `X-Forwarded-Host`。
- 反向代理必须保留原始 `Host`。
- 如使用 `ProxyFix`，只在确认请求只能来自本机反代后信任固定层数的 `X-Forwarded-Proto`；不需要信任 forwarded host。
- Host 可带端口，但 dispatcher 只取 hostname。IPv6 literal 可以正确解析，但第一版不允许应用 claim IP literal。

## 5. 应用 HTTP handler

`Application` 增加一个可选、唯一的 HTTP handler 注册点：

```python
@app.http
def incoming(context: HttpContext):
    ...
```

或直接注册一个可调用对象：

```python
app.http(file_server(...))
```

建议的 context：

```python
@dataclass(frozen=True, slots=True)
class HttpContext:
    app_id: str
    host: str
    request: flask.Request
    principal: Principal | None
    services: Mapping[str, Any]
```

- handler 负责这个 hostname 的所有 method 和 path。
- bearer token 存在时，平台可以预先解析 `principal`；没有 token 时为 `None`，允许公开站点和 webhook。
- handler 返回 Flask-compatible response。
- 每个应用只能注册一个根 handler；应用内部要分路由时在自己的 package 中组织，不把全局 Flask app 暴露给应用注册任意平台 route。
- 未注册 handler 的已申领 hostname 返回应用级 404。
- handler 抛出的 `HTTPException` 保留状态码；其他异常统一记录 `app_id + host + request id` 后返回 500，不泄漏 traceback。

平台现有的 notifications inbound route 是“消息渠道二次分发”，与这里的 hostname HTTP handler 是两套不同能力，不应混在同一个命名或数据结构里。

## 6. `file_server` 静态托管能力

### 6.1 API 形态

提供一个平台内置 handler factory：

```python
app.http(file_server(
    root=Path(__file__).parent / "web" / "dist",
    mount="/v2/",
    index="index.html",
    spa_fallback="index.html",
))
```

纯静态应用只需要这个 Python 配置文件，不需要自定义后端函数。动态应用可以自行组合：先处理 webhook/API path，未命中时调用同一个 file server 实例。

### 6.2 请求语义

- 只响应 `GET` 和 `HEAD`；其他 method 返回 405。
- 不列目录。目录请求只尝试该目录下明确配置的 `index`；不存在就 404。
- `mount` 从 URL path 中剥离后再映射到 `root`。
- `spa_fallback` 是显式选项，不默认开启。开启后只对接受 HTML 的 GET/HEAD 导航请求回退到入口文件，静态资源缺失仍返回 404。
- 支持 `/` -> 配置 mount 的可选 308 跳转，便于 NoteKit 从域名根进入 `/v2/`。
- 使用 Werkzeug/Flask 的条件请求、ETag、Last-Modified、Range 和 MIME type 能力。
- HTML 和 service worker 默认 `Cache-Control: no-cache`；带内容 hash 的 assets 可配置 `public, max-age=31536000, immutable`；其他文件使用较短缓存。
- 不做模板渲染，不向 HTML 注入 token、用户名或运行时配置。应用继续通过 bootstrap/SDK 获取这些信息。

### 6.3 文件系统安全

- `root` 在应用注册时解析为绝对路径并确认存在且为目录，启动失败要明确指出 app id。
- URL 必须先按一次规范规则解码；拒绝 NUL、反斜线和非法编码。
- 目标 `resolve()` 后必须仍位于 resolved root 内，阻断 `..`、百分号编码 traversal 和逃逸 symlink。
- 默认拒绝任何以 `.` 开头的 path segment，`.well-known` 只有显式开启时允许。
- 不提供目录索引、文件写入、上传、删除或远程构建。
- 静态根目录应指向构建产物，而不是包含源码、`.git`、配置和密钥的应用 package 根目录。

### 6.4 部署产物

第一版 MoEngine 只 serve 已构建目录，不运行 `npm install` 或构建命令。推荐两种来源：

1. 构建产物随私有仓库同步到应用 package 的 `web/dist`。
2. 部署脚本在服务器构建到 release 目录，再原子切换 `current` symlink。

第二种方式需要 file server 每次请求从稳定的 `current` 根进入，或在切换后重启 MoEngine。第一版选择“切换后重启”，避免缓存一个已经失效的 symlink target。

## 7. 外部静态托管仍是一等模式

应用不必申领 MoEngine hostname。GitHub Pages 等托管模式继续使用：

- 应用 Python 配置只有 App ID、Display Name、CORS origins、callback URLs 和通用数据能力。
- 静态页面从外部 origin 加载 MoEngine SDK。
- SDK 的 base URL 固定指向 `https://app.831.moe`。
- SSO 在 `app.831.moe` 完成，authorization code callback 回外部站点，再由站点向 `app.831.moe` exchange。

内置静态托管也仍是跨 origin API：`notekit.831.moe` 与 `app.831.moe` 是两个浏览器 origin。平台可从应用 host claims 派生生产 CORS origin，但本地带端口 origin 和 callback path 仍需显式配置，不能把任意端口自动加入生产 allowlist。

## 8. SSO、cookie 与 token

- SSO session cookie 必须保持 host-only，只属于 `app.831.moe` / `app.localhost`。
- 不设置共享的 `Domain=.831.moe`。否则任一应用子域的漏洞都可能扩大到统一登录态。
- 应用子域拿不到 SSO cookie；它通过跳转到平台 SSO、接收 code、exchange token 的现有流程登录。
- exchange 返回的 token/bootstrap 存在应用自己的 localStorage，因此不同 app hostname 的存储天然分开。
- bootstrap 中 `engine.api_base_url` 和 `engine.sso_login_url` 从 `public_origin` 生成，不使用 `request.host_url`。
- callback URL 继续精确 allowlist，不因为 hostname claim 就允许任意 callback path。
- access token 是否保持全平台用户 token按当前第一方应用模型不变；host handler 只能通过平台 auth service 解析它，不能读取 SSO cookie作为 API 凭证。

## 9. 平台 URL 迁移：`engine.831.moe` -> `app.831.moe`

实施时全仓检查并替换：

- SDK/前端默认 base URL。
- NoteKit bootstrap 和部署环境变量。
- SSO callback 文档与应用 origins。
- Notification quick endpoint 展示地址。
- WebPush notification data 中的平台链接。
- 微信、iLink、公众号和其他 webhook 控制台配置。
- README、部署文档、反向代理配置和手工脚本。

代码内不应再保留 production `engine.831.moe` fallback。切换顺序：

1. 部署支持 `app.831.moe` 的新版本，但保持旧进程可回滚。
2. 配置证书、`app.831.moe` 和 `*.831.moe` DNS。
3. 更新所有前端/bootstrap/webhook 到新平台 origin。
4. 验证登录、exchange、同步、文件、通知、quick push 和 inbound。
5. 在边缘对旧域名保留短期 308 只用于人工访问，API 客户端必须直接更新；确认无流量后删除旧 DNS。

不建议长期依赖跨域名重定向 POST API。虽然 308 理论上保留 method/body，但不同客户端对 Authorization、CORS 和重定向的处理不一致。

## 10. DNS、TLS 与反向代理

生产：

- `app.831.moe` 指向 MoEngine 入口。
- `*.831.moe` 指向同一入口。
- 自定义完整域名由用户自行解析到同一入口。
- wildcard 证书覆盖 `*.831.moe`，注意它只覆盖一层子域。
- 自定义域名证书由反向代理/Cloudflare 管理，MoEngine 不负责 ACME。
- 反向代理把所有这些域名送往同一个 `127.0.0.1:4532`，并保留 `Host`。
- 可以在边缘先拒绝完全未知的域名，但应用层仍必须重复验证。

本地：

- 监听 `127.0.0.1:4532`，不要默认对局域网开放。
- 使用 `http://app.localhost:4532` 和 `http://notekit.localhost:4532`。
- 浏览器/系统若不支持 wildcard `.localhost`，使用 dnsmasq 将 `*.localhost` 指向 `127.0.0.1`；`/etc/hosts` 本身不支持 wildcard。
- Vite 若仍在独立端口运行，可用 `http://notekit.localhost:3000`，同时将它精确加入 origins 和 callback URLs；Host dispatcher 忽略端口不等于浏览器同源。

## 11. 进程与运行时

域名分发不会增加监听端口或进程数。仍然只有一个 MoEngine Web 入口，静态文件、平台 API 和应用 handler 都进入同一个进程。

现有 scheduler、notification delivery 和 iLink runtime 可以继续使用后台线程。生产部署暂时保持单个 Web worker，避免多个 WSGI worker 重复启动后台线程。以后如果要横向扩容，应先把 runtime worker 拆成独立进程或为所有 claim 增加完整的数据库租约，再增加 Web worker 数量。

静态大文件继续由 Python `send_file` 足以满足当前自用规模；如以后文件流量明显增大，可让反向代理使用 internal redirect/X-Accel-Redirect，但不能让 Nginx 根据用户 path 任意访问文件系统。

## 12. 实施拆分

### Phase 1：canonical platform origin

- 为 `EngineConfig` 增加并验证 `public_origin`。
- 所有平台绝对 URL 改为从 canonical origin 生成。
- 增加 production/local 配置和测试。
- 全仓替换 `engine.831.moe`。

### Phase 2：hostname registry

- `AppConfig.hosts`。
- hostname claim parser/normalizer。
- `AppRegistry` 同时维护 App ID index 和 hostname index。
- 启动时检测冲突、平台 hostname 占用和无效 claim。

### Phase 3：Host dispatcher 与应用 handler

- 增加 `HttpContext` 和 `Application.http`。
- 在平台 route 之前完成 Host 分发。
- 未注册 Host 返回 421。
- 平台 API 在 app hostname 上不可达。
- 添加统一异常、日志和 request id。

### Phase 4：安全 file server

- 实现 mount、index、SPA fallback、HEAD/Range/cache。
- 加 traversal、symlink、dotfile、目录浏览测试。
- 使用一个最小 fixture dist 做集成测试。

### Phase 5：首个内置应用

- 先用简单测试应用验证根路径托管。
- 再决定 NoteKit 是继续 GitHub Pages，还是把现有 Vite dist 挂到 `notekit.831.moe/v2/`。
- 如果内置 NoteKit，更新 SSO callback、CORS、manifest、service worker scope 和分享链接。

### Phase 6：生产切换

- DNS、TLS、反向代理。
- webhook 和通知渠道 URL。
- smoke test 后切换客户端。
- 观察旧域名流量并下线。

## 13. 测试清单

### Host 解析

- bare prefix 在 production/local 得到正确 hostname。
- 完整域名保持原样。
- 端口、大小写和末尾点被正确归一化。
- 重复申领、平台域名申领、非法 hostname 启动失败。
- 未知 Host 返回 421。

### 平台隔离

- `Host: app.localhost:4532` 可访问 `/api/v1/auth/*`。
- `Host: notekit.localhost:4532` 访问同一路径不会进入平台 API。
- 自定义完整域名进入正确 app handler。
- bootstrap 中的平台 URL 永远是 configured public origin。
- SSO cookie 没有父域 `Domain` 属性。

### file server

- GET、HEAD、index、SPA fallback、404、405。
- 不列目录。
- `..`、双重/百分号编码 traversal、反斜线、NUL、逃逸 symlink 全部拒绝。
- dotfile 默认拒绝。
- 静态资源不存在时不错误回 SPA HTML。
- ETag、If-None-Match、Range 和 Cache-Control 正确。

### 应用与浏览器

- app.localhost SSO callback/exchange。
- 应用 origin 的 CORS preflight。
- NoteKit 离线启动、service worker scope、文件 CacheStorage 和 share sandbox。
- 外部 GitHub Pages 模式仍能登录和调用 `app.831.moe`。

## 14. 第一版明确不做

- 不在线申请/验证域名。
- 不支持应用 wildcard hostname claim。
- 不自动签证书。
- 不从 Web UI 修改 Python 应用配置。
- 不上传、构建或解压静态站点。
- 不列目录。
- 不把平台 `/api/v1` 代理到所有 app hostname。
- 不共享父域 SSO cookie。
- 不为每个 hostname 启动独立 Flask、线程、端口或数据库。

这个边界下，新应用最简仍然只需要一个 Python 文件：App ID、Display Name、host claim，加一个 `file_server(dist)`；需要后端逻辑时再把同一 hostname 的 handler 换成应用自己的组合 handler。平台 API 始终只有 `app.831.moe` 一个入口，域名数量不会改变部署拓扑。
