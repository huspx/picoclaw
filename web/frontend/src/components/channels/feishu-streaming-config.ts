import type { ChannelConfig, SupportedChannel } from "@/api/channels"

export function isFeishuChannel(channel: SupportedChannel): boolean {
  return (channel.type || channel.name) === "feishu"
}

export function isFeishuInstance(channel: SupportedChannel): boolean {
  return channel.instance === true && isFeishuChannel(channel)
}

export function feishuReplyAttachmentsEnabled(config: ChannelConfig): boolean {
  return config.reply_attachments === true
}

export function feishuInlineImagesEnabled(config: ChannelConfig): boolean {
  return config.inline_images === true
}

function feishuPushMode(value: unknown): string {
  return typeof value === "string"
    ? value.trim().toLowerCase() || "card"
    : "card"
}

export function feishuMessagesProgressSelection(config: ChannelConfig): {
  editable: boolean
  enabled: boolean
} {
  return {
    editable: feishuPushMode(config.step_push_mode) === "messages",
    enabled: config.messages_progress === true,
  }
}

export function feishuStreamingSelection(config: ChannelConfig): {
  mode: string
  fallback: string
} {
  return {
    mode: feishuPushMode(config.step_push_mode),
    fallback: feishuPushMode(config.live_fallback),
  }
}
