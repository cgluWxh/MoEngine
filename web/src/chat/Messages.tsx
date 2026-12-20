import { memo, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ArrowDown, ChevronRight, Copy, Quote, Terminal } from 'lucide-react'
import DOMPurify from 'dompurify'
import { sizeTables } from './tableWidth'
import { protectMath, typeset } from './math'
import { createMarkdown, esc } from './vendor/markdown.js'
import { downloadURL, type Block } from './client'
import { ToolDialog } from './ToolDialog'
import { Cards, useQuote } from './AttachmentCards'
import { parseMessage } from './attachments'

const hooks = {
  link: (label: string, url: string) =>
    /^https?:\/\//i.test(url)
      ? `<a href="${esc(url)}" target="_blank" rel="noopener noreferrer">${label}</a>`
      : label,
  code: (text: string, lang: string) =>
    `<section><header>${esc(lang) || 'code'}<button type="button">复制</button></header><pre><code>${text}</code></pre></section>`,
}
const md = createMarkdown({
  ...hooks,
  link(label, href) {
    if (/^(?:[a-z][\w+.-]*:|[/#?])/i.test(href)) return hooks.link(label, href)
    let path = href.split(/[?#]/)[0]
    try { path = decodeURIComponent(path) } catch { /* literal percent in a filename */ }
    path = path.replace(/^(?:\.\/)+/, '')
    if (!path || path.endsWith('/') || path.includes('\\') || path.split('/').includes('..')) return label
    return `<a data-file="${esc(path)}">${label}</a>`
  },
})

function wireDownloads(fragment: DocumentFragment, session: string) {
  for (const a of fragment.querySelectorAll<HTMLAnchorElement>('a[data-file]')) {
    const path = a.dataset.file!
    a.href = downloadURL(session, path)
    a.download = path.split('/').pop()!
    a.title = path
    const boundary = (node: ChildNode | null, before: boolean) => {
      while (node?.nodeType === Node.TEXT_NODE && !node.textContent?.trim()) {
        node = before ? node.previousSibling : node.nextSibling
      }
      return !node || node.nodeName === 'BR'
    }
    if (a.parentElement?.tagName === 'P' && boundary(a.previousSibling, true) && boundary(a.nextSibling, false)) {
      a.className = 'file-download'
    }
  }
}
// agent-mini renders the accumulated reply even while a fence is incomplete.
// Do not interpret its special choices blocks until we have a choices UI.
export function render(text: string, image?: (alt: string, href: string) => string, session?: string) {
  const renderer = image
    ? createMarkdown({ ...hooks, image, heading: (level, html) => `<h${level}>${html}</h${level}>` })
    : md
  const math = protectMath(text)
  const fragment = DOMPurify.sanitize(
    renderer.render(math.source.replace(/^([ \t]*```)choices\b/gm, '$1text')),
    {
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
    },
  )
  if (fragment) {
    if (session) wireDownloads(fragment, session)
    sizeTables(fragment)
    typeset(fragment, math)
  }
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
  session,
  kind,
  text,
  images,
  foldable,
  stopFollow,
}: {
  session: string
  foldable: boolean
  stopFollow: () => void
  kind: Block['kind']
  text: string
  images?: string[]
}) {
  const quote = useQuote()
  const parsed = kind === 'user' ? parseMessage(text) : undefined
  const markdown = useRef<HTMLDivElement>(null)
  const [long, setLong] = useState(false)
  const [opened, setOpened] = useState<string>()
  const expanded = opened === text
  const lines = kind === 'user' ? 10 : 30
  useLayoutEffect(() => {
    if (!markdown.current) return
    if (kind === 'user') {
      const math = protectMath(parsed?.body ?? text)
      const fragment = document.createDocumentFragment()
      fragment.append(math.source)
      typeset(fragment, math)
      markdown.current.replaceChildren(fragment)
    } else markdown.current.replaceChildren(render(text, undefined, session) ?? text)
  }, [text, kind, session])
  useLayoutEffect(() => {
    const body = markdown.current
    if (!foldable || !body) return
    function measure() {
      if (!body?.clientWidth) return
      const height = parseFloat(getComputedStyle(body.parentElement!).lineHeight)
      setLong(body.offsetHeight > (lines + 1) * height)
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(body)
    return () => observer.disconnect()
  }, [text, foldable, lines])
  if (kind === 'compact') return <div className="compact-line">{text}</div>
  if (kind === 'error') return <div className="z-error">{text}</div>
  return (
    <article className={'turn ' + kind}>
      <div className="turn-text">
        {parsed && <Cards parts={parsed.parts} images={images} />}
        <div className={foldable && long && !expanded ? 'message-body clipped' : 'message-body'}
          style={{ '--preview-lines': lines } as React.CSSProperties}>
        {kind === 'user' ? (
          <div ref={markdown} />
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
      </div>
      {foldable && long && (
        <button className="message-toggle" aria-expanded={expanded} onClick={(e) => {
          stopFollow()
          const turn = e.currentTarget.closest('article')!
          setOpened(expanded ? undefined : text)
          if (expanded) requestAnimationFrame(() => turn.scrollIntoView({block:'nearest'}))
        }}>
          <ChevronRight size={14} />{expanded ? '收起' : '展开全文'}
        </button>
      )}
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
  status: string
  ready: boolean
}
export function Messages({ id, items, live, before, older, status, ready }: Props) {
  const box = useRef<HTMLDivElement>(null),
    content = useRef<HTMLDivElement>(null)
  const follow = useRef(true),
    restore = useRef(false),
    anchor = useRef<{ h: number; y: number } | null>(null)
  const [away, setAway] = useState(false),
    [expanded, setExpanded] = useState(false),
    [busy, setBusy] = useState(false)
  const split = items.map((b) => b.kind).lastIndexOf('compact')
  const syncScroll = useCallback(() => {
    const el = box.current
    if (!el?.clientHeight) return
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
  }, [id, ready])
  useLayoutEffect(syncScroll, [syncScroll, items, live, expanded])
  useEffect(() => {
    const el = box.current!,
      body = content.current!
    const observer = new ResizeObserver(syncScroll)
    observer.observe(body)
    observer.observe(el)
    return () => observer.disconnect()
  }, [syncScroll])
  function remember() {
    const el = box.current!
    anchor.current = { h: el.scrollHeight, y: el.scrollTop }
    follow.current = false
  }
  const history = expanded || split < 1 ? items : items.slice(split)
  const blocks = history.concat(live)
  const [tool, setTool] = useState<Block>()
  const latestUser = blocks.map(b => b.kind).lastIndexOf('user')
  const stopFollow = useCallback(() => { follow.current = false }, [])
  const rows = blocks.map((b, i) => {
    const key = i < history.length ? `h${i}` : `l${i - history.length}`
    if (b.kind !== 'tool') return <Message key={key} session={id} kind={b.kind} images={b.images} text={b.text}
      foldable={b.kind === 'user' || (b.kind === 'assistant' && i < latestUser && i < history.length)}
      stopFollow={stopFollow} />
    const [action, ...rest] = b.text.split(' ')
    return (
      <button key={key} className="tool-line" disabled={!b.toolId} onClick={() => setTool(b)}>
        <Terminal size={14} />
        <span>{action}</span>
        <code>{rest.join(' ')}</code>
        {b.failed && <small className="z-error">失败</small>}
      </button>
    )
  })
  return (
    <div
      className="messages"
      ref={box}
      onScroll={(e) => {
        const el = e.currentTarget
        if (!el.clientHeight) return
        const distance = el.scrollHeight - el.clientHeight - el.scrollTop
        follow.current = distance < 48
        setAway(distance > 250)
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
        {rows}
        {status && (
          <div className="z-status">
            <i aria-hidden="true">
              <span />
            </i>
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
      {tool?.toolId && (
        <ToolDialog session={id} call={tool.toolId} title={tool.text.split(' ')[0]}
          copy={copy} close={() => setTool(undefined)} />
      )}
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
    </div>
  )
}
