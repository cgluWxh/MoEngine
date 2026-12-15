import { Link, useOutletContext } from 'react-router'
import { AlertTriangle, Power } from 'lucide-react'
import { appApi, useAppTask } from '@/api/hooks'
import { fullTime, shortCommit, timeAgo } from '@/api/format'
import type { AppInfo } from '@/api/types'
import { Button } from '@/ui/Button'
import { Card } from '@/ui/Card'
import { cn } from '@/ui/cn'
import { CopyButton } from '@/ui/misc'
import { appLook, StatusBadge } from '@/ui/StatusBadge'
import { ACCESS_LABELS, KIND_LABELS, noProxy, sourceLabel } from './helpers'

function Banner({ tone, children }: { tone: 'warn' | 'danger'; children: React.ReactNode }) {
  return (
    <div className={cn('flex items-start gap-3 rounded-2xl border p-3.5 text-sm', tone === 'danger' ? 'border-danger/25 bg-danger-soft text-danger' : 'border-warn/25 bg-warn-soft text-warn')}>
      <AlertTriangle className="mt-0.5 size-4 shrink-0" />
      <div className="min-w-0 flex-1 space-y-1.5 break-words">{children}</div>
    </div>
  )
}

function Item({ label, children, wide }: { label: string; children: React.ReactNode; wide?: boolean }) {
  return (
    <div className={cn('min-w-0 px-4 py-3.5', wide && 'sm:col-span-2')}>
      <dt className="text-xs font-semibold text-muted">{label}</dt>
      <dd className="mt-1 text-sm break-words">{children}</dd>
    </div>
  )
}

export function Overview() {
  const app = useOutletContext<AppInfo>()
  const { busy, run } = useAppTask(app.id)
  const look = appLook(app)
  const st = app.status
  const failing = st.state === 'failed' || st.state === 'backoff'
  const last = app.last_deploy

  return (
    <div className="space-y-4">
      {!app.enabled && (
        <Banner tone="warn">
          <div className="font-semibold">这个应用已禁用</div>
          <div>网关对它的所有请求返回 503，定时任务不执行。</div>
          <Button size="sm" variant="primary" loading={busy === 'enable'} onClick={() => run('enable', () => appApi.action(app.id, 'enable'), '已启用')}>
            <Power className="size-3.5" />
            启用
          </Button>
        </Banner>
      )}
      {app.enabled && failing && (
        <Banner tone="danger">
          <div className="font-semibold">应用没有正常运行</div>
          <div>
            {st.state === 'failed' ? '连续启动失败，已停止重试。' : '刚刚退出，正在等待自动重启。'}
            {st.last_exit ? ` 上次退出：${st.last_exit}` : ''}
          </div>
          <Link to="logs" className="font-semibold underline">
            查看日志
          </Link>
        </Banner>
      )}
      {app.error && (
        <Banner tone="warn">
          <div className="font-semibold">配置有问题</div>
          <div>{app.error}</div>
        </Banner>
      )}

      <Card>
        <dl className="grid divide-y divide-line sm:grid-cols-2 sm:divide-y-0 [&>div]:sm:border-b [&>div]:sm:border-line [&>div:nth-last-child(-n+2)]:sm:border-b-0">
          <Item label="状态">
            <div className="flex flex-wrap items-center gap-2">
              <StatusBadge look={look} />
              {st.pid ? <span className="text-xs text-muted">pid {st.pid}</span> : null}
              {st.restarts > 0 && <span className="text-xs text-muted">重启 {st.restarts} 次</span>}
            </div>
            {st.started_at && <div className="mt-1 text-xs text-muted">启动于 {timeAgo(st.started_at)}</div>}
          </Item>
          <Item label="类型">{KIND_LABELS[app.kind] ?? app.kind}</Item>
          {!noProxy(app) && (
            <Item label="地址" wide>
              {(app.hosts ?? []).length === 0 ? (
                '—'
              ) : (
                <div className="space-y-1.5">
                  {(app.hosts ?? []).map((host, i) => (
                    <div key={host} className="flex flex-wrap items-center gap-2">
                      {i === 0 && app.url ? (
                        <a href={app.url} target="_blank" rel="noreferrer" className="font-semibold text-brand-strong hover:underline">
                          {app.url.replace(/^https?:\/\//, '')}
                        </a>
                      ) : (
                        <span>{host}</span>
                      )}
                      {i === 0 && app.url && <CopyButton text={app.url} label="" className="min-h-7 px-2" />}
                    </div>
                  ))}
                </div>
              )}
            </Item>
          )}
          {!noProxy(app) && (
            <Item label="访问">
              {ACCESS_LABELS[app.access] ?? app.access}
              <span className="ml-1.5 text-xs text-muted">{app.access_source === 'manifest' ? '来自 moe.yaml' : app.access_source === 'database' ? '在“设置”中修改' : '默认'}</span>
            </Item>
          )}
          <Item label="代码来源">
            {sourceLabel(app) || '—'}
            {app.source?.type === 'git' && app.source.repo && <div className="mt-0.5 text-xs break-all text-muted">{app.source.repo}</div>}
          </Item>
          {last && (
            <Item label="最近部署">
              <Link to="deploys" className="hover:underline" title={fullTime(last.created_at)}>
                #{last.id} · {last.status === 'success' ? '成功' : last.status === 'failed' ? '失败' : '进行中'} · {timeAgo(last.created_at)}
              </Link>
              {last.commit && <span className="ml-1.5 font-mono text-xs text-muted">{shortCommit(last.commit)}</span>}
            </Item>
          )}
          {app.command && (
            <Item label="启动命令" wide>
              <code className="font-mono text-[13px] text-ink-soft">{app.command}</code>
            </Item>
          )}
          <Item label="程序目录" wide>
            <code className="font-mono text-[13px] text-ink-soft">{app.dir}</code>
          </Item>
          {app.data_dir && (
            <Item label="数据目录" wide>
              <code className="font-mono text-[13px] text-ink-soft">{app.data_dir}</code>
            </Item>
          )}
        </dl>
      </Card>
    </div>
  )
}
