import {
  createContext,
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
import { pastedPart, pasteStats, pasteSize, pasteLimit, type Attachment } from './attachments'
import { Code } from './Code'
import { isSendKey } from './sendKey'
import { quoteMarkdown, copyChatSelection } from './selectionMarkdown'
import './composer.css'

type Sink = (a: Attachment) => void
type Slots = {
  discuss?: Sink
  chat?: Sink
  floating?: Sink
  focus: 'chat' | 'floating'
  chatTitle?: string
}
const Quotes = createContext<Slots>({ focus: 'chat' })
export function useQuoteTarget(floating: boolean, receive?: Sink, title?: string) {
  const slots = useContext(Quotes),
    key = floating ? 'floating' : 'chat'
  useLayoutEffect(() => {
    slots[key] = receive
    if (!floating) slots.chatTitle = title
    return () => {
      delete slots[key]
    }
  }, [receive, title, slots, key, floating])
  useLayoutEffect(() => {
    if (floating) slots.focus = 'floating'
  }, [floating, slots])
  return () => {
    slots.focus = key
  }
}
export function useQuote() {
  const slots = useContext(Quotes)
  return (text: string, source?: string) => deliver(slots, { text, source })
}
function deliver(slots: Slots, a: Attachment) {
  const floating = slots.floating && (slots.focus === 'floating' || !slots.chat)
  if (floating && slots.floating)
    slots.floating({
      ...a,
      source: a.source || (slots.chatTitle ? `来自《${slots.chatTitle}》` : undefined),
    })
  else (slots.chat ?? slots.discuss)?.(a)
}
export function QuoteLayer({
  children,
  enterSends,
  discuss,
}: {
  children: ReactNode
  enterSends?: boolean
  discuss?: Sink
}) {
  const [slots] = useState<Slots>(() => ({ focus: 'chat' }))
  useLayoutEffect(() => {
    slots.discuss = discuss
  }, [slots, discuss])
  const [selection, set] = useState<{
    text: string
    range?: Range
    source?: string
    first: DOMRect
    last: DOMRect
    backwards: boolean
    reply?: string
  }>()
  const editing = selection?.reply !== undefined
  const popup = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = popup.current
    if (!el || !selection) return
    const { first, last, backwards } = selection
    const viewport = window.visualViewport
    function place() {
      if (!el) return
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
      const up = backwards ? fitsAbove || !fitsBelow : !fitsBelow && fitsAbove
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
  }, [selection?.first, selection?.last, selection?.backwards, editing])
  useEffect(() => {
    let previous: Range | undefined
    let backwards = false
    function select() {
      if (editing) return
      const s = window.getSelection(),
        text = s?.toString().trim(),
        node = s?.anchorNode
      const root = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>(
        '.turn-text,.doc-editor[data-source],.pdf-sheet[data-source]',
      )
      if (
        !s ||
        !text ||
        !s.rangeCount ||
        !root?.contains(s.focusNode) ||
        (!slots.chat && !slots.floating && !discuss)
      ) {
        previous = undefined
        set(undefined)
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
      set({
        text,
        range: previous,
        source: root.dataset.source,
        first,
        last,
        backwards,
      })
    }
    function dismiss(e: Event) {
      if (e.target instanceof Element && e.target.closest('.quote-popup')) return
      if (!editing) set(undefined)
    }
    function key(e: KeyboardEvent) {
      if (e.key === 'Escape') set(undefined)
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
  }, [editing, slots, discuss])
  function attach() {
    if (!selection) return
    const { text, source, reply } = selection
    const markdown = selection.range && quoteMarkdown(selection.range)
    const part = { text: markdown || text, source, reply: reply?.trim() }
    if (discuss && !slots.chat && !slots.floating) discuss(part)
    else deliver(slots, part)
    set(undefined)
    window.getSelection()?.removeAllRanges()
  }
  return (
    <Quotes.Provider value={slots}>
      {children}
      {selection && (
        <div className="quote-popup" data-editing={editing || undefined} ref={popup}>
          {editing ? (
            <div>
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
              <button
                onMouseDown={(e) => e.preventDefault()}
                onClick={() =>
                  set({
                    ...selection,
                    text: (selection.range && quoteMarkdown(selection.range)) || selection.text,
                    range: undefined,
                    reply: '',
                  })
                }
              >
                <Reply size={14} />
                回复
              </button>
              {slots.floating && <small>{slots.focus === 'floating' ? '浮窗' : '对话'}</small>}
            </>
          )}
        </div>
      )}
    </Quotes.Provider>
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
  const tooBig = a?.pasted && pasteSize(a.text) > pasteLimit
  const jsonPreview = a?.pasted && a.kind === 'json' && !preview?.editing
  return (
    <>
      <div className="attachment-strip">
        {leading}
        {parts.map((part, i) => (
          <div className="attachment" key={i}>
            <button className="card-preview" onClick={() => open({ index: i, part })}>
              <strong>{part.source || (part.reply ? '回复' : '引用')}</strong>
              <span>
                {part.kind === 'file' ? part.text.split(/[\\/]/).at(-1) : part.text.slice(0, 120)}
              </span>
              {part.reply && <b>→ {part.reply.slice(0, 80)}</b>}
              {part.pasted && <PasteInfo part={part} />}
              {part.app && (
                <small>
                  {part.kind === 'json' ? 'JSON' : '文本'} ·{' '}
                  {new TextEncoder().encode(part.text).length} B
                </small>
              )}
            </button>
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
        ))}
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
          {preview.image ? (
            <img src={preview.image} alt="附件预览" onClick={() => dialog.current?.close()} />
          ) : (
            a && (
              <>
                <strong>{a.source || '引用'}</strong>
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
                {change && a.kind !== 'file' && !jsonPreview ? (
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
