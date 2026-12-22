import type { HTMLAttributes } from 'react'
import { cn } from './cn'

export function Card({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn('rounded-[18px] border border-line bg-surface shadow-card', className)}
      {...props}
    />
  )
}

/** 设置页里的分组：标题和说明在上面，内容放在卡片里。 */
export function Section({
  title,
  description,
  children,
  className,
}: {
  title: string
  description?: string
  children: React.ReactNode
  className?: string
}) {
  return (
    <section className={cn('space-y-3', className)}>
      <div className="px-1">
        <h3 className="text-[15px] font-bold">{title}</h3>
        {description && <p className="mt-0.5 text-[13px] text-muted">{description}</p>}
      </div>
      <Card className="divide-y divide-line">{children}</Card>
    </section>
  )
}

/** Section 里的一行：左边标题和说明，右边控件。 */
export function Row({
  label,
  hint,
  children,
  className,
}: {
  label: React.ReactNode
  hint?: React.ReactNode
  children?: React.ReactNode
  className?: string
}) {
  return (
    <div
      className={cn(
        'flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-3.5',
        className,
      )}
    >
      <div className="min-w-0 flex-1 basis-48">
        <div className="text-sm font-semibold">{label}</div>
        {hint && <div className="mt-0.5 text-[13px] text-muted">{hint}</div>}
      </div>
      {children && <div className="flex shrink-0 items-center gap-2">{children}</div>}
    </div>
  )
}
