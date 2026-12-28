import { useTranslation } from "react-i18next"

import type { ChannelConfig } from "@/api/channels"
import {
  type ArrayFieldFlusher,
  ChannelArrayListField,
} from "@/components/channels/channel-array-list-field"
import {
  asStringArray,
  parseAllowFromInput,
} from "@/components/channels/channel-array-utils"
import { getSecretInputPlaceholder } from "@/components/channels/channel-config-fields"
import { Field, KeyInput, SwitchCardField } from "@/components/shared-form"
import { Card, CardContent } from "@/components/ui/card"
import { Input } from "@/components/ui/input"

import { GroupTriggerConfigField } from "./group-trigger-config-field"
import { StreamingConfigField } from "./streaming-config-field"

interface TelegramFormProps {
  config: ChannelConfig
  onChange: (key: string, value: unknown) => void
  configuredSecrets: string[]
  fieldErrors?: Record<string, string>
  registerArrayFieldFlusher?: (
    fieldPath: string,
    flusher: ArrayFieldFlusher | null,
  ) => void
  arrayFieldResetVersion?: number
}

function asString(value: unknown): string {
  return typeof value === "string" ? value : ""
}

function asRecord(value: unknown): Record<string, unknown> {
  if (value && typeof value === "object" && !Array.isArray(value)) {
    return value as Record<string, unknown>
  }
  return {}
}

function asBool(value: unknown): boolean {
  return value === true
}

export function TelegramForm({
  config,
  onChange,
  configuredSecrets,
  fieldErrors = {},
  registerArrayFieldFlusher,
  arrayFieldResetVersion,
}: TelegramFormProps) {
  const { t } = useTranslation()
  const typingConfig = asRecord(config.typing)
  const placeholderConfig = asRecord(config.placeholder)
  const placeholderEnabled = asBool(placeholderConfig.enabled)
  const botSettings = asRecord(config.bot_settings)
  const botSettingsEnabled = Object.keys(botSettings).length > 0

  return (
    <div className="space-y-6">
      <Card className="shadow-sm">
        <CardContent className="divide-border/60 divide-y px-6 py-0 [&>div]:py-5">
          <Field
            label={t("channels.field.token")}
            required
            hint={t("channels.form.desc.token")}
            error={fieldErrors.token}
          >
            <KeyInput
              value={asString(config._token)}
              onChange={(v) => onChange("_token", v)}
              placeholder={getSecretInputPlaceholder(
                configuredSecrets,
                "token",
                t("channels.field.secretHintSet"),
                t("channels.field.tokenPlaceholder"),
              )}
            />
          </Field>

          <Field
            label={t("channels.field.baseUrl")}
            hint={t("channels.form.desc.baseUrl")}
          >
            <Input
              value={asString(config.base_url)}
              onChange={(e) => onChange("base_url", e.target.value)}
              placeholder="https://api.telegram.org"
            />
          </Field>
        </CardContent>
      </Card>

      <Card className="shadow-sm">
        <CardContent className="divide-border/60 divide-y px-6 py-0 [&>div]:py-5">
          <Field
            label={t("channels.field.proxy")}
            hint={t("channels.form.desc.proxy")}
          >
            <Input
              value={asString(config.proxy)}
              onChange={(e) => onChange("proxy", e.target.value)}
              placeholder="http://127.0.0.1:7890"
            />
          </Field>
          <ChannelArrayListField
            label={t("channels.field.allowFrom")}
            hint={t("channels.form.desc.allowFrom")}
            value={asStringArray(config.allow_from)}
            onChange={(value) => onChange("allow_from", value)}
            placeholder={t("channels.field.allowFromPlaceholder")}
            parser={parseAllowFromInput}
            fieldPath="allow_from"
            registerFlusher={registerArrayFieldFlusher}
            resetVersion={arrayFieldResetVersion}
          />
          <ChannelArrayListField
            label={t("channels.field.dmAllowFrom")}
            hint={t("channels.form.desc.dmAllowFrom")}
            value={asStringArray(config.dm_allow_from)}
            onChange={(value) => onChange("dm_allow_from", value)}
            placeholder={t("channels.field.allowFromPlaceholder")}
            parser={parseAllowFromInput}
            fieldPath="dm_allow_from"
            registerFlusher={registerArrayFieldFlusher}
            resetVersion={arrayFieldResetVersion}
          />
          <ChannelArrayListField
            label={t("channels.field.groupAllowFrom")}
            hint={t("channels.form.desc.groupAllowFrom")}
            value={asStringArray(config.group_allow_from)}
            onChange={(value) => onChange("group_allow_from", value)}
            placeholder={t("channels.field.allowFromPlaceholder")}
            parser={parseAllowFromInput}
            fieldPath="group_allow_from"
            registerFlusher={registerArrayFieldFlusher}
            resetVersion={arrayFieldResetVersion}
          />
          <ChannelArrayListField
            label={t("channels.field.commandAllowFrom")}
            hint={t("channels.form.desc.commandAllowFrom")}
            value={asStringArray(config.command_allow_from)}
            onChange={(value) => onChange("command_allow_from", value)}
            placeholder={t("channels.field.allowFromPlaceholder")}
            parser={parseAllowFromInput}
            fieldPath="command_allow_from"
            registerFlusher={registerArrayFieldFlusher}
            resetVersion={arrayFieldResetVersion}
          />

          <div>
            <SwitchCardField
              label={t("channels.field.typingEnabled")}
              hint={t("channels.form.desc.typingEnabled")}
              checked={asBool(typingConfig.enabled)}
              onCheckedChange={(checked) =>
                onChange("typing", { ...typingConfig, enabled: checked })
              }
              ariaLabel={t("channels.field.typingEnabled")}
            />
          </div>

          <div>
            <StreamingConfigField
              value={config.streaming}
              onChange={(value) => onChange("streaming", value)}
            />
          </div>

          <div>
            <SwitchCardField
              label={t("channels.field.placeholderEnabled")}
              hint={t("channels.form.desc.placeholderEnabled")}
              checked={placeholderEnabled}
              onCheckedChange={(checked) =>
                onChange("placeholder", {
                  ...placeholderConfig,
                  enabled: checked,
                })
              }
              ariaLabel={t("channels.field.placeholderEnabled")}
            >
              {placeholderEnabled && (
                <div className="space-y-1">
                  <Input
                    value={asString(placeholderConfig.text)}
                    onChange={(e) =>
                      onChange("placeholder", {
                        ...placeholderConfig,
                        text: e.target.value,
                      })
                    }
                    placeholder={t("channels.field.placeholderText")}
                    aria-label={t("channels.field.placeholderText")}
                  />
                </div>
              )}
            </SwitchCardField>
          </div>

          <div>
            <SwitchCardField
              label={t("channels.field.useRichMessages")}
              hint={t("channels.form.desc.useRichMessages")}
              checked={asBool(config.use_rich_messages)}
              onCheckedChange={(checked) =>
                onChange("use_rich_messages", checked)
              }
              ariaLabel={t("channels.field.useRichMessages")}
            />
          </div>

          <div>
            <SwitchCardField
              label={t("channels.field.ephemeralApprovals")}
              hint={t("channels.form.desc.ephemeralApprovals")}
              checked={asBool(config.ephemeral_approvals)}
              onCheckedChange={(checked) =>
                onChange("ephemeral_approvals", checked)
              }
              ariaLabel={t("channels.field.ephemeralApprovals")}
            />
          </div>

          <div>
            <SwitchCardField
              label={t("channels.field.botSettingsEnabled")}
              hint={t("channels.form.desc.botSettingsEnabled")}
              checked={botSettingsEnabled}
              onCheckedChange={(checked) => {
                if (!checked) {
                  onChange("bot_settings", null)
                  return
                }
                onChange("bot_settings", { ...botSettings })
              }}
              ariaLabel={t("channels.field.botSettingsEnabled")}
            />
            {botSettingsEnabled && (
              <div className="mt-4 space-y-4">
                <Field
                  label={t("channels.field.botSettingsInlinePlaceholder")}
                  hint={t("channels.form.desc.botSettingsInlinePlaceholder")}
                >
                  <Input
                    value={asString(botSettings.inline_query_placeholder)}
                    onChange={(e) =>
                      onChange("bot_settings", {
                        ...botSettings,
                        inline_query_placeholder: e.target.value,
                      })
                    }
                  />
                </Field>
                <Field
                  label={t("channels.field.botSettingsFeedbackDenominator")}
                  hint={t("channels.form.desc.botSettingsFeedbackDenominator")}
                >
                  <Input
                    type="number"
                    value={
                      typeof botSettings.inline_feedback_share_denominator ===
                      "number"
                        ? botSettings.inline_feedback_share_denominator
                        : 0
                    }
                    onChange={(e) =>
                      onChange("bot_settings", {
                        ...botSettings,
                        inline_feedback_share_denominator:
                          Number(e.target.value) || 0,
                      })
                    }
                  />
                </Field>
                <Field
                  label={t("channels.field.botSettingsCallbackQueryMode")}
                  hint={t("channels.form.desc.botSettingsCallbackQueryMode")}
                >
                  <Input
                    value={asString(botSettings.callback_query_mode)}
                    placeholder="default"
                    onChange={(e) =>
                      onChange("bot_settings", {
                        ...botSettings,
                        callback_query_mode: e.target.value,
                      })
                    }
                  />
                </Field>
                {(
                  [
                    [
                      "can_read_all_group_messages",
                      "channels.field.botSettingsReadAllGroupMessages",
                      "channels.form.desc.botSettingsReadAllGroupMessages",
                    ],
                    [
                      "supports_inline_queries",
                      "channels.field.botSettingsSupportsInlineQueries",
                      "channels.form.desc.botSettingsSupportsInlineQueries",
                    ],
                    [
                      "can_join_groups",
                      "channels.field.botSettingsCanJoinGroups",
                      "channels.form.desc.botSettingsCanJoinGroups",
                    ],
                  ] as const
                ).map(([key, labelKey, hintKey]) => (
                  <SwitchCardField
                    key={key}
                    label={t(labelKey)}
                    hint={t(hintKey)}
                    checked={asBool(botSettings[key])}
                    onCheckedChange={(checked) =>
                      onChange("bot_settings", {
                        ...botSettings,
                        [key]: checked,
                      })
                    }
                    ariaLabel={t(labelKey)}
                  />
                ))}
              </div>
            )}
          </div>

          <div>
            <GroupTriggerConfigField
              value={config.group_trigger}
              onChange={(next) => onChange("group_trigger", next)}
              registerFlusher={registerArrayFieldFlusher}
              resetVersion={arrayFieldResetVersion}
            />
          </div>
        </CardContent>
      </Card>
    </div>
  )
}
