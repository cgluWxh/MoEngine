import { useEffect, useRef, useState } from 'react'
import { ArrowDown } from 'lucide-react'
import { cn } from '@/ui/cn'

/** 运行日志的一行：时间 来源 内容。 */
const lineRe = /^(\d{4}-\d{2}-\d{2}T(\d{2}:\d{2}:\d{2})\.\d+\S*) (out|err|moe) (.*)$/s

const sourceTone: Record<string, string> = { out: 'text-log-ink', err: 'text-[#f3a3b4]', moe: 'text-[#e995af]' }

function Line({ text }: { text: string }) {
  const m = lineRe.exec(text)
  if (!m) return <div>{text}</div>
  return (
    <div className="flex gap-2">
      <span className="shrink-0 text-white/35 select-none">{m[2]}</span>
      <span className={cn('shrink-0 w-7 select-none', sourceTone[m[3]])}>{m[3]}</span>
      <span className={cn('min-w-0', m[3] === 'err' && 'text-[#f3a3b4]')}>{m[4]}</span>
    </div>
  )
}

/**
 * 日志框：停在底部时新内容自动滚动；往上翻之后停止跟随，出现“回到底部”。
 * lines 是运行日志（逐行）；text 是部署日志（一整段）。
 */
export function LogView({ lines, text, wrap = true, empty = '（暂无日志）', className }: { lines?: string[]; text?: string; wrap?: boolean; empty?: string; className?: string }) {
  const box = useRef<HTMLDivElement>(null)
  const [stuck, setStuck] = useState(true)
  const size = lines ? lines.length : (text?.length ?? 0)

  useEffect(() => {
    const el = box.current
    if (el && stuck) el.scrollTop = el.scrollHeight
  }, [size, stuck])

  const rows = lines ?? (text ? text.replace(/\n$/, '').split('\n') : [])
  return (
    <div className={cn('relative', className)}>
      <div
        ref={box}
        onScroll={(e) => {
          const el = e.currentTarget
          setStuck(el.scrollTop + el.clientHeight >= el.scrollHeight - 24)
        }}
        className={cn('log-scroll h-full overflow-auto rounded-2xl bg-log-bg p-3.5 font-mono text-xs leading-[1.6] text-log-ink', wrap ? 'break-words whitespace-pre-wrap' : 'whitespace-pre')}
      >
        {rows.length === 0 ? <span className="text-white/40">{empty}</span> : rows.map((row, i) => <Line key={i} text={row} />)}
      </div>
      {!stuck && (
        <button
          type="button"
          onClick={() => setStuck(true)}
          className="absolute right-3 bottom-3 inline-flex cursor-pointer items-center gap-1 rounded-full bg-white/90 px-3 py-1.5 text-xs font-semibold text-ink shadow-lift transition active:scale-95"
        >
          <ArrowDown className="size-3.5" />
          回到底部
        </button>
      )}
    </div>
  )
}
