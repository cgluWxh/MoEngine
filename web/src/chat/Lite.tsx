import { useEffect, useRef, useState } from 'react'
import { useLocation } from 'react-router'
import { ConsoleFrame } from '@/layout/ConsoleFrame'
import { useQuery } from '@tanstack/react-query'
import {
  Archive,
  ArchiveRestore,
  Pencil,
  Check,
  Boxes,
  ChevronUp,
  MessageSquare,
  X,
  LogOut,
  Pin,
  PinOff,
  Plus,
  Search,
} from 'lucide-react'
import { client, displayPath, type Overview } from './client'
import { agentName } from './agents'
import { QuotaRing } from '@/layout/QuotaRing'
import { MachinePanel } from '@/layout/MachinePanel'
import { Workbench, type Surface, type ListProps } from './Workbench'
import { Modal } from './Modal'
import { DirectoryPicker } from './DirectoryPicker'
import './lite.css'
import { discussionDraft } from './WorkspaceWindow'

function SessionList({ id, data, refresh, pick, create, workspace }: ListProps) {
  const [search, setSearch] = useState(''),
    [archive, setArchive] = useState(false),
    [failure, fail] = useState('')
  const [editing, edit] = useState<string>()
  const [saving, save] = useState(false)
  async function rename(session: string, title: string) {
    if (saving || !title.trim()) return
    save(true)
    fail('')
    try {
      await client.request('/title/' + session, 'PATCH', { title: title.trim() })
      edit(undefined)
    } catch (e) {
      fail((e as Error).message)
    } finally {
      save(false)
      refresh()
    }
  }
  const [expanded, expand] = useState<Record<string, boolean>>({})
  const current = data?.items.find((s) => s.id === id)
  useEffect(() => {
    const scope = current?.scope
    if (scope) expand((old) => ({ ...old, [scope]: true }))
    const frame = requestAnimationFrame(() =>
      document.querySelector('.session-items > .current')?.scrollIntoView({ block: 'nearest' }),
    )
    return () => cancelAnimationFrame(frame)
  }, [current?.scope, id])
  const groups = new Map<string, Overview['items']>()
  for (const s of data.items) {
    if (Boolean(s.archived) !== archive) continue
    const key = s.pendingFork ? 'pending:' + s.id : (s.group && s.scope) || s.id
    const group = groups.get(key) ?? []
    group.push(s)
    groups.set(key, group)
  }
  const items = [...groups.values()].filter((group) =>
    group.some((s) =>
      [s.group, s.resources, s.title, s.cwd]
        .join(' ')
        .toLowerCase()
        .includes(search.trim().toLowerCase()),
    ),
  )
  function discussion(parent: Overview['items'][number]) {
    if (archive || parent.pendingFork || (!parent.scope && parent.draft && !parent.at)) return null
    return (
      <button
        title={`在此工作中新建对话：${parent.group || parent.title}`}
        disabled={saving}
        onClick={async () => {
          save(true)
          try {
            const next = await discussionDraft(parent)
            refresh()
            pick(next)
          } catch (e) {
            fail((e as Error).message)
          } finally {
            save(false)
          }
        }}
      >
        <Plus size={14} />
      </button>
    )
  }
  function flag(id: string, action: string) {
    void client
      .control(id, action)
      .then(refresh)
      .catch((e) => fail(e.message))
  }
  return (
    <aside className="sessions">
      <header>
        <strong>对话</strong>
        <button className="z-primary" onClick={create}>
          <Plus size={16} />
          新对话
        </button>
      </header>
      <label>
        <Search size={15} />
        <input
          placeholder="搜索工作区、对话、资源或目录"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
      </label>
      {failure && <div className="z-error">{failure}</div>}
      <div className="session-items">
        {items.flatMap((group) => {
          const first = group[0],
            key = first.scope || first.id
          const show = !!search || expanded[key]
          const header =
            first.group && group.length > 1 && !first.pendingFork
              ? [
                  <section className="workspace-group" key={'group:' + key}>
                    <button
                      className="group-heading"
                      aria-expanded={!!show}
                      onClick={() => expand({ ...expanded, [key]: !show })}
                    >
                      {show ? '▾' : '▸'} {first.group} · {group.length}
                      {group.some((s) => s.running) ? ' · 运行中' : ''}
                    </button>
                    {discussion(group.find((s) => s.id === key) ?? first)}
                    <button title={`查看工作区：${first.group}`} onClick={() => workspace(key)}>
                      <Boxes size={16} />
                    </button>
                  </section>,
                ]
              : []
          if (header.length && !show) return header
          return [
            ...header,
            ...group.map((s) =>
              editing === s.id && s.canRename ? (
                <form
                  key={s.id}
                  onSubmit={(e) => {
                    e.preventDefault()
                    const title = String(new FormData(e.currentTarget).get('title') || '')
                    void rename(s.id, title)
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape' && !e.nativeEvent.isComposing) {
                      e.preventDefault()
                      e.stopPropagation()
                      if (!saving) edit(undefined)
                    }
                  }}
                >
                  <input
                    autoFocus
                    onFocus={(e) => e.currentTarget.select()}
                    name="title"
                    aria-label="对话标题"
                    defaultValue={s.title}
                    required
                    pattern=".*\S.*"
                    maxLength={200}
                    disabled={saving}
                  />
                  <button title="保存标题" disabled={saving}>
                    <Check size={17} />
                  </button>
                  <button
                    title="取消重命名"
                    type="button"
                    disabled={saving}
                    onClick={() => edit(undefined)}
                  >
                    <X size={17} />
                  </button>
                </form>
              ) : (
                <div
                  key={s.id}
                  className={(id === s.id ? 'current' : '') + (header.length ? ' member' : '')}
                >
                  <button onClick={() => pick(s.id)} title={s.title + '\n' + s.cwd}>
                    <strong>
                      {s.running ? <i /> : s.failed ? '! ' : s.pinned ? <Pin size={13} /> : null}
                      {s.id !== id &&
                      Number(localStorage.getItem('zergit.read:' + s.id) || s.at) < s.at
                        ? '● '
                        : ''}
                      {s.title || '新对话'}
                    </strong>
                    <small>
                      <span>
                        {s.pendingFork
                          ? '待发送分支 · '
                          : s.kind === 'fork'
                            ? '分支 · '
                            : s.kind === 'development'
                              ? '开发 · '
                              : s.kind === 'discussion'
                                ? '讨论 · '
                                : ''}
                        {s.draft ? '草稿 · ' : ''}
                        {s.agent && s.agent !== 'claude' ? agentName(s.agent) + ' · ' : ''}
                      </span>
                      <span className="path">
                        <bdi dir="ltr">{displayPath(s.cwd || data.directory, data.home)}</bdi>
                      </span>
                    </small>
                  </button>
                  <div>
                    {!header.length && discussion(s)}
                    {s.canRename && (
                      <button
                        title="重命名对话"
                        disabled={saving}
                        onClick={() => {
                          fail('')
                          edit(s.id)
                        }}
                      >
                        <Pencil size={14} />
                      </button>
                    )}
                    {!archive && (
                      <button
                        title={s.pinned ? '取消置顶' : '置顶'}
                        onClick={() => flag(s.id, s.pinned ? 'clear' : 'pin')}
                      >
                        {s.pinned ? <PinOff size={14} /> : <Pin size={14} />}
                      </button>
                    )}
                    <button
                      title={archive ? '恢复' : '归档'}
                      onClick={() => flag(s.id, archive ? 'clear' : 'archive')}
                    >
                      {archive ? <ArchiveRestore size={14} /> : <Archive size={14} />}
                    </button>
                  </div>
                </div>
              ),
            ),
          ]
        })}
        {!items.length && (
          <p>{search ? '没有匹配的会话' : archive ? '还没有归档' : '还没有对话'}</p>
        )}
      </div>
      <button className="archive-link" onClick={() => setArchive(!archive)}>
        <Archive size={15} />
        {archive ? '返回最近对话' : '已归档'}
      </button>
    </aside>
  )
}
async function logoutLocal() {
  await fetch('/logout', { method: 'POST' })
  location.replace('/login')
}

function Preferences({ core }: { core?: string }) {
  const { data, error, refetch } = useQuery({
    queryKey: [client.base, 'sessions'],
    queryFn: client.list,
  })
  const [failure, fail] = useState('')
  return (
    <div className="preferences">
      <h2>新对话的默认工作目录</h2>
      <p>
        已有对话仍在它原来的目录中继续。请选择可信任的目录，AI 可以在其中直接执行命令和修改文件。
      </p>
      {data && (
        <DirectoryPicker
          api={client}
          overview={data}
          value={data.directory}
          onChange={(path) => {
            fail('')
            void client
              .setDir(path)
              .then(() => refetch())
              .catch((e) => fail(e.message))
          }}
        />
      )}
      <p className="z-error">{failure || error?.message}</p>
      {!core && (
        <button className="z-primary" onClick={logoutLocal}>
          <LogOut size={16} />
          退出本机登录
        </button>
      )}
    </div>
  )
}
export default function Lite({ core }: { core?: string }) {
  const { pathname } = useLocation()
  const [surface, setSurface] = useState<Surface>()
  const settings = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  const [panel, showPanel] = useState(false)
  const { data, refetch } = useQuery({
    queryKey: [client.base, 'sessions'],
    queryFn: client.list,
    enabled: !core,
    refetchInterval: (query) => (query.state.data?.items.some((s) => s.running) ? 30_000 : false),
  })
  function openSettings() {
    setOpen(true)
    settings.current?.showModal()
  }
  const route = pathname.startsWith('/chat/') ? pathname.slice(6) : ''
  useEffect(() => {
    if (!core) return
    function receive(e: MessageEvent) {
      if (e.source !== parent || e.origin !== core) return
      if (e.data?.type === 'moe.chat') surface?.chat()
      if (e.data?.type === 'moe.apps') surface?.apps()
      if (e.data?.type === 'moe.preferences') {
        setOpen(true)
        settings.current?.showModal()
      }
      if (e.data?.type === 'moe.ping')
        void fetch('/api/v1/console')
          .then((r) => {
            if (r.ok) parent.postMessage({ type: 'moe.pong' }, e.origin)
            else if (r.status === 401) parent.postMessage({ type: 'moe.expired' }, e.origin)
          })
          .catch(() => {})
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [core, surface])
  function toolbar(mobile: boolean) {
    return (
      <>
        {(['chat', 'apps'] as const).map((side) => {
          const Icon = side === 'apps' ? Boxes : MessageSquare
          const label = side === 'apps' ? '资源' : '对话'
          const expanded = surface?.menu === side
          const active = mobile ? surface?.visible === side : expanded
          return (
            <button
              type="button"
              className="lite-tool"
              key={side}
              aria-expanded={expanded}
              aria-pressed={active}
              title={label}
              aria-label={label}
              onClick={() => surface?.[side]()}
            >
              <Icon size={19} />
              <span>{label}</span>
              {mobile && active && <ChevronUp size={13} />}
              {side === 'chat' && surface?.attention && <i aria-label="有对话待查看" />}
            </button>
          )
        })}
        {!mobile && <div className="flex-1" />}
        <QuotaRing quota={data?.quota} onOpen={() => (data ? showPanel(true) : openSettings())} />
      </>
    )
  }
  const body = (
    <main className="zergit">
      <div className="workbench-host">
        <Workbench
          core={core}
          route={route}
          surface={setSurface}
          list={(props) => <SessionList {...props} />}
        />
      </div>
      {panel && data && (
        <MachinePanel
          name="本机"
          connection="已连接 · 直连"
          quota={data.quota}
          quotas={data.quotas}
          agents={data.agents}
          defaults={data.defaults}
          close={() => showPanel(false)}
          settings={openSettings}
          save={async (defaults) => {
            await client.saveDefaults(defaults)
            await refetch()
          }}
        />
      )}
      <Modal
        ref={settings}
        className="z-dialog local-settings"
        aria-label="本机设置"
        onClose={(e) => {
          if (e.target === e.currentTarget) setOpen(false)
        }}
      >
        <header>
          本机设置
          <button aria-label="关闭设置" onClick={() => settings.current?.close()}>
            <X size={18} />
          </button>
        </header>
        {open && <Preferences core={core} />}
      </Modal>
    </main>
  )
  return core ? (
    <div className="console-frame workspace">{body}</div>
  ) : (
    <ConsoleFrame
      workspace
      account={{ name: '本机', local: true, logout: logoutLocal }}
      toolbar={toolbar}
    >
      {body}
    </ConsoleFrame>
  )
}
