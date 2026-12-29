export function parseEvolutionReceivers(raw: string): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const part of raw.split(/[\n,]+/)) {
    const trimmed = part.trim()
    if (trimmed === "") {
      continue
    }
    const key = trimmed.toLowerCase()
    if (seen.has(key)) {
      continue
    }
    seen.add(key)
    out.push(trimmed)
  }
  return out
}

export function buildEvolutionReceiversPatch(raw: string): string[] | null {
  const parsed = parseEvolutionReceivers(raw)
  return parsed.length > 0 ? parsed : null
}

export function canConfirmEvolutionRollback(
  preview: { drifted: boolean } | null,
  forceChecked: boolean,
  busy: boolean,
): boolean {
  if (!preview || busy) {
    return false
  }
  if (preview.drifted && !forceChecked) {
    return false
  }
  return true
}

export function formatEvolutionReceiverList(value: unknown): string {
  if (Array.isArray(value)) {
    return value
      .filter((item): item is string => typeof item === "string")
      .map((item) => item.trim())
      .filter((item) => item !== "")
      .join("\n")
  }
  if (typeof value === "string") {
    return parseEvolutionReceivers(value).join("\n")
  }
  return ""
}
