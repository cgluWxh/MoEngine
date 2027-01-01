import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Monitor, Settings, X } from 'lucide-react'
import type { Overview } from '@/chat/client'
import { agentName, newAgent } from '@/chat/agents'
import { Select } from '@/ui/Select'
import { Quota } from './QuotaRing'
import { autoCollapse, setAutoCollapse } from './workbenchStorage'

export function MachinePanel({
  name,
  connection,
  quota,
  quotas = {},
  agents = [],
  defaults,
  onCollapseChange,
  save,
  close,
  settings,
  children,
}: {
  name: string
  connection: string
  quota: Overview['quota']
  quotas?: Overview['quotas']
  agents?: Overview['agents']
  defaults?: Overview['defaults']
  onCollapseChange?: (value: boolean) => void
  save: (value: Overview['defaults']) => Promise<void>
  close: () => void
  settings: () => void
  children?: ReactNode
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [value, setValue] = useState(defaults)
  const [collapse, setCollapse] = useState(autoCollapse)
  const [pending, setPending] = useState(false)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  const others = Object.entries(quotas).filter(([id, q]) => id !== 'claude' && q?.at)
  const first = value && newAgent({ defaults: value, agents })
  const claude = agents.length > 1 ? 'Claude ' : ''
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
    <dialog
      ref={dialog}
      className="machine-panel"
      aria-label="AI 工作台"
      onCancel={close}
      onClick={(e) => {
        if (e.target === e.currentTarget) close()
      }}
    >
      <div className="machine-body">
        <header>
          <Monitor size={20} />
          <div>
            <strong>{name}</strong>
            <small>{connection}</small>
          </div>
          <button
            aria-label="机器设置"
            title="机器设置"
            onClick={() => {
              close()
              settings()
            }}
          >
            <Settings size={18} />
          </button>
          <button aria-label="关闭" onClick={close}>
            <X size={18} />
          </button>
        </header>
        <Quota quota={quota} agent={others.length ? 'Claude' : ''} />
        {others.map(([id, q]) => (
          <Quota key={id} quota={q} agent={agentName(id)} />
        ))}
        {value && (
          <fieldset disabled={pending}>
            <legend>本机对话设置</legend>
            {agents.length > 1 && first && (
              <>
                <label>
                  新对话的助手
                  <Select
                    label="新对话的助手"
                    value={first}
                    placeholder={agentName(first)}
                    disabled={pending}
                    options={agents.map((a) => ({ value: a.id, label: agentName(a.id) }))}
                    onChange={(agent) => void update({ ...value, agent })}
                  />
                </label>
              </>
            )}
            <label>
              {claude}模型
              <Select
                label="模型"
                value={value.model}
                disabled={pending}
                options={['Opus', 'Sonnet', 'Haiku'].map((label) => ({
                  label,
                  value: label.toLowerCase(),
                }))}
                onChange={(model) => void update({ ...value, model })}
              />
            </label>
            <label>
              {claude}推理强度
              <Select
                label="推理强度"
                value={value.effort}
                disabled={pending}
                options={['low', 'medium', 'high', 'xhigh', 'max'].map((v) => ({
                  value: v,
                  label: v[0].toUpperCase() + v.slice(1),
                }))}
                onChange={(effort) => void update({ ...value, effort })}
              />
            </label>
            <label>
              {claude}自动压缩窗口
              <Select
                label="自动压缩窗口"
                value={String(value.autoCompact ?? 400000)}
                disabled={pending}
                options={[
                  { value: '0', label: '跟随 Claude Code' },
                  ...[200, 400, 600, 1000].map((k) => ({
                    value: String(k * 1000),
                    label: `${k}k`,
                  })),
                ]}
                onChange={(v) => void update({ ...value, autoCompact: Number(v) })}
              />
            </label>
            <label>
              电脑上按 Enter 发送
              <input
                type="checkbox"
                role="switch"
                className="send-key-switch"
                checked={!!value.enterSends}
                onChange={(e) => void update({ ...value, enterSends: e.target.checked })}
              />
            </label>
            <small>
              {value.enterSends ? 'Shift+Enter 换行' : 'Shift+Enter 发送'}，手机回车始终换行。
            </small>
            <label>
              上翻对话时自动收起输入框
              <input
                type="checkbox"
                role="switch"
                className="send-key-switch"
                checked={collapse}
                onChange={(e) => {
                  const next = e.target.checked
                  setCollapse(next)
                  setAutoCollapse(next)
                  onCollapseChange?.(next)
                }}
              />
            </label>
            <small>仅此浏览器。滚到底部、点编辑按钮或添加引用时展开。</small>
            {failed && <p role="alert">无法保存，请重试</p>}
          </fieldset>
        )}
        {children}
      </div>
    </dialog>
  )
}
