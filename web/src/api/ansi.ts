// 把带 ANSI 转义码的日志解析成带样式的片段。只处理 SGR（颜色、粗体等）；其他转义序列直接丢掉。

export interface AnsiStyle {
  fg?: string
  bg?: string
  bold?: boolean
  dim?: boolean
  italic?: boolean
  underline?: boolean
}

export interface AnsiSpan {
  text: string
  style: AnsiStyle
}

// 16 色用 CSS 变量（index.css 里定义，适配深色日志底）；256 色和真彩色直接给 rgb。
const named = (n: number) => `var(--ansi-${n})`

function color256(n: number): string | undefined {
  if (n < 0 || n > 255) return undefined
  if (n < 16) return named(n)
  if (n >= 232) {
    const v = 8 + (n - 232) * 10
    return `rgb(${v} ${v} ${v})`
  }
  const i = n - 16
  const level = (x: number) => (x === 0 ? 0 : 55 + x * 40)
  return `rgb(${level(Math.floor(i / 36))} ${level(Math.floor(i / 6) % 6)} ${level(i % 6)})`
}

/** 应用一组 SGR 参数，返回新样式。 */
function applySgr(style: AnsiStyle, params: number[]): AnsiStyle {
  let s = { ...style }
  if (params.length === 0) params = [0]
  for (let i = 0; i < params.length; i++) {
    const p = params[i]
    if (p === 0) s = {}
    else if (p === 1) s.bold = true
    else if (p === 2) s.dim = true
    else if (p === 3) s.italic = true
    else if (p === 4) s.underline = true
    else if (p === 22) ((s.bold = false), (s.dim = false))
    else if (p === 23) s.italic = false
    else if (p === 24) s.underline = false
    else if (p === 39) s.fg = undefined
    else if (p === 49) s.bg = undefined
    else if (p >= 30 && p <= 37) s.fg = named(p - 30)
    else if (p >= 90 && p <= 97) s.fg = named(p - 90 + 8)
    else if (p >= 40 && p <= 47) s.bg = named(p - 40)
    else if (p >= 100 && p <= 107) s.bg = named(p - 100 + 8)
    else if (p === 38 || p === 48) {
      const target = p === 38 ? 'fg' : 'bg'
      if (params[i + 1] === 5) {
        s[target] = color256(params[i + 2])
        i += 2
      } else if (params[i + 1] === 2) {
        const [r, g, b] = params.slice(i + 2, i + 5)
        if ([r, g, b].every((v) => v >= 0 && v <= 255)) s[target] = `rgb(${r} ${g} ${b})`
        i += 4
      }
    }
  }
  return s
}

// CSI：ESC [ 参数 中间字节 终止字节。终止字节是 m 的是 SGR。
// eslint-disable-next-line no-control-regex
const csi = /\x1b\[([0-9;:?]*)([ -/]*)([@-~])|\x1b[@-Z\\-_]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g

/**
 * 解析一行。start 是这一行开始时的样式（上一行结束时的样式），
 * 返回片段和结束时的样式，这样颜色可以跨行延续。
 * 进度条用 \r 覆盖同一行：只保留最后一段。
 */
export function parseAnsiLine(
  line: string,
  start: AnsiStyle = {},
): { spans: AnsiSpan[]; end: AnsiStyle } {
  const parts = line.split('\r')
  const content = parts.filter((p) => p !== '').pop() ?? ''
  const spans: AnsiSpan[] = []
  let style = start
  let last = 0
  for (const m of content.matchAll(csi)) {
    if (m.index > last) spans.push({ text: content.slice(last, m.index), style })
    if (m[3] === 'm')
      style = applySgr(style, m[1] === '' ? [] : m[1].split(/[;:]/).map((v) => Number(v) || 0))
    last = m.index + m[0].length
  }
  if (last < content.length) spans.push({ text: content.slice(last), style })
  return { spans, end: style }
}

/** 解析多行，样式跨行延续。 */
export function parseAnsiLines(lines: string[]): AnsiSpan[][] {
  let style: AnsiStyle = {}
  return lines.map((line) => {
    const out = parseAnsiLine(line, style)
    style = out.end
    return out.spans
  })
}

/** 去掉所有转义序列，只留文字（给过滤、复制用）。 */
export const stripAnsi = (text: string) => text.replace(csi, '')
