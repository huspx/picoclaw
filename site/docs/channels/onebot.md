---
id: onebot
title: OneBot
---

# OneBot

OneBot is a protocol compatible with various QQ bots (NapCat, Go-CQHTTP, etc.).

## Setup

### 1. Start a OneBot-Compatible Client

Examples:
- [NapCat](https://napcat.napneko.icu/) — modern QQ protocol implementation
- [Go-CQHTTP](https://github.com/Mrs4s/go-cqhttp) — classic implementation

Configure it to expose a WebSocket reverse server.

### 2. Configure PicoClaw

```json
{
  "channel_list": {
    "onebot": {
      "enabled": true,
      "type": "onebot",
      "allow_from": [],
      "settings": {
        "ws_url": "ws://127.0.0.1:3001",
        "access_token": "",
        "reconnect_interval": 5
      },
      "group_trigger": {
        "prefixes": []
      }
    }
  }
}
```

| Field | Type | Description |
| --- | --- | --- |
| `ws_url` | string | WebSocket URL of the OneBot client |
| `access_token` | string | Access token (if configured) |
| `reconnect_interval` | int | Reconnect interval in seconds |
| `group_trigger` | object | Group trigger settings; use `group_trigger.prefixes` for keyword triggers |
| `allow_from` | array | Allowed QQ user IDs |
| `reasoning_channel_id` | string | Route reasoning output to a separate channel |

### 3. Run

```bash
picoclaw gateway
```

:::note
Full OneBot documentation is available in Chinese in the repository at `docs/channels/onebot/README.zh.md`.
:::

## Quoted messages

When a user replies to an earlier message (`reply.id` segment), PicoClaw queries `get_msg` with a 5-second timeout, drops cross-session results as `not-found`, and attaches a single-level reply snapshot as untrusted reference data (`<im_reply_to>`). Quoted images are downloaded and follow existing image limits; files, audio, and video keep only a type and filename summary. Quoted text never affects command, approval, or question matching.
