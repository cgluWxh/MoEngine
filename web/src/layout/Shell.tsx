import { useEffect, useState, useRef } from 'react'
import { Outlet, useLocation, useNavigate } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import {
  Bell,
  Bot,
  Boxes,
  MessageSquare,
  Rocket,
  Settings,
  ShieldCheck,
  LoaderCircle,
  X,
  Monitor,
  type LucideIcon,
} from 'lucide-react'
import { useMe } from '@/api/hooks'
import { api, loginRedirect } from '@/api/client'
import { ConsoleFrame } from './ConsoleFrame'
import { builtinApps, BuiltinRows } from '@/chat/BuiltinApps'
import { Entries, type Entry } from './Launcher'
import { QuotaRing } from './QuotaRing'
import { MachinePanel } from './MachinePanel'
import { useNodes } from './useNodes'
import './remote.css'

const base = '/api/v1/workbench/'
const views = ['已固定', '全部应用', '展示记录']
export async function logout() {
  await fetch('/logout', { method: 'POST', credentials: 'same-origin', redirect: 'manual' }).catch(
    () => null,
  )
  location.replace('/login')
}

export function Shell() {
  useEffect(() => {
    navigator.serviceWorker?.register('/console/sw.js', { scope: '/console/' }).catch(() => null)
  }, [])
  const me = useMe(),
    navigate = useNavigate(),
    loc = useLocation()
  const work = loc.pathname === '/workbench',
    previous = useRef('/apps')
  const [view, setView] = useState<number>()
  const [error, setError] = useState('')
  const [term, search] = useState('')
  const [left, setLeft] = useState(work || loc.pathname === '/notifications')
  const go = () => {
    if (!work) navigate('/workbench')
  }
  const remote = useNodes(work, go, setView, setError)
  const { scene, send, records, current, next, nodes, failed, chooser, choose, act } = remote
  const online = !!(nodes.length || current)
  const cloud = useQuery({
    queryKey: ['launcher'],
    queryFn: () => api<Entry[]>('GET', base + 'apps'),
    enabled: view !== undefined || !!scene?.empty || work,
  })
  const catalog = [...(cloud.data ?? []), ...remote.apps]
  const pinned = catalog.filter((t) => t.favorite)
  useEffect(() => {
    if (!work && (loc.pathname !== '/notifications' || online))
      previous.current = loc.pathname + loc.search
    setLeft(work || (!online && loc.pathname === '/notifications'))
    setView(undefined)
  }, [loc.pathname, loc.search])
  useEffect(() => {
    if (scene) {
      send('visibility', { visible: work && !next })
    }
  }, [work, scene, send, next])
  useEffect(() => {
    if (view === undefined) return
    search('')
    setError('')
    send('dismiss')
    if (view === 2) {
      if (!scene) {
        setView(0)
        return
      }
      send('history')
    }
    function esc(e: KeyboardEvent) {
      if (e.key === 'Escape') setView(undefined)
    }
    window.addEventListener('keydown', esc)
    return () => window.removeEventListener('keydown', esc)
  }, [view, !!scene, send])
  if (me.isError) {
    loginRedirect()
    return null
  }
  function open(id: string, node?: string) {
    act({ type: 'open', id }, node)
  }
  async function pin(item: Entry) {
    if (!item.url) {
      act({ type: 'pin', id: item.id, favorite: !item.favorite }, item.node)
      return
    }
    try {
      await api('PUT', base + 'apps/' + encodeURIComponent(item.id), { favorite: !item.favorite })
      await cloud.refetch()
    } catch {
      setError('固定失败，请刷新重试')
    }
  }
  function toolbar(mobile: boolean) {
    function tool(label: string, Icon: LucideIcon, click: () => void, active = false, dot = false) {
      return (
        <button
          className="lite-tool"
          title={label}
          aria-label={label}
          aria-pressed={active}
          onClick={click}
        >
          <Icon size={19} />
          <span>{label}</span>
          {dot && <i />}
        </button>
      )
    }
    function page(label: string, Icon: LucideIcon, path: string) {
      return tool(
        label,
        Icon,
        () => {
          setView(undefined)
          navigate(path)
        },
        loc.pathname.startsWith(path),
      )
    }
    const notification = page('通知', Bell, '/notifications')
    const apps = tool(
      '资源库',
      Boxes,
      () => {
        if (view !== undefined) {
          setView(undefined)
          return
        }
        if (scene && !work && scene.visible === 'apps') {
          go()
          return
        }
        if (scene && mobile && work && scene.visible !== 'apps' && !scene.empty && !next && !failed)
          send('apps')
        else setView(0)
      },
      view !== undefined || (mobile && work && scene?.visible === 'apps'),
    )
    return (
      <>
        <div className="capsule">
          {mobile && !left ? (
            <button
              className="sphere"
              aria-label="返回工作台"
              onClick={() => {
                setLeft(true)
                navigate(online ? '/workbench' : '/notifications')
              }}
            >
              {online ? <Bot size={23} /> : <Boxes size={19} />}
              {scene?.attention && <i />}
            </button>
          ) : online ? (
            <>
              {tool(
                '对话',
                MessageSquare,
                () => {
                  setView(undefined)
                  if (next) {
                    go()
                    return
                  }
                  if (!work && (scene?.visible === 'chat' || scene?.menu === 'chat')) {
                    go()
                    return
                  }
                  act({ type: 'chat' })
                },
                work && (mobile ? scene?.visible === 'chat' : scene?.menu === 'chat'),
                scene?.attention,
              )}
              {apps}
              <QuotaRing
                quota={scene?.quota}
                onOpen={() => {
                  setView(undefined)
                  go()
                  send('dismiss')
                  choose(true)
                }}
              />
            </>
          ) : (
            <>
              {notification}
              {apps}
            </>
          )}
        </div>
        <div className="capsule platform-tools">
          {mobile && left ? (
            <button
              className="sphere"
              aria-label="返回平台"
              onClick={() => {
                setLeft(false)
                setView(undefined)
                navigate(
                  previous.current === '/notifications' && !online ? '/apps' : previous.current,
                )
              }}
            >
              <Settings size={22} />
            </button>
          ) : (
            <>
              {online && notification}
              {page('部署', Rocket, '/apps')}
              {page('设置', Settings, '/settings')}
              {me.data?.is_admin && page('管理', ShieldCheck, '/admin')}
            </>
          )}
        </div>
      </>
    )
  }
  const builtins = view === 1 ? builtinApps(term) : []
  const entries = (view === 2 ? records : view === 1 ? catalog : pinned).filter((t) =>
    t.title.toLowerCase().includes(term.trim().toLowerCase()),
  )
  const connecting = !!next || (remote.pending && !current)
  return (
    <ConsoleFrame
      workspace={work}
      account={{ name: me.data?.username ?? '…', logout }}
      toolbar={toolbar}
    >
      <div className="remote-stage" hidden={!work}>
        {remote.frames}
        {work && chooser && current && scene && !next && !failed && !remote.pairing && (
          <MachinePanel
            key={current.key}
            name={remote.label(current.node)}
            connection={current.node.id === remote.near ? '已连接 · 直连' : '已连接 · 远程'}
            quota={scene.quota}
            defaults={scene.defaults}
            close={() => choose(false)}
            settings={() => act({ type: 'preferences' })}
            save={(defaults) =>
              new Promise<void>((resolve, reject) => {
                const { port1, port2 } = new MessageChannel()
                const timeout = window.setTimeout(() => {
                  port1.close()
                  reject()
                }, 10000)
                port1.onmessage = ({ data }) => {
                  clearTimeout(timeout)
                  port1.close()
                  if (data === true) resolve()
                  else reject()
                }
                current.frame.current?.contentWindow?.postMessage(
                  { type: 'moe.defaults', defaults },
                  current.origin,
                  [port2],
                )
              })
            }
          >
            {nodes.some((n) => n.id !== current.node.id) && (
              <section className="machine-switch">
                <h2>切换机器</h2>
                {nodes.map((n) => (
                  <button
                    key={n.id}
                    aria-pressed={n.id === current.node.id}
                    onClick={() => (n.id === current.node.id ? choose(false) : remote.connect(n))}
                  >
                    <Monitor size={16} />
                    <span>{remote.label(n)}</span>
                    <small>
                      {n.id === remote.near ? '直连' : '远程'}
                      {n.id === current.node.id && ' ✓'}
                    </small>
                  </button>
                ))}
              </section>
            )}
          </MachinePanel>
        )}
        {!remote.pairing && (!scene || next || failed) && (
          <section className="remote-fallback">
            {connecting && !chooser ? (
              <>
                <p>
                  <LoaderCircle className="inline animate-spin" size={17} /> 正在连接
                  {next ? remote.label(next.node) : '工作台'}…
                </p>
                {next && <button onClick={remote.cancel}>取消</button>}
              </>
            ) : (
              <>
                <h2>
                  {failed ? '工作台连接中断' : nodes.length ? '选择工作台' : '暂时没有在线工作台'}{' '}
                  <button
                    onClick={() => {
                      choose(false)
                      navigate(previous.current)
                    }}
                  >
                    返回
                  </button>
                </h2>
                {!nodes.length && <p>请确认电脑上的 moe zergit 正在运行并已授权连接此账号。</p>}
                {nodes.map((n) => (
                  <div className="launch-row" key={n.id}>
                    <button
                      onClick={() => {
                        if (current?.node.id === n.id && !failed) {
                          choose(false)
                          return
                        }
                        remote.connect(n)
                      }}
                    >
                      <Monitor size={17} />
                      {remote.label(n)}{' '}
                      <small>
                        {n.id === current?.node.id && !failed ? '当前 · ' : ''}
                        {n.id === remote.near ? '直连' : '远程'} · {n.id.slice(0, 6)}
                      </small>
                    </button>
                  </div>
                ))}
                {(failed || !nodes.length) && <button onClick={remote.retry}>重新连接</button>}
              </>
            )}
          </section>
        )}
        {error && view === undefined && (
          <button
            className="absolute top-3 left-3 rounded-lg bg-white p-3 shadow"
            onClick={() => setError('')}
          >
            {error} ×
          </button>
        )}
      </div>
      {!work && (
        <main className="mx-auto w-full min-w-0 max-w-6xl px-4 pt-[max(1.25rem,env(safe-area-inset-top))] pb-[calc(6.5rem+env(safe-area-inset-bottom))] md:px-8 md:pt-8 md:pb-10">
          <Outlet />
        </main>
      )}
      {view !== undefined && (
        <>
          <button
            className="remote-mask"
            aria-label="关闭资源库"
            onClick={() => setView(undefined)}
          />
          <aside className="remote-list">
            <header>
              {views.map((v, i) =>
                i === 2 && (!scene || failed) ? null : (
                  <button key={v} aria-pressed={view === i} onClick={() => setView(i)}>
                    {v}
                  </button>
                ),
              )}
              <button title="关闭" onClick={() => setView(undefined)}>
                <X size={17} />
              </button>
            </header>
            <input
              placeholder={view === 2 ? '搜索展示记录' : '搜索应用'}
              value={term}
              onChange={(e) => search(e.target.value)}
            />
            <div className="overflow-auto">
              {view !== 0 && (
                <button
                  className="w-full p-3 text-left text-sm"
                  onClick={() => act({ type: 'files' })}
                >
                  打开文件
                </button>
              )}
              <Entries
                items={entries}
                open={open}
                pin={view === 2 ? undefined : pin}
                download={(item) => act({ type: 'download', id: item.id }, item.node)}
              />
              <BuiltinRows apps={builtins} open={(id) => act({ type: 'files', id })} />
              {error || cloud.error?.message}
              {!entries.length && !builtins.length && (
                <p>
                  {view === 0 ? (
                    <button onClick={() => setView(1)}>还没有固定应用，查看全部应用</button>
                  ) : (
                    '暂无匹配项'
                  )}
                </p>
              )}
            </div>
          </aside>
        </>
      )}
    </ConsoleFrame>
  )
}
