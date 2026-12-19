import { memo, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowDown, ChevronRight, Copy, Quote, Terminal } from 'lucide-react'
import DOMPurify from 'dompurify'
import { protectMath, typeset } from './math'
import { createMarkdown, esc } from './vendor/markdown.js'
import type { Block } from './client'

const hooks = {
  link: (label: string, url: string) =>
    /^https?:\/\//i.test(url)
      ? `<a href="${esc(url)}" target="_blank" rel="noopener noreferrer">${label}</a>`
      : label,
  code: (text: string, lang: string) =>
    `<section><header>${esc(lang) || 'code'}<button type="button">复制</button></header><pre><code>${text}</code></pre></section>`,
}
const md = createMarkdown(hooks)
// agent-mini renders the accumulated reply even while a fence is incomplete.
// Do not interpret its special choices blocks until we have a choices UI.
export function render(text: string, image?: (alt: string, href: string) => string) {
  const renderer = image
    ? createMarkdown({ ...hooks, image, heading: (level, html) => `<h${level}>${html}</h${level}>` })
    : md
  const math = protectMath(text)
  const fragment = DOMPurify.sanitize(renderer.render(math.source.replace(/^([ \t]*```)choices\b/gm, '$1text')), {
    RETURN_DOM_FRAGMENT: true,
    ALLOWED_TAGS: [
      'p',
      'br',
      'h4',
      ...(image ? ['img', 'h1', 'h2', 'h3', 'h5', 'h6'] : []),
      'hr',
      'span',
      'b',
      'i',
      'em',
      'strong',
      's',
      'del',
      'a',
      'pre',
      'code',
      'section',
      'header',
      'button',
      'blockquote',
      'div',
      'table',
      'tbody',
      'tr',
      'td',
      'th',
    ],
    ALLOWED_ATTR: ['href', 'target', 'rel', 'class', 'type', ...(image ? ['src', 'alt'] : [])],
    ALLOWED_URI_REGEXP: /^https?:\/\//i,
  })
  if (fragment) typeset(fragment, math)
  return fragment
}
export async function copy(text: string, button: HTMLElement) {
  try {
    await navigator.clipboard.writeText(text)
    button.title = '已复制'
    button.dataset.copied = 'true'
    setTimeout(() => {
      delete button.dataset.copied
      button.title = '复制'
    }, 1300)
  } catch {
    button.title = '请手动选择文字复制'
  }
}
const Message = memo(function Message({
  kind,
  text,
  images,
  quote,
}: {
  kind: Block['kind']
  text: string
  images?: string[]
  quote: (s: string) => void
}) {
  const markdown = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (!markdown.current) return
    if (kind === 'user') {
      const math = protectMath(text)
      const fragment = document.createDocumentFragment()
      fragment.append(math.source)
      typeset(fragment, math)
      markdown.current.replaceChildren(fragment)
    } else markdown.current.replaceChildren(render(text) ?? text)
  }, [text, kind])
  if (kind === 'tool')
    return (
      <div className="tool-line">
        <Terminal size={14} />
        {text}
      </div>
    )
  if (kind === 'compact') return <div className="compact-line">{text}</div>
  if (kind === 'error') return <div className="z-error">{text}</div>
  return (
    <article className={'turn ' + kind}>
      <div className="turn-text">
        {images?.map((src, i) => (
          <img key={i} loading="lazy" alt="用户附件" src={src} />
        ))}
        {kind === 'user' ? (
          <span ref={markdown} />
        ) : (
          <div
            className="z-md"
            onClick={(e) => {
              const b = (e.target as HTMLElement).closest('button')
              if (b) void copy(b.closest('section')?.querySelector('code')?.textContent ?? '', b)
            }}
            ref={markdown}
          />
        )}
      </div>
      <footer>
        <button title="复制" onClick={(e) => void copy(text, e.currentTarget)}>
          <Copy size={14} />
        </button>
        <button title="引用整条消息" onClick={() => quote(text)}>
          <Quote size={14} />
        </button>
      </footer>
    </article>
  )
})
const positions = new Map<string, number>()
interface Props {
  id: string
  items: Block[]
  live: Block[]
  before: number
  older: () => Promise<void>
  quote: (s: string) => void
  status: string
  ready: boolean
}
export function Messages({ id, items, live, before, older, quote, status, ready }: Props) {
  const box = useRef<HTMLDivElement>(null),
    content = useRef<HTMLDivElement>(null)
  const follow = useRef(true),
    restore = useRef(false),
    anchor = useRef<{ h: number; y: number } | null>(null)
  const [away, setAway] = useState(false),
    [expanded, setExpanded] = useState(false),
    [busy, setBusy] = useState(false)
  const [selection, setSelection] = useState<{ text: string; x: number; y: number }>()
  const split = items.map((b) => b.kind).lastIndexOf('compact')
  useLayoutEffect(() => {
    const el = box.current!
    if (ready && !restore.current) {
      restore.current = true
      const saved = positions.get(id)
      follow.current = saved === undefined
      el.scrollTop = saved ?? el.scrollHeight
    }
    if (anchor.current) {
      const a = anchor.current
      el.scrollTop = a.y + el.scrollHeight - a.h
      anchor.current = null
    } else if (follow.current) el.scrollTop = el.scrollHeight
  }, [id, items, live, expanded, ready])
  useEffect(() => {
    const el = box.current!,
      body = content.current!
    const observer = new ResizeObserver(() => {
      if (follow.current) el.scrollTop = el.scrollHeight
    })
    observer.observe(body)
    observer.observe(el)
    const select = () => {
      const sel = window.getSelection()
      const text = sel?.toString().trim()
      if (!sel || !text || !sel.rangeCount || !body.contains(sel.anchorNode) || !body.contains(sel.focusNode)) {
        setSelection(undefined)
        return
      }
      const rect = sel.getRangeAt(0).getBoundingClientRect()
      setSelection({ text, x: Math.max(8, Math.min(rect.left, innerWidth - 105)), y: Math.max(6, rect.top - 44) })
    }
    document.addEventListener('selectionchange', select)
    return () => {
      observer.disconnect()
      document.removeEventListener('selectionchange', select)
    }
  }, [])
  function remember() {
    const el = box.current!
    anchor.current = { h: el.scrollHeight, y: el.scrollTop }
    follow.current = false
  }
  const rows = (blocks: Block[], prefix: string) =>
    blocks.map((b, i) => <Message key={prefix + i} kind={b.kind} images={b.images} text={b.text} quote={quote} />)
  return (
    <div
      className="messages"
      ref={box}
      onScroll={(e) => {
        const el = e.currentTarget
        const distance = el.scrollHeight - el.clientHeight - el.scrollTop
        follow.current = distance < 48
        setAway(distance > 250)
        setSelection(undefined)
        if (restore.current) {
          if (follow.current) positions.delete(id)
          else positions.set(id, el.scrollTop)
        }
      }}
    >
      <div className="z-column" ref={content}>
        {before > 0 && (expanded || split < 1) && (
          <button
            className="earlier"
            disabled={busy}
            onClick={async () => {
              setBusy(true)
              remember()
              try {
                await older()
              } finally {
                setBusy(false)
              }
            }}
          >
            {busy ? '读取中…' : '加载更早的消息'}
          </button>
        )}
        {split > 0 && (
          <button
            className="earlier"
            onClick={() => {
              remember()
              setExpanded(!expanded)
            }}
          >
            <ChevronRight size={14} />
            {expanded ? '收起' : '展开'}压缩前的消息
          </button>
        )}
        {rows(expanded || split < 1 ? items : items.slice(split), 'h')}
        {rows(live, 'l')}
        {status && (
          <div className="z-status">
            <i />
            {status}
          </div>
        )}
        {ready && !items.length && !live.length && !status && !before && (
          <div className="z-welcome">
            <span>✳</span>
            <h2>今天想做什么？</h2>
            <p>选择工作目录，和本机的 Claude Code 开始对话。</p>
          </div>
        )}
      </div>
      {away && (
        <button
          className="to-bottom"
          title="回到底部"
          onClick={() => {
            follow.current = true
            box.current!.scrollTop = box.current!.scrollHeight
          }}
        >
          <ArrowDown size={17} />
        </button>
      )}
      {selection && (
        <button
          className="z-quote-btn"
          style={{ left: selection.x, top: selection.y }}
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            quote(selection.text)
            window.getSelection()?.removeAllRanges()
            setSelection(undefined)
          }}
        >
          <Quote size={14} />
          引用
        </button>
      )}
    </div>
  )
}
