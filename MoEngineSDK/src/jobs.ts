import { HttpClient } from './http'
import type { JsonValue } from './types'

export type JobSchedule = { readonly type: 'once'; readonly runAt: number } | { readonly type: 'interval'; readonly seconds: number; readonly startAt?: number } | { readonly type: 'cron'; readonly expression: string; readonly timezone?: string }
export interface MoEngineJob { readonly id: string; readonly app_id: string; readonly handler_name: string; readonly owner_user_id: number; readonly schedule_type: JobSchedule['type']; readonly schedule: Readonly<Record<string, JsonValue>>; readonly payload: Readonly<Record<string, JsonValue>>; readonly next_run_at: number | null; readonly enabled: boolean; readonly running_since: number | null; readonly last_run_at: number | null; readonly last_result: JsonValue | null; readonly created_at: number; readonly updated_at: number }
export interface CreateJobRequest { readonly handlerName: string; readonly schedule: JobSchedule; readonly payload?: Readonly<Record<string, JsonValue>>; readonly enabled?: boolean }

export class JobsApi {
  constructor(private readonly http: HttpClient, private readonly appId: string) {}
  async list(): Promise<readonly MoEngineJob[]> { const result = await this.http.requestJson<{ jobs: readonly MoEngineJob[] }>(this.basePath()); return result.jobs }
  async create(request: CreateJobRequest): Promise<MoEngineJob> { const result = await this.http.requestJson<{ job: MoEngineJob }>(this.basePath(), { method: 'POST', body: this.serialize(request) }); return result.job }
  scheduleNotification(notification: { readonly title?: string; readonly body: string; readonly data?: Readonly<Record<string, JsonValue>> }, schedule: JobSchedule): Promise<MoEngineJob> { return this.create({ handlerName: 'notification.send', schedule, payload: notification }) }
  async update(jobId: string, update: { readonly schedule?: JobSchedule; readonly payload?: Readonly<Record<string, JsonValue>>; readonly enabled?: boolean }): Promise<MoEngineJob> { const body: Record<string, unknown> = { payload: update.payload, enabled: update.enabled }; if (update.schedule) Object.assign(body, this.scheduleBody(update.schedule)); const result = await this.http.requestJson<{ job: MoEngineJob }>(`${this.basePath()}/${encodeURIComponent(jobId)}`, { method: 'PATCH', body }); return result.job }
  delete(jobId: string): Promise<void> { return this.http.requestVoid(`${this.basePath()}/${encodeURIComponent(jobId)}`, { method: 'DELETE' }) }
  private serialize(request: CreateJobRequest): Record<string, unknown> { return { handler_name: request.handlerName, ...this.scheduleBody(request.schedule), payload: request.payload ?? {}, enabled: request.enabled } }
  private scheduleBody(value: JobSchedule): Record<string, unknown> { const schedule = value.type === 'once' ? { run_at: value.runAt } : value.type === 'interval' ? { seconds: value.seconds, start_at: value.startAt } : { expression: value.expression, timezone: value.timezone ?? 'UTC' }; return { schedule_type: value.type, schedule } }
  private basePath(): string { return `/api/v1/apps/${encodeURIComponent(this.appId)}/jobs` }
}
