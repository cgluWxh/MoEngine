import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { AnimatePresence, motion } from 'motion/react'
import { Boxes, ChevronRight, ExternalLink, Pin, Plus, Search } from 'lucide-react'
import { useApps, useMe } from '@/api/hooks'
import type { AppInfo } from '@/api/types'
import { pinCloudApp, useCloudApps, type CloudApp } from '@/layout/launcher'
import { Button } from '@/ui/Button'
import { Card } from '@/ui/Card'
import { cn } from '@/ui/cn'
import { EmptyState, inputClass, Segmented, Skeleton } from '@/ui/misc'
import { appLook, attention, Chip, StatusDot } from '@/ui/StatusBadge'
import { toast } from '@/ui/toast'
import { NewAppModal } from './NewAppModal'
import { sourceLabel } from './helpers'

/** 固定后，应用会出现在工作台的资源库里。 */
function PinButton({ app }: { app: CloudApp }) {
  const cloud = useCloudApps()
  const [busy, setBusy] = useState(false)
  const label = app.favorite ? '取消固定' : '固定到资源库'
  async function toggle() {
    setBusy(true)
    try {
      await pinCloudApp(app.id, !app.favorite)
      await cloud.refetch()
    } catch (e) {
      toast(e instanceof Error ? e.message : '保存失败')
    } finally {
      setBusy(false)
    }
  }
  return (
    <button
      title={label}
      aria-label={`${label} ${app.title}`}
      aria-pressed={app.favorite}
      disabled={busy}
      onClick={() => void toggle()}
      className={cn(
        'grid size-10 shrink-0 cursor-pointer place-items-center rounded-xl hover:bg-surface-2',
        app.favorite ? 'text-brand-strong' : 'text-muted',
      )}
    >
      <Pin className="size-4" fill={app.favorite ? 'currentColor' : 'none'} />
    </button>
  )
}

function AppRow({
  app,
  active,
  showOwner,
  cloud,
}: {
  app: AppInfo
  active: boolean
  showOwner: boolean
  cloud?: CloudApp
}) {
  const look = appLook(app)
  const host = app.hosts?.[0]
  const meta = [
    showOwner && app.owner ? `@${app.owner}` : null,
    sourceLabel(app),
    host,
    app.port > 0 ? `:${app.port}` : null,
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <motion.li
      layout="position"
      initial={{ opacity: 0, y: 6 }}
      animate={{ opacity: 1, y: 0 }}
      exit={{ opacity: 0 }}
      transition={{ duration: 0.18 }}
      className="relative"
    >
      <Link
        to={`/apps/${encodeURIComponent(app.id)}`}
        className={cn(
          'flex min-h-16 items-center gap-3 rounded-2xl border py-3 pl-3.5 transition duration-150 active:scale-[0.99]',
          cloud ? 'pr-13' : 'pr-3.5',
          active
            ? 'border-brand/40 bg-brand-soft/70 shadow-card'
            : 'border-line bg-surface shadow-card hover:-translate-y-px hover:shadow-lift',
        )}
      >
        <StatusDot look={look} className="size-3" />
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="truncate font-bold">{app.id}</span>
            {app.external && <Chip>外部</Chip>}
            {!app.enabled && <Chip>已禁用</Chip>}
            {look.tone === 'danger' && <Chip tone="danger">{look.label}</Chip>}
          </div>
          {meta && (
            <div className="mt-0.5 line-clamp-2 text-[13px] break-all text-muted">{meta}</div>
          )}
        </div>
        <ChevronRight className="size-4 shrink-0 text-muted md:hidden" />
      </Link>
      {cloud && (
        <div className="absolute top-1/2 right-2 -translate-y-1/2">
          <PinButton app={cloud} />
        </div>
      )}
    </motion.li>
  )
}

type Sort = 'updated' | 'port'

const updatedAt = (a: AppInfo) => Date.parse(a.last_deploy?.created_at ?? '') || 0

/** 出问题的（失败、等待重启等）置顶；然后最近更新在前（用最近一次部署的时间；没有部署记录的排在后面），外部应用在最下面；或者按端口从小到大，没有端口的在最后。 */
const sorters: Record<Sort, (a: AppInfo, b: AppInfo) => number> = {
  updated: (a, b) =>
    attention(appLook(a)) - attention(appLook(b)) ||
    Number(a.external) - Number(b.external) ||
    updatedAt(b) - updatedAt(a) ||
    a.id.localeCompare(b.id),
  port: (a, b) => (a.port || Infinity) - (b.port || Infinity) || a.id.localeCompare(b.id),
}

function useSort() {
  const [sort, set] = useState<Sort>(() =>
    localStorage.getItem('apps-sort') === 'port' ? 'port' : 'updated',
  )
  return [sort, (next: Sort) => (localStorage.setItem('apps-sort', next), set(next))] as const
}

export function AppList({ activeId }: { activeId?: string }) {
  const apps = useApps()
  const cloud = useCloudApps()
  const me = useMe()
  const [query, setQuery] = useState('')
  const [sort, setSort] = useSort()
  const [scope, setScope] = useState<'all' | 'mine'>('all')
  const [creating, setCreating] = useState(false)
  const admin = !!me.data?.is_admin

  const list = useMemo(() => {
    const q = query.trim().toLowerCase()
    return (
      (apps.data ?? [])
        // “我的”：自己的，加上没有所有者的平台应用和外部应用；明确属于别人的不显示
        .filter((a) => scope === 'all' || a.owner_id === me.data?.id || !a.owner_id || a.external)
        .filter(
          (a) =>
            !q ||
            a.id.includes(q) ||
            (a.owner ?? '').toLowerCase().includes(q) ||
            (a.hosts ?? []).some((h) => h.includes(q)),
        )
        .sort(sorters[sort])
    )
  }, [apps.data, query, scope, sort, me.data?.id])

  // 能打开但不归自己管理的应用，只在这里能找到并固定
  const usable = (apps.data ? (cloud.data ?? []) : []).filter(
    (c) =>
      !apps.data?.some((a) => a.id === c.id) &&
      `${c.id} ${c.title}`.toLowerCase().includes(query.trim().toLowerCase()),
  )

  return (
    <div>
      <header className="mb-4 flex items-end justify-between gap-3">
        <div>
          <h1 className="text-2xl font-extrabold tracking-tight">应用</h1>
          <p className="mt-1 text-sm text-muted">{apps.data ? `${apps.data.length} 个` : ' '}</p>
        </div>
        <Button variant="primary" onClick={() => setCreating(true)}>
          <Plus className="size-4" />
          新建应用
        </Button>
      </header>

      <div className="mb-3 space-y-2.5">
        <div className="relative">
          <Search className="pointer-events-none absolute top-1/2 left-3.5 size-4 -translate-y-1/2 text-muted" />
          <input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索应用、域名或用户"
            className={cn(inputClass, 'pl-10')}
          />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {admin && (
            <Segmented
              value={scope}
              onChange={setScope}
              options={[
                { value: 'all', label: '全部' },
                { value: 'mine', label: '我的' },
              ]}
            />
          )}
          <Segmented
            value={sort}
            onChange={setSort}
            options={[
              { value: 'updated', label: '最近更新' },
              { value: 'port', label: '端口' },
            ]}
          />
        </div>
      </div>

      {apps.isPending ? (
        <div className="space-y-2.5">
          {[0, 1, 2, 3].map((i) => (
            <Skeleton key={i} className="h-16" />
          ))}
        </div>
      ) : apps.isError ? (
        <Card>
          <EmptyState
            title="读取失败"
            hint={apps.error.message}
            action={<Button onClick={() => apps.refetch()}>重试</Button>}
          />
        </Card>
      ) : list.length === 0 ? (
        <Card>
          <EmptyState
            icon={<Boxes className="size-7" />}
            title={apps.data.length === 0 ? '还没有应用' : '没有匹配的应用'}
            hint={
              apps.data.length === 0
                ? '用命令行发布你的第一个应用，最省事的办法是交给 AI 助手。'
                : '换个关键词，或者切换“全部 / 我的”。'
            }
            action={
              apps.data.length === 0 ? (
                <Button variant="primary" onClick={() => setCreating(true)}>
                  怎么发布
                </Button>
              ) : undefined
            }
          />
        </Card>
      ) : (
        <ul className="space-y-2.5">
          <AnimatePresence initial={false}>
            {list.map((app) => (
              <AppRow
                key={app.id}
                app={app}
                active={app.id === activeId}
                showOwner={admin}
                cloud={cloud.data?.find((c) => c.id === app.id)}
              />
            ))}
          </AnimatePresence>
        </ul>
      )}
      {usable.length > 0 && (
        <section className="mt-6">
          <h2 className="mb-2.5 text-sm font-bold text-muted">可以使用的应用</h2>
          <ul className="space-y-2.5">
            {usable.map((c) => (
              <li
                key={c.id}
                className="flex min-h-14 items-center rounded-2xl border border-line bg-surface pr-2 shadow-card"
              >
                <a
                  href={c.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="flex min-w-0 flex-1 items-center gap-2 px-3.5 py-3"
                >
                  <span className="truncate font-bold">{c.title}</span>
                  <ExternalLink className="size-4 shrink-0 text-muted" />
                </a>
                <PinButton app={c} />
              </li>
            ))}
          </ul>
        </section>
      )}
      <NewAppModal open={creating} onOpenChange={setCreating} />
    </div>
  )
}
