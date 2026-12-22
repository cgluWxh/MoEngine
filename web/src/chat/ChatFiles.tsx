import { createContext, useContext, useLayoutEffect, useRef } from 'react'
import { client, message } from './client'
import { Modal } from './Modal'
import { toast } from '@/ui/toast'
import './chat-files.css'

export const OpenChatFile = createContext<(resource: string, time?: number) => Promise<void>>(
  async () => {
    throw Error('工作台不可用')
  },
)
const prefix = '/_moe/localfiles/'
export function useOpenFile(session: string) {
  const select = useContext(OpenChatFile)
  return async (path: string, player?: HTMLMediaElement | null) => {
    try {
      const time = player?.currentTime
      const { resource } = await client.request<{ resource: string }>('/files/link', 'POST', {
        session,
        path: prefix + path,
      })
      await select(resource, time)
      player?.pause()
      return true
    } catch (e) {
      toast(message(e))
      return false
    }
  }
}
function button(file: string) {
  const b = document.createElement('button')
  b.type = 'button'
  b.dataset.openFile = file
  b.title = '在工作台打开'
  b.setAttribute('aria-label', b.title)
  b.textContent = '↗'
  return b
}
// Only host-generated, already scoped links are eligible. Keep the original
// anchor for downloads, clipboard serialization and unsupported formats.
export function enhanceFiles(root: HTMLElement, session: string) {
  for (const img of root.querySelectorAll<HTMLImageElement>('img[data-file]')) {
    if (img.closest('a')) continue
    const wrap = document.createElement('span')
    wrap.className = 'chat-picture'
    img.replaceWith(wrap)
    img.tabIndex = 0
    img.title = '放大查看'
    wrap.append(img, button(img.dataset.file!))
  }
  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue
        const a = entry.target as HTMLAnchorElement
        observer.unobserve(a)
        const file = a.dataset.file!
        void client
          .request<{ handler: string }>('/files/link', 'POST', {
            session,
            path: prefix + file,
            probe: true,
          })
          .then(({ handler }) => {
            if (!handler || !root.contains(a)) return
            const wrap = a.parentElement!
            wrap.append(button(file))
            if (handler !== 'builtin:media') return
            const el = document.createElement(
              /\.(mp4|m4v|webm|mov|ogv)$/i.test(file) ? 'video' : 'audio',
            )
            if (el instanceof HTMLVideoElement) el.playsInline = true
            el.preload = 'none'
            el.controls = true
            el.src = a.href + '&inline=1'
            wrap.append(el)
          })
          .catch(() => {
            /* The download remains available. */
          })
      }
    },
    { rootMargin: '240px' },
  )
  for (const a of root.querySelectorAll<HTMLAnchorElement>('a.file-download[data-file]')) {
    const wrap = document.createElement('span')
    wrap.className = 'chat-file'
    a.replaceWith(wrap)
    wrap.append(a)
    observer.observe(a)
  }
  return () => observer.disconnect()
}
export function PicturePreview({
  image,
  session,
  close,
}: {
  image: HTMLImageElement
  session: string
  close: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const open = useOpenFile(session)
  useLayoutEffect(() => ref.current?.showModal(), [])
  return (
    <Modal className="attachment-preview chat-picture-preview" ref={ref} onClose={close}>
      <button title="关闭预览" onClick={close}>
        ×
      </button>
      <img src={image.src} alt={image.alt} onClick={close} />
      <button
        onClick={async () => {
          if (await open(image.dataset.file!)) close()
        }}
      >
        在工作台打开 ↗
      </button>
    </Modal>
  )
}
