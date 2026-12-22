import { Component, type ErrorInfo, type ReactNode } from 'react'
import { Button } from './Button'
import { copyText } from './misc'

/** 页面出错时把错误和堆栈直接显示出来（不用打开开发者工具，手机上也能看），可以一键复制。 */
export class ErrorBoundary extends Component<
  { children: ReactNode },
  { error: Error | null; info: string }
> {
  state = { error: null as Error | null, info: '' }

  static getDerivedStateFromError(error: Error) {
    return { error }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    this.setState({ info: info.componentStack ?? '' })
    console.error(error, info.componentStack)
  }

  render() {
    const { error, info } = this.state
    if (!error) return this.props.children
    const detail = `${error.name}: ${error.message}\n\n${error.stack ?? ''}\n\n组件栈:${info}\n\n${navigator.userAgent}\n${location.href}`
    return (
      <div className="mx-auto max-w-2xl space-y-4 p-6">
        <h1 className="text-xl font-extrabold">页面出错了</h1>
        <p className="text-sm text-ink-soft">{error.message}</p>
        <details open className="rounded-2xl border border-line bg-surface p-4 shadow-card">
          <summary className="cursor-pointer text-sm font-semibold">错误详情</summary>
          <pre className="mt-3 max-h-80 overflow-auto text-xs break-words whitespace-pre-wrap text-ink-soft">
            {detail}
          </pre>
        </details>
        <div className="flex gap-2">
          <Button variant="primary" onClick={() => location.reload()}>
            重新加载
          </Button>
          <Button onClick={() => copyText(detail)}>复制错误详情</Button>
        </div>
      </div>
    )
  }
}
