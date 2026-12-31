// Loaded synchronously before local app scripts. Do not intercept console or fetch.
;(() => {
  const host = document.currentScript?.dataset.host
  if (!host || parent === window) return
  // A link to another site would replace this frame, and many sites refuse framing.
  // Runs after the app's own handlers, so a link they cancel stays cancelled.
  addEventListener('click', (e) => {
    if (e.defaultPrevented) return
    const link = e.composedPath().find((node) => node.matches?.('a[href], area[href]'))
    if (!link || link.hasAttribute('download')) return
    let url
    try {
      url = new URL(link.getAttribute('href'), link.baseURI)
    } catch {
      return
    }
    if (!/^https?:$/.test(url.protocol) || url.origin === location.origin) return
    link.setAttribute('target', '_blank')
    link.setAttribute('rel', 'noopener noreferrer')
  })
  const network =
    /^(?:(?:TypeError|Error|NetworkError|AbortError|TimeoutError):\s*)?(?:failed to fetch\.?$|load failed$|network request failed|networkerror when attempting to fetch|the network connection was lost|signal is aborted|the operation was aborted|request timed out|network error$)/i
  const clean = (value) =>
    String(value || '')
      .slice(0, 4096)
      .replaceAll(location.origin, '')
      .replace(/[?#][^\s)]*/g, '')
      .replace(
        /\b(?:bearer\s+|(?:token|ticket|password|secret|api[_-]?key|authorization)\s*[:=]\s*)[^\s,;]+/gi,
        '[redacted]',
      )
  // The browser postponed a size notification to the next frame. Nothing failed.
  const benign = /^ResizeObserver loop (?:completed with undelivered notifications|limit exceeded)/
  let start = Date.now(),
    count = 0
  function report(message, stack = '', at = '') {
    if (navigator.onLine === false && /fetch|network|load failed/i.test(message)) return
    if (!message || network.test(message) || benign.test(message) || message === 'Script error.')
      return
    if (Date.now() - start > 10000) {
      start = Date.now()
      count = 0
    }
    if (++count > 12) return
    parent.postMessage(
      {
        type: 'moe.error.v1',
        message: clean(message).slice(0, 400),
        detail: [clean(at), clean(stack).split('\n').slice(0, 9).join('\n')]
          .filter(Boolean)
          .join('\n')
          .slice(0, 2000),
      },
      host,
    )
  }
  addEventListener(
    'error',
    (e) => {
      if (e.target instanceof HTMLScriptElement && e.target.src) {
        const url = new URL(e.target.src)
        if (url.origin === location.origin && navigator.onLine !== false)
          report('本地脚本加载失败', '', url.pathname)
        return
      }
      if (!(e instanceof ErrorEvent) || e.error?.name === 'AbortError') return
      report(
        e.message?.replace(/^Uncaught /, ''),
        e.error?.stack,
        e.filename && `${e.filename}:${e.lineno}:${e.colno}`,
      )
    },
    true,
  )
  addEventListener('unhandledrejection', (e) => {
    const reason = e.reason
    if (reason?.name === 'AbortError' || reason?.name === 'TimeoutError') return
    const message = typeof reason === 'string' ? reason : reason?.message
    if (
      /failed to fetch dynamically imported module|importing a module script failed/i.test(
        message,
      ) &&
      !message.includes(location.origin)
    )
      return
    report(message || '未处理的 Promise 异常', reason?.stack)
  })
})()
