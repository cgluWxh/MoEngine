import type { MouseEventHandler } from 'react'
import { NavLink } from 'react-router'
import { motion, useReducedMotion } from 'motion/react'
import type { LucideIcon } from 'lucide-react'
import { cn } from '@/ui/cn'

export function Brand() {
  return (
    <>
      <img
        src="/console/maskable-icon.png"
        alt=""
        className="size-8 shrink-0 rounded-xl shadow-card"
      />
      <span className="text-lg font-extrabold tracking-tight">MoEngine</span>
    </>
  )
}

interface ItemProps {
  to: string
  label: string
  icon: LucideIcon
  mobile?: boolean
  active?: boolean
  onClick?: MouseEventHandler<HTMLAnchorElement>
}

export function NavigationItem({ to, label, icon: Icon, mobile, active, onClick }: ItemProps) {
  const reduced = useReducedMotion()
  return (
    <NavLink
      to={to}
      title={label}
      aria-label={label}
      onClick={onClick}
      className={({ isActive }) =>
        cn(
          'relative flex items-center font-semibold transition-colors active:scale-95',
          mobile
            ? 'min-h-16 flex-col justify-center gap-1 text-[11px]'
            : 'min-h-11 gap-3 rounded-xl px-3 text-sm',
          (active ?? isActive)
            ? 'text-brand-strong'
            : mobile
              ? 'text-muted'
              : 'text-ink-soft hover:bg-surface-2',
        )
      }
    >
      {({ isActive }) => (
        <>
          {(active ?? isActive) && (
            <motion.span
              layoutId={
                reduced || active !== undefined ? undefined : mobile ? 'tab-active' : 'side-active'
              }
              className={
                mobile
                  ? 'absolute top-0 h-[3px] w-9 rounded-b-full bg-brand'
                  : 'absolute inset-0 rounded-xl bg-brand-soft'
              }
              transition={{ type: 'spring', stiffness: 500, damping: 38 }}
            />
          )}
          <Icon className={mobile ? 'size-[22px]' : 'relative size-[18px]'} />
          <span className="relative">{label}</span>
        </>
      )}
    </NavLink>
  )
}
