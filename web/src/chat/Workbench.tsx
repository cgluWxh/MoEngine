import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { DropdownMenu } from 'radix-ui'
import { useChatNotices } from '@/layout/chatNotices'
import { useNavigate } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Star,
  Download,
  FolderOpen,
  MoreHorizontal,
  EyeOff,
  CircleAlert,
  LoaderCircle,
  CircleCheck,
  PencilLine,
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
import { OpenChatFile } from './ChatFiles'
import { handoffPlayback } from './shared'
import { ManageFiles } from './Composer'
import { DirectoryPicker } from './DirectoryPicker'
import { toast } from '@/ui/toast'
import {
  client,
  downloadURL,
  displayPath,
  type Overview,
  type Presentation,
  type Session,
} from './client'
import { AppPanel } from './AppPanel'
import { Conversation } from './Conversation'
import { QuoteLayer } from './AttachmentCards'
import { builtinApps, BuiltinRows } from './BuiltinApps'
import {
  useSelectedResource,
  beginDiscussion,
  showResource,
  stageRefresh,
  type ShowRequest,
} from './shared'
import { WorkspaceWindow } from './WorkspaceWindow'
import { WorkspaceMenu } from './WorkspaceMenu'
import { RelatedActions } from './NewTask'
import { pack } from './attachments'
import { resourceChoices } from './resourceChoices'
import { FloatingLayer, type ComposerHost } from './FloatingComposer'

export type Mode = 'chat' | 'split' | 'app'
export type Surface = {
  visible?: 'apps' | 'chat'
  menu?: 'apps' | 'chat'
  attention: boolean
  apps: () => void
  chat: () => void
}
type Status = Pick<
  ComposerHost,
  'cwd' | 'title' | 'model' | 'effort' | 'busy' | 'paused' | 'offline'
>
type View = {
  chats: string[]
  id: string
  open: string[]
  active: string
  mode: Mode
  width: number
  seen: number
}
type Popup = 'apps' | 'chats' | 'workspace' | 'relatedChats'

export function toolAction(
  next: 'chat' | 'apps',
  popup: Popup | undefined,
  visible: Surface['visible'],
  canSwitch: boolean,
) {
  const menu = next === 'apps' ? 'apps' : 'chats'
  if (popup === menu) return 'close'
  if (canSwitch && next !== visible) return 'switch'
  return menu
}
const key = 'zergit.tabs.v1'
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
    if (t.directed || t.closed || t.unavailable || t.refresh || !scope || t.scope !== scope)
      continue
    if (old.seen < 0 && localStorage.getItem('zergit.view:' + scope)) {
      try {
        const prior = JSON.parse(localStorage.getItem('zergit.view:' + scope)!)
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
  return {
    ...old,
    open,
    active,
    seen: Math.max(0, seen),
    mode: !active ? 'chat' : !old.id ? 'app' : mode,
  }
}
export type ListProps = {
  workspace: (scope: string) => void
  id: string
  data: Overview
  pick: (id: string) => void
  refresh: () => void
  create: () => void
}
type Props = {
  core?: string
  route: string
  surface: (s?: Surface) => void
  list: (p: ListProps) => ReactNode
}
export function Workbench({ core, route, surface, list }: Props) {
  const downloadFrame = useRef<HTMLIFrameElement>(null)
  const navigate = useNavigate(),
    cache = useQueryClient()
  const [view, setView] = useState(() => initial(route))
  const { chats, id, mode, width } = view
  // Keep unsent images only in the page, independently of the mounted conversation.
  const [images, storeImages] = useState<Record<string, File[]>>({})
  const [popup, setPopup] = useState<Popup>()
  const [picker, setPicker] = useState<{ handler: string; cwd?: string; session?: string }>()
  const [background, setBackground] = useState(false)
  const show = useCallback(
    (next?: Popup) => {
      if (core && next === 'apps') {
        setPopup(undefined)
        parent.postMessage({ type: 'moe.launcher' }, core)
      } else setPopup(next)
    },
    [core],
  )
  const [anchor, setAnchor] = useState<'left' | 'right'>('left')
  const [info, reportInfo] = useState<{ id: string; status: Status; revision?: number }>()
  const report = useCallback(
    (status: Status, revision?: number) => reportInfo({ id, status, revision }),
    [id],
  )
  const sessions = useQuery({
    queryKey: [client.base, 'sessions'],
    queryFn: client.list,
    refetchInterval: (query) =>
      popup === 'chats' || query.state.data?.items.some((s) => s.running && chats.includes(s.id))
        ? 5000
        : false,
  })
  const library = useQuery({
    queryKey: ['lite-library'],
    queryFn: () => api<Presentation[]>('GET', '/api/lite/library'),
    // Without a selected conversation there is no workspace revision stream.
    refetchInterval: !id && view.open.length ? 5000 : false,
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
  useSelectedResource(active?.resource ?? '')
  const tabs = view.open.flatMap((k) => items.filter((t) => t.resource === k && !t.unavailable))
  const [windowScope, inspect] = useState('')
  function workspace(key: string) {
    inspect(key)
    sync()
    show('workspace')
  }
  const hasWorkspace =
    Boolean(current?.scope) || items.some((t) => t.scope === scope && !t.handler && !t.standalone)
  const hasResources = hasWorkspace || items.some((t) => t.scope === scope && !t.standalone)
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
  const relatedUses =
    active?.handler && active.resourceId
      ? items.filter((t) => t.resourceId === active.resourceId)
      : active?.standalone
        ? defaults
        : uses.filter((t) => t.scope === active?.scope)
  const scopes = new Set(relatedUses.map((t) => t.scope))
  const related =
    overview?.items
      .filter((s) => scopes.has(s.scope || s.id) || active?.discussions?.includes(s.id))
      .sort((a, b) => Number((b.scope || b.id) === scope) - Number((a.scope || a.id) === scope)) ??
    []
  const status = info?.id === id ? info.status : undefined
  const change = useCallback((patch: Partial<View>) => setView((v) => ({ ...v, ...patch })), [])
  useLayoutEffect(() => {
    if (route && uuid.test(route))
      setView((v) =>
        v.id === route
          ? v
          : {
              ...v,
              id: route,
              chats: add(v.chats, route),
              mode: mobile() || !v.active ? 'chat' : 'split',
            },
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
  useEffect(() => {
    function receive(event: Event) {
      const m = (event as CustomEvent<ShowRequest>).detail
      const syncPanel = async () => {
        await cache.invalidateQueries({ queryKey: ['lite-library'] })
        const panel = cache
          .getQueryData<Presentation[]>(['lite-library'])
          ?.find((t) => t.resource === m.resource)
        if (!panel || panel.id !== m.intent || panel.unavailable || Date.now() > m.deadline)
          throw Error('Resource unavailable or presentation superseded.')
        return panel
      }
      if (m.op === 'refresh') {
        void stageRefresh(m, syncPanel).catch(() => {})
        return
      }
      void showResource(m, async () => {
        const panel = await syncPanel()
        setView((v) => ({
          ...v,
          active: m.resource,
          open: add(v.open, m.resource),
          mode: v.id ? 'split' : 'app',
        }))
        return panel
      }).catch(() => {})
    }
    window.addEventListener('moe.show', receive)
    return () => window.removeEventListener('moe.show', receive)
  }, [cache])
  useLayoutEffect(() => {
    localStorage.setItem(key, JSON.stringify(view))
    if (id) localStorage.setItem('zergit.last', id)
    else localStorage.removeItem('zergit.last')
  }, [view])
  useEffect(() => {
    if (!popup) return
    sync()
    refresh()
    function esc(e: KeyboardEvent) {
      if (e.key === 'Escape' && !e.defaultPrevented && !document.querySelector('dialog:modal'))
        show(undefined)
    }
    function outside(e: Event) {
      const el = e.target as Element
      if (el.closest('.console-nav') && !el.closest('.lite-tool[aria-expanded]')) show(undefined)
    }
    document.addEventListener('click', outside, true)
    document.addEventListener('keydown', esc)
    return () => {
      document.removeEventListener('click', outside, true)
      document.removeEventListener('keydown', esc)
    }
  }, [popup, sync, refresh])
  useEffect(() => {
    for (const s of overview?.items ?? []) {
      if (!chats.includes(s.id)) continue
      const key = 'zergit.read:' + s.id
      if (s.running && !localStorage.getItem(key)) localStorage.setItem(key, '0')
      if (
        !background &&
        s.id === id &&
        !s.running &&
        mode !== 'app' &&
        !(mode === 'split' && mobile())
      )
        localStorage.setItem(key, String(s.at))
    }
  }, [overview, chats, id, mode, background])
  const visible = mode !== 'chat' && active ? 'apps' : id ? 'chat' : undefined
  const attention = !!overview?.items.some(
    (s) =>
      chats.includes(s.id) &&
      !s.running &&
      (background || s.id !== id || mode === 'app' || (mode === 'split' && mobile())) &&
      (s.failed || unread(s)),
  )
  useLayoutEffect(() => {
    const side = (next: 'chat' | 'apps') => {
      const action = toolAction(next, popup, visible, mobile() && !!(next === 'chat' ? id : active))
      setAnchor('left')
      if (action === 'apps' && core) {
        setPopup(undefined)
        parent.postMessage({ type: 'moe.launcher', pinned: true }, core)
      } else show(action === 'switch' || action === 'close' ? undefined : action)
      if (action === 'switch') change({ mode: next === 'chat' ? 'chat' : 'app' })
    }
    surface({
      visible,
      attention,
      menu: popup === 'apps' ? 'apps' : popup === 'chats' ? 'chat' : undefined,
      apps: () => side('apps'),
      chat: () => side('chat'),
    })
    return () => surface(undefined)
  }, [surface, id, active, visible, attention, popup, change, show])
  useEffect(() => {
    if (!core || !overview || !library.data) return
    const apps = items
      .filter((t) => t.standalone && !t.unavailable)
      .map((t) => ({ id: t.resource, title: t.title, favorite: t.favorite, single: t.single }))
    parent.postMessage(
      {
        type: 'moe.scene',
        scene: {
          visible,
          attention,
          menu: popup === 'chats' ? 'chat' : popup,
          quota: overview.quota,
          defaults: overview.defaults,
          apps,
          empty: !active && !id,
        },
      },
      core,
    )
  }, [core, overview, library.data, visible, attention, popup, active, id])
  useEffect(() => {
    if (!core) return
    function receive(e: MessageEvent) {
      if (e.source !== parent || e.origin !== core) return
      const m = e.data
      if (m?.type === 'moe.defaults' && e.ports[0]) {
        const reply = e.ports[0]
        void client.saveDefaults(m.defaults).then(
          () => {
            refresh()
            reply.postMessage(true)
          },
          () => reply.postMessage(false),
        )
        return
      }
      if (m?.type === 'moe.visibility') {
        setBackground(!m.visible)
        return
      }
      if (m?.type === 'moe.sync') {
        sync()
        return
      }
      if (m?.type === 'moe.dismiss') show(undefined)
      if (m?.type === 'moe.files') {
        show(undefined)
        setPicker({ handler: m.id || '' })
        return
      }
      if (m?.type === 'moe.history') {
        const history = displayRecords(items).map((t) => ({
          id: t.resource,
          title: t.title,
          at: t.lastShown,
          markdown: !!t.handler,
          single: t.single,
        }))
        parent.postMessage({ type: 'moe.records', items: history }, e.origin)
      }
      const item = items.find((t) => t.resource === m?.id && !t.unavailable)
      if (!item) return
      if (m.type === 'moe.open') select(item.resource)
      if (m.type === 'moe.download' && (item.handler || item.single)) {
        if (downloadFrame.current) downloadFrame.current.src = downloadURL(item.resource)
      }
      if (m.type === 'moe.pin' && item.standalone)
        void api('PUT', `/api/lite/apps/${encodeURIComponent(item.name)}/favorite`, {
          projectId: item.projectId,
          favorite: typeof m.favorite === 'boolean' ? m.favorite : !item.favorite,
        })
          .then(sync)
          .catch(() => parent.postMessage({ type: 'moe.pinFailed' }, e.origin))
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [core, library.data, show, sync])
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
    change({ mode: 'chat' })
  }
  function closeChat(value: string) {
    storeImages((old) => {
      const next = { ...old }
      delete next[value]
      return next
    })
    const remaining = chats.filter((x) => x !== value)
    const next =
      value === id ? remaining[Math.min(chats.indexOf(id), remaining.length - 1)] || '' : id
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
  async function openFile(resource: string, time?: number) {
    const result = await library.refetch()
    const tab = result.data?.find((t) => t.resource === resource)
    if (!tab || tab.unavailable) throw Error('节点文件不可用')
    select(resource)
    if (time !== undefined && tab.handler === 'builtin:media') await handoffPlayback(resource, time)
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
  useChatNotices(
    core,
    (session) =>
      !background &&
      id === session &&
      mode !== 'app' &&
      !(mode === 'split' && mobile()) &&
      !popup &&
      !document.querySelector('dialog[open]'),
    (session) => pick(session),
  )
  if (!overview || !library.data)
    return (
      <p className="z-loading">
        {sessions.error?.message || library.error?.message || '正在读取工作台…'}
      </p>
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
    ...overview.defaults,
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
        // Chromium can omit the partitioned Lite cookie on <a download>.
        // A subframe navigation keeps Core as the top-level site; the server's
        // Content-Disposition still hands the stream to the native downloader.
        const link = target.closest<HTMLAnchorElement>('a[download]')
        if (
          downloadFrame.current &&
          link &&
          link.origin === location.origin &&
          /^\/api\/chat\/download(?:\/[^/]+)?$/.test(link.pathname)
        ) {
          event.preventDefault()
          downloadFrame.current.src = link.href
          return
        }
        // Follow the resized divider in split mode. Nested lists keep their anchor.
        if (target.closest('.sessions') || !target.closest('.chat-tabs, .app-panel > header'))
          return
        const bounds = event.currentTarget.getBoundingClientRect()
        const button = target.closest('button')?.getBoundingClientRect()
        const x = event.detail || !button ? event.clientX : button.left + button.width / 2
        const right =
          mode === 'split' ? !!target.closest('.app-panel') : x > bounds.left + bounds.width / 2
        setAnchor(right ? 'right' : 'left')
      }}
    >
      {core && <iframe ref={downloadFrame} hidden title="文件下载" />}
      {picker !== undefined && (
        <DirectoryPicker
          api={client}
          overview={overview}
          value={picker.cwd || overview.directory}
          onChange={() => {}}
          files={{
            handler: picker.handler,
            manage: picker.cwd !== undefined,
            session: picker.session,
            open: view.open,
            close: () => setPicker(undefined),
            select: openFile,
          }}
        />
      )}
      <QuoteLayer
        enterSends={overview.defaults.enterSends}
        discuss={
          !id && active?.handler
            ? async (selection) => {
                const next = crypto.randomUUID(),
                  initialize = beginDiscussion(active.resource)
                try {
                  await api('POST', `/api/lite/workspaces/${active.scope}/members`, {
                    id: next,
                    kind: 'discussion',
                    resource: active.resource,
                    selection,
                  })
                  initialize(next)
                  refresh()
                  sync()
                  pick(next, true)
                } catch (e) {
                  toast(e instanceof Error ? e.message : '创建讨论失败')
                }
              }
            : undefined
        }
      >
        <ManageFiles.Provider value={(cwd, session) => setPicker({ handler: '', cwd, session })}>
          <FloatingLayer host={ask}>
            {id && (
              <OpenChatFile.Provider value={openFile}>
                <Conversation
                  key={id}
                  id={id}
                  api={client}
                  items={items}
                  overview={overview}
                  refresh={refresh}
                  report={report}
                  reveal={() => pick(id)}
                  openFork={(next) => pick(next, true)}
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
                    expand={expand}
                    open={() => (hasResources || current ? workspace(scope) : show('apps'))}
                    label={
                      hasWorkspace ? '查看工作区' : hasResources || current ? '相关资源' : '资源库'
                    }
                  />
                </Conversation>
              </OpenChatFile.Provider>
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
        </ManageFiles.Provider>
      </QuoteLayer>
      {blank && (
        <Home
          items={items}
          overview={overview}
          pick={pick}
          select={select}
          create={create}
          show={(menu) => {
            setAnchor('left')
            show(menu)
          }}
        />
      )}
      {popup && (
        <>
          <button className="list-mask" aria-label="关闭列表" onClick={() => show(undefined)} />
          {popup === 'chats' ? (
            list({ id, data: overview, pick, refresh, create, workspace })
          ) : popup === 'workspace' ? (
            <WorkspaceWindow
              key={windowScope}
              scope={windowScope}
              overview={overview}
              items={items}
              pick={pick}
              select={select}
              refresh={refresh}
              close={() => show(undefined)}
              back={() => show('chats')}
            />
          ) : (
            <Library
              active={active}
              key={popup}
              files={(handler) => {
                show(undefined)
                setPicker({ handler })
              }}
              popup={popup}
              show={show}
              overview={overview}
              related={related}
              actions={
                popup === 'relatedChats' &&
                source &&
                active && (
                  <RelatedActions
                    key={source.resource}
                    app={active}
                    instanceResource={active.resource}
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
}
export function displayRecords(items: Presentation[]) {
  return items.filter((t) => !t.unavailable && !t.standalone).sort((a, b) => b.seq - a.seq)
}
function Home({
  items,
  overview,
  pick,
  select,
  create,
  show,
}: TabActions & {
  items: Presentation[]
  create: () => void
}) {
  const records = displayRecords(items).slice(0, 5)
  const recent = overview.items
    .filter((s) => !s.archived)
    .sort((a, b) => Number(!!b.pendingFork) - Number(!!a.pendingFork) || b.at - a.at)
    .slice(0, 10)
  return (
    <div className="bench-home">
      <div>
        <section>
          <header>
            <h2>最近展示</h2>
            <button onClick={() => show('apps')}>资源库</button>
          </header>
          {records.map((t) => (
            <button key={t.resource} className="home-row" onClick={() => select(t.resource)}>
              {t.handler ? <FileText size={17} /> : <Boxes size={17} />}
              <span>{t.title}</span>
            </button>
          ))}
          {!records.length && <p>还没有展示记录。</p>}
        </section>
        <section>
          <header>
            <h2>最近对话</h2>
            <button title="新建空白对话" onClick={create}>
              <Plus size={15} />
              新对话
            </button>
            <button onClick={() => show('chats')}>全部对话</button>
          </header>
          {recent.map((s) => (
            <button className="home-row" key={s.id} onClick={() => pick(s.id)}>
              <TabIcon session={s} />
              <span>
                {s.title || '新对话'}
                <small>{displayPath(s.cwd || overview.directory, overview.home)}</small>
              </span>
            </button>
          ))}
          {!recent.length && <p>还没有对话。</p>}
        </section>
      </div>
    </div>
  )
}
function unread(s: Session) {
  return Number(localStorage.getItem('zergit.read:' + s.id) ?? s.at) < s.at
}
function TabIcon({ session: s, current = false }: { session?: Session; current?: boolean }) {
  if (s?.running)
    return (
      <LoaderCircle size={15} aria-label="运行中" className="motion-safe:animate-spin text-brand" />
    )
  if (s?.failed) return <CircleAlert size={15} aria-label="需要处理" className="text-danger" />
  if (s && !current && unread(s))
    return <CircleCheck size={15} aria-label="已完成待查看" className="text-brand-strong" />
  if (s?.draft) return <PencilLine size={15} aria-label="草稿" />
  return <MessageSquare size={15} />
}
function ChatTabs({
  create,
  view,
  overview,
  status,
  pick,
  closeChat,
  open,
  expand,
  label,
}: Pick<TabActions, 'overview' | 'pick'> & {
  open: () => void
  label: string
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
              <button
                onClick={() => pick(k)}
                aria-pressed={k === id}
                title={title + '\n' + (s?.cwd || '')}
              >
                <TabIcon session={s} current={k === id} />
                <span>{title}</span>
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
      <button title={label} onClick={open}>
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
// A launcher already opens its default site. Other roots and data spaces
// remain individually selectable, even if all titles are identical.
export function libraryChoices(items: Presentation[], hideHome: boolean) {
  const defaults = new Set(items.filter((t) => t.standalone && !t.unavailable).map((t) => t.appId))
  return items
    .filter(
      (t) =>
        !t.unavailable &&
        !(hideHome && t.favorite) &&
        (t.standalone || t.handler || t.markdown || !defaults.has(t.appId)),
    )
    .sort(
      (a, b) =>
        Number(!!(b.standalone && b.favorite)) - Number(!!(a.standalone && a.favorite)) ||
        (b.lastShown || 0) - (a.lastShown || 0),
    )
}
export function groupLibrary(items: Presentation[]) {
  const sources = new Map(items.filter((t) => t.sourceKey).map((t) => [t.sourceKey, t.resourceId]))
  const groups = new Map<string, Presentation[]>()
  for (const t of items) {
    const key = (t.fileKey && sources.get(t.fileKey)) || t.resourceId || t.resource
    const rows = groups.get(key) ?? []
    if (t.standalone) rows.unshift(t)
    else rows.push(t)
    groups.set(key, rows)
  }
  return Array.from(groups.values())
}
function Description({ id, close }: { id: string; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [value, set] = useState<{
    name: string
    description: string
    revision: number
    available: boolean
  }>()
  const [error, fail] = useState('')
  const [busy, saving] = useState(false)
  const path = '/api/lite/resource-description'
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    let live = true
    api<NonNullable<typeof value>>('POST', path, { target: id }).then(
      (v) => {
        if (live) set(v)
      },
      (e) => {
        if (live) fail(e.message)
      },
    )
    return () => {
      live = false
      dialog.close()
    }
  }, [id])
  async function save() {
    if (!value || busy) return
    saving(true)
    try {
      await api('POST', path, {
        target: id,
        revision: value.revision,
        description: value.description,
      })
      close()
    } catch (e) {
      fail(e instanceof Error ? e.message : '保存失败')
      saving(false)
    }
  }
  return (
    <dialog ref={ref} onCancel={close} aria-label="资源说明">
      <strong>{value?.name} · 资源说明</strong>
      <p>所有工作共用，最多 16 KiB。留空保存即可清除。</p>
      {value && (
        <textarea
          aria-label="说明"
          style={{ width: '100%' }}
          rows={8}
          disabled={busy || !value.available}
          value={value.description}
          onChange={(e) => set({ ...value, description: e.target.value })}
        />
      )}
      {value && !value.available && <p>资源暂不可用</p>}
      {error && <p role="alert">{error}</p>}
      <button onClick={close}>取消</button>
      <button disabled={busy || !value?.available} onClick={() => void save()}>
        保存
      </button>
    </dialog>
  )
}
function Library({
  active,
  files,
  actions,
  popup,
  show,
  overview,
  related,
  items,
  select,
  pick,
}: TabActions & {
  active?: Presentation
  files: (handler: string) => void
  actions: ReactNode
  popup: Popup
  related: Overview['items']
  items: Presentation[]
}) {
  const [filter, search] = useState('')
  const [hideHome, setHideHome] = useState(false)
  const [description, describe] = useState('')
  const [details, setDetails] = useState<Presentation>()
  const [saving, setSaving] = useState(false)
  const [error, fail] = useState('')
  const cache = useQueryClient()
  async function startWith(t: Presentation) {
    if (saving) return
    const [card] = resourceChoices([t], overview, '')
    if (!card) return fail('资源已失效，请重新选择')
    setSaving(true)
    fail('')
    try {
      const next = crypto.randomUUID()
      await client.save(next, { rev: 0, text: '', quote: pack([card]), cwd: overview.directory })
      void cache.invalidateQueries({ queryKey: [client.base, 'sessions'] })
      pick(next)
    } catch (e) {
      fail(e instanceof Error ? e.message : '创建草稿失败')
    } finally {
      setSaving(false)
    }
  }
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
  const [category, setCategory] = useState('全部')
  const choices = libraryChoices(items, hideHome).filter(
    (t) => category === '全部' || (category === '文件' ? t.handler : !t.handler),
  )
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
            {t.handler ? <FileText size={16} /> : <Boxes size={16} />}
            <span>
              {t.title}
              <small>{desc}</small>
            </span>
          </button>
        </WorkspaceMenu>
        {t.resourceId && (
          <button title="资源说明" onClick={() => describe(t.resourceId!)}>
            说明
          </button>
        )}
        {t.resourceId && (
          <DropdownMenu.Root modal={false}>
            <DropdownMenu.Trigger asChild>
              <button title={`${t.title} 更多`}>
                <MoreHorizontal size={16} />
              </button>
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content className="app-more" align="end" sideOffset={6}>
                <DropdownMenu.Item onSelect={() => select(t.resource)}>打开</DropdownMenu.Item>
                <DropdownMenu.Item
                  onSelect={() => {
                    setDetails(t)
                  }}
                >
                  关联对话
                </DropdownMenu.Item>
                <DropdownMenu.Item disabled={saving} onSelect={() => void startWith(t)}>
                  在新任务中使用
                </DropdownMenu.Item>
                {(t.handler || t.single) && (
                  <DropdownMenu.Item asChild>
                    <a title="下载已保存的文件" href={downloadURL(t.resource)} download>
                      <Download size={16} />
                      下载
                    </a>
                  </DropdownMenu.Item>
                )}
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        )}
        {t.standalone && (
          <button
            className="favorite-app"
            title={`${t.favorite ? '取消收藏' : '收藏'} ${t.title}`}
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
      {description && <Description id={description} close={() => describe('')} />}
      <header>
        <strong>{popup === 'apps' ? '资源库' : `${active?.title || ''} · 关联对话`}</strong>
        {popup === 'apps' && (
          <button onClick={() => files('')}>
            <FolderOpen size={16} />
            打开文件
          </button>
        )}
        <button title="关闭列表" onClick={() => show(undefined)}>
          <X size={16} />
        </button>
      </header>
      {details && (
        <>
          <button onClick={() => setDetails(undefined)}>返回资源库</button>
          <RelatedActions
            app={details}
            instanceResource={details.resource}
            directory={overview.directory}
            overview={overview}
            onCreated={pick}
          />
          {overview.items
            .filter(
              (s) =>
                details.discussions?.includes(s.id) ||
                s.id === details.scope ||
                (s.scope && s.scope === details.scope),
            )
            .map((s) => (
              <button key={s.id} onClick={() => pick(s.id)}>
                {s.title}
              </button>
            ))}
        </>
      )}
      {actions}
      {popup === 'relatedChats' && active?.resourceId && (
        <button disabled={saving} onClick={() => void startWith(active)}>
          在新任务中使用
        </button>
      )}
      {!details && (popup !== 'relatedChats' || related.length > 0) && (
        <>
          <label>
            <Search size={15} />
            <input placeholder="搜索" value={filter} onChange={(e) => search(e.target.value)} />
          </label>
          {popup === 'apps' && (
            <div className="workspace-group">
              {['全部', '全部应用', '文件'].map((c) => (
                <button key={c} aria-pressed={category === c} onClick={() => setCategory(c)}>
                  {c}
                </button>
              ))}
            </div>
          )}
          <div className="library-items">
            {popup === 'relatedChats'
              ? related
                  .filter((s) => matches(s.title + ' ' + s.cwd))
                  .map((s) => (
                    <button key={s.id} onClick={() => pick(s.id)}>
                      <MessageSquare size={16} />
                      <span>
                        {s.title || '新对话'}
                        <small>{[s.group, s.cwd].filter(Boolean).join(' · ')}</small>
                      </span>
                    </button>
                  ))
              : groupLibrary(choices).map(([first, ...others]) => {
                  const primary = appChoice(first)
                  const extra = others.map(appChoice).filter(Boolean)
                  if (!extra.length) return primary
                  return (
                    <div key={first.resource}>
                      {primary}
                      <details open={filter.trim() ? true : undefined}>
                        <summary>其他来源与打开方式（{extra.length}）</summary>
                        {extra}
                      </details>
                    </div>
                  )
                })}
            {popup === 'apps' && category !== '文件' && (
              <BuiltinRows apps={builtinApps(filter)} open={files} />
            )}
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
          aria-pressed={hideHome}
          onClick={() => setHideHome(!hideHome)}
        >
          <EyeOff size={15} />
          隐藏已收藏应用
        </button>
      )}
      {popup === 'relatedChats' && <button onClick={() => show('chats')}>全部对话</button>}
    </aside>
  )
}
