import { afterEach, expect, test, vi } from 'vitest'
import {
  captureTest,
  prepareTest,
  revokeTest,
  executeScript,
  useTests,
  readResources,
  useSelectedResource,
  acceptRefresh,
  consume,
  hasInitial,
  readState,
  registerReader,
  stageRefresh,
  useSharedFrame,
  useStates,
} from './shared'

const cleanups: (() => void)[] = []
vi.mock('react', () => ({
  useSyncExternalStore: vi.fn(),
  useLayoutEffect: (setup: () => () => void) => cleanups.push(setup()),
}))
vi.mock('@/ui/toast', () => ({ toast: vi.fn() }))
afterEach(() => {
  while (cleanups.length) cleanups.pop()!()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const panel = {
  resource: 'pid',
  id: 'updated',
  name: 'pid',
  title: 'PID',
  seq: 2,
  appId: 'site',
  refresh: true,
}
test('Milkdown saves expose read-only metadata once per related conversation', async () => {
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('location', { origin: 'http://app.localhost' })
  const doc = {
    ...panel,
    name: 'notes.md',
    markdown: true,
    handler: 'builtin:markdown',
    scope: 'group',
  }
  let saveCount = 0
  const reader = registerReader(doc, () => ({ saveCount, dirty: false }), undefined, 'Milkdown')
  cleanups.push(reader.close)
  const pending = (session: string) => useStates(session, 'group', [doc])
  expect(pending('a')).toHaveLength(0)
  saveCount++
  reader.changed()
  const snapshot = await readState(pending('a')[0])
  expect(snapshot.writable).toBe(false)
  expect(JSON.parse(snapshot.json)).toEqual({ saveCount: 1, dirty: false })
  consume('a', [snapshot])
  expect(pending('a')).toHaveLength(0)
  expect(pending('b')).toHaveLength(1)
})

test('active metadata is frozen before reads, never adds a state or changes app JSON', async () => {
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('location', { origin: 'http://app.localhost' })
  const docs = ['a', 'b'].map((resource) => ({ ...panel, resource, scope: 'group' }))
  const readers = docs.map((doc) => registerReader(doc, () => ({ active: 'app data' })))
  for (const reader of readers) cleanups.push(reader.close)
  const pending = () => useStates('chat', 'group', docs)
  useSelectedResource('b')
  readers[0].changed()
  const one = await readResources(pending())
  expect(one).toHaveLength(1)
  expect(one[0]).toMatchObject({ value: { json: '{"active":"app data"}' } })
  readers[1].changed()
  const sending = readResources(pending())
  useSelectedResource('a')
  const states = (await sending).map((r) => {
    if (r.status === 'rejected') throw r.reason
    return r.value
  })
  expect(states.map((s) => s.active)).toEqual([undefined, true])
  const query = await readResources(pending(), true)
  expect(query[0]).toMatchObject({ value: { activeAtQuery: true } })
  consume('chat', states)
  expect(pending()).toHaveLength(0)
})

const origin = 'https://pid.localhost'

test('test invitations cannot follow another tab, session, or replacement', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true }))
  function open(resource: string) {
    const current = {
      ...panel,
      resource,
      tool: { project: 'tool', name: 'ordinary', version: 'v1', intent: resource },
    }
    const win = { postMessage: vi.fn() }
    const ref = { current: { contentWindow: win } as unknown as HTMLIFrameElement }
    useSharedFrame(ref, origin, current)
    const port = { postMessage: vi.fn(), close: vi.fn() }
    const message = { instance: crypto.randomUUID(), op: 'ready', type: 'moe.state.v1' }
    window.dispatchEvent(
      Object.assign(new Event('message'), { source: win, origin, ports: [port], data: message }),
    )
    return { card: captureTest(current)!, port }
  }
  const a = open('a')
  const b = open('b')
  expect(await prepareTest('dev', a.card)).toEqual({})
  const { invitation } = await prepareTest('dev', { ...a.card, control: true })
  expect(invitation?.state.resource).toBe('a')
  expect(useTests('fork').active).toHaveLength(0)
  const request = {
    id: 'test',
    session: 'dev',
    resource: 'a',
    instance: a.card.instance,
    document: a.card.document,
    turn: '1',
    code: '1',
    deadline: Date.now() + 1000,
    invitation: invitation!.token,
  }
  await executeScript({ ...request, session: 'fork' })
  await executeScript({
    ...request,
    resource: 'b',
    instance: b.card.instance,
    document: b.card.document,
  })
  expect(b.port.postMessage).not.toHaveBeenCalled()
  expect(a.port.postMessage).not.toHaveBeenCalled()
  revokeTest(invitation!.token)
  await executeScript(request)
  expect(a.port.postMessage).not.toHaveBeenCalled()
  expect(useTests('dev').active).toHaveLength(0)
  cleanups.pop()!()
  cleanups.pop()!()
  open('a')
  await expect(prepareTest('dev', { ...a.card, control: true })).rejects.toThrow('关闭或刷新')
})
function mount(id: string, reloaded = false) {
  const win = { postMessage: vi.fn() }
  const ref = { current: { contentWindow: win } as unknown as HTMLIFrameElement }
  useSharedFrame(ref, origin, { ...panel, id }, reloaded)
  function send(data: object) {
    window.dispatchEvent(Object.assign(new Event('message'), { source: win, data, origin }))
  }
  return { send, post: win.postMessage }
}

test('only an actual workbench reload announces a clean replacement per conversation', () => {
  vi.stubGlobal('window', new EventTarget())
  const pending = (session: string) => useStates(session, 'scope', [{ ...panel, scope: 'scope' }])
  for (const reloaded of [false, true]) {
    const app = mount(panel.id, reloaded)
    const message = { type: 'moe.state.v1', instance: crypto.randomUUID() }
    app.send({ ...message, op: 'ready' })
    app.send({ ...message, op: 'registered' })
    expect(pending('a')).toHaveLength(0)
    app.send({ ...message, op: 'loaded' })
    expect(pending('a')).toHaveLength(reloaded ? 1 : 0)
    consume('a', [{ instance: message.instance, version: 0 }])
    expect(pending('a')).toHaveLength(0)
    expect(pending('b')).toHaveLength(reloaded ? 1 : 0)
    cleanups.pop()!()
  }
})

test('refresh values are delivered only to the approved replacement, once, even after a long pause', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('window', new EventTarget())
  const reply = vi.fn().mockResolvedValue({ ok: true })
  vi.stubGlobal('fetch', reply)
  const old = mount('old')
  old.send({ type: 'moe.state.v1', op: 'ready', instance: crypto.randomUUID() })
  const initial = { kp: 60, delay: 200 }
  await stageRefresh(
    {
      op: 'refresh',
      id: 'request',
      session: 'chat',
      intent: panel.id,
      resource: panel.resource,
      initial,
      deadline: Date.now() + 4500,
    },
    async () => panel,
  )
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
