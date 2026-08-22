import { HttpClient } from './http'

export type IlinkQrStatus = 'wait' | 'scaned' | 'confirmed' | 'expired'

export interface IlinkQrCode {
  readonly qrcode: string
  readonly qrcode_img_content: string
  readonly base_url: string
}

export interface IlinkQrStatusResponse {
  readonly status: IlinkQrStatus
  readonly bot_token?: string
  readonly ilink_bot_id?: string
  readonly ilink_user_id?: string
  readonly base_url?: string
}

export interface IlinkBindRequest {
  readonly botToken: string
  readonly ilinkBotId: string
  readonly ilinkUserId: string
  readonly baseUrl: string
  readonly deviceName?: string
}

export class IlinkApi {
  constructor(private readonly http: HttpClient, private readonly appId: string) {}

  async getQr(): Promise<IlinkQrCode> {
    return this.http.requestJson<IlinkQrCode>(this.path('qr'))
  }

  async pollQr(qrcode: string): Promise<IlinkQrStatusResponse> {
    return this.http.requestJson<IlinkQrStatusResponse>(
      `${this.path('qr')}/${encodeURIComponent(qrcode)}/status`
    )
  }

  async bind(request: IlinkBindRequest): Promise<unknown> {
    return this.http.requestJson(`${this.path('bind')}`, {
      method: 'POST',
      body: {
        bot_token: request.botToken,
        ilink_bot_id: request.ilinkBotId,
        ilink_user_id: request.ilinkUserId,
        base_url: request.baseUrl,
        device_name: request.deviceName,
      },
    })
  }

  private path(action: string): string {
    return `/api/v1/apps/${encodeURIComponent(this.appId)}/ilink/${action}`
  }
}
