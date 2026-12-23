import { useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { notify, dismissNotice } from '@/ui/Notices'
import { toast } from '@/ui/toast'
import { useRepair, type ComposerHost } from './FloatingComposer'
import type { Presentation } from './client'

type Fault = { message: string; detail: string; count: number }
type State = {
  version: string
  faults: Fault[]
  last: string
  windowStart: number
  reports: number
}
const faultKey = (id: string) => 'error:' + id
const updateKey = (id: string) => 'update:' + id
function version(t: Presentation) {
  // A new line target changes the presentation intent, not the editor code.
  if (t.editor) return t.editor
  return t.standalone ? String(t.lastShown || 0) : t.id
}
function clear(id: string) {
  dismissNotice(faultKey(id))
  dismissNotice(updateKey(id))
}
function clean(text: string, max: number) {
  return text
    .slice(0, max)
    .replace(/[?#][^\s)]*/g, '')
    .replace(
      /\b(?:bearer\s+|(?:token|ticket|password|secret|api[_-]?key|authorization)\s*[:=]\s*)[^\s,;]+/gi,
      '[redacted]',
    )
}

export function useAppNotices(
  tabs: Presentation[],
  askFor: (t: Presentation) => ComposerHost,
  refresh: (t: Presentation) => void,
) {
  const repair = useRepair()
  const states = useRef(new Map<string, State>())
  const [, redraw] = useState(0)
  const current = useRef({ tabs, askFor, refresh })
  useLayoutEffect(() => {
    current.current = { tabs, askFor, refresh }
  })
  function fix(id: string) {
    const panel = current.current.tabs.find((t) => t.resource === id)
    if (!panel) return
    const faults = states.current.get(id)?.faults ?? []
    const report = faults.map((f) => `${f.message}（${f.count} 次）\n${f.detail}`).join('\n\n')
    if (!repair(panel, current.current.askFor(panel), report))
      toast.error('请先处理已打开的消息窗口')
  }
  function showError(t: Presentation, state: State, repeat = false) {
    const fault = state.faults[0]
    if (!fault) return
    notify(
      {
        key: faultKey(t.resource),
        title: `${t.title} · 运行异常`,
        body: fault.message + (fault.count > 1 ? ` ×${fault.count}` : ''),
        detail: state.faults.map((f) => `${f.message}（${f.count} 次）\n${f.detail}`).join('\n\n'),
        kind: 'error',
        label: '让 AI 修复',
        action: () => fix(t.resource),
      },
      repeat,
    )
  }
  function receive(id: string, data: Record<string, unknown>) {
    const state = states.current.get(id),
      t = current.current.tabs.find((t) => t.resource === id)
    if (!state || !t || typeof data.message !== 'string' || typeof data.detail !== 'string') return
    const now = Date.now()
    if (now - state.windowStart > 10000) {
      state.windowStart = now
      state.reports = 0
    }
    if (++state.reports > 12) return
    const message = clean(data.message, 400).trim(),
      detail = clean(data.detail, 2000)
    if (!message) return
    const prior = state.faults.find((f) => f.message === message && f.detail === detail)
    if (prior) {
      prior.count++
      showError(t, state, true)
      return
    }
    if (state.faults.length >= 6) state.faults.pop()
    state.faults.unshift({ message, detail, count: 1 })
    redraw((x) => x + 1)
    showError(t, state)
  }
  function mount(t: Presentation) {
    const id = t.resource
    states.current.set(id, {
      version: version(t),
      faults: [],
      last: '',
      windowStart: 0,
      reports: 0,
    })
    redraw((x) => x + 1)
    return () => {
      states.current.delete(id)
      clear(id)
    }
  }
  useLayoutEffect(() => {
    for (const t of tabs) {
      const state = states.current.get(t.resource)
      if (!state || state.version === version(t) || state.last === version(t)) continue
      state.last = version(t)
      notify({
        key: updateKey(t.resource),
        kind: 'update',
        title: `${t.title} · 应用已更新`,
        label: '刷新应用',
        action: () => current.current.refresh(t),
      })
    }
  }, [tabs])
  return {
    mount,
    receive,
    fix,
    show(t: Presentation) {
      const state = states.current.get(t.resource)
      if (state) showError(t, state)
    },
    failed: (t: Presentation) => !!states.current.get(t.resource)?.faults.length,
    updated(t: Presentation) {
      const state = states.current.get(t.resource)
      return !!state && version(t) !== state.version
    },
  }
}
export type AppNotices = ReturnType<typeof useAppNotices>
export function useDiagnostics(
  frame: RefObject<HTMLIFrameElement | null>,
  src: string,
  panel: Presentation,
  notices: AppNotices,
) {
  const initial = useRef(panel)
  useLayoutEffect(() => notices.mount(initial.current), [])
  useLayoutEffect(() => {
    if (!src) return
    const origin = new URL(src).origin
    function receive(e: MessageEvent) {
      if (
        e.source === frame.current?.contentWindow &&
        e.origin === origin &&
        e.data?.type === 'moe.error.v1'
      )
        notices.receive(panel.resource, e.data)
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [frame, src, panel.resource, notices])
}
