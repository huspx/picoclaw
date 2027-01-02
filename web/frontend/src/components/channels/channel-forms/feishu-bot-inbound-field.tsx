import { useTranslation } from "react-i18next"

import type { ChannelConfig } from "@/api/channels"
import { feishuBotInbound } from "@/components/channels/feishu-bot-inbound"
import { Field, SwitchCardField } from "@/components/shared-form"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"

interface Props {
  config: ChannelConfig
  onChange: (key: string, value: unknown) => void
  error?: string
}

export function FeishuBotInboundField({ config, onChange, error }: Props) {
  const { t } = useTranslation()
  const value = feishuBotInbound(config.bot_inbound)
  const update = (next: typeof value) => onChange("bot_inbound", next)
  const controlName = (index: number, label: string) =>
    t("channels.botInbound.ruleControl", { index: index + 1, label })

  return (
    <div className="space-y-4">
      <SwitchCardField
        label={t("channels.botInbound.title")}
        hint={t("channels.botInbound.hint")}
        checked={value.enabled}
        onCheckedChange={(enabled) => update({ ...value, enabled })}
        ariaLabel={t("channels.botInbound.title")}
      />
      {value.rules.map((rule, index) => (
        <div className="space-y-2" key={index}>
          <Field label={t("channels.botInbound.chatId")}>
            <Input
              aria-label={controlName(index, t("channels.botInbound.chatId"))}
              value={rule.chat_id}
              onChange={(event) =>
                update({
                  ...value,
                  rules: value.rules.map((item, i) =>
                    i === index
                      ? { ...item, chat_id: event.target.value }
                      : item,
                  ),
                })
              }
            />
          </Field>
          <Field label={t("channels.botInbound.senderId")}>
            <Input
              aria-label={controlName(index, t("channels.botInbound.senderId"))}
              value={rule.sender_open_id}
              onChange={(event) =>
                update({
                  ...value,
                  rules: value.rules.map((item, i) =>
                    i === index
                      ? { ...item, sender_open_id: event.target.value }
                      : item,
                  ),
                })
              }
            />
          </Field>
          <Button
            type="button"
            variant="outline"
            aria-label={controlName(index, t("channels.botInbound.remove"))}
            onClick={() => {
              const rules = value.rules.filter((_, i) => i !== index)
              update({ enabled: rules.length > 0 && value.enabled, rules })
            }}
          >
            {t("channels.botInbound.remove")}
          </Button>
        </div>
      ))}
      <Button
        type="button"
        variant="outline"
        onClick={() =>
          update({
            ...value,
            rules: [...value.rules, { chat_id: "", sender_open_id: "" }],
          })
        }
      >
        {t("channels.botInbound.add")}
      </Button>
      {error && <p className="text-destructive text-sm">{error}</p>}
    </div>
  )
}
