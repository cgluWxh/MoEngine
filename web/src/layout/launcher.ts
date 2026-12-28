import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import type { Overview } from '@/chat/client'

const base = '/api/v1/workbench/apps'
export type CloudApp = { id: string; title: string; url: string; favorite: boolean }
export type NodeApp = { id: string; title: string; favorite?: boolean }

// What is pinned outside the connected machine. Core hands it to the page of
// that machine, whose library is the only one there is.
export type OuterPin = { id: string; title: string; url?: string; node?: string; source: string }

export type Scene = {
  visible?: 'chat' | 'apps'
  menu?: string
  attention: boolean
  quota: Overview['quota']
  quotas?: Overview['quotas']
  agents?: Overview['agents']
  defaults: Overview['defaults']
}

export const useCloudApps = () =>
  useQuery({ queryKey: ['launcher'], queryFn: () => api<CloudApp[]>('GET', base) })
export const pinCloudApp = (id: string, favorite: boolean) =>
  api('PUT', base + '/' + encodeURIComponent(id), { favorite })
