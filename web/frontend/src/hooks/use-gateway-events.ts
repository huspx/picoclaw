import { useAtomValue } from "jotai"
import { useCallback, useEffect, useState } from "react"

import { launcherFetch } from "@/api/http"
import {
  type GatewayRuntimeEvent,
  createGatewayEventStreamUrl,
  parseSSEFrames,
} from "@/api/observability"
import { gatewayAtom } from "@/store/gateway"

const MAX_RUNTIME_EVENTS = 200
const ACTIVE_GATEWAY_STATUSES = [
  "running",
  "starting",
  "restarting",
  "stopping",
]

export function useGatewayEvents() {
  const [events, setEvents] = useState<GatewayRuntimeEvent[]>([])
  const [enabled, setEnabled] = useState(false)
  const [connected, setConnected] = useState(false)
  const [error, setError] = useState("")
  const gateway = useAtomValue(gatewayAtom)

  const clearEvents = useCallback(() => {
    setEvents([])
  }, [])

  useEffect(() => {
    if (!enabled || !ACTIVE_GATEWAY_STATUSES.includes(gateway.status)) {
      setConnected(false)
      if (!enabled) {
        setError("")
      }
      return
    }

    const controller = new AbortController()
    let active = true

    const connect = async () => {
      try {
        setError("")
        const response = await launcherFetch(createGatewayEventStreamUrl(), {
          headers: { Accept: "text/event-stream" },
          signal: controller.signal,
        })
        if (!response.ok || !response.body) {
          throw new Error(`HTTP ${response.status}`)
        }
        if (!active) return
        setConnected(true)

        const reader = response.body.getReader()
        const decoder = new TextDecoder()
        let buffer = ""

        while (active) {
          const { value, done } = await reader.read()
          if (done) break
          buffer += decoder.decode(value, { stream: true })
          const parsed = parseSSEFrames(buffer)
          buffer = parsed.remainder
          if (parsed.frames.length === 0) continue

          const incoming: GatewayRuntimeEvent[] = []
          for (const frame of parsed.frames) {
            try {
              const evt = JSON.parse(frame.data) as GatewayRuntimeEvent
              if (evt && typeof evt === "object") {
                incoming.push({
                  ...evt,
                  kind: evt.kind || frame.event,
                })
              }
            } catch {
              incoming.push({
                id: `raw-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
                kind: frame.event,
                time: new Date().toISOString(),
                source: { component: "gateway" },
                payload: frame.data,
              })
            }
          }
          if (incoming.length > 0 && active) {
            setEvents((prev) => {
              const next = [...incoming.reverse(), ...prev]
              return next.slice(0, MAX_RUNTIME_EVENTS)
            })
          }
        }
      } catch (err) {
        if (!active || (err instanceof Error && err.name === "AbortError")) {
          return
        }
        setError(err instanceof Error ? err.message : String(err))
      } finally {
        if (active) {
          setConnected(false)
        }
      }
    }

    void connect()

    return () => {
      active = false
      controller.abort()
      setConnected(false)
    }
  }, [enabled, gateway.status])

  return {
    events,
    enabled,
    connected,
    error,
    setEnabled,
    clearEvents,
  }
}
