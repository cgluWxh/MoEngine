import { colorCode } from './Code'

// Limit parsing while a fence grows, but don't postpone it indefinitely on a
// continuous stream. Read the latest text when the timer fires.
const pending = new WeakSet<HTMLElement>()
function color(section: Element, streaming: boolean) {
  const code = section.querySelector('pre code')
  const lang = section.querySelector('header')?.firstChild?.textContent
  if (!(code instanceof HTMLElement) || !lang || lang === 'code' || pending.has(code)) return
  if (!streaming) return colorCode(code, lang)
  pending.add(code)
  window.setTimeout(() => {
    pending.delete(code)
    if (code.isConnected) colorCode(code, lang)
  }, 100)
}

// Keep the live code element, including token spans and horizontal scroll.
// A closing fence can arrive in pieces; the parser drops the partial line.
function extendCode(old: Element, next: Element) {
  const code = old.querySelector('pre code')
  const text = next.querySelector('pre code')?.textContent
  if (
    !code ||
    text == null ||
    old.querySelector('pre')?.dataset.lang !== next.querySelector('pre')?.dataset.lang
  )
    return false
  const before = code.textContent ?? ''
  if (text === before) return true
  if (text.startsWith(before)) code.append(text.slice(before.length))
  else if (before.startsWith(text) && /^\n[ \t]*`{0,2}$/.test(before.slice(text.length))) {
    let trim = before.length - text.length
    while (trim > 0 && code.lastChild) {
      const tail = code.lastChild
      const part = tail.textContent ?? ''
      if (part.length <= trim) tail.remove()
      else tail.textContent = part.slice(0, -trim)
      trim -= part.length
    }
  } else return false
  color(old, true)
  return true
}

// Compare sanitized blocks in place: even moving an unchanged node through a
// fragment would collapse a selection inside it. Quotes can contain fences.
export function updateMarkdown(
  root: HTMLElement,
  fragment: DocumentFragment | Element,
  streaming: boolean,
) {
  if (!streaming && fragment instanceof DocumentFragment) {
    root.replaceChildren(fragment)
    for (const section of root.querySelectorAll('section')) color(section, false)
    return
  }
  let old = root.firstChild
  for (const next of Array.from(fragment.childNodes)) {
    const previous = old
    old = old?.nextSibling ?? null
    if (previous instanceof Text && next instanceof Text && next.data.startsWith(previous.data)) {
      if (next.length > previous.length) previous.appendData(next.data.slice(previous.length))
      continue
    }
    if (
      previous instanceof HTMLElement &&
      next instanceof HTMLElement &&
      previous.tagName === next.tagName
    ) {
      if (previous.tagName === 'SECTION' && extendCode(previous, next)) continue
      if (previous.isEqualNode(next)) continue
      if (previous.tagName === 'BLOCKQUOTE' || previous.tagName === 'P') {
        updateMarkdown(previous, next, true)
        continue
      }
    }
    if (previous) previous.replaceWith(next)
    else root.append(next)
    if (next instanceof HTMLElement) {
      if (next.tagName === 'SECTION') color(next, streaming)
      else for (const section of next.querySelectorAll('section')) color(section, streaming)
    }
  }
  while (old) {
    const extra = old
    old = old.nextSibling
    extra.remove()
  }
}
