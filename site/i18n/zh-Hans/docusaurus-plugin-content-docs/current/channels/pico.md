---
id: pico
title: Pico WebSocket
---

# Pico WebSocket

`pico` 是 PicoClaw 原生 WebSocket 服务端通道。Launcher、Pico UI 与自定义客户端直接连接它。

## 配置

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

## 配置项

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `token` | string | `""` | 客户端需要提供的共享 token |
| `allow_token_query` | bool | `false` | 是否允许 `?token=` 查询参数 |
| `allow_origins` | array | `[]` | 允许连接的浏览器来源；为空时浏览器请求必须与网关主机同源，无 `Origin` 请求头的原生客户端仍放行 |
| `ping_interval` | int | `30` | WebSocket ping 间隔（秒） |
| `read_timeout` | int | `60` | 读超时（秒） |
| `write_timeout` | int | `10` | 写超时（秒） |
| `max_connections` | int | `100` | 最大并发连接数 |
| `streaming` | object | 启用 | 是否流式返回 |

token 是共享密钥，不是 owner 身份。Dashboard 访问请使用 launcher 密码登录，而不是 Pico 通道 token。

当 `allow_origins` 为空且由 launcher 代理 `/pico/ws` 时，launcher 会先完成浏览器认证与 CSRF/来源校验，再在转发到网关的上游请求中移除浏览器 `Origin` 头（因为它会改写上游 `Host`）。显式配置的 `allow_origins` 会原样转发给 Pico 校验。浏览器直连网关时仍会执行上述同源校验。
