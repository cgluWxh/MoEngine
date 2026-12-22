import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type RefObject,
} from 'react'
import { File, Folder, Plus, Minimize2 } from 'lucide-react'
import type { ChatClient } from './client'

const commands = ['/compact', '/new', '/fork', '/pwd']

export function usePrefixMenu(
  api: ChatClient,
  cwd: string,
  input: RefObject<HTMLTextAreaElement | null>,
  text: string,
  replace: (text: string) => void,
  command: (name: string) => void,
) {
  const [cursor, setCursor] = useState(-1)
  const [index, setIndex] = useState(0)
  const [paths, setPaths] = useState<string[]>([])
  const selected = useRef<HTMLButtonElement>(null)
  const caret = useRef<number | null>(null)
  const before = cursor < 0 ? '' : text.slice(0, cursor)
  const mention = /(?:^|\s)@("[^"\r\n]*|[^\s"]*)$/.exec(before)?.[1]
  const query = mention?.replace(/^"/, '')
  const slash = /^\/\w*$/.test(before) && cursor === text.length
  const items = slash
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

  function pick(value: string) {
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
    if (e.key === 'Escape') setCursor(-1)
    if (!items.length) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      setIndex((active + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length)
    } else if (e.key === 'Enter' || e.key === 'Tab') {
      e.preventDefault()
      pick(items[active])
    }
  }
  function track(el: HTMLTextAreaElement) {
    setCursor(el.selectionStart === el.selectionEnd ? el.selectionStart : -1)
  }
  const menu = items.length > 0 && (
    <div className="z-prefix" role="listbox" aria-label={slash ? '命令' : '文件'}>
      {items.map((value, i) => {
        const Icon = slash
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
            key={value}
            ref={active === i ? selected : null}
            role="option"
            aria-selected={active === i}
            tabIndex={-1}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => pick(value)}
          >
            <Icon size={16} />
            <span>{value}</span>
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
  return { menu, keyDown, track, close: () => setCursor(-1) }
}
