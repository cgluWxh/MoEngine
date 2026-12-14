# moe-core

MoEngine v2 的核心进程，设计见 `../plans/2026-12-14-moe-v2.md`。已完成第 0–2 步：

- 按 Host 分发：平台域名（登录、SSO、控制台）；App 域名（静态文件、后端进程、`/auth/*`）。
- 管理 App 进程：随 core 启动和停止，崩溃自动重启，日志写入 `data/logs/<id>.log`。端口存在 `data/core.sqlite`，默认从 20000–20999 分配，可在控制台修改。
- 存储：App 域名上的 `/_moe/v1` KV 和 Files，浏览器客户端 `/_moe/client.js`。
- 账号：浏览器会话 cookie（每个域名各一个，App 会话靠静默跳转建立）和 SSO 换 token（跨域、原生 App、用户脚本）两种方式；访问模式 public / login / private 加成员。

## 构建和运行

```bash
cd core
go build -o bin/moe-core ./cmd/moe-core
printf '%s\n' "$PASSWORD" | bin/moe-core --root .. user add <name> --admin   # 第一次：建管理员
bin/moe-core --root ..
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `--root` | 当前目录 | 包含 `apps/`、`data/`、`config.json` |
| `--listen` | `127.0.0.1:4532` | HTTP 入口，前面由反向代理提供 TLS 并保留原始 Host |
| `--public-origin` / `--app-suffix` | 读 `config.json` | 平台地址、裸 hostname 的后缀 |
| `--app-ports` | `20000-20999` | 自动分配端口的范围 |

子命令：`user add <name> [--admin]`（从标准输入读密码）、`user admin <name> [--off]`、`account-code`（一次性注册 / 改密链接）。

从旧引擎迁移（只在新的 `data/core.sqlite` 上执行一次）：

```bash
bin/moe-core --root .. migrate-users ../data/engine.db        # 全部用户，保留 ID；管理员取 config.json 的 admin_user_ids
bin/moe-core --root .. migrate-kv ../data/engine.db gugu gptweb  # 旧 records 里的 kv 记录
```

控制台：`<平台地址>/console/`。

## 登录

- 会话 cookie 只属于当前域名。App 域名第一次访问时 `/auth/login` 静默跳到平台 `/auth/sso` 再回到 `/auth/callback`，已在平台登录时不需要输入密码。本地 `*.localhost` 和线上逻辑完全一样。
- App 会话挂在平台会话下面；在任何 App 或平台退出 = 退出全部。
- 转发给 App 前删除会话 cookie 和平台 token；App 只能看到 `X-Moe-User-Id`、`X-Moe-User-Name`（percent-encode）、`X-Moe-Role`（owner / member / user / guest）、`X-Moe-Timezone`、`X-Moe-Request-Id`、`X-Moe-Trigger`。
- 带会话 cookie 的写请求，`Origin` 必须等于当前站点，App 不用处理 CSRF token。
- App 域名上：`GET /auth/me`、`GET /auth/login?return_to=/path`、`GET /auth/callback`（登录流程内部使用）、`POST /auth/logout`。需要登录时，页面请求 302 到 `/auth/login`，其他请求返回 401 和 `login_url`。
- SSO：`/auth/sso?app_id=&callback_url=&state=` → 回调带 `code` → `POST /api/v1/auth/exchange {app_id, code, callback_url, device_name}` 换 `mot_` token。回调地址必须写在 `moe.yaml` 的 `callbacks` 里；平台为每个 App 提供中继回调 `<平台>/auth/sso-callback?app=<id>`，只把授权码 postMessage 给该 App 的域名和 `origins`。
- 从旧引擎迁移来的密码：SHA-256 哈希迁移时套了一层 scrypt（`scrypt-legacy$`），登录成功后改存普通 scrypt；明文密码迁移时直接转成 scrypt。

## KV、Files 和浏览器客户端

两个作用域：`user`（当前用户私有，需要登录）和 `app`（App 共享）。`app` 作用域里，能访问 App 的人都能按 key 读、按 ID 下载，所以随机 key 或文件 ID 可以当分享链接；只有 owner 和成员能列举；写入和删除由 `moe.yaml` 的 `kv.app_write` 决定（`members` 默认 / `login` / `anyone`）。

| 请求 | 说明 |
|---|---|
| `GET/PUT/DELETE /_moe/v1/kv/{user,app}/<key>` | 值是任意 JSON，≤ 1 MiB；key 可以含 `/`。`If-Match: <version>` 条件写，`If-None-Match: *` 只在不存在时写，冲突返回 412 |
| `GET /_moe/v1/kv/{user,app}?prefix=&cursor=&limit=&values=1` | 按 key 排序分页 |
| `POST /_moe/v1/files?scope=&name=` | 请求体是文件内容，或 multipart 的 `file` 字段；默认上限 200 MiB |
| `GET /_moe/v1/files/<id>[?download=1 \| ?meta=1]`、`DELETE` | 支持 Range；HTML、SVG 等一律作为附件下载 |
| `GET /_moe/v1/files?scope=&cursor=&limit=` | 按上传时间倒序 |

文件内容存在 `data/files/<app>/`（按 SHA-256 去重），不在 App 的 `DATA_DIR` 里。

客户端不需要登录就能下载，App 域名和平台域名上都有：`/_moe/client.mjs`（ES 模块）、`/_moe/client.js`（脚本，全局变量 `Moe`）。

```js
import { createClient } from '/_moe/client.mjs';
const moe = createClient();                 // 同源：用登录 cookie
const user = await moe.ensureLogin();       // 未登录时跳去登录，回来后继续；{ redirect: false } 只检查
await moe.me();                             // { user, role }
const kv = moe.kv('user');
await kv.set('draft', { text: 'hi' });
await kv.get('draft');                      // 不存在时返回 undefined
const f = await moe.files.upload(file, { onProgress: (p) => console.log(p.percent) });
img.src = moe.files.url(f.id);
```

跨域（用户脚本）：写法相同，`ensureLogin()` 改为弹窗换 token 并存进 localStorage（失效时自动清掉）：

```js
const moe = Moe.createClient({
  baseUrl: 'https://<app>.831.moe',
  sso: { platformOrigin: 'https://app.831.moe', appId: '<app>' },   // 可加 storage: { get, set, remove }
  fetch: Moe.gmFetch(GM_xmlhttpRequest),                            // 页面 CSP 挡住请求时
});
await moe.ensureLogin();   // 弹窗需要由点击触发
```

## App 目录

```
apps/<id>/current/moe.yaml     目录名必须等于 name
data/apps/<id>/                DATA_DIR，部署不会动它
data/logs/<id>.log             进程输出
```

App 后端必须监听 `127.0.0.1:$PORT`。进程拿到的环境变量只有 `PATH`、`HOME`、`LANG` 等少数系统变量，加上 `PORT`、`DATA_DIR`、`MOE_APP_ID`、`MOE_APP_URL`。

## 测试

```bash
go test ./...
```

supervisor 和 gateway 的测试会用 `python3 -m http.server` 起真实进程。
