import { readFileSync } from 'node:fs'
import { webcrypto } from 'node:crypto'
import { beforeEach, expect, test, vi } from 'vitest'
import { signChallenge } from './deviceKey'

// 只实现配对用到的 IndexedDB 子集；每个 Map 代表一个 Origin 的存储。
function fakeIDB(data: Map<string, unknown>) {
  const later = (result?: unknown) => {
    const r: Record<string, unknown> = { result }
    setTimeout(() => (r.onsuccess as (() => void) | undefined)?.())
    return r
  }
  const db = {
    close() {},
    transaction() {
      const tx: Record<string, unknown> = {
        objectStore: () => ({
          get: (k: string) => later(data.get(k)),
          put: (v: unknown, k: string) => later(void data.set(k, v)),
        }),
      }
      setTimeout(() => (tx.oncomplete as (() => void) | undefined)?.(), 5)
      return tx
    },
  }
  return { open: () => later(db) }
}
const node = 'a'.repeat(26)
const challenge = `moe-device-v1:${node}:x`
const core = 'https://app.example.org'
let top: Map<string, unknown>
beforeEach(() => {
  top = new Map()
  vi.stubGlobal('indexedDB', fakeIDB(top))
})

test('remembers one key per node and refuses foreign challenges', async () => {
  const first = await signChallenge(node, challenge)
  expect((await signChallenge(node, challenge)).pub).toBe(first.pub)
  await expect(signChallenge(node, 'moe-device-v1:other:x')).rejects.toThrow()
  await expect(signChallenge(node, undefined)).rejects.toThrow()
})

// 运行真实的 pair.html 脚本，返回它提交给 Lite 的公钥。
async function connect(iframe: Map<string, unknown>, sign: boolean) {
  const html = readFileSync(
    new URL('../../../core/internal/lite/pair.html', import.meta.url),
    'utf8',
  )
  const script = html
    .match(/<script[^>]*>([\s\S]*)<\/script>/)![1]
    .replace('CONFIG', JSON.stringify([core, node]))
  const listeners = new Set<(e: unknown) => void>()
  const emit = (data: unknown) =>
    [...listeners].forEach((fn) => fn({ source: parent, origin: core, data }))
  const parent = {
    postMessage(m: { type: string; challenge?: string; key?: CryptoKeyPair }) {
      if (m.type === 'moe.challenge')
        setTimeout(() => emit({ type: 'moe.ticket', node, ticket: 't', sign }))
      if (m.type === 'moe.sign')
        void signChallenge(node, m.challenge, m.key).then((p) =>
          emit({ type: 'moe.signed', node, ...p }),
        )
    },
  }
  return new Promise<string>((done) => {
    let pub = ''
    const fetch = async (url: string, init: { body: string }) => {
      const q = JSON.parse(init.body)
      if (url === '/connect/challenge') return { ok: true, json: async () => ({ challenge }) }
      const raw = Buffer.from(q.pub, 'base64')
      const key = await webcrypto.subtle.importKey(
        'raw',
        raw,
        { name: 'ECDSA', namedCurve: 'P-256' },
        false,
        ['verify'],
      )
      const valid = await webcrypto.subtle.verify(
        { name: 'ECDSA', hash: 'SHA-256' },
        key,
        Buffer.from(q.signature, 'base64'),
        new TextEncoder().encode(q.challenge),
      )
      expect(valid).toBe(true)
      pub = q.pub
      return { ok: true, json: async () => ({ ok: true }) }
    }
    new Function(
      ...['parent', 'window', 'document', 'location', 'indexedDB', 'fetch'],
      ...['addEventListener', 'removeEventListener', script],
    )(
      parent,
      {},
      { getElementById: () => ({}) },
      { replace: () => done(pub) },
      fakeIDB(iframe),
      fetch,
      (_: string, fn: (e: unknown) => void) => listeners.add(fn),
      (_: string, fn: (e: unknown) => void) => listeners.delete(fn),
    )
  })
}

test('keeps the device when iframe storage is lost', async () => {
  const pub = await connect(new Map(), true)
  expect(await connect(new Map(), true)).toBe(pub)
})

test('carries over a key paired inside the iframe', async () => {
  const iframe = new Map<string, unknown>()
  const pub = await connect(iframe, false) // 旧版 Core 不代签
  expect(top.size).toBe(0)
  expect(await connect(iframe, true)).toBe(pub)
  expect(await connect(new Map(), true)).toBe(pub)
})
