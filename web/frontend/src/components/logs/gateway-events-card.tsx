import { IconBolt, IconTrash } from "@tabler/icons-react"
import { useMemo, useState } from "react"
import { useTranslation } from "react-i18next"

import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { useGatewayEvents } from "@/hooks/use-gateway-events"

function formatEventSummary(payload: unknown): string {
  if (payload === undefined || payload === null) return ""
  try {
    const raw = JSON.stringify(payload)
    return raw.length > 240 ? `${raw.slice(0, 240)}…` : raw
  } catch {
    return String(payload)
  }
}

export function GatewayEventsCard() {
  const { t } = useTranslation()
  const { events, enabled, connected, error, setEnabled, clearEvents } =
    useGatewayEvents()
  const [filter, setFilter] = useState("")

  const filteredEvents = useMemo(() => {
    const q = filter.trim().toLowerCase()
    if (!q) return events
    return events.filter((evt) => {
      const hay = [
        evt.kind,
        evt.source?.component,
        evt.source?.name,
        evt.severity,
        formatEventSummary(evt.payload),
      ]
        .filter(Boolean)
        .join(" ")
        .toLowerCase()
      return hay.includes(q)
    })
  }, [events, filter])

  const statusLabel = enabled
    ? connected
      ? t("pages.logs.events_live")
      : error
        ? t("pages.logs.events_error")
        : t("pages.logs.events_connecting")
    : t("pages.logs.events_idle")

  return (
    <div className="bg-card rounded-lg border p-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="text-sm font-medium">
            {t("pages.logs.events_title")}
          </span>
          <Badge variant={connected ? "default" : "secondary"}>
            {statusLabel}
          </Badge>
          {events.length > 0 && (
            <span className="text-muted-foreground text-xs">
              {filteredEvents.length}/{events.length}
            </span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {enabled && (
            <Input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder={t("pages.logs.events_filter_placeholder")}
              className="h-8 w-44 text-xs"
            />
          )}
          <Button
            variant={enabled ? "secondary" : "outline"}
            size="sm"
            onClick={() => setEnabled((prev) => !prev)}
          >
            <IconBolt className="size-3.5" />
            {enabled
              ? t("pages.logs.events_stop")
              : t("pages.logs.events_start")}
          </Button>
          {events.length > 0 && (
            <Button variant="outline" size="sm" onClick={clearEvents}>
              <IconTrash className="size-3.5" />
            </Button>
          )}
        </div>
      </div>

      {error && <p className="mt-2 text-xs text-red-500">{error}</p>}

      {enabled && (
        <div className="mt-2 max-h-44 overflow-y-auto rounded-md border">
          {filteredEvents.length === 0 ? (
            <p className="text-muted-foreground p-3 text-center text-xs">
              {t("pages.logs.events_empty")}
            </p>
          ) : (
            <ul className="divide-y text-xs">
              {filteredEvents.map((evt) => (
                <li
                  key={evt.id}
                  className="flex flex-col gap-0.5 px-2.5 py-1.5"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge
                        variant="outline"
                        className="font-mono text-[10px]"
                      >
                        {evt.kind}
                      </Badge>
                      <span className="text-muted-foreground">
                        {evt.source?.component}
                        {evt.source?.name ? `/${evt.source.name}` : ""}
                      </span>
                      {evt.severity && (
                        <Badge variant="secondary" className="text-[10px]">
                          {evt.severity}
                        </Badge>
                      )}
                    </div>
                    <span className="text-muted-foreground font-mono text-[10px]">
                      {evt.time ? new Date(evt.time).toLocaleTimeString() : ""}
                    </span>
                  </div>
                  {evt.payload !== undefined && (
                    <div className="text-muted-foreground truncate font-mono text-[11px]">
                      {formatEventSummary(evt.payload)}
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  )
}
