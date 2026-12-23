import { useLayoutEffect, useSyncExternalStore, type RefObject } from 'react'
import type { Presentation, ToolTarget } from './client'
import { toast } from '@/ui/toast'

export type Snapshot = {
  reloaded?: boolean
  controlVersion?: number
  resource?: string
  document?: string
  fields?: string
  activeAtQuery?: boolean
  page: string
  instance: string
  version: number
  title: string
  json: string
  description?: string
  active?: boolean
  writable: boolean
}
type Frame = {
  reloaded?: boolean
  script?: { port: MessagePort; document: string; turns: Set<string> }
  instance: string
  resource: string
  title: string
  registered?: boolean
  loaded?: number
  initialized?: boolean
  launchID?: string
  toolVersion?: string
  handler?: string
  refresh?: ShowRequest
  native?: (op: string, payload: Payload) => Reply | Promise<Reply>
  win: Window
  origin: string
  version: number
  seen: Map<string, number>
}
type Reply = {
  controlVersion?: number
  fields?: string
  description?: string
  version: number
  json?: string
  writable?: boolean
  error?: string
}
const frames = new Map<string, Frame>(),
  listeners = new Set<() => void>()
const pending = new Map<string, { frame: Frame; resolve: (reply: Reply) => void }>()
let revision = 0
function emit() {
  revision++
  listeners.forEach((fn) => fn())
}
function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
function getRevision() {
  return revision
}
let pageID = ''
export function page() {
  return (pageID ||= crypto.randomUUID())
}
type Payload = { version?: number; patch?: unknown; deadline?: number }
function call(frame: Frame, op: string, payload: Payload = {}): Promise<Reply> {
  if (frames.get(frame.instance) !== frame)
    return Promise.reject(new Error(`${frame.title} 已关闭或刷新`))
  if (frame.native) return Promise.resolve().then(() => frame.native!(op, payload))
  const id = crypto.randomUUID()
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => {
      pending.delete(id)
      reject(new Error(`${frame.title} 获取状态超时`))
    }, 2500)
    pending.set(id, {
      frame,
      resolve(reply) {
        clearTimeout(timeout)
        pending.delete(id)
        if (reply.error) reject(new Error(reply.error))
        else resolve(reply)
      },
    })
    frame.win.postMessage(
      { type: 'moe.state.v1', instance: frame.instance, id, op, ...payload },
      frame.origin,
    )
  })
}
export function useSharedFrame(
  ref: RefObject<HTMLIFrameElement | null>,
  origin: string,
  panel: Presentation,
  reloaded = false,
) {
  const resource = panel.resource,
    title = panel.title
  useLayoutEffect(() => {
    let frame: Frame | undefined
    function close() {
      if (frame) {
        if (frame.version > 0 && Math.max(0, ...frame.seen.values()) < frame.version)
          toast(`${frame.title} 已关闭或刷新，原应用状态不可用`)
        for (const [token, g] of grants) if (g.frame === frame) revokeTest(token)
        frame.script?.port.close()
        frames.delete(frame.instance)
        frame = undefined
        emit()
      }
    }
    function receive(e: MessageEvent) {
      const m = e.data,
        win = ref.current?.contentWindow
      if (!win || e.source !== win || e.origin !== origin) return
      if (m?.type === 'moe.init') {
        const initial = initialFor(panel.id)
        if (initial?.refresh) launches.delete(panel.id)
        win.postMessage({ type: 'moe.init', initial }, origin)
        return
      }
      if (m?.type !== 'moe.state.v1') return
      if (
        m.op === 'ready' &&
        typeof m.instance === 'string' &&
        /^[a-f0-9-]{36}$/.test(m.instance) &&
        !frames.has(m.instance)
      ) {
        close()
        frame = {
          instance: m.instance,
          toolVersion: panel.tool?.version,
          script: e.ports?.[0]
            ? { port: e.ports[0], document: crypto.randomUUID(), turns: new Set() }
            : undefined,
          launchID: panel.id,
          resource,
          title,
          win,
          origin,
          version: 0,
          seen: new Map(),
        }
        frames.set(frame.instance, frame)
        return
      }
      if (!frame || frame.instance !== m.instance) return
      if (m.op === 'registered') {
        frame.registered = true
        frame.initialized = m.applied === true
        if (m.refresh && !frame.initialized) toast('应用已刷新，但新版未接受预设状态')
      }
      if (m.op === 'loaded') {
        frame.loaded = Date.now()
        if (reloaded && (frame.script || frame.registered)) {
          frame.reloaded = true
          emit()
        }
      }
      if (m.op === 'closed') {
        close()
        return
      }
      if (m.op === 'dirty' && Number.isSafeInteger(m.version) && m.version > frame.version) {
        frame.version = m.version
        emit()
      }
      if (m.op === 'reply') {
        const p = pending.get(m.id)
        if (p?.frame === frame) p.resolve(m)
      }
    }
    window.addEventListener('message', receive)
    return () => {
      window.removeEventListener('message', receive)
      close()
    }
  }, [ref, origin, resource, reloaded])
}
export function related(t: Presentation, scope: string, items: Presentation[]) {
  return t.standalone
    ? items.some(
        (u) =>
          !u.standalone &&
          !u.unavailable &&
          u.defaultData &&
          u.projectId === t.projectId &&
          u.scope === scope,
      )
    : t.scope === scope
}
export function stateBaseline() {
  return Array.from(frames.values(), ({ instance, version, resource }) => ({
    instance,
    version,
    resource,
  }))
}
// Capture before the POST: edits during creation must remain visible. Only the
// chosen live instance gets a card even if its version is still zero.
export function beginDiscussion(resource?: string) {
  const baseline = stateBaseline()
  return (session: string) => {
    for (const item of baseline) {
      const frame = frames.get(item.instance)
      if (frame)
        frame.seen.set(
          session,
          item.resource === resource && (frame.native || frame.registered) ? -1 : item.version,
        )
    }
    emit()
  }
}
export function pendingReload(f: Frame, session: string) {
  return !!f.reloaded && !f.seen.has(session)
}
export function useStates(id: string, scope: string, items: Presentation[]) {
  useSyncExternalStore(subscribe, getRevision)
  return Array.from(frames.values()).filter(
    (f) =>
      (pendingReload(f, id) || f.version > (f.seen.get(id) ?? 0)) &&
      items.some((t) => t.resource === f.resource && related(t, scope, items)),
  )
}
export function consume(session: string, states: Pick<Snapshot, 'instance' | 'version'>[]) {
  for (const s of states) {
    const frame = frames.get(s.instance)
    if (!frame) continue
    frame.version = Math.max(frame.version, s.version)
    frame.seen.set(session, Math.max(frame.seen.get(session) ?? 0, s.version))
  }
  emit()
}
export async function ignore(session: string, f: Frame) {
  const { version } = f.script && !f.registered ? f : await call(f, 'ignore')
  consume(session, [{ instance: f.instance, version }])
}
export function frozen(resource: string, data: unknown): Snapshot | undefined {
  if (!data || typeof data !== 'object') return
  const m = data as Reply & { instance: string },
    f = frames.get(m.instance)
  if (!f || f.resource !== resource || !Number.isSafeInteger(m.version) || m.version < 0)
    throw new Error('原应用状态已失效')
  if (m.error || typeof m.json !== 'string' || new TextEncoder().encode(m.json).length > 4194304)
    throw new Error('应用状态无法读取或超过 4 MiB')
  return {
    page: page(),
    instance: f.instance,
    title: f.title,
    resource: f.resource,
    document: f.script?.document,
    fields: typeof m.fields === 'string' ? m.fields.slice(0, 160) : undefined,
    version: m.version,
    controlVersion: m.controlVersion,
    writable: m.writable === true,
    description: typeof m.description === 'string' ? m.description.slice(0, 300) : undefined,
    json: m.json,
  }
}
let selected = ''
export function useSelectedResource(resource: string) {
  useLayoutEffect(() => {
    selected = resource
    return () => {
      selected = ''
    }
  }, [resource])
}
// Capture once, before any asynchronous iframe replies. Never trust app-provided flags.
export function readResources(targets: Frame[], context = false, session = '') {
  const resource = selected
  return Promise.allSettled(
    targets.map(async (f) => {
      const state = await readState(f)
      if (session && pendingReload(f, session)) state.reloaded = true
      if (resource && resource === f.resource) {
        if (context) state.activeAtQuery = true
        else state.active = true
      }
      return state
    }),
  )
}
export async function readState(f: Frame): Promise<Snapshot> {
  if (f.script && !f.registered)
    return {
      page: page(),
      instance: f.instance,
      title: f.title,
      resource: f.resource,
      document: f.script.document,
      version: 0,
      json: '',
      writable: false,
    }
  const result = frozen(f.resource, await call(f, 'read'))
  if (!result) throw new Error(`${f.title} 状态不可用`)
  return result
}
// Built-in readers share the same page/instance/version checks as iframe apps.
export function registerReader(
  panel: Presentation,
  read: () => object,
  patch?: (value: unknown) => void,
  description?: string,
  find?: (term: string, guard: () => void) => Promise<void>,
) {
  const f: Frame = {
    resource: panel.resource,
    handler: panel.handler,
    title: panel.handler === 'builtin:text' || panel.markdown ? panel.name : panel.title,
    instance: crypto.randomUUID(),
    version: 0,
    seen: new Map(),
    win: window,
    origin: location.origin,
    registered: true,
    async native(op, m) {
      if (frames.get(f.instance) !== f) throw Error('原页面已关闭')
      if (op === 'patch') {
        const guard = () => {
          if (frames.get(f.instance) !== f || m.version !== f.version)
            throw Error('原页面状态已变化')
          if (!m.deadline || Date.now() > m.deadline) throw Error('定位超时，未跳转')
        }
        guard()
        if (!patch) throw Error('Read-only document state.')
        const term = (m.patch as { find?: unknown })?.find
        if (find && typeof term === 'string' && Object.keys(m.patch as object).length === 1)
          await find(term, guard)
        else patch(m.patch)
        f.version++
      }
      return {
        instance: f.instance,
        version: f.version,
        json: JSON.stringify(read()),
        writable: !!patch,
        description:
          description ??
          'PDF: patch either {"page":N} (1-based file order) or {"find":"short phrase"} to reveal text from the current page, wrapping once. Read the source PDF for contents.',
      }
    },
  }
  const init = initialFor(panel.id)
  if (
    patch &&
    init &&
    !(find && Object.hasOwn(init.patch as object, 'find')) &&
    Date.now() < init.deadline
  ) {
    try {
      patch(init.patch)
      f.initialized = true
    } catch {
      /* show reports the validation error through patch */
    }
  }
  frames.set(f.instance, f)
  return {
    changed() {
      f.version++
      emit()
    },
    close() {
      frames.delete(f.instance)
      emit()
    },
  }
}

export type ShowRequest = {
  op: 'show' | 'refresh'
  id: string
  session: string
  resource: string
  intent: string
  initial: unknown
  deadline: number
}
const launches = new Map<string, ShowRequest>()
export function hasInitial(intent: string) {
  return !!launches.get(intent)?.initial
}
function initialFor(intent: string) {
  const m = launches.get(intent)
  if (m?.initial) return { patch: m.initial, deadline: m.deadline, refresh: m.op === 'refresh' }
}

// An offer belongs to the currently mounted frame, never to a future visit.
// Only a user-triggered reload can arm its one-shot initialization handshake.
export function acceptRefresh(panel: Presentation) {
  const f = Array.from(frames.values()).find((item) => item.resource === panel.resource)
  if (!f?.refresh || f.refresh.intent !== panel.id) return
  const launch = { ...f.refresh, deadline: Date.now() + 30_000 }
  f.refresh = undefined
  launches.set(panel.id, launch)
  setTimeout(() => {
    if (launches.get(panel.id) === launch) launches.delete(panel.id)
  }, 30_000)
}

export async function stageRefresh(m: ShowRequest, sync: () => Promise<Presentation>) {
  let error = ''
  try {
    const f = Array.from(frames.values()).find((item) => item.resource === m.resource)
    if (!f || f.native || f.launchID === m.intent)
      throw Error('No running web app to refresh in this browser.')
    const panel = await sync()
    if (
      frames.get(f.instance) !== f ||
      panel.id !== m.intent ||
      !panel.refresh ||
      Date.now() > m.deadline
    )
      throw Error('Refresh superseded or the original page was closed or reloaded.')
    f.refresh = m
  } catch (e) {
    error = String(e)
  }
  await fetch('/api/chat/state/' + m.id, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), staged: !error, error }),
  })
}
// A chat player transfers its position only after the target has loaded metadata.
export async function handoffPlayback(resource: string, currentTime: number) {
  const deadline = Date.now() + 6000
  while (Date.now() < deadline) {
    const f = Array.from(frames.values()).find(
      (f) => f.resource === resource && f.handler === 'builtin:media' && f.native,
    )
    if (f) {
      await call(f, 'patch', { patch: { currentTime }, version: f.version, deadline })
      emit()
      return
    }
    await new Promise((resolve) => setTimeout(resolve, 40))
  }
  throw Error('播放器未就绪，未转移播放位置')
}
export async function showResource(m: ShowRequest, open: () => Promise<Presentation>) {
  let snapshot: Snapshot | undefined,
    error = ''
  launches.set(m.intent, m)
  try {
    const panel = await open()
    if (
      !panel.handler ||
      panel.handler === 'builtin:media' ||
      panel.handler === 'builtin:pdf' ||
      panel.handler === 'builtin:text' ||
      panel.handler === 'builtin:markdown'
    ) {
      while (true) {
        if (Date.now() > m.deadline)
          throw Error(
            panel.handler === 'builtin:media'
              ? 'Media metadata unavailable. No seek performed.'
              : '未及时连接应用',
          )
        const f = Array.from(frames.values()).find(
          (f) => f.resource === m.resource && (f.handler || '') === (panel.handler || ''),
        )
        if (f?.registered) {
          if (m.initial && !f.initialized) {
            const before = await readState(f)
            await call(f, 'patch', {
              patch: m.initial,
              version: before.controlVersion ?? before.version,
              deadline: m.deadline,
            })
          }
          f.initialized = false
          snapshot = await readState(f)
          break
        }
        if (f?.loaded && Date.now() - f.loaded > 300) {
          if (f.script && !m.initial) snapshot = await readState(f)
          break
        }
        await new Promise((resolve) => setTimeout(resolve, 35))
      }
    }
  } catch (e) {
    error = String(e)
  } finally {
    launches.delete(m.intent)
  }
  const res = await fetch('/api/chat/state/' + m.id, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), snapshot, error }),
  })
  if (res.ok && snapshot) consume(m.session, [snapshot])
}

export type TestCard = {
  instance: string
  document: string
  resource: string
  title: string
  tool: ToolTarget
  control: boolean
  readable: boolean
}
export type Invitation = { token: string; tool: ToolTarget; state: Snapshot }
const grants = new Map<string, { frame: Frame; session: string; until: number }>()
const tests = new Map<string, TestCard>()
export function captureTest(panel: Presentation) {
  const f = Array.from(frames.values()).find(
    (f) =>
      !f.native &&
      f.resource === panel.resource &&
      f.script &&
      f.toolVersion === panel.tool?.version,
  )
  if (!f?.script || !panel.tool) return
  return {
    instance: f.instance,
    document: f.script.document,
    resource: f.resource,
    title: panel.title,
    tool: panel.tool,
    control: false,
    readable: !!f.registered,
  }
}
export function setTest(session: string, card?: TestCard) {
  if (card) tests.set(session, card)
  else tests.delete(session)
  emit()
}
export function useTests(session: string) {
  useSyncExternalStore(subscribe, getRevision)
  return { card: tests.get(session), active: [...grants].filter(([, g]) => g.session === session) }
}
export function revokeTest(token: string) {
  if (!grants.delete(token)) return
  emit()
  void fetch('/api/chat/revoke-invitation', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), token }),
    keepalive: true,
  }).catch(() => {})
}
function permitted(token: string | undefined, session: string | undefined, f: Frame) {
  if (!token) return true
  const g = grants.get(token)
  return !!g && g.session === session && g.frame === f && g.until > Date.now()
}
export async function prepareTest(
  session: string,
  card?: TestCard,
): Promise<{ invitation?: Invitation; snapshot?: Snapshot }> {
  if (!card || (!card.control && !card.readable)) return {}
  const f = frames.get(card.instance)
  if (!f || f.native || f.resource !== card.resource || f.script?.document !== card.document)
    throw Error('测试现场已关闭或刷新，请移除后重新邀请')
  const state = await readState(f)
  if (frames.get(card.instance) !== f) throw Error('测试现场已变化')
  if (!card.control)
    return {
      snapshot: {
        ...state,
        document: undefined,
        writable: false,
        fields: undefined,
        resource: undefined,
      },
    }
  const token = crypto.randomUUID()
  grants.set(token, { frame: f, session, until: Date.now() + 1800000 })
  setTimeout(() => revokeTest(token), 1800000)
  emit()
  return { invitation: { token, tool: card.tool, state } }
}
export async function executeScript(m: {
  invitation?: string
  session?: string
  instance?: string
  id: string
  resource: string
  document: string
  turn: string
  code: string
  deadline: number
}) {
  const frame = Array.from(frames.values()).find(
    (f) =>
      !f.native &&
      f.resource === m.resource &&
      f.script?.document === m.document &&
      (!m.instance || m.instance === f.instance) &&
      permitted(m.invitation, m.session, f),
  )
  const script = frame?.script
  let response: { result?: string; error?: string; missing?: boolean } = frame
    ? { error: 'Request expired before execution.' }
    : { missing: true }
  if (frame && script && m.deadline > Date.now()) {
    const { port1, port2 } = new MessageChannel()
    try {
      if (!script.turns.has(m.turn)) {
        script.turns.add(m.turn)
        toast(`Claude 已开始操作「${frame.title}」`)
      }
      response = await new Promise<{ result?: string; error?: string }>((resolve) => {
        const timeout = setTimeout(
          () =>
            resolve({ error: 'Timed out. Execution may continue; do not retry automatically.' }),
          m.deadline - Date.now(),
        )
        port1.onmessage = ({ data }) => {
          clearTimeout(timeout)
          if (typeof data?.result === 'string' && data.result.length <= 4194304)
            resolve({ result: data.result })
          else
            resolve({
              error:
                typeof data?.error === 'string'
                  ? data.error.slice(0, 1200)
                  : 'Invalid application result.',
            })
        }
        script.port.postMessage({ code: m.code, deadline: m.deadline }, [port2])
      })
    } finally {
      port1.close()
    }
  }
  await fetch('/api/chat/state/' + m.id, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), ...response }),
  })
}

export async function inspectContext(m: {
  invitation?: string
  id: string
  session: string
  resources: string[]
  deadline: number
}) {
  if (Date.now() > m.deadline) return
  const allowed = new Set(m.resources)
  const targets = Array.from(frames.values())
    .filter(
      (f) =>
        allowed.has(f.resource) &&
        permitted(m.invitation, m.session, f) &&
        (f.native || f.registered || f.script),
    )
    .slice(0, 64)
  const results = await readResources(targets, true, m.session)
  const snapshots: { resource: string; state: Snapshot }[] = []
  let remaining = 20 << 20
  for (const [i, result] of results.entries()) {
    if (result.status !== 'fulfilled' || frames.get(result.value.instance) !== targets[i]) continue
    const entry = { resource: targets[i].resource, state: result.value }
    const bytes = new TextEncoder().encode(JSON.stringify(entry)).length
    if (bytes > remaining) continue
    remaining -= bytes
    snapshots.push(entry)
  }
  if (Date.now() > m.deadline) return
  const response = await fetch('/api/chat/state/' + m.id, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), snapshots }),
  })
  if (!response.ok) return
  const accepted = new Set<string>(await response.json())
  consume(
    m.session,
    snapshots.map((x) => x.state).filter((s) => accepted.has(s.instance)),
  )
}

export async function applyPatch(m: {
  invitation?: string
  document: string
  resource: string
  instance: string
  session: string
  version: number
  patch: unknown
  id: string
  deadline: number
}) {
  const f = frames.get(m.instance)
  const missing =
    !f ||
    !permitted(m.invitation, m.session, f) ||
    f.resource !== m.resource ||
    (f.script?.document ?? '') !== m.document
  let version = 0,
    error = ''
  try {
    if (missing) throw new Error('Instance unavailable.')
    const result = await call(f, 'patch', {
      version: m.version,
      patch: m.patch,
      deadline: m.deadline,
    })
    version = result.controlVersion ?? result.version
    consume(m.session, [{ instance: f.instance, version: result.version }])
  } catch (e) {
    error = String(e)
  }
  await fetch('/api/chat/state/' + m.id, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), version, error, missing }),
  })
}
