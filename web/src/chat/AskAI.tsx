import { useEffect, useRef, useState, type RefObject } from 'react'
import { api } from '@/api/client'
import { message, type Overview, type Presentation } from './client'
import './ask.css'

export interface AskHost {
  intent?: string
  overview: Overview
  session: string
  cwd: string
  title: string
  model: string
  effort: string
  busy: boolean
  paused: boolean
  offline: boolean
  refresh: () => void
  pick: (id: string) => void
  scope: string
}
type Receipt = 'pending' | 'accepted' | 'cancelled' | 'busy' | 'unknown'
type Request = {
  id: string
  message: string
  context: string
  json: boolean
  target: string
  topic: string
  title: string
}
const bytes = (text: string) => new TextEncoder().encode(text).length
function parse(data: unknown): Request | undefined {
  if (!data || typeof data !== 'object') return
  const {
    type,
    id,
    message,
    context = '',
    target = 'current',
    topic = '',
    title = '',
  } = data as Record<string, unknown>
  if (
    type !== 'moe.chat.request.v1' ||
    typeof id !== 'string' ||
    !/^[a-f0-9-]{36}$/i.test(id) ||
    typeof message !== 'string' ||
    !message.trim() ||
    message.length > 8000 ||
    typeof target !== 'string' ||
    !['current', 'return', 'topic', 'new'].includes(target) ||
    typeof topic !== 'string' ||
    topic.length > 128 ||
    (target === 'topic' && !topic.trim()) ||
    typeof title !== 'string' ||
    title.length > 256
  )
    return
  if (typeof context !== 'string' && (!context || typeof context !== 'object')) return
  try {
    const text = typeof context === 'string' ? context : JSON.stringify(context)
    if (bytes(text) > 4194304) return
    return { id, message, target, topic, title, context: text, json: typeof context !== 'string' }
  } catch {
    return
  }
}
export function AskBridge({
  frame,
  origin,
  panel,
  host,
}: {
  frame: RefObject<HTMLIFrameElement | null>
  origin: string
  panel: Presentation
  host: AskHost
}) {
  const [pending, set] = useState<{ request: Request; intent: string; current: string }>()
  const current = useRef(''),
    replies = useRef(new Map<string, Receipt>())
  function reply(id: string, status: Receipt) {
    if (status !== 'busy') replies.current.set(id, status)
    frame.current?.contentWindow?.postMessage({ type: 'moe.chat.receipt.v1', id, status }, origin)
  }
  useEffect(() => {
    function receive(e: MessageEvent) {
      if (e.origin !== origin || !frame.current || e.source !== frame.current.contentWindow) return
      const request = parse(e.data)
      if (!request) return
      const { id } = request,
        prior = replies.current.get(id)
      if (prior) return reply(id, prior)
      if (
        current.current ||
        host.offline ||
        frame.current.closest('[hidden]') ||
        frame.current.closest('.z-chat')?.querySelector('.list-mask, dialog[open]') ||
        frame.current.closest('.z-chat.chat')
      )
        return reply(id, 'busy')
      if (replies.current.size >= 128) replies.current.delete(replies.current.keys().next().value!)
      current.current = id
      reply(id, 'pending')
      set({ request, intent: host.intent || panel.id, current: host.session })
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [frame, origin, panel.id, host.intent, host.session, host.offline])
  if (!pending) return null
  return (
    <AskDialog
      {...pending}
      panel={panel}
      host={host}
      finish={(status) => {
        reply(pending.request.id, status)
        current.current = ''
        set(undefined)
      }}
    />
  )
}
type Recommendation = { session: string; cwd: string; bind: boolean }
function AskDialog({
  request,
  intent,
  current,
  panel,
  host,
  finish,
}: {
  request: Request
  intent: string
  current: string
  panel: Presentation
  host: AskHost
  finish: (s: Receipt) => void
}) {
  const dialog = useRef<HTMLDialogElement>(null),
    lock = useRef(false)
  const [route] = useState(() => ({
    current,
    intent,
    target: request.target,
    topic: request.topic,
    title: request.title,
  }))
  const [ids] = useState(() => ({ next: crypto.randomUUID(), cid: crypto.randomUUID() }))
  const [rec, recommend] = useState<Recommendation>(),
    [choice, choose] = useState(''),
    [all, showAll] = useState(false),
    [filter, search] = useState('')
  const [text, edit] = useState(request.message),
    [context, setContext] = useState(request.context),
    [model, setModel] = useState(host.model)
  const [sending, send] = useState(false),
    [error, fail] = useState(''),
    [unknown, setUnknown] = useState(false)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    let live = true
    void api<Recommendation>('POST', '/api/lite/ask/resolve', route)
      .then((result) => {
        if (live) recommend(result)
      })
      .catch((e) => {
        if (live) fail(message(e))
      })
    return () => {
      live = false
      el.close()
    }
  }, [route])
  const target = choice || rec?.session || ids.next,
    here = target === current,
    fresh = target === ids.next
  const candidates = host.overview.items.filter(
    (s) =>
      s.id !== current &&
      s.cwd &&
      (s.id === target ||
        (!s.archived &&
          (s.scope === host.scope || all) &&
          (!all || [s.title, s.cwd, s.group].join(' ').toLowerCase().includes(filter.toLowerCase())))),
  )
  const other = candidates.find((s) => s.id === target)
  const cwd = fresh ? rec?.cwd : here ? host.cwd : other?.cwd
  const size = bytes(context),
    large = size > 16384,
    bind = fresh && !!rec?.bind
  let invalid = size > 4194304 ? '资料超过 4 MiB' : ''
  if (request.json && context) {
    try {
      JSON.parse(context)
    } catch {
      invalid = '请修正 JSON 或移除资料'
    }
  }
  const disabled =
    !rec ||
    !cwd ||
    !!invalid ||
    !text.trim() ||
    sending ||
    host.offline ||
    current !== host.session ||
    unknown
  function close() {
    if (!sending) finish(unknown ? 'unknown' : 'cancelled')
  }
  async function submit() {
    if (lock.current || disabled) return
    lock.current = true
    send(true)
    try {
      await api('POST', '/api/lite/ask/submit', {
        ...route,
        cid: ids.cid,
        destination: target,
        new: fresh,
        bind,
        message: text,
        context,
        json: request.json,
        model,
        effort: host.effort,
      })
    } catch (e) {
      fail(message(e))
      setUnknown(true)
      send(false)
      return
    }
    finish('accepted')
    host.refresh()
    host.pick(target)
  }
  return (
    <dialog
      ref={dialog}
      className="ask-ai"
      aria-label="向 Claude 提问"
      onCancel={(e) => {
        e.preventDefault()
        close()
      }}
    >
      <header>
        <h2>向 Claude 提问 · {panel.title}</h2>
      </header>
      <p>
        {!current
          ? '尚无关联对话，建议新建讨论'
          : request.target === 'return'
            ? '建议回到发起展示的对话'
            : request.target === 'topic'
              ? `主题：${request.title || request.topic}`
              : request.target === 'new'
                ? '建议新建相关讨论'
                : '建议发送至关联对话'}{' '}
        · {panel.name}
      </p>
      <fieldset disabled={sending || unknown || !rec}>
        <div className="ask-row">
          <label>
            发送到
            <select value={target} onChange={(e) => choose(e.target.value)}>
              {current && <option value={current}>关联对话 · {host.title}</option>}
              <option value={ids.next}>新建相关讨论 {request.title}</option>
              {candidates.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.archived ? '已归档 · ' : ''}
                  {s.title || '新对话'} · {s.cwd}
                </option>
              ))}
            </select>
          </label>
          <label>
            模型
            <select value={model} onChange={(e) => setModel(e.target.value)}>
              {['opus', 'sonnet', 'haiku'].map((m) => (
                <option key={m}>{m}</option>
              ))}
            </select>
          </label>
        </div>
        <button
          onClick={() => {
            showAll(!all)
            search('')
            choose('')
          }}
        >
          {all ? '只显示工作区' : '显示所有对话'}
        </button>
        {all && (
          <input placeholder="搜索对话或目录" value={filter} onChange={(e) => search(e.target.value)} />
        )}
        <p>
          {cwd || '目标不可用'} · {host.effort} · Auto{' '}
          {bind ? ' · 以后此主题推荐该讨论' : other && other.scope !== host.scope ? ' · 仅转发本次问题' : ''}
        </p>
        <label>
          你的问题
          <textarea autoFocus rows={3} maxLength={8000} value={text} onChange={(e) => edit(e.target.value)} />
        </label>
        <details open={!large}>
          <summary>
            {request.json ? 'JSON' : '文本'} · {size.toLocaleString()} 字节{' '}
            {large ? ' · 作为本地附件' : ' · 随消息发送'}
          </summary>
          <label>
            参考资料（可删改）
            <textarea rows={6} value={context} onChange={(e) => setContext(e.target.value)} />
          </label>
        </details>
        {context && <button onClick={() => setContext('')}>移除资料</button>}
      </fieldset>
      <p>
        {here && host.paused ? '队列已暂停，需手动继续。' : '忙时自动排队。'}应用只收到回执，回答留在对话里。
      </p>
      {(error || invalid) && (
        <p role="alert">
          {error || invalid}
          {unknown ? '。请检查目标对话，避免重复提交。' : ''}
        </p>
      )}
      <footer>
        <button disabled={sending} onClick={close}>
          取消
        </button>
        <button className="z-primary" disabled={disabled} onClick={() => void submit()}>
          {sending ? '提交中…' : (here ? host.busy || host.paused : other?.running) ? '确认排队' : '确认发送'}
        </button>
      </footer>
    </dialog>
  )
}
