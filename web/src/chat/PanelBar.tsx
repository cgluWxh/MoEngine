import { useRef, type ReactNode } from 'react'
import { useWorkbenchStorage } from '@/layout/workbenchStorage'
import { ContextMenu, DropdownMenu } from 'radix-ui'
import {
  ArrowLeft,
  ArrowRight,
  Boxes,
  CircleAlert,
  CircleCheck,
  Columns2,
  Download,
  Ellipsis,
  ExternalLink,
  FileText,
  LoaderCircle,
  Maximize2,
  MessageSquare,
  PencilLine,
  Pin,
  Plus,
  Quote,
  RefreshCw,
  TriangleAlert,
  Wrench,
  X,
} from 'lucide-react'
import { displayPath, downloadURL, type Overview, type Presentation, type Session } from './client'
import { unsaved } from './documents'
import { tabKey, type Panel, type Side, type Tab } from './layout'
import type { AppNotices } from './useAppNotices'
import { wheelSideways } from '@/ui/wheelSideways'

export type TabActions = {
  select: (tab: Tab) => void
  move: (tab: Tab) => void
  close: (tab: Tab) => void
  refresh: (t: Presentation) => void
  pin: (t: Presentation) => void
  // Conversations around a resource, or the work around a conversation.
  related: (tab: Tab, side: Side) => void
  expand: (side: Side) => void
}

function ChatIcon({ session: s, current = false }: { session?: Session; current?: boolean }) {
  const storage = useWorkbenchStorage()
  if (s?.running)
    return (
      <LoaderCircle size={15} aria-label="运行中" className="motion-safe:animate-spin text-brand" />
    )
  if (s?.failed) return <CircleAlert size={15} aria-label="需要处理" className="text-danger" />
  if (s && !current && storage.unread(s))
    return <CircleCheck size={15} aria-label="已完成待查看" className="text-brand-strong" />
  if (s?.draft) return <PencilLine size={15} aria-label="草稿" />
  return <MessageSquare size={15} />
}

// Both sides use this bar. What a tab holds decides its buttons, never which
// side it is on.
export function PanelBar({
  side,
  panel,
  off,
  solo,
  single,
  overview,
  resources,
  open,
  chatTitle,
  notices,
  noQuote,
  toggleQuote,
  actions,
}: {
  side: Side
  panel: Panel
  off: boolean
  solo?: boolean // Absent when the other side has nothing to share the page with.
  single: boolean // A phone: chats and resources each have their place.
  overview: Overview
  resources: Map<string, Presentation>
  open: Presentation[] // On either side.
  chatTitle: (session: string) => string
  notices: AppNotices
  noQuote: ReadonlySet<string>
  toggleQuote: (resource: string) => void
  actions: TabActions
}) {
  const external = useRef<HTMLFormElement>(null)
  const { tabs, selected } = panel
  const current = selected?.kind === 'resource' ? resources.get(selected.view) : undefined
  const Arrow = side === 'left' ? ArrowRight : ArrowLeft
  const move = (
    <>
      <Arrow size={16} />
      移到另一侧
    </>
  )
  function tab(t: Tab): ReactNode {
    const key = tabKey(t),
      active = !!selected && tabKey(selected) === key
    const r = t.kind === 'resource' ? resources.get(t.view) : undefined
    if (t.kind === 'resource' && !r) return null
    const s = t.kind === 'chat' ? overview.items.find((x) => x.id === t.session) : undefined
    let title = t.kind === 'chat' ? chatTitle(t.session) : r!.title
    if (r?.projectId && open.some((o) => o !== r && o.projectId === r.projectId))
      title = `${r.standalone ? '默认' : r.scope?.slice(0, 8)} · ${title}`
    return (
      <ContextMenu.Root key={key} modal={false}>
        <ContextMenu.Trigger asChild>
          <div className={active ? 'current' : ''}>
            <button
              title={r ? r.name : `${title}\n${s?.cwd || ''}`}
              aria-pressed={active}
              onClick={() => actions.select(t)}
            >
              {!r ? (
                <ChatIcon session={s} current={active && !off} />
              ) : r.handler ? (
                <FileText size={15} />
              ) : (
                <Boxes size={15} />
              )}
              <span>
                {title}
                {r && unsaved.has(r.resource) ? ' *' : ''}
              </span>
            </button>
            {r && notices.failed(r) && (
              <button title="查看应用异常" onClick={() => notices.show(r)}>
                <TriangleAlert size={15} className="text-danger" />
              </button>
            )}
            {r && notices.updated(r) && (
              <button title="刷新已更新的应用" onClick={() => actions.refresh(r)}>
                <RefreshCw size={15} className="text-brand-strong" />
              </button>
            )}
            <button title={`关闭 ${title}`} onClick={() => actions.close(t)}>
              <X size={13} />
            </button>
          </div>
        </ContextMenu.Trigger>
        <ContextMenu.Portal>
          <ContextMenu.Content className="app-more" collisionPadding={8}>
            {!single && (
              <ContextMenu.Item onSelect={() => actions.move(t)}>{move}</ContextMenu.Item>
            )}
            <ContextMenu.Item onSelect={() => actions.close(t)}>
              <X size={16} />
              关闭
            </ContextMenu.Item>
          </ContextMenu.Content>
        </ContextMenu.Portal>
      </ContextMenu.Root>
    )
  }
  const inWork =
    selected?.kind === 'chat' && overview.items.find((s) => s.id === selected.session)?.scope
  return (
    <header className="panel-bar" data-side={side} data-off={off || undefined} inert={off}>
      <div className="panel-tabs" ref={wheelSideways}>
        {tabs.map(tab)}
      </div>
      {selected && (
        <button
          title={current ? '关联对话' : inWork ? '查看工作区' : '资源库'}
          onClick={() => actions.related(selected, side)}
        >
          {current ? <MessageSquare size={17} /> : <Boxes size={17} />}
        </button>
      )}
      {solo !== undefined && (
        <button
          className="expand-panel"
          title={solo ? '分栏' : '全屏'}
          onClick={() => actions.expand(side)}
        >
          {solo ? <Columns2 size={16} /> : <Maximize2 size={16} />}
        </button>
      )}
      {selected && (current || !single) && (
        <DropdownMenu.Root modal={false}>
          <DropdownMenu.Trigger title="更多" aria-label="更多">
            <Ellipsis size={18} />
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content
              className="app-more"
              align="end"
              sideOffset={6}
              collisionPadding={8}
            >
              {!single && (
                <DropdownMenu.Item onSelect={() => actions.move(selected)}>
                  {move}
                </DropdownMenu.Item>
              )}
              {current && (
                <>
                  <DropdownMenu.Item onSelect={() => actions.refresh(current)}>
                    <RefreshCw size={16} />
                    刷新
                  </DropdownMenu.Item>
                  <DropdownMenu.Item onSelect={() => toggleQuote(current.resource)}>
                    <Quote size={16} />
                    {noQuote.has(current.resource) ? '开启此页划词提问' : '关闭此页划词提问'}
                  </DropdownMenu.Item>
                  <DropdownMenu.Item onSelect={() => actions.pin(current)}>
                    <Pin size={16} />
                    {current.favorite ? '取消固定' : '固定'}
                  </DropdownMenu.Item>
                  {(!current.handler || current.tool) && (
                    <DropdownMenu.Item onSelect={() => notices.fix(current.resource)}>
                      <Wrench size={16} />让 AI 修复{current.handler ? '打开器' : ''}
                    </DropdownMenu.Item>
                  )}
                  {current.handler ? (
                    <DropdownMenu.Item asChild>
                      <a href={downloadURL(current.id)} download>
                        <Download size={16} />
                        下载
                      </a>
                    </DropdownMenu.Item>
                  ) : (
                    <>
                      <DropdownMenu.Item onSelect={() => external.current?.requestSubmit()}>
                        <ExternalLink size={16} />
                        外部打开
                      </DropdownMenu.Item>
                    </>
                  )}
                </>
              )}
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
      )}
      {current && !current.handler && (
        <form
          ref={external}
          hidden
          method="post"
          action={`/api/lite/apps/${encodeURIComponent(current.name)}/open?appId=${encodeURIComponent(current.appId)}${current.standalone ? '' : '&tab=' + current.id}`}
          target="_blank"
          rel="noopener"
        />
      )}
    </header>
  )
}

export function displayRecords(items: Presentation[]) {
  return items.filter((t) => !t.unavailable && !t.standalone).sort((a, b) => b.seq - a.seq)
}
type EntryProps = {
  items: Presentation[]
  overview: Overview
  pick: (id: string) => void
  open: (resource: string) => void
  create: () => void
  show: (menu: 'apps' | 'chats') => void
  single: boolean // One column: keep resources short so conversations stay in reach.
}
function RecentResources({ items, open, show, single }: EntryProps) {
  const records = displayRecords(items).slice(0, single ? 5 : 14)
  return (
    <section>
      <header>
        <h2>最近展示</h2>
        <button onClick={() => show('apps')}>资源库</button>
      </header>
      {records.map((t) => (
        <button key={t.resource} className="home-row" onClick={() => open(t.resource)}>
          {t.handler ? <FileText size={17} /> : <Boxes size={17} />}
          <span>{t.title}</span>
        </button>
      ))}
      {!records.length && <p>还没有展示记录。</p>}
    </section>
  )
}
function RecentChats({ overview, pick, create, show }: EntryProps) {
  const recent = overview.items
    .filter((s) => !s.archived)
    .sort((a, b) => Number(!!b.pendingFork) - Number(!!a.pendingFork) || b.at - a.at)
    .slice(0, 10)
  return (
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
          <ChatIcon session={s} />
          <span>
            {s.title || '新对话'}
            <small>{displayPath(s.cwd || overview.directory, overview.home)}</small>
          </span>
        </button>
      ))}
      {!recent.length && <p>还没有对话。</p>}
    </section>
  )
}
// The home, while nothing is open.
export function Entry(props: EntryProps) {
  return (
    <div className="bench-home">
      <div>
        <RecentResources {...props} />
        <RecentChats {...props} />
      </div>
    </div>
  )
}
