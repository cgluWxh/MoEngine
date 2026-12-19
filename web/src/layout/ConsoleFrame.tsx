import { useEffect, useState, type MouseEventHandler, type ReactNode } from 'react'
import { Link } from 'react-router'
import { Bell, Boxes, LogOut, MessageSquare, Settings2, ShieldCheck, UserRound } from 'lucide-react'
import { Brand, NavigationItem } from './Navigation'
import './console-frame.css'

interface Props {
  children: ReactNode
  notifications?: boolean
  admin?: boolean
  chat?: {
    mode?: 'chat' | 'app' | 'split'
    apps?: MouseEventHandler<HTMLAnchorElement>
    onClick?: MouseEventHandler<HTMLAnchorElement>
    quota?: ReactNode
  }
  account: { name: string; local?: boolean; logout: () => void }
  workspace?: boolean
}

export function ConsoleFrame({ children, notifications, admin, chat, account, workspace }: Props) {
  const [mobile, setMobile] = useState(() => matchMedia('(max-width: 760px)').matches)
  const [wide, setWide] = useState(() => {
    const saved = localStorage.getItem('console.nav') ?? localStorage.getItem('zerg.nav')
    return saved ? saved === 'wide' : true
  })
  useEffect(() => {
    const query = matchMedia('(max-width: 760px)')
    const resize = () => setMobile(query.matches)
    query.addEventListener('change', resize)
    return () => query.removeEventListener('change', resize)
  }, [])
  function toggle() {
    localStorage.setItem('console.nav', wide ? 'compact' : 'wide')
    setWide(!wide)
  }
  return (
    <div className={workspace ? 'console-frame workspace' : 'console-frame'}>
      <nav className={wide ? 'console-nav wide' : 'console-nav'} aria-label="主导航">
        {!mobile && (
          <div className="nav-brand">
            <Brand />
            <button aria-label={wide ? '收起导航' : '展开导航'} aria-expanded={wide} onClick={toggle} />
          </div>
        )}
        {notifications && <NavigationItem mobile={mobile} to="/notifications" icon={Bell} label="通知" />}
        <NavigationItem
          mobile={mobile}
          to="/apps"
          onClick={chat?.apps}
          active={chat?.mode && chat.mode !== 'chat'}
          icon={Boxes}
          label="应用"
        />
        {chat && (
          <NavigationItem
            mobile={mobile}
            to="/chat"
            icon={MessageSquare}
            label="对话"
            onClick={chat.onClick}
            active={chat.mode && (chat.mode === 'chat' || (!mobile && chat.mode === 'split'))}
          />
        )}
        {admin && <NavigationItem mobile={mobile} to="/admin" icon={ShieldCheck} label="管理" />}
        {!mobile && <div className="flex-1" />}
        {chat?.quota}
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
      </nav>
      {children}
    </div>
  )
}
