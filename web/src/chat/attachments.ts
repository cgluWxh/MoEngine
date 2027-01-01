export type ResourceTarget = { resourceId: string; usageId?: string; version?: string }
export type Attachment = {
  reference?: ResourceTarget
  live?: import('./shared').TestCard // Exact selection only; no grant token or snapshot in drafts.
  text: string
  source?: string
  reply?: string
  kind?: 'json' | 'file' | 'text'
  pasted?: boolean
  app?: boolean
  handoff?: boolean
}
export const pasteLimit = 4 << 20
export function pasteSize(text: string) {
  return new TextEncoder().encode(text).length
}
export function pasteStats(text: string) {
  let chars = 0,
    lines = 1
  for (const c of text) {
    chars++
    if (c === '\n') lines++
  }
  return { chars, lines }
}
export function pastedPart(text: string): Attachment {
  let kind: 'text' | 'json' = 'text'
  if (/^\s*[\[{]/.test(text)) {
    try {
      JSON.parse(text)
      kind = 'json'
    } catch {
      /* Plain text. */
    }
  }
  return { pasted: true, source: '粘贴文本', kind, text }
}
export function longPaste(text: string) {
  const { chars, lines } = pasteStats(text)
  return chars > 1000 || lines > 15
}
// Keep the draft editable. Only materialize large pastes at send time; an
// unchanged retry must keep the same file path (and therefore the same CID).
const uploaded = new WeakMap<Attachment | File, { session: string; file: Attachment }>()
export async function prepareParts(
  parts: Attachment[],
  session: string,
  upload: (file: File, session: string) => Promise<Attachment>,
  images: File[] = [],
) {
  const result: Attachment[] = []
  for (const part of parts) {
    if (!part.pasted || pasteSize(part.text) <= 16 * 1024) {
      result.push(part)
      continue
    }
    if (pasteSize(part.text) > pasteLimit) throw new Error('粘贴文本超过 4 MiB，请直接添加文件')
    let entry = uploaded.get(part)
    if (entry?.session !== session) {
      const json = part.kind === 'json'
      const blob = new File([part.text], `paste-${result.length + 1}.${json ? 'json' : 'txt'}`, {
        type: json ? 'application/json' : 'text/plain',
      })
      entry = { session, file: await upload(blob, session) }
      uploaded.set(part, entry)
    }
    result.push(entry.file)
  }
  for (const image of images) {
    let entry = uploaded.get(image)
    if (entry?.session !== session) {
      entry = { session, file: await upload(image, session) }
      uploaded.set(image, entry)
    }
    result.push(entry.file)
  }
  return result
}
export function draftParts(raw: string): Attachment[] {
  if (!raw) return []
  try {
    const v = JSON.parse(raw)
    if (Array.isArray(v?.quotes) && v.quotes.every((a: Attachment) => typeof a?.text === 'string'))
      return v.quotes
  } catch {
    /* Not a packed draft. */
  }
  return []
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
  return source
    .replace(/[\r\n]+/g, ' ')
    .replace(/^粘贴文本$/, 'Pasted text')
    .replace(/^应用上下文 · /, 'App context: ')
    .replace(/^文件 · /, 'File: ')
    .replace(/^来自《(.*)》第 (\d+(?:–\d+)?) 页$/, 'PDF selection (page $2): $1')
    .replace(/^来自《(.*)》$/, 'Selection: $1')
    .replace(/^来自《(.*)》 · (.+)$/, 'Selection ($2): $1')
}
function displaySource(source: string) {
  return source
    .replace(/^File: /, '文件 · ')
    .replace(/^Pasted text$/, '粘贴文本')
    .replace(/^App context: /, '应用上下文 · ')
    .replace(/^PDF selection \(page (\d+(?:–\d+)?)\): (.*)$/, '来自《$2》第 $1 页')
    .replace(/^Selection \((.+?)\): (.*)$/, '来自《$2》 · $1')
    .replace(/^Selection: (.*)$/, '来自《$1》')
}
const temporaryHint =
  'Temporary attachment (copy to the working directory only if needed for lasting use): '

export function uploadedFile(a: Attachment) {
  if (a.kind !== 'file') return
  const match = /^(临时|本地)附件：([^\r\n]+)$/.exec(a.text)
  if (!match) return
  const path = match[2]
  const temporary = match[1] === '临时'
  if (!temporary && !/[\\/]\.moe[\\/]attachments[\\/]/.test(path)) return
  return {
    path,
    temporary,
    name: path.split(/[\\/]/).at(-1)!,
    url: `/api/chat/download/attachment?path=${encodeURIComponent(path)}`,
    image: /\.(png|jpe?g|webp|gif|bmp)$/i.test(path),
  }
}

export function serialize(parts: Attachment[], body: string) {
  const blocks = parts.map((a) => {
    const source = a.source && promptSource(a.source)
    const title = source ? `[${source}]\n` : ''
    const file = uploadedFile(a)
    if (title && file?.temporary) return title + temporaryHint + file.path
    if (a.kind === 'file' && title && /^本地附件：[^\r\n]+$/.test(a.text))
      return title + a.text.replace(/^本地附件：/, 'Local attachment: ')
    return title + lines(a.text, '> ') + (a.reply ? '\n' + lines(a.reply, '→ ') : '')
  })
  return (
    (blocks.length ? blocks.join('\n\n') + '\n\n---' + (body.trim() ? '\n\n' : '') : '') +
    body.trim()
  )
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
    } else if (source && rows[i]?.startsWith(temporaryHint)) {
      a.text = '临时附件：' + rows[i++].slice(temporaryHint.length)
      a.kind = 'file'
    } else if (source && /^(Local attachment: |本地附件：)/.test(rows[i] ?? '')) {
      a.text = rows[i++].replace(/^Local attachment: /, '本地附件：')
      a.kind = 'file'
    } else if (source && rows[i] === '' && / \| Instance: /.test(source)) {
      a.text = / \| Reloaded/.test(source) ? '应用已刷新' : '当前资源，没有新变化'
    } else if (rows[i]?.startsWith('> ')) {
      a.text = take('> ')
      if (rows[i]?.startsWith('→ ')) a.reply = take('→ ')
    } else return fallback
    if (a.source) a.source = displaySource(a.source)
    if (!a.text || rows[i++] !== '') return fallback
    parts.push(a.source === '粘贴文本' && !a.reply && a.kind !== 'file' ? pastedPart(a.text) : a)
    if (rows[i] === '---') {
      if (i + 1 < rows.length && rows[i + 1] !== '') return fallback
      return { parts, body: rows.slice(i + 2).join('\n') }
    }
  }
  return fallback
}
