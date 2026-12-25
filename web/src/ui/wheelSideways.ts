// Ref for a row of tabs or cards: a mouse wheel moves it sideways, and moves the
// page again once the row reaches its end. React's own wheel listener is passive,
// so it could not keep the page still meanwhile.
export function wheelSideways(row: HTMLElement | null) {
  if (!row) return
  const turn = (e: WheelEvent) => {
    // Sideways gestures already work.
    if (e.ctrlKey || e.shiftKey || Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return
    const before = row.scrollLeft
    // Firefox may count lines instead of pixels.
    row.scrollLeft += e.deltaY * (e.deltaMode === 1 ? 30 : 1)
    if (row.scrollLeft !== before) e.preventDefault()
  }
  row.addEventListener('wheel', turn, { passive: false })
  return () => row.removeEventListener('wheel', turn)
}
