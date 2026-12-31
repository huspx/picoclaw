> Back to [README](../../README.md)

# Feishu

Feishu (international name: Lark) is an enterprise collaboration platform by ByteDance. It supports both Chinese and global markets through event-driven WebSocket connections.

## Configuration

```json
{
  "channel_list": {
    "feishu": {
      "enabled": true,
      "type": "feishu",
      "app_id": "cli_xxx",
      "app_secret": "xxx",
      "encrypt_key": "",
      "verification_token": "",
      "allow_from": []
    }
  }
}
```

| Field                 | Type   | Required | Description                                                        |
| --------------------- | ------ | -------- | ------------------------------------------------------------------ |
| enabled               | bool   | Yes      | Whether to enable the Feishu channel                               |
| app_id                | string | Yes      | App ID of the Feishu application (starts with `cli_`)              |
| app_secret            | string | Yes      | App Secret of the Feishu application                               |
| encrypt_key           | string | No       | Encryption key for event callbacks                                 |
| verification_token    | string | No       | Token used for Webhook event verification                          |
| allow_from            | array  | No       | Allowlist of user IDs; empty means all users are allowed           |
| random_reaction_emoji | array  | No       | List of random reaction emojis; empty uses the default "Pin"       |

## Setup

1. Go to the [Feishu Open Platform](https://open.feishu.cn/) and create an application
2. Enable the **Bot** capability in the application settings
3. Create a version and publish the application (configuration takes effect only after publishing)
4. Obtain the **App ID** (starts with `cli_`) and **App Secret**
5. Fill in the App ID and App Secret in the PicoClaw configuration file
6. Run `picoclaw gateway` to start the service
7. Search for the bot name in Feishu and start a conversation

> PicoClaw connects to Feishu using WebSocket/SDK mode — no public callback address or Webhook URL is required.
>
> `encrypt_key` and `verification_token` are optional; enabling event encryption is recommended for production environments.
>
> For custom emoji references, see: [Feishu Emoji List](https://open.larkoffice.com/document/server-docs/im-v1/message-reaction/emojis-introduce)

## Platform Limitations

> ⚠️ **Feishu channel does not support 32-bit devices.** The Feishu SDK only provides 64-bit builds. Devices running armv6, armv7, mipsle, or other 32-bit architectures cannot use the Feishu channel. For messaging on 32-bit devices, use Telegram, Discord, or OneBot instead.

## Streaming display

`step_push_mode` selects how task progress is rendered:

| Value | Behavior |
| --- | --- |
| `card` (default) | Uses one CardKit card for progress and the answer across model and tool rounds. |
| `live` | Shows task stages and operation counts in one native Feishu thinking-process (COT) bubble. The final answer arrives separately and stays readable when the bubble is collapsed. |
| `messages` | Sends an ordinary reply. Optional long-task progress works without model streaming or CardKit. |

These settings apply per channel instance. `card` and `live` require `streaming.enabled=true`, model streaming enabled, and a provider that supports streaming; otherwise the normal reply path is used. Existing `messages` configurations remain unchanged. For `card`, enable `cardkit:card:write`, `im:message:send_as_bot`, and `im:message` as described in the [CardKit streaming guide](https://open.feishu.cn/document/cardkit-v1/streaming-updates-openapi-overview?lang=en-US). The permissions required by the native COT API should be verified against the app's tenant and current platform documentation.

With channel streaming enabled, `card` and `live` provide their own progress display. If the model or provider cannot stream, PicoClaw sends the configured `placeholder` before the ordinary model request. It skips this placeholder for threaded replies to keep progress out of the main chat.

In `card` and `live`, consecutive operations of the same kind share a counter. Turning off tool feedback hides tool categories. Automatic updates exclude raw reasoning, tool arguments and results. The Feishu client controls expansion of the native progress bubble. PicoClaw tries to close it on cancellation or failure. A network outage may leave it showing Working.

Set `messages_progress` to `true` in the Feishu instance's `settings` with `step_push_mode` set to `messages` to show progress after 30 seconds. While the task is running, the same message updates at most once every 15 seconds, even during continuous activity. If `placeholder` is enabled, the task reuses its own placeholder. PicoClaw edits the message into the final answer. A lost final edit receipt prevents automatic resending. The option defaults to `false` and does not apply to `live_fallback`.

The `message` tool can mark short public text for the current conversation with `purpose=progress`. The latest summary joins the progress display. With no display, it is recorded for the turn without sending a message. An unmarked message, attachment or explicit reply is sent independently. A progress update never replaces the final answer.

If Feishu explicitly rejects native progress creation, `live_fallback` selects `card` (default) or `messages`. If the creation receipt is missing or an update fails, PicoClaw skips further progress attempts and sends the final answer as a normal reply. `card_menu` enables the interactive `/menu` card.

`reply_in_thread` sends group replies in threads. When a reply needs a thread, `card` keeps the progress card, the answer and any additional text in that thread. Native `live` cannot target a thread, so PicoClaw uses `live_fallback` before creating a progress bubble. With `messages`, it sends a normal thread reply. If the target message cannot be determined, delivery fails to keep the reply out of the main chat.

## 1.1.0 topics and command panel

- `auto_topic_on_mention` opens a thread when you mention the bot in a group. Once Feishu confirms the reply, that bot remembers the thread root for this group. You can follow up there without mentioning it again. The record is kept in memory. Mention the bot again after a restart or cache eviction.
- `native_command_panel` wires `/menu` card buttons to command callbacks; only the menu command whitelist is accepted.
- `assistant_center_card` sends the command menu card after `/new`.
- With the channel-level `voice_enabled` switch on, transcribed voice input asks the model to answer through `send_tts`; if TTS is unavailable it falls back to text.

## Quoted messages

When a user replies to a message, PicoClaw attaches a one-level quoted-message context to the current turn. Quoted text and author are passed to the model as untrusted reference data; quoted images are downloaded and processed through the normal image limits, while quoted files/audio/video are represented only by kind and filename. Quoted text never participates in command, approval, or question matching.
