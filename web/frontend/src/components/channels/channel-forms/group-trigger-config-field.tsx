import { useQuery } from "@tanstack/react-query"
import { useTranslation } from "react-i18next"

import { getModels } from "@/api/models"
import {
  type ArrayFieldFlusher,
  ChannelArrayListField,
} from "@/components/channels/channel-array-list-field"
import { Field, SwitchCardField } from "@/components/shared-form"
import { Input } from "@/components/ui/input"

function asRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : {}
}

function asBool(value: unknown, fallback = false): boolean {
  return typeof value === "boolean" ? value : fallback
}

function asStringArray(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((item): item is string => typeof item === "string")
    : []
}

function asNumberInput(value: unknown): string {
  if (typeof value === "number" && Number.isFinite(value)) return String(value)
  if (typeof value === "string") return value
  return ""
}

interface GroupTriggerConfigFieldProps {
  value: unknown
  onChange: (next: Record<string, unknown>) => void
  registerFlusher?: (
    fieldPath: string,
    flusher: ArrayFieldFlusher | null,
  ) => void
  resetVersion?: number
  showPrefixes?: boolean
  modelNames?: string[]
}

export function GroupTriggerConfigField({
  value,
  onChange,
  registerFlusher,
  resetVersion,
  showPrefixes = true,
  modelNames,
}: GroupTriggerConfigFieldProps) {
  const { t } = useTranslation()
  const { data: modelsData } = useQuery({
    queryKey: ["models"],
    queryFn: getModels,
    staleTime: 60_000,
    enabled: !modelNames,
  })
  const resolvedModelNames =
    modelNames ?? (modelsData?.models ?? []).map((m) => m.model_name)
  const groupTrigger = asRecord(value)
  const autoReply = asRecord(groupTrigger.auto_reply)
  const autoReplyEnabled = asBool(autoReply.enabled, false)

  const patchAutoReply = (patch: Record<string, unknown>) => {
    const nextAutoReply = {
      ...autoReply,
      ...patch,
    }
    const next: Record<string, unknown> = {
      ...groupTrigger,
      auto_reply: nextAutoReply,
    }
    // Auto-reply evaluates unmentioned group messages through its confidence
    // gate. Keep mention_only enabled so they never fall through to normal
    // full-turn replies when auto-reply is switched on.
    if (nextAutoReply.enabled === true) {
      next.mention_only = true
    }
    onChange(next)
  }

  return (
    <div className="space-y-4">
      <SwitchCardField
        label={t("channels.field.groupTriggerMentionOnly")}
        hint={t("channels.form.desc.groupTriggerMentionOnly")}
        checked={asBool(groupTrigger.mention_only)}
        onCheckedChange={(checked) =>
          onChange({
            ...groupTrigger,
            mention_only: checked,
          })
        }
        ariaLabel={t("channels.field.groupTriggerMentionOnly")}
      />

      {showPrefixes && (
        <ChannelArrayListField
          label={t("channels.field.groupTriggerPrefixes")}
          hint={t("channels.form.desc.groupTriggerPrefixes")}
          value={asStringArray(groupTrigger.prefixes)}
          onChange={(next) =>
            onChange({
              ...groupTrigger,
              prefixes: next,
            })
          }
          placeholder={t("channels.field.groupTriggerPrefixes")}
          fieldPath="group_trigger.prefixes"
          registerFlusher={registerFlusher}
          resetVersion={resetVersion}
        />
      )}

      <div className="border-border space-y-3 rounded-lg border p-3">
        <SwitchCardField
          label={t("channels.field.groupAutoReplyEnabled")}
          hint={t("channels.form.desc.groupAutoReplyEnabled")}
          checked={autoReplyEnabled}
          onCheckedChange={(checked) => patchAutoReply({ enabled: checked })}
          ariaLabel={t("channels.field.groupAutoReplyEnabled")}
        />

        {autoReplyEnabled && (
          <div className="space-y-3 pt-1">
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <Field
                label={t("channels.field.groupAutoReplyThreshold")}
                hint={t("channels.form.desc.groupAutoReplyThreshold")}
              >
                <Input
                  type="number"
                  min={0.5}
                  max={1}
                  step={0.05}
                  placeholder="0.78"
                  value={asNumberInput(autoReply.confidence_threshold)}
                  onChange={(e) => {
                    const raw = e.target.value
                    patchAutoReply({
                      confidence_threshold:
                        raw === "" ? undefined : Number(raw),
                    })
                  }}
                />
              </Field>

              <Field
                label={t("channels.field.groupAutoReplyCooldown")}
                hint={t("channels.form.desc.groupAutoReplyCooldown")}
              >
                <Input
                  type="number"
                  min={10}
                  placeholder="180"
                  value={asNumberInput(autoReply.cooldown_seconds)}
                  onChange={(e) => {
                    const raw = e.target.value
                    patchAutoReply({
                      cooldown_seconds: raw === "" ? undefined : Number(raw),
                    })
                  }}
                />
              </Field>

              <Field
                label={t("channels.field.groupAutoReplyMaxPerHour")}
                hint={t("channels.form.desc.groupAutoReplyMaxPerHour")}
              >
                <Input
                  type="number"
                  min={1}
                  max={60}
                  placeholder="4"
                  value={asNumberInput(autoReply.max_replies_per_hour)}
                  onChange={(e) => {
                    const raw = e.target.value
                    patchAutoReply({
                      max_replies_per_hour:
                        raw === "" ? undefined : Number(raw),
                    })
                  }}
                />
              </Field>

              <Field
                label={t("channels.field.groupAutoReplyMinMessages")}
                hint={t("channels.form.desc.groupAutoReplyMinMessages")}
              >
                <Input
                  type="number"
                  min={0}
                  max={200}
                  placeholder="5"
                  value={asNumberInput(autoReply.min_messages_between_replies)}
                  onChange={(e) => {
                    const raw = e.target.value
                    patchAutoReply({
                      min_messages_between_replies:
                        raw === "" ? undefined : Number(raw),
                    })
                  }}
                />
              </Field>

              <Field
                label={t("channels.field.groupAutoReplyMinChars")}
                hint={t("channels.form.desc.groupAutoReplyMinChars")}
              >
                <Input
                  type="number"
                  min={0}
                  max={500}
                  placeholder="8"
                  value={asNumberInput(autoReply.min_message_chars)}
                  onChange={(e) => {
                    const raw = e.target.value
                    patchAutoReply({
                      min_message_chars: raw === "" ? undefined : Number(raw),
                    })
                  }}
                />
              </Field>

              <Field
                label={t("channels.field.groupAutoReplyContextMessages")}
                hint={t("channels.form.desc.groupAutoReplyContextMessages")}
              >
                <Input
                  type="number"
                  min={1}
                  max={30}
                  placeholder="12"
                  value={asNumberInput(autoReply.context_messages)}
                  onChange={(e) => {
                    const raw = e.target.value
                    patchAutoReply({
                      context_messages: raw === "" ? undefined : Number(raw),
                    })
                  }}
                />
              </Field>
            </div>

            <Field
              label={t("channels.field.groupAutoReplyJudgeModel")}
              hint={t("channels.form.desc.groupAutoReplyJudgeModel")}
            >
              <Input
                list="group-auto-reply-judge-models"
                value={
                  typeof autoReply.judge_model === "string"
                    ? autoReply.judge_model
                    : ""
                }
                placeholder={t("channels.form.desc.groupAutoReplyJudgeModel")}
                onChange={(e) =>
                  patchAutoReply({ judge_model: e.target.value })
                }
              />
              {resolvedModelNames.length > 0 && (
                <datalist id="group-auto-reply-judge-models">
                  {resolvedModelNames.map((name) => (
                    <option key={name} value={name} />
                  ))}
                </datalist>
              )}
            </Field>

            <SwitchCardField
              label={t("channels.field.groupAutoReplyQuietHours")}
              hint={t("channels.form.desc.groupAutoReplyQuietHours")}
              checked={asBool(autoReply.respect_quiet_hours, true)}
              onCheckedChange={(checked) =>
                patchAutoReply({ respect_quiet_hours: checked })
              }
              ariaLabel={t("channels.field.groupAutoReplyQuietHours")}
            />

            <div className="grid gap-3 sm:grid-cols-2">
              <ChannelArrayListField
                label={t("channels.field.groupAutoReplyAllowedGroups")}
                hint={t("channels.form.desc.groupAutoReplyAllowedGroups")}
                value={asStringArray(autoReply.allowed_groups)}
                onChange={(next) => patchAutoReply({ allowed_groups: next })}
                placeholder="group_id"
                fieldPath="group_trigger.auto_reply.allowed_groups"
                registerFlusher={registerFlusher}
                resetVersion={resetVersion}
              />
              <ChannelArrayListField
                label={t("channels.field.groupAutoReplyDeniedGroups")}
                hint={t("channels.form.desc.groupAutoReplyDeniedGroups")}
                value={asStringArray(autoReply.denied_groups)}
                onChange={(next) => patchAutoReply({ denied_groups: next })}
                placeholder="group_id"
                fieldPath="group_trigger.auto_reply.denied_groups"
                registerFlusher={registerFlusher}
                resetVersion={resetVersion}
              />
            </div>

            <p className="text-muted-foreground bg-muted/40 rounded-md p-2.5 text-xs">
              {t("channels.form.desc.groupAutoReplyPlatformNote")}
            </p>
          </div>
        )}
      </div>
    </div>
  )
}
