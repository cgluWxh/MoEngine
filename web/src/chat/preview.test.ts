import { expect, test } from 'vitest'
import { messagePreview } from './preview'
import { mergeHistory } from './useConversation'
import type { History } from './client'

test('preview stops before hidden objects and closes a partial code block', () => {
  const code = '```js\n' + 'x()\n'.repeat(80) + '```\n![hidden](/_moe/localfiles/x.png)'
  expect(messagePreview(code, 4)).toBe('```js\nx()\nx()\nx()\n```')
  expect(messagePreview('abc\n'.repeat(10) + '$x$\n![pic](url)', 10)).toBe(
    'abc\n'.repeat(10).trim(),
  )
  expect(messagePreview('$$a\n+ b$$\nnext', 3)).toBe('$$a\n+ b$$')
  expect(messagePreview('a'.repeat(50) + '[file](very-long-url)', 1)).toBe('a'.repeat(50))
  expect(messagePreview('x'.repeat(5000), 10)).toHaveLength(550)
})

test('a new turn keeps older pages and never re-folds a visible reply', () => {
  const history = (before: number, end: number) =>
    ({
      page: {
        before,
        end,
        items: Array.from({ length: end - before }, (_, i) => ({
          offset: before + i,
          kind: (before + i) % 2 ? 'assistant' : 'user',
          text: 'msg',
        })),
      },
    }) as History
  const initial = mergeHistory(undefined, history(2, 8))
  expect(initial.page.items[1].preview).toBe(true)
  expect(initial.page.items.at(-1)?.preview).toBe(false)
  const next = mergeHistory(initial, history(6, 10))
  expect(next.page.before).toBe(2)
  expect(next.page.items.map((b) => b.offset)).toEqual([2, 3, 4, 5, 6, 7, 8, 9])
  expect(next.page.items[5]).toBe(initial.page.items[5])
  expect(mergeHistory(next, history(6, 10)).page.items).toBe(next.page.items)
})
