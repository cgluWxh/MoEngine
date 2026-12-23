// Third-party code for the preinstalled apps, under stable file names. The
// apps' own HTML, CSS and JS ship as written and need no build.
import { cpSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { build } from 'vite'

const root = import.meta.dirname
const vendor = (app) => resolve(root, `../core/internal/lite/preinstalled/${app}/web/vendor`)

// window.CM exposes each package in full, so an app can use any CodeMirror API.
const core = {
  state: '@codemirror/state',
  view: '@codemirror/view',
  commands: '@codemirror/commands',
  search: '@codemirror/search',
  language: '@codemirror/language',
  autocomplete: '@codemirror/autocomplete',
  lint: '@codemirror/lint',
  oneDark: '@codemirror/theme-one-dark',
  highlight: '@lezer/highlight',
  common: '@lezer/common',
  lr: '@lezer/lr',
}

async function script(app, name, fileName, source, globals = {}) {
  const entry = resolve(root, `virtual-${name}.js`)
  await build({
    configFile: false,
    publicDir: false,
    logLevel: 'warn',
    // Library builds leave this to the page otherwise.
    define: {
      'process.env.NODE_ENV': '"production"',
      __VUE_OPTIONS_API__: 'true',
      __VUE_PROD_DEVTOOLS__: 'false',
      __VUE_PROD_HYDRATION_MISMATCH_DETAILS__: 'false',
    },
    plugins: [
      {
        name: 'entry',
        enforce: 'pre',
        resolveId: (id) => (id === entry || id === 'virtual-cm' ? id : null),
        load: (id) => (id === entry ? source : id === 'virtual-cm' ? namespaces(core) : null),
      },
    ],
    build: {
      outDir: vendor(app),
      emptyOutDir: false,
      chunkSizeWarningLimit: 5000,
      license: { fileName: `${fileName}.LICENSES.md` },
      lib: {
        entry,
        name,
        formats: ['iife'],
        fileName: () => `${fileName}.js`,
        cssFileName: fileName,
      },
      rollupOptions: { external: Object.keys(globals), output: { globals } },
    },
  })
}

const namespaces = (packages) =>
  Object.entries(packages)
    .map(([name, from]) => `export * as ${name} from '${from}'`)
    .join('\n')

rmSync(vendor('text-editor'), { recursive: true, force: true })
await script('text-editor', 'CM', 'codemirror', namespaces(core))
// Loaded after the editor is on screen. It must share the core's instances.
await script(
  'text-editor',
  'CMLanguages',
  'languages',
  `export { languages } from '@codemirror/language-data'
   export { typst } from 'codemirror-typst'`,
  Object.fromEntries(Object.entries(core).map(([name, from]) => [from, `CM.${name}`])),
)

// window.Milkdown exposes Crepe, the Milkdown kit and ProseMirror. Its CM is the
// CodeMirror used by code blocks; objects from another copy would not work here.
const kit = '@milkdown/kit'
rmSync(vendor('markdown-editor'), { recursive: true, force: true })
await script(
  'markdown-editor',
  'Milkdown',
  'milkdown',
  `import '@milkdown/crepe/theme/common/style.css'
   import '@milkdown/crepe/theme/frame.css'
   export { Crepe } from '@milkdown/crepe'
   export { default as katex } from 'katex'
   import * as CM from 'virtual-cm'
   export { CM }
   ${namespaces({
     core: `${kit}/core`,
     ctx: `${kit}/ctx`,
     transformer: `${kit}/transformer`,
     utils: `${kit}/utils`,
     commonmark: `${kit}/preset/commonmark`,
     gfm: `${kit}/preset/gfm`,
     listener: `${kit}/plugin/listener`,
     slash: `${kit}/plugin/slash`,
     tooltip: `${kit}/plugin/tooltip`,
     upload: `${kit}/plugin/upload`,
     codeBlock: `${kit}/component/code-block`,
     commands: `${kit}/prose/commands`,
     inputrules: `${kit}/prose/inputrules`,
     keymap: `${kit}/prose/keymap`,
     model: `${kit}/prose/model`,
     state: `${kit}/prose/state`,
     tables: `${kit}/prose/tables`,
     transform: `${kit}/prose/transform`,
     view: `${kit}/prose/view`,
   })}`,
)
// Load KaTeX fonts on demand rather than inlined into the stylesheet.
const theme = resolve(vendor('markdown-editor'), 'milkdown.css')
writeFileSync(theme, readFileSync(theme, 'utf8').replace(/@font-face\s*{[^}]*KaTeX[^}]*}/g, ''))
for (const name of ['katex.min.css', 'fonts'])
  cpSync(
    resolve(root, 'node_modules/katex/dist', name),
    resolve(vendor('markdown-editor'), 'katex', name),
    { recursive: true, filter: (from) => !/\.(ttf|woff)$/.test(from) },
  )

// PDF.js already publishes browser builds.
const pdf = vendor('pdf-reader')
rmSync(pdf, { recursive: true, force: true })
mkdirSync(pdf, { recursive: true })
for (const [from, to = from] of [
  ['build/pdf.min.mjs', 'pdf.min.mjs'],
  ['build/pdf.worker.min.mjs', 'pdf.worker.min.mjs'],
  ['cmaps'],
  ['standard_fonts'],
  ['LICENSE'],
])
  cpSync(resolve(root, 'node_modules/pdfjs-dist', from), resolve(pdf, to), { recursive: true })
