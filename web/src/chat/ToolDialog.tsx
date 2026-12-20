import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { diffLines } from 'diff'
import { X } from 'lucide-react'
import { parseAnsiLines } from '@/api/ansi'
import { client } from './client'

type Detail = {
  name: string
  description?: string
  path?: string
  input?: string
  old?: string
  output?: string
  done: boolean
  failed: boolean
  truncated: boolean
}

function Changes({ old = '', input = '' }: Detail) {
  const changes = old.length + input.length < 100_000 && diffLines(old, input, { timeout: 60 })
  if (!changes) return <><pre>修改前：{'\n'}{old}</pre><pre>修改后：{'\n'}{input}</pre></>
  return <pre>{changes.map((part, i) => (
    <span key={i} className={part.added ? 'added' : part.removed ? 'removed' : ''}>
      {part.value.replace(/\n$/, '').split('\n').map(line => `${part.added ? '+' : part.removed ? '-' : ' '} ${line}\n`).join('')}
    </span>
  ))}</pre>
}

function Output({ text }: { text: string }) {
  if (!text.includes('\x1b') || text.length > 200_000) return <pre>{text}</pre>
  return <pre>{parseAnsiLines(text.split('\n')).map((line, i) => (
    <span key={i}>{line.map(({ text, style }, j) => (
      <span key={j} style={{ color: style.fg, backgroundColor: style.bg, fontWeight: style.bold ? 700 : undefined }}>{text}</span>
    ))}{'\n'}</span>
  ))}</pre>
}

export function ToolDialog({ session, call, title, copy, close }: {
  session: string
  call: string
  title: string
  copy: (text: string, button: HTMLElement) => void
  close: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [full, setFull] = useState(false)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  const { data, error, refetch, isFetching } = useQuery({
    queryKey: [client.base, 'tool', session, call, full],
    queryFn: () => client.request<Detail>(`/tool/${session}/${encodeURIComponent(call)}${full ? '?full=1' : ''}`),
    retry: false,
    gcTime: 0,
  })
  return (
    <dialog ref={dialog} aria-label="工具详情" className="z-dialog tool-detail" onCancel={close}>
      <header>{title} {data?.failed && <small className="z-error">失败</small>}
        <button aria-label="关闭" onClick={close}><X size={18} /></button>
      </header>
      {data && <div>
        {data.path && <p>{data.path}</p>}
        {data.description && <p>{data.description}</p>}
        {data.name === 'Edit' && !data.truncated ? <Changes {...data} /> : <>
          {data.old && <pre>修改前：{'\n'}{data.old}</pre>}
          {data.name === 'Bash' && data.input && (
            <button title="复制" onClick={e => copy(data.input!, e.currentTarget)}>复制{data.truncated ? '可见' : ''}命令</button>
          )}
          {data.input && <pre>{data.input}</pre>}
        </>}
        {data.output && <><small>输出</small><Output text={data.output} /></>}
        {data.truncated && <button onClick={() => setFull(true)}>已截取前 2 KB · 加载完整内容</button>}
      </div>}
      {isFetching ? '读取中…' : error || !data?.done ? (
        <button onClick={() => void refetch()}>{error?.message || '尚未收到结果'} · 刷新</button>
      ) : null}
    </dialog>
  )
}
