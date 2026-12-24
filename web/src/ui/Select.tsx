import { useState } from 'react'
import { DropdownMenu } from 'radix-ui'
import { Check, ChevronDown } from 'lucide-react'

export type Option = { value: string; label: string }
type Props = {
  label: string
  value: string
  options: readonly (string | Option)[]
  onChange: (value: string) => void
  disabled?: boolean
  placeholder?: string
  className?: string
}

export function Select({
  label,
  value,
  options,
  onChange,
  disabled,
  placeholder,
  className = '',
}: Props) {
  // A mobile composer lives in the browser's top layer. Its menu must be
  // portalled inside that dialog, not underneath its backdrop. A quote popup
  // closes on any press outside itself, so its menu belongs inside too.
  const [container, setContainer] = useState<HTMLElement | null>(null)
  const choices = options.map((o) => (typeof o === 'string' ? { label: o, value: o } : o))
  const text = choices.find((o) => o.value === value)?.label ?? placeholder ?? value
  return (
    <DropdownMenu.Root modal={false}>
      <DropdownMenu.Trigger
        ref={(node) => {
          if (node) setContainer(node.closest<HTMLElement>('dialog, .quote-popup'))
        }}
        disabled={disabled || !choices.length}
        aria-label={label}
        title={`${label} · ${text}`}
        className={`moe-select flex min-w-0 cursor-pointer items-center justify-between gap-1 ${className}`}
      >
        <span className="truncate">{text}</span>
        <ChevronDown size={13} className="shrink-0 text-muted" />
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal container={container}>
        <DropdownMenu.Content
          align="start"
          sideOffset={5}
          collisionPadding={8}
          className="z-[100] max-h-[min(50dvh,var(--radix-dropdown-menu-content-available-height))] min-w-[max(8rem,var(--radix-dropdown-menu-trigger-width))] max-w-[min(26rem,94vw)] overflow-y-auto overscroll-contain rounded-xl border border-line bg-surface p-1 text-sm text-ink shadow-lift"
        >
          <DropdownMenu.RadioGroup
            value={value}
            onValueChange={(v) => {
              if (v !== value) onChange(v)
            }}
          >
            {choices.map((o) => (
              <DropdownMenu.RadioItem
                key={o.value}
                value={o.value}
                textValue={o.label}
                className="flex cursor-pointer items-center gap-2 rounded-lg px-3 py-2 outline-none data-[highlighted]:bg-surface-2 data-[state=checked]:text-brand-strong"
              >
                <span className="min-w-0 flex-1 break-words">{o.label}</span>
                <DropdownMenu.ItemIndicator>
                  <Check size={15} />
                </DropdownMenu.ItemIndicator>
              </DropdownMenu.RadioItem>
            ))}
          </DropdownMenu.RadioGroup>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}
