import { expect, test } from 'vitest'
import { resourceChoices, resourceQuery } from './resourceChoices'
import { pack, draftParts } from './attachments'
import type { Presentation, Session } from './client'

const app = {
  name: 'm-1234567890',
  title: '题库',
  path: '/home/me/Study/quiz.html',
  resourceId: 'res_q',
  resource: 'app:q',
  standalone: true,
  referenceVersion: 'v',
} as Presentation
const first = {
  ...app,
  standalone: false,
  resource: 'first',
  scope: 'a',
  referenceVersion: 'v1',
  lastShown: 30,
}
const second = { ...first, resource: 'second', scope: 'b', referenceVersion: 'v2', lastShown: 10 }
const file = {
  name: 'image.jpg',
  path: '/home/me/Pictures/image.jpg',
  resource: 'photo',
  resourceId: 'res_f',
  handler: 'image-viewer',
  lastShown: 50,
} as Presentation
const overview = {
  home: '/home/me',
  items: [
    { id: 'a', title: '期中' },
    { id: 'b', group: '期末' },
  ] as Session[],
}
const items = [app, first, second, file, { ...file, resource: 'duplicate' }]

test('resource query requires an isolated trigger and supports directories', () => {
  for (const text of ['A&B', 'https://example.test/?a&b', 'a &&', 'x &>log', '&a b'])
    expect(resourceQuery(text)).toBeUndefined()
  expect(resourceQuery('请看 &论文.pdf')).toBe('论文.pdf')
  expect(resourceQuery('&~/Study/quiz')).toBe('~/Study/quiz')
  expect(resourceQuery('&C:\\Users\\me')).toBe('C:\\Users\\me')
})
test('closed resources use the generic target, even when found by historical title', () => {
  const rows = resourceChoices(items, overview, '')
  expect(rows.map((r) => r.title)).toEqual(['image.jpg', '题库'])
  expect(rows.map((r) => r.detail)).toEqual(['~/Pictures', '~/Study/quiz.html'])
  expect(rows.map((r) => r.card.text)).toEqual(['image.jpg', '题库'])
  expect(resourceChoices(items, overview, '期末')[0].card.reference).toEqual({
    resourceId: 'res_q',
    version: 'v',
  })
  expect(resourceChoices(items, overview, 'pictures/')[0].title).toBe('image.jpg')
})
test('two open sources stay distinct and sort ahead of closed resources', () => {
  const open = ['second', 'first']
  const rows = resourceChoices(items, overview, '', open)
  expect(rows.map((r) => r.owner)).toEqual(['期末', '期中', undefined])
  const parts = rows.map((r) => r.card)
  expect(parts.map((a) => a.reference?.usageId)).toEqual(['second', 'first', undefined])
  expect(parts.map((a) => a.reference?.version)).toEqual(['v2', 'v1', undefined])
  expect(draftParts(pack(parts))).toEqual(parts)
  expect(resourceChoices(items, overview, '期中', open).map((r) => r.title)).toEqual(['题库'])
})
test('rank open tabs before limiting results, even when the file has multiple uses', () => {
  const closed = Array.from({ length: 50 }, (_, i) => ({
    ...file,
    resource: `x${i}`,
    resourceId: `res_${i}`,
    lastShown: 100,
  }))
  const rows = resourceChoices([...closed, ...items], overview, '', [
    'second',
    'duplicate',
    'photo',
  ])
  expect(rows).toHaveLength(40)
  expect(rows[0].card.reference?.usageId).toBe('second')
  expect(rows[1].rank).toBe(1)
  expect(rows[2].rank).toBeUndefined()
})
