import { useState } from 'react'
import { MessageSquarePlus, Wrench } from 'lucide-react'
import { api } from '@/api/client'
import { client, message, type Overview, type Presentation } from './client'
import { DirectoryPicker } from './DirectoryPicker'

import { beginDiscussion, captureTest, setTest } from './shared'
import { pack } from './attachments'

export function RelatedActions({
  app,
  instanceResource,
  overview,
  directory,
  onCreated,
}: {
  app: Presentation
  instanceResource: string
  overview: Overview
  directory: string
  onCreated: (id: string) => void
}) {
  const [cwd, setDir] = useState(app.discussionDir || directory)
  const [busy, setBusy] = useState(false)
  const [error, fail] = useState('')
  async function maintain() {
    const tool = app.tool
    if (!tool) return
    const test = captureTest(app)
    setBusy(true)
    fail('')
    try {
      const current = (await api<Presentation[]>('GET', '/api/lite/library')).find(
        (t) => t.resource === app.resource,
      )?.tool
      if (!current || current.version !== tool.version || current.intent !== tool.intent)
        throw Error('应用已变化，请重新打开')
      if (current.preferred) {
        setTest(current.preferred, test)
        onCreated(current.preferred)
        return
      }
      const id = crypto.randomUUID()
      const initialize = beginDiscussion()
      const { name, project, version, intent } = tool
      await client.save(id, {
        rev: 0,
        cwd: '',
        maintenance: { name, project, version, intent },
        text: '',
        quote: pack([
          { source: '修改应用', text: `Source project: ${name}. Changes may affect other uses.` },
        ]),
      })
      initialize(id)
      setTest(id, test)
      onCreated(id)
    } catch (e) {
      fail(message(e))
    } finally {
      setBusy(false)
    }
  }
  async function start(kind: 'discussion') {
    setBusy(true)
    fail('')
    const id = crypto.randomUUID()
    const initialize = beginDiscussion(instanceResource)
    const base = app.standalone ? `apps/${encodeURIComponent(app.name)}` : `workspaces/${app.scope}`
    try {
      await api('POST', `/api/lite/${base}/members`, {
        id,
        kind,
        resource: app.resource,
        cwd: app.discussionDir ? cwd : undefined,
        title: '',
      })
      initialize(id)
      onCreated(id)
    } catch (e) {
      fail(message(e))
      setBusy(false)
    }
  }
  return (
    <fieldset className="related-actions" disabled={busy}>
      {app.discussionDir && (
        <DirectoryPicker api={client} overview={overview} value={cwd} onChange={setDir} />
      )}
      <button onClick={() => void start('discussion')}>
        <MessageSquarePlus size={16} />
        新建相关讨论
      </button>
      {app.tool && (
        <>
          <strong>
            {app.handler ? '打开器' : '应用'} · {app.tool.name}
          </strong>
          <small>{app.tool.shared ? '多个工作共用此源码' : '修改源码会影响使用此工具的页面'}</small>
          <button onClick={() => void maintain()}>
            <Wrench size={16} />
            修改应用
          </button>
          {overview.items
            .filter((s) => app.tool?.sessions?.includes(s.id))
            .map((s) => (
              <button key={s.id} onClick={() => onCreated(s.id)}>
                {s.archived ? '已归档 · ' : ''}
                {s.title || '维护讨论'}
              </button>
            ))}
        </>
      )}
      {error && (
        <p role="alert" className="z-error">
          {error}
        </p>
      )}
    </fieldset>
  )
}
