import { useState } from 'react'
import { Link, NavLink, Outlet, useNavigate, useParams } from 'react-router'
import { motion } from 'motion/react'
import { ChevronLeft, Copy, ExternalLink, GitPullRequestArrow, Play, RotateCw, Settings2, Square } from 'lucide-react'
import { ApiError } from '@/api/client'
import { appApi, useApp, useAppTask } from '@/api/hooks'
import type { AppInfo } from '@/api/types'
import { ActionMenu, type MenuItem } from '@/ui/ActionMenu'
import { Button } from '@/ui/Button'
import { Card } from '@/ui/Card'
import { cn } from '@/ui/cn'
import { copyText, EmptyState, Skeleton } from '@/ui/misc'
import { appLook, Chip, StatusBadge } from '@/ui/StatusBadge'
import { toast } from '@/ui/toast'
import { wheelSideways } from '@/ui/wheelSideways'
import { DeployLogModal } from './DeployLogModal'
import { isRunning, KIND_LABELS } from './helpers'

const tabs = [
  { to: '', label: '概览', end: true },
  { to: 'logs', label: '日志' },
  { to: 'deploys', label: '部署' },
  { to: 'settings', label: '设置' },
]

function Actions({ app }: { app: AppInfo }) {
  const navigate = useNavigate()
  const { busy, run } = useAppTask(app.id)
  const [deployId, setDeployId] = useState<number | null>(null)
  const running = isRunning(app)
  const canOpen = !!app.url && app.enabled && !app.load_failed

  const menu: MenuItem[] = []
  if (app.managed && app.enabled && running) {
    menu.push({ label: '停止', icon: <Square className="size-4" />, onSelect: () => run('stop', () => appApi.action(app.id, 'stop'), '已停止') })
  }
  if (app.url) {
    menu.push({
      label: '复制地址',
      icon: <Copy className="size-4" />,
      onSelect: async () => ((await copyText(app.url)) ? toast('已复制') : toast.error('复制失败')),
    })
  }
  menu.push({ label: '应用设置', icon: <Settings2 className="size-4" />, onSelect: () => navigate(`/apps/${encodeURIComponent(app.id)}/settings`) })

  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        {canOpen && (
          <a href={app.url} target="_blank" rel="noreferrer">
            <Button variant="primary">
              <ExternalLink className="size-4" />
              打开
            </Button>
          </a>
        )}
        {app.source?.type === 'git' && (
          <Button
            loading={busy === 'pull'}
            onClick={async () => {
              const out = await run('pull', () => appApi.pull(app.id, false))
              if (out) setDeployId(out.deploy_id)
            }}
          >
            <GitPullRequestArrow className="size-4" />
            更新
          </Button>
        )}
        {app.managed && app.enabled && (
          <Button loading={busy === 'process'} onClick={() => run('process', () => appApi.action(app.id, running ? 'restart' : 'start'), running ? '正在重启' : '正在启动')}>
            {running ? <RotateCw className="size-4" /> : <Play className="size-4" />}
            {running ? '重启' : '启动'}
          </Button>
        )}
        <ActionMenu items={menu} />
      </div>
      <DeployLogModal appId={app.id} deployId={deployId} onClose={() => setDeployId(null)} />
    </>
  )
}

export function AppDetail() {
  const { id = '' } = useParams()
  const query = useApp(id)
  const app = query.data

  if (query.isError) {
    const missing = query.error instanceof ApiError && query.error.status === 404
    return (
      <Card>
        <EmptyState
          title={missing ? '找不到这个应用' : '读取失败'}
          hint={missing ? '它可能被删除了，或者不是你的应用。' : query.error.message}
          action={
            <Link to="/apps">
              <Button>回到应用列表</Button>
            </Link>
          }
        />
      </Card>
    )
  }

  const look = app ? appLook(app) : null
  return (
    <motion.div key={id} initial={{ opacity: 0, x: 14 }} animate={{ opacity: 1, x: 0 }} transition={{ duration: 0.2, ease: 'easeOut' }}>
      <Link to="/apps" className="mb-3 -ml-1 inline-flex min-h-10 items-center gap-0.5 rounded-lg pr-3 text-sm font-semibold text-brand-strong active:scale-95 md:hidden">
        <ChevronLeft className="size-5" />
        应用
      </Link>

      <header className="mb-5 space-y-3">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <h2 className="text-2xl font-extrabold tracking-tight break-all">{id}</h2>
          {look ? <StatusBadge look={look} /> : <Skeleton className="h-6 w-20" />}
        </div>
        {app && (
          <div className="flex flex-wrap items-center gap-1.5">
            <Chip>{KIND_LABELS[app.kind] ?? app.kind}</Chip>
            {app.owner ? <Chip>@{app.owner}</Chip> : !app.external && <Chip>平台应用</Chip>}
          </div>
        )}
        {app ? <Actions app={app} /> : <Skeleton className="h-11 w-64" />}
      </header>

      <nav ref={wheelSideways} className="relative mb-5 flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line" aria-label="应用页面">
        {tabs.map((tab) => (
          <NavLink
            key={tab.to}
            to={tab.to}
            end={tab.end}
            className={({ isActive }) => cn('relative min-h-11 shrink-0 px-4 py-3 text-sm font-semibold transition-colors', isActive ? 'text-brand-strong' : 'text-muted hover:text-ink-soft')}
          >
            {({ isActive }) => (
              <>
                {tab.label}
                {isActive && <motion.span layoutId={`app-tab-${id}`} className="absolute inset-x-2 bottom-0 h-0.5 rounded-full bg-brand" transition={{ type: 'spring', stiffness: 500, damping: 38 }} />}
              </>
            )}
          </NavLink>
        ))}
      </nav>

      {app ? (
        <Outlet context={app} />
      ) : (
        <div className="space-y-3">
          <Skeleton className="h-28" />
          <Skeleton className="h-40" />
        </div>
      )}
    </motion.div>
  )
}
