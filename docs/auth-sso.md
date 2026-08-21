# Auth 与 SSO

Engine 同时支持应用内直接登录和统一登录页。两种方式签发相同的长期 opaque access token，并返回相同结构的 bootstrap；不使用 refresh token，也暂不提供注册页面。

## 应用配置

SSO callback 和 CORS origin 都在应用 Python 文件中注册：

```python
app = Application(AppConfig(
    id="notekit",
    display_name="Notekit",
    origins=("http://localhost:3000",),
    callback_urls=("http://localhost:3000/v2/bootstrap.html",),
    client_config={"vapid_public_key": "..."},
))
```

`id` 是 API、token 和数据空间使用的稳定标识；`display_name` 是登录页和通知标题使用的可读名称。

callback 必须精确匹配 allowlist，而且它的 origin 也必须存在于 `origins`。Engine 不接受客户端临时指定任意跳转地址。

## 直接登录

```http
POST /api/v1/auth/login
Content-Type: application/json

{
  "app_id": "notekit",
  "username": "alice",
  "password": "...",
  "device_name": "notekit-vite"
}
```

## SSO callback 流程

1. App 生成随机 `state`，保存在 `sessionStorage`。
2. 跳转到：

   ```text
   http://localhost:4532/auth/sso?app_id=notekit&callback_url=http%3A%2F%2Flocalhost%3A3000%2Fv2%2Fbootstrap.html&state=<state>
   ```

3. Engine 展示统一登录页。已有有效 SSO session 时直接跳过表单。
4. Engine 只把两分钟有效、单次使用的 code 和原 state 放入 callback URL；长期 token 不进入 URL。
5. callback 页面先比较 state，再调用：

   ```http
   POST /api/v1/auth/exchange
   Content-Type: application/json

   {
     "app_id": "notekit",
     "callback_url": "http://localhost:3000/v2/bootstrap.html",
     "code": "nec_...",
     "device_name": "notekit-vite"
   }
   ```

6. exchange 成功后把完整返回值写入 localStorage，并用 `location.replace('/v2/')` 进入 NoteKit，callback URL 不进入浏览历史。

直接登录与 exchange 的响应结构一致：

```json
{
  "access_token": "ne_...",
  "token_type": "Bearer",
  "expires_at": 1780000000,
  "bootstrap": {
    "version": 1,
    "generated_at": 1770000000,
    "engine": {
      "api_base_url": "http://localhost:4532",
      "sso_login_url": "http://localhost:4532/auth/sso"
    },
    "user": {"id": 1, "username": "alice"},
    "app": {
      "id": "notekit",
      "client_config": {"vapid_public_key": "..."}
    }
  }
}
```

离线启动只读取这一份 localStorage bootstrap，不需要先请求 `/me` 或 VAPID 配置。API 请求使用 `Authorization: Bearer <access_token>`。

## 注销

```http
POST /api/v1/auth/logout
Authorization: Bearer <access_token>
```

客户端无论 revoke 请求是否成功，都应清除本地 token 和 bootstrap。这个接口只注销当前 App token，不清除浏览器的统一 SSO session；所以再次发起 SSO 时可以免输密码。

## 服务端安全边界

- access token 和 authorization code 在数据库中只保存 SHA-256 hash。
- code 与 `app_id + callback_url` 绑定、两分钟过期且只能交换一次。
- 登录表单带 session CSRF token。
- SSO cookie 为 HttpOnly、SameSite=Lax，并使用独立 cookie 名。
- session 签名密钥首次启动时生成在 `data/.sso-secret`，权限为 `0600`；也可以通过 `EngineConfig.sso_secret_key` 显式提供。
- 正式 HTTPS 部署需要设置 `EngineConfig.sso_cookie_secure=True`。
