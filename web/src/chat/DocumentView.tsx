import { useEffect, useRef, useState } from 'react'
import { message, type Presentation } from './client'
import { copy, render } from './Messages'
import { esc } from './vendor/markdown.js'

export function DocumentView({ panel, active }: { panel: Presentation; active: boolean }) {
  const el = useRef<HTMLDivElement>(null)
  const [error, setError] = useState('')
  const endpoint = `/api/lite/document/${panel.id}`
  useEffect(() => {
    if (!active) return
    const controller = new AbortController()
    let timer: number,
      etag = ''
    async function refresh() {
      try {
        if (document.hidden) return
        const response = await fetch(endpoint, {
          signal: controller.signal,
          cache: 'no-store',
          headers: etag ? { 'If-None-Match': etag } : {},
        })
        if (response.status === 304) {
          setError('')
          return
        }
        if (!response.ok)
          throw new Error(response.status === 413 ? '文档超过 4 MiB' : '无法读取文档，文件可能已移动。')
        const text = await response.text()
        if (controller.signal.aborted || !el.current) return
        const content = render(text, (alt, src) => {
          if (/^(?:https?:)?\/\//i.test(src)) return esc(alt || src)
          const url = new URL(endpoint, location.origin)
          url.searchParams.set('image', src)
          return `<img alt="${esc(alt)}" src="${esc(url.href)}">`
        })
        el.current.replaceChildren(content ?? text)
        etag = response.headers.get('ETag') ?? ''
        setError('')
      } catch (e) {
        if (!controller.signal.aborted) setError(message(e))
      } finally {
        if (!controller.signal.aborted) timer = window.setTimeout(refresh, 1600)
      }
    }
    void refresh()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [endpoint, active])
  return (
    <div className="panel-doc" data-source={`来自《${panel.title}》`}>
      {error && <p role="alert">{error}</p>}
      <div
        className="z-md"
        ref={el}
        onClick={(e) => {
          const b = (e.target as HTMLElement).closest('button')
          if (b) void copy(b.closest('section')?.querySelector('code')?.textContent ?? '', b)
        }}
      />
    </div>
  )
}
