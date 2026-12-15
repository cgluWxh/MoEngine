import { Outlet, useMatch } from 'react-router'
import { cn } from '@/ui/cn'
import { AppList } from './AppList'

/**
 * 电脑：左边应用列表、右边详情（分栏）。手机：列表和详情各占一整页，进入详情有返回。
 * 同一份路由，只是用样式决定哪一边显示。
 */
export function AppsLayout() {
  const match = useMatch('/apps/:id/*')
  const id = match?.params.id
  return (
    <div className="md:grid md:grid-cols-[minmax(300px,360px)_minmax(0,1fr)] md:items-start md:gap-8">
      <div className={cn(id && 'hidden md:block', 'md:sticky md:top-8 md:max-h-[calc(100dvh-4rem)] md:overflow-y-auto md:pr-1')}>
        <AppList activeId={id} />
      </div>
      <div className={cn(!id && 'hidden md:block', 'min-w-0')}>
        <Outlet />
      </div>
    </div>
  )
}
