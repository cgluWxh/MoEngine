import { expect, test } from 'vitest'
import type { Presentation } from './client'
import {
  barAction,
  byKind,
  chatTab,
  closeTab,
  deliver,
  emptyLayout,
  isShown,
  liveChat,
  moveTab,
  openTab,
  resourceTab,
  restore,
  sideOf,
  sides,
  type Layout,
  type Tab,
} from './layout'

const A = '00000000-0000-4000-a000-000000000001'
const B = '00000000-0000-4000-a000-000000000002'
const open = (...tabs: Tab[]) => tabs.reduce((l, t) => openTab(l, t), emptyLayout)

test('new tabs use their default side; open ones are found where they are', () => {
  let l = open(chatTab(A), resourceTab('pdf'), resourceTab('typ'))
  expect([sideOf(l, chatTab(A)), sideOf(l, resourceTab('pdf'))]).toEqual(['left', 'right'])
  l = moveTab(l, resourceTab('typ'))
  expect(l.left.selected).toEqual(resourceTab('typ'))
  expect(l.right.selected).toEqual(resourceTab('pdf'))
  l = openTab(l, chatTab(A))
  const right = l.right
  l = openTab(l, resourceTab('typ'))
  expect(l.left).toEqual({ tabs: [chatTab(A), resourceTab('typ')], selected: resourceTab('typ') })
  expect(l.right).toBe(right)
  l = openTab(closeTab(l, resourceTab('typ')), resourceTab('typ'))
  expect(sideOf(l, resourceTab('typ'))).toBe('right')
})

test('any mix is allowed, including two chats; the last tab leaves an empty side', () => {
  let l = moveTab(open(chatTab(A), chatTab(B)), chatTab(B))
  expect([l.left.selected, l.right.selected]).toEqual([chatTab(A), chatTab(B)])
  l = moveTab(l, chatTab(A))
  expect(l.left).toEqual({ tabs: [], selected: null })
  expect(l.right.tabs).toEqual([chatTab(B), chatTab(A)])
  l = closeTab(l, chatTab(A))
  expect(l.right.selected).toEqual(chatTab(B))
  expect(l.left.tabs).toEqual([])
})

test('a chat covered by a resource stays connected; other background chats do not', () => {
  const l = moveTab(open(chatTab(A), chatTab(B), resourceTab('pdf')), resourceTab('pdf'))
  expect(liveChat(l.left, [A, B])).toBe(A)
  expect(liveChat(l.left, [])).toBe(B)
  expect(liveChat(l.right, [A])).toBeUndefined()
})

test('phone bar keeps its two names whatever each side holds', () => {
  let l = moveTab(open(chatTab(A), resourceTab('pdf')), resourceTab('pdf'))
  l = moveTab(l, chatTab(A))
  expect(l.focused).toBe('right')
  expect(barAction(l, 'left', true, false)).toBe('switch')
  expect(barAction(l, 'right', true, false)).toBe('list')
  expect(barAction(l, 'right', true, true)).toBe('close')
  expect(barAction(closeTab(l, resourceTab('pdf')), 'left', true, false)).toBe('list')
  expect(barAction(l, 'left', false, false)).toBe('list')
  expect([isShown(l, 'left', true), isShown(l, 'left', false)]).toEqual([false, true])
})

test('a phone keeps chats left and resources right, with the same view in front', () => {
  const plain = open(chatTab(A), resourceTab('pdf'))
  expect(byKind(plain)).toBe(plain)
  // The pdf covers chat A on the left; chat B is alone on the right.
  let l = moveTab(open(chatTab(A), resourceTab('typ'), resourceTab('pdf')), resourceTab('pdf'))
  l = moveTab(openTab(l, chatTab(B), false), chatTab(B))
  l = byKind(openTab(l, resourceTab('pdf')))
  expect(l.left).toEqual({ tabs: [chatTab(A), chatTab(B)], selected: chatTab(B) })
  expect(l.right.tabs).toEqual([resourceTab('pdf'), resourceTab('typ')])
  expect([l.right.selected, l.focused]).toEqual([resourceTab('pdf'), 'right'])
  expect(byKind(l)).toBe(l)
})

test('an empty side takes no room, and its phone button opens the list', () => {
  const shown = (l: Layout, single: boolean) => sides.filter((side) => isShown(l, side, single))
  const chat = open(chatTab(A))
  expect([shown(chat, false), shown(chat, true)]).toEqual([['left'], ['left']])
  expect(barAction(chat, 'right', true, false)).toBe('list')
  // Presented beside the chat without taking the focus.
  const both = openTab(chat, resourceTab('pdf'), false)
  expect([shown(both, false), shown(both, true)]).toEqual([['left', 'right'], ['left']])
  // Closing the focused side leaves the other one, not an empty page.
  const pdf = closeTab(both, chatTab(A))
  expect([shown(pdf, false), shown(pdf, true)]).toEqual([['right'], ['right']])
  expect(barAction(pdf, 'left', true, false)).toBe('list')
})

test('reload keeps valid order and side, and drops damaged or repeated tabs', () => {
  const l = moveTab(open(chatTab(A), resourceTab('pdf'), resourceTab('typ')), resourceTab('typ'))
  const raw = JSON.parse(JSON.stringify({ layout: l, seen: 4, recent: [A, 'x'] }))
  raw.layout.right.tabs.push(chatTab(A), { kind: 'chat', session: '../x' }, null)
  const saved = restore(JSON.stringify(raw))
  expect(saved.layout).toEqual(l)
  expect([saved.seen, saved.recent]).toEqual([4, [A]])
  for (const bad of [null, '{', '[]', '{"layout":{"left":1}}'])
    expect(restore(bad).layout).toEqual(emptyLayout)
})

const shown = { resource: 'quiz', seq: 1, scope: A } as Presentation
test('presentations open once, for connected works, and never move or replay', () => {
  const base = { layout: open(chatTab(A)), seen: 0, recent: [] }
  const works = new Map([[A, true]])
  const first = deliver(base, [shown], works)
  expect(first.layout.right.selected).toEqual(resourceTab('quiz'))
  expect(deliver(first, [shown], works)).toBe(first)
  const closed = { ...first, layout: closeTab(first.layout, resourceTab('quiz')) }
  expect(deliver(closed, [shown], works)).toBe(closed)
  expect(deliver({ ...base, seen: -1 }, [shown], works).layout.right.tabs).toEqual([])
  for (const quiet of [{ directed: true }, { refresh: true }, { scope: B }, { unavailable: true }])
    expect(deliver(base, [{ ...shown, ...quiet }], works)).toEqual({ ...base, seen: 1 })
  const moved = { ...first, layout: moveTab(first.layout, resourceTab('quiz')) }
  const again = deliver(moved, [{ ...shown, seq: 2 }], works)
  expect(sideOf(again.layout, resourceTab('quiz'))).toBe('left')
  // The other, hidden chat may fill its side but not take over a phone.
  expect(deliver(base, [shown], new Map([[A, false]])).layout.focused).toBe('left')
  expect(deliver(first, [{ ...shown, unavailable: true }], works).layout.right.tabs).toEqual([])
})
