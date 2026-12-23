const height = 160
const el = (id) => document.getElementById(id)

export function createThumbs(reader) {
  const list = el('thumb-list'),
    button = el('thumbs'),
    shown = new Map()
  function forget(n) {
    shown.get(n).close()
    shown.delete(n)
  }
  function preview(n) {
    const item = document.createElement('button'),
      box = document.createElement('div')
    let task,
      closed = false
    item.style.height = height + 'px'
    item.style.top = (n - 1) * height + 'px'
    item.ariaLabel = `跳转到第 ${n} 页`
    item.onclick = () => {
      reader.jump(n)
      toggle(false)
    }
    item.append(box, String(n))
    async function draw() {
      const page = await reader.pdf.getPage(n)
      if (closed) return
      const base = page.getViewport({ scale: 1 })
      const viewport = page.getViewport({ scale: Math.min(192 / base.width, 248 / base.height) })
      const canvas = document.createElement('canvas')
      canvas.width = Math.ceil(viewport.width)
      canvas.height = Math.ceil(viewport.height)
      task = page.render({ canvas, viewport })
      await task.promise
      if (!closed) box.replaceChildren(canvas)
    }
    draw().catch(() => {
      if (!closed) box.textContent = '预览不可用'
    })
    return {
      item,
      close() {
        closed = true
        task?.cancel()
        item.remove()
      },
    }
  }
  // Only previews near the visible part of the list are rendered.
  function update() {
    if (list.hidden) return
    const first = Math.max(1, Math.floor(list.scrollTop / height)),
      last = Math.min(
        reader.pdf.numPages,
        Math.ceil((list.scrollTop + list.clientHeight) / height) + 1,
      )
    for (const n of [...shown.keys()]) if (n < first || n > last) forget(n)
    for (let n = first; n <= last; n++) {
      if (!shown.has(n)) {
        const next = preview(n)
        shown.set(n, next)
        list.firstChild.append(next.item)
      }
      const { item } = shown.get(n)
      if (n === reader.page) item.setAttribute('aria-current', 'page')
      else item.removeAttribute('aria-current')
    }
  }
  function center() {
    if (list.hidden) return
    list.scrollTop = (reader.page - 0.5) * height - list.clientHeight / 2
    update()
  }
  function toggle(open) {
    if (open && !reader.pdf) return
    list.hidden = el('thumbs-close').hidden = !open
    button.ariaPressed = String(open)
    for (const n of [...shown.keys()]) forget(n)
    list.replaceChildren()
    if (!open) return
    const space = document.createElement('div')
    space.style.cssText = `position:relative;height:${reader.pdf.numPages * height}px`
    list.append(space)
    center()
  }
  button.onclick = () => toggle(list.hidden)
  el('thumbs-close').onclick = () => toggle(false)
  list.onscroll = update
  new ResizeObserver(update).observe(list)
  addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && !list.hidden) toggle(false)
  })
  return {
    turned: center,
    // A rebuilt file may have different pages.
    reopen: () => !list.hidden && toggle(true),
  }
}
