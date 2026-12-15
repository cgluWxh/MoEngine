import { useMemo, useState } from 'react'
import { useOutletContext } from 'react-router'
import { Search } from 'lucide-react'
import { stripAnsi } from '@/api/ansi'
import { useLogs } from '@/api/hooks'
import type { AppInfo } from '@/api/types'
import { cn } from '@/ui/cn'
import { inputClass } from '@/ui/misc'
import { Switch } from '@/ui/Switch'
import { LogView } from './LogView'

export function LogsTab() {
  const app = useOutletContext<AppInfo>()
  const [follow, setFollow] = useState(true)
  const [wrap, setWrap] = useState(true)
  const [filter, setFilter] = useState('')
  const logs = useLogs(app.id, follow)

  const lines = useMemo(() => {
    const q = filter.trim().toLowerCase()
    const all = logs.data ?? []
    return q ? all.filter((l) => stripAnsi(l).toLowerCase().includes(q)) : all
  }, [logs.data, filter])

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="relative min-w-0 flex-1 basis-48">
          <Search className="pointer-events-none absolute top-1/2 left-3.5 size-4 -translate-y-1/2 text-muted" />
          <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="过滤日志" className={cn(inputClass, 'pl-10')} />
        </div>
        <label className="flex items-center gap-2 text-sm font-medium text-ink-soft">
          <Switch checked={follow} onCheckedChange={setFollow} aria-label="自动刷新" />
          自动刷新
        </label>
        <label className="flex items-center gap-2 text-sm font-medium text-ink-soft">
          <Switch checked={wrap} onCheckedChange={setWrap} aria-label="自动换行" />
          换行
        </label>
      </div>
      {logs.isError ? (
        <p className="rounded-2xl bg-danger-soft p-4 text-sm text-danger">{logs.error.message}</p>
      ) : (
        <LogView lines={logs.isPending ? [] : lines} wrap={wrap} empty={logs.isPending ? '读取中…' : filter ? '没有匹配的日志' : '（暂无日志）'} className="h-[calc(100dvh-24rem)] min-h-72 md:h-[calc(100dvh-22rem)]" />
      )}
      <p className="mt-2 px-1 text-xs text-muted">最近 500 行{filter && `，匹配 ${lines.length} 行`}</p>
    </div>
  )
}
