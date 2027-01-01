import { useRef } from 'react'
import { X } from 'lucide-react'
import { Modal } from './Modal'
import { revokeTest, useTests, type TestCard } from './shared'

type Grants = ReturnType<typeof useTests>['active']

// Cards for the page a repair is about: one prepared with this message, and
// those the conversation may already operate. What operating means is explained
// where it is turned on; the card only shows whether it is on.
export function TestCards({
  card,
  change,
  active = [],
  disabled,
}: {
  card?: TestCard
  change: (next?: TestCard) => void
  active?: Grants
  disabled: boolean
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  return (
    <>
      {active.map(([token, g]) => (
        <div className="attachment app-state granted" key={token}>
          <div className="card-preview">
            <strong>
              {g.reference ? '已邀请' : '正在测试'} · {g.frame.title}
            </strong>
            <span>
              可操作至{' '}
              {new Date(g.until).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}
            </span>
          </div>
          <button className="remove-part" title="撤销页面操作" onClick={() => revokeTest(token)}>
            <X size={13} />
          </button>
        </div>
      ))}
      {card && (
        <div className={`attachment app-state${card.control ? ' granted' : ''}`}>
          <button className="card-preview" onClick={() => dialog.current?.showModal()}>
            <strong>测试现场 · {card.title}</strong>
            <span>
              {card.control
                ? '允许操作此页面'
                : card.readable
                  ? '仅附带状态，点按设置'
                  : '未授权，点按设置'}
            </span>
          </button>
          <button
            className="remove-part"
            title="移除测试现场"
            disabled={disabled}
            onClick={() => change()}
          >
            <X size={13} />
          </button>
          <Modal className="attachment-preview test-scene" ref={dialog} aria-label="测试现场">
            <button title="关闭" onClick={() => dialog.current?.close()}>
              <X size={16} />
            </button>
            <strong>测试现场 · {card.title}</strong>
            <p>
              {card.readable
                ? `默认只随消息附带页面当前的状态，方便 AI 了解 ${card.tool.name} 的问题。`
                : `${card.tool.name} 没有可附带的状态。`}
            </p>
            <p>允许操作后，这个对话中的 AI 可以在此页面：</p>
            <ul>
              <li>执行 JS</li>
              <li>读取未保存的正文</li>
              <li>调用应用接口</li>
            </ul>
            <p>
              只对这个对话和这个页面有效，最长 30 分钟，可随时撤销。刷新或关闭页面后需重新邀请。
            </p>
            <button
              className={card.control ? '' : 'z-primary'}
              disabled={disabled}
              onClick={() => {
                change({ ...card, control: !card.control })
                dialog.current?.close()
              }}
            >
              {card.control ? '取消允许' : '允许操作此页面'}
            </button>
          </Modal>
        </div>
      )}
    </>
  )
}
