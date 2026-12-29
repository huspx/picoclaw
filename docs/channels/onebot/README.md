> Back to [README](../../README.md)

# OneBot

OneBot is an open protocol standard for QQ bots, providing a unified interface for various QQ bot implementations (e.g. go-cqhttp, Mirai). It uses WebSocket for communication.

## Configuration

```json
{
  "channel_list": {
    "onebot": {
      "enabled": true,
      "type": "onebot",
      "ws_url": "ws://localhost:8080",
      "access_token": "",
      "allow_from": []
    }
  }
}
```

| Field        | Type   | Required | Description                                                      |
| ------------ | ------ | -------- | ---------------------------------------------------------------- |
| enabled      | bool   | Yes      | Whether to enable the OneBot channel                             |
| ws_url       | string | Yes      | WebSocket URL of the OneBot server                               |
| access_token | string | No       | Access token for connecting to the OneBot server                 |
| allow_from   | array  | No       | User ID whitelist; empty means all users are allowed             |

## Setup

1. Deploy a OneBot-compatible implementation (e.g. napcat)
2. Configure the OneBot implementation to enable the WebSocket service and set an access token (if needed)
3. Fill in the WebSocket URL and access token in the configuration file

## Quoted messages

When a user replies to an earlier message (a `reply.id` message segment), PicoClaw queries `get_msg` with a 5-second timeout, drops cross-session results as `not-found`, and attaches a single-level snapshot inside `<im_reply_to>`. Quoted images are downloaded through the media store and follow the existing image limits; files, audio, and video keep only a type/name summary. Quoted content is never appended to `msg.Content` and does not affect command, approval, or question matching.
