import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import { Modal } from './Modal'
import { X, Quote, Reply } from 'lucide-react'
import {
  uploadedFile,
  pastedPart,
  pasteStats,
  pasteSize,
  pasteLimit,
  type Attachment,
} from './attachments'
import { Code } from './Code'
import { isSendKey } from './sendKey'
import { clearSelection, readSelection } from './shared'
import { message } from './client'
import { Select } from '@/ui/Select'
import { toast } from '@/ui/toast'
import { wheelSideways } from '@/ui/wheelSideways'
import { chatMarkdown, copyChatSelection } from './selectionMarkdown'
import './composer.css'

type Sink = (a: Attachment) => void
// Where selected material came from. A chat's own text stays with that chat; a
// resource asks for a recommendation instead of using whichever chat is visible.
type From = { session?: string; resource?: string }
export type QuoteRoute = {
  recommend: (resource: string) => {
    value: string // Empty means a new discussion.
    options: { value: string; label: string }[]
  }
  open: (session: string) => void
  discuss: (resource: string, a: Attachment) => void
}
type FrameSelection = {
  instance: string
  dismiss?: boolean
  first?: DOMRectInit
  last?: DOMRectInit
  backwards?: boolean
}
type OfferSelection = (
  frame: HTMLIFrameElement,
  resource: string,
  title: string,
  selection?: FrameSelection,
) => void
type Slots = {
  chats: Map<string, Sink>
  titles: Map<string, string>
  waiting: Map<string, Attachment[]>
  floating?: Sink
  offer?: OfferSelection
  focus: 'chat' | 'floating'
  route: QuoteRoute
}
const createSlots = (route: QuoteRoute): Slots => ({
  chats: new Map(),
  titles: new Map(),
  waiting: new Map(),
  focus: 'chat',
  route,
})
const none: QuoteRoute = {
  recommend: () => ({ value: '', options: [] }),
  open: () => {},
  discuss: () => {},
}
const Quotes = createContext<Slots>(createSlots(none))
export function useQuoteTarget(floating: boolean, receive?: Sink, session = '', title = '') {
  const slots = useContext(Quotes)
  useLayoutEffect(() => {
    if (floating) {
      slots.floating = receive
      return () => {
        delete slots.floating
      }
    }
    if (!session) return
    slots.titles.set(session, title)
    if (!receive) return
    slots.chats.set(session, receive)
    return () => {
      slots.chats.delete(session)
    }
  }, [receive, session, title, slots, floating])
  // Material chosen for a chat that was not open yet. One per render: the next
  // receiver already includes the previous card.
  useEffect(() => {
    if (floating || !receive) return
    const next = slots.waiting.get(session)?.shift()
    if (next) receive(next)
    else slots.waiting.delete(session)
  })
  useLayoutEffect(() => {
    if (!floating) return
    slots.focus = 'floating'
    return () => {
      slots.focus = 'chat'
    }
  }, [floating, slots])
  return () => {
    slots.focus = floating ? 'floating' : 'chat'
  }
}
export function useQuote() {
  const slots = useContext(Quotes)
  return (a: Attachment, from: From) => deliver(slots, a, from)
}
// Apps that hand over their selections use the same popup as chat text.
export function useFrameSelection() {
  const slots = useContext(Quotes)
  return useCallback<OfferSelection>((...args) => slots.offer?.(...args), [slots])
}
function deliver(slots: Slots, a: Attachment, from: From, chosen?: string) {
  if (slots.floating && slots.focus === 'floating') {
    const title = from.session && slots.titles.get(from.session)
    return slots.floating({ ...a, source: a.source || (title ? `来自《${title}》` : undefined) })
  }
  const { route } = slots
  const target =
    chosen ?? from.session ?? (from.resource ? route.recommend(from.resource).value : '')
  if (!target) {
    if (from.resource) route.discuss(from.resource, a)
    return
  }
  const sink = slots.chats.get(target)
  if (sink) return sink(a)
  slots.waiting.set(target, [...(slots.waiting.get(target) ?? []), a])
  route.open(target)
}
export function QuoteLayer({
  children,
  enterSends,
  route,
}: {
  children: ReactNode
  enterSends?: boolean
  route: QuoteRoute
}) {
  const [slots] = useState<Slots>(() => createSlots(route))
  useLayoutEffect(() => {
    slots.route = route
  })
  const [selection, set] = useState<{
    text: string
    range?: Range
    highlighted?: Range
    source?: string
    from: From
    // Fixed when the text is selected. Later layout changes do not redirect it.
    target?: string
    options: { value: string; label: string }[]
    first: DOMRect
    last: DOMRect
    backwards: boolean
    reply?: string
    // Text stays in the app until the person quotes it.
    frame?: { element: HTMLIFrameElement; instance: string; title: string }
  }>()
  // Using the popup can collapse a selection in another frame, notably on touch.
  const held = useRef(false)
  const editing = selection?.reply !== undefined
  const popup = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    slots.offer = (element, resource, title, next) => {
      if (editing) return
      const box = element.getBoundingClientRect()
      const rect = (r?: DOMRectInit) =>
        r && [r.x, r.y, r.width, r.height].every(Number.isFinite)
          ? new DOMRect(box.x + r.x!, box.y + r.y!, r.width, r.height)
          : undefined
      const first = rect(next?.first),
        last = rect(next?.last)
      if (!next || !first || !last || element.closest('[data-off]')) {
        if (next && !next.dismiss && held.current) return
        return set((old) => (old?.frame?.element === element ? undefined : old))
      }
      held.current = false
      const { value, options } = route.recommend(resource)
      set({
        text: '',
        from: { resource },
        target: value,
        options,
        first,
        last,
        backwards: next.backwards === true,
        frame: { element, instance: next.instance, title },
      })
    }
    return () => {
      delete slots.offer
    }
  })
  const highlighted = selection?.highlighted
  useLayoutEffect(() => {
    if (!highlighted || !globalThis.CSS?.highlights || !globalThis.Highlight) return
    CSS.highlights.set('chat-quoted', new Highlight(highlighted))
    return () => {
      CSS.highlights.delete('chat-quoted')
    }
  }, [highlighted])
  const owner = selection?.frame?.element
  useEffect(() => {
    if (!owner || editing) return
    const close = () => set(undefined)
    // Covering or moving the tab leaves the popup without its text.
    const observer = new MutationObserver(close)
    const tab = owner.closest('.tab-content')
    if (tab) observer.observe(tab, { attributes: true })
    function outside(e: Event) {
      if (!(e.target instanceof Node && popup.current?.contains(e.target))) close()
    }
    document.addEventListener('pointerdown', outside, true)
    return () => {
      observer.disconnect()
      document.removeEventListener('pointerdown', outside, true)
    }
  }, [owner, editing])
  const { first, last, backwards } = selection ?? {}
  useLayoutEffect(() => {
    const el = popup.current
    if (!el || !first || !last) return
    const viewport = window.visualViewport
    // Choose a side once. Growing the reply must not flip it across the selection.
    let aboveSelection: boolean | undefined
    const place = () => {
      if (editing && matchMedia('(max-width: 760px)').matches) {
        el.style.removeProperty('left')
        el.style.removeProperty('top')
        return
      }
      const gap = matchMedia('(pointer: coarse)').matches ? 80 : 6
      const { width, height } = el.getBoundingClientRect()
      const left = viewport?.offsetLeft ?? 0,
        top = viewport?.offsetTop ?? 0
      const maxX = left + (viewport?.width ?? innerWidth) - width - 8
      const maxY = top + (viewport?.height ?? innerHeight) - height - 8
      const above = first.top - gap - height,
        below = last.bottom + gap
      const fitsAbove = above >= top + 8,
        fitsBelow = below <= maxY
      const preferred = backwards ? fitsAbove || !fitsBelow : !fitsBelow && fitsAbove
      if (aboveSelection === undefined || !editing) aboveSelection = preferred
      const up = aboveSelection
      const x = (up ? first.left : last.right) - width / 2
      el.style.left = `${Math.max(left + 8, Math.min(x, maxX))}px`
      el.style.top = `${Math.max(top + 8, Math.min(up ? above : below, maxY))}px`
    }
    place()
    const observer = new ResizeObserver(place)
    observer.observe(el)
    viewport?.addEventListener('resize', place)
    viewport?.addEventListener('scroll', place)
    window.addEventListener('resize', place)
    return () => {
      observer.disconnect()
      viewport?.removeEventListener('resize', place)
      viewport?.removeEventListener('scroll', place)
      window.removeEventListener('resize', place)
    }
  }, [first, last, backwards, editing])
  useEffect(() => {
    let previous: Range | undefined
    let backwards = false
    function select() {
      if (editing) return
      const s = window.getSelection(),
        text = s?.toString().trim(),
        node = s?.anchorNode
      const root = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>(
        '.turn-text',
      )
      if (!s || !text || !s.rangeCount || !root?.contains(s.focusNode)) {
        previous = undefined
        set((old) => (old?.frame ? old : undefined))
        return
      }
      const range = s.getRangeAt(0)
      // Safari can normalize focus while a touch handle is moving.
      if (matchMedia('(pointer: coarse)').matches) {
        const sameEnd =
          previous?.endContainer === range.endContainer && previous.endOffset === range.endOffset
        const sameStart =
          previous?.startContainer === range.startContainer &&
          previous.startOffset === range.startOffset
        backwards = sameEnd && (!sameStart || backwards)
      } else {
        backwards = s.focusNode === range.startContainer && s.focusOffset === range.startOffset
      }
      previous = range.cloneRange()
      const rects = Array.from(range.getClientRects()).filter((r) => r.width && r.height)
      const first = rects[0],
        last = rects.at(-1)
      if (!first || !last) return set(undefined)
      const from: From = {
        session: root.closest<HTMLElement>('[data-session]')?.dataset.session,
        resource: root.closest<HTMLElement>('[data-resource]')?.dataset.resource,
      }
      const advice = from.resource ? slots.route.recommend(from.resource) : undefined
      set({
        text,
        range: previous,
        from,
        target: advice?.value,
        options: advice?.options ?? [],
        source: root.dataset.source,
        first,
        last,
        backwards,
      })
    }
    function dismiss(e: Event) {
      if (e.target instanceof Element && e.target.closest('.quote-popup')) return
      // Scrolling the workbench does not move text inside an app.
      if (!editing) set((old) => (old?.frame ? old : undefined))
    }
    function key(e: KeyboardEvent) {
      // The target menu closes first.
      if (e.key === 'Escape' && !e.defaultPrevented) set(undefined)
    }
    document.addEventListener('copy', copyChatSelection)
    document.addEventListener('selectionchange', select)
    document.addEventListener('scroll', dismiss, true)
    document.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('copy', copyChatSelection)
      document.removeEventListener('selectionchange', select)
      document.removeEventListener('scroll', dismiss, true)
      document.removeEventListener('keydown', key)
    }
  }, [editing, slots])
  async function read() {
    const { text, source, range, frame } = selection!
    if (!frame || text) return { text: (range && chatMarkdown(range)) || text, source }
    const { text: quoted, location } = await readSelection(frame.instance)
    const from = `来自《${frame.title}》`
    // Page labels read as one phrase, and keep their own prompt format.
    const joined = /^第 .+ 页$/.test(location) ? from + location : from + ' · ' + location
    return { text: quoted, source: location ? joined : from }
  }
  async function attach() {
    if (!selection) return
    const { reply, from, target, frame } = selection
    try {
      deliver(slots, { ...(await read()), reply: reply?.trim() }, from, target)
      if (frame) clearSelection(frame.instance)
      else window.getSelection()?.removeAllRanges()
    } catch (e) {
      toast(message(e))
    }
    set(undefined)
  }
  async function respond() {
    if (!selection) return
    try {
      set({
        ...selection,
        ...(await read()),
        highlighted: selection.range,
        range: undefined,
        reply: '',
      })
    } catch (e) {
      toast(message(e))
      set(undefined)
    }
  }
  const destination =
    slots.floating && slots.focus === 'floating' ? (
      <small>浮窗</small>
    ) : selection?.target !== undefined ? (
      <Select
        label="发送到"
        value={selection.target}
        options={selection.options}
        onChange={(target) => set({ ...selection, target })}
      />
    ) : null
  return (
    <Quotes.Provider value={slots}>
      {children}
      {selection && (
        <div
          className="quote-popup"
          data-editing={editing || undefined}
          ref={popup}
          onPointerDown={() => (held.current = true)}
        >
          {editing ? (
            <div className="quote-reply">
              <small>{selection.text.slice(0, 70)}</small>
              <textarea
                autoFocus
                rows={3}
                placeholder="写下对这段内容的评论…"
                value={selection.reply}
                onChange={(e) => {
                  const el = e.currentTarget
                  el.style.height = 'auto'
                  el.style.height = el.scrollHeight + 'px'
                  set({ ...selection, reply: el.value })
                }}
                onKeyDown={(e) => {
                  if (isSendKey(e, enterSends)) {
                    e.preventDefault()
                    if (!e.repeat) attach()
                  }
                }}
              />
              {destination}
              <button onClick={() => set(undefined)}>取消</button>
              <button className="z-primary" onClick={attach}>
                添加回复
              </button>
            </div>
          ) : (
            <>
              <button onMouseDown={(e) => e.preventDefault()} onClick={attach}>
                <Quote size={14} />
                引用
              </button>
              <button onMouseDown={(e) => e.preventDefault()} onClick={respond}>
                <Reply size={14} />
                回复
              </button>
              {destination}
            </>
          )}
        </div>
      )}
    </Quotes.Provider>
  )
}

type Upload = NonNullable<ReturnType<typeof uploadedFile>>

function UploadPreview({ file }: { file: Upload }) {
  const [status, setStatus] = useState('正在读取…')
  useEffect(() => {
    const controller = new AbortController()
    void fetch(`/api/chat/download/attachment?path=${encodeURIComponent(file.path)}`, {
      method: 'HEAD',
      mode: 'same-origin',
      redirect: 'error',
      signal: controller.signal,
    })
      .then((r) => {
        if (r.ok) setStatus(r.headers.get('content-type')?.startsWith('image/') ? 'image' : 'file')
        else setStatus(r.status === 404 && file.temporary ? '临时附件已过期' : '附件不可用')
      })
      .catch(() => {
        if (!controller.signal.aborted) setStatus('无法读取附件')
      })
    return () => controller.abort()
  }, [file.path, file.temporary])
  return (
    <>
      <strong>{file.name}</strong>
      {status === 'image' && (
        <img src={file.url} alt={file.name} onError={() => setStatus('图片无法预览')} />
      )}
      <pre>{file.path}</pre>
      {status === 'image' || status === 'file' ? (
        <a download={file.name} href={file.url}>
          下载原件
        </a>
      ) : (
        <p>{status}</p>
      )}
    </>
  )
}

function UploadCard({ file, show }: { file: Upload; show: () => void }) {
  const [failed, setFailed] = useState(false)
  if (file.image && !failed)
    return (
      <button className="upload-thumbnail" title={file.name} onClick={show}>
        <img
          loading="lazy"
          src={file.url + '&image=1'}
          alt={file.name}
          onError={() => setFailed(true)}
        />
      </button>
    )
  return (
    <button className="card-preview" onClick={show}>
      <strong>{file.temporary ? '临时附件' : '附件'}</strong>
      <span>{file.name}</span>
    </button>
  )
}

function PasteInfo({ part }: { part: Attachment }) {
  const { chars, lines } = useMemo(() => pasteStats(part.text), [part.text])
  return (
    <small>
      {part.kind === 'json' ? 'JSON · ' : ''}
      {chars.toLocaleString()} 字符 · {lines} 行
    </small>
  )
}

export function Cards({
  leading,
  moveToBody,
  parts,
  images = [],
  change,
  removeImage,
}: {
  leading?: ReactNode
  moveToBody?: (value: string) => void
  parts: Attachment[]
  images?: string[]
  change?: (parts: Attachment[]) => void
  removeImage?: (index: number) => void
}) {
  const [preview, open] = useState<{
    index: number
    image?: string
    part?: Attachment
    editing?: boolean
  }>()
  const dialog = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    if (preview) dialog.current?.showModal()
  }, [!!preview])
  if (!leading && !parts.length && !images.length) return null
  const a = preview?.part
  const upload = a && uploadedFile(a)
  const tooBig = a?.pasted && pasteSize(a.text) > pasteLimit
  const jsonPreview = a?.pasted && a.kind === 'json' && !preview?.editing
  return (
    <>
      <div className="attachment-strip" ref={wheelSideways}>
        {leading}
        {parts.map((part, i) => {
          const file = uploadedFile(part)
          const show = () => open({ index: i, part })
          return (
            <div className="attachment" key={i}>
              {file ? (
                <UploadCard key={file.url} file={file} show={show} />
              ) : (
                <button className="card-preview" onClick={show}>
                  {part.source?.startsWith('Resource: ') ? (
                    <>
                      <strong>资源</strong>
                      <span>{part.source.slice('Resource: '.length)}</span>
                    </>
                  ) : (
                    <>
                      <strong>
                        {part.live
                          ? '资源 · 共享此页面'
                          : part.source || (part.reply ? '回复' : '引用')}
                      </strong>
                      <span>
                        {part.kind === 'file'
                          ? part.text.split(/[\\/]/).at(-1)
                          : part.text.slice(0, 120)}
                      </span>
                    </>
                  )}
                  {part.reply && <b>→ {part.reply.slice(0, 80)}</b>}
                  {part.pasted && <PasteInfo part={part} />}
                  {part.app && (
                    <small>
                      {part.kind === 'json' ? 'JSON' : '文本'} ·{' '}
                      {new TextEncoder().encode(part.text).length} B
                    </small>
                  )}
                </button>
              )}
              {change && (
                <button
                  className="remove-part"
                  title="移除附件"
                  onClick={() => change(parts.filter((_, j) => i !== j))}
                >
                  <X size={13} />
                </button>
              )}
            </div>
          )
        })}
        {images.map((src, i) => (
          <div className="attachment photo" key={i}>
            <button title="查看图片" onClick={() => open({ index: i, image: src })}>
              <img loading="lazy" src={src} alt="图片附件" />
            </button>
            {removeImage && (
              <button className="remove-part" title="移除图片" onClick={() => removeImage(i)}>
                <X size={13} />
              </button>
            )}
          </div>
        ))}
      </div>
      {preview && (
        <Modal
          locked={
            !!a &&
            (a.text !== parts[preview.index]?.text ||
              (a.reply ?? '') !== (parts[preview.index]?.reply ?? ''))
          }
          ref={dialog}
          className="attachment-preview"
          onClose={() => open(undefined)}
        >
          <button title="关闭预览" onClick={() => dialog.current?.close()}>
            <X size={18} />
          </button>
          {upload ? (
            <UploadPreview key={upload.url} file={upload} />
          ) : preview.image ? (
            <img src={preview.image} alt="附件预览" onClick={() => dialog.current?.close()} />
          ) : (
            a && (
              <>
                <strong>{a.source || '引用'}</strong>
                {a.live && change && (
                  <>
                    <p>
                      发送时允许此对话读取和操作所选页面，包括执行 JavaScript。跨工作区邀请最长 30
                      分钟，可随时撤销。
                    </p>
                    <button
                      className="paste-action"
                      onClick={() => {
                        change(
                          parts.map((part, i) =>
                            i === preview.index ? { ...part, live: undefined } : part,
                          ),
                        )
                        dialog.current?.close()
                      }}
                    >
                      不邀请此页面，仅引用资源
                    </button>
                  </>
                )}
                {jsonPreview && (
                  <pre className="paste-json">
                    <Code text={a.text} language="json" />
                  </pre>
                )}
                {change && jsonPreview && (
                  <button
                    className="paste-action"
                    onClick={() => open({ ...preview, editing: true })}
                  >
                    编辑
                  </button>
                )}
                {change && !a.reference && a.kind !== 'file' && !jsonPreview ? (
                  <>
                    <div className="quote-fields">
                      <textarea
                        aria-label="引用内容"
                        rows={8}
                        value={a.text}
                        onChange={(e) => open({ ...preview, part: { ...a, text: e.target.value } })}
                      />
                      {tooBig && <p className="z-error">文本超过 4 MiB，请直接添加文件</p>}
                      {!a.app && !a.pasted && (
                        <textarea
                          rows={3}
                          aria-label="回复内容"
                          placeholder="添加评论"
                          value={a.reply ?? ''}
                          onChange={(e) =>
                            open({ ...preview, part: { ...a, reply: e.target.value } })
                          }
                        />
                      )}
                    </div>
                    <button
                      className="z-primary"
                      disabled={!a.text.trim() || tooBig}
                      onClick={() => {
                        const saved = a.pasted ? pastedPart(a.text) : a
                        change(parts.map((v, i) => (i === preview.index ? saved : v)))
                        dialog.current?.close()
                      }}
                    >
                      保存
                    </button>
                  </>
                ) : (
                  !jsonPreview && (
                    <pre>
                      {a.text}
                      {a.reply && '\n→ ' + a.reply}
                    </pre>
                  )
                )}
                {change && moveToBody && a.pasted && (
                  <button
                    className="paste-action"
                    disabled={tooBig}
                    onClick={() => {
                      dialog.current?.close()
                      open(undefined)
                      change(parts.filter((_, i) => i !== preview.index))
                      moveToBody(a.text)
                    }}
                  >
                    移入正文
                  </button>
                )}
              </>
            )
          )}
        </Modal>
      )}
    </>
  )
}
