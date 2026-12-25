import { afterEach, expect, test, vi } from 'vitest'
import { api } from './client'

afterEach(() => vi.unstubAllGlobals())
const answer = (body: BodyInit, status = 200) =>
  vi.stubGlobal('fetch', async () => new Response(body, { status }))

test('a read that breaks off is an error, never empty data', async () => {
  const broken = () =>
    new ReadableStream({
      start(c) {
        c.enqueue(new TextEncoder().encode('[{"id":'))
        c.error(new TypeError('Load failed'))
      },
    })
  answer(broken())
  await expect(api('GET', '/x')).rejects.toThrow('没有收到完整的数据')
  answer('<!doctype html>')
  await expect(api('GET', '/x')).rejects.toThrow('没有收到完整的数据')
  answer('[]')
  expect(await api('GET', '/x')).toEqual([])
  answer('')
  expect(await api('POST', '/x')).toEqual({})
  answer('bad gateway', 502)
  await expect(api('GET', '/x')).rejects.toMatchObject({ status: 502 })
})
