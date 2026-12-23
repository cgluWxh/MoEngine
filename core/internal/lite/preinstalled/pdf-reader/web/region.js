// Region tool: drag a box on a page, get that part of it as a picture.
const longest = 1600 // pixels on the longer side of the picture
const clamp = (value) => Math.min(1, Math.max(0, value))

// done({ page, x, y, width, height }) gets fractions of the page size.
export function createRegion(scroll, done, changed) {
  const box = document.createElement('div')
  box.className = 'pdf-region'
  let active = false,
    drag

  function rect(e) {
    const page = drag.sheet.getBoundingClientRect(),
      x = clamp((e.clientX - page.left) / page.width),
      y = clamp((e.clientY - page.top) / page.height)
    return {
      page: Number(drag.sheet.dataset.page),
      x: Math.min(x, drag.x),
      y: Math.min(y, drag.y),
      width: Math.abs(x - drag.x),
      height: Math.abs(y - drag.y),
    }
  }
  function drop() {
    drag = undefined
    box.remove()
  }
  function toggle(on = !active) {
    if (on === active) return
    active = on
    drop()
    scroll.classList.toggle('pdf-picking', on)
    changed(on)
  }
  scroll.addEventListener('pointerdown', (e) => {
    const sheet = e.target.closest('.pdf-sheet')
    if (!active || !sheet || !e.isPrimary || e.button !== 0) return
    e.preventDefault()
    scroll.setPointerCapture(e.pointerId)
    const page = sheet.getBoundingClientRect()
    drag = {
      sheet,
      id: e.pointerId,
      x: clamp((e.clientX - page.left) / page.width),
      y: clamp((e.clientY - page.top) / page.height),
    }
  })
  scroll.addEventListener('pointermove', (e) => {
    if (drag?.id !== e.pointerId) return
    const { x, y, width, height } = rect(e)
    box.style.left = x * 100 + '%'
    box.style.top = y * 100 + '%'
    box.style.width = width * 100 + '%'
    box.style.height = height * 100 + '%'
    drag.sheet.append(box) // Redrawing the page removes it.
  })
  scroll.addEventListener('pointerup', (e) => {
    if (drag?.id !== e.pointerId) return
    const region = rect(e),
      page = drag.sheet.getBoundingClientRect()
    drop()
    // A click or a slip is not a selection.
    if (region.width * page.width < 8 || region.height * page.height < 8) return
    toggle(false)
    done(region)
  })
  scroll.addEventListener('lostpointercapture', drop)
  addEventListener('keydown', (e) => e.key === 'Escape' && toggle(false))
  return { toggle }
}

// Drawn again from the PDF, so small print stays sharp at any zoom.
export async function picture(pdf, { page: n, x, y, width, height }) {
  const page = await pdf.getPage(n),
    base = page.getViewport({ scale: 1 }),
    w = width * base.width,
    h = height * base.height,
    scale = Math.min(6, longest / Math.max(w, h))
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.round(w * scale))
  canvas.height = Math.max(1, Math.round(h * scale))
  const viewport = page.getViewport({
    scale,
    offsetX: -x * base.width * scale,
    offsetY: -y * base.height * scale,
  })
  await page.render({ canvas, viewport }).promise
  const blob = await new Promise((resolve) => canvas.toBlob(resolve))
  if (!blob) throw new Error('无法生成图片')
  return blob
}
