import { useMemo } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { motion } from 'motion/react'
import { Bell, ExternalLink, Send } from 'lucide-react'
import { api } from '@/api/client'
import { dayLabel, fullTime, safeUrl, timeAgo } from '@/api/format'
import { useNotifications } from '@/api/hooks'
import type { NotificationItem } from '@/api/types'
import { Button } from '@/ui/Button'
import { Card } from '@/ui/Card'
import { cn } from '@/ui/cn'
import { EmptyState, Skeleton } from '@/ui/misc'
import { toast } from '@/ui/toast'

const statusTone: Record<string, string> = {
  sent: 'text-ok',
  delivered: 'text-ok',
  failed: 'text-danger',
  pending: 'text-warn',
}

export function PageHeader({
  title,
  subtitle,
  actions,
}: {
  title: string
  subtitle?: string
  actions?: React.ReactNode
}) {
  return (
    <header className="mb-5 flex flex-wrap items-end justify-between gap-3">
      <div>
        <h1 className="text-2xl font-extrabold tracking-tight">{title}</h1>
        {subtitle && <p className="mt-1 text-sm text-muted">{subtitle}</p>}
      </div>
      {actions && <div className="flex items-center gap-2">{actions}</div>}
    </header>
  )
}

export function Notifications() {
  const query = useNotifications()
  const client = useQueryClient()
  const test = useMutation({
    mutationFn: () => api('POST', '/api/v1/notifications/test', {}),
    onSuccess: () => {
      toast('已发送测试通知')
      setTimeout(() => client.invalidateQueries({ queryKey: ['notifications'] }), 1500)
    },
    onError: toast.error,
  })

  // 按天分组：今天、昨天、具体日期。
  const groups = useMemo(() => {
    const out: { label: string; items: NotificationItem[] }[] = []
    for (const item of query.data ?? []) {
      const label = dayLabel(new Date(item.created_at * 1000))
      const last = out[out.length - 1]
      if (last?.label === label) last.items.push(item)
      else out.push({ label, items: [item] })
    }
    return out
  }, [query.data])

  return (
    <div className="mx-auto max-w-3xl">
      <PageHeader
        title="通知"
        subtitle="最近 100 条"
        actions={
          <Button variant="soft" loading={test.isPending} onClick={() => test.mutate()}>
            <Send className="size-4" />
            发送测试
          </Button>
        }
      />
      {query.isPending ? (
        <div className="space-y-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-24" />
          ))}
        </div>
      ) : query.isError ? (
        <Card>
          <EmptyState
            title="读取失败"
            hint={query.error.message}
            action={<Button onClick={() => query.refetch()}>重试</Button>}
          />
        </Card>
      ) : groups.length === 0 ? (
        <Card>
          <EmptyState
            icon={<Bell className="size-7" />}
            title="最近没有通知"
            hint="应用发来的通知会出现在这里，也会按“设置”里的分配推送到你的设备。"
          />
        </Card>
      ) : (
        <div className="space-y-6">
          {groups.map((group) => (
            <section key={group.label}>
              <h2 className="mb-2 px-1 text-[13px] font-bold text-muted">{group.label}</h2>
              <div className="space-y-3">
                {group.items.map((n, i) => {
                  const url = safeUrl(n.data?.url)
                  return (
                    <motion.article
                      key={n.id}
                      initial={{ opacity: 0, y: 8 }}
                      animate={{ opacity: 1, y: 0 }}
                      transition={{ delay: Math.min(i, 6) * 0.03, duration: 0.2 }}
                    >
                      <Card className="p-4 transition-shadow duration-200 hover:shadow-lift">
                        <div className="flex items-start justify-between gap-3">
                          <h3 className="font-bold break-words">{n.title || '通知'}</h3>
                          <time
                            className="shrink-0 text-xs text-muted"
                            title={fullTime(n.created_at)}
                          >
                            {timeAgo(n.created_at)}
                          </time>
                        </div>
                        <p className="mt-1.5 text-sm break-words whitespace-pre-wrap text-ink-soft">
                          {n.body}
                        </p>
                        {url && (
                          <a
                            href={url}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="mt-2 inline-flex max-w-full items-center gap-1 text-sm font-semibold text-brand-strong hover:underline"
                          >
                            <ExternalLink className="size-3.5 shrink-0" />
                            <span className="truncate">{url}</span>
                          </a>
                        )}
                        <div className="mt-3 flex flex-wrap gap-1.5">
                          {n.deliveries.length === 0 ? (
                            <span className="text-xs text-muted">没有可投递的设备</span>
                          ) : (
                            n.deliveries.map((d, j) => (
                              <span
                                key={j}
                                title={d.last_error}
                                className="inline-flex items-center gap-1.5 rounded-full bg-surface-2 px-2.5 py-1 text-xs"
                              >
                                <span className="text-ink-soft">{d.device_name || d.channel}</span>
                                <span
                                  className={cn(
                                    'font-semibold',
                                    statusTone[d.status] ?? 'text-muted',
                                  )}
                                >
                                  {d.status}
                                </span>
                              </span>
                            ))
                          )}
                        </div>
                      </Card>
                    </motion.article>
                  )
                })}
              </div>
            </section>
          ))}
        </div>
      )}
    </div>
  )
}
