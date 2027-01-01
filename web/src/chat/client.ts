import { page } from './shared'
export interface Session {
  id: string
  title: string
  cwd: string
  model: string
  at: number
  agent?: string
  running?: boolean
  failed?: boolean
  draft?: boolean
  pinned?: boolean
  pendingFork?: boolean
  canRename?: boolean
  archived?: boolean
  scope?: string
  group?: string
  kind?: string
  resources?: string
  discussionOf?: string
  about?: string
}
export interface Block {
  offset?: number
  preview?: boolean
  toolId?: string
  failed?: boolean
  kind: 'user' | 'assistant' | 'tool' | 'compact' | 'error'
  text: string
  images?: string[]
  at?: string
  since?: string
  joined?: boolean // Sent into the turn already running.
}
export type ToolTarget = { project: string; name: string; version: string; intent: string }
export interface Draft {
  maintenance?: ToolTarget
  discussionOf?: string
  about?: string
  agent?: string // For a conversation not started yet.
  rev: number
  cwd: string
  text: string
  quote: string
}
export interface Prompt {
  invitation?: import('./shared').Invitation
  referenceInvitations?: import('./shared').Invitation[]
  maintenance?: ToolTarget
  discussionOf?: string
  about?: string
  references?: import('./attachments').ResourceTarget[]
  hasAttachments?: boolean
  states?: import('./shared').Snapshot[]
  cid: string
  text: string
  agent?: string
  model: string
  effort: string
}
// A question that holds the run until someone answers it.
export interface Ask {
  id: string
  kind: 'select' | 'confirm' | 'input' | 'editor'
  title: string
  message?: string
  options?: string[]
  placeholder?: string
  text?: string
}
export type Answer = { id: string; value?: string; confirmed?: boolean; cancelled?: boolean }
export type Inference = { model: string; effort: string }
export interface History {
  pendingFork?: boolean
  last?: Inference | null
  session: Session
  page: { before: number; end: number; items: Block[]; used: number; model: string }
  window: number
}
export interface Presentation {
  path?: string
  tool?: ToolTarget
  editor?: string
  open?: string
  handler?: string
  fileKey?: string
  single?: boolean
  directed?: boolean
  resource: string
  resourceId?: string
  referenceVersion?: string
  scope?: string
  origin?: string
  projectId?: string
  standalone?: boolean
  defaultData?: boolean
  favorite?: boolean
  lastShown?: number
  seq: number
  unavailable?: boolean
  refresh?: boolean
  id: string
  appId: string
  name: string
  title: string
}
// Read when someone opens one resource, not for the whole library.
export interface ResourceDetails {
  related: string[]
  discussionDir?: string
  tool?: ToolTarget & { sessions?: string[]; preferred?: string; shared?: boolean }
}
export interface Snapshot {
  elapsed: number
  started: number // The same moment on this device's clock.
  workspaceRevision: number
  list: number
  seq: number
  window: number
  run: {
    id: string
    cut: number
    session: Session
    live: {
      items: Block[] | null
      asks?: Ask[]
      used: number
      model: string
      status: string
      activeTool: boolean
      output: number
      estimated: boolean
    }
    queue: Prompt[] | null
    error: string
    stopping: boolean
  }
}
export interface QuotaWindow {
  utilization: number | null
  resetsAt: number | null
}
export type Quota = {
  at: number
  five_hour: QuotaWindow | null
  seven_day: QuotaWindow | null
}
export interface Overview {
  viewer: string
  defaults: Inference & { autoCompact: number; enterSends?: boolean; agent?: string }
  directory: string
  dirs: { recent: string[] | null; hidden: string[] | null }
  home: string
  items: Session[]
  quota: Quota
  quotas?: Record<string, Quota> // By agent. quota is Claude's.
  agents?: import('./agents').AgentOption[]
}
export interface Directory {
  path: string
  parent: string
  dirs: string[]
  drives?: string[]
  files?: { name: string; size: number; handler: string }[]
  node?: string
  instance?: string
}

export class ChatClient {
  constructor(readonly base: string) {}
  async request<T>(path: string, method = 'GET', data?: unknown, keepalive = false): Promise<T> {
    const response = await fetch(this.base + path, {
      method,
      keepalive,
      headers: data === undefined ? {} : { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    })
    if (response.status === 401 && window.parent === window) location.assign('/login')
    if (!response.ok)
      throw Object.assign(new Error((await response.text()).trim() || `HTTP ${response.status}`), {
        status: response.status,
      })
    return response.status === 204 ? (undefined as T) : response.json()
  }
  saveDefaults = (value: Overview['defaults']) => this.request<void>('/defaults', 'PUT', value)
  list = () => this.request<Overview>('/sessions')
  history = (id: string, before?: number) =>
    this.request<History>(`/history/${id}${before === undefined ? '' : `?before=${before}`}`)
  send = (id: string, p: Prompt, cwd: string) =>
    this.request<void>(`/send/${id}`, 'POST', { ...p, cwd, page: page() })
  control = (id: string, action: string, cid?: string) =>
    this.request<void>(`/control/${id}`, 'POST', { action, cid })
  answer = (id: string, answer: Answer) =>
    this.request<void>(`/control/${id}`, 'POST', { action: 'answer', answer })
  events = (id: string) => new EventSource(`${this.base}/events/${id}`)
  draft = (id: string) => this.request<Draft>(`/draft/${id}`)
  save = (id: string, d: Draft) =>
    this.request<Draft>(`/draft/${id}`, 'PUT', d, JSON.stringify(d).length < 15000)
  paths = (cwd: string, q: string) =>
    this.request<string[]>(`/paths?${new URLSearchParams({ cwd, q })}`)
  dirs = (path: string, files = false) =>
    this.request<Directory>(`/${files ? 'files' : 'dirs'}?path=${encodeURIComponent(path)}`)
  recentDir = (path: string, remove = false) =>
    this.request<string>('/recent-directory', 'PUT', { path, remove })
  setDir = (path: string) => this.request<string>('/directory', 'PUT', { path })
}
export const client = new ChatClient('/api/chat')
export function downloadURL(id: string, path?: string) {
  const base = `${client.base}/download/${encodeURIComponent(id)}`
  return path === undefined ? base : `${base}?${new URLSearchParams({ path })}`
}
export const message = (e: unknown) => (e instanceof Error ? e.message : String(e))
export function displayPath(path: string, home: string) {
  const separator = home.includes('\\') && !home.startsWith('/') ? '\\' : '/'
  return path === home
    ? '~'
    : path.startsWith(home + separator)
      ? '~' + path.slice(home.length)
      : path
}
// The end of a path tells folders apart where the whole does not fit.
export function pathTail(path: string) {
  const parts = path.split(/[\\/]/).filter(Boolean)
  return parts.length > 2 ? '…/' + parts.slice(-2).join('/') : path
}
export function preferredModel(model: string) {
  return ['opus', 'sonnet', 'haiku'].find((m) => model.includes(m))
}
