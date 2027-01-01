import { afterEach, expect, test, vi } from 'vitest'
import { handleStorage, openStorage, setAutoCollapse } from './workbenchStorage'

const viewer = '1234567890abcdef12'
const layout = 'moe.workbench.layout.v1:' + viewer
const core = 'https://app.example.com'
function storage() {
  const map = new Map<string, string>()
  return {
    get length() {
      return map.size
    },
    key: (i: number) => [...map.keys()][i],
    getItem: (key: string) => map.get(key) ?? null,
    setItem: (key: string, value: string) => map.set(key, value),
    removeItem: (key: string) => map.delete(key),
  }
}
function connect(node: string, top: ReturnType<typeof storage>) {
  vi.stubGlobal('parent', {
    postMessage(data: unknown, origin: string, ports: MessagePort[] = []) {
      expect(origin).toBe(core)
      const frame = localStorage
      try {
        vi.stubGlobal('localStorage', top)
        handleStorage(node, new MessageEvent('message', { data, ports }))
      } finally {
        vi.stubGlobal('localStorage', frame)
      }
    },
  })
}
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

test('collapse defaults on at all widths, and a hosted desk reads the top preference', async () => {
  vi.stubGlobal('localStorage', storage())
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  const desk = await openStorage(viewer)
  expect(desk.autoCollapse).toBe(true)
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  expect(desk.autoCollapse).toBe(true)
  localStorage.setItem('moe.workbench.autoCollapse', 'false')
  expect(desk.autoCollapse).toBe(false)
  localStorage.removeItem('moe.workbench.autoCollapse')
  const top = storage()
  top.setItem('moe.workbench.autoCollapse', 'true')
  connect('one', top)
  const remote = await openStorage(viewer, core)
  expect(remote.autoCollapse).toBe(true)
  remote.autoCollapse = false
  expect(remote.autoCollapse).toBe(false)
  expect(localStorage.length).toBe(0)
  setAutoCollapse(true)
  expect(desk.autoCollapse).toBe(true)
  expect(localStorage.getItem('moe.workbench.autoCollapse')).toBe('true')
})

test('standalone migration keeps read markers including zero and unrelated keys', async () => {
  vi.stubGlobal('localStorage', storage())
  localStorage.setItem(layout, 'desk')
  localStorage.setItem('zergit.read:a', '0')
  localStorage.setItem('zergit.composer.position', '48,92')
  localStorage.setItem('console.nav', 'wide')
  const a = await openStorage(viewer)
  expect(a.unread({ id: 'a', at: 1 })).toBe(true)
  expect(a.layout).toBe('desk')
  expect(a.position).toBe('48,92')
  expect(localStorage.getItem(layout)).toBeNull()
  expect(localStorage.getItem('zergit.read:a')).toBeNull()
  expect(localStorage.getItem('console.nav')).toBe('wide')
  a.mark('a', 42)
  const b = await openStorage(viewer)
  expect(b.unread({ id: 'a', at: 42 })).toBe(false)
  expect(b.unread({ id: 'a', at: 43 })).toBe(true)
})

test('a fresh iframe restores from the parent; older layouts lose and read times merge', async () => {
  const top = storage()
  connect('one', top)
  vi.stubGlobal('localStorage', storage())
  localStorage.setItem(layout, 'first')
  const pending = openStorage(viewer, core)
  expect(localStorage.getItem(layout)).toBe('first')
  const first = await pending
  expect(localStorage.getItem(layout)).toBeNull()
  expect(first.layout).toBe('first')
  first.layout = 'latest'
  first.position = '3,4'
  first.mark('a', 20)
  first.mark('b', 10)
  vi.stubGlobal('localStorage', storage())
  localStorage.setItem(layout, 'stale')
  localStorage.setItem('zergit.read:a', '10')
  localStorage.setItem('zergit.read:b', '20')
  const second = await openStorage(viewer, core)
  expect(second.layout).toBe('latest')
  expect(second.unread({ id: 'a', at: 20 })).toBe(false)
  expect(second.unread({ id: 'b', at: 20 })).toBe(false)
  expect(localStorage.length).toBe(0)
  expect((await openStorage(viewer, core)).layout).toBe('latest')
  expect((await openStorage('abcdef123456789012', core)).layout).toBeNull()
  connect('two', top)
  const other = await openStorage(viewer, core)
  expect(other.layout).toBeNull()
  expect(other.position).toBe('3,4')
})

test('missing parent does not erase or overwrite unconfirmed legacy data', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('localStorage', storage())
  localStorage.setItem(layout, 'prior')
  vi.stubGlobal('parent', { postMessage: vi.fn() })
  const pending = openStorage(viewer, core)
  await vi.advanceTimersByTimeAsync(1600)
  const data = await pending
  data.layout = 'memory'
  expect(data.layout).toBe('memory')
  expect(localStorage.getItem(layout)).toBe('prior')
})

test('parent write failure leaves old keys intact', async () => {
  const top = storage()
  top.setItem = () => {
    throw Error('quota')
  }
  connect('one', top)
  vi.stubGlobal('localStorage', storage())
  localStorage.setItem(layout, 'prior')
  expect((await openStorage(viewer, core)).layout).toBe('prior')
  expect(localStorage.getItem(layout)).toBe('prior')
})
