import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { PDFDocumentProxy, RenderTask } from 'pdfjs-dist'

function Preview({ pdf, n }: { pdf: PDFDocumentProxy; n: number }) {
  const mount = useRef<HTMLDivElement>(null)
  useEffect(() => {
    let closed = false,
      task: RenderTask | undefined
    const host = mount.current!
    async function render() {
      const page = await pdf.getPage(n)
      if (closed) return
      const base = page.getViewport({ scale: 1 })
      const viewport = page.getViewport({ scale: Math.min(192 / base.width, 248 / base.height) })
      const canvas = document.createElement('canvas')
      canvas.width = Math.ceil(viewport.width)
      canvas.height = Math.ceil(viewport.height)
      task = page.render({ canvas, viewport })
      await task.promise
      if (!closed) host.replaceChildren(canvas)
    }
    void render().catch(() => {
      if (!closed) host.textContent = '预览不可用'
    })
    return () => {
      closed = true
      task?.cancel()
      host.replaceChildren()
    }
  }, [pdf, n])
  return <div ref={mount} />
}

export function PdfThumbnails({
  pdf,
  page,
  pick,
  close,
}: {
  pdf: PDFDocumentProxy
  page: number
  pick: (n: number) => void
  close: () => void
}) {
  const list = useRef<HTMLDivElement>(null)
  const [range, set] = useState([0, 0])
  const height = 160
  useLayoutEffect(() => {
    const el = list.current!
    el.scrollTop = (page - 0.5) * height - el.clientHeight / 2
    function update() {
      set([
        Math.max(0, Math.floor(el.scrollTop / height) - 1),
        Math.min(pdf.numPages, Math.ceil((el.scrollTop + el.clientHeight) / height) + 1),
      ])
    }
    update()
    const resize = new ResizeObserver(update)
    resize.observe(el)
    el.addEventListener('scroll', update)
    return () => {
      resize.disconnect()
      el.removeEventListener('scroll', update)
    }
  }, [page, pdf])
  return (
    <>
      <button aria-label="收起缩略图" className="pdf-dismiss" onClick={close} />
      <div className="pdf-thumbs" ref={list} aria-label="页面缩略图">
        <div style={{ height: pdf.numPages * height, position: 'relative' }}>
          {Array.from({ length: range[1] - range[0] }, (_, i) => {
            const n = i + range[0] + 1
            return (
              <button
                key={n}
                style={{ height, top: (n - 1) * height }}
                aria-label={`跳转到第 ${n} 页`}
                aria-current={n === page ? 'page' : undefined}
                onClick={() => pick(n)}
              >
                <Preview pdf={pdf} n={n} />
                {n}
              </button>
            )
          })}
        </div>
      </div>
    </>
  )
}
