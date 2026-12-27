import { requestJson } from "@/api/http"

export interface AgentModelConfig {
  primary?: string
  fallbacks?: string[]
}

export interface SubagentsConfig {
  allow_agents?: string[]
  model?: AgentModelConfig
}

export interface AgentConfigItem {
  id: string
  default?: boolean
  name?: string
  workspace?: string
  model?: string | AgentModelConfig
  skills?: string[]
  subagents?: SubagentsConfig
}

export interface DispatchSelector {
  channel?: string
  account?: string
  space?: string
  chat?: string
  topic?: string
  sender?: string
  mentioned?: boolean
}

export interface DispatchRule {
  name?: string
  agent: string
  when: DispatchSelector
  session_dimensions?: string[]
}

export interface AgentRefSummary {
  channels: string[]
  dispatch_rules: string[]
}

export interface AgentsDefaultsSummary {
  workspace: string
  model_name: string
  model_fallbacks: string[]
}

export interface AgentsConfigResponse {
  agents: AgentConfigItem[]
  implicit_main: boolean
  defaults: AgentsDefaultsSummary
  dispatch_rules: DispatchRule[]
  references: Record<string, AgentRefSummary>
}

export interface UpdateAgentsPayload {
  agents: AgentConfigItem[]
  dispatch_rules: DispatchRule[]
}

export function getAgentsConfig(): Promise<AgentsConfigResponse> {
  return requestJson<AgentsConfigResponse>("/api/agents")
}

export function updateAgentsConfig(
  payload: UpdateAgentsPayload,
): Promise<AgentsConfigResponse> {
  return requestJson<AgentsConfigResponse>("/api/agents", {
    method: "PUT",
    body: JSON.stringify(payload),
  })
}
