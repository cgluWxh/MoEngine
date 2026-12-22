import { lazy, Suspense } from 'react'
import { FileText } from 'lucide-react'
import type { Presentation } from './client'
import { DocumentView } from './DocumentView'

// These handlers have no standalone resource, launch URL, project or data space.
const handlers = [
  {
    id: 'builtin:image',
    title: '图片查看器',
    formats: 'PNG、JPEG、WebP、GIF、AVIF、SVG、BMP、ICO',
    View: lazy(() => import('./ImageViewer')),
  },
  {
    id: 'builtin:media',
    title: '音视频播放器',
    formats: 'MP3、WAV、M4A、MP4、WebM 等',
    View: lazy(() => import('./MediaPlayer')),
  },
  {
    id: 'builtin:text',
    title: '文本编辑器',
    formats: 'UTF-8 纯文本',
    View: lazy(() => import('./TextEditor')),
  },
  {
    id: 'builtin:pdf',
    title: 'PDF 阅读器',
    formats: '.pdf',
    View: lazy(() => import('./PdfReader')),
  },
  {
    id: 'builtin:markdown',
    title: 'Markdown 编辑器',
    formats: '.md、.markdown',
    View: DocumentView,
  },
]

export function builtinApps(search: string) {
  const term = search.trim().toLowerCase()
  return handlers.filter((app) =>
    `${app.title} ${app.formats} Built-in Apps 内置应用`.toLowerCase().includes(term),
  )
}

export function BuiltinRows({ apps, open }: { apps: typeof handlers; open: (id: string) => void }) {
  return apps.map((app) => (
    <button
      key={app.id}
      onClick={() => open(app.id)}
      className="flex w-full items-center gap-3 p-3 text-left text-sm"
    >
      <FileText size={16} className="shrink-0" />
      <div>
        {app.title}{' '}
        <span className="rounded border border-line px-1 text-xs text-muted">Built-in Apps</span>
        <div className="text-xs text-muted">选择 {app.formats} 文件打开</div>
      </div>
    </button>
  ))
}

export function BuiltinView({ panel, active }: { panel: Presentation; active: boolean }) {
  const View = handlers.find((app) => app.id === panel.handler)?.View
  if (!View || !panel.id) return <p role="alert">文件打开方式不可用</p>
  return (
    <Suspense fallback={<p className="z-loading">正在打开文件…</p>}>
      <View panel={panel} active={active} />
    </Suspense>
  )
}
