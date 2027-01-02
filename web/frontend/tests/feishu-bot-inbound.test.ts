import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  feishuBotInbound,
  validFeishuBotInbound,
} from "@/components/channels/feishu-bot-inbound"

describe("Feishu bot inbound", () => {
  it("defaults to disabled and requires rules when enabled", () => {
    assert.deepEqual(feishuBotInbound(undefined), { enabled: false, rules: [] })
    assert.equal(validFeishuBotInbound({ enabled: true, rules: [] }), false)
    assert.equal(validFeishuBotInbound({ enabled: false, rules: [] }), true)
  })

  it("validates exact pairs independently", () => {
    const rules = [
      { chat_id: "c1", sender_open_id: "s1" },
      { chat_id: "c1", sender_open_id: "s2" },
      { chat_id: "c2", sender_open_id: "s1" },
    ]
    assert.equal(validFeishuBotInbound({ enabled: true, rules }), true)
    for (const extra of [
      rules[0],
      { chat_id: "", sender_open_id: "s" },
      { chat_id: "c*", sender_open_id: "s" },
      { chat_id: "c", sender_open_id: " s" },
    ]) {
      assert.equal(
        validFeishuBotInbound({ enabled: false, rules: [...rules, extra] }),
        false,
      )
    }
  })
})
