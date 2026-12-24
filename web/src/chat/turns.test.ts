import { expect, test } from 'vitest'
import type { Block } from './client'
import { clock, duration, turnEnds } from './turns'

const at = (s: number) => new Date(s * 1000).toISOString()
const block = (kind: Block['kind'], s: number, since?: number): Block => ({
  kind,
  text: '',
  at: at(s),
  since: since === undefined ? undefined : at(since),
})

test('each finished turn is timed on its last reply only', () => {
  const ends = turnEnds([
    block('assistant', 5), // Its question is on an earlier page.
    block('user', 10),
    block('assistant', 12),
    { ...block('user', 13), joined: true },
    block('tool', 13),
    block('assistant', 140),
    block('user', 200),
    block('assistant', 201),
    block('tool', 202), // Stopped here.
    block('user', 300),
    block('assistant', 310),
    block('tool', 7200, 7199), // Woken two hours later by a finished task.
    block('assistant', 7205),
    block('user', 8000),
  ])
  expect([...ends]).toEqual([
    [0, { ended: 5000, took: undefined }],
    [5, { ended: 140000, took: 130000 }],
    [10, { ended: 310000, took: 10000 }],
    [12, { ended: 7205000, took: 6000 }],
  ])
  expect(
    turnEnds([
      { kind: 'user', text: '' },
      { kind: 'assistant', text: '' },
    ]).size,
  ).toBe(0)
})

test('durations and times stay short', () => {
  expect([-5, 900, 59_999, 130_000, 3_780_000].map(duration)).toEqual([
    '0秒',
    '0秒',
    '59秒',
    '2分10秒',
    '1小时3分',
  ])
  const now = new Date(2026, 11, 24, 18).getTime()
  expect(clock(new Date(2026, 11, 24, 9, 5).getTime(), now)).toBe('09:05')
  expect(clock(new Date(2026, 11, 23, 15, 24).getTime(), now)).toBe('12月23日 15:24')
  expect(clock(new Date(2025, 0, 2, 0, 3).getTime(), now)).toBe('2025年1月2日 00:03')
})
