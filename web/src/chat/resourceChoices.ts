import { createContext } from 'react'
import type { Attachment } from './attachments'
import { displayPath, type Presentation, type Overview } from './client'

export function resourceQuery(before: string) {
  return /(?:^|[\s，。！（])&([\p{L}\p{N}\p{M}_.~/\\:-]*)$/u.exec(before)?.[1]
}

export const OpenResources = createContext<readonly string[]>([])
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
        search: [item.title, item.name, item.path, owner, s?.cwd]
          .filter(Boolean)
          .join(' ')
          .toLowerCase(),
      }
    })
}
export const matches = (c: Candidate, query: string) =>
  c.search.includes(query.trim().toLowerCase())

function label(t: Presentation) {
  const file = (t.path || t.name).split(/[\\/]/).at(-1)
  return t.handler ? file || t.title : t.title || file || t.name
}

export function resourceCard({ item: t, owner }: Candidate): Attachment | undefined {
  if (!t.resourceId) return
  const usageId = t.handler || t.standalone ? undefined : t.resource
  return {
    source: '资源',
    text: [label(t), usageId && owner].filter(Boolean).join(' · '),
    reference: { resourceId: t.resourceId, usageId, version: t.referenceVersion },
  }
}

export function resourceChoices(
  items: Presentation[],
  overview: Pick<Overview, 'items' | 'home'> | undefined,
  query: string,
  open: readonly string[] = [],
) {
  const tabs = new Map(open.map((view, i) => [view, i]))
  const groups = new Map<string, Candidate[]>()
  for (const c of candidates(items, overview)) {
    const id = c.item.resourceId
    if (!id) continue
    const group = groups.get(id) ?? []
    group.push(c)
    groups.set(id, group)
  }
  const term = query.startsWith('~') && overview?.home ? overview.home + query.slice(1) : query
  const rows = []
  for (const group of groups.values()) {
    // Search across historical work titles, but never infer a data source from them.
    if (!group.some((c) => matches(c, term))) continue
    const opened = group
      .filter((c) => tabs.has(c.item.resource))
      .sort((a, b) => tabs.get(a.item.resource)! - tabs.get(b.item.resource)!)
    const matching = opened.filter((c) => matches(c, term))
    const choices = opened.length
      ? matching.length
        ? matching
        : opened
      : [group.find((c) => c.item.standalone) ?? group.find((c) => c.item.handler)]
    const seen = new Set<string>()
    for (const c of choices) {
      if (!c) continue
      const card = resourceCard(c)
      if (!card?.reference) continue
      const key = card.reference.usageId ?? 'generic'
      if (seen.has(key)) continue
      seen.add(key)
      const t = c.item
      const path = t.path || ''
      const dir = t.handler ? path.replace(/[\\/][^\\/]+$/, '') : path
      const detail = dir && overview?.home ? displayPath(dir, overview.home) : dir
      const owner = opened.length > 1 && card.reference.usageId ? c.owner || c.ownerDir : undefined
      rows.push({
        card,
        title: label(t),
        detail,
        owner,
        path,
        handler: t.handler,
        rank: tabs.get(t.resource),
        panel: tabs.has(t.resource) ? t : undefined,
      })
    }
  }
  return rows.sort((a, b) => (a.rank ?? open.length) - (b.rank ?? open.length)).slice(0, 40)
}
