import { useState } from 'react'
import { useOutletContext } from 'react-router'
import { CheckCircle2, ChevronRight, History, Loader2, XCircle } from 'lucide-react'
import { fullTime, shortCommit, timeAgo } from '@/api/format'
import { useDeploys } from '@/api/hooks'
import type { AppInfo, Deploy } from '@/api/types'
import { Card } from '@/ui/Card'
import { EmptyState, Skeleton } from '@/ui/misc'
import { DeployLogModal } from './DeployLogModal'

const sources: Record<Deploy['source'], string> = { git: 'git 部署', pull: 'git 更新', upload: '上传部署' }

function StatusIcon({ status }: { status: Deploy['status'] }) {
  if (status === 'running') return <Loader2 className="size-5 shrink-0 animate-spin text-warn" />
  if (status === 'success') return <CheckCircle2 className="size-5 shrink-0 text-ok" />
  return <XCircle className="size-5 shrink-0 text-danger" />
}

export function DeploysTab() {
  const app = useOutletContext<AppInfo>()
  const deploys = useDeploys(app.id)
  const [open, setOpen] = useState<number | null>(null)

  if (app.external) {
    return (
      <Card>
        <EmptyState title="外部应用没有部署" hint="它的文件由你手动管理，更新程序后重启即可。" />
      </Card>
    )
  }
  return (
    <div>
      {deploys.isPending ? (
        <Skeleton className="h-40" />
      ) : (deploys.data ?? []).length === 0 ? (
        <Card>
          <EmptyState icon={<History className="size-7" />} title="还没有部署记录" hint="用 moe deploy 发布后，每次部署都会出现在这里。" />
        </Card>
      ) : (
        <Card className="divide-y divide-line overflow-hidden">
          {(deploys.data ?? []).map((d) => (
            <button key={d.id} type="button" onClick={() => setOpen(d.id)} className="flex min-h-16 w-full cursor-pointer items-center gap-3 px-4 py-3 text-left transition-colors hover:bg-surface-2 active:bg-brand-soft/60">
              <StatusIcon status={d.status} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-x-2 text-sm font-semibold">
                  <span>#{d.id}</span>
                  <span>{sources[d.source] ?? d.source}</span>
                  {d.commit && <span className="font-mono text-xs font-normal text-muted">{shortCommit(d.commit)}</span>}
                </div>
                <div className="mt-0.5 text-xs text-muted" title={fullTime(d.created_at)}>
                  {timeAgo(d.created_at)}
                </div>
                {d.status === 'failed' && d.error && <div className="mt-1 line-clamp-2 text-[13px] break-words text-danger">{d.error}</div>}
              </div>
              <ChevronRight className="size-4 shrink-0 text-muted" />
            </button>
          ))}
        </Card>
      )}
      <DeployLogModal appId={app.id} deployId={open} onClose={() => setOpen(null)} />
    </div>
  )
}
