import { expect, test } from 'vitest'
import type { KeyboardEvent } from 'react'
import { isSendKey } from './sendKey'

test('desktop Enter and Shift+Enter invert; mobile requires Ctrl to send', () => {
  for (const enterSends of [false, true]) {
    for (const shiftKey of [false, true]) {
      const event = { key: 'Enter', shiftKey, nativeEvent: {} } as KeyboardEvent
      expect(isSendKey(event, enterSends, false)).toBe(shiftKey !== enterSends)
      expect(isSendKey(event, enterSends, true)).toBe(false)
      expect(isSendKey({ ...event, ctrlKey: true }, enterSends, true)).toBe(!shiftKey)
      expect(isSendKey({ ...event, defaultPrevented: true }, enterSends, false)).toBe(false)
      expect(isSendKey({ ...event, keyCode: 229 }, enterSends, false)).toBe(false)
    }
  }
})
