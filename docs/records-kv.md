# Records 同步与 KV 数据库

MoEngine 用一套 local-first 的增量同步协议承载通用结构化数据。上层暴露两个 API：底层 `RecordsApi`（namespace/collection/key 三维模型）和面向 KV 的 `KvStore`（localStorage-like）。

## 数据模型

- **space**：数据隔离与访问控制单元。`access_mode` 决定读/写权限：
  - `private`：仅 owner 读写
  - `public_read`：任何持有 space id 者可读，仅 owner 可写
  - `public_rw`：任何持有 space id 者读写（匿名 paste 用此模式）
- **record**：`(namespace, collection, key) -> JSON value`，附带 `status`（`0` 正常 / `-2` 墓碑）、单调递增 `server_seq`。
- **枚举门禁**：metadata 里 `_moengine_enumerable`（默认 `true`）。为 `false` 的 space（匿名 paste）只能按 key 点读，不能通过 sync/枚举接口列出 key。

## 底层 Records 同步（`RecordsApi`）

适合需要自管本地存储、多 collection 的客户端（如 Notekit 的 `db-main/node`）。

```ts
const client = createMoEngineClient({ baseUrl, appId, accessToken })

// 增量同步：上传 items，同时拉取 cursor 之后的远端变化
const page = await client.records.sync({
  cursor: 0,                       // 上次的 next_cursor
  spaceId: 'user:123',             // 省略则用当前用户默认私有 space
  read: true,                      // false = 只写不拉（paste 写路径）
  items: [{ namespace: 'kv', collection: 'main', key: 'a', value: { n: 1 } }],
  limit: 800,
})
page.saved        // 本次落库的记录 { namespace, collection, key, server_seq }
page.changes      // 远端变化（含墓碑 status: -2，需删本地）
page.next_cursor  // 下一次请求的 cursor
page.has_more     // 还有更多，继续拉

// 查询是否有新变化（不传数据，省流量）
const { need_sync } = await client.records.syncStatus({ cursor })

// 一次性拉全量（会翻页直到 has_more=false）
const { changes, nextCursor } = await client.records.pullAll({ cursor: 0 })

// 按 key 点读（非枚举 space 的唯一读路径，404 返回 null）
const value = await client.records.getRecord({
  spaceId: 'paste:xxx', namespace: 'kv', collection: 'main', key: 'a',
})
```

`SyncManager` 提供本地优先的写队列：应用实现 `SyncAdapter`（`readCursor/writeCursor/applyChanges/acknowledgeWrites`），`setItem` 写本地 + `enqueue`，`run()` 时先传 pending 再拉远端，并用 `server_seq` 过滤自己的回显。

## KV 数据库（`KvStore`）

面向"一个 space 一个 localStorage"的场景，封装了 `SyncManager` + 可插拔存储（内存 / IndexedDB，也可接 localforage）。

```ts
// 用户私有 space：可枚举，local-first 自动同步
const kv = await client.openKv({ collection: 'settings' })
await kv.setItem('theme', { dark: true })
const theme = await kv.getItem('theme')          // { dark: true }
const all = await kv.entries()                   // 该 space 全部 [key, value]
const keys = await kv.keys()
await kv.removeItem('theme')
await kv.clear()

// 匿名 paste：服务器随机分配不可猜的 id，拿到 id 即可读写
const paste = await client.createPaste()         // 无需登录
await paste.setItem('content', 'hello')
const v = await paste.getItem('content')         // 点读
paste.keys()                                     // 抛 NotEnumerableError
```

- `openKv({ spaceId })` 会先拉取 space 信息决定读路径与可写性；`setItem` 对 `public_read` 空间抛 `ReadOnlySpaceError`。
- 可枚举 space：`setItem` 乐观写本地并入队，后台自动同步；离线可用，恢复后以 `server_seq` 合并（后到者胜）。
- 非枚举 paste：`setItem` 以 `read:false` 直传、`getItem` 走点读接口，无法枚举 key（防止 paste 变目录）。
- 存储层插拔：`MemoryKvStorage`（node/测试）、`IndexedDbKvStorage({ dbName })`（浏览器持久化）。SDK 默认内存，真实应用请传入 IndexedDB。

## 权限对照

| space | 模式 | 枚举 | 点读 | 写 |
|---|---|---|---|---|
| 用户默认空间 `user:<id>` | private | owner 可 | owner 可 | owner |
| 分享 | public_read | 有 id 者可 | 有 id 者可 | 仅 owner |
| paste | public_rw + 非枚举 | 禁止 | 有 id 者可 | 有 id 者可 |
