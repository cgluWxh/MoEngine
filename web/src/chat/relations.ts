import type { Presentation, Session } from './client'

// The work a conversation belongs to, or the one its draft will join.
export function workOf(id: string, sessions: Session[]): string {
  const session = sessions.find((s) => s.id === id)
  return session?.scope || sessions.find((s) => s.id === session?.discussionOf)?.scope || ''
}

// Views a conversation may observe without an invitation. Being side by side
// is not a relation. The node checks the same rule again on every operation.
export function accessible(
  id: string,
  sessions: Session[],
  items: Presentation[],
): ReadonlySet<string> {
  const about = sessions.find((s) => s.id === id)?.about
  const scope = workOf(id, sessions)
  const out = new Set<string>()
  for (const t of items) {
    if (t.unavailable) continue
    if (about && about === t.resource) out.add(t.resource)
    if (!scope || t.scope !== scope) continue
    out.add(t.resource)
    if (t.defaultData && t.projectId) out.add('app:' + t.projectId)
  }
  return out
}

// Conversations that may take material from a resource, last used first.
export function relatedSessions(
  t: Presentation,
  sessions: Session[],
  items: Presentation[],
  recent: string[],
) {
  const rank = (s: Session) => {
    const i = recent.indexOf(s.id)
    return i < 0 ? recent.length : i
  }
  return sessions
    .filter((s) => !s.archived && accessible(s.id, sessions, items).has(t.resource))
    .sort((a, b) => rank(a) - rank(b) || b.at - a.at)
}
// The one used most recently, wherever it is shown, then the one that presented
// the resource. An unrelated chat is never a substitute, even when visible.
export function recommend(
  t: Presentation,
  sessions: Session[],
  items: Presentation[],
  recent: string[],
): Session | undefined {
  const related = relatedSessions(t, sessions, items, recent)
  if (related[0] && recent.includes(related[0].id)) return related[0]
  return related.find((s) => s.id === t.origin) ?? related[0]
}
