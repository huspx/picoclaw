import { useTranslation } from "react-i18next"

import type { ChannelConfig } from "@/api/channels"
import { feishuInboundMerge } from "@/components/channels/feishu-inbound-merge"
import { Field, SwitchCardField } from "@/components/shared-form"
import { Input } from "@/components/ui/input"

interface Props {
  config: ChannelConfig
  onChange: (key: string, value: unknown) => void
  error?: string
}

export function FeishuInboundMergeField({ config, onChange, error }: Props) {
  const { t } = useTranslation()
  const value = feishuInboundMerge(config.inbound_merge)
  const update = (patch: Partial<typeof value>) =>
    onChange("inbound_merge", { ...value, ...patch })

  return (
    <div className="space-y-4">
      <SwitchCardField
        label={t("channels.field.inboundMerge")}
        hint={t("channels.form.desc.inboundMerge")}
        checked={value.enabled}
        onCheckedChange={(enabled) => update({ enabled })}
        ariaLabel={t("channels.field.inboundMerge")}
      />
      {value.enabled && (
        <div className="space-y-4">
          <Field label={t("channels.field.inboundMergeQuiet")} error={error}>
            <Input
              type="number"
              min={200}
              max={10000}
              value={value.quiet_ms}
              onChange={(e) => update({ quiet_ms: Number(e.target.value) })}
            />
          </Field>
          <Field label={t("channels.field.inboundMergeMaxWait")}>
            <Input
              type="number"
              min={200}
              max={10000}
              value={value.max_wait_ms}
              onChange={(e) => update({ max_wait_ms: Number(e.target.value) })}
            />
          </Field>
          <Field label={t("channels.field.inboundMergeMaxMessages")}>
            <Input
              type="number"
              min={2}
              max={20}
              value={value.max_messages}
              onChange={(e) => update({ max_messages: Number(e.target.value) })}
            />
          </Field>
        </div>
      )}
      {!value.enabled && error && (
        <p className="text-destructive text-sm">{error}</p>
      )}
    </div>
  )
}
