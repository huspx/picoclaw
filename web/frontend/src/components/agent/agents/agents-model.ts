import type {
  AgentConfigItem,
  AgentModelConfig,
  AgentRefSummary,
  AgentsConfigResponse,
  DispatchRule,
  UpdateAgentsPayload,
} from "@/api/agents"

const VALID_ID_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/
const INVALID_CHARS_RE = /[^a-z0-9_-]+/g

export function normalizeAgentId(id: string): string {
  const trimmed = id.trim()
  if (!trimmed) return "main"
  const lower = trimmed.toLowerCase()
  if (VALID_ID_RE.test(lower)) return lower
  const cleaned = lower
    .replace(INVALID_CHARS_RE, "-")
    .replace(/^-+/, "")
    .replace(/-+$/, "")
    .slice(0, 64)
  return cleaned || "main"
}

export type SubagentAllowMode = "none" | "all" | "selected"

export interface AgentFormRow {
  uid: string
  id: string
  default: boolean
  name: string
  workspace: string
  modelPrimary: string
  modelFallbacksText: string
  skills: string[]
  customSkillInput: string
  subagentMode: SubagentAllowMode
  subagentAllowAgents: string[]
  subagentModelPrimary: string
  subagentModelFallbacksText: string
}

export type MentionedFilter = "any" | "true" | "false"

export interface DispatchRuleFormRow {
  uid: string
  name: string
  agent: string
  channel: string
  account: string
  space: string
  chat: string
  topic: string
  sender: string
  mentioned: MentionedFilter
  sessionDimensionsText: string
}

function splitList(raw: string): string[] {
  return raw
    .split(/[\n,]/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

function unpackModel(model?: string | AgentModelConfig): {
  primary: string
  fallbacksText: string
} {
  if (!model) return { primary: "", fallbacksText: "" }
  if (typeof model === "string") {
    return { primary: model, fallbacksText: "" }
  }
  return {
    primary: model.primary ?? "",
    fallbacksText: (model.fallbacks ?? []).join("\n"),
  }
}

function packModel(
  primary: string,
  fallbacksText: string,
): string | AgentModelConfig | undefined {
  const p = primary.trim()
  const fbs = splitList(fallbacksText)
  if (!p && fbs.length === 0) return undefined
  if (fbs.length === 0) return p
  return { primary: p || undefined, fallbacks: fbs }
}

function packModelObject(
  primary: string,
  fallbacksText: string,
): AgentModelConfig | undefined {
  const p = primary.trim()
  const fbs = splitList(fallbacksText)
  if (!p && fbs.length === 0) return undefined
  return {
    primary: p || undefined,
    fallbacks: fbs.length > 0 ? fbs : undefined,
  }
}

export function agentsResponseToDraft(res: AgentsConfigResponse): {
  agents: AgentFormRow[]
  rules: DispatchRuleFormRow[]
} {
  const agents = (res.agents ?? []).map((item, idx): AgentFormRow => {
    const model = unpackModel(item.model)
    const subModel = unpackModel(item.subagents?.model)
    const allow = item.subagents?.allow_agents ?? []
    const subagentMode: SubagentAllowMode = allow.includes("*")
      ? "all"
      : allow.length > 0
        ? "selected"
        : "none"
    return {
      uid: `agent-${idx}-${item.id || "new"}`,
      id: item.id ?? "",
      default: Boolean(item.default),
      name: item.name ?? "",
      workspace: item.workspace ?? "",
      modelPrimary: model.primary,
      modelFallbacksText: model.fallbacksText,
      skills: [...(item.skills ?? [])],
      customSkillInput: "",
      subagentMode,
      subagentAllowAgents: allow.filter((a) => a !== "*"),
      subagentModelPrimary: subModel.primary,
      subagentModelFallbacksText: subModel.fallbacksText,
    }
  })

  const rules = (res.dispatch_rules ?? []).map(
    (rule, idx): DispatchRuleFormRow => ({
      uid: `rule-${idx}-${rule.agent || "new"}`,
      name: rule.name ?? "",
      agent: rule.agent ?? "",
      channel: rule.when?.channel ?? "",
      account: rule.when?.account ?? "",
      space: rule.when?.space ?? "",
      chat: rule.when?.chat ?? "",
      topic: rule.when?.topic ?? "",
      sender: rule.when?.sender ?? "",
      mentioned:
        rule.when?.mentioned === true
          ? "true"
          : rule.when?.mentioned === false
            ? "false"
            : "any",
      sessionDimensionsText: (rule.session_dimensions ?? []).join(", "),
    }),
  )

  return { agents, rules }
}

export function draftToUpdatePayload(
  agents: AgentFormRow[],
  rules: DispatchRuleFormRow[],
): UpdateAgentsPayload {
  const outAgents: AgentConfigItem[] = agents.map((row) => {
    const item: AgentConfigItem = {
      id: row.id.trim(),
    }
    if (row.default) item.default = true
    if (row.name.trim()) item.name = row.name.trim()
    if (row.workspace.trim()) item.workspace = row.workspace.trim()
    const model = packModel(row.modelPrimary, row.modelFallbacksText)
    if (model !== undefined) item.model = model
    if (row.skills.length > 0) item.skills = [...new Set(row.skills)]

    const subModel = packModelObject(
      row.subagentModelPrimary,
      row.subagentModelFallbacksText,
    )
    const allowAgents =
      row.subagentMode === "all"
        ? ["*"]
        : row.subagentMode === "selected"
          ? row.subagentAllowAgents.map((a) => a.trim()).filter(Boolean)
          : []
    if (allowAgents.length > 0 || subModel) {
      item.subagents = {
        allow_agents: allowAgents.length > 0 ? allowAgents : undefined,
        model: subModel,
      }
    }
    return item
  })

  const outRules: DispatchRule[] = rules.map((row) => {
    const rule: DispatchRule = {
      agent: row.agent.trim(),
      when: {},
    }
    if (row.name.trim()) rule.name = row.name.trim()
    if (row.channel.trim()) rule.when.channel = row.channel.trim()
    if (row.account.trim()) rule.when.account = row.account.trim()
    if (row.space.trim()) rule.when.space = row.space.trim()
    if (row.chat.trim()) rule.when.chat = row.chat.trim()
    if (row.topic.trim()) rule.when.topic = row.topic.trim()
    if (row.sender.trim()) rule.when.sender = row.sender.trim()
    if (row.mentioned === "true") rule.when.mentioned = true
    if (row.mentioned === "false") rule.when.mentioned = false
    const dims = splitList(row.sessionDimensionsText)
    if (dims.length > 0) rule.session_dimensions = dims
    return rule
  })

  return {
    agents: outAgents,
    dispatch_rules: outRules,
  }
}

export function validateAgentsDraft(
  agents: AgentFormRow[],
  rules: DispatchRuleFormRow[],
  references: Record<string, AgentRefSummary> = {},
): string[] {
  const errors: string[] = []
  const validIDs = new Set<string>()
  let defaultCount = 0

  if (agents.length === 0) {
    validIDs.add("main")
  } else {
    const seen = new Map<string, string>()
    for (let i = 0; i < agents.length; i++) {
      const row = agents[i]
      const rawID = row.id.trim()
      if (!rawID) {
        errors.push(`agents.list[${i}].id is required`)
        continue
      }
      const norm = normalizeAgentId(rawID)
      const prev = seen.get(norm)
      if (prev) {
        errors.push(`agents.list[${i}].id "${rawID}" duplicates "${prev}"`)
      } else {
        seen.set(norm, rawID)
      }
      validIDs.add(norm)
      if (row.default) defaultCount += 1
    }
    if (defaultCount > 1) {
      errors.push("Multiple default agents are not allowed")
    }
  }

  for (const [refID, summary] of Object.entries(references)) {
    const channels = summary.channels ?? []
    if (channels.length > 0 && !validIDs.has(normalizeAgentId(refID))) {
      errors.push(
        `Agent "${refID}" is still referenced by channel(s): ${channels.join(", ")}`,
      )
    }
  }

  for (let i = 0; i < rules.length; i++) {
    const rule = rules[i]
    const target = rule.agent.trim()
    if (!target) {
      errors.push(`Rule #${i + 1}: target agent is required`)
    } else if (!validIDs.has(normalizeAgentId(target))) {
      errors.push(`Rule #${i + 1}: unknown target agent "${target}"`)
    }
    const hasCondition =
      rule.channel.trim() !== "" ||
      rule.account.trim() !== "" ||
      rule.space.trim() !== "" ||
      rule.chat.trim() !== "" ||
      rule.topic.trim() !== "" ||
      rule.sender.trim() !== "" ||
      rule.mentioned !== "any"
    if (!hasCondition) {
      errors.push(`Rule #${i + 1}: at least one match condition is required`)
    }
  }

  return errors
}
