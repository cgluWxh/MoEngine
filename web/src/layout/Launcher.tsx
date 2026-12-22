import { Download, Star, Boxes, Cloud, FileText } from 'lucide-react'
import type { Overview } from '@/chat/client'
export type Entry = {
  id: string
  title: string
  url?: string
  node?: string
  source?: string
  favorite?: boolean
  markdown?: boolean
  single?: boolean
  at?: number
}
export type Scene = {
  visible?: 'chat' | 'apps'
  menu?: string
  attention: boolean
  quota: Overview['quota']
  defaults: Overview['defaults']
  apps: Entry[]
  empty: boolean
}
export function Entries({
  items,
  open,
  pin,
  download,
}: {
  download?: (item: Entry) => void
  items: Entry[]
  open: (id: string, node?: string) => void
  pin?: (item: Entry) => void
}) {
  return (
    <>
      {items.map((item) => {
        const Icon = item.url ? Cloud : item.markdown ? FileText : Boxes
        const content = (
          <>
            <Icon size={16} />
            <span className="truncate">{item.title}</span>
            <small>
              {item.at
                ? new Date(item.at).toLocaleString()
                : item.url
                  ? '云端'
                  : item.source || '本机'}
            </small>
          </>
        )
        return (
          <div
            className="launch-row"
            key={(item.url ? 'cloud:' : (item.node ?? 'local') + ':') + item.id}
          >
            {item.url ? (
              <a href={item.url} target="_blank" rel="noopener noreferrer">
                {content}
              </a>
            ) : (
              <button onClick={() => open(item.id, item.node)}>{content}</button>
            )}
            {download && (item.markdown || item.single) && (
              <button title="下载已保存文件" onClick={() => download(item)}>
                <Download size={16} />
              </button>
            )}
            {pin && (
              <button title={item.favorite ? '取消固定' : '固定到首页'} onClick={() => pin(item)}>
                <Star size={16} fill={item.favorite ? 'currentColor' : 'none'} />
              </button>
            )}
          </div>
        )
      })}
    </>
  )
}
