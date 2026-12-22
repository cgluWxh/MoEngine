import { useEffect, useRef, useState } from 'react'

export function colorCode(node: HTMLElement, language: string, path?: string) {
  const text = node.textContent || ''
  if (!text || text.length > 100_000 || (!language && !path)) return
  // Unsupported languages and failed chunk loads leave the original plain text intact.
  void import('./highlight').then((m) => m.highlight(node, text, language, path)).catch(() => {})
}

export function Code({
  text,
  path,
  language = '',
}: {
  text: string
  path?: string
  language?: string
}) {
  const ref = useRef<HTMLElement>(null)
  useEffect(() => {
    if (ref.current) colorCode(ref.current, language, path)
  }, [text, path, language])
  return <code ref={ref}>{text}</code>
}

export type Copy = (text: string, button: HTMLElement) => void
export function CodeBlock({
  text,
  path,
  language = '',
  copy,
  truncated,
}: {
  text: string
  path?: string
  language?: string
  copy: Copy
  truncated?: boolean
}) {
  const [wrap, setWrap] = useState(false)
  const label = language || path?.split(/[\\/]/).pop()?.split('.').pop() || 'text'
  return (
    <section className="tool-code">
      <header>
        <span>{label}</span>
        <button aria-pressed={wrap} onClick={() => setWrap(!wrap)}>
          {wrap ? '取消换行' : '换行'}
        </button>
        <button onClick={(e) => copy(text, e.currentTarget)}>
          复制{truncated ? '可见部分' : ''}
        </button>
      </header>
      <pre style={{ whiteSpace: wrap ? 'pre-wrap' : 'pre' }}>
        <Code text={text} path={path} language={language} />
      </pre>
    </section>
  )
}
