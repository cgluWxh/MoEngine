import { useCallback, useEffect, useLayoutEffect, useState, type ReactNode } from 'react'
import { useNavigate } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Star,
  History,
  Boxes,
  Columns2,
  FileText,
  Maximize2,
  MessageSquare,
  Plus,
  Search,
  X,
} from 'lucide-react'
import { api } from '@/api/client'
import { client, type Overview, type Presentation } from './client'
import { AppPanel } from './AppPanel'
import { Conversation } from './Conversation'
import { QuoteLayer } from './AttachmentCards'
import { WorkspaceMenu } from './WorkspaceMenu'
import { RelatedActions } from './NewTask'
import { FloatingLayer, type ComposerHost } from './FloatingComposer'

export type Mode = 'chat' | 'split' | 'app'
export type Surface = { mode: Mode; apps: () => void; chat: () => void }
type Status = Pick<ComposerHost, 'cwd' | 'title' | 'model' | 'effort' | 'busy' | 'paused' | 'offline'>
type View = {
  chats: string[]
  id: string
  open: string[]
  active: string
  mode: Mode
  width: number
  seen: number
}
type Popup = 'apps' | 'chats' | 'relatedApps' | 'relatedChats'
const key = 'zerg.tabs.v1'
const mobile = () => matchMedia('(max-width:760px)').matches
const add = (items: string[], id: string) => (items.includes(id) ? items : [...items, id])
const uuid = /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/i
function initial(route: string): View {
  let view: View = { chats: [], id: '', open: [], active: '', mode: 'chat', width: 54, seen: -1 }
  try {
    const v = JSON.parse(localStorage.getItem(key) || 'null')
    if (Array.isArray(v?.chats) && Array.isArray(v.open))
      view = { ...view, ...v, chats: v.chats.filter((id: string) => uuid.test(id)) }
  } catch {
    /* disposable */
  }
  if (route && uuid.test(route) && route !== view.id) {
    view.id = route
    view.chats = add(view.chats, route)
    if (view.mode === 'app') view.mode = mobile() ? 'chat' : 'split'
  }
  if (!view.chats.includes(view.id)) view.id = view.chats.at(-1) || ''
  return view
}
// A global sequence is a delivery cursor, not a request to reopen everything
// in the database. Explicit tab switches never replay an old presentation.
export function reconcile(items: Presentation[], old: View, scope: string): View {
  const available = new Set(items.filter((t) => !t.unavailable).map((t) => t.resource))
  const open = old.open.filter((id) => available.has(id))
  let { active, mode, seen } = old
  for (const t of items) {
    if (t.standalone || t.seq <= old.seen) continue
    seen = Math.max(seen, t.seq)
    if (t.closed || t.unavailable || t.refresh || !scope || t.scope !== scope) continue
    if (old.seen < 0 && localStorage.getItem('zerg.view:' + scope)) {
      try {
        const prior = JSON.parse(localStorage.getItem('zerg.view:' + scope)!)
        if (prior.seen >= t.seq && !prior.open.includes(t.resource)) continue
      } catch {
        /* ignore obsolete views */
      }
    }
    // A first Ask from an independent app creates its association on confirmation.
    // Keep that already running frame instead of launching a second copy.
    if (active === 'app:' + t.appId && !open.includes(t.resource)) continue
    if (!open.includes(t.resource)) open.push(t.resource)
    active = t.resource
    mode = 'split'
  }
  if (!open.includes(active)) active = open.at(-1) || ''
  return { ...old, open, active, seen: Math.max(0, seen), mode: !active ? 'chat' : !old.id ? 'app' : mode }
}
export type ListProps = {
  id: string
  data: Overview
  pick: (id: string) => void
  refresh: () => void
  create: () => void
}
type Props = { route: string; surface: (s?: Surface) => void; list: (p: ListProps) => ReactNode }
export function Workbench({ route, surface, list }: Props) {
  const navigate = useNavigate(),
    cache = useQueryClient()
  const [view, setView] = useState(() => initial(route))
  const { chats, id, mode, width } = view
  // Keep unsent images only in the page, independently of the mounted conversation.
  const [images, storeImages] = useState<Record<string, string[]>>({})
  const [popup, show] = useState<Popup>()
  const [anchor, setAnchor] = useState<'left' | 'right'>('left')
  const [info, reportInfo] = useState<{ id: string; status: Status; revision?: number }>()
  const report = useCallback(
    (status: Status, revision?: number) => reportInfo({ id, status, revision }),
    [id],
  )
  const sessions = useQuery({
    queryKey: [client.base, 'sessions'],
    queryFn: client.list,
    refetchInterval: popup === 'chats' ? 5000 : false,
  })
  const library = useQuery({
    queryKey: ['lite-library'],
    queryFn: () => api<Presentation[]>('GET', '/api/lite/library'),
    staleTime: 0,
  })
  const refresh = useCallback(() => {
    void cache.invalidateQueries({ queryKey: [client.base, 'sessions'] })
  }, [cache])
  const sync = useCallback(() => {
    void cache.invalidateQueries({ queryKey: ['lite-library'] })
  }, [cache])
  const items = library.data ?? [],
    overview = sessions.data
  const current = overview?.items.find((s) => s.id === id)
  const scope = current?.scope || id
  const active = items.find((t) => t.resource === view.active && !t.unavailable)
  const tabs = view.open.flatMap((k) => items.filter((t) => t.resource === k && !t.unavailable))
  const linked = items.filter((t) => t.scope === scope && !t.unavailable)
  // A standalone frame may recommend a discussion from an earlier use of the
  // same project. It keeps its original grant; switching chats is not a launch.
  const uses = active?.projectId
    ? items.filter((t) => !t.standalone && !t.unavailable && t.projectId === active.projectId)
    : active
      ? [active]
      : []
  const defaults = uses.filter((t) => t.defaultData)
  const source = active?.standalone
    ? (defaults.filter((t) => t.scope === scope).at(-1) ?? defaults.at(-1) ?? active)
    : active
  const related =
    overview?.items.filter((s) =>
      (active?.standalone ? defaults : uses.filter((t) => t.scope === active?.scope)).some(
        (t) => t.scope === (s.scope || s.id),
      ),
    ) ?? []
  const status = info?.id === id ? info.status : undefined
  const change = useCallback((patch: Partial<View>) => setView((v) => ({ ...v, ...patch })), [])
  useLayoutEffect(() => {
    if (route && uuid.test(route))
      setView((v) =>
        v.id === route
          ? v
          : { ...v, id: route, chats: add(v.chats, route), mode: mobile() || !v.active ? 'chat' : 'split' },
      )
  }, [route])
  useEffect(() => {
    if (info?.revision !== undefined) {
      sync()
      refresh()
    }
  }, [info?.revision, sync, refresh])
  useEffect(() => {
    if (library.data && overview) setView((old) => reconcile(library.data, old, scope))
  }, [library.data, scope, !!overview])
  useLayoutEffect(() => {
    localStorage.setItem(key, JSON.stringify(view))
    if (id) localStorage.setItem('zerg.last', id)
    else localStorage.removeItem('zerg.last')
  }, [view])
  useEffect(() => {
    if (!popup) return
    sync()
    refresh()
    function esc(e: KeyboardEvent) {
      if (e.key === 'Escape' && !document.querySelector('dialog[open]')) show(undefined)
    }
    document.addEventListener('keydown', esc)
    return () => document.removeEventListener('keydown', esc)
  }, [popup, sync, refresh])
  useEffect(() => {
    if (current && !current.running && mode !== 'app' && !(mode === 'split' && mobile()))
      localStorage.setItem('zerg.read:' + id, String(current.at))
  }, [current?.at, current?.running, id, mode])
  useLayoutEffect(() => {
    const side = (next: 'chat' | 'app', menu: Popup) => {
      if (popup) {
        show(undefined)
        if (popup === menu && anchor === 'left') return
      }
      if (mobile() && (next === 'chat' ? id && mode !== 'chat' : active && mode === 'chat')) {
        change({ mode: next })
        return
      }
      // Desktop global navigation lives on the left, regardless of list type.
      setAnchor('left')
      show(menu)
    }
    surface({ mode: !id ? 'app' : mode, apps: () => side('app', 'apps'), chat: () => side('chat', 'chats') })
    return () => surface(undefined)
  }, [surface, id, mode, active, popup, change, anchor])
  useLayoutEffect(() => {
    document
      .querySelectorAll('.panel-tabs .current')
      .forEach((el) => el.scrollIntoView?.({ block: 'nearest', inline: 'nearest' }))
  }, [id, view.active, mode])
  function pick(next: string, fromComposer = false) {
    show(undefined)
    setView((v) => ({
      ...v,
      chats: add(v.chats, next),
      id: next,
      mode: mobile() || !v.active || (!fromComposer && v.mode === 'chat') ? 'chat' : 'split',
    }))
    navigate('/chat/' + next, { replace: true })
  }
  function create() {
    pick(crypto.randomUUID())
  }
  function closeChat(value: string) {
    storeImages((old) => {
      const next = { ...old }
      delete next[value]
      return next
    })
    const remaining = chats.filter((x) => x !== value)
    const next = value === id ? remaining[Math.min(chats.indexOf(id), remaining.length - 1)] || '' : id
    change({ chats: remaining, id: next, mode: next ? mode : active ? 'app' : 'chat' })
    if (value === id) navigate(next ? '/chat/' + next : '/apps', { replace: true })
  }
  function select(resource: string) {
    show(undefined)
    setView((v) => ({
      ...v,
      active: resource,
      open: add(v.open, resource),
      mode: v.id && !mobile() && v.mode !== 'app' ? 'split' : 'app',
    }))
  }
  function close(resource: string) {
    const open = view.open.filter((k) => k !== resource)
    change({
      open,
      active: resource === view.active ? open.at(-1) || '' : view.active,
      mode: open.length ? mode : 'chat',
    })
  }
  function expand(side: 'app' | 'chat') {
    if (!active || !id) {
      show(side === 'app' ? 'chats' : 'apps')
      return
    }
    change({ mode: mode === 'split' ? side : 'split' })
  }
  if (!overview || !library.data)
    return (
      <p className="z-loading">{sessions.error?.message || library.error?.message || '正在读取工作台…'}</p>
    )
  const currentID = source?.scope === scope ? id : source?.origin || ''
  const member = overview.items.find((s) => s.id === currentID)
  const ask: ComposerHost = {
    overview,
    session: currentID,
    scope: source?.scope || '',
    cwd: member?.cwd || overview.directory,
    title: member?.title || '新对话',
    busy: !!member?.running,
    paused: false,
    offline: false,
    model: localStorage.getItem('zerg.model') || 'opus',
    effort: localStorage.getItem('zerg.effort') || 'high',
    ...(currentID === id ? status : undefined),
    refresh: () => {
      refresh()
      sync()
    },
    pick: (target) => pick(target, true),
    intent: source?.id,
  }
  const blank = !active && !id
  return (
    <div
      className={`z-chat ${mode} lists-${anchor}`}
      style={{ '--panel-width': `${width}%` } as React.CSSProperties}
      onClickCapture={(event) => {
        const target = event.target as Element
        // Follow the resized divider in split mode. Nested lists keep their anchor.
        if (target.closest('.sessions') || !target.closest('.chat-tabs, .app-panel > header')) return
        const bounds = event.currentTarget.getBoundingClientRect()
        const button = target.closest('button')?.getBoundingClientRect()
        const x = event.detail || !button ? event.clientX : button.left + button.width / 2
        const right = mode === 'split' ? !!target.closest('.app-panel') : x > bounds.left + bounds.width / 2
        setAnchor(right ? 'right' : 'left')
      }}
    >
      <QuoteLayer>
        <FloatingLayer host={ask}>
          {id && (
            <Conversation
              key={id}
              id={id}
              api={client}
              overview={overview}
              refresh={refresh}
              report={report}
              images={images[id] ?? []}
              setImages={(update) =>
                storeImages((old) => ({
                  ...old,
                  [id]: typeof update === 'function' ? update(old[id] ?? []) : update,
                }))
              }
              create={create}
            >
              <ChatTabs
                create={create}
                view={view}
                overview={overview}
                status={status}
                pick={pick}
                closeChat={closeChat}
                show={show}
                expand={expand}
                select={select}
                linked={linked}
              />
            </Conversation>
          )}
          {active && (
            <AppPanel
              key="global-apps"
              panel={active}
              tabs={tabs}
              width={width}
              resize={(n) => change({ width: Math.max(32, Math.min(68, n)) })}
              full={mode === 'app'}
              visible={mode !== 'chat'}
              expand={() => expand('app')}
              select={select}
              close={close}
              related={() => show('relatedChats')}
              ask={ask}
            />
          )}
        </FloatingLayer>
      </QuoteLayer>
      {blank && (
        <div className="z-page">
          <h1>首页</h1>
          <button onClick={() => show('apps')}>展示记录</button>
          <button className="z-primary" onClick={create}>
            新对话
          </button>
          <div className="home-apps">
            {items
              .filter((t) => t.standalone && t.favorite)
              .map((t) => (
                <WorkspaceMenu app={t} items={items} overview={overview} select={select} key={t.resource}>
                  <button className="launcher" onClick={() => select(t.resource)}>
                    <Boxes size={24} />
                    <strong>{t.title}</strong>
                    <small>{t.name}</small>
                  </button>
                </WorkspaceMenu>
              ))}
          </div>
        </div>
      )}
      {popup && (
        <>
          <button className="list-mask" aria-label="关闭列表" onClick={() => show(undefined)} />
          {popup === 'chats' ? (
            list({ id, data: overview, pick, refresh, create })
          ) : (
            <Library
              key={popup}
              popup={popup}
              show={show}
              overview={overview}
              linked={linked}
              related={related}
              actions={
                popup === 'relatedChats' &&
                source &&
                !source.markdown && (
                  <RelatedActions
                    key={source.resource}
                    app={source}
                    overview={overview}
                    directory={status?.cwd || current?.cwd || member?.cwd || overview.directory}
                    onCreated={(next) => {
                      refresh()
                      sync()
                      pick(next, true)
                    }}
                  />
                )
              }
              items={items}
              select={select}
              pick={pick}
            />
          )}
        </>
      )}
    </div>
  )
}

type TabActions = {
  overview: Overview
  show: (popup?: Popup) => void
  pick: (id: string) => void
  select: (resource: string) => void
  linked: Presentation[]
}
function ChatTabs({
  create,
  view,
  overview,
  status,
  pick,
  closeChat,
  show,
  expand,
  select,
  linked,
}: TabActions & {
  create: () => void
  view: View
  status?: Status
  closeChat: (id: string) => void
  expand: (side: 'chat' | 'app') => void
}) {
  const { id, chats, mode } = view
  return (
    <header className="chat-tabs">
      <div className="panel-tabs">
        {chats.map((k) => {
          const s = overview.items.find((x) => x.id === k),
            title = s?.title || (k === id ? status?.title : '') || '新对话'
          return (
            <div className={k === id ? 'current' : ''} key={k}>
              <button onClick={() => pick(k)} aria-pressed={k === id} title={title + '\n' + (s?.cwd || '')}>
                <MessageSquare size={15} />
                <span>
                  {s?.running
                    ? '● '
                    : s?.failed
                      ? '! '
                      : s?.draft
                        ? '草稿 · '
                        : s && Number(localStorage.getItem('zerg.read:' + k) || s.at) < s.at
                          ? '• '
                          : ''}
                  {title}
                </span>
              </button>
              <button title={'关闭 ' + title} onClick={() => closeChat(k)}>
                <X size={13} />
              </button>
            </div>
          )
        })}
      </div>
      <button title="新建空白对话" onClick={create}>
        <Plus size={18} />
      </button>
      <button
        title="关联应用和文档"
        onClick={() => (linked.length === 1 ? select(linked[0].resource) : show('relatedApps'))}
      >
        <Boxes size={17} />
      </button>
      <button
        title={mode === 'chat' ? '分栏' : '全屏'}
        className="expand-panel"
        onClick={() => expand('chat')}
      >
        {mode === 'chat' ? <Columns2 size={16} /> : <Maximize2 size={16} />}
      </button>
    </header>
  )
}
function Library({
  actions,
  popup,
  show,
  overview,
  linked,
  related,
  items,
  select,
  pick,
}: TabActions & { actions: ReactNode; popup: Popup; related: Overview['items']; items: Presentation[] }) {
  const [filter, search] = useState('')
  const [home, setHome] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, fail] = useState('')
  const cache = useQueryClient()
  async function favorite(t: Presentation) {
    setSaving(true)
    fail('')
    try {
      await api('PUT', `/api/lite/apps/${encodeURIComponent(t.name)}/favorite`, {
        projectId: t.projectId,
        favorite: !t.favorite,
      })
      await cache.invalidateQueries({ queryKey: ['lite-library'] })
    } catch (e) {
      fail(e instanceof Error ? e.message : '保存失败')
    } finally {
      setSaving(false)
    }
  }
  const matches = (s: string) => s.toLowerCase().includes(filter.trim().toLowerCase())
  const choices =
    popup === 'relatedApps'
      ? linked
      : items
          .filter((t) => !t.unavailable && (home ? t.standalone && t.favorite : t.standalone || t.markdown))
          .sort((a, b) => (b.lastShown || 0) - (a.lastShown || 0))
  const appChoice = (t: Presentation) => {
    const owner = overview.items.find((s) => s.id === t.scope)
    const desc = t.standalone
      ? t.lastShown
        ? new Date(t.lastShown).toLocaleString()
        : '已登记 · 尚未展示'
      : [owner?.group || owner?.title, owner?.cwd || t.name].filter(Boolean).join(' · ')
    return matches(`${t.title} ${t.name} ${desc}`) ? (
      <div className="library-row" key={t.resource}>
        <WorkspaceMenu app={t} items={items} overview={overview} select={select}>
          <button onClick={() => select(t.resource)}>
            {t.markdown ? <FileText size={16} /> : <Boxes size={16} />}
            <span>
              {t.title}
              <small>{desc}</small>
            </span>
          </button>
        </WorkspaceMenu>
        {t.standalone && (
          <button
            className="favorite-app"
            title={`${t.favorite ? '取消收藏' : '收藏到首页'} ${t.title}`}
            disabled={saving}
            onClick={() => void favorite(t)}
          >
            <Star size={16} fill={t.favorite ? 'currentColor' : 'none'} />
          </button>
        )}
      </div>
    ) : null
  }
  return (
    <aside className="sessions library">
      <header>
        <strong>
          {home
            ? '首页'
            : popup === 'apps'
              ? '展示记录'
              : popup === 'relatedApps'
                ? '关联应用与文档'
                : '关联对话'}
        </strong>
        <button title="关闭列表" onClick={() => show(undefined)}>
          <X size={16} />
        </button>
      </header>
      {actions}
      {(popup !== 'relatedChats' || related.length > 0) && (
        <>
          <label>
            <Search size={15} />
            <input placeholder="搜索" value={filter} onChange={(e) => search(e.target.value)} />
          </label>
          <div className="library-items">
            {popup === 'relatedChats'
              ? related
                  .filter((s) => matches(s.title + ' ' + s.cwd))
                  .map((s) => (
                    <button key={s.id} onClick={() => pick(s.id)}>
                      <MessageSquare size={16} />
                      <span>
                        {s.title || '新对话'}
                        <small>{s.cwd}</small>
                      </span>
                    </button>
                  ))
              : choices.map(appChoice)}
          </div>
        </>
      )}
      {error && (
        <p className="z-error" role="alert">
          {error}
        </p>
      )}
      {popup === 'apps' && (
        <button
          className="favorite-link"
          onClick={() => {
            setHome(!home)
            search('')
            fail('')
          }}
        >
          {home ? <History size={15} /> : <Star size={15} />}
          {home ? '展示记录' : '首页'}
        </button>
      )}
      {popup === 'relatedChats' && <button onClick={() => show('chats')}>全部对话</button>}
      {popup === 'relatedApps' && <button onClick={() => show('apps')}>全部应用</button>}
    </aside>
  )
}
