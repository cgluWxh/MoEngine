import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ArrowDown, ChevronRight, Copy, Quote, Terminal } from 'lucide-react'
import DOMPurify from 'dompurify'
import { sizeTables } from './tableWidth'
import { protectMath, typeset } from './math'
import { createMarkdown, esc } from './vendor/markdown.js'
import { downloadURL, type Block } from './client'
import { clock, duration, turnEnds } from './turns'
import { messagePreview } from './preview'
import { updateMarkdown } from './streamMarkdown'
import { ToolDialog } from './ToolDialog'
import { Cards, useQuote } from './AttachmentCards'
import { parseMessage } from './attachments'
import { enhanceFiles, PicturePreview, useOpenFile } from './ChatFiles'

const hooks = {
  link: (label: string, url: string) =>
    /^https?:\/\//i.test(url)
      ? `<a href="${esc(url)}" target="_blank" rel="noopener noreferrer">${label}</a>`
      : label,
  code: (text: string, lang: string) =>
    `<section><header>${esc(lang) || 'code'}<button type="button">复制</button></header><pre data-lang="${esc(lang)}"><code>${text}</code></pre></section>`,
}
const localPrefix = '/_moe/localfiles/'
function localPath(href: string) {
  if (!href.startsWith(localPrefix)) return
  try {
    const path = decodeURIComponent(href.slice(localPrefix.length).split(/[?#]/)[0])
    if (/[\\:\0]/.test(path) || path.split('/').some((part) => !part || part.startsWith('.')))
      return
    return path
  } catch {
    return
  }
}
const md = createMarkdown({
  ...hooks,
  heading: (level, html) => `<h4 data-heading="${level}">${html}</h4>`,
  link(label, href) {
    const path = localPath(href)
    return path ? `<a data-file="${esc(path)}">${label}</a>` : hooks.link(label, href)
  },
  image(alt, href) {
    const path = localPath(href)
    return path
      ? `<img data-file="${esc(path)}" alt="${esc(alt)}">`
      : hooks.link(esc(alt || href), href)
  },
})

function wireDownloads(fragment: DocumentFragment, session: string) {
  for (const img of fragment.querySelectorAll<HTMLImageElement>('img[data-file]')) {
    img.loading = 'lazy'
    img.src = downloadURL(session, localPrefix + img.dataset.file!) + '&inline=1'
  }
  for (const a of fragment.querySelectorAll<HTMLAnchorElement>('a[data-file]')) {
    const path = a.dataset.file!
    a.href = downloadURL(session, localPrefix + path)
    a.download = path.split('/').pop()!
    a.title = path
    const boundary = (node: ChildNode | null, before: boolean) => {
      while (node?.nodeType === Node.TEXT_NODE && !node.textContent?.trim()) {
        node = before ? node.previousSibling : node.nextSibling
      }
      return !node || node.nodeName === 'BR'
    }
    if (
      a.parentElement?.tagName === 'P' &&
      boundary(a.previousSibling, true) &&
      boundary(a.nextSibling, false)
    ) {
      a.className = 'file-download'
    }
  }
}
// agent-mini renders the accumulated reply even while a fence is incomplete.
// Do not interpret its special choices blocks until we have a choices UI.
export function render(
  text: string,
  image?: (alt: string, href: string) => string,
  session?: string,
) {
  const renderer = image
    ? createMarkdown({
        ...hooks,
        image,
        heading: (level, html) => `<h${level}>${html}</h${level}>`,
      })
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
        'img',
        ...(image ? ['h1', 'h2', 'h3', 'h5', 'h6'] : []),
        'hr',
        'span',
        'b',
        'i',
        'em',
        'strong',
        's',
        'del',
        'u',
        'mark',
        'sub',
        'sup',
        'kbd',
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
      ALLOWED_ATTR: ['href', 'target', 'rel', 'class', 'type', 'alt', ...(image ? ['src'] : [])],
      ALLOWED_URI_REGEXP: /^https?:\/\//i,
      // Not URLs: without this the pattern above strips them and links replace this frame.
      ADD_URI_SAFE_ATTR: ['target', 'rel'],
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
function Elapsed({ since }: { since: number }) {
  const [now, tick] = useState(Date.now)
  useEffect(() => {
    const timer = setInterval(() => tick(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  return <time>{duration(now - since)}</time>
}
const Message = memo(function Message({
  session,
  kind,
  text,
  images,
  foldable,
  complete,
  stopFollow,
  ended,
  took,
}: {
  session: string
  complete: boolean
  foldable: boolean
  stopFollow: () => void
  kind: Block['kind']
  text: string
  images?: string[]
  ended?: number // Only on the reply that finished a turn.
  took?: number
}) {
  const quote = useQuote()
  const openFile = useOpenFile(session)
  const [picture, previewImage] = useState<HTMLImageElement>()
  const parsed = useMemo(() => (kind === 'user' ? parseMessage(text) : undefined), [kind, text])
  const markdown = useRef<HTMLDivElement>(null)
  const [expanded, setExpanded] = useState(false)
  const body = parsed?.body ?? text
  const preview = useMemo(
    () => (foldable ? messagePreview(body, kind === 'user' ? 10 : 30) : body),
    [body, foldable, kind],
  )
  const shown = expanded ? body : preview
  const long = preview !== body
  useLayoutEffect(() => {
    if (!markdown.current) return
    if (kind === 'user') {
      const math = protectMath(shown)
      const fragment = document.createDocumentFragment()
      fragment.append(math.source)
      typeset(fragment, math)
      markdown.current.replaceChildren(fragment)
    } else {
      const root = markdown.current
      const fragment = render(shown, undefined, session)
      if (!fragment) return root.replaceChildren(shown)
      updateMarkdown(root, fragment, !complete)
      // A synthetic closing fence makes a partial command look complete.
      if (shown.endsWith('\n```') && !body.startsWith(shown)) {
        const button = root.lastElementChild?.querySelector('header button')
        if (button instanceof HTMLButtonElement) {
          button.disabled = true
          button.textContent = '展开全文后复制'
        }
      }
    }
  }, [shown, body, kind, session, complete])
  useLayoutEffect(() => {
    if (complete && markdown.current && kind === 'assistant')
      return enhanceFiles(markdown.current, session)
  }, [shown, body, kind, session, complete])
  if (kind === 'compact') return <div className="compact-line">{text}</div>
  if (kind === 'error') return <div className="z-error">{text}</div>
  return (
    <article className={'turn ' + kind}>
      <div className="turn-text">
        {parsed && <Cards parts={parsed.parts} images={images} />}
        <div className="message-body">
          {kind === 'user' ? (
            <div ref={markdown} />
          ) : (
            <div
              className="z-md"
              onKeyDown={(e) => {
                if (e.key === 'Enter' && e.target instanceof HTMLImageElement)
                  previewImage(e.target)
              }}
              onClick={(e) => {
                if (e.target instanceof HTMLImageElement && e.target.closest('.chat-picture')) {
                  previewImage(e.target)
                  return
                }
                const b = (e.target as HTMLElement).closest('button')
                if (b?.dataset.openFile) {
                  e.preventDefault()
                  e.stopPropagation()
                  void openFile(
                    b.dataset.openFile,
                    b.parentElement?.querySelector<HTMLMediaElement>('audio,video'),
                  )
                  return
                }
                if (b) void copy(b.closest('section')?.querySelector('code')?.textContent ?? '', b)
              }}
              ref={markdown}
            />
          )}
        </div>
      </div>
      {picture && (
        <PicturePreview image={picture} session={session} close={() => previewImage(undefined)} />
      )}
      {foldable && long && (
        <button
          className="message-toggle"
          aria-expanded={expanded}
          onClick={(e) => {
            stopFollow()
            const turn = e.currentTarget.closest('article')!
            setExpanded(!expanded)
            if (expanded) requestAnimationFrame(() => turn.scrollIntoView({ block: 'nearest' }))
          }}
        >
          <ChevronRight size={14} />
          {expanded ? '收起' : '展开全文'}
        </button>
      )}
      <footer>
        <button title="复制" onClick={(e) => void copy(text, e.currentTarget)}>
          <Copy size={14} />
        </button>
        <button title="引用整条消息" onClick={() => quote({ text }, { session })}>
          <Quote size={14} />
        </button>
        {ended !== undefined && (
          <time title={new Date(ended).toLocaleString()}>
            {clock(ended)}
            {took !== undefined && ` · 用时 ${duration(took)}`}
          </time>
        )}
      </footer>
    </article>
  )
})
const positions = new Map<string, number>()
interface Props {
  id: string
  sent: number
  items: Block[]
  live: Block[]
  before: number
  older: (beforeInsert: () => void) => Promise<void>
  onReadBack: () => void
  collapsed: boolean
  onBottom: () => void
  status: string
  started?: number
  ready: boolean
}
export function Messages({
  id,
  sent,
  items,
  live,
  before,
  older,
  status,
  started,
  ready,
  onReadBack,
  collapsed,
  onBottom,
}: Props) {
  const previousTop = useRef(0)
  // Only arm on user input. Streaming, keyboard resize and restoring an
  // older conversation can all move the scroll box without a reading gesture.
  const gesture = useRef<{ top: number; until: number } | null>(null)
  const box = useRef<HTMLDivElement>(null),
    content = useRef<HTMLDivElement>(null)
  const follow = useRef(true),
    restore = useRef(false),
    anchor = useRef<{ row: Element; top: number; index: number } | null>(null)
  const [away, setAway] = useState(false),
    [busy, setBusy] = useState(false)
  const syncScroll = useCallback(() => {
    const el = box.current
    if (!el?.clientHeight) return
    if (ready && !restore.current) {
      restore.current = true
      const saved = positions.get(id)
      follow.current = saved === undefined
      el.scrollTop = saved ?? el.scrollHeight
      previousTop.current = el.scrollTop
    }
    if (follow.current) {
      el.scrollTop = el.scrollHeight
      previousTop.current = el.scrollTop
      return
    }
    const a = anchor.current
    if (!a) return
    // Live rows are replaced by their transcript counterparts at turn end.
    const row = el.contains(a.row) ? a.row : content.current?.children[a.index]
    if (!row) return
    a.row = row
    const delta = row.getBoundingClientRect().top - el.getBoundingClientRect().top - a.top
    if (Math.abs(delta) > 0.5) {
      el.scrollTop += delta
      previousTop.current = el.scrollTop
    }
  }, [id, ready])
  useLayoutEffect(() => {
    if (sent) {
      follow.current = true
      anchor.current = null
    }
  }, [sent])
  // Reapply the bottom or reading anchor before paint when the input changes height.
  useLayoutEffect(syncScroll, [syncScroll, items, live, status, sent, collapsed])
  useEffect(() => {
    const el = box.current!,
      body = content.current!
    const observer = new ResizeObserver(syncScroll)
    observer.observe(body)
    observer.observe(el)
    return () => observer.disconnect()
  }, [syncScroll])
  const remember = useCallback(() => {
    const el = box.current!
    if (!el.clientHeight) return
    const children = content.current!.children
    const top = el.getBoundingClientRect().top
    let index = children[0]?.classList.contains('earlier') ? 1 : 0
    let high = children.length
    while (index < high) {
      const mid = (index + high) >>> 1
      if (children[mid].getBoundingClientRect().bottom <= top) index = mid + 1
      else high = mid
    }
    const row = children[index]
    if (!row) return
    anchor.current = { row, top: row.getBoundingClientRect().top - top, index }
    follow.current = false
  }, [])
  const blocks = items.concat(live)
  const ends = useMemo(() => turnEnds(items), [items])
  const [tool, setTool] = useState<Block>()
  let part = 0
  const rows = blocks.map((b, i) => {
    part = i && blocks[i - 1].offset === b.offset ? part + 1 : 0
    const key = i < items.length ? `h${b.offset}:${part}` : `l${i - items.length}`
    if (b.kind !== 'tool')
      return (
        <Message
          key={key}
          session={id}
          kind={b.kind}
          images={b.images}
          text={b.text}
          complete={i < items.length}
          foldable={!!b.preview}
          stopFollow={remember}
          {...ends.get(i)}
        />
      )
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
      onTouchStart={(e) => {
        gesture.current = { top: e.currentTarget.scrollTop, until: Infinity }
      }}
      onTouchEnd={() => {
        if (gesture.current) gesture.current.until = performance.now() + 450
      }}
      onTouchCancel={() => {
        gesture.current = null
      }}
      onWheel={(e) => {
        const now = performance.now()
        if (e.deltaY >= 0 || e.ctrlKey) gesture.current = null
        else
          gesture.current = {
            top:
              gesture.current && gesture.current.until > now
                ? gesture.current.top
                : e.currentTarget.scrollTop,
            until: now + 300,
          }
      }}
      onScroll={(e) => {
        const el = e.currentTarget
        if (!el.clientHeight) return
        const distance = el.scrollHeight - el.clientHeight - el.scrollTop
        const down = el.scrollTop > previousTop.current
        previousTop.current = el.scrollTop
        follow.current = collapsed ? distance <= 1 : distance < 48
        if (follow.current) anchor.current = null
        else remember()
        if (collapsed && down && distance <= 1) {
          gesture.current = null
          onBottom()
        }
        const start = gesture.current
        if (start && start.until > performance.now()) {
          start.top = Math.max(start.top, el.scrollTop)
          if (distance >= 100 && start.top - el.scrollTop >= 100) {
            gesture.current = null
            onReadBack()
          }
        }
        setAway(distance > 250)
        if (restore.current) {
          if (follow.current) positions.delete(id)
          else positions.set(id, el.scrollTop)
        }
      }}
    >
      <div className="z-column" ref={content}>
        {before > 0 && (
          <button
            className="earlier"
            disabled={busy}
            onClick={async () => {
              setBusy(true)
              try {
                await older(remember)
              } finally {
                setBusy(false)
              }
            }}
          >
            {busy ? '读取中…' : '加载更早的消息'}
          </button>
        )}
        {rows}
        {status && (
          <div className="z-status">
            <i aria-hidden="true">
              <span />
            </i>
            <span>
              {status}
              {started !== undefined && (
                <>
                  {' · '}
                  <Elapsed since={started} />
                </>
              )}
            </span>
          </div>
        )}
        {ready && !items.length && !live.length && !status && !before && (
          <div className="z-welcome">
            <span>✳</span>
            <h2>今天想做什么？</h2>
            <p>选择工作目录，和本机的 AI 开始对话。</p>
          </div>
        )}
      </div>
      {tool?.toolId && (
        <ToolDialog
          session={id}
          call={tool.toolId}
          title={tool.text.split(' ')[0]}
          copy={copy}
          close={() => setTool(undefined)}
        />
      )}
      {away && (
        <button
          className="to-bottom"
          title="回到底部"
          onClick={() => {
            anchor.current = null
            follow.current = true
            box.current!.scrollTop = box.current!.scrollHeight
            onBottom()
          }}
        >
          <ArrowDown size={17} />
        </button>
      )}
    </div>
  )
}
