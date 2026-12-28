import { preferredModel, type Inference, type Overview } from './client'

export interface AgentModel {
  id: string
  label: string
  efforts: string[] | null
  effort: string
}
export interface AgentOption extends Inference {
  id: string
  name: string
  models: AgentModel[]
}
type Known = Pick<Overview, 'defaults' | 'agents'>

const names: Record<string, string> = { claude: 'Claude', codex: 'Codex', pi: 'pi' }
// Nodes from before other agents report none, and always run Claude Code.
const claude: AgentOption = {
  id: 'claude',
  name: 'Claude',
  model: 'sonnet',
  effort: 'medium',
  models: ['Opus', 'Sonnet', 'Haiku'].map((label) => ({
    id: label.toLowerCase(),
    label,
    efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
    effort: 'medium',
  })),
}
export const agentName = (id?: string) => names[id || 'claude'] ?? id!
export const agentLimits: Record<string, string> = {
  codex: '在 Codex 沙箱内运行，可写工作目录、可联网，不逐项询问',
  pi: '没有沙箱，会以你的权限直接执行，不逐项询问',
}

// One without models is not installed, or has not answered yet.
export function agentOf(overview: Known, id = 'claude'): AgentOption {
  const found =
    overview.agents?.find((a) => a.id === id) ??
    (id === 'claude' ? claude : { id, name: '', model: '', effort: '', models: [] })
  const own = id === 'claude' ? overview.defaults : found
  return { ...found, name: agentName(id), model: own.model, effort: own.effort }
}

export function newAgent({ defaults, agents }: Known, chosen?: string) {
  if (chosen || defaults.agent) return (chosen || defaults.agent)!
  return !agents?.length || agents.some((a) => a.id === 'claude') ? 'claude' : agents[0].id
}

// Earlier entries win. A model someone used before may since have left the list.
export function inference(
  agent: AgentOption,
  used: (Partial<Inference> | null | undefined)[] = [],
  recorded = '',
): Inference {
  if (agent.id === 'claude') recorded = preferredModel(recorded) ?? ''
  else if (agent.models.length && !agent.models.some((m) => m.id === recorded)) recorded = ''
  const model =
    used.find((u) => u?.model)?.model || recorded || agent.model || agent.models[0]?.id || ''
  const known = agent.models.find((m) => m.id === model)
  const efforts = known?.efforts ?? []
  const fits = (e?: string) => !!e && (!efforts.length || efforts.includes(e))
  const effort =
    [...used.map((u) => u?.effort), agent.effort, known?.effort, efforts[0]].find(fits) || 'medium'
  return { model, effort }
}
