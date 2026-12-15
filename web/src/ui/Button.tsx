import { forwardRef, type ButtonHTMLAttributes } from 'react'
import { Loader2 } from 'lucide-react'
import { cn } from './cn'

type Variant = 'primary' | 'soft' | 'ghost' | 'danger' | 'outline'

const variants: Record<Variant, string> = {
  primary: 'bg-brand text-white shadow-card hover:bg-brand-strong hover:shadow-lift',
  soft: 'bg-brand-soft text-ink-soft hover:bg-[#f3cfdc]',
  ghost: 'text-ink-soft hover:bg-surface-2',
  outline: 'border border-line-strong bg-surface text-ink-soft hover:bg-surface-2',
  danger: 'bg-danger text-white shadow-card hover:brightness-95',
}

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant
  size?: 'sm' | 'md'
  loading?: boolean
}

/** 触摸目标至少 40px（手机上 md 尺寸 44px）。按下时轻微缩小，禁用时变淡。 */
export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = 'soft', size = 'md', loading, disabled, className, children, ...props },
  ref,
) {
  return (
    <button
      ref={ref}
      disabled={disabled || loading}
      className={cn(
        'inline-flex shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-xl font-semibold whitespace-nowrap transition duration-150 select-none active:scale-[0.97] disabled:cursor-not-allowed disabled:opacity-50 disabled:active:scale-100',
        size === 'md' ? 'min-h-11 px-4 text-sm md:min-h-10' : 'min-h-9 px-3 text-[13px]',
        variants[variant],
        className,
      )}
      {...props}
    >
      {loading && <Loader2 className="size-4 animate-spin" aria-hidden />}
      {children}
    </button>
  )
})
