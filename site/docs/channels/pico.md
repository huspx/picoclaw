---
id: pico
title: Pico WebSocket
---

# Pico WebSocket

The `pico` channel is PicoClaw's native WebSocket server. The launcher, the Pico UI and
custom clients connect to it directly.

## Configuration

```json
{
  "channel_list": {
    "pico": {
      "enabled": true,
      "type": "pico",
      "settings": {
        "token": "YOUR_PICO_TOKEN",
        "allow_token_query": false,
        "allow_origins": ["http://localhost:18800"],
        "ping_interval": 30,
        "read_timeout": 60,
        "write_timeout": 10,
        "max_connections": 100,
        "streaming": { "enabled": true }
      }
    }
  }
}
```

## Settings

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `token` | string | `""` | Shared token required by clients |
| `allow_token_query` | bool | `false` | Allow the token as a `?token=` query parameter |
| `allow_origins` | array | `[]` | Browser origins allowed to connect; when empty, browsers must match the gateway host (same-origin), while native clients without an `Origin` header remain allowed |
| `ping_interval` | int | `30` | WebSocket ping interval in seconds |
| `read_timeout` | int | `60` | Read timeout in seconds |
| `write_timeout` | int | `10` | Write timeout in seconds |
| `max_connections` | int | `100` | Maximum concurrent connections |
| `streaming` | object | enabled | Stream partial responses |

The token is a shared secret, not an owner identity. For dashboard access, use the
launcher password login instead of the Pico channel token.

When `allow_origins` is empty and the launcher proxies `/pico/ws`, the launcher
authenticates the browser and validates CSRF/origin first, then strips the browser
`Origin` header on the upstream hop because it rewrites the upstream `Host`. An
explicit `allow_origins` list is forwarded unchanged so Pico enforces it. Direct
browser connections to the gateway still enforce the same-origin check above.
