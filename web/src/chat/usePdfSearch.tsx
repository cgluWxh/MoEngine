import { useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { ChevronUp, ChevronDown, Search, X } from 'lucide-react'
import type { PDFDocumentProxy } from 'pdfjs-dist'
import { fold, pageLoader, paintHit, seek, type Hit } from './pdfFind'

export function usePdfSearch(
  pdf: PDFDocumentProxy,
  active: boolean,
  scroll: RefObject<HTMLDivElement | null>,
  current: RefObject<number>,
  jump: (n: number, local: boolean) => void,
) {
  const load = useMemo(() => pageLoader(pdf), [pdf])
  const input = useRef<HTMLInputElement>(null),
    generation = useRef(0)
  const [open, setOpen] = useState(false),
    [query, setQuery] = useState(''),
    [status, setStatus] = useState(''),
    [hit, setHit] = useState<Hit>()
  function clear() {
    generation.current++
    setHit(undefined)
    setStatus('')
  }
  function close() {
    clear()
    setOpen(false)
  }
  function show() {
    setOpen(true)
    requestAnimationFrame(() => input.current?.select())
  }
  useLayoutEffect(() => {
    clear()
    return () => {
      generation.current++
    }
  }, [pdf])
  useEffect(() => {
    if (!active) {
      generation.current++
      setStatus('')
      return
    }
    function key(e: KeyboardEvent) {
      if (!(e.ctrlKey || e.metaKey) || e.key.toLowerCase() !== 'f' || e.defaultPrevented) return
      const target = e.target as HTMLElement
      if (target !== document.body && !scroll.current?.closest('.pdf-reader')?.contains(target))
        return
      e.preventDefault()
      show()
    }
    window.addEventListener('keydown', key)
    return () => window.removeEventListener('keydown', key)
  }, [active, scroll])
  useEffect(() => {
    if (!hit || open) return
    // An AI pointer is temporary; manual matches stay while the search bar is open.
    const timer = window.setTimeout(() => setHit(undefined), 3500)
    return () => clearTimeout(timer)
  }, [hit, open])
  const revealed = useRef<Hit | undefined>(undefined)
  useEffect(() => {
    if (!hit || !active || !scroll.current) return
    const el = scroll.current,
      sheet = el.children[hit.page - 1] as HTMLElement
    if (!sheet) return
    const match = hit
    const remove = () => sheet.querySelectorAll('.pdf-hit').forEach((mark) => mark.remove())
    function draw() {
      remove()
      const rect = paintHit(sheet, match)
      if (!rect || revealed.current === match || current.current !== match.page) return
      revealed.current = match
      const box = el.getBoundingClientRect()
      if (rect.top < box.top || rect.bottom > box.bottom)
        el.scrollTop += rect.top - box.top - el.clientHeight / 2
      if (rect.left < box.left || rect.right > box.right)
        el.scrollLeft += rect.left - box.left - el.clientWidth / 2
    }
    const observer = new MutationObserver((records) => {
      if (
        records.some((r) =>
          Array.from(r.addedNodes).some(
            (n) => n instanceof Element && n.classList.contains('textLayer'),
          ),
        )
      )
        draw()
    })
    observer.observe(sheet, { childList: true })
    draw()
    return () => {
      observer.disconnect()
      remove()
    }
  }, [active, hit, current, scroll, pdf])
  async function run(value: string, backwards = false, guard?: () => void) {
    const term = fold(value),
      id = ++generation.current
    if (!term) throw Error('请输入搜索文字')
    function check() {
      if (id !== generation.current) throw Error('搜索已取消')
      guard?.()
    }
    const start = current.current
    setStatus(guard ? '' : '查找中…')
    const match = await seek(
      pdf.numPages,
      start,
      term,
      backwards,
      guard ? undefined : hit,
      load,
      check,
    )
    check()
    if (!match) throw Error('未找到匹配文字')
    setStatus('')
    setHit(match)
    if (!guard || document.activeElement !== input.current) setQuery(value)
    jump(match.page, !guard)
  }
  function search(backwards: boolean) {
    const task = run(query, backwards),
      id = generation.current
    void task.catch((e) => {
      if (id === generation.current) setStatus(e.message || '搜索失败')
    })
  }
  const button = (
    <button title="搜索 PDF" aria-pressed={open} onClick={open ? close : show}>
      <Search size={16} />
    </button>
  )
  const bar = open && (
    <div
      className="pdf-search"
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing) return
        if (e.key === 'Escape') {
          e.stopPropagation()
          close()
        }
        if (e.key === 'Enter' && e.target === input.current) {
          e.preventDefault()
          search(e.shiftKey)
        }
      }}
    >
      <input
        ref={input}
        placeholder="搜索 PDF"
        aria-label="搜索 PDF"
        value={query}
        onChange={(e) => {
          clear()
          setQuery(e.target.value)
        }}
      />
      <span role="status">{status}</span>
      <button title="上一个匹配" disabled={!query.trim()} onClick={() => search(true)}>
        <ChevronUp size={16} />
      </button>
      <button title="下一个匹配" disabled={!query.trim()} onClick={() => search(false)}>
        <ChevronDown size={16} />
      </button>
      <button title="关闭搜索" onClick={close}>
        <X size={16} />
      </button>
    </div>
  )
  return {
    button,
    bar,
    clear,
    find: (value: string, guard: () => void) => run(value, false, guard),
  }
}
