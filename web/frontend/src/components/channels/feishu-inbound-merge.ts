export interface FeishuInboundMerge {
  enabled: boolean
  quiet_ms: number
  max_wait_ms: number
  max_messages: number
}

export function feishuInboundMerge(value: unknown): FeishuInboundMerge {
  const raw =
    value && typeof value === "object" && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : {}
  return {
    enabled: raw.enabled === true,
    quiet_ms: typeof raw.quiet_ms === "number" ? raw.quiet_ms : 1500,
    max_wait_ms: typeof raw.max_wait_ms === "number" ? raw.max_wait_ms : 5000,
    max_messages: typeof raw.max_messages === "number" ? raw.max_messages : 10,
  }
}

export function validFeishuInboundMerge(value: unknown): boolean {
  const { quiet_ms, max_wait_ms, max_messages } = feishuInboundMerge(value)
  return (
    Number.isInteger(quiet_ms) &&
    Number.isInteger(max_wait_ms) &&
    Number.isInteger(max_messages) &&
    quiet_ms >= 200 &&
    quiet_ms <= max_wait_ms &&
    max_wait_ms <= 10000 &&
    max_messages >= 2 &&
    max_messages <= 20
  )
}
