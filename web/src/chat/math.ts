import katex from 'katex'
import 'katex/dist/katex.min.css'

// Protect TeX before Markdown splits table cells, consumes emphasis or inserts
// line breaks. Code fences (including unfinished streaming blocks) stay literal.
const tokens =
  /^\s*```[^\n]*\n[\s\S]*?(?:^\s*```[^\n]*$|(?![\s\S]))|`[^`\n]*`|\\\$|\$\$[\s\S]*?\$\$|\\\[[\s\S]*?\\\]|\\\([^\n]*?\\\)|(?<!\$)\$(?![\s$])(?:\\.|[^$\\\n])+(?<!\s)\$(?![\d$])/gm

export function protectMath(text: string) {
  const formulas: string[] = []
  let prefix = '\uE000'
  while (text.includes(prefix)) prefix += '\uE001'
  const source = text.replace(tokens, (raw) => {
    if (!raw.startsWith('$') && !raw.startsWith('\\(') && !raw.startsWith('\\[')) return raw
    return `${prefix}${formulas.push(raw) - 1}\uE002`
  })
  return { source, formulas, prefix }
}

// Only replace text nodes after DOMPurify. Never whitelist arbitrary MathML,
// SVG, style or HTML in user-supplied Markdown to accommodate KaTeX.
export function typeset(root: DocumentFragment, math: ReturnType<typeof protectMath>) {
  if (!math.formulas.length) return
  const marker = new RegExp(`${math.prefix}(\\d+)\uE002`, 'g')
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  const nodes: Node[] = []
  while (walker.nextNode()) {
    if (walker.currentNode.nodeValue?.includes(math.prefix)) nodes.push(walker.currentNode)
  }
  for (const node of nodes) {
    const text = node.nodeValue!
    const replacement = document.createDocumentFragment()
    let pos = 0
    for (const match of text.matchAll(marker)) {
      const raw = math.formulas[Number(match[1])]
      if (!raw) continue
      replacement.append(text.slice(pos, match.index))
      const displayMode = raw.startsWith('$$') || raw.startsWith('\\[')
      const width = displayMode || raw.startsWith('\\(') ? 2 : 1
      const span = document.createElement('span')
      try {
        katex.render(raw.slice(width, -width), span, {
          displayMode,
          trust: false,
          maxSize: 20,
          maxExpand: 500,
          strict: 'ignore',
        })
        span.dataset.formula = raw
        replacement.append(span)
      } catch {
        replacement.append(raw)
      }
      pos = match.index + match[0].length
    }
    replacement.append(text.slice(pos))
    node.parentNode?.replaceChild(replacement, node)
  }
}
