import { test, expect } from 'vitest'
import {
  serialize,
  parseMessage,
  draftParts,
  pack,
  longPaste,
  pastedPart,
  prepareParts,
} from './attachments'

test('previewed images send original named files, not image data', async () => {
  const images = ['a', 'b'].map((data) => new File([data], '图 1.png', { type: 'image/png' }))
  const uploaded: File[] = []
  const upload = async (file: File) => {
    uploaded.push(file)
    return {
      kind: 'file' as const,
      source: `文件 · ${file.name}`,
      text: `本地附件：/private/${uploaded.length}/${file.name}`,
    }
  }
  const parts = await prepareParts([], 'chat', upload, images)
  expect(await prepareParts([], 'chat', upload, images)).toEqual(parts)
  expect(uploaded).toEqual(images)
  const prompt = serialize(parts, '看第二张')
  expect(prompt).toContain('Local attachment: /private/1/图 1.png')
  expect(prompt).toContain('Local attachment: /private/2/图 1.png')
  expect(prompt).not.toContain('base64')
  expect(parseMessage(prompt)).toEqual({ parts, body: '看第二张' })
})

test('pastes use character and line thresholds, not UTF-8 size', () => {
  expect(longPaste('😀'.repeat(1000))).toBe(false)
  expect(longPaste('字'.repeat(1001))).toBe(true)
  expect(longPaste('a\n'.repeat(14))).toBe(false)
  expect(longPaste('a\n'.repeat(15))).toBe(true)
  const parts = [pastedPart('a\n'.repeat(15)), pastedPart(JSON.stringify({ a: '字'.repeat(1000) }))]
  expect(draftParts(pack(parts))).toEqual(parts)
  expect(parseMessage(serialize(parts, '正文'))).toEqual({ parts, body: '正文' })
})

test('only offload pastes over 16 KiB, preserving originals and retry paths', async () => {
  const parts = [
    pastedPart('x'.repeat(16384)),
    pastedPart('字'.repeat(5500)),
    pastedPart(JSON.stringify(['y'.repeat(17000)])),
  ]
  const files: File[] = []
  const upload = async (file: File) => {
    files.push(file)
    return { kind: 'file' as const, text: `本地附件：/${files.length}/${file.name}` }
  }
  const sent = await prepareParts(parts, 'first', upload)
  expect(sent[0]).toBe(parts[0])
  expect(await prepareParts(parts, 'first', upload)).toEqual(sent)
  expect(files.map((f) => f.name)).toEqual(['paste-2.txt', 'paste-3.json'])
  expect(await files[0].text()).toBe(parts[1].text)
  await prepareParts(parts, 'second', upload)
  expect(files).toHaveLength(4)
  await expect(prepareParts([pastedPart('x'.repeat(4194305))], 'first', upload)).rejects.toThrow(
    '4 MiB',
  )
})
test('quotes and multiline replies survive text history without consuming the body', () => {
  const parts = [
    { text: 'a → b\n\n---\n> hi', reply: 'why?\n\n→ yes' },
    { text: '2', source: '来自《notes.md》' },
  ]
  expect(draftParts(pack(parts))).toEqual(parts)
  for (const body of ['', '> body\n\n---\n\nmore'])
    expect(parseMessage(serialize(parts, body))).toEqual({ parts, body })
  expect(serialize([], 'hello')).toBe('hello')
})
test('app selection labels survive the prompt format', () => {
  for (const [source, prompt] of [
    ['来自《a.pdf》第 3 页', 'PDF selection (page 3): a.pdf'],
    ['来自《a.pdf》第 3–4 页', 'PDF selection (page 3–4): a.pdf'],
    ['来自《a.typ》 · L12–18（未保存）', 'Selection (L12–18（未保存）): a.typ'],
  ]) {
    const text = serialize([{ text: 'quoted', source }], 'why')
    expect(text).toContain(`[${prompt}]`)
    expect(parseMessage(text).parts).toEqual([{ text: 'quoted', source }])
  }
})
test('temporary uploads keep the copy hint outside the file path and draft', () => {
  const parts = [
    {
      source: '文件 · 图 1.png',
      kind: 'file' as const,
      text: '临时附件：/tmp/moe-attachments-123/abc/图 1.png',
    },
    { text: '引用' },
  ]
  const text = serialize(draftParts(pack(parts)), '看看')
  expect(text).toContain(
    'Temporary attachment (copy to the working directory only if needed for lasting use): /tmp/moe-attachments-123/abc/图 1.png',
  )
  expect(parseMessage(text)).toEqual({ parts, body: '看看' })
})

test('uploaded paths survive mixed quotes and drafts', () => {
  const parts = [
    {
      source: '文件 · 笔记 1.pdf',
      kind: 'file' as const,
      text: '本地附件：/home/user/.moe/attachments/1/2/笔记 1.pdf',
    },
    { text: '引用' },
  ]
  const text = serialize(draftParts(pack(parts)), '请阅读')
  expect(text).toContain('[File: 笔记 1.pdf]\nLocal attachment: /home/user/')
  expect(parseMessage(text)).toEqual({ parts, body: '请阅读' })
})
test('only complete attachment groups are folded', () => {
  for (const text of ['> hi\n\nbody', '[x]\n```json\n{bad}\n```\n\n---', 'a\n\n---\n\n> b'])
    expect(parseMessage(text).body).toBe(text)
  expect(parseMessage('[quiz]\n```json\n{"x":1}\n```\n\n---').parts[0].kind).toBe('json')
})

test('a resource named without state is still a card', () => {
  const text =
    '[a.png | Instance: ABC (js) | Active resource at send time]\n\n[File: a]\n> x\n\n---\n\n这是什么'
  const { parts, body } = parseMessage(text)
  expect(parts).toHaveLength(2)
  expect(parts[0].text).toBe('当前资源，没有新变化')
  expect(body).toBe('这是什么')
  expect(parseMessage('[a]\n\n---\n\nx').parts).toHaveLength(0)
})
