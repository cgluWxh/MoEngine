// Ctrl/⌘ + wheel, pinch and the hand tool. Zooming keeps the point under the
// pointer in place: apply() records it, restore() scrolls back after layout.
function fingers([a, b]) {
  return {
    x: (a.clientX + b.clientX) / 2,
    y: (a.clientY + b.clientY) / 2,
    distance: Math.max(1, Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY)),
  }
}

export function createZoom(scroll, initial, changed) {
  let value = initial,
    hand = false,
    anchor,
    pinch,
    drag

  function locate(x, y) {
    const top = scroll.scrollTop + y - scroll.getBoundingClientRect().top
    let lo = 0,
      hi = scroll.children.length - 1
    while (lo < hi) {
      const mid = (lo + hi) >> 1,
        sheet = scroll.children[mid]
      if (sheet.offsetTop + sheet.offsetHeight < top) lo = mid + 1
      else hi = mid
    }
    const sheet = scroll.children[lo]
    if (!sheet) return
    const box = sheet.getBoundingClientRect()
    return { sheet, u: (x - box.left) / box.width, v: (y - box.top) / box.height, x, y }
  }
  function apply(next, point) {
    next = Math.min(4, Math.max(0.5, next))
    if (value === next) return
    anchor = point
    value = next
    changed()
  }
  function restore() {
    if (!anchor) return false
    const { sheet, u, v, x, y } = anchor
    anchor = undefined
    const box = sheet.getBoundingClientRect()
    scroll.scrollBy(box.left + u * box.width - x, box.top + v * box.height - y)
    return true
  }

  const on = (type, fn) => scroll.addEventListener(type, fn, { passive: false })
  on('wheel', (e) => {
    if (!(e.ctrlKey || e.metaKey) || !e.deltaY) return
    e.preventDefault()
    const unit = e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? scroll.clientHeight : 1
    const delta = Math.max(-200, Math.min(200, e.deltaY * unit))
    apply(value * Math.exp(-delta * 0.002), locate(e.clientX, e.clientY))
  })
  on('touchstart', (e) => {
    if (e.touches.length !== 2) return
    e.preventDefault()
    const { x, y, distance } = fingers(e.touches)
    pinch = { point: locate(x, y), ratio: value / distance }
  })
  on('touchmove', (e) => {
    if (!pinch || e.touches.length !== 2) return
    e.preventDefault()
    const { x, y, distance } = fingers(e.touches)
    apply(distance * pinch.ratio, pinch.point && { ...pinch.point, x, y })
  })
  on('touchend', () => (pinch = undefined))
  on('touchcancel', () => (pinch = undefined))
  on('pointerdown', (e) => {
    if (!hand || e.pointerType === 'touch' || e.button !== 0) return
    e.preventDefault()
    scroll.setPointerCapture(e.pointerId)
    drag = {
      id: e.pointerId,
      x: e.clientX,
      y: e.clientY,
      left: scroll.scrollLeft,
      top: scroll.scrollTop,
    }
    scroll.classList.add('dragging')
  })
  on('pointermove', (e) => {
    if (drag?.id === e.pointerId)
      scroll.scrollTo(drag.left + drag.x - e.clientX, drag.top + drag.y - e.clientY)
  })
  on('lostpointercapture', () => {
    drag = undefined
    scroll.classList.remove('dragging')
  })
  return {
    restore,
    get value() {
      return value
    },
    set(next) {
      const box = scroll.getBoundingClientRect()
      apply(next, locate(box.left + box.width / 2, box.top + box.height / 2))
    },
    toggleHand() {
      hand = !hand
      scroll.classList.toggle('pdf-hand', hand)
      return hand
    },
  }
}
