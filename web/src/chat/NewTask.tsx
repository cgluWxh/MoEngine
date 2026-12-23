import { useState } from 'react'
import { MessageSquare, MessageSquarePlus, SquareArrowOutUpRight, Wrench } from 'lucide-react'
import { api } from '@/api/client'
import { client, message, type Overview, type Presentation, type ResourceDetails } from './client'
import { DirectoryPicker } from './DirectoryPicker'
import { beginDiscussion, captureTest, setTest } from './shared'
import { pack } from './attachments'

// Prepare a discussion draft. Work, membership and the use are recorded when
// its first message is accepted, not here.
export async function discussResource(
  resource: string,
  options: { cwd?: string; selection?: { text: string; source?: string; reply?: string } } = {},
) {
  const id = crypto.randomUUID()
  const initialize = beginDiscussion(resource)
  await api('POST', '/api/lite/discussions', { id, resource, ...options })
  initialize(id)
  return id
}

function useRun(onCreated: (id: string) => void) {
  const [busy, setBusy] = useState(false)
  const [error, fail] = useState('')
  async function run(action: () => Promise<string>) {
    setBusy(true)
    fail('')
    try {
      onCreated(await action())
    } catch (e) {
      fail(message(e))
    } finally {
      setBusy(false)
    }
  }
  const alert = error && (
    <p role="alert" className="z-error">
      {error}
    </p>
  )
  return { busy, run, alert }
}
type Props = {
  app: Presentation
  details: ResourceDetails
  overview: Overview
  onCreated: (id: string) => void
}

// Two ways to start: beside the resource's own work, or as separate work.
export function StartActions({
  app,
  details,
  overview,
  onCreated,
  start,
  starting,
}: Props & { start: () => void; starting: boolean }) {
  const { discussionDir } = details
  const [cwd, setDir] = useState(discussionDir)
  const { busy, run, alert } = useRun(onCreated)
  const kind = app.handler ? '文件' : '应用'
  const member =
    app.scope &&
    (overview.items.find((s) => s.id === app.scope) ??
      overview.items.find((s) => s.scope === app.scope))
  const work = member && (member.group || member.title)
  return (
    <fieldset className="related-actions" disabled={busy || starting}>
      <button
        onClick={() =>
          void run(() => discussResource(app.resource, discussionDir ? { cwd } : undefined))
        }
      >
        <MessageSquarePlus size={16} />
        <span>{work ? `在 ${work} 中讨论` : `讨论此${kind}`}</span>
      </button>
      {discussionDir && (
        <DirectoryPicker
          api={client}
          overview={overview}
          value={cwd || discussionDir}
          onChange={setDir}
        />
      )}
      {app.resourceId && (
        <button onClick={start}>
          <SquareArrowOutUpRight size={16} />
          <span>参考此{kind}开始新任务</span>
        </button>
      )}
      {alert}
    </fieldset>
  )
}

// Changing the tool itself, which can affect every page that uses it.
export function ToolActions({ app, details, overview, onCreated }: Props) {
  const { busy, run, alert } = useRun(onCreated)
  if (!details.tool) return null
  const tool = details.tool
  // A single-file app is registered under an ID. Show its title instead.
  const name = app.handler ? tool.name : app.title
  const sessions = overview.items.filter((s) => tool.sessions?.includes(s.id))
  const current = sessions.find((s) => s.id === tool.preferred)
  const maintain = async () => {
    const test = captureTest(app)
    // Details may have been open for a while. Confirm this one target only.
    const current = (
      await api<ResourceDetails>('GET', `/api/lite/resources/${encodeURIComponent(app.resource)}`)
    ).tool
    if (!current || current.version !== tool.version || current.intent !== tool.intent)
      throw Error('应用已变化，请重新打开')
    if (current.preferred) {
      setTest(current.preferred, test)
      return current.preferred
    }
    const id = crypto.randomUUID()
    const initialize = beginDiscussion()
    const { project, version, intent } = tool
    await client.save(id, {
      rev: 0,
      cwd: '',
      maintenance: { name: tool.name, project, version, intent },
      text: '',
      quote: pack([
        {
          source: '修改应用',
          text: `Source project: ${tool.name}. Changes may affect other uses.`,
        },
      ]),
    })
    initialize(id)
    setTest(id, test)
    return id
  }
  return (
    <fieldset className="related-actions tool-actions" disabled={busy}>
      <h3>{app.handler ? `正在应用 ${name} 中打开` : `应用 ${name}`}</h3>
      <button onClick={() => void run(maintain)}>
        <Wrench size={16} />
        <span>
          修改 {name}
          <small>
            {current ? `继续「${current.title || '维护讨论'}」` : '新建对话'}
            {tool.shared ? ' · 会影响其他使用它的工作' : ''}
          </small>
        </span>
      </button>
      {sessions
        .filter((s) => s !== current)
        .map((s) => (
          <button key={s.id} onClick={() => onCreated(s.id)}>
            <MessageSquare size={16} />
            <span>
              {s.title || '维护讨论'}
              <small>{s.archived ? '已归档的修改对话' : '修改对话'}</small>
            </span>
          </button>
        ))}
      {alert}
    </fieldset>
  )
}
