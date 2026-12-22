import { useEffect, useRef, useState } from 'react'
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from '@/ui/toast'
import { api, ApiError } from './client'
import type {
  AdminUser,
  AppInfo,
  AuthToken,
  CronJob,
  Deploy,
  DeliverySettings,
  Endpoint,
  InboundRoute,
  NotificationItem,
  NotifyConfig,
  User,
} from './types'

const APPS = '/api/v1/apps'
const appPath = (id: string, suffix = '') => `${APPS}/${encodeURIComponent(id)}${suffix}`

export const useMe = () =>
  useQuery({
    queryKey: ['me'],
    queryFn: async () => (await api<{ user: User }>('GET', '/api/v1/me')).user,
    staleTime: 5 * 60_000,
  })

// 应用状态每 5 秒刷新一次（页面在后台时暂停）。列表里的来源信息是服务器缓存的，所以轮询很轻。
export const useApps = () =>
  useQuery({
    queryKey: ['apps'],
    queryFn: async () => (await api<{ apps: AppInfo[] }>('GET', APPS)).apps,
    refetchInterval: 5000,
    placeholderData: keepPreviousData,
  })

export const useApp = (id: string) =>
  useQuery({
    queryKey: ['app', id],
    queryFn: async () => (await api<{ app: AppInfo }>('GET', appPath(id))).app,
    refetchInterval: 5000,
    retry: (count, err) => !(err instanceof ApiError && err.status === 404) && count < 2,
  })

export const useLogs = (id: string, follow: boolean, lines = 500) =>
  useQuery({
    queryKey: ['logs', id, lines],
    queryFn: async () =>
      (await api<{ lines: string[] }>('GET', appPath(id, `/logs?n=${lines}`))).lines,
    refetchInterval: follow ? 2000 : false,
    placeholderData: keepPreviousData,
  })

export const useDeploys = (id: string) =>
  useQuery({
    queryKey: ['deploys', id],
    queryFn: async () => (await api<{ deploys: Deploy[] }>('GET', appPath(id, '/deploys'))).deploys,
    refetchInterval: 5000,
  })

export const useCron = (id: string, enabled: boolean) =>
  useQuery({
    queryKey: ['cron', id],
    queryFn: async () => (await api<{ jobs: CronJob[] }>('GET', appPath(id, '/cron'))).jobs,
    enabled,
    refetchInterval: 10000,
  })

export const useNotifications = () =>
  useQuery({
    queryKey: ['notifications'],
    queryFn: async () =>
      (
        await api<{ notifications: NotificationItem[] }>(
          'GET',
          '/api/v1/notifications/history?limit=100',
        )
      ).notifications,
    refetchInterval: 15000,
  })

/** 对单个应用的操作：成功后刷新列表和详情。 */
export function useAppMutation<V = void>(id: string, run: (variables: V) => Promise<unknown>) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: run,
    onSettled: () => {
      client.invalidateQueries({ queryKey: ['apps'] })
      client.invalidateQueries({ queryKey: ['app', id] })
      client.invalidateQueries({ queryKey: ['deploys', id] })
      client.invalidateQueries({ queryKey: ['cron', id] })
    },
  })
}

export const appApi = {
  action: (id: string, verb: 'restart' | 'start' | 'stop' | 'enable' | 'disable') =>
    api('POST', appPath(id, `/${verb}`)),
  pull: (id: string, force: boolean) =>
    api<{ deploy_id: number }>('POST', appPath(id, '/deploy'), { source: 'pull', force }),
  setAccess: (id: string, access: string) => api('PUT', appPath(id, '/access'), { access }),
  setPort: (id: string, port: number) => api('PUT', appPath(id, '/port'), { port }),
  addMember: (id: string, username: string) => api('POST', appPath(id, '/members'), { username }),
  removeMember: (id: string, userId: number) => api('DELETE', appPath(id, `/members/${userId}`)),
  setOwner: (id: string, username: string) => api('PUT', appPath(id, '/owner'), { username }),
  remove: (id: string) => api('DELETE', appPath(id, `?confirm=${encodeURIComponent(id)}`)),
  cronEnabled: (id: string, job: number, enabled: boolean) =>
    api('PUT', appPath(id, `/cron/${job}/enabled`), { enabled }),
  cronRun: (id: string, job: number) =>
    api<{ ok: boolean; status: string }>('POST', appPath(id, `/cron/${job}/run`)),
}

export interface DeployLog {
  deploy?: Deploy
  text: string
  /** 部署已经结束（成功或失败），不会再有新内容 */
  done: boolean
  error?: string
}

/** 跟踪一次部署：每秒按偏移量取增量日志，直到结束。deployId 为 null 时什么也不做。 */
export function useDeployLog(deployId: number | null): DeployLog {
  const [state, setState] = useState<DeployLog>({ text: '', done: false })
  const client = useQueryClient()
  const offset = useRef(0)
  useEffect(() => {
    offset.current = 0
    setState({ text: '', done: false })
    if (deployId === null) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const out = await api<{ deploy: Deploy; log: string; offset: number }>(
          'GET',
          `/api/v1/deploys/${deployId}?offset=${offset.current}`,
        )
        if (stopped) return
        offset.current = out.offset
        const done = out.deploy.status !== 'running' && out.log === ''
        setState((prev) => ({ deploy: out.deploy, text: prev.text + out.log, done }))
        if (done) {
          client.invalidateQueries({ queryKey: ['apps'] })
          client.invalidateQueries({ queryKey: ['app', out.deploy.app_id] })
          client.invalidateQueries({ queryKey: ['deploys', out.deploy.app_id] })
          return
        }
        timer = setTimeout(poll, out.log ? 0 : 1000)
      } catch (err) {
        if (stopped) return
        // 网络抖动时重试；4xx 说明这次部署看不到了，停止。
        if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
          setState((prev) => ({ ...prev, done: true, error: err.message }))
          return
        }
        timer = setTimeout(poll, 2000)
      }
    }
    poll()
    return () => {
      stopped = true
      clearTimeout(timer)
    }
  }, [deployId, client])
  return state
}

/**
 * 对单个应用执行一个操作：记录哪个操作在进行（用来给按钮显示转圈），失败弹出提示，
 * 结束后刷新列表和详情。success 为空时成功不提示。
 */
export function useAppTask(id: string) {
  const client = useQueryClient()
  const [busy, setBusy] = useState<string | null>(null)
  const run = async <T>(
    key: string,
    fn: () => Promise<T>,
    success?: string,
  ): Promise<T | undefined> => {
    setBusy(key)
    try {
      const result = await fn()
      if (success) toast(success)
      return result
    } catch (err) {
      toast.error(err)
      return undefined
    } finally {
      setBusy(null)
      client.invalidateQueries({ queryKey: ['apps'] })
      client.invalidateQueries({ queryKey: ['app', id] })
      client.invalidateQueries({ queryKey: ['deploys', id] })
      client.invalidateQueries({ queryKey: ['cron', id] })
    }
  }
  return { busy, run }
}

// ---- 设置 ----

const NOTIFY = '/api/v1/notifications'

export const useNotifyConfig = () =>
  useQuery({
    queryKey: ['notify-config'],
    queryFn: () => api<NotifyConfig>('GET', `${NOTIFY}/config`),
    staleTime: 5 * 60_000,
  })

export const useEndpoints = () =>
  useQuery({
    queryKey: ['endpoints'],
    queryFn: async () =>
      (await api<{ endpoints: Endpoint[] }>('GET', `${NOTIFY}/endpoints`)).endpoints,
  })

export const useDeliverySettings = () =>
  useQuery({
    queryKey: ['delivery'],
    queryFn: () => api<DeliverySettings>('GET', `${NOTIFY}/delivery-settings`),
  })

export const useRoutes = (endpointId: string | null) =>
  useQuery({
    queryKey: ['routes', endpointId],
    queryFn: async () =>
      (
        await api<{ routes: InboundRoute[] }>(
          'GET',
          `${NOTIFY}/endpoints/${encodeURIComponent(endpointId!)}/routes`,
        )
      ).routes,
    enabled: endpointId !== null,
  })

export const useQuickEndpoint = () =>
  useQuery({
    queryKey: ['quick'],
    queryFn: async () =>
      (await api<{ endpoint: { path: string } }>('GET', `${NOTIFY}/quick-endpoint`)).endpoint,
  })

export const useTokens = () =>
  useQuery({
    queryKey: ['tokens'],
    queryFn: async () => (await api<{ tokens: AuthToken[] }>('GET', '/api/v1/me/tokens')).tokens,
  })

/** 渠道变了：渠道列表和通知分配都要刷新。 */
export const useRefreshChannels = () => {
  const client = useQueryClient()
  return () =>
    Promise.all([
      client.invalidateQueries({ queryKey: ['endpoints'] }),
      client.invalidateQueries({ queryKey: ['delivery'] }),
    ])
}

export const notifyApi = {
  patchEndpoint: (id: string, body: { enabled?: boolean; keep_alive?: boolean }) =>
    api('PATCH', `${NOTIFY}/endpoints/${encodeURIComponent(id)}`, body),
  removeEndpoint: (id: string) => api('DELETE', `${NOTIFY}/endpoints/${encodeURIComponent(id)}`),
  addEndpoint: (channel: string, device_name: string, endpoint: unknown) =>
    api('POST', `${NOTIFY}/endpoints`, { channel, device_name, endpoint }),
  addRoute: (endpointId: string, body: unknown) =>
    api('POST', `${NOTIFY}/endpoints/${encodeURIComponent(endpointId)}/routes`, body),
  removeRoute: (id: string) => api('DELETE', `${NOTIFY}/routes/${encodeURIComponent(id)}`),
  setDelivery: (app_id: string, endpoints: Record<string, boolean>) =>
    api('PUT', `${NOTIFY}/delivery-settings`, { app_id, endpoints }),
  removeDelivery: (app_id: string) => api('DELETE', `${NOTIFY}/delivery-settings`, { app_id }),
  rotateQuick: () => api<{ endpoint: { path: string } }>('POST', `${NOTIFY}/quick-endpoint`),
  setTimezone: (timezone: string) => api('PUT', '/api/v1/me/timezone', { timezone }),
  revokeToken: (id: string) => api('DELETE', `/api/v1/me/tokens/${encodeURIComponent(id)}`),
  ilinkQr: () => api<{ qrcode: string; qrcode_img_content?: string }>('GET', `${NOTIFY}/ilink/qr`),
  ilinkStatus: (qrcode: string) =>
    api<{
      status: string
      bot_token?: string
      ilink_bot_id?: string
      ilink_user_id?: string
      base_url?: string
    }>('GET', `${NOTIFY}/ilink/qr/${encodeURIComponent(qrcode)}/status`),
  ilinkBind: (body: unknown) => api('POST', `${NOTIFY}/ilink/bind`, body),
  telegramBind: (bot_token: string, device_name: string) =>
    api<{ username: string; code: string }>('POST', `${NOTIFY}/telegram/bind`, {
      bot_token,
      device_name,
    }),
}

// ---- 管理 ----

export const useAdminUsers = () =>
  useQuery({
    queryKey: ['admin-users'],
    queryFn: async () => (await api<{ users: AdminUser[] }>('GET', '/api/v1/admin/users')).users,
  })

export const useNotifyService = (lines: number, follow = false) =>
  useQuery({
    queryKey: ['admin-notify', lines],
    queryFn: () =>
      api<{ enabled: boolean; polling?: boolean; lines?: string[] }>(
        'GET',
        `/api/v1/admin/notify?n=${lines}`,
      ),
    refetchInterval: follow ? 2000 : false,
  })
