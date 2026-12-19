import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { X, Quote, Reply } from 'lucide-react'
import type { Attachment } from './attachments'
import './composer.css'

type Sink = (a: Attachment) => void
type Slots = { chat?: Sink; floating?: Sink; focus: 'chat' | 'floating'; chatTitle?: string }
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
  return (text: string) => deliver(slots, { text })
}
function deliver(slots: Slots, a: Attachment) {
  const floating = slots.floating && (slots.focus === 'floating' || !slots.chat)
  if (floating && slots.floating)
    slots.floating({ ...a, source: a.source || (slots.chatTitle ? `来自《${slots.chatTitle}》` : undefined) })
  else slots.chat?.(a)
}
export function QuoteLayer({ children }: { children: ReactNode }) {
  const [slots] = useState<Slots>(() => ({ focus: 'chat' }))
  const [selection, set] = useState<{ text: string; source?: string; x: number; y: number; reply?: string }>()
  const editing = selection?.reply !== undefined
  useEffect(() => {
    function select() {
      if (editing) return
      const s = window.getSelection(),
        text = s?.toString().trim(),
        node = s?.anchorNode
      const root = (node instanceof Element ? node : node?.parentElement)?.closest<HTMLElement>(
        '.turn-text,.panel-doc',
      )
      if (!s || !text || !s.rangeCount || !root?.contains(s.focusNode) || (!slots.chat && !slots.floating)) {
        set(undefined)
        return
      }
      const rect = s.getRangeAt(0).getBoundingClientRect()
      set({
        text,
        source: root.dataset.source,
        x: Math.max(8, Math.min(rect.left, innerWidth - 210)),
        y: Math.max(6, Math.min(rect.top - 46, innerHeight - 54)),
      })
    }
    function dismiss(e: Event) {
      if (e.target instanceof Element && e.target.closest('.quote-popup')) return
      if (!editing) set(undefined)
    }
    function key(e: KeyboardEvent) {
      if (e.key === 'Escape') set(undefined)
    }
    document.addEventListener('selectionchange', select)
    document.addEventListener('scroll', dismiss, true)
    document.addEventListener('keydown', key)
    return () => {
      document.removeEventListener('selectionchange', select)
      document.removeEventListener('scroll', dismiss, true)
      document.removeEventListener('keydown', key)
    }
  }, [editing, slots])
  function attach() {
    if (!selection) return
    const { text, source, reply } = selection
    deliver(slots, { text, source, reply: reply?.trim() })
    set(undefined)
    window.getSelection()?.removeAllRanges()
  }
  return (
    <Quotes.Provider value={slots}>
      {children}
      {selection && (
        <div
          className="quote-popup"
          style={{
            left: editing ? Math.max(6, Math.min(selection.x, innerWidth - 336)) : selection.x,
            ...(editing && selection.y > innerHeight / 2
              ? { bottom: Math.max(6, innerHeight - selection.y - 190) }
              : { top: selection.y }),
          }}
        >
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
                  if (e.key === 'Enter' && e.ctrlKey && !e.nativeEvent.isComposing) {
                    e.preventDefault()
                    attach()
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
                onClick={() => set({ ...selection, reply: '' })}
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

export function Cards({
  parts,
  images = [],
  change,
  removeImage,
}: {
  parts: Attachment[]
  images?: string[]
  change?: (parts: Attachment[]) => void
  removeImage?: (index: number) => void
}) {
  const [preview, open] = useState<{ index: number; image?: string; part?: Attachment }>()
  const dialog = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    if (preview) dialog.current?.showModal()
  }, [!!preview])
  if (!parts.length && !images.length) return null
  const a = preview?.part
  return (
    <>
      <div className="attachment-strip">
        {parts.map((part, i) => (
          <div className="attachment" key={i}>
            <button className="card-preview" onClick={() => open({ index: i, part })}>
              <strong>{part.source || (part.reply ? '回复' : '引用')}</strong>
              <span>{part.kind === 'file' ? part.text.split('（').at(-1) : part.text.slice(0, 120)}</span>
              {part.reply && <b>→ {part.reply.slice(0, 80)}</b>}
              {part.app && (
                <small>
                  {part.kind === 'json' ? 'JSON' : '文本'} · {new TextEncoder().encode(part.text).length} B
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
        <dialog
          ref={dialog}
          className="attachment-preview"
          onClose={() => open(undefined)}
          onClick={(e) => {
            if (e.target === e.currentTarget) dialog.current?.close()
          }}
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
                {change ? (
                  <>
                    <textarea
                      rows={8}
                      value={a.text}
                      onChange={(e) => open({ ...preview, part: { ...a, text: e.target.value } })}
                    />
                    {!a.app && (
                      <textarea
                        rows={3}
                        placeholder="添加评论"
                        value={a.reply ?? ''}
                        onChange={(e) => open({ ...preview, part: { ...a, reply: e.target.value } })}
                      />
                    )}
                    <button
                      className="z-primary"
                      disabled={!a.text.trim()}
                      onClick={() => {
                        change(parts.map((v, i) => (i === preview.index ? a : v)))
                        dialog.current?.close()
                      }}
                    >
                      保存
                    </button>
                  </>
                ) : (
                  <pre>
                    {a.text}
                    {a.reply && '\n→ ' + a.reply}
                  </pre>
                )}
              </>
            )
          )}
        </dialog>
      )}
    </>
  )
}
