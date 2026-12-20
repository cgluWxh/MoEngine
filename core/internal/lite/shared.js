// One lifetime per document, including same-origin iframe navigations.
;(() => {
  const host = document.currentScript?.dataset.host
  if (!host || parent === window) return
  const instance = crypto.randomUUID()
  let launch
  if (window.name.startsWith('moe:')) {
    const value = window.name.slice(4)
    window.name = ''
    try {
      launch = JSON.parse(value)
    } catch {}
  }
  let writable, description
  function allowed(patch) {
    return (
      callback &&
      patch &&
      typeof patch === 'object' &&
      !Array.isArray(patch) &&
      Object.keys(patch).every(
        (k) => !['__proto__', 'prototype', 'constructor'].includes(k) && (!writable || writable.includes(k)),
      )
    )
  }
  const post = (op, data = {}) => parent.postMessage({ type: 'moe.state.v1', instance, op, ...data }, host)
  let raw,
    state,
    callback,
    version = 0,
    announced = false
  const proxies = new WeakMap(),
    originals = new WeakMap()
  function changed() {
    version++
    if (!announced) {
      announced = true
      post('dirty', { version })
    }
  }
  function wrap(obj) {
    if (!obj || typeof obj !== 'object') return obj
    if (originals.has(obj)) return obj
    if (proxies.has(obj)) return proxies.get(obj)
    const proxy = new Proxy(obj, {
      get(target, key) {
        return wrap(Reflect.get(target, key))
      },
      set(target, key, value) {
        value = originals.get(value) ?? value
        const different = !Object.hasOwn(target, key) || !Object.is(target[key], value)
        const ok = Reflect.set(target, key, value)
        if (ok && different) changed()
        return ok
      },
      deleteProperty(target, key) {
        const had = Object.hasOwn(target, key)
        const ok = Reflect.deleteProperty(target, key)
        if (ok && had) changed()
        return ok
      },
    })
    proxies.set(obj, proxy)
    originals.set(proxy, obj)
    return proxy
  }
  function snapshot() {
    if (!state) return
    announced = false
    try {
      const json = JSON.stringify(raw)
      if (typeof json !== 'string' || new TextEncoder().encode(json).length > 4194304) throw Error()
      return {
        instance,
        version,
        json,
        description,
        writable: !!callback && (!writable || writable.length > 0),
      }
    } catch {
      return { instance, version, error: '状态无法序列化或超过 4 MiB' }
    }
  }
  window[Symbol.for('moe.shared.v1')] = {
    snapshot,
    init(initial, onRemoteChange, options) {
      if (state) throw new Error('每个页面只能初始化一次 Shared State')
      if (
        !initial ||
        typeof initial !== 'object' ||
        Array.isArray(initial) ||
        (onRemoteChange != null && typeof onRemoteChange !== 'function')
      )
        throw new TypeError('Shared State 需要 JSON 对象及可选回调')
      raw = initial
      callback = onRemoteChange
      writable = options?.writable
      if (writable && !Array.isArray(writable)) throw new TypeError('writable 需要字段名数组')
      if (typeof options?.description === 'string') description = options.description.slice(0, 300)
      if (launch && allowed(launch.patch) && Date.now() < launch.deadline) {
        Object.assign(raw, launch.patch)
        launch.applied = true
      }
      state = wrap(raw)
      post('registered', { applied: launch?.applied, refresh: launch?.refresh })
      return state
    },
  }
  addEventListener('message', (e) => {
    const m = e.data
    if (
      e.source !== parent ||
      e.origin !== host ||
      m?.type !== 'moe.state.v1' ||
      m.instance !== instance ||
      !state
    )
      return
    const reply = (data) => post('reply', { id: m.id, ...data })
    if (m.op === 'read') return reply(snapshot())
    if (m.op === 'ignore') {
      announced = false
      return reply({ version })
    }
    if (m.op !== 'patch') return
    if (!callback) return reply({ error: 'The running page exposes read-only state.' })
    if (Date.now() > m.deadline) return reply({ error: 'Patch delivery timed out before application.' })
    if (m.version !== version)
      return reply({ error: 'State changed since the snapshot. Do not retry the stale patch.' })
    const patch = m.patch
    if (!allowed(patch)) {
      const unsupported = Object.keys(patch ?? {}).filter((key) => !writable?.includes(key))
      return reply({ error: `Patch rejected by the running version. Unsupported fields: ${JSON.stringify(unsupported)}. Writable fields: ${JSON.stringify(writable ?? [])}.` })
    }
    try {
      Object.assign(raw, patch)
      version++
      announced = false
      const applied = version
      callback(state)
      reply({ version: applied })
    } catch (err) {
      post('dirty', { version: ++version })
      reply({ error: 'State updated but the app callback failed. Check the app before further changes.' })
      throw err
    }
  })
  post('ready')
  addEventListener('load', () => post('loaded'))
  addEventListener('pagehide', () => post('closed'))
  // Explicit selection is local until the person clicks the action. No DOM or
  // application state is sent while the selection handles are moving.
  let popup
  document.addEventListener('selectionchange', () => {
    popup?.remove()
    const selection = getSelection()
    if (!selection?.rangeCount || selection.isCollapsed || !selection.toString().trim()) return
    const node = selection.anchorNode
    const el = node instanceof Element ? node : node?.parentElement
    if (!el || el.closest('input, textarea, [contenteditable], [data-moe-no-quote]')) return
    const range = selection.getRangeAt(0).cloneRange()
    range.collapse(false)
    const rect = range.getBoundingClientRect().height
      ? range.getBoundingClientRect()
      : selection.getRangeAt(0).getBoundingClientRect()
    popup = document.createElement('div')
    const touch = matchMedia('(pointer:coarse)').matches,
      gap = touch ? 24 : 6
    popup.style.cssText = `all:initial;position:fixed;z-index:2147483647;left:${Math.max(6, Math.min(rect.right - 48, innerWidth - 112))}px;top:${rect.bottom + gap + 40 < innerHeight ? rect.bottom + gap : Math.max(6, rect.top - gap - 40)}px`
    const button = document.createElement('button')
    button.textContent = '引用并提问'
    button.style.cssText =
      'background:white;color:#334155;border:1px solid #ccd3dc;border-radius:12px;box-shadow:0 3px 14px #0002;padding:9px 12px;font:14px system-ui;cursor:pointer'
    button.onmousedown = (e) => e.preventDefault()
    button.onclick = () => {
      const text = selection.toString().trim().slice(0, 4000)
      if (!text) return
      const block = el.closest('p,li,td,blockquote,pre,section,article') || el
      const content = block === document.body ? '' : block.innerText || ''
      const start = Math.max(0, content.indexOf(text) - 220)
      const context = [
        `选中：${text}`,
        `页面：${document.title.slice(0, 160)}`,
        `位置：${el.localName}${el.id ? '#' + el.id.slice(0, 80) : ''}`,
        content && `附近：${content.slice(start, start + 800)}`,
      ]
        .filter(Boolean)
        .join('\n')
      parent.postMessage(
        {
          type: 'moe.chat.request.v1',
          id: crypto.randomUUID(),
          message: '',
          target: 'new',
          context,
          shared: snapshot(),
        },
        host,
      )
      selection.removeAllRanges()
      popup.remove()
    }
    popup.attachShadow({ mode: 'closed' }).append(button)
    document.body?.append(popup)
  })
  addEventListener('scroll', () => popup?.remove(), true)
})()
