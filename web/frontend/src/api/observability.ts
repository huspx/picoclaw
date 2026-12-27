import { requestJson } from "@/api/http"

export type UsageWindow = "24h" | "7d" | "30d" | "all"

export interface UsageBucket {
  key: string
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
}

export interface UsageSummary {
  window: string
  since_unix_ms?: number
  requests: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  daily_total_tokens: number
  by_model: UsageBucket[]
  by_provider: UsageBucket[]
  by_purpose: UsageBucket[]
}

export interface UsageSummaryResponse {
  source: "gateway" | "local"
  summary: UsageSummary
}

export function getUsageSummary(
  window: UsageWindow = "24h",
  signal?: AbortSignal,
): Promise<UsageSummaryResponse> {
  const params = new URLSearchParams({ window })
  return requestJson<UsageSummaryResponse>(
    `/api/usage/summary?${params.toString()}`,
    { signal },
  )
}

export function createGatewayLogStreamUrl(tail = 200): string {
  const params = new URLSearchParams({ tail: String(tail) })
  return `/api/gateway/logs/stream?${params.toString()}`
}

export function createGatewayEventStreamUrl(): string {
  return "/api/gateway/events/stream"
}

export interface GatewayRuntimeEvent {
  id: string
  kind: string
  time: string
  source: {
    component: string
    name?: string
  }
  scope?: Record<string, unknown>
  correlation?: Record<string, unknown>
  severity?: string
  payload?: unknown
  attrs?: Record<string, unknown>
}

export interface SSEFrame {
  event: string
  data: string
}

/**
 * Parses complete SSE frames from a streaming chunk buffer, returning
 * parsed frames and the trailing incomplete remainder.
 */
export function parseSSEFrames(buffer: string): {
  frames: SSEFrame[]
  remainder: string
} {
  const normalized = buffer.replace(/\r\n/g, "\n")
  const parts = normalized.split("\n\n")
  const remainder = parts.pop() ?? ""
  const frames: SSEFrame[] = []

  for (const rawBlock of parts) {
    if (!rawBlock) continue
    let eventName = "message"
    const dataLines: string[] = []
    for (const line of rawBlock.split("\n")) {
      if (!line || line.startsWith(":")) continue
      if (line.startsWith("event:")) {
        eventName = line.slice(6).trim() || "message"
      } else if (line.startsWith("data:")) {
        const value = line.slice(5)
        dataLines.push(value.startsWith(" ") ? value.slice(1) : value)
      }
    }
    if (dataLines.length === 0) continue
    frames.push({ event: eventName, data: dataLines.join("\n") })
  }

  return { frames, remainder }
}
