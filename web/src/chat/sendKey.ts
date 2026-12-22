import type { KeyboardEvent } from 'react'

// A narrow desktop window still has a keyboard; a phone in landscape may be wide.
export function mobileInput() {
  return (
    /Android|iPhone|iPad|iPod|Mobile/i.test(navigator.userAgent) ||
    matchMedia('(pointer: coarse)').matches
  )
}

export function isSendKey(e: KeyboardEvent, enterSends = false, mobile = mobileInput()) {
  if (
    e.defaultPrevented ||
    e.key !== 'Enter' ||
    e.nativeEvent.isComposing ||
    e.keyCode === 229 ||
    e.altKey ||
    e.metaKey
  )
    return false
  return e.ctrlKey ? !e.shiftKey : !mobile && e.shiftKey !== enterSends
}
