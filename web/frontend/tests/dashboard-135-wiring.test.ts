import assert from "node:assert/strict"
import { describe, it } from "node:test"

import { parseSSEFrames } from "@/api/observability"
import {
  buildFormFromConfig,
  buildIdentityLinksPatch,
  validateHHMM,
} from "@/components/config/form-model"

describe("parseSSEFrames", () => {
  it("parses named events, skips keepalive comments, and preserves remainder", () => {
    const chunk1 =
      ': keepalive\n\nevent: turn.started\ndata: {"id":"1"}\n\nevent: tool.call\ndata: {"id":"2'
    const first = parseSSEFrames(chunk1)
    assert.equal(first.frames.length, 1)
    assert.equal(first.frames[0].event, "turn.started")
    assert.equal(first.frames[0].data, '{"id":"1"}')
    assert.equal(first.remainder, 'event: tool.call\ndata: {"id":"2')

    const second = parseSSEFrames(first.remainder + '"}\n\n')
    assert.equal(second.frames.length, 1)
    assert.equal(second.frames[0].event, "tool.call")
    assert.equal(second.frames[0].data, '{"id":"2"}')
    assert.equal(second.remainder, "")
  })
})

describe("config form-model helpers", () => {
  it("validates HH:MM quiet hours format", () => {
    assert.equal(validateHHMM("00:00"), true)
    assert.equal(validateHHMM("23:59"), true)
    assert.equal(validateHHMM("24:00"), false)
    assert.equal(validateHHMM("9:00"), false)
    assert.equal(validateHHMM("12:60"), false)
  })

  it("builds identity_links patch with nulls for removed keys and rejects duplicates", () => {
    const baseline = [
      { id: "1", canonicalId: "alice", aliasesText: "telegram:1" },
      { id: "2", canonicalId: "bob", aliasesText: "discord:2" },
    ]
    const current = [
      {
        id: "1",
        canonicalId: "alice",
        aliasesText: "telegram:1, qq:99\ndiscord:42",
      },
    ]
    assert.deepEqual(buildIdentityLinksPatch(current, baseline), {
      alice: ["telegram:1", "qq:99", "discord:42"],
      bob: null,
    })

    assert.throws(() =>
      buildIdentityLinksPatch(
        [
          { id: "1", canonicalId: "dup", aliasesText: "a:1" },
          { id: "2", canonicalId: "dup", aliasesText: "b:2" },
        ],
        [],
      ),
    )
  })

  it("maps quiet_hours, usage_budget, routing, identity_links, and seahorse config", () => {
    const form = buildFormFromConfig({
      heartbeat: {
        enabled: true,
        interval: 30,
        quiet_hours: {
          enabled: true,
          start: "22:30",
          end: "07:15",
          timezone: "Asia/Shanghai",
        },
      },
      usage_budget: {
        enabled: true,
        daily_token_limit: 50000,
        per_turn_token_limit: 4000,
      },
      session: {
        identity_links: {
          alice: ["telegram:1", "discord:2"],
        },
      },
      agents: {
        defaults: {
          routing: {
            enabled: true,
            light_model: "mini",
            threshold: 0.4,
            intent_routing_enabled: true,
            emotional_weight: 0.3,
            complex_intent_weight: 0.5,
          },
          context_manager: "seahorse",
          context_manager_config: JSON.stringify({
            db_path: "/tmp/s.db",
            per_agent_db: true,
            summary_model: "sum-model",
            summary_prompt_template: "custom",
            ignore_session_patterns: ["tmp:*"],
            stateless_session_patterns: ["stateless:*"],
          }),
        },
      },
    })

    assert.equal(form.heartbeatQuietHoursEnabled, true)
    assert.equal(form.heartbeatQuietHoursStart, "22:30")
    assert.equal(form.heartbeatQuietHoursEnd, "07:15")
    assert.equal(form.heartbeatQuietHoursTimezone, "Asia/Shanghai")
    assert.equal(form.usageBudgetEnabled, true)
    assert.equal(form.usageBudgetDailyTokenLimit, "50000")
    assert.equal(form.usageBudgetPerTurnTokenLimit, "4000")
    assert.equal(form.identityLinks.length, 1)
    assert.equal(form.identityLinks[0].canonicalId, "alice")
    assert.equal(form.routingEnabled, true)
    assert.equal(form.routingLightModel, "mini")
    assert.equal(form.routingThreshold, "0.4")
    assert.equal(form.routingIntentEnabled, true)
    assert.equal(form.routingEmotionalWeight, "0.3")
    assert.equal(form.routingComplexIntentWeight, "0.5")
    assert.equal(form.contextManager, "seahorse")
    assert.equal(form.seahorseDBPath, "/tmp/s.db")
    assert.equal(form.seahorsePerAgentDB, true)
    assert.equal(form.seahorseSummaryModel, "sum-model")
    assert.equal(form.seahorseSummaryPromptTemplate, "custom")
    assert.equal(form.seahorseIgnoreSessionPatternsText, "tmp:*")
    assert.equal(form.seahorseStatelessSessionPatternsText, "stateless:*")
  })
})
