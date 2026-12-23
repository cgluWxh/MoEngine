// Milkdown reads only dollar delimiters. Show \(x\) and \[x\] as math too, and
// write every formula back with the delimiters and spacing it had in the file.
// Code stays literal.
const tokens =
  /^\s*```[^\n]*\n[\s\S]*?(?:^\s*```[^\n]*$|(?![\s\S]))|`[^`\n]*`|\\\$|\$\$[\s\S]*?\$\$|\\\[[\s\S]*?\\\]|\\\([^\n]*?\\\)|(?<!\$)\$(?![\s$])(?:\\.|[^$\\\n])+(?<!\s)\$(?![\d$])/gm

function parse(raw) {
  const display = raw.startsWith('$$') || raw.startsWith('\\[')
  if (!display && !raw.startsWith('$') && !raw.startsWith('\\(')) return
  const width = display || raw.startsWith('\\(') ? 2 : 1
  const tex = raw.slice(width, -width).trim()
  return { display, tex, key: (display ? '$$' : '$') + tex.replace(/\s+/g, ' ') }
}

export function toDollars(text) {
  return text.replace(tokens, (raw) => {
    const math = parse(raw)
    if (!math || (raw.startsWith('$') && !math.display)) return raw
    return math.display ? `$$\n${math.tex}\n$$` : `$${math.tex}$`
  })
}

// `source` is the file as last read or saved.
export function restoreDelimiters(text, source) {
  const originals = new Map()
  for (const [raw] of source.matchAll(tokens)) {
    const key = parse(raw)?.key
    if (key) originals.set(key, [...(originals.get(key) ?? []), raw])
  }
  const seen = new Map()
  return text.replace(tokens, (raw) => {
    const key = parse(raw)?.key
    const known = originals.get(key)
    if (!known) return raw
    const n = seen.get(key) ?? 0
    seen.set(key, n + 1)
    return known[Math.min(n, known.length - 1)]
  })
}
