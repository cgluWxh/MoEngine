import { MoEngineError } from './error'
import type { AccessTokenSource, FetchImplementation } from './types'

export interface HttpClientOptions {
  readonly baseUrl: string
  readonly accessToken?: AccessTokenSource
  readonly fetch?: FetchImplementation
  readonly timeoutMs?: number
  readonly retries?: number
  readonly headers?: Readonly<Record<string, string>>
}

export interface JsonRequestOptions {
  readonly method?: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'
  readonly body?: unknown
  readonly authenticated?: boolean
  readonly signal?: AbortSignal
  readonly headers?: Readonly<Record<string, string>>
}

export interface BinaryRequestOptions {
  readonly authenticated?: boolean
  readonly signal?: AbortSignal
  readonly headers?: Readonly<Record<string, string>>
  readonly onProgress?: (progress: UploadProgress) => void
}

export interface UploadProgress {
  readonly loaded: number
  readonly total: number
  readonly percent: number
}

export interface XhrUploadOptions {
  readonly body: FormData
  readonly signal?: AbortSignal
  readonly onProgress?: (progress: UploadProgress) => void
  readonly headers?: Readonly<Record<string, string>>
}

interface ErrorPayload {
  readonly error?: unknown
  readonly message?: unknown
}

const DEFAULT_TIMEOUT_MS = 20_000

export class HttpClient {
  readonly baseUrl: string
  private accessToken: AccessTokenSource
  private readonly fetchImplementation: FetchImplementation
  private readonly timeoutMs: number
  private readonly retries: number
  private readonly defaultHeaders: Readonly<Record<string, string>>

  constructor(options: HttpClientOptions) {
    if (!options.baseUrl.trim()) {
      throw new TypeError('baseUrl must not be empty')
    }
    this.baseUrl = options.baseUrl.replace(/\/+$/, '')
    this.accessToken = options.accessToken ?? null
    this.fetchImplementation = options.fetch ?? globalThis.fetch
    if (typeof this.fetchImplementation !== 'function') {
      throw new TypeError('A fetch implementation is required')
    }
    this.timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS
    this.retries = options.retries ?? 0
    this.defaultHeaders = options.headers ?? {}
    if (this.timeoutMs < 1) throw new TypeError('timeoutMs must be positive')
    if (!Number.isInteger(this.retries) || this.retries < 0) {
      throw new TypeError('retries must be a non-negative integer')
    }
  }

  setAccessToken(accessToken: AccessTokenSource): void {
    this.accessToken = accessToken
  }

  url(path: string): string {
    if (/^https?:\/\//i.test(path)) return path
    return `${this.baseUrl}/${path.replace(/^\/+/, '')}`
  }

  async requestJson<T>(path: string, options: JsonRequestOptions = {}): Promise<T> {
    const url = this.url(path)
    const attempts = this.retries + 1
    let lastError: unknown

    for (let attempt = 0; attempt < attempts; attempt += 1) {
      try {
        return await this.requestOnce<T>(url, options)
      } catch (error: unknown) {
        lastError = error
        if (attempt + 1 >= attempts || !this.isRetryable(error)) throw error
        try {
          await delay(Math.min(250 * 2 ** attempt, 2_000), options.signal)
        } catch (cause: unknown) {
          throw new MoEngineError('Request was aborted', {
            kind: 'network',
            url,
            cause,
          })
        }
      }
    }

    throw lastError
  }

  async requestVoid(path: string, options: JsonRequestOptions = {}): Promise<void> {
    await this.requestJson<undefined>(path, options)
  }

  async requestBlob(path: string, options: BinaryRequestOptions = {}): Promise<Blob> {
    const url = this.url(path)
    const controller = new AbortController()
    const abortFromCaller = () => controller.abort(options.signal?.reason)
    options.signal?.addEventListener('abort', abortFromCaller, { once: true })
    if (options.signal?.aborted) abortFromCaller()
    const timeout = setTimeout(() => controller.abort(), this.timeoutMs)
    try {
      const headers = new Headers(this.defaultHeaders)
      for (const [name, value] of Object.entries(options.headers ?? {})) headers.set(name, value)
      if (options.authenticated !== false) {
        const token = await this.resolveAccessToken()
        if (token) headers.set('Authorization', `Bearer ${token}`)
      }
      const fetchImplementation = this.fetchImplementation
      const response = await fetchImplementation(url, { headers, signal: controller.signal })
      if (!response.ok) await throwResponseError(response, url)
      if (!options.onProgress || response.body === null) return await response.blob()
      const total = Number(response.headers.get('Content-Length')) || 0
      const reader = response.body.getReader()
      const chunks: Uint8Array[] = []
      let loaded = 0
      while (true) {
        const result = await reader.read()
        if (result.done) break
        chunks.push(result.value)
        loaded += result.value.byteLength
        options.onProgress({
          loaded,
          total,
          percent: total > 0 ? (loaded / total) * 100 : 0,
        })
      }
      return new Blob(chunks, {
        type: response.headers.get('Content-Type') ?? 'application/octet-stream',
      })
    } catch (error: unknown) {
      if (error instanceof MoEngineError) throw error
      throw new MoEngineError(
        controller.signal.aborted ? 'File download was aborted' : 'Unable to reach MoEngine',
        { kind: controller.signal.aborted ? 'network' : 'network', url, cause: error }
      )
    } finally {
      clearTimeout(timeout)
      options.signal?.removeEventListener('abort', abortFromCaller)
    }
  }

  async uploadForm<T>(path: string, options: XhrUploadOptions): Promise<T> {
    const url = this.url(path)
    const token = await this.resolveAccessToken()
    if (typeof XMLHttpRequest === 'undefined') {
      throw new MoEngineError('File upload requires XMLHttpRequest', {
        kind: 'network', url,
      })
    }
    return await new Promise<T>((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      xhr.open('POST', url)
      xhr.responseType = 'text'
      xhr.timeout = this.timeoutMs
      xhr.setRequestHeader('Accept', 'application/json')
      for (const [name, value] of Object.entries(this.defaultHeaders)) xhr.setRequestHeader(name, value)
      for (const [name, value] of Object.entries(options.headers ?? {})) xhr.setRequestHeader(name, value)
      if (token) xhr.setRequestHeader('Authorization', `Bearer ${token}`)
      xhr.upload.onprogress = (event) => {
        if (!event.lengthComputable) return
        options.onProgress?.({
          loaded: event.loaded,
          total: event.total,
          percent: event.total === 0 ? 0 : (event.loaded / event.total) * 100,
        })
      }
      const abort = () => xhr.abort()
      options.signal?.addEventListener('abort', abort, { once: true })
      const finish = () => options.signal?.removeEventListener('abort', abort)
      xhr.onload = () => {
        finish()
        let payload: unknown
        try {
          payload = xhr.responseText ? JSON.parse(xhr.responseText) : undefined
        } catch (cause: unknown) {
          reject(new MoEngineError('MoEngine returned invalid JSON', {
            kind: 'invalid_response', url, status: xhr.status, details: xhr.responseText, cause,
          }))
          return
        }
        if (xhr.status < 200 || xhr.status >= 300) {
          const errorPayload = isObject(payload) ? payload as ErrorPayload : {}
          reject(new MoEngineError(
            typeof errorPayload.message === 'string' ? errorPayload.message : `MoEngine request failed with HTTP ${xhr.status}`,
            {
              kind: 'http', url, status: xhr.status,
              code: typeof errorPayload.error === 'string' ? errorPayload.error : undefined,
              details: payload,
            }
          ))
          return
        }
        resolve(payload as T)
      }
      xhr.onerror = () => { finish(); reject(new MoEngineError('Unable to reach MoEngine', { kind: 'network', url })) }
      xhr.ontimeout = () => { finish(); reject(new MoEngineError('Request timed out', { kind: 'timeout', url })) }
      xhr.onabort = () => { finish(); reject(new MoEngineError('Request was aborted', { kind: 'network', url })) }
      xhr.send(options.body)
    })
  }

  private async requestOnce<T>(url: string, options: JsonRequestOptions): Promise<T> {
    const controller = new AbortController()
    const abortFromCaller = () => controller.abort(options.signal?.reason)
    options.signal?.addEventListener('abort', abortFromCaller, { once: true })
    if (options.signal?.aborted) abortFromCaller()
    const timeout = setTimeout(() => controller.abort(), this.timeoutMs)

    try {
      const headers = new Headers(this.defaultHeaders)
      for (const [name, value] of Object.entries(options.headers ?? {})) {
        headers.set(name, value)
      }
      headers.set('Accept', 'application/json')
      let body: string | undefined
      if (options.body !== undefined) {
        headers.set('Content-Type', 'application/json')
        body = JSON.stringify(options.body)
      }
      if (options.authenticated !== false) {
        const token = await this.resolveAccessToken()
        if (token) headers.set('Authorization', `Bearer ${token}`)
      }

      // Browser-native fetch must not receive HttpClient as its `this` value.
      // Calling a stored function through `this.fetchImplementation(...)`
      // causes "Illegal invocation" in browsers even though Node accepts it.
      const fetchImplementation = this.fetchImplementation
      const response = await fetchImplementation(url, {
        method: options.method ?? 'GET',
        headers,
        body,
        signal: controller.signal,
      })
      const payload = await decodeResponse(response, url)
      if (!response.ok) {
        const errorPayload = isObject(payload) ? (payload as ErrorPayload) : {}
        const code = typeof errorPayload.error === 'string' ? errorPayload.error : undefined
        const message =
          typeof errorPayload.message === 'string'
            ? errorPayload.message
            : `MoEngine request failed with HTTP ${response.status}`
        throw new MoEngineError(message, {
          kind: 'http',
          url,
          status: response.status,
          code,
          details: payload,
        })
      }
      return payload as T
    } catch (error: unknown) {
      if (error instanceof MoEngineError) throw error
      if (controller.signal.aborted) {
        const callerAborted = options.signal?.aborted === true
        throw new MoEngineError(callerAborted ? 'Request was aborted' : 'Request timed out', {
          kind: callerAborted ? 'network' : 'timeout',
          url,
          cause: error,
        })
      }
      throw new MoEngineError('Unable to reach MoEngine', {
        kind: 'network',
        url,
        cause: error,
      })
    } finally {
      clearTimeout(timeout)
      options.signal?.removeEventListener('abort', abortFromCaller)
    }
  }

  private async resolveAccessToken(): Promise<string | null> {
    const token =
      typeof this.accessToken === 'function'
        ? await this.accessToken()
        : this.accessToken
    return token?.trim() || null
  }

  private isRetryable(error: unknown): boolean {
    if (!(error instanceof MoEngineError)) return false
    if (error.kind === 'network' || error.kind === 'timeout') return true
    return (
      error.kind === 'http' &&
      error.status !== undefined &&
      (error.status === 408 || error.status === 429 || error.status >= 500)
    )
  }
}

async function decodeResponse(response: Response, url: string): Promise<unknown> {
  if (response.status === 204) return undefined
  const text = await response.text()
  if (!text) return undefined
  try {
    return JSON.parse(text) as unknown
  } catch (cause: unknown) {
    throw new MoEngineError('MoEngine returned invalid JSON', {
      kind: 'invalid_response',
      url,
      status: response.status,
      details: text,
      cause,
    })
  }
}

async function throwResponseError(response: Response, url: string): Promise<never> {
  const payload = await decodeResponse(response, url)
  const errorPayload = isObject(payload) ? payload as ErrorPayload : {}
  throw new MoEngineError(
    typeof errorPayload.message === 'string'
      ? errorPayload.message
      : `MoEngine request failed with HTTP ${response.status}`,
    {
      kind: 'http', url, status: response.status,
      code: typeof errorPayload.error === 'string' ? errorPayload.error : undefined,
      details: payload,
    }
  )
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function delay(milliseconds: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(resolve, milliseconds)
    signal?.addEventListener(
      'abort',
      () => {
        clearTimeout(timer)
        reject(signal.reason)
      },
      { once: true }
    )
  })
}
