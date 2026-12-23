import { useState } from 'react'
import { MessageSquarePlus, Wrench } from 'lucide-react'
import { api } from '@/api/client'
import { client, message, type Overview, type Presentation } from './client'
import { DirectoryPicker } from './DirectoryPicker'

import { beginDiscussion } from './shared'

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
  async function start(kind: 'discussion' | 'development') {
    setBusy(true)
    fail('')
    const id = crypto.randomUUID()
    const initialize = beginDiscussion(kind === 'discussion' ? instanceResource : undefined)
    const base = app.standalone ? `apps/${encodeURIComponent(app.name)}` : `workspaces/${app.scope}`
    try {
      await api('POST', `/api/lite/${base}/members`, {
        id,
        kind,
        resource: app.resource,
        cwd: app.discussionDir ? cwd : undefined,
        title: kind === 'development' ? `修改 ${app.title}` : '',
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
      {!app.handler && (
        <button onClick={() => void start('development')}>
          <Wrench size={16} />
          修改应用
        </button>
      )}
      {error && (
        <p role="alert" className="z-error">
          {error}
        </p>
      )}
    </fieldset>
  )
}
