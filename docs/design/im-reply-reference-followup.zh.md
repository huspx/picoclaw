# IM 引用消息接入状态

> 文档状态：已完成 11 个渠道统一 `ReplyReference` 语义层接入（原有 7 渠道 + `v1.4.0` 新增 Slack、OneBot、Matrix、钉钉）；v1.3.5 已修复引用图片路由 `HasReplyMedia`；目前仅剩 3 个渠道暂不支持（企业微信自建应用 `wecomapp`、Email、LINE）
> 代码基线：`v1.4.0`
> Schema 约束：主库 Schema v4、配置 Schema v3 不变（无新增配置字段与依赖）

## 已实施范围

当前入站引用消息统一接入已覆盖 **11 个渠道**：

- QQ 原生（群聊与 C2C）
- 企业微信 AI Bot
- 微信个人号
- WhatsApp Native
- Telegram
- Discord
- 飞书
- Slack（通过 `conversations.history` 读取当前频道 `thread_ts` 根消息；需补充 `channels:history`、`groups:history`、`mpim:history`，缺权限降级为 `permission-denied`，不引入 user token）
- OneBot（解析消息 segment 中的 `reply.id` 并经 `get_msg` 查询，5 秒超时，跨会话结果按 `not-found` 丢弃）
- Matrix（解析 `m.relates_to.m.in_reply_to.event_id` 并校验当前房间与事件归属）
- 钉钉（从 Stream 原始回调 JSON 运行时探测引用字段，支持文本/富文本/图片与附件摘要，缺失时降级为 `not-delivered`）

统一行为：

- 被引用文本、作者和附件类型/名称进入当前 turn 的 `<im_reply_to>` Prompt 块。
- 被引用图片下载到 MediaStore，并跟随当前消息的图片输入流程。
- 被引用文件、语音和视频只保留类型/名称摘要，不下载实体。
- 引用内容不写入 `msg.Content`，不参与命令、审批、问题回答或批量输入判定。
- 不支持引用的渠道保持原行为，并标记为 `not-delivered`。

## 暂不支持的渠道（剩余 3 个）

### 企业微信自建应用（wecomapp）

- 当前加密 XML 回调结构没有引用字段，暂不支持。
- 需要平台回调字段和真机样本后再接入。

### Email

- 当前仅解析 `In-Reply-To` 邮件头，不读取原邮件正文。
- 如需引用正文，需要基于消息 ID 查询邮件原始正文，另行设计。

### LINE

- 当前 `quoteToken` 用于出站引用，入站事件没有可直接读取的引用原文。
- 暂不支持。

## 安全与验收

- 后续接入必须复用统一 `ReplyReference` 和 `<im_reply_to>` Prompt 块，不得在渠道内直接拼接 `msg.Content`。
- 查询必须发生在访问控制、群触发、去重和本地命令判定之后。
- 只查询当前 chat/channel，有超时和唯一性边界；失败不阻断当前消息。
- 真机验收由用户执行；自动化测试只覆盖 fixture 和本地纯逻辑。
