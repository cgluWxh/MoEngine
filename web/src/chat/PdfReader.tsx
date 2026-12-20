import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight, Minus, Plus, StretchHorizontal } from 'lucide-react'
import {
  getDocument,
  GlobalWorkerOptions,
  TextLayer,
  type PDFDocumentProxy,
  type RenderTask,
} from 'pdfjs-dist'
import worker from 'pdfjs-dist/build/pdf.worker.min.mjs?url'
import { registerReader } from './shared'
import { message, type Presentation } from './client'
import './pdf.css'

GlobalWorkerOptions.workerSrc = worker

export default function PdfReader({ panel, active }: { panel: Presentation; active: boolean }) {
  const [launch] = useState(panel)
  const [pdf, setPDF] = useState<PDFDocumentProxy>()
  const [error, fail] = useState('')
  useEffect(() => {
    const task = getDocument({
      url: '/api/lite/document/' + launch.id,
      isEvalSupported: false,
      enableXfa: false,
      useWasm: false,
      cMapUrl: '/console/pdf/cmaps/',
      cMapPacked: true,
      standardFontDataUrl: '/console/pdf/standard_fonts/',
    })
    let disposed = false
    task.onPassword = () => {
      if (!disposed) fail('暂不支持加密 PDF')
      void task.destroy()
    }
    task.promise.then(
      (doc) => {
        if (!disposed) setPDF(doc)
      },
      (e) => {
        if (!disposed) fail((prev) => prev || message(e))
      },
    )
    return () => {
      disposed = true
      void task.destroy()
    }
  }, [launch])
  if (error)
    return (
      <p role="alert" className="z-error">
        {error}
      </p>
    )
  return pdf ? <Pages pdf={pdf} panel={launch} active={active} /> : <p className="z-loading">正在读取 PDF…</p>
}

function Pages({ pdf, panel, active }: { pdf: PDFDocumentProxy; panel: Presentation; active: boolean }) {
  const scroller = useRef<HTMLDivElement>(null),
    current = useRef(1),
    connection = useRef<ReturnType<typeof registerReader> | null>(null)
  const [page, setPage] = useState(1),
    [draft, edit] = useState<string>(),
    [width, resize] = useState(0),
    [zoom, scale] = useState(1)
  const [range, visible] = useState([1, 2])
  const position = useRef({ size: 0, target: 0, scrollTop: 0 })
  const total = pdf.numPages
  const size = Math.floor(Math.max(1, width - 24) * zoom)
  function indicate(n: number, local: boolean) {
    if (n === current.current) return
    current.current = n
    setPage(n)
    edit(undefined)
    if (local) connection.current?.changed()
  }
  function jump(n: number, local = true) {
    if (!Number.isInteger(n) || n < 1 || n > total) return
    indicate(n, local)
    const el = scroller.current!
    const pos = position.current
    pos.target = n
    if (el.clientHeight) {
      el.scrollTop = (el.children[n - 1] as HTMLElement).offsetTop - 8
      pos.scrollTop = el.scrollTop
    } else pos.size = 0
    visible([n - 1, n + 1])
  }
  useLayoutEffect(() => {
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
          throw Error(`仅支持 page，范围 1–${total}`)
        jump(n, false)
      },
    )
    connection.current = reader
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
  }, [panel, total])
  useLayoutEffect(() => {
    if (!active || !width) return
    const el = scroller.current!
    const pos = position.current
    if (pos.size !== size) jump(current.current, false)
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
      if (!pos.target) indicate(best + 1, true)
      visible((old) => (old[0] === lo && old[1] === last + 2 ? old : [lo, last + 2]))
    }
    function align() {
      if (pos.target && el.clientHeight) {
        el.scrollTop = (el.children[pos.target - 1] as HTMLElement).offsetTop - 8
        pos.scrollTop = el.scrollTop
      }
      measure()
    }
    el.addEventListener('scroll', measure)
    el.addEventListener('pdf-resize', align)
    measure()
    return () => {
      el.removeEventListener('scroll', measure)
      el.removeEventListener('pdf-resize', align)
    }
  }, [active, width, size, total])
  return (
    <div className="pdf-reader">
      <div className="pdf-controls">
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
        <button title="放大" disabled={zoom >= 3} onClick={() => scale(zoom + 0.25)}>
          <Plus size={15} />
        </button>
      </div>
      <div ref={scroller} className="pdf-scroll">
        {Array.from({ length: total }, (_, i) => (
          <Sheet
            key={i}
            pdf={pdf}
            title={panel.title}
            n={i + 1}
            width={size}
            render={!!width && i + 1 >= range[0] && i + 1 <= range[1]}
          />
        ))}
      </div>
    </div>
  )
}

function Sheet({
  pdf,
  n,
  width,
  render,
  title,
}: {
  pdf: PDFDocumentProxy
  n: number
  width: number
  render: boolean
  title: string
}) {
  const mount = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!render) return
    const host = mount.current!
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
      host.replaceChildren(canvas, text)
      task = page.render({ canvas, viewport, transform: [ratio, 0, 0, ratio, 0, 0] })
      layer = new TextLayer({ container: text, viewport, textContentSource: page.streamTextContent() })
      await Promise.all([task.promise, layer.render()])
    }
    void draw().catch((e) => {
      if (!dead) host.textContent = message(e)
    })
    return () => {
      dead = true
      task?.cancel()
      layer?.cancel()
      host.replaceChildren()
    }
  }, [pdf, n, width, render])
  return (
    <div className="pdf-sheet" ref={mount} style={{ width }} data-source={`来自《${title}》第 ${n} 页`} />
  )
}
