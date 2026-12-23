import { expect, test, vi } from 'vitest'
import { fold, seek } from '../../../core/internal/lite/preinstalled/pdf-reader/web/find.js'

test('PDF phrase matches across runs, whitespace and ligatures', () => {
  const offsets = []
  expect(fold('A \nﬁle', offsets)).toBe('afile')
  expect(offsets).toEqual([0, 3, 3, 4, 5])
  expect(fold('中文\n断行')).toBe('中文断行')
})
test('find stops on the first hit, navigates within a page and wraps', async () => {
  const load = vi.fn(async (page) => (page === 1 ? 'xyxy' : ''))
  const check = () => {}
  const first = await seek(5000, 5000, 'xy', false, undefined, load, check)
  expect(load.mock.calls).toEqual([[5000], [1]])
  expect(first).toEqual({ page: 1, at: 0, term: 'xy' })
  const next = await seek(5000, 1, 'xy', false, first, load, check)
  expect(next?.at).toBe(2)
  expect(await seek(5000, 1, 'xy', true, next, load, check)).toEqual(first)
  expect(await seek(1, 1, 'xy', true, first, load, check)).toEqual(next)
  expect(await seek(2, 1, 'missing', false, undefined, load, check)).toBeUndefined()
})
test('a superseded request cannot use a late hit', async () => {
  let cancelled = false
  await expect(
    seek(
      3,
      1,
      'x',
      false,
      undefined,
      async () => {
        cancelled = true
        return 'x'
      },
      () => {
        if (cancelled) throw Error('cancelled')
      },
    ),
  ).rejects.toThrow('cancelled')
})
