export interface GroupAutoReplyConfigValue {
  enabled?: boolean
  confidence_threshold?: number | null
  cooldown_seconds?: number | null
  max_replies_per_hour?: number | null
  min_messages_between_replies?: number | null
  min_message_chars?: number | null
  context_messages?: number | null
  judge_model?: string | null
  respect_quiet_hours?: boolean
  allowed_groups?: string[] | null
  denied_groups?: string[] | null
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

    if ("confidence_threshold" in ar) {
      const threshold = parseOptionalNumber(ar.confidence_threshold)
      serializedAR.confidence_threshold =
        threshold !== undefined ? Math.min(1, Math.max(0.5, threshold)) : null
    }
    if ("cooldown_seconds" in ar) {
      const cooldown = parseOptionalNumber(ar.cooldown_seconds)
      serializedAR.cooldown_seconds =
        cooldown !== undefined ? Math.max(0, Math.round(cooldown)) : null
    }
    if ("max_replies_per_hour" in ar) {
      const maxPerHour = parseOptionalNumber(ar.max_replies_per_hour)
      serializedAR.max_replies_per_hour =
        maxPerHour !== undefined
          ? Math.min(60, Math.max(0, Math.round(maxPerHour)))
          : null
    }
    if ("min_messages_between_replies" in ar) {
      const minMsgs = parseOptionalNumber(ar.min_messages_between_replies)
      serializedAR.min_messages_between_replies =
        minMsgs !== undefined
          ? Math.min(200, Math.max(0, Math.round(minMsgs)))
          : null
    }
    if ("min_message_chars" in ar) {
      const minChars = parseOptionalNumber(ar.min_message_chars)
      serializedAR.min_message_chars =
        minChars !== undefined
          ? Math.min(500, Math.max(0, Math.round(minChars)))
          : null
    }
    if ("context_messages" in ar) {
      const ctxMsgs = parseOptionalNumber(ar.context_messages)
      serializedAR.context_messages =
        ctxMsgs !== undefined
          ? Math.min(30, Math.max(0, Math.round(ctxMsgs)))
          : null
    }
    if ("judge_model" in ar) {
      serializedAR.judge_model =
        typeof ar.judge_model === "string" && ar.judge_model.trim() !== ""
          ? ar.judge_model.trim()
          : null
    }
    if (typeof ar.respect_quiet_hours === "boolean") {
      serializedAR.respect_quiet_hours = ar.respect_quiet_hours
    }
    if ("allowed_groups" in ar) {
      const allowed = cleanStringList(ar.allowed_groups)
      serializedAR.allowed_groups = allowed.length > 0 ? allowed : null
    }
    if ("denied_groups" in ar) {
      const denied = cleanStringList(ar.denied_groups)
      serializedAR.denied_groups = denied.length > 0 ? denied : null
    }

    if (
      serializedAR.enabled === true ||
      serializedAR.enabled === false ||
      Object.keys(serializedAR).some((k) => k !== "enabled")
    ) {
      if (serializedAR.enabled === true) {
        // Unmentioned messages must stay in the auto-reply gate instead of
        // falling through to normal full-turn replies.
        out.mention_only = true
      }
      out.auto_reply = serializedAR
    }
  }

  return out
}
