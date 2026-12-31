import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  feishuStreamingSelection,
  isFeishuInstance,
} from "@/components/channels/feishu-streaming-config"

describe("Feishu streaming settings", () => {
  it("preserves legacy modes and supplies the default fallback", () => {
    assert.deepEqual(feishuStreamingSelection({}), {
      mode: "card",
      fallback: "card",
    })
    assert.deepEqual(feishuStreamingSelection({ step_push_mode: "messages" }), {
      mode: "messages",
      fallback: "card",
    })
    assert.deepEqual(
      feishuStreamingSelection({
        step_push_mode: "live",
        live_fallback: "messages",
      }),
      {
        mode: "live",
        fallback: "messages",
      },
    )
  })

  it("recognizes additional Feishu instances without changing other channels", () => {
    assert.equal(
      isFeishuInstance({
        name: "work",
        config_key: "work",
        instance: true,
        type: "feishu",
      }),
      true,
    )
    assert.equal(
      isFeishuInstance({
        name: "work",
        config_key: "work",
        instance: true,
        type: "telegram",
      }),
      false,
    )
    assert.equal(
      isFeishuInstance({ name: "feishu", config_key: "feishu" }),
      false,
    )
  })
})
