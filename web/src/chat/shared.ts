import { useLayoutEffect, useSyncExternalStore, type RefObject } from 'react'
import type { Presentation } from './client'
import { toast } from '@/ui/toast'

export type Snapshot = {
  page: string
  instance: string
  version: number
  title: string
  json: string
  writable: boolean
}
type Frame = {
  instance: string
  resource: string
  title: string
  win: Window
  origin: string
  version: number
  seen: Map<string, number>
}
type Reply = { version: number; json?: string; writable?: boolean; error?: string }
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
function call(
  frame: Frame,
  op: string,
  payload: { version?: number; patch?: unknown; deadline?: number } = {},
): Promise<Reply> {
  if (frames.get(frame.instance) !== frame) return Promise.reject(new Error(`${frame.title} 已关闭或刷新`))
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
) {
  const resource = panel.resource,
    title = panel.title
  useLayoutEffect(() => {
    let frame: Frame | undefined
    function close() {
      if (frame) {
        if (frame.version > 0 && Math.max(0, ...frame.seen.values()) < frame.version)
          toast(`${frame.title} 已关闭或刷新，原应用状态不可用`)
        frames.delete(frame.instance)
        frame = undefined
        emit()
      }
    }
    function receive(e: MessageEvent) {
      const m = e.data,
        win = ref.current?.contentWindow
      if (!win || e.source !== win || e.origin !== origin || m?.type !== 'moe.state.v1') return
      if (
        m.op === 'ready' &&
        typeof m.instance === 'string' &&
        /^[a-f0-9-]{36}$/.test(m.instance) &&
        !frames.has(m.instance)
      ) {
        close()
        frame = { instance: m.instance, resource, title, win, origin, version: 0, seen: new Map() }
        frames.set(frame.instance, frame)
        return
      }
      if (!frame || frame.instance !== m.instance) return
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
  }, [ref, origin, resource])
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
export function useStates(id: string, scope: string, items: Presentation[]) {
  useSyncExternalStore(subscribe, getRevision)
  return Array.from(frames.values()).filter(
    (f) =>
      f.version > (f.seen.get(id) ?? 0) &&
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
  const { version } = await call(f, 'ignore')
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
    version: m.version,
    writable: m.writable === true,
    json: m.json,
  }
}
export async function readState(f: Frame) {
  const result = frozen(f.resource, await call(f, 'read'))
  if (!result) throw new Error(`${f.title} 状态不可用`)
  return result
}
export async function applyPatch(m: {
  instance: string
  session: string
  version: number
  patch: unknown
  id: string
  deadline: number
}) {
  const f = frames.get(m.instance)
  let version = 0,
    error = ''
  try {
    if (!f) throw new Error('原应用实例已关闭或刷新')
    const result = await call(f, 'patch', { version: m.version, patch: m.patch, deadline: m.deadline })
    version = result.version
    consume(m.session, [{ instance: f.instance, version }])
  } catch (e) {
    error = String(e)
  }
  await fetch('/api/chat/state/' + m.id, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ page: page(), version, error }),
  })
}
