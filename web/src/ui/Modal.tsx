import { Dialog } from 'radix-ui'
import { X } from 'lucide-react'
import { cn } from './cn'

interface ModalProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  description?: string
  children?: React.ReactNode
  footer?: React.ReactNode
  /** 电脑上的宽度（px） */
  width?: number
  className?: string
}

/** 电脑上居中的弹窗，手机上底部抽屉；同一个组件，样式见 index.css。 */
export function Modal({
  open,
  onOpenChange,
  title,
  description,
  children,
  footer,
  width = 480,
  className,
}: ModalProps) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="modal-overlay" />
        <Dialog.Content
          className={cn('modal-content', className)}
          style={{ ['--modal-w' as string]: `${width}px` }}
        >
          <div
            className="mx-auto mt-2.5 h-1 w-10 shrink-0 rounded-full bg-line-strong md:hidden"
            aria-hidden
          />
          <div className="flex items-start gap-3 px-5 pt-4 pb-2 md:pt-5">
            <div className="min-w-0 flex-1">
              <Dialog.Title className="text-lg font-bold">{title}</Dialog.Title>
              {description ? (
                <Dialog.Description className="mt-1 text-[13px] text-muted">
                  {description}
                </Dialog.Description>
              ) : (
                <Dialog.Description className="sr-only">{title}</Dialog.Description>
              )}
            </div>
            <Dialog.Close
              className="-mr-1.5 grid size-9 shrink-0 cursor-pointer place-items-center rounded-full text-muted transition hover:bg-surface-2 active:scale-95"
              aria-label="关闭"
            >
              <X className="size-5" />
            </Dialog.Close>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-2">{children}</div>
          {footer && (
            <div className="flex flex-wrap justify-end gap-2 px-5 pt-3 pb-5">{footer}</div>
          )}
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
