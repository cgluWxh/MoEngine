import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MotionConfig } from 'motion/react'
import { App } from './App'
import { ApiError } from './api/client'
import { ErrorBoundary } from './ui/ErrorBoundary'
import { Notices } from './ui/Notices'
import { Toaster } from './ui/toast'
import './index.css'

// Suppress Safari's input focus zoom. Don't cap pinch zoom on other platforms.
const ios =
  /iPhone|iPad|iPod/.test(navigator.userAgent) ||
  (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
if (ios) {
  const viewport = document.querySelector<HTMLMetaElement>('meta[name="viewport"]')
  if (viewport) viewport.content += ', maximum-scale=1'
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 3000,
      // 4xx 是确定的结果（没权限、不存在），不重试
      retry: (count, err) =>
        !(err instanceof ApiError && err.status >= 400 && err.status < 500) && count < 2,
    },
  },
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        {/* 系统设置了“减少动态效果”时，位移动画自动关闭 */}
        <MotionConfig reducedMotion="user">
          <App />
          <Toaster />
          <Notices />
        </MotionConfig>
      </QueryClientProvider>
    </ErrorBoundary>
  </StrictMode>,
)
