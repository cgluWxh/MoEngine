import { useEffect, useState } from 'react'
import type { Overview, QuotaWindow } from '@/chat/client'
import './quota.css'

export function Quota({ quota: q }: { quota: Overview['quota'] }) {
  function line(title: string, v: QuotaWindow | null) {
    const percent = v?.utilization == null ? null : Math.round(v.utilization * 100)
    const reset = v?.resetsAt ? new Date(v.resetsAt * (v.resetsAt < 1e12 ? 1000 : 1)).toLocaleString() : ''
    return (
      <section>
        <div>
          <span>{title}</span>
          <meter min={0} max={100} value={percent ?? 0} aria-label={title} />
          <span>{percent === null ? '—' : `${percent}%`}</span>
        </div>
        <small>{reset ? `重置：${reset}` : '重置时间未上报'}</small>
      </section>
    )
  }
  return (
    <div className="z-quota">
      <strong>订阅用量</strong>
      {line('5 小时', q.five_hour)}
      {line('7 天', q.seven_day)}
      <small>{q.at ? `更新于 ${new Date(q.at).toLocaleString()}` : '等待 Claude 上报'}</small>
    </div>
  )
}
export function QuotaRing({ quota: q, onOpen }: { quota?: Overview['quota']; onOpen?: () => void }) {
  const expires = (q?.at ?? 0) + 30 * 60_000
  const [expired, setExpired] = useState(0)
  useEffect(() => {
    const timer = window.setTimeout(() => setExpired(expires), Math.max(0, expires - Date.now()))
    return () => window.clearTimeout(timer)
  }, [expires])
  const available = !!q && expired !== expires && expires > Date.now() &&
    (q.five_hour?.utilization != null || q.seven_day?.utilization != null)
  function arc(start: number, length: number, quota: QuotaWindow | null) {
    const used = Math.max(0, Math.min(1, quota?.utilization ?? 0))
    return (
      <g transform={`rotate(${start} 16 16)`}>
        <circle
          cx="16"
          cy="16"
          r="13"
          pathLength="100"
          stroke="var(--brand-soft)"
          strokeDasharray={`${length} 100`}
        />
        <circle
          cx="16"
          cy="16"
          r="13"
          pathLength="100"
          stroke="currentColor"
          strokeDasharray={`${length * used} 100`}
        />
      </g>
    )
  }
  return (
    <div className={available ? 'quota-ring' : 'quota-ring quota-empty'}>
      <button
        type="button"
        aria-label={onOpen ? '本机设置与额度' : '订阅用量'}
        aria-describedby="quota-info"
        onClick={(e) => {
          if (!onOpen) return e.currentTarget.focus()
          e.currentTarget.blur()
          onOpen()
        }}
        onKeyDown={(e) => {
          if (e.key === 'Escape') e.currentTarget.blur()
        }}
      >
        <svg width="28" height="28" viewBox="0 0 32 32" fill="none" strokeWidth="3.5" aria-hidden="true">
          {arc(-131.4, 23, available ? q.five_hour : null)}
          <g transform="translate(32 0) scale(-1 1)">{arc(-41.4, 73, available ? q.seven_day : null)}</g>
          {!available && <path d="M5 27 27 5" stroke="var(--muted)" strokeWidth="2.5" strokeLinecap="round" />}
        </svg>
        <span>订阅用量</span>
      </button>
      <div id="quota-info" role="tooltip">
        {available ? <Quota quota={q} /> : <div className="z-quota">暂时没有最新用量，等待 Claude 上报</div>}
      </div>
    </div>
  )
}
