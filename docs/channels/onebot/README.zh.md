> 返回 [README](../../project/README.zh.md)

# OneBot

OneBot 是一个面向 QQ 机器人的开放协议标准，为多种 QQ 机器人实现（例如 go-cqhttp、Mirai）提供了统一的接口。它使用 WebSocket 进行通信。

## 配置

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

| 字段         | 类型   | 必填 | 描述                             |
| ------------ | ------ | ---- | -------------------------------- |
| enabled      | bool   | 是   | 是否启用 OneBot 频道             |
| ws_url       | string | 是   | OneBot 服务器的 WebSocket URL    |
| access_token | string | 否   | 连接 OneBot 服务器的访问令牌     |
| allow_from   | array  | 否   | 用户ID白名单，空表示允许所有用户 |

## 设置流程

1. 部署一个 OneBot 兼容的实现(例如napcat)
2. 配置 OneBot 实现以启用 WebSocket 服务并设置访问令牌(如果需要)
3. 将 WebSocket URL 和访问令牌填入配置文件中

## 引用消息

用户回复历史消息（消息 segment 中的 `reply.id`）时，PicoClaw 会调用 `get_msg` 查询原消息（5 秒超时，跨会话结果按 `not-found` 丢弃），并将一层引用快照作为 `<im_reply_to>` 参考块传给当前 turn。引用图片会下载到 MediaStore 并沿用现有图片限制；文件、语音和视频仅保留类型与名称摘要，不下载实体。引用内容不会写入 `msg.Content`，不影响命令、审批或问题回答判定。
