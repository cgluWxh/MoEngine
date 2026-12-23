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
        (k) =>
          !['__proto__', 'prototype', 'constructor'].includes(k) &&
          (!writable || writable.includes(k)),
      )
    )
  }
  const post = (op, data = {}) =>
    parent.postMessage({ type: 'moe.state.v1', instance, op, ...data }, host)
  let raw,
    state,
    callback,
    version = 0,
    controlVersion = 0,
    announced = false
  const proxies = new WeakMap(),
    originals = new WeakMap()
  // Track writable subtrees, including objects also reached via a read-only alias.
  // Scalar simulation ticks never traverse or serialize the state.
  let controls = new WeakSet()
  function track(value) {
    if (!value || typeof value !== 'object' || controls.has(value)) return
    controls.add(value)
    for (const child of Object.values(value)) track(child)
  }
  function indexControls() {
    controls = new WeakSet()
    if (callback && writable) for (const key of writable) track(raw[key])
  }
  function changed(target, key, old, value) {
    version++
    if (
      callback &&
      (!writable || (target === raw ? writable.includes(key) : controls.has(target)))
    ) {
      controlVersion++
      if (writable) {
        if (old && typeof old === 'object') indexControls()
        else track(value)
      }
    }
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
        const old = target[key]
        const different = !Object.hasOwn(target, key) || !Object.is(old, value)
        const ok = Reflect.set(target, key, value)
        if (ok && different) changed(target, key, old, value)
        return ok
      },
      deleteProperty(target, key) {
        const had = Object.hasOwn(target, key),
          old = target[key]
        const ok = Reflect.deleteProperty(target, key)
        if (ok && had) changed(target, key, old)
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
        controlVersion,
        json,
        description,
        fields: callback && writable ? writable.join(', ').slice(0, 160) : undefined,
        writable: !!callback && (!writable || writable.length > 0),
      }
    } catch {
      return { instance, version, error: '状态无法序列化或超过 4 MiB' }
    }
  }
  window[Symbol.for('moe.shared.v1')] = {
    setDirty(dirty) {
      post('document', { dirty: Boolean(dirty) })
    },
    selection(selector, read) {
      if (typeof selector !== 'string' || typeof read !== 'function')
        throw new TypeError('selection expects a CSS selector and a function')
      document.documentElement.matches(selector) // Reject an invalid selector now.
      selectable = { selector, read }
    },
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
      indexControls()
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
      m.instance !== instance
    )
      return
    const reply = (data) => post('reply', { id: m.id, ...data })
    if (m.op === 'selection') return reply(readSelection())
    if (m.op === 'deselect') {
      const node = getSelection()?.anchorNode
      const el = node instanceof Element ? node : node?.parentElement
      // An editor owns its cursor. Elsewhere the selection has served its purpose.
      if (el && !el.closest('[contenteditable]')) getSelection().removeAllRanges()
      return reply({})
    }
    if (!state) return
    if (m.op === 'read') return reply(snapshot())
    if (m.op === 'ignore') {
      announced = false
      return reply({ version })
    }
    if (m.op !== 'patch') return
    if (!callback) return reply({ error: 'The running page exposes read-only state.' })
    if (Date.now() > m.deadline)
      return reply({ error: 'Patch delivery timed out before application.' })
    if (m.version !== controlVersion)
      return reply({
        error: 'Writable state changed. Use state get before deciding whether to edit.',
      })
    const patch = m.patch
    if (!allowed(patch)) {
      const unsupported = Object.keys(patch ?? {}).filter((key) => !writable?.includes(key))
      return reply({
        error: `Patch rejected by the running version. Unsupported fields: ${JSON.stringify(unsupported)}. Writable fields: ${JSON.stringify(writable ?? [])}.`,
      })
    }
    try {
      Object.assign(raw, patch)
      indexControls()
      const appliedControl = ++controlVersion
      version++
      announced = false
      const applied = version
      const settle = () => reply({ version: applied, controlVersion: appliedControl })
      const result = callback(state)
      if (typeof result?.then !== 'function') return settle()
      // An async callback reports its own outcome, for example a search miss.
      const timer = setTimeout(
        () => reply({ error: 'State updated, but the app is still processing it.' }),
        Math.max(0, m.deadline - Date.now() - 400),
      )
      result
        .then(settle, (err) => {
          console.warn(err)
          reply({ error: failure(err) })
        })
        .finally(() => clearTimeout(timer))
    } catch (err) {
      post('dirty', { version: ++version })
      reply({ error: failure(err) })
      throw err
    }
  })
  function failure(err) {
    const detail = String(err?.message ?? err).slice(0, 160)
    return `The app could not apply this state: ${detail} | Check it before further changes.`
  }
  // A private port lives only for this document. Never accept code on window.message.
  const bridge = new MessageChannel()
  const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor
  bridge.port1.onmessage = async ({ data, ports }) => {
    const reply = ports[0]
    if (!reply) return
    try {
      if (Date.now() >= data.deadline) throw Error('Request expired before execution.')
      let run
      try {
        run = new AsyncFunction(
          `"use strict"; return (\n${data.code.trimEnd().replace(/;$/, '')}\n)`,
        )
      } catch (error) {
        // Retry compilation only. Never retry a script after it has started.
        if (!(error instanceof SyntaxError)) throw error
        run = new AsyncFunction(`"use strict";\n${data.code}\n`)
      }
      const value = await run.call(window)
      const result = JSON.stringify(value === undefined ? 'Command Executed' : value)
      if (typeof result !== 'string') throw Error('Result is not JSON serializable.')
      if (new TextEncoder().encode(result).length > 4194304)
        throw Error('Executed; result exceeds 4 MiB.')
      reply.postMessage({ result })
    } catch (error) {
      reply.postMessage({ error: String(error).slice(0, 1200) })
    } finally {
      reply.close()
    }
  }
  parent.postMessage({ type: 'moe.state.v1', instance, op: 'ready' }, host, [bridge.port2])
  // Frame events do not bubble to the workbench. Say only that a person used this
  // page, never what they did. Scripted events and app updates do not count.
  let attended = 0
  function attend(e) {
    if (!e.isTrusted || Date.now() - attended < 5000) return
    attended = Date.now()
    post('attend')
  }
  addEventListener('click', attend, true)
  addEventListener('keydown', attend, true)
  addEventListener('blur', () => (attended = 0))
  addEventListener('load', () => post('loaded'))
  addEventListener('pagehide', () => {
    bridge.port1.close()
    post('closed')
  })
  // Explicit selection is local until the person clicks the action. No DOM or
  // application state is sent while the selection handles are moving.
  let popup, previous
  let backwards = false
  // By default a selection offers its own question composer. An app that calls
  // moe.chat.selection() lets the workbench show its quote and reply popup
  // instead. Only coordinates leave the page until the person uses that popup.
  let selectable, chosen, offered
  function withdraw(dismiss) {
    if (offered || dismiss) post('selection', { dismiss })
    offered = false
  }
  function readSelection() {
    if (!chosen) return { error: '选区已失效，请重新选择' }
    try {
      const { text, location } = chosen.read(chosen.range, chosen.text) ?? {}
      if (typeof text !== 'string' || !text.trim()) return { error: '没有可引用的文字' }
      return { text, location: typeof location === 'string' ? location.slice(0, 200) : '' }
    } catch (error) {
      console.error(error)
      return { error: '应用无法读取选区' }
    }
  }
  function select() {
    popup?.remove()
    const prior = previous
    previous = undefined
    const selection = getSelection()
    const node = selection?.anchorNode
    const el = node instanceof Element ? node : node?.parentElement
    const handed = selectable && el?.closest(selectable.selector)
    if (
      !el ||
      selection.isCollapsed ||
      !selection.toString().trim() ||
      (!handed && el.closest('input, textarea, [contenteditable], [data-moe-no-quote]'))
    )
      return withdraw()
    const range = selection.getRangeAt(0).cloneRange()
    const touch = matchMedia('(pointer:coarse)').matches
    // Match QuoteLayer: Safari can normalize focus while a touch handle moves.
    if (touch) {
      const sameEnd =
        prior?.endContainer === range.endContainer && prior.endOffset === range.endOffset
      const sameStart =
        prior?.startContainer === range.startContainer && prior.startOffset === range.startOffset
      backwards = sameEnd && (!sameStart || backwards)
    } else {
      backwards =
        selection.focusNode === range.startContainer && selection.focusOffset === range.startOffset
    }
    previous = range
    const rects = Array.from(range.getClientRects()).filter((r) => r.width && r.height)
    const first = rects[0],
      last = rects.at(-1)
    if (!first || !last) return withdraw()
    if (handed) {
      const box = ({ x, y, width, height }) => ({ x, y, width, height })
      chosen = { range, text: selection.toString().trim(), read: selectable.read }
      offered = true
      post('selection', { first: box(first), last: box(last), backwards })
      return
    }
    withdraw()
    popup = document.createElement('div')
    popup.style.cssText =
      'all:initial;position:fixed;z-index:2147483647;left:0;top:0;white-space:nowrap'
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
    const viewport = window.visualViewport
    const gap = touch ? 80 : 6
    const { width, height } = popup.getBoundingClientRect()
    const left = viewport?.offsetLeft ?? 0,
      top = viewport?.offsetTop ?? 0
    const maxX = left + (viewport?.width ?? innerWidth) - width - 8
    const maxY = top + (viewport?.height ?? innerHeight) - height - 8
    const above = first.top - gap - height,
      below = last.bottom + gap
    const fitsAbove = above >= top + 8,
      fitsBelow = below <= maxY
    const up = backwards ? fitsAbove || !fitsBelow : !fitsBelow && fitsAbove
    const x = (up ? first.left : last.right) - width / 2
    popup.style.left = `${Math.max(left + 8, Math.min(x, maxX))}px`
    popup.style.top = `${Math.max(top + 8, Math.min(up ? above : below, maxY))}px`
  }
  document.addEventListener('selectionchange', select)
  addEventListener(
    'pointerdown',
    () => {
      if (chosen) withdraw(true)
      chosen = undefined
    },
    true,
  )
  // Selecting past an edge scrolls and dismisses the popup. Offer it at the end.
  function finish(e) {
    if (selectable && !offered && e.target instanceof Element)
      if (e.target.closest(selectable.selector)) select()
  }
  addEventListener('pointerup', finish)
  addEventListener('keyup', (e) => e.key === 'Shift' && finish(e))
  addEventListener('keydown', (e) => e.key === 'Escape' && withdraw(), true)
  const dismiss = () => {
    popup?.remove()
    withdraw()
  }
  addEventListener('scroll', dismiss, true)
  addEventListener('resize', dismiss)
  window.visualViewport?.addEventListener('resize', dismiss)
  window.visualViewport?.addEventListener('scroll', dismiss)
})()
