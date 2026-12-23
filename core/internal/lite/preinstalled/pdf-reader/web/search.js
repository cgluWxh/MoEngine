import { fold, pageLoader, paintHit, seek } from './find.js'

const el = (id) => document.getElementById(id)

// The search bar and the temporary highlight. `reader` provides the open pdf,
// the current page, the scroll element, its sheets and jump().
export function createSearch(reader) {
  const bar = el('search-bar'),
    input = el('query'),
    status = el('search-status')
  let load, hit, revealed, timer
  let generation = 0

  function show(next) {
    clearTimeout(timer)
    document.querySelectorAll('.pdf-hit').forEach((mark) => mark.remove())
    hit = next
    draw()
    // An AI pointer is temporary; manual matches stay while the search bar is open.
    if (hit && bar.hidden) timer = setTimeout(show, 3500)
  }
  function draw() {
    const sheet = hit && reader.sheets[hit.page - 1]
    if (!sheet) return
    sheet.querySelectorAll('.pdf-hit').forEach((mark) => mark.remove())
    const rect = paintHit(sheet, hit)
    if (!rect || revealed === hit || reader.page !== hit.page) return
    revealed = hit
    const { scroll } = reader
    const box = scroll.getBoundingClientRect()
    if (rect.top < box.top || rect.bottom > box.bottom)
      scroll.scrollTop += rect.top - box.top - scroll.clientHeight / 2
    if (rect.left < box.left || rect.right > box.right)
      scroll.scrollLeft += rect.left - box.left - scroll.clientWidth / 2
  }
  function clear() {
    generation++
    show()
    status.textContent = ''
  }
  // guard throws when a search requested by the workbench no longer applies.
  async function run(value, backwards = false, guard) {
    const term = fold(value),
      id = ++generation
    if (!term) throw new Error('请输入搜索文字')
    function check() {
      if (id !== generation) throw new Error('搜索已取消')
      guard?.()
    }
    status.textContent = guard ? '' : '查找中…'
    const total = reader.pdf.numPages
    const match = await seek(
      total,
      reader.page,
      term,
      backwards,
      guard ? undefined : hit,
      load,
      check,
    )
    check()
    if (!match) throw new Error('未找到匹配文字')
    status.textContent = ''
    if (!guard || document.activeElement !== input) {
      input.value = value
      update()
    }
    reader.jump(match.page, !guard)
    show(match)
  }
  function search(backwards) {
    const task = run(input.value, backwards),
      id = generation
    task.catch((error) => {
      if (id === generation) status.textContent = error.message || '搜索失败'
    })
  }
  function update() {
    el('match-previous').disabled = el('match-next').disabled = !input.value.trim()
  }
  function toggle(open) {
    bar.hidden = !open
    el('search').ariaPressed = String(open)
    if (open) input.select()
    else clear()
  }
  el('search').onclick = () => toggle(bar.hidden)
  el('search-close').onclick = () => toggle(false)
  el('match-previous').onclick = () => search(true)
  el('match-next').onclick = () => search(false)
  input.oninput = () => {
    clear()
    update()
  }
  bar.onkeydown = (e) => {
    if (e.isComposing) return
    if (e.key === 'Escape') toggle(false)
    if (e.key === 'Enter' && e.target === input) {
      e.preventDefault()
      search(e.shiftKey)
    }
  }
  addEventListener('keydown', (e) => {
    if (!(e.ctrlKey || e.metaKey) || e.key.toLowerCase() !== 'f' || !reader.pdf) return
    e.preventDefault()
    toggle(true)
  })
  return {
    clear,
    drawn: (n) => hit?.page === n && draw(),
    find: (value, guard) => run(value, false, guard),
    open(pdf) {
      load = pageLoader(pdf)
      clear()
    },
  }
}
