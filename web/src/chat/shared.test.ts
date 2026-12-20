import { afterEach, expect, test, vi } from 'vitest'
import { acceptRefresh, hasInitial, stageRefresh, useSharedFrame } from './shared'

const cleanups: (() => void)[] = []
vi.mock('react', () => ({ useLayoutEffect: (setup: () => () => void) => cleanups.push(setup()) }))
vi.mock('@/ui/toast', () => ({ toast: vi.fn() }))
afterEach(() => {
  while (cleanups.length) cleanups.pop()!()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const panel = { resource: 'pid', id: 'updated', name: 'pid', title: 'PID', seq: 2, appId: 'site', refresh: true }
const origin = 'https://pid.localhost'
function mount(id: string) {
  const win = { postMessage: vi.fn() }
  const ref = { current: { contentWindow: win } as unknown as HTMLIFrameElement }
  useSharedFrame(ref, origin, { ...panel, id })
  function send(data: object) {
    window.dispatchEvent(Object.assign(new Event('message'), { source: win, data, origin }))
  }
  return { send, post: win.postMessage }
}

test('refresh values are delivered only to the approved replacement, once, even after a long pause', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('window', new EventTarget())
  const reply = vi.fn().mockResolvedValue({ ok: true })
  vi.stubGlobal('fetch', reply)
  const old = mount('old')
  old.send({ type: 'moe.state.v1', op: 'ready', instance: crypto.randomUUID() })
  const initial = { kp: 60, delay: 200 }
  await stageRefresh({ op: 'refresh', id: 'request', session: 'chat', intent: panel.id,
    resource: panel.resource, initial, deadline: Date.now() + 4500 }, async () => panel)
  expect(JSON.parse(reply.mock.calls[0][1].body).staged).toBe(true)
  expect(old.post).not.toHaveBeenCalled()
  expect(hasInitial(panel.id)).toBe(false)
  vi.advanceTimersByTime(60_000)
  acceptRefresh({ ...panel, id: 'other' })
  expect(hasInitial(panel.id)).toBe(false)
  acceptRefresh(panel)
  expect(hasInitial(panel.id)).toBe(true)
  cleanups.pop()!()
  const next = mount(panel.id)
  next.send({ type: 'moe.init' })
  const init = next.post.mock.calls[0][0].initial
  expect(init.patch).toEqual(initial)
  expect(init.deadline).toBeGreaterThan(Date.now())
  expect(hasInitial(panel.id)).toBe(false)
  next.send({ type: 'moe.init' })
  expect(next.post.mock.calls[1][0].initial).toBeUndefined()
})
