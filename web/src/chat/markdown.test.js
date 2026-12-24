import { expect, test } from 'vitest'
import { createMarkdown } from './vendor/markdown.js'

const md = createMarkdown()
const line = (text) => md.render(text).replace(/^<p>|<\/p>$/g, '')

test('backslash escapes show the character and stop it from being markup', () => {
  expect(line('A\\* 搜索和 D\\* Lite')).toBe('A* 搜索和 D* Lite')
  expect(line('\\*\\*不加粗\\*\\* **A\\* 搜索**')).toBe('**不加粗** <b>A* 搜索</b>')
  expect(line('snake\\_case \\[x\\](y) \\\\ \\# \\<br>')).toBe('snake_case [x](y) \\ # &lt;br&gt;')
  expect(line('1\\. 不是列表')).toBe('1. 不是列表')
  expect(line('`A\\*` \\`不是代码\\`')).toBe('<code>A\\*</code> `不是代码`')
  expect(line('C:\\Users\\me')).toBe('C:\\Users\\me')
  expect(line('[a\\*](https://x.test/a\\_b)')).toContain('href="https://x.test/a_b"')
  expect(line('https://x.test/a\\_b')).toContain('href="https://x.test/a_b"')
  expect(line('[点我](javascript\\:alert)')).toBe('点我')
  expect(md.render('| a | b |\n|---|---|\n| x\\|y | `p\\|q` |')).toContain(
    '<td>x|y</td><td><code>p|q</code></td>',
  )
})

test('only bare, paired formatting tags are honoured', () => {
  expect(line('一<br>二<BR />三')).toBe('一<br>二<br>三')
  expect(line('H<sub>2</sub>O <kbd>Ctrl</kbd> **x<sup>2</sup>**')).toBe(
    'H<sub>2</sub>O <kbd>Ctrl</kbd> <b>x<sup>2</sup></b>',
  )
  expect(md.render('| a |\n|---|\n| 一<br>二 |')).toContain('<td>一<br>二</td>')
  expect(line('`<br>`')).toBe('<code>&lt;br&gt;</code>')
  for (const text of [
    '<script>x</script>',
    '<b onclick="x">y</b>',
    '<br style="x">',
    '<img src=x>',
    '<sub>没有结束',
    '没有开始</sub>',
    '<div>x</div>',
  ])
    expect(line(text)).not.toMatch(/<(?!\/?p>)/)
})

test('unclosed tags and escapes stay linear', () => {
  const start = performance.now()
  md.render('<b>'.repeat(60000) + '\\*'.repeat(60000))
  expect(performance.now() - start).toBeLessThan(1500)
})
