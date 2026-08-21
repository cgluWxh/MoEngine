import { HttpClient } from './http'
import type { AuthGrant, UserIdentity } from './types'

export interface LoginRequest {
  readonly username: string
  readonly password: string
  readonly deviceName?: string
}

export interface ExchangeCodeRequest {
  readonly code: string
  readonly callbackUrl: string
  readonly deviceName?: string
}

export interface AuthGrantValidationOptions {
  readonly appId?: string
  readonly bootstrapVersion?: number
  readonly now?: number
  readonly requireUnexpired?: boolean
}

export class AuthApi {
  constructor(
    private readonly http: HttpClient,
    private readonly appId: string
  ) {}

  login<TConfig = Readonly<Record<string, unknown>>>(
    request: LoginRequest
  ): Promise<AuthGrant<TConfig>> {
    return this.http.requestJson<AuthGrant<TConfig>>('/api/v1/auth/login', {
      method: 'POST',
      authenticated: false,
      body: {
        app_id: this.appId,
        username: request.username,
        password: request.password,
        device_name: request.deviceName,
      },
    })
  }

  exchangeCode<TConfig = Readonly<Record<string, unknown>>>(
    request: ExchangeCodeRequest
  ): Promise<AuthGrant<TConfig>> {
    return this.http.requestJson<AuthGrant<TConfig>>('/api/v1/auth/exchange', {
      method: 'POST',
      authenticated: false,
      body: {
        app_id: this.appId,
        callback_url: request.callbackUrl,
        code: request.code,
        device_name: request.deviceName,
      },
    })
  }

  exchange<TConfig = Readonly<Record<string, unknown>>>(
    request: ExchangeCodeRequest
  ): Promise<AuthGrant<TConfig>> {
    return this.exchangeCode<TConfig>(request)
  }

  buildSsoLoginUrl(callbackUrl: string, state: string): string {
    const url = new URL(this.http.url('/auth/sso'))
    url.searchParams.set('app_id', this.appId)
    url.searchParams.set('callback_url', callbackUrl)
    url.searchParams.set('state', state)
    return url.toString()
  }

  async me(): Promise<UserIdentity> {
    const response = await this.http.requestJson<{ readonly user: UserIdentity }>(
      '/api/v1/auth/me'
    )
    return response.user
  }

  logout(): Promise<void> {
    return this.http.requestVoid('/api/v1/auth/logout', { method: 'POST' })
  }
}

export function isAuthGrant<TConfig = Readonly<Record<string, unknown>>>(
  value: unknown,
  options: AuthGrantValidationOptions = {}
): value is AuthGrant<TConfig> {
  if (!isObject(value)) return false
  if (typeof value.access_token !== 'string' || !value.access_token) return false
  if (value.token_type !== 'Bearer') return false
  if (!Number.isFinite(value.expires_at)) return false
  const now = options.now ?? Date.now() / 1_000
  if (options.requireUnexpired !== false && Number(value.expires_at) <= now) return false

  const bootstrap = value.bootstrap
  if (!isObject(bootstrap) || !Number.isInteger(bootstrap.version)) return false
  if (
    options.bootstrapVersion !== undefined &&
    bootstrap.version !== options.bootstrapVersion
  ) {
    return false
  }
  if (!Number.isFinite(bootstrap.generated_at)) return false
  if (!isObject(bootstrap.engine)) return false
  if (
    typeof bootstrap.engine.api_base_url !== 'string' ||
    !bootstrap.engine.api_base_url ||
    typeof bootstrap.engine.sso_login_url !== 'string' ||
    !bootstrap.engine.sso_login_url
  ) {
    return false
  }
  if (!isObject(bootstrap.user)) return false
  if (!Number.isSafeInteger(bootstrap.user.id) || Number(bootstrap.user.id) <= 0) return false
  if (typeof bootstrap.user.username !== 'string' || !bootstrap.user.username) return false
  if (!isObject(bootstrap.app) || typeof bootstrap.app.id !== 'string') return false
  if (options.appId !== undefined && bootstrap.app.id !== options.appId) return false
  return isObject(bootstrap.app.client_config)
}

export function parseAuthGrant<TConfig = Readonly<Record<string, unknown>>>(
  value: unknown,
  options: AuthGrantValidationOptions = {}
): AuthGrant<TConfig> {
  if (!isAuthGrant<TConfig>(value, options)) {
    throw new TypeError('Invalid or expired MoEngine auth grant')
  }
  return value
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}
