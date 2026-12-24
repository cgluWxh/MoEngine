import { createClient } from '/_moe/client.mjs'
import { createRegion } from '/_moe/region.mjs'

const moe = createClient()
const file = moe.document
const el = (id) => document.getElementById(id)
const stage = el('stage')

// scale 0 means "fit the window". x and y are offsets from the center.
let view = { scale: 0, x: 0, y: 0 }
let image
// The last visible size. A hidden panel measures 0, but its view still stands.
let size = { width: 0, height: 0 }
const scale = () =>
  view.scale ||
  (image
    ? Math.min(1, size.width / image.naturalWidth || 1, size.height / image.naturalHeight || 1)
    : 1)

function render() {
  el('scale').textContent = Math.round(scale() * 100) + '%'
  if (image) image.style.transform = `translate(${view.x}px,${view.y}px) scale(${scale()})`
}
function reset(scale = 0) {
  view = { scale, x: 0, y: 0 }
  render()
}
// Keep the picture under `from` attached to it while it moves to `to`.
function move(factor, from = { x: 0, y: 0 }, to = from) {
  const start = scale()
  const next = Math.min(32, Math.max(Math.min(0.01, start), start * factor))
  view = {
    scale: next,
    x: to.x - ((from.x - view.x) * next) / start,
    y: to.y - ((from.y - view.y) * next) / start,
  }
  render()
}

// What the assistant sees: the part of the image on screen, in image pixels.
const imageSize = () => ({ width: image.naturalWidth, height: image.naturalHeight })
function visible() {
  const full = imageSize()
  if (!view.scale) return { x: 0, y: 0, ...full }
  const span = (total, room, offset) => {
    const start = total / 2 - (room / 2 + offset) / view.scale
    return [Math.max(0, Math.floor(start)), Math.min(total, Math.ceil(start + room / view.scale))]
  }
  const [left, right] = span(full.width, size.width, view.x)
  const [top, bottom] = span(full.height, size.height, view.y)
  if (left >= right || top >= bottom) return null // Dragged out of sight.
  return { x: left, y: top, width: right - left, height: bottom - top }
}

let shared, wanted, pending, baseline, timer
function share() {
  if (shared) return
  shared = moe.sharedState(
    {
      get imageSize() {
        return imageSize()
      },
      set imageSize(_) {}, // Assigned only to announce a change.
      get visible() {
        return visible()
      },
      set visible(value) {
        wanted = value
      },
      get zoom() {
        return Number(scale().toFixed(3))
      },
    },
    locate,
    {
      writable: ['visible'],
      description:
        'visible is the part of the image on the user\'s screen, in original pixels from the top left. Set {"visible":{"x":0,"y":0,"width":400,"height":300}} to show a region. The snapshot has no pixels: read or crop the source file, applying EXIF orientation first.',
    },
  )
  baseline = JSON.stringify(visible())
  if (wanted !== undefined) locate().catch((error) => (el('error').textContent = error.message))
}
// Async, so a rejected request is reported to the assistant, not to the user.
async function locate() {
  const { x, y, width, height } = wanted ?? {}
  wanted = undefined
  const full = imageSize()
  if (
    ![x, y, width, height].every(Number.isFinite) ||
    width <= 0 ||
    height <= 0 ||
    x >= full.width ||
    y >= full.height ||
    x + width <= 0 ||
    y + height <= 0
  )
    throw new Error(
      `Expected visible {x, y, width, height} within the ${full.width}×${full.height} image.`,
    )
  const left = Math.max(0, x),
    top = Math.max(0, y)
  pending = {
    x: left,
    y: top,
    width: Math.min(full.width, x + width) - left,
    height: Math.min(full.height, y + height) - top,
  }
  show()
}
// Center the requested region as large as it fits, once the panel has a size.
function show() {
  if (!pending || !size.width || !size.height) return
  const { x, y, width, height } = pending
  const full = imageSize()
  pending = undefined
  if (width === full.width && height === full.height) reset()
  else {
    const next = Math.min(32, size.width / width, size.height / height)
    view = {
      scale: next,
      x: (full.width / 2 - x - width / 2) * next,
      y: (full.height / 2 - y - height / 2) * next,
    }
    render()
  }
  clearTimeout(timer)
  baseline = JSON.stringify(visible())
}
// Tell the workbench once the user has settled on another part, not while moving.
function acted() {
  pending = undefined
  clearTimeout(timer)
  timer = setTimeout(() => {
    if (!shared) return
    const now = JSON.stringify(visible())
    // Announcing through a read-only field doesn't block the assistant's next move.
    if (now !== baseline) shared.imageSize = imageSize()
    baseline = now
  }, 220)
}
const act = (change) => () => {
  change()
  acted()
}

el('fit').onclick = act(() => reset())
el('actual').onclick = act(() => reset(1))
el('out').onclick = act(() => move(0.8))
el('in').onclick = act(() => move(1.25))
stage.ondblclick = act(() => region.active || reset())

// A boxed part goes to the composer as a picture. Nothing is sent until the
// person confirms there.
const region = createRegion({
  area: stage,
  surfaceAt() {
    const frame = image && visible()
    if (!frame) return
    const picture = image
    return {
      ...imageSize(),
      frame, // Zoomed in, the part on screen is what a box relates to.
      limit: 3,
      native: 1,
      rect: () => picture.getBoundingClientRect(),
      draw(canvas, crop) {
        const g = canvas.getContext('2d')
        g.fillStyle = 'white' // Transparent parts would turn black for some readers.
        g.fillRect(0, 0, canvas.width, canvas.height)
        g.imageSmoothingQuality = 'high'
        g.drawImage(
          picture,
          crop.x,
          crop.y,
          crop.width,
          crop.height,
          0,
          0,
          canvas.width,
          canvas.height,
        )
      },
    }
  },
  async done({ box, capture }) {
    const [x, y, width, height] = [box.x, box.y, box.width, box.height].map(Math.round)
    try {
      const { images, note } = await capture()
      const { status } = await moe.chat.compose({
        context: `${file.path}，框选区域（原图像素）：x ${x}，y ${y}，宽 ${width}，高 ${height}\n${note}`,
        images,
        target: 'current',
        title: file.name,
      })
      el('error').textContent = status === 'busy' ? '请先处理已打开的提问窗口，再重新框选' : ''
    } catch (error) {
      el('error').textContent = error.message
    }
  },
  changed(on) {
    stage.classList.toggle('picking', on)
    el('region').ariaPressed = String(on)
  },
})
el('region').onclick = () => image && region.toggle()

function point(e) {
  const rect = stage.getBoundingClientRect()
  return { x: e.clientX - rect.left - rect.width / 2, y: e.clientY - rect.top - rect.height / 2 }
}
stage.addEventListener(
  'wheel',
  (e) => {
    e.preventDefault()
    move(Math.exp(-Math.sign(e.deltaY) * 0.16), point(e))
    acted()
  },
  { passive: false },
)
// One pointer drags, two pointers pinch.
const pointers = new Map()
function gesture() {
  const [a, b = a] = pointers.values()
  return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2, span: Math.hypot(b.x - a.x, b.y - a.y) }
}
stage.onpointerdown = (e) => {
  if (region.active) return
  stage.setPointerCapture(e.pointerId)
  pointers.set(e.pointerId, point(e))
}
stage.onpointermove = (e) => {
  if (!pointers.has(e.pointerId)) return
  const before = gesture()
  pointers.set(e.pointerId, point(e))
  const after = gesture()
  move(before.span && after.span ? after.span / before.span : 1, before, after)
  acted()
}
stage.onlostpointercapture = (e) => pointers.delete(e.pointerId)
function measure() {
  if (stage.clientWidth && stage.clientHeight)
    size = { width: stage.clientWidth, height: stage.clientHeight }
  render()
  if (image) show()
}
new ResizeObserver(measure).observe(stage)

let running = false,
  again = false
async function load() {
  if (running) {
    again = true
    return
  }
  running = true
  try {
    const res = await fetch(file.url, { method: 'HEAD', cache: 'no-store' })
    if (!res.ok) throw new Error('图片读取失败')
    const src = file.url + '?v=' + encodeURIComponent(res.headers.get('ETag') ?? '')
    if (image?.getAttribute('src') !== src) {
      const next = new Image()
      next.src = src
      next.alt = file.name
      next.draggable = false
      await next.decode() // Keep the old picture until the new one is ready.
      next.style.width = next.naturalWidth + 'px'
      next.style.height = next.naturalHeight + 'px'
      image = next
      stage.replaceChildren(next)
      measure()
      share()
    }
    el('error').textContent = ''
  } catch {
    el('error').textContent = '图片读取失败。可从右上角菜单下载原件。'
  } finally {
    running = false
    if (again) {
      again = false
      void load()
    }
  }
}
render()
if (file) {
  void load()
  file.watch(load)
} else el('error').textContent = '请从资源库选择图片打开。'
