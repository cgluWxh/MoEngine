import { expect, test } from 'vitest'
import { related } from './shared'
import { workspaceContents } from './WorkspaceWindow'
import { libraryChoices, reconcile, toolAction } from './Workbench'

const app = {
  resource: 'quiz',
  seq: 1,
  id: 'invite',
  appId: 'site',
  name: 'quiz',
  title: 'Quiz',
  scope: 'A',
}
const empty = {
  chats: ['A'],
  id: 'A',
  mode: 'chat' as const,
  open: [],
  active: '',
  width: 54,
  seen: 0,
}

test('workspace groups by task, not shared app, path, open tabs or title', () => {
  const origin = { id: 'A', cwd: '/work', title: 'Task', model: '', at: 1 }
  const dev = { ...origin, id: 'dev', scope: 'A', kind: 'development' }
  const doc = { ...app, resource: 'notes', markdown: true, closed: true, seq: 3 }
  const result = workspaceContents('A', { items: [origin, dev, { ...origin, id: 'B' }] }, [
    app,
    { ...app, scope: 'B' },
    { ...app, standalone: true },
    doc,
  ])
  expect(result.members).toEqual([origin, dev])
  expect(result.resources).toEqual([doc, app])
})

test('automatic state follows the selected usage or standalone default-data associations', () => {
  const a = { ...app, projectId: 'quiz', defaultData: true }
  const b = { ...a, scope: 'B' }
  const c = { ...a, scope: 'C', defaultData: false }
  const independent = { ...a, scope: undefined, standalone: true }
  const items = [a, b, c, independent]
  expect(related(a, 'B', items)).toBe(false)
  expect(related(c, 'C', items)).toBe(true)
  expect(related(independent, 'A', items)).toBe(true)
  expect(related(independent, 'B', items)).toBe(true)
  expect(related(independent, 'C', items)).toBe(false)
  expect(related(independent, 'D', items)).toBe(false)
})

test('toolbar toggles lists, switching only to an existing opposite mobile surface', () => {
  expect(toolAction('apps', 'chats', 'chat', false)).toBe('apps')
  expect(toolAction('chat', undefined, undefined, false)).toBe('chats')
  expect(toolAction('apps', undefined, 'chat', false)).toBe('apps')
  expect(toolAction('chat', 'apps', 'apps', true)).toBe('switch')
  expect(toolAction('chat', undefined, 'chat', true)).toBe('chats')
  expect(toolAction('chat', 'chats', 'chat', true)).toBe('close')
})

test('home stars sort first without duplicating the default site or losing distinct usages', () => {
  const favorite = { ...app, standalone: true, favorite: true, resource: 'app:site', lastShown: 1 }
  const records = [
    { ...app, resource: 'dir1', appId: 'one', lastShown: 2 },
    { ...app, resource: 'dir2', appId: 'two', lastShown: 3 },
    { ...app, resource: 'doc', appId: 'doc', markdown: true, lastShown: 4 },
    app,
    favorite,
  ]
  const ids = (hide: boolean) => libraryChoices(records, hide).map((t) => t.resource)
  expect(ids(false)).toEqual(['app:site', 'doc', 'dir2', 'dir1'])
  expect(ids(true)).toEqual(['doc', 'dir2', 'dir1'])
  expect(ids(false)[0]).toBe('app:site')
})

test('directed show remains in history but polling never opens it on other pages', () => {
  const directed = { ...app, directed: true }
  const next = reconcile([directed], empty, 'A')
  expect(next.open).toEqual([])
  expect(next.seen).toBe(1)
  expect(reconcile([app], next, 'A').open).toEqual([])
})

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
