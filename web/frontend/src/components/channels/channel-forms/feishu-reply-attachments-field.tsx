import { useTranslation } from "react-i18next"

import type { ChannelConfig } from "@/api/channels"
import { feishuReplyAttachmentsEnabled } from "@/components/channels/feishu-streaming-config"
import { SwitchCardField } from "@/components/shared-form"

interface FeishuReplyAttachmentsFieldProps {
  config: ChannelConfig
  onChange: (key: string, value: unknown) => void
}

export function FeishuReplyAttachmentsField({
  config,
  onChange,
}: FeishuReplyAttachmentsFieldProps) {
  const { t } = useTranslation()

  return (
    <div>
      <SwitchCardField
        label={t("channels.field.replyAttachments")}
        hint={t("channels.form.desc.replyAttachments")}
        checked={feishuReplyAttachmentsEnabled(config)}
        onCheckedChange={(checked) => onChange("reply_attachments", checked)}
        ariaLabel={t("channels.field.replyAttachments")}
      />
    </div>
  )
}
