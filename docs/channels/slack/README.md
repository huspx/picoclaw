> Back to [README](../../README.md)

# Slack

Slack is a leading enterprise instant messaging platform. PicoClaw uses Slack's Socket Mode for real-time bidirectional communication, with no need to configure a public webhook endpoint.

## Configuration

```json
{
  "channel_list": {
    "slack": {
      "enabled": true,
      "type": "slack",
      "bot_token": "xoxb-...",
      "app_token": "xapp-...",
      "allow_from": []
    }
  }
}
```

| Field      | Type   | Required | Description                                                              |
| ---------- | ------ | -------- | ------------------------------------------------------------------------ |
| enabled    | bool   | Yes      | Whether to enable the Slack channel                                      |
| bot_token  | string | Yes      | Bot User OAuth Token for the Slack bot (starts with xoxb-)               |
| app_token  | string | Yes      | Socket Mode App Level Token for the Slack app (starts with xapp-)        |
| allow_from | array  | No       | User ID whitelist; empty means all users are allowed                     |

## Setup

1. Go to [Slack API](https://api.slack.com/) and create a new Slack app
2. Enable Socket Mode and obtain the App Level Token
3. Add Bot Token Scopes (e.g. `chat:write`, `im:history`, etc.)
4. Install the app to your workspace and obtain the Bot User OAuth Token
5. Fill in the Bot Token and App Token in the configuration file

## Quoted messages

When a user replies inside a thread (`thread_ts != event.ts`), PicoClaw calls `conversations.history` to fetch the root message in the same channel and attaches a single-level snapshot inside `<im_reply_to>`. Ensure the bot token includes `channels:history`, `groups:history`, and `mpim:history` (in addition to `im:history`); missing scopes degrade cleanly to `permission-denied` without requiring a user token. Quoted images are downloaded through the media store and follow the existing image limits; files, audio, and video keep only a type/name summary. Quoted content is never appended to `msg.Content` and does not affect command, approval, or question matching.
