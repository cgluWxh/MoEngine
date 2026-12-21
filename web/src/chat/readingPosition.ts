// Per-tab UI state only. Never include document text or control references.
export function readingPosition<T extends object>(resource: string, fallback: T) {
  const key = 'moe.reading:' + resource
  let initial = fallback
  try {
    const value = JSON.parse(sessionStorage.getItem(key) || 'null')
    if (value && Object.keys(fallback).every((k) => Number.isFinite(value[k]))) initial = value
  } catch {
    /* optional browser storage */
  }
  return {
    initial,
    save(value: T) {
      try {
        sessionStorage.setItem(key, JSON.stringify(value))
      } catch {
        /* unavailable or full */
      }
    },
  }
}

// Use the first visible top-level Milkdown block. Store only a short fingerprint.
function signature(block: Element) {
  const prefix = block.textContent?.trim().slice(0, 60)
  if (!prefix) return 0
  let hash = 17
  for (const char of block.tagName + prefix) hash = (Math.imul(hash, 31) + char.charCodeAt(0)) | 0
  return hash
}
export const topOfDocument = { anchor: 0, offset: 0, ratio: 0 }
export function captureDocument(el: HTMLElement) {
  const blocks = el.querySelector('.ProseMirror')?.children
  const range = el.scrollHeight - el.clientHeight
  if (!blocks?.length || range <= 0 || el.scrollTop <= 0) return topOfDocument
  const top = el.getBoundingClientRect().top
  let lo = 0,
    hi = blocks.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (blocks[mid].getBoundingClientRect().bottom <= top) lo = mid + 1
    else hi = mid
  }
  return {
    anchor: signature(blocks[lo]),
    offset: blocks[lo].getBoundingClientRect().top - top,
    ratio: el.scrollTop / range,
  }
}
export function restoreDocument(el: HTMLElement, position: typeof topOfDocument) {
  const content = el.querySelector('.ProseMirror')
  if (!content || !el.clientHeight) return
  const { ratio, anchor, offset } = position
  const expected = ratio * (el.scrollHeight - el.clientHeight)
  const y = () => el.getBoundingClientRect().top - el.scrollTop
  let match: Element | undefined
  if (anchor) {
    const target = y() + expected + offset
    let distance = Infinity
    for (const block of Array.from(content.children)) {
      if (signature(block) !== anchor) continue
      const delta = Math.abs(block.getBoundingClientRect().top - target)
      if (delta < distance) {
        match = block
        distance = delta
      }
    }
  }
  let last = el.scrollTop
  function align() {
    if (!el.clientHeight || Math.abs(el.scrollTop - last) > 1) return stop()
    el.scrollTop = match
      ? match.getBoundingClientRect().top - y() - offset
      : ratio * (el.scrollHeight - el.clientHeight)
    last = el.scrollTop
  }
  const observer = new ResizeObserver(align)
  const timer = window.setTimeout(stop, 1500)
  function stop() {
    clearTimeout(timer)
    observer.disconnect()
  }
  align()
  observer.observe(content)
  return stop
}

export function trackReading(el: HTMLElement, save: () => void) {
  let timer = 0
  function flush() {
    clearTimeout(timer)
    if (el.clientHeight) save()
  }
  function schedule() {
    clearTimeout(timer)
    timer = window.setTimeout(flush, 300)
  }
  el.addEventListener('scroll', schedule)
  window.addEventListener('pagehide', flush)
  document.addEventListener('visibilitychange', flush)
  return () => {
    flush()
    el.removeEventListener('scroll', schedule)
    window.removeEventListener('pagehide', flush)
    document.removeEventListener('visibilitychange', flush)
  }
}
