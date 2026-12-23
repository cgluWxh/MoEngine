import type { Attachment } from './attachments'
import type { Presentation, Overview } from './client'

export function resourceQuery(before: string) {
  return /(?:^|[\s，。！（])&([\p{L}\p{N}\p{M}_.-]*)$/u.exec(before)?.[1]
}
export function resourceChoices(
  items: Presentation[],
  overview: Overview | undefined,
  query: string,
) {
  const rows = new Map<string, Attachment>()
  const owners = new Map(overview?.items.map((s) => [s.id, s.group || s.title]))
  for (const t of [...items].sort((a, b) => (b.lastShown ?? 0) - (a.lastShown ?? 0))) {
    if (!t.resourceId || t.unavailable) continue
    const file = t.handler || t.markdown
    const usageId = file || t.standalone ? undefined : t.resource
    const key = JSON.stringify([t.resourceId, usageId])
    const owner = t.scope && owners.get(t.scope)
    const label = [
      t.title || t.name,
      t.name !== t.title ? t.name : '',
      file ? '文件' : usageId ? '使用来源' : '应用',
      owner,
      usageId?.slice(0, 6) ?? (file ? t.resourceId.slice(-6) : ''),
    ]
      .filter(Boolean)
      .join(' · ')
    if (rows.has(key) || !label.toLowerCase().includes(query.toLowerCase())) continue
    rows.set(key, {
      source: '资源',
      text: label,
      reference: { resourceId: t.resourceId, usageId, version: t.referenceVersion },
    })
    if (rows.size === 40) break
  }
  return [...rows.values()]
}
