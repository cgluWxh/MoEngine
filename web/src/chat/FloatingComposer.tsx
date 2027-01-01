import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useCallback,
  type RefObject,
  type ReactNode,
} from 'react'
import { TestCards } from './TestCard'
import { useQueryClient } from '@tanstack/react-query'
import { accessible } from './relations'
import {
  captureTest,
  prepareReferenceInvitations,
  confirmReferenceInvitations,
  prepareTest,
  revokeTest,
  type Invitation,
  useSharedFrame,
  frozen,
  consume,
  page,
  type Snapshot,
} from './shared'
import { StateCards } from './StateCards'
import { GripHorizontal, X } from 'lucide-react'
import { api } from '@/api/client'
import { useWorkbenchStorage } from '@/layout/workbenchStorage'
import { message, type Overview, type Presentation } from './client'
import { Composer, imageLimit, imageTypes, Targets, uploadFile } from './Composer'
import { agentName, agentOf, inference, newAgent } from './agents'
import { prepareParts, serialize, type Attachment } from './attachments'

export interface ComposerHost {
  intent?: string
  overview: Overview
  session: string
  cwd: string
  title: string
  agent: string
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
  shared?: Snapshot
  stateError?: string
  id: string
  message: string
  context: string
  json: boolean
  images?: File[]
  target: string
  topic: string
  title: string
}
const bytes = (s: string) => new TextEncoder().encode(s).length
function parse(data: unknown): Request | undefined {
  if (!data || typeof data !== 'object') return
  const {
    type,
    id,
    message = '',
    context = '',
    images = [],
    target = 'current',
    topic = '',
    title = '',
  } = data as Record<string, unknown>
  if (
    type !== 'moe.chat.request.v1' ||
    typeof id !== 'string' ||
    !/^[a-f0-9-]{36}$/i.test(id) ||
    typeof message !== 'string' ||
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
  if (
    !Array.isArray(images) ||
    images.length > 4 ||
    !images.every(
      (f) => f instanceof Blob && imageTypes.includes(f.type) && f.size && f.size <= imageLimit,
    )
  )
    return
  try {
    const text = typeof context === 'string' ? context : JSON.stringify(context)
    if ((!message.trim() && !text.trim() && !images.length) || bytes(text) > 4194304) return
    return {
      id,
      message,
      target,
      topic,
      title,
      context: text,
      json: typeof context !== 'string',
      images: images.map(
        (f: Blob, i) => new File([f], `image-${i + 1}.${f.type.slice(6)}`, { type: f.type }),
      ),
    }
  } catch {
    return
  }
}
type Pending = {
  request: Request
  host: ComposerHost
  panel: Presentation
  reply: (s: Receipt) => void
}
const Open = createContext<(p: Pending) => void>(() => {})
// Hold the request above both tab strips. Switching the visible frame must
// neither retarget an existing draft nor open a second confirmation window.
export function FloatingLayer({
  children,
  host,
}: {
  children: ReactNode
  host: Pick<ComposerHost, 'overview' | 'pick' | 'refresh'>
}) {
  const [pending, set] = useState<Pending>()
  const locked = useRef(false)
  const open = useCallback((p: Pending) => {
    if (locked.current) return p.reply('busy')
    locked.current = true
    p.reply('pending')
    set(p)
  }, [])
  return (
    <Open.Provider value={open}>
      {children}
      {pending && (
        <FloatingComposer
          request={pending.request}
          panel={pending.panel}
          host={{
            ...pending.host,
            overview: host.overview,
            pick: host.pick,
            refresh: host.refresh,
          }}
          finish={(s) => {
            pending.reply(s)
            locked.current = false
            set(undefined)
          }}
        />
      )}
    </Open.Provider>
  )
}
// Only the console can request a repair. The SDK parser deliberately does not
// accept this target or a project directory from application frames.
export function useRepair() {
  const open = useContext(Open)
  return (panel: Presentation, host: ComposerHost, report: string) => {
    let busy = false
    open({
      panel,
      host,
      request: {
        id: crypto.randomUUID(),
        target: 'repair',
        topic: '',
        title: `修复 · ${panel.tool?.name || panel.title}`.slice(0, 240),
        message: '请帮我修复这个应用。',
        context: report,
        json: false,
      },
      reply: (status) => {
        busy = status === 'busy'
      },
    })
    return !busy
  }
}
export function ComposerBridge({
  reloaded,
  frame,
  origin,
  panel,
  host,
}: {
  reloaded: boolean
  frame: RefObject<HTMLIFrameElement | null>
  origin: string
  panel: Presentation
  host: ComposerHost
}) {
  useSharedFrame(frame, origin, panel, reloaded)
  const open = useContext(Open),
    replies = useRef(new Map<string, Receipt>())
  useEffect(() => {
    function receive(e: MessageEvent) {
      const child = frame.current?.contentWindow
      if (!child || e.origin !== origin || e.source !== child) return
      const request = parse(e.data)
      if (!request) return
      const { id } = request
      const reply = (status: Receipt) => {
        if (status !== 'busy') replies.current.set(id, status)
        if (frame.current?.contentWindow === child)
          child.postMessage({ type: 'moe.chat.receipt.v1', id, status }, origin)
      }
      const prior = replies.current.get(id)
      if (prior) return reply(prior)
      if (
        host.offline ||
        frame.current?.closest('[data-off]') ||
        frame.current?.closest('.z-chat')?.querySelector('.list-mask,dialog[open]')
      )
        return reply('busy')
      if (replies.current.size >= 128) replies.current.delete(replies.current.keys().next().value!)
      try {
        request.shared = frozen(panel.resource, e.data.shared)
      } catch (err) {
        request.stateError = message(err)
      }
      open({ request, host, panel, reply })
    }
    window.addEventListener('message', receive)
    return () => window.removeEventListener('message', receive)
  }, [frame, origin, host, panel, open])
  return null
}
function useWindowPosition() {
  const storage = useWorkbenchStorage()
  const dialog = useRef<HTMLDialogElement>(null),
    drag = useRef<{ x: number; y: number } | undefined>(undefined)
  useLayoutEffect(() => {
    const el = dialog.current!,
      query = matchMedia('(max-width:760px)')
    function move(x: number, y: number) {
      el.style.left = Math.max(0, Math.min(innerWidth - el.offsetWidth, x)) + 'px'
      el.style.top = Math.max(0, Math.min(innerHeight - el.offsetHeight, y)) + 'px'
    }
    function fit() {
      if (!query.matches) move(el.offsetLeft, el.offsetTop)
    }
    function display() {
      if (el.open) el.close()
      el.style.left = ''
      el.style.top = ''
      if (query.matches) el.showModal()
      else {
        el.show()
        const pos = storage.position?.split(',').map(Number)
        if (pos?.length === 2 && pos.every(Number.isFinite)) move(pos[0], pos[1])
        else move(innerWidth - el.offsetWidth - 28, innerHeight - el.offsetHeight - 48)
      }
    }
    display()
    const observer = new ResizeObserver(fit)
    observer.observe(el)
    window.addEventListener('resize', fit)
    query.addEventListener('change', display)
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', fit)
      query.removeEventListener('change', display)
      el.close()
    }
  }, [storage])
  return {
    dialog,
    handle: {
      onPointerDown: (e: React.PointerEvent<HTMLElement>) => {
        if ((e.target as Element).closest('button') || matchMedia('(max-width:760px)').matches)
          return
        const el = dialog.current!
        drag.current = { x: e.clientX - el.offsetLeft, y: e.clientY - el.offsetTop }
        e.currentTarget.setPointerCapture(e.pointerId)
      },
      onPointerMove: (e: React.PointerEvent<HTMLElement>) => {
        if (!drag.current || !e.currentTarget.hasPointerCapture(e.pointerId)) return
        const el = dialog.current!
        el.style.left =
          Math.max(0, Math.min(innerWidth - el.offsetWidth, e.clientX - drag.current.x)) + 'px'
        el.style.top =
          Math.max(0, Math.min(innerHeight - el.offsetHeight, e.clientY - drag.current.y)) + 'px'
      },
      onLostPointerCapture: () => {
        const el = dialog.current!
        drag.current = undefined
        storage.position = `${el.offsetLeft},${el.offsetTop}`
      },
    },
  }
}
type Recommendation = { session: string; cwd: string; bind: boolean; handoff?: string }
function FloatingComposer({
  request,
  panel,
  host,
  finish,
}: Omit<Pending, 'reply'> & { finish: (s: Receipt) => void }) {
  const cache = useQueryClient()
  const repair = request.target === 'repair'
  const [scene, setScene] = useState(() => (repair ? captureTest(panel) : undefined))
  const { dialog, handle } = useWindowPosition()
  const [route] = useState(() => ({
    current: host.session,
    intent: repair ? panel.id : host.intent || panel.id,
    tool: repair ? panel.tool : undefined,
    target: request.target,
    topic: request.topic,
    title: request.title,
  }))
  const [ids] = useState(() => ({ next: crypto.randomUUID(), cid: crypto.randomUUID() }))
  const [rec, recommend] = useState<Recommendation>(),
    [choice, choose] = useState('')
  const [shared, setShared] = useState(request.shared)
  const [text, edit] = useState(request.message),
    [assistant, setAssistant] = useState(''),
    [model, setModel] = useState(''),
    [effort, setEffort] = useState('')
  const [parts, change] = useState<Attachment[]>(() =>
    request.context
      ? [
          {
            text: request.context,
            source: repair
              ? '异常报告 · 仅供诊断'
              : [panel.title, request.title].filter(Boolean).join(' · '),
            app: true,
            kind: request.json ? 'json' : 'text',
          },
        ]
      : [],
  )
  const [images, setImages] = useState<File[]>(request.images ?? [])
  const [sending, send] = useState(false),
    [error, fail] = useState(''),
    [unknown, setUnknown] = useState(false)
  const lock = useRef(false)
  useEffect(() => {
    let live = true
    void api<Recommendation>('POST', '/api/lite/ask/resolve', route)
      .then((result) => {
        if (!live) return
        recommend(result)
        if (result.handoff)
          change((old) => [
            { handoff: true, source: '应用上下文 · ' + panel.title, text: result.handoff! },
            ...old,
          ])
      })
      .catch((e) => {
        if (live) fail(message(e))
      })
    return () => {
      live = false
    }
  }, [route])
  const target = choice || rec?.session || ids.next,
    fresh = target === ids.next,
    here = target === route.current
  const visibleParts = fresh || repair ? parts : parts.filter((a) => !a.handoff)
  const other = host.overview.items.find((s) => s.id === target)
  const agent = agentOf(
    host.overview,
    fresh ? newAgent(host.overview, assistant) : here ? host.agent : other?.agent,
  )
  const used = inference(
    agent,
    [
      here && host.busy ? null : { model, effort },
      host.agent === agent.id ? { model: host.model, effort: host.effort } : null,
    ],
    here ? '' : other?.model,
  )
  function reset() {
    setModel('')
    setEffort('')
  }
  const cwd = fresh ? rec?.cwd : here ? host.cwd : other?.cwd
  const context = parts.find((p) => p.app)?.text ?? '',
    size = bytes(context),
    bind = fresh && !!rec?.bind
  let invalid = size > 4194304 ? '资料超过 4 MiB' : text.length > 8000 ? '正文超过 8000 字符' : ''
  if (request.json && context) {
    try {
      JSON.parse(context)
    } catch {
      invalid = '请修正 JSON 或移除资料'
    }
  }
  function close() {
    if (!sending) finish(unknown ? 'unknown' : 'cancelled')
  }
  async function submit() {
    if (lock.current || !rec || !cwd || invalid) return
    lock.current = true
    send(true)
    fail('')
    let invitation: Invitation | undefined
    let referenceInvitations: Invitation[] = []
    let quotes: string
    try {
      const materials = await prepareParts(
        visibleParts.filter((a) => !a.app && !a.reference),
        target,
        uploadFile,
        images,
      )
      const test = await prepareTest(target, scene)
      invitation = test.invitation
      if (test.snapshot)
        materials.push({
          source: 'Test snapshot: ' + test.snapshot.title,
          text: test.snapshot.json,
        })
      quotes = serialize(materials, '').replace(/\n\n---$/, '')
      const allowed = accessible(
        target,
        host.overview.items,
        cache.getQueryData<Presentation[]>(['lite-library']) ?? [],
      )
      referenceInvitations = await prepareReferenceInvitations(
        target,
        visibleParts,
        allowed,
        invitation,
      )
    } catch (e) {
      if (invitation) revokeTest(invitation.token)
      // No message was submitted, so retrying the upload is safe.
      lock.current = false
      fail(message(e))
      send(false)
      return
    }
    try {
      await api('POST', '/api/lite/ask/submit', {
        ...route,
        cid: ids.cid,
        page: page(),
        states:
          shared && !referenceInvitations.some((i) => i.state.instance === shared.instance)
            ? [shared]
            : [],
        referenceInvitations,
        invitation,
        destination: target,
        new: fresh,
        bind,
        message: text,
        context,
        json: request.json,
        quotes,
        references: visibleParts.flatMap((a) => (a.reference ? [a.reference] : [])),
        agent: agent.id,
        ...used,
      })
    } catch (e) {
      fail(message(e))
      if (invitation) revokeTest(invitation.token)
      for (const i of referenceInvitations) revokeTest(i.token)
      setUnknown(true)
      send(false)
      return
    }
    confirmReferenceInvitations(referenceInvitations)
    if (shared) consume(target, [shared])
    finish('accepted')
    host.refresh()
    host.pick(target)
  }
  return (
    <dialog
      className="floating-composer"
      aria-label="编辑应用消息"
      ref={dialog}
      onCancel={(e) => {
        e.preventDefault()
        close()
      }}
    >
      <header {...handle}>
        <GripHorizontal size={17} />
        <strong>{repair ? request.title : panel.title}</strong>
        <button title="取消" disabled={sending} onClick={close}>
          <X size={17} />
        </button>
      </header>
      {request.stateError && <p role="alert">{request.stateError}，将不带状态发送</p>}
      <Composer
        enterSends={host.overview.defaults.enterSends}
        stateCards={
          (scene || shared) && (
            <>
              <TestCards card={scene} change={setScene} disabled={sending} />
              <StateCards
                session={target}
                items={shared ? [shared] : []}
                disabled={sending}
                remove={() => setShared(undefined)}
              />
            </>
          )
        }
        session={rec ? target : undefined}
        fileSession={fresh ? route.current || '' : target}
        floating
        text={text}
        edit={edit}
        title={panel.title}
        parts={visibleParts}
        change={(next) =>
          change(fresh || repair ? next : [...parts.filter((a) => a.handoff), ...next])
        }
        images={images}
        setImages={setImages}
        agent={agent}
        agents={host.overview.agents}
        setAgent={
          fresh
            ? (id) => {
                setAssistant(id)
                reset()
              }
            : undefined
        }
        model={used.model}
        effort={used.effort}
        setModel={setModel}
        setEffort={setEffort}
        cwd={cwd || ''}
        submit={submit}
        sending={sending}
        disabled={!rec || !cwd || !!invalid || unknown}
        busy={here ? host.busy : other?.running}
        footer={
          <Targets
            overview={host.overview}
            current={route.current}
            scope={host.scope || 'standalone'}
            value={target}
            choose={(id) => {
              choose(id)
              reset()
            }}
            extra={{
              value: ids.next,
              label: repair ? '新建修复对话' : `新建讨论 ${request.title}`,
            }}
          />
        }
      />
      {(!cwd || bind || size > 16384 || (here && host.paused)) && (
        <small>
          {[
            !cwd && '正在确认目标…',
            bind && '绑定此主题',
            size > 16384 && '资料将存为本地附件',
            here && host.paused && `前面有消息 ${agentName(agent.id)} 还没看到，需在对话中继续发送`,
          ]
            .filter(Boolean)
            .join(' · ')}
        </small>
      )}
      {(error || invalid) && (
        <p role="alert">
          {error || invalid}
          {unknown ? '。请检查目标对话，避免重复提交。' : ''}
        </p>
      )}
    </dialog>
  )
}
