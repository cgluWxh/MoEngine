import type { PDFDocumentProxy } from 'pdfjs-dist'

export type Hit = { page: number; at: number; term: string }
// PDF runs frequently split a word or omit the space across a line break.
export function fold(text: string, offsets?: number[]) {
  let out = ''
  for (let i = 0; i < text.length;) {
    const ch = String.fromCodePoint(text.codePointAt(i)!)
    if (!/[\s\u00ad]/u.test(ch)) {
      const part = ch.normalize('NFKC').toLowerCase()
      out += part
      if (offsets) for (let j = 0; j < part.length; j++) offsets.push(i)
    }
    i += ch.length
  }
  return out
}

// Search one page at a time. Stop immediately, even on very large books.
export async function seek(
  total: number,
  start: number,
  term: string,
  backwards: boolean,
  previous: Hit | undefined,
  load: (page: number) => Promise<string>,
  check: () => void,
): Promise<Hit | undefined> {
  const resume = previous?.page === start && previous.term === term ? previous : undefined
  let first = ''
  for (let i = 0; i < total + (resume ? 1 : 0); i++) {
    check()
    const page = ((start - 1 + (backwards ? -i : i) + total) % total) + 1
    const text = i === total ? first : await load(page)
    check()
    if (!i) first = text
    const after = !i ? resume : undefined
    const at = backwards
      ? after?.at === 0
        ? -1
        : text.lastIndexOf(term, after ? after.at - 1 : text.length)
      : text.indexOf(term, after ? after.at + term.length : 0)
    if (at >= 0) return { page, at, term }
    if (i % 8 === 7) await new Promise((resolve) => setTimeout(resolve, 0))
  }
}

export function pageLoader(pdf: PDFDocumentProxy) {
  const cache = new Map<number, string>()
  return async (page: number) => {
    const saved = cache.get(page)
    if (saved !== undefined) return saved
    const content = await (await pdf.getPage(page)).getTextContent()
    const text = fold(content.items.map((item) => ('str' in item ? item.str : '')).join(''))
    if (cache.size >= 48) cache.delete(cache.keys().next().value!)
    cache.set(page, text)
    return text
  }
}

// Project the folded offset onto the existing text layer without modifying selection.
export function paintHit(sheet: HTMLElement, hit: Hit) {
  const layer = sheet.querySelector('.textLayer')
  if (!layer) return
  const walker = document.createTreeWalker(layer, NodeFilter.SHOW_TEXT)
  const range = document.createRange()
  let index = 0,
    started = false
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const offsets: number[] = [],
      text = node.textContent ?? ''
    const len = fold(text, offsets).length
    if (!started && hit.at < index + len) {
      range.setStart(node, offsets[hit.at - index])
      started = true
    }
    const last = hit.at + hit.term.length - 1 - index
    if (started && last < len) {
      const pos = offsets[last]
      range.setEnd(node, pos + (text.codePointAt(pos)! > 65535 ? 2 : 1))
      const box = sheet.getBoundingClientRect()
      if (!box.width || !box.height) return
      const rects = Array.from(range.getClientRects()).filter((r) => r.width && r.height)
      for (const r of rects) {
        const mark = document.createElement('div')
        mark.className = 'pdf-hit'
        Object.assign(mark.style, {
          left: `${(100 * (r.left - box.left)) / box.width}%`,
          top: `${(100 * (r.top - box.top)) / box.height}%`,
          width: `${(100 * r.width) / box.width}%`,
          height: `${(100 * r.height) / box.height}%`,
        })
        sheet.append(mark)
      }
      return rects[0]
    }
    index += len
  }
}
