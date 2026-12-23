// How the editor behaves: features, shortcuts, syntax. Edit freely and refresh
// the app; no build is needed. Reading, saving and conflicts are in editor.js.
//
// window.Milkdown holds Crepe, the Milkdown kit and ProseMirror in one copy:
//   Crepe, core, ctx, transformer, utils, commonmark, gfm, listener, slash,
//   tooltip, upload, codeBlock, commands, inputrules, keymap, model, state,
//   tables, transform, view, katex, and CM (CodeMirror 6, for code blocks).
// Use these rather than importing another copy from a CDN: ProseMirror and
// CodeMirror reject mixed instances.
const { Crepe } = Milkdown

// Passed to Crepe. For example, hide the selection toolbar:
//   [Crepe.Feature.Toolbar]: false,
export const features = {}

// Options per feature. For example, a dark theme for code blocks:
//   [Crepe.Feature.CodeMirror]: { theme: Milkdown.CM.oneDark.oneDark },
export const featureConfigs = {
  [Crepe.Feature.Placeholder]: { text: '输入 / 插入内容' },
}

// Add Milkdown plugins before the editor starts. For example, Mod-Shift-h
// inserts a divider:
//   editor.use(
//     Milkdown.utils.$useKeymap('divider', {
//       InsertDivider: {
//         shortcuts: 'Mod-Shift-h',
//         command: (ctx) => () =>
//           ctx.get(Milkdown.core.commandsCtx).call(Milkdown.commonmark.insertHrCommand.key),
//       },
//     }),
//   )
export function extend(editor) {
  void editor
}
