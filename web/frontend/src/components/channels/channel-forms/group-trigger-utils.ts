export interface GroupAutoReplyConfigValue {
  enabled?: boolean
  confidence_threshold?: number
  cooldown_seconds?: number
  max_replies_per_hour?: number
  min_messages_between_replies?: number
  min_message_chars?: number
  context_messages?: number
  judge_model?: string
  respect_quiet_hours?: boolean
  allowed_groups?: string[]
  denied_groups?: string[]
}

export interface GroupTriggerConfigValue {
  mention_only?: boolean
  prefixes?: string[]
  auto_reply?: GroupAutoReplyConfigValue
}

function asObj(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {}
}

function cleanStringList(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value
    .filter((item): item is string => typeof item === "string")
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

function parseOptionalNumber(value: unknown): number | undefined {
  if (typeof value === "number" && Number.isFinite(value)) return value
  if (typeof value === "string" && value.trim() !== "") {
    const parsed = Number(value)
    if (Number.isFinite(parsed)) return parsed
  }
  return undefined
}

export function serializeGroupTriggerConfig(value: unknown): unknown {
  const gt = asObj(value)
  if (Object.keys(gt).length === 0) return value

  const out: Record<string, unknown> = {}
  if (typeof gt.mention_only === "boolean") {
    out.mention_only = gt.mention_only
  }
  if (gt.prefixes !== undefined) {
    out.prefixes = cleanStringList(gt.prefixes)
  }

  if (gt.auto_reply !== undefined) {
    const ar = asObj(gt.auto_reply)
    const serializedAR: GroupAutoReplyConfigValue = {}
    if (ar.enabled === true) {
      serializedAR.enabled = true
    } else if (ar.enabled === false) {
      serializedAR.enabled = false
    }

    const threshold = parseOptionalNumber(ar.confidence_threshold)
    if (threshold !== undefined) {
      serializedAR.confidence_threshold = Math.min(1, Math.max(0.5, threshold))
    }
    const cooldown = parseOptionalNumber(ar.cooldown_seconds)
    if (cooldown !== undefined) {
      serializedAR.cooldown_seconds = Math.max(0, Math.round(cooldown))
    }
    const maxPerHour = parseOptionalNumber(ar.max_replies_per_hour)
    if (maxPerHour !== undefined) {
      serializedAR.max_replies_per_hour = Math.min(
        60,
        Math.max(0, Math.round(maxPerHour)),
      )
    }
    const minMsgs = parseOptionalNumber(ar.min_messages_between_replies)
    if (minMsgs !== undefined) {
      serializedAR.min_messages_between_replies = Math.min(
        200,
        Math.max(0, Math.round(minMsgs)),
      )
    }
    const minChars = parseOptionalNumber(ar.min_message_chars)
    if (minChars !== undefined) {
      serializedAR.min_message_chars = Math.min(
        500,
        Math.max(0, Math.round(minChars)),
      )
    }
    const ctxMsgs = parseOptionalNumber(ar.context_messages)
    if (ctxMsgs !== undefined) {
      serializedAR.context_messages = Math.min(
        30,
        Math.max(0, Math.round(ctxMsgs)),
      )
    }
    if (typeof ar.judge_model === "string" && ar.judge_model.trim() !== "") {
      serializedAR.judge_model = ar.judge_model.trim()
    }
    if (typeof ar.respect_quiet_hours === "boolean") {
      serializedAR.respect_quiet_hours = ar.respect_quiet_hours
    }
    const allowed = cleanStringList(ar.allowed_groups)
    if (allowed.length > 0) {
      serializedAR.allowed_groups = allowed
    }
    const denied = cleanStringList(ar.denied_groups)
    if (denied.length > 0) {
      serializedAR.denied_groups = denied
    }

    if (
      serializedAR.enabled === true ||
      serializedAR.enabled === false ||
      Object.keys(serializedAR).some((k) => k !== "enabled")
    ) {
      out.auto_reply = serializedAR
    }
  }

  return out
}
