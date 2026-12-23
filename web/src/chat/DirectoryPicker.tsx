import { Modal } from './Modal'
import { NodeUpload } from './NodeUpload'
import { openers } from './openers'
import { useEffect, useRef, useState } from 'react'
import {
  Download,
  FileText,
  ArrowUp,
  ChevronRight,
  Folder,
  FolderOpen,
  FolderPlus,
  House,
  Search,
  X,
} from 'lucide-react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type ChatClient, displayPath, message, type Overview } from './client'

function crumbs(path: string) {
  const root = path.match(/^(?:\\\\[^\\]+\\[^\\]+\\?|[A-Za-z]:[\\/]|[\\/])/)?.[0] ?? ''
  const pieces = [{ name: root, path: root }]
  for (const part of path.slice(root.length).matchAll(/[^\\/]+/g)) {
    pieces.push({ name: part[0], path: path.slice(0, root.length + part.index + part[0].length) })
  }
  return pieces
}

export function DirectoryPicker({
  api,
  overview,
  value,
  onChange,
  files,
}: {
  files?: {
    manage?: boolean
    session?: string
    handler: string
    kind?: string // What a registered opener's manifest declares.
    open: string[]
    close: () => void
    select: (id: string) => Promise<void>
  }
  api: ChatClient
  overview: Overview
  value: string
  onChange: (s: string) => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const cache = useQueryClient()
  const [open, setOpen] = useState(!!files)
  const [browse, setBrowse] = useState(!!files)
  const [selected, chooseFile] = useState('')
  const [uploaded, highlight] = useState<string[]>([])
  useEffect(() => {
    if (files) ref.current?.showModal()
  }, [])
  const [search, setSearch] = useState('')
  const [path, setPath] = useState(value)
  const [input, setInput] = useState(displayPath(value, overview.home))
  const [folder, setFolder] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [failure, fail] = useState('')
  const { home, directory, dirs, items } = overview
  const show = (p: string) => displayPath(p, home)
  const recent = [...new Set([...(dirs?.recent ?? []), ...items.map((s) => s.cwd)])]
    .filter((p) => p && p !== directory && !dirs?.hidden?.includes(p))
    .slice(0, 12)
  const matches = [directory, ...recent].filter((p) =>
    `${p} ${show(p)}`.toLowerCase().includes(search.trim().toLowerCase()),
  )
  const { data, error, isFetching, refetch } = useQuery({
    queryKey: [api.base, files ? 'files' : 'dirs', path],
    queryFn: () => api.dirs(path, !!files),
    refetchOnWindowFocus: false,
    enabled: open && browse,
    retry: false,
    staleTime: 0,
  })
  const textOnly = files?.kind === 'text'
  const wanted = openers.find((o) => o.kind === files?.kind)?.handler ?? files?.handler
  const list =
    data?.files?.filter((f) =>
      textOnly
        ? (!f.handler || f.handler === 'markdown-editor') &&
          f.size <= 4 << 20 &&
          !/\.(png|jpe?g|gif|webp|zip|gz|mp[34]|docx?|xlsx?|exe|woff2?)$/i.test(f.name)
        : !wanted || f.handler === wanted,
    ) ?? []
  const file = list.find((f) => f.name === selected)
  const [method, setMethod] = useState('')
  const probe = useQuery({
    queryKey: [api.base, 'file-type', data?.instance, path, selected],
    enabled:
      !!file &&
      (!file.handler || file.handler === 'markdown-editor') &&
      file.size <= 4 << 20 &&
      !files?.handler,
    retry: false,
    queryFn: () =>
      api.request<{ text: boolean }>('/files/probe', 'POST', {
        instance: data?.instance,
        path: full(selected),
      }),
  })
  const text = probe.data?.text && !/\.html?$/i.test(selected)
  const handler = method || file?.handler || (text ? 'text-editor' : '')
  const title = (handler: string) => openers.find((o) => o.handler === handler)?.title ?? handler
  function full(name: string) {
    const dir = data!.path
    return dir + (/[\\/]$/.test(dir) ? '' : home.startsWith('/') ? '/' : '\\') + name
  }
  async function launch(name: string, handler: string) {
    if (!files || !data?.instance) return
    setBusy(true)
    fail('')
    try {
      const result = await api.request<{ resource: string }>('/files/open', 'POST', {
        path: full(name),
        handler,
        instance: data.instance,
        open: files.open,
        session: files.session,
      })
      await files.select(result.resource)
      ref.current?.close()
    } catch (e) {
      fail(message(e))
    } finally {
      setBusy(false)
    }
  }
  async function createFolder() {
    const name = folder?.trim()
    if (!name || !data?.instance || busy || isFetching || error) return
    setBusy(true)
    fail('')
    try {
      const child = await api.request<string>('/dirs', 'POST', {
        path: data.path,
        instance: data.instance,
        name,
      })
      go(child)
    } catch (e) {
      fail(message(e))
    } finally {
      setBusy(false)
    }
  }
  function go(p: string) {
    setFolder(null)
    chooseFile('')
    highlight([])
    if (p === path) void refetch()
    setPath(p)
    setInput(show(p))
    fail('')
    setBrowse(true)
  }
  async function choose(p: string, remove = false) {
    if (files && !remove) {
      go(p)
      return
    }
    setBusy(true)
    fail('')
    try {
      const resolved = await api.recentDir(p, remove)
      void cache.invalidateQueries({ queryKey: [api.base, 'sessions'] })
      if (!remove && ref.current?.open) {
        onChange(resolved)
        ref.current.close()
      }
    } catch (e) {
      fail(message(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      {!files && (
        <button
          className="folder-label"
          title={value}
          onClick={() => {
            go(value)
            setBrowse(!recent.length)
            setSearch('')
            setOpen(true)
            ref.current?.showModal()
          }}
        >
          <FolderOpen size={15} />
          <span>{show(value)}</span>
        </button>
      )}
      <Modal
        locked={busy}
        ref={ref}
        className={'z-dialog' + (files ? ' node-picker' : '')}
        aria-label={files ? '打开文件' : '工作目录'}
        onClose={() => {
          setOpen(false)
          files?.close()
        }}
        onCancel={(e) => {
          if (busy || folder !== null) e.preventDefault()
          if (!busy && folder !== null) {
            setFolder(null)
            fail('')
          }
        }}
      >
        <header>
          {files ? (
            <span>
              {files.manage ? '文件管理' : title(files.handler) || '打开文件'} ·{' '}
              {data?.node || '当前节点'}
            </span>
          ) : (
            '工作目录'
          )}
          <button disabled={busy} aria-label="关闭" onClick={() => ref.current?.close()}>
            <X size={18} />
          </button>
        </header>
        <fieldset disabled={busy}>
          <div className="dir-tabs">
            <button
              aria-pressed={!browse}
              onClick={() => {
                setFolder(null)
                setBrowse(false)
                fail('')
              }}
            >
              最近使用
            </button>
            <button
              aria-pressed={browse}
              onClick={() => {
                setBrowse(true)
                fail('')
              }}
            >
              浏览目录
            </button>
          </div>
          {failure && (
            <div role="alert" className="z-error">
              {failure}
            </div>
          )}
          {browse ? (
            <>
              <form
                onSubmit={(e) => {
                  e.preventDefault()
                  if (input) go(input)
                }}
              >
                <button type="button" title="主目录" onClick={() => go(home)}>
                  <House size={16} />
                </button>
                <button
                  type="button"
                  title="上一级"
                  disabled={!data || data.path === data.parent}
                  onClick={() => data && go(data.parent)}
                >
                  <ArrowUp size={16} />
                </button>
                {data?.drives?.length ? (
                  <select aria-label="驱动器" value="" onChange={(e) => go(e.target.value)}>
                    <option value="" disabled>
                      盘符
                    </option>
                    {data.drives.map((drive) => (
                      <option key={drive} value={drive}>
                        {drive}
                      </option>
                    ))}
                  </select>
                ) : null}
                <input
                  aria-label="目录路径"
                  value={input}
                  onChange={(e) => setInput(e.target.value)}
                />
                <button>前往</button>
                <button
                  type="button"
                  title="新建文件夹"
                  aria-label="新建文件夹"
                  aria-expanded={folder !== null}
                  disabled={!data?.instance || isFetching || !!error}
                  onClick={() => {
                    fail('')
                    setFolder(folder === null ? '' : null)
                  }}
                >
                  <FolderPlus size={17} />
                </button>
              </form>
              {folder !== null && (
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    void createFolder()
                  }}
                >
                  <Folder size={16} />
                  <input
                    autoFocus
                    aria-label="文件夹名称"
                    placeholder="输入文件夹名称"
                    value={folder}
                    onChange={(e) => setFolder(e.target.value)}
                  />
                  <button disabled={!folder.trim() || !data?.instance || isFetching || !!error}>
                    创建
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setFolder(null)
                      fail('')
                    }}
                  >
                    取消
                  </button>
                </form>
              )}
              <div
                className="dir-crumbs"
                key={path}
                ref={(el) => {
                  if (el) el.scrollLeft = el.scrollWidth
                }}
              >
                {data &&
                  crumbs(data.path).map((c) => (
                    <button key={c.path} onClick={() => go(c.path)}>
                      {c.name}
                    </button>
                  ))}
              </div>
              <div className="dir-list" key={'browse:' + path}>
                {error ? (
                  <div className="z-error">{error.message}</div>
                ) : isFetching ? (
                  '读取中…'
                ) : data && (data.dirs.length || list.length) ? (
                  <>
                    {data.dirs.map((p) => (
                      <button key={p} onClick={() => go(p)}>
                        <Folder size={16} />
                        {p.split(/[/\\]/).pop()}
                      </button>
                    ))}
                    {list.map((f) => (
                      <button
                        key={f.name}
                        className="node-file"
                        aria-pressed={selected === f.name}
                        onClick={() => {
                          setMethod('')
                          fail('')
                          if (files?.handler) void launch(f.name, files.handler)
                          else chooseFile(f.name)
                        }}
                      >
                        <FileText size={16} />
                        <span>{f.name}</span>
                        <small>
                          {uploaded.includes(f.name) ? '已上传 · ' : ''}
                          {f.size < 1024
                            ? f.size + ' B'
                            : f.size < 1048576
                              ? Math.ceil(f.size / 1024) + ' KB'
                              : (f.size / 1048576).toFixed(1) + ' MB'}
                        </small>
                      </button>
                    ))}
                  </>
                ) : files ? (
                  '没有可列出的文件或目录'
                ) : (
                  '没有子目录'
                )}
              </div>
              {files ? (
                file &&
                data?.instance &&
                !error &&
                !isFetching && (
                  <div className="node-actions">
                    <span>
                      {text && file.handler ? (
                        <select
                          aria-label="打开方式"
                          value={handler}
                          onChange={(e) => setMethod(e.target.value)}
                        >
                          <option value={file.handler}>{title(file.handler)}</option>
                          <option value="text-editor">文本编辑器</option>
                        </select>
                      ) : handler ? (
                        title(handler)
                      ) : probe.isFetching ? (
                        '正在识别…'
                      ) : (
                        probe.error?.message ||
                        (/\.html?$/i.test(selected)
                          ? '请从文本编辑器查看源码'
                          : '暂无可用的打开方式')
                      )}
                    </span>
                    <a
                      download={file.name}
                      href={
                        api.base +
                        '/download?' +
                        new URLSearchParams({ path: full(file.name), instance: data.instance })
                      }
                    >
                      <Download size={15} />
                      下载
                    </a>
                    {handler && (
                      <button className="z-primary" onClick={() => void launch(file.name, handler)}>
                        打开
                      </button>
                    )}
                  </div>
                )
              ) : (
                <button
                  className="z-primary"
                  disabled={!data || !!error || isFetching || input !== show(path)}
                  onClick={() => data && choose(data.path)}
                >
                  使用此目录
                </button>
              )}
            </>
          ) : (
            <>
              <form
                onSubmit={(e) => {
                  e.preventDefault()
                  if (matches.length === 1) void choose(matches[0])
                }}
              >
                <Search size={16} />
                <input
                  type="search"
                  placeholder="搜索目录名或路径"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                />
              </form>
              <div className="dir-list" key="recent">
                {matches.map((p) => (
                  <div key={p} className="dir-row">
                    <button title={p} onClick={() => choose(p)}>
                      <Folder size={17} />
                      <span>
                        {p.split(/[/\\]/).pop() || p}
                        <small>{show(p)}</small>
                      </span>
                      {p === directory && <em>默认</em>}
                    </button>
                    {p !== directory && (
                      <button title="从最近使用中移除" onClick={() => choose(p, true)}>
                        <X size={14} />
                      </button>
                    )}
                    <button title="浏览此目录" onClick={() => go(p)}>
                      <ChevronRight size={17} />
                    </button>
                  </div>
                ))}
                {!matches.length && '没有匹配的目录'}
              </div>
            </>
          )}
        </fieldset>
        {files && browse && data?.instance && !error && !isFetching && (
          <NodeUpload
            key={data.path}
            path={data.path}
            instance={data.instance}
            dialog={ref}
            busy={setBusy}
            fail={fail}
            refresh={(names) => {
              highlight(names)
              chooseFile('')
              void refetch()
            }}
          />
        )}
      </Modal>
    </>
  )
}
