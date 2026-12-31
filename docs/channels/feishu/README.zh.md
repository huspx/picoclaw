> 返回 [README](../../project/README.zh.md)

# 飞书

飞书（国际版名称：Lark）是字节跳动旗下的企业协作平台。它通过事件驱动的 Webhook 同时支持中国和全球市场。

## 配置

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
      "allow_from": [],
      "is_lark": false
    }
  }
}
```

| 字段                  | 类型   | 必填 | 描述                                                                                             |
| --------------------- | ------ | ---- | ------------------------------------------------------------------------------------------------ |
| enabled               | bool   | 是   | 是否启用飞书频道                                                                                 |
| app_id                | string | 是   | 飞书应用的 App ID(以cli\_开头)                                                                   |
| app_secret            | string | 是   | 飞书应用的 App Secret                                                                            |
| encrypt_key           | string | 否   | 事件回调加密密钥                                                                                 |
| verification_token    | string | 否   | 用于Webhook事件验证的Token                                                                       |
| allow_from            | array  | 否   | 用户ID白名单，空表示所有用户                                                                     |
| random_reaction_emoji | array  | 否   | 随机添加的表情列表，空则使用默认 "Pin"                                                           |
| is_lark               | bool   | 否   | 是否使用 Lark 国际版域名（`open.larksuite.com`），默认为 `false`（使用飞书域名 `open.feishu.cn`） |

## 设置流程

1. 前往 [飞书开放平台](https://open.feishu.cn/)（国际版用户请前往 [Lark 开放平台](https://open.larksuite.com/)）创建应用程序
2. 获取 App ID 和 App Secret
3. 配置事件订阅和Webhook URL
4. 设置加密(可选,生产环境建议启用)
5. 将 App ID、App Secret、Encrypt Key 和 Verification Token(如果启用加密) 填入配置文件中
6. 自定义你希望 PicoClaw react 你消息时的表情（可选, Reference URL: [Feishu Emoji List](https://open.larkoffice.com/document/server-docs/im-v1/message-reaction/emojis-introduce))

## 平台限制

> ⚠️ **飞书通道不支持 32 位设备。** 飞书官方 SDK 仅提供 64 位构建，armv6 / armv7 / mipsle 等 32 位架构无法使用飞书通道。如需在 32 位设备上接入即时通讯，请改用 Telegram、Discord 或 OneBot 等通道。

## 流式展示

`step_push_mode` 控制任务过程的呈现方式：

| 值 | 行为 |
| --- | --- |
| `card`（默认） | 使用一张 CardKit 卡片跨模型轮次和工具调用展示过程与回答。 |
| `live` | 在一个飞书原生思考过程（COT）气泡中显示任务阶段和操作次数。最终回答单独发送，阅读时无需展开过程。 |
| `messages` | 只发送最终回答，不使用 CardKit。 |

这些设置按渠道实例生效。`card`/`live` 需要 `streaming.enabled=true`、模型流式开关开启且 Provider 支持流式，否则走普通回复。已有的 `messages` 配置保持不变。`card` 需按 [CardKit 流式指南](https://open.feishu.cn/document/cardkit-v1/streaming-updates-openapi-overview?lang=zh-CN)开启 `cardkit:card:write`、`im:message:send_as_bot` 和 `im:message` 权限。原生 COT 接口所需权限请结合应用所在租户和平台最新文档核验。

渠道开启流式后，`card` 和 `live` 自带进度展示。若模型未开启流式或 Provider 不支持流式，PicoClaw 会在普通模型请求前发送已启用的 `placeholder`。需要在话题内回复时跳过该占位，避免提示出现在群主会话。

`live` 只展示本地生成的进度。开启工具反馈时会显示工具分类，原始推理、工具参数和工具结果不会写入过程气泡。飞书客户端控制气泡的展开和折叠。取消或失败时，PicoClaw 会尝试结束气泡。网络中断时可能暂时残留 Working。

飞书明确拒绝创建原生过程时，`live_fallback` 可选择 `card`（默认）或 `messages`。如果创建结果未知或更新失败，PicoClaw 不再创建第二个过程气泡，仍通过普通回复发送最终答案。需要话题回复的群聊暂走普通话题回复。`reply_in_thread` 控制群聊线程回复，`card_menu` 开启 `/menu` 交互卡片。

## 1.1.0 话题与命令面板

- `auto_topic_on_mention`：群聊 @ 机器人时开启话题线程，后续同线程消息视为已提及。
- `native_command_panel`：让 `/menu` 卡片按钮执行命令，回调只接受菜单白名单命令。
- `assistant_center_card`：`/new` 后发送命令菜单卡片。
- 渠道级 `voice_enabled` 开启时，语音输入会提示模型用 `send_tts` 回复；TTS 不可用时回退文字。

## 引用消息

用户回复一条消息时，PicoClaw 会把一层引用消息作为当前 turn 的不可信参考数据传给模型：引用文字和作者会进入引用块，引用图片会下载并沿用现有图片限制，引用文件/语音/视频只保留类型和文件名。引用文字不会参与命令、审批或问题回答判定。
