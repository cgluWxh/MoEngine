import { HttpClient } from './http'

export interface UserSettings {
  readonly timezone: string
}

export interface UpdateUserSettingsRequest {
  readonly timezone: string
}

export class SettingsApi {
  constructor(private readonly http: HttpClient) {}

  async get(): Promise<UserSettings> {
    const result = await this.http.requestJson<{ settings: UserSettings }>('/api/v1/user/settings')
    return result.settings
  }

  async set(request: UpdateUserSettingsRequest): Promise<UserSettings> {
    const result = await this.http.requestJson<{ settings: UserSettings }>(
      '/api/v1/user/settings',
      { method: 'PUT', body: request }
    )
    return result.settings
  }
}
