import { useRef, useState } from 'react'
import { ArrowUp, ChevronRight, Folder, FolderOpen, House, Search, X } from 'lucide-react'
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
}: {
  api: ChatClient
  overview: Overview
  value: string
  onChange: (s: string) => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const cache = useQueryClient()
  const [open, setOpen] = useState(false)
  const [browse, setBrowse] = useState(false)
  const [search, setSearch] = useState('')
  const [path, setPath] = useState(value)
  const [input, setInput] = useState('')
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
  const { data, error, isFetching } = useQuery({
    queryKey: [api.base, 'dirs', path],
    queryFn: () => api.dirs(path),
    enabled: open && browse,
    retry: false,
    staleTime: 0,
  })
  function go(p: string) {
    setPath(p)
    setInput(show(p))
    fail('')
    setBrowse(true)
  }
  async function choose(p: string, remove = false) {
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
      <dialog
        ref={ref}
        className="z-dialog"
        aria-label="工作目录"
        onClose={() => setOpen(false)}
        onCancel={(e) => {
          if (busy) e.preventDefault()
        }}
      >
        <header>
          工作目录
          <button disabled={busy} aria-label="关闭" onClick={() => ref.current?.close()}>
            <X size={18} />
          </button>
        </header>
        <fieldset disabled={busy}>
          <div className="dir-tabs">
            <button
              aria-pressed={!browse}
              onClick={() => {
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
                    <option value="" disabled>盘符</option>
                    {data.drives.map((drive) => <option key={drive} value={drive}>{drive}</option>)}
                  </select>
                ) : null}
                <input aria-label="目录路径" value={input} onChange={(e) => setInput(e.target.value)} />
                <button>前往</button>
              </form>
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
                ) : data?.dirs.length ? (
                  data.dirs.map((p) => (
                    <button key={p} onClick={() => go(p)}>
                      <Folder size={16} />
                      {p.split(/[/\\]/).pop()}
                    </button>
                  ))
                ) : (
                  '没有子目录'
                )}
              </div>
              <button
                className="z-primary"
                disabled={!data || !!error || isFetching || input !== show(path)}
                onClick={() => data && choose(data.path)}
              >
                使用此目录
              </button>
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
      </dialog>
    </>
  )
}
