import { useRef, useState } from 'react'
import { X } from 'lucide-react'
import { readState, ignore, type Snapshot, type useStates } from './shared'
import { message } from './client'

type Live = ReturnType<typeof useStates>[number]
import { Modal } from './Modal'

export function StateCards({
  items,
  session,
  remove,
  disabled,
}: {
  items: (Live | Snapshot)[]
  session: string
  remove?: () => void
  disabled: boolean
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [preview, show] = useState(''),
    [error, fail] = useState('')
  async function view(item: Live | Snapshot) {
    try {
      const snapshot = 'json' in item ? item : await readState(item)
      show(JSON.stringify(JSON.parse(snapshot.json), null, 2))
      dialog.current?.showModal()
    } catch (e) {
      fail(message(e))
    }
  }
  if (!items.length) return null
  return (
    <>
      {items.map((item) => (
          <div className="attachment app-state" key={item.instance}>
            <button className="card-preview" onClick={() => void view(item)}>
              <strong>应用状态 · {item.title}</strong>
              <span>
                {'json' in item ? '已固定' : '发送时读取'}
                {'writable' in item && !item.writable ? ' · 只读' : ''}
              </span>
            </button>
            <button
              disabled={disabled}
              className="remove-part"
              title="移除应用状态"
              onClick={() => {
                fail('')
                if ('json' in item) remove?.()
                else void ignore(session, item).catch((e) => fail(message(e)))
              }}
            >
              <X size={13} />
            </button>
          </div>
      ))}
      {error && <p className="z-error">{error}</p>}
      <Modal className="attachment-preview" ref={dialog}>
        <button title="关闭预览" onClick={() => dialog.current?.close()}>
          <X size={16} />
        </button>
        <pre>{preview}</pre>
      </Modal>
    </>
  )
}
