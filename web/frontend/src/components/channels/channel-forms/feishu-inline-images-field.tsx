import { useTranslation } from "react-i18next"

import type { ChannelConfig } from "@/api/channels"
import { feishuInlineImagesEnabled } from "@/components/channels/feishu-streaming-config"
import { SwitchCardField } from "@/components/shared-form"

interface FeishuInlineImagesFieldProps {
  config: ChannelConfig
  onChange: (key: string, value: unknown) => void
}

export function FeishuInlineImagesField({
  config,
  onChange,
}: FeishuInlineImagesFieldProps) {
  const { t } = useTranslation()

  return (
    <div>
      <SwitchCardField
        label={t("channels.field.inlineImages")}
        hint={t("channels.form.desc.inlineImages")}
        checked={feishuInlineImagesEnabled(config)}
        onCheckedChange={(checked) => onChange("inline_images", checked)}
        ariaLabel={t("channels.field.inlineImages")}
      />
    </div>
  )
}
