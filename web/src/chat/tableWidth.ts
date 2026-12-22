// Keep column allocation native: a short label can leave space for a longer value.
export function sizeTables(root: ParentNode) {
  for (const table of root.querySelectorAll<HTMLTableElement>(
    '.tw > table, .table-wrapper > table.children',
  )) {
    const first = table.rows[0]
    if (!first) continue
    const cols = Array.from(first.cells).reduce((sum, cell) => sum + cell.colSpan, 0)
    table.style.setProperty('--md-columns', String(cols))
  }
}

export function watchTables(root: HTMLElement) {
  sizeTables(root)
  const observer = new MutationObserver((records) => {
    for (const record of records) {
      if (
        record.type === 'attributes' ||
        record.target instanceof HTMLTableRowElement ||
        record.target instanceof HTMLTableSectionElement ||
        Array.from(record.addedNodes).some(
          (node) =>
            node instanceof Element &&
            (node.matches('table, tbody') || node.querySelector('table')),
        )
      ) {
        sizeTables(root)
        break
      }
    }
  })
  observer.observe(root, { subtree: true, childList: true, attributeFilter: ['colspan'] })
  return observer
}
