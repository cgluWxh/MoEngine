// Apps with edits that are not saved to disk yet.
export const unsaved = new Set<string>()
export function markDocument(id: string, dirty: boolean) {
  if (unsaved.has(id) === dirty) return
  if (dirty) unsaved.add(id)
  else unsaved.delete(id)
  window.dispatchEvent(new Event('moe.documentDirty'))
}
export function canCloseDocument(id: string) {
  return !unsaved.has(id) || confirm('放弃尚未保存的文件修改？')
}
