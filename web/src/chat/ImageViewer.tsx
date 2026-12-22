import { useCallback, useEffect, useRef, useState } from 'react'
import { downloadURL, type Presentation } from './client'
import './viewers.css'

const fit = { scale: 0, x: 0, y: 0 }
type Point = { x: number; y: number }
function gesture(points: Map<number, Point>) {
  const [a, b = a] = points.values()
  return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, span: Math.hypot(b.x - a.x, b.y - a.y) }
}
export default function ImageViewer({ panel, active }: { panel: Presentation; active: boolean }) {
  const stage = useRef<HTMLDivElement>(null)
  const points = useRef(new Map<number, Point>())
  const [view, set] = useState(fit)
  const [size, resize] = useState({ width: 1, height: 1 })
  const [image, show] = useState<HTMLImageElement>()
  const [failed, fail] = useState(false)
  const url = '/api/lite/document/' + panel.resource
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) => {
      if (entry.contentRect.width) resize(entry.contentRect)
    })
    observer.observe(stage.current!)
    return () => observer.disconnect()
  }, [])
  useEffect(() => {
    if (!active) return
    const abort = new AbortController()
    let running = false
    async function check() {
      if (running || document.hidden) return
      running = true
      try {
        const res = await fetch(url, { method: 'HEAD', cache: 'no-store', signal: abort.signal })
        if (!res.ok) throw Error()
        const src = url + '?v=' + encodeURIComponent(res.headers.get('ETag') ?? '')
        if (image?.getAttribute('src') !== src) {
          const next = new Image()
          next.src = src
          await next.decode()
          if (!abort.signal.aborted) show(next)
        }
        if (!abort.signal.aborted) fail(false)
      } catch {
        if (!abort.signal.aborted) fail(true)
      } finally {
        running = false
      }
    }
    void check()
    const timer = setInterval(check, 1600)
    document.addEventListener('visibilitychange', check)
    return () => {
      abort.abort()
      clearInterval(timer)
      document.removeEventListener('visibilitychange', check)
    }
  }, [active, url, image])
  const scale =
    view.scale ||
    (image ? Math.min(1, size.width / image.naturalWidth, size.height / image.naturalHeight) : 1)
  const move = useCallback(
    (factor: number, from: Point = { x: 0, y: 0 }, to = from) => {
      set((old) => {
        const start = old.scale || scale
        const next = Math.min(32, Math.max(Math.min(0.01, start), start * factor))
        return {
          scale: next,
          x: to.x - ((from.x - old.x) * next) / start,
          y: to.y - ((from.y - old.y) * next) / start,
        }
      })
    },
    [scale],
  )
  function point(e: Point) {
    const rect = stage.current!.getBoundingClientRect()
    return { x: e.x - rect.left - rect.width / 2, y: e.y - rect.top - rect.height / 2 }
  }
  useEffect(() => {
    const el = stage.current!
    function wheel(e: WheelEvent) {
      e.preventDefault()
      move(Math.exp(-Math.sign(e.deltaY) * 0.16), point(e))
    }
    el.addEventListener('wheel', wheel, { passive: false })
    return () => el.removeEventListener('wheel', wheel)
  }, [move])
  return (
    <div className="node-image">
      <div className="image-controls">
        <button onClick={() => set(fit)}>适应窗口</button>
        <button onClick={() => set({ ...fit, scale: 1 })}>原始大小</button>
        <button aria-label="缩小" onClick={() => move(0.8)}>
          −
        </button>
        <span>{Math.round(scale * 100)}%</span>
        <button aria-label="放大" onClick={() => move(1.25)}>
          ＋
        </button>
      </div>
      {failed && (
        <p role="alert">
          图片读取失败。
          <a href={downloadURL(panel.id)} download>
            下载原件
          </a>
        </p>
      )}
      <div
        className="image-stage"
        ref={stage}
        onDoubleClick={() => set(fit)}
        onPointerDown={(e) => {
          e.currentTarget.setPointerCapture(e.pointerId)
          points.current.set(e.pointerId, point(e.nativeEvent))
        }}
        onLostPointerCapture={(e) => points.current.delete(e.pointerId)}
        onPointerMove={(e) => {
          const ps = points.current
          if (!ps.has(e.pointerId)) return
          const before = gesture(ps)
          ps.set(e.pointerId, point(e.nativeEvent))
          const after = gesture(ps)
          move(before.span && after.span ? after.span / before.span : 1, before, after)
        }}
      >
        {image && (
          <img
            draggable={false}
            src={image.src}
            alt={panel.title}
            style={{
              width: image.naturalWidth,
              height: image.naturalHeight,
              transform: `translate(${view.x}px,${view.y}px) scale(${scale})`,
            }}
          />
        )}
      </div>
    </div>
  )
}
