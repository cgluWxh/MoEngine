import { expect, test } from 'vitest'
import type { Presentation, Session } from './client'
import { libraryGroups } from './Library'
import { accessible, recommend, workOf } from './relations'
import { candidates } from './resourceChoices'
import { workspaceContents } from './WorkspaceWindow'

const app = {
  resource: 'quiz',
  seq: 1,
  id: 'invite',
  appId: 'site',
  name: 'quiz',
  title: 'Quiz',
  scope: 'A',
}
const session = (id: string, more: Partial<Session> = {}): Session => ({
  id,
  cwd: '/work',
  title: id,
  model: '',
  at: 1,
  ...more,
})

test('workspace groups by task, not shared app, path, open tabs or title', () => {
  const origin = session('A', { scope: 'A' })
  const dev = session('dev', { scope: 'A' })
  const doc: Presentation = { ...app, resource: 'notes', handler: 'text', seq: 3 }
  const result = workspaceContents('A', { items: [origin, dev, session('B', { scope: 'B' })] }, [
    app,
    { ...app, scope: 'B' },
    { ...app, scope: undefined, standalone: true },
    doc,
  ])
  expect(result.members).toEqual([origin, dev])
  expect(result.resources).toEqual([doc, app])
})

const a = { ...app, projectId: 'quiz', defaultData: true }
const c = { ...a, scope: 'C', resource: 'copy', defaultData: false }
const independent = { ...a, scope: undefined, standalone: true, resource: 'app:quiz' }
const file: Presentation = { ...app, scope: undefined, resource: 'file', handler: 'pdf' }
const items: Presentation[] = [a, c, independent, file]
const sessions = [
  session('A', { scope: 'A', at: 1 }),
  session('A2', { scope: 'A', at: 5 }),
  session('C', { scope: 'C', at: 9 }),
  session('draft', { discussionOf: 'A' }),
  session('ask', { about: 'file' }),
]

test('access follows the work or the prepared resource, never what is side by side', () => {
  const of = (id: string) => [...accessible(id, sessions, items)]
  expect(of('A')).toEqual(['quiz', 'app:quiz'])
  expect(of('draft')).toEqual(['quiz', 'app:quiz'])
  expect(of('C')).toEqual(['copy'])
  expect(of('ask')).toEqual(['file'])
  expect(of('unknown')).toEqual([])
  expect(workOf('ask', sessions)).toBe('')
})

test('material goes to the related chat used last, then its origin, else a new one', () => {
  const to = (t: Presentation, recent: string[]) => recommend(t, sessions, items, recent)?.id
  expect(to({ ...a, origin: 'A' }, ['C', 'A2', 'A'])).toBe('A2')
  expect(to({ ...a, origin: 'A' }, ['C'])).toBe('A')
  expect(to(independent, ['C', 'A'])).toBe('A')
  expect(to({ ...file, resource: 'unrelated' }, ['C', 'A'])).toBeUndefined()
  const archived = sessions.map((s) => ({ ...s, archived: true }))
  expect(recommend(a, archived, items, ['A'])).toBeUndefined()
})

test('library groups one resource, pinned first whatever its kind, keeping distinct uses', () => {
  const rows = candidates([
    { ...app, resource: 'use', resourceId: 'r1', appId: 'copy', lastShown: 9 },
    { ...independent, resourceId: 'r1', appId: 'site', lastShown: 1 },
    { ...app, resource: 'same', resourceId: 'r1', appId: 'site', lastShown: 8 },
    { ...file, resourceId: 'r2', lastShown: 5 },
    { ...file, resource: 'pinned', resourceId: 'r4', lastShown: 3, favorite: true },
    { ...independent, resource: 'app:b', resourceId: 'r3', appId: 'b', favorite: true },
  ])
  const ids = (hide: boolean) => libraryGroups(rows, hide).map((g) => g.map((x) => x.item.resource))
  expect(ids(false)).toEqual([['pinned'], ['app:b'], ['app:quiz', 'use'], ['file']])
  expect(ids(true)).toEqual([['app:quiz', 'use'], ['file']])
})
