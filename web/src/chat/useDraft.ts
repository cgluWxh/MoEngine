import { useCallback, useEffect, useRef, useState } from 'react'
import { message, type ChatClient, type Draft } from './client'

// Finish an outgoing save before the same session is opened again. The DB
// revision is authoritative if another device edits this draft.
const pending = new Map<string, Promise<void>>()
// Keep unresolved local cards when switching conversation tabs in this page.
const conflicts = new Map<string, Draft>()
export function useDraft(api: ChatClient, id: string, onSave: () => void) {
  const key = api.base + id
  const [conflict, setConflict] = useState(false)
  const [resolving, setResolving] = useState(false)
  const [draft, setDraft] = useState<Draft>()
  const [error, setError] = useState('')
  const state = useRef<{ current?: Draft; dirty: boolean; timer?: number; rev: number }>({
    dirty: false,
    rev: 0,
  })
  const flush = useCallback(() => {
    const s = state.current
    clearTimeout(s.timer)
    if (!s.dirty || !s.current || conflicts.has(key)) return
    const value = s.current
    s.dirty = false
    const next = (pending.get(key) ?? Promise.resolve())
      .then(async () => {
        if (conflicts.has(key)) return
        try {
          const saved = await api.save(id, { ...value, rev: s.rev })
          s.rev = saved.rev
          setError('')
          onSave()
        } catch (e) {
          s.dirty = true
          if ((e as { status?: number })?.status === 409) {
            conflicts.set(key, s.current ?? value)
            setConflict(true)
            setError('')
          } else setError(message(e))
        }
      })
      .finally(() => {
        if (pending.get(key) === next) pending.delete(key)
      })
    pending.set(key, next)
  }, [api, id, key, onSave])
  useEffect(() => {
    let active = true
    async function load() {
      await pending.get(api.base + id)
      if (!active) return
      const local = conflicts.get(key)
      if (local) {
        state.current.current = local
        state.current.dirty = true
        setDraft(local)
        setConflict(true)
        return
      }
      const d = await api.draft(id)
      if (
        active &&
        !state.current.dirty &&
        !pending.has(api.base + id) &&
        (!state.current.current || d.rev > state.current.rev)
      ) {
        state.current.current = d
        state.current.rev = d.rev
        setDraft(d)
      }
    }
    void load().catch((e) => setError(message(e)))
    const hide = () => {
      if (document.hidden) flush()
      else if (!state.current.dirty) void load().catch((e) => setError(message(e)))
    }
    window.addEventListener('pagehide', flush)
    document.addEventListener('visibilitychange', hide)
    return () => {
      active = false
      window.removeEventListener('pagehide', flush)
      document.removeEventListener('visibilitychange', hide)
      flush()
    }
  }, [api, id, key, flush])
  function change(patch: Partial<Draft>, now = false) {
    const s = state.current
    if (!s.current) return
    s.current = { ...s.current, ...patch }
    setDraft(s.current)
    s.dirty = true
    clearTimeout(s.timer)
    if (conflicts.has(key)) {
      conflicts.set(key, s.current)
      return
    }
    if (now) flush()
    else s.timer = window.setTimeout(flush, 450)
  }
  async function resolve(useLocal: boolean) {
    const s = state.current
    const local = s.current
    if (!local || !conflicts.has(key) || resolving) return
    clearTimeout(s.timer)
    setResolving(true)
    setError('')
    const next = (pending.get(key) ?? Promise.resolve())
      .then(async () => {
        try {
          const remote = await api.draft(id)
          if (local !== s.current) return
          // Still use compare-and-swap: a concurrent third edit must not be lost.
          const saved = useLocal ? await api.save(id, { ...local, rev: remote.rev }) : remote
          if (local !== s.current) return
          s.current = saved
          s.rev = saved.rev
          s.dirty = false
          conflicts.delete(key)
          setDraft(saved)
          setConflict(false)
          onSave()
        } catch (e) {
          setError(message(e))
        } finally {
          setResolving(false)
        }
      })
      .finally(() => {
        if (pending.get(key) === next) pending.delete(key)
      })
    pending.set(key, next)
    await next
  }
  async function savedRevision() {
    flush()
    await pending.get(api.base + id)
    if (state.current.dirty) throw Error('草稿尚未保存，请重试')
    return state.current.rev
  }
  return { draft, change, error, flush, savedRevision, conflict, resolving, resolve }
}
