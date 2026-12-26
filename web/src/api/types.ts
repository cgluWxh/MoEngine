// 和 core 的 JSON 对应（core/internal/platform）。

export interface User {
  id: number
  username: string
  is_admin: boolean
  timezone: string
}

export type AppState =
  '' | 'running' | 'starting' | 'backoff' | 'failed' | 'stopping' | 'stopped' | 'unknown'

export interface AppStatus {
  state: AppState
  pid?: number
  port: number
  started_at?: string
  restarts: number
  last_exit?: string
}

export interface Member {
  user_id: number
  username: string
}

export interface SourceInfo {
  type: 'git' | 'upload' | 'external' | 'local'
  repo?: string
  branch?: string
  commit?: string
}

export interface Deploy {
  id: number
  app_id: string
  source: 'git' | 'upload' | 'pull'
  repo?: string
  branch?: string
  commit?: string
  status: 'running' | 'success' | 'failed'
  error?: string
  user_id: number
  created_at: string
  finished_at?: string
}

export interface AppInfo {
  id: string
  url: string
  hosts: string[] | null
  kind: 'static' | 'backend' | 'static+backend' | 'api' | 'external' | ''
  access: 'public' | 'login' | 'private'
  access_source: 'manifest' | 'database' | 'default'
  members: Member[]
  port: number
  status: AppStatus
  error?: string
  command?: string
  dir: string
  data_dir: string
  load_failed: boolean
  owner?: string
  owner_id?: number
  enabled: boolean
  stopped: boolean
  external: boolean
  managed: boolean
  source?: SourceInfo
  last_deploy?: Deploy
}

export interface CronJob {
  id: number
  name: string
  source: 'manifest' | 'app'
  schedule?: string
  tz?: string
  at?: string
  path: string
  enabled: boolean
  failures: number
  next_run_at?: string
  last_run_at?: string
  last_status?: string
}

export interface NotificationDelivery {
  device_name?: string
  channel: string
  status: string
  last_error?: string
}

export interface NotificationItem {
  id: string
  title: string
  body: string
  data?: { url?: unknown } & Record<string, unknown>
  created_at: number
  deliveries: NotificationDelivery[]
}

export type ChannelName = 'webpush' | 'wecom' | 'wechat' | 'ilink' | 'telegram' | 'url'

export interface Endpoint {
  id: string
  channel: ChannelName
  device_name: string
  enabled: boolean
  keep_alive?: boolean
  capabilities: string[]
}

export interface DeliverySource {
  app_id: string
  display_name: string
  installed: boolean
  deletable: boolean
  endpoints: Record<string, boolean>
}

export interface DeliverySettings {
  endpoints: Endpoint[]
  sources: DeliverySource[]
}

export interface InboundDecl {
  path: string
  prefix: string | null
  fallback: boolean
}

export interface NotifyConfig {
  vapid_public_key?: string
  wecom_configured?: boolean
  inbound?: Record<string, InboundDecl[]>
}

export interface InboundRoute {
  id: string
  prefix?: string
  target_app_id: string
  handler_name: string
  is_fallback: boolean
}

export interface AuthToken {
  id: string
  app_id: string
  device_name?: string
  created_at?: string
  last_used_at?: string
}

export interface AdminUser {
  id: number
  username: string
  timezone: string
  is_admin: boolean
}
