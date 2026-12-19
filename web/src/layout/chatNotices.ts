import { useEffect, useEffectEvent } from 'react'

const base = '/api/chat/notices'
type Notice = { id: string; title: string; status: string; node: string }
let requested = false
export function requestChatPermission() {
  if (window.parent !== window) {
    window.dispatchEvent(new Event('moe-request-permission'))
    return
  }
  if (requested || !('Notification' in window) || Notification.permission !== 'default') return
  requested = true
  try {
    void Notification.requestPermission().catch(() => {})
  } catch {
    /* Sending must not depend on permission. */
  }
}
const foreground = () => document.visibilityState === 'visible' && document.hasFocus()
function banner(event: Notice, open: () => void) {
  const button = document.createElement('button')
  button.className =
    'fixed top-4 left-1/2 z-[120] -translate-x-1/2 max-w-[90vw] truncate rounded-xl border border-line bg-surface px-4 py-3 text-sm shadow-lg cursor-pointer'
  button.textContent = `${event.title} · ${event.status}`
  button.onclick = () => {
    button.remove()
    open()
  }
  document.body.append(button)
  setTimeout(() => button.remove(), 6500)
}
async function display(event: Notice, watching: boolean, url: string, open: () => void) {
  if (foreground()) {
    if (!watching) banner(event, open)
    return true
  }
  if (!('Notification' in window) || Notification.permission !== 'granted') return false
  const opts = {
    body: event.status,
    tag: 'chat-' + event.id,
    icon: '/console/maskable-icon.png',
    data: { url },
  }
  const title = 'AI Chat: ' + event.title
  try {
    const sw = await navigator.serviceWorker?.getRegistration('/console/')
    if (sw?.active) {
      await sw.showNotification(title, opts)
      return true
    }
    return await new Promise<boolean>((resolve) => {
      const note = new Notification(title, opts)
      note.onshow = () => resolve(true)
      note.onerror = () => resolve(false)
      note.onclick = () => {
        window.focus()
        open()
        note.close()
      }
    })
  } catch {
    return false
  }
}
export function showHostedNotice(event: Notice, watching: boolean, open: () => void) {
  const url = `/console/workbench?node=${encodeURIComponent(event.node)}&notice=${encodeURIComponent(event.id)}`
  return display(event, watching, url, open)
}
export function useChatNotices(
  core: string | undefined,
  watching: (session: string) => boolean,
  pick: (session: string) => void,
) {
  const jump = useEffectEvent(pick)
  const visible = useEffectEvent(watching)
  useEffect(() => {
    const events = new EventSource(base)
    const claims = new Map<string, string>()
    function action(id: string, step: string, claim = '') {
      return fetch(`${base}/${id}/${step}`, {
        method: 'POST',
        body: JSON.stringify({ claim }),
        headers: { 'Content-Type': 'application/json' },
      })
    }
    function finish(id: string, ok: boolean) {
      const claim = claims.get(id)
      if (!claim) return
      claims.delete(id)
      void action(id, ok ? 'ack' : 'release', claim).catch(() => {})
    }
    function ask() {
      if (core) parent.postMessage({ type: 'moe.permission' }, core)
    }
    function receive(e: MessageEvent) {
      if (!core || e.source !== parent || e.origin !== core) return
      const m = e.data
      if (m?.type === 'moe.receipt') finish(m.id, m.ok === true)
      if (m?.type === 'moe.noticeOpen' && /^[A-Z2-7]{26}$/.test(m.id))
        void fetch(`${base}/${m.id}`)
          .then(async (r) => {
            if (r.ok) jump((await r.json()).session)
          })
          .catch(() => {})
    }
    let live = true
    async function handle({ session, ...event }: Notice & { session: string }) {
      if (document.hidden || (!core && !foreground())) await new Promise((r) => setTimeout(r, 500))
      if (!live) return
      const res = await action(event.id, 'claim')
      if (!res.ok) return
      claims.set(event.id, (await res.json()).claim)
      if (!live) {
        finish(event.id, false)
        return
      }
      if (core) {
        parent.postMessage({ type: 'moe.notice', event, watching: visible(session) }, core)
        setTimeout(() => claims.delete(event.id), 5500)
        return
      }
      finish(
        event.id,
        await display(event, visible(session), '/console/chat/' + session, () => jump(session)),
      )
    }
    events.onmessage = (e) => {
      void handle(JSON.parse(e.data)).catch(() => {})
    }
    window.addEventListener('message', receive)
    window.addEventListener('moe-request-permission', ask)
    return () => {
      live = false
      events.close()
      window.removeEventListener('message', receive)
      window.removeEventListener('moe-request-permission', ask)
    }
  }, [core])
}
