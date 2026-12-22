import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'
import { Link } from 'react-router'
import { Bell, Boxes, LogOut, Settings2, ShieldCheck, UserRound } from 'lucide-react'
import { Brand, NavigationItem } from './Navigation'
import './console-frame.css'

interface Props {
  children: ReactNode
  notifications?: boolean
  admin?: boolean
  toolbar?: (mobile: boolean) => ReactNode
  account: { name: string; local?: boolean; logout: () => void }
  workspace?: boolean
}

export function ConsoleFrame({
  children,
  notifications,
  admin,
  toolbar,
  account,
  workspace,
}: Props) {
  const [mobile, setMobile] = useState(() => matchMedia('(max-width: 760px)').matches)
  const [wide, setWide] = useState(() => {
    const saved = localStorage.getItem('console.nav') ?? localStorage.getItem('zergit.nav')
    return saved ? saved === 'wide' : !workspace
  })
  useEffect(() => {
    const query = matchMedia('(max-width: 760px)')
    const resize = () => setMobile(query.matches)
    query.addEventListener('change', resize)
    return () => query.removeEventListener('change', resize)
  }, [])
  const [{ height, top }, setBounds] = useState({ height: 0, top: 0 })
  useEffect(() => {
    if (!mobile || !navigator.maxTouchPoints || window !== parent) return
    const viewport = window.visualViewport
    const keyboard = (
      navigator as Navigator & { virtualKeyboard?: EventTarget & { boundingRect: DOMRectReadOnly } }
    ).virtualKeyboard
    let width = innerWidth,
      baseline = innerHeight
    function resize() {
      if (Math.abs(innerWidth - width) > 40) {
        width = innerWidth
        baseline = innerHeight
      }
      baseline = Math.max(baseline, innerHeight)
      const h = viewport?.height ?? innerHeight
      const inset = keyboard?.boundingRect.height ?? 0
      const shrunk =
        baseline - h > Math.max(120, baseline * 0.18) && Math.abs((viewport?.scale ?? 1) - 1) < 0.05
      // Focusing a fixed input can pan the visual viewport independently of resize.
      const height = inset || shrunk ? Math.round(Math.min(h, inset ? baseline - inset : h)) : 0
      const top = height ? Math.max(0, Math.round(viewport?.offsetTop ?? 0)) : 0
      setBounds((old) => (old.height === height && old.top === top ? old : { height, top }))
    }
    resize()
    window.addEventListener('resize', resize)
    viewport?.addEventListener('resize', resize)
    viewport?.addEventListener('scroll', resize)
    keyboard?.addEventListener('geometrychange', resize)
    return () => {
      window.removeEventListener('resize', resize)
      viewport?.removeEventListener('resize', resize)
      viewport?.removeEventListener('scroll', resize)
      keyboard?.removeEventListener('geometrychange', resize)
      setBounds({ height: 0, top: 0 })
    }
  }, [mobile])
  function toggle() {
    localStorage.setItem('console.nav', wide ? 'compact' : 'wide')
    setWide(!wide)
  }
  return (
    <div
      className={workspace ? 'console-frame workspace' : 'console-frame'}
      style={
        workspace && mobile && height
          ? ({
              position: 'fixed',
              insetInline: 0,
              top,
              height,
              minHeight: 0,
              '--work-top': `${top}px`,
              '--work-height': `${height}px`,
            } as CSSProperties)
          : undefined
      }
    >
      <nav
        style={mobile && height ? { display: 'none' } : undefined}
        className={wide ? 'console-nav wide' : 'console-nav'}
        aria-label={toolbar ? '工作台工具栏' : '主导航'}
      >
        {!mobile && (
          <div className="nav-brand">
            <Brand />
            <button
              aria-label={wide ? '收起导航' : '展开导航'}
              aria-expanded={wide}
              onClick={toggle}
            />
          </div>
        )}
        {toolbar ? (
          toolbar(mobile)
        ) : (
          <>
            {notifications && (
              <NavigationItem mobile={mobile} to="/notifications" icon={Bell} label="通知" />
            )}
            <NavigationItem mobile={mobile} to="/apps" icon={Boxes} label="应用" />
            {admin && (
              <NavigationItem mobile={mobile} to="/admin" icon={ShieldCheck} label="管理" />
            )}
            {!mobile && <div className="flex-1" />}
            <NavigationItem mobile={mobile} to="/settings" icon={Settings2} label="设置" />
            {!mobile && (
              <div className="nav-account">
                <Link to="/settings" title={account.name} aria-label={`${account.name} · 账号设置`}>
                  {account.local ? <UserRound size={18} /> : account.name.slice(0, 1).toUpperCase()}
                </Link>
                <div className="nav-caption min-w-0 flex-1">
                  <div className="truncate text-sm font-semibold">{account.name}</div>
                  {admin && <small className="text-brand-strong">管理员</small>}
                </div>
                <button className="nav-caption" onClick={account.logout} aria-label="退出登录">
                  <LogOut size={17} />
                </button>
              </div>
            )}
          </>
        )}
      </nav>
      {children}
    </div>
  )
}
