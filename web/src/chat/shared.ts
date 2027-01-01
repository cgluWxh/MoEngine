import { useLayoutEffect, useSyncExternalStore, type RefObject } from 'react'
import type { Presentation, ToolTarget } from './client'
import { toast } from '@/ui/toast'

export type Snapshot = {
  reloaded?: boolean
  controlVersion?: number
  resource?: string
  document?: string
  fields?: string
  active?: boolean
  activeAtQuery?: boolean
  brief?: boolean // Named, but its state has nothing new for this conversation.
  page: string
  instance: string
  version: number
  title: string
  json: string
  description?: string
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
  win: Window
  origin: string
  version: number
  seen: Map<string, number>
  given: Set<string> // Conversations that have received a snapshot.
  dismissed: Set<string> // Conversations that removed it while it stayed selected.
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
  const id = crypto.randomUUID()
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(
      () => {
        pending.delete(id)
        reject(new Error(`${frame.title} 获取状态超时`))
      },
      Math.max(2500, (payload.deadline ?? 0) - Date.now()),
    )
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
          handler: panel.editor ?? panel.handler,
          resource,
          title,
          win,
          origin,
          version: 0,
          seen: new Map(),
          given: new Set(),
          dismissed: new Set(),
        }
        frames.set(frame.instance, frame)
        emit()
        return
      }
      if (!frame || frame.instance !== m.instance) return
      if (m.op === 'registered') {
        frame.registered = true
        frame.initialized = m.applied === true
        if (m.refresh && !frame.initialized) toast('应用已刷新，但新版未接受预设状态')
        emit()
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
// The app keeps selected text until the person quotes it.
export async function readSelection(instance: string) {
  const f = frames.get(instance)
  if (!f) throw Error('原页面已关闭或刷新')
  const m = (await call(f, 'selection')) as Reply & { text?: unknown; location?: unknown }
  if (typeof m.text !== 'string') throw Error('选区不可用')
  return { text: m.text, location: typeof m.location === 'string' ? m.location : '' }
}
export function clearSelection(instance: string) {
  const f = frames.get(instance)
  if (f) void call(f, 'deselect').catch(() => {})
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
        frame.seen.set(session, item.resource === resource && frame.registered ? -1 : item.version)
    }
    emit()
  }
}
export function pendingReload(f: Frame, session: string) {
  return !!f.reloaded && !f.seen.has(session)
}
export function hasNews(f: Frame, session: string) {
  return pendingReload(f, session) || f.version > (f.seen.get(session) ?? 0)
}
// What the next message carries: related apps with something new, and always the
// active resource, so "here" has a meaning even when nothing changed.
export function useStates(id: string, allowed: ReadonlySet<string>) {
  useSyncExternalStore(subscribe, getRevision)
  const active = activeResource(allowed)
  return Array.from(frames.values()).filter(
    (f) =>
      allowed.has(f.resource) &&
      (hasNews(f, id) ||
        (f.resource === active && (f.registered || f.script) && !f.dismissed.has(id))),
  )
}
export function consume(
  session: string,
  states: Pick<Snapshot, 'instance' | 'version'>[],
  delivered = true,
) {
  for (const s of states) {
    const frame = frames.get(s.instance)
    if (!frame) continue
    frame.version = Math.max(frame.version, s.version)
    frame.seen.set(session, Math.max(frame.seen.get(session) ?? 0, s.version))
    if (delivered) frame.given.add(session)
  }
  emit()
}
export async function ignore(session: string, f: Frame) {
  const { version } = f.script && !f.registered ? f : await call(f, 'ignore')
  f.dismissed.add(session)
  consume(session, [{ instance: f.instance, version }], false)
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
// The resource tab selected on each side, focused side first. Only tabs decide
// what is active, never what happens inside a page. On a phone the chat in front
// covers the resource side without changing what is selected there.
let selected: string[] = []
export function setSelected(next: string[]) {
  if (next.join('\n') === selected.join('\n')) return
  // Coming back to a resource is a fresh reason to mention it.
  for (const f of frames.values())
    if (next.includes(f.resource) && !selected.includes(f.resource)) f.dismissed.clear()
  selected = next
  emit()
}
const activeResource = (allowed: ReadonlySet<string>) => selected.find((r) => allowed.has(r))
// Capture once, before any asynchronous iframe replies. Never trust app-provided
// flags. A conversation only learns about resources it is related to.
export function readResources(
  targets: Frame[],
  allowed: ReadonlySet<string>,
  context = false,
  session = '',
) {
  const resource = activeResource(allowed)
  return Promise.allSettled(
    targets.map(async (f) => {
      const brief = !context && !!session && !hasNews(f, session) && f.given.has(session)
      const state = await readState(f)
      if (session && pendingReload(f, session)) state.reloaded = true
      if (brief) state.brief = true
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
    if (!f || f.launchID === m.intent) throw Error('No running web app to refresh in this browser.')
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
    const f = Array.from(frames.values()).find((f) => f.resource === resource && f.registered)
    if (f) {
      const { controlVersion: version } = await readState(f)
      await call(f, 'patch', { patch: { currentTime }, version, deadline })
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
    // A document opener shares state only after it has read the file. Images have none.
    const settle = panel.editor && panel.handler !== 'image-viewer' ? 2500 : 300
    while (true) {
      if (Date.now() > m.deadline)
        throw Error(
          panel.handler === 'media-player'
            ? 'Media metadata unavailable. No seek performed.'
            : '未及时连接应用',
        )
      const f = Array.from(frames.values()).find(
        (f) =>
          f.resource === m.resource && (f.handler || '') === (panel.editor || panel.handler || ''),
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
      if (f?.loaded && Date.now() - f.loaded > settle && (!panel.editor || !m.initial)) {
        if (f.script && !m.initial) snapshot = await readState(f)
        break
      }
      await new Promise((resolve) => setTimeout(resolve, 35))
    }
  } catch (e) {
    error = String(e)
    // The file is open even if the place was not found. Say where it is instead.
    const f = Array.from(frames.values()).find((f) => f.resource === m.resource && f.registered)
    if (f && Date.now() < m.deadline) snapshot = await readState(f).catch(() => undefined)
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
const grants = new Map<
  string,
  { frame: Frame; session: string; until: number; reference: boolean }
>()
const tests = new Map<string, TestCard>()
export function captureTest(panel: Presentation) {
  const f = Array.from(frames.values()).find(
    (f) => f.resource === panel.resource && f.script && f.toolVersion === panel.tool?.version,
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
  reference = false,
): Promise<{ invitation?: Invitation; snapshot?: Snapshot }> {
  if (!card || (!card.control && !card.readable)) return {}
  const f = frames.get(card.instance)
  if (!f || f.resource !== card.resource || f.script?.document !== card.document)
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
  grants.set(token, { frame: f, session, until: Date.now() + 1800000, reference })
  setTimeout(() => revokeTest(token), 1800000)
  emit()
  return { invitation: { token, tool: card.tool, state } }
}
// Only a deliberate & pick carries a captured page. Never look up a new
// instance by file name or resource when a draft is restored or a tab reloads.
export async function prepareReferenceInvitations(
  session: string,
  parts: readonly import('./attachments').Attachment[],
  allowed: ReadonlySet<string>,
  test?: Invitation,
) {
  const cards = parts.flatMap((a) =>
    a.reference &&
    a.live &&
    !allowed.has(a.live.resource) &&
    a.live.instance !== test?.state.instance
      ? [a.live]
      : [],
  )
  const results = await Promise.allSettled(
    cards.map((card) => prepareTest(session, { ...card, control: true }, true)),
  )
  const invitations = results.flatMap((r) =>
    r.status === 'fulfilled' && r.value.invitation ? [r.value.invitation] : [],
  )
  if (results.some((r) => r.status === 'rejected')) {
    for (const i of invitations) revokeTest(i.token)
    throw Error('引用的页面已关闭、刷新或无法读取，请移除卡片后重新引用')
  }
  return invitations
}

// Keep the previous grant until the new message is accepted. A single revoke
// must then suffice even if the same tab was referenced several times.
export function confirmReferenceInvitations(invitations: Invitation[]) {
  for (const i of invitations) {
    const next = grants.get(i.token)
    if (!next) continue
    for (const [token, old] of grants) {
      if (old !== next && old.reference && old.frame === next.frame && old.session === next.session)
        revokeTest(token)
    }
  }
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
        toast(`AI 已开始操作「${frame.title}」`)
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
        (f.registered || f.script),
    )
    .slice(0, 64)
  const results = await readResources(targets, allowed, true, m.session)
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
