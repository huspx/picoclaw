import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  feishuInlineImagesEnabled,
  feishuMessagesProgressSelection,
  feishuReplyAttachmentsEnabled,
  feishuStreamingSelection,
  isFeishuChannel,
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

  it("edits progress only in explicit messages mode and defaults it off", () => {
    assert.deepEqual(feishuMessagesProgressSelection({}), {
      editable: false,
      enabled: false,
    })
    assert.deepEqual(
      feishuMessagesProgressSelection({ step_push_mode: "messages" }),
      { editable: true, enabled: false },
    )
    assert.deepEqual(
      feishuMessagesProgressSelection({
        step_push_mode: "messages",
        messages_progress: true,
      }),
      { editable: true, enabled: true },
    )
    for (const mode of ["card", "live"]) {
      assert.deepEqual(
        feishuMessagesProgressSelection({
          step_push_mode: mode,
          live_fallback: "messages",
          messages_progress: true,
        }),
        { editable: false, enabled: true },
      )
    }
    assert.equal(
      feishuMessagesProgressSelection({ messages_progress: "true" }).enabled,
      false,
    )
  })

  it("matches the gateway when a saved mode uses whitespace or mixed case", () => {
    for (const value of ["MESSAGES", " messages ", "  MeSsAgEs  "]) {
      const settings = { step_push_mode: value, messages_progress: true }
      assert.equal(feishuStreamingSelection(settings).mode, "messages")
      assert.deepEqual(feishuMessagesProgressSelection(settings), {
        editable: true,
        enabled: true,
      })
    }
    const live = { step_push_mode: " LIVE ", messages_progress: true }
    assert.equal(feishuStreamingSelection(live).mode, "live")
    assert.equal(feishuMessagesProgressSelection(live).editable, false)
    assert.equal(
      feishuStreamingSelection({ step_push_mode: "  " }).mode,
      "card",
    )
  })

  it("defaults quoted attachments off independently of streaming", () => {
    assert.equal(feishuReplyAttachmentsEnabled({}), false)
    assert.equal(
      feishuReplyAttachmentsEnabled({ reply_attachments: false }),
      false,
    )
    assert.equal(
      feishuReplyAttachmentsEnabled({
        reply_attachments: true,
        step_push_mode: "card",
      }),
      true,
    )
    assert.equal(
      feishuReplyAttachmentsEnabled({
        reply_attachments: true,
        streaming: { enabled: false },
      }),
      true,
    )
  })

  it("defaults inline images off and keeps the setting independent", () => {
    assert.equal(feishuInlineImagesEnabled({}), false)
    assert.equal(feishuInlineImagesEnabled({ inline_images: false }), false)
    assert.equal(
      feishuInlineImagesEnabled({
        inline_images: true,
        reply_attachments: false,
        step_push_mode: "messages",
      }),
      true,
    )
    assert.equal(feishuInlineImagesEnabled({ reply_attachments: true }), false)
  })

  it("identifies Feishu by type or legacy name", () => {
    assert.equal(
      isFeishuChannel({ name: "work", type: "feishu", config_key: "work" }),
      true,
    )
    assert.equal(
      isFeishuChannel({ name: "feishu", config_key: "feishu" }),
      true,
    )
    assert.equal(
      isFeishuChannel({
        name: "feishu",
        type: "telegram",
        config_key: "feishu",
      }),
      false,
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
