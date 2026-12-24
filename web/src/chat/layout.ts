import type { Presentation } from './client'

// What is open in this browser, and where. This is a desk, not a relationship:
// moving, closing or restoring a tab never changes work, data or permissions.
export type Side = 'left' | 'right'
export type Tab = { kind: 'chat'; session: string } | { kind: 'resource'; view: string }
export type Panel = { tabs: Tab[]; selected: Tab | null }
export type Layout = {
  left: Panel
  right: Panel
  focused: Side
  width: number // Right side, percent.
  solo: boolean // Show only the focused side, as a phone always does.
}
export type Saved = {
  layout: Layout
  seen: number // Presentation delivery cursor.
  recent: string[] // Conversations, most recently used first.
}

export const chatTab = (session: string): Tab => ({ kind: 'chat', session })
export const resourceTab = (view: string): Tab => ({ kind: 'resource', view })
export const tabKey = (t: Tab) => (t.kind === 'chat' ? 'chat:' + t.session : 'view:' + t.view)
export const other = (side: Side): Side => (side === 'left' ? 'right' : 'left')
const same = (a: Tab | null, b: Tab) => !!a && tabKey(a) === tabKey(b)
export const sides: Side[] = ['left', 'right']
export const uuid = /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/i

export const emptyLayout: Layout = {
  left: { tabs: [], selected: null },
  right: { tabs: [], selected: null },
  focused: 'left',
  width: 54,
  solo: false,
}

export function sideOf(layout: Layout, tab: Tab): Side | undefined {
  return sides.find((side) => layout[side].tabs.some((t) => same(t, tab)))
}
// Reopening goes to where the tab already is. Only a new tab uses the default.
export function openTab(layout: Layout, tab: Tab, focus = true): Layout {
  const side = sideOf(layout, tab) ?? (tab.kind === 'chat' ? 'left' : 'right')
  const { tabs } = layout[side]
  return {
    ...layout,
    [side]: { tabs: tabs.some((t) => same(t, tab)) ? tabs : [...tabs, tab], selected: tab },
    focused: focus ? side : layout.focused,
    solo: layout.solo && side === front(layout),
  }
}
function without(panel: Panel, tab: Tab): Panel {
  const i = panel.tabs.findIndex((t) => same(t, tab))
  if (i < 0) return panel
  const tabs = panel.tabs.filter((t) => !same(t, tab))
  const selected = same(panel.selected, tab)
    ? (tabs[Math.min(i, tabs.length - 1)] ?? null)
    : panel.selected
  return { tabs, selected }
}
export function closeTab(layout: Layout, tab: Tab): Layout {
  const side = sideOf(layout, tab)
  return side ? { ...layout, [side]: without(layout[side], tab) } : layout
}
export function moveTab(layout: Layout, tab: Tab): Layout {
  const from = sideOf(layout, tab)
  if (!from) return layout
  const to = other(from)
  return {
    ...layout,
    [from]: without(layout[from], tab),
    [to]: { tabs: [...layout[to].tabs, tab], selected: tab },
    focused: to,
    solo: false,
  }
}
// A phone has no sides to arrange: the left is always chats, the right always
// resources. Each keeps what was last selected, and the one in front stays there.
export function byKind(layout: Layout): Layout {
  const home = (t: Tab): Side => (t.kind === 'chat' ? 'left' : 'right')
  if (sides.every((side) => layout[side].tabs.every((t) => home(t) === side))) return layout
  const facing = front(layout)
  const selected = [layout[facing].selected, layout[other(facing)].selected]
  const all = sides.flatMap((side) => layout[side].tabs)
  const panel = (side: Side): Panel => {
    const tabs = all.filter((t) => home(t) === side)
    return { tabs, selected: selected.find((t) => t && home(t) === side) ?? tabs.at(-1) ?? null }
  }
  return {
    ...layout,
    left: panel('left'),
    right: panel('right'),
    focused: selected[0] ? home(selected[0]) : layout.focused,
    solo: false,
  }
}
// An empty side takes no room: what is open fills the page until the person or
// an Agent puts something beside it.
export const front = (layout: Layout): Side =>
  layout[layout.focused].tabs.length || !layout[other(layout.focused)].tabs.length
    ? layout.focused
    : other(layout.focused)
export const bothOpen = (layout: Layout) => sides.every((side) => layout[side].tabs.length > 0)
export function isShown(layout: Layout, side: Side, single: boolean) {
  return single || layout.solo || !bothOpen(layout) ? front(layout) === side : true
}
export function onScreen(layout: Layout, tab: Tab, single: boolean) {
  const side = sideOf(layout, tab)
  return !!side && isShown(layout, side, single) && same(layout[side].selected, tab)
}
// The conversation a side keeps connected: the selected one, or the last used
// one behind a resource. An Agent that just presented something over its own
// chat must still reach the page. This bounds live conversations at two.
export function liveChat(panel: Panel, recent: string[]) {
  if (panel.selected?.kind === 'chat') return panel.selected.session
  const chats = panel.tabs.flatMap((t) => (t.kind === 'chat' ? t.session : []))
  return recent.find((id) => chats.includes(id)) ?? chats.at(-1)
}

// The bottom bar keeps its two names. A side that is out of view is switched
// to; one that is in view, or has nothing to show, opens its list.
export function barAction(layout: Layout, side: Side, single: boolean, open: boolean) {
  if (open) return 'close'
  return single && front(layout) !== side && layout[side].selected ? 'switch' : 'list'
}

const layoutKey = (viewer: string) => 'moe.workbench.layout.v1:' + viewer
export function restore(raw: string | null): Saved {
  let v: Partial<Saved> | null = null
  try {
    v = JSON.parse(raw || 'null')
  } catch {
    /* Disposable browser state. */
  }
  const saved: Partial<Layout> = v?.layout ?? {}
  const seen = new Set<string>()
  function panel(p: Panel | undefined): Panel {
    const tabs = (Array.isArray(p?.tabs) ? p.tabs : []).filter((t) => {
      if (
        !(t?.kind === 'chat' && uuid.test(t.session)) &&
        !(t?.kind === 'resource' && typeof t.view === 'string' && t.view)
      )
        return false
      const key = tabKey(t)
      return !seen.has(key) && seen.add(key)
    })
    const selected = p?.selected
    return {
      tabs,
      selected: (selected && tabs.find((t) => same(t, selected))) || tabs.at(-1) || null,
    }
  }
  return {
    layout: {
      left: panel(saved.left),
      right: panel(saved.right),
      focused: saved.focused === 'right' ? 'right' : 'left',
      width: clampWidth(Number(saved.width) || emptyLayout.width),
      solo: saved.solo === true,
    },
    seen: Number.isSafeInteger(v?.seen) ? v!.seen! : -1,
    recent: (Array.isArray(v?.recent) ? v.recent : []).filter((id) => uuid.test(id)),
  }
}
export const load = (viewer: string) => restore(localStorage.getItem(layoutKey(viewer)))
export function save(viewer: string, value: Saved) {
  localStorage.setItem(layoutKey(viewer), JSON.stringify(value))
}
export const clampWidth = (n: number) => Math.max(32, Math.min(68, n))
export const touch = (recent: string[], id: string) =>
  recent[0] === id ? recent : [id, ...recent.filter((x) => x !== id)].slice(0, 40)

// Apply the library to the desk: drop views that no longer resolve, then open
// what was presented to a connected work since the last sync. The sequence is a
// delivery cursor, not a request to reopen history. A work maps to whether its
// conversation is the one in front; only that one may bring a side into view.
export function deliver(saved: Saved, items: Presentation[], works: Map<string, boolean>): Saved {
  const available = new Set(items.filter((t) => !t.unavailable).map((t) => t.resource))
  let { layout, seen } = saved
  for (const side of sides)
    for (const tab of layout[side].tabs)
      if (tab.kind === 'resource' && !available.has(tab.view)) layout = closeTab(layout, tab)
  const latest = Math.max(0, seen, ...items.map((t) => t.seq))
  if (seen >= 0)
    for (const t of items)
      if (t.seq > seen && !t.directed && !t.refresh && t.scope && works.has(t.scope))
        if (available.has(t.resource))
          layout = openTab(layout, resourceTab(t.resource), works.get(t.scope))
  seen = latest
  return layout === saved.layout && seen === saved.seen ? saved : { ...saved, layout, seen }
}
