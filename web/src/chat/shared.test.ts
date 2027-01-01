import { afterEach, expect, test, vi } from 'vitest'
import {
  captureTest,
  prepareTest,
  prepareReferenceInvitations,
  confirmReferenceInvitations,
  revokeTest,
  executeScript,
  useTests,
  readResources,
  ignore,
  setSelected,
  acceptRefresh,
  consume,
  hasInitial,
  readState,
  stageRefresh,
  useSharedFrame,
  useStates,
} from './shared'
import type { Presentation } from './client'

const cleanups: (() => void)[] = []
vi.mock('react', () => ({
  useSyncExternalStore: vi.fn(),
  useLayoutEffect: (setup: () => () => void) => cleanups.push(setup()),
}))
vi.mock('@/ui/toast', () => ({ toast: vi.fn() }))
afterEach(() => {
  setSelected([])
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
const origin = 'https://pid.localhost'
// An app in an iframe that has registered shared state and answers reads.
function connect(current: Presentation, read: () => object) {
  const instance = crypto.randomUUID()
  let version = 0
  const win = {
    postMessage: (m: { id: string; op: string }) =>
      send({ op: 'reply', id: m.id, version, json: JSON.stringify(read()), writable: false }),
  }
  const ref = { current: { contentWindow: win } as unknown as HTMLIFrameElement }
  function send(data: object) {
    window.dispatchEvent(
      Object.assign(new Event('message'), {
        source: win,
        origin,
        data: { type: 'moe.state.v1', instance, ...data },
      }),
    )
  }
  useSharedFrame(ref, origin, current)
  send({ op: 'ready' })
  send({ op: 'registered' })
  return { changed: () => send({ op: 'dirty', version: ++version }) }
}
test('document saves expose read-only metadata once per related conversation', async () => {
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('location', { origin: 'http://app.localhost' })
  const doc = {
    ...panel,
    name: 'notes.md',
    handler: 'markdown-editor',
    scope: 'group',
  }
  let saveCount = 0
  const reader = connect(doc, () => ({ saveCount, dirty: false }))
  const pending = (session: string) => useStates(session, new Set([doc.resource]))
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

test('active is the related resource selected, frozen before reads', async () => {
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('location', { origin: 'http://app.localhost' })
  const allowed = new Set(['a', 'b'])
  const open = ['a', 'b', 'other']
  const readers = open.map((resource) =>
    connect({ ...panel, resource }, () => ({ active: 'app data' })),
  )
  const pending = () => useStates('chat', allowed)
  const flags = async (...args: [boolean?]) =>
    (await readResources(pending(), allowed, ...args)).map((r) => {
      if (r.status === 'rejected') throw r.reason
      return [r.value.active, r.value.activeAtQuery]
    })
  // An update in a background tab does not bring it into view.
  readers[0].changed()
  readers[1].changed()
  expect(await flags()).toEqual([
    [undefined, undefined],
    [undefined, undefined],
  ])
  setSelected(['b'])
  const sending = flags()
  setSelected(['a'])
  expect(await sending).toEqual([
    [undefined, undefined],
    [true, undefined],
  ])
  // An unrelated resource is neither revealed nor allowed to hide the related one.
  setSelected(['other', 'a'])
  expect(await flags(true)).toEqual([
    [undefined, true],
    [undefined, undefined],
  ])
  const [first] = await readResources(pending(), allowed)
  expect(first).toMatchObject({ value: { json: '{"active":"app data"}' } })
  setSelected(['b'])
  expect((await flags())[1][0]).toBe(true)
})

test('the selected resource is always named, its state only when new', async () => {
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('location', { origin: 'http://app.localhost' })
  const allowed = new Set(['a', 'b'])
  const a = connect({ ...panel, resource: 'a' }, () => ({ page: 1 }))
  connect({ ...panel, resource: 'b' }, () => ({ page: 1 }))
  const next = () => useStates('chat', allowed)
  const read = async () => {
    const [r] = await readResources(next(), allowed, false, 'chat')
    if (r.status === 'rejected') throw r.reason
    return r.value
  }
  expect(next()).toHaveLength(0)
  setSelected(['a'])
  expect(next().map((f) => f.resource)).toEqual(['a'])
  const first = await read()
  expect(first).toMatchObject({ active: true, resource: 'a' })
  expect(first.brief).toBeUndefined()
  consume('chat', [first])
  expect(await read()).toMatchObject({ active: true, brief: true })
  a.changed()
  expect((await read()).brief).toBeUndefined()
  // Removed until it is selected again or changes.
  await ignore('chat', next()[0])
  expect(next()).toHaveLength(0)
  setSelected(['b'])
  setSelected(['a'])
  expect(next().map((f) => f.resource)).toEqual(['a'])
})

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
  const parts = [a, b].map(({ card }) => ({
    text: card.title,
    reference: { resourceId: card.resource },
    live: card,
  }))
  const invite = () => prepareReferenceInvitations('chat', parts, new Set(['b']))
  const first = await invite()
  expect(first.map((i) => i.state.resource)).toEqual(['a'])
  const next = await invite()
  confirmReferenceInvitations(next)
  expect(useTests('chat').active.map(([token]) => token)).toEqual([next[0].token])
  revokeTest(next[0].token)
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
  await expect(invite()).rejects.toThrow('重新引用')
  expect(useTests('chat').active).toHaveLength(0)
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
  const pending = (session: string) => useStates(session, new Set([panel.resource]))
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
