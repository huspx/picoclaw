import { useCallback, useEffect, useState } from "react"
import { useTranslation } from "react-i18next"

import {
  type EvolutionBackupMeta,
  type EvolutionColdPathReport,
  type EvolutionRollbackPreview,
  type EvolutionStatus,
  getEvolutionStatus,
  listEvolutionBackups,
  previewEvolutionRollback,
  rollbackEvolutionSkill,
  runEvolutionColdPath,
} from "@/api/evolution"
import { canConfirmEvolutionRollback } from "@/components/config/evolution-model"
import type { CoreConfigForm } from "@/components/config/form-model"
import {
  ConfigSectionCard,
  type UpdateCoreField,
} from "@/components/config/sections/section-shared"
import { Field, SwitchCardField } from "@/components/shared-form"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Textarea } from "@/components/ui/textarea"

interface EvolutionSectionProps {
  form: CoreConfigForm
  onFieldChange: UpdateCoreField
}

export function EvolutionSection({
  form,
  onFieldChange,
}: EvolutionSectionProps) {
  const { t } = useTranslation()

  const [status, setStatus] = useState<EvolutionStatus | null>(null)
  const [gatewayRunning, setGatewayRunning] = useState(false)
  const [backups, setBackups] = useState<EvolutionBackupMeta[]>([])
  const [loadingOps, setLoadingOps] = useState(false)
  const [runningColdPath, setRunningColdPath] = useState(false)
  const [lastRunSource, setLastRunSource] = useState<string | null>(null)
  const [lastReport, setLastReport] = useState<EvolutionColdPathReport | null>(
    null,
  )
  const [opsError, setOpsError] = useState<string | null>(null)
  const [opsNotice, setOpsNotice] = useState<string | null>(null)

  const [previewOpen, setPreviewOpen] = useState(false)
  const [previewLoading, setPreviewLoading] = useState(false)
  const [preview, setPreview] = useState<EvolutionRollbackPreview | null>(null)
  const [forceOverwrite, setForceOverwrite] = useState(false)
  const [rollingBack, setRollingBack] = useState(false)
  const [rollbackError, setRollbackError] = useState<string | null>(null)

  const refreshOps = useCallback(async () => {
    setLoadingOps(true)
    setOpsError(null)
    try {
      const [statusResp, backupsResp] = await Promise.all([
        getEvolutionStatus(),
        listEvolutionBackups(),
      ])
      setStatus(statusResp.status)
      setGatewayRunning(statusResp.gateway_running)
      setBackups(backupsResp.backups ?? [])
    } catch (err) {
      setOpsError(err instanceof Error ? err.message : String(err))
    } finally {
      setLoadingOps(false)
    }
  }, [])

  useEffect(() => {
    void refreshOps()
  }, [refreshOps])

  const handleRunColdPath = async () => {
    setRunningColdPath(true)
    setOpsError(null)
    setOpsNotice(null)
    try {
      const resp = await runEvolutionColdPath()
      setLastRunSource(resp.source)
      setLastReport(resp.report)
      setOpsNotice(
        t("pages.config.evolution_run_success", {
          runId: resp.report.run_id,
        }),
      )
      await refreshOps()
    } catch (err) {
      setOpsError(err instanceof Error ? err.message : String(err))
    } finally {
      setRunningColdPath(false)
    }
  }

  const handlePreviewRollback = async (backup: EvolutionBackupMeta) => {
    setPreviewOpen(true)
    setPreviewLoading(true)
    setPreview(null)
    setForceOverwrite(false)
    setRollbackError(null)
    try {
      const resp = await previewEvolutionRollback({
        skill_name: backup.skill_name,
        backup_id: backup.backup_id,
      })
      setPreview(resp)
    } catch (err) {
      setRollbackError(err instanceof Error ? err.message : String(err))
    } finally {
      setPreviewLoading(false)
    }
  }

  const handleConfirmRollback = async () => {
    if (!preview) {
      return
    }
    setRollingBack(true)
    setRollbackError(null)
    try {
      const result = await rollbackEvolutionSkill({
        skill_name: preview.skill_name,
        backup_id: preview.backup.backup_id,
        confirm: true,
        force: forceOverwrite,
      })
      setPreviewOpen(false)
      setPreview(null)
      setOpsNotice(
        t("pages.config.evolution_rollback_success", {
          skill: result.skill_name,
          backupId: result.restored_from_backup,
        }),
      )
      await refreshOps()
    } catch (err) {
      setRollbackError(err instanceof Error ? err.message : String(err))
    } finally {
      setRollingBack(false)
    }
  }

  return (
    <ConfigSectionCard
      title={t("pages.config.sections.evolution")}
      description={t("pages.config.evolution_section_hint")}
    >
      <SwitchCardField
        label={t("pages.config.evolution_enabled")}
        hint={t("pages.config.evolution_enabled_hint")}
        layout="setting-row"
        checked={form.evolutionEnabled}
        onCheckedChange={(checked) =>
          onFieldChange("evolutionEnabled", checked)
        }
      />

      <Field
        label={t("pages.config.evolution_mode")}
        hint={t("pages.config.evolution_mode_hint")}
        layout="setting-row"
      >
        <Select
          value={form.evolutionMode}
          onValueChange={(value) => onFieldChange("evolutionMode", value)}
        >
          <SelectTrigger aria-label={t("pages.config.evolution_mode")}>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="observe">
              {t("pages.config.evolution_mode_observe")}
            </SelectItem>
            <SelectItem value="draft">
              {t("pages.config.evolution_mode_draft")}
            </SelectItem>
            <SelectItem value="apply">
              {t("pages.config.evolution_mode_apply")}
            </SelectItem>
          </SelectContent>
        </Select>
      </Field>

      <Field
        label={t("pages.config.evolution_state_dir")}
        hint={t("pages.config.evolution_state_dir_hint")}
        layout="setting-row"
      >
        <Input
          value={form.evolutionStateDir}
          onChange={(e) => onFieldChange("evolutionStateDir", e.target.value)}
          placeholder="e.g. /var/lib/picoclaw/evolution"
        />
      </Field>

      <Field
        label={t("pages.config.evolution_min_task_count")}
        hint={t("pages.config.evolution_min_task_count_hint")}
        layout="setting-row"
      >
        <Input
          type="number"
          min={1}
          value={form.evolutionMinTaskCount}
          onChange={(e) =>
            onFieldChange("evolutionMinTaskCount", e.target.value)
          }
        />
      </Field>

      <Field
        label={t("pages.config.evolution_min_success_ratio")}
        hint={t("pages.config.evolution_min_success_ratio_hint")}
        layout="setting-row"
      >
        <Input
          type="number"
          min={0.01}
          max={1}
          step="0.05"
          value={form.evolutionMinSuccessRatio}
          onChange={(e) =>
            onFieldChange("evolutionMinSuccessRatio", e.target.value)
          }
        />
      </Field>

      <Field
        label={t("pages.config.evolution_cold_path_trigger")}
        hint={t("pages.config.evolution_cold_path_trigger_hint")}
        layout="setting-row"
      >
        <Select
          value={form.evolutionColdPathTrigger}
          onValueChange={(value) =>
            onFieldChange("evolutionColdPathTrigger", value)
          }
        >
          <SelectTrigger
            aria-label={t("pages.config.evolution_cold_path_trigger")}
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="after_turn">
              {t("pages.config.evolution_cold_path_after_turn")}
            </SelectItem>
            <SelectItem value="scheduled">
              {t("pages.config.evolution_cold_path_scheduled")}
            </SelectItem>
            <SelectItem value="manual">
              {t("pages.config.evolution_cold_path_manual")}
            </SelectItem>
          </SelectContent>
        </Select>
      </Field>

      {form.evolutionColdPathTrigger === "scheduled" && (
        <Field
          label={t("pages.config.evolution_cold_path_times")}
          hint={t("pages.config.evolution_cold_path_times_hint")}
          layout="setting-row"
        >
          <Textarea
            value={form.evolutionColdPathTimesText}
            placeholder={"03:00\n15:30"}
            className="min-h-[88px] font-mono text-xs"
            onChange={(e) =>
              onFieldChange("evolutionColdPathTimesText", e.target.value)
            }
          />
        </Field>
      )}

      <SwitchCardField
        label={t("pages.config.evolution_llm_enabled")}
        hint={t("pages.config.evolution_llm_enabled_hint")}
        layout="setting-row"
        checked={form.evolutionLLMEnabled}
        onCheckedChange={(checked) =>
          onFieldChange("evolutionLLMEnabled", checked)
        }
      />

      <Field
        label={t("pages.config.evolution_llm_allowed_receivers")}
        hint={t("pages.config.evolution_llm_allowed_receivers_hint")}
        layout="setting-row"
      >
        <Textarea
          value={form.evolutionLLMAllowedReceiversText}
          placeholder={"openai/gpt-4o-mini\nanthropic"}
          className="min-h-[76px] font-mono text-xs"
          onChange={(e) =>
            onFieldChange("evolutionLLMAllowedReceiversText", e.target.value)
          }
        />
      </Field>

      <div className="space-y-4 py-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <div className="text-sm font-medium">
              {t("pages.config.evolution_ops_title")}
            </div>
            <div className="text-muted-foreground text-xs">
              {t("pages.config.evolution_ops_hint")}
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={loadingOps || runningColdPath}
              onClick={() => void refreshOps()}
            >
              {t("pages.config.evolution_refresh")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={runningColdPath}
              onClick={() => void handleRunColdPath()}
            >
              {runningColdPath
                ? t("pages.config.evolution_run_running")
                : t("pages.config.evolution_run_now")}
            </Button>
          </div>
        </div>

        {status && (
          <div className="text-muted-foreground flex flex-wrap items-center gap-2 text-xs">
            <Badge variant={gatewayRunning ? "default" : "secondary"}>
              {gatewayRunning
                ? t("pages.config.evolution_gateway_online")
                : t("pages.config.evolution_gateway_offline")}
            </Badge>
            <span>
              {t("pages.config.evolution_status_counts", {
                tasks: status.task_count,
                patterns: status.pattern_count,
                drafts: status.draft_count,
                backups: status.backup_count,
              })}
            </span>
          </div>
        )}

        {opsError && (
          <div className="border-destructive/40 bg-destructive/10 text-destructive rounded-md border px-3 py-2 text-xs">
            {opsError}
          </div>
        )}

        {opsNotice && (
          <div className="border-border bg-muted/40 rounded-md border px-3 py-2 text-xs">
            {opsNotice}
          </div>
        )}

        {lastReport && (
          <div className="border-border bg-muted/30 space-y-1 rounded-md border px-3 py-2 font-mono text-xs">
            <div>
              {t("pages.config.evolution_report_summary", {
                source: lastRunSource ?? "local",
                mode: lastReport.mode || "observe",
                considered: lastReport.records_considered,
                clusters: lastReport.clusters_updated,
                created: lastReport.drafts_created,
                applied: lastReport.drafts_applied,
                quarantined: lastReport.drafts_quarantined,
              })}
            </div>
            {lastReport.skipped_reason && (
              <div className="text-muted-foreground">
                {t("pages.config.evolution_report_skipped", {
                  reason: lastReport.skipped_reason,
                })}
              </div>
            )}
          </div>
        )}

        <div className="space-y-2">
          <div className="text-xs font-medium">
            {t("pages.config.evolution_backups_title")}
          </div>
          {backups.length === 0 ? (
            <div className="text-muted-foreground text-xs">
              {t("pages.config.evolution_backups_empty")}
            </div>
          ) : (
            <div className="border-border divide-border/70 divide-y rounded-md border">
              {backups.slice(0, 20).map((backup) => (
                <div
                  key={`${backup.skill_name}:${backup.backup_id}`}
                  className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-xs"
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium">{backup.skill_name}</span>
                      <code className="text-muted-foreground">
                        {backup.backup_id}
                      </code>
                      <Badge variant="outline">
                        {backup.source || "legacy"}
                      </Badge>
                      {!backup.had_original && (
                        <Badge variant="secondary">
                          {t("pages.config.evolution_backup_created_skill")}
                        </Badge>
                      )}
                    </div>
                    <div className="text-muted-foreground">
                      {new Date(backup.created_at).toLocaleString()}
                    </div>
                  </div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => void handlePreviewRollback(backup)}
                  >
                    {t("pages.config.evolution_preview_rollback")}
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <Dialog
        open={previewOpen}
        onOpenChange={(nextOpen) => {
          if (rollingBack) return
          setPreviewOpen(nextOpen)
        }}
      >
        <DialogContent showCloseButton={!rollingBack} className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>
              {t("pages.config.evolution_rollback_dialog_title")}
            </DialogTitle>
            <DialogDescription>
              {preview
                ? t("pages.config.evolution_rollback_dialog_desc", {
                    skill: preview.skill_name,
                    backupId: preview.backup.backup_id,
                    action:
                      preview.action === "delete_created"
                        ? t("pages.config.evolution_rollback_action_delete")
                        : t("pages.config.evolution_rollback_action_restore"),
                  })
                : t("pages.config.evolution_rollback_loading")}
            </DialogDescription>
          </DialogHeader>

          {previewLoading && (
            <div className="text-muted-foreground py-4 text-xs">
              {t("pages.config.evolution_rollback_loading")}
            </div>
          )}

          {rollbackError && (
            <div className="border-destructive/40 bg-destructive/10 text-destructive rounded-md border px-3 py-2 text-xs">
              {rollbackError}
            </div>
          )}

          {preview && (
            <div className="space-y-3">
              {preview.drifted && (
                <div className="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs">
                  <div className="font-medium">
                    {t("pages.config.evolution_rollback_drifted_warning")}
                  </div>
                  <label className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={forceOverwrite}
                      onChange={(e) => setForceOverwrite(e.target.checked)}
                    />
                    <span>
                      {t("pages.config.evolution_rollback_force_label")}
                    </span>
                  </label>
                </div>
              )}
              <pre className="border-border bg-muted/40 max-h-80 overflow-auto rounded-md border p-3 font-mono text-xs whitespace-pre-wrap">
                {preview.diff_preview}
              </pre>
            </div>
          )}

          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={rollingBack}
              onClick={() => setPreviewOpen(false)}
            >
              {t("pages.config.evolution_rollback_cancel")}
            </Button>
            <Button
              type="button"
              variant="destructive"
              disabled={
                !canConfirmEvolutionRollback(
                  preview,
                  forceOverwrite,
                  rollingBack,
                )
              }
              onClick={() => void handleConfirmRollback()}
            >
              {rollingBack
                ? t("pages.config.evolution_rollback_applying")
                : t("pages.config.evolution_rollback_confirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </ConfigSectionCard>
  )
}
