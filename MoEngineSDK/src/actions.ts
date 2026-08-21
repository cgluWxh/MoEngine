import { HttpClient } from './http'

export interface ActionOptions {
  readonly spaceId?: string
  readonly signal?: AbortSignal
}

export class ActionsApi {
  constructor(
    private readonly http: HttpClient,
    private readonly appId: string
  ) {}

  call<TResponse = unknown, TPayload extends object = Record<string, never>>(
    actionName: string,
    payload: TPayload,
    options: ActionOptions = {}
  ): Promise<TResponse> {
    if (!actionName) throw new TypeError('actionName must not be empty')
    const encodedName = actionName.split('/').map(encodeURIComponent).join('/')
    const query = new URLSearchParams()
    if (options.spaceId) query.set('space_id', options.spaceId)
    const queryString = query.toString()
    const suffix = queryString ? `?${queryString}` : ''
    return this.http.requestJson<TResponse>(
      `/api/v1/apps/${encodeURIComponent(this.appId)}/actions/${encodedName}${suffix}`,
      {
        method: 'POST',
        body: payload,
        signal: options.signal,
      }
    )
  }
}
