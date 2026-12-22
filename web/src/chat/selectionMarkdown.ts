import type { EditorView } from '@milkdown/kit/prose/view'

export const documentViews = new WeakMap<Element, EditorView>()

export function quoteMarkdown(range: Range) {
  const root = parent(range.startContainer)?.closest('.doc-editor[data-source] .ProseMirror')
  if (!root) return chatMarkdown(range)
  const view = documentViews.get(root)
  if (!view || range.collapsed || !root.contains(range.endContainer)) return
  try {
    const from = view.posAtDOM(range.startContainer, range.startOffset, 1)
    const to = view.posAtDOM(range.endContainer, range.endOffset, -1)
    if (from >= to) return
    // Match ProseMirror Selection.content(), including enclosing Markdown nodes.
    return view.serializeForClipboard(view.state.doc.slice(from, to, true)).text.trimEnd()
  } catch {
    // Custom node views may not map to text positions. Keep the browser text.
    return
  }
}

function parent(node: Node) {
  return node instanceof Element ? node : node.parentElement
}

// Compare actual content boundaries, not element offsets: dragging over every
// character usually leaves the range endpoints inside the outermost text nodes.
function covered(range: Range, element: Element) {
  function edge(node: Node, end: boolean): boolean | undefined {
    if (node instanceof Element) {
      if (node.matches('header,button,svg')) return
      if (node.matches('[data-formula],img')) return range.intersectsNode(node)
      for (
        let child = end ? node.lastChild : node.firstChild;
        child;
        child = end ? child.previousSibling : child.nextSibling
      ) {
        const result = edge(child, end)
        if (result !== undefined) return result
      }
    } else if (node.nodeType === Node.TEXT_NODE) {
      const text = node.nodeValue!
      if (!text.trim()) return
      return range.comparePoint(node, end ? text.trimEnd().length : text.search(/\S/)) === 0
    }
  }
  return edge(element, false) && edge(element, true)
}

// A partial wrapper contributes only its selected children; formulas are atomic.
export function chatMarkdown(range: Range) {
  const start = parent(range.startContainer)
  const root = start?.closest('.message-body')
  if (!root || !root.contains(range.endContainer) || range.collapsed) return
  const pre = start?.closest('pre')
  if (pre?.contains(range.endContainer) && !covered(range, pre)) return range.toString()

  function children(el: Element): string {
    return Array.from(el.childNodes, render).join('')
  }
  function render(node: Node): string {
    if (!range.intersectsNode(node)) return ''
    if (node.nodeType === Node.TEXT_NODE) {
      return node.nodeValue!.slice(
        node === range.startContainer ? range.startOffset : 0,
        node === range.endContainer ? range.endOffset : undefined,
      )
    }
    if (!(node instanceof HTMLElement) || node.matches('header,button,svg')) return ''
    if (node.dataset.formula) return node.dataset.formula
    if (node.matches('br')) return '\n'
    if (node.matches('hr')) return '\n\n---\n\n'
    const file = node.dataset.file
    const url = file
      ? '/_moe/localfiles/' + file.split('/').map(encodeURIComponent).join('/')
      : node.getAttribute('href')
    if (node instanceof HTMLImageElement) return url ? `![${node.alt}](${url})` : node.alt
    if (node instanceof HTMLTableElement) {
      const rows = Array.from(node.rows).filter((row) => range.intersectsNode(row))
      const table = rows.length > 1 && rows.every((row) => covered(range, row))
      const lines = rows.map((row) => {
        const cells = Array.from(row.cells)
          .filter((cell) => table || range.intersectsNode(cell))
          .map((cell) => children(cell).trim())
        if (!table) return cells.join('\t')
        return (
          '| ' +
          cells.map((value) => value.replaceAll('|', '\\|').replaceAll('\n', '<br>')).join(' | ') +
          ' |'
        )
      })
      if (table && rows[0].querySelector('th'))
        lines.splice(1, 0, '|' + ' --- |'.repeat(rows[0].cells.length))
      return '\n\n' + lines.join('\n') + '\n\n'
    }
    if (node.matches('.li')) {
      const content = node.lastElementChild!
      const body = children(content)
      if (!covered(range, content)) return body ? body + '\n' : ''
      const marker = node.firstElementChild?.textContent
      return body ? `${marker === '•' ? '-' : marker} ${body}\n` : ''
    }
    const text = children(node)
    if (!text) return ''
    if (node.matches('b,strong,i,em,s,del,a,code') && !covered(range, node)) return text
    if (node.matches('[data-heading],blockquote,pre') && !covered(range, node))
      return `\n\n${text}\n\n`
    if (node.dataset.heading) return `\n\n${'#'.repeat(Number(node.dataset.heading))} ${text}\n\n`
    switch (node.tagName) {
      case 'P':
        return `\n\n${text}\n\n`
      case 'BLOCKQUOTE':
        return '\n\n' + text.trim().replace(/^/gm, '> ') + '\n\n'
      case 'B':
      case 'STRONG':
        return `**${text}**`
      case 'I':
      case 'EM':
        return `*${text}*`
      case 'S':
      case 'DEL':
        return `~~${text}~~`
      case 'A':
        return url ? `[${text}](${url})` : text
      case 'CODE': {
        if (node.closest('pre')) return text
        const mark = text.includes('`') ? '``' : '`'
        return mark + text + mark
      }
      case 'PRE': {
        const mark = '`'.repeat(Math.max(3, ...(text.match(/`+/g) || []).map((m) => m.length + 1)))
        return `\n\n${mark}${node.dataset.lang || ''}\n${text}\n${mark}\n\n`
      }
      default:
        return text
    }
  }
  const result = children(root).trim()
  if (!root.querySelector('.z-md')) return result
  // Collapse block spacing without touching blank lines inside fenced code.
  return result.replace(/^(`{3,})[^\n]*\n[\s\S]*?^\1$|\n{3,}/gm, (m) =>
    m.startsWith('\n') ? '\n\n' : m,
  )
}

export function copyChatSelection(event: ClipboardEvent) {
  if (
    !event.clipboardData ||
    event.defaultPrevented ||
    event.target instanceof HTMLTextAreaElement ||
    event.target instanceof HTMLInputElement
  )
    return
  const selection = window.getSelection()
  if (!selection?.rangeCount) return
  const text = chatMarkdown(selection.getRangeAt(0))
  if (!text) return
  event.clipboardData.setData('text/plain', text)
  event.preventDefault()
}
