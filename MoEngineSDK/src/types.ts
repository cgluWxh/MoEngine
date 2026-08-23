export type JsonPrimitive = string | number | boolean | null

export type JsonValue =
  | JsonPrimitive
  | { readonly [key: string]: JsonValue }
  | readonly JsonValue[]

export type Awaitable<T> = T | Promise<T>

export type AccessTokenSource =
  | string
  | null
  | (() => Awaitable<string | null>)

export type FetchImplementation = typeof globalThis.fetch

export interface UserIdentity {
  readonly id: number
  readonly username: string
  readonly is_admin?: boolean
}

export interface EngineBootstrap {
  readonly api_base_url: string
  readonly sso_login_url: string
}

export interface AppBootstrap<TConfig = Readonly<Record<string, unknown>>> {
  readonly id: string
  readonly display_name: string
  readonly client_config: TConfig
}

export interface Bootstrap<TConfig = Readonly<Record<string, unknown>>> {
  readonly version: number
  readonly generated_at: number
  readonly engine: EngineBootstrap
  readonly user: UserIdentity
  readonly app: AppBootstrap<TConfig>
}

export interface AuthGrant<TConfig = Readonly<Record<string, unknown>>> {
  readonly access_token: string
  readonly token_type: 'Bearer'
  readonly expires_at: number
  readonly bootstrap: Bootstrap<TConfig>
}
