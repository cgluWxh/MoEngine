import { useEffect, useRef, useState } from 'react'
import { FolderUp, Upload, X } from 'lucide-react'
import { client, message } from './client'

type UploadItem = { relative: string; file?: File }

async function dropped(data: DataTransfer, signal: AbortSignal) {
  // Capture every root before the browser clears the drag data store.
  const roots = Array.from(data.items)
    .filter((item) => item.kind === 'file')
    .map((item) => item.webkitGetAsEntry?.() ?? item.getAsFile())
  if (!roots.length) return Array.from(data.files, (file) => ({ file, relative: file.name }))
  const batch: UploadItem[] = []
  async function visit(entry: FileSystemEntry, prefix: string) {
    signal.throwIfAborted()
    const relative = prefix + entry.name
    if (entry.isFile) {
      const file = await new Promise<File>((resolve, reject) =>
        (entry as FileSystemFileEntry).file(resolve, reject),
      )
      batch.push({ relative, file })
      return
    }
    if (!entry.isDirectory) throw Error(`无法读取：${relative}`)
    batch.push({ relative })
    const reader = (entry as FileSystemDirectoryEntry).createReader()
    // Chromium returns at most 100 entries per batch.
    for (;;) {
      signal.throwIfAborted()
      const children = await new Promise<FileSystemEntry[]>((resolve, reject) =>
        reader.readEntries(resolve, reject),
      )
      if (!children.length) break
      for (const child of children) await visit(child, relative + '/')
    }
  }
  for (const root of roots) {
    if (!root) throw Error('无法读取拖入的文件或文件夹')
    if (root instanceof File) batch.push({ file: root, relative: root.name })
    else await visit(root, '')
  }
  return batch
}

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
  const folder = useRef<HTMLInputElement>(null)
  const pending = useRef<AbortController | null>(null)
  const [progress, setProgress] = useState('')
  async function upload(files: FileList | DataTransfer, directory = false) {
    if (pending.current || dialog.current?.querySelector('fieldset:disabled')) return
    const controller = new AbortController()
    pending.current = controller
    const dirs = new Map<string, string>()
    setProgress('正在读取文件…')
    busy(true)
    fail('')
    const uploaded: string[] = []
    try {
      const batch: UploadItem[] =
        'items' in files
          ? await dropped(files, controller.signal)
          : Array.from(files, (file) => ({
              file,
              relative: directory ? file.webkitRelativePath : file.name,
            }))
      for (const [index, { file, relative }] of batch.entries()) {
        const label = batch.length > 1 ? `${index + 1}/${batch.length} · ${relative}` : relative
        setProgress(label + ' · 0%')
        let parent = path
        {
          const names = relative.split('/')
          if (
            (file && names.pop() !== file.name) ||
            (directory && !names.length) ||
            names.some((name) => !name || name === '.' || name === '..')
          )
            throw Error('浏览器未提供有效的文件夹路径')
          let key = ''
          for (const name of names) {
            key += '/' + name
            if (!dirs.has(key)) {
              controller.signal.throwIfAborted()
              const child = await client.request<string>('/dirs', 'POST', {
                path: parent,
                instance,
                name,
              })
              dirs.set(key, child)
            }
            parent = dirs.get(key)!
          }
        }
        if (!file) continue
        controller.signal.throwIfAborted()
        const req = new XMLHttpRequest()
        await new Promise<void>((resolve, reject) => {
          req.open(
            'POST',
            client.base +
              '/files/upload?' +
              new URLSearchParams({ path: parent, instance, name: file.name }),
          )
          req.upload.onprogress = (e) => {
            if (e.lengthComputable && e.total)
              setProgress(label + ' · ' + Math.round((100 * e.loaded) / e.total) + '%')
          }
          req.onload = () =>
            req.status === 204
              ? resolve()
              : reject(Error(file.name + '：' + (req.responseText.slice(0, 180) || '上传失败')))
          req.onerror = () => reject(Error('连接已断开，请检查节点上的文件'))
          req.onabort = () => reject(Error('上传已取消'))
          const abort = () => req.abort()
          controller.signal.addEventListener('abort', abort)
          req.onloadend = () => controller.signal.removeEventListener('abort', abort)
          req.send(file)
        })
        if (parent === path) uploaded.push(file.name)
      }
    } catch (e) {
      const reason = controller.signal.aborted ? '上传已取消' : message(e)
      fail(dirs.size || uploaded.length ? `${reason}，已创建的目录和已上传的文件会保留。` : reason)
    } finally {
      pending.current = null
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
      if (e.dataTransfer?.types.includes('Files')) void upload(e.dataTransfer)
    }
    el.addEventListener('dragover', over)
    el.addEventListener('drop', drop)
    return () => {
      el.removeEventListener('dragover', over)
      el.removeEventListener('drop', drop)
    }
  })
  useEffect(() => () => pending.current?.abort(), [])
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
      <input
        type="file"
        hidden
        multiple
        ref={folder}
        {...{ webkitdirectory: '' }}
        onChange={(e) => {
          if (e.target.files) void upload(e.target.files, true)
          e.target.value = ''
        }}
      />
      {progress ? (
        <>
          <span>{progress}</span>
          <button title="取消上传" onClick={() => pending.current?.abort()}>
            <X size={16} />
          </button>
        </>
      ) : (
        <>
          <button onClick={() => input.current?.click()}>
            <Upload size={16} />
            上传到此目录
          </button>
          <button onClick={() => folder.current?.click()}>
            <FolderUp size={16} />
            上传文件夹
          </button>
        </>
      )}
    </div>
  )
}
