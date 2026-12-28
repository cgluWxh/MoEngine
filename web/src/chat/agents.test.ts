import { expect, test } from 'vitest'
import { agentOf, inference, newAgent } from './agents'

const defaults = { model: 'opus', effort: 'max', autoCompact: 400000 }
const codex = {
  id: 'codex',
  name: 'Codex',
  model: 'gpt-a',
  effort: 'low',
  models: [
    { id: 'gpt-a', label: 'A', efforts: ['low', 'high'], effort: 'low' },
    { id: 'gpt-b', label: 'B', efforts: ['none'], effort: 'none' },
  ],
}
const claude = { ...agentOf({ defaults }), model: 'sonnet', effort: 'medium' }

test('a node without other agents keeps running Claude', () => {
  expect(newAgent({ defaults })).toBe('claude')
  expect(inference(agentOf({ defaults }))).toEqual({ model: 'opus', effort: 'max' })
  expect(inference(agentOf({ defaults }), [], 'claude-haiku-4-5')).toEqual({
    model: 'haiku',
    effort: 'max',
  })
})

test('new conversations follow the draft, then the default, then what is installed', () => {
  const both = { defaults: { ...defaults, agent: 'codex' }, agents: [claude, codex] }
  expect(newAgent(both, 'pi')).toBe('pi')
  expect(newAgent(both)).toBe('codex')
  expect(newAgent({ defaults, agents: [claude, codex] })).toBe('claude')
  expect(newAgent({ defaults, agents: [codex] })).toBe('codex')
})

test('model and effort stay within what the agent offers', () => {
  const agent = agentOf({ defaults, agents: [claude, codex] }, 'codex')
  expect(inference(agent)).toEqual({ model: 'gpt-a', effort: 'low' })
  expect(inference(agent, [{ model: 'gpt-b' }, { model: 'gpt-a', effort: 'high' }])).toEqual({
    model: 'gpt-b',
    effort: 'none',
  })
  expect(inference(agent, [], 'gone').model).toBe('gpt-a')
  expect(inference(agent, [{ model: 'gone', effort: 'xhigh' }])).toEqual({
    model: 'gone',
    effort: 'xhigh',
  })
})

test('an agent that has not answered offers no model', () => {
  const agent = agentOf({ defaults, agents: [claude] }, 'codex')
  expect(agent.name).toBe('Codex')
  expect(inference(agent).model).toBe('')
  expect(inference(agent, [], 'gpt-a').model).toBe('gpt-a')
})
