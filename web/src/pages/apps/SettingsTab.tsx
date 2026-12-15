import { useState } from 'react'
import { useNavigate, useOutletContext } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Play, Trash2, X } from 'lucide-react'
import { fullTime, timeAgo } from '@/api/format'
import { appApi, useAppTask, useCron, useMe } from '@/api/hooks'
import type { AppInfo } from '@/api/types'
import { Button } from '@/ui/Button'
import { Row, Section } from '@/ui/Card'
import { Field, inputClass, Segmented, TypeToConfirm } from '@/ui/misc'
import { Switch } from '@/ui/Switch'
import { toast } from '@/ui/toast'
import { ACCESS_LABELS, noProxy } from './helpers'

export function SettingsTab() {
  const app = useOutletContext<AppInfo>()
  const me = useMe()
  const navigate = useNavigate()
  const client = useQueryClient()
  const { busy, run } = useAppTask(app.id)
  const hasProcess = app.managed && !app.external
  const cron = useCron(app.id, hasProcess && !app.load_failed)
  const [port, setPort] = useState(String(app.port || ''))
  const [member, setMember] = useState('')
  const [owner, setOwner] = useState(app.owner ?? '')
  const [deleting, setDeleting] = useState(false)
  const fromManifest = app.access_source === 'manifest'
  const portChanged = Number(port) !== app.port

  return (
    <div className="space-y-7">
      <Section title="运行">
        <Row label="启用" hint={app.enabled ? '关闭后停止进程，网关返回 503，定时任务不执行；重启 core 后保持关闭。' : '已禁用：网关返回 503。'}>
          <Switch checked={app.enabled} disabled={busy === 'enabled' || app.load_failed} onCheckedChange={(on) => run('enabled', () => appApi.action(app.id, on ? 'enable' : 'disable'), on ? '已启用' : '已禁用')} aria-label="启用" />
        </Row>
        {hasProcess && (
          <Row label="端口" hint="应用监听的本机端口，修改后会用新端口重启。">
            <input value={port} onChange={(e) => setPort(e.target.value.replace(/\D/g, ''))} inputMode="numeric" className={`${inputClass} w-28`} aria-label="端口" />
            <Button
              variant="primary"
              disabled={!portChanged || !port}
              loading={busy === 'port'}
              onClick={() => run('port', () => appApi.setPort(app.id, Number(port)), `端口已改为 ${port}`)}
            >
              保存
            </Button>
          </Row>
        )}
        {app.external && app.port > 0 && <Row label="端口" hint="外部应用的端口在 moe_external.yaml 里设置。">{app.port}</Row>}
      </Section>

      {!noProxy(app) && (
        <Section title="访问" description="谁能打开这个应用。">
          <Row label="访问模式" hint={fromManifest ? '已在 moe.yaml 中设置：改 moe.yaml 后重新部署。' : '公开：任何人；登录用户：有账号即可；仅成员：owner 和下面的成员。'}>
            <Segmented
              value={app.access}
              disabled={fromManifest || busy === 'access'}
              onChange={(value) => run('access', () => appApi.setAccess(app.id, value), `访问模式：${ACCESS_LABELS[value]}`)}
              options={[
                { value: 'public', label: '公开' },
                { value: 'login', label: '登录用户' },
                { value: 'private', label: '仅成员' },
              ]}
            />
          </Row>
          <div className="space-y-3 px-4 py-3.5">
            <div>
              <div className="text-sm font-semibold">成员</div>
              <div className="mt-0.5 text-[13px] text-muted">“仅成员”模式下可以访问，也能写应用共享的 KV。</div>
            </div>
            <div className="flex flex-wrap gap-2">
              {app.members.length === 0 && <span className="text-sm text-muted">还没有成员</span>}
              {app.members.map((m) => (
                <span key={m.user_id} className="inline-flex min-h-9 items-center gap-1 rounded-full bg-brand-soft py-1 pr-1.5 pl-3.5 text-sm font-medium">
                  {m.username}
                  <button
                    type="button"
                    aria-label={`移除 ${m.username}`}
                    onClick={() => run('member', () => appApi.removeMember(app.id, m.user_id), `已移除 ${m.username}`)}
                    className="grid size-7 cursor-pointer place-items-center rounded-full text-muted transition hover:bg-white/70 hover:text-danger active:scale-90"
                  >
                    <X className="size-4" />
                  </button>
                </span>
              ))}
            </div>
            <form
              className="flex gap-2"
              onSubmit={async (e) => {
                e.preventDefault()
                const name = member.trim()
                if (!name) return
                if ((await run('member', () => appApi.addMember(app.id, name), `已添加 ${name}`)) !== undefined) setMember('')
              }}
            >
              <input value={member} onChange={(e) => setMember(e.target.value)} placeholder="用户名" autoCapitalize="off" className={inputClass} aria-label="成员用户名" />
              <Button type="submit" variant="primary" disabled={!member.trim()} loading={busy === 'member'}>
                添加
              </Button>
            </form>
          </div>
        </Section>
      )}

      {hasProcess && (cron.data ?? []).length > 0 && (
        <Section title="定时任务" description="到点由平台请求应用的对应路径。">
          {(cron.data ?? []).map((job) => (
            <Row
              key={job.id}
              label={<span className="break-all">{job.name}</span>}
              hint={
                <span className="break-words">
                  <code className="font-mono">{job.path}</code> · {job.schedule ? `${job.schedule}${job.tz ? ` ${job.tz}` : ''}` : `一次 ${fullTime(job.at)}`}
                  {job.enabled ? ` · 下次 ${timeAgo(job.next_run_at)}` : ' · 已停用'}
                  {job.last_run_at && ` · 上次 ${timeAgo(job.last_run_at)} ${job.last_status ?? ''}`}
                  {job.failures > 0 && ` · 连续失败 ${job.failures} 次`}
                </span>
              }
            >
              <Button
                size="sm"
                loading={busy === `run${job.id}`}
                onClick={async () => {
                  const out = await run(`run${job.id}`, () => appApi.cronRun(app.id, job.id))
                  if (out) out.ok ? toast(`执行成功：${out.status}`) : toast.error(`执行失败：${out.status}`)
                }}
              >
                <Play className="size-3.5" />
                执行
              </Button>
              <Switch checked={job.enabled} onCheckedChange={(on) => run(`cron${job.id}`, () => appApi.cronEnabled(app.id, job.id, on))} aria-label={`启用 ${job.name}`} />
            </Row>
          ))}
        </Section>
      )}

      {me.data?.is_admin && !app.external && (
        <Section title="所有者" description="只有管理员能转移。所有者在这个应用里是 owner，可以管理它。">
          <div className="px-4 py-3.5">
            <Field label="用户名" hint={app.owner ? `现在是 ${app.owner}` : '现在没有所有者（平台应用）：只有管理员能管理'}>
              <div className="flex flex-wrap gap-2">
                <input value={owner} onChange={(e) => setOwner(e.target.value)} autoCapitalize="off" className={`${inputClass} min-w-0 flex-1`} />
                <Button variant="primary" disabled={owner.trim() === (app.owner ?? '')} loading={busy === 'owner'} onClick={() => run('owner', () => appApi.setOwner(app.id, owner.trim()), owner.trim() ? `所有者改为 ${owner.trim()}` : '已改为平台应用')}>
                  保存
                </Button>
              </div>
            </Field>
          </div>
        </Section>
      )}

      {!app.external && (
        <Section title="危险操作">
          <Row label="删除应用" hint="删除代码、数据、KV 和文件、日志和所有记录，名字会释放。无法恢复。">
            <Button variant="danger" onClick={() => setDeleting(true)}>
              <Trash2 className="size-4" />
              删除
            </Button>
          </Row>
        </Section>
      )}
      <TypeToConfirm
        open={deleting}
        onOpenChange={setDeleting}
        title={`删除 ${app.id}`}
        name={app.id}
        action="永久删除"
        description={
          <>
            这会<b>永久删除</b>应用的代码、数据目录、应用在平台里的 KV 和文件、日志和部署记录，名字会释放。无法恢复。
          </>
        }
        onConfirm={async () => {
          await appApi.remove(app.id)
          toast(`${app.id} 已删除`)
          await client.invalidateQueries({ queryKey: ['apps'] })
          navigate('/apps', { replace: true })
        }}
      />
    </div>
  )
}
