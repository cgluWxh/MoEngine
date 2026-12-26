import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { KeyRound, LogOut, Plus, RefreshCw, Route, Trash2 } from 'lucide-react'
import { fullTime } from '@/api/format'
import {
  notifyApi,
  useDeliverySettings,
  useEndpoints,
  useMe,
  useQuickEndpoint,
  useRefreshChannels,
  useTokens,
} from '@/api/hooks'
import type { ChannelName, DeliverySettings, Endpoint } from '@/api/types'
import { logout } from '@/layout/Shell'
import { Button } from '@/ui/Button'
import { Select } from '@/ui/Select'
import { Card, Row, Section } from '@/ui/Card'
import { Chip } from '@/ui/StatusBadge'
import { Modal } from '@/ui/Modal'
import { CopyButton, EmptyState, Field, inputClass, Skeleton } from '@/ui/misc'
import { Switch } from '@/ui/Switch'
import { toast } from '@/ui/toast'
import { PageHeader } from '../Notifications'
import { ChannelWizard } from './ChannelWizard'
import { RoutesModal } from './RoutesModal'

export const CHANNEL_LABELS: Record<ChannelName, string> = {
  webpush: 'Web Push',
  wecom: '企业微信',
  wechat: '微信公众号',
  ilink: '微信 iLink',
  telegram: 'Telegram',
  url: '自定义 URL',
}
const channelLabel = (c: string) => CHANNEL_LABELS[c as ChannelName] ?? c

const TIMEZONES = [
  'UTC',
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Tokyo',
  'Asia/Singapore',
  'Asia/Seoul',
  'Asia/Kolkata',
  'Europe/London',
  'Europe/Paris',
  'Europe/Berlin',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Vancouver',
  'Australia/Sydney',
  'Australia/Melbourne',
  'Australia/Perth',
]

export function Settings() {
  return (
    <div className="mx-auto max-w-3xl space-y-7">
      <PageHeader title="设置" />
      <Account />
      <QuickUrl />
      <Channels />
      <Assignments />
      <Devices />
    </div>
  )
}

function Account() {
  const me = useMe()
  const client = useQueryClient()
  const [busy, setBusy] = useState(false)
  const tz = me.data?.timezone ?? 'UTC'
  const zones = TIMEZONES.includes(tz) ? TIMEZONES : [...TIMEZONES, tz]
  return (
    <Section title="账号">
      <Row label={me.data?.username ?? '…'} hint={me.data?.is_admin ? '管理员' : undefined}>
        <Button variant="outline" onClick={logout}>
          <LogOut className="size-4" />
          退出登录
        </Button>
      </Row>
      <Row label="时区" hint="定时任务和通知里的时间按这个时区显示。">
        <Select
          options={zones}
          value={tz}
          disabled={busy || !me.data}
          label="时区"
          className={`${inputClass} w-52`}
          onChange={async (zone) => {
            setBusy(true)
            try {
              await notifyApi.setTimezone(zone)
              await client.invalidateQueries({ queryKey: ['me'] })
              toast('时区已保存')
            } catch (err) {
              toast.error(err)
            } finally {
              setBusy(false)
            }
          }}
        />
      </Row>
    </Section>
  )
}

function Channels() {
  const endpoints = useEndpoints()
  const refresh = useRefreshChannels()
  const [adding, setAdding] = useState(false)
  const [routesFor, setRoutesFor] = useState<Endpoint | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [removing, setRemoving] = useState<Endpoint | null>(null)

  const patch = async (e: Endpoint, body: { enabled?: boolean; keep_alive?: boolean }) => {
    setBusy(e.id)
    try {
      await notifyApi.patchEndpoint(e.id, body)
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(null)
      refresh()
    }
  }

  return (
    <section className="space-y-3">
      <div className="flex items-end justify-between gap-3 px-1">
        <div>
          <h3 className="text-[15px] font-bold">通知渠道</h3>
          <p className="mt-0.5 text-[13px] text-muted">
            通知会发到这里；支持接收消息的渠道还能把消息路由给应用。
          </p>
        </div>
        <Button variant="primary" size="sm" onClick={() => setAdding(true)}>
          <Plus className="size-4" />
          添加
        </Button>
      </div>
      <Card className="divide-y divide-line">
        {endpoints.isPending ? (
          <div className="p-4">
            <Skeleton className="h-10" />
          </div>
        ) : endpoints.isError ? (
          <div className="p-4 text-sm text-danger">{endpoints.error.message}</div>
        ) : endpoints.data.length === 0 ? (
          <EmptyState title="还没有通知渠道" hint="添加一个渠道，才能收到通知。" />
        ) : (
          endpoints.data.map((e) => (
            <div key={e.id} className="space-y-2.5 px-4 py-3.5">
              <div className="flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="truncate text-sm font-semibold">{e.device_name}</div>
                  <div className="mt-0.5 text-[13px] text-muted">
                    {channelLabel(e.channel)}
                    {!e.enabled && ' · 已停用'}
                  </div>
                </div>
                <Switch
                  checked={e.enabled}
                  disabled={busy === e.id}
                  onCheckedChange={(on) => patch(e, { enabled: on })}
                  aria-label={`启用 ${e.device_name}`}
                />
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {e.channel === 'ilink' && (
                  <label className="mr-1 flex items-center gap-2 text-[13px] font-medium text-ink-soft">
                    保活
                    <Switch
                      className="scale-90"
                      checked={!!e.keep_alive}
                      disabled={busy === e.id}
                      onCheckedChange={(on) => patch(e, { keep_alive: on })}
                      aria-label="保活"
                    />
                  </label>
                )}
                {e.capabilities.includes('inbound') && (
                  <Button size="sm" onClick={() => setRoutesFor(e)}>
                    <Route className="size-3.5" />
                    路由
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="ghost"
                  className="ml-auto text-danger"
                  onClick={() => setRemoving(e)}
                >
                  <Trash2 className="size-3.5" />
                  删除
                </Button>
              </div>
            </div>
          ))
        )}
      </Card>
      <ChannelWizard open={adding} onOpenChange={setAdding} />
      {routesFor && <RoutesModal endpoint={routesFor} onClose={() => setRoutesFor(null)} />}
      <Modal
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title="删除这个通知渠道？"
        description={
          removing ? `${removing.device_name}（${channelLabel(removing.channel)}）` : undefined
        }
        footer={
          <>
            <Button variant="ghost" onClick={() => setRemoving(null)}>
              取消
            </Button>
            <Button
              variant="danger"
              onClick={async () => {
                const target = removing!
                setRemoving(null)
                try {
                  await notifyApi.removeEndpoint(target.id)
                } catch (err) {
                  toast.error(err)
                }
                refresh()
              }}
            >
              删除
            </Button>
          </>
        }
      />
    </section>
  )
}

function Assignments() {
  const settings = useDeliverySettings()
  const refresh = useRefreshChannels()
  const client = useQueryClient()
  const [adding, setAdding] = useState(false)
  const [busy, setBusy] = useState(false)

  const save = async (appId: string, values: Record<string, boolean>) => {
    setBusy(true)
    try {
      await notifyApi.setDelivery(appId, values)
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(false)
      client.invalidateQueries({ queryKey: ['delivery'] })
    }
  }

  const data: DeliverySettings | undefined = settings.data
  return (
    <section className="space-y-3">
      <div className="flex items-end justify-between gap-3 px-1">
        <div>
          <h3 className="text-[15px] font-bold">通知分配</h3>
          <p className="mt-0.5 text-[13px] text-muted">
            每个来源的通知发到哪些渠道。“default”用于没有单独设置的来源。
          </p>
        </div>
        {data && data.endpoints.length > 0 && (
          <Button size="sm" onClick={() => setAdding(true)}>
            <Plus className="size-4" />
            外部来源
          </Button>
        )}
      </div>
      {settings.isPending ? (
        <Skeleton className="h-24" />
      ) : settings.isError ? (
        <Card className="p-4 text-sm text-danger">{settings.error.message}</Card>
      ) : data!.endpoints.length === 0 ? (
        <Card>
          <EmptyState title="先添加一个渠道" hint="有了可以发送通知的渠道，才能给各个来源分配。" />
        </Card>
      ) : (
        <div className="space-y-3">
          {data!.sources.map((s) => (
            <Card key={s.app_id} className="divide-y divide-line">
              <div className="flex items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0">
                  <div className="truncate text-sm font-bold">{s.display_name}</div>
                  <div className="text-[13px] text-muted">
                    {s.app_id}
                    {s.app_id === 'default'
                      ? ' · 未配置来源的默认设置'
                      : s.app_id === '_chat'
                        ? ' · 系统来源'
                        : s.installed
                          ? ' · 已安装应用'
                          : ' · 外部来源'}
                  </div>
                </div>
                {s.deletable && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-danger"
                    onClick={async () => {
                      try {
                        await notifyApi.removeDelivery(s.app_id)
                      } catch (err) {
                        toast.error(err)
                      }
                      client.invalidateQueries({ queryKey: ['delivery'] })
                    }}
                  >
                    移除
                  </Button>
                )}
              </div>
              {data!.endpoints.map((ep) => (
                <label
                  key={ep.id}
                  className="flex min-h-12 cursor-pointer items-center justify-between gap-3 px-4 py-2 text-sm"
                >
                  <span className="min-w-0">
                    <span className="truncate font-medium">{ep.device_name}</span>
                    <span className="text-muted"> · {channelLabel(ep.channel)}</span>
                    {!ep.enabled && <span className="text-muted">（渠道已停用）</span>}
                  </span>
                  <Switch
                    checked={!!s.endpoints[ep.id]}
                    disabled={busy || !ep.enabled}
                    onCheckedChange={(on) => save(s.app_id, { ...s.endpoints, [ep.id]: on })}
                    aria-label={`${s.display_name} → ${ep.device_name}`}
                  />
                </label>
              ))}
            </Card>
          ))}
        </div>
      )}
      {adding && data && (
        <AddSource
          data={data}
          onClose={() => setAdding(false)}
          onAdd={async (appId) => {
            // 新来源先照 default 的分配来，没有就全开
            const fallback = data.sources.find((s) => s.app_id === 'default')
            await notifyApi.setDelivery(
              appId,
              Object.fromEntries(
                data.endpoints.map((e) => [e.id, fallback?.endpoints[e.id] ?? true]),
              ),
            )
            await refresh()
          }}
        />
      )}
    </section>
  )
}

function AddSource({
  data,
  onClose,
  onAdd,
}: {
  data: DeliverySettings
  onClose: () => void
  onAdd: (appId: string) => Promise<void>
}) {
  const [id, setId] = useState('')
  const [busy, setBusy] = useState(false)
  const name = id.trim()
  const exists = data.sources.some((s) => s.app_id === name)
  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title="添加外部来源"
      description="不是平台应用、但会通过快速通知 URL 或接口发通知的来源，填它的 app_id，就能单独分配。"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button
            variant="primary"
            disabled={!name || exists}
            loading={busy}
            onClick={async () => {
              setBusy(true)
              try {
                await onAdd(name)
                onClose()
              } catch (err) {
                toast.error(err)
                setBusy(false)
              }
            }}
          >
            添加
          </Button>
        </>
      }
    >
      <Field label="app_id" hint={exists ? '这个来源已经存在' : undefined}>
        <input
          value={id}
          onChange={(e) => setId(e.target.value)}
          autoCapitalize="off"
          autoFocus
          className={inputClass}
        />
      </Field>
    </Modal>
  )
}

function QuickUrl() {
  const quick = useQuickEndpoint()
  const client = useQueryClient()
  const [confirm, setConfirm] = useState(false)
  const url = quick.data ? location.origin + quick.data.path : ''
  return (
    <Section
      title="快速通知 URL"
      description="GET 或 POST 这个地址就能给自己发通知，适合脚本和快捷指令。参数 body（必填）、title、app_id。"
    >
      <div className="space-y-3 px-4 py-3.5">
        <div className="flex gap-2">
          <input
            readOnly
            value={url}
            onFocus={(e) => e.target.select()}
            placeholder={quick.isPending ? '读取中…' : ''}
            className={`${inputClass} font-mono text-xs`}
            aria-label="快速通知 URL"
          />
          <CopyButton text={url} />
        </div>
        <Button size="sm" variant="ghost" onClick={() => setConfirm(true)}>
          <RefreshCw className="size-3.5" />
          重新生成
        </Button>
      </div>
      <Modal
        open={confirm}
        onOpenChange={setConfirm}
        title="重新生成快速通知 URL？"
        description="旧的 URL 会立即失效，用到它的脚本要换成新的。"
        footer={
          <>
            <Button variant="ghost" onClick={() => setConfirm(false)}>
              取消
            </Button>
            <Button
              variant="danger"
              onClick={async () => {
                setConfirm(false)
                try {
                  const out = await notifyApi.rotateQuick()
                  client.setQueryData(['quick'], out.endpoint)
                  toast('已重新生成')
                } catch (err) {
                  toast.error(err)
                }
              }}
            >
              重新生成
            </Button>
          </>
        }
      />
    </Section>
  )
}

function Devices() {
  const tokens = useTokens()
  const client = useQueryClient()
  const [revoking, setRevoking] = useState<string | null>(null)
  const fmt = (s?: string) => (s && !s.startsWith('0001') ? fullTime(s) : '—')
  return (
    <Section title="已授权设备" description="登录过的命令行和其他设备。吊销后需要重新登录。">
      {tokens.isPending ? (
        <div className="p-4">
          <Skeleton className="h-10" />
        </div>
      ) : tokens.isError ? (
        <div className="p-4 text-sm text-danger">{tokens.error.message}</div>
      ) : tokens.data.length === 0 ? (
        <Row label="没有已授权的设备" />
      ) : (
        tokens.data.map((t) => (
          <Row
            key={t.id}
            label={
              <span className="flex items-center gap-2">
                <KeyRound className="size-4 shrink-0 text-muted" />
                <span className="truncate">{t.device_name || t.app_id}</span>
                {t.app_id === '_cli' && <Chip>moe 命令行</Chip>}
              </span>
            }
            hint={`${t.app_id === '_cli' ? '' : `${t.app_id} · `}创建 ${fmt(t.created_at)} · 最近使用 ${fmt(t.last_used_at)}`}
          >
            <Button
              size="sm"
              variant="ghost"
              className="text-danger"
              loading={revoking === t.id}
              onClick={async () => {
                setRevoking(t.id)
                try {
                  await notifyApi.revokeToken(t.id)
                  toast('已吊销')
                } catch (err) {
                  toast.error(err)
                } finally {
                  setRevoking(null)
                  client.invalidateQueries({ queryKey: ['tokens'] })
                }
              }}
            >
              吊销
            </Button>
          </Row>
        ))
      )}
    </Section>
  )
}
