export interface FeishuBotInboundRule {
  chat_id: string
  sender_open_id: string
}

export interface FeishuBotInbound {
  enabled: boolean
  rules: FeishuBotInboundRule[]
}

export function feishuBotInbound(value: unknown): FeishuBotInbound {
  const config =
    value && typeof value === "object"
      ? (value as Partial<FeishuBotInbound>)
      : {}
  return {
    enabled: config.enabled === true,
    rules: Array.isArray(config.rules) ? config.rules : [],
  }
}

export function validFeishuBotInbound(value: unknown): boolean {
  const { enabled, rules } = feishuBotInbound(value)
  if (enabled && rules.length === 0) return false
  const seen = new Set<string>()
  for (const rule of rules) {
    if (
      !rule ||
      typeof rule.chat_id !== "string" ||
      typeof rule.sender_open_id !== "string" ||
      !rule.chat_id ||
      !rule.sender_open_id ||
      rule.chat_id === "[NOT_HERE]" ||
      rule.sender_open_id === "[NOT_HERE]" ||
      /[\p{White_Space}*]/u.test(rule.chat_id) ||
      /[\p{White_Space}*]/u.test(rule.sender_open_id)
    )
      return false
    const pair = JSON.stringify([rule.chat_id, rule.sender_open_id])
    if (seen.has(pair)) return false
    seen.add(pair)
  }
  return true
}
