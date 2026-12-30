import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  MEMORY_GRANT_DATA_SCOPES,
  MEMORY_PROCESSING_PURPOSES,
  countActiveBindings,
  countActiveGrants,
  filterProcessingGrants,
  recipientPlaceholderForPurpose,
  shouldWarnEmptyEnforcedPolicy,
  validateActorBindingDraft,
  validateProcessingGrantDraft,
} from "@/components/memory/governance-policy-sections-model"

describe("governance-policy-sections-model", () => {
  it("lists all six supported purposes and three scopes", () => {
    assert.deepEqual(MEMORY_PROCESSING_PURPOSES, [
      "chat",
      "tool_forward",
      "summary",
      "llm_extraction",
      "embedding",
      "proactive",
    ])
    assert.deepEqual(MEMORY_GRANT_DATA_SCOPES, ["long_term", "session", "all"])
  })

  it("validates actor binding and processing grant drafts", () => {
    assert.equal(
      validateActorBindingDraft({
        canonical_actor: " ",
        owner_principal_id: "alice",
      }),
      "actor_required",
    )
    assert.equal(
      validateActorBindingDraft({
        canonical_actor: "telegram:1",
        owner_principal_id: "",
      }),
      "owner_required",
    )
    assert.equal(
      validateActorBindingDraft({
        canonical_actor: "telegram:1",
        owner_principal_id: "alice",
      }),
      "ok",
    )

    assert.equal(
      validateProcessingGrantDraft({
        purpose: "unknown",
        recipient_ref: "openai",
      }),
      "purpose_invalid",
    )
    assert.equal(
      validateProcessingGrantDraft({
        purpose: "chat",
        recipient_ref: "   ",
      }),
      "recipient_required",
    )
    assert.equal(
      validateProcessingGrantDraft({
        purpose: "chat",
        recipient_ref: "openai",
        data_scope: "invalid",
      }),
      "scope_invalid",
    )
    assert.equal(
      validateProcessingGrantDraft({
        purpose: "tool_forward",
        recipient_ref: "tool:mcp_notion",
        data_scope: "long_term",
      }),
      "ok",
    )
  })

  it("filters grants and computes empty enforced warnings", () => {
    const grants = [
      {
        id: 1,
        purpose: "chat",
        recipient_ref: "openai",
        domain_id: "dom_a",
        policy_revision: 1,
        revoked: false,
        created_at: 1,
        updated_at: 1,
      },
      {
        id: 2,
        purpose: "proactive",
        recipient_ref: "channel:telegram",
        domain_id: "dom_b",
        policy_revision: 1,
        revoked: true,
        created_at: 1,
        updated_at: 1,
      },
    ]
    assert.equal(filterProcessingGrants(grants, { purpose: "chat" }).length, 1)
    assert.equal(
      filterProcessingGrants(grants, { domainId: "dom_b" }).length,
      1,
    )
    assert.equal(countActiveGrants(grants), 1)
    assert.equal(
      countActiveBindings([
        {
          canonical_actor: "tg:1",
          owner_principal_id: "alice",
          binding_revision: 1,
          revoked: false,
          created_at: 1,
          updated_at: 1,
        },
        {
          canonical_actor: "tg:2",
          owner_principal_id: "bob",
          binding_revision: 2,
          revoked: true,
          created_at: 1,
          updated_at: 1,
        },
      ]),
      1,
    )

    assert.equal(shouldWarnEmptyEnforcedPolicy("enforced", 0), true)
    assert.equal(shouldWarnEmptyEnforcedPolicy("enforced", 1), false)
    assert.equal(shouldWarnEmptyEnforcedPolicy("audit", 0), false)
    assert.equal(shouldWarnEmptyEnforcedPolicy("enforced", null), false)
    assert.match(recipientPlaceholderForPurpose("tool_forward"), /tool:/)
    assert.match(recipientPlaceholderForPurpose("proactive"), /channel:/)
  })
})
