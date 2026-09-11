# 数据、同步与文件

## Space 权限

| 模式 | 读 | 写 |
| --- | --- | --- |
| `private` | owner | owner |
| `public_read` | 持有 space ID/访问能力者 | owner |
| `public_rw` | 持有 space ID 者 | 持有 space ID 者 |

默认 space 为当前 App、当前用户的私有空间。所有数据按 `app_id + space_id` 隔离。

```ts
const page = await client.spaces.list({accessMode: 'private', limit: 50})
const space = await client.spaces.get(spaceId)
await client.spaces.delete(spaceId) // 仅 owner
```

## Records

Record 标识为 `namespace + collection + key`。服务端为每次写入分配单调递增 `server_seq`；`status: -2` 表示墓碑。

```ts
const page = await client.records.sync({
  cursor: 0,
  spaceId,
  items: [{namespace: 'main', collection: 'item', key: 'a', value: {n: 1}}],
  limit: 800,
})
```

- `saved`：本次写入及其 `server_seq`。
- `changes`：cursor 之后的远端变化，包含墓碑。
- `next_cursor`：下次保存并提交的 cursor。
- `has_more`：为 true 时继续分页。

```ts
await client.records.syncStatus({cursor, spaceId})
await client.records.pullAll({cursor, spaceId})
await client.records.getRecord({spaceId, namespace: 'main', collection: 'item', key: 'a'})
```

SDK只同步服务器最新版本，不决定业务字段冲突。业务层必须决定同一记录如何合并。

## SyncManager

```ts
const sync = client.createSync({
  readCursor: () => loadCursor(),
  writeCursor: value => saveCursor(value),
  applyChanges: changes => writeRemoteChanges(changes),
  acknowledgeWrites: (saved, submitted) => clearConfirmedWrites(saved, submitted),
})

sync.enqueue(record)
await sync.run()
```

pending queue 按 record identity 合并。`run()` 依次落地远端 changes、确认本地写入、保存 cursor；并发调用共享同一次运行。adapter 必须持久化 cursor 和业务数据。

## KV

```ts
import {IndexedDbKvStorage} from '@moengine/sdk'

const kv = await client.openKv({
  collection: 'settings',
  storage: new IndexedDbKvStorage({dbName: 'demo'}),
})
await kv.setItem('theme', {dark: true})
await kv.getItem('theme')
await kv.removeItem('theme')
await kv.keys()
await kv.entries()
await kv.sync()
```

SDK 默认使用内存存储；浏览器离线持久化必须显式提供 IndexedDB 或自定义 `KvStorage`。

匿名 Paste 无需登录：

```ts
const space = await client.createPaste()
const paste = await client.openKv({space})
await paste.setItem('content', 'hello')
```

Paste 是 `public_rw` 且不可枚举，只能按已知 key 点读；`keys()`、`entries()`、`clear()` 等枚举操作会失败。Paste ID 本身是访问能力，不应公开泄漏。

## Files

```ts
const uploaded = await client.files.upload(file, {
  spaceId,
  metadata: {kind: 'attachment'},
  onProgress: ({percent}) => updateProgress(percent),
})
const files = await client.files.list({spaceId, limit: 100})
const blob = await client.files.downloadBlob(uploaded.id)
await client.files.delete(uploaded.id)
```

文件继承所属 Space 的访问控制。服务端按 SHA-256 去重底层对象，并保存文件名、MIME、大小、图片尺寸和可用时间元数据。业务数据只保存稳定 `file.id`，不能保存内部 storage path 或带 token 的 URL。

`downloadWithAccessKey` 和 `downloadLegacyWithAccessKey` 用于已有 capability grant。它们不会创建 grant。浏览器上传使用 XHR 提供真实上传进度；Node 文件上传 transport 当前未实现。
