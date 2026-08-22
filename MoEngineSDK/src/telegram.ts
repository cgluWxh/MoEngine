import { HttpClient } from './http'

export interface TelegramBotInfo {
  readonly id?: number
  readonly username: string
  readonly first_name?: string
}

export interface TelegramBindResult {
  readonly code: string
  readonly expires_in: number
  readonly username: string
  readonly bot_id?: number
}

export interface TelegramBindRequest {
  readonly botToken: string
  readonly deviceName?: string
}

export class TelegramApi {
  constructor(private readonly http: HttpClient, private readonly appId: string) {}

  async getBotInfo(token: string): Promise<TelegramBotInfo> {
    return this.http.requestJson<TelegramBotInfo>(
      `${this.path('botinfo')}?token=${encodeURIComponent(token)}`
    )
  }

  async bind(request: TelegramBindRequest): Promise<TelegramBindResult> {
    return this.http.requestJson<TelegramBindResult>(this.path('bind'), {
      method: 'POST',
      body: {
        bot_token: request.botToken,
        device_name: request.deviceName,
      },
    })
  }

  private path(action: string): string {
    return `/api/v1/apps/${encodeURIComponent(this.appId)}/telegram/${action}`
  }
}
