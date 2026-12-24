import { useEffect, useRef, useState } from 'react'
import { type ChatClient, type Snapshot, type History, message } from './client'

// JSONL is append-only. Preserve loaded rows (including their preview policy)
// and append only records written after the previous history snapshot.
export function mergeHistory(previous: History | undefined, next: History): History {
  const page = next.page
  if (!previous || previous.pendingFork !== next.pendingFork || page.end < previous.page.end) {
    const last = page.items.map((b) => b.kind).lastIndexOf('user')
    const items = page.items.map((b, i) => ({
      ...b,
      preview: b.kind === 'user' || (b.kind === 'assistant' && i < last),
    }))
    return { ...next, page: { ...page, items } }
  }
  const old = previous.page
  const extra = page.items.filter((b) => b.offset! >= old.end)
  const items = extra.length ? old.items.concat(extra) : old.items
  return { ...next, page: { ...page, items, before: old.before } }
}

// A fresh connection always starts with a complete in-memory snapshot. Fetch
// the matching history prefix on turn boundaries, not once per text delta.
export function useConversation(api: ChatClient, id: string, refresh: () => void) {
  const [history, setHistory] = useState<History>()
  const [snapshot, setSnapshot] = useState<Snapshot>()
  const [offline, setOffline] = useState(false),
    [error, setError] = useState('')
  const generation = useRef(0)
  const loaded = useRef<History | undefined>(undefined)
  useEffect(() => {
    let closed = false,
      latest: Snapshot | undefined,
      loading = false
    const stream = api.events(id)
    stream.onopen = () => {
      latest = undefined
      setOffline(false)
    }
    stream.onerror = () => {
      setOffline(true)
      if (stream.readyState === EventSource.CLOSED)
        void api.list().catch((e) => setError(message(e)))
    }
    stream.onmessage = (e) => {
      if (closed) return
      const next: Snapshot = JSON.parse(e.data)
      next.started =
        latest && latest.run.id === next.run.id ? latest.started : Date.now() - next.elapsed
      if (latest?.list !== next.list) refresh()
      // A very short turn can start and finish between two snapshots. An
      // unrelated session changing must not discard our older pages.
      const transitioned =
        latest?.run.id !== next.run.id || (latest?.seq !== next.seq && !next.run.id)
      latest = next
      if (!transitioned) {
        if (!loading) setSnapshot(next)
        return
      }
      const g = ++generation.current
      loading = true
      void api
        .history(id, next.run.id ? next.run.cut : undefined)
        .then(async (h) => {
          if (closed || g !== generation.current) return
          // A single turn can exceed a page (many tools or a large attachment).
          const end =
            loaded.current?.pendingFork === h.pendingFork ? loaded.current?.page.end : undefined
          while (end !== undefined && h.page.before > end) {
            const earlier = await api.history(id, h.page.before)
            if (closed || g !== generation.current) return
            if (earlier.page.before >= h.page.before) throw Error('历史记录未能向前读取')
            h.page.items = earlier.page.items.concat(h.page.items)
            h.page.before = earlier.page.before
          }
          loaded.current = mergeHistory(loaded.current, h)
          setHistory(loaded.current)
          setSnapshot(latest)
          setError('')
        })
        .catch((e) => {
          if (g === generation.current) setError(message(e))
        })
        .finally(() => {
          if (!closed && g === generation.current) {
            loading = false
            setSnapshot(latest)
          }
        })
    }
    return () => {
      closed = true
      stream.close()
      generation.current++
    }
  }, [api, id, refresh])
  async function older(beforeInsert: () => void) {
    if (!history?.page.before) return
    const g = generation.current
    try {
      const h = await api.history(id, history.page.before)
      if (g !== generation.current) return
      beforeInsert()
      const current = loaded.current!
      const prefix = h.page.items.map((b) => ({
        ...b,
        preview: b.kind === 'user' || b.kind === 'assistant',
      }))
      loaded.current = {
        ...current,
        page: { ...current.page, items: [...prefix, ...current.page.items], before: h.page.before },
      }
      setHistory(loaded.current)
    } catch (e) {
      setError(message(e))
    }
  }
  return { history, snapshot, offline, error, older }
}
