import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { requestChatPermission } from '@/layout/chatNotices'
import { ArrowUp, Paperclip, X } from 'lucide-react'
import { client, message, type Overview } from './client'
import { Select, type Option } from '@/ui/Select'
import { Cards, useQuoteTarget } from './AttachmentCards'
import { isSendKey, mobileInput } from './sendKey'
import { usePrefixMenu } from './usePrefixMenu'
import { longPaste, pastedPart, pasteLimit, pasteSize, type Attachment } from './attachments'

const imageTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp']
function readImage(f: File) {
  return new Promise<string>((resolve, reject) => {
    if (!imageTypes.includes(f.type) || f.size > 12 * 1024 * 1024)
      return reject(new Error('仅支持 12 MiB 以内的 PNG、JPEG、GIF、WebP'))
    const r = new FileReader()
    r.onload = () => resolve(String(r.result))
    r.onerror = () => reject(r.error)
    r.readAsDataURL(f)
  })
}
export async function uploadFile(
  file: File,
  session: string,
  signal?: AbortSignal,
): Promise<Attachment> {
  if (file.size > 100 * 1024 * 1024) throw new Error(`${file.name} 超过 100 MiB`)
  const response = await fetch(
    `/api/chat/upload/${session}?name=${encodeURIComponent(file.name)}`,
    {
      method: 'POST',
      body: file,
      signal,
    },
  )
  if (!response.ok) throw new Error(`上传失败：${file.name} (${response.status})`)
  const { path } = await response.json()
  return { kind: 'file', source: `文件 · ${file.name}`, text: `本地附件：${path}` }
}
type Props = {
  session?: string
  text: string
  edit: (s: string) => void
  parts: Attachment[]
  change: (a: Attachment[]) => void
  images: string[]
  setImages: React.Dispatch<React.SetStateAction<string[]>>
  model: string
  effort: string
  setModel: (s: string) => void
  setEffort: (s: string) => void
  submit: (s: string) => void
  reveal?: () => void
  cwd: string
  title: string
  disabled: boolean
  loading?: boolean
  sending: boolean
  busy?: boolean
  floating?: boolean
  enterSends?: boolean
  children?: ReactNode
  stateCards?: ReactNode
  footer?: ReactNode
}
export function Composer({
  session,
  text,
  edit,
  parts,
  change,
  images,
  setImages,
  model,
  effort,
  setModel,
  setEffort,
  submit,
  reveal,
  cwd,
  title,
  disabled,
  loading,
  sending,
  busy,
  floating = false,
  enterSends,
  children,
  stateCards,
  footer,
}: Props) {
  const input = useRef<HTMLTextAreaElement>(null),
    file = useRef<HTMLInputElement>(null)
  const [dragging, drag] = useState(false)
  const [upload, setUpload] = useState(false),
    [error, fail] = useState('')
  const focus = useQuoteTarget(
    floating,
    sending || loading || upload
      ? undefined
      : (a) => {
          change([...parts, a])
          reveal?.()
          if (!matchMedia('(max-width: 760px), (pointer: coarse)').matches)
            requestAnimationFrame(() => input.current?.focus({ preventScroll: true }))
        },
    title,
  )
  const [pwd, showPwd] = useState(false)
  const canSend =
    !sending && !disabled && !upload && !!(text.trim() || parts.length || images.length)
  const send = (value: string) => {
    if (value.trim() === '/pwd' && !sending && !loading) {
      showPwd(true)
      edit('')
      return
    }
    if (canSend) {
      if (floating || !['/new', '/fork'].includes(value.trim())) requestChatPermission()
      submit(value)
    }
  }
  const prefix = usePrefixMenu(client, cwd, input, floating ? '' : text, edit, send)
  function fitInput() {
    const el = input.current
    if (!el?.clientWidth) return
    el.style.height = 'auto'
    el.style.height = el.scrollHeight + 'px'
  }
  useLayoutEffect(fitInput, [text])
  useLayoutEffect(() => {
    // The floating dialog is still hidden during its child's first layout pass.
    const el = input.current!
    let width = el.clientWidth
    const observer = new ResizeObserver(() => {
      if (width === el.clientWidth) return
      width = el.clientWidth
      fitInput()
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [])
  const pending = useRef<AbortController | null>(null)
  const latest = useRef({ parts, change })
  useLayoutEffect(() => {
    latest.current = { parts, change }
  })
  useLayoutEffect(() => () => pending.current?.abort(), [])
  async function attach(files: File[]) {
    if (upload || sending || loading || !session || !files.length) return
    const controller = new AbortController()
    pending.current = controller
    const added: Attachment[] = []
    setUpload(true)
    fail('')
    try {
      for (const f of files) {
        if (imageTypes.includes(f.type) && f.size <= 12 * 1024 * 1024) {
          const data = await readImage(f)
          if (!controller.signal.aborted) setImages((old) => old.concat(data))
        } else added.push(await uploadFile(f, session, controller.signal))
      }
    } catch (e) {
      fail(message(e))
    } finally {
      if (!controller.signal.aborted && added.length)
        latest.current.change([...latest.current.parts, ...added])
      pending.current = null
      setUpload(false)
    }
  }
  return (
    <div
      className="z-composer"
      onFocusCapture={focus}
      onPointerDownCapture={focus}
      data-dragging={dragging || undefined}
      onDragOver={(e) => {
        if (!e.dataTransfer.types.includes('Files')) return
        e.preventDefault()
        const allowed = !!session && !upload && !sending && !loading
        e.dataTransfer.dropEffect = allowed ? 'copy' : 'none'
        drag(allowed)
      }}
      onDragLeave={(e) => {
        if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget)))
          drag(false)
      }}
      onDrop={(e) => {
        drag(false)
        if (!e.dataTransfer.types.includes('Files')) return
        e.preventDefault()
        e.stopPropagation()
        focus()
        void attach(Array.from(e.dataTransfer.files))
      }}
    >
      {pwd && (
        <div className="z-pwd">
          <code>{cwd}</code>
          <button title="关闭工作目录" onClick={() => showPwd(false)}>
            <X size={15} />
          </button>
        </div>
      )}
      <Cards
        leading={stateCards}
        parts={parts}
        images={images}
        change={sending ? undefined : change}
        moveToBody={(value) => {
          const pos = input.current?.selectionStart ?? text.length
          edit(text.slice(0, pos) + value + text.slice(pos))
          requestAnimationFrame(() => {
            input.current?.focus({ preventScroll: true })
            input.current?.setSelectionRange(pos + value.length, pos + value.length)
          })
        }}
        removeImage={sending ? undefined : (i) => setImages(images.filter((_, j) => i !== j))}
      />
      {error && <p className="z-error">{error}</p>}
      {prefix.menu}
      <textarea
        ref={input}
        autoFocus={floating}
        rows={2}
        disabled={loading}
        readOnly={sending}
        placeholder={busy ? '继续输入，发送后加入队列…' : '给 Claude 发消息…'}
        value={text}
        onChange={(e) => {
          if (!floating) prefix.track(e.currentTarget)
          edit(e.target.value)
        }}
        onSelect={(e) => {
          if (!floating) prefix.track(e.currentTarget)
        }}
        onBlur={prefix.close}
        onPaste={(e) => {
          const files = Array.from(e.clipboardData.files)
          if (files.length) {
            e.preventDefault()
            void attach(files)
            return
          }
          const el = e.currentTarget
          if (sending || loading || el.selectionStart !== el.selectionEnd) return
          const value = e.clipboardData.getData('text/plain').replace(/\r\n?/g, '\n')
          if (!longPaste(value) || !value.trim()) return
          e.preventDefault()
          if (pasteSize(value) > pasteLimit) return fail('粘贴文本超过 4 MiB，请直接添加文件')
          fail('')
          change([...parts, pastedPart(value)])
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' && !e.ctrlKey && mobileInput()) return
          if (!floating) prefix.keyDown(e)
          if (isSendKey(e, enterSends)) {
            e.preventDefault()
            if (!e.repeat) send(text)
          }
        }}
      />
      <div className="z-controls">
        <input
          hidden
          ref={file}
          type="file"
          multiple
          onChange={(e) => {
            void attach(Array.from(e.target.files ?? []))
            e.target.value = ''
          }}
        />
        <button
          title="添加文件或图片（单个最多 100 MiB）"
          disabled={!session || loading || sending || upload}
          onClick={() => file.current?.click()}
        >
          <Paperclip size={18} />
        </button>
        <Select
          label="模型"
          value={model}
          onChange={setModel}
          options={['Opus', 'Sonnet', 'Haiku'].map((label) => ({
            label,
            value: label.toLowerCase(),
          }))}
        />
        <Select
          label="思考强度"
          value={effort}
          onChange={setEffort}
          options={['low', 'medium', 'high', 'xhigh', 'max']}
        />
        <span className="z-spacer" />
        {children}
        <button
          className="z-send"
          title={
            (busy ? '加入队列' : '发送') +
            (mobileInput() ? '' : enterSends ? ' (Enter)' : ' (Shift+Enter)')
          }
          disabled={!canSend}
          onClick={() => send(text)}
        >
          <ArrowUp size={20} />
        </button>
      </div>
      {(footer || upload || sending) && (
        <div className="composer-target">
          {footer}
          {upload ? '添加附件中…' : sending ? '正在发送…' : ''}
        </div>
      )}
    </div>
  )
}
export function Targets({
  overview,
  current,
  value,
  choose,
  extra,
  scope,
}: {
  overview: Overview
  current: string
  value: string
  choose: (s: string) => void
  extra: Option
  scope?: string
}) {
  const [all, setAll] = useState(false),
    [filter, search] = useState('')
  const sessions = overview.items.filter(
    (s) =>
      s.id !== current &&
      (s.id === value ||
        (!s.archived &&
          s.cwd &&
          (all || !scope || s.scope === scope) &&
          [s.title, s.cwd].join(' ').toLowerCase().includes(filter.toLowerCase()))),
  )
  return (
    <>
      <Select
        label="发送到对话"
        value={value}
        onChange={choose}
        options={[
          ...(current
            ? [
                {
                  value: current,
                  label: `关联对话 · ${overview.items.find((s) => s.id === current)?.title || '新对话'}`,
                },
              ]
            : []),
          extra,
          ...sessions.map((s) => ({ value: s.id, label: `${s.title || '新对话'} · ${s.cwd}` })),
        ]}
      />
      <button
        onClick={() => {
          setAll(!all)
          search('')
        }}
      >
        {all ? '收起' : scope ? '全部对话' : '搜索'}
      </button>
      {all && (
        <input
          autoFocus
          placeholder="搜索标题或目录"
          value={filter}
          onChange={(e) => search(e.target.value)}
        />
      )}
    </>
  )
}
