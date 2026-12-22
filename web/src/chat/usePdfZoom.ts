import { useLayoutEffect, useRef, useState, type RefObject } from 'react'

type Anchor = { sheet: HTMLElement; u: number; v: number; x: number; y: number }
function locate(el: HTMLElement, x: number, y: number) {
  const rect = el.getBoundingClientRect()
  const top = el.scrollTop + y - rect.top
  let lo = 0,
    hi = el.children.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    const sheet = el.children[mid] as HTMLElement
    if (sheet.offsetTop + sheet.offsetHeight < top) lo = mid + 1
    else hi = mid
  }
  const sheet = el.children[lo] as HTMLElement,
    b = sheet.getBoundingClientRect()
  return { sheet, u: (x - b.left) / b.width, v: (y - b.top) / b.height, x, y }
}
function fingers(t: TouchList) {
  const a = t[0],
    b = t[1]
  return {
    x: (a.clientX + b.clientX) / 2,
    y: (a.clientY + b.clientY) / 2,
    distance: Math.max(1, Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY)),
  }
}
export function usePdfZoom(ref: RefObject<HTMLDivElement | null>, hand: boolean, initial = 1) {
  const [zoom, set] = useState(initial),
    value = useRef(initial),
    anchor = useRef<Anchor | null>(null)
  function apply(n: number, point: Anchor) {
    const next = Math.min(4, Math.max(0.5, n))
    if (value.current === next) return
    anchor.current = point
    value.current = next
    set(value.current)
  }
  function center(n: number) {
    const el = ref.current!,
      rect = el.getBoundingClientRect()
    if (n !== value.current)
      apply(n, locate(el, rect.left + rect.width / 2, rect.top + rect.height / 2))
  }
  function restore() {
    const a = anchor.current,
      el = ref.current
    if (!a || !el) return false
    anchor.current = null
    const b = a.sheet.getBoundingClientRect()
    el.scrollBy(b.left + a.u * b.width - a.x, b.top + a.v * b.height - a.y)
    return true
  }
  useLayoutEffect(() => {
    const el = ref.current!
    let pinch: { point: Anchor; ratio: number } | undefined,
      drag: { id: number; x: number; y: number; left: number; top: number } | undefined
    function wheel(e: WheelEvent) {
      if (!(e.ctrlKey || e.metaKey) || !e.deltaY) return
      e.preventDefault()
      const delta = e.deltaY * (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? el.clientHeight : 1)
      const next = value.current * Math.exp(-Math.max(-200, Math.min(200, delta)) * 0.002)
      apply(next, locate(el, e.clientX, e.clientY))
    }
    function start(e: TouchEvent) {
      if (e.touches.length !== 2) return
      e.preventDefault()
      const { x, y, distance } = fingers(e.touches)
      pinch = { point: locate(el, x, y), ratio: value.current / distance }
    }
    function move(e: TouchEvent) {
      if (!pinch || e.touches.length !== 2) return
      e.preventDefault()
      const { x, y, distance } = fingers(e.touches)
      apply(distance * pinch.ratio, { ...pinch.point, x, y })
    }
    function end() {
      pinch = undefined
    }
    function down(e: PointerEvent) {
      if (!hand || e.pointerType === 'touch' || e.button !== 0) return
      e.preventDefault()
      el.setPointerCapture(e.pointerId)
      drag = { id: e.pointerId, x: e.clientX, y: e.clientY, left: el.scrollLeft, top: el.scrollTop }
      el.classList.add('dragging')
    }
    function pan(e: PointerEvent) {
      if (drag?.id === e.pointerId)
        el.scrollTo(drag.left + drag.x - e.clientX, drag.top + drag.y - e.clientY)
    }
    function release() {
      drag = undefined
      el.classList.remove('dragging')
    }
    const controller = new AbortController(),
      opts = { passive: false, signal: controller.signal }
    el.addEventListener('wheel', wheel, opts)
    el.addEventListener('touchstart', start, opts)
    el.addEventListener('touchmove', move, opts)
    el.addEventListener('touchend', end, opts)
    el.addEventListener('touchcancel', end, opts)
    el.addEventListener('pointerdown', down, opts)
    el.addEventListener('pointermove', pan, opts)
    el.addEventListener('lostpointercapture', release, opts)
    return () => {
      controller.abort()
      release()
    }
  }, [hand, ref])
  return { zoom, center, restore }
}
