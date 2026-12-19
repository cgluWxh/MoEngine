import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { requestChatPermission } from '@/layout/chatNotices'
import { ArrowUp, ImagePlus } from 'lucide-react'
import { client, message, type Overview } from './client'
import { Select, type Option } from '@/ui/Select'
import { Cards, useQuoteTarget } from './AttachmentCards'
import { usePrefixMenu } from './usePrefixMenu'
import type { Attachment } from './attachments'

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
type Props = {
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
  cwd: string
  title: string
  disabled: boolean
  loading?: boolean
  sending: boolean
  busy?: boolean
  floating?: boolean
  children?: ReactNode
  footer?: ReactNode
}
export function Composer({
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
  cwd,
  title,
  disabled,
  loading,
  sending,
  busy,
  floating = false,
  children,
  footer,
}: Props) {
  const input = useRef<HTMLTextAreaElement>(null),
    file = useRef<HTMLInputElement>(null)
  const [upload, setUpload] = useState(false),
    [error, fail] = useState('')
  const focus = useQuoteTarget(
    floating,
    sending || loading
      ? undefined
      : (a) => {
          change([...parts, a])
          input.current?.focus({ preventScroll: true })
        },
    title,
  )
  const canSend = !sending && !disabled && !upload && !!(text.trim() || parts.length || images.length)
  const send = (value: string) => {
    if (canSend) {
      requestChatPermission()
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
  async function attach(files: File[]) {
    if (upload || sending) return
    setUpload(true)
    fail('')
    try {
      const added = await Promise.all(files.map(readImage))
      setImages((old) => old.concat(added))
    } catch (e) {
      fail(message(e))
    } finally {
      setUpload(false)
    }
  }
  return (
    <div className="z-composer" onFocusCapture={focus} onPointerDownCapture={focus}>
      <Cards
        parts={parts}
        images={images}
        change={sending ? undefined : change}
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
          }
        }}
        onKeyDown={(e) => {
          if (!floating) prefix.keyDown(e)
          if (
            !e.defaultPrevented &&
            e.key === 'Enter' &&
            e.ctrlKey &&
            !e.nativeEvent.isComposing &&
            e.keyCode !== 229
          ) {
            e.preventDefault()
            send(text)
          }
        }}
      />
      <div className="z-controls">
        <input
          hidden
          ref={file}
          type="file"
          multiple
          accept={imageTypes.join(',')}
          onChange={(e) => {
            void attach(Array.from(e.target.files ?? []))
            e.target.value = ''
          }}
        />
        <button title="添加图片" disabled={sending || upload} onClick={() => file.current?.click()}>
          <ImagePlus size={18} />
        </button>
        <Select
          label="模型"
          value={model}
          onChange={setModel}
          options={['Opus', 'Sonnet', 'Haiku'].map((label) => ({ label, value: label.toLowerCase() }))}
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
          title={busy ? '加入队列 (Ctrl+Enter)' : '发送 (Ctrl+Enter)'}
          disabled={!canSend}
          onClick={() => send(text)}
        >
          <ArrowUp size={20} />
        </button>
      </div>
      {(footer || upload || sending) && (
        <div className="composer-target">
          {footer}
          {upload ? '读取图片中…' : sending ? '正在发送…' : ''}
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
