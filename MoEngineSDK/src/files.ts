import { HttpClient } from './http'
import type { UploadProgress } from './http'
import type { JsonValue } from './types'

export interface MoEngineFile {
  readonly id: string
  readonly app_id: string
  readonly owner_user_id: number
  readonly uploaded_by_user_id: number | null
  readonly space_id: string
  readonly legacy_path: string | null
  readonly original_name: string
  readonly extension: string
  readonly mime_type: string
  readonly size_bytes: number
  readonly hash_algorithm: string
  readonly content_hash: string
  readonly width: number | null
  readonly height: number | null
  readonly created_at: number
  readonly modified_at: number | null
  readonly source_created_at: number | null
  readonly source_modified_at: number | null
  readonly metadata: Readonly<Record<string, JsonValue>>
  readonly status: number
}

export interface FileUploadOptions {
  readonly name?: string
  readonly spaceId?: string
  readonly metadata?: Readonly<Record<string, JsonValue>>
  readonly signal?: AbortSignal
  readonly onProgress?: (progress: UploadProgress) => void
}

export interface FileListOptions {
  readonly spaceId?: string
  readonly cursor?: string
  readonly limit?: number
  readonly mimePrefix?: string
  readonly signal?: AbortSignal
}

export interface FileListResult {
  readonly files: readonly MoEngineFile[]
  readonly next_cursor: string | null
  readonly has_more: boolean
}

export interface FileDownloadOptions {
  readonly signal?: AbortSignal
  readonly onProgress?: (progress: UploadProgress) => void
}

export interface CapabilityFileDownloadOptions extends FileDownloadOptions {
  readonly accessKey: string
}

interface FileEnvelope { readonly file: MoEngineFile }

export class FilesApi {
  constructor(private readonly http: HttpClient, private readonly appId: string) {}

  async upload(file: Blob, options: FileUploadOptions = {}): Promise<MoEngineFile> {
    const body = new FormData()
    body.append('file', file, options.name ?? (file instanceof File ? file.name : 'file'))
    if (options.spaceId) body.append('space_id', options.spaceId)
    if (options.metadata) body.append('metadata', JSON.stringify(options.metadata))
    const result = await this.http.uploadForm<FileEnvelope>(this.basePath(), {
      body, signal: options.signal, onProgress: options.onProgress,
    })
    return result.file
  }

  async list(options: FileListOptions = {}): Promise<FileListResult> {
    const query = new URLSearchParams()
    if (options.spaceId) query.set('space_id', options.spaceId)
    if (options.cursor) query.set('cursor', options.cursor)
    if (options.limit !== undefined) query.set('limit', String(options.limit))
    if (options.mimePrefix) query.set('mime_prefix', options.mimePrefix)
    return await this.http.requestJson<FileListResult>(`${this.basePath()}?${query}`, { signal: options.signal })
  }

  async get(fileId: string, signal?: AbortSignal): Promise<MoEngineFile> {
    const result = await this.http.requestJson<FileEnvelope>(`${this.basePath()}/${encodeURIComponent(fileId)}`, { signal })
    return result.file
  }

  async resolveLegacyPath(path: string, signal?: AbortSignal): Promise<MoEngineFile> {
    const query = new URLSearchParams({ legacy_path: path })
    const result = await this.http.requestJson<FileEnvelope>(`${this.basePath()}/resolve?${query}`, { signal })
    return result.file
  }

  downloadBlob(fileId: string, options: FileDownloadOptions = {}): Promise<Blob> {
    return this.http.requestBlob(
      `${this.basePath()}/${encodeURIComponent(fileId)}/content`,
      options,
    )
  }

  downloadWithAccessKey(fileId: string, options: CapabilityFileDownloadOptions): Promise<Blob> {
    const query = new URLSearchParams({ access_key: options.accessKey })
    return this.http.requestBlob(
      `${this.basePath()}/${encodeURIComponent(fileId)}/content?${query}`,
      { ...options, authenticated: false },
    )
  }

  downloadLegacyWithAccessKey(legacyPath: string, options: CapabilityFileDownloadOptions): Promise<Blob> {
    const query = new URLSearchParams({ access_key: options.accessKey, legacy_path: legacyPath })
    return this.http.requestBlob(`${this.basePath()}/content?${query}`, {
      ...options, authenticated: false,
    })
  }

  delete(fileId: string, signal?: AbortSignal): Promise<void> {
    return this.http.requestVoid(`${this.basePath()}/${encodeURIComponent(fileId)}`, { method: 'DELETE', signal })
  }

  private basePath(): string {
    return `/api/v1/apps/${encodeURIComponent(this.appId)}/files`
  }
}
