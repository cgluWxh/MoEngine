import { createClient } from '/_moe/client.mjs'
import { createRegion } from '/_moe/region.mjs'
import { getDocument, GlobalWorkerOptions, TextLayer } from './vendor/pdf.min.mjs'
import { createSearch } from './search.js'
import { createThumbs } from './thumbs.js'
import { createZoom } from './zoom.js'

const vendor = new URL('./vendor/', import.meta.url).href
GlobalWorkerOptions.workerSrc = vendor + 'pdf.worker.min.mjs'

const moe = createClient()
const file = moe.document
const el = (id) => document.getElementById(id)
const scroll = el('scroll')

// ---- Reading position, for this browser tab only ----
const positionKey = 'moe.reading:' + file?.path
let memory = { page: 1, offset: 0, zoom: 1 }
try {
  const saved = JSON.parse(sessionStorage.getItem(positionKey))
  if (saved && Object.keys(memory).every((key) => Number.isFinite(saved[key]))) memory = saved
} catch {}
let saveTimer
function remember() {
  clearTimeout(saveTimer)
  if (!reader.pdf || !scroll.clientHeight) return
  try {
    sessionStorage.setItem(
      positionKey,
      JSON.stringify({ page: reader.page, offset: at.offset, zoom: zoom.value }),
    )
  } catch {}
}

// ---- Pages ----
const reader = {
  pdf: undefined,
  page: Math.max(1, Math.floor(memory.page)),
  scroll,
  sheets: [],
  jump,
}
const zoom = createZoom(scroll, Math.max(0.5, Math.min(4, memory.zoom)), layout)
const search = createSearch(reader)
const thumbs = createThumbs(reader)
// target: the page a jump is holding in place while sizes settle.
// offset: how far the current page is scrolled, as a fraction of its height.
const at = { size: 0, target: 0, scrollTop: 0, offset: memory.offset }
let width = 0, // of the viewport
  size = 0, // displayed page width
  renderSize = 0, // page width the bitmaps are drawn for
  settleTimer,
  visible = [1, 1]
const drawn = new Map() // page number -> { key, stop }

// Page changes made by the person are announced; workbench requests are not.
function indicate(n, local) {
  if (n === reader.page) return
  if (local) announce(n)
  reader.page = n
  controls()
  thumbs.turned()
}
function align(n) {
  const sheet = reader.sheets[n - 1]
  scroll.scrollTop = sheet.offsetTop - 8 + at.offset * sheet.offsetHeight
  at.scrollTop = scroll.scrollTop
}
function jump(n, local = true, offset = 0) {
  if (!reader.pdf || !Number.isInteger(n) || n < 1 || n > reader.pdf.numPages) return
  indicate(n, local)
  at.target = n
  at.offset = offset
  if (scroll.clientHeight) align(n)
  else at.size = 0
  show(n - 1, n + 1)
}
function controls() {
  const total = reader.pdf?.numPages ?? 0
  if (document.activeElement !== el('page')) el('page').value = reader.page
  el('page').disabled = !total
  el('total').textContent = total || '–'
  el('previous').disabled = reader.page <= 1
  el('next').disabled = reader.page >= total
  el('zoom').textContent = Math.round(zoom.value * 100) + '%'
  el('smaller').disabled = zoom.value <= 0.5
  el('larger').disabled = zoom.value >= 4
}
function layout() {
  controls()
  if (!reader.pdf || !width) return
  size = Math.floor(Math.max(1, width - 24) * zoom.value)
  renderSize ||= size
  scroll.style.setProperty('--sheet-width', size + 'px')
  scroll.style.setProperty('--preview-zoom', size / renderSize)
  if (zoom.restore()) at.target = 0
  else if (at.size !== size) jump(reader.page, false, at.offset)
  at.size = size
  measure()
  // Stretch the current bitmaps while zooming, then redraw once.
  clearTimeout(settleTimer)
  settleTimer = setTimeout(() => {
    renderSize = size
    scroll.style.setProperty('--preview-zoom', 1)
    show(...visible)
  }, 100)
  clearTimeout(saveTimer)
  saveTimer = setTimeout(remember, 300)
}
// Measure only placeholders. Rendering and text extraction stay in the visible workset.
function measure() {
  if (!scroll.clientHeight || !reader.sheets.length) return
  const { sheets } = reader
  const top = scroll.scrollTop,
    bottom = top + scroll.clientHeight
  let lo = 0,
    hi = sheets.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (sheets[mid].offsetTop + sheets[mid].offsetHeight < top) lo = mid + 1
    else hi = mid
  }
  let best = lo,
    amount = -1,
    last = lo
  for (let i = lo; i < sheets.length; i++) {
    const y = sheets[i].offsetTop
    if (y >= bottom) break
    const overlap = Math.min(y + sheets[i].offsetHeight, bottom) - Math.max(top, y)
    if (overlap > amount || (overlap === amount && i + 1 === reader.page)) {
      best = i
      amount = overlap
    }
    last = i
  }
  if (Math.abs(top - at.scrollTop) > 1) at.target = 0
  if (!at.target) {
    indicate(best + 1, true)
    at.offset = (top + 8 - sheets[best].offsetTop) / Math.max(1, sheets[best].offsetHeight)
  }
  show(lo, last + 2)
}
// Draw this range of pages and release the rest.
function show(first, last) {
  if (!width) return
  visible = [Math.max(1, first), Math.min(reader.sheets.length, last)]
  for (const [n, page] of drawn)
    if (n < visible[0] || n > visible[1]) {
      page.stop()
      drawn.delete(n)
      reader.sheets[n - 1]?.replaceChildren()
    }
  for (let n = visible[0]; n <= visible[1]; n++) {
    if (drawn.get(n)?.key === renderSize) continue
    drawn.get(n)?.stop()
    drawn.set(n, { key: renderSize, stop: draw(n, renderSize) })
  }
}
function draw(n, width) {
  const { pdf } = reader,
    sheet = reader.sheets[n - 1]
  let stopped = false,
    task,
    layer
  async function run() {
    const page = await pdf.getPage(n)
    if (stopped) return
    const base = page.getViewport({ scale: 1 }),
      viewport = page.getViewport({ scale: width / base.width })
    const ratio = Math.min(devicePixelRatio, 2, Math.sqrt(8000000 / (width * viewport.height)))
    sheet.style.aspectRatio = `${base.width} / ${base.height}`
    if (at.target && scroll.clientHeight) align(at.target)
    measure()
    if (stopped) return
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
    if (stopped) return
    layer = new TextLayer({ container: text, viewport, textContentSource: content })
    await layer.render()
    if (stopped) return
    // Keep the previous bitmap visible until its replacement is ready.
    sheet.replaceChildren(canvas, text)
    fitText(sheet, layer, content, (sheet.clientWidth || width) / base.width)
    search.drawn(n)
  }
  run().catch((error) => {
    if (!stopped) sheet.textContent = error.message
  })
  return () => {
    stopped = true
    task?.cancel()
    layer?.cancel()
  }
}
// The PDF.js canvas font measurement can differ from the browser's actual
// fallback font. Measure all runs before writing to avoid forced reflows.
function fitText(sheet, layer, content, scale) {
  const fixes = []
  let index = 0
  for (const item of content.items) {
    if (item.str === undefined) continue
    const span = layer.textDivs[index++]
    if (!span || !item.str || span.style.getPropertyValue('--rotate')) continue
    const expected = item.width * scale
    const actual = span.getBoundingClientRect().width
    if (expected > 0 && actual > 0 && Math.abs(actual - expected) > 0.5) {
      const current = Number(span.style.getPropertyValue('--scale-x')) || 1
      fixes.push([span, (current * expected) / actual])
    }
  }
  for (const [span, value] of fixes) span.style.setProperty('--scale-x', String(value))
}

// ---- Opening, and reopening after the file changes ----
let task,
  tag,
  loading = false,
  again = false
async function load() {
  if (loading) {
    again = true
    return
  }
  loading = true
  let pending
  try {
    const response = await fetch(file.url, {
      cache: 'no-store',
      headers: { Range: 'bytes=0-0', ...(tag ? { 'If-None-Match': tag } : {}) },
    })
    if (response.status !== 304) {
      if (!response.ok) throw new Error('PDF 文件暂时不可用')
      const next = response.headers.get('ETag') || ''
      if (!next || next !== tag) {
        // Pin PDF.js range reads to the checked version, including during rebuilds.
        pending = getDocument({
          url: file.url,
          httpHeaders: next ? { 'If-Match': next } : {},
          isEvalSupported: false,
          enableXfa: false,
          useWasm: false,
          cMapUrl: vendor + 'cmaps/',
          cMapPacked: true,
          standardFontDataUrl: vendor + 'standard_fonts/',
        })
        const pdf = await pending.promise
        const old = task
        task = pending
        pending = undefined
        tag = next
        open(pdf)
        void old?.destroy()
      }
    }
    el('message').textContent = ''
  } catch (error) {
    void pending?.destroy()
    const reason = error.name === 'PasswordException' ? '暂不支持加密 PDF' : error.message
    el('message').textContent = reader.pdf
      ? 'PDF 更新失败，暂时显示上一版。文件再次变化时会重试。'
      : reason
  } finally {
    loading = false
    if (again) {
      again = false
      void load()
    }
  }
}
function open(pdf) {
  const replaced = !!reader.pdf
  reader.pdf = pdf
  // Sheets keep their old bitmaps until the new pages are drawn.
  for (const page of drawn.values()) page.stop()
  drawn.clear()
  while (reader.sheets.length > pdf.numPages) reader.sheets.pop().remove()
  const added = document.createDocumentFragment()
  while (reader.sheets.length < pdf.numPages) {
    const sheet = document.createElement('div')
    sheet.className = 'pdf-sheet'
    sheet.dataset.page = reader.sheets.push(sheet)
    added.append(sheet)
  }
  scroll.append(added)
  reader.page = Math.min(reader.page, pdf.numPages)
  search.open(pdf)
  thumbs.reopen()
  at.size = 0
  layout()
  if (!replaced) share()
  else if (shared) shared.reloads = (shared.reloads ?? 0) + 1
}

// ---- Working with the assistant ----
let shared,
  wanted = {},
  turns = 0
function announce(n) {
  turns++
  if (shared) shared.page = n // Compared with the page still current.
  wanted = {}
}
function share() {
  shared = moe.sharedState(
    {
      get page() {
        return reader.page
      },
      set page(value) {
        wanted.page = value
      },
      get totalPages() {
        return reader.pdf.numPages
      },
      get find() {
        return undefined
      },
      set find(value) {
        wanted.find = value
      },
    },
    locate,
    {
      writable: ['page', 'find'],
      description:
        'Go to {"page":N} (file order, from 1) or {"find":"short phrase"} (onward from the current page, then wraps). Read the source PDF for contents.',
    },
  )
}
async function locate() {
  const { page, find } = wanted
  wanted = {}
  const total = reader.pdf.numPages
  if (typeof find === 'string' && page === undefined) {
    const turn = turns,
      deadline = performance.now() + 3500
    return search.find(find, () => {
      if (turn !== turns) throw new Error('用户已翻页，搜索已取消')
      if (performance.now() > deadline) throw new Error('搜索超时，未跳转')
    })
  }
  if (find !== undefined || !Number.isInteger(page) || page < 1 || page > total)
    throw new Error(`请指定 page（1–${total}）或 find 短语`)
  search.clear()
  jump(page, false)
}
// Typing a reply moves the focus out of this page, and a finished quote clears
// the selection. Keep showing what was quoted until the next click here.
function hold(range) {
  if (!globalThis.Highlight) return
  if (range) CSS.highlights.set('quoted', new Highlight(range.cloneRange()))
  else CSS.highlights.delete('quoted')
  scroll.toggleAttribute('data-quoted', !!range)
}
addEventListener('pointerdown', () => hold(), true)
// Quotes carry the page they came from.
moe.chat.selection('.pdf-scroll', (range, text) => {
  const page = (node) =>
    Number(
      (node instanceof Element ? node : node.parentElement)?.closest('.pdf-sheet')?.dataset.page,
    )
  const first = page(range.startContainer),
    last = page(range.endContainer) || first
  hold(range)
  return { text, location: `第 ${first}${last > first ? '–' + last : ''} 页` }
})
// A boxed part of a page goes to the composer as a picture. Nothing is sent
// until the person confirms there.
const region = createRegion({
  area: scroll,
  surfaceAt(e) {
    const sheet = e.target.closest('.pdf-sheet')
    if (!sheet) return
    const { width: w, height: h } = sheet.getBoundingClientRect()
    const width = 1000, // Any unit works: the page is drawn again from the PDF.
      height = (width * h) / w
    const n = Number(sheet.dataset.page),
      pdf = reader.pdf
    return {
      page: n,
      width,
      height,
      frame: { x: 0, y: 0, width, height },
      limit: 3.6,
      native: 0,
      rect: () => sheet.getBoundingClientRect(),
      // Small print stays sharp at any zoom.
      async draw(canvas, crop, scale) {
        const page = await pdf.getPage(n)
        const viewport = page.getViewport({
          scale: (scale * width) / page.getViewport({ scale: 1 }).width,
          offsetX: -crop.x * scale,
          offsetY: -crop.y * scale,
        })
        await page.render({ canvas, viewport }).promise
      },
    }
  },
  async done({ surface, box, capture }) {
    const { page, width, height } = surface
    const percent = (value) => Math.round(value * 100) + '%'
    try {
      const { images, note } = await capture()
      const { status } = await moe.chat.compose({
        context: `${file.path}，第 ${page} 页，框选区域：左 ${percent(box.x / width)}，上 ${percent(box.y / height)}，宽 ${percent(box.width / width)}，高 ${percent(box.height / height)}\n${note}`,
        images,
        target: 'current',
        title: `第 ${page} 页`,
      })
      el('message').textContent = status === 'busy' ? '请先处理已打开的提问窗口，再重新框选' : ''
    } catch (error) {
      el('message').textContent = error.message
    }
  },
  changed(on) {
    scroll.classList.toggle('pdf-picking', on)
    el('region').ariaPressed = String(on)
    if (on) getSelection()?.removeAllRanges()
    if (on && el('hand').ariaPressed === 'true') el('hand').click()
  },
})

// ---- Controls ----
el('previous').onclick = () => jump(reader.page - 1)
el('next').onclick = () => jump(reader.page + 1)
el('smaller').onclick = () => zoom.set(zoom.value - 0.25)
el('larger').onclick = () => zoom.set(zoom.value + 0.25)
el('fit').onclick = () => zoom.set(1)
el('region').onclick = () => reader.pdf && region.toggle()
el('hand').onclick = () => {
  if (el('hand').ariaPressed !== 'true') region.toggle(false)
  getSelection()?.removeAllRanges()
  el('hand').ariaPressed = String(zoom.toggleHand())
}
el('page').onfocus = () => el('page').select()
el('page').onkeydown = (e) => {
  if (e.key === 'Escape') el('page').value = reader.page
  if (e.key === 'Enter' || e.key === 'Escape') el('page').blur()
}
el('page').onblur = () => {
  const n = Number(el('page').value)
  if (n !== reader.page) jump(n)
  controls()
}
scroll.addEventListener('scroll', () => {
  measure()
  clearTimeout(saveTimer)
  saveTimer = setTimeout(remember, 300)
})
addEventListener('pagehide', remember)
document.addEventListener('visibilitychange', remember)
// layout() can toggle scrollbars and so resize the viewport again. Doing it in
// the next frame keeps that out of the observer's own delivery.
let resizeFrame
new ResizeObserver(() => {
  cancelAnimationFrame(resizeFrame)
  resizeFrame = requestAnimationFrame(() => {
    if (!scroll.clientWidth || scroll.clientWidth === width) return
    width = scroll.clientWidth
    layout()
  })
}).observe(scroll)

controls()
if (file) {
  void load()
  file.watch(load)
} else el('message').textContent = '请从资源库选择 PDF 打开。'
