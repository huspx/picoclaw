import { useTranslation } from "react-i18next"

import type { ChannelConfig } from "@/api/channels"
import {
  feishuMessagesProgressSelection,
  feishuStreamingSelection,
} from "@/components/channels/feishu-streaming-config"
import { Field, SwitchCardField } from "@/components/shared-form"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"

import { StreamingConfigField } from "./streaming-config-field"

export function FeishuStreamingFields({
  config,
  onChange,
}: {
  config: ChannelConfig
  onChange: (key: string, value: unknown) => void
}) {
  const { t } = useTranslation()
  const { mode, fallback } = feishuStreamingSelection(config)
  const messagesProgress = feishuMessagesProgressSelection(config)

  return (
    <>
      <div>
        <StreamingConfigField
          value={config.streaming}
          onChange={(value) => onChange("streaming", value)}
        />
      </div>
      <Field
        label={t("channels.feishuStreaming.mode")}
        hint={t("channels.feishuStreaming.modeHint")}
      >
        <Select
          value={mode}
          onValueChange={(value) => onChange("step_push_mode", value)}
        >
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="card">
              {t("channels.feishuStreaming.card")}
            </SelectItem>
            <SelectItem value="live">
              {t("channels.feishuStreaming.live")}
            </SelectItem>
            <SelectItem value="messages">
              {t("channels.feishuStreaming.messages")}
            </SelectItem>
          </SelectContent>
        </Select>
      </Field>
      {messagesProgress.editable && (
        <SwitchCardField
          label={t("channels.feishuStreaming.messagesProgress")}
          hint={t("channels.feishuStreaming.messagesProgressHint")}
          checked={messagesProgress.enabled}
          onCheckedChange={(value) => onChange("messages_progress", value)}
        />
      )}
      <Field
        label={t("channels.feishuStreaming.fallback")}
        hint={t("channels.feishuStreaming.fallbackHint")}
      >
        <Select
          value={fallback}
          onValueChange={(value) => onChange("live_fallback", value)}
        >
          <SelectTrigger>
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="card">
              {t("channels.feishuStreaming.card")}
            </SelectItem>
            <SelectItem value="messages">
              {t("channels.feishuStreaming.messages")}
            </SelectItem>
          </SelectContent>
        </Select>
      </Field>
    </>
  )
}
