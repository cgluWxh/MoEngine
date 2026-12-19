import { useLayoutEffect, useRef, useState } from 'react'
import { FolderOpen, Square, X } from 'lucide-react'
import type { ComposerHost } from './FloatingComposer'
import { type ChatClient, type Overview, displayPath, message, preferredModel } from './client'
import { Messages } from './Messages'
import { DirectoryPicker } from './DirectoryPicker'
import { Composer } from './Composer'
import { draftParts, pack, serialize } from './attachments'
import { useDraft } from './useDraft'
import { useConversation } from './useConversation'

interface Props {
  api: ChatClient
  id: string
  overview: Overview
  refresh: () => void
  report: (
    state: Pick<ComposerHost, 'cwd' | 'title' | 'model' | 'effort' | 'busy' | 'paused' | 'offline'>,
    revision?: number,
  ) => void
  images: string[]
  setImages: React.Dispatch<React.SetStateAction<string[]>>
  children: React.ReactNode
  create: () => void
}
export function Conversation({
  api,
  id,
  overview,
  refresh,
  report,
  children,
  create,
  images,
  setImages,
}: Props) {
  const { snapshot, history, error, offline, older } = useConversation(api, id, refresh)
  const { draft, change, error: draftError, flush } = useDraft(api, id, refresh)
  const [failure, fail] = useState(''),
    [sending, setSending] = useState(false)
  const parts = draftParts(draft?.quote || '')
  const [choice, setChoice] = useState(''),
    [effort, setEffort] = useState(() => localStorage.getItem('zergit.effort') || 'high')
  const attempt = useRef<{ key: string; cid: string } | undefined>(undefined)
  const run = snapshot?.run,
    page = history?.page,
    session = overview.items.find((s) => s.id === id)
  const fixed = history?.session.cwd || run?.session.cwd
  const cwd = fixed || draft?.cwd || overview.directory
  const model =
    choice ||
    preferredModel(history?.session.model || session?.model || '') ||
    localStorage.getItem('zergit.model') ||
    'opus'
  const used = run?.live.used || page?.used || 0,
    win = snapshot?.window || history?.window || 0
  const ready = !!draft && !!history && !offline && !sending
  async function send(value: string) {
    if (!ready || !draft) return
    if (value.trimEnd() === '/new') {
      change({ text: '' }, true)
      create()
      return
    }
    const compact = value.trimEnd() === '/compact'
    const attachments = compact ? [] : images
    const text = compact ? '/compact' : serialize(parts, value)
    const key = JSON.stringify([id, text, attachments, model, effort, cwd])
    if (attempt.current?.key !== key) attempt.current = { key, cid: crypto.randomUUID() }
    setSending(true)
    fail('')
    try {
      await api.send(id, { text, images: attachments, model, effort, cid: attempt.current.cid }, cwd)
      attempt.current = undefined
      if (!compact) setImages([])
      change({ text: '', quote: compact ? draft.quote : '', cwd }, true)
      refresh()
    } catch (e) {
      fail('未确认发送：' + message(e))
    } finally {
      setSending(false)
    }
  }
  const control = (action: string, cid?: string) => {
    fail('')
    void api.control(id, action, cid).catch((e) => fail(message(e)))
  }
  const live = run?.live.items ?? []
  const active = run?.id && !run.stopping ? run.live : null
  const output = active?.output ?? 0
  const count = output >= 1000 ? `${(output / 1000).toFixed(1)}k` : output
  const suffix = output ? ` · ${count} ↓` : ''
  const status = run?.stopping ? '正在停止…' : active ? active.status + suffix : ''
  const queue = run?.queue ?? []
  const title = session?.title || history?.session.title || '新对话'
  const busy = !!run?.id,
    paused = !busy && queue.length > 0
  useLayoutEffect(
    () => report({ cwd, title, model, effort, busy, paused, offline }, snapshot?.workspaceRevision),
    [report, cwd, title, model, effort, busy, paused, offline, snapshot?.workspaceRevision],
  )
  return (
    <>
      <section className="conversation">
        {children}
        <Messages
          id={id}
          items={page?.items ?? []}
          live={active?.activeTool ? live.slice(0, -1) : live}
          before={page?.before ?? 0}
          older={older}
          status={status}
          ready={!!history}
        />
        <div className="compose-area z-column">
          {queue.length > 0 && (
            <div className="z-queue">
              <header>
                {run?.id ? '排队中' : '已暂停'} · {queue.length}
                {!run?.id && <button onClick={() => control('resume')}>继续队列</button>}
              </header>
              {queue.map((p) => (
                <div key={p.cid}>
                  <span title={p.text}>{p.text}</span>
                  <button title="移除" onClick={() => control('remove', p.cid)}>
                    <X size={14} />
                  </button>
                </div>
              ))}
            </div>
          )}
          {(error || draftError || failure || run?.error) && (
            <div className="z-error" role="alert">
              {error || draftError || failure || run?.error}
              {draftError && <button onClick={flush}>重试保存</button>}
            </div>
          )}
          <Composer
            title={title}
            cwd={cwd}
            disabled={!ready}
            loading={!draft}
            sending={sending}
            busy={busy}
            text={draft?.text ?? ''}
            edit={(text) => change({ text, cwd })}
            parts={parts}
            change={(next) => change({ quote: pack(next), cwd })}
            images={images}
            setImages={setImages}
            model={model}
            effort={effort}
            setModel={(v) => {
              setChoice(v)
              localStorage.setItem('zergit.model', v)
            }}
            setEffort={(v) => {
              setEffort(v)
              localStorage.setItem('zergit.effort', v)
            }}
            submit={send}
          >
            {used > 0 && (
              <small title={`上下文 ${used.toLocaleString()}${win ? ' / ' + win.toLocaleString() : ''}`}>
                {win ? `${Math.round((100 * used) / win)}%` : `${(used / 1000).toFixed(1)}k`}
              </small>
            )}
            {run?.id && (
              <button
                className="z-stop"
                title="停止当前任务，暂停队列"
                disabled={run.stopping}
                onClick={() => control('stop', run.id)}
              >
                <Square fill="currentColor" size={14} />
              </button>
            )}
          </Composer>
          <div className="z-hint">
            {offline ? (
              <span>正在重新连接…</span>
            ) : fixed ? (
              <span className="folder-label" title={cwd}>
                <FolderOpen size={14} />
                <span>{displayPath(cwd, overview.home)}</span>
              </span>
            ) : (
              <DirectoryPicker
                api={api}
                value={cwd}
                overview={overview}
                onChange={(cwd) => change({ cwd }, true)}
              />
            )}
            <span>{images.length ? '图片仅保留在此页面' : 'Enter 换行 · Ctrl + Enter 发送'}</span>
          </div>
        </div>
      </section>
    </>
  )
}
