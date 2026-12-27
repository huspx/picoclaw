import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  agentsResponseToDraft,
  draftToUpdatePayload,
  normalizeAgentId,
  validateAgentsDraft,
} from "@/components/agent/agents/agents-model"

describe("agents-model", () => {
  it("normalizes agent IDs matching backend rules", () => {
    assert.equal(normalizeAgentId(""), "main")
    assert.equal(normalizeAgentId("  Support Bot "), "support-bot")
    assert.equal(normalizeAgentId("agent@123"), "agent-123")
    assert.equal(normalizeAgentId("--foo--"), "foo")
  })

  it("round-trips agents and dispatch rules cleanly", () => {
    const draft = agentsResponseToDraft({
      implicit_main: false,
      defaults: { workspace: "/ws", model_name: "gpt-4o", model_fallbacks: [] },
      agents: [
        {
          id: "main",
          default: true,
          name: "Main",
          model: { primary: "gpt-4o", fallbacks: ["gpt-4o-mini"] },
          skills: ["weather"],
          subagents: { allow_agents: ["*"] },
        },
        {
          id: "coder",
          name: "Coder",
          model: "claude-sonnet",
        },
      ],
      dispatch_rules: [
        {
          name: "tg-code",
          agent: "coder",
          when: { channel: "telegram", mentioned: true },
          session_dimensions: ["chat", "sender"],
        },
      ],
      references: {},
    })

    const payload = draftToUpdatePayload(draft.agents, draft.rules)
    assert.equal(payload.agents.length, 2)
    assert.deepEqual(payload.agents[0].model, {
      primary: "gpt-4o",
      fallbacks: ["gpt-4o-mini"],
    })
    assert.deepEqual(payload.agents[0].subagents?.allow_agents, ["*"])
    assert.equal(payload.agents[1].model, "claude-sonnet")
    assert.deepEqual(payload.dispatch_rules[0], {
      name: "tg-code",
      agent: "coder",
      when: { channel: "telegram", mentioned: true },
      session_dimensions: ["chat", "sender"],
    })
  })

  it("rejects duplicate normalized IDs, multiple defaults, channel-referenced deletions, and empty rules", () => {
    const draft = agentsResponseToDraft({
      implicit_main: false,
      defaults: { workspace: "/ws", model_name: "", model_fallbacks: [] },
      agents: [
        { id: "Support Bot", default: true },
        { id: "support-bot", default: true },
      ],
      dispatch_rules: [{ agent: "ghost", when: {} }],
      references: {
        coder: { channels: ["tg-coder"], dispatch_rules: [] },
      },
    })

    const errs = validateAgentsDraft(draft.agents, draft.rules, {
      coder: { channels: ["tg-coder"], dispatch_rules: [] },
    })
    const joined = errs.join("\n")
    assert.match(joined, /duplicates/)
    assert.match(joined, /Multiple default agents/)
    assert.match(joined, /tg-coder/)
    assert.match(joined, /unknown target agent "ghost"/)
    assert.match(joined, /at least one match condition/)
  })
})
