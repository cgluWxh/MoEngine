// Default apps for each `open` kind. They are ordinary registered apps, see
// core/internal/lite/preinstalled.
export const openers = [
  { kind: 'text', handler: 'text-editor', title: '文本编辑器' },
  { kind: 'markdown', handler: 'markdown-editor', title: 'Markdown 编辑器' },
  { kind: 'image', handler: 'image-viewer', title: '图片查看器' },
  { kind: 'media', handler: 'media-player', title: '音视频播放器' },
  { kind: 'pdf', handler: 'pdf-reader', title: 'PDF 阅读器' },
]
