import { useEffect, useMemo, useRef, useState } from 'react'
import { ArrowDown } from 'lucide-react'
import { parseAnsiLines, type AnsiSpan } from '@/api/ansi'
import { cn } from '@/ui/cn'

/** 运行日志的一行：时间 来源 内容。 */
const lineRe = /^(\d{4}-\d{2}-\d{2}T(\d{2}:\d{2}:\d{2})\.\d+\S*) (out|err|moe) (.*)$/s

const sourceTone: Record<string, string> = { out: 'text-log-ink', err: 'font-bold text-[#ff7d97]', moe: 'text-[#e995af]' }

function Spans({ spans }: { spans: AnsiSpan[] }) {
  return (
    <>
      {spans.map((span, i) => {
        const { fg, bg, bold, dim, italic, underline } = span.style
        const plain = !fg && !bg && !bold && !dim && !italic && !underline
        if (plain) return span.text
        return (
          <span
            key={i}
            style={{ color: fg, backgroundColor: bg }}
            className={cn(bold && 'font-bold', dim && 'opacity-60', italic && 'italic', underline && 'underline')}
          >
            {span.text}
          </span>
        )
      })}
    </>
  )
}

interface Row {
  time?: string
  source?: string
  spans: AnsiSpan[]
}

function Line({ row }: { row: Row }) {
  if (!row.source) return <div><Spans spans={row.spans} /></div>
  return (
    <div className={cn('flex gap-2 border-l-2 pl-1.5', row.source === 'err' ? 'border-[#ff6b88] bg-[#ff6b88]/15' : 'border-transparent')}>
      <span className="shrink-0 text-white/35 select-none">{row.time}</span>
      <span className={cn('shrink-0 w-7 select-none', sourceTone[row.source])}>{row.source}</span>
      <span className={cn('min-w-0', row.source === 'err' && 'text-[#ffb8c6]')}>
        <Spans spans={row.spans} />
      </span>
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

  const raw = lines ?? (text ? text.replace(/\n$/, '').split('\n') : [])
  // 先拆出运行日志每行的“时间 来源”前缀，再把内容按 ANSI 转义码解析成带颜色的片段（颜色跨行延续）。
  const rows = useMemo<Row[]>(() => {
    const matches = raw.map((line) => lineRe.exec(line))
    const parsed = parseAnsiLines(raw.map((line, i) => (matches[i] ? matches[i]![4] : line)))
    return parsed.map((spans, i) => ({ time: matches[i]?.[2], source: matches[i]?.[3], spans }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lines, text])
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
        {rows.length === 0 ? <span className="text-white/40">{empty}</span> : rows.map((row, i) => <Line key={i} row={row} />)}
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
