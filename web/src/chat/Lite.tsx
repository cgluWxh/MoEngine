import { useEffect, useState } from 'react'
import { useLocation } from 'react-router'
import { ConsoleFrame } from '@/layout/ConsoleFrame'
import { useQuery } from '@tanstack/react-query'
import { Archive, ArchiveRestore, LogOut, Pin, PinOff, Plus, Search } from 'lucide-react'
import { client, displayPath, type Overview, type QuotaWindow } from './client'
import { Workbench, type Surface, type ListProps } from './Workbench'
import { DirectoryPicker } from './DirectoryPicker'
import './lite.css'

function Quota({ quota: q }: { quota: Overview['quota'] }) {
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
function QuotaRing() {
  const { data } = useQuery({
    queryKey: [client.base, 'sessions'],
    queryFn: client.list,
    refetchInterval: (query) => (query.state.data?.items.some((s) => s.running) ? 30_000 : false),
  })
  const q = data?.quota
  const expires = (q?.at ?? 0) + 30 * 60_000
  const [expired, setExpired] = useState(0)
  useEffect(() => {
    const timer = window.setTimeout(() => setExpired(expires), Math.max(0, expires - Date.now()))
    return () => window.clearTimeout(timer)
  }, [expires])
  const available = !!q && expired !== expires && expires > Date.now()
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
        aria-label="订阅用量"
        aria-describedby="quota-info"
        onClick={(e) => e.currentTarget.focus()}
        onKeyDown={(e) => {
          if (e.key === 'Escape') e.currentTarget.blur()
        }}
      >
        <svg width="28" height="28" viewBox="0 0 32 32" fill="none" strokeWidth="3.5" aria-hidden="true">
          {arc(-131.4, 23, available ? q.five_hour : null)}
          <g transform="translate(32 0) scale(-1 1)">{arc(-41.4, 73, available ? q.seven_day : null)}</g>
        </svg>
        <span>订阅用量</span>
      </button>
      <div id="quota-info" role="tooltip">
        {available ? <Quota quota={q} /> : <div className="z-quota">暂时没有最新用量，等待 Claude 上报</div>}
      </div>
    </div>
  )
}
function SessionList({ id, data, refresh, pick, create }: ListProps) {
  const [search, setSearch] = useState(''),
    [archive, setArchive] = useState(false),
    [failure, fail] = useState('')
  const [expanded, expand] = useState<Record<string, boolean>>({})
  const current = data?.items.find((s) => s.id === id)
  useEffect(() => {
    const scope = current?.scope
    if (scope) expand((old) => ({ ...old, [scope]: true }))
    const frame = requestAnimationFrame(() =>
      document.querySelector('.session-items > .current')?.scrollIntoView({ block: 'nearest' }),
    )
    return () => cancelAnimationFrame(frame)
  }, [current?.scope, id])
  const groups = new Map<string, Overview['items']>()
  for (const s of data.items) {
    if (Boolean(s.archived) !== archive) continue
    const key = (s.group && s.scope) || s.id
    const group = groups.get(key) ?? []
    group.push(s)
    groups.set(key, group)
  }
  const items = [...groups.values()].filter((group) =>
    group.some((s) =>
      [s.group, s.resources, s.title, s.cwd].join(' ').toLowerCase().includes(search.trim().toLowerCase()),
    ),
  )
  function flag(id: string, action: string) {
    void client
      .control(id, action)
      .then(refresh)
      .catch((e) => fail(e.message))
  }
  return (
    <aside className="sessions">
      <header>
        <strong>对话</strong>
        <button className="z-primary" onClick={create}>
          <Plus size={16} />
          新对话
        </button>
      </header>
      <label>
        <Search size={15} />
        <input
          placeholder="搜索工作区、对话、应用或目录"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
      </label>
      {failure && <div className="z-error">{failure}</div>}
      <div className="session-items">
        {items.flatMap((group) => {
          const first = group[0],
            key = first.scope || first.id
          const show = !!search || expanded[key]
          const header = first.group
            ? [
                <button
                  className="group-heading"
                  key={'group:' + key}
                  aria-expanded={!!show}
                  onClick={() => expand({ ...expanded, [key]: !show })}
                >
                  {show ? '▾' : '▸'} {first.group} · {group.length}
                  {group.some((s) => s.running) ? ' · 运行中' : ''}
                </button>,
              ]
            : []
          if (first.group && !show) return header
          return [
            ...header,
            ...group.map((s) => (
              <div key={s.id} className={(id === s.id ? 'current' : '') + (s.group ? ' member' : '')}>
                <button onClick={() => pick(s.id)} title={s.title + '\n' + s.cwd}>
                  <strong>
                    {s.running ? <i /> : s.failed ? '! ' : s.pinned ? <Pin size={13} /> : null}
                    {s.id !== id && Number(localStorage.getItem('zerg.read:' + s.id) || s.at) < s.at
                      ? '● '
                      : ''}
                    {s.title || '新对话'}
                  </strong>
                  <small>
                    {s.kind === 'development' ? '开发 · ' : s.kind === 'discussion' ? '讨论 · ' : ''}
                    {s.draft ? '草稿 · ' : ''}
                    {displayPath(s.cwd || data.directory, data.home)}
                  </small>
                </button>
                <div>
                  {!archive && (
                    <button
                      title={s.pinned ? '取消置顶' : '置顶'}
                      onClick={() => flag(s.id, s.pinned ? 'clear' : 'pin')}
                    >
                      {s.pinned ? <PinOff size={14} /> : <Pin size={14} />}
                    </button>
                  )}
                  <button
                    title={archive ? '恢复' : '归档'}
                    onClick={() => flag(s.id, archive ? 'clear' : 'archive')}
                  >
                    {archive ? <ArchiveRestore size={14} /> : <Archive size={14} />}
                  </button>
                </div>
              </div>
            )),
          ]
        })}
        {!items.length && <p>{search ? '没有匹配的会话' : archive ? '还没有归档' : '还没有对话'}</p>}
      </div>
      <button className="archive-link" onClick={() => setArchive(!archive)}>
        <Archive size={15} />
        {archive ? '返回最近对话' : '已归档'}
      </button>
    </aside>
  )
}
async function logoutLocal() {
  await fetch('/logout', { method: 'POST' })
  location.replace('/login')
}

function Preferences() {
  const { data, error, refetch } = useQuery({ queryKey: [client.base, 'sessions'], queryFn: client.list })
  const [failure, fail] = useState('')
  return (
    <div className="z-page">
      <h1>本机设置</h1>
      <h2>新对话的默认工作目录</h2>
      <p>已有对话仍在它原来的目录中继续。请选择可信任的目录，Claude Code 将以 Auto 模式工作。</p>
      {data && (
        <DirectoryPicker
          api={client}
          overview={data}
          value={data.directory}
          onChange={(path) => {
            fail('')
            void client
              .setDir(path)
              .then(() => refetch())
              .catch((e) => fail(e.message))
          }}
        />
      )}
      <p className="z-error">{failure || error?.message}</p>
      {data && <Quota quota={data.quota} />}
      <button className="z-primary" onClick={logoutLocal}>
        <LogOut size={16} />
        退出本机登录
      </button>
    </div>
  )
}
export default function Lite() {
  const { pathname } = useLocation()
  const [surface, setSurface] = useState<Surface>()
  const settings = pathname === '/settings'
  const route = pathname.startsWith('/chat/') ? pathname.slice(6) : ''
  function toggle(side: 'apps' | 'chat') {
    return (e: React.MouseEvent<HTMLAnchorElement>) => {
      if (settings || !surface || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey || e.button !== 0) return
      e.preventDefault()
      surface[side]()
    }
  }
  return (
    <ConsoleFrame
      workspace
      account={{ name: '本机', local: true, logout: logoutLocal }}
      chat={{
        quota: <QuotaRing />,
        mode: settings ? undefined : surface?.mode,
        apps: toggle('apps'),
        onClick: toggle('chat'),
      }}
    >
      <main className="zerg">
        <div className="workbench-host" hidden={settings}>
          <Workbench route={route} surface={setSurface} list={(props) => <SessionList {...props} />} />
        </div>
        {settings && <Preferences />}
      </main>
    </ConsoleFrame>
  )
}
