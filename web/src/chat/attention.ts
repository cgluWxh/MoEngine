// Keep the last visible measurement when the phone switches to chat (display:none).
// Only settled scrolling can announce a change; reads themselves never emit.
export function attention<T>(
  el: HTMLElement,
  initial: T,
  measure: () => T,
  moved: (a: T, b: T) => boolean,
  changed: () => void,
) {
  let latest = initial,
    baseline: T | undefined,
    timer = 0
  function read() {
    if (el.clientHeight) latest = measure()
    baseline ??= latest
    return latest
  }
  function reset() {
    clearTimeout(timer)
    baseline = read()
  }
  function scroll() {
    read()
    clearTimeout(timer)
    timer = window.setTimeout(() => {
      const next = read()
      if (baseline !== undefined && moved(baseline, next)) {
        baseline = next
        changed()
      }
    }, 220)
  }
  el.addEventListener('scroll', scroll)
  return {
    read,
    reset,
    close() {
      clearTimeout(timer)
      el.removeEventListener('scroll', scroll)
    },
  }
}

export type VisibleLines = [number, number]
export function movedLines([start, end]: VisibleLines, [next]: VisibleLines) {
  return Math.abs(next - start) >= Math.max(1, (end - start + 1) / 2)
}
