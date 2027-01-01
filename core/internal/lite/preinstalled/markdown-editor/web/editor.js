import { createClient } from '/_moe/client.mjs'
import { extend, featureConfigs, features } from './extensions.js'
import { restoreDelimiters, toDollars } from './math.js'
import * as position from './position.js'

const { Crepe } = Milkdown
const { editorViewCtx } = Milkdown.core
const { replaceAll } = Milkdown.utils
const moe = createClient()
const file = moe.document
const el = (id) => document.getElementById(id)
const scroller = el('scroll')
const key = 'moe.reading:' + file?.path

let crepe, view, saved, source, version, shared, request
let blocks,
  draws = 0
let bom = '',
  newline = '\n',
  mixed = false
let editing = false,
  dirty = false,
  writing = false,
  conflict = false,
  again = false
let release = () => {}

if (file) {
  document.title = file.name
  void check()
  const unwatch = file.watch(({ type }) => {
    if (type === 'watch-error') el('warning').textContent = '自动刷新不可用，请手动重新读取文件。'
    void check()
  })
  addEventListener('pagehide', (event) => {
    if (!event.persisted) unwatch()
  })
} else {
  el('loading').hidden = true
  el('error').textContent = '请从资源库选择 Markdown 文件打开。'
}

// Reading the file. An open edit is never replaced.
async function check(force = false) {
  if (!force && (conflict || document.hidden || !scroller.clientHeight)) return
  if (writing || (request && !force)) {
    again = true
    return
  }
  if (force && dirty && !confirm('放弃本地修改，重新读取磁盘文件？')) return
  request?.abort()
  const current = (request = new AbortController())
  try {
    const next = await file.readText({
      ifNoneMatch: force ? undefined : version,
      signal: current.signal,
    })
    if (current.signal.aborted) return
    if (next && dirty && !force) conflict = true
    else if (next) {
      await load(next.text)
      version = next.version
      conflict = false
    }
    if (!conflict) el('error').textContent = ''
  } catch (error) {
    if (!current.signal.aborted) el('error').textContent = error.message
  } finally {
    if (request === current) request = undefined
    update()
    drain()
  }
}
function drain() {
  if (!again || writing || request) return
  again = false
  void check()
}

async function load(raw) {
  bom = raw.startsWith('\uFEFF') ? '\uFEFF' : ''
  newline = raw.includes('\r\n') ? '\r\n' : '\n'
  mixed = /\r(?!\n)/.test(raw) || (newline === '\r\n' && /(^|[^\r])\n/.test(raw))
  source = raw.slice(bom.length).replace(/\r\n?/g, '\n')
  const text = toDollars(source)
  if (crepe) {
    const place = position.capture(scroller)
    release()
    crepe.editor.action(replaceAll(text, true))
    saved = view.state.doc
    release = position.restore(scroller, place)
  } else {
    await create(text)
    release = position.restore(scroller, position.load(key))
    share()
  }
}

async function create(text) {
  crepe = new Crepe({
    root: el('document'),
    defaultValue: text,
    // Blocks nobody touched keep their exact Markdown.
    preserveSource: true,
    features,
    featureConfigs: {
      ...featureConfigs,
      [Crepe.Feature.ImageBlock]: {
        proxyDomURL: (src) => file.resolve(src),
        ...featureConfigs[Crepe.Feature.ImageBlock],
      },
    },
  })
  extend(crepe.editor)
  crepe.setReadonly(true)
  await crepe.create()
  el('loading').hidden = true
  view = crepe.editor.ctx.get(editorViewCtx)
  blocks = view.props.nodeViews
  saved = view.state.doc
  // Crepe's own listener is debounced; Ctrl+S can follow the last key at once.
  view.setProps({
    dispatchTransaction(tr) {
      const before = view.state.doc
      view.updateState(view.state.apply(tr))
      if (editing && before !== view.state.doc) update()
    },
  })
  fitTables()
  fitImages()
}

function update() {
  const changed = !!view && editing && !view.state.doc.eq(saved)
  if (changed !== dirty) {
    moe.lifecycle.setDirty(changed)
    // Before the getter reports it. Further typing announces nothing.
    if (shared) shared.dirty = changed
  }
  dirty = changed
  el('mode').disabled = !view || writing || (mixed && !editing)
  el('mode').textContent = editing ? '退出编辑' : '编辑'
  el('save').hidden = !editing
  el('save').disabled = !dirty || writing || conflict
  el('save').textContent = writing ? '保存中…' : dirty ? '保存 *' : '已同步'
  el('reload').hidden = !conflict
  if (conflict) el('error').textContent = '磁盘上的文档已改变。请先复制需要保留的修改，再重新读取。'
  if (mixed) el('warning').textContent = '换行格式混合，仅供查看。'
}

el('mode').onclick = () => {
  if (dirty && !confirm('放弃尚未保存的文件修改？')) return
  release()
  const place = position.capture(scroller)
  if (dirty) {
    crepe.editor.action(replaceAll(toDollars(source), true))
    saved = view.state.doc
  }
  editing = !editing
  crepe.setReadonly(!editing)
  redraw()
  el('document').toggleAttribute('data-reading', !editing)
  if (!editing) conflict = false
  el('error').textContent = ''
  update()
  release = position.restore(scroller, place)
  if (!editing) void check()
}
// List markers, code blocks and images note whether they are editable only when
// drawn. A changed nodeViews table makes ProseMirror draw them all again.
function redraw() {
  view.setProps({ nodeViews: { ...blocks, [`redraw${++draws}`]: () => null } })
}
el('reload').onclick = () => check(true)
el('save').onclick = save

async function save() {
  if (!dirty || writing || conflict) return
  request?.abort()
  writing = true
  el('error').textContent = ''
  update()
  const doc = view.state.doc,
    at = section(true)
  try {
    const text = restoreDelimiters(crepe.getMarkdown(), source)
    const result = await file.writeText(bom + text.replaceAll('\n', newline), { ifMatch: version })
    version = result.version
    source = text
    saved = doc
    if (shared) {
      shared.saveCount++
      shared.lastSave = { section: at }
    }
  } catch (error) {
    if (error.status === 412) conflict = true
    else el('error').textContent = error.message
  } finally {
    writing = false
    update()
    drain()
  }
}
addEventListener(
  'keydown',
  (event) => {
    if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 's') return
    if (!editing || event.isComposing) return
    event.preventDefault()
    void save()
  },
  true,
)
addEventListener('beforeunload', (event) => {
  if (dirty) event.preventDefault()
})

// The heading path at the top of the view, or at the cursor.
let indexed
const headings = []
function section(cursor = false) {
  const { doc, selection } = view.state
  if (indexed !== doc) {
    headings.length = 0
    const path = []
    doc.descendants((node, pos) => {
      if (node.type.name === 'heading') {
        path.length = Number(node.attrs.level) - 1
        path.push(node.textContent.trim())
        headings.push({ pos, path: path.filter(Boolean) })
      }
      return !node.isTextblock
    })
    indexed = doc
  }
  const limit = scroller.getBoundingClientRect().top + Math.min(90, scroller.clientHeight * 0.2)
  let low = 0,
    high = headings.length
  while (low < high) {
    const mid = (low + high) >>> 1,
      { pos } = headings[mid]
    if (cursor ? pos <= selection.head : view.coordsAtPos(pos + 1).top <= limit) low = mid + 1
    else high = mid
  }
  return headings[low - 1]?.path ?? []
}

function share() {
  let latest = [],
    wanted,
    baseline,
    timer
  const visible = () => {
    // Keep the last answer while the page is hidden.
    if (scroller.clientHeight) latest = section()
    return latest
  }
  shared = moe.sharedState(
    {
      get section() {
        return visible()
      },
      set section(value) {
        baseline = JSON.stringify(value)
      },
      saveCount: 0,
      get dirty() {
        return dirty
      },
      set dirty(_) {}, // Assigned only to announce a change.
      get find() {
        return undefined
      },
      set find(value) {
        wanted = value
      },
    },
    locate,
    {
      writable: ['find'],
      description:
        'Go to {"find":"heading or phrase"} (first match). section: headings at the top of the view. dirty: unsaved edits. lastSave.section: cursor at save, not what changed.',
    },
  )
  // Async, so a rejected request is reported to the assistant, not to the user.
  async function locate() {
    const find = wanted
    wanted = undefined
    if (typeof find !== 'string' || !find.trim())
      throw new Error('Expected {"find":"heading or phrase"}')
    reveal(find.trim().replace(/\s+/g, ' '))
    baseline = JSON.stringify(visible())
  }
  if (wanted !== undefined)
    locate().catch((error) => {
      el('error').textContent = error.message
    })
  baseline = JSON.stringify(visible())
  // Announce new context only after scrolling settles in another section.
  scroller.addEventListener('scroll', () => {
    clearTimeout(timer)
    timer = setTimeout(() => {
      position.save(key, position.capture(scroller))
      const now = visible()
      // A new array: section() returns the same one for the same heading, and
      // assigning what the getter already reports would not count as a change.
      if (JSON.stringify(now) !== baseline) shared.section = [...now]
    }, 220)
  })
  addEventListener('pagehide', () => {
    if (scroller.clientHeight) position.save(key, position.capture(scroller))
  })
}

let flash
function show(block) {
  release()
  const rect = block.getBoundingClientRect()
  scroller.scrollTop +=
    rect.top -
    scroller.getBoundingClientRect().top -
    Math.max(48, (scroller.clientHeight - rect.height) / 2)
  flash?.cancel()
  flash = block.animate(
    [{ backgroundColor: 'rgba(240,185,40,.42)' }, { backgroundColor: 'transparent' }],
    1900,
  )
}
function reveal(phrase) {
  let found
  view.state.doc.descendants((node, pos) => {
    if (found) return false
    if (!node.isTextblock) return true
    if (node.textContent.replace(/\s+/g, ' ').includes(phrase)) {
      const block = view.nodeDOM(pos)
      if (block instanceof HTMLElement) found = block
    }
    return false
  })
  if (!found) throw new Error('Phrase not found in the open Markdown document.')
  show(found)
}

// Quote Markdown, not the text as displayed, so formulas and tables survive.
moe.chat.selection('#document[data-reading]', (range, text) => {
  try {
    const { startContainer, startOffset, endContainer, endOffset } = range
    const block = (node) =>
      (node instanceof Element ? node : node.parentElement).closest('.milkdown-code-block')
    const first = block(startContainer),
      last = block(endContainer)
    let from, to
    const formula = first === last && first?.querySelector('.preview .katex')
    if (first !== last || formula) {
      // A code block or formula at either end is quoted whole.
      if (first) from = view.state.doc.resolve(view.posAtDOM(first, 0)).before()
      if (last) to = view.state.doc.resolve(view.posAtDOM(last, 0)).after()
    }
    from ??= view.posAtDOM(startContainer, startOffset, 1)
    to ??= view.posAtDOM(endContainer, endOffset, -1)
    if (from < to) {
      const slice = view.state.doc.slice(from, to, true)
      text = view.serializeForClipboard(slice).text.trimEnd() || text
      if (formula) text = `$$\n${text}\n$$`
    }
  } catch {
    // Some blocks do not map to text positions. Keep the browser's text.
  }
  return { text: restoreDelimiters(text, source) }
})

// Links must not replace this page.
el('document').addEventListener('click', (event) => {
  const link = event.target.closest?.('a[href]')
  if (!link || (editing && !event.ctrlKey && !event.metaKey)) return
  event.preventDefault()
  const href = link.getAttribute('href')
  if (/^(https?:|mailto:)/i.test(href)) open(href, '_blank', 'noopener')
  else if (href.startsWith('#')) {
    const slug = (text) =>
      text
        .trim()
        .toLowerCase()
        .replace(/[^\p{L}\p{N}\s_-]/gu, '')
        .replace(/\s/g, '-')
    const id = decodeURIComponent(href.slice(1))
    for (const heading of view.dom.querySelectorAll('h1,h2,h3,h4,h5,h6'))
      if (slug(heading.textContent) === slug(id)) return show(heading)
  }
})

// Give narrow tables the page width, and let wide ones scroll.
function fitTables() {
  const measure = () => {
    for (const table of view.dom.querySelectorAll('.table-wrapper > table.children')) {
      const cells = Array.from(table.rows[0]?.cells ?? [])
      table.style.setProperty(
        '--md-columns',
        cells.reduce((sum, cell) => sum + cell.colSpan, 0),
      )
    }
  }
  measure()
  let queued = 0
  new MutationObserver(() => {
    cancelAnimationFrame(queued)
    queued = requestAnimationFrame(measure)
  }).observe(view.dom, { subtree: true, childList: true, attributeFilter: ['colspan'] })
}

// Crepe sizes block images only on load, including a saved resize ratio. Run its
// handler again when the width changes.
function fitImages() {
  let width = -1,
    timer
  new ResizeObserver(([entry]) => {
    const next = entry.contentRect.width
    if (next === width) return
    width = next
    clearTimeout(timer)
    if (!next) return
    timer = setTimeout(() => {
      for (const image of view.dom.querySelectorAll('.milkdown-image-block .image-wrapper > img'))
        if (image.complete && image.naturalWidth) image.dispatchEvent(new Event('load'))
    }, 80)
  }).observe(view.dom)
}

let shown = !!scroller.clientHeight
new ResizeObserver(() => {
  const now = !!scroller.clientHeight
  if (now && !shown && file) void check()
  shown = now
}).observe(scroller)
