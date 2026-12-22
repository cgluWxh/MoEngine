import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { readingPosition, trackReading } from './readingPosition'
import { usePdfZoom } from './usePdfZoom'
import { PdfThumbnails } from './PdfThumbnails'
import {
  Hand,
  PanelLeft,
  ChevronLeft,
  ChevronRight,
  Minus,
  Plus,
  StretchHorizontal,
} from 'lucide-react'
import {
  getDocument,
  GlobalWorkerOptions,
  TextLayer,
  type PDFDocumentProxy,
  type RenderTask,
} from 'pdfjs-dist'
import worker from 'pdfjs-dist/build/pdf.worker.min.mjs?url'
import { usePdfSearch } from './usePdfSearch'
import { registerReader } from './shared'
import { message, type Presentation } from './client'
import './pdf.css'

GlobalWorkerOptions.workerSrc = worker

export default function PdfReader({ panel, active }: { panel: Presentation; active: boolean }) {
  const [launch] = useState(panel)
  const [pdf, setPDF] = useState<PDFDocumentProxy>()
  const [error, fail] = useState('')
  const current = useRef<{ task: ReturnType<typeof getDocument>; tag: string } | null>(null)
  const [visible, setVisible] = useState(!document.hidden)
  useEffect(() => {
    const update = () => setVisible(!document.hidden)
    document.addEventListener('visibilitychange', update)
    return () => {
      document.removeEventListener('visibilitychange', update)
      void current.current?.task.destroy()
      current.current = null
    }
  }, [])
  useEffect(() => {
    if (!active || !visible) return
    const url = '/api/lite/document/' + launch.resource
    const controller = new AbortController()
    const { signal } = controller
    let timer: number | undefined
    let pending: ReturnType<typeof getDocument> | undefined
    async function refresh() {
      if (signal.aborted || document.hidden) return
      const tag = current.current?.tag
      try {
        const response = await fetch(url, {
          signal,
          cache: 'no-store',
          // The workbench gate requires Origin on HEAD. A conditional one-byte
          // GET uses the normal document route and leaves that policy intact.
          headers: { Range: 'bytes=0-0', ...(tag ? { 'If-None-Match': tag } : {}) },
        })
        if (signal.aborted) return
        if (response.status === 304) {
          fail('')
          return
        }
        if (!response.ok) throw Error('PDF 文件暂时不可用')
        const next = response.headers.get('ETag') || ''
        if (next && next === tag) {
          fail('')
          return
        }
        // Pin PDF.js range reads to the checked version, including during rebuilds.
        const task = (pending = getDocument({
          url,
          httpHeaders: next ? { 'If-Match': next } : {},
          isEvalSupported: false,
          enableXfa: false,
          useWasm: false,
          cMapUrl: '/console/pdf/cmaps/',
          cMapPacked: true,
          standardFontDataUrl: '/console/pdf/standard_fonts/',
        }))
        const doc = await task.promise
        if (signal.aborted) return
        const old = current.current
        current.current = { task, tag: next }
        pending = undefined
        setPDF(doc)
        fail('')
        void old?.task.destroy()
      } catch (e) {
        if (!signal.aborted) {
          void pending?.destroy()
          pending = undefined
          fail(
            e instanceof Error && e.name === 'PasswordException' ? '暂不支持加密 PDF' : message(e),
          )
        }
      } finally {
        if (!signal.aborted) timer = window.setTimeout(refresh, 1600)
      }
    }
    void refresh()
    return () => {
      controller.abort()
      clearTimeout(timer)
      void pending?.destroy()
    }
  }, [launch, active, visible])
  if (error && !pdf)
    return (
      <p role="alert" className="z-error">
        {error}
      </p>
    )
  return pdf ? (
    <>
      {error && (
        <p className="z-error" role="status">
          PDF 更新失败，暂时显示上一版，将自动重试。
        </p>
      )}
      <Pages pdf={pdf} panel={launch} active={active} />
    </>
  ) : (
    <p className="z-loading">正在读取 PDF…</p>
  )
}

function Pages({
  pdf,
  panel,
  active,
}: {
  pdf: PDFDocumentProxy
  panel: Presentation
  active: boolean
}) {
  const [memory] = useState(() => readingPosition(panel.resource, { page: 1, offset: 0, zoom: 1 }))
  const first = Math.max(1, Math.min(pdf.numPages, Math.floor(memory.initial.page)))
  const scroller = useRef<HTMLDivElement>(null),
    current = useRef(first),
    connection = useRef<ReturnType<typeof registerReader> | null>(null)
  const [page, setPage] = useState(first),
    [draft, edit] = useState<string>(),
    [width, resize] = useState(0),
    [hand, setHand] = useState(false),
    [thumbs, setThumbs] = useState(false)
  const {
    zoom,
    center: scale,
    restore,
  } = usePdfZoom(scroller, hand, Math.max(0.5, Math.min(4, memory.initial.zoom)))
  const [range, visible] = useState([first - 1, first + 1])
  const position = useRef({ size: 0, target: 0, scrollTop: 0, offset: memory.initial.offset })
  const total = pdf.numPages
  const size = Math.floor(Math.max(1, width - 24) * zoom)
  const [renderSize, settle] = useState(0)
  useEffect(() => {
    if (!width) return
    const timer = setTimeout(() => settle(size), 100)
    return () => clearTimeout(timer)
  }, [size, width])
  function indicate(n: number, local: boolean) {
    if (n === current.current) return
    current.current = n
    setPage(n)
    edit(undefined)
    if (local) connection.current?.changed()
  }
  function alignPage(el: HTMLElement, n: number) {
    const sheet = el.children[n - 1] as HTMLElement
    el.scrollTop = sheet.offsetTop - 8 + position.current.offset * sheet.offsetHeight
    position.current.scrollTop = el.scrollTop
  }
  function jump(n: number, local = true, offset = 0) {
    if (!Number.isInteger(n) || n < 1 || n > total) return
    indicate(n, local)
    const el = scroller.current!
    const pos = position.current
    pos.target = n
    pos.offset = offset
    if (el.clientHeight) alignPage(el, n)
    else pos.size = 0
    visible([n - 1, n + 1])
  }
  const search = usePdfSearch(pdf, active, scroller, current, jump)
  const previous = useRef(pdf)
  useLayoutEffect(() => {
    const replaced = previous.current !== pdf
    previous.current = pdf
    if (replaced) {
      edit(undefined)
      jump(Math.min(current.current, total), false, position.current.offset)
    }
    const reader = registerReader(
      panel,
      () => ({ page: current.current, totalPages: total }),
      (patch) => {
        const n = (patch as { page?: number })?.page
        if (
          typeof n !== 'number' ||
          !Number.isInteger(n) ||
          n < 1 ||
          n > total ||
          Object.keys(patch as object).length !== 1
        )
          throw Error(`请指定 page（1–${total}）或 find 短语`)
        search.clear()
        jump(n, false)
      },
      undefined,
      search.find,
    )
    connection.current = reader
    if (replaced) reader.changed()
    const el = scroller.current!
    const observer = new ResizeObserver(() => {
      if (el.clientWidth) resize(el.clientWidth)
    })
    observer.observe(el)
    return () => {
      observer.disconnect()
      reader.close()
      connection.current = null
    }
  }, [panel, total, pdf])
  useLayoutEffect(() => {
    if (!active || !width) return
    const el = scroller.current!
    const pos = position.current
    if (restore()) pos.target = 0
    else if (pos.size !== size) jump(current.current, false, pos.offset)
    pos.size = size
    // Measure only placeholders. Rendering and text extraction stay in the visible workset.
    function measure() {
      if (!el.clientHeight) return
      const top = el.scrollTop,
        bottom = top + el.clientHeight
      let lo = 0,
        hi = total - 1
      while (lo < hi) {
        const mid = (lo + hi) >> 1,
          node = el.children[mid] as HTMLElement
        if (node.offsetTop + node.offsetHeight < top) lo = mid + 1
        else hi = mid
      }
      let best = lo,
        amount = -1,
        last = lo
      for (let i = lo; i < total; i++) {
        const node = el.children[i] as HTMLElement,
          y = node.offsetTop
        if (y >= bottom) break
        const overlap = Math.min(y + node.offsetHeight, bottom) - Math.max(top, y)
        if (overlap > amount || (overlap === amount && i + 1 === current.current)) {
          best = i
          amount = overlap
        }
        last = i
      }
      if (Math.abs(top - pos.scrollTop) > 1) pos.target = 0
      if (!pos.target) {
        indicate(best + 1, true)
        const sheet = el.children[best] as HTMLElement
        pos.offset = (top + 8 - sheet.offsetTop) / Math.max(1, sheet.offsetHeight)
      }
      visible((old) => (old[0] === lo && old[1] === last + 2 ? old : [lo, last + 2]))
    }
    function align() {
      if (pos.target && el.clientHeight) {
        alignPage(el, pos.target)
      }
      measure()
    }
    const stop = trackReading(el, () =>
      memory.save({ page: current.current, offset: pos.offset, zoom }),
    )
    el.addEventListener('scroll', measure)
    el.addEventListener('pdf-resize', align)
    measure()
    return () => {
      stop()
      el.removeEventListener('scroll', measure)
      el.removeEventListener('pdf-resize', align)
    }
  }, [active, width, size, total, zoom])
  return (
    <div
      className="pdf-reader"
      onKeyDown={(e) => {
        if (e.key === 'Escape' && thumbs) {
          e.stopPropagation()
          setThumbs(false)
        }
      }}
    >
      <div className="pdf-controls">
        <button title="缩略图" aria-pressed={thumbs} onClick={() => setThumbs(!thumbs)}>
          <PanelLeft size={16} />
        </button>
        <button
          title="手形工具（拖动平移，Ctrl/⌘ + 滚轮缩放）"
          aria-label="手形工具"
          aria-pressed={hand}
          onClick={() => {
            window.getSelection()?.removeAllRanges()
            setHand(!hand)
          }}
        >
          <Hand size={16} />
        </button>
        {search.button}
        <button title="上一页" disabled={page === 1} onClick={() => jump(page - 1)}>
          <ChevronLeft size={16} />
        </button>
        <input
          aria-label="页码"
          inputMode="numeric"
          value={draft ?? page}
          onChange={(e) => edit(e.target.value)}
          onFocus={(e) => e.target.select()}
          onBlur={() => {
            if (draft !== undefined) jump(Number(draft))
            edit(undefined)
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') e.currentTarget.blur()
            if (e.key === 'Escape') edit(undefined)
          }}
        />{' '}
        / {total}
        <button title="下一页" disabled={page === total} onClick={() => jump(page + 1)}>
          <ChevronRight size={16} />
        </button>
        <button title="缩小" disabled={zoom <= 0.5} onClick={() => scale(zoom - 0.25)}>
          <Minus size={15} />
        </button>
        <button title="适合宽度" onClick={() => scale(1)}>
          <StretchHorizontal size={15} />
          {Math.round(zoom * 100)}%
        </button>
        <button title="放大" disabled={zoom >= 4} onClick={() => scale(zoom + 0.25)}>
          <Plus size={15} />
        </button>
      </div>
      {search.bar}
      <div className="pdf-body">
        {thumbs && (
          <PdfThumbnails
            pdf={pdf}
            page={page}
            close={() => setThumbs(false)}
            pick={(n) => {
              jump(n)
              setThumbs(false)
            }}
          />
        )}
        <div ref={scroller} className={'pdf-scroll' + (hand ? ' pdf-hand' : '')}>
          {Array.from({ length: total }, (_, i) => (
            <Sheet
              key={i}
              pdf={pdf}
              title={panel.title}
              n={i + 1}
              width={renderSize || size}
              displayWidth={size}
              render={!!width && i + 1 >= range[0] && i + 1 <= range[1]}
            />
          ))}
        </div>
      </div>
    </div>
  )
}

function Sheet({
  pdf,
  n,
  width,
  displayWidth,
  render,
  title,
}: {
  pdf: PDFDocumentProxy
  n: number
  width: number
  displayWidth: number
  render: boolean
  title: string
}) {
  const mount = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const host = mount.current!
    if (!render) {
      host.replaceChildren()
      return
    }
    let dead = false,
      task: RenderTask | undefined,
      layer: TextLayer | undefined
    async function draw() {
      const page = await pdf.getPage(n)
      if (dead) return
      const base = page.getViewport({ scale: 1 }),
        viewport = page.getViewport({ scale: width / base.width })
      const ratio = Math.min(devicePixelRatio, 2, Math.sqrt(8000000 / (width * viewport.height)))
      host.style.aspectRatio = `${base.width} / ${base.height}`
      host.parentElement?.dispatchEvent(new Event('pdf-resize'))
      const canvas = document.createElement('canvas'),
        text = document.createElement('div')
      canvas.width = Math.floor(width * ratio)
      canvas.height = Math.floor(viewport.height * ratio)
      text.className = 'textLayer'
      text.style.setProperty('--total-scale-factor', String(viewport.scale * page.userUnit))
      task = page.render({
        canvas,
        viewport,
        transform: [canvas.width / viewport.width, 0, 0, canvas.height / viewport.height, 0, 0],
      })
      const [, content] = await Promise.all([task.promise, page.getTextContent()])
      if (dead) return
      layer = new TextLayer({ container: text, viewport, textContentSource: content })
      await layer.render()
      if (dead) return
      // Keep the previous bitmap visible until its replacement is ready.
      host.replaceChildren(canvas, text)
      const displayedScale = (host.clientWidth || width) / base.width
      // The PDF.js canvas font measurement can differ from the browser's actual
      // fallback font. Measure all runs before writing to avoid forced reflows.
      const fixes: [HTMLElement, number][] = []
      let index = 0
      for (const item of content.items) {
        if (!('str' in item)) continue
        const span = layer.textDivs[index++]
        if (!span || !item.str || span.style.getPropertyValue('--rotate')) continue
        const expected = item.width * displayedScale
        const actual = span.getBoundingClientRect().width
        if (expected > 0 && actual > 0 && Math.abs(actual - expected) > 0.5) {
          const scale = Number(span.style.getPropertyValue('--scale-x')) || 1
          fixes.push([span, (scale * expected) / actual])
        }
      }
      for (const [span, scale] of fixes) span.style.setProperty('--scale-x', String(scale))
    }
    void draw().catch((e) => {
      if (!dead) host.textContent = message(e)
    })
    return () => {
      dead = true
      task?.cancel()
      layer?.cancel()
    }
  }, [pdf, n, width, render])
  return (
    <div
      className="pdf-sheet"
      ref={mount}
      style={{ width: displayWidth, '--preview-zoom': displayWidth / width } as React.CSSProperties}
      data-source={`来自《${title}》第 ${n} 页`}
    />
  )
}
