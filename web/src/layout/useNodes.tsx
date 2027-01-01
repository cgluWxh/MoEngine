import {
  createRef,
  useCallback,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
  type RefObject,
} from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import { requestChatPermission, showHostedNotice } from './chatNotices'
import type { NodeApp, Scene } from './launcher'
import { browserPermissions } from './browserPermissions'
import { signChallenge } from './deviceKey'
import { handleStorage } from './workbenchStorage'

const local = 'http://hosted.localhost:4533'
const base = '/api/v1/workbench/'
type NodeInfo = { id: string; origin: string; name: string; apps: NodeApp[] | null }
type Command = {
  type: 'open' | 'chat' | 'apps' | 'preferences' | 'noticeOpen'
  id?: string
}
type Link = {
  node: NodeInfo
  origin: string
  frame: RefObject<HTMLIFrameElement | null>
  key: string
  command?: Command
}
function post(link: Link | undefined, type: string, extra: Record<string, unknown> = {}) {
  link?.frame.current?.contentWindow?.postMessage({ type: 'moe.' + type, ...extra }, link.origin)
}

// Keep the previous iframe mounted until the destination has actually authenticated.
function NodeFrame({
  link,
  visible,
  onScene,
  onOutdated,
  onUnpin,
  onOpen,
  onFailure,
  onRecover,
  onPair,
  onCancel,
  onNotice,
}: {
  link: Link
  visible: boolean
  onScene: (scene: Scene) => void
  onOutdated: () => void
  onUnpin: (app: string) => void
  onOpen: (app: string, node: string) => void
  onFailure: (expired?: boolean) => void
  onRecover: () => void
  onPair: () => void
  onCancel: () => void
  onNotice: (id: string) => void
}) {
  const receive = useEffectEvent((m: Record<string, unknown>) => {
    switch (m.type) {
      case 'moe.permission':
        if (visible) requestChatPermission()
        break
      case 'moe.notice': {
        const event = m.event as Parameters<typeof showHostedNotice>[0]
        if (event?.node !== link.node.id || !/^[A-Z2-7]{26}$/.test(event.id)) return
        if (visible && document.visibilityState === 'visible' && document.hasFocus()) {
          post(link, 'receipt', { id: event.id, ok: true, seen: true, banner: !m.watching })
          break
        }
        void showHostedNotice(event, visible && m.watching === true, () => onNotice(event.id)).then(
          (outcome) =>
            post(link, 'receipt', {
              id: event.id,
              ok: outcome !== 'failed',
              seen: outcome === 'seen',
            }),
        )
        break
      }
      case 'moe.scene':
        onScene(m.scene as Scene)
        break
      case 'moe.launcher':
        // Older machines leave the library to Core.
        onOutdated()
        break
      case 'moe.unpin':
        onUnpin(String(m.id))
        break
      case 'moe.openOn':
        onOpen(String(m.id), String(m.node))
        break
      case 'moe.pairing':
        onPair()
        break
      case 'moe.cancel':
        onCancel()
        break
      case 'moe.expired':
        onFailure(true)
        break
      case 'moe.pong':
        onRecover()
        break
      case 'moe.failed':
        onFailure()
        break
    }
  })
  useLayoutEffect(() => {
    let live = true,
      last = Date.now(),
      ready = false,
      pairing = false
    function listener(e: MessageEvent) {
      if (
        e.origin !== link.origin ||
        !link.frame.current?.contentWindow ||
        e.source !== link.frame.current.contentWindow
      )
        return
      const m = e.data
      if (m?.type === 'moe.challenge') {
        pairing = false
        last = Date.now()
        if (m.node !== link.node.id) {
          receive({ type: 'moe.failed' })
          return
        }
        void api<{ ticket: string }>('POST', base + 'ticket', {
          node: m.node,
          remote: link.origin !== local,
        })
          .then(({ ticket }) => {
            if (live) post(link, 'ticket', { ticket, node: m.node, sign: true })
          })
          .catch(() => {
            if (live) receive({ type: 'moe.failed' })
          })
        return
      }
      if (m?.type === 'moe.storage') return handleStorage(link.node.id, e)
      if (m?.type === 'moe.sign') {
        void signChallenge(link.node.id, m.challenge, m.key)
          .catch(() => ({}))
          .then((proof) => {
            if (live) post(link, 'signed', { node: link.node.id, ...proof })
          })
        return
      }
      if (m?.type === 'moe.pairing') pairing = true
      if (m?.type === 'moe.scene') {
        ready = true
        pairing = false
        last = Date.now()
      }
      if (m?.type === 'moe.pong') last = Date.now()
      if (m?.type) receive(m)
    }
    window.addEventListener('message', listener)
    const tick = setInterval(() => {
      if (document.hidden || pairing) {
        last = Date.now()
        return
      }
      if (Date.now() - last > 20000) receive({ type: 'moe.failed' })
      if (ready) post(link, 'ping')
    }, 5000)
    function wake() {
      last = Date.now()
      if (ready) post(link, 'ping')
    }
    document.addEventListener('visibilitychange', wake)
    return () => {
      live = false
      window.removeEventListener('message', listener)
      document.removeEventListener('visibilitychange', wake)
      clearInterval(tick)
    }
  }, [link])
  return (
    <iframe
      hidden={!visible}
      ref={link.frame}
      title={link.origin === local ? '本机工作台' : '远程工作台'}
      allow={browserPermissions}
      src={link.origin + '/connect'}
    />
  )
}

export function useNodes(
  work: boolean,
  go: () => void,
  report: (msg: string) => void,
  unpin: (app: string) => void,
) {
  const status = useQuery({
    queryKey: ['local-status'],
    queryFn: () => api<{ nodes: NodeInfo[] }>('GET', base + 'status'),
    refetchInterval: 5000,
    retry: false,
  })
  const advertised = status.data?.nodes ?? []
  const [near, setNear] = useState<string>()
  const [current, setCurrent] = useState<Link>()
  const [resume, setResume] = useState('')
  const [next, setNext] = useState<Link>()
  const [scene, setScene] = useState<Scene>()
  const [pairing, pair] = useState(false)
  const [failed, fail] = useState(false)
  const [chooser, choose] = useState(false)
  const probe = useRef<HTMLIFrameElement>(null)
  const ids = advertised.map((n) => n.id).join(',')
  const nodes = advertised.filter((n) => n.origin || n.id === near)
  useLayoutEffect(() => {
    if (!ids) {
      setNear(undefined)
      return
    }
    setNear(undefined)
    const timer = setTimeout(() => setNear(''), 1600)
    function hello(e: MessageEvent) {
      if (
        e.origin === local &&
        e.source === probe.current?.contentWindow &&
        e.data?.type === 'moe.challenge' &&
        ids.split(',').includes(e.data.node)
      ) {
        clearTimeout(timer)
        setNear(e.data.node)
      }
    }
    window.addEventListener('message', hello)
    return () => {
      clearTimeout(timer)
      window.removeEventListener('message', hello)
    }
  }, [ids])
  const send = useCallback(
    (type: string, extra: Record<string, unknown> = {}) => post(current, type, extra),
    [current],
  )
  const label = (n: NodeInfo) => {
    if (n.id === near) return '本机'
    if (!n.name) return n.id.slice(0, 8)
    return nodes.some((other) => other.id !== n.id && other.name === n.name)
      ? `${n.name} · ${n.id.slice(0, 5)}`
      : n.name
  }
  const directory = nodes.find((n) => n.id === current?.node.id)?.apps
  useEffect(() => {
    if (directory) send('sync')
  }, [directory, send])
  const [target, clearTarget] = useState(() => {
    const params = new URLSearchParams(location.search),
      node = params.get('node'),
      id = params.get('notice')
    return work && node && id && /^[a-f0-9]{26}$/.test(node) && /^[A-Z2-7]{26}$/.test(id)
      ? { node, id }
      : undefined
  })
  const suggested = target
    ? nodes.find((n) => n.id === target.node)
    : (nodes.find((n) => n.id === near) ??
      nodes.find((n) => n.id === localStorage.getItem('moe.lastNode')) ??
      (nodes.length === 1 ? nodes[0] : undefined))
  function connect(n: NodeInfo, command?: Command, remote = false) {
    const origin = !remote && n.id === near ? local : n.origin
    if (!origin) {
      report('节点暂时不可用，请稍后重试')
      return
    }
    if (
      current &&
      current.node.id !== n.id &&
      !window.confirm(`切换到「${label(n)}」？当前应用未保存的页面输入可能丢失。`)
    )
      return
    if (target) {
      if (target.node === n.id && !command) command = { type: 'noticeOpen', id: target.id }
      clearTarget(undefined)
      history.replaceState(history.state, '', location.pathname)
    }
    setResume('')
    choose(false)
    fail(false)
    pair(false)
    setNext({ node: n, origin, frame: createRef(), key: crypto.randomUUID(), command })
  }
  const available = nodes.find((n) => n.id === resume)
  const auto = useEffectEvent(() => {
    if (resume) {
      if (available && work && !chooser && !next && near !== undefined) connect(available)
      return
    }
    if (
      !current &&
      !next &&
      !failed &&
      !chooser &&
      near !== undefined &&
      suggested &&
      (work || near === suggested.id)
    )
      connect(suggested)
  })
  useEffect(() => {
    auto()
  }, [work, near, ids, suggested?.origin, resume, available?.origin])
  function act(command: Command, node?: string) {
    const n = node ? nodes.find((n) => n.id === node) : (current?.node ?? suggested)
    if (!n) {
      if (!node) {
        go()
        choose(true)
      } else report('目标节点已离线')
      return
    }
    if (!current || n.id !== current.node.id || failed) {
      go()
      connect(n, command)
      return
    }
    go()
    send(command.type, { id: command.id })
  }
  // The connected machine shows its own pins itself.
  const others = nodes.flatMap((n) =>
    n.id === current?.node.id
      ? []
      : (n.apps ?? [])
          .filter((a) => a.favorite)
          .map((a) => ({ id: a.id, title: a.title, node: n.id, source: label(n) })),
  )
  function cancel() {
    pair(false)
    setNext(undefined)
    if (!current) choose(true)
  }
  function retry() {
    void status.refetch()
    const target = resume
      ? available
      : (nodes.find((n) => n.id === (current?.node.id ?? next?.node.id)) ??
        (!current ? suggested : undefined))
    if (target) connect(target)
    else choose(true)
  }
  const frames = (
    <>
      {ids && (
        <iframe
          key={ids}
          hidden
          style={{ display: 'none' }}
          title="探测本机"
          ref={probe}
          allow="local-network-access"
          src={local + '/connect'}
        />
      )}
      {[current, next].map(
        (link) =>
          link && (
            <NodeFrame
              key={link.key}
              link={link}
              visible={link === (next ?? current)}
              onScene={(info) => {
                if (link === next) {
                  setCurrent(link)
                  setNext(undefined)
                  fail(false)
                  pair(false)
                  localStorage.setItem('moe.lastNode', link.node.id)
                  const cmd = link.command
                  if (cmd) post(link, cmd.type, { id: cmd.id })
                }
                setScene(info)
              }}
              onOutdated={() => report('这台电脑上的 moe 版本较旧，更新并重启后才能打开资源库')}
              onUnpin={unpin}
              onOpen={(id, node) => act({ type: 'open', id }, node)}
              onPair={() => pair(true)}
              onCancel={cancel}
              onNotice={(id) => act({ type: 'noticeOpen', id }, link.node.id)}
              onRecover={() => {
                if (link === current && !next) fail(false)
              }}
              onFailure={(expired) => {
                if (expired && link === current) {
                  setScene(undefined)
                  setCurrent(undefined)
                  if (!next) {
                    fail(true)
                    setResume(link.node.id)
                  }
                  return
                }
                if (link === next && link.origin === local && link.node.origin) {
                  connect(link.node, link.command, true)
                  return
                }
                if (link === next && current && link.node.id !== current.node.id) {
                  cancel()
                  report('连接失败，已保留原工作台')
                  return
                }
                if (link === current && next) return
                fail(true)
                pair(false)
                setNext(undefined)
              }}
            />
          ),
      )}
    </>
  )
  return {
    frames,
    scene,
    others,
    nodes,
    label,
    near,
    current,
    next,
    send,
    act,
    failed,
    retry,
    chooser,
    choose,
    connect,
    cancel,
    pairing,
    pending: status.isPending || (!!ids && near === undefined),
  }
}
