import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Compartment, EditorState, StateEffect, type Text } from '@codemirror/state'
import {
  EditorView,
  keymap,
  lineNumbers,
  highlightActiveLine,
  Decoration,
  type DecorationSet,
  ViewPlugin,
} from '@codemirror/view'
import { defaultKeymap, history, historyKeymap, undo, redo } from '@codemirror/commands'
import { openSearchPanel, searchKeymap, gotoLine, search } from '@codemirror/search'
import {
  LanguageDescription,
  defaultHighlightStyle,
  syntaxHighlighting,
} from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { useQuote } from './AttachmentCards'
import { Quote, Search, Undo2, Redo2, WrapText, Save, RotateCcw } from 'lucide-react'
import { message, type Presentation } from './client'
import { attention, movedLines, type VisibleLines } from './attention'
import { registerReader } from './shared'
import { markDocument } from './DocumentView'
import { readingPosition } from './readingPosition'
import './text-editor.css'

const mark = StateEffect.define<number>()
const flash = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet = Decoration.none
    update(update: import('@codemirror/view').ViewUpdate) {
      if (update.docChanged) this.decorations = Decoration.none
      for (const tr of update.transactions)
        for (const e of tr.effects)
          if (e.is(mark)) {
            this.decorations =
              e.value < 0
                ? Decoration.none
                : Decoration.set([Decoration.line({ class: 'cm-location' }).range(e.value)])
          }
    }
  },
  { decorations: (v) => v.decorations },
)

export default function TextEditor({ panel, active }: { panel: Presentation; active: boolean }) {
  const [launch] = useState(panel)
  const quote = useQuote()
  const [selected, setSelected] = useState(false)
  function quoteSelection() {
    const { doc, selection } = view.current!.state
    const { from, to } = selection.main
    if (from !== to)
      quote(
        doc.sliceString(from, to),
        `${launch.name} · L${doc.lineAt(from).number}–${doc.lineAt(to - 1).number}${status.dirty ? '（未保存）' : ''}`,
      )
  }
  const mount = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView | null>(null)
  const controls = useRef<{ save: () => void; reload: () => void; wrap: () => void } | null>(null)
  const [wrap, setWrap] = useState(() => window.innerWidth < 760)
  const [status, setStatus] = useState({ line: 1, col: 1, dirty: false })
  const [ready, setReady] = useState(false),
    [saving, setSaving] = useState(false),
    [error, fail] = useState(''),
    [conflict, setConflict] = useState(false),
    [mixed, setMixed] = useState(false)
  useLayoutEffect(() => {
    const id = launch.resource,
      url = '/api/lite/document/' + launch.id
    const memory = readingPosition('text:' + id, { head: 0, top: 0, left: 0 })
    const wrapping = new Compartment(),
      lang = new Compartment()
    let wrapped = wrap,
      closed = false,
      writing = false,
      dirty = false,
      readonly = false,
      paused = false
    let saved: Text,
      tag = '',
      bom = '',
      newline = '\n',
      request: AbortController | undefined,
      reader: ReturnType<typeof registerReader> | undefined
    let tracker: ReturnType<typeof attention<VisibleLines>> | undefined
    let settling = 0
    function settle() {
      cancelAnimationFrame(settling)
      settling = requestAnimationFrame(() => tracker?.reset())
    }
    let lastSave: { cursorLine: number; count: number } | undefined,
      highlight = 0
    const cursor = () => {
      const { doc, selection } = view.current!.state
      const at = selection.main.head
      const line = doc.lineAt(at)
      return { line: line.number, col: at - line.from + 1 }
    }
    function update() {
      const v = view.current!
      dirty = !saved.eq(v.state.doc)
      markDocument(id, dirty)
      setStatus({ ...cursor(), dirty })
      setSelected(!v.state.selection.main.empty)
    }
    function locate(patch: unknown) {
      const n = (patch as { line?: number })?.line,
        v = view.current!
      if (
        typeof n !== 'number' ||
        !Number.isInteger(n) ||
        n < 1 ||
        n > v.state.doc.lines ||
        Object.keys(patch as object).length !== 1
      )
        throw Error(`仅支持 line，范围 1–${v.state.doc.lines}`)
      const pos = v.state.doc.line(n).from
      v.dispatch({ effects: [mark.of(pos), EditorView.scrollIntoView(pos, { y: 'center' })] })
      settle()
      clearTimeout(highlight)
      highlight = window.setTimeout(() => v.dispatch({ effects: mark.of(-1) }), 1800)
    }
    const mode = LanguageDescription.matchFilename(languages, launch.name.split('/').pop()!)
    function load(raw: string) {
      bom = raw.startsWith('\uFEFF') ? '\uFEFF' : ''
      newline = raw.includes('\r\n') ? '\r\n' : '\n'
      readonly = /\r(?!\n)/.test(raw) || (newline === '\r\n' && /(^|[^\r])\n/.test(raw))
      setMixed(readonly)
      const old = view.current,
        head = old?.state.selection.main.head ?? memory.initial.head,
        top = old?.scrollDOM.scrollTop ?? memory.initial.top,
        left = old?.scrollDOM.scrollLeft ?? memory.initial.left
      const doc = raw.slice(bom.length).replace(/\r\n?/g, '\n')
      const state = EditorState.create({
        doc,
        selection: { anchor: Math.min(head, doc.length) },
        extensions: [
          lineNumbers(),
          history(),
          highlightActiveLine(),
          flash,
          search({ top: true }),
          keymap.of([...searchKeymap, ...defaultKeymap, ...historyKeymap]),
          EditorState.readOnly.of(readonly),
          wrapping.of(wrapped ? EditorView.lineWrapping : []),
          lang.of(mode?.support ?? []),
          syntaxHighlighting(defaultHighlightStyle),
          EditorView.updateListener.of((u) => {
            if (u.docChanged || u.selectionSet) update()
          }),
        ],
      })
      saved = state.doc
      if (old) old.setState(state)
      else view.current = new EditorView({ state, parent: mount.current! })
      const v = view.current!
      v.scrollDOM.scrollTop = top
      v.scrollDOM.scrollLeft = left
      if (mode && !mode.support && doc.length < 400000)
        void mode
          .load()
          .then((s) => {
            if (!closed) v.dispatch({ effects: lang.reconfigure(s) })
          })
          .catch(() => {})
      update()
      setReady(true)
      setConflict(false)
      paused = false
      tracker ??= attention<VisibleLines>(
        v.scrollDOM,
        [1, 1],
        () => {
          const top = v.scrollDOM.getBoundingClientRect().top - v.documentTop
          const line = (y: number) =>
            v.state.doc.lineAt(v.lineBlockAtHeight(Math.max(0, y)).from).number
          return [line(top), line(top + v.scrollDOM.clientHeight - 1)]
        },
        movedLines,
        () => reader?.changed(),
      )
      settle()
      if (!reader)
        reader = registerReader(
          launch,
          () => ({ visibleLines: tracker!.read(), cursorLine: cursor().line, dirty, lastSave }),
          locate,
          'Text editor: visibleLines is [first,last]. Only patch {"line":N} to reveal a 1-based line without moving cursorLine. dirty means unsaved edits. lastSave records the cursor at save and the save count in this editor, not which lines changed. No file contents or diff included.',
        )
    }
    async function check(force = false) {
      if (
        closed ||
        writing ||
        (!force && (paused || request || document.hidden || !mount.current?.clientWidth))
      )
        return
      if (force && dirty && !confirm('放弃本地修改，重新读取磁盘文件？')) return
      request?.abort()
      const ctrl = (request = new AbortController())
      const before = view.current?.state.doc
      try {
        const res = await fetch(url, {
          cache: 'no-store',
          signal: ctrl.signal,
          headers: tag && !force ? { 'If-None-Match': tag } : {},
        })
        if (res.status === 304) {
          if (!dirty) fail('')
          return
        }
        if (!res.ok)
          throw Error(res.status === 415 ? await res.text() : '文件不可用，请检查路径和权限')
        const raw = new TextDecoder('utf-8', { ignoreBOM: true, fatal: true }).decode(
          await res.arrayBuffer(),
        )
        if (ctrl.signal.aborted) return
        if (dirty && (!force || before !== view.current?.state.doc)) {
          paused = true
          setConflict(true)
          return
        }
        load(raw)
        tag = res.headers.get('ETag') || ''
        fail('')
      } catch (e) {
        if (!ctrl.signal.aborted) fail(message(e))
      } finally {
        if (request === ctrl) request = undefined
      }
    }
    async function save() {
      const v = view.current
      if (!v || writing || readonly || !dirty || paused) return
      request?.abort()
      writing = true
      setSaving(true)
      fail('')
      const snapshot = v.state.doc,
        line = cursor().line
      try {
        const res = await fetch(url, {
          method: 'PUT',
          headers: { 'If-Match': tag },
          body: bom + snapshot.sliceString(0, undefined, newline),
        })
        if (closed) return
        if (res.status === 412) {
          paused = true
          setConflict(true)
          return
        }
        if (!res.ok) throw Error((await res.text()) || '保存失败')
        tag = res.headers.get('ETag') || ''
        saved = snapshot
        update()
        lastSave = { cursorLine: line, count: (lastSave?.count ?? 0) + 1 }
        reader?.changed()
      } catch (e) {
        if (!closed) fail(message(e))
      } finally {
        writing = false
        if (!closed) setSaving(false)
      }
    }
    controls.current = {
      save,
      reload: () => void check(true),
      wrap: () => {
        wrapped = !wrapped
        setWrap(wrapped)
        view.current?.dispatch({
          effects: wrapping.reconfigure(wrapped ? EditorView.lineWrapping : []),
        })
      },
    }
    const warn = (e: BeforeUnloadEvent) => {
      if (dirty) e.preventDefault()
    }
    const poll = () => void check()
    const remember = () => {
      const v = view.current
      if (v)
        memory.save({
          head: v.state.selection.main.head,
          top: v.scrollDOM.scrollTop,
          left: v.scrollDOM.scrollLeft,
        })
    }
    window.addEventListener('beforeunload', warn)
    window.addEventListener('pagehide', remember)
    document.addEventListener('visibilitychange', poll)
    const timer = window.setInterval(poll, 1600)
    const observer = new ResizeObserver(() => {
      view.current?.requestMeasure()
      if (!view.current) poll()
    })
    observer.observe(mount.current!)
    poll()
    return () => {
      closed = true
      clearInterval(timer)
      clearTimeout(highlight)
      observer.disconnect()
      request?.abort()
      cancelAnimationFrame(settling)
      tracker?.close()
      reader?.close()
      remember()
      view.current?.destroy()
      view.current = null
      controls.current = null
      markDocument(id, false)
      window.removeEventListener('beforeunload', warn)
      window.removeEventListener('pagehide', remember)
      document.removeEventListener('visibilitychange', poll)
    }
  }, [launch])
  useEffect(() => {
    if (!active) return
    function key(e: KeyboardEvent) {
      if (
        (e.ctrlKey || e.metaKey) &&
        e.key.toLowerCase() === 's' &&
        !e.isComposing &&
        !document.querySelector('dialog:modal')
      ) {
        e.preventDefault()
        controls.current?.save()
      }
    }
    window.addEventListener('keydown', key, true)
    return () => window.removeEventListener('keydown', key, true)
  }, [active])
  return (
    <div className="text-editor">
      <div className="text-controls">
        <button title="跳转行" disabled={!ready} onClick={() => gotoLine(view.current!)}>
          {status.line}:{status.col}
        </button>
        {selected && (
          <button title="引用选区" onMouseDown={(e) => e.preventDefault()} onClick={quoteSelection}>
            <Quote size={16} />
          </button>
        )}
        <button title="搜索和替换" disabled={!ready} onClick={() => openSearchPanel(view.current!)}>
          <Search size={16} />
        </button>
        <button title="撤销" disabled={!ready || mixed} onClick={() => undo(view.current!)}>
          <Undo2 size={16} />
        </button>
        <button title="重做" disabled={!ready || mixed} onClick={() => redo(view.current!)}>
          <Redo2 size={16} />
        </button>
        <button title="自动换行" aria-pressed={wrap} onClick={() => controls.current?.wrap()}>
          <WrapText size={16} />
        </button>
        <button
          title="重新读取磁盘文件"
          disabled={saving}
          onClick={() => controls.current?.reload()}
        >
          <RotateCcw size={15} />
        </button>
        <button
          title="保存 (Ctrl/⌘+S)"
          disabled={!status.dirty || saving || conflict}
          onClick={() => controls.current?.save()}
        >
          <Save size={15} />
          {saving ? '保存中' : status.dirty ? '保存 *' : '保存'}
        </button>
      </div>
      {(error || mixed || conflict) && (
        <div role="alert" className="z-error">
          {error ||
            (conflict
              ? '磁盘文件已变更。请复制本地修改后重新读取，避免覆盖。'
              : '混合或不支持的换行格式，仅供查看。')}
        </div>
      )}
      <div className="text-mount" ref={mount} />
    </div>
  )
}
