import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { captureDocument, readingPosition, restoreDocument, topOfDocument, trackReading } from './readingPosition'
import { message, type Presentation } from './client'

type Editor = Awaited<ReturnType<typeof import('./milkdown').createEditor>>
const unsaved = new Set<string>()
export function canCloseDocument(id: string) {
  return !unsaved.has(id) || confirm('放弃尚未保存的 Markdown 修改？')
}

export function DocumentView({ panel, active }: { panel: Presentation; active: boolean }) {
  const [error, setError] = useState('')
  const [visible, setVisible] = useState(!document.hidden)
  useEffect(() => {
    const update = () => setVisible(!document.hidden)
    document.addEventListener('visibilitychange', update)
    return () => document.removeEventListener('visibilitychange', update)
  }, [])
  const [editing, edit] = useState(false),
    [ready, setReady] = useState(false),
    [dirty, setDirty] = useState(false),
    [saving, setSaving] = useState(false)
  const source = useRef({ text: '', tag: '' }),
    mount = useRef<HTMLDivElement>(null),
    editor = useRef<Editor | null>(null)
  const resource = panel.resource,
    endpoint = `/api/lite/document/${resource}`
  const [memory] = useState(() => readingPosition(resource, topOfDocument))
  const align = useRef<(() => void) | undefined>(undefined)
  const restored = useRef(false)
  useLayoutEffect(() => {
    if (!ready || !active) return
    const el = mount.current!.parentElement!
    if (!restored.current) {
      restored.current = true
      align.current = restoreDocument(el, memory.initial)
    }
    const stop = trackReading(el, () => memory.save(captureDocument(el)))
    return () => { align.current?.(); stop() }
  }, [ready, active, memory])
  function mark(value: boolean) {
    if (value) unsaved.add(resource)
    else unsaved.delete(resource)
    setDirty(value)
  }
  useEffect(() => {
    const warn = (e: BeforeUnloadEvent) => {
      if (unsaved.has(resource)) {
        e.preventDefault()
        e.returnValue = true
      }
    }
    window.addEventListener('beforeunload', warn)
    return () => {
      window.removeEventListener('beforeunload', warn)
      unsaved.delete(resource)
      void editor.current?.destroy()
      editor.current = null
    }
  }, [resource])
  useEffect(() => {
    if (!active || !visible || editing) return
    const controller = new AbortController(),
      { signal } = controller
    let timer: number
    async function refresh() {
      try {
        if (document.hidden) return
        const tag = source.current.tag
        const response = await fetch(endpoint, {
          signal,
          cache: 'no-store',
          headers: tag ? { 'If-None-Match': tag } : {},
        })
        if (signal.aborted) return
        if (response.status === 304) {
          setError('')
          return
        }
        if (!response.ok)
          throw new Error(response.status === 413 ? '文档超过 4 MiB' : '无法读取文档，文件可能已移动。')
        const text = await response.text()
        if (signal.aborted || !mount.current) return
        if (!editor.current) {
          const { createEditor } = await import('./milkdown')
          if (signal.aborted) return
          const root = document.createElement('div')
          mount.current.replaceChildren(root)
          const instance = await createEditor(root, text, endpoint, mark)
          if (signal.aborted) {
            await instance.destroy()
            root.remove()
            return
          }
          editor.current = instance
        } else {
          const scroller = mount.current.parentElement!,
            position = captureDocument(scroller)
          align.current?.()
          editor.current.load(text)
          align.current = restoreDocument(scroller, position)
        }
        source.current = { text, tag: response.headers.get('ETag') || '' }
        setReady(true)
        setError('')
      } catch (e) {
        if (!signal.aborted) setError(message(e))
      } finally {
        if (!signal.aborted) timer = window.setTimeout(refresh, 1600)
      }
    }
    void refresh()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [endpoint, active, visible, editing])
  function toggle() {
    const instance = editor.current
    if (!instance || saving || !canCloseDocument(resource)) return
    align.current?.()
    instance.readonly(editing)
    if (dirty) {
      instance.load(source.current.text)
      mark(false)
    }
    setError('')
    edit(!editing)
  }
  async function save() {
    const instance = editor.current
    if (!instance || saving || !dirty) return
    setSaving(true)
    setError('')
    try {
      const snapshot = instance.snapshot()
      const response = await fetch(endpoint, {
        method: 'PUT',
        headers: { 'If-Match': source.current.tag },
        body: snapshot.text,
      })
      if (!response.ok)
        throw new Error(
          response.status === 412
            ? '磁盘上的文档已改变，未覆盖。请先复制需要保留的修改，再退出编辑查看新版。'
            : response.status === 413
              ? '超过 4 MiB，未保存'
              : '保存失败，请检查文件与写入权限。',
        )
      if (editor.current !== instance) return
      source.current = { text: snapshot.text, tag: response.headers.get('ETag') || '' }
      snapshot.commit()
    } catch (e) {
      setError(message(e))
    } finally {
      setSaving(false)
    }
  }
  useEffect(() => {
    if (!editing || !active) return
    function key(e: KeyboardEvent) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault()
        void save()
      }
    }
    window.addEventListener('keydown', key, true)
    return () => window.removeEventListener('keydown', key, true)
  })
  return (
    <div className="panel-doc">
      <div className="doc-actions" data-editor-tools>
        {editing && (
          <button disabled={saving || !dirty} onClick={save}>
            {saving ? '保存中…' : dirty ? '保存 *' : '已同步'}
          </button>
        )}
        <button disabled={saving || !ready || (!editing && !!error)} onClick={toggle}>
          {editing ? '退出编辑' : '编辑'}
        </button>
        {error && <p role="alert">{error}</p>}
      </div>
      {!ready && !error && <p className="z-loading">正在打开文档…</p>}
      <div className="doc-editor" data-source={editing ? undefined : `来自《${panel.title}》`} ref={mount} />
    </div>
  )
}
