# 登录、访问控制和角色

登录、会话和权限都由平台处理。应用不需要也不应该自己做账号、密码或会话。

## 访问模式和角色

`moe.yaml` 的 `access`（或 `moe access`）决定谁能打开应用；`public_paths` 里的路径不受限制。每个请求者有一个角色：

| 角色 | 是谁 |
|---|---|
| `owner` | 平台管理员，或这个应用的 owner |
| `member` | 被加进这个应用的成员（`moe access --add <用户名>`） |
| `user` | 已登录的其他用户 |
| `guest` | 没登录 |

| `access` | owner / member | user | guest |
|---|---|---|---|
| `public` | 通过 | 通过 | 通过 |
| `login` | 通过 | 通过 | 要登录 |
| `private`（不写 `access` 时的默认） | 通过 | 403 | 要登录 |

要登录时：页面请求（HTML 的 GET）302 到 `/_moe/auth/login?return_to=<原路径>`，其他请求返回 401 和 `{"error": "login_required", "login_url": ...}`；已登录但没权限返回 403。

`access` 写在 `moe.yaml` 里就以文件为准，`moe access public` 会报错，改文件重新部署；没写才由数据库决定，`moe access` 才能改。成员不写在 `moe.yaml` 里，只能 `moe access --add/--remove`。

`public_paths` 例如 `[/share/*]`：这些路径任何人都能访问（比如分享链接），但平台仍会解析身份，后端看得到登录用户。

## 前端

页面里引入平台提供的客户端（不需要后端）：

```js
const moe = Moe.createClient()                // 用 <script src="/_moe/client.js">；ES 模块是 /_moe/client.mjs
const user = await moe.ensureLogin()          // 没登录就跳去登录，回来后继续；返回 {id, username, is_admin, timezone}
const me = await moe.me()                     // {user, role}，不会跳转
```

也可以直接请求：`GET /_moe/auth/me` 返回 `{user, role}`（没登录 `user` 为 null），`GET /_moe/auth/login?return_to=/path` 开始登录，`POST /_moe/auth/logout` 退出（**退出所有地方**）。

会话是每个域名一个 cookie（`HttpOnly`，只属于这个域名），后端拿不到它。带会话 cookie 的写请求（POST、PUT、DELETE）要求 `Origin` 和当前站点一致：同源的 `fetch` 自动满足；`curl` 之类没有 `Origin` 的请求用 token。

## 后端怎么知道是谁

平台转发请求前删掉客户端传来的所有 `X-Moe-*` 头，再写入可信的：

| 头 | 含义 |
|---|---|
| `X-Moe-User-Id` | 用户 ID（整数，稳定不变，用它作为数据的归属键）。未登录没有这个头 |
| `X-Moe-User-Name` | 用户名，**百分号编码**（Python 里用 `urllib.parse.unquote`） |
| `X-Moe-Role` | `owner`、`member`、`user`、`guest` |
| `X-Moe-Timezone` | 用户的时区，如 `Asia/Shanghai` |
| `X-Moe-Trigger` | `http`（浏览器或客户端）、`cron`、`inbound`；见 `moe guide background` |
| `X-Moe-Request-Id` | 请求 ID，写日志用 |

```python
from urllib.parse import unquote
from flask import request

def current_user():
    if not request.headers.get("X-Moe-User-Name"):
        return None   # guest
    return {"id": int(request.headers["X-Moe-User-Id"]), "name": unquote(request.headers["X-Moe-User-Name"])}
```

后端要做的是**按角色和用户 ID 过滤数据**（比如只返回 `owner_id = 当前用户` 的记录），而不是自己验证身份。`access: public` 的应用里，需要登录的接口自己检查 `X-Moe-User-Id` 并返回 401。

后端只监听 `127.0.0.1`，但服务器上的其他进程仍然能直接连后端的端口、绕过平台伪造这些头——这里靠的是“服务器上的东西都可信”的约定。

## 用户脚本、外部前端和原生应用：token

别的网站里的脚本、不在这个域名下的前端、原生应用拿不到 cookie，用 SSO 换 token：

1. 在 `moe.yaml` 里声明 `origins`（脚本所在网站的 origin，允许带 token 跨域调用）。
2. 平台域名上 `GET /auth/sso?app_id=<名字>&callback_url=<回调>&state=<随机串>`：用户登录后带着一次性 `code` 跳到回调。回调地址必须精确写在 `callbacks` 里，或者用平台为每个应用提供的中继页 `<平台地址>/auth/sso-callback?app=<名字>`（它把 code 用 `postMessage` 只发给这个应用的域名和 `origins`）。
3. `POST <平台地址>/api/v1/auth/exchange`，体 `{app_id, code, callback_url, device_name}`，换来 `mot_` 开头的 token。
4. 之后请求带 `Authorization: Bearer <token>`。token 只对这个应用有效，有效期一年，用户可以在控制台“已授权设备”里吊销。

客户端把这些封装好了，在用户脚本里：

```js
const moe = Moe.createClient({
  baseUrl: 'https://<应用地址>',
  sso: { platformOrigin: 'https://<平台地址>', appId: '<名字>' },
})
await moe.ensureLogin()        // 弹窗换 token 并存进 localStorage；要由用户点击触发
await moe.kv('user').set('k', { a: 1 })
```

后端不需要区别 cookie 和 token：网关两者都解析，写同样的 `X-Moe-*` 头。页面的 CSP 挡住请求时，传 `fetch: Moe.gmFetch(GM_xmlhttpRequest)`。
