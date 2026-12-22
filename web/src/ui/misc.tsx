import { useState, type ReactNode } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from './Button'
import { Modal } from './Modal'
import { cn } from './cn'
import { toast } from './toast'

export function Skeleton({ className }: { className?: string }) {
  return <div className={cn('skeleton rounded-xl', className)} aria-hidden />
}

export function EmptyState({
  icon,
  title,
  hint,
  action,
}: {
  icon?: ReactNode
  title: string
  hint?: ReactNode
  action?: ReactNode
}) {
  return (
    <div className="flex flex-col items-center gap-3 px-6 py-14 text-center">
      {icon && (
        <div className="grid size-14 place-items-center rounded-2xl bg-brand-soft text-brand-strong">
          {icon}
        </div>
      )}
      <div className="text-base font-bold">{title}</div>
      {hint && <div className="max-w-sm text-sm text-muted">{hint}</div>}
      {action}
    </div>
  )
}

/** 复制到剪贴板；非 https 页面里 clipboard 不可用时退回到选中文字的方式。 */
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const area = document.createElement('textarea')
    area.value = text
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    area.select()
    const ok = document.execCommand('copy')
    area.remove()
    return ok
  }
}

export function CopyButton({
  text,
  label = '复制',
  className,
}: {
  text: string
  label?: string
  className?: string
}) {
  const [done, setDone] = useState(false)
  return (
    <Button
      variant="soft"
      size="sm"
      className={className}
      onClick={async () => {
        if (await copyText(text)) {
          setDone(true)
          toast('已复制')
          setTimeout(() => setDone(false), 1600)
        } else toast.error('复制失败，请手动选中文字复制')
      }}
    >
      {done ? <Check className="size-4 text-ok" /> : <Copy className="size-4" />}
      {done ? '已复制' : label}
    </Button>
  )
}

/** 危险操作的确认：要输入名字才能点。 */
export function TypeToConfirm({
  open,
  onOpenChange,
  title,
  description,
  name,
  action,
  onConfirm,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description: ReactNode
  name: string
  action: string
  onConfirm: () => Promise<unknown>
}) {
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  return (
    <Modal
      open={open}
      onOpenChange={(next) => {
        if (!busy) {
          setTyped('')
          onOpenChange(next)
        }
      }}
      title={title}
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={busy}>
            取消
          </Button>
          <Button
            variant="danger"
            disabled={typed !== name}
            loading={busy}
            onClick={async () => {
              setBusy(true)
              try {
                await onConfirm()
                setTyped('')
                onOpenChange(false)
              } catch (err) {
                toast.error(err)
              } finally {
                setBusy(false)
              }
            }}
          >
            {action}
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-sm text-ink-soft">
        <div>{description}</div>
        <label className="block">
          <span className="mb-1.5 block text-[13px] text-muted">
            输入{' '}
            <code className="rounded bg-surface-2 px-1.5 py-0.5 font-mono text-ink">{name}</code>{' '}
            确认
          </span>
          <input
            value={typed}
            onChange={(e) => setTyped(e.target.value)}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            className="h-11 w-full rounded-xl border border-line-strong bg-white px-3 font-mono outline-none focus:border-brand focus:ring-4 focus:ring-brand/15"
          />
        </label>
      </div>
    </Modal>
  )
}

/** 带标签的输入框 */
export function Field({
  label,
  hint,
  children,
}: {
  label: string
  hint?: string
  children: ReactNode
}) {
  return (
    <label className="block">
      <span className="mb-1.5 block text-[13px] font-semibold text-ink-soft">{label}</span>
      {children}
      {hint && <span className="mt-1 block text-xs text-muted">{hint}</span>}
    </label>
  )
}

export const inputClass =
  'h-11 w-full rounded-xl border border-line-strong bg-white px-3 text-sm outline-none transition placeholder:text-muted/70 focus:border-brand focus:ring-4 focus:ring-brand/15 disabled:bg-surface-2 disabled:text-muted md:h-10'

/** 几个选项里选一个（访问模式）；选中的底色会滑过去。 */
export function Segmented<T extends string>({
  value,
  options,
  onChange,
  disabled,
}: {
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
  disabled?: boolean
}) {
  return (
    <div
      role="radiogroup"
      className={cn('inline-flex rounded-xl bg-surface-2 p-1', disabled && 'opacity-60')}
    >
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={value === o.value}
          disabled={disabled}
          onClick={() => onChange(o.value)}
          className={cn(
            'min-h-9 cursor-pointer rounded-lg px-3.5 text-[13px] font-semibold transition duration-200 disabled:cursor-not-allowed',
            value === o.value
              ? 'bg-surface text-brand-strong shadow-card'
              : 'text-muted hover:text-ink-soft',
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}
