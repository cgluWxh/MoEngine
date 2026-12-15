import { BrowserRouter, Navigate, Route, Routes } from 'react-router'
import { Boxes } from 'lucide-react'
import { Shell } from '@/layout/Shell'
import { Notifications } from '@/pages/Notifications'
import { Migrating } from '@/pages/Migrating'
import { AppDetail } from '@/pages/apps/AppDetail'
import { AppsLayout } from '@/pages/apps/AppsLayout'
import { DeploysTab } from '@/pages/apps/DeploysTab'
import { LogsTab } from '@/pages/apps/LogsTab'
import { Overview } from '@/pages/apps/Overview'
import { SettingsTab } from '@/pages/apps/SettingsTab'
import { EmptyState } from '@/ui/misc'

const NoSelection = () => <EmptyState icon={<Boxes className="size-7" />} title="选择一个应用" hint="在左边选一个应用，查看状态、日志和部署。" />

export function App() {
  return (
    <BrowserRouter basename="/console">
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Navigate to="/notifications" replace />} />
          <Route path="notifications" element={<Notifications />} />
          <Route path="apps" element={<AppsLayout />}>
            <Route index element={<NoSelection />} />
            <Route path=":id" element={<AppDetail />}>
              <Route index element={<Overview />} />
              <Route path="logs" element={<LogsTab />} />
              <Route path="deploys" element={<DeploysTab />} />
              <Route path="settings" element={<SettingsTab />} />
            </Route>
          </Route>
          <Route path="settings" element={<Migrating title="设置" hash="settings" />} />
          <Route path="admin" element={<Migrating title="管理" hash="admin" />} />
          <Route path="*" element={<Navigate to="/notifications" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  )
}
