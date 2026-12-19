import { test, expect } from 'vitest'
import { serialize, parseMessage, draftParts, pack } from './attachments'
test('quotes and multiline replies survive text history without consuming the body', () => {
  const parts = [
    { text: 'a → b\n\n---\n> hi', reply: 'why?\n\n→ yes' },
    { text: '2', source: '来自《notes.md》' },
  ]
  expect(draftParts(pack(parts))).toEqual(parts)
  expect(draftParts('legacy')).toEqual([{ text: 'legacy' }])
  for (const body of ['', '> body\n\n---\n\nmore'])
    expect(parseMessage(serialize(parts, body))).toEqual({ parts, body })
  expect(serialize([], 'hello')).toBe('hello')
})
test('only complete attachment groups are folded', () => {
  for (const text of ['> hi\n\nbody', '[x]\n```json\n{bad}\n```\n\n---', 'a\n\n---\n\n> b'])
    expect(parseMessage(text).body).toBe(text)
  expect(parseMessage('[quiz]\n```json\n{"x":1}\n```\n\n---').parts[0].kind).toBe('json')
})
