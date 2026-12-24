import { createClient } from '/_moe/client.mjs'
import { extensions, language } from './extensions.js'

const { Compartment, EditorState, StateEffect } = CM.state
const { EditorView, Decoration, ViewPlugin } = CM.view
const moe = createClient()
const file = moe.document
const el = (id) => document.getElementById(id)
const mark = StateEffect.define()
const flash = ViewPlugin.fromClass(
  class {
    decorations = Decoration.none
    update(update) {
      if (update.docChanged) this.decorations = Decoration.none
      for (const tr of update.transactions)
        for (const effect of tr.effects) {
          if (effect.is(mark))
            this.decorations =
              effect.value < 0
                ? Decoration.none
                : Decoration.set([Decoration.line({ class: 'cm-location' }).range(effect.value)])
        }
    }
  },
  { decorations: (plugin) => plugin.decorations },
)

if (!file) {
  el('error').textContent = '请从资源库选择文本文件打开。'
  el('reload').disabled = true
} else {
  openEditor(file)
}

function openEditor(file) {
  const wrapping = new Compartment(),
    lang = new Compartment()
  let support // Resolved after the first document is on screen.
  let view, saved, version, bom, newline, shared, request, highlight, scrollTimer
  let dirty = false,
    writing = false,
    conflict = false,
    readonly = false,
    pending = false
  let wrapped = window.innerWidth < 760
  let visible = [1, 1]
  const positionKey = 'moe.reading:' + file.path
  let position = {}
  try {
    position = JSON.parse(sessionStorage.getItem(positionKey)) || {}
  } catch {}

  function remember() {
    if (!view) return
    position = {
      head: view.state.selection.main.head,
      top: view.scrollDOM.scrollTop,
      left: view.scrollDOM.scrollLeft,
    }
    try {
      sessionStorage.setItem(positionKey, JSON.stringify(position))
    } catch {}
  }
  function cursor() {
    const head = view.state.selection.main.head
    const line = view.state.doc.lineAt(head)
    return { line: line.number, col: head - line.from + 1 }
  }
  function visibleLines() {
    if (!view.scrollDOM.clientHeight) return visible
    const top = view.scrollDOM.getBoundingClientRect().top - view.documentTop
    const line = (y) => view.state.doc.lineAt(view.lineBlockAtHeight(Math.max(0, y)).from).number
    visible = [line(top), line(top + view.scrollDOM.clientHeight - 1)]
    return visible
  }
  // Async, so a rejected request is reported to the assistant, not to the user.
  async function locate({ line }) {
    if (!Number.isInteger(line) || line < 1 || line > view.state.doc.lines)
      throw new Error(`仅支持 line，范围 1–${view.state.doc.lines}`)
    const pos = view.state.doc.line(line).from
    view.dispatch({ effects: [mark.of(pos), EditorView.scrollIntoView(pos, { y: 'center' })] })
    clearTimeout(highlight)
    highlight = setTimeout(() => view.dispatch({ effects: mark.of(-1) }), 1800)
  }
  function connect() {
    // Read the current viewport on demand. Only a settled scroll of about half
    // a page or an explicit save should announce new context to the workbench.
    let baseline = visibleLines()
    shared = moe.sharedState(
      {
        get visibleLines() {
          return visibleLines()
        },
        set visibleLines(value) {
          baseline = value
        },
        get cursorLine() {
          return cursor().line
        },
        get dirty() {
          return dirty
        },
        set dirty(_) {}, // Assigned only to announce a change.
      },
      locate,
      {
        writable: ['line'],
        description:
          'Text editor: visibleLines is [first,last]. Patch {"line":N} to reveal a 1-based line without moving cursorLine. dirty means unsaved edits. lastSave records the cursor at save and save count, not which lines changed.',
      },
    )
    if (shared.line !== undefined)
      locate(shared).catch((error) => {
        el('error').textContent = error.message
      })
    view.scrollDOM.addEventListener('scroll', () => {
      clearTimeout(scrollTimer)
      scrollTimer = setTimeout(() => {
        remember()
        const lines = visibleLines()
        if (Math.abs(lines[0] - baseline[0]) >= Math.max(1, (baseline[1] - baseline[0] + 1) / 2))
          shared.visibleLines = lines
      }, 220)
    })
  }
  function update() {
    const changed = !saved.eq(view.state.doc)
    if (dirty !== changed) {
      moe.lifecycle.setDirty(changed)
      // Before the getter reports it. Further typing announces nothing.
      if (shared) shared.dirty = changed
    }
    dirty = changed
    const { line, col } = cursor()
    el('position').textContent = `${line}:${col}`
    el('undo').disabled = el('redo').disabled = readonly
    el('position').disabled = el('search').disabled = false
    el('reload').disabled = writing
    el('save').disabled = !dirty || writing || conflict || readonly
    el('save').textContent = writing ? '保存中' : dirty ? '保存 *' : '保存'
    if (conflict) el('error').textContent = '磁盘文件已变更。请复制本地修改后重新读取，避免覆盖。'
    else if (readonly) el('error').textContent = '混合或不支持的换行格式，仅供查看。'
  }
  function load(raw) {
    remember()
    bom = raw.startsWith('\uFEFF') ? '\uFEFF' : ''
    newline = raw.includes('\r\n') ? '\r\n' : '\n'
    readonly = /\r(?!\n)/.test(raw) || (newline === '\r\n' && /(^|[^\r])\n/.test(raw))
    const doc = raw.slice(bom.length).replace(/\r\n?/g, '\n')
    const state = EditorState.create({
      doc,
      selection: { anchor: Math.min(position.head || 0, doc.length) },
      extensions: [
        extensions,
        flash,
        EditorState.readOnly.of(readonly),
        wrapping.of(wrapped ? EditorView.lineWrapping : []),
        lang.of(doc.length < 400000 && support ? support : []),
        EditorView.updateListener.of((u) => {
          if (u.docChanged || u.selectionSet) update()
        }),
      ],
    })
    saved = state.doc
    if (view) view.setState(state)
    else view = new EditorView({ state, parent: el('editor') })
    view.scrollDOM.scrollTop = position.top || 0
    view.scrollDOM.scrollLeft = position.left || 0
    if (support === undefined && doc.length < 400000) void highlightSyntax()
    conflict = false
    el('error').textContent = ''
    update()
    if (!shared) connect()
  }
  async function highlightSyntax() {
    support = null
    try {
      await new Promise((resolve, reject) => {
        const script = document.createElement('script')
        script.src = './vendor/languages.js'
        script.onload = resolve
        script.onerror = reject
        document.head.append(script)
      })
      support = await language(file.name.split('/').pop(), CMLanguages)
      if (support) view.dispatch({ effects: lang.reconfigure(support) })
    } catch (error) {
      console.error(error)
      el('warning').textContent = '语言包加载失败，已使用纯文本。'
    }
  }
  function drain() {
    if (pending && !writing && !request) {
      pending = false
      void check()
    }
  }
  async function check(force = false) {
    if (!force && (conflict || document.hidden || !el('editor').clientWidth)) return
    if (writing || (request && !force)) {
      pending = true
      return
    }
    if (force && dirty && !confirm('放弃本地修改，重新读取磁盘文件？')) return
    request?.abort()
    const ctrl = (request = new AbortController())
    const before = view?.state.doc
    try {
      const next = await file.readText({
        ifNoneMatch: force ? undefined : version,
        signal: ctrl.signal,
      })
      if (ctrl.signal.aborted) return
      if (!next) {
        if (!dirty && !readonly) el('error').textContent = ''
        return
      }
      if (dirty && (!force || before !== view.state.doc)) {
        conflict = true
        update()
        return
      }
      load(next.text)
      version = next.version
    } catch (error) {
      if (!ctrl.signal.aborted) el('error').textContent = error.message
    } finally {
      if (request === ctrl) request = undefined
      drain()
    }
  }
  async function save() {
    if (!view || writing || readonly || !dirty || conflict) return
    request?.abort()
    writing = true
    el('error').textContent = ''
    update()
    const snapshot = view.state.doc,
      line = cursor().line
    try {
      const result = await file.writeText(bom + snapshot.sliceString(0, undefined, newline), {
        ifMatch: version,
      })
      version = result.version
      saved = snapshot
      shared.lastSave = { cursorLine: line, count: (shared.lastSave?.count ?? 0) + 1 }
    } catch (error) {
      if (error.status === 412) conflict = true
      else el('error').textContent = error.message
    } finally {
      writing = false
      update()
      drain()
    }
  }
  el('position').onclick = () => CM.search.gotoLine(view)
  el('search').onclick = () => CM.search.openSearchPanel(view)
  el('undo').onclick = () => CM.commands.undo(view)
  el('redo').onclick = () => CM.commands.redo(view)
  // Read from the document: the page only contains the lines in view.
  moe.chat.selection('.cm-content', () => {
    const { doc, selection } = view.state
    const { from, to } = selection.main
    const first = doc.lineAt(from).number,
      last = doc.lineAt(Math.max(from, to - 1)).number
    return {
      text: doc.sliceString(from, to),
      location: `L${first}${last > first ? '–' + last : ''}${dirty ? '（未保存）' : ''}`,
    }
  })
  el('wrap').ariaPressed = String(wrapped)
  el('wrap').onclick = () => {
    wrapped = !wrapped
    el('wrap').ariaPressed = String(wrapped)
    view?.dispatch({ effects: wrapping.reconfigure(wrapped ? EditorView.lineWrapping : []) })
  }
  el('reload').onclick = () => check(true)
  el('save').onclick = save
  addEventListener(
    'keydown',
    (event) => {
      if (
        (event.ctrlKey || event.metaKey) &&
        event.key.toLowerCase() === 's' &&
        !event.isComposing
      ) {
        event.preventDefault()
        void save()
      }
    },
    true,
  )
  addEventListener('beforeunload', (event) => {
    if (dirty) event.preventDefault()
  })
  addEventListener('pagehide', remember)
  let shown = false
  new ResizeObserver(() => {
    view?.requestMeasure()
    const now = !!el('editor').clientWidth
    if (now && !shown) void check()
    shown = now
  }).observe(el('editor'))
  const unwatch = file.watch(({ type }) => {
    if (type === 'watch-error') el('warning').textContent = '自动刷新不可用，请手动重新读取文件。'
    void check()
  })
  addEventListener('pagehide', (event) => {
    if (!event.persisted) unwatch()
  })
}
