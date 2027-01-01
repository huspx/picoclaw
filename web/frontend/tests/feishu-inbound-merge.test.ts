import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { describe, it } from "node:test"

import {
  feishuInboundMerge,
  validFeishuInboundMerge,
} from "@/components/channels/feishu-inbound-merge"

describe("Feishu inbound merge", () => {
  it("defaults off and fills only omitted fields", () => {
    assert.deepEqual(feishuInboundMerge(undefined), {
      enabled: false,
      quiet_ms: 1500,
      max_wait_ms: 5000,
      max_messages: 10,
    })
    assert.deepEqual(feishuInboundMerge({ enabled: true, quiet_ms: 300 }), {
      enabled: true,
      quiet_ms: 300,
      max_wait_ms: 5000,
      max_messages: 10,
    })
  })

  it("provides merge labels and validation in every supported locale", () => {
    for (const locale of ["en", "zh", "pt-br", "bn-in", "cs"]) {
      const url = new URL(`../src/i18n/locales/${locale}.json`, import.meta.url)
      const messages = JSON.parse(readFileSync(url, "utf8"))
      for (const key of [
        "inboundMerge",
        "inboundMergeQuiet",
        "inboundMergeMaxWait",
        "inboundMergeMaxMessages",
      ]) {
        assert.ok(messages.channels.field[key], `${locale}: ${key}`)
      }
      for (const key of ["inboundMerge", "inboundMergeInvalid"]) {
        assert.ok(messages.channels.form.desc[key], `${locale}: ${key}`)
      }
    }
  })

  it("rejects explicit zero, invalid bounds and fractional values", () => {
    for (const value of [
      { quiet_ms: 0 },
      { max_wait_ms: 0 },
      { max_messages: 0 },
      { quiet_ms: 5001 },
      { max_wait_ms: 10001 },
      { max_messages: 21 },
      { max_messages: 2.5 },
    ]) {
      assert.equal(validFeishuInboundMerge(value), false)
    }
    assert.equal(
      validFeishuInboundMerge({
        quiet_ms: 200,
        max_wait_ms: 200,
        max_messages: 2,
      }),
      true,
    )
    assert.equal(
      validFeishuInboundMerge({
        quiet_ms: 10000,
        max_wait_ms: 10000,
        max_messages: 20,
      }),
      true,
    )
  })
})
