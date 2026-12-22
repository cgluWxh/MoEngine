import { useEffect, useRef, useState } from 'react'
import { Upload, X } from 'lucide-react'
import { client, message } from './client'

export function NodeUpload({
  path,
  instance,
  dialog,
  busy,
  refresh,
  fail,
}: {
  path: string
  instance: string
  dialog: React.RefObject<HTMLDialogElement | null>
  busy: (value: boolean) => void
  refresh: (names: string[]) => void
  fail: (error: string) => void
}) {
  const input = useRef<HTMLInputElement>(null)
  const xhr = useRef<XMLHttpRequest | null>(null)
  const [progress, setProgress] = useState('')
  async function upload(files: FileList) {
    if (xhr.current || !files.length || dialog.current?.querySelector('fieldset:disabled')) return
    busy(true)
    fail('')
    const uploaded: string[] = []
    try {
      for (const file of Array.from(files)) {
        const req = new XMLHttpRequest()
        xhr.current = req
        setProgress(file.name + ' · 0%')
        await new Promise<void>((resolve, reject) => {
          req.open(
            'POST',
            client.base +
              '/files/upload?' +
              new URLSearchParams({ path, instance, name: file.name }),
          )
          req.upload.onprogress = (e) => {
            if (e.lengthComputable && e.total)
              setProgress(file.name + ' · ' + Math.round((100 * e.loaded) / e.total) + '%')
          }
          req.onload = () =>
            req.status === 204
              ? resolve()
              : reject(Error(file.name + '：' + (req.responseText.slice(0, 180) || '上传失败')))
          req.onerror = () => reject(Error('连接已断开，请检查节点上的文件'))
          req.onabort = () => reject(Error('上传已取消'))
          req.send(file)
        })
        uploaded.push(file.name)
      }
    } catch (e) {
      fail(message(e))
    } finally {
      xhr.current = null
      setProgress('')
      busy(false)
      refresh(uploaded)
    }
  }
  useEffect(() => {
    const el = dialog.current
    if (!el) return
    function over(e: DragEvent) {
      if (e.dataTransfer?.types.includes('Files')) e.preventDefault()
    }
    function drop(e: DragEvent) {
      e.preventDefault()
      e.stopPropagation()
      if (e.dataTransfer) void upload(e.dataTransfer.files)
    }
    el.addEventListener('dragover', over)
    el.addEventListener('drop', drop)
    return () => {
      el.removeEventListener('dragover', over)
      el.removeEventListener('drop', drop)
    }
  })
  useEffect(() => () => xhr.current?.abort(), [])
  return (
    <div className="node-upload">
      <input
        ref={input}
        type="file"
        multiple
        hidden
        onChange={(e) => {
          if (e.target.files) void upload(e.target.files)
          e.target.value = ''
        }}
      />
      {progress ? (
        <>
          <span>{progress}</span>
          <button title="取消上传" onClick={() => xhr.current?.abort()}>
            <X size={16} />
          </button>
        </>
      ) : (
        <button onClick={() => input.current?.click()}>
          <Upload size={16} />
          上传到此目录
        </button>
      )}
    </div>
  )
}
