import { protectMath } from './math'

// Budget approximate reading lines, not pixels. Only this prefix enters the
// Markdown renderer, KaTeX, image loader and syntax highlighter.
export function messagePreview(text: string, budget: number) {
  const { source, formulas, prefix } = protectMath(text)
  const token = new RegExp(`${prefix}(\\d+)\uE002`, 'g')
  let end = 0,
    fenced = false
  for (const line of source.split('\n')) {
    const fence = /^\s*```/.test(line)
    const table = /^\s*\|/.test(line)
    const minimum = /^\s*#{1,6} /.test(line)
      ? 2
      : line.includes('![')
        ? 8
        : line.includes(prefix)
          ? 3
          : 1
    const cost =
      fence || fenced || table
        ? 1
        : !line.trim()
          ? 0.5
          : Math.max(minimum, Math.ceil(line.length / 55))
    if (cost > budget && !(fence && fenced)) {
      // Keep table rows and code lines intact. Split long prose at a natural
      // boundary, never through a formula placeholder or inline destination.
      if (!fence && !fenced && !table && budget >= 1 && line.length > 55 * budget) {
        let cut = Math.floor(55 * budget)
        const boundary = line.slice(0, cut).match(/^.*[。！？；，、.?!;,\s]/u)?.[0].length
        if (boundary && boundary > cut / 2) cut = boundary
        if (/[\uD800-\uDBFF]/.test(line[cut - 1])) cut--
        for (const match of line.matchAll(
          new RegExp(`${token.source}|!?\\[[^\\]]*\\]\\([^)]*\\)|\x60[^\x60]*\x60`, 'g'),
        )) {
          if (match.index >= cut) break
          if (match.index + match[0].length > cut) cut = match.index
        }
        end += cut
      }
      const head = source.slice(0, end).trimEnd()
      if (!source.slice(end).trim()) return text
      return head.replace(token, (_, i) => formulas[Number(i)]) + (fenced ? '\n```' : '')
    }
    if (fence) fenced = !fenced
    end += line.length + 1
    budget -= cost
  }
  return text
}
