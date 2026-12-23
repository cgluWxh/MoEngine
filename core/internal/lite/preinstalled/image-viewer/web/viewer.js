import { createClient } from '/_moe/client.mjs'

const file = createClient().document
const el = (id) => document.getElementById(id)
const stage = el('stage')

// scale 0 means "fit the window". x and y are offsets from the center.
let view = { scale: 0, x: 0, y: 0 }
let image
const scale = () =>
  view.scale ||
  (image
    ? Math.min(
        1,
        stage.clientWidth / image.naturalWidth || 1,
        stage.clientHeight / image.naturalHeight || 1,
      )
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

el('fit').onclick = () => reset()
el('actual').onclick = () => reset(1)
el('out').onclick = () => move(0.8)
el('in').onclick = () => move(1.25)
stage.ondblclick = () => reset()

function point(e) {
  const rect = stage.getBoundingClientRect()
  return { x: e.clientX - rect.left - rect.width / 2, y: e.clientY - rect.top - rect.height / 2 }
}
stage.addEventListener(
  'wheel',
  (e) => {
    e.preventDefault()
    move(Math.exp(-Math.sign(e.deltaY) * 0.16), point(e))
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
  stage.setPointerCapture(e.pointerId)
  pointers.set(e.pointerId, point(e))
}
stage.onpointermove = (e) => {
  if (!pointers.has(e.pointerId)) return
  const before = gesture()
  pointers.set(e.pointerId, point(e))
  const after = gesture()
  move(before.span && after.span ? after.span / before.span : 1, before, after)
}
stage.onlostpointercapture = (e) => pointers.delete(e.pointerId)
new ResizeObserver(render).observe(stage)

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
      render()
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
