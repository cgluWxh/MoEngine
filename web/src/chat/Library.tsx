import { useEffect, useRef, useState } from 'react'
import { DropdownMenu } from 'radix-ui'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Boxes,
  Cloud,
  Download,
  EyeOff,
  FileText,
  FolderOpen,
  MessageSquare,
  Monitor,
  MoreHorizontal,
  Pin,
  Search,
  X,
} from 'lucide-react'
import { api } from '@/api/client'
import type { OuterPin } from '@/layout/launcher'
import { pack } from './attachments'
import {
  client,
  displayPath,
  downloadURL,
  type Overview,
  type Presentation,
  type ResourceDetails,
} from './client'
import { Modal } from './Modal'
import { StartActions, ToolActions } from './NewTask'
import { candidates, matches, resourceCard, type Candidate } from './resourceChoices'
import { WorkspaceMenu } from './WorkspaceMenu'

// Shown only after someone opens one resource.
export function useDetails(resource: string) {
  return useQuery({
    queryKey: ['resource-details', resource],
    queryFn: () =>
      api<ResourceDetails>('GET', `/api/lite/resources/${encodeURIComponent(resource)}`),
    staleTime: 0,
    gcTime: 0,
  })
}
// Pins the resource behind this entry, so every use of it agrees.
export async function pinResource(t: Presentation) {
  await api('PUT', `/api/lite/resources/${encodeURIComponent(t.resource)}/pin`, {
    pinned: !t.favorite,
  })
}

// One entry per resource, pinned ones before the rest, each part keeping the
// given order. Its default opening comes first within an entry. A launcher already opens
// its default site; other roots and data stay individually selectable.
export function libraryGroups(all: Candidate[], hidePinned = false) {
  const defaults = new Set(all.flatMap((c) => (c.item.standalone ? c.item.appId : [])))
  const groups = new Map<string, Candidate[]>()
  for (const c of all
    .filter(
      ({ item: t }) =>
        !(hidePinned && t.favorite) && (t.standalone || t.handler || !defaults.has(t.appId)),
    )
    .sort((a, b) => Number(!!b.item.favorite) - Number(!!a.item.favorite))) {
    const key = c.item.resourceId || c.item.resource
    const rows = groups.get(key) ?? []
    if (c.item.standalone) rows.unshift(c)
    else rows.push(c)
    groups.set(key, rows)
  }
  return [...groups.values()]
}
function Description({ id, close }: { id: string; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [value, set] = useState<{
    name: string
    description: string
    revision: number
    available: boolean
  }>()
  const [error, fail] = useState('')
  const [busy, saving] = useState(false)
  const [edited, edit] = useState(false)
  const path = '/api/lite/resource-description'
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    let live = true
    api<NonNullable<typeof value>>('POST', path, { target: id }).then(
      (v) => {
        if (live) set(v)
      },
      (e) => {
        if (live) fail(e.message)
      },
    )
    return () => {
      live = false
      dialog.close()
    }
  }, [id])
  async function save() {
    if (!value || busy) return
    saving(true)
    try {
      await api('POST', path, {
        target: id,
        revision: value.revision,
        description: value.description,
      })
      close()
    } catch (e) {
      fail(e instanceof Error ? e.message : '保存失败')
      saving(false)
    }
  }
  return (
    <Modal
      ref={ref}
      className="z-dialog resource-note"
      aria-label="资源说明"
      locked={edited || busy}
      dismiss={close}
      onCancel={close}
    >
      <header>
        资源说明
        <button aria-label="关闭" onClick={close}>
          <X size={18} />
        </button>
      </header>
      <p>
        {value && <strong>{value.name}</strong>}
        所有工作共用，AI 使用该资源时可以查阅。留空保存即可清除。
      </p>
      <textarea
        aria-label="说明"
        placeholder={value || error ? '例如：用途、数据来源、修改时的注意事项' : '读取中…'}
        rows={8}
        disabled={busy || !value?.available}
        value={value?.description ?? ''}
        onChange={(e) => {
          if (!value) return
          edit(true)
          set({ ...value, description: e.target.value })
        }}
      />
      {value && !value.available && <p className="z-error">资源暂不可用</p>}
      {error && (
        <p className="z-error" role="alert">
          {error}
        </p>
      )}
      <footer>
        <button onClick={close}>取消</button>
        <button
          className="z-primary"
          disabled={busy || !edited || !value?.available}
          onClick={() => void save()}
        >
          保存
        </button>
      </footer>
    </Modal>
  )
}

type Common = {
  overview: Overview
  pick: (id: string) => void
  refresh: () => void
  close: () => void
}
// Start with this resource as a reference. It is a draft until it is sent.
function useStart({ overview, pick, refresh }: Common) {
  const [busy, setBusy] = useState(false)
  const [error, fail] = useState('')
  async function start(t: Presentation) {
    if (busy) return
    const [c] = candidates([t], overview)
    const card = c && resourceCard(c)
    if (!card) return fail('资源已失效，请重新选择')
    setBusy(true)
    fail('')
    try {
      const next = crypto.randomUUID()
      await client.save(next, { rev: 0, text: '', quote: pack([card]), cwd: overview.directory })
      refresh()
      pick(next)
    } catch (e) {
      fail(e instanceof Error ? e.message : '创建草稿失败')
    } finally {
      setBusy(false)
    }
  }
  return { start, busy, error }
}

export function RelatedChats({
  resource,
  back,
  ...common
}: Common & { resource: Presentation; back?: () => void }) {
  const { overview, pick, close } = common
  const details = useDetails(resource.resource)
  const { start, busy, error } = useStart(common)
  const related = overview.items.filter((s) => details.data?.related.includes(s.id))
  const actions = {
    app: resource,
    overview,
    onCreated: (id: string) => {
      common.refresh()
      pick(id)
    },
  }
  return (
    <aside className="sessions library" aria-label="关联对话">
      <header>
        <strong>{resource.title}</strong>
        <button title="关闭列表" onClick={close}>
          <X size={16} />
        </button>
      </header>
      {back && <button onClick={back}>返回资源库</button>}
      {(error || details.error) && (
        <p className="z-error" role="alert">
          {error || details.error?.message}
        </p>
      )}
      {details.data && (
        <>
          <StartActions
            {...actions}
            details={details.data}
            start={() => void start(resource)}
            starting={busy}
          />
          <div className="related-chats">
            <h3>对话</h3>
            {related.map((s) => (
              <button key={s.id} onClick={() => pick(s.id)}>
                <MessageSquare size={16} />
                <span>
                  {s.title || '新对话'}
                  <small>
                    {[
                      s.archived && '已归档',
                      s.scope !== resource.scope && s.group !== s.title && s.group,
                      displayPath(s.cwd, overview.home),
                    ]
                      .filter(Boolean)
                      .join(' · ')}
                  </small>
                </span>
              </button>
            ))}
            {!related.length && <p>还没有关联对话</p>}
          </div>
          <ToolActions {...actions} details={details.data} />
        </>
      )}
    </aside>
  )
}

// Pinned in the cloud or on another machine. Opening one leaves this machine,
// so it takes no part in conversations here.
function OuterRow({
  pin: p,
  open,
  unpin,
}: {
  pin: OuterPin
  open: (pin: OuterPin) => void
  unpin: (pin: OuterPin) => void
}) {
  const content = (
    <>
      {p.url ? <Cloud size={16} /> : <Monitor size={16} />}
      <span>
        {p.title}
        <small>{p.source}</small>
      </span>
    </>
  )
  return (
    <div className="library-row">
      {p.url ? (
        <a href={p.url} target="_blank" rel="noopener noreferrer">
          {content}
        </a>
      ) : (
        <button onClick={() => open(p)}>{content}</button>
      )}
      {p.url && (
        <button
          className="pin-resource"
          title={`取消固定 ${p.title}`}
          aria-pressed
          onClick={() => unpin(p)}
        >
          <Pin size={16} fill="currentColor" />
        </button>
      )}
    </div>
  )
}

export function Library({
  items,
  outer,
  files,
  open,
  openOuter,
  unpinOuter,
  ...common
}: Common & {
  items: Presentation[]
  outer: OuterPin[]
  files: (handler: string) => void
  open: (resource: string) => void
  openOuter: (pin: OuterPin) => void
  unpinOuter: (pin: OuterPin) => void
}) {
  const { overview, close } = common
  const [filter, search] = useState('')
  const [hidePinned, setHide] = useState(false)
  const [description, describe] = useState('')
  const [details, setDetails] = useState<Presentation>()
  const [saving, setSaving] = useState(false)
  const [failure, fail] = useState('')
  const { start, busy, error } = useStart(common)
  const cache = useQueryClient()
  if (details)
    return <RelatedChats {...common} resource={details} back={() => setDetails(undefined)} />
  async function pin(t: Presentation) {
    setSaving(true)
    fail('')
    try {
      await pinResource(t)
      await cache.invalidateQueries({ queryKey: ['lite-library'] })
    } catch (e) {
      fail(e instanceof Error ? e.message : '保存失败')
    } finally {
      setSaving(false)
    }
  }
  const groups = libraryGroups(
    candidates(items, overview).filter((c) => matches(c, filter)),
    hidePinned,
  )
  const rest = groups.findIndex(([first]) => !first.item.favorite)
  const split = rest < 0 ? groups.length : rest
  const away = outer.filter(
    (p) => !hidePinned && p.title.toLowerCase().includes(filter.trim().toLowerCase()),
  )
  const row = ({ item: t, owner, ownerDir }: Candidate, main = false) => {
    const desc = t.open
      ? '选择文件打开'
      : t.standalone
        ? t.lastShown
          ? new Date(t.lastShown).toLocaleString()
          : '已登记 · 尚未展示'
        : [owner ?? '独立打开', ownerDir || t.name].join(' · ')
    return (
      <div className="library-row" key={t.resource}>
        <WorkspaceMenu app={t} items={items} overview={overview} select={open}>
          <button onClick={() => open(t.resource)}>
            {t.handler ? <FileText size={16} /> : <Boxes size={16} />}
            <span>
              {t.title}
              <small>{desc}</small>
            </span>
          </button>
        </WorkspaceMenu>
        {t.resourceId && (
          <>
            <DropdownMenu.Root modal={false}>
              <DropdownMenu.Trigger asChild>
                <button title={`${t.title} 更多`}>
                  <MoreHorizontal size={16} />
                </button>
              </DropdownMenu.Trigger>
              <DropdownMenu.Portal>
                <DropdownMenu.Content className="app-more" align="end" sideOffset={6}>
                  <DropdownMenu.Item onSelect={() => open(t.resource)}>打开</DropdownMenu.Item>
                  <DropdownMenu.Item onSelect={() => setDetails(t)}>关联对话</DropdownMenu.Item>
                  <DropdownMenu.Item disabled={busy} onSelect={() => void start(t)}>
                    参考此{t.handler ? '文件' : '应用'}开始新任务
                  </DropdownMenu.Item>
                  <DropdownMenu.Item onSelect={() => describe(t.resourceId!)}>
                    资源说明
                  </DropdownMenu.Item>
                  {(t.handler || t.single) && (
                    <DropdownMenu.Item asChild>
                      <a title="下载已保存的文件" href={downloadURL(t.resource)} download>
                        <Download size={16} />
                        下载
                      </a>
                    </DropdownMenu.Item>
                  )}
                </DropdownMenu.Content>
              </DropdownMenu.Portal>
            </DropdownMenu.Root>
          </>
        )}
        {main && t.resourceId && (
          <button
            className="pin-resource"
            title={`${t.favorite ? '取消固定' : '固定'} ${t.title}`}
            aria-pressed={!!t.favorite}
            disabled={saving}
            onClick={() => void pin(t)}
          >
            <Pin size={16} fill={t.favorite ? 'currentColor' : 'none'} />
          </button>
        )}
      </div>
    )
  }
  const group = ([first, ...others]: Candidate[]) =>
    others.length ? (
      <div key={first.item.resource}>
        {row(first, true)}
        <details open={filter.trim() ? true : undefined}>
          <summary>其他来源与打开方式（{others.length}）</summary>
          {others.map((c) => row(c))}
        </details>
      </div>
    ) : (
      row(first, true)
    )
  return (
    <aside className="sessions library" aria-label="资源库">
      {description && <Description id={description} close={() => describe('')} />}
      <header>
        <strong>资源库</strong>
        <button onClick={() => files('')}>
          <FolderOpen size={16} />
          打开文件
        </button>
        <button title="关闭列表" onClick={close}>
          <X size={16} />
        </button>
      </header>
      <label>
        <Search size={15} />
        <input placeholder="搜索" value={filter} onChange={(e) => search(e.target.value)} />
      </label>
      <div className="library-items">
        {groups.slice(0, split).map(group)}
        {away.map((p) => (
          <OuterRow
            key={(p.node ?? 'cloud') + ':' + p.id}
            pin={p}
            open={openOuter}
            unpin={unpinOuter}
          />
        ))}
        {groups.slice(split).map(group)}
      </div>
      {(failure || error) && (
        <p className="z-error" role="alert">
          {failure || error}
        </p>
      )}
      <button
        className="hide-pinned"
        aria-pressed={hidePinned}
        onClick={() => setHide(!hidePinned)}
      >
        <EyeOff size={15} />
        隐藏已固定
      </button>
    </aside>
  )
}
