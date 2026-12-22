import { useSyncExternalStore } from 'react'
import { CheckCircle2, CircleAlert, RefreshCw, X } from 'lucide-react'

type Notice = {
  key: string
  title: string
  body?: string
  detail?: string
  kind: 'done' | 'error' | 'update'
  label: string
  action: () => void
  duration?: number
}
let notices: Notice[] = []
const listeners = new Set<() => void>()
const timers = new Map<string, number>()
function emit() {
  for (const fn of listeners) fn()
}
export function dismissNotice(key: string) {
  clearTimeout(timers.get(key))
  timers.delete(key)
  const next = notices.filter((n) => n.key !== key)
  if (next.length !== notices.length) {
    notices = next
    emit()
  }
}
function pause(key: string) {
  clearTimeout(timers.get(key))
}
function schedule(n: Notice) {
  pause(n.key)
  timers.set(
    n.key,
    window.setTimeout(() => dismissNotice(n.key), n.duration ?? 10000),
  )
}
export function notify(n: Notice, onlyIfVisible = false) {
  const existing = notices.some((item) => item.key === n.key)
  if (!existing && onlyIfVisible) return
  notices = existing ? notices.map((item) => (item.key === n.key ? n : item)) : [n, ...notices]
  if (notices.length > 12) dismissNotice(notices.at(-1)!.key)
  if (!existing) schedule(n)
  emit()
}
function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}
export function Notices() {
  const list = useSyncExternalStore(subscribe, () => notices)
  return (
    <div className="pointer-events-none fixed right-3 top-[max(12px,env(safe-area-inset-top))] z-[120] flex max-h-[65dvh] w-[min(21rem,calc(100vw-24px))] flex-col gap-2 overflow-y-auto md:right-5">
      {list.map((n) => {
        const Icon =
          n.kind === 'error' ? CircleAlert : n.kind === 'update' ? RefreshCw : CheckCircle2
        return (
          <section
            key={n.key}
            role="status"
            className="pointer-events-auto rounded-xl border border-line bg-surface p-3 text-sm text-ink shadow-lift"
            onPointerEnter={() => pause(n.key)}
            onPointerLeave={() => schedule(n)}
            onFocus={() => pause(n.key)}
            onBlur={() => schedule(n)}
          >
            <div className="flex items-center gap-2">
              <Icon
                size={16}
                className={n.kind === 'error' ? 'text-danger' : 'text-brand-strong'}
              />
              <strong className="min-w-0 flex-1 truncate">{n.title}</strong>
              <button
                aria-label="关闭通知"
                className="cursor-pointer p-1 text-muted"
                onClick={() => dismissNotice(n.key)}
              >
                <X size={15} />
              </button>
            </div>
            {n.body && (
              <p className="mt-1 line-clamp-2 break-all text-[13px] text-ink-soft">{n.body}</p>
            )}
            {n.detail && (
              <details
                className="mt-2 text-xs text-muted"
                onToggle={(e) => (e.currentTarget.open ? pause(n.key) : schedule(n))}
              >
                <summary className="cursor-pointer">查看详情</summary>
                <pre className="mt-2 max-h-[25dvh] overflow-auto break-all whitespace-pre-wrap">
                  {n.detail}
                </pre>
              </details>
            )}
            <div className="mt-1 flex justify-end">
              <button
                className="cursor-pointer rounded-lg bg-surface-2 px-3 py-1.5 text-[13px] font-semibold text-brand-strong"
                onClick={() => {
                  dismissNotice(n.key)
                  n.action()
                }}
              >
                {n.label}
              </button>
            </div>
          </section>
        )
      })}
    </div>
  )
}
