import { useState } from "react"

import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  type MemoryActorBinding,
  type MemoryDomain,
  type MemoryProcessingGrant,
  type MemoryProcessingGrantSimulation,
  memoryApi,
} from "@/lib/memory-api"

import {
  MEMORY_GRANT_DATA_SCOPES,
  MEMORY_PROCESSING_PURPOSES,
  filterProcessingGrants,
  recipientPlaceholderForPurpose,
  validateActorBindingDraft,
  validateProcessingGrantDraft,
} from "../governance-policy-sections-model"
import { useMemoryT } from "../memory-shared"

interface GovernancePolicySectionsProps {
  domains: MemoryDomain[]
  bindings: MemoryActorBinding[]
  grants: MemoryProcessingGrant[]
  onReload: () => Promise<void>
  onError: (msg: string) => void
  onNotice: (msg: string) => void
  confirm: (message: string, action: () => Promise<void>) => void
}

export function GovernancePolicySections({
  domains,
  bindings,
  grants,
  onReload,
  onError,
  onNotice,
  confirm,
}: GovernancePolicySectionsProps) {
  const mt = useMemoryT()
  const [actorInput, setActorInput] = useState("")
  const [ownerInput, setOwnerInput] = useState("")
  const [channelScopeInput, setChannelScopeInput] = useState("")
  const [bindingBusy, setBindingBusy] = useState(false)

  const [grantOwner, setGrantOwner] = useState("")
  const [grantDomain, setGrantDomain] = useState("")
  const [grantPurpose, setGrantPurpose] = useState("chat")
  const [grantRecipient, setGrantRecipient] = useState("")
  const [grantScope, setGrantScope] = useState("long_term")
  const [grantBusy, setGrantBusy] = useState(false)

  const [filterPurpose, setFilterPurpose] = useState("")
  const [filterDomain, setFilterDomain] = useState("")

  const [simDomain, setSimDomain] = useState("legacy_unassigned")
  const [simPurpose, setSimPurpose] = useState("chat")
  const [simRecipient, setSimRecipient] = useState("")
  const [simBusy, setSimBusy] = useState(false)
  const [simResult, setSimResult] =
    useState<MemoryProcessingGrantSimulation | null>(null)

  const knownOwners = Array.from(
    new Set(
      domains.map((d) => (d.owner_principal_id ?? "").trim()).filter(Boolean),
    ),
  )

  const filteredGrants = filterProcessingGrants(grants, {
    purpose: filterPurpose,
    domainId: filterDomain,
  })

  const bindActor = async () => {
    const check = validateActorBindingDraft({
      canonical_actor: actorInput,
      owner_principal_id: ownerInput,
    })
    if (check !== "ok") {
      onError(mt(`governance.policy.${check}`))
      return
    }
    setBindingBusy(true)
    try {
      await memoryApi.bindActor({
        canonical_actor: actorInput.trim(),
        owner_principal_id: ownerInput.trim(),
        channel_scope: channelScopeInput.trim(),
      })
      setActorInput("")
      setChannelScopeInput("")
      onNotice(mt("governance.policy.bindingSaved"))
      await onReload()
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setBindingBusy(false)
    }
  }

  const revokeBinding = (b: MemoryActorBinding) => {
    confirm(
      mt("governance.policy.revokeBindingConfirm", {
        actor: b.canonical_actor,
        owner: b.owner_principal_id,
      }),
      async () => {
        try {
          await memoryApi.revokeActorBinding(
            b.canonical_actor,
            b.owner_principal_id,
          )
          onNotice(mt("governance.policy.bindingRevoked"))
          await onReload()
        } catch (e) {
          onError((e as Error).message)
        }
      },
    )
  }

  const createGrant = async () => {
    const check = validateProcessingGrantDraft({
      purpose: grantPurpose,
      recipient_ref: grantRecipient,
      data_scope: grantScope,
    })
    if (check !== "ok") {
      onError(mt(`governance.policy.${check}`))
      return
    }
    setGrantBusy(true)
    try {
      await memoryApi.grantProcessing({
        owner_principal_id: grantOwner.trim(),
        domain_id: grantDomain.trim(),
        purpose: grantPurpose,
        recipient_ref: grantRecipient.trim(),
        data_scope: grantScope,
      })
      setGrantRecipient("")
      onNotice(mt("governance.policy.grantSaved"))
      await onReload()
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setGrantBusy(false)
    }
  }

  const revokeGrant = (g: MemoryProcessingGrant) => {
    if (!g.id) return
    confirm(
      mt("governance.policy.revokeGrantConfirm", {
        purpose: g.purpose,
        recipient: g.recipient_ref,
      }),
      async () => {
        try {
          await memoryApi.revokeProcessingGrant(g.id!)
          onNotice(mt("governance.policy.grantRevoked"))
          await onReload()
        } catch (e) {
          onError((e as Error).message)
        }
      },
    )
  }

  const runSimulation = async () => {
    if (!simRecipient.trim()) {
      onError(mt("governance.policy.recipient_required"))
      return
    }
    setSimBusy(true)
    try {
      const res = await memoryApi.simulateProcessingGrant({
        domain_id: simDomain.trim() || "legacy_unassigned",
        purpose: simPurpose,
        recipient_ref: simRecipient.trim(),
      })
      setSimResult(res)
    } catch (e) {
      onError((e as Error).message)
    } finally {
      setSimBusy(false)
    }
  }

  return (
    <>
      <section className="rounded-lg border p-3 text-sm">
        <div className="mb-1 font-medium">
          {mt("governance.policy.actorBindingsTitle")}
        </div>
        <p className="text-muted-foreground mb-2 text-xs">
          {mt("governance.policy.actorBindingsHint")}
        </p>
        {knownOwners.length > 0 && (
          <p className="text-muted-foreground mb-2 text-xs">
            {mt("governance.policy.knownOwners")}: {knownOwners.join(", ")}
          </p>
        )}
        <div className="mb-3 grid gap-2 sm:grid-cols-[1.2fr_1fr_0.8fr_auto]">
          <Input
            value={actorInput}
            placeholder="telegram:123456"
            onChange={(e) => setActorInput(e.target.value)}
          />
          <Input
            value={ownerInput}
            placeholder={mt("governance.policy.ownerPlaceholder")}
            onChange={(e) => setOwnerInput(e.target.value)}
          />
          <Input
            value={channelScopeInput}
            placeholder={mt("governance.policy.channelScopePlaceholder")}
            onChange={(e) => setChannelScopeInput(e.target.value)}
          />
          <Button disabled={bindingBusy} onClick={bindActor}>
            {mt("governance.policy.bindAction")}
          </Button>
        </div>
        {bindings.length === 0 ? (
          <p className="text-muted-foreground text-xs">
            {mt("governance.policy.actorBindingsEmpty")}
          </p>
        ) : (
          <div className="flex flex-col gap-1.5">
            {bindings.map((b) => (
              <div
                key={b.id ?? `${b.canonical_actor}-${b.owner_principal_id}`}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 text-xs"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-mono font-medium">
                    {b.canonical_actor}
                  </span>
                  <span className="text-muted-foreground">→</span>
                  <span className="font-mono">{b.owner_principal_id}</span>
                  <Badge variant="outline">
                    {b.channel_scope || mt("governance.policy.allChannels")}
                  </Badge>
                  <span className="text-muted-foreground">
                    rev {b.binding_revision}
                  </span>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => revokeBinding(b)}
                >
                  {mt("governance.policy.revokeAction")}
                </Button>
              </div>
            ))}
          </div>
        )}
      </section>

      <section className="rounded-lg border p-3 text-sm">
        <div className="mb-1 font-medium">
          {mt("governance.policy.grantsTitle")}
        </div>
        <p className="text-muted-foreground mb-2 text-xs">
          {mt("governance.policy.grantsHint")}
        </p>
        <div className="mb-3 grid gap-2 sm:grid-cols-3 lg:grid-cols-[0.9fr_0.9fr_0.9fr_1.4fr_0.8fr_auto]">
          <Input
            value={grantOwner}
            placeholder={mt("governance.policy.grantOwnerPlaceholder")}
            onChange={(e) => setGrantOwner(e.target.value)}
          />
          <select
            className="border-input bg-background h-9 rounded-md border px-2 text-xs"
            value={grantDomain}
            onChange={(e) => setGrantDomain(e.target.value)}
          >
            <option value="">{mt("governance.policy.allDomains")}</option>
            {domains.map((d) => (
              <option key={d.domain_id} value={d.domain_id}>
                {d.domain_id}
              </option>
            ))}
          </select>
          <select
            className="border-input bg-background h-9 rounded-md border px-2 text-xs"
            value={grantPurpose}
            onChange={(e) => setGrantPurpose(e.target.value)}
          >
            {MEMORY_PROCESSING_PURPOSES.map((p) => (
              <option key={p} value={p}>
                {mt(`governance.policy.purpose_${p}`)}
              </option>
            ))}
          </select>
          <Input
            value={grantRecipient}
            placeholder={recipientPlaceholderForPurpose(grantPurpose)}
            onChange={(e) => setGrantRecipient(e.target.value)}
          />
          <select
            className="border-input bg-background h-9 rounded-md border px-2 text-xs"
            value={grantScope}
            onChange={(e) => setGrantScope(e.target.value)}
          >
            {MEMORY_GRANT_DATA_SCOPES.map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
          <Button disabled={grantBusy} onClick={createGrant}>
            {mt("governance.policy.grantAction")}
          </Button>
        </div>

        <div className="mb-2 flex flex-wrap items-center gap-2 text-xs">
          <select
            className="border-input bg-background h-8 rounded-md border px-2 text-xs"
            value={filterPurpose}
            onChange={(e) => setFilterPurpose(e.target.value)}
          >
            <option value="">{mt("governance.policy.allPurposes")}</option>
            {MEMORY_PROCESSING_PURPOSES.map((p) => (
              <option key={p} value={p}>
                {mt(`governance.policy.purpose_${p}`)}
              </option>
            ))}
          </select>
          <select
            className="border-input bg-background h-8 rounded-md border px-2 text-xs"
            value={filterDomain}
            onChange={(e) => setFilterDomain(e.target.value)}
          >
            <option value="">{mt("governance.policy.allDomains")}</option>
            {domains.map((d) => (
              <option key={d.domain_id} value={d.domain_id}>
                {d.domain_id}
              </option>
            ))}
          </select>
        </div>

        {filteredGrants.length === 0 ? (
          <p className="text-muted-foreground mb-3 text-xs">
            {mt("governance.policy.grantsEmpty")}
          </p>
        ) : (
          <div className="mb-3 flex flex-col gap-1.5">
            {filteredGrants.map((g) => (
              <div
                key={g.id ?? `${g.purpose}-${g.recipient_ref}-${g.domain_id}`}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border px-2.5 py-1.5 text-xs"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant="secondary">
                    {mt(`governance.policy.purpose_${g.purpose}`)}
                  </Badge>
                  <span className="font-mono font-medium">
                    {g.recipient_ref}
                  </span>
                  <Badge variant="outline">
                    {g.domain_id || mt("governance.policy.allDomains")}
                  </Badge>
                  <span className="text-muted-foreground">
                    owner:{" "}
                    {g.owner_principal_id ||
                      mt("governance.policy.installLevel")}
                  </span>
                  <span className="text-muted-foreground">
                    {g.data_scope || "long_term"} · rev {g.policy_revision}
                  </span>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => revokeGrant(g)}
                >
                  {mt("governance.policy.revokeAction")}
                </Button>
              </div>
            ))}
          </div>
        )}

        <div className="bg-muted/30 rounded-md border p-2.5">
          <div className="mb-1.5 text-xs font-medium">
            {mt("governance.policy.simulateTitle")}
          </div>
          <div className="grid gap-2 sm:grid-cols-[1fr_1fr_1.4fr_auto]">
            <select
              className="border-input bg-background h-8 rounded-md border px-2 text-xs"
              value={simDomain}
              onChange={(e) => setSimDomain(e.target.value)}
            >
              {domains.map((d) => (
                <option key={d.domain_id} value={d.domain_id}>
                  {d.domain_id}
                </option>
              ))}
              {!domains.some((d) => d.domain_id === "legacy_unassigned") && (
                <option value="legacy_unassigned">legacy_unassigned</option>
              )}
            </select>
            <select
              className="border-input bg-background h-8 rounded-md border px-2 text-xs"
              value={simPurpose}
              onChange={(e) => setSimPurpose(e.target.value)}
            >
              {MEMORY_PROCESSING_PURPOSES.map((p) => (
                <option key={p} value={p}>
                  {mt(`governance.policy.purpose_${p}`)}
                </option>
              ))}
            </select>
            <Input
              className="h-8 text-xs"
              value={simRecipient}
              placeholder={recipientPlaceholderForPurpose(simPurpose)}
              onChange={(e) => setSimRecipient(e.target.value)}
            />
            <Button
              size="sm"
              variant="outline"
              disabled={simBusy}
              onClick={runSimulation}
            >
              {mt("governance.policy.simulateAction")}
            </Button>
          </div>
          {simResult && (
            <div className="mt-2 flex flex-wrap items-center gap-2 text-xs">
              <Badge variant={simResult.allowed ? "default" : "destructive"}>
                {simResult.allowed
                  ? mt("governance.policy.simulateAllowed")
                  : mt("governance.policy.simulateDenied")}
              </Badge>
              <span className="text-muted-foreground font-mono">
                mode={simResult.mode || "off"} · reason={simResult.reason} ·
                owner=
                {simResult.effective_owner ||
                  mt("governance.policy.installLevel")}
                {simResult.matched_recipient
                  ? ` · matched=${simResult.matched_recipient}`
                  : ""}
              </span>
            </div>
          )}
        </div>
      </section>
    </>
  )
}
