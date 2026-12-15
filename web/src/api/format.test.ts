import { describe, expect, it } from 'vitest'
import { dayLabel, safeUrl, shortCommit, timeAgo, toDate } from './format'

const now = new Date(2026, 11, 15, 12, 0, 0).getTime()

describe('timeAgo', () => {
  it('formats relative times', () => {
    expect(timeAgo(new Date(now - 10_000).toISOString(), now)).toBe('刚刚')
    expect(timeAgo(new Date(now - 5 * 60_000).toISOString(), now)).toBe('5 分钟前')
    expect(timeAgo(new Date(now - 3 * 3600_000).toISOString(), now)).toBe('3 小时前')
    expect(timeAgo(new Date(now - 3 * 86400_000).toISOString(), now)).toBe('3 天前')
    expect(timeAgo(new Date(now - 30 * 86400_000).toISOString(), now)).toBe('11月15日')
  })
  it('accepts unix seconds and empty values', () => {
    expect(timeAgo(Math.floor(now / 1000) - 120, now)).toBe('2 分钟前')
    expect(timeAgo(undefined)).toBe('—')
    expect(timeAgo('0001-01-01T00:00:00Z')).toBe('—')
    expect(toDate(0)).toBeNull()
  })
})

describe('dayLabel', () => {
  it('groups by day', () => {
    const today = new Date(now)
    expect(dayLabel(today, today)).toBe('今天')
    expect(dayLabel(new Date(now - 86400_000), today)).toBe('昨天')
    expect(dayLabel(new Date(2026, 10, 3), today)).toBe('11月3日')
  })
})

describe('helpers', () => {
  it('only accepts http links', () => {
    expect(safeUrl('https://example.com/a')).toBe('https://example.com/a')
    expect(safeUrl('javascript:alert(1)')).toBeNull()
    expect(safeUrl('')).toBeNull()
    expect(safeUrl(5)).toBeNull()
  })
  it('shortens commits', () => {
    expect(shortCommit('0123456789abcdef')).toBe('0123456')
    expect(shortCommit(undefined)).toBe('')
  })
})
