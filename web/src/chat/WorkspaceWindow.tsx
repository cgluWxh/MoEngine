import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Boxes, FileText, MessageSquare, PencilLine, Plus, X } from 'lucide-react'
import { api } from '@/api/client'
import { beginDiscussion } from './shared'
import { client, displayPath, type Overview, type Presentation, type Session } from './client'
import { pack } from './attachments'

export async function discussionDraft(parent: Session) {
  const id = crypto.randomUUID()
  const initialize = beginDiscussion()
  await client.save(id, {
    rev: 0,
    text: '',
    cwd: parent.cwd,
    discussionOf: parent.id,
    quote: pack([
      {
        source: '工作区 · ' + (parent.group || parent.title),
        text: `Working directory: ${parent.cwd}`,
      },
    ]),
  })
  initialize(id)
  return id
}

type Props = {
  scope: string
  overview: Overview
  items: Presentation[]
  pick: (id: string) => void
  select: (resource: string) => void
  refresh: () => void
  close: () => void
  back: () => void
}

export function workspaceContents(
  scope: string,
  overview: Pick<Overview, 'items'>,
  items: Presentation[],
) {
  const members = overview.items.filter((s) => s.scope === scope)
  const resources = items
    .filter((t) => !t.standalone && t.scope === scope)
    .sort((a, b) => b.seq - a.seq)
  return { members, resources }
}

export function WorkspaceWindow({
  scope,
  overview,
  items,
  pick,
  select,
  refresh,
  close,
  back,
}: Props) {
  const { members, resources } = workspaceContents(scope, overview, items)
  const path = `/api/lite/workspaces/${scope}`
  const workspace = useQuery({
    queryKey: ['workspace', scope],
    queryFn: () => api<{ title: string }>('GET', path),
  })
  const title = members[0]?.group && (workspace.data?.title || members[0].group)
  const [name, edit] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, fail] = useState('')
  async function save(title?: string) {
    setBusy(true)
    fail('')
    try {
      if (title !== undefined) {
        await api('PATCH', path, { title: title.trim() })
        await workspace.refetch()
        edit(undefined)
        refresh()
      } else {
        const parent = members.find((s) => s.id === scope) ?? members[0]
        if (!parent) throw Error('原工作不可用')
        const id = await discussionDraft(parent)
        refresh()
        pick(id)
      }
    } catch (e) {
      fail(e instanceof Error ? e.message : '操作失败')
    } finally {
      setBusy(false)
    }
  }
  return (
    <aside className="sessions library workspace-window" aria-label="工作区">
      <header>
        <strong>{title ? '工作区' : '相关资源'}</strong>
        <button title="关闭工作区" onClick={close}>
          <X size={16} />
        </button>
      </header>
      {title &&
        (name === undefined ? (
          <div className="workspace-name">
            <strong>{title}</strong>
            <button
              title="重命名工作区"
              disabled={!workspace.data || busy}
              onClick={() => edit(title)}
            >
              <PencilLine size={16} />
            </button>
          </div>
        ) : (
          <form
            className="workspace-name"
            onSubmit={(e) => {
              e.preventDefault()
              void save(name)
            }}
          >
            <input
              aria-label="工作区名称"
              autoFocus
              value={name}
              onChange={(e) => edit(e.target.value)}
              maxLength={64}
            />
            <button disabled={busy || !name.trim()}>保存</button>
            <button type="button" onClick={() => edit(undefined)}>
              取消
            </button>
          </form>
        ))}
      {(error || workspace.error) && (
        <p role="alert" className="z-error">
          {error || workspace.error?.message}
        </p>
      )}
      <div className="library-items">
        <h3>相关资源 · {resources.length}</h3>
        {resources.map((t) => (
          <button key={t.resource} disabled={t.unavailable} onClick={() => select(t.resource)}>
            {t.handler ? <FileText size={16} /> : <Boxes size={16} />}
            <span>
              {t.title}
              <small>{t.unavailable ? '资源不可用' : t.name}</small>
            </span>
          </button>
        ))}
        <h3>相关对话 · {members.length}</h3>
        {members.map((s) => (
          <button key={s.id} onClick={() => pick(s.id)}>
            <MessageSquare size={16} />
            <span>
              {s.title || '新对话'}
              <small>
                {s.id === scope ? '初始对话' : s.kind === 'development' ? '应用开发' : '相关讨论'}
                {s.archived ? ' · 已归档' : ''} ·{' '}
                {displayPath(s.cwd || overview.directory, overview.home)}
              </small>
            </span>
          </button>
        ))}
      </div>
      <button className="z-primary" disabled={!workspace.data || busy} onClick={() => void save()}>
        <Plus size={16} />
        新建对话
      </button>
      <button onClick={back}>全部对话</button>
    </aside>
  )
}
