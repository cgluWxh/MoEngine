import { lazy, Suspense } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '@/api/client'
import { BrowserRouter, Navigate, Route, Routes } from 'react-router'
import { Boxes } from 'lucide-react'
import { Shell } from '@/layout/Shell'
import { Notifications } from '@/pages/Notifications'
import { Admin } from '@/pages/Admin'
import { Settings } from '@/pages/settings/Settings'
import { AppDetail } from '@/pages/apps/AppDetail'
import { AppsLayout } from '@/pages/apps/AppsLayout'
import { DeploysTab } from '@/pages/apps/DeploysTab'
import { LogsTab } from '@/pages/apps/LogsTab'
import { Overview } from '@/pages/apps/Overview'
import { SettingsTab } from '@/pages/apps/SettingsTab'
import { EmptyState } from '@/ui/misc'

const NoSelection = () => (
  <EmptyState
    icon={<Boxes className="size-7" />}
    title="选择一个应用"
    hint="在左边选一个应用，查看状态、日志和部署。"
  />
)

const Lite = lazy(() => import('./chat/Lite'))

export function App() {
  const { data, error } = useQuery({
    queryKey: ['console-mode'],
    queryFn: () => api<{ mode: 'core' | 'lite'; core?: string }>('GET', '/api/v1/console'),
    staleTime: Infinity,
  })
  if (error) return <p className="p-6">{error.message}</p>
  if (!data) return null
  if (data.mode === 'lite')
    return (
      <BrowserRouter basename="/console">
        <Suspense>
          <Lite core={data.core} />
        </Suspense>
      </BrowserRouter>
    )
  return (
    <BrowserRouter basename="/console">
      <Routes>
        <Route element={<Shell />}>
          <Route index element={<Navigate to="/notifications" replace />} />
          <Route path="workbench" element={null} />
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
          <Route path="settings" element={<Settings />} />
          <Route path="admin" element={<Admin />} />
          <Route path="*" element={<Navigate to="/notifications" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  )
}
