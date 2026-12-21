import { useState } from 'react'
import { FolderPlus, MessageSquarePlus, Wrench } from 'lucide-react'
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
  const [reuse, setReuse] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, fail] = useState('')
  async function start(kind: 'discussion' | 'development' | 'reuse') {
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
        cwd: kind === 'reuse' || app.discussionDir ? cwd : undefined,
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
      {reuse ? (
        <>
          <strong>在新任务中使用 {app.title}</strong>
          <DirectoryPicker api={client} overview={overview} value={cwd} onChange={setDir} />
          <small>先创建对话，AI 可只读查看来源数据。复用后应用可读取所选目录中的普通文件。</small>
          <div>
            <button
              onClick={() => {
                setReuse(false)
                fail('')
              }}
            >
              返回
            </button>
            <button className="z-primary" onClick={() => void start('reuse')}>
              创建任务
            </button>
          </div>
        </>
      ) : (
        <>
          {app.discussionDir && (
            <DirectoryPicker api={client} overview={overview} value={cwd} onChange={setDir} />
          )}
          <button onClick={() => void start('discussion')}>
            <MessageSquarePlus size={16} />
            新建相关讨论
          </button>
          {!app.handler && (
            <>
              <button onClick={() => void start('development')}>
                <Wrench size={16} />
                修改应用
              </button>
              <button
                onClick={() => {
                  setReuse(true)
                  fail('')
                }}
              >
                <FolderPlus size={16} />
                在新任务中使用…
              </button>
            </>
          )}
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
