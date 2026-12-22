import { useState } from 'react'
import { Navigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { RefreshCw, ScrollText, UserPlus } from 'lucide-react'
import { api } from '@/api/client'
import { fullTime } from '@/api/format'
import { useAdminUsers, useMe, useNotifyService } from '@/api/hooks'
import { Button } from '@/ui/Button'
import { Row, Section } from '@/ui/Card'
import { Chip } from '@/ui/StatusBadge'
import { Modal } from '@/ui/Modal'
import { CopyButton, inputClass, Skeleton } from '@/ui/misc'
import { Switch } from '@/ui/Switch'
import { toast } from '@/ui/toast'
import { PageHeader } from './Notifications'
import { LogView } from './apps/LogView'

export function Admin() {
  const me = useMe()
  if (me.data && !me.data.is_admin) return <Navigate to="/notifications" replace />
  return (
    <div className="mx-auto max-w-3xl space-y-7">
      <PageHeader title="管理" subtitle="仅管理员可见" />
      <Users />
      <AccountLink />
      <NotifyService />
      <Rescan />
    </div>
  )
}

function Users() {
  const me = useMe()
  const users = useAdminUsers()
  const client = useQueryClient()
  const [busy, setBusy] = useState<number | null>(null)
  const toggle = async (id: number, admin: boolean) => {
    setBusy(id)
    try {
      await api('PUT', `/api/v1/admin/users/${id}/admin`, { admin })
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(null)
      client.invalidateQueries({ queryKey: ['admin-users'] })
    }
  }
  return (
    <Section title="用户" description="管理员能管理所有应用和用户。">
      {users.isPending ? (
        <div className="p-4">
          <Skeleton className="h-10" />
        </div>
      ) : users.isError ? (
        <div className="p-4 text-sm text-danger">{users.error.message}</div>
      ) : (
        users.data.map((u) => (
          <Row
            key={u.id}
            label={
              <span className="flex items-center gap-2">
                {u.username}
                {u.id === me.data?.id && <Chip>你</Chip>}
              </span>
            }
            hint={`#${u.id} · ${u.timezone}`}
          >
            <label className="flex items-center gap-2 text-[13px] font-medium text-ink-soft">
              管理员
              <Switch
                checked={u.is_admin}
                disabled={u.id === me.data?.id || busy === u.id}
                onCheckedChange={(on) => toggle(u.id, on)}
                aria-label={`${u.username} 是管理员`}
              />
            </label>
          </Row>
        ))
      )}
    </Section>
  )
}

function AccountLink() {
  const [link, setLink] = useState<{ url: string; expires_at: number } | null>(null)
  const [busy, setBusy] = useState(false)
  const generate = async () => {
    setBusy(true)
    try {
      setLink(await api('POST', '/api/v1/admin/account-codes'))
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section title="账号链接" description="生成一次性链接，发给别人后由对方自己设置用户名和密码。">
      <div className="space-y-3 px-4 py-3.5">
        <Button variant="primary" loading={busy} onClick={generate}>
          <UserPlus className="size-4" />
          生成链接
        </Button>
        {link && (
          <div className="space-y-2">
            <div className="flex gap-2">
              <input
                readOnly
                value={link.url}
                onFocus={(e) => e.target.select()}
                className={inputClass}
                aria-label="账号链接"
              />
              <CopyButton text={link.url} />
            </div>
            <p className="text-xs text-muted">有效期至 {fullTime(link.expires_at)}</p>
          </div>
        )}
      </div>
    </Section>
  )
}

function NotifyService() {
  const info = useNotifyService(1)
  const [logOpen, setLogOpen] = useState(false)
  return (
    <Section title="通知服务" description="通知、渠道和 inbound 由 moe-core 内置的通知服务提供。">
      {info.isPending ? (
        <div className="p-4">
          <Skeleton className="h-10" />
        </div>
      ) : info.isError ? (
        <div className="p-4 text-sm text-danger">{info.error.message}</div>
      ) : !info.data.enabled ? (
        <Row
          label="未启用"
          hint="通知、渠道和 inbound 都不可用（moe-core --notifications=false）。"
        />
      ) : (
        <Row
          label={
            <span className="flex items-center gap-2">
              运行中 <Chip tone="ok">正常</Chip>
            </span>
          }
          hint={
            info.data.polling
              ? '正在轮询 iLink 和 Telegram。'
              : '没有轮询 iLink / Telegram（--channel-polling=false）。'
          }
        >
          <Button size="sm" onClick={() => setLogOpen(true)}>
            <ScrollText className="size-4" />
            日志
          </Button>
        </Row>
      )}
      {logOpen && <NotifyLog onClose={() => setLogOpen(false)} />}
    </Section>
  )
}

function NotifyLog({ onClose }: { onClose: () => void }) {
  const [follow, setFollow] = useState(true)
  const log = useNotifyService(500, follow)
  return (
    <Modal open onOpenChange={(open) => !open && onClose()} title="通知服务日志" width={760}>
      <label className="mb-3 flex items-center gap-2 text-sm font-medium text-ink-soft">
        <Switch checked={follow} onCheckedChange={setFollow} aria-label="自动刷新" />
        自动刷新
      </label>
      <LogView
        lines={log.data?.lines ?? []}
        empty={log.isPending ? '读取中…' : '（暂无日志）'}
        className="h-[60dvh]"
      />
    </Modal>
  )
}

function Rescan() {
  const client = useQueryClient()
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState('')
  const run = async () => {
    setBusy(true)
    try {
      const r = await api<{
        started?: string[]
        stopped?: string[]
        errors?: Record<string, string>
      }>('POST', '/api/v1/admin/reload-apps')
      const errors = Object.entries(r.errors ?? {}).map(([k, v]) => `${k}: ${v}`)
      setResult(
        `启动 ${r.started?.length ?? 0} · 停止 ${r.stopped?.length ?? 0}${errors.length ? ` · 错误：${errors.join('；')}` : ''}`,
      )
      client.invalidateQueries({ queryKey: ['apps'] })
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Section title="应用" description="手动改了 apps/ 目录后，让平台重新扫描。">
      <Row label="检测应用变化" hint={result || '新增的应用会启动，被删掉的会停止。'}>
        <Button loading={busy} onClick={run}>
          <RefreshCw className="size-4" />
          重新扫描
        </Button>
      </Row>
    </Section>
  )
}
