import { useCallback, useEffect, useRef, useState } from "react"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  type MemoryDomain,
  type MemoryTimelineItem,
  memoryApi,
} from "@/lib/memory-api"

import { badge, fmtDate, isAbortError, useMemoryT } from "../memory-shared"

function dateInputToStartMs(raw: string): number | undefined {
  if (!raw) return undefined
  const ms = Date.parse(`${raw}T00:00:00`)
  return Number.isFinite(ms) ? ms : undefined
}

function dateInputToEndMs(raw: string): number | undefined {
  if (!raw) return undefined
  const ms = Date.parse(`${raw}T23:59:59.999`)
  return Number.isFinite(ms) ? ms : undefined
}

export function TimelineTab({ onError }: { onError: (v: string) => void }) {
  const mt = useMemoryT()
  const [items, setItems] = useState<MemoryTimelineItem[]>([])
  const [domains, setDomains] = useState<MemoryDomain[]>([])
  const [domainId, setDomainId] = useState("")
  const [realm, setRealm] = useState("")
  const [audience, setAudience] = useState("")
  const [startDate, setStartDate] = useState("")
  const [endDate, setEndDate] = useState("")
  const [limit, setLimit] = useState(100)
  const [loading, setLoading] = useState(false)
  const abortRef = useRef<AbortController | null>(null)
  const seqRef = useRef(0)

  const load = useCallback(
    (filters: {
      domainId: string
      realm: string
      audience: string
      startDate: string
      endDate: string
      limit: number
    }) => {
      abortRef.current?.abort()
      const controller = new AbortController()
      abortRef.current = controller
      const seq = ++seqRef.current
      setLoading(true)
      memoryApi
        .timeline(
          {
            domain_id: filters.domainId || undefined,
            realm: filters.realm || undefined,
            audience: filters.audience || undefined,
            start_at: dateInputToStartMs(filters.startDate),
            end_at: dateInputToEndMs(filters.endDate),
            limit: filters.limit,
          },
          controller.signal,
        )
        .then((res) => {
          if (controller.signal.aborted || seq !== seqRef.current) return
          setItems(res.items || [])
        })
        .catch((e: unknown) => {
          if (
            isAbortError(e) ||
            controller.signal.aborted ||
            seq !== seqRef.current
          ) {
            return
          }
          onError((e as Error).message)
        })
        .finally(() => {
          if (seq === seqRef.current) {
            setLoading(false)
          }
        })
    },
    [onError],
  )

  useEffect(() => {
    const controller = new AbortController()
    memoryApi
      .domains(controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setDomains(res.domains || [])
        }
      })
      .catch((e: unknown) => {
        if (!isAbortError(e)) {
          setDomains([])
        }
      })
    load({
      domainId: "",
      realm: "",
      audience: "",
      startDate: "",
      endDate: "",
      limit: 100,
    })
    return () => {
      controller.abort()
      abortRef.current?.abort()
    }
  }, [load])

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end gap-2 rounded-lg border p-3">
        <label className="text-muted-foreground flex flex-col gap-1 text-xs">
          {mt("timeline.domain")}
          <select
            className="text-foreground h-9 rounded-md border bg-transparent px-2 text-sm"
            value={domainId}
            onChange={(e) => setDomainId(e.target.value)}
          >
            <option value="">{mt("timeline.allDomains")}</option>
            {domains.map((d) => (
              <option key={d.domain_id} value={d.domain_id}>
                {d.domain_id}
              </option>
            ))}
          </select>
        </label>
        <label className="text-muted-foreground flex flex-col gap-1 text-xs">
          {mt("timeline.realm")}
          <select
            className="text-foreground h-9 rounded-md border bg-transparent px-2 text-sm"
            value={realm}
            onChange={(e) => setRealm(e.target.value)}
          >
            <option value="">{mt("entries.allRealms")}</option>
            <option value="real">real</option>
            <option value="fictional">fictional</option>
            <option value="work">work</option>
            <option value="unknown">unknown</option>
          </select>
        </label>
        <label className="text-muted-foreground flex flex-col gap-1 text-xs">
          {mt("timeline.audience")}
          <select
            className="text-foreground h-9 rounded-md border bg-transparent px-2 text-sm"
            value={audience}
            onChange={(e) => setAudience(e.target.value)}
          >
            <option value="">{mt("timeline.allAudiences")}</option>
            <option value="private">private</option>
            <option value="all">all</option>
          </select>
        </label>
        <label className="text-muted-foreground flex flex-col gap-1 text-xs">
          {mt("timeline.startDate")}
          <Input
            type="date"
            value={startDate}
            onChange={(e) => setStartDate(e.target.value)}
            className="h-9 w-40"
          />
        </label>
        <label className="text-muted-foreground flex flex-col gap-1 text-xs">
          {mt("timeline.endDate")}
          <Input
            type="date"
            value={endDate}
            onChange={(e) => setEndDate(e.target.value)}
            className="h-9 w-40"
          />
        </label>
        <label className="text-muted-foreground flex flex-col gap-1 text-xs">
          {mt("timeline.limit")}
          <select
            className="text-foreground h-9 rounded-md border bg-transparent px-2 text-sm"
            value={limit}
            onChange={(e) => setLimit(Number(e.target.value))}
          >
            <option value={50}>50</option>
            <option value={100}>100</option>
            <option value={200}>200</option>
          </select>
        </label>
        <Button
          variant="outline"
          disabled={loading}
          onClick={() =>
            load({ domainId, realm, audience, startDate, endDate, limit })
          }
        >
          {mt("common.search")}
        </Button>
      </div>

      {loading && items.length === 0 ? (
        <p className="text-muted-foreground text-sm">{mt("common.loading")}</p>
      ) : items.length === 0 ? (
        <div className="text-muted-foreground rounded-lg border p-6 text-center text-sm">
          {mt("timeline.empty")}
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          {items.map((item, idx) => (
            <div
              key={`${item.kind}-${item.entry_id || item.cluster_id || idx}-${item.timestamp}`}
              className="rounded-lg border p-3 text-sm"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-1.5">
                  {badge(item.kind)}
                  {badge(item.realm)}
                  {item.layer ? badge(item.layer) : null}
                  {item.audience ? badge(item.audience) : null}
                  {item.domain_id ? badge(item.domain_id) : null}
                </div>
                <div className="text-muted-foreground text-xs">
                  {fmtDate(item.timestamp)}
                  {item.end_timestamp && item.end_timestamp !== item.timestamp
                    ? ` → ${fmtDate(item.end_timestamp)}`
                    : ""}
                </div>
              </div>
              {item.title && (
                <div className="mt-1.5 font-medium">{item.title}</div>
              )}
              {item.text && (
                <p className="text-muted-foreground mt-1 whitespace-pre-wrap">
                  {item.text}
                </p>
              )}
              <div className="text-muted-foreground mt-1.5 flex flex-wrap gap-3 text-xs">
                <span>
                  {mt("timeline.evidenceCount", {
                    count: item.evidence_count,
                  })}
                </span>
                {item.entry_id && (
                  <span className="font-mono">{item.entry_id}</span>
                )}
                {item.cluster_id && (
                  <span className="font-mono">{item.cluster_id}</span>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
