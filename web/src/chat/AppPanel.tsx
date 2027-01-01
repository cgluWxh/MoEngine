import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useAppNotices, useDiagnostics, type AppNotices } from './useAppNotices'
import { ComposerBridge, type ComposerHost } from './FloatingComposer'
import { acceptRefresh, hasInitial } from './shared'
import { browserPermissions } from '@/layout/browserPermissions'
import { canCloseDocument, markDocument, unsaved } from './documents'
import { useFrameSelection } from './AttachmentCards'
import { api } from '@/api/client'
import { message, type Overview, type Presentation } from './client'
import {
  bothOpen,
  isShown,
  onScreen,
  resourceTab,
  sideOf,
  sides,
  type Layout,
  type Side,
} from './layout'
import { PanelBar, type TabActions } from './PanelBar'
import './panel.css'

type Props = { panel: Presentation; ask: ComposerHost; noQuote: boolean }

// Keep the same iframe across text deltas, KV writes and repeated presentations.
// A new one-use grant is only needed when the frame itself is mounted or refreshed.
function AppFrame({
  panel,
  ask,
  notices,
  noQuote,
  reloaded,
}: Props & { notices: AppNotices; reloaded: boolean }) {
  const { title, appId, resource } = panel
  const name = panel.editor ?? panel.name
  const offer = useFrameSelection()
  const frame = useRef<HTMLIFrameElement>(null)
  const instance = useRef('')
  const [launchID] = useState(panel.id)
  const documentApp = !!panel.editor
  const [src, setSrc] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const path = `/api/lite/apps/${encodeURIComponent(name)}/open?appId=${encodeURIComponent(appId)}${panel.standalone ? '' : '&tab=' + launchID}`
    void api<{ url: string }>('POST', path, undefined, { signal: controller.signal })
      .then(({ url }) => {
        // A document can validate a line number only after its first read.
        if (!controller.signal.aborted)
          setSrc(!documentApp && hasInitial(launchID) ? url + '&init=1' : url)
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(message(e))
      })
    return () => controller.abort()
  }, [appId, name, launchID, panel.standalone, documentApp])
  useLayoutEffect(() => {
    if (!src) return
    const origin = new URL(src).origin
    function syncQuote() {
      if (instance.current)
        frame.current?.contentWindow?.postMessage(
          {
            type: 'moe.state.v1',
            instance: instance.current,
            op: 'quoteEnabled',
            enabled: !noQuote,
          },
          origin,
        )
    }
    syncQuote()
    function receive(event: MessageEvent) {
      const message = event.data
      if (
        event.origin !== origin ||
        !frame.current ||
        event.source !== frame.current.contentWindow ||
        message?.type !== 'moe.state.v1'
      )
        return
      if (message.op === 'ready') {
        instance.current = message.instance
        if (noQuote) syncQuote()
      }
      if (message.op === 'closed') {
        instance.current = ''
        markDocument(resource, false)
        offer(frame.current, resource, title)
      }
      if (message.op === 'document' && typeof message.dirty === 'boolean')
        markDocument(resource, message.dirty)
      if (message.op === 'selection' && (!noQuote || message.dismiss))
        offer(frame.current, resource, title, message)
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [src, title, offer, resource, noQuote])
  useEffect(() => () => markDocument(resource, false), [resource])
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

// Two live editors could overwrite each other. Viewers can share a file.
const edits = (t: Presentation) => t.handler === 'markdown-editor' || t.handler === 'text-editor'
type Place = { resource: string; side: Side; active: boolean }
// Out of view keeps its real size: an app must not measure zero, lose its
// scroll position or lay itself out again just because it is covered.
function View({ resource, side, active, children }: Place & { children: ReactNode }) {
  return (
    <div
      className="tab-content"
      data-resource={resource}
      data-side={side}
      data-off={!active || undefined}
      inert={!active}
    >
      {children}
    </div>
  )
}

function TabContent({
  panel,
  ask,
  refreshID,
  noQuote,
  notices,
  ...place
}: Place & Props & { refreshID: number; notices: AppNotices }) {
  const { active } = place
  // Restoring a session should not launch all background apps and grant
  // workspace access before they are viewed.
  const [loaded, setLoaded] = useState(active ? panel.id : '')
  const [reload, setReload] = useState(0)
  const previous = useRef(refreshID)
  const [opened, setOpened] = useState(panel)
  useEffect(() => {
    if (
      (panel.handler !== opened.handler || panel.editor !== opened.editor) &&
      !unsaved.has(panel.resource)
    )
      setOpened(panel)
  }, [panel, opened.handler, opened.editor])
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
  const switching = opened.handler !== panel.handler || opened.editor !== panel.editor
  const current = switching ? opened : panel
  return (
    <View {...place}>
      {switching && unsaved.has(panel.resource) && (
        <button
          onClick={() => {
            if (canCloseDocument(panel.resource)) setOpened(panel)
          }}
        >
          当前文件有未保存修改，放弃并切换打开方式…
        </button>
      )}
      <AppFrame
        key={`${current.editor ?? ''}:${reload}`}
        reloaded={reload > 0}
        noQuote={noQuote}
        panel={current}
        ask={ask}
        notices={notices}
      />
    </View>
  )
}

// Every running view lives under one parent, in an order that does not depend on
// side or selection. Moving a tab only changes where CSS places it: a different
// parent, or even a reordered sibling, would reload the iframe and lose its work.
export function Panels({
  layout,
  single,
  resources,
  pin,
  askFor,
  actions,
  children,
  ...bar
}: {
  layout: Layout
  single: boolean
  resources: Map<string, Presentation>
  pin: (t: Presentation) => void
  askFor: (t: Presentation) => ComposerHost
  actions: Omit<TabActions, 'refresh' | 'pin'>
  overview: Overview
  chatTitle: (session: string) => string
  children: ReactNode
}) {
  const [, setRevision] = useState(0)
  useEffect(() => {
    const update = () => setRevision((n) => n + 1)
    window.addEventListener('moe.documentDirty', update)
    return () => window.removeEventListener('moe.documentDirty', update)
  }, [])
  const [refreshes, setRefreshes] = useState<Record<string, number>>({})
  const open = sides.flatMap((side) =>
    layout[side].tabs.flatMap((t) => (t.kind === 'resource' ? (resources.get(t.view) ?? []) : [])),
  )
  const [noQuote, setNoQuote] = useState(() => new Set<string>())
  const retained = [...noQuote].filter((id) => open.some((t) => t.resource === id))
  if (retained.length !== noQuote.size) setNoQuote(new Set(retained))
  function toggleQuote(id: string) {
    const next = new Set(noQuote)
    if (!next.delete(id)) next.add(id)
    setNoQuote(next)
  }
  function refresh(t: Presentation) {
    if (!canCloseDocument(t.resource)) return
    const latest = resources.get(t.resource)
    if (latest) acceptRefresh(latest)
    actions.select(resourceTab(t.resource))
    setRefreshes((old) => ({ ...old, [t.resource]: (old[t.resource] ?? 0) + 1 }))
  }
  const notices = useAppNotices(open, askFor, refresh)
  // One editor per file. The view that claimed it keeps it while open, even if
  // moving tabs changes their order.
  const owners = useRef(new Map<string, string>())
  const claims = new Map<string, string>()
  for (const t of open) {
    if (!t.fileKey || !edits(t)) continue
    const owner = owners.current.get(t.fileKey)
    if (owner === t.resource || !claims.has(t.fileKey)) claims.set(t.fileKey, t.resource)
  }
  useLayoutEffect(() => {
    owners.current = claims
  })
  return (
    <>
      {sides.map((side) => (
        <PanelBar
          key={side}
          side={side}
          panel={layout[side]}
          off={!isShown(layout, side, single)}
          solo={bothOpen(layout) ? layout.solo : undefined}
          single={single}
          resources={resources}
          open={open}
          notices={notices}
          noQuote={noQuote}
          toggleQuote={toggleQuote}
          actions={{
            ...actions,
            refresh,
            pin,
            close: (t) => {
              if (t.kind === 'chat' || canCloseDocument(t.view)) actions.close(t)
            },
          }}
          {...bar}
        />
      ))}
      {children}
      {open
        .slice()
        .sort((a, b) => (a.resource < b.resource ? -1 : 1))
        .map((t) => {
          const tab = resourceTab(t.resource)
          const place = {
            resource: t.resource,
            side: sideOf(layout, tab)!,
            active: onScreen(layout, tab, single),
          }
          const owner = t.fileKey && edits(t) && claims.get(t.fileKey)
          return owner && owner !== t.resource ? (
            <View key={t.resource} {...place}>
              <button onClick={() => actions.select(resourceTab(owner))}>
                该文件已在其他任务中打开，切换到原标签
              </button>
            </View>
          ) : (
            <TabContent
              key={t.resource}
              {...place}
              panel={t}
              noQuote={noQuote.has(t.resource)}
              ask={askFor(t)}
              notices={notices}
              refreshID={refreshes[t.resource] ?? 0}
            />
          )
        })}
    </>
  )
}
