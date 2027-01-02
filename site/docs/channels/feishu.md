---
id: feishu
title: Feishu / Lark (飞书)
---

# Feishu / Lark

Feishu (international version: Lark) is ByteDance's enterprise collaboration platform. PicoClaw integrates with it through event-driven WebSocket, supporting both Chinese and global markets.

## Setup

### 1. Create a Feishu App

1. Go to [Feishu Open Platform](https://open.feishu.cn/) (or [Lark Developer](https://open.larksuite.com/) for international)
2. Click **Create Custom App** → choose **Enterprise Self-built Application**
3. Fill in the app name and description
4. Note down your **App ID** (starts with `cli_`) and **App Secret** from the **Credentials & Basic Info** page

### 2. Configure Permissions

In **Permissions & Scopes**, add the following bot permissions:

| Permission | Description |
| --- | --- |
| `im:message` | Access messages |
| `im:message:send_v2` | Send messages as the bot |
| `im:resource` | Access message resources (images, files) |
| `im:chat` | Access chat info |
| `im:message.reactions:write` | Write message reactions |

### 3. Configure Event Subscriptions

Go to **Event Subscriptions** settings:

1. **Choose connection mode**: Select **WebSocket Mode** (recommended — no public IP needed)
   - Alternative: HTTP callback mode (requires a public-facing URL)
2. Subscribe to the following event:
   - `im.message.receive_v1` — Receive messages

### 4. Set Up Encryption (Recommended for Production)

In the **Event Subscriptions** page:

1. Click **Encrypt Key** → Generate or set a custom key
2. Click **Verification Token** → Generate or set a custom token
3. Copy both values to your PicoClaw config

:::tip
For development/testing, you can leave `encrypt_key` and `verification_token` empty. For production, enabling encryption is strongly recommended.
:::

### 5. Configure PicoClaw

```json
{
  "channel_list": {
    "feishu": {
      "enabled": true,
      "type": "feishu",
      "allow_from": [],
      "reasoning_channel_id": "",
      "group_trigger": {
        "mention_only": true
      },
      "placeholder": {
        "enabled": true,
        "text": "Thinking..."
      },
      "settings": {
        "app_id": "cli_xxx",
        "app_secret": "YOUR_APP_SECRET",
        "encrypt_key": "YOUR_ENCRYPT_KEY",
        "verification_token": "YOUR_VERIFICATION_TOKEN",
        "random_reaction_emoji": []
      }
    }
  }
}
```

### 6. Publish the App

1. Go to **Version Management & Release**
2. Create a new version and submit for review
3. Set **Availability** to define which users/departments can use the bot
4. After approval, the bot will be available in Feishu chats

### 7. Run

```bash
picoclaw gateway
```

## Field Reference

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `app_id` | string | Yes | Feishu App ID (starts with `cli_`) |
| `app_secret` | string | Yes | Feishu App Secret |
| `is_lark` | bool | No | Use the international Lark service instead of Feishu |
| `encrypt_key` | string | No | Event callback encryption key |
| `verification_token` | string | No | Event verification token |
| `allow_from` | array | No | User open ID whitelist (empty = allow all) |
| `group_trigger` | object | No | Group chat trigger settings (see [Common Channel Fields](../#common-channel-fields)) |
| `placeholder` | object | No | Placeholder message config (`enabled`, `text`) |
| `random_reaction_emoji` | array | No | Custom emoji list for message reactions (empty = default "Pin") |
| `reasoning_channel_id` | string | No | Route reasoning output to a separate chat |

### Placeholder

When enabled, PicoClaw sends a placeholder such as "Thinking..." and replaces it with the reply. With channel streaming enabled, `card` and `live` provide their own progress display. If the model or provider cannot stream, PicoClaw sends the placeholder before the ordinary model request. It skips this deferred placeholder for threaded replies to keep progress out of the main chat.

```json
"placeholder": {
  "enabled": true,
  "text": "Thinking..."
}
```

### Custom Reaction Emoji

PicoClaw reacts to user messages with an emoji to acknowledge receipt. You can customize the emoji list:

```json
"random_reaction_emoji": ["THUMBSUP", "HEART", "SMILE"]
```

Leave empty to use the default "Pin" emoji. See the [Feishu Emoji List](https://open.larkoffice.com/document/server-docs/im-v1/message-reaction/emojis-introduce) for available emojis.

:::note
Empty or whitespace-only entries in the `random_reaction_emoji` list are automatically filtered out. For example, `["", "Pin"]` is treated the same as `["Pin"]`. If the list contains no valid entries after filtering, the default "Pin" emoji is used.
:::

## How It Works

- PicoClaw uses the Lark SDK with **WebSocket mode** for event handling. The SDK does not support 32-bit platforms.
- Messages are received via the `im.message.receive_v1` event subscription
- Responses are sent as **Interactive Card JSON 2.0** format with Markdown support
- In group chats, the bot detects @mentions via the bot's `open_id`

### Reply context enrichment

When a user **replies** to an earlier message (including bot messages, cards, and file/image messages), PicoClaw automatically fetches the original message and prepends a short context block before the user's text. This gives the agent the conversational thread it needs to make sense of short replies like "yes do it" or "send that to bob".

- The original message is looked up via the Feishu API and cached for 30 seconds (`messageCacheTTL`)
- The injected context is capped at **600 characters** (`maxReplyContextLen`)
- Card and file replies are also enriched, not just plain text
- The lookup is bounded by a 5-second timeout — if it fails, the message is processed without enrichment

This is automatic and has no configuration knobs.

## Streaming display

`step_push_mode` selects how task progress is rendered:

| Value | Behavior |
| --- | --- |
| `card` (default) | Uses one CardKit card for progress and the answer across model and tool rounds. |
| `live` | Shows task stages and operation counts in one native Feishu thinking-process (COT) bubble. The final answer arrives separately and stays readable when the bubble is collapsed. |
| `messages` | Sends an ordinary reply. Optional long-task progress works without model streaming or CardKit. |

These settings apply per channel instance. `card` and `live` require `streaming.enabled=true`, model streaming enabled, and a provider that supports streaming; otherwise the normal reply path is used. Existing `messages` configurations remain unchanged. For `card`, enable `cardkit:card:write`, `im:message:send_as_bot`, and `im:message` as described in the [CardKit streaming guide](https://open.feishu.cn/document/cardkit-v1/streaming-updates-openapi-overview?lang=en-US). The permissions required by the native COT API should be verified against the app's tenant and current platform documentation.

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

## Accept direct mentions from another bot

This setting is off by default. Subscribe to `im.message.receive_v1`, grant `im:message.group_at_msg.include_bot:readonly` and publish the receiving app. The user-only mention permission excludes other bots. Test that the sender produces `sender_type=bot`, a stable `sender_id.open_id`, a matching tenant and a structured mention of the receiving bot. A display name, a quoted mention or the receiving app ID cannot authorize a request. Verify each sender in your tenant, especially custom webhooks.

Add each group and sender as one pair in the Feishu channel settings, or put this example under `channel_list.<id>.settings` with your actual IDs.

```json
{
  "bot_inbound": {
    "enabled": true,
    "rules": [{ "chat_id": "oc_group", "sender_open_id": "ou_source" }]
  }
}
```

- The sender must also pass `allow_from`. Only the visible text of `text` or `post` messages in the same tenant is used. No attachment downloads, commands, approvals, merging or cross-chat replies. Replies use plain text without active mentions. Busy requests are dropped silently.
- Allow one running request per pair and at least 30 seconds between starts. Each instance remembers up to 4,096 group and message ID pairs for 10 minutes. A known reply chain to the bot is ignored. Do not configure reciprocal rules. Local instances reject them when both identities can be matched.
- Three consecutive new requests within 10 seconds of a reply to that sender pause the rule, including rate-limited attempts. Redeliveries do not count. Pause and deduplication state are in memory. Correct the source before restarting or disabling and re-enabling the rule. Disable the switch and restart the Gateway if another bot keeps starting new exchanges.

Only the channel retries bot replies. Failed replies stay out of the shared outbox to avoid resending them to the wrong thread.

Bot requests do not read or write user session history. They can use `group_history` for this group and `web_search` only when enabled for groups and exempt from approval. Web search may send queries to an external provider.

## Collect consecutive messages

To send a question, a screenshot and a log file as one request, enable automatic collection in the bot's channel settings. This is off by default. The following object belongs under `channels.<id>.settings`.

```json
{
  "inbound_merge": {
    "enabled": true,
    "quiet_ms": 1500,
    "max_wait_ms": 5000,
    "max_messages": 10
  }
}
```

In an idle session, the first eligible message anchors the reply. Each new message resets the quiet period. The bot submits when the quiet period ends, the maximum wait from the first message expires, or the message limit is reached, whichever comes first. Set `200 ≤ quiet_ms ≤ max_wait_ms ≤ 10000` and 2–20 messages. With the defaults, four messages at 0, 1, 2 and 3 seconds are submitted together at 4.5 seconds if ready. Downloads, queuing and delivery can take longer. Attachments that arrive too late are handled separately.

Only messages from the same sender, bot, tenant, chat and topic can join. Each group message needs its own trigger. A new quote or a new top-level topic stays separate. Use `/stop` in the same conversation to cancel a pending collection. Approvals, answers to questions, commands and manual `/batch` input bypass collection. Busy sessions follow the existing queue or steering policy.

Each bot can hold 64 open collections. When full it submits the one due soonest. A crash may lose messages still being collected. Turn off `inbound_merge.enabled` to restore per-message handling.

`/new` and `/session` wait for earlier downloads from the same sender. On restart the bot tries to retrieve queued attachments from Feishu and marks any unverifiable attachment as unavailable. Memory extraction keeps voice transcripts with their original messages. Send a fact separately if you want the bot to add or correct it directly.

## Place charts in the final answer

Enable **Inline images** for the Feishu bot (`channels.<id>.settings.inline_images`, off by default). Enable streaming for both the model and the channel, allow `message` for the chat, and set `tools.message.media_enabled` to `true`. Use `step_push_mode=card`. A thread routed to CardKit before `live` starts also works. Native `live`, `messages` and ordinary non-streaming replies reject registration without sending an attachment.

Ask the assistant to place a chart after each section of an analysis. A permitted synchronous `exec` script can write new images directly into `$PICOCLAW_INLINE_DIR`. The tool reports workspace-relative paths. For a verified output from this turn, the assistant calls `message` with `purpose=inline` and `media` containing the returned path or media reference. It leaves out message text and destination. Registration sends nothing. The assistant places the returned Markdown marker in the answer and can edit its caption.

- Up to five static PNG or JPEG images per turn, 10 MiB each and 20 MiB total. Lower configured limits apply. Arbitrary paths, URLs and markers from earlier turns cannot load images.
- MCP images and Base64 image data URLs returned by tools can be registered using the `media://` reference reported for this turn. The assistant uses the captured image, without reading a temporary path. Previously sent attachments are excluded.
- Keep each script output directory to 128 entries or fewer. Only valid images use the five slots. Larger directories are skipped with a notice. If no directory is available or the quota is exhausted, scripts that require the inline directory receive an error before launch.
- Only referenced images are uploaded. Reusing a marker repeats the image without another upload. Previews and history show captions. A failed upload leaves the caption and a notice in place. Long answers continue in the same conversation.
- Use an ordinary `message` attachment or `send_file` for a separate message. Temporary script output is removed when the turn ends.

## Quoted messages

PicoClaw includes one level of quoted text and author information as untrusted reference material. Quoted images use the usual image limits. Text in a quote or transcript cannot trigger commands, approve an action or answer a pending question.

By default, files, voice messages and videos include only their type and filename. To work with the original attachment, enable quoted attachments for the relevant Feishu bot in the dashboard or set `channels.<id>.settings.reply_attachments` to `true`. Reply directly to the message containing the attachment. Simply continuing a thread does not request its root file.

- Reply to a spreadsheet and ask for a total. The bot needs access to the original message and its resource. Enable `read_office` for `.xlsx`, `.docx` and `.pptx` or `read_file` for text in the current chat type. A temporary file reference works only in the current turn.
- Each read supplies up to 8,000 characters of quoted content to the model. The session saves a receipt in place of the extracted text. The final answer can still include information from the file. PDF, archives and legacy Office files are unsupported.
- Quoted speech follows the existing inbound transcription policy and may be sent to the configured speech provider. Its transcript stays in the quote and is not echoed separately. Video analysis is unavailable.
- The download limit is the lower of 20 MiB and `agents.defaults.max_media_size`. Read tools may impose smaller limits. If the source was deleted or access is denied, resend the file in the current chat. A queued request must still have access when it starts.
