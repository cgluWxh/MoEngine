# MoEngineSDK

MoEngine 的轻量 TypeScript SDK。HTTP 能力使用标准 Web API，Realtime 能力由 `socket.io-client` 提供，可用于现代浏览器和 Node.js 18+。

## 构建产物

```text
dist/index.js          ESM
dist/index.min.js      压缩 ESM
dist/index.cjs         CommonJS
dist/index.d.ts        TypeScript declarations
dist/moengine.min.js   浏览器 IIFE，暴露全局变量 MoEngine
```

服务端控制台同时提供以下 SDK 地址：

```text
/console/moengine-sdk.js             ESM
/console/moengine-sdk.global.js      全局 IIFE
```

安装依赖后运行：

```bash
npm install
npm run check
```

## 创建客户端

```ts
import { createMoEngineClient } from '@moengine/sdk'

const engine = createMoEngineClient({
  baseUrl: 'http://app.localhost:4532',
  appId: 'notekit',
  accessToken: () => localStorage.getItem('moengine.access-token'),
})
```

Node.js 18+ 使用相同入口。SDK 不在模块加载时访问 `window` 或 `localStorage`，因此可安全地在 Node 中引入。

直接 CDN 引入：

```html
<script src="https://cdn.example/moengine.min.js"></script>
<script>
  const engine = MoEngine.createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
  })
</script>
```

## Auth 与 SSO

```ts
const state = crypto.randomUUID()
location.href = engine.auth.buildSsoLoginUrl(
  `${location.origin}/v2/bootstrap.html`,
  state,
)

const grant = await engine.auth.exchange({
  code,
  callbackUrl: `${location.origin}/v2/bootstrap.html`,
  deviceName: 'notekit-web',
})

engine.setAccessToken(grant.access_token)
console.log(grant.bootstrap.user.id)
```

应用也可以调用 `engine.auth.login()` 直接登录。SDK 不规定 token 的持久化位置，也不读取 NoteKit 当前的 bootstrap localStorage 格式。

`isAuthGrant()` 和 `parseAuthGrant()` 可校验 token 有效期、app id 与 bootstrap 协议版本。`exchangeCode()` 保留为 `exchange()` 的同义方法。

## Records

```ts
const page = await engine.records.sync({
  cursor: 0,
  items: [{
    namespace: 'db-main',
    collection: 'node',
    key: 'node-a',
    value: { ky: 'node-a', updated: 100 },
    status: 0,
  }],
})

const all = await engine.records.pullAll({ cursor: page.next_cursor })
```

`pullAll` 自动按 `has_more` 翻页。游标始终使用 MoEngine 返回的 `server_seq`，不使用业务数据中的 `updated`。

## 同步队列

```ts
let cursor = Number(localStorage.getItem('sync-cursor') ?? 0)

const sync = engine.createSync({
  readCursor: () => cursor,
  writeCursor: (next) => {
    cursor = next
    localStorage.setItem('sync-cursor', String(next))
  },
  applyChanges: async (changes) => {
    await writeAndMergeIntoIndexedDb(changes)
  },
  acknowledgeWrites: async (saved, submitted) => {
    await removeConfirmedLocalTombstones(saved, submitted)
  },
})

sync.enqueue({
  namespace: 'db-main',
  collection: 'node',
  key: item.ky,
  value: item,
  status: item.status,
})

await sync.run()
```

内存 pending queue 按 `namespace + collection + key` 合并。某个版本正在上传时再次 enqueue 同一个 key，新版本不会被旧请求的确认误删。`run()` 同时完成批量 push、分页 pull、远端落地和 cursor 保存；并发调用共享同一次运行。调用顺序为远端 changes 落地、写入确认回调、最后保存 cursor，避免本地落盘失败却提前越过游标。

`diffLatestRecords()` 提供可选的按版本比较工具，但 NoteKit 的 `updated` 冲突选择、29 天 full scan、IndexedDB 写入和内存树刷新仍应留在 NoteKit adapter 中。

### 与旧 Sync2 的对应关系

| 旧代码职责 | MoEngineSDK | 仍留在 NoteKit |
| --- | --- | --- |
| `fetchAllServerData` 的循环分页 | `records.pullAll()` / `SyncManager.run()` | namespace 与 collection 的业务选择 |
| `SyncService.pending` / `pending2` | `MemoryPendingQueue` | 何时触发自动同步及 UI 状态 |
| `SyncService.transfer` | `SyncManager.run()` | NoteKit item 的 normalize 规则 |
| `diffItems` / `list2map` | `diffLatestRecords()` | `updated`、墓碑和 full scan 的具体合并策略 |
| `smartMergeRefresh` | adapter 的 `applyChanges()` | IndexedDB、内存树和编辑器刷新 |

## Actions

```ts
const result = await engine.actions.call<{ id: string }, { text: string }>(
  'note.rpost',
  { text: 'hello' },
)
```

## Files

```ts
const file = await engine.files.upload(browserFile, {
  onProgress: ({ percent }) => updateProgress(percent),
})

const blob = await engine.files.downloadBlob(file.id)
const page = await engine.files.list({ limit: 100 })
await engine.files.delete(file.id)
```

浏览器上传使用原生 `XMLHttpRequest` 提供真实的 request-body 进度；其他请求继续使用原生 `fetch`。文件内容下载需要 Bearer token，应用应将稳定的 `file.id` 保存为引用，而不是保存存储路径或 access token URL。

## 当前边界

- 已包含：HTTP、Bearer token、直接登录、SSO callback exchange、records、同步分页、pending queue、files、actions、统一错误。
- 不依赖：Axios、React、Slate、Dexie 或 NoteKit 的 UI/数据库模块。
- 文件上传进度目前面向浏览器环境；Node 文件上传 transport 暂未实现。
- SDK 不自动决定业务冲突。服务端和 SDK 传输的是 record 最新版本，NoteKit adapter 继续用 payload 的 `updated` 做选择。
## Realtime rooms

Applications that enable realtime support can join an app-scoped, in-memory room:

```ts
const room = client.realtime.join('meeting-123')
const unsubscribe = room.on('message', (message) => console.log(message))

room.emit('message', { text: 'hello' })

unsubscribe()
room.leave()
```

Room IDs are isolated by the client's `appId`. Messages are transient and are
not written to MoEngine records or any other database. A successful application
hot reload disconnects connections from the previous loaded generation; the SDK
then reconnects them to the current application version.
