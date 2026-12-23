import { useEffect, useRef, useState } from 'react'
import { useAppNotices, useDiagnostics, type AppNotices } from './useAppNotices'
import { ComposerBridge, type ComposerHost } from './FloatingComposer'
import {
  Boxes,
  TriangleAlert,
  Wrench,
  FileText,
  ExternalLink,
  Download,
  Maximize2,
  Columns2,
  GripVertical,
  MessageSquare,
  Ellipsis,
  Star,
  RefreshCw,
  X,
} from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from '@/ui/toast'
import { acceptRefresh, hasInitial } from './shared'
import { browserPermissions } from '@/layout/browserPermissions'
import { BuiltinView } from './BuiltinApps'
import { canCloseDocument, unsaved } from './DocumentView'
import { api } from '@/api/client'
import { downloadURL, message, type Presentation } from './client'
import './panel.css'

interface Props {
  tabs: Presentation[]
  ask: ComposerHost
  panel: Presentation
  select: (id: string) => void
  close: (id: string) => void
  width: number
  resize: (v: number) => void
  full: boolean
  expand: () => void
  related: () => void
  visible: boolean
}

// Keep the same iframe across text deltas, KV writes and repeated presentations.
// A new one-use grant is only needed when the frame itself is mounted or refreshed.
function AppFrame({
  panel,
  ask,
  notices,
  reloaded,
}: Pick<Props, 'panel' | 'ask'> & { notices: AppNotices; reloaded: boolean }) {
  const { name, title, appId } = panel
  const frame = useRef<HTMLIFrameElement>(null)
  const [launchID] = useState(panel.id)
  const [src, setSrc] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const path = `/api/lite/apps/${encodeURIComponent(name)}/open?appId=${encodeURIComponent(appId)}${panel.standalone ? '' : '&tab=' + launchID}`
    void api<{ url: string }>('POST', path, undefined, { signal: controller.signal })
      .then(({ url }) => {
        if (!controller.signal.aborted) setSrc(hasInitial(launchID) ? url + '&init=1' : url)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(message(e))
      })
    return () => controller.abort()
  }, [appId, name, launchID, panel.standalone])
  useDiagnostics(frame, src, panel, notices)
  if (!src) return <p className="z-loading">{error || '正在打开应用…'}</p>
  return (
    <>
      <ComposerBridge
        reloaded={reloaded}
        frame={frame}
        origin={new URL(src).origin}
        host={ask}
        panel={panel}
      />
      <iframe
        ref={frame}
        title={title}
        src={src}
        referrerPolicy="no-referrer"
        allow={browserPermissions}
      />
    </>
  )
}

function TabContent({
  panel,
  ask,
  active,
  refreshID,
  notices,
}: Pick<Props, 'panel' | 'ask'> & { active: boolean; refreshID: number; notices: AppNotices }) {
  // Restoring a session should not launch all background apps and grant
  // workspace access before they are viewed.
  const [loaded, setLoaded] = useState(active ? panel.id : '')
  const [reload, setReload] = useState(0)
  const previous = useRef(refreshID)
  const [opened, setOpened] = useState(panel)
  useEffect(() => {
    if (panel.handler !== opened.handler && !unsaved.has(panel.resource)) setOpened(panel)
  }, [panel, opened.handler])
  useEffect(() => {
    if (previous.current !== refreshID) {
      previous.current = refreshID
      setLoaded(panel.id)
      setOpened(panel)
      setReload((n) => n + 1)
    }
  }, [refreshID, panel.id])
  if (!loaded) {
    if (active) setLoaded(panel.id)
    return null
  }
  return (
    <div className="tab-content" hidden={!active}>
      {panel.handler || panel.markdown ? (
        <>
          {opened.handler !== panel.handler && unsaved.has(panel.resource) && (
            <button
              onClick={() => {
                if (canCloseDocument(panel.resource)) setOpened(panel)
              }}
            >
              当前文件有未保存修改，放弃并切换打开方式…
            </button>
          )}
          <BuiltinView
            key={reload}
            panel={opened.handler === panel.handler ? panel : opened}
            active={active}
          />
        </>
      ) : (
        <AppFrame key={reload} reloaded={reload > 0} panel={panel} ask={ask} notices={notices} />
      )}
    </div>
  )
}

export function AppPanel({
  panel: active,
  tabs,
  select,
  close,
  width,
  resize,
  full,
  expand,
  related,
  visible,
  ask,
}: Props) {
  const cache = useQueryClient()
  async function favorite() {
    try {
      await api('PUT', `/api/lite/apps/${encodeURIComponent(active.name)}/favorite`, {
        projectId: active.projectId,
        favorite: !active.favorite,
      })
      await cache.invalidateQueries({ queryKey: ['lite-library'] })
    } catch (e) {
      toast.error(e)
    }
  }
  const [, setRevision] = useState(0)
  useEffect(() => {
    const update = () => setRevision((n) => n + 1)
    window.addEventListener('moe.documentDirty', update)
    return () => window.removeEventListener('moe.documentDirty', update)
  }, [])
  const [refreshes, setRefreshes] = useState<Record<string, number>>({})
  function refresh(t: Presentation) {
    if (!canCloseDocument(t.resource)) return
    const latest = tabs.find((item) => item.resource === t.resource)
    if (latest) acceptRefresh(latest)
    select(t.resource)
    setRefreshes((old) => ({ ...old, [t.resource]: (old[t.resource] ?? 0) + 1 }))
  }
  // A background error must never inherit the foreground app's identity.
  function askFor(t: Presentation): ComposerHost {
    if (t.resource === active.resource) return ask
    const session = t.origin || ''
    const member = ask.overview.items.find((s) => s.id === session)
    return {
      ...ask,
      session,
      intent: t.id,
      scope: t.scope || '',
      cwd: member?.cwd || ask.overview.directory,
      title: member?.title || t.title,
      busy: !!member?.running,
      paused: false,
    }
  }
  const notices = useAppNotices(tabs, askFor, refresh)
  return (
    <aside className="app-panel" style={{ flexBasis: `${width}%` }}>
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
      <header>
        <div className="panel-tabs">
          {tabs.map((t) => (
            <div key={t.resource} className={t === active || t.id === active.id ? 'current' : ''}>
              <button
                title={t.name}
                aria-pressed={t.id === active.id}
                onClick={() => select(t.resource)}
              >
                {t.handler ? <FileText size={15} /> : <Boxes size={15} />}
                <span>
                  {t.projectId &&
                  tabs.some((other) => other !== t && other.projectId === t.projectId)
                    ? `${t.standalone ? '默认' : t.scope?.slice(0, 8)} · ${t.title}`
                    : t.title}
                  {unsaved.has(t.resource) ? ' *' : ''}
                </span>
              </button>
              {notices.failed(t) && (
                <button title="查看应用异常" onClick={() => notices.show(t)}>
                  <TriangleAlert size={15} className="text-danger" />
                </button>
              )}
              {notices.updated(t) && (
                <button title="刷新已更新的应用" onClick={() => refresh(t)}>
                  <RefreshCw size={15} className="text-brand-strong" />
                </button>
              )}
              <button
                title={`关闭 ${t.title}`}
                onClick={() => canCloseDocument(t.resource) && close(t.resource)}
              >
                <X size={13} />
              </button>
            </div>
          ))}
        </div>
        <button title="关联对话" onClick={related}>
          <MessageSquare size={17} />
        </button>
        <button className="expand-panel" title={full ? '分栏' : '全屏'} onClick={expand}>
          {full ? <Columns2 size={16} /> : <Maximize2 size={16} />}
        </button>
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
              <DropdownMenu.Item onSelect={() => refresh(active)}>
                <RefreshCw size={16} />
                刷新
              </DropdownMenu.Item>
              {active.handler && active.tool && (
                <DropdownMenu.Item onSelect={() => notices.fix(active.resource)}>
                  <Wrench size={16} />让 AI 修复打开器
                </DropdownMenu.Item>
              )}
              {active.handler ? (
                <DropdownMenu.Item asChild>
                  <a href={downloadURL(active.id)} download>
                    <Download size={16} />
                    下载
                  </a>
                </DropdownMenu.Item>
              ) : (
                <>
                  <DropdownMenu.Item onSelect={() => notices.fix(active.resource)}>
                    <Wrench size={16} />让 AI 修复
                  </DropdownMenu.Item>
                  <DropdownMenu.Item
                    onSelect={() => document.getElementById('app-external')?.click()}
                  >
                    <ExternalLink size={16} />
                    外部打开
                  </DropdownMenu.Item>
                  <DropdownMenu.Item onSelect={() => void favorite()}>
                    <Star size={16} />
                    {active.favorite ? '取消收藏' : '收藏'}
                  </DropdownMenu.Item>
                </>
              )}
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
      </header>
      {!active.handler && (
        <form
          hidden
          method="post"
          action={`/api/lite/apps/${encodeURIComponent(active.name)}/open?appId=${encodeURIComponent(active.appId)}${active.standalone ? '' : '&tab=' + active.id}`}
          target="_blank"
          rel="noopener"
        >
          <button id="app-external" />
        </form>
      )}

      {/* Reordering live iframe nodes on re-show can reload them. */}
      {tabs
        .slice()
        .sort((a, b) => a.resource.localeCompare(b.resource))
        .map((t) => {
          const first =
            t.fileKey &&
            (t.handler === 'builtin:text' || t.markdown) &&
            tabs.find((x) => x.fileKey === t.fileKey)
          if (first && first.resource !== t.resource)
            return (
              <div key={t.resource} hidden={active.id !== t.id} className="tab-content">
                <button onClick={() => select(first.resource)}>
                  该文件已在其他任务中打开，切换到原标签
                </button>
              </div>
            )
          return (
            <TabContent
              key={t.resource}
              panel={t}
              ask={askFor(t)}
              notices={notices}
              active={visible && active.id === t.id}
              refreshID={refreshes[t.resource] ?? 0}
            />
          )
        })}
    </aside>
  )
}
