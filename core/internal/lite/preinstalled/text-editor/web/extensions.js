// How the editor behaves: keys, theme, completion, indentation. Edit freely and
// refresh the app; no build is needed. Reading, saving and conflicts are in
// editor.js.
//
// window.CM holds complete CodeMirror 6 packages: CM.state, CM.view,
// CM.commands, CM.search, CM.language, CM.autocomplete, CM.lint, CM.oneDark,
// CM.highlight (@lezer/highlight), CM.common and CM.lr. Use these rather than
// importing another copy from a CDN: CodeMirror rejects mixed instances.
//
// For example:
//   CM.autocomplete.autocompletion(),
//   CM.autocomplete.closeBrackets(),
//   CM.language.bracketMatching(),
//   CM.language.foldGutter(),
//   CM.oneDark.oneDark,
//   keymap.of([{ key: 'Mod-d', run: CM.commands.copyLineDown }]), // before defaults
const { keymap, lineNumbers, highlightActiveLine } = CM.view
const { history, historyKeymap, defaultKeymap } = CM.commands
const { search, searchKeymap } = CM.search
const { syntaxHighlighting, defaultHighlightStyle } = CM.language

export const extensions = [
  lineNumbers(),
  history(),
  highlightActiveLine(),
  search({ top: true }),
  keymap.of([...searchKeymap, ...defaultKeymap, ...historyKeymap]),
  syntaxHighlighting(defaultHighlightStyle),
]

// Called with the file name once the language packages have loaded. Return a
// LanguageSupport, a promise of one, or nothing for plain text.
export function language(name, { languages, typst }) {
  if (/\.typ$/i.test(name)) return typst()
  return CM.language.LanguageDescription.matchFilename(languages, name)?.load()
}
