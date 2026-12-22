import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { notifyApi, useNotifyConfig, useRoutes } from '@/api/hooks'
import type { Endpoint } from '@/api/types'
import { Button } from '@/ui/Button'
import { Select } from '@/ui/Select'
import { Modal } from '@/ui/Modal'
import { Chip } from '@/ui/StatusBadge'
import { Field, inputClass, Skeleton } from '@/ui/misc'
import { toast } from '@/ui/toast'

/** 一个渠道收到的消息怎么派给应用：按开头的 prefix，或者没匹配上时的 fallback。 */
export function RoutesModal({ endpoint, onClose }: { endpoint: Endpoint; onClose: () => void }) {
  const routes = useRoutes(endpoint.id)
  const config = useNotifyConfig()
  const client = useQueryClient()
  const [form, setForm] = useState<null | 'prefix' | 'fallback'>(null)
  const [prefix, setPrefix] = useState('')
  const [app, setApp] = useState('')
  const [path, setPath] = useState('')
  const [busy, setBusy] = useState(false)

  const inbound = config.data?.inbound ?? {}
  const apps = Object.keys(inbound)
  const appId = app && inbound[app] ? app : (apps[0] ?? '')
  const paths = [...new Set((inbound[appId] ?? []).map((d) => d.path))]
  const pathValue = paths.includes(path) ? path : (paths[0] ?? '')
  const reload = () => client.invalidateQueries({ queryKey: ['routes', endpoint.id] })

  const add = async () => {
    setBusy(true)
    try {
      await notifyApi.addRoute(endpoint.id, {
        prefix: form === 'fallback' ? undefined : prefix,
        target_app_id: appId,
        path: pathValue,
        strip_prefix: true,
        is_fallback: form === 'fallback',
      })
      setForm(null)
      setPrefix('')
    } catch (err) {
      toast.error(err)
    } finally {
      setBusy(false)
      reload()
    }
  }

  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title="Inbound 路由"
      description={`${endpoint.device_name} 收到的消息派给哪个应用。应用在 moe.yaml 里声明的前缀和兜底会自动添加；删掉后不会再出现。`}
      width={520}
    >
      <div className="space-y-2">
        {routes.isPending ? (
          <Skeleton className="h-12" />
        ) : routes.isError ? (
          <p className="text-sm text-danger">{routes.error.message}</p>
        ) : routes.data.length === 0 ? (
          <p className="rounded-xl bg-surface-2 p-3 text-sm text-muted">
            没有路由，匹配不上的消息不会派发。
          </p>
        ) : (
          routes.data.map((r) => (
            <div
              key={r.id}
              className="flex items-center justify-between gap-2 rounded-xl border border-line px-3 py-2"
            >
              <div className="min-w-0 text-sm">
                {r.is_fallback ? (
                  <Chip tone="warn">fallback</Chip>
                ) : (
                  <code className="font-mono font-semibold">“{r.prefix}”</code>
                )}
                <span className="text-muted"> → </span>
                <b>{r.target_app_id}</b>{' '}
                <code className="font-mono text-[13px] break-all text-ink-soft">
                  {r.handler_name}
                </code>
              </div>
              <button
                type="button"
                aria-label="删除路由"
                onClick={async () => {
                  try {
                    await notifyApi.removeRoute(r.id)
                  } catch (err) {
                    toast.error(err)
                  }
                  reload()
                }}
                className="grid size-9 shrink-0 cursor-pointer place-items-center rounded-lg text-muted transition hover:bg-danger-soft hover:text-danger active:scale-90"
              >
                <Trash2 className="size-4" />
              </button>
            </div>
          ))
        )}
      </div>

      {form ? (
        <form
          className="mt-4 space-y-3 rounded-2xl bg-surface-2 p-3.5"
          onSubmit={(e) => {
            e.preventDefault()
            if (canAdd()) add()
          }}
        >
          {form === 'prefix' && (
            <Field label="Prefix" hint="消息开头匹配这个前缀，例如 nk（会去掉前缀再派发）">
              <input
                value={prefix}
                onChange={(e) => setPrefix(e.target.value)}
                maxLength={120}
                autoFocus
                autoCapitalize="off"
                className={inputClass}
              />
            </Field>
          )}
          <Field label="目标应用">
            <Select
              label="目标应用"
              value={appId}
              onChange={setApp}
              className={inputClass}
              options={apps}
              placeholder="（暂无声明 inbound 的应用）"
            />
          </Field>
          <Field label="Inbound 路径">
            <Select
              label="Inbound 路径"
              value={pathValue}
              onChange={setPath}
              className={inputClass}
              options={paths}
              placeholder="（该应用没有声明 inbound）"
            />
          </Field>
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={() => setForm(null)}>
              取消
            </Button>
            <Button type="submit" variant="primary" loading={busy} disabled={!canAdd()}>
              添加
            </Button>
          </div>
        </form>
      ) : (
        <div className="mt-4 flex flex-wrap gap-2">
          <Button size="sm" onClick={() => setForm('prefix')}>
            <Plus className="size-3.5" />
            Prefix 路由
          </Button>
          <Button size="sm" onClick={() => setForm('fallback')}>
            <Plus className="size-3.5" />
            Fallback 路由
          </Button>
        </div>
      )}
    </Modal>
  )

  function canAdd() {
    return !!appId && !!pathValue && (form === 'fallback' || prefix.trim() !== '')
  }
}
