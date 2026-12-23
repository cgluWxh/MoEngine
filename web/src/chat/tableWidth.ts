// Keep column allocation native: a short label can leave space for a longer value.
export function sizeTables(root: ParentNode) {
  for (const table of root.querySelectorAll<HTMLTableElement>('.tw > table')) {
    const first = table.rows[0]
    if (!first) continue
    const cols = Array.from(first.cells).reduce((sum, cell) => sum + cell.colSpan, 0)
    table.style.setProperty('--md-columns', String(cols))
  }
}
