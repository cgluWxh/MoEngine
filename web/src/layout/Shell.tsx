import { useEffect } from 'react'
import { Outlet, useLocation } from 'react-router'
import { motion, useReducedMotion } from 'motion/react'
import { useMe } from '@/api/hooks'
import { loginRedirect } from '@/api/client'
import { ConsoleFrame } from './ConsoleFrame'

export async function logout() {
  await fetch('/logout', { method: 'POST', credentials: 'same-origin', redirect: 'manual' }).catch(() => null)
  location.replace('/login')
}

export function Shell() {
  useEffect(() => {
    navigator.serviceWorker?.register('/console/sw.js', { scope: '/console/' }).catch(() => null)
  }, [])
  const me = useMe()
  const reduced = useReducedMotion()
  const section = useLocation().pathname.split('/')[1] ?? ''
  if (me.isError) {
    loginRedirect()
    return null
  }
  return (
    <ConsoleFrame
      notifications
      admin={me.data?.is_admin}
      account={{ name: me.data?.username ?? '…', logout }}
    >
      <main className="mx-auto w-full min-w-0 max-w-6xl px-4 pt-[max(1.25rem,env(safe-area-inset-top))] pb-[calc(6.5rem+env(safe-area-inset-bottom))] md:px-8 md:pt-8 md:pb-10">
        <motion.div
          key={section}
          initial={reduced ? false : { opacity: 0, y: 5 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.18, ease: 'easeOut' }}
        >
          <Outlet />
        </motion.div>
      </main>
    </ConsoleFrame>
  )
}
