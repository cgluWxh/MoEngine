export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

// 常见错误码的中文提示；没有的显示服务器返回的原文。
const messages: Record<string, string> = {
  admin_required: '这个操作需要管理员权限',
  login_required: '请先登录',
  forbidden: '没有权限',
  cross_origin: '请求来源不被允许',
  'unknown app': '应用不存在，或者不是你的',
  'the app is disabled; enable it first': '应用已禁用，请先启用',
  'the app has no process managed by moe': '这个应用没有可以启停的进程',
}

export function loginRedirect() {
  location.href = '/login?return_to=' + encodeURIComponent(location.pathname + location.search)
}

/** 调用 JSON 接口。401 时跳到登录页。 */
export async function api<T = unknown>(
  method: string,
  path: string,
  body?: unknown,
  init?: RequestInit,
): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: 'same-origin',
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    ...init,
  })
  if (res.status === 401) {
    // Embedded Lite renews through the parent handshake, not /login.
    if (window.parent === window) loginRedirect()
    throw new ApiError(401, 'login_required', '请先登录')
  }
  if (res.status === 204) return null as T
  const data = (await res.json().catch(() => {
    // 连接中断或返回了非 JSON 页面时，不能把 {} 当成读到的数据；抛出后由查询重试并保留旧数据。
    if (res.ok && method === 'GET') throw new Error('没有收到完整的数据，请稍后重试')
    return {}
  })) as { error?: string; message?: string }
  if (!res.ok) {
    const code = data.error ?? `http_${res.status}`
    throw new ApiError(
      res.status,
      code,
      messages[code] ?? data.message ?? data.error ?? `HTTP ${res.status}`,
    )
  }
  return data as T
}

export const errorMessage = (err: unknown) => (err instanceof Error ? err.message : String(err))
