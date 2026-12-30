import assert from "node:assert/strict"
import { afterEach, beforeEach, describe, it } from "node:test"

import { memoryApi } from "@/lib/memory-api"

type RecordedRequest = {
  url: string
  init?: RequestInit
}

const originalFetch = globalThis.fetch

describe("memoryApi", () => {
  let requests: RecordedRequest[]
  let responder: () => Response

  beforeEach(() => {
    requests = []
    responder = () => new Response("{}", { status: 200 })
    globalThis.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
      requests.push({ url: String(input), init })
      return responder()
    }
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it("URL-encodes entry, cluster, commitment, job, and plan IDs containing special characters", async () => {
    const specialId = "a/b?c#d%e"
    const encoded = encodeURIComponent(specialId)

    await memoryApi.updateEntry(specialId, { text: "updated" })
    await memoryApi.archiveEntry(specialId)
    await memoryApi.restoreEntry(specialId)
    await memoryApi.resolveReview(specialId, "approve", "target-1")
    await memoryApi.inspectEntry(specialId)
    await memoryApi.correctEntry(specialId, { text: "fixed" })
    await memoryApi.forgetEntry(specialId, false, 7)
    await memoryApi.addClusterMembers(specialId, ["e1", "e2"])
    await memoryApi.generateSummary(specialId)
    await memoryApi.summaries(specialId)
    await memoryApi.setCommitmentStatus(specialId, "done", "confirmed")
    await memoryApi.requeueJob(specialId)
    await memoryApi.approvePlan(specialId)
    await memoryApi.rejectPlan(specialId)

    assert.equal(requests[0].url, `/api/memory/entries/${encoded}`)
    assert.equal(requests[0].init?.method, "PUT")
    assert.equal(requests[1].url, `/api/memory/entries/${encoded}/archive`)
    assert.equal(requests[2].url, `/api/memory/entries/${encoded}/restore`)
    assert.equal(requests[3].url, `/api/memory/review/${encoded}/resolve`)
    assert.equal(requests[4].url, `/api/memory/entries/${encoded}/inspect`)
    assert.equal(requests[5].url, `/api/memory/entries/${encoded}/correct`)
    assert.equal(requests[6].url, `/api/memory/entries/${encoded}/forget`)
    assert.deepEqual(JSON.parse(String(requests[6].init?.body)), {
      dry_run: false,
      confirm: true,
      expected_revision: 7,
    })
    assert.equal(requests[7].url, `/api/memory/clusters/${encoded}/members`)
    assert.equal(requests[8].url, `/api/memory/clusters/${encoded}/summaries`)
    assert.equal(requests[9].url, `/api/memory/clusters/${encoded}/summaries`)
    assert.equal(requests[10].url, `/api/memory/commitments/${encoded}/status`)
    assert.equal(requests[11].url, `/api/memory/jobs/${encoded}/requeue`)
    assert.equal(requests[12].url, `/api/memory/plans/${encoded}/approve`)
    assert.equal(requests[13].url, `/api/memory/plans/${encoded}/reject`)
  })

  it("serializes URLSearchParams cleanly", async () => {
    await memoryApi.entries({ q: "hello world", status: "active" })
    await memoryApi.review("conflict")
    await memoryApi.commitments(true)
    await memoryApi.cancelRestore("full")
    await memoryApi.plans("approved")

    assert.equal(
      requests[0].url,
      "/api/memory/entries?q=hello+world&status=active",
    )
    assert.equal(requests[1].url, "/api/memory/review?kind=conflict")
    assert.equal(requests[2].url, "/api/memory/commitments?include_closed=true")
    assert.equal(requests[3].url, "/api/memory/backups/restore?scope=full")
    assert.equal(requests[3].init?.method, "DELETE")
    assert.equal(requests[4].url, "/api/memory/plans?status=approved")
  })

  it("forwards AbortSignal to fetch", async () => {
    const controller = new AbortController()
    await memoryApi.overview(controller.signal)
    await memoryApi.entries({}, controller.signal)
    await memoryApi.inspectEntry("id-1", controller.signal)
    await memoryApi.plans("pending", controller.signal)

    for (const req of requests) {
      assert.equal(req.init?.signal, controller.signal)
    }
  })

  it("strips read-only available_channels when saving settings", async () => {
    await memoryApi.saveSettings({
      available_channels: ["pico", "qq"],
      boundary_proposal_channels: ["pico"],
    } as Parameters<typeof memoryApi.saveSettings>[0])
    const body = JSON.parse(String(requests[0].init?.body)) as Record<
      string,
      unknown
    >
    assert.equal("available_channels" in body, false)
    assert.deepEqual(body.boundary_proposal_channels, ["pico"])
  })

  it("throws descriptive error on non-2xx responses", async () => {
    responder = () => new Response("migration required", { status: 409 })
    await assert.rejects(() => memoryApi.overview(), {
      message: "migration required",
    })

    responder = () => new Response("", { status: 500 })
    await assert.rejects(() => memoryApi.overview(), {
      message: "request failed: 500",
    })
  })

  it("supports capsule, ledger key rotation, and multi-domain relationship APIs", async () => {
    await memoryApi.capsule("cluster/1", "dom_love")
    await memoryApi.rotateLedgerKey()
    await memoryApi.relationship(undefined, "dom_love")
    await memoryApi.setRelationship("ai_name", "Momo", 0.9, "dom_love")
    await memoryApi.evaluateStage("dom_love")
    await memoryApi.deleteRelationshipKey("ai_mood", "dom_love")
    await memoryApi.saveSettings({
      available_channels: ["pico"],
      available_web_channels: ["pico"],
      proactive_anniversary_advance_days: 5,
    } as Parameters<typeof memoryApi.saveSettings>[0])

    assert.equal(
      requests[0].url,
      "/api/memory/capsule/cluster%2F1?domain_id=dom_love",
    )
    assert.equal(requests[1].url, "/api/memory/ledger/rotate-key")
    assert.equal(requests[1].init?.method, "POST")
    assert.deepEqual(JSON.parse(String(requests[1].init?.body)), {
      confirm: true,
    })
    assert.equal(requests[2].url, "/api/memory/relationship?domain_id=dom_love")
    assert.equal(
      JSON.parse(String(requests[3].init?.body)).domain_id,
      "dom_love",
    )
    assert.equal(
      JSON.parse(String(requests[4].init?.body)).domain_id,
      "dom_love",
    )
    assert.equal(
      JSON.parse(String(requests[5].init?.body)).domain_id,
      "dom_love",
    )
    const savedSettings = JSON.parse(String(requests[6].init?.body)) as Record<
      string,
      unknown
    >
    assert.equal("available_channels" in savedSettings, false)
    assert.equal("available_web_channels" in savedSettings, false)
    assert.equal(savedSettings.proactive_anniversary_advance_days, 5)
  })

  it("supports actor bindings and processing grants APIs", async () => {
    await memoryApi.actorBindings({ owner: "alice", includeRevoked: true })
    await memoryApi.bindActor({
      canonical_actor: "telegram:1",
      owner_principal_id: "alice",
      channel_scope: "telegram",
    })
    await memoryApi.revokeActorBinding("telegram:1", "alice")
    await memoryApi.processingGrants({ purpose: "chat", domainId: "dom_a" })
    await memoryApi.grantProcessing({
      purpose: "chat",
      recipient_ref: "openai",
      data_scope: "long_term",
    })
    await memoryApi.revokeProcessingGrant(42)
    await memoryApi.simulateProcessingGrant({
      domain_id: "dom_a",
      purpose: "chat",
      recipient_ref: "openai/gpt-4o",
    })

    assert.equal(
      requests[0].url,
      "/api/memory/actor-bindings?owner=alice&include_revoked=true",
    )
    assert.equal(requests[1].url, "/api/memory/actor-bindings")
    assert.equal(requests[1].init?.method, "POST")
    assert.equal(requests[2].url, "/api/memory/actor-bindings/revoke")
    assert.equal(
      requests[3].url,
      "/api/memory/processing-grants?purpose=chat&domain_id=dom_a",
    )
    assert.equal(requests[4].url, "/api/memory/processing-grants")
    assert.equal(requests[5].url, "/api/memory/processing-grants/42/revoke")
    assert.equal(requests[6].url, "/api/memory/processing-grants/simulate")
  })
})
