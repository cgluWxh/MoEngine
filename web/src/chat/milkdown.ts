import { Crepe } from '@milkdown/crepe'
import { editorViewCtx } from '@milkdown/kit/core'
import { replaceAll } from '@milkdown/kit/utils'
import { protectMath } from './math'
import { documentViews } from './selectionMarkdown'
import { watchTables } from './tableWidth'
import '@milkdown/crepe/theme/common/style.css'
import '@milkdown/crepe/theme/frame.css'

// Remark understands dollar delimiters. Leave literal examples in code alone.
function markdown(text: string) {
  const { source, formulas, prefix } = protectMath(text)
  return source.replace(new RegExp(`${prefix}(\\d+)\uE002`, 'g'), (_, i) => {
    const raw = formulas[Number(i)]
    if (raw.startsWith('\\(')) return `$${raw.slice(2, -2).trim()}$`
    if (raw.startsWith('\\[') || raw.startsWith('$$')) return `$$\n${raw.slice(2, -2).trim()}\n$$`
    return raw
  })
}

export async function createEditor(
  root: HTMLElement,
  text: string,
  endpoint: string,
  changed: (dirty: boolean) => void,
) {
  const editor = new Crepe({
    root,
    defaultValue: markdown(text),
    preserveSource: true,
    featureConfigs: {
      [Crepe.Feature.ImageBlock]: {
        proxyDomURL: (src) => `${endpoint}?image=${encodeURIComponent(src)}`,
      },
    },
  })
  editor.setReadonly(true)
  await editor.create()
  const view = editor.editor.ctx.get(editorViewCtx)
  documentViews.set(view.dom, view)
  // Crepe sizes block images only on load, including the saved resize ratio.
  // Reuse its handler after split-pane resizes and hidden-tab restoration.
  let width = -1
  let timer: number | undefined
  const observer = new ResizeObserver(([entry]) => {
    const next = entry.contentRect.width
    if (next === width) return
    width = next
    if (!width || timer !== undefined) return
    timer = window.setTimeout(() => {
      timer = undefined
      if (!width) return
      for (const image of view.dom.querySelectorAll<HTMLImageElement>(
        '.milkdown-image-block .image-wrapper > img',
      )) {
        if (image.complete && image.naturalWidth) image.dispatchEvent(new Event('load'))
      }
    }, 80)
  })
  observer.observe(view.dom)
  const tables = watchTables(view.dom)
  let saved = view.state.doc
  // Use the current transaction, not the debounced Markdown listener: Ctrl+S
  // can arrive immediately after the last keystroke.
  view.setProps({
    dispatchTransaction(tr) {
      const previous = view.state.doc
      view.updateState(view.state.apply(tr))
      if (!editor.readonly && previous !== view.state.doc) changed(!view.state.doc.eq(saved))
    },
  })
  const scroller = root.closest<HTMLElement>('.panel-doc')!
  // Index immutable document versions once, not the entire DOM on every scroll.
  let indexed: typeof saved | undefined
  const headings: { pos: number; path: string[] }[] = []
  function section(cursor = false) {
    const { doc, selection } = view.state
    if (indexed !== doc) {
      headings.length = 0
      const path: string[] = []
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
        pos = headings[mid].pos
      if (cursor ? pos <= selection.head : view.coordsAtPos(pos + 1).top <= limit) low = mid + 1
      else high = mid
    }
    return headings[low - 1]?.path ?? []
  }
  let flash: Animation | undefined
  return {
    section,
    locate(patch: unknown) {
      const find = (patch as { find?: unknown })?.find
      if (typeof find !== 'string' || !find.trim() || Object.keys(patch as object).length !== 1)
        throw Error('Expected {"find":"heading or phrase"}')
      const needle = find.trim().replace(/\s+/g, ' ')
      let found: HTMLElement | undefined
      view.state.doc.descendants((node, pos) => {
        if (found) return false
        if (!node.isTextblock) return true
        if (node.textContent.replace(/\s+/g, ' ').includes(needle)) {
          const el = view.nodeDOM(pos)
          if (el instanceof HTMLElement) found = el
        }
        return false
      })
      if (!found) throw Error('Phrase not found in the open Markdown document.')
      const rect = found.getBoundingClientRect()
      scroller.scrollTop +=
        rect.top -
        scroller.getBoundingClientRect().top -
        Math.max(48, (scroller.clientHeight - rect.height) / 2)
      flash?.cancel()
      flash = found.animate(
        [{ backgroundColor: 'rgba(240,185,40,.42)' }, { backgroundColor: 'transparent' }],
        1900,
      )
    },
    destroy() {
      flash?.cancel()
      documentViews.delete(view.dom)
      observer.disconnect()
      tables.disconnect()
      window.clearTimeout(timer)
      return editor.destroy()
    },
    readonly: editor.setReadonly,
    load(value: string) {
      editor.editor.action(replaceAll(markdown(value), true))
      saved = view.state.doc
    },
    snapshot() {
      const doc = view.state.doc
      return {
        text: editor.getMarkdown(),
        commit() {
          saved = doc
          changed(!view.state.doc.eq(saved))
        },
      }
    },
  }
}
