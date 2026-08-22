export type MoEngineErrorKind =
  | 'http'
  | 'network'
  | 'timeout'
  | 'invalid_response'
  | 'invalid_usage'

export interface MoEngineErrorOptions {
  readonly kind: MoEngineErrorKind
  readonly url: string
  readonly status?: number
  readonly code?: string
  readonly details?: unknown
  readonly cause?: unknown
}

export class MoEngineError extends Error {
  readonly kind: MoEngineErrorKind
  readonly url: string
  readonly status?: number
  readonly code?: string
  readonly details?: unknown

  constructor(message: string, options: MoEngineErrorOptions) {
    super(message)
    this.name = 'MoEngineError'
    this.kind = options.kind
    this.url = options.url
    this.status = options.status
    this.code = options.code
    this.details = options.details
    if (options.cause !== undefined) {
      Object.defineProperty(this, 'cause', {
        configurable: true,
        value: options.cause,
      })
    }
  }
}
