import { expect, test } from 'vitest'
import {
  restoreDelimiters,
  toDollars,
} from '../../../core/internal/lite/preinstalled/markdown-editor/web/math.js'

test('formulas keep the delimiters and spacing of the file', () => {
  const source = [
    '内联 \\( x_1 \\)、$x_1$ 和 \\(y\\)，价格 $5 and $10',
    '\\[ E = mc^2 \\]',
    '$$ a\n+ b $$',
    '`\\(code\\)`',
    '```\n\\[code\\]\n```',
    '\\[ E = mc^2 \\]',
  ].join('\n\n')
  const shown = toDollars(source)
  expect(shown).toContain('内联 $x_1$、$x_1$ 和 $y$，价格 $5 and $10')
  expect(shown).toContain('$$\nE = mc^2\n$$')
  expect(shown).toContain('`\\(code\\)`')
  expect(restoreDelimiters(shown, source)).toBe(source)
  // Edited and new formulas use what the editor wrote.
  expect(restoreDelimiters(shown.replace('$y$', '$z$'), source)).toBe(
    source.replace('\\(y\\)', '$z$'),
  )
})
