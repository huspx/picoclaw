import { IconAlertTriangle, IconRefresh } from "@tabler/icons-react"
import { Link } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"

import type { KnowledgeRebuildReport, KnowledgeStats } from "@/api/knowledge"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Skeleton } from "@/components/ui/skeleton"

import {
  formatBytes,
  resolveKnowledgeFTSDisplay,
  shouldShowRebuildBanner,
} from "./knowledge-model"

interface KnowledgeStatsBarProps {
  stats: KnowledgeStats | null
  isLoading: boolean
  isRebuilding: boolean
  rebuildReport: KnowledgeRebuildReport | null
  onRebuild: () => void
}

export function KnowledgeStatsBar({
  stats,
  isLoading,
  isRebuilding,
  rebuildReport,
  onRebuild,
}: KnowledgeStatsBarProps) {
  const { t } = useTranslation()

  if (isLoading && !stats) {
    return (
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-6">
        {Array.from({ length: 6 }).map((_, index) => (
          <Skeleton key={index} className="h-24 rounded-xl" />
        ))}
      </div>
    )
  }

  const showRebuild = shouldShowRebuildBanner(stats)
  const ftsDisplay = resolveKnowledgeFTSDisplay(stats)
  const ftsModeLabel =
    ftsDisplay.status === "uninitialized"
      ? t("knowledge.stats.fts_uninitialized")
      : ftsDisplay.status === "degraded"
        ? t("knowledge.stats.fts_degraded")
        : ftsDisplay.tokenizer
  const ftsModeHint =
    ftsDisplay.status === "uninitialized"
      ? t("knowledge.stats.fts_uninitialized_hint")
      : ftsDisplay.status === "degraded"
        ? t("knowledge.stats.fts_degraded_hint")
        : t("knowledge.stats.fts_ready_hint")
  const totalLimitLabel =
    stats && stats.max_total_size_mb > 0
      ? t("knowledge.stats.quota_limit", { maxMB: stats.max_total_size_mb })
      : undefined

  return (
    <div className="flex flex-col gap-4">
      {stats && !stats.enabled && (
        <div className="flex flex-col gap-3 rounded-xl border border-amber-500/30 bg-amber-500/10 p-4 text-sm text-amber-800 sm:flex-row sm:items-center sm:justify-between dark:text-amber-200">
          <div className="flex items-start gap-2.5">
            <IconAlertTriangle className="mt-0.5 size-4 shrink-0" />
            <div>
              <p className="font-medium">{t("knowledge.disabled.title")}</p>
              <p className="mt-0.5 opacity-90">
                {t("knowledge.disabled.description")}
              </p>
            </div>
          </div>
          <Button asChild variant="outline" size="sm" className="shrink-0">
            <Link to="/agent/tools">{t("knowledge.disabled.action")}</Link>
          </Button>
        </div>
      )}

      {showRebuild && (
        <div className="flex flex-col gap-3 rounded-xl border border-amber-500/40 bg-amber-500/15 p-4 text-sm text-amber-900 sm:flex-row sm:items-center sm:justify-between dark:text-amber-100">
          <div className="flex items-start gap-2.5">
            <IconAlertTriangle className="mt-0.5 size-4 shrink-0" />
            <div>
              <p className="font-medium">{t("knowledge.rebuild.title")}</p>
              <p className="mt-0.5 opacity-90">
                {t("knowledge.rebuild.description", {
                  count: stats?.pending_rebuild_count ?? 0,
                })}
              </p>
            </div>
          </div>
          <Button
            type="button"
            variant="default"
            size="sm"
            disabled={isRebuilding}
            onClick={onRebuild}
            className="shrink-0"
          >
            <IconRefresh
              className={`size-4 ${isRebuilding ? "animate-spin" : ""}`}
            />
            {isRebuilding
              ? t("knowledge.rebuild.running")
              : t("knowledge.rebuild.action")}
          </Button>
        </div>
      )}

      {rebuildReport && (
        <div className="rounded-xl border border-emerald-500/30 bg-emerald-500/10 p-4 text-sm text-emerald-900 dark:text-emerald-200">
          <p className="font-medium">{t("knowledge.rebuild.report_title")}</p>
          <p className="mt-1 opacity-90">
            {t("knowledge.rebuild.report_summary", {
              total: rebuildReport.total_manifest_docs,
              restored: rebuildReport.restored,
              skipped: rebuildReport.skipped,
              failed: rebuildReport.failed,
            })}
          </p>
          {rebuildReport.errors && rebuildReport.errors.length > 0 && (
            <ul className="mt-2 list-disc space-y-1 pl-5 text-xs text-red-700 dark:text-red-300">
              {rebuildReport.errors.map((err, index) => (
                <li key={index} className="break-all">
                  {err}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-6">
        <StatCard
          label={t("knowledge.stats.collections")}
          value={String(stats?.collections ?? 0)}
        />
        <StatCard
          label={t("knowledge.stats.documents")}
          value={String(stats?.documents ?? 0)}
        />
        <StatCard
          label={t("knowledge.stats.chunks")}
          value={String(stats?.chunks ?? 0)}
        />
        <StatCard
          label={t("knowledge.stats.embeddings")}
          value={String(stats?.embeddings ?? 0)}
          hint={
            stats?.embedding_model
              ? stats.embedding_model
              : t("knowledge.stats.embedding_unset")
          }
        />
        <StatCard
          label={t("knowledge.stats.total_bytes")}
          value={formatBytes(stats?.total_bytes ?? 0)}
          hint={totalLimitLabel}
        />
        <Card size="sm" className="gap-2">
          <CardContent className="flex flex-col gap-2">
            <span className="text-muted-foreground text-xs font-medium">
              {t("knowledge.stats.fts_mode")}
            </span>
            <span className="text-foreground truncate font-mono text-sm font-semibold">
              {ftsModeLabel}
            </span>
            <span
              className="text-muted-foreground truncate text-xs"
              title={ftsModeHint}
            >
              {ftsModeHint}
            </span>
            <div>
              <Badge variant={stats?.enabled ? "default" : "secondary"}>
                {stats?.enabled
                  ? t("knowledge.stats.status_enabled")
                  : t("knowledge.stats.status_disabled")}
              </Badge>
            </div>
          </CardContent>
        </Card>
      </div>
    </div>
  )
}

function StatCard({
  label,
  value,
  hint,
}: {
  label: string
  value: string
  hint?: string
}) {
  return (
    <Card size="sm" className="gap-1.5">
      <CardContent className="flex flex-col gap-1">
        <span className="text-muted-foreground text-xs font-medium">
          {label}
        </span>
        <span className="text-foreground text-2xl font-semibold tracking-tight">
          {value}
        </span>
        {hint && (
          <span className="text-muted-foreground truncate text-xs" title={hint}>
            {hint}
          </span>
        )}
      </CardContent>
    </Card>
  )
}
