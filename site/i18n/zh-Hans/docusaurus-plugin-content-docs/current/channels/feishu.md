---
id: feishu
title: 飞书
---

# 飞书

飞书（国际版名称：Lark）是字节跳动旗下的企业协作平台。PicoClaw 通过事件驱动的 WebSocket 与飞书集成，同时支持中国和全球市场。

## 设置流程

### 1. 创建飞书应用

1. 前往[飞书开放平台](https://open.feishu.cn/)
2. 点击 **创建自建应用** → 选择 **企业自建应用**
3. 填写应用名称和描述
4. 在 **凭证与基础信息** 页面记下 **App ID**（以 `cli_` 开头）和 **App Secret**

### 2. 配置权限

在 **权限管理** 中，添加以下机器人权限：

| 权限 | 描述 |
| --- | --- |
| `im:message` | 获取消息 |
| `im:message:send_v2` | 以机器人身份发送消息 |
| `im:resource` | 获取消息资源（图片、文件） |
| `im:chat` | 获取群组信息 |
| `im:message.reactions:write` | 添加消息表情回复 |

### 3. 配置事件订阅

进入 **事件与回调** 设置：

1. **选择连接方式**：选择 **WebSocket 模式**（推荐 — 无需公网 IP）
   - 备选：HTTP 回调模式（需要公网可访问的 URL）
2. 订阅以下事件：
   - `im.message.receive_v1` — 接收消息

### 4. 设置加密（生产环境建议启用）

在 **事件与回调** 页面：

1. 点击 **Encrypt Key** → 生成或自定义密钥
2. 点击 **Verification Token** → 生成或自定义令牌
3. 将这两个值复制到 PicoClaw 配置文件中

:::tip
开发/测试时可以将 `encrypt_key` 和 `verification_token` 留空。生产环境强烈建议启用加密。
:::

### 5. 配置 PicoClaw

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
        "text": "正在思考..."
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

### 6. 发布应用

1. 进入 **版本管理与发布**
2. 创建新版本并提交审核
3. 设置 **可用范围**，定义哪些用户/部门可以使用该机器人
4. 审核通过后，机器人即可在飞书聊天中使用

### 7. 运行

```bash
picoclaw gateway
```

## 字段参考

| 字段 | 类型 | 必填 | 描述 |
| --- | --- | --- | --- |
| `app_id` | string | 是 | 飞书应用 App ID（以 `cli_` 开头） |
| `app_secret` | string | 是 | 飞书应用 App Secret |
| `is_lark` | bool | 否 | 使用国际版 Lark 而不是飞书 |
| `encrypt_key` | string | 否 | 事件回调加密密钥 |
| `verification_token` | string | 否 | 事件验证令牌 |
| `allow_from` | array | 否 | 用户 open ID 白名单（空数组 = 允许所有用户） |
| `group_trigger` | object | 否 | 群聊触发设置（见[通用通道字段](../#通用通道字段)） |
| `placeholder` | object | 否 | 占位消息配置（`enabled`、`text`） |
| `random_reaction_emoji` | array | 否 | 自定义消息表情列表（空 = 默认使用 "Pin"） |
| `reasoning_channel_id` | string | 否 | 将推理过程输出到单独的聊天 |

### 占位消息

启用后，PicoClaw 会发送占位消息（如“正在思考……”），待 Agent 处理完成后用实际回复替换。渠道开启流式后，`card` 和 `live` 自带进度展示。若模型未开启流式或 Provider 不支持流式，PicoClaw 会在普通模型请求前发送占位消息。需要在话题内回复时跳过该延迟占位，避免提示出现在群主会话。

```json
"placeholder": {
  "enabled": true,
  "text": "正在思考..."
}
```

### 自定义表情

PicoClaw 会对用户消息添加表情回复以确认已收到。你可以自定义表情列表：

```json
"random_reaction_emoji": ["THUMBSUP", "HEART", "SMILE"]
```

留空则使用默认的 "Pin" 表情。可用表情列表参见[飞书 Emoji 列表](https://open.larkoffice.com/document/server-docs/im-v1/message-reaction/emojis-introduce)。

:::note
`random_reaction_emoji` 列表中的空字符串或纯空白字符串会被自动过滤。例如 `["", "Pin"]` 等同于 `["Pin"]`。如果过滤后没有有效条目，则使用默认的 "Pin" 表情。
:::

## 工作原理

- PicoClaw 使用 Lark SDK 的 **WebSocket 模式** 处理事件
- 消息通过 `im.message.receive_v1` 事件订阅接收
- 响应以 **Interactive Card JSON 2.0** 格式发送，支持 Markdown
- 群聊中，机器人通过 `open_id` 检测 @提及

### 回复上下文自动补全

当用户**回复**早先的某条消息（包括机器人消息、卡片、文件 / 图片消息）时，PicoClaw 会自动拉取被回复的原消息，并在用户文本前面加上一段简短的上下文。这样 Agent 就能理解像「好，去做吧」「把那个发给 bob」这种短回复的语境。

- 原消息通过 Feishu API 拉取，并缓存 30 秒（`messageCacheTTL`）
- 注入的上下文被限制在 **600 字符** 以内（`maxReplyContextLen`）
- 卡片和文件类型的回复同样会被补全，不只是纯文本
- 拉取操作有 5 秒超时限制，如果失败，消息会按原样继续处理，不带补全

这是自动行为，**没有任何配置开关**。

## 流式展示

`step_push_mode` 控制任务过程的呈现方式：

| 值 | 行为 |
| --- | --- |
| `card`（默认） | 使用一张 CardKit 卡片跨模型轮次和工具调用展示过程与回答。 |
| `live` | 在一个飞书原生思考过程（COT）气泡中显示任务阶段和操作次数。最终回答单独发送，阅读时无需展开过程。 |
| `messages` | 默认走普通回复，可选长任务进度，无需模型流式或 CardKit。 |

这些设置按渠道实例生效。`card`/`live` 需要 `streaming.enabled=true`、模型流式开关开启且 Provider 支持流式，否则走普通回复。已有的 `messages` 配置保持不变。`card` 需按 [CardKit 流式指南](https://open.feishu.cn/document/cardkit-v1/streaming-updates-openapi-overview?lang=zh-CN)开启 `cardkit:card:write`、`im:message:send_as_bot` 和 `im:message` 权限。原生 COT 接口所需权限请结合应用所在租户和平台最新文档核验。

`card` 和 `live` 会合并相邻同类操作并计数。关闭工具反馈后隐藏工具分类。自动生成的进度不包含原始推理、工具参数或结果。飞书客户端控制原生进度气泡的展开和折叠。取消或失败时，PicoClaw 会尝试结束气泡。网络中断时可能暂时残留 Working。

在飞书实例的 `settings` 中将 `step_push_mode` 设为 `messages`，再打开“长任务进度”（`messages_progress=true`）。任务运行满 30 秒仍未结束时显示一条提示，之后最多每 15 秒更新一次，持续调用工具也会刷新。若已启用 `placeholder`，本轮会复用自己的占位消息。完成后优先将这条消息编辑为终稿，终稿编辑结果不确定时不会自动重发。开关默认关闭，`live_fallback` 回退到普通回复时不会触发。

`message` 工具可以用 `purpose=progress` 标记发给当前会话的简短公开进度。最新摘要会合并到进度展示中。没有展示位置时只在本轮记录，不单独发送。未标记的消息、附件和显式引用仍独立发送。进度不会替代最终回答。

飞书明确拒绝创建原生过程时，`live_fallback` 可选择 `card`（默认）或 `messages`。如果创建结果未知或更新失败，PicoClaw 不再创建第二个过程气泡，仍通过普通回复发送最终答案。`card_menu` 开启 `/menu` 交互卡片。

开启 `reply_in_thread` 后，群聊回复进入话题。需要在话题内回复时，`card` 的进度卡片、最终答案和长文续发都留在原话题。原生 `live` 无法指定话题，PicoClaw 会在创建过程气泡前按 `live_fallback` 选路，默认使用 `card`，选 `messages` 则发送普通话题回复。无法确定目标消息时，本次发送失败，避免误发到群主会话。

## 1.1.0 话题与命令面板

- `auto_topic_on_mention`：群聊 @ 机器人时开启话题。收到飞书的成功回执后，该机器人会在本群记住话题根消息，后续在此话题内追问可免 @。记录仅保存在内存中，重启或记录被淘汰后需重新 @。
- `native_command_panel`：让 `/menu` 卡片按钮执行命令，回调只接受菜单白名单命令。
- `assistant_center_card`：`/new` 后发送命令菜单卡片。
- 渠道级 `voice_enabled` 开启时，语音输入会提示模型用 `send_tts` 回复；TTS 不可用时回退文字。

## 自动收集连续输入

想把提问、截图和日志连发给助手并只得到一次回答，可以在对应机器人的渠道设置里开启自动收集。默认关闭。以下配置放在 `channels.<id>.settings` 下。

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

会话空闲时，助手回复本批第一条消息。每次追加都会重新计算静默期。静默期结束、从首条算起达到最长等待时间、达到条数上限，任一条件满足就提交。参数范围为 `200 ≤ quiet_ms ≤ max_wait_ms ≤ 10000` 和 2–20 条。按默认设置，在第 0、1、2、3 秒连发四条且素材已就绪，会在第 4.5 秒一起提交。下载、排队和投递另计，下载过慢的附件可能分开处理。

只收集同一机器人、租户、聊天、话题内同一用户的消息。群内每条消息都须独立满足触发规则。中途首次引用、换引用目标、顶层消息各自开新话题时分开处理。原发送者可在原会话或话题发 `/stop` 取消尚未提交的输入。审批、问题答案、命令和手动 `/batch` 不参加收集。忙碌会话沿用原排队或 steering 策略。

每个机器人最多同时收集 64 批，满时先提交最早到期的一批。进程崩溃可能丢失仍在收集中的消息。关闭 `inbound_merge.enabled` 可恢复逐条处理。

`/new`、`/session` 会等待同一发送者先前的附件下载结束。重启后，助手会尝试从飞书重取已排队的附件，无法核实来源时标明不可用。记忆抽取按原消息区分语音转写。需要直接新增或纠正事实时，请单独发送一条完整消息。

## 接收其他机器人的直接 @

默认关闭。接收应用需订阅 `im.message.receive_v1`、授予 `im:message.group_at_msg.include_bot:readonly` 并发布。仅接收用户 @ 的权限不包含其他机器人。先在测试群确认事件有 `sender_type=bot`、稳定的 `sender_id.open_id`、一致的租户信息和指向当前机器人的结构化提及。显示名、引用中的 @ 和接收应用 ID 都不能授权。自定义 Webhook 等来源需逐一在实际租户验证。

在飞书渠道的“接收机器人消息”中逐行填写群 ID 与发送机器人 open ID，或将下例放入 `channel_list.<id>.settings` 并替换成实际 ID。

```json
{
  "bot_inbound": {
    "enabled": true,
    "rules": [{ "chat_id": "oc_group", "sender_open_id": "ou_source" }]
  }
}
```

- 发送者还须通过 `allow_from`。仅读取同租户群内 `text` 或 `post` 的可见正文，不下载附件，不执行命令、审批、合并或跨会话发送。回复用纯文本，禁用主动提及。忙时静默忽略。
- 每对群和来源同时只处理一个请求，两次启动至少间隔 30 秒。每实例按群和消息 ID 去重，最多保留 4096 条、有效期 10 分钟。可识别的本机回复链会被忽略。请保持单向配置，能匹配双方身份的本地实例会拒绝双向规则。
- 同一来源连续 3 次在收到回复后 10 秒内再次发起请求，系统会暂停该规则。限频拦截的新消息也计数，重复投递不计数。暂停状态与去重记录只保留在内存中。先修正来源，再重启或关闭后重新启用。若对方持续另起消息，请关闭开关并重启 Gateway。

机器人回复只在渠道内重试。投递失败后不会进入通用发件箱，避免重发到错误的话题。

机器人请求不读写用户会话历史。仅可使用当前群的 `group_history` 和 `web_search`，还须满足群聊工具权限且无需审批。网络搜索可能将查询发送至外部服务。

## 在回答中穿插图表

为对应的飞书机器人打开“图文混排”（`channels.<id>.settings.inline_images`，默认关闭），同时开启模型和渠道流式、`tools.message.media_enabled`，并允许当前会话使用 `message`。建议选择 `step_push_mode=card`。需要在话题内回复、创建原生 `live` 前已选用 CardKit 时也可混排。实际使用原生 `live`、`messages` 或非流式普通回复时，登记会被拒绝，不会自动改发附件。

例如，可以要求助手“分析两个时段的请求量，在每段结论后放一张趋势图”。具有执行权限的同步 `exec` 脚本可将新图直接写入 `$PICOCLAW_INLINE_DIR`，工具会返回相对工作区的路径。助手用 `message` 的 `purpose=inline` 登记本轮可核验的产物，`media` 中填写返回的路径或媒体引用，不带正文和目标会话。登记时不发送，助手将返回的 Markdown 标记放在终稿对应位置，可修改图注。

- 每轮最多 5 张静态 PNG 或 JPEG，单张上限 10 MiB，合计 20 MiB。配置上限更低时取更低值。任意路径、网址和旧轮次标记都不能直接加载图片。
- MCP 返回的图片和工具返回的 Base64 图片数据 URL 可通过本轮提示的 `media://` 引用登记。登记使用工具生成的图片快照，无需读取临时路径。已经独立发送的附件不参与登记。
- 每次脚本输出目录最多 128 个目录项，超过时跳过收集并提示。只有有效图片占用 5 张配额。目录不可用或配额耗尽时，依赖图文输出目录的命令会在执行前收到错误说明。
- 只上传终稿引用的图片。重复引用同一张图只上传一次，可多次展示。流式预览和会话历史显示图注。单张上传失败时原位保留图注并提示未展示。长回答在原会话内续发。
- 如需单独发送，请使用普通 `message` 附件或 `send_file`。本轮结束后清理脚本的临时输出目录。

## 引用消息

PicoClaw 将一层引用消息中的文字和作者作为不可信参考资料交给模型，引用图片沿用现有图片限制。引用文字和转写内容不会触发命令、批准操作或回答待处理的问题。

文件、语音和视频默认只保留类型和文件名。要使用原附件，在后台为对应飞书机器人开启引用附件，或将 `channels.<id>.settings.reply_attachments` 设为 `true`。请直接回复包含附件的消息。仅在话题中继续聊天不会自动读取话题根消息中的文件。

- 例如，直接回复一份表格并询问合计。机器人需要能访问原消息及其资源。请为当前会话类型开启 `read_office` 读取 `.xlsx`、`.docx`、`.pptx`，或开启 `read_file` 读取文本。临时文件编号仅本轮有效。
- 每次读取最多向模型提供 8000 个字符的引用内容。会话历史用读取回执代替提取的正文，最终回答仍可能包含文件中的信息。暂不支持 PDF、压缩包和旧版 Office 文件。
- 引用语音遵循已有的入站转写策略，可能发送至已配置的语音服务。转写结果仅放入引用区，不单独回显。暂不支持视频分析。
- 下载上限取 20 MiB 和 `agents.defaults.max_media_size` 中的较小值，读取工具可能有更低的限制。原消息已删除或无权访问时，请在当前会话重新发送附件。排队请求在开始执行时仍需具备访问权限。
