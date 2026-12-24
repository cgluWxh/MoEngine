// MoEngine 浏览器客户端 v1：登录状态、KV、Files、跨域 SSO。
// 同一份源码以两种形式提供：/_moe/client.mjs（ES 模块）和 /_moe/client.js（脚本，全局变量 Moe）。
// 接口只增不改。
// client.go appends the global or ESM export referencing Moe at embed time.
// eslint-disable-next-line no-unused-vars
const Moe = (() => {
  'use strict'

  class MoeError extends Error {
    constructor(status, code, message, body) {
      super(message || code || `HTTP ${status}`)
      this.name = 'MoeError'
      this.status = status
      this.code = code
      this.body = body
    }
  }

  // A picture for the composer: a Blob, or what canvas.toDataURL() returns.
  function picture(value) {
    const data =
      typeof value === 'string' && /^data:(image\/[a-z]+);base64,([a-z\d+/=]+)$/i.exec(value)
    if (data) {
      try {
        value = new Blob([Uint8Array.from(atob(data[2]), (c) => c.charCodeAt(0))], {
          type: data[1],
        })
      } catch {
        /* Reported below. */
      }
    }
    if (!(value instanceof Blob) || !/^image\/(png|jpeg|gif|webp)$/.test(value.type))
      throw new MoeError(
        400,
        'invalid_request',
        '图片须为 PNG、JPEG、GIF 或 WebP 的 Blob 或 data URL',
      )
    if (!value.size || value.size > 12582912)
      throw new MoeError(400, 'invalid_request', '图片为空或超过 12 MiB')
    return value
  }

  const sameOrigin = (url) =>
    typeof location !== 'undefined' && new URL(url, location.href).origin === location.origin

  // One cookie-authenticated stream per app page, including multiple clients.
  const listeners = new Set()
  let stream
  function deliver(listener, event) {
    try {
      Promise.resolve(listener(event)).catch(console.error)
    } catch (err) {
      console.error(err)
    }
  }
  function dispatch(event) {
    for (const listener of [...listeners]) deliver(listener, event)
  }
  function visible() {
    if (!document.hidden) dispatch({ type: 'sync' })
  }
  function subscribe(listener) {
    if (!stream) {
      stream = new EventSource('/_moe/v1/events')
      stream.onmessage = ({ data }) => dispatch(JSON.parse(data))
      document.addEventListener('visibilitychange', visible)
    } else if (stream.readyState === EventSource.OPEN) {
      queueMicrotask(() => {
        if (listeners.has(listener)) deliver(listener, { type: 'sync' })
      })
    }
    listeners.add(listener)
    return () => {
      if (!listeners.delete(listener) || listeners.size) return
      stream.close()
      stream = undefined
      document.removeEventListener('visibilitychange', visible)
    }
  }

  /**
   * createClient(options)
   *
   * 同源页面（App 自己的前端）：createClient()，用 App 域名的登录 cookie，什么都不用配。
   *
   * 跨域（用户脚本、别的网站、原生壳）：
   *   createClient({ baseUrl: 'https://notes.831.moe', sso: { platformOrigin: 'https://app.831.moe', appId: 'notes' } })
   *   登录时弹窗走 SSO，token 存在 localStorage（sso.storage 可换成 { get, set, remove }，例如 GM_getValue）。
   *
   * 其他选项：
   * - token：直接给 token（字符串或函数），自己管理存储时使用。
   * - fetch：自定义请求函数，例如 Moe.gmFetch(GM_xmlhttpRequest)。
   */
  function createClient(options = {}) {
    const baseUrl = String(
      options.baseUrl || (typeof location !== 'undefined' ? location.origin : ''),
    ).replace(/\/+$/, '')
    if (!baseUrl) throw new Error('baseUrl is required outside the browser')
    const doFetch = options.fetch || ((...args) => fetch(...args))
    const sso = options.sso ? { deviceName: 'browser', ...options.sso } : null
    const store = sso ? sso.storage || localStorage : null
    const storeKey = sso ? `moe_token:${sso.appId}` : ''
    const storeGet = () =>
      store ? (store.get ? store.get(storeKey) : store.getItem(storeKey)) : null
    const storeSet = (v) => (store.set ? store.set(storeKey, v) : store.setItem(storeKey, v))
    const storeRemove = () =>
      store && (store.remove ? store.remove(storeKey) : store.removeItem(storeKey))
    const tokenOf = () =>
      (typeof options.token === 'function' ? options.token() : options.token) || storeGet() || null
    // 使用 token（而不是同源 cookie）的客户端。
    const tokenMode = Boolean(sso || options.token || !sameOrigin(baseUrl))

    async function request(method, path, { body, headers = {}, raw = false } = {}) {
      const h = { ...headers }
      const token = tokenOf()
      if (token) h.Authorization = `Bearer ${token}`
      if (
        body !== undefined &&
        !(body instanceof Blob) &&
        !(body instanceof FormData) &&
        !h['Content-Type']
      ) {
        h['Content-Type'] = 'application/json'
        body = JSON.stringify(body)
      }
      const res = await doFetch(baseUrl + path, {
        method,
        headers: h,
        body,
        credentials: sameOrigin(baseUrl) ? 'same-origin' : 'omit',
      })
      if (res.status === 401 && token && sso) storeRemove() // token 已失效，下次 ensureLogin 重新登录
      if (raw && res.ok) return res
      if (res.status === 204) return null
      const text = await res.text()
      let data = null
      try {
        data = text ? JSON.parse(text) : null
      } catch {
        data = text
      }
      if (!res.ok) throw new MoeError(res.status, data && data.error, data && data.message, data)
      return data
    }

    const enc = (key) => String(key).split('/').map(encodeURIComponent).join('/')
    const qs = (params) => {
      const s = new URLSearchParams()
      for (const [k, v] of Object.entries(params))
        if (v !== undefined && v !== null && v !== '') s.set(k, String(v))
      const text = s.toString()
      return text ? `?${text}` : ''
    }

    function watch(match, callback) {
      if (tokenMode) throw new Error('subscriptions require same-origin cookie authentication')
      if (typeof callback !== 'function') throw new TypeError('expected a change callback')
      return subscribe((event) => {
        if (event.type === 'sync' || match(event)) return callback(event)
      })
    }

    function kv(scope = 'user') {
      if (scope !== 'user' && scope !== 'app') throw new Error('scope must be user or app')
      const base = `/_moe/v1/kv/${scope}`
      return {
        /** 返回值；不存在时返回 undefined。 */
        async get(key) {
          const entry = await this.getEntry(key)
          return entry ? entry.value : undefined
        },
        /** 返回 { key, value, version, updated_at }；不存在时返回 null。 */
        async getEntry(key) {
          try {
            return await request('GET', `${base}/${enc(key)}`)
          } catch (e) {
            if (e.status === 404) return null
            throw e
          }
        },
        /**
         * 写入任意 JSON 值，返回 { key, version, updated_at }。
         * ifVersion：只在当前版本相同时写入；onlyIfAbsent：只在不存在时写入。不满足时抛出 status 412。
         */
        set(key, value, { ifVersion, onlyIfAbsent } = {}) {
          const headers = { 'Content-Type': 'application/json' }
          if (ifVersion) headers['If-Match'] = String(ifVersion)
          if (onlyIfAbsent) headers['If-None-Match'] = '*'
          return request('PUT', `${base}/${enc(key)}`, {
            body: JSON.stringify(value === undefined ? null : value),
            headers,
          })
        },
        delete(key, { ifVersion } = {}) {
          return request('DELETE', `${base}/${enc(key)}`, {
            headers: ifVersion ? { 'If-Match': String(ifVersion) } : {},
          })
        },
        /** 一页：{ items: [{key, version, updated_at, value?}], next_cursor }。 */
        list({ prefix, cursor, limit, values, updatedAfter } = {}) {
          return request(
            'GET',
            base +
              qs({
                prefix,
                cursor,
                limit,
                updated_after: updatedAfter,
                values: values ? 1 : undefined,
              }),
          )
        },
        subscribe(callback, { key, prefix = '' } = {}) {
          return watch(
            (e) =>
              e.type === 'kv' &&
              e.scope === scope &&
              (key === undefined || key === e.key) &&
              e.key.startsWith(prefix),
            callback,
          )
        },
        /** 自动翻页，返回全部条目（默认带值）。 */
        async all({ prefix, values = true, updatedAfter } = {}) {
          const out = []
          let cursor = ''
          do {
            const page = await this.list({ prefix, cursor, limit: 1000, values, updatedAfter })
            out.push(...page.items)
            cursor = page.next_cursor
          } while (cursor)
          return out
        },
      }
    }

    const files = {
      /**
       * 上传 File/Blob，返回 { id, name, mime, size, scope, created_at }。
       * scope 默认 user；onProgress({ loaded, total, percent }) 在同源且未自定义 fetch 时可用。
       */
      upload(blob, { scope = 'user', name, onProgress } = {}) {
        const fileName = name || blob.name || 'file'
        const path = `/_moe/v1/files${qs({ scope, name: fileName })}`
        if (onProgress && !options.fetch && typeof XMLHttpRequest !== 'undefined') {
          return new Promise((resolve, reject) => {
            const xhr = new XMLHttpRequest()
            xhr.open('POST', baseUrl + path)
            xhr.withCredentials = sameOrigin(baseUrl)
            const token = tokenOf()
            if (token) xhr.setRequestHeader('Authorization', `Bearer ${token}`)
            if (blob.type) xhr.setRequestHeader('Content-Type', blob.type)
            xhr.upload.onprogress = (e) =>
              onProgress({
                loaded: e.loaded,
                total: e.total,
                percent: e.total ? Math.round((e.loaded / e.total) * 100) : 0,
              })
            xhr.onload = () => {
              let data = null
              try {
                data = JSON.parse(xhr.responseText)
              } catch {}
              if (xhr.status >= 200 && xhr.status < 300) resolve(data)
              else reject(new MoeError(xhr.status, data && data.error, data && data.message, data))
            }
            xhr.onerror = () => reject(new MoeError(0, 'network_error', 'network error'))
            xhr.send(blob)
          })
        }
        return request('POST', path, {
          body: blob,
          headers: blob.type
            ? { 'Content-Type': blob.type }
            : { 'Content-Type': 'application/octet-stream' },
        })
      },
      /** 文件地址，同源页面可直接用于 <img src>、<a href>。 */
      url(id, { download } = {}) {
        return `${baseUrl}/_moe/v1/files/${encodeURIComponent(id)}${download ? '?download=1' : ''}`
      },
      /** 下载为 Blob（跨域客户端用这个，因为 <img> 带不上 token）。 */
      async download(id) {
        const res = await request('GET', `/_moe/v1/files/${encodeURIComponent(id)}`, { raw: true })
        return res.blob()
      },
      meta(id) {
        return request('GET', `/_moe/v1/files/${encodeURIComponent(id)}?meta=1`)
      },
      list({ scope = 'user', cursor, limit } = {}) {
        return request('GET', `/_moe/v1/files${qs({ scope, cursor, limit })}`)
      },
      delete(id) {
        return request('DELETE', `/_moe/v1/files/${encodeURIComponent(id)}`)
      },
    }

    const currentPath = () =>
      typeof location !== 'undefined' ? location.pathname + location.search + location.hash : '/'

    // Only a Lite panel may propose a question. The host owns selection,
    // confirmation and execution; never put conversation IDs in the app.
    let asking = false
    const chat = {
      async compose({
        message = '',
        context = '',
        images = [],
        target = 'current',
        topic = '',
        title = '',
      } = {}) {
        const remote =
          typeof location !== 'undefined' &&
          /^a-[a-f0-9]{24}-([a-f0-9]{26}-lite\..+)$/.exec(location.host)
        if (
          tokenMode ||
          typeof window === 'undefined' ||
          window.parent === window ||
          (!remote &&
            !/^m-[a-f0-9]{24}\.(?:app|[a-z2-7]{26}\.hosted)\.localhost:4533$/.test(location.host))
        ) {
          throw new MoeError(0, 'panel_required', '请从 MoEngine Lite 对话分栏中打开应用')
        }
        if (asking) throw new MoeError(0, 'busy', '已有提问等待确认')
        if (!Array.isArray(images) || images.length > 4)
          throw new MoeError(400, 'invalid_request', '一次最多附 4 张图片')
        images = images.map(picture)
        if (
          typeof message !== 'string' ||
          message.length > 8000 ||
          (!images.length && !message.trim() && typeof context === 'string' && !context.trim()) ||
          !['current', 'return', 'topic', 'new'].includes(target) ||
          typeof topic !== 'string' ||
          topic.length > 128 ||
          (target === 'topic' && !topic.trim()) ||
          typeof title !== 'string' ||
          title.length > 256 ||
          !(typeof context === 'string' || (context && typeof context === 'object'))
        ) {
          throw new MoeError(400, 'invalid_request', '请检查问题和上下文长度')
        }
        const raw = typeof context === 'string' ? context : JSON.stringify(context)
        if ((!raw && typeof context !== 'string') || new TextEncoder().encode(raw).length > 4194304)
          throw new MoeError(400, 'invalid_request', '应用上下文超过 4 MiB 或无法序列化')
        if (typeof context !== 'string') {
          context = JSON.parse(raw)
          if (!context || typeof context !== 'object')
            throw new MoeError(400, 'invalid_request', '应用上下文须为文本、JSON 对象或数组')
        }
        const host = remote
          ? `${location.protocol}//w-${remote[1]}`
          : location.host.endsWith('.hosted.localhost:4533')
            ? 'http://hosted.localhost:4533'
            : 'http://app.localhost:4533'
        const id = crypto.randomUUID()
        asking = true
        try {
          return await new Promise((resolve, reject) => {
            const cleanup = () => {
              clearTimeout(timer)
              window.removeEventListener('message', receive)
            }
            const receive = (event) => {
              const data = event.data
              if (
                event.source !== window.parent ||
                event.origin !== host ||
                data?.type !== 'moe.chat.receipt.v1' ||
                data.id !== id
              )
                return
              if (data.status === 'pending') {
                clearTimeout(timer)
                return
              }
              if (!['accepted', 'cancelled', 'busy', 'unknown'].includes(data.status)) return
              cleanup()
              resolve({ status: data.status })
            }
            const timer = setTimeout(() => {
              cleanup()
              reject(new MoeError(0, 'unavailable', '工作台未响应，请检查后再试'))
            }, 10000)
            window.addEventListener('message', receive)
            window.parent.postMessage(
              {
                type: 'moe.chat.request.v1',
                id,
                message,
                context,
                images,
                target,
                topic,
                title,
                shared: window[Symbol.for('moe.shared.v1')]?.snapshot(),
              },
              host,
            )
          })
        } finally {
          asking = false
        }
      },
    }

    chat.request = chat.compose // Compatibility with existing Lite applications.
    const info = !tokenMode && globalThis[Symbol.for('moe.document.v1')]
    const bridge = tokenMode ? null : globalThis[Symbol.for('moe.shared.v1')]
    // By default, selecting text offers a new question in the composer. Call this
    // to use the workbench's quote and reply popup for text inside `selector`.
    // read(range, text) runs when the person uses the popup, and returns
    // { text, location }. location is a short label such as "L12" or "第 3 页".
    chat.selection = (selector, read) => bridge?.selection(selector, read)
    // A link or image in a document, such as "../img/a.png", as a URL this page
    // can load. Files outside the granted directory stay unavailable.
    const resolveFrom = (path, cwd, ref) => {
      const slashes = (value) => value.replaceAll('\\', '/')
      const link = slashes(ref).replace(/^file:\/\/(?=\/)/i, '')
      if (!link || /^([a-z][a-z\d+.-]+:|\/\/|#)/i.test(link)) return ref
      let target = link.replace(/[?#].*$/s, '')
      try {
        target = decodeURIComponent(target)
      } catch {
        /* a literal percent sign */
      }
      if (/^\/[a-z]:\//i.test(target)) target = target.slice(1)
      if (!/^(\/|[a-z]:\/)/i.test(target)) target = slashes(path).replace(/[^/]*$/, '') + target
      const parts = []
      for (const part of target.split('/'))
        if (part === '..') parts.pop()
        else if (part !== '.') parts.push(part)
      const root = slashes(cwd).replace(/\/?$/, '/')
      const full = parts.join('/')
      if (!full.startsWith(root)) return ref
      const name = full.slice(root.length)
      return '/_moe/localfiles/' + name.split('/').map(encodeURIComponent).join('/')
    }
    const client = {
      baseUrl,
      chat,
      lifecycle: { setDirty: (dirty) => bridge?.setDirty(dirty) },
      document: info
        ? {
            ...info,
            resolve: (ref) => resolveFrom(info.path, info.cwd, ref),
            watch(callback) {
              return watch(
                (e) => e.type === 'document-changed' || e.type === 'watch-error',
                callback,
              )
            },
            async readText({ ifNoneMatch, signal } = {}) {
              const response = await doFetch(info.url, {
                signal,
                cache: 'no-store',
                headers: ifNoneMatch ? { 'If-None-Match': ifNoneMatch } : {},
              })
              if (response.status === 304) return null
              if (!response.ok)
                throw new Error(
                  response.status === 415 ? await response.text() : '文件不可用，请检查路径和权限',
                )
              const text = new TextDecoder('utf-8', { ignoreBOM: true, fatal: true }).decode(
                await response.arrayBuffer(),
              )
              return { text, version: response.headers.get('ETag') }
            },
            async writeText(text, { ifMatch } = {}) {
              if (!ifMatch) throw new Error('Missing document version')
              const response = await doFetch(info.url, {
                method: 'PUT',
                headers: { 'If-Match': ifMatch },
                body: text,
              })
              if (!response.ok)
                throw Object.assign(new Error((await response.text()) || '保存失败'), {
                  status: response.status,
                })
              return { version: response.headers.get('ETag') }
            },
          }
        : null,
      sharedState(initial, onRemoteChange, options) {
        const current = !tokenMode && globalThis[Symbol.for('moe.shared.v1')]
        return current ? current.init(initial, onRemoteChange, options) : initial
      },
      request,
      kv,
      files,
      subscribe(topic, callback, { scope = 'user' } = {}) {
        return watch((e) => e.type === 'topic' && e.scope === scope && e.topic === topic, callback)
      },
      invalidate(topic, { scope = 'user' } = {}) {
        return request('POST', '/_moe/v1/events/invalidate', { body: { scope, topic } })
      },
      /** { user: {id, username, is_admin, timezone} | null, role }。 */
      me() {
        return request('GET', '/_moe/auth/me')
      },
      /** 当前用户，未登录时为 null（不跳转）。 */
      async user() {
        return (await client.me()).user
      },
      /** 同源页面的登录地址；登录后回到 returnTo（本域名下的路径，默认当前页面）。 */
      loginUrl(returnTo) {
        return `${baseUrl}/_moe/auth/login?return_to=${encodeURIComponent(returnTo || currentPath())}`
      },
      /**
       * 登录。同源：整页跳转（已在平台登录时自动完成，不需要输入密码），返回的 promise 不会结束。
       * 跨域：弹窗 SSO，返回用户（浏览器要求弹窗由点击等用户操作触发）。
       */
      async login({ returnTo } = {}) {
        if (!tokenMode) {
          location.assign(client.loginUrl(returnTo))
          return new Promise(() => {})
        }
        if (!sso) throw new MoeError(401, 'login_required', 'no sso options to sign in with')
        const grant = await ssoLogin({ ...sso, fetch: options.fetch })
        storeSet(grant.access_token)
        return grant.user
      },
      /**
       * 确保已登录并返回用户。未登录时：同源整页跳转去登录（之后回到当前页面）；跨域弹窗登录。
       * { redirect: false }：只检查，未登录返回 null。
       */
      async ensureLogin({ redirect = true, returnTo } = {}) {
        if (!tokenMode || tokenOf()) {
          const user = await client.user()
          if (user) return user
          if (tokenMode && sso) storeRemove()
        }
        if (!redirect) return null
        return client.login({ returnTo })
      },
      /** 退出。同源：退出全部（平台和所有 App）；token：吊销这个 token。 */
      async logout() {
        try {
          await request('POST', '/_moe/auth/logout')
        } finally {
          if (sso) storeRemove()
        }
      },
    }
    return client
  }

  /**
   * 跨域客户端（用户脚本、其他网站）的弹窗 SSO 登录，返回 { access_token, expires_at, user }。
   * platformOrigin：平台地址，如 https://app.831.moe；appId：moe.yaml 的 name。
   * 弹窗落在平台的中继页，中继页只把授权码发给该 App 的域名和 moe.yaml 的 origins。
   */
  async function ssoLogin({
    platformOrigin,
    appId,
    deviceName = 'browser',
    fetch: customFetch,
    timeoutMs = 300000,
  }) {
    const origin = new URL(platformOrigin).origin
    const callbackUrl = `${origin}/auth/sso-callback?app=${encodeURIComponent(appId)}`
    const state = Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
      b.toString(16).padStart(2, '0'),
    ).join('')
    const url = `${origin}/auth/sso?${new URLSearchParams({ app_id: appId, callback_url: callbackUrl, state })}`
    const popup = window.open(url, 'moe-sso', 'width=460,height=640')
    if (!popup) throw new MoeError(0, 'popup_blocked', 'allow popups to sign in')
    const code = await new Promise((resolve, reject) => {
      const deadline = Date.now() + timeoutMs
      const onMessage = (event) => {
        const data = event.data
        if (
          event.origin === origin &&
          data &&
          data.type === 'moengine:sso' &&
          data.state === state &&
          data.code
        ) {
          cleanup()
          resolve(data.code)
        }
      }
      const timer = setInterval(() => {
        if (popup.closed || Date.now() > deadline) {
          cleanup()
          reject(new MoeError(0, 'cancelled', 'sign-in was cancelled or timed out'))
        }
      }, 500)
      const cleanup = () => {
        clearInterval(timer)
        window.removeEventListener('message', onMessage)
        try {
          popup.close()
        } catch {}
      }
      window.addEventListener('message', onMessage)
    })
    const res = await (customFetch || fetch)(`${origin}/api/v1/auth/exchange`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        app_id: appId,
        code,
        callback_url: callbackUrl,
        device_name: deviceName,
      }),
    })
    const data = await res.json().catch(() => null)
    if (!res.ok) throw new MoeError(res.status, data && data.error, data && data.message, data)
    return data
  }

  /**
   * 把 Tampermonkey/Violentmonkey 的 GM_xmlhttpRequest（或 GM.xmlHttpRequest）包装成 fetch，
   * 用于页面 CSP 不允许直接请求平台的场景。
   */
  function gmFetch(gmRequest) {
    return (url, init = {}) =>
      new Promise((resolve, reject) => {
        const call = gmRequest({
          url: String(url),
          method: init.method || 'GET',
          headers: init.headers || {},
          data: init.body,
          responseType: 'blob',
          anonymous: true,
          onload: (r) => {
            const headers = new Headers()
            for (const line of String(r.responseHeaders || '')
              .trim()
              .split(/\r?\n/)) {
              const i = line.indexOf(':')
              if (i > 0) {
                try {
                  headers.append(line.slice(0, i).trim(), line.slice(i + 1).trim())
                } catch {}
              }
            }
            const status = r.status === 0 ? 599 : r.status
            const body = [101, 204, 205, 304].includes(status) ? null : r.response
            resolve(new Response(body, { status, statusText: r.statusText || '', headers }))
          },
          onerror: () => reject(new TypeError('network error')),
          ontimeout: () => reject(new TypeError('timeout')),
        })
        if (call && typeof call.then === 'function') call.catch(reject)
      })
  }

  return { createClient, ssoLogin, gmFetch, MoeError, version: 1 }
})()
