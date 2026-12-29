import assert from "node:assert/strict"
import test from "node:test"

import {
  buildEvolutionReceiversPatch,
  canConfirmEvolutionRollback,
  formatEvolutionReceiverList,
  parseEvolutionReceivers,
} from "@/components/config/evolution-model"

test("parseEvolutionReceivers splits newlines and commas and deduplicates case-insensitively", () => {
  assert.deepEqual(
    parseEvolutionReceivers(
      " openai/gpt-4o-mini, anthropic\nOpenAI/GPT-4o-mini , , deepseek ",
    ),
    ["openai/gpt-4o-mini", "anthropic", "deepseek"],
  )
  assert.deepEqual(parseEvolutionReceivers("   \n , \n "), [])
})

test("buildEvolutionReceiversPatch emits null when emptied for RFC 7396 merge patch", () => {
  assert.equal(buildEvolutionReceiversPatch(""), null)
  assert.equal(buildEvolutionReceiversPatch("  , \n "), null)
  assert.deepEqual(buildEvolutionReceiversPatch("openai, anthropic"), [
    "openai",
    "anthropic",
  ])
})

test("canConfirmEvolutionRollback blocks drifted rollbacks until force is checked", () => {
  assert.equal(canConfirmEvolutionRollback(null, false, false), false)
  assert.equal(
    canConfirmEvolutionRollback({ drifted: false }, false, true),
    false,
  )
  assert.equal(
    canConfirmEvolutionRollback({ drifted: false }, false, false),
    true,
  )
  assert.equal(
    canConfirmEvolutionRollback({ drifted: true }, false, false),
    false,
  )
  assert.equal(
    canConfirmEvolutionRollback({ drifted: true }, true, false),
    true,
  )
})

test("formatEvolutionReceiverList handles arrays, strings, and empty values", () => {
  assert.equal(
    formatEvolutionReceiverList([" openai ", "", 42, "anthropic"]),
    "openai\nanthropic",
  )
  assert.equal(
    formatEvolutionReceiverList("openai, anthropic/claude"),
    "openai\nanthropic/claude",
  )
  assert.equal(formatEvolutionReceiverList(null), "")
})
