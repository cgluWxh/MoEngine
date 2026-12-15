import { shortCommit } from '@/api/format'
import type { AppInfo } from '@/api/types'

export const KIND_LABELS: Record<string, string> = {
  static: '静态网站',
  backend: '后端应用',
  'static+backend': '网站 + 后端',
  api: '仅平台接口',
  external: '外部应用',
}

export const ACCESS_LABELS: Record<string, string> = { public: '公开', login: '登录用户', private: '仅成员' }

/** 来源的一句话：git main@a1b2c3d / 上传 / 外部应用。 */
export function sourceLabel(app: Pick<AppInfo, 'source'>): string {
  const s = app.source
  if (!s) return ''
  switch (s.type) {
    case 'git':
      return `git ${s.branch ?? ''}@${shortCommit(s.commit)}`
    case 'upload':
      return '上传'
    case 'external':
      return '外部应用'
    default:
      return '手动放置'
  }
}

/** 没有反向代理的外部应用（ssh、frpc 这类，没写 access）：没有域名、访问控制和成员。有代理时 hosts 一定非空。 */
export const noProxy = (app: AppInfo) => app.external && (app.hosts ?? []).length === 0

export const isRunning = (app: AppInfo) => app.status.state === 'running' || app.status.state === 'starting'
