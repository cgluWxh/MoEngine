import { ExternalLink, Wrench } from 'lucide-react'
import { Button } from '@/ui/Button'
import { Card } from '@/ui/Card'
import { EmptyState } from '@/ui/misc'
import { PageHeader } from './Notifications'
import { useMe } from '@/api/hooks'
import { logout } from '@/layout/Shell'

/** 还没迁到新界面的页面：先指向旧控制台（/console/legacy/），迁完后删除。 */
export function Migrating({ title, hash }: { title: string; hash: string }) {
  const me = useMe()
  return (
    <div className="mx-auto max-w-3xl">
      <PageHeader title={title} />
      <Card>
        <EmptyState
          icon={<Wrench className="size-7" />}
          title="这一页正在迁移到新界面"
          hint="功能没有变，暂时请使用旧版页面。"
          action={
            <a href={`/console/legacy/#${hash}`}>
              <Button variant="primary">
                打开旧版{title}
                <ExternalLink className="size-4" />
              </Button>
            </a>
          }
        />
      </Card>
      {me.data && (
        <div className="mt-6 flex flex-col items-center gap-3 text-center">
          <p className="text-xs text-muted">当前账号：{me.data.username}</p>
          {/* 手机没有侧栏，退出登录放在这里 */}
          <Button variant="ghost" onClick={logout}>
            退出登录
          </Button>
        </div>
      )}
    </div>
  )
}
