import {
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type RefObject,
} from 'react'
import { AppWindow, File, FileText, Folder, Image, Film, Plus, Minimize2 } from 'lucide-react'
import type { ChatClient, Overview, Presentation } from './client'
import type { Attachment } from './attachments'
import { useQueryClient } from '@tanstack/react-query'
import { OpenResources, resourceChoices, resourceQuery } from './resourceChoices'
import { captureTest } from './shared'

function resourceIcon(handler?: string) {
  if (!handler) return AppWindow
  if (handler === 'image-viewer') return Image
  if (handler === 'media-player') return Film
  return FileText
}

const commands = ['/compact', '/new', '/fork', '/pwd']

export function usePrefixMenu(
  api: ChatClient,
  cwd: string,
  input: RefObject<HTMLTextAreaElement | null>,
  text: string,
  replace: (text: string) => void,
  command: (name: string) => void,
  attach?: (part: Attachment) => void,
  floating = false,
) {
  const cache = useQueryClient()
  const open = useContext(OpenResources)
  const [trigger, setTrigger] = useState(-1)
  const [cursor, setCursor] = useState(-1)
  const [index, setIndex] = useState(0)
  const [paths, setPaths] = useState<string[]>([])
  const selected = useRef<HTMLButtonElement>(null)
  const caret = useRef<number | null>(null)
  const before = cursor < 0 ? '' : text.slice(0, cursor)
  const term = resourceQuery(before)
  const searching = term !== undefined && trigger === cursor - term.length - 1
  const choices = searching
    ? resourceChoices(
        cache.getQueryData<Presentation[]>(['lite-library']) ?? [],
        cache.getQueryData<Overview>([api.base, 'sessions']),
        term,
        open,
      )
    : []
  const mention = floating ? undefined : /(?:^|\s)@("[^"\r\n]*|[^\s"]*)$/.exec(before)?.[1]
  const query = mention?.replace(/^"/, '')
  const slash = !floating && /^\/\w*$/.test(before) && cursor === text.length
  const items = searching
    ? choices.map((a) => a.title)
    : slash
      ? commands.filter((c) => c.startsWith(before))
      : query !== undefined
        ? paths
        : []
  const active = index < items.length ? index : 0

  useLayoutEffect(() => {
    if (caret.current === null) return
    input.current?.focus()
    input.current?.setSelectionRange(caret.current, caret.current)
    setCursor(caret.current)
    caret.current = null
  }, [text, input])
  useLayoutEffect(() => {
    setIndex(0)
    setPaths([])
    if (query === undefined) return
    let stale = false
    const timer = setTimeout(() => {
      void api
        .paths(cwd, query)
        .then((list) => {
          if (!stale) setPaths(list)
        })
        .catch(() => {})
    }, 100)
    return () => {
      stale = true
      clearTimeout(timer)
    }
  }, [api, cwd, query, before])
  useEffect(() => {
    selected.current?.scrollIntoView({ block: 'nearest' })
  }, [active, paths])

  function pick(value: string, i: number) {
    if (searching) {
      setTrigger(-1)
      caret.current = trigger
      replace(text.slice(0, trigger) + text.slice(cursor))
      const { card, panel } = choices[i]
      const live = panel && captureTest(panel)
      attach?.(live ? { ...card, live } : card)
      return
    }
    if (slash) {
      setCursor(-1)
      command(value)
      return
    }
    if (mention === undefined) return
    const directory = value.endsWith('/')
    const quoted = /\s/.test(value) || mention.startsWith('"')
    // Keep the quote open while drilling into a directory.
    const path = quoted ? `"${value}${directory ? '' : '"'}` : value
    const prefix = before.slice(0, cursor - mention.length) + path + (directory ? '' : ' ')
    caret.current = prefix.length
    replace(prefix + text.slice(cursor))
  }
  function keyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (
      e.nativeEvent.isComposing ||
      e.keyCode === 229 ||
      e.ctrlKey ||
      e.metaKey ||
      e.shiftKey ||
      e.altKey
    )
      return
    if (e.key === 'Escape') {
      if (searching) {
        e.preventDefault()
        e.stopPropagation()
      }
      setTrigger(-1)
      setCursor(-1)
      return
    }
    if (!items.length) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      setIndex((active + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length)
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault()
      pick(items[active], active)
    }
  }
  function track(el: HTMLTextAreaElement) {
    setCursor(el.selectionStart === el.selectionEnd ? el.selectionStart : -1)
  }
  function typed(el: HTMLTextAreaElement, event: InputEvent) {
    track(el)
    const start = el.selectionStart
    const q = resourceQuery(el.value.slice(0, start))
    if (event.inputType === 'insertText' && event.data === '&' && q === '') setTrigger(start - 1)
    else if (
      q === undefined ||
      start - q.length - 1 !== trigger ||
      /Paste|Drop|history/.test(event.inputType)
    )
      setTrigger(-1)
  }
  const menu =
    searching && !items.length ? (
      <div className="z-prefix">没有匹配的资源</div>
    ) : (
      items.length > 0 && (
        <div
          className="z-prefix"
          role="listbox"
          aria-label={searching ? '资源' : slash ? '命令' : '文件'}
        >
          {items.map((value, i) => {
            const row = choices[i]
            const Icon = row
              ? resourceIcon(row.handler)
              : slash
                ? value === '/new'
                  ? Plus
                  : value === '/pwd'
                    ? Folder
                    : Minimize2
                : value.endsWith('/')
                  ? Folder
                  : File
            return (
              <button
                key={`${i}:${value}`}
                title={row && [row.owner, row.path].filter(Boolean).join(' · ')}
                ref={active === i ? selected : null}
                role="option"
                aria-selected={active === i}
                tabIndex={-1}
                onMouseDown={(e) => e.preventDefault()}
                onPointerDown={(e) => e.preventDefault()}
                onClick={() => pick(value, i)}
              >
                <Icon size={16} />
                <span>{value}</span>
                {row?.owner && <small className="prefix-owner">{row.owner}</small>}
                {row?.detail && (
                  <small className="prefix-path">
                    <bdi dir="ltr">{row.detail}</bdi>
                  </small>
                )}
                {row?.rank !== undefined && (
                  <i className="prefix-open" aria-label="已打开" title="已打开" />
                )}
                {slash && (
                  <small>
                    {value === '/new'
                      ? '新对话'
                      : value === '/fork'
                        ? '从最后一个已完成轮次分叉'
                        : value === '/pwd'
                          ? '显示工作目录'
                          : '压缩上下文'}
                  </small>
                )}
              </button>
            )
          })}
        </div>
      )
    )
  return {
    menu,
    keyDown,
    track,
    typed,
    close: () => {
      setTrigger(-1)
      setCursor(-1)
    },
  }
}
