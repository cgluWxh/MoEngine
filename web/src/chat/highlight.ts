import { LanguageDescription } from '@codemirror/language'
import { languages } from '@codemirror/language-data'
import { classHighlighter, highlightTree } from '@lezer/highlight'

export async function highlight(node: HTMLElement, text: string, language: string, path?: string) {
  if (!text || text.length > 100_000) return
  const mode = path
    ? LanguageDescription.matchFilename(languages, path.split(/[\\/]/).pop()!)
    : LanguageDescription.matchLanguageName(languages, language, false)
  if (!mode) return
  const support = await mode.load()
  if (!node.isConnected || node.textContent !== text) return
  const fragment = document.createDocumentFragment()
  let pos = 0
  highlightTree(support.language.parser.parse(text), classHighlighter, (start, end, classes) => {
    if (start > pos) fragment.append(text.slice(pos, start))
    const token = document.createElement('span')
    token.className = classes
    token.textContent = text.slice(start, end)
    fragment.append(token)
    pos = end
  })
  fragment.append(text.slice(pos))
  node.replaceChildren(fragment)
}
