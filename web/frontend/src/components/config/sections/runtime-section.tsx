import { IconPlus, IconTrash } from "@tabler/icons-react"
import { useTranslation } from "react-i18next"

import {
  type CoreConfigForm,
  DM_SCOPE_OPTIONS,
  type IdentityLinkForm,
} from "@/components/config/form-model"
import {
  ConfigSectionCard,
  type UpdateCoreField,
} from "@/components/config/sections/section-shared"
import { Field, SwitchCardField } from "@/components/shared-form"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Textarea } from "@/components/ui/textarea"

interface RuntimeSectionProps {
  form: CoreConfigForm
  onFieldChange: UpdateCoreField
  onAddIdentityLink: () => void
  onRemoveIdentityLink: (id: string) => void
  onIdentityLinkChange: <K extends keyof IdentityLinkForm>(
    id: string,
    key: K,
    value: IdentityLinkForm[K],
  ) => void
}

export function RuntimeSection({
  form,
  onFieldChange,
  onAddIdentityLink,
  onRemoveIdentityLink,
  onIdentityLinkChange,
}: RuntimeSectionProps) {
  const { t } = useTranslation()
  const selectedDmScopeOption = DM_SCOPE_OPTIONS.find(
    (scope) => scope.value === form.dmScope,
  )

  return (
    <ConfigSectionCard title={t("pages.config.sections.runtime")}>
      <Field
        label={t("pages.config.session_scope")}
        hint={t("pages.config.session_scope_hint")}
        layout="setting-row"
      >
        <Select
          value={form.dmScopeMode === "custom" ? "__custom__" : form.dmScope}
          onValueChange={(value) => {
            if (value === "__custom__") return
            onFieldChange("dmScopeMode", "preset")
            onFieldChange("dmScope", value)
          }}
        >
          <SelectTrigger className="w-full">
            <SelectValue>
              {form.dmScopeMode === "custom"
                ? t("pages.config.session_scope_custom")
                : selectedDmScopeOption
                  ? t(
                      selectedDmScopeOption.labelKey,
                      selectedDmScopeOption.labelDefault,
                    )
                  : form.dmScope}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            {form.dmScopeMode === "custom" && (
              <SelectItem value="__custom__" disabled>
                {t("pages.config.session_scope_custom")}
              </SelectItem>
            )}
            {DM_SCOPE_OPTIONS.map((scope) => (
              <SelectItem key={scope.value} value={scope.value}>
                <div className="flex flex-col gap-0.5">
                  <span className="font-medium">{t(scope.labelKey)}</span>
                  <span className="text-muted-foreground text-xs">
                    {t(scope.descKey)}
                  </span>
                </div>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>

      <SwitchCardField
        label={t("pages.config.heartbeat_enabled")}
        hint={t("pages.config.heartbeat_enabled_hint")}
        layout="setting-row"
        checked={form.heartbeatEnabled}
        onCheckedChange={(checked) =>
          onFieldChange("heartbeatEnabled", checked)
        }
      />

      {form.heartbeatEnabled && (
        <>
          <Field
            label={t("pages.config.heartbeat_interval")}
            hint={t("pages.config.heartbeat_interval_hint")}
            layout="setting-row"
          >
            <Input
              type="number"
              min={1}
              value={form.heartbeatInterval}
              onChange={(e) =>
                onFieldChange("heartbeatInterval", e.target.value)
              }
            />
          </Field>

          <SwitchCardField
            label={t("pages.config.quiet_hours_enabled")}
            hint={t("pages.config.quiet_hours_enabled_hint")}
            layout="setting-row"
            checked={form.heartbeatQuietHoursEnabled}
            onCheckedChange={(checked) =>
              onFieldChange("heartbeatQuietHoursEnabled", checked)
            }
          />

          {form.heartbeatQuietHoursEnabled && (
            <Field
              label={t("pages.config.quiet_hours_window")}
              hint={t("pages.config.quiet_hours_window_hint")}
              layout="setting-row"
              controlClassName="md:max-w-[32rem]"
            >
              <div className="grid gap-2 sm:grid-cols-3">
                <Input
                  value={form.heartbeatQuietHoursStart}
                  placeholder="23:00"
                  aria-label={t("pages.config.quiet_hours_start")}
                  onChange={(e) =>
                    onFieldChange("heartbeatQuietHoursStart", e.target.value)
                  }
                />
                <Input
                  value={form.heartbeatQuietHoursEnd}
                  placeholder="08:00"
                  aria-label={t("pages.config.quiet_hours_end")}
                  onChange={(e) =>
                    onFieldChange("heartbeatQuietHoursEnd", e.target.value)
                  }
                />
                <Input
                  value={form.heartbeatQuietHoursTimezone}
                  placeholder={t("pages.config.quiet_hours_timezone")}
                  aria-label={t("pages.config.quiet_hours_timezone")}
                  onChange={(e) =>
                    onFieldChange("heartbeatQuietHoursTimezone", e.target.value)
                  }
                />
              </div>
            </Field>
          )}
        </>
      )}

      <SwitchCardField
        label={t("pages.config.usage_budget_enabled")}
        hint={t("pages.config.usage_budget_enabled_hint")}
        layout="setting-row"
        checked={form.usageBudgetEnabled}
        onCheckedChange={(checked) =>
          onFieldChange("usageBudgetEnabled", checked)
        }
      />

      {form.usageBudgetEnabled && (
        <>
          <Field
            label={t("pages.config.usage_budget_daily_limit")}
            hint={t("pages.config.usage_budget_daily_limit_hint")}
            layout="setting-row"
          >
            <Input
              type="number"
              min={0}
              value={form.usageBudgetDailyTokenLimit}
              onChange={(e) =>
                onFieldChange("usageBudgetDailyTokenLimit", e.target.value)
              }
            />
          </Field>

          <Field
            label={t("pages.config.usage_budget_per_turn_limit")}
            hint={t("pages.config.usage_budget_per_turn_limit_hint")}
            layout="setting-row"
          >
            <Input
              type="number"
              min={0}
              value={form.usageBudgetPerTurnTokenLimit}
              onChange={(e) =>
                onFieldChange("usageBudgetPerTurnTokenLimit", e.target.value)
              }
            />
          </Field>
        </>
      )}

      <Field
        label={t("pages.config.identity_links")}
        hint={t("pages.config.identity_links_hint")}
        layout="setting-row"
        controlClassName="md:max-w-2xl"
      >
        <div className="flex flex-col gap-3">
          {form.identityLinks.map((row) => (
            <div
              key={row.id}
              className="border-border flex flex-col gap-2 rounded-md border p-3"
            >
              <div className="flex items-center gap-2">
                <Input
                  value={row.canonicalId}
                  placeholder={t("pages.config.identity_links_id_placeholder")}
                  onChange={(e) =>
                    onIdentityLinkChange(row.id, "canonicalId", e.target.value)
                  }
                />
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => onRemoveIdentityLink(row.id)}
                >
                  <IconTrash className="size-4" />
                </Button>
              </div>
              <Textarea
                value={row.aliasesText}
                placeholder={t(
                  "pages.config.identity_links_aliases_placeholder",
                )}
                className="min-h-16 font-mono text-xs"
                onChange={(e) =>
                  onIdentityLinkChange(row.id, "aliasesText", e.target.value)
                }
              />
            </div>
          ))}
          <div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={onAddIdentityLink}
            >
              <IconPlus className="size-4" />
              {t("pages.config.identity_links_add")}
            </Button>
          </div>
        </div>
      </Field>
    </ConfigSectionCard>
  )
}
