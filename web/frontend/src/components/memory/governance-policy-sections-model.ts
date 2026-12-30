import type {
  MemoryActorBinding,
  MemoryGovernanceMode,
  MemoryGrantDataScope,
  MemoryProcessingGrant,
  MemoryProcessingPurpose,
} from "@/lib/memory-api"

export const MEMORY_PROCESSING_PURPOSES: readonly MemoryProcessingPurpose[] = [
  "chat",
  "tool_forward",
  "summary",
  "llm_extraction",
  "embedding",
  "proactive",
]

export const MEMORY_GRANT_DATA_SCOPES: readonly MemoryGrantDataScope[] = [
  "long_term",
  "session",
  "all",
]

export const MEMORY_GOVERNANCE_MODES: readonly MemoryGovernanceMode[] = [
  "off",
  "audit",
  "enforced",
]

export function recipientPlaceholderForPurpose(purpose: string): string {
  switch (purpose) {
    case "tool_forward":
      return "tool:mcp_notion | channel:telegram:123"
    case "proactive":
      return "channel:telegram | channel:telegram:123"
    default:
      return "openai | openai/gpt-4o"
  }
}

export function validateActorBindingDraft(draft: {
  canonical_actor: string
  owner_principal_id: string
}): "ok" | "actor_required" | "owner_required" {
  if (!draft.canonical_actor.trim()) {
    return "actor_required"
  }
  if (!draft.owner_principal_id.trim()) {
    return "owner_required"
  }
  return "ok"
}

export function validateProcessingGrantDraft(draft: {
  purpose: string
  recipient_ref: string
  data_scope?: string
}): "ok" | "purpose_invalid" | "recipient_required" | "scope_invalid" {
  const purpose = draft.purpose.trim().toLowerCase()
  if (
    !MEMORY_PROCESSING_PURPOSES.includes(purpose as MemoryProcessingPurpose)
  ) {
    return "purpose_invalid"
  }
  if (!draft.recipient_ref.trim()) {
    return "recipient_required"
  }
  const scope =
    (draft.data_scope ?? "long_term").trim().toLowerCase() || "long_term"
  if (!MEMORY_GRANT_DATA_SCOPES.includes(scope as MemoryGrantDataScope)) {
    return "scope_invalid"
  }
  return "ok"
}

export function filterProcessingGrants(
  grants: readonly MemoryProcessingGrant[],
  filters: { purpose?: string; domainId?: string },
): MemoryProcessingGrant[] {
  const purpose = (filters.purpose ?? "").trim().toLowerCase()
  const domainId = (filters.domainId ?? "").trim()
  return grants.filter((g) => {
    if (purpose && g.purpose.toLowerCase() !== purpose) {
      return false
    }
    if (domainId && (g.domain_id ?? "") !== domainId) {
      return false
    }
    return true
  })
}

export function shouldWarnEmptyEnforcedPolicy(
  mode: string | undefined,
  activeCount: number | null,
): boolean {
  return mode === "enforced" && activeCount === 0
}

export function countActiveBindings(
  bindings: readonly MemoryActorBinding[],
): number {
  return bindings.filter((b) => !b.revoked).length
}

export function countActiveGrants(
  grants: readonly MemoryProcessingGrant[],
): number {
  return grants.filter((g) => !g.revoked).length
}
