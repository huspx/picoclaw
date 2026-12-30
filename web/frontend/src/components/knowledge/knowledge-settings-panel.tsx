import {
  IconChevronDown,
  IconChevronRight,
  IconSettings,
} from "@tabler/icons-react"
import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import { useTranslation } from "react-i18next"

import { type KnowledgeSettings, knowledgeApi } from "@/api/knowledge"
import { getModels } from "@/api/models"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { showSaveSuccessOrRestartToast } from "@/lib/restart-required"
import { refreshGatewayState } from "@/store/gateway"

import {
  type KnowledgeSettingsFormDraft,
  type KnowledgeSettingsValidationCode,
  MAX_KNOWLEDGE_FILE_SIZE_MB,
  MAX_KNOWLEDGE_MIN_SCORE,
  MAX_KNOWLEDGE_SEARCH_TOP_K,
  MAX_KNOWLEDGE_TOTAL_SIZE_MB,
  MIN_KNOWLEDGE_FILE_SIZE_MB,
  MIN_KNOWLEDGE_MIN_SCORE,
  MIN_KNOWLEDGE_TOP_K,
  MIN_KNOWLEDGE_TOTAL_SIZE_MB,
  buildKnowledgeSettingsPayload,
  knowledgeSettingsToDraft,
  validateKnowledgeSettingsForm,
} from "./knowledge-model"

const VALIDATION_ERROR_KEYS: Record<KnowledgeSettingsValidationCode, string> = {
  db_path_invalid: "knowledge.settings.validation.db_path_invalid",
  db_path_must_be_relative_db:
    "knowledge.settings.validation.db_path_must_be_relative_db",
  max_file_size_invalid: "knowledge.settings.validation.max_file_size_invalid",
  max_total_size_invalid:
    "knowledge.settings.validation.max_total_size_invalid",
  max_total_size_lt_file_size:
    "knowledge.settings.validation.max_total_size_lt_file_size",
  top_k_invalid: "knowledge.settings.validation.top_k_invalid",
  min_score_invalid: "knowledge.settings.validation.min_score_invalid",
}

function isAbortError(err: unknown): boolean {
  return err instanceof Error && err.name === "AbortError"
}

interface KnowledgeSettingsPanelProps {
  onSaved: () => void | Promise<void>
}

export function KnowledgeSettingsPanel({
  onSaved,
}: KnowledgeSettingsPanelProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [hasLoaded, setHasLoaded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState("")
  const [settings, setSettings] = useState<KnowledgeSettings | null>(null)
  const [draft, setDraft] = useState<KnowledgeSettingsFormDraft | null>(null)
  const [modelNames, setModelNames] = useState<string[]>([])

  const abortRef = useRef<AbortController | null>(null)
  const reqSeqRef = useRef(0)

  const loadData = useCallback(async () => {
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    const seq = ++reqSeqRef.current
    setLoading(true)
    setError("")
    try {
      const [settingsRes, modelsRes] = await Promise.all([
        knowledgeApi.getSettings(controller.signal),
        getModels().catch(() => null),
      ])
      if (controller.signal.aborted || seq !== reqSeqRef.current) return
      setSettings(settingsRes)
      setDraft(knowledgeSettingsToDraft(settingsRes))
      setModelNames(
        modelsRes
          ? Array.from(
              new Set(
                modelsRes.models.map((m) => m.model_name).filter(Boolean),
              ),
            )
          : [],
      )
      setHasLoaded(true)
    } catch (err) {
      if (
        isAbortError(err) ||
        controller.signal.aborted ||
        seq !== reqSeqRef.current
      ) {
        return
      }
      setError(
        err instanceof Error ? err.message : t("knowledge.settings.load_error"),
      )
    } finally {
      if (!controller.signal.aborted && seq === reqSeqRef.current) {
        setLoading(false)
      }
    }
  }, [t])

  useEffect(() => {
    return () => {
      abortRef.current?.abort()
    }
  }, [])

  const handleToggle = () => {
    const nextOpen = !open
    setOpen(nextOpen)
    if (nextOpen && !hasLoaded && !loading) {
      void loadData()
    }
  }

  const validationIssues = useMemo(
    () => (draft ? validateKnowledgeSettingsForm(draft) : []),
    [draft],
  )
  const hasValidationErrors = validationIssues.length > 0

  const embeddingOptions = useMemo(() => {
    const current = draft?.embedding_model.trim() ?? ""
    if (!current || modelNames.includes(current)) {
      return modelNames
    }
    return [current, ...modelNames]
  }, [draft?.embedding_model, modelNames])

  const patchDraft = <K extends keyof KnowledgeSettingsFormDraft>(
    key: K,
    value: KnowledgeSettingsFormDraft[K],
  ) => {
    setDraft((prev) => (prev ? { ...prev, [key]: value } : prev))
    if (error) setError("")
  }

  const handleSubmit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!draft || saving || hasValidationErrors) return
    setSaving(true)
    setError("")
    try {
      const updated = await knowledgeApi.updateSettings(
        buildKnowledgeSettingsPayload(draft),
      )
      setSettings(updated)
      setDraft(knowledgeSettingsToDraft(updated))
      const gateway = await refreshGatewayState({ force: true })
      showSaveSuccessOrRestartToast(
        t,
        t("knowledge.settings.saved"),
        t("knowledge.title"),
        gateway?.restartRequired === true,
      )
      await onSaved()
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t("knowledge.settings.save_error"),
      )
    } finally {
      setSaving(false)
    }
  }

  const inheritedModel = settings?.inherited_embedding_model?.trim() ?? ""
  const effectiveModel = settings?.effective_embedding_model?.trim() ?? ""

  return (
    <Card size="sm">
      <CardHeader className="flex flex-row items-center justify-between gap-3">
        <div className="min-w-0">
          <CardTitle className="flex items-center gap-2">
            <IconSettings className="text-muted-foreground size-4 shrink-0" />
            <span>{t("knowledge.settings.title")}</span>
            {effectiveModel && (
              <Badge variant="outline" className="font-mono text-xs">
                {effectiveModel}
              </Badge>
            )}
          </CardTitle>
          <CardDescription className="mt-1">
            {t("knowledge.settings.description")}
          </CardDescription>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-expanded={open}
          onClick={handleToggle}
          className="shrink-0"
        >
          {open ? (
            <IconChevronDown className="size-4" />
          ) : (
            <IconChevronRight className="size-4" />
          )}
          {open
            ? t("knowledge.settings.collapse")
            : t("knowledge.settings.expand")}
        </Button>
      </CardHeader>

      {open && (
        <CardContent className="flex flex-col gap-4">
          {error && (
            <div className="rounded-lg bg-red-500/10 p-3 text-sm text-red-600 dark:text-red-400">
              {error}
            </div>
          )}

          {loading && !draft && (
            <p className="text-muted-foreground text-sm">
              {t("knowledge.settings.loading")}
            </p>
          )}

          {!loading && !draft && (
            <div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void loadData()}
              >
                {t("knowledge.settings.retry")}
              </Button>
            </div>
          )}

          {draft && (
            <form onSubmit={handleSubmit} className="flex flex-col gap-4">
              <div className="grid gap-4 sm:grid-cols-2">
                <div className="flex flex-col gap-1.5 sm:col-span-2">
                  <Label htmlFor="knowledge-settings-embedding-model">
                    {t("knowledge.settings.embedding_model_label")}
                  </Label>
                  <select
                    id="knowledge-settings-embedding-model"
                    className="border-input bg-background h-9 w-full rounded-md border px-3 text-sm"
                    value={draft.embedding_model}
                    disabled={saving}
                    onChange={(event) =>
                      patchDraft("embedding_model", event.target.value)
                    }
                  >
                    <option value="">
                      {inheritedModel
                        ? t(
                            "knowledge.settings.embedding_model_inherit_with_value",
                            { model: inheritedModel },
                          )
                        : t("knowledge.settings.embedding_model_inherit")}
                    </option>
                    {embeddingOptions.map((name) => (
                      <option key={name} value={name}>
                        {name}
                      </option>
                    ))}
                  </select>
                  <p className="text-muted-foreground text-xs">
                    {effectiveModel
                      ? t("knowledge.settings.embedding_model_effective", {
                          model: effectiveModel,
                        })
                      : t("knowledge.settings.embedding_model_hint")}
                  </p>
                </div>

                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="knowledge-settings-top-k">
                    {t("knowledge.settings.top_k_label")}
                  </Label>
                  <Input
                    id="knowledge-settings-top-k"
                    type="number"
                    min={MIN_KNOWLEDGE_TOP_K}
                    max={MAX_KNOWLEDGE_SEARCH_TOP_K}
                    step={1}
                    disabled={saving}
                    value={draft.top_k}
                    onChange={(event) =>
                      patchDraft("top_k", event.target.value)
                    }
                  />
                  <p className="text-muted-foreground text-xs">
                    {t("knowledge.settings.top_k_hint")}
                  </p>
                </div>

                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="knowledge-settings-min-score">
                    {t("knowledge.settings.min_score_label")}
                  </Label>
                  <Input
                    id="knowledge-settings-min-score"
                    type="number"
                    min={MIN_KNOWLEDGE_MIN_SCORE}
                    max={MAX_KNOWLEDGE_MIN_SCORE}
                    step={0.01}
                    disabled={saving}
                    value={draft.min_score}
                    onChange={(event) =>
                      patchDraft("min_score", event.target.value)
                    }
                  />
                  <p className="text-muted-foreground text-xs">
                    {t("knowledge.settings.min_score_hint")}
                  </p>
                </div>

                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="knowledge-settings-max-file-size">
                    {t("knowledge.settings.max_file_size_label")}
                  </Label>
                  <Input
                    id="knowledge-settings-max-file-size"
                    type="number"
                    min={MIN_KNOWLEDGE_FILE_SIZE_MB}
                    max={MAX_KNOWLEDGE_FILE_SIZE_MB}
                    step={1}
                    disabled={saving}
                    value={draft.max_file_size_mb}
                    onChange={(event) =>
                      patchDraft("max_file_size_mb", event.target.value)
                    }
                  />
                  <p className="text-muted-foreground text-xs">
                    {t("knowledge.settings.max_file_size_hint")}
                  </p>
                </div>

                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="knowledge-settings-max-total-size">
                    {t("knowledge.settings.max_total_size_label")}
                  </Label>
                  <Input
                    id="knowledge-settings-max-total-size"
                    type="number"
                    min={MIN_KNOWLEDGE_TOTAL_SIZE_MB}
                    max={MAX_KNOWLEDGE_TOTAL_SIZE_MB}
                    step={1}
                    disabled={saving}
                    value={draft.max_total_size_mb}
                    onChange={(event) =>
                      patchDraft("max_total_size_mb", event.target.value)
                    }
                  />
                  <p className="text-muted-foreground text-xs">
                    {t("knowledge.settings.max_total_size_hint")}
                  </p>
                </div>

                <div className="flex flex-col gap-1.5 sm:col-span-2">
                  <Label htmlFor="knowledge-settings-db-path">
                    {t("knowledge.settings.db_path_label")}
                  </Label>
                  <Input
                    id="knowledge-settings-db-path"
                    type="text"
                    disabled={saving}
                    value={draft.db_path}
                    placeholder="knowledge/rag.db"
                    onChange={(event) =>
                      patchDraft("db_path", event.target.value)
                    }
                  />
                  <p className="text-muted-foreground text-xs">
                    {t("knowledge.settings.db_path_hint")}
                  </p>
                </div>
              </div>

              {hasValidationErrors && (
                <ul className="list-disc space-y-0.5 rounded-md border border-amber-500/40 bg-amber-500/10 py-2 pr-3 pl-6 text-xs text-amber-800 dark:text-amber-200">
                  {validationIssues.map((code) => (
                    <li key={code}>{t(VALIDATION_ERROR_KEYS[code])}</li>
                  ))}
                </ul>
              )}

              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="text-muted-foreground text-xs">
                  {t("knowledge.settings.save_hint")}
                </p>
                <div className="flex items-center gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={loading || saving}
                    onClick={() => void loadData()}
                  >
                    {t("knowledge.settings.reload")}
                  </Button>
                  <Button
                    type="submit"
                    size="sm"
                    disabled={saving || hasValidationErrors}
                  >
                    {saving
                      ? t("knowledge.settings.saving")
                      : t("knowledge.settings.save")}
                  </Button>
                </div>
              </div>
            </form>
          )}
        </CardContent>
      )}
    </Card>
  )
}
