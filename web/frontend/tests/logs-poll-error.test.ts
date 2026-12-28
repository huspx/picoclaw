import assert from "node:assert/strict"
import { describe, it } from "node:test"

import {
  INITIAL_POLL_ERROR_STATE,
  POLL_ERROR_THROTTLE_MS,
  formatPollError,
  transitionPollError,
} from "@/lib/logs-poll-error-utils"

describe("formatPollError", () => {
  it("extracts readable messages from errors and strings", () => {
    assert.equal(formatPollError(new Error("network down")), "network down")
    assert.equal(formatPollError("  timeout  "), "timeout")
    assert.equal(formatPollError(new Error("")), "Error")
    assert.equal(formatPollError(null), "Error")
  })

  it("truncates overly long messages", () => {
    const message = formatPollError(new Error("x".repeat(500)))
    assert.equal(message.length, 160)
    assert.equal(message.endsWith("…"), true)
  })
})

describe("transitionPollError", () => {
  it("sets the first error and ignores identical persistent failures", () => {
    const first = transitionPollError(
      INITIAL_POLL_ERROR_STATE,
      "network down",
      1000,
    )
    assert.deepEqual(first, { message: "network down", lastUpdatedAt: 1000 })

    const same = transitionPollError(first, "network down", 2000)
    assert.equal(same, first)
  })

  it("throttles repeated error state updates within the interval", () => {
    const first = transitionPollError(
      INITIAL_POLL_ERROR_STATE,
      "network down",
      1000,
    )
    const throttled = transitionPollError(
      first,
      "gateway unavailable",
      1000 + POLL_ERROR_THROTTLE_MS - 1,
    )
    assert.equal(throttled, first)

    const later = transitionPollError(
      first,
      "gateway unavailable",
      1000 + POLL_ERROR_THROTTLE_MS,
    )
    assert.deepEqual(later, {
      message: "gateway unavailable",
      lastUpdatedAt: 1000 + POLL_ERROR_THROTTLE_MS,
    })
  })

  it("clears immediately on a successful poll or stream reconnect", () => {
    const failed = transitionPollError(
      INITIAL_POLL_ERROR_STATE,
      "network down",
      1000,
    )
    const cleared = transitionPollError(failed, null, 1500)
    assert.deepEqual(cleared, { message: null, lastUpdatedAt: 1500 })

    const alreadyClear = transitionPollError(cleared, null, 1600)
    assert.equal(alreadyClear, cleared)
  })
})
