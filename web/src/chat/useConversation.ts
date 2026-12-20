import { useEffect, useRef, useState } from 'react'
import { type ChatClient, type Snapshot, type History, message } from './client'

// A fresh connection always starts with a complete in-memory snapshot. Fetch
// the matching history prefix on turn boundaries, not once per text delta.
export function useConversation(api: ChatClient, id: string, refresh: () => void) {
  const [history, setHistory] = useState<History>()
  const [snapshot, setSnapshot] = useState<Snapshot>()
  const [offline, setOffline] = useState(false),
    [error, setError] = useState('')
  const generation = useRef(0)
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
      if (stream.readyState === EventSource.CLOSED) void api.list().catch((e) => setError(message(e)))
    }
    stream.onmessage = (e) => {
      if (closed) return
      const next: Snapshot = JSON.parse(e.data)
      if (latest?.list !== next.list) refresh()
      // A very short turn can start and finish between two snapshots. An
      // unrelated session changing must not discard our older pages.
      const transitioned = latest?.run.id !== next.run.id || (latest?.seq !== next.seq && !next.run.id)
      latest = next
      if (!transitioned) {
        if (!loading) setSnapshot(next)
        return
      }
      const g = ++generation.current
      loading = true
      void api
        .history(id, next.run.id ? next.run.cut : undefined)
        .then((h) => {
          if (closed || g !== generation.current) return
          setHistory(h)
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
      setHistory({
        ...history,
        page: { ...history.page, items: h.page.items.concat(history.page.items), before: h.page.before },
      })
    } catch (e) {
      setError(message(e))
    }
  }
  return { history, snapshot, offline, error, older }
}
