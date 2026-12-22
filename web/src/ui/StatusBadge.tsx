import { cn } from './cn'
import type { AppInfo, AppState } from '@/api/types'

interface Look {
  label: string
  tone: 'ok' | 'warn' | 'danger' | 'idle'
  pulse?: boolean
}

const states: Record<string, Look> = {
  running: { label: '运行中', tone: 'ok' },
  starting: { label: '启动中', tone: 'warn', pulse: true },
  backoff: { label: '等待重启', tone: 'warn', pulse: true },
  stopping: { label: '停止中', tone: 'warn', pulse: true },
  failed: { label: '已失败', tone: 'danger' },
  stopped: { label: '已停止', tone: 'idle' },
  unknown: { label: '未知', tone: 'idle' },
}

const tones = {
  ok: { dot: 'bg-ok', chip: 'bg-ok-soft text-ok' },
  warn: { dot: 'bg-warn', chip: 'bg-warn-soft text-warn' },
  danger: { dot: 'bg-danger', chip: 'bg-danger-soft text-danger' },
  idle: { dot: 'bg-muted/50', chip: 'bg-brand-soft text-ink-soft' },
}

/** 一个应用现在该怎么显示：加载失败 / 已禁用 / 进程状态 / 静态应用。 */
export function appLook(
  app: Pick<
    AppInfo,
    'load_failed' | 'enabled' | 'status' | 'kind' | 'error' | 'managed' | 'external'
  >,
): Look {
  if (app.load_failed) return { label: '加载失败', tone: 'danger' }
  if (!app.enabled) return { label: '已禁用', tone: 'idle' }
  const state: AppState = app.status.state
  if (state && states[state]) return states[state]
  if (app.error) return { label: '配置有误', tone: 'warn' }
  return { label: app.kind === 'static' ? '静态' : app.external ? '代理' : '就绪', tone: 'ok' }
}

export function StatusDot({ look, className }: { look: Look; className?: string }) {
  return (
    <span
      className={cn(
        'inline-block size-2.5 shrink-0 rounded-full',
        tones[look.tone].dot,
        look.pulse && 'animate-[breathe_1.4s_ease-in-out_infinite]',
        className,
      )}
      aria-hidden
    />
  )
}

export function StatusBadge({ look }: { look: Look }) {
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-semibold',
        tones[look.tone].chip,
      )}
    >
      <StatusDot look={look} className="size-1.5" />
      {look.label}
    </span>
  )
}

/** 需要关注的状态排在前面。 */
export const attention = (look: Look) => (look.tone === 'danger' ? 0 : look.tone === 'warn' ? 1 : 2)

export function Chip({
  children,
  tone = 'idle',
  className,
}: {
  children: React.ReactNode
  tone?: 'idle' | 'ok' | 'warn' | 'danger'
  className?: string
}) {
  return (
    <span
      className={cn(
        'inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-semibold',
        tones[tone].chip,
        className,
      )}
    >
      {children}
    </span>
  )
}
