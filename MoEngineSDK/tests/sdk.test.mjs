import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import test from 'node:test'
import vm from 'node:vm'

import {
  MoEngineError,
  createGmFetch,
  createMoEngineClient,
  diffLatestRecords,
  isAuthGrant,
  NotEnumerableError,
  ReadOnlySpaceError,
} from '../dist/index.js'

const jsonResponse = (value, status = 200) =>
  new Response(JSON.stringify(value), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

test('records.sync uses fetch, bearer auth, and the versioned app route', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example/',
    appId: 'notes app',
    accessToken: async () => 'token-1',
    fetch: async (url, init) => {
      calls.push({ url: String(url), init })
      return jsonResponse({
        saved: [],
        changes: [],
        next_cursor: 7,
        has_more: false,
        server_time: 100,
      })
    },
  })

  const page = await client.records.sync({ cursor: 7, spaceId: 'public:demo' })

  assert.equal(page.next_cursor, 7)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, 'https://engine.example/api/v1/apps/notes%20app/sync')
  assert.equal(new Headers(calls[0].init.headers).get('Authorization'), 'Bearer token-1')
  assert.deepEqual(JSON.parse(calls[0].init.body), {
    cursor: 7,
    space_id: 'public:demo',
    items: [],
  })
})

test('realtime validates room ids before opening a socket', () => {
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
  })

  assert.throws(() => client.realtime.join('room with spaces'), /roomId/)
})

test('records.syncStatus checks a cursor without transferring records', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: async (url, init) => {
      calls.push({ url: String(url), init })
      return jsonResponse({ need_sync: true, server_time: 101 })
    },
  })

  const status = await client.records.syncStatus({ cursor: 7 })

  assert.equal(status.need_sync, true)
  assert.equal(calls[0].url, 'https://engine.example/api/v1/apps/notekit/sync/status')
  assert.deepEqual(JSON.parse(calls[0].init.body), {
    cursor: 7,
  })
})

test('files can use a share id as an anonymous capability', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    accessToken: 'private-token',
    fetch: async (url, init) => {
      calls.push({ url: String(url), init })
      return new Response('file bytes')
    },
  })

  await client.files.downloadWithAccessKey('mf_one', { accessKey: '1-root' })

  assert.equal(
    calls[0].url,
    'https://engine.example/api/v1/apps/notekit/files/mf_one/content?access_key=1-root',
  )
  assert.equal(new Headers(calls[0].init.headers).has('Authorization'), false)
})

test('spaces list and delete use authenticated app-scoped routes', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    accessToken: 'token',
    fetch: async (url, init = {}) => {
      calls.push({ url: String(url), init })
      if (init.method === 'DELETE') return new Response(null, { status: 204 })
      return jsonResponse({ spaces: [], next_cursor: null, has_more: false })
    },
  })

  await client.spaces.list({ accessMode: 'public_read', kind: 'share', query: 'daily note', limit: 20 })
  await client.spaces.delete('share:1-root')

  assert.equal(
    calls[0].url,
    'https://engine.example/api/v1/apps/notekit/spaces?access_mode=public_read&kind=share&query=daily+note&limit=20',
  )
  assert.equal(calls[1].url, 'https://engine.example/api/v1/apps/notekit/spaces/share%3A1-root')
  assert.equal(calls[1].init.method, 'DELETE')
  assert.equal(new Headers(calls[1].init.headers).get('Authorization'), 'Bearer token')
})

test('fetch implementation is invoked without HttpClient as its receiver', async () => {
  let receiver
  const detachedFetch = function () {
    // eslint-disable-next-line @typescript-eslint/no-this-alias
    receiver = this
    return Promise.resolve(
      jsonResponse({
        saved: [],
        changes: [],
        next_cursor: 0,
        has_more: false,
        server_time: 100,
      })
    )
  }
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: detachedFetch,
  })

  await client.records.sync({ cursor: 0 })

  assert.equal(receiver, undefined)
})

test('auth supports direct login, SSO URL creation, and callback exchange', async () => {
  const requests = []
  const grant = {
    access_token: 'ne_token',
    token_type: 'Bearer',
    expires_at: 999,
    bootstrap: {
      version: 1,
      generated_at: 10,
      engine: {
        api_base_url: 'https://engine.example',
        sso_login_url: 'https://engine.example/auth/sso',
      },
      user: { id: 42, username: 'alice' },
      app: { id: 'notekit', client_config: { vapid_public_key: 'key' } },
    },
  }
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: async (url, init) => {
      requests.push({ url: String(url), body: JSON.parse(init.body) })
      return jsonResponse(grant)
    },
  })

  const loginUrl = new URL(
    client.auth.buildSsoLoginUrl('https://notes.example/bootstrap.html', 'state value')
  )
  assert.equal(loginUrl.pathname, '/auth/sso')
  assert.equal(loginUrl.searchParams.get('app_id'), 'notekit')
  assert.equal(loginUrl.searchParams.get('state'), 'state value')

  const result = await client.auth.exchangeCode({
    code: 'one-time-code',
    callbackUrl: 'https://notes.example/bootstrap.html',
  })
  assert.equal(result.bootstrap.user.id, 42)
  assert.equal(requests[0].url, 'https://engine.example/api/v1/auth/exchange')
  assert.equal(requests[0].body.app_id, 'notekit')
  assert.equal(isAuthGrant(result, { appId: 'notekit', now: 100 }), true)
  assert.equal(isAuthGrant(result, { appId: 'another-app', now: 100 }), false)
  assert.equal(
    isAuthGrant(result, { appId: 'notekit', bootstrapVersion: 2, now: 100 }),
    false
  )
})

test('HTTP failures use one consistent typed error', async () => {
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: async () => jsonResponse({ error: 'forbidden', message: 'No access' }, 403),
  })

  await assert.rejects(
    client.records.sync({ cursor: 0 }),
    (error) =>
      error instanceof MoEngineError &&
      error.kind === 'http' &&
      error.status === 403 &&
      error.code === 'forbidden'
  )
})

test('notifications and jobs use the current app and typed request shapes', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notes',
    accessToken: 'token',
    fetch: async (url, init = {}) => {
      calls.push({ url: String(url), init })
      if (String(url).endsWith('/notifications')) {
        return jsonResponse({ notification: { id: 'n1', deliveries: [] } }, 201)
      }
      return jsonResponse({ job: { id: 'j1', enabled: true } }, 201)
    },
  })

  await client.notifications.send({ title: 'Title', body: 'Body', data: { url: '/note' } })
  await client.jobs.scheduleNotification(
    { title: 'Later', body: 'Body' },
    { type: 'once', runAt: 1234 }
  )

  assert.equal(calls[0].url, 'https://engine.example/api/v1/apps/notes/notifications')
  assert.deepEqual(JSON.parse(calls[0].init.body), {
    title: 'Title', body: 'Body', data: { url: '/note' },
  })
  assert.equal(calls[1].url, 'https://engine.example/api/v1/apps/notes/jobs')
  assert.deepEqual(JSON.parse(calls[1].init.body), {
    handler_name: 'notification.send',
    schedule_type: 'once',
    schedule: { run_at: 1234 },
    payload: { title: 'Later', body: 'Body' },
  })
})

test('notification delivery settings use user-level whole-source routes', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'moengine-console',
    accessToken: 'token',
    fetch: async (url, init = {}) => {
      calls.push({ url: String(url), init })
      if (init.method === 'DELETE') return new Response(null, { status: 204 })
      if (init.method === 'PUT') {
        return jsonResponse({ source: { app_id: 'external', endpoints: { me_one: false } } })
      }
      return jsonResponse({ endpoints: [], sources: [] })
    },
  })

  await client.notifications.listDeliverySettings()
  await client.notifications.replaceDeliveryPreferences('external', { me_one: false })
  await client.notifications.deleteDeliveryPreferences('external')

  assert.equal(calls[0].url, 'https://engine.example/api/v1/notification-delivery-settings')
  assert.equal(calls[1].init.method, 'PUT')
  assert.deepEqual(JSON.parse(calls[1].init.body), {
    app_id: 'external', endpoints: { me_one: false },
  })
  assert.equal(calls[2].init.method, 'DELETE')
  assert.deepEqual(JSON.parse(calls[2].init.body), { app_id: 'external' })
})

test('settings and ilink use typed request shapes', async () => {
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'moengine-console',
    accessToken: 'token',
    fetch: async (url, init = {}) => {
      calls.push({ url: String(url), init })
      if (String(url).endsWith('/ilink/qr')) {
        return jsonResponse({
          qrcode: 'qr-1',
          qrcode_img_content: 'https://wx.example/scan',
          base_url: 'https://ilinkai.weixin.qq.com',
        })
      }
      if (String(url).includes('/ilink/qr/')) {
        return jsonResponse({
          status: 'confirmed',
          bot_token: 'tok',
          ilink_bot_id: 'acct-1',
          ilink_user_id: 'user-1',
          base_url: 'https://ilinkai.weixin.qq.com',
        })
      }
      if (String(url).endsWith('/user/settings') && init.method === 'PUT') {
        return jsonResponse({ settings: { timezone: 'Asia/Shanghai' } })
      }
      if (String(url).endsWith('/ilink/bind')) {
        return jsonResponse({ endpoint: { id: 'e1', channel: 'ilink' } }, 201)
      }
      if (String(url).includes('/telegram/botinfo')) {
        return jsonResponse({ id: 100, username: 'testbot' })
      }
      if (String(url).endsWith('/telegram/bind')) {
        return jsonResponse({ code: '123456', expires_in: 900, username: 'testbot' }, 201)
      }
      return jsonResponse({ settings: { timezone: 'UTC' } })
    },
  })

  const settings = await client.settings.get()
  assert.deepEqual(settings, { timezone: 'UTC' })

  const updated = await client.settings.set({ timezone: 'Asia/Shanghai' })
  assert.deepEqual(updated, { timezone: 'Asia/Shanghai' })
  assert.equal(
    calls.find((call) => call.url.endsWith('/user/settings') && call.init.method === 'PUT').url,
    'https://engine.example/api/v1/user/settings'
  )

  const qr = await client.ilink.getQr()
  assert.equal(qr.qrcode, 'qr-1')
  assert.equal(
    calls[calls.length - 1].url,
    'https://engine.example/api/v1/apps/moengine-console/ilink/qr'
  )

  const status = await client.ilink.pollQr('qr-1')
  assert.equal(status.status, 'confirmed')
  assert.equal(
    calls[calls.length - 1].url,
    'https://engine.example/api/v1/apps/moengine-console/ilink/qr/qr-1/status'
  )

  await client.ilink.bind({
    botToken: 'tok',
    ilinkBotId: 'acct-1',
    ilinkUserId: 'user-1',
    baseUrl: 'https://ilinkai.weixin.qq.com',
  })
  const bindCall = calls[calls.length - 1]
  assert.equal(bindCall.url, 'https://engine.example/api/v1/apps/moengine-console/ilink/bind')
  assert.deepEqual(JSON.parse(bindCall.init.body), {
    bot_token: 'tok',
    ilink_bot_id: 'acct-1',
    ilink_user_id: 'user-1',
    base_url: 'https://ilinkai.weixin.qq.com',
  })

  const info = await client.telegram.getBotInfo('tok')
  assert.equal(info.username, 'testbot')
  assert.equal(
    calls[calls.length - 1].url,
    'https://engine.example/api/v1/apps/moengine-console/telegram/botinfo?token=tok'
  )

  const bindResult = await client.telegram.bind({ botToken: 'tok', deviceName: 'My bot' })
  assert.equal(bindResult.code, '123456')
  const telegramBindCall = calls[calls.length - 1]
  assert.equal(telegramBindCall.url, 'https://engine.example/api/v1/apps/moengine-console/telegram/bind')
  assert.deepEqual(JSON.parse(telegramBindCall.init.body), {
    bot_token: 'tok',
    device_name: 'My bot',
  })
})

test('records.pullAll follows has_more with each page cursor', async () => {
  const requestedCursors = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: async (_url, init) => {
      const { cursor } = JSON.parse(init.body)
      requestedCursors.push(cursor)
      const next = cursor + 1
      return jsonResponse({
        saved: [],
        changes: [
          {
            namespace: 'db-main',
            collection: 'node',
            key: `item-${next}`,
            value: { updated: next },
            status: 0,
            server_seq: next,
            synced_at: 100,
          },
        ],
        next_cursor: next,
        has_more: next < 2,
        server_time: 100,
      })
    },
  })

  const result = await client.records.pullAll({ cursor: 0 })

  assert.deepEqual(requestedCursors, [0, 1])
  assert.deepEqual(result.changes.map((change) => change.key), ['item-1', 'item-2'])
  assert.equal(result.nextCursor, 2)
  assert.equal(result.pages, 2)
})

test('sync manager paginates and does not drop a newer pending value', async () => {
  const uploadedValues = []
  const appliedValues = []
  let cursor = 0
  let requestCount = 0
  let manager

  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    accessToken: 'token',
    fetch: async (_url, init) => {
      requestCount += 1
      const request = JSON.parse(init.body)
      const item = request.items[0]
      uploadedValues.push(item.value.updated)
      if (requestCount === 1) {
        manager.enqueue({ ...item, value: { ky: 'a', updated: 2 } })
      }
      return jsonResponse({
        saved: [{ ...item, value: undefined, server_seq: requestCount }],
        changes: [
          {
            ...item,
            value: { ky: 'a', updated: requestCount },
            status: 0,
            server_seq: requestCount,
            synced_at: 100 + requestCount,
          },
        ],
        next_cursor: requestCount,
        has_more: false,
        server_time: 100 + requestCount,
      })
    },
  })

  manager = client.createSync({
    readCursor: () => cursor,
    writeCursor: (value) => {
      cursor = value
    },
    applyChanges: (changes) => {
      appliedValues.push(...changes.map((change) => change.value.updated))
    },
  })
  manager.enqueue({
    namespace: 'db-main',
    collection: 'node',
    key: 'a',
    value: { ky: 'a', updated: 1 },
  })

  const result = await manager.run()

  assert.deepEqual(uploadedValues, [1, 2])
  assert.deepEqual(appliedValues, [])
  assert.equal(result.uploaded, 2)
  assert.equal(result.downloaded, 0)
  assert.equal(result.pending, 0)
  assert.equal(result.cursor, 2)
})

test('sync manager filters only exact self-write echoes', async () => {
  const appliedKeys = []
  let cursor = 0
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: async (_url, init) => {
      const request = JSON.parse(init.body)
      const own = request.items[0]
      return jsonResponse({
        saved: [{ ...own, value: undefined, server_seq: 7 }],
        changes: [
          {
            ...own,
            status: 0,
            server_seq: 7,
            synced_at: 100,
          },
          {
            namespace: 'db-main',
            collection: 'node',
            key: 'remote',
            value: { ky: 'remote', updated: 2 },
            status: 0,
            server_seq: 8,
            synced_at: 101,
          },
        ],
        next_cursor: 8,
        has_more: false,
        server_time: 101,
      })
    },
  })
  const manager = client.createSync({
    readCursor: () => cursor,
    writeCursor: (value) => {
      cursor = value
    },
    applyChanges: (changes) => {
      appliedKeys.push(...changes.map((change) => change.key))
    },
  })
  manager.enqueue({
    namespace: 'db-main',
    collection: 'node',
    key: 'own',
    value: { ky: 'own', updated: 1 },
  })

  const result = await manager.run()

  assert.deepEqual(appliedKeys, ['remote'])
  assert.equal(result.uploaded, 1)
  assert.equal(result.downloaded, 1)
  assert.equal(result.cursor, 8)
})

test('sync manager filters a self-write echo returned on a later page', async () => {
  const appliedKeys = []
  let requestCount = 0
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'notekit',
    fetch: async (_url, init) => {
      requestCount += 1
      const request = JSON.parse(init.body)
      if (requestCount === 1) {
        const own = request.items[0]
        return jsonResponse({
          saved: [{ ...own, value: undefined, server_seq: 2 }],
          changes: [
            {
              namespace: 'db-main',
              collection: 'node',
              key: 'remote',
              value: { ky: 'remote', updated: 1 },
              status: 0,
              server_seq: 1,
              synced_at: 100,
            },
          ],
          next_cursor: 1,
          has_more: true,
          server_time: 100,
        })
      }
      return jsonResponse({
        saved: [],
        changes: [
          {
            namespace: 'db-main',
            collection: 'node',
            key: 'own',
            value: { ky: 'own', updated: 2 },
            status: 0,
            server_seq: 2,
            synced_at: 101,
          },
        ],
        next_cursor: 2,
        has_more: false,
        server_time: 101,
      })
    },
  })
  let cursor = 0
  const manager = client.createSync({
    readCursor: () => cursor,
    writeCursor: (value) => {
      cursor = value
    },
    applyChanges: (changes) => {
      appliedKeys.push(...changes.map((change) => change.key))
    },
  })
  manager.enqueue({
    namespace: 'db-main',
    collection: 'node',
    key: 'own',
    value: { ky: 'own', updated: 2 },
  })

  const result = await manager.run()

  assert.deepEqual(appliedKeys, ['remote'])
  assert.equal(result.uploaded, 1)
  assert.equal(result.downloaded, 1)
  assert.equal(result.cursor, 2)
})

test('diffLatestRecords keeps merge policy outside transport code', () => {
  const local = [
    { id: 'a', updated: 2, status: 0 },
    { id: 'local', updated: 1, status: 0 },
  ]
  const remote = [
    { id: 'a', updated: 3, status: 0 },
    { id: 'deleted', updated: 4, status: -2 },
  ]
  const diff = diffLatestRecords(local, remote, {
    identity: (item) => item.id,
    updatedAt: (item) => item.updated,
    acceptRemoteOnly: (item) => item.status !== -2,
  })

  assert.equal(diff.toLocal.get('a').updated, 3)
  assert.equal(diff.toLocal.has('deleted'), false)
  assert.equal(diff.toRemote.get('local').updated, 1)
})

test('KvStore over the default user space reads and writes like async localStorage', async () => {
  const seq = { current: 0 }
  const calls = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example/',
    appId: 'notekit',
    accessToken: async () => 'token-1',
    fetch: async (url, init) => {
      calls.push({ url: String(url), init })
      const body = JSON.parse(init.body)
      const saved = (body.items ?? []).map((item) => ({
        namespace: item.namespace,
        collection: item.collection,
        key: item.key,
        server_seq: ++seq.current,
      }))
      return jsonResponse({
        saved,
        changes: [],
        next_cursor: seq.current,
        has_more: false,
        server_time: 100,
      })
    },
  })

  const kv = await client.openKv()
  assert.equal(kv.isEnumerable, true)
  await kv.setItem('theme', { dark: true })
  assert.deepEqual(await kv.getItem('theme'), { dark: true })
  assert.deepEqual(await kv.entries(), [['theme', { dark: true }]])
  assert.deepEqual(await kv.keys(), ['theme'])
  assert.equal(await kv.size(), 1)
  await kv.removeItem('theme')
  assert.equal(await kv.getItem('theme'), null)
  assert.deepEqual(await kv.entries(), [])
})

test('paste spaces write through and read by key without enumeration', async () => {
  const pasteSpace = {
    id: 'paste:abc',
    owner_user_id: null,
    access_mode: 'public_rw',
    public_key: 'abc',
    metadata: {},
    enumerable: false,
    record_count: 0,
    file_grant_count: 0,
    created_at: 1,
    updated_at: 1,
  }
  const readFlags = []
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example/',
    appId: 'notekit',
    accessToken: null,
    fetch: async (url, init) => {
      const path = String(url)
      if (path.endsWith('/pastes')) {
        return jsonResponse(pasteSpace)
      }
      if (path.includes('/spaces/')) {
        return jsonResponse(pasteSpace)
      }
      if (path.endsWith('/sync')) {
        const body = JSON.parse(init.body)
        readFlags.push(body.read)
        const saved = (body.items ?? []).map((item, index) => ({
          ...item,
          server_seq: index + 1,
        }))
        return jsonResponse({ saved, changes: [], next_cursor: 1, has_more: false, server_time: 100 })
      }
      if (path.includes('/records/')) {
        const key = decodeURIComponent(path.split('/').pop())
        return jsonResponse({ record: { value: key === 'content' ? 'hello' : null } })
      }
      throw new Error(`Unexpected request: ${path}`)
    },
  })

  const paste = await client.createPaste()
  assert.equal(paste.id, 'paste:abc')
  const kv = await client.openKv({ spaceId: paste.id })
  assert.equal(kv.isEnumerable, false)
  await kv.setItem('content', 'hello')
  assert.equal(await kv.getItem('content'), 'hello')
  assert.deepEqual(readFlags, [false])
  await assert.rejects(() => kv.keys(), NotEnumerableError)
  await assert.rejects(() => kv.entries(), NotEnumerableError)
})

test('public_read spaces reject writes client-side', async () => {
  const client = createMoEngineClient({
    baseUrl: 'https://engine.example/',
    appId: 'notekit',
    accessToken: async () => 'token-1',
    fetch: async (url, init) => {
      const path = String(url)
      if (path.includes('/spaces/')) {
        return jsonResponse({
          id: 'share:1',
          owner_user_id: 1,
          access_mode: 'public_read',
          public_key: 'x',
          metadata: {},
          enumerable: true,
          record_count: 0,
          file_grant_count: 0,
          created_at: 1,
          updated_at: 1,
        })
      }
      if (path.endsWith('/sync')) {
        const body = JSON.parse(init.body)
        const saved = (body.items ?? []).map((item, index) => ({
          ...item,
          server_seq: index + 1,
        }))
        return jsonResponse({ saved, changes: [], next_cursor: 1, has_more: false, server_time: 100 })
      }
      throw new Error(`Unexpected request: ${path}`)
    },
  })

  const kv = await client.openKv({ spaceId: 'share:1' })
  await assert.rejects(() => kv.setItem('a', 1), ReadOnlySpaceError)
  assert.equal(await kv.getItem('a'), null)
})

test('createGmFetch adapts GM_xmlhttpRequest for network requests', async () => {
  const calls = []
  const gmXmlHttpRequest = (details) => {
    calls.push(details)
    queueMicrotask(() => {
      details.onload?.({
        status: 200,
        statusText: 'OK',
        responseHeaders: 'content-type: application/json\r\nx-test: yes',
        responseText: JSON.stringify({
          saved: [],
          changes: [],
          next_cursor: 1,
          has_more: false,
          server_time: 1,
        }),
        finalUrl: details.url,
      })
    })
    return { abort() {} }
  }

  const client = createMoEngineClient({
    baseUrl: 'https://engine.example',
    appId: 'gptweb',
    accessToken: 'tok',
    fetch: createGmFetch(gmXmlHttpRequest),
  })

  const page = await client.records.sync({ cursor: 0 })
  assert.equal(page.next_cursor, 1)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].url, 'https://engine.example/api/v1/apps/gptweb/sync')
  assert.equal(calls[0].method, 'POST')
  assert.equal(calls[0].headers.authorization, 'Bearer tok')
  assert.equal(JSON.parse(calls[0].data).cursor, 0)
})

test('createGmFetch aborts the GM request when the signal aborts', async () => {
  let aborted = false
  const gmXmlHttpRequest = (details) => ({
    abort() {
      aborted = true
      details.onabort?.()
    },
  })

  const fetchFn = createGmFetch(gmXmlHttpRequest)
  const controller = new AbortController()
  const promise = fetchFn('https://engine.example/x', { signal: controller.signal })
  controller.abort()
  await assert.rejects(promise)
  assert.equal(aborted, true)
})

test('package exposes CommonJS and a browser global bundle', async () => {
  const require = createRequire(import.meta.url)
  const commonJs = require('../dist/index.cjs')
  assert.equal(typeof commonJs.createMoEngineClient, 'function')

  const browserCode = await readFile(new URL('../dist/moengine.min.js', import.meta.url), 'utf8')
  const context = {}
  vm.runInNewContext(browserCode, context)
  assert.equal(typeof context.MoEngine.createMoEngineClient, 'function')
})
