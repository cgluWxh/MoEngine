import { useLayoutEffect, useRef, useState } from 'react'
import { api } from '@/api/client'
import { client, type Overview, type Presentation, message } from './client'
import { DirectoryPicker } from './DirectoryPicker'

export function NewTask({
  id,
  overview,
  app,
  close,
  pick,
  refresh,
}: {
  id: string
  overview: Overview
  app?: Presentation
  close: () => void
  pick: (s: string) => void
  refresh: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [cwd, setDir] = useState(overview.directory),
    [busy, setBusy] = useState(false),
    [error, fail] = useState('')
  useLayoutEffect(() => {
    dialog.current?.showModal()
  }, [])
  async function start(kind: string) {
    setBusy(true)
    const next = crypto.randomUUID()
    try {
      if (kind === 'task') {
        if (cwd !== overview.directory) await client.save(next, { rev: 0, cwd, text: '', quote: '' })
      } else
        await api('POST', `/api/lite/workspaces/${id}/members`, {
          id: next,
          kind,
          resource: app?.resource,
          cwd,
          title: kind === 'development' ? `修改 ${app?.title}` : '',
        })
      refresh()
      close()
      pick(next)
    } catch (e) {
      fail(message(e))
      setBusy(false)
    }
  }
  return (
    <dialog ref={dialog} className="z-dialog workspace-history" onClose={close}>
      <header>
        新建<button onClick={close}>关闭</button>
      </header>
      {app && (
        <>
          <button disabled={busy} onClick={() => void start('discussion')}>
            相关讨论 · {app.title}
          </button>
          <button disabled={busy} onClick={() => void start('development')}>
            修改应用 · 项目目录
          </button>
        </>
      )}
      <hr />
      <p>独立任务的工作目录</p>
      <DirectoryPicker api={client} overview={overview} value={cwd} onChange={setDir} />
      <button disabled={busy} onClick={() => void start('task')}>
        新任务 · 空白对话
      </button>
      {app && (
        <button disabled={busy} onClick={() => void start('reuse')}>
          新任务中使用 {app.title}（沿用应用数据）
        </button>
      )}
      {error && <p role="alert">{error}</p>}
    </dialog>
  )
}
