import { useState } from 'react'
import { parseAnsiLines } from '@/api/ansi'
import type { Answer, Ask } from './client'

// Written for a terminal, where they may be coloured.
const plain = (text: string) =>
  parseAnsiLines(text.split('\n'))
    .map((line) => line.map((part) => part.text).join(''))
    .join('\n')

function Question({ ask, answer }: { ask: Ask; answer: (a: Answer) => Promise<void> }) {
  const [text, setText] = useState(ask.text ?? '')
  const [sending, setSending] = useState(false)
  const reply = (a: Omit<Answer, 'id'>) => {
    setSending(true)
    void answer({ id: ask.id, ...a }).finally(() => setSending(false))
  }
  const cancel = (
    <button type="button" onClick={() => reply({ cancelled: true })}>
      取消
    </button>
  )
  return (
    <form
      className="z-question"
      aria-label="等你回答"
      onSubmit={(e) => {
        e.preventDefault()
        reply({ value: text })
      }}
    >
      <p>{plain(ask.title)}</p>
      {ask.message && <p>{plain(ask.message)}</p>}
      {ask.kind === 'input' && (
        <input
          aria-label="回答"
          value={text}
          placeholder={ask.placeholder}
          onChange={(e) => setText(e.target.value)}
        />
      )}
      {ask.kind === 'editor' && (
        <textarea
          aria-label="回答"
          rows={6}
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
      )}
      <fieldset disabled={sending}>
        {ask.kind === 'select' && (
          <>
            {ask.options?.map((option, i) => (
              <button key={i} type="button" onClick={() => reply({ value: option })}>
                {plain(option)}
              </button>
            ))}
            {cancel}
          </>
        )}
        {ask.kind === 'confirm' && (
          <>
            <button type="button" onClick={() => reply({ confirmed: true })}>
              是
            </button>
            <button type="button" onClick={() => reply({ confirmed: false })}>
              否
            </button>
          </>
        )}
        {(ask.kind === 'input' || ask.kind === 'editor') && (
          <>
            <button>提交</button>
            {cancel}
          </>
        )}
      </fieldset>
    </form>
  )
}

export function Questions(props: { asks: Ask[]; answer: (a: Answer) => Promise<void> }) {
  return props.asks.map((ask) => <Question key={ask.id} ask={ask} answer={props.answer} />)
}
