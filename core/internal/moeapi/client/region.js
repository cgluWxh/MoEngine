// Region tool shared by the viewers: drag a box, get pictures an assistant can
// read. A large box is an area to look at and is cut out as it is. A small one
// points at something, so its surroundings stay in the picture and it is marked.
const longest = 1600 // pixels on the longer side of a picture
const small = 0.3 // of the frame's width and height: below both, a box points
const color = '#ff3b1f'

// What a small box is seen against. Keep the full width where possible, so row
// names, axes and whole lines of text stay readable.
function plan(box, frame, chosen) {
  const large = box.width >= frame.width * small || box.height >= frame.height * small
  if ((chosen ?? (large ? 'area' : 'point')) === 'area') return { mode: 'area', crop: box }
  const width = Math.min(frame.width, Math.max(box.width * 1.5, frame.height * 3))
  const height = Math.min(
    frame.height,
    Math.max(
      box.height * 1.5,
      Math.min(Math.max(box.height * 3, frame.height * 0.45), width * 1.5),
    ),
  )
  const place = (start, length, size, from, total) =>
    Math.min(from + total - size, Math.max(from, start + length / 2 - size / 2))
  return {
    mode: 'point',
    crop: {
      x: place(box.x, box.width, width, frame.x, frame.width),
      y: place(box.y, box.height, height, frame.y, frame.height),
      width,
      height,
    },
  }
}

async function draw(surface, crop, limit, size) {
  const scale = Math.min(limit, size / Math.max(crop.width, crop.height))
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.round(crop.width * scale))
  canvas.height = Math.max(1, Math.round(crop.height * scale))
  await surface.draw(canvas, crop, scale)
  return { canvas, scale }
}

// The line stays outside the box and never covers what is pointed at.
function mark(canvas, x, y, width, height) {
  const g = canvas.getContext('2d')
  const unit = Math.max(2, Math.max(canvas.width, canvas.height) / 500)
  g.resetTransform()
  g.fillStyle = 'rgba(15,23,42,0.2)'
  g.beginPath()
  g.rect(0, 0, canvas.width, canvas.height)
  g.rect(x - unit * 2, y - unit * 2, width + unit * 4, height + unit * 4)
  g.fill('evenodd')
  for (const [stroke, line] of [
    ['white', unit * 4],
    [color, unit * 2],
  ]) {
    g.strokeStyle = stroke
    g.lineWidth = line
    g.lineJoin = 'round'
    g.strokeRect(x - unit * 3, y - unit * 3, width + unit * 6, height + unit * 6)
  }
}

async function encode(canvas) {
  const as = (type, quality) => new Promise((done) => canvas.toBlob(done, type, quality))
  let blob = await as('image/png')
  if (blob?.size > 3e6) blob = await as('image/jpeg', 0.92) // Usually a photo.
  if (!blob) throw new Error('无法生成图片')
  return blob
}

async function capture(surface, box, chosen) {
  const { mode, crop } = plan(box, surface.frame, chosen)
  const { canvas, scale } = await draw(surface, crop, surface.limit, longest)
  if (mode === 'area')
    return { images: [await encode(canvas)], note: 'The picture is the area the user selected.' }
  const width = box.width * scale,
    height = box.height * scale
  mark(canvas, (box.x - crop.x) * scale, (box.y - crop.y) * scale, width, height)
  const images = [await encode(canvas)]
  let note =
    'The outlined area is what the user is pointing at; the dimmed surroundings are context.'
  // Too small, or drawn well below the source's own resolution.
  if (Math.max(width, height) < 200 || scale < surface.native / 2) {
    const closer = await draw(surface, box, surface.limit * 2, longest)
    images.push(await encode(closer.canvas))
    note += ' The second picture enlarges that area.'
  }
  return { images, note }
}

const style = `
:host { all: initial; position: fixed; overflow: hidden; pointer-events: none; z-index: 2147483646; touch-action: none; user-select: none; -webkit-user-select: none }
[hidden] { display: none !important }
div { position: absolute; box-sizing: border-box }
#context { border: 1.5px dashed #64748b }
#outline { box-sizing: content-box; margin: -3px; padding: 1px; border: 2px solid ${color}; border-radius: 3px; box-shadow: 0 0 0 1px #fff }
#label { padding: 0 7px; border-radius: 6px; background: ${color}; color: #fff; font: 600 12px/22px system-ui; white-space: nowrap }
#body, .grip { pointer-events: auto; touch-action: none }
#body { cursor: move }
.grip { display: grid; place-items: center; transform: translate(-50%, -50%) }
.grip::after { content: ''; width: 12px; height: 12px; box-sizing: border-box; border: 2px solid ${color}; border-radius: 50%; background: #fff }
.grip:is([data-edge=n], [data-edge=s])::after { width: 20px; height: 6px; border-radius: 3px }
.grip:is([data-edge=e], [data-edge=w])::after { width: 6px; height: 20px; border-radius: 3px }
[data-edge=n], [data-edge=s] { cursor: ns-resize }
[data-edge=e], [data-edge=w] { cursor: ew-resize }
[data-edge=nw], [data-edge=se] { cursor: nwse-resize }
[data-edge=ne], [data-edge=sw] { cursor: nesw-resize }
#bar { pointer-events: auto; display: flex; gap: 4px; padding: 4px; border: 1px solid var(--line, #ccd3dc); border-radius: 12px; background: var(--surface, #fff); box-shadow: 0 3px 14px #0003 }
button { all: unset; box-sizing: border-box; padding: 0 10px; border-radius: 8px; color: var(--ink, #334155); font: 13px/32px system-ui; text-align: center; white-space: nowrap; cursor: pointer }
button:hover { background: var(--bg, #f1f5f9) }
button:focus-visible { outline: 2px solid var(--brand, #2563eb); outline-offset: 1px }
button[aria-pressed=true] { background: var(--brand-soft, #dbeafe); color: var(--brand-strong, #1d4ed8) }
#ask { background: var(--brand, #2563eb); color: #fff }
@media (pointer: coarse) { button { line-height: 40px } }
`
const markup = `<div id="context"></div><div id="outline"></div><div id="body"></div>
${['n', 's', 'e', 'w', 'nw', 'ne', 'sw', 'se'].map((edge) => `<div class="grip" data-edge="${edge}"></div>`).join('')}
<div id="label"></div>
<div id="bar" role="toolbar" aria-label="框选">
<button id="point">指这里</button><button id="area">看这块</button><button id="ask">提问</button><button id="cancel" aria-label="取消">✕</button>
</div>`

// area: the element that receives the drag.
// surfaceAt(event): what is under the pointer, or nothing. Lengths are in the
// surface's own units:
//   width, height   its full size
//   frame           the part { x, y, width, height } a box is compared with
//   limit           largest useful scale, in pixels per unit
//   native          its own resolution in pixels per unit, if it has one
//   rect()          where the full surface is on screen now
//   draw(canvas, crop, scale)   paint that part; may be async
// The person can adjust the box and switch what it means before asking.
// done({ surface, box, capture }): capture() resolves to { images, note }.
// changed(active): the tool was switched on or off.
export function createRegion({ area, surfaceAt, done, changed }) {
  let active = false,
    picked, // { surface, box, chosen }: chosen is set once the person switches.
    drag, // { id, from, edge, start, before }: edge '' moves, undefined draws.
    placed,
    frame
  const layer = document.createElement('div')
  const root = layer.attachShadow({ mode: 'open' })
  root.innerHTML = `<style>${style}</style>${markup}`
  const el = (id) => root.getElementById(id)
  const grips = [...root.querySelectorAll('.grip')]

  // The surface's visible part, in screen pixels.
  function bounds(surface) {
    const page = surface.rect(),
      view = area.getBoundingClientRect()
    return {
      page,
      view,
      scale: page.width / surface.width,
      left: Math.max(page.left, view.left),
      top: Math.max(page.top, view.top),
      right: Math.min(page.right, view.right),
      bottom: Math.min(page.bottom, view.bottom),
    }
  }
  const clamp = (value, low, high) => Math.max(low, Math.min(high, value))
  function point(e, surface) {
    const b = bounds(surface)
    return {
      x: (clamp(e.clientX, b.left, b.right) - b.page.left) / b.scale,
      y: (clamp(e.clientY, b.top, b.bottom) - b.page.top) / b.scale,
    }
  }

  function show() {
    const { surface, box, chosen } = picked
    const { page, view, scale } = bounds(surface)
    const { mode, crop } = plan(box, surface.frame, chosen)
    const px = (r) => ({
      left: page.left - view.left + r.x * scale,
      top: page.top - view.top + r.y * scale,
      width: r.width * scale,
      height: r.height * scale,
    })
    const put = (node, r) => {
      for (const key in r) node.style[key] = r[key] + 'px'
    }
    put(layer, { left: view.left, top: view.top, width: view.width, height: view.height })
    const at = px(box)
    put(el('outline'), at)
    put(el('body'), at)
    put(el('context'), px(crop))
    el('context').hidden = mode === 'area'

    const settled = !drag
    el('body').hidden = drag?.edge === undefined && !settled
    const coarse = matchMedia('(pointer: coarse)').matches
    const tight = Math.min(at.width, at.height) < 64
    const size = coarse ? 44 : 20
    // Around a small box the corners sit outside, clear of what it holds.
    const out = tight ? size / 2 - 4 : 0
    for (const grip of grips) {
      const { edge } = grip.dataset
      const corner = edge.length === 2
      grip.hidden = el('body').hidden || (tight && !corner)
      const along = (low, high, start, length, room) => {
        const value = edge.includes(low)
          ? start - out
          : edge.includes(high)
            ? start + length + out
            : start + length / 2
        return clamp(value, 8, room - 8)
      }
      const thick = coarse ? 28 : 14
      put(grip, {
        left: along('w', 'e', at.left, at.width, view.width),
        top: along('n', 's', at.top, at.height, view.height),
        width: corner ? size : 'ns'.includes(edge) ? Math.max(20, at.width - size) : thick,
        height: corner ? size : 'ew'.includes(edge) ? Math.max(20, at.height - size) : thick,
      })
    }

    const label = el('label')
    label.hidden = settled
    label.textContent = mode === 'point' ? '指这里' : '看这块'
    put(label, {
      left: clamp(at.left - 3, 0, view.width - 52),
      top: at.top >= 28 ? at.top - 28 : at.top + at.height + 6,
    })
    const bar = el('bar')
    bar.hidden = !settled
    el('point').ariaPressed = String(mode === 'point')
    el('area').ariaPressed = String(mode === 'area')
    if (!layer.isConnected) document.body.append(layer)
    if (settled) {
      const gap = 12 + (tight ? out : 0),
        below = at.top + at.height + gap,
        above = at.top - gap - bar.offsetHeight,
        last = view.height - bar.offsetHeight - 8
      put(bar, {
        left: clamp(
          at.left + at.width / 2 - bar.offsetWidth / 2,
          8,
          view.width - bar.offsetWidth - 8,
        ),
        top: below <= last ? below : above >= 8 ? above : last,
      })
    }
  }
  // Paging, zooming with the buttons or a resized panel can still move the page.
  function follow() {
    frame = requestAnimationFrame(follow)
    const { page, view } = bounds(picked.surface)
    if (!view.width || !view.height) return // The panel is hidden for now.
    if (!page.width) return drop() // Replaced by a new version of the file.
    const now = [
      page.left,
      page.top,
      page.width,
      view.left,
      view.top,
      view.width,
      view.height,
    ].join()
    if (now !== placed) show()
    placed = now
  }
  function drop() {
    picked = drag = placed = undefined
    cancelAnimationFrame(frame)
    layer.remove()
  }
  function toggle(on = !active) {
    if (on === active) return
    active = on
    drop()
    changed(on)
  }

  function begin(e, surface, edge) {
    e.preventDefault()
    e.currentTarget.setPointerCapture(e.pointerId)
    drag = {
      id: e.pointerId,
      surface,
      edge,
      from: point(e, surface),
      start: picked?.box,
      before: picked,
    }
  }
  function move(e) {
    if (drag?.id !== e.pointerId) return
    const { from, surface, edge, start } = drag,
      to = point(e, surface)
    if (edge === undefined) {
      const box = {
        x: Math.min(from.x, to.x),
        y: Math.min(from.y, to.y),
        width: Math.abs(from.x - to.x),
        height: Math.abs(from.y - to.y),
      }
      picked = { surface, box }
    } else {
      const b = bounds(surface),
        least = 8 / b.scale
      const adjust = (low, high, position, length, delta, first, last) => {
        let a = position,
          z = position + length
        if (!edge) {
          delta = clamp(delta, Math.min(0, first - a), Math.max(0, last - z))
          a += delta
          z += delta
        }
        if (edge.includes(low)) a = clamp(a + delta, Math.min(a, first), z - least)
        if (edge.includes(high)) z = clamp(z + delta, a + least, Math.max(z, last))
        return [a, z - a]
      }
      const [x, width] = adjust(
        'w',
        'e',
        start.x,
        start.width,
        to.x - from.x,
        (b.left - b.page.left) / b.scale,
        (b.right - b.page.left) / b.scale,
      )
      const [y, height] = adjust(
        'n',
        's',
        start.y,
        start.height,
        to.y - from.y,
        (b.top - b.page.top) / b.scale,
        (b.bottom - b.page.top) / b.scale,
      )
      picked = { ...picked, box: { x, y, width, height } }
    }
    show()
  }
  function end(e) {
    if (drag?.id !== e.pointerId) return
    const { surface, edge, before } = drag,
      { scale } = bounds(surface)
    drag = undefined
    // A click or a slip is not a selection; an interrupted gesture changes nothing.
    const slip =
      edge === undefined &&
      (!picked || picked.box.width * scale < 8 || picked.box.height * scale < 8)
    if (slip || e.type !== 'pointerup') picked = before
    if (!picked) return drop()
    show()
    cancelAnimationFrame(frame)
    follow()
    el('ask').focus({ preventScroll: true }) // Enter asks.
  }

  area.addEventListener('pointerdown', (e) => {
    if (!active || drag || !e.isPrimary || e.button !== 0) return
    const surface = surfaceAt(e)
    if (surface) begin(e, surface)
  })
  for (const node of [el('body'), ...grips])
    node.addEventListener('pointerdown', (e) => {
      if (drag || !e.isPrimary || e.button !== 0) return
      begin(e, picked.surface, node.dataset.edge ?? '')
    })
  for (const node of [area, el('body'), ...grips]) {
    node.addEventListener('pointermove', move)
    node.addEventListener('pointerup', end)
    node.addEventListener('lostpointercapture', end)
    // Otherwise a quick stroke counts as a fling, and the next tap only stops it.
    node.addEventListener('touchstart', (e) => active && e.preventDefault(), { passive: false })
  }
  // The view stays still from the first stroke until the box is asked or dropped.
  for (const node of [area, layer])
    node.addEventListener(
      'wheel',
      (e) => {
        if (!picked) return
        e.preventDefault()
        e.stopImmediatePropagation()
      },
      { capture: true, passive: false },
    )
  for (const mode of ['point', 'area'])
    el(mode).onclick = () => {
      picked.chosen = mode
      show()
    }
  el('cancel').onclick = () => toggle(false)
  el('ask').onclick = () => {
    const { surface, box, chosen } = picked
    toggle(false)
    done({ surface, box, capture: () => capture(surface, box, chosen) })
  }
  addEventListener('keydown', (e) => e.key === 'Escape' && toggle(false))
  return {
    toggle,
    get active() {
      return active
    },
  }
}
