import type { ReactElement } from 'react'
import { ContextMenu } from 'radix-ui'
import type { Overview, Presentation } from './client'

// Radix handles right click, keyboard and touch long press on the same trigger.
export function WorkspaceMenu({
  app,
  items,
  overview,
  select,
  children,
}: {
  app: Presentation
  items: Presentation[]
  overview: Overview
  select: (resource: string) => void
  children: ReactElement
}) {
  if (!app.standalone || !app.projectId) return children
  const uses = items
    .filter((t) => !t.standalone && !t.unavailable && t.projectId === app.projectId)
    .reverse()
  return (
    <ContextMenu.Root modal={false}>
      <ContextMenu.Trigger asChild>{children}</ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content
          className="app-more max-h-[min(65dvh,var(--radix-context-menu-content-available-height))] max-w-[min(90vw,24rem)] overflow-y-auto"
          collisionPadding={8}
        >
          <ContextMenu.Item onSelect={() => select(app.resource)}>打开默认应用</ContextMenu.Item>
          {uses.length > 0 && (
            <ContextMenu.Label className="px-3 py-1 text-xs text-muted">
              从工作区打开
            </ContextMenu.Label>
          )}
          {uses.map((t) => {
            const member =
              overview.items.find((s) => s.id === t.scope) ??
              overview.items.find((s) => s.scope === t.scope)
            return (
              <ContextMenu.Item key={t.resource} onSelect={() => select(t.resource)}>
                <span className="min-w-0 truncate">
                  {member?.group || member?.title || '未命名任务'}
                  <small className="block truncate text-muted">
                    {member?.cwd} · {t.scope?.slice(0, 8)}
                  </small>
                </span>
              </ContextMenu.Item>
            )
          })}
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}
