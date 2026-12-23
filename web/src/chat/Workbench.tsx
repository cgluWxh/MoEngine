import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type CSSProperties,
  type ReactNode,
} from 'react'
import { useNavigate } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { GripVertical } from 'lucide-react'
import { api } from '@/api/client'
import { useChatNotices } from '@/layout/chatNotices'
import { toast } from '@/ui/toast'
import { Panels } from './AppPanel'
import { QuoteLayer, type QuoteRoute } from './AttachmentCards'
import { OpenChatFile } from './ChatFiles'
import { client, downloadURL, message, type Overview, type Presentation } from './client'
import { ManageFiles } from './Composer'
import { Conversation } from './Conversation'
import { DirectoryPicker } from './DirectoryPicker'
import { FloatingLayer, type ComposerHost } from './FloatingComposer'
import {
  barAction,
  chatTab,
  clampWidth,
  closeTab,
  deliver,
  bothOpen,
  front,
  isShown,
  liveChat,
  load,
  moveTab,
  onScreen,
  openTab,
  resourceTab,
  save,
  sideOf,
  sides,
  tabKey,
  touch,
  uuid,
  type Layout,
  type Saved,
  type Side,
  type Tab,
} from './layout'
import { favoriteApp, Library, RelatedChats } from './Library'
import { discussResource } from './NewTask'
import { displayRecords, Entry, unread } from './PanelBar'
import { recommend, relatedSessions, workOf } from './relations'
import {
  attend,
  handoffPlayback,
  onAttend,
  retainAttention,
  showResource,
  stageRefresh,
  type ShowRequest,
} from './shared'
import { WorkspaceWindow } from './WorkspaceWindow'

// The bottom bar and Core still say chat and apps. They mean the left and right
// side; what a side currently shows is not part of that contract.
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
type Popup =
  | { kind: 'apps' | 'chats' }
  | { kind: 'workspace'; scope: string }
  | { kind: 'related'; resource: string }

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

const narrow = '(max-width:760px)'
const watchWidth = (fn: () => void) => {
  const query = matchMedia(narrow)
  query.addEventListener('change', fn)
  return () => query.removeEventListener('change', fn)
}
// How many sides fit is a fact about the window. It never changes the layout.
const useSingle = () => useSyncExternalStore(watchWidth, () => matchMedia(narrow).matches)

const sessionsQuery = { queryKey: [client.base, 'sessions'], queryFn: client.list }
const libraryQuery = {
  queryKey: ['lite-library'],
  queryFn: () => api<Presentation[]>('GET', '/api/lite/library'),
  staleTime: 0,
}

export function Workbench(props: Props) {
  const sessions = useQuery(sessionsQuery)
  const library = useQuery(libraryQuery)
  if (!sessions.data || !library.data)
    return (
      <p className="z-loading">
        {sessions.error?.message || library.error?.message || '正在读取工作台…'}
      </p>
    )
  const { viewer } = sessions.data
  return <Desk key={viewer} viewer={viewer} {...props} />
}

function arrive(saved: Saved, route: string): Saved {
  if (!uuid.test(route)) return saved
  const tab = chatTab(route)
  const side = sideOf(saved.layout, tab)
  const selected = side && saved.layout[side].selected
  // Reloading the page is not a request to change what was selected.
  if (selected && tabKey(selected) === tabKey(tab)) return saved
  return { ...saved, layout: openTab(saved.layout, tab), recent: touch(saved.recent, route) }
}

function Desk({ core, route, surface, list, viewer }: Props & { viewer: string }) {
  const downloadFrame = useRef<HTMLIFrameElement>(null)
  const navigate = useNavigate(),
    cache = useQueryClient()
  const single = useSingle()
  const [desk, setDesk] = useState(() => arrive(load(viewer), route))
  const { layout, recent } = desk
  const arrange = useCallback(
    (fn: (l: Layout) => Layout) =>
      setDesk((d) => {
        const next = fn(d.layout)
        return next === d.layout ? d : { ...d, layout: next }
      }),
    [],
  )
  // Keep unsent images only in the page, independently of the mounted conversation.
  const [images, storeImages] = useState<Record<string, File[]>>({})
  const [popup, setPopup] = useState<Popup>()
  const [anchor, setAnchor] = useState<Side>('left')
  const [picker, setPicker] = useState<{
    handler: string
    kind?: string
    cwd?: string
    session?: string
  }>()
  const [background, setBackground] = useState(false)
  const show = useCallback(
    (next?: Popup, side: Side = 'left') => {
      setAnchor(side)
      if (core && next?.kind === 'apps') {
        setPopup(undefined)
        parent.postMessage({ type: 'moe.launcher' }, core)
      } else setPopup(next)
    },
    [core],
  )

  const tabs = sides.flatMap((side) => layout[side].tabs)
  const openChats = tabs.flatMap((t) => (t.kind === 'chat' ? t.session : []))
  const openViews = tabs.flatMap((t) => (t.kind === 'resource' ? t.view : []))
  const live = sides.flatMap((side) => liveChat(layout[side], recent) ?? []).sort()
  const liveKey = live.join()
  const sessions = useQuery({
    ...sessionsQuery,
    refetchInterval: (query) =>
      popup?.kind === 'chats' ||
      query.state.data?.items.some((s) => s.running && openChats.includes(s.id))
        ? 5000
        : false,
  })
  const overview = sessions.data!
  const library = useQuery({
    ...libraryQuery,
    // A connected conversation streams its revisions. Without one, open views poll.
    refetchInterval: !live.length && openViews.length ? 5000 : false,
  })
  const items = library.data!
  const refresh = useCallback(() => {
    void cache.invalidateQueries({ queryKey: sessionsQuery.queryKey })
  }, [cache])
  const sync = useCallback(() => {
    void cache.invalidateQueries({ queryKey: libraryQuery.queryKey })
  }, [cache])
  const resources = useMemo(
    () => new Map(items.filter((t) => !t.unavailable).map((t) => [t.resource, t])),
    [items],
  )

  const [statuses, setStatuses] = useState<Record<string, Status>>({})
  const revisions = useRef(new Map<string, number>())
  const report = useCallback(
    (id: string, status: Status, revision?: number) => {
      setStatuses((old) => ({ ...old, [id]: status }))
      if (revision === undefined || revisions.current.get(id) === revision) return
      revisions.current.set(id, revision)
      sync()
      refresh()
    },
    [sync, refresh],
  )

  useLayoutEffect(() => setDesk((d) => arrive(d, route)), [route])
  useLayoutEffect(() => save(viewer, desk), [viewer, desk])
  useEffect(() => {
    setDesk((d) => {
      const works = new Map<string, boolean>()
      for (const side of sides) {
        const id = liveChat(d.layout[side], d.recent)
        const scope = id && workOf(id, overview.items)
        if (scope) works.set(scope, works.get(scope) || isShown(d.layout, side, single))
      }
      return deliver(d, items, works)
    })
  }, [items, overview, liveKey, single])
  // A closed view is no longer something the person is working with.
  useLayoutEffect(() => {
    retainAttention(openViews)
  }, [layout])
  const focusSide = useCallback(
    (side: Side) => arrange((l) => (l.focused === side ? l : { ...l, focused: side })),
    [arrange],
  )
  useEffect(
    () =>
      onAttend((resource) =>
        arrange((l) => {
          const side = sideOf(l, resourceTab(resource))
          return !side || l.focused === side ? l : { ...l, focused: side }
        }),
      ),
    [arrange],
  )
  useEffect(() => {
    // A click inside a frame only shows up here as lost focus. Without a real
    // gesture it may be the app focusing itself, which says nothing.
    function blurred() {
      setTimeout(() => {
        const el = document.activeElement
        const resource =
          el instanceof HTMLIFrameElement &&
          el.closest<HTMLElement>('[data-resource]:not([data-off])')?.dataset.resource
        if (resource && navigator.userActivation?.isActive) attend(resource)
      }, 50)
    }
    window.addEventListener('blur', blurred)
    return () => window.removeEventListener('blur', blurred)
  }, [])
  // Only pointer and key events: a focus event can also come from a script.
  // Menus bubble here from their portals, and carry a data-side of their own.
  function touched(target: EventTarget, trusted: boolean, bench: Element) {
    if (!trusted || !(target instanceof Element) || !bench.contains(target)) return
    const side = target.closest<HTMLElement>('[data-side]')?.dataset.side as Side | undefined
    if (!side) return
    focusSide(side)
    const resource = target.closest<HTMLElement>('[data-resource]')?.dataset.resource
    if (resource) attend(resource)
    const session = target.closest<HTMLElement>('[data-session]')?.dataset.session
    if (session)
      setDesk((d) => (d.recent[0] === session ? d : { ...d, recent: touch(d.recent, session) }))
  }

  useEffect(() => {
    function receive(event: Event) {
      const m = (event as CustomEvent<ShowRequest>).detail
      const syncPanel = async () => {
        await cache.invalidateQueries({ queryKey: libraryQuery.queryKey })
        const panel = cache
          .getQueryData<Presentation[]>(libraryQuery.queryKey)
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
        arrange((l) => openTab(l, resourceTab(m.resource)))
        return panel
      }).catch(() => {})
    }
    window.addEventListener('moe.show', receive)
    return () => window.removeEventListener('moe.show', receive)
  }, [cache, arrange])

  useEffect(() => {
    if (!popup) return
    sync()
    refresh()
    function esc(e: KeyboardEvent) {
      if (e.key === 'Escape' && !e.defaultPrevented && !document.querySelector('dialog:modal'))
        setPopup(undefined)
    }
    function outside(e: Event) {
      const el = e.target as Element
      if (el.closest('.console-nav') && !el.closest('.lite-tool[aria-expanded]'))
        setPopup(undefined)
    }
    document.addEventListener('click', outside, true)
    document.addEventListener('keydown', esc)
    return () => {
      document.removeEventListener('click', outside, true)
      document.removeEventListener('keydown', esc)
    }
  }, [popup, sync, refresh])

  const watching = (session: string) => !background && onScreen(layout, chatTab(session), single)
  useEffect(() => {
    for (const s of overview.items) {
      if (!openChats.includes(s.id)) continue
      const key = 'zergit.read:' + s.id
      if (s.running && !localStorage.getItem(key)) localStorage.setItem(key, '0')
      if (watching(s.id) && !s.running) localStorage.setItem(key, String(s.at))
    }
  }, [overview, layout, single, background])
  const attention = overview.items.some(
    (s) => openChats.includes(s.id) && !s.running && !watching(s.id) && (s.failed || unread(s)),
  )
  const blank = !tabs.length
  const split = !single && !layout.solo && bothOpen(layout)
  const visible = blank ? undefined : front(layout) === 'left' ? 'chat' : 'apps'
  const menu = popup?.kind === 'apps' ? 'apps' : popup?.kind === 'chats' ? 'chat' : undefined
  useLayoutEffect(() => {
    function press(side: Side) {
      const kind = side === 'left' ? 'chats' : 'apps'
      const action = barAction(layout, side, single, popup?.kind === kind)
      if (action === 'list') {
        if (side === 'right' && core) {
          setPopup(undefined)
          parent.postMessage({ type: 'moe.launcher', pinned: true }, core)
        } else show({ kind })
        return
      }
      setPopup(undefined)
      if (action === 'switch') focusSide(side)
    }
    surface({
      visible,
      attention,
      menu,
      apps: () => press('right'),
      chat: () => press('left'),
    })
    return () => surface(undefined)
  }, [surface, layout, single, visible, attention, menu, popup, core, show, focusSide])
  useEffect(() => {
    if (!core) return
    const apps = items
      .filter((t) => t.standalone && !t.unavailable)
      .map((t) => ({ id: t.resource, title: t.title, favorite: t.favorite, single: t.single }))
    parent.postMessage(
      {
        type: 'moe.scene',
        scene: {
          visible,
          attention,
          menu,
          quota: overview.quota,
          defaults: overview.defaults,
          apps,
          empty: blank,
        },
      },
      core,
    )
  }, [core, overview, items, visible, attention, menu, blank])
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
      if (m?.type === 'moe.dismiss') setPopup(undefined)
      if (m?.type === 'moe.files') {
        setPopup(undefined)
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
      const item = resources.get(m?.id)
      if (!item) return
      if (m.type === 'moe.open') openResource(item.resource)
      if (m.type === 'moe.download' && (item.handler || item.single)) {
        if (downloadFrame.current) downloadFrame.current.src = downloadURL(item.resource)
      }
      if (m.type === 'moe.pin' && item.standalone)
        void favoriteApp(item, typeof m.favorite === 'boolean' ? m.favorite : undefined)
          .then(sync)
          .catch(() => parent.postMessage({ type: 'moe.pinFailed' }, e.origin))
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [core, items, resources, sync, refresh])
  useLayoutEffect(() => {
    document
      .querySelectorAll('.panel-tabs .current')
      .forEach((el) => el.scrollIntoView?.({ block: 'nearest', inline: 'nearest' }))
  }, [layout, single])

  // Opening something returns to where it already is, or to its default side.
  function pick(session: string) {
    setPopup(undefined)
    setDesk((d) => ({
      ...d,
      layout: openTab(d.layout, chatTab(session)),
      recent: touch(d.recent, session),
    }))
    if (route !== session) navigate('/chat/' + session, { replace: true })
  }
  const create = () => pick(crypto.randomUUID())
  function openResource(resource: string) {
    setPopup(undefined)
    const t = resources.get(resource)
    if (t?.open) {
      setPicker({ handler: t.name, kind: t.open })
      return
    }
    arrange((l) => openTab(l, resourceTab(resource)))
    // After the new layout is known, so a view opened just now also counts.
    setTimeout(() => attend(resource))
  }
  const select = (t: Tab) => (t.kind === 'chat' ? pick(t.session) : openResource(t.view))
  async function openFile(resource: string, time?: number) {
    const result = await library.refetch()
    const tab = result.data?.find((t) => t.resource === resource)
    if (!tab || tab.unavailable) throw Error('节点文件不可用')
    openResource(resource)
    if (time !== undefined && tab.handler === 'media-player') await handoffPlayback(resource, time)
  }
  function close(tab: Tab) {
    const next = closeTab(layout, tab)
    arrange((l) => closeTab(l, tab))
    if (tab.kind !== 'chat') return
    storeImages(({ [tab.session]: _, ...rest }) => rest)
    if (route !== tab.session) return
    const remaining = sides.flatMap((side) => liveChat(next[side], recent) ?? [])
    const following = recent.find((id) => remaining.includes(id)) ?? remaining[0]
    // The address follows without selecting anything.
    navigate(following && shown(next, following) ? '/chat/' + following : '/apps', {
      replace: true,
    })
  }
  const shown = (l: Layout, session: string) => onScreen(l, chatTab(session), false)
  useChatNotices(
    core,
    (session) => watching(session) && !popup && !document.querySelector('dialog[open]'),
    pick,
  )

  const chatTitle = (id: string) =>
    overview.items.find((s) => s.id === id)?.title || statuses[id]?.title || '新对话'
  const host = {
    overview,
    pick,
    refresh: () => {
      refresh()
      sync()
    },
  }
  // Each view asks on behalf of its own work, wherever its chat is shown.
  function askFor(t: Presentation): ComposerHost {
    const s = recommend(t, overview.items, items, recent)
    const scope = t.scope || (s && workOf(s.id, overview.items)) || ''
    // The library entry has no work of its own; the use it stands for does.
    const use = t.standalone
      ? items.find((x) => x.scope === scope && x.defaultData && x.projectId === t.projectId)
      : t
    return {
      ...host,
      session: s?.id ?? '',
      scope,
      intent: (use ?? t).id,
      cwd: s?.cwd || overview.directory,
      title: s?.title || t.title,
      busy: !!s?.running,
      paused: false,
      offline: false,
      ...overview.defaults,
      ...(s && live.includes(s.id) ? statuses[s.id] : undefined),
    }
  }
  const quotes: QuoteRoute = {
    recommend(resource) {
      const t = resources.get(resource)
      if (!t) return { value: '', options: [] }
      const value = recommend(t, overview.items, items, recent)?.id ?? ''
      const related = relatedSessions(t, overview.items, items, recent).slice(0, 8)
      const ids = new Set([...related.map((s) => s.id), ...live])
      return {
        value,
        options: [...ids]
          .map((id) => ({ value: id, label: chatTitle(id) }))
          .concat({ value: '', label: '新讨论' }),
      }
    },
    open: pick,
    discuss(resource, selection) {
      void discussResource(resource, {
        selection: { text: selection.text, source: selection.source, reply: selection.reply },
      })
        .then((id) => {
          host.refresh()
          pick(id)
        })
        .catch((e) => toast(message(e)))
    },
  }
  const files = (handler: string) => {
    setPopup(undefined)
    setPicker({ handler })
  }
  const workspace = (scope: string, side: Side = 'left') => {
    sync()
    show({ kind: 'workspace', scope }, side)
  }
  const common = { overview, pick, refresh: host.refresh, close: () => setPopup(undefined) }
  const related = popup?.kind === 'related' && resources.get(popup.resource)
  const currentChat = recent.find((id) => live.includes(id)) ?? live[0] ?? ''
  return (
    <div
      className={`z-chat lists-${anchor}`}
      data-single={!split || undefined}
      style={{ '--panel-width': `${layout.width}%` } as CSSProperties}
      onPointerDownCapture={(e) => touched(e.target, e.isTrusted, e.currentTarget)}
      onKeyDownCapture={(e) => touched(e.target, e.isTrusted, e.currentTarget)}
      onClickCapture={(event) => {
        // Chromium can omit the partitioned Lite cookie on <a download>.
        // A subframe navigation keeps Core as the top-level site; the server's
        // Content-Disposition still hands the stream to the native downloader.
        const link = (event.target as Element).closest<HTMLAnchorElement>('a[download]')
        if (
          downloadFrame.current &&
          link &&
          link.origin === location.origin &&
          /^\/api\/chat\/download(?:\/[^/]+)?$/.test(link.pathname)
        ) {
          event.preventDefault()
          downloadFrame.current.src = link.href
        }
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
            kind: picker.kind,
            manage: picker.cwd !== undefined,
            session: picker.session,
            open: openViews,
            close: () => setPicker(undefined),
            select: openFile,
          }}
        />
      )}
      <QuoteLayer enterSends={overview.defaults.enterSends} route={quotes}>
        <ManageFiles.Provider value={(cwd, session) => setPicker({ handler: '', cwd, session })}>
          <OpenChatFile.Provider value={openFile}>
            <FloatingLayer host={host}>
              {!blank && (
                <Panels
                  layout={layout}
                  single={single}
                  overview={overview}
                  resources={resources}
                  chatTitle={chatTitle}
                  askFor={askFor}
                  favorite={(t) => void favoriteApp(t).then(sync, (e) => toast.error(e))}
                  actions={{
                    select,
                    close,
                    create,
                    move: (t) => {
                      arrange((l) => moveTab(l, t))
                      if (t.kind === 'chat') pick(t.session)
                    },
                    expand: (side) => arrange((l) => ({ ...l, focused: side, solo: !l.solo })),
                    related: (t, side) => {
                      if (t.kind === 'resource') {
                        show({ kind: 'related', resource: t.view }, side)
                        return
                      }
                      const scope = workOf(t.session, overview.items)
                      if (scope) workspace(scope, side)
                      else show({ kind: 'apps' }, side)
                    },
                  }}
                >
                  {live.map((id) => {
                    const side = sideOf(layout, chatTab(id))!
                    return (
                      <Conversation
                        key={id}
                        id={id}
                        side={side}
                        active={onScreen(layout, chatTab(id), single)}
                        api={client}
                        items={items}
                        overview={overview}
                        refresh={refresh}
                        report={report}
                        reveal={() => pick(id)}
                        openFork={pick}
                        images={images[id] ?? []}
                        setImages={(update) =>
                          storeImages((old) => ({
                            ...old,
                            [id]: typeof update === 'function' ? update(old[id] ?? []) : update,
                          }))
                        }
                        create={create}
                      />
                    )
                  })}
                </Panels>
              )}
            </FloatingLayer>
          </OpenChatFile.Provider>
        </ManageFiles.Provider>
      </QuoteLayer>
      {split && (
        <Divider
          width={layout.width}
          resize={(n) => arrange((l) => ({ ...l, width: clampWidth(n) }))}
        />
      )}
      {blank && (
        <Entry
          items={items}
          overview={overview}
          pick={pick}
          open={openResource}
          create={create}
          show={(kind) => show({ kind })}
          single={single}
        />
      )}
      {popup && (
        <>
          <button className="list-mask" aria-label="关闭列表" onClick={common.close} />
          {popup.kind === 'chats' ? (
            list({ id: currentChat, data: overview, pick, refresh, create, workspace })
          ) : popup.kind === 'workspace' ? (
            <WorkspaceWindow
              key={popup.scope}
              scope={popup.scope}
              items={items}
              select={openResource}
              back={() => show({ kind: 'chats' }, anchor)}
              {...common}
            />
          ) : popup.kind === 'apps' ? (
            <Library items={items} files={files} open={openResource} {...common} />
          ) : (
            related && <RelatedChats key={related.resource} resource={related} {...common} />
          )}
        </>
      )}
    </div>
  )
}

function Divider({ width, resize }: { width: number; resize: (n: number) => void }) {
  return (
    <div
      className="panel-divider"
      role="separator"
      tabIndex={0}
      aria-label="调整分栏宽度"
      aria-orientation="vertical"
      aria-valuemin={32}
      aria-valuemax={68}
      aria-valuenow={Math.round(width)}
      onPointerDown={(e) => e.currentTarget.setPointerCapture(e.pointerId)}
      onPointerMove={(e) => {
        if (!e.currentTarget.hasPointerCapture(e.pointerId)) return
        const bounds = e.currentTarget.closest('.z-chat')!.getBoundingClientRect()
        resize(((bounds.right - e.clientX) * 100) / bounds.width)
      }}
      onDoubleClick={() => resize(54)}
      onKeyDown={(e) => {
        if (e.key === 'ArrowLeft') resize(width + 2)
        if (e.key === 'ArrowRight') resize(width - 2)
      }}
    >
      <GripVertical size={15} />
    </div>
  )
}
