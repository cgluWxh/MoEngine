import { expect, test } from 'vitest'
import { resourceChoices, resourceQuery } from './resourceChoices'
import { pack, draftParts } from './attachments'
import type { Presentation } from './client'

test('resource query requires an isolated trigger', () => {
  for (const text of ['A&B', 'https://example.test/?a&b', 'a &&', 'x &>log', '&a b'])
    expect(resourceQuery(text)).toBeUndefined()
  expect(resourceQuery('请看 &论文.pdf')).toBe('论文.pdf')
})
test('draft retains two distinct sources and one generic tool; duplicate files collapse', () => {
  const app = { name: 'quiz', resourceId: 'res_q', referenceVersion: 'v' } as Presentation
  const file = { name: 'report.pdf', resourceId: 'res_f', handler: 'pdf' } as Presentation
  const parts = resourceChoices(
    [
      { ...app, standalone: true },
      { ...app, resource: 'first' },
      { ...app, resource: 'second' },
      file,
      file,
    ],
    undefined,
    '',
  )
  expect(parts.map((a) => a.reference?.usageId)).toEqual([undefined, 'first', 'second', undefined])
  expect(draftParts(pack(parts))).toEqual(parts)
})
