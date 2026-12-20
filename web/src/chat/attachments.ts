export type Attachment = {
  text: string
  source?: string
  reply?: string
  kind?: 'json' | 'file' | 'text'
  app?: boolean
  handoff?: boolean
}
export function draftParts(raw: string): Attachment[] {
  if (!raw) return []
  try {
    const v = JSON.parse(raw)
    if (Array.isArray(v?.quotes) && v.quotes.every((a: Attachment) => typeof a?.text === 'string'))
      return v.quotes
  } catch {
    /* old single quote */
  }
  return [{ text: raw }]
}
export const pack = (quotes: Attachment[]) => (quotes.length ? JSON.stringify({ quotes }) : '')
const lines = (text: string, prefix: string) =>
  text
    .replace(/\r\n?/g, '\n')
    .split('\n')
    .map((s) => prefix + s)
    .join('\n')
// Translate host labels at the message boundary, not the quoted material.
function promptSource(source: string) {
  return source.replace(/[\r\n]+/g, ' ')
    .replace(/^应用上下文 · /, 'App context: ')
    .replace(/^文件 · /, 'File: ')
    .replace(/^来自《(.*)》第 (\d+) 页$/, 'PDF selection (page $2): $1')
    .replace(/^来自《(.*)》$/, 'Selection: $1')
}
function displaySource(source: string) {
  return source.replace(/^File: /, '文件 · ')
    .replace(/^App context: /, '应用上下文 · ')
    .replace(/^PDF selection \(page (\d+)\): (.*)$/, '来自《$2》第 $1 页')
    .replace(/^Selection: (.*)$/, '来自《$1》')
}
export function serialize(parts: Attachment[], body: string) {
  const blocks = parts.map((a) => {
    const source = a.source && promptSource(a.source)
    const title = source ? `[${source}]\n` : ''
    if (a.kind === 'file' && title && /^本地附件：[^\r\n]+$/.test(a.text))
      return title + a.text.replace(/^本地附件：/, 'Local attachment: ')
    return title + lines(a.text, '> ') + (a.reply ? '\n' + lines(a.reply, '→ ') : '')
  })
  return (blocks.length ? blocks.join('\n\n') + '\n\n---' + (body.trim() ? '\n\n' : '') : '') + body.trim()
}
// Only consume a complete leading group, never guess where the body starts.
export function parseMessage(text: string): { parts: Attachment[]; body: string } {
  const fallback = { parts: [], body: text }
  if (!text.includes('\n\n---')) return fallback
  const rows = text.split('\n'),
    parts: Attachment[] = []
  let i = 0
  function take(prefix: string) {
    const values = []
    while (rows[i]?.startsWith(prefix)) values.push(rows[i++].slice(prefix.length))
    return values.join('\n')
  }
  while (i < rows.length) {
    const source = rows[i]?.match(/^\[(.+)\]$/)?.[1]
    if (source) i++
    const a: Attachment = { source, text: '' }
    if (source && rows[i] === '```json') {
      const start = ++i
      while (i < rows.length && rows[i] !== '```') i++
      if (i === rows.length) return fallback
      a.text = rows.slice(start, i++).join('\n')
      a.kind = 'json'
      try {
        JSON.parse(a.text)
      } catch {
        return fallback
      }
    } else if (source && /^(Local attachment: |本地附件：)/.test(rows[i] ?? '')) {
      a.text = rows[i++].replace(/^Local attachment: /, '本地附件：')
      a.kind = 'file'
    } else if (rows[i]?.startsWith('> ')) {
      a.text = take('> ')
      if (rows[i]?.startsWith('→ ')) a.reply = take('→ ')
    } else return fallback
    if (a.source) a.source = displaySource(a.source)
    if (!a.text || rows[i++] !== '') return fallback
    parts.push(a)
    if (rows[i] === '---') {
      if (i + 1 < rows.length && rows[i + 1] !== '') return fallback
      return { parts, body: rows.slice(i + 2).join('\n') }
    }
  }
  return fallback
}
