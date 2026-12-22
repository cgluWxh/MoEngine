import { expect, test } from 'vitest'
import { protectMath } from './math'

test('protects TeX across Markdown markup and multiline display blocks', () => {
  const input = '| $x_1 + x_2$ | $|e|$ |\n$$\n\\frac{1}{s}\n$$\n\\(x\\) 和 \\[y\\]'
  const { source, formulas } = protectMath(input)
  expect(formulas).toEqual(['$x_1 + x_2$', '$|e|$', '$$\n\\frac{1}{s}\n$$', '\\(x\\)', '\\[y\\]'])
  expect(source.split('|')).toHaveLength(4)
})

test('leaves code, prices, escaped dollars and unfinished streams alone', () => {
  for (const input of [
    '`$x$`',
    '```tex\n$x$\n```',
    '```tex\n$x$',
    '$5 and $10',
    '\\$5',
    '$$x +',
    '尚未完成 $x',
  ]) {
    expect(protectMath(input).source).toBe(input)
  }
})
