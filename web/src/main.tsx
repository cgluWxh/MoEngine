import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MotionConfig } from 'motion/react'
import { App } from './App'
import { ApiError } from './api/client'
import { ErrorBoundary } from './ui/ErrorBoundary'
import { Toaster } from './ui/toast'
import './index.css'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 3000,
      // 4xx 是确定的结果（没权限、不存在），不重试
      retry: (count, err) => !(err instanceof ApiError && err.status >= 400 && err.status < 500) && count < 2,
    },
  },
})

// Web Push 的 service worker：路径固定在 /console/sw.js，已有的推送订阅绑在它上面。
navigator.serviceWorker?.register('/console/sw.js', { scope: '/console/' }).catch(() => null)

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        {/* 系统设置了“减少动态效果”时，位移动画自动关闭 */}
        <MotionConfig reducedMotion="user">
          <App />
          <Toaster />
        </MotionConfig>
      </QueryClientProvider>
    </ErrorBoundary>
  </StrictMode>,
)
