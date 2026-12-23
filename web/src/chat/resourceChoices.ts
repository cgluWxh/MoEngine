import type { Attachment } from './attachments'
import type { Presentation, Overview } from './client'

export function resourceQuery(before: string) {
  return /(?:^|[\s，。！（])&([\p{L}\p{N}\p{M}_.-]*)$/u.exec(before)?.[1]
}

export type Candidate = { item: Presentation; owner?: string; ownerDir?: string; search: string }

// One list behind both the library and `&`: what can be chosen, most recent
// first, and the words that find it.
export function candidates(items: Presentation[], overview?: Pick<Overview, 'items'>): Candidate[] {
  const owners = new Map(overview?.items.map((s) => [s.id, s]))
  return items
    .filter((t) => !t.unavailable)
    .sort((a, b) => (b.lastShown ?? 0) - (a.lastShown ?? 0))
    .map((item) => {
      const s = item.scope ? owners.get(item.scope) : undefined
      const owner = s?.group || s?.title
      return {
        item,
        owner,
        ownerDir: s?.cwd,
        search: [item.title, item.name, owner, s?.cwd].filter(Boolean).join(' ').toLowerCase(),
      }
    })
}
export const matches = (c: Candidate, query: string) =>
  c.search.includes(query.trim().toLowerCase())

export function resourceCard({ item: t, owner }: Candidate): Attachment | undefined {
  if (!t.resourceId) return
  const usageId = t.handler || t.standalone ? undefined : t.resource
  return {
    source: '资源',
    text: [
      t.title || t.name,
      t.name !== t.title ? t.name : '',
      t.handler ? '文件' : usageId ? '使用来源' : '应用',
      usageId && owner,
      usageId?.slice(0, 6) ?? (t.handler ? t.resourceId.slice(-6) : ''),
    ]
      .filter(Boolean)
      .join(' · '),
    reference: { resourceId: t.resourceId, usageId, version: t.referenceVersion },
  }
}
export function resourceChoices(
  items: Presentation[],
  overview: Pick<Overview, 'items'> | undefined,
  query: string,
) {
  const rows = new Map<string, Attachment>()
  for (const c of candidates(items, overview)) {
    const card = resourceCard(c)
    if (!card?.reference || !matches(c, query)) continue
    const key = JSON.stringify([
      card.reference.resourceId,
      card.reference.usageId,
      !!c.item.handler,
    ])
    if (!rows.has(key)) rows.set(key, card)
    if (rows.size === 40) break
  }
  return [...rows.values()]
}
