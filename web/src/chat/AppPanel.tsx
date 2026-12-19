import { useEffect, useRef, useState } from 'react'
import { ComposerBridge, type ComposerHost } from './FloatingComposer'
import {
  Boxes,
  FileText,
  ExternalLink,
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
import { DocumentView } from './DocumentView'
import { api } from '@/api/client'
import { message, type Presentation } from './client'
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
function AppFrame({ panel, ask }: Pick<Props, 'panel' | 'ask'>) {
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
        if (!controller.signal.aborted) setSrc(url)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(message(e))
      })
    return () => controller.abort()
  }, [appId, name, launchID, panel.standalone])
  if (!src) return <p className="z-loading">{error || '正在打开应用…'}</p>
  return (
    <>
      <ComposerBridge frame={frame} origin={new URL(src).origin} host={ask} panel={panel} />
      <iframe
        ref={frame}
        title={title}
        src={src}
        referrerPolicy="no-referrer"
        sandbox="allow-scripts allow-same-origin allow-forms allow-downloads"
      />
    </>
  )
}

function TabContent({
  panel,
  ask,
  active,
  refreshID,
}: Pick<Props, 'panel' | 'ask'> & { active: boolean; refreshID: number }) {
  // Restoring a session should not launch all background apps and grant
  // workspace access before they are viewed.
  const [loaded, setLoaded] = useState(active ? panel.id : '')
  const [reload, setReload] = useState(0)
  const previous = useRef(refreshID)
  useEffect(() => {
    if (previous.current !== refreshID) {
      previous.current = refreshID
      setLoaded(panel.id)
      setReload((n) => n + 1)
    }
  }, [refreshID, panel.id])
  if (!loaded) {
    if (active) setLoaded(panel.id)
    return null
  }
  return (
    <div className="tab-content" hidden={!active}>
      {panel.markdown ? (
        <DocumentView key={reload} panel={panel} active={active} />
      ) : (
        <>
          {loaded !== panel.id && (
            <div className="panel-update">
              收到新的展示请求，是否刷新页面？
              <button
                onClick={() => {
                  setLoaded(panel.id)
                  setReload((n) => n + 1)
                }}
              >
                刷新
              </button>
              <button onClick={() => setLoaded(panel.id)}>忽略</button>
            </div>
          )}
          <AppFrame key={reload} panel={panel} ask={ask} />
        </>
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
  const [refreshes, setRefreshes] = useState<Record<string, number>>({})
  function refresh() {
    setRefreshes((old) => ({ ...old, [active.resource]: (old[active.resource] ?? 0) + 1 }))
  }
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
              <button title={t.name} aria-pressed={t.id === active.id} onClick={() => select(t.resource)}>
                {t.markdown ? <FileText size={15} /> : <Boxes size={15} />}
                <span>
                  {t.projectId && tabs.some((other) => other !== t && other.projectId === t.projectId)
                    ? `${t.standalone ? '默认' : t.scope?.slice(0, 8)} · ${t.title}`
                    : t.title}
                </span>
              </button>
              <button title={`关闭 ${t.title}`} onClick={() => close(t.resource)}>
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
            <DropdownMenu.Content className="app-more" align="end" sideOffset={6} collisionPadding={8}>
              <DropdownMenu.Item onSelect={refresh}>
                <RefreshCw size={16} />
                刷新
              </DropdownMenu.Item>
              {!active.markdown && (
                <>
                  <DropdownMenu.Item onSelect={() => document.getElementById('app-external')?.click()}>
                    <ExternalLink size={16} />
                    外部打开
                  </DropdownMenu.Item>
                  <DropdownMenu.Item onSelect={() => void favorite()}>
                    <Star size={16} />
                    {active.favorite ? '取消收藏' : '收藏到首页'}
                  </DropdownMenu.Item>
                </>
              )}
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
      </header>
      {!active.markdown && (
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
        .map((t) => (
          <TabContent
            key={t.resource}
            panel={t}
            ask={ask}
            active={visible && active.id === t.id}
            refreshID={refreshes[t.resource] ?? 0}
          />
        ))}
    </aside>
  )
}
