---
id: onebot
title: OneBot
---

# OneBot

OneBot 是兼容多种 QQ 机器人（NapCat、Go-CQHTTP 等）的协议。

## 设置流程

### 1. 启动 OneBot 兼容客户端

示例：
- [NapCat](https://napcat.napneko.icu/) — 现代 QQ 协议实现
- [Go-CQHTTP](https://github.com/Mrs4s/go-cqhttp) — 经典实现

将其配置为提供 WebSocket 反向服务器。

### 2. 配置 PicoClaw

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

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `ws_url` | string | OneBot 客户端的 WebSocket URL |
| `access_token` | string | 访问令牌（如已配置） |
| `reconnect_interval` | int | 重连间隔（秒） |
| `group_trigger` | object | 群聊触发设置；关键词触发使用 `group_trigger.prefixes` |
| `group_trigger` | object | 群聊触发设置（`mention_only`、`prefixes`） |
| `allow_from` | array | 允许的 QQ 用户 ID |
| `reasoning_channel_id` | string | 将推理过程输出到单独的通道 |

### 3. 运行

```bash
picoclaw gateway
```

:::note
完整的 OneBot 文档（中文）在仓库中的 `docs/channels/onebot/README.zh.md`。
:::

## 引用消息

用户回复历史消息（消息 segment 中的 `reply.id`）时，PicoClaw 会调用 `get_msg` 查询原消息（5 秒超时，跨会话结果按 `not-found` 丢弃），并将一层引用快照作为当前 turn 的不可信参考数据（`<im_reply_to>`）传给模型。引用图片会下载并沿用现有图片限制，引用文件/语音/视频只保留类型和文件名摘要。引用文字不会参与命令、审批或问题回答判定。
