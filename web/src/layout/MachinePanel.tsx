import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Monitor, Settings, X } from 'lucide-react'
import type { Overview } from '@/chat/client'
import { Select } from '@/ui/Select'
import { Quota } from './QuotaRing'

export function MachinePanel({ name, connection, quota, defaults, save, close, settings, children }: {
  name: string
  connection: string
  quota: Overview['quota']
  defaults?: Overview['defaults']
  save: (value: Overview['defaults']) => Promise<void>
  close: () => void
  settings: () => void
  children?: ReactNode
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [value, setValue] = useState(defaults)
  const [pending, setPending] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  async function update(next: Overview['defaults']) {
    setPending(true)
    setFailed(false)
    try {
      await save(next)
      setValue(next)
    } catch {
      setFailed(true)
    } finally {
      setPending(false)
    }
  }
  return (
    <dialog ref={dialog} className="machine-panel" aria-label="AI 工作台" onCancel={close}
      onClick={(e) => { if (e.target === e.currentTarget) close() }}>
      <div className="machine-body">
        <header>
          <Monitor size={20} />
          <div><strong>{name}</strong><small>{connection}</small></div>
          <button aria-label="机器设置" title="机器设置" onClick={() => { close(); settings() }}><Settings size={18} /></button>
          <button aria-label="关闭" onClick={close}><X size={18} /></button>
        </header>
        <Quota quota={quota} />
        {value && <fieldset disabled={pending}>
          <legend>本机对话设置</legend>
          <label>模型
            <Select
              label="模型"
              value={value.model}
              disabled={pending}
              options={['Opus', 'Sonnet', 'Haiku'].map(label => ({ label, value: label.toLowerCase() }))}
              onChange={model => void update({ ...value, model })}
            />
          </label>
          <label>推理强度<select value={value.effort} onChange={e => void update({ ...value, effort: e.target.value })}>
            {['low', 'medium', 'high', 'xhigh', 'max'].map(v => <option key={v} value={v}>{v[0].toUpperCase() + v.slice(1)}</option>)}
          </select></label>
          <label>自动压缩窗口<select value={value.autoCompact ?? 400000}
            onChange={e => void update({ ...value, autoCompact: Number(e.target.value) })}>
            <option value={0}>跟随 Claude Code</option>
            {[200, 400, 600, 1000].map(k => <option key={k} value={k * 1000}>{k}k</option>)}
          </select></label>
          {failed && <p role="alert">无法保存，请重试</p>}
        </fieldset>}
        {children}
      </div>
    </dialog>
  )
}
