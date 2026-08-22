import type { FetchImplementation } from './types'

/**
 * Userscript (Tampermonkey / Greasemonkey) transport.
 *
 * `GM.xmlHttpRequest` runs outside the page's CORS and mixed-content
 * restrictions, so it can reach an http:// engine from an https:// page.
 * `createGmFetch()` adapts it into a standard `fetch`-compatible function
 * that can be passed to `createMoEngineClient({ fetch })`.
 */

export interface GmRequestDetails {
  readonly method?: string
  readonly url: string
  readonly headers?: Record<string, string>
  readonly data?: string | Blob | FormData | ArrayBuffer
  readonly timeout?: number
  readonly responseType?: string
  readonly onload?: (response: GmResponse) => void
  readonly onerror?: (error: unknown) => void
  readonly ontimeout?: () => void
  readonly onabort?: () => void
}

export interface GmResponse {
  readonly responseHeaders?: string
  readonly responseText?: string
  readonly response?: unknown
  readonly status?: number
  readonly statusText?: string
  readonly finalUrl?: string
}

export interface GmXhrHandle {
  abort(): void
}

export type GmXmlHttpRequest = (details: GmRequestDetails) => GmXhrHandle

export function createGmFetch(gmxhr: GmXmlHttpRequest): FetchImplementation {
  return (input, init) =>
    new Promise<Response>((resolve, reject) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      const signal = init?.signal
      let handle: GmXhrHandle | null = null

      const onAbort = () => handle?.abort()
      if (signal) {
        if (signal.aborted) {
          onAbort()
        } else {
          signal.addEventListener('abort', onAbort, { once: true })
        }
      }

      const cleanup = () => {
        signal?.removeEventListener('abort', onAbort)
      }

      handle = gmxhr({
        method: init?.method ?? 'GET',
        url,
        headers: headersToRecord(init?.headers),
        data: init?.body as string | Blob | FormData | ArrayBuffer | undefined,
        onload: (res) => {
          cleanup()
          resolve(toResponse(res))
        },
        onerror: () => {
          cleanup()
          reject(new TypeError('Failed to fetch'))
        },
        ontimeout: () => {
          cleanup()
          reject(new TypeError('The operation timed out'))
        },
        onabort: () => {
          cleanup()
          reject(new DOMException('The operation was aborted.', 'AbortError'))
        },
      })
    })
}

function toResponse(res: GmResponse): Response {
  const status = res.status ?? 0
  const ok = status >= 200 && status < 300
  const headers = parseHeaders(res.responseHeaders)
  const raw = res.response
  const bodyText =
    res.responseText ??
    (typeof raw === 'string'
      ? raw
      : raw instanceof Blob
        ? ''
        : String(raw ?? ''))

  return {
    ok,
    status,
    statusText: res.statusText ?? '',
    headers,
    body: null,
    type: 'basic' as const,
    url: res.finalUrl ?? '',
    redirected: false,
    text: async () => bodyText,
    json: async () => (bodyText ? JSON.parse(bodyText) : undefined),
    blob: async () =>
      raw instanceof Blob
        ? raw
        : new Blob([bodyText], {
            type: headers.get('content-type') ?? 'application/octet-stream',
          }),
    arrayBuffer: async () => new TextEncoder().encode(bodyText).buffer,
    formData: async () => {
      throw new TypeError('formData is not supported by the GM transport')
    },
    clone: () => {
      throw new TypeError('clone is not supported by the GM transport')
    },
  } as unknown as Response
}

function headersToRecord(headers: HeadersInit | undefined): Record<string, string> {
  const out: Record<string, string> = {}
  if (!headers) return out
  if (typeof Headers !== 'undefined' && headers instanceof Headers) {
    headers.forEach((value, key) => {
      out[key] = value
    })
  } else if (Array.isArray(headers)) {
    for (const [name, value] of headers) out[name] = String(value)
  } else {
    for (const [name, value] of Object.entries(headers)) out[name] = String(value)
  }
  return out
}

function parseHeaders(responseHeaders?: string): Pick<Headers, 'get' | 'has'> {
  const map = new Map<string, string>()
  if (responseHeaders) {
    for (const line of responseHeaders.split(/\r?\n/)) {
      const index = line.indexOf(':')
      if (index === -1) continue
      const name = line.slice(0, index).trim().toLowerCase()
      const value = line.slice(index + 1).trim()
      if (name) map.set(name, value)
    }
  }
  return {
    get(name) {
      return map.get(String(name).toLowerCase()) ?? null
    },
    has(name) {
      return map.has(String(name).toLowerCase())
    },
  }
}
