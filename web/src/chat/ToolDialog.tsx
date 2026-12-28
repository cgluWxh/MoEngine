import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { diffLines } from 'diff'
import { X } from 'lucide-react'
import { parseAnsiLines } from '@/api/ansi'
import { Code, CodeBlock, type Copy } from './Code'
import { client } from './client'

type Detail = {
  name: string
  description?: string
  path?: string
  input?: string
  old?: string
  output?: string
  image?: boolean
  done: boolean
  failed: boolean
  truncated: boolean
}

function Changes({ old = '', input = '', path }: Detail) {
  const changes = old.length + input.length < 100_000 && diffLines(old, input, { timeout: 60 })
  if (!changes)
    return (
      <>
        <pre>
          修改前：{'\n'}
          {old}
        </pre>
        <pre>
          修改后：{'\n'}
          {input}
        </pre>
      </>
    )
  return (
    <pre className="tool-diff">
      {changes.map((part, i) => (
        <span key={i} className={part.added ? 'added' : part.removed ? 'removed' : ''}>
          <Code
            path={path}
            text={part.value
              .replace(/\n$/, '')
              .split('\n')
              .map((line) => `${part.added ? '+' : part.removed ? '-' : ' '} ${line}\n`)
              .join('')}
          />
        </span>
      ))}
    </pre>
  )
}

const languages: Record<string, string> = { Bash: 'bash', PowerShell: 'powershell', Diff: 'diff' }

function Input({ data, copy }: { data: Detail; copy: Copy }) {
  let text = data.input || ''
  let language = languages[data.name] ?? ''
  const path = ['Write', 'Edit'].includes(data.name) ? data.path : undefined
  if (!path && !language && /^\s*[{[]/.test(text)) {
    try {
      text = JSON.stringify(JSON.parse(text), null, 2)
      language = 'json'
    } catch {
      /* Keep non-JSON tool input verbatim. */
    }
  }
  return <CodeBlock {...{ text, language, path, copy }} truncated={data.truncated} />
}

function Output({ text }: { text: string }) {
  if (!text.includes('\x1b') || text.length > 200_000) return <pre>{text}</pre>
  return (
    <pre>
      {parseAnsiLines(text.split('\n')).map((line, i) => (
        <span key={i}>
          {line.map(({ text, style }, j) => (
            <span
              key={j}
              style={{
                color: style.fg,
                backgroundColor: style.bg,
                fontWeight: style.bold ? 700 : undefined,
              }}
            >
              {text}
            </span>
          ))}
          {'\n'}
        </span>
      ))}
    </pre>
  )
}

import { Modal } from './Modal'

export function ToolDialog({
  session,
  call,
  title,
  copy,
  close,
}: {
  session: string
  call: string
  title: string
  copy: (text: string, button: HTMLElement) => void
  close: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [full, setFull] = useState(false)
  const [missing, setMissing] = useState(false)
  // Reopening a tool should not reuse the previous decoded image from browser memory.
  const [preview] = useState(() => crypto.randomUUID())
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  const { data, error, refetch, isFetching } = useQuery({
    queryKey: [client.base, 'tool', session, call, full],
    queryFn: () =>
      client.request<Detail>(
        `/tool/${session}/${encodeURIComponent(call)}${full ? '?full=1' : ''}`,
      ),
    retry: false,
    gcTime: 0,
  })
  return (
    <Modal
      ref={dialog}
      dismiss={close}
      aria-label="工具详情"
      className="z-dialog tool-detail"
      onCancel={close}
    >
      <header>
        {title} {data?.failed && <small className="z-error">失败</small>}
        <button aria-label="关闭" onClick={close}>
          <X size={18} />
        </button>
      </header>
      {data && (
        <div>
          {data.path && <p>{data.path}</p>}
          {data.description && <p>{data.description}</p>}
          {data.image &&
            (missing ? (
              <small>图片已移除或无法访问</small>
            ) : (
              <figure>
                <img
                  src={`${client.base}/tool/${session}/${encodeURIComponent(call)}?image=${preview}`}
                  alt={data.path || '读取的图片'}
                  onError={() => setMissing(true)}
                />
                <figcaption>当前文件 · 可能与读取时不同</figcaption>
              </figure>
            ))}
          {data.name === 'Edit' && !data.truncated ? (
            <Changes {...data} />
          ) : (
            <>
              {data.old && (
                <pre>
                  修改前：{'\n'}
                  {data.old}
                </pre>
              )}
              {data.input && <Input data={data} copy={copy} />}
            </>
          )}
          {data.output && (
            <>
              <small>输出</small>
              {data.name === 'Read' && !data.failed ? (
                <CodeBlock
                  text={data.output}
                  path={data.path}
                  copy={copy}
                  truncated={data.truncated}
                />
              ) : (
                <Output text={data.output} />
              )}
            </>
          )}
          {data.truncated && (
            <button onClick={() => setFull(true)}>已截取前 2 KB · 加载完整内容</button>
          )}
        </div>
      )}
      {isFetching ? (
        '读取中…'
      ) : error || !data?.done ? (
        <button onClick={() => void refetch()}>{error?.message || '尚未收到结果'} · 刷新</button>
      ) : null}
    </Modal>
  )
}
