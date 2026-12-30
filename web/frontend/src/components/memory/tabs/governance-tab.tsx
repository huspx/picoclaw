import { useCallback, useEffect, useRef, useState } from "react"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  type MemoryActorBinding,
  type MemoryCapsuleResult,
  type MemoryChangePlan,
  type MemoryCluster,
  type MemoryCommitment,
  type MemoryDomain,
  type MemoryJob,
  type MemoryLedgerHealth,
  type MemoryProcessingGrant,
  type MemoryRecoveryStatus,
  type MemorySummaryVersion,
  memoryApi,
} from "@/lib/memory-api"

import {
  fmtDate,
  isAbortError,
  isProposalPlan,
  proposalPlanDetails,
  useConfirmDialog,
  useMemoryT,
} from "../memory-shared"
import { GovernancePolicySections } from "./governance-policy-sections"

export function GovernanceTab({
  onError,
  onNotice,
}: {
  onError: (v: string) => void
  onNotice: (v: string) => void
}) {
  const mt = useMemoryT()
  const { confirm, dialog: confirmDialog } = useConfirmDialog()
  const [health, setHealth] = useState<MemoryLedgerHealth | null>(null)
  const [recovery, setRecovery] = useState<MemoryRecoveryStatus | null>(null)
  const [plans, setPlans] = useState<MemoryChangePlan[]>([])
  const [jobStats, setJobStats] = useState<Record<string, number>>({})
  const [jobReceipts, setJobReceipts] = useState<
    Record<string, Record<string, number>>
  >({})
  const [jobs, setJobs] = useState<MemoryJob[]>([])
  const [domains, setDomains] = useState<MemoryDomain[]>([])
  const [actorBindings, setActorBindings] = useState<MemoryActorBinding[]>([])
  const [processingGrants, setProcessingGrants] = useState<
    MemoryProcessingGrant[]
  >([])
  const [commitments, setCommitments] = useState<MemoryCommitment[]>([])
  const [clusters, setClusters] = useState<MemoryCluster[]>([])
  const [summaries, setSummaries] = useState<
    Record<string, MemorySummaryVersion[]>
  >({})
  const [capsules, setCapsules] = useState<Record<string, MemoryCapsuleResult>>(
    {},
  )
  const [suggestDomain, setSuggestDomain] = useState("")
  const [suggestMinMembers, setSuggestMinMembers] = useState(3)
  const [suggesting, setSuggesting] = useState(false)
  const [rotatingKey, setRotatingKey] = useState(false)
  const [showRetractions, setShowRetractions] = useState(false)
  const loadAbortRef = useRef<AbortController | null>(null)
  const loadSeqRef = useRef(0)
  const summariesAbortRef = useRef<Map<string, AbortController>>(new Map())
  const summariesSeqRef = useRef<Map<string, number>>(new Map())

  const load = useCallback(async () => {
    loadAbortRef.current?.abort()
    const controller = new AbortController()
    loadAbortRef.current = controller
    const seq = ++loadSeqRef.current
    const [h, r, p, j, d, c, cl, ab, pg] = await Promise.all([
      memoryApi.ledgerHealth(controller.signal),
      memoryApi.recovery(controller.signal),
      memoryApi.plans("pending", controller.signal),
      memoryApi.jobs(controller.signal),
      memoryApi.domains(controller.signal),
      memoryApi.commitments(true, controller.signal),
      memoryApi.clusters(controller.signal),
      memoryApi.actorBindings(undefined, controller.signal),
      memoryApi.processingGrants(undefined, controller.signal),
    ])
    if (controller.signal.aborted || seq !== loadSeqRef.current) return
    setHealth(h)
    setRecovery(r)
    setPlans(p.plans)
    setJobs(j.jobs)
    setJobStats(j.stats)
    setJobReceipts(j.receipts ?? {})
    setDomains(d.domains)
    setActorBindings(ab.bindings ?? [])
    setProcessingGrants(pg.grants ?? [])
    setCommitments(c.commitments)
    setClusters(cl.clusters)
  }, [])

  useEffect(() => {
    load().catch((e: unknown) => {
      if (isAbortError(e)) return
      onError((e as Error).message)
    })
    const summariesAborts = summariesAbortRef.current
    return () => {
      loadAbortRef.current?.abort()
      for (const controller of summariesAborts.values()) {
        controller.abort()
      }
      summariesAborts.clear()
    }
  }, [load, onError])

  const requeue = (job: MemoryJob) => {
    confirm(
      mt("governance.requeueConfirm", { jobID: job.job_id }),
      async () => {
        try {
          const next = await memoryApi.requeueJob(job.job_id)
          onNotice(mt("governance.successorCreated", { jobID: next.job_id }))
          await load()
        } catch (e) {
          onError((e as Error).message)
        }
      },
    )
  }

  const approve = async (id: string) => {
    try {
      await memoryApi.approvePlan(id)
      onNotice(mt("governance.planExecuted", { id }))
      await load()
    } catch (e) {
      onError((e as Error).message)
    }
  }

  const reject = (id: string) => {
    confirm(
      mt("governance.rejectConfirm", { id }),
      async () => {
        try {
          await memoryApi.rejectPlan(id)
          onNotice(mt("governance.planRejected", { id }))
          await load()
        } catch (e) {
          onError((e as Error).message)
        }
      },
      { destructive: true },
    )
  }

  const boundaryPlans = plans.filter(isProposalPlan)
  const otherPlans = plans.filter((p) => !isProposalPlan(p))

  const replay = async () => {
    try {
      const preview = await memoryApi.replayForgetPreview()
      const summary = mt("governance.replaySummary", {
        eligible: preview.eligible,
        removable: preview.entries_removable,
        blocked: preview.blocked,
        unapproved: preview.unapproved,
        unsupported: preview.unsupported,
      })
      if (preview.eligible === 0) {
        onNotice(mt("governance.noReplay", { summary }))
        return
      }
      confirm(mt("governance.replayConfirm", { summary }), async () => {
        try {
          const r = await memoryApi.replayForget()
          onNotice(
            mt("governance.replayDone", {
              removed: r.removed,
              blocked: r.blocked,
              unapproved: r.unapproved,
              unsupported: r.unsupported,
            }),
          )
          await load()
        } catch (e) {
          onError((e as Error).message)
        }
      })
    } catch (e) {
      onError((e as Error).message)
    }
  }

  const loadSummaries = async (clusterID: string) => {
    summariesAbortRef.current.get(clusterID)?.abort()
    const controller = new AbortController()
    summariesAbortRef.current.set(clusterID, controller)
    const seq = (summariesSeqRef.current.get(clusterID) ?? 0) + 1
    summariesSeqRef.current.set(clusterID, seq)
    try {
      const r = await memoryApi.summaries(clusterID, controller.signal)
      if (
        controller.signal.aborted ||
        seq !== summariesSeqRef.current.get(clusterID)
      ) {
        return
      }
      setSummaries((prev) => ({ ...prev, [clusterID]: r.summaries }))
    } catch (e) {
      if (
        isAbortError(e) ||
        controller.signal.aborted ||
        seq !== summariesSeqRef.current.get(clusterID)
      ) {
        return
      }
      onError((e as Error).message)
    }
  }

  const generate = async (clusterID: string) => {
    try {
      await memoryApi.generateSummary(clusterID)
      onNotice(mt("governance.summaryGenerated"))
      await loadSummaries(clusterID)
    } catch (e) {
      onError((e as Error).message)
    }
  }

  const rotateKey = () => {
    confirm(
      mt("governance.rotateKeyConfirm"),
      async () => {
        try {
          setRotatingKey(true)
          const res = await memoryApi.rotateLedgerKey()
          onNotice(
            mt("governance.rotateKeyDone", {
              oldKey: res.old_key_id,
              newKey: res.new_key_id,
            }),
          )
          await load()
        } catch (e) {
          onError((e as Error).message)
        } finally {
          setRotatingKey(false)
        }
      },
      { destructive: true },
    )
  }

  const suggest = async () => {
    try {
      setSuggesting(true)
      const res = await memoryApi.suggestClusters(
        suggestDomain || undefined,
        Math.max(2, suggestMinMembers || 3),
      )
      onNotice(
        mt("governance.suggestDone", {
          count: (res.clusters ?? []).length,
        }),
      )
      await load()
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setSuggesting(false)
    }
  }

  const approveCluster = async (clusterID: string) => {
    try {
      await memoryApi.approveCluster(clusterID)
      onNotice(mt("governance.clusterApproved", { id: clusterID }))
      await load()
    } catch (e) {
      onError((e as Error).message)
    }
  }

  const previewCapsule = async (cluster: MemoryCluster) => {
    try {
      const cap = await memoryApi.capsule(cluster.id, cluster.domain_id)
      setCapsules((prev) => ({ ...prev, [cluster.id]: cap }))
    } catch (e) {
      onError((e as Error).message)
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.recoveryTitle")}
        </h2>
        {!recovery ? (
          <p className="text-muted-foreground text-sm">
            {mt("common.loading")}
          </p>
        ) : recovery.ready ? (
          <p className="text-sm text-emerald-600">
            {mt("governance.recoveryReady")}
          </p>
        ) : (
          <div className="flex flex-col gap-2 text-sm">
            <p className="text-amber-600">{mt("governance.recoveryBlocked")}</p>
            <div className="text-muted-foreground text-xs break-all">
              {recovery.issues?.join(" · ") || mt("common.unknownIssue")}
            </div>
            <div className="grid grid-cols-2 gap-1 text-xs sm:grid-cols-4">
              <span>
                {mt("governance.pendingIntents")}: {recovery.pending_intents}
              </span>
              <span>
                {mt("governance.blockedIntents")}: {recovery.blocked_intents}
              </span>
              <span>
                {mt("governance.pendingCleanup")}: {recovery.pending_cleanup}
              </span>
              <span>
                {mt("governance.blockedCleanup")}: {recovery.blocked_cleanup}
              </span>
              <span>
                {mt("governance.cancelledCleanup")}: {recovery.inert_cleanup}
              </span>
              <span>
                {mt("governance.legacyClosed")}:{" "}
                {recovery.legacy_closed_cleanup}
              </span>
              <span>
                {mt("governance.orphanEntries")}: {recovery.orphan_entries}
              </span>
              <span>
                {mt("governance.schema")}:{" "}
                {recovery.schema_ready ? mt("common.ok") : mt("common.blocked")}
              </span>
              <span>
                {mt("governance.ledger")}:{" "}
                {recovery.ledger_ready ? mt("common.ok") : mt("common.blocked")}
              </span>
            </div>
          </div>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.ledgerTitle")}
        </h2>
        {!health ? (
          <p className="text-muted-foreground text-sm">
            {mt("common.loading")}
          </p>
        ) : health.available ? (
          <div className="flex flex-col gap-2 text-sm">
            <div className="text-muted-foreground text-xs break-all">
              {health.path} · key {health.key_id}
            </div>
            {(health.key_ids ?? []).length > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 text-xs">
                <span className="text-muted-foreground">
                  {mt("governance.ledgerKeys")}:
                </span>
                {(health.key_ids ?? []).map((kid) => (
                  <span
                    key={kid}
                    className={`rounded border px-1.5 py-0.5 font-mono ${
                      kid === health.key_id
                        ? "border-emerald-500/50 text-emerald-700 dark:text-emerald-300"
                        : "text-muted-foreground"
                    }`}
                  >
                    {kid}
                  </span>
                ))}
              </div>
            )}
            <div>
              {mt("governance.ledgerPending", {
                count: health.pending ?? 0,
                uuid: health.ledger_uuid ?? "-",
              })}
            </div>
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <span className="text-muted-foreground">
                {mt("governance.originRetractionsSummary", {
                  total: health.origin_retractions_total ?? 0,
                  pending: health.origin_retractions_pending ?? 0,
                })}
              </span>
              {(health.origin_retractions ?? []).length > 0 && (
                <button
                  type="button"
                  className="text-primary underline-offset-2 hover:underline"
                  onClick={() => setShowRetractions((prev) => !prev)}
                >
                  {showRetractions
                    ? mt("governance.hideRetractions")
                    : mt("governance.showRetractions")}
                </button>
              )}
            </div>
            {showRetractions &&
              (health.origin_retractions ?? []).length > 0 && (
                <div className="max-h-40 overflow-y-auto rounded-md border p-2 text-xs">
                  <div className="flex flex-col gap-1">
                    {(health.origin_retractions ?? []).map((ret) => (
                      <div
                        key={ret.event_id}
                        className="flex flex-wrap items-center justify-between gap-2 border-b pb-1 last:border-b-0 last:pb-0"
                      >
                        <span className="font-mono break-all">
                          {ret.event_id}
                          {ret.domain_id ? ` · ${ret.domain_id}` : ""}
                        </span>
                        <span className="text-muted-foreground">
                          {ret.status} · {fmtDate(ret.created_at)}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            <div className="text-muted-foreground text-xs">
              {mt("governance.ledgerNote")}
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="outline" onClick={replay}>
                {mt("governance.replayLedger")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={rotatingKey}
                onClick={rotateKey}
              >
                {rotatingKey
                  ? mt("governance.rotatingKey")
                  : mt("governance.rotateKey")}
              </Button>
            </div>
          </div>
        ) : (
          <p className="text-sm text-red-500">
            {mt("governance.ledgerUnavailable", {
              reason: health.reason ?? mt("common.notOpened"),
            })}
          </p>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.boundaryPlansTitle")}
        </h2>
        <p className="text-muted-foreground mb-3 text-xs">
          {mt("governance.boundaryPlansHint")}
        </p>
        {boundaryPlans.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {mt("governance.noBoundaryPlans")}
          </p>
        ) : (
          <div className="flex flex-col gap-2">
            {boundaryPlans.map((p) => {
              const details = proposalPlanDetails(p)
              const labelKey =
                p.action === "boundary_add"
                  ? "governance.boundaryAdd"
                  : p.action === "boundary_correct"
                    ? "governance.boundaryCorrect"
                    : p.action === "preference_add"
                      ? "governance.preferenceAdd"
                      : "governance.preferenceCorrect"
              return (
                <div key={p.plan_id} className="rounded-md border p-3 text-sm">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate">
                        {mt(labelKey)}
                        {details.facet ? ` · ${details.facet}` : ""}
                        {p.target_id ? ` → ${p.target_id}` : ""}
                      </div>
                      <div className="text-muted-foreground text-xs">
                        {mt("governance.expectedRevision", {
                          revision: p.expected_revision,
                          date: fmtDate(p.expires_at),
                        })}
                      </div>
                    </div>
                    <div className="flex gap-2">
                      <Button size="sm" onClick={() => approve(p.plan_id)}>
                        {mt("governance.approveExecute")}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => reject(p.plan_id)}
                      >
                        {mt("governance.rejectPlan")}
                      </Button>
                    </div>
                  </div>
                  {details.targetText && (
                    <p className="text-muted-foreground mt-2 text-xs whitespace-pre-wrap">
                      {mt("governance.boundaryTargetText", {
                        text: details.targetText,
                      })}
                    </p>
                  )}
                  <p className="mt-2 text-sm whitespace-pre-wrap">
                    {mt("governance.boundaryProposedText", {
                      text: details.text || "-",
                    })}
                  </p>
                </div>
              )
            })}
          </div>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.plansTitle")}
        </h2>
        {otherPlans.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {mt("governance.noPlans")}
          </p>
        ) : (
          <div className="flex flex-col gap-2">
            {otherPlans.map((p) => (
              <div
                key={p.plan_id}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border p-2 text-sm"
              >
                <div className="min-w-0">
                  <div className="truncate">
                    {p.action} → {p.target_id}
                  </div>
                  <div className="text-muted-foreground text-xs">
                    {mt("governance.expectedRevision", {
                      revision: p.expected_revision,
                      date: fmtDate(p.expires_at),
                    })}
                  </div>
                </div>
                <Button size="sm" onClick={() => approve(p.plan_id)}>
                  {mt("governance.approveExecute")}
                </Button>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.jobsTitle")}
        </h2>
        <div className="flex flex-wrap gap-2 text-sm">
          {Object.keys(jobStats).length === 0 ? (
            <span className="text-muted-foreground">
              {mt("governance.noJobs")}
            </span>
          ) : (
            Object.entries(jobStats).map(([state, n]) => (
              <span key={state} className="rounded-md border px-2 py-1">
                {state}: {n}
              </span>
            ))
          )}
        </div>
        {jobs.length > 0 && (
          <div className="mt-3 flex flex-col gap-2 text-sm">
            {jobs.map((job) => (
              <div key={job.job_id} className="rounded-md border p-2">
                <div className="break-all">
                  {mt("governance.jobLine", {
                    kind: job.kind,
                    state: job.state,
                    attempts: job.attempts,
                  })}
                </div>
                <div className="text-muted-foreground text-xs break-all">
                  {job.job_id}
                  {job.last_error ? ` · ${job.last_error}` : ""}
                </div>
                {jobReceipts[job.job_id] && (
                  <div className="text-muted-foreground mt-1 flex flex-wrap gap-2 text-xs">
                    {Object.entries(jobReceipts[job.job_id]).map(
                      ([state, count]) => (
                        <span
                          key={state}
                          className="rounded border px-1.5 py-0.5"
                        >
                          {state}: {count}
                        </span>
                      ),
                    )}
                  </div>
                )}
                {["blocked", "cancelled", "failed"].includes(job.state) && (
                  <Button
                    className="mt-2"
                    size="sm"
                    variant="outline"
                    onClick={() => requeue(job)}
                  >
                    {mt("governance.createSuccessor")}
                  </Button>
                )}
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.domainsTitle")}
        </h2>
        {domains.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {mt("governance.noDomains")}
          </p>
        ) : (
          <div className="flex flex-col gap-1 text-sm">
            {domains.map((d) => (
              <div key={d.domain_id} className="flex justify-between gap-2">
                <span className="truncate">{d.domain_id}</span>
                <span className="text-muted-foreground text-xs">
                  {d.status} · epoch {d.policy_epoch}
                </span>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.commitmentsTitle")}
        </h2>
        {commitments.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {mt("governance.noCommitments")}
          </p>
        ) : (
          <div className="flex flex-col gap-1 text-sm">
            {commitments.map((c) => (
              <div key={c.id} className="flex justify-between gap-2">
                <span className="truncate">{c.text}</span>
                <span className="text-muted-foreground text-xs">
                  {c.status} · {fmtDate(c.due_at)}
                </span>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="rounded-lg border p-4">
        <h2 className="mb-3 text-sm font-semibold">
          {mt("governance.summariesTitle")}
        </h2>
        <div className="mb-3 flex flex-wrap items-end gap-2 rounded-md border p-2.5 text-xs">
          <label className="text-muted-foreground flex flex-col gap-1">
            {mt("governance.suggestDomain")}
            <select
              className="text-foreground h-8 rounded-md border bg-transparent px-2 text-sm"
              value={suggestDomain}
              onChange={(e) => setSuggestDomain(e.target.value)}
            >
              <option value="">
                {mt("relationship.personaDomainDefault")}
              </option>
              {domains.map((d) => (
                <option key={d.domain_id} value={d.domain_id}>
                  {d.domain_id}
                </option>
              ))}
            </select>
          </label>
          <label className="text-muted-foreground flex flex-col gap-1">
            {mt("governance.suggestMinMembers")}
            <Input
              type="number"
              min={2}
              value={suggestMinMembers}
              onChange={(e) => setSuggestMinMembers(Number(e.target.value))}
              className="h-8 w-24"
            />
          </label>
          <Button
            size="sm"
            variant="outline"
            disabled={suggesting}
            onClick={suggest}
          >
            {suggesting
              ? mt("governance.suggesting")
              : mt("governance.suggestClusters")}
          </Button>
        </div>
        {clusters.length === 0 ? (
          <p className="text-muted-foreground text-sm">
            {mt("governance.noClusters")}
          </p>
        ) : (
          <div className="flex flex-col gap-3">
            {clusters.map((c) => {
              const capsule = capsules[c.id]
              return (
                <div key={c.id} className="rounded-md border p-3 text-sm">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate font-medium">
                        {c.title}
                        {c.status ? (
                          <span className="text-muted-foreground ml-2 rounded border px-1.5 py-0.5 text-[10px] font-normal">
                            {c.status}
                          </span>
                        ) : null}
                      </div>
                      <div className="text-muted-foreground text-xs">
                        {c.id}
                        {c.domain_id ? ` · ${c.domain_id}` : ""} ·{" "}
                        {mt("governance.generation", {
                          count: c.generation ?? 1,
                        })}
                        {c.stage_start
                          ? ` · ${fmtDate(c.stage_start)}${c.stage_end ? ` → ${fmtDate(c.stage_end)}` : ""}`
                          : ""}
                      </div>
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {c.status === "candidate" && (
                        <Button
                          size="sm"
                          variant="secondary"
                          onClick={() => approveCluster(c.id)}
                        >
                          {mt("governance.approveCluster")}
                        </Button>
                      )}
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => previewCapsule(c)}
                      >
                        {mt("governance.previewCapsule")}
                      </Button>
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => loadSummaries(c.id)}
                      >
                        {mt("governance.viewSummary")}
                      </Button>
                      <Button size="sm" onClick={() => generate(c.id)}>
                        {mt("governance.generateSummary")}
                      </Button>
                    </div>
                  </div>
                  {(summaries[c.id] ?? []).length > 0 && (
                    <div className="mt-2 flex flex-col gap-1">
                      {(summaries[c.id] ?? []).map((s) => (
                        <div key={s.id} className="text-xs">
                          <span className="text-muted-foreground">
                            v{s.version} · {s.status}
                          </span>{" "}
                          {s.summary}
                        </div>
                      ))}
                    </div>
                  )}
                  {capsule && (
                    <div className="bg-muted/30 mt-2 rounded-md border p-2 text-xs">
                      <div className="mb-1 flex flex-wrap items-center justify-between gap-2 font-medium">
                        <span>
                          {mt("governance.capsuleTitle", {
                            title: capsule.title,
                          })}
                        </span>
                        <span className="text-muted-foreground font-normal">
                          {mt("governance.capsuleTokens", {
                            tokens: capsule.total_tokens,
                          })}
                          {capsule.truncated
                            ? ` · ${mt("governance.capsuleTruncated")}`
                            : ""}
                        </span>
                      </div>
                      {(capsule.items ?? []).length === 0 ? (
                        <p className="text-muted-foreground">
                          {mt("governance.capsuleEmpty")}
                        </p>
                      ) : (
                        <ul className="flex flex-col gap-1">
                          {(capsule.items ?? []).map((item) => (
                            <li
                              key={`${item.entry_id}-${item.ordinal}`}
                              className="border-t pt-1 first:border-t-0 first:pt-0"
                            >
                              <span className="text-muted-foreground mr-1.5 font-mono">
                                #{item.ordinal} [{item.layer}/{item.realm}] (
                                {item.tokens}t)
                              </span>
                              <span>{item.text}</span>
                            </li>
                          ))}
                        </ul>
                      )}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </section>
      <GovernancePolicySections
        domains={domains}
        bindings={actorBindings}
        grants={processingGrants}
        onReload={load}
        onError={onError}
        onNotice={onNotice}
        confirm={confirm}
      />
      {confirmDialog}
    </div>
  )
}
