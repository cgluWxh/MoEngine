import { NavLink, Outlet, useLocation } from 'react-router'
import { AnimatePresence, motion } from 'motion/react'
import { Bell, Boxes, LogOut, ShieldCheck, UserCog } from 'lucide-react'
import { useMe } from '@/api/hooks'
import { loginRedirect } from '@/api/client'
import { cn } from '@/ui/cn'
import { Chip } from '@/ui/StatusBadge'

const items = [
  { to: '/notifications', label: '通知', icon: Bell },
  { to: '/apps', label: '应用', icon: Boxes },
  { to: '/settings', label: '设置', icon: UserCog },
]

export async function logout() {
  await fetch('/logout', { method: 'POST', credentials: 'same-origin', redirect: 'manual' }).catch(() => null)
  location.href = '/login'
}

export function Shell() {
  const me = useMe()
  const location = useLocation()
  // 切换一级页面时淡入；页面内部（应用列表 → 详情）自己处理过渡，不重放。
  const section = location.pathname.split('/')[1] ?? ''
  const nav = me.data?.is_admin ? [...items, { to: '/admin', label: '管理', icon: ShieldCheck }] : items

  if (me.isError) {
    loginRedirect()
    return null
  }

  return (
    <div className="min-h-dvh md:pl-60">
      {/* 电脑：左侧栏 */}
      <aside className="fixed inset-y-0 left-0 z-20 hidden w-60 flex-col border-r border-line bg-surface/80 p-4 backdrop-blur md:flex">
        <div className="mb-6 flex items-center gap-2.5 px-2 pt-2">
          <img src="/console/maskable-icon.png" alt="" className="size-8 rounded-xl shadow-card" />
          <span className="text-lg font-extrabold tracking-tight">MoEngine</span>
        </div>
        <nav className="flex flex-1 flex-col gap-1">
          {nav.map(({ to, label, icon: Icon }) => (
            <NavLink
              key={to}
              to={to}
              className={({ isActive }) =>
                cn(
                  'relative flex min-h-11 items-center gap-3 rounded-xl px-3 text-sm font-semibold transition-colors',
                  isActive ? 'text-brand-strong' : 'text-ink-soft hover:bg-surface-2',
                )
              }
            >
              {({ isActive }) => (
                <>
                  {isActive && <motion.span layoutId="side-active" className="absolute inset-0 rounded-xl bg-brand-soft" transition={{ type: 'spring', stiffness: 500, damping: 38 }} />}
                  <Icon className="relative size-[18px]" />
                  <span className="relative">{label}</span>
                </>
              )}
            </NavLink>
          ))}
        </nav>
        <div className="flex items-center gap-2.5 rounded-2xl border border-line bg-surface p-2.5 shadow-card">
          <div className="grid size-9 shrink-0 place-items-center rounded-full bg-brand-soft text-sm font-bold text-brand-strong">
            {(me.data?.username ?? '?').slice(0, 1).toUpperCase()}
          </div>
          <div className="min-w-0 flex-1">
            <div className="truncate text-sm font-semibold">{me.data?.username ?? '…'}</div>
            {me.data?.is_admin && <Chip className="mt-0.5">管理员</Chip>}
          </div>
          <button type="button" onClick={logout} aria-label="退出登录" className="grid size-9 cursor-pointer place-items-center rounded-xl text-muted transition hover:bg-surface-2 hover:text-ink active:scale-95">
            <LogOut className="size-[18px]" />
          </button>
        </div>
      </aside>

      <main className="mx-auto w-full max-w-6xl px-4 pt-[max(1.25rem,env(safe-area-inset-top))] pb-[calc(6.5rem+env(safe-area-inset-bottom))] md:px-8 md:pt-8 md:pb-10">
        <AnimatePresence mode="wait" initial={false}>
          <motion.div key={section} initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0, transition: { duration: 0.08 } }} transition={{ duration: 0.2, ease: 'easeOut' }}>
            <Outlet />
          </motion.div>
        </AnimatePresence>
      </main>

      {/* 手机：底部标签栏，留出底部安全区 */}
      <nav className="fixed inset-x-0 bottom-0 z-20 border-t border-line bg-surface/92 pb-[env(safe-area-inset-bottom)] shadow-[0_-4px_20px_rgb(var(--shadow-rgb)/8%)] backdrop-blur md:hidden">
        <div className="mx-auto grid max-w-md" style={{ gridTemplateColumns: `repeat(${nav.length}, minmax(0, 1fr))` }}>
          {nav.map(({ to, label, icon: Icon }) => (
            <NavLink key={to} to={to} className={({ isActive }) => cn('relative flex min-h-16 flex-col items-center justify-center gap-1 text-[11px] font-semibold transition-colors active:scale-95', isActive ? 'text-brand-strong' : 'text-muted')}>
              {({ isActive }) => (
                <>
                  {isActive && <motion.span layoutId="tab-active" className="absolute top-0 h-[3px] w-9 rounded-b-full bg-brand" transition={{ type: 'spring', stiffness: 500, damping: 38 }} />}
                  <Icon className="size-[22px]" />
                  {label}
                </>
              )}
            </NavLink>
          ))}
        </div>
      </nav>
    </div>
  )
}
