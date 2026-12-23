// Remember the reading position by the first visible block, so it survives
// refreshes, resizes and edits above it. Stores no document text.
function signature(block) {
  const prefix = block.textContent?.trim().slice(0, 60)
  if (!prefix) return 0
  let hash = 17
  for (const char of block.tagName + prefix) hash = (Math.imul(hash, 31) + char.charCodeAt(0)) | 0
  return hash
}
const top = { anchor: 0, offset: 0, ratio: 0 }

export function capture(el) {
  const blocks = el.querySelector('.ProseMirror')?.children
  const range = el.scrollHeight - el.clientHeight
  if (!blocks?.length || range <= 0 || el.scrollTop <= 0) return top
  const edge = el.getBoundingClientRect().top
  let lo = 0,
    hi = blocks.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (blocks[mid].getBoundingClientRect().bottom <= edge) lo = mid + 1
    else hi = mid
  }
  return {
    anchor: signature(blocks[lo]),
    offset: blocks[lo].getBoundingClientRect().top - edge,
    ratio: el.scrollTop / range,
  }
}

// Hold the position while images and code blocks change the layout, until the
// person scrolls. Returns a function that stops holding it.
export function restore(el, { ratio, anchor, offset }) {
  const content = el.querySelector('.ProseMirror')
  if (!content || !el.clientHeight) return () => {}
  const origin = () => el.getBoundingClientRect().top - el.scrollTop
  let match
  if (anchor) {
    const target = origin() + ratio * (el.scrollHeight - el.clientHeight) + offset
    let distance = Infinity
    for (const block of content.children) {
      if (signature(block) !== anchor) continue
      const delta = Math.abs(block.getBoundingClientRect().top - target)
      if (delta < distance) [match, distance] = [block, delta]
    }
  }
  let last = el.scrollTop
  const observer = new ResizeObserver(align)
  const timer = setTimeout(stop, 1500)
  function stop() {
    clearTimeout(timer)
    observer.disconnect()
  }
  function align() {
    if (!el.clientHeight || Math.abs(el.scrollTop - last) > 1) return stop()
    el.scrollTop = match
      ? match.getBoundingClientRect().top - origin() - offset
      : ratio * (el.scrollHeight - el.clientHeight)
    last = el.scrollTop
  }
  align()
  observer.observe(content)
  return stop
}

export function load(key) {
  try {
    const value = JSON.parse(sessionStorage.getItem(key))
    if (Object.keys(top).every((k) => Number.isFinite(value[k]))) return value
  } catch {}
  return top
}
export function save(key, value) {
  try {
    sessionStorage.setItem(key, JSON.stringify(value))
  } catch {}
}
