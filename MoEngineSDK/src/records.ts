import { MoEngineError } from './error'
import { HttpClient } from './http'
import type { JsonValue } from './types'

export const TOMBSTONE_STATUS = -2 as const

export interface RecordIdentity {
  readonly namespace: string
  readonly collection: string
  readonly key: string
}

export interface RecordWrite<TValue = JsonValue> extends RecordIdentity {
  readonly value: TValue
  readonly status?: number
}

export interface SavedRecord extends RecordIdentity {
  readonly server_seq: number
}

export interface RecordChange<TValue = JsonValue> extends RecordIdentity {
  readonly value: TValue
  readonly status: number
  readonly server_seq: number
  readonly synced_at: number
}

export interface SyncRequest<TValue = JsonValue> {
  readonly cursor: number
  readonly items?: readonly RecordWrite<TValue>[]
  readonly limit?: number
  readonly spaceId?: string
  readonly read?: boolean
  readonly signal?: AbortSignal
}

export interface SyncPage<TValue = JsonValue> {
  readonly saved: readonly SavedRecord[]
  readonly changes: readonly RecordChange<TValue>[]
  readonly next_cursor: number
  readonly has_more: boolean
  readonly server_time: number
}

export interface SyncStatusRequest {
  readonly cursor: number
  readonly spaceId?: string
  readonly signal?: AbortSignal
}

export interface SyncStatus {
  readonly need_sync: boolean
  readonly server_time: number
}

export interface PullAllRequest {
  readonly cursor: number
  readonly limit?: number
  readonly spaceId?: string
  readonly signal?: AbortSignal
}

export interface PullResult<TValue = JsonValue> {
  readonly changes: readonly RecordChange<TValue>[]
  readonly nextCursor: number
  readonly serverTime: number
  readonly pages: number
}

export interface GetRecordRequest {
  readonly spaceId: string
  readonly namespace: string
  readonly collection: string
  readonly key: string
  readonly signal?: AbortSignal
}

export class RecordsApi {
  constructor(
    private readonly http: HttpClient,
    private readonly appId: string
  ) {}

  async sync<TValue = JsonValue>(request: SyncRequest<TValue>): Promise<SyncPage<TValue>> {
    const page = await this.http.requestJson<unknown>(
      `/api/v1/apps/${encodeURIComponent(this.appId)}/sync`,
      {
        method: 'POST',
        body: {
          cursor: request.cursor,
          limit: request.limit,
          space_id: request.spaceId,
          read: request.read,
          items: request.items ?? [],
        },
        signal: request.signal,
      }
    )
    assertSyncPage(page, this.http.url(`/api/v1/apps/${this.appId}/sync`))
    return page as SyncPage<TValue>
  }

  async syncStatus(request: SyncStatusRequest): Promise<SyncStatus> {
    const status = await this.http.requestJson<unknown>(
      `/api/v1/apps/${encodeURIComponent(this.appId)}/sync/status`,
      {
        method: 'POST',
        body: {
          cursor: request.cursor,
          space_id: request.spaceId,
        },
        signal: request.signal,
      }
    )
    assertSyncStatus(status, this.http.url(`/api/v1/apps/${this.appId}/sync/status`))
    return status
  }

  async pullAll<TValue = JsonValue>(request: PullAllRequest): Promise<PullResult<TValue>> {
    let cursor = request.cursor
    let serverTime: number
    let pages = 0
    const changes: RecordChange<TValue>[] = []

    for (;;) {
      const page = await this.sync<TValue>({
        cursor,
        limit: request.limit,
        spaceId: request.spaceId,
        signal: request.signal,
      })
      pages += 1
      changes.push(...page.changes)
      serverTime = page.server_time
      if (page.next_cursor < cursor || (page.has_more && page.next_cursor === cursor)) {
        throw new MoEngineError('Sync cursor did not advance', {
          kind: 'invalid_response',
          url: this.http.url(`/api/v1/apps/${this.appId}/sync`),
          details: page,
        })
      }
      cursor = page.next_cursor
      if (!page.has_more) break
    }

    return { changes, nextCursor: cursor, serverTime, pages }
  }

  async getRecord<TValue = JsonValue>(request: GetRecordRequest): Promise<TValue | null> {
    const path = `/api/v1/apps/${encodeURIComponent(this.appId)}/records/${encodeURIComponent(request.spaceId)}/${encodeURIComponent(request.namespace)}/${encodeURIComponent(request.collection)}/${request.key.split('/').map(encodeURIComponent).join('/')}`
    try {
      const payload = await this.http.requestJson<unknown>(path, {
        method: 'GET',
        signal: request.signal,
      })
      if (
        !isObject(payload) ||
        !isObject(payload.record) ||
        !('value' in payload.record)
      ) {
        throw new MoEngineError('MoEngine returned an invalid record', {
          kind: 'invalid_response',
          url: this.http.url(path),
          details: payload,
        })
      }
      return payload.record.value as TValue
    } catch (error: unknown) {
      if (error instanceof MoEngineError && error.status === 404) return null
      throw error
    }
  }
}

function assertSyncStatus(value: unknown, url: string): asserts value is SyncStatus {
  if (
    !isObject(value) ||
    typeof value.need_sync !== 'boolean' ||
    typeof value.server_time !== 'number'
  ) {
    throw new MoEngineError('MoEngine returned an invalid sync status', {
      kind: 'invalid_response',
      url,
      details: value,
    })
  }
}

export function recordIdentity(record: RecordIdentity): string {
  return `${record.namespace}\u001f${record.collection}\u001f${record.key}`
}

function assertSyncPage(value: unknown, url: string): asserts value is SyncPage<unknown> {
  if (
    !isObject(value) ||
    !Array.isArray(value.saved) ||
    !Array.isArray(value.changes) ||
    typeof value.next_cursor !== 'number' ||
    typeof value.has_more !== 'boolean' ||
    typeof value.server_time !== 'number'
  ) {
    throw new MoEngineError('MoEngine returned an invalid sync page', {
      kind: 'invalid_response',
      url,
      details: value,
    })
  }
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}
