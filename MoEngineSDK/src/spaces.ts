import { HttpClient } from './http'
import type { JsonValue } from './types'

export type SpaceAccessMode = 'private' | 'public_read' | 'public_rw'

export interface MoEngineSpace {
  readonly id: string
  readonly owner_user_id: number | null
  readonly access_mode: SpaceAccessMode
  readonly public_key: string | null
  readonly metadata: Readonly<Record<string, JsonValue>>
  readonly enumerable: boolean
  readonly record_count: number
  readonly file_grant_count: number
  readonly created_at: number
  readonly updated_at: number
}

export interface SpaceListOptions {
  readonly accessMode?: SpaceAccessMode
  readonly kind?: string
  readonly query?: string
  readonly limit?: number
  readonly cursor?: string
  readonly signal?: AbortSignal
}

export interface SpaceListResult {
  readonly spaces: readonly MoEngineSpace[]
  readonly next_cursor: string | null
  readonly has_more: boolean
}

export class SpacesApi {
  constructor(private readonly http: HttpClient, private readonly appId: string) {}

  list(options: SpaceListOptions = {}): Promise<SpaceListResult> {
    const query = new URLSearchParams()
    if (options.accessMode) query.set('access_mode', options.accessMode)
    if (options.kind) query.set('kind', options.kind)
    if (options.query) query.set('query', options.query)
    if (options.limit !== undefined) query.set('limit', String(options.limit))
    if (options.cursor) query.set('cursor', options.cursor)
    const suffix = query.toString() ? `?${query}` : ''
    return this.http.requestJson<SpaceListResult>(`${this.basePath()}${suffix}`, {
      signal: options.signal,
    })
  }

  delete(spaceId: string, signal?: AbortSignal): Promise<void> {
    return this.http.requestVoid(
      `${this.basePath()}/${encodeURIComponent(spaceId)}`,
      { method: 'DELETE', signal },
    )
  }

  get(spaceId: string, signal?: AbortSignal): Promise<MoEngineSpace> {
    return this.http.requestJson<MoEngineSpace>(
      `${this.basePath()}/${encodeURIComponent(spaceId)}`,
      { signal },
    )
  }

  createPaste(signal?: AbortSignal): Promise<MoEngineSpace> {
    return this.http.requestJson<MoEngineSpace>(
      `/api/v1/apps/${encodeURIComponent(this.appId)}/pastes`,
      { method: 'POST', signal },
    )
  }

  private basePath(): string {
    return `/api/v1/apps/${encodeURIComponent(this.appId)}/spaces`
  }
}
