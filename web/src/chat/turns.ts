import type { Block } from './client'

export type TurnEnd = { ended: number; took?: number }

// When each finished turn ended and how long it took, by the index of its last
// reply. A turn whose beginning is not loaded yet has no duration, and one that
// stopped before a reply is left out.
export function turnEnds(blocks: Block[]): Map<number, TurnEnd> {
  const ends = new Map<number, TurnEnd>()
  let start: number | undefined, last: number | undefined
  function finish() {
    const b = last === undefined ? undefined : blocks[last]
    const ended = Date.parse(b?.at ?? '')
    if (b?.kind !== 'assistant' || Number.isNaN(ended)) return
    ends.set(last!, { ended, took: start === undefined ? undefined : Math.max(0, ended - start) })
  }
  blocks.forEach((b, i) => {
    if ((b.kind === 'user' && !b.joined) || b.since) {
      finish()
      const at = Date.parse((b.kind === 'user' ? b.at : b.since) ?? '')
      start = Number.isNaN(at) ? undefined : at
      last = undefined
    }
    if (b.kind === 'assistant' || b.kind === 'tool') last = i
  })
  finish()
  return ends
}

export function duration(ms: number) {
  const s = Math.max(0, Math.floor(ms / 1000))
  if (s < 60) return `${s}秒`
  const m = Math.floor(s / 60)
  return m < 60 ? `${m}分${s % 60}秒` : `${Math.floor(m / 60)}小时${m % 60}分`
}

// The day only when it is not today, the year only when it is not this one.
export function clock(at: number, now = Date.now()) {
  const d = new Date(at),
    today = new Date(now)
  const time = d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
  if (d.toDateString() === today.toDateString()) return time
  const day = `${d.getMonth() + 1}月${d.getDate()}日 ${time}`
  return d.getFullYear() === today.getFullYear() ? day : `${d.getFullYear()}年${day}`
}
