import type { ChannelConfig, SupportedChannel } from "@/api/channels"

export function isFeishuInstance(channel: SupportedChannel): boolean {
  return channel.instance === true && channel.type === "feishu"
}

export function feishuMessagesProgressSelection(config: ChannelConfig): {
  editable: boolean
  enabled: boolean
} {
  return {
    editable: config.step_push_mode === "messages",
    enabled: config.messages_progress === true,
  }
}

export function feishuStreamingSelection(config: ChannelConfig): {
  mode: string
  fallback: string
} {
  return {
    mode:
      typeof config.step_push_mode === "string" && config.step_push_mode
        ? config.step_push_mode
        : "card",
    fallback:
      typeof config.live_fallback === "string" && config.live_fallback
        ? config.live_fallback
        : "card",
  }
}
