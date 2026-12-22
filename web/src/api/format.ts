/** 把时间格式化成“刚刚 / 3 分钟前 / 昨天 14:03 / 12月3日”这种。接受 ISO 字符串或 Unix 秒。 */
export function timeAgo(value: string | number | undefined | null, now = Date.now()): string {
  const date = toDate(value)
  if (!date) return '—'
  const seconds = Math.round((now - date.getTime()) / 1000)
  if (seconds < 45) return '刚刚'
  if (seconds < 3600) return `${Math.round(seconds / 60)} 分钟前`
  if (seconds < 86400) return `${Math.round(seconds / 3600)} 小时前`
  const days = Math.floor(seconds / 86400)
  if (days === 1) return `昨天 ${clock(date)}`
  if (days < 7) return `${days} 天前`
  const sameYear = date.getFullYear() === new Date(now).getFullYear()
  return `${sameYear ? '' : date.getFullYear() + '年'}${date.getMonth() + 1}月${date.getDate()}日`
}

export function toDate(value: string | number | undefined | null): Date | null {
  if (value === undefined || value === null || value === '' || value === 0) return null
  if (typeof value === 'string' && value.startsWith('0001')) return null
  const date = typeof value === 'number' ? new Date(value * 1000) : new Date(value)
  return Number.isNaN(date.getTime()) ? null : date
}

export const clock = (date: Date) =>
  `${String(date.getHours()).padStart(2, '0')}:${String(date.getMinutes()).padStart(2, '0')}`

export function fullTime(value: string | number | undefined | null): string {
  const date = toDate(value)
  return date ? date.toLocaleString() : '—'
}

/** 按“今天 / 昨天 / 日期”分组用的标题。 */
export function dayLabel(date: Date, now = new Date()): string {
  const start = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const diff = Math.round((start(now) - start(date)) / 86400000)
  if (diff === 0) return '今天'
  if (diff === 1) return '昨天'
  return `${date.getFullYear() === now.getFullYear() ? '' : date.getFullYear() + '年'}${date.getMonth() + 1}月${date.getDate()}日`
}

export const shortCommit = (commit?: string) => (commit ? commit.slice(0, 7) : '')

/** 只接受 http(s) 链接，其他（javascript: 等）不当链接显示。 */
export function safeUrl(raw: unknown): string | null {
  if (typeof raw !== 'string' || !raw.trim()) return null
  try {
    const url = new URL(raw, globalThis.location?.origin ?? 'http://localhost')
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : null
  } catch {
    return null
  }
}
