import { HttpClient } from './http'
import type { FileDownloadOptions } from './files'
import type { JsonValue } from './types'

export interface MoEngineShare<TRecord = JsonValue> {
  readonly id: string
  readonly owner_user_id: number
  readonly root_key: string
  readonly metadata: Readonly<Record<string, JsonValue>>
  readonly created_at: number
  readonly updated_at: number
  readonly records: readonly TRecord[]
  readonly file_ids: readonly string[]
}

export interface ReplaceShareRequest<TRecord = JsonValue> {
  readonly root_key: string
  readonly records: readonly TRecord[]
  readonly file_ids?: readonly string[]
  readonly metadata?: Readonly<Record<string, JsonValue>>
}

interface ShareEnvelope<TRecord> {
  readonly share: MoEngineShare<TRecord>
}

export class SharesApi {
  constructor(private readonly http: HttpClient, private readonly appId: string) {}

  async get<TRecord = JsonValue>(
    shareId: string,
    signal?: AbortSignal,
  ): Promise<MoEngineShare<TRecord>> {
    const result = await this.http.requestJson<ShareEnvelope<TRecord>>(
      this.sharePath(shareId),
      { authenticated: false, signal },
    )
    return result.share
  }

  async replace<TRecord = JsonValue>(
    shareId: string,
    input: ReplaceShareRequest<TRecord>,
    signal?: AbortSignal,
  ): Promise<MoEngineShare<TRecord>> {
    const result = await this.http.requestJson<ShareEnvelope<TRecord>>(
      this.sharePath(shareId),
      { method: 'PUT', body: input, signal },
    )
    return result.share
  }

  delete(shareId: string, signal?: AbortSignal): Promise<void> {
    return this.http.requestVoid(this.sharePath(shareId), {
      method: 'DELETE', signal,
    })
  }

  downloadFile(
    shareId: string,
    fileId: string,
    options: FileDownloadOptions = {},
  ): Promise<Blob> {
    return this.http.requestBlob(
      `${this.sharePath(shareId)}/files/${encodeURIComponent(fileId)}/content`,
      { ...options, authenticated: false },
    )
  }

  downloadLegacyFile(
    shareId: string,
    legacyPath: string,
    options: FileDownloadOptions = {},
  ): Promise<Blob> {
    const query = new URLSearchParams({ legacy_path: legacyPath })
    return this.http.requestBlob(
      `${this.sharePath(shareId)}/files/content?${query}`,
      { ...options, authenticated: false },
    )
  }

  fileUrl(shareId: string, fileId: string): string {
    return this.http.url(
      `${this.sharePath(shareId)}/files/${encodeURIComponent(fileId)}/content`,
    )
  }

  private sharePath(shareId: string): string {
    return `/api/v1/apps/${encodeURIComponent(this.appId)}/shares/${encodeURIComponent(shareId)}`
  }
}
