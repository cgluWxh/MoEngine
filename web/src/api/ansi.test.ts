import { describe, expect, it } from 'vitest'
import { parseAnsiLine, parseAnsiLines, stripAnsi } from './ansi'

const esc = '\x1b'

describe('parseAnsiLine', () => {
  it('parses the vite output line', () => {
    const line = `${esc}[90m${esc}[37m${esc}[2mdist/v2/${esc}[22m${esc}[90m${esc}[39m${esc}[32mshare-manager/index.html${esc}[39m ${esc}[2m1.68 KiB${esc}[22m`
    const { spans } = parseAnsiLine(line)
    expect(spans.map((s) => s.text).join('')).toBe('dist/v2/share-manager/index.html 1.68 KiB')
    expect(spans[0]).toMatchObject({ text: 'dist/v2/', style: { dim: true, fg: 'var(--ansi-7)' } })
    expect(spans.find((s) => s.text === 'share-manager/index.html')?.style.fg).toBe('var(--ansi-2)')
    expect(spans.find((s) => s.text === '1.68 KiB')?.style.dim).toBe(true)
  })
  it('handles 256 and true colors', () => {
    expect(parseAnsiLine(`${esc}[38;5;196mx`).spans[0].style.fg).toBe('rgb(255 0 0)')
    expect(parseAnsiLine(`${esc}[38;2;1;2;3mx`).spans[0].style.fg).toBe('rgb(1 2 3)')
    expect(parseAnsiLine(`${esc}[91mx`).spans[0].style.fg).toBe('var(--ansi-9)')
  })
  it('resets', () => {
    const { spans } = parseAnsiLine(`${esc}[1;31mhi${esc}[0m there`)
    expect(spans[0].style).toEqual({ bold: true, fg: 'var(--ansi-1)' })
    expect(spans[1].style).toEqual({})
  })
  it('drops non-color sequences', () => {
    expect(
      parseAnsiLine(`a${esc}[2K${esc}[1Gb`)
        .spans.map((s) => s.text)
        .join(''),
    ).toBe('ab')
  })
  it('keeps the last part of a carriage-return line', () => {
    expect(parseAnsiLine('10%\r50%\r100%').spans[0].text).toBe('100%')
    expect(parseAnsiLine('done\r').spans[0].text).toBe('done')
  })
})

describe('parseAnsiLines', () => {
  it('carries style across lines', () => {
    const rows = parseAnsiLines([`${esc}[31mred`, 'still red', `${esc}[0mplain`])
    expect(rows[1][0].style.fg).toBe('var(--ansi-1)')
    expect(rows[2][0].style).toEqual({})
  })
})

describe('stripAnsi', () => {
  it('removes escapes', () => {
    expect(stripAnsi(`${esc}[32mok${esc}[39m`)).toBe('ok')
  })
})
