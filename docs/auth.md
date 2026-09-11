# Auth 与 TypeScript SDK

## 创建客户端

```ts
import {createMoEngineClient} from '@moengine/sdk'

const client = createMoEngineClient({
  baseUrl: 'http://app.localhost:4532',
  appId: 'demo',
  accessToken: () => localStorage.getItem('moengine.token'),
})
```

SDK 使用标准 Web API，支持现代浏览器和 Node.js 18+；Realtime 依赖 Socket.IO。也可使用 `https://app.831.moe/console/moengine-sdk.js`（ESM）或 `https://app.831.moe/console/moengine-sdk.global.js`（IIFE）。

## SSO

```ts
const state = crypto.randomUUID()
sessionStorage.setItem('sso.state', state)
location.href = client.auth.buildSsoLoginUrl(
  `${location.origin}/auth/callback`, state,
)
```

回调页必须先比较返回的 `state`，再交换 code：

```ts
const grant = await client.auth.exchange({
  code,
  callbackUrl: `${location.origin}/auth/callback`,
  deviceName: 'demo-web',
})
client.setAccessToken(grant.access_token)
```

code 与 `app_id + callback_url` 绑定、两分钟过期且只能使用一次。callback 必须精确匹配 `AppConfig.callback_urls`。

成功输入密码后，SSO cookie 为持久 cookie，有效期 31 天。有效期内再次进入 SSO 会直接签发新的 authorization code；logout、清除 cookie、用户删除或服务端 SSO secret 变更会使它失效。

## 直接登录

```ts
const grant = await client.auth.login({
  username: 'alice',
  password,
  deviceName: 'demo-web',
})
```

直接登录与 SSO exchange 返回相同的 `AuthGrant`。可用 `isAuthGrant()` 或 `parseAuthGrant()` 校验协议版本、App ID 和有效期。

## Bootstrap

登录响应包含：

```text
access_token, token_type, expires_at
bootstrap.engine.api_base_url
bootstrap.engine.sso_login_url
bootstrap.user
bootstrap.app.id
bootstrap.app.display_name
bootstrap.app.client_config
```

离线启动可保存完整 grant。SDK 不自动选择存储位置，也不自动刷新 token。当前没有 refresh token 和公开注册页面。

## Logout

`client.auth.logout()` 撤销当前 App token。客户端无论请求是否成功都应删除本地 grant。跨 origin App 若还需清除平台 SSO cookie，应导航到：

```text
GET {public_origin}/auth/sso/logout?next=<registered-callback-or-origin>
```

## 安全边界

- 平台绝对 URL 来自 `EngineConfig.public_origin`，不能根据请求 Host 拼接。
- SSO cookie 是平台 host-only cookie，App 子域不能读取。
- token 和 authorization code 在数据库中只保存 SHA-256 hash。
- `origins` 控制 CORS，`callback_urls` 控制跳转，二者都不是通配配置。
- `client_config` 对客户端可见，禁止放 API key、cookie secret 或渠道密钥。
- 用户脚本可用 SDK 的 `createGmFetch(gmXmlHttpRequest)` 作为自定义 fetch transport。
