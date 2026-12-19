import { expect, test } from 'vitest'
import { reconcile } from './Workbench'

const app = { resource: 'quiz', seq: 1, id: 'invite', appId: 'site', name: 'quiz', title: 'Quiz', scope: 'A' }
const empty = { chats: ['A'], id: 'A', mode: 'chat' as const, open: [], active: '', width: 54, seen: 0 }

test('dismissal is device-local and refresh is not another invitation', () => {
  const desktop = reconcile([app], empty, 'A')
  expect(desktop.active).toBe('quiz')
  const phone = { ...empty, seen: 1 }
  expect(reconcile([app], phone, 'A')).toEqual(phone)
  const update = [{ ...app, seq: 2, id: 'change', refresh: true }]
  expect(reconcile(update, phone, 'A').open).toEqual([])
  expect(reconcile(update, desktop, 'A').open).toEqual(['quiz'])
  const invite = [{ ...app, seq: 3, id: 'another' }]
  expect(reconcile(invite, phone, 'A').mode).toBe('split')
  expect(reconcile(invite, desktop, 'A').open).toEqual(['quiz'])
})

test('switching tasks keeps the app; unrelated presentations cannot take focus', () => {
  const a = reconcile([app], empty, 'A')
  const b = { ...a, id: 'B', chats: ['A', 'B'] }
  const library = [app, { ...app, scope: 'B', resource: 'second', seq: 2 }]
  expect(reconcile([app], b, 'B')).toEqual(b)
  expect(reconcile(library, a, 'A').active).toBe('quiz')
  const shown = reconcile(library, b, 'B')
  expect(shown.open).toEqual(['quiz', 'second'])
  expect(reconcile(library, shown, 'A').active).toBe('second')
})
