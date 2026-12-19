import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { ArrowUp, FolderOpen, ImagePlus, Quote, Square, X } from 'lucide-react'
import type { AskHost } from './AskAI'
import { type ChatClient, type Overview, displayPath, message, preferredModel } from './client'
import { Messages } from './Messages'
import { DirectoryPicker } from './DirectoryPicker'
import { usePrefixMenu } from './usePrefixMenu'
import { useDraft } from './useDraft'
import { useConversation } from './useConversation'

interface Props {
  api: ChatClient
  id: string
  overview: Overview
  refresh: () => void
  report: (
    state: Pick<AskHost, 'cwd' | 'title' | 'model' | 'effort' | 'busy' | 'paused' | 'offline'>,
    revision?: number,
  ) => void
  images: string[]
  setImages: React.Dispatch<React.SetStateAction<string[]>>
  children: React.ReactNode
  create: () => void
}
const imageTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp']
const readImage = (f: File) =>
  new Promise<string>((resolve, reject) => {
    if (!imageTypes.includes(f.type) || f.size > 12 * 1024 * 1024) {
      reject(new Error('仅支持 12 MiB 以内的 PNG、JPEG、GIF、WebP'))
      return
    }
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result))
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(f)
  })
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
    [sending, setSending] = useState(false),
    [uploading, setUploading] = useState(false)
  const [choice, setChoice] = useState(''),
    [effort, setEffort] = useState(() => localStorage.getItem('zerg.effort') || 'high')
  const input = useRef<HTMLTextAreaElement>(null),
    file = useRef<HTMLInputElement>(null)
  const attempt = useRef<{ key: string; cid: string } | undefined>(undefined)
  const run = snapshot?.run,
    page = history?.page,
    session = overview.items.find((s) => s.id === id)
  const fixed = history?.session.cwd || run?.session.cwd
  const cwd = fixed || draft?.cwd || overview.directory
  const model =
    choice ||
    preferredModel(history?.session.model || session?.model || '') ||
    localStorage.getItem('zerg.model') ||
    'opus'
  const used = run?.live.used || page?.used || 0,
    win = snapshot?.window || history?.window || 0
  const ready = !!draft && !!history && !offline && !sending && !uploading
  const canSend = ready && !!(draft.text.trim() || images.length)
  const quoteRef = useRef<(s: string) => void>(() => {})
  quoteRef.current = (s) => {
    if (!draft || sending) return
    change({ quote: draft.quote ? draft.quote + '\n\n' + s : s, cwd })
    input.current?.focus()
  }
  const quote = useCallback((s: string) => quoteRef.current(s), [])
  useLayoutEffect(() => {
    const el = input.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = el.scrollHeight + 'px'
  }, [draft?.text])
  async function attach(files: File[]) {
    if (sending || uploading) return
    setUploading(true)
    fail('')
    try {
      const added = await Promise.all(files.map(readImage))
      setImages((old) => old.concat(added))
    } catch (e) {
      fail(message(e))
    } finally {
      setUploading(false)
    }
  }
  const prefix = usePrefixMenu(
    api,
    cwd,
    input,
    draft?.text ?? '',
    (text) => change({ text, cwd }),
    (command) => void send(command),
  )
  async function send(value = draft?.text ?? '') {
    if (!canSend || !draft) return
    if (value.trimEnd() === '/new') {
      change({ text: '' }, true)
      create()
      return
    }
    const compact = value.trimEnd() === '/compact'
    const attachments = compact ? [] : images
    const text = compact
      ? '/compact'
      : (draft.quote
          ? draft.quote
              .split('\n')
              .map((s) => '> ' + s)
              .join('\n') + '\n\n'
          : '') + draft.text.trim()
    const key = JSON.stringify([text, attachments, model, effort, cwd])
    if (attempt.current?.key !== key) attempt.current = { key, cid: crypto.randomUUID() }
    setSending(true)
    fail('')
    try {
      await api.send(id, { text, images: attachments, model, effort, cid: attempt.current.cid }, cwd)
      attempt.current = undefined
      if (!compact) setImages([])
      change({ text: '', quote: compact ? draft.quote : '', cwd }, true)
      refresh()
      input.current?.focus()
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
          quote={quote}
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
          <div className="z-composer">
            {draft?.quote && (
              <div className="z-quoted">
                <Quote size={16} />
                <span title={draft.quote}>{draft.quote}</span>
                <button onClick={() => change({ quote: '' })}>
                  <X size={16} />
                </button>
              </div>
            )}
            {!!images.length && (
              <div className="z-images">
                {images.map((src, i) => (
                  <button
                    key={i}
                    title="移除图片"
                    onClick={() => setImages(images.filter((_, j) => i !== j))}
                  >
                    <img src={src} alt="待发送" />
                    <X size={13} />
                  </button>
                ))}
              </div>
            )}
            {prefix.menu}
            <textarea
              ref={input}
              rows={2}
              disabled={!draft}
              readOnly={sending}
              placeholder={run?.id ? '继续输入，发送后加入队列…' : '给 Claude 发消息…'}
              value={draft?.text ?? ''}
              onChange={(e) => {
                prefix.track(e.currentTarget)
                change({ text: e.target.value, cwd })
              }}
              onSelect={(e) => prefix.track(e.currentTarget)}
              onBlur={prefix.close}
              onPaste={(e) => {
                const files = Array.from(e.clipboardData.files)
                if (files.length) {
                  e.preventDefault()
                  void attach(files)
                }
              }}
              onKeyDown={(e) => {
                prefix.keyDown(e)
                if (e.key === 'Enter' && e.ctrlKey && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                  e.preventDefault()
                  void send()
                }
              }}
            />
            <div className="z-controls">
              <input
                hidden
                ref={file}
                type="file"
                multiple
                accept={imageTypes.join(',')}
                onChange={(e) => {
                  void attach(Array.from(e.target.files ?? []))
                  e.target.value = ''
                }}
              />
              <button title="添加图片" disabled={sending || uploading} onClick={() => file.current?.click()}>
                <ImagePlus size={18} />
              </button>
              <select
                aria-label="模型"
                value={model}
                onChange={(e) => {
                  setChoice(e.target.value)
                  localStorage.setItem('zerg.model', e.target.value)
                }}
              >
                <option value="opus">Opus</option>
                <option value="sonnet">Sonnet</option>
                <option value="haiku">Haiku</option>
              </select>
              <select
                aria-label="思考强度"
                value={effort}
                onChange={(e) => {
                  setEffort(e.target.value)
                  localStorage.setItem('zerg.effort', e.target.value)
                }}
              >
                {['low', 'medium', 'high', 'xhigh', 'max'].map((v) => (
                  <option key={v}>{v}</option>
                ))}
              </select>
              <span className="z-spacer" />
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
              <button
                className="z-send"
                title={run?.id ? '加入队列 (Ctrl+Enter)' : '发送 (Ctrl+Enter)'}
                disabled={!canSend}
                onClick={() => void send()}
              >
                <ArrowUp size={20} />
              </button>
            </div>
          </div>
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
            <span>
              {uploading
                ? '读取图片中…'
                : sending
                  ? '正在发送…'
                  : images.length
                    ? '图片仅保留在此页面'
                    : 'Enter 换行 · Ctrl + Enter 发送'}
            </span>
          </div>
        </div>
      </section>
    </>
  )
}
