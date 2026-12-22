import { useSyncExternalStore } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { CheckCircle2, CircleAlert } from 'lucide-react'
import { cn } from './cn'

interface Toast {
  id: number
  text: string
  kind: 'ok' | 'error'
}

let toasts: Toast[] = []
let nextId = 1
const listeners = new Set<() => void>()
const emit = () => listeners.forEach((l) => l())

function push(text: string, kind: Toast['kind']) {
  const id = nextId++
  toasts = [...toasts, { id, text, kind }].slice(-4)
  emit()
  setTimeout(
    () => {
      toasts = toasts.filter((t) => t.id !== id)
      emit()
    },
    kind === 'error' ? 6000 : 3200,
  )
}

/** 全局提示：toast('已保存')、toast.error(err)。 */
export const toast = Object.assign((text: string) => push(text, 'ok'), {
  error: (err: unknown) => push(err instanceof Error ? err.message : String(err), 'error'),
})

/** 放在应用根部。手机上在底部标签栏上方，电脑上在右上角。 */
export function Toaster() {
  const list = useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => toasts,
  )
  return (
    <div className="pointer-events-none fixed inset-x-0 bottom-[calc(5.5rem+env(safe-area-inset-bottom))] z-[70] flex flex-col items-center gap-2 px-4 md:inset-x-auto md:right-6 md:bottom-6 md:items-end">
      <AnimatePresence initial={false}>
        {list.map((t) => (
          <motion.div
            key={t.id}
            layout
            initial={{ opacity: 0, y: 12, scale: 0.96 }}
            animate={{ opacity: 1, y: 0, scale: 1 }}
            exit={{ opacity: 0, scale: 0.96, transition: { duration: 0.15 } }}
            transition={{ type: 'spring', stiffness: 420, damping: 32 }}
            className={cn(
              'pointer-events-auto flex max-w-sm items-start gap-2 rounded-2xl border px-4 py-3 text-sm font-medium shadow-lift',
              t.kind === 'error'
                ? 'border-danger-soft bg-surface text-danger'
                : 'border-line bg-surface text-ink',
            )}
            role={t.kind === 'error' ? 'alert' : 'status'}
          >
            {t.kind === 'error' ? (
              <CircleAlert className="mt-0.5 size-4 shrink-0" />
            ) : (
              <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" />
            )}
            <span className="break-words">{t.text}</span>
          </motion.div>
        ))}
      </AnimatePresence>
    </div>
  )
}
