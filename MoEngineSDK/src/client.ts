import { ActionsApi } from './actions'
import { AuthApi } from './auth'
import { HttpClient } from './http'
import { FilesApi } from './files'
import { IlinkApi } from './ilink'
import { JobsApi } from './jobs'
import { KvStore } from './kv'
import type { OpenKvOptions } from './kv'
import { NotificationsApi } from './notifications'
import { RecordsApi } from './records'
import { RealtimeApi } from './realtime'
import { SettingsApi } from './settings'
import { SpacesApi } from './spaces'
import type { MoEngineSpace } from './spaces'
import { SyncManager } from './sync'
import type { SyncAdapter, SyncManagerOptions } from './sync'
import { TelegramApi } from './telegram'
import type { AccessTokenSource, FetchImplementation, JsonValue } from './types'

export interface MoEngineClientOptions {
  readonly baseUrl: string
  readonly appId: string
  readonly accessToken?: AccessTokenSource
  readonly fetch?: FetchImplementation
  readonly timeoutMs?: number
  readonly retries?: number
  readonly headers?: Readonly<Record<string, string>>
}

export type CreateSyncOptions<TValue = JsonValue> = Omit<
  SyncManagerOptions<TValue>,
  'records' | 'adapter'
>

export class MoEngineClient {
  readonly appId: string
  readonly baseUrl: string
  readonly auth: AuthApi
  readonly records: RecordsApi
  readonly realtime: RealtimeApi
  readonly spaces: SpacesApi
  readonly actions: ActionsApi
  readonly files: FilesApi
  readonly notifications: NotificationsApi
  readonly jobs: JobsApi
  readonly settings: SettingsApi
  readonly ilink: IlinkApi
  readonly telegram: TelegramApi
  private readonly http: HttpClient

  constructor(options: MoEngineClientOptions) {
    if (!options.appId.trim()) throw new TypeError('appId must not be empty')
    this.appId = options.appId
    this.http = new HttpClient(options)
    this.baseUrl = this.http.baseUrl
    this.auth = new AuthApi(this.http, this.appId)
    this.records = new RecordsApi(this.http, this.appId)
    this.realtime = new RealtimeApi(this.baseUrl, this.appId, options.accessToken)
    this.spaces = new SpacesApi(this.http, this.appId)
    this.actions = new ActionsApi(this.http, this.appId)
    this.files = new FilesApi(this.http, this.appId)
    this.notifications = new NotificationsApi(this.http, this.appId)
    this.jobs = new JobsApi(this.http, this.appId)
    this.settings = new SettingsApi(this.http)
    this.ilink = new IlinkApi(this.http, this.appId)
    this.telegram = new TelegramApi(this.http, this.appId)
  }

  setAccessToken(accessToken: AccessTokenSource): void {
    this.http.setAccessToken(accessToken)
    this.realtime.setAccessToken(accessToken)
  }

  createSync<TValue = JsonValue>(
    adapter: SyncAdapter<TValue>,
    options: CreateSyncOptions<TValue> = {}
  ): SyncManager<TValue> {
    return new SyncManager<TValue>({
      ...options,
      records: this.records,
      adapter,
    })
  }

  async openKv<TValue = JsonValue>(
    options: OpenKvOptions = {}
  ): Promise<KvStore<TValue>> {
    let space: MoEngineSpace | undefined = options.space
    if (space === undefined && options.spaceId !== undefined) {
      space = await this.spaces.get(options.spaceId, options.signal)
    }
    const store = new KvStore<TValue>(this.records, { ...options, space })
    await store.open({ signal: options.signal })
    return store
  }

  createPaste(signal?: AbortSignal): Promise<MoEngineSpace> {
    return this.spaces.createPaste(signal)
  }
}

export function createMoEngineClient(options: MoEngineClientOptions): MoEngineClient {
  return new MoEngineClient(options)
}
