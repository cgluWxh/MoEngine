import { revokeTest, useTests, type TestCard } from './shared'
export function TestScene({
  card,
  change,
  disabled,
}: {
  card?: TestCard
  change: (next?: TestCard) => void
  disabled: boolean
}) {
  if (!card) return null
  return (
    <fieldset className="related-actions" disabled={disabled}>
      <strong>
        测试现场 · {card.title} / {card.tool.name}
      </strong>
      <small>
        {card.control
          ? '仅此对话和页面，最长 30 分钟。刷新或关闭后需重新邀请。'
          : card.readable
            ? '仅发送当前状态快照，不授予操作权限。'
            : '此页面没有可分享的状态，默认不授权。'}
      </small>
      <label>
        <input
          type="checkbox"
          checked={card.control}
          onChange={(e) => change({ ...card, control: e.target.checked })}
        />
        允许操作此页面（含执行 JS、读取未保存正文和调用应用接口）
      </label>
      <button type="button" onClick={() => change()}>
        移除测试现场
      </button>
    </fieldset>
  )
}
export function ActiveTests({ session }: { session: string }) {
  const { active } = useTests(session)
  return (
    <>
      {active.map(([token, g]) => (
        <button type="button" key={token} onClick={() => revokeTest(token)}>
          撤销页面操作 · {g.frame.title}
        </button>
      ))}
    </>
  )
}
