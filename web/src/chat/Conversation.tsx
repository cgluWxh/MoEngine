import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown, Pencil, Square, X } from 'lucide-react'
import { flushSync } from 'react-dom'
import { useWorkbenchStorage } from '@/layout/workbenchStorage'
import type { ComposerHost } from './FloatingComposer'
import { type Block, type ChatClient, type Overview, message, pathTail } from './client'
import { agentOf, inference, newAgent } from './agents'
import { Messages } from './Messages'
import { DirectoryPicker } from './DirectoryPicker'
import { Composer, uploadFile } from './Composer'
import { Questions } from './Questions'
import { TestCards } from './TestCard'
import {
  useTests,
  prepareTest,
  revokeTest,
  setTest,
  prepareReferenceInvitations,
  confirmReferenceInvitations,
  type Invitation,
} from './shared'
import { StateCards } from './StateCards'
import { consume, readResources, stateBaseline, useStates, type Snapshot } from './shared'
import { accessible } from './relations'
import { draftParts, pack, prepareParts, serialize } from './attachments'
import { useDraft } from './useDraft'
import { useConversation } from './useConversation'
import type { Side } from './layout'

interface Props {
  api: ChatClient
  id: string
  overview: Overview
  items: import('./client').Presentation[]
  refresh: () => void
  report: (
    id: string,
    state: Pick<
      ComposerHost,
      'cwd' | 'title' | 'agent' | 'model' | 'effort' | 'busy' | 'paused' | 'offline'
    >,
    revision?: number,
  ) => void
  images: File[]
  setImages: React.Dispatch<React.SetStateAction<File[]>>
  create: () => void
  openFork: (id: string) => void
  reveal: () => void
  side: Side
  active: boolean
}
export function Conversation({
  api,
  id,
  overview,
  items,
  refresh,
  report,
  create,
  openFork,
  reveal,
  images,
  setImages,
  side,
  active: onScreen,
}: Props) {
  const { snapshot, history, error, offline, older } = useConversation(api, id, refresh)
  const {
    draft,
    change,
    error: draftError,
    flush,
    savedRevision,
    conflict,
    resolving,
    resolve,
  } = useDraft(api, id, refresh)
  const [failure, fail] = useState(''),
    [sending, setSending] = useState(false)
  const parts = useMemo(() => draftParts(draft?.quote || ''), [draft?.quote])
  const [choice, setChoice] = useState(''),
    [effortChoice, setEffort] = useState('')
  const [sent, setSent] = useState(0)
  const attempt = useRef<{ key: string; cid: string } | undefined>(undefined)
  const run = snapshot?.run,
    page = history?.page,
    session = overview.items.find((s) => s.id === id)
  const { card, active: grants } = useTests(id)
  const allowed = useMemo(() => accessible(id, overview.items, items), [id, overview.items, items])
  const liveStates = useStates(id, allowed)
  const storage = useWorkbenchStorage()
  const area = useRef<HTMLDivElement>(null)
  const [collapsed, collapse] = useState(false)
  // Explicit materials wake this composer. Passive state updates never do.
  useLayoutEffect(() => {
    if (parts.length || images.length || card) collapse(false)
  }, [parts, images.length, card])
  function expand() {
    flushSync(() => collapse(false))
    area.current
      ?.querySelector<HTMLTextAreaElement>('.z-composer > textarea')
      ?.focus({ preventScroll: true })
  }
  const fixed = history?.session.cwd || run?.session.cwd
  const cwd = fixed || draft?.cwd || overview.directory
  const queue = run?.queue ?? []
  const busy = !!run?.id,
    paused = !busy && queue.length > 0
  // A message joins the running turn, which keeps the settings it began with.
  const agent = agentOf(
    overview,
    fixed
      ? run?.session.agent || history?.session.agent || session?.agent
      : newAgent(overview, draft?.agent),
  )
  const { model, effort } = inference(
    agent,
    [!busy ? { model: choice, effort: effortChoice } : null, fixed ? history?.last : null],
    history?.session.model || session?.model,
  )
  const used = run?.live.used || page?.used || 0,
    modelWindow = snapshot?.window || history?.window || 0,
    compactWindow = agent.id === 'claude' ? overview.defaults.autoCompact : 0,
    win = compactWindow ? Math.min(compactWindow, modelWindow || compactWindow) : modelWindow
  const ready = !!draft && !!history && !offline && !sending && !conflict && !resolving
  async function send(value: string) {
    if (!ready || !draft) return
    if (value.trim() === '/fork') {
      setSending(true)
      fail('')
      const child = crypto.randomUUID()
      const baseline = stateBaseline()
      try {
        // A menu selection may still have the partial command in the draft.
        if (/^\/\w*$/.test(draft.text)) change({ text: '' })
        const rev = await savedRevision()
        await api.request<void>(`/fork/${id}`, 'POST', { child, rev })
        consume(child, baseline, false)
        refresh()
        openFork(child)
      } catch (e) {
        fail('分叉失败：' + message(e))
      } finally {
        setSending(false)
      }
      return
    }
    if (value.trimEnd() === '/new') {
      change({ text: '' }, true)
      create()
      return
    }
    let token: string | undefined
    let referenceInvitations: Invitation[] = []
    const compact = value.trimEnd() === '/compact'
    setSending(true)
    fail('')
    try {
      const states: Snapshot[] = []
      if (!compact) {
        const results = await readResources(liveStates, allowed, false, id)
        const errors: string[] = []
        results.forEach((r, i) => {
          if (r.status === 'fulfilled') states.push(r.value)
          else errors.push(`${liveStates[i].title}：${message(r.reason)}`)
        })
        if (errors.length && !confirm(errors.join('\n') + '\n不附带以上状态继续发送？')) return
      }
      const references = compact ? [] : parts.flatMap((a) => (a.reference ? [a.reference] : []))
      const materials = compact
        ? []
        : await prepareParts(
            parts.filter((a) => !a.reference),
            id,
            uploadFile,
            images,
          )
      const { invitation, snapshot: scene } = await prepareTest(id, compact ? undefined : card)
      token = invitation?.token
      if (!compact)
        referenceInvitations = await prepareReferenceInvitations(id, parts, allowed, invitation)
      if (scene) materials.push({ source: 'Test snapshot: ' + scene.title, text: scene.json })
      const text = compact ? '/compact' : serialize(materials, value)
      const key = JSON.stringify([
        invitation?.state.instance,
        referenceInvitations.map(({ state }) => [state.instance, state.version]),
        references,
        id,
        text,
        agent.id,
        model,
        effort,
        cwd,
        states.map((s) => [s.instance, s.version]),
      ])
      if (attempt.current?.key !== key) attempt.current = { key, cid: crypto.randomUUID() }
      await api.send(
        id,
        {
          text,
          agent: agent.id,
          model,
          effort,
          cid: attempt.current.cid,
          states,
          references,
          referenceInvitations,
          hasAttachments: materials.length > 0,
          discussionOf: draft.discussionOf,
          about: draft.about,
          maintenance: draft.maintenance,
          invitation,
        },
        cwd,
      )
      token = undefined
      confirmReferenceInvitations(referenceInvitations)
      referenceInvitations = []
      if (!compact) setTest(id)
      setSent((n) => n + 1)
      consume(id, states)
      reveal()
      attempt.current = undefined
      if (!compact) setImages([])
      change(
        {
          text: '',
          quote: compact ? draft.quote : '',
          cwd,
          discussionOf: undefined,
          about: undefined,
          maintenance: undefined,
        },
        true,
      )
      refresh()
    } catch (e) {
      if (token) revokeTest(token)
      for (const i of referenceInvitations) revokeTest(i.token)
      fail('未确认发送：' + message(e))
    } finally {
      setSending(false)
    }
  }
  const control = (action: string, cid?: string) => {
    fail('')
    void api.control(id, action, cid).catch((e) => fail(message(e)))
  }
  const active = run?.id && !run.stopping ? run.live : null
  let live = run?.live.items ?? []
  if (active?.activeTool) live = live.slice(0, -1) // Shown as the status instead.
  // Sent already, though the agent reads them only after the current step.
  if (busy && queue.length)
    live = live.concat(queue.map((p): Block => ({ kind: 'user', text: p.text })))
  const output = active?.output ?? 0
  const count = output >= 1000 ? `${(output / 1000).toFixed(1)}k` : output
  const suffix = output ? ` · ${count} ↓` : ''
  const status = run?.stopping ? '正在停止…' : active ? active.status + suffix : ''
  const title = session?.title || history?.session.title || '新对话'
  useLayoutEffect(
    () =>
      report(
        id,
        { cwd, title, agent: agent.id, model, effort, busy, paused, offline },
        snapshot?.workspaceRevision,
      ),
    [
      report,
      id,
      cwd,
      title,
      agent.id,
      model,
      effort,
      busy,
      paused,
      offline,
      snapshot?.workspaceRevision,
    ],
  )
  const stop = run?.id && (
    <button
      className="z-stop"
      title="停止当前任务"
      disabled={run.stopping}
      onClick={() => control('stop', run.id)}
    >
      <Square fill="currentColor" size={14} />
    </button>
  )
  return (
    <section
      className="conversation"
      data-collapsed={collapsed || undefined}
      data-session={id}
      data-side={side}
      data-off={!onScreen || undefined}
      inert={!onScreen}
    >
      <Messages
        collapsed={collapsed}
        onBottom={() => collapse(false)}
        onReadBack={() => {
          if (
            !collapsed &&
            !sending &&
            storage.autoCollapse &&
            !area.current?.querySelector('textarea:focus,input:focus,[aria-expanded="true"]')
          )
            collapse(true)
        }}
        id={id}
        sent={sent}
        items={page?.items ?? []}
        live={live}
        before={page?.before ?? 0}
        older={older}
        status={status}
        started={active ? snapshot?.started : undefined}
        ready={!!history}
      />
      <div ref={area} className="compose-area z-column">
        {active?.asks && (
          <Questions
            asks={active.asks}
            answer={(a) => {
              fail('')
              return api.answer(id, a).catch((e) => fail(message(e)))
            }}
          />
        )}
        {paused && (
          <div className="z-queue">
            <header>
              {agent.name} 还没看到 · {queue.length}
              <button onClick={() => control('resume')}>继续发送</button>
            </header>
            {queue.map((p) => (
              <div key={p.cid}>
                <span title={p.text}>{p.text}</span>
                <button title="移除" onClick={() => control('remove', p.cid)}>
                  <X size={14} />
                </button>
              </div>
            ))}
          </div>
        )}
        {conflict ? (
          <div className="z-error draft-conflict" role="alert">
            <span>
              {draftError || '另一页面已更新草稿。请选择保留哪一份（含正文、引用和回复）。'}
            </span>
            <div>
              <button disabled={resolving || sending} onClick={() => void resolve(false)}>
                用云端覆盖本地
              </button>
              <button disabled={resolving || sending} onClick={() => void resolve(true)}>
                用本地覆盖云端
              </button>
            </div>
          </div>
        ) : (
          (error || draftError || failure || run?.error) && (
            <div className="z-error" role="alert">
              {error || draftError || failure || run?.error}
              {draftError && <button onClick={flush}>重试保存</button>}
            </div>
          )
        )}
        <Composer
          enterSends={overview.defaults.enterSends}
          stateCards={
            (card || grants.length > 0 || liveStates.length > 0) && (
              <>
                <TestCards
                  card={card}
                  change={(next) => setTest(id, next)}
                  active={grants}
                  disabled={sending}
                />
                <StateCards session={id} items={liveStates} disabled={sending} />
              </>
            )
          }
          session={id}
          title={title}
          cwd={cwd}
          disabled={!ready}
          loading={!draft}
          sending={sending || resolving}
          busy={busy}
          text={draft?.text ?? ''}
          edit={(text) => change({ text, cwd })}
          parts={parts}
          change={(next) => change({ quote: pack(next), cwd })}
          images={images}
          setImages={setImages}
          agent={agent}
          agents={overview.agents}
          setAgent={
            fixed || !history
              ? undefined
              : (agent) => {
                  setChoice('')
                  setEffort('')
                  change({ agent, cwd }, true)
                }
          }
          model={model}
          effort={effort}
          setModel={setChoice}
          setEffort={setEffort}
          submit={send}
          reveal={reveal}
        >
          {draft?.discussionOf && (
            <small className="compose-note" title={cwd}>
              发送后加入同一工作 · {pathTail(cwd)}
            </small>
          )}
          {draft?.maintenance && (
            <small className="compose-note">维护源码 · {draft.maintenance.name}</small>
          )}
          {!fixed && !draft?.discussionOf && !draft?.maintenance && (
            <DirectoryPicker
              api={api}
              value={cwd}
              overview={overview}
              onChange={(cwd) => change({ cwd }, true)}
            />
          )}
          {used > 0 && (
            <small
              title={`当前上下文：${used.toLocaleString()}${agent.id !== 'claude' ? '' : `\n自动压缩窗口：${compactWindow ? compactWindow.toLocaleString() : '跟随 Claude Code'}`}\n模型上限：${modelWindow ? modelWindow.toLocaleString() : '未知'}`}
            >
              {(used / 1000).toFixed(used < 10000 ? 1 : 0)}k{win ? `/${win / 1000}k` : ''}
            </small>
          )}
          {stop}
          <button title="收起输入框" aria-label="收起输入框" onClick={() => collapse(true)}>
            <ChevronDown size={18} />
          </button>
        </Composer>
        {offline && <small role="status">正在重新连接…</small>}
      </div>
      {collapsed && (
        <div className="composer-dock z-column">
          {stop}
          <button
            className="z-send"
            data-draft={!!(draft?.text || parts.length || images.length || card) || undefined}
            title="展开输入框"
            aria-label="展开输入框"
            onClick={expand}
          >
            <Pencil size={17} />
          </button>
        </div>
      )}
    </section>
  )
}
