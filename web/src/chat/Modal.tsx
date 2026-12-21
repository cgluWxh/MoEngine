import { useRef, type ComponentPropsWithRef, type MouseEvent } from 'react'

function outside(e: MouseEvent<HTMLDialogElement>) {
  if (e.target !== e.currentTarget) return false
  const r = e.currentTarget.getBoundingClientRect()
  return e.clientX < r.left || e.clientX >= r.right || e.clientY < r.top || e.clientY >= r.bottom
}

// Native dialogs retarget backdrop events to the dialog itself. Require both
// ends of a click outside the box, not padding or a drag out of the content.
export function Modal({
  locked,
  dismiss,
  ...props
}: ComponentPropsWithRef<'dialog'> & {
  locked?: boolean
  dismiss?: () => void
}) {
  const backdrop = useRef(false)
  return (
    <dialog
      {...props}
      onPointerDown={(e) => {
        backdrop.current = !locked && e.button === 0 && outside(e)
      }}
      onPointerCancel={() => {
        backdrop.current = false
      }}
      onClick={(e) => {
        const close = backdrop.current && !locked && outside(e)
        backdrop.current = false
        if (close) {
          if (dismiss) dismiss()
          else e.currentTarget.close()
        }
      }}
    />
  )
}
