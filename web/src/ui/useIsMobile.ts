import { useSyncExternalStore } from 'react'

const query = '(max-width: 767.98px)'

/** 和 Tailwind 的 md 断点一致：小于 768px 算手机。 */
export function useIsMobile(): boolean {
  return useSyncExternalStore(
    (notify) => {
      const media = window.matchMedia(query)
      media.addEventListener('change', notify)
      return () => media.removeEventListener('change', notify)
    },
    () => window.matchMedia(query).matches,
    () => false,
  )
}
