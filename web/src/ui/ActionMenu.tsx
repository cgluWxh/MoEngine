import { useState, type ReactNode } from 'react'
import { DropdownMenu } from 'radix-ui'
import { MoreHorizontal } from 'lucide-react'
import { Modal } from './Modal'
import { cn } from './cn'
import { useIsMobile } from './useIsMobile'

export interface MenuItem {
  label: string
  icon?: ReactNode
  onSelect: () => void
  danger?: boolean
  disabled?: boolean
}

const itemClass = (danger?: boolean) =>
  cn(
    'flex w-full cursor-pointer items-center gap-2.5 rounded-lg px-3 py-2.5 text-left text-sm font-medium outline-none transition-colors',
    'data-[highlighted]:bg-surface-2 data-[disabled]:cursor-not-allowed data-[disabled]:opacity-45',
    danger ? 'text-danger' : 'text-ink',
  )

/** “更多操作”：电脑上是下拉菜单，手机上是底部抽屉（更容易点到）。 */
export function ActionMenu({
  items,
  label = '更多操作',
  trigger,
}: {
  items: MenuItem[]
  label?: string
  trigger?: ReactNode
}) {
  const mobile = useIsMobile()
  const [open, setOpen] = useState(false)
  const button = trigger ?? (
    <span className="grid size-11 place-items-center rounded-xl bg-brand-soft text-ink-soft transition hover:bg-[#f3cfdc] active:scale-95 md:size-10">
      <MoreHorizontal className="size-5" />
    </span>
  )
  if (mobile) {
    return (
      <>
        <button
          type="button"
          aria-label={label}
          onClick={() => setOpen(true)}
          className="cursor-pointer"
        >
          {button}
        </button>
        <Modal open={open} onOpenChange={setOpen} title={label}>
          <div className="-mx-2 pb-2">
            {items.map((item) => (
              <button
                key={item.label}
                type="button"
                disabled={item.disabled}
                className={cn(itemClass(item.danger), 'min-h-12 text-base')}
                onClick={() => {
                  setOpen(false)
                  item.onSelect()
                }}
              >
                {item.icon}
                {item.label}
              </button>
            ))}
          </div>
        </Modal>
      </>
    )
  }
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>
        <button type="button" aria-label={label} className="cursor-pointer">
          {button}
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content align="end" sideOffset={6} className="menu-content">
          {items.map((item) => (
            <DropdownMenu.Item
              key={item.label}
              disabled={item.disabled}
              className={itemClass(item.danger)}
              onSelect={item.onSelect}
            >
              {item.icon}
              {item.label}
            </DropdownMenu.Item>
          ))}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}
