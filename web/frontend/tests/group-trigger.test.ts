import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { serializeGroupTriggerConfig } from "@/components/channels/channel-forms/group-trigger-utils"

describe("serializeGroupTriggerConfig", () => {
  it("normalizes prefixes and clamps auto_reply bounds", () => {
    const out = serializeGroupTriggerConfig({
      mention_only: true,
      prefixes: [" /ask ", "", "/bot"],
      auto_reply: {
        enabled: true,
        confidence_threshold: 0.85,
        cooldown_seconds: 180,
        max_replies_per_hour: 99,
        min_messages_between_replies: 5,
        min_message_chars: 10,
        context_messages: 40,
        judge_model: " mini-model ",
        respect_quiet_hours: true,
        allowed_groups: [" g1 ", ""],
        denied_groups: ["g2"],
      },
    })

    assert.deepEqual(out, {
      mention_only: true,
      prefixes: ["/ask", "/bot"],
      auto_reply: {
        enabled: true,
        confidence_threshold: 0.85,
        cooldown_seconds: 180,
        max_replies_per_hour: 60,
        min_messages_between_replies: 5,
        min_message_chars: 10,
        context_messages: 30,
        judge_model: "mini-model",
        respect_quiet_hours: true,
        allowed_groups: ["g1"],
        denied_groups: ["g2"],
      },
    })
  })

  it("preserves explicit enabled: false auto_reply object so disabling persists", () => {
    const out = serializeGroupTriggerConfig({
      mention_only: true,
      prefixes: [],
      auto_reply: { enabled: false },
    })

    assert.deepEqual(out, {
      mention_only: true,
      prefixes: [],
      auto_reply: { enabled: false },
    })
  })

  it("emits null for cleared optional fields so RFC 7396 merge patch deletes stale keys", () => {
    const out = serializeGroupTriggerConfig({
      mention_only: true,
      auto_reply: {
        enabled: true,
        cooldown_seconds: undefined,
        judge_model: "   ",
        allowed_groups: [],
        denied_groups: [" "],
      },
    })

    assert.deepEqual(out, {
      mention_only: true,
      auto_reply: {
        enabled: true,
        cooldown_seconds: null,
        judge_model: null,
        allowed_groups: null,
        denied_groups: null,
      },
    })
  })
})

describe("serializeGroupTriggerConfig auto_reply safety", () => {
  it("forces mention_only when auto_reply is enabled", () => {
    const out = serializeGroupTriggerConfig({
      mention_only: false,
      auto_reply: { enabled: true },
    })
    assert.deepEqual(out, {
      mention_only: true,
      auto_reply: { enabled: true },
    })
  })

  it("does not rewrite mention_only when auto_reply is disabled", () => {
    const out = serializeGroupTriggerConfig({
      mention_only: false,
      auto_reply: { enabled: false },
    })
    assert.deepEqual(out, {
      mention_only: false,
      auto_reply: { enabled: false },
    })
  })
})
