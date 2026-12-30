---
id: config-reference
title: 完整配置参考
---

# 完整配置参考

完整带注释的 `config.json` 示例。可从仓库中复制 `config/config.example.json`。

这里的 `"version": 3` 指的是**配置 schema 版本 3**，不代表软件发布版本号。

日常模型管理推荐优先使用 Web UI；手动编辑 JSON 更适合自动化模板和高级部署场景。

![Web UI 模型配置](/img/providers/webuimodel.png)

## 1.4.1 行为说明

配置 Schema 仍为 **`"version": 3`**，现有 `config.json` 可直接加载。1.4.1 新增可选记忆治理字段（默认全部关闭）：

- `memory.actor_binding_mode`：`"off"` / `"audit"` / `"enforced"`（默认 `"off"`）。
- `memory.actor_binding_domain_fallback`：`bool`（默认 `false`）；当 `domain_routes` 落入 `legacy_unassigned` 且绑定 owner 恰好只有 1 个活跃域时自动路由至该域。
- `memory.processing_grants_mode`：`"off"` / `"audit"` / `"enforced"`（默认 `"off"`）；在全部 6 类真实发送点直查 SQLite WAL 执行用途许可校验。
- 远端备份同步安全：`backup.remote.sync_memory` 与 `backup.remote.sync_full` 均强制要求开启加密并配置口令，明文 `http://` 地址仅限私网/内网且须同时开启 `allow_insecure_http` 与 `allow_private_network`。

## 1.4.0 行为说明

配置 Schema 仍为 **`"version": 3`**，现有 `config.json` 可直接加载。1.4.0 新增可选配置字段：

- `memory.sensitivity_capture`：`"off"` / `"explicit_only"` / `"on"`（默认 `"explicit_only"`），接入自动抽取、`memory` 工具与「记忆 → 设置」。
- `backup`：顶层可选对象，包含 `backup.encryption`（`argon2id` 流式加密 `.tar.gz.enc`）与 `backup.remote`（`webdav` / `s3` 同步与保留裁剪）；口令与远端凭据仅保存在 `.security.yml`，开启 `backup.remote.sync_memory` 或 `backup.remote.sync_full` 均强制要求开启加密，明文 `http://` 地址仅限私网/内网且须同时开启 `allow_insecure_http` 与 `allow_private_network`。
- `tools.knowledge`：可选的独立 SQLite RAG 知识库配置（默认关闭，已从 `.security.yml` 排除），亦可在 `/knowledge` 页面直接编辑。

## 1.3.8 行为说明

配置 Schema 仍为 **`"version": 3`**，现有 `config.json` 可直接加载。1.3.8 新增可选字段：

- `tools.generate_image.providers.<id>.edit_path`：OpenAI 兼容单参考图编辑接口路径（预置 `openai` 配置默认 `/images/edits`）。
- `channels.<id>.settings.ephemeral_approvals`：可选布尔值（默认 `false`），开启后群聊审批提示仅以临时消息发送给请求者，旧服务端自动回退普通消息。
- `channels.<id>.settings.bot_settings`：可选对象，映射 Bot API 10.5 `setMySettings` 字段；未填字段启动时保持服务端原值。
- `tools.generate_image.providers.<id>.model`：`openai` 配置默认模型名留空，启用前需显式配置。

## 1.3.7 行为说明（无新增字段）

配置 Schema 仍为 **`"version": 3`**，现有 `config.json` 可直接加载。1.3.7 不新增配置字段：

- `group_trigger.auto_reply`：启用时强制同渠道 `mention_only=true`；候选评估不再占用会话槽位或 worker 信号量；机器人/自身消息被忽略并按消息 ID 去重。
- Launcher CSRF 仅在请求来自 `trusted_proxy_cidrs` 时采信 `X-Forwarded-Host`/`X-Forwarded-Proto`/`Forwarded`；通过反向代理或隧道暴露控制台时请配置该 CIDR。

## 1.3.6 新增可选配置

配置 Schema 仍为 **`"version": 3`**，现有 `config.json` 可直接加载。1.3.6 新增：

- `channels.<name>.group_trigger.auto_reply`：可选的上下文感知群聊自动回复配置（`enabled`、`confidence_threshold` 默认 `0.78`、`cooldown_seconds` 默认 `180`、`max_replies_per_hour` 默认 `4`、`min_messages_between_replies` 默认 `5`、`min_message_chars` 默认 `8`、`context_messages` 默认 `12`、`judge_model`、`respect_quiet_hours` 默认 `true`、`allowed_groups`、`denied_groups`）。启用时会强制同渠道 `mention_only=true`；候选裁决不占用会话槽位或 worker 信号量。
- 后台 `/agent/agents` 可视化编辑页（对应 `GET/PUT /api/agents`），用于管理 `agents.list` 与 `agents.dispatch.rules`（含校验与 Gateway 重启签名）。

## 1.3.5 新增可选配置

配置 Schema 仍为 **`"version": 3`**，现有 `config.json` 可直接加载。1.3.5 新增以下可选配置支持：

- **`read_office` 工具**：`tools` 下的 OOXML 文档读取工具。
- **Whisper / OpenAI TTS 提供商**：`voice` 下可选的语音提供商。
- **勿扰时段（Quiet Hours）**：`heartbeat` 与主动联系的静默时段延后控制。
- **`UsageBudgetConfig`**：独立 Token 用量账本与预算熔断阈值。
- **可选意图路由权重**：opt-in 意图权重（默认关闭）。

```json
{
  "version": 3,
  "agents": {
    "defaults": {
      "workspace": "~/.picoclaw/workspace",
      "restrict_to_workspace": true,
      "model_name": "gpt-5.4",
      "max_tokens": 32768,
      "max_tool_iterations": 50,
      "max_parallel_turns": 1
    }
  },
  "model_list": [
    {
      "model_name": "ark-code-latest",
      "model": "volcengine/ark-code-latest",
      "api_keys": [
        "sk-your-volcengine-key"
      ]
    },
    {
      "model_name": "gpt-5.4",
      "model": "openai/gpt-5.4",
      "api_keys": [
        "sk-your-openai-key"
      ],
      "api_base": "https://api.openai.com/v1"
    },
    {
      "model_name": "claude-sonnet-4.6",
      "model": "anthropic/claude-sonnet-4.6",
      "api_keys": [
        "sk-ant-your-key"
      ],
      "api_base": "https://api.anthropic.com/v1"
    },
    {
      "model_name": "gemini",
    },
    {
      "model_name": "deepseek",
      "model": "deepseek/deepseek-chat",
      "api_keys": [
        "sk-your-deepseek-key"
      ]
    },
    {
      "model_name": "loadbalanced-gpt-5.4",
      "model": "openai/gpt-5.4",
      "api_keys": [
        "sk-key1"
      ],
      "api_base": "https://api1.example.com/v1"
    },
    {
      "model_name": "loadbalanced-gpt-5.4",
      "model": "openai/gpt-5.4",
      "api_keys": [
        "sk-key2"
      ],
      "api_base": "https://api2.example.com/v1"
    }
  ],
  "tools": {
    "zhihu_site_search": {
      "enabled": true,
      "chat_scope": { "private": true, "group": true }
    },
    "zhihu_hotlist": {
      "enabled": true,
      "chat_scope": { "private": true, "group": true }
    },
    "zhihu_zhida": {
      "enabled": true,
      "chat_scope": { "private": true, "group": true }
    },
    "zhihu_knowledge": {
      "enabled": true,
      "chat_scope": { "private": true, "group": false }
    },
    "zhihu_tools": {
      "enabled": true,
      "chat_scope": { "private": true, "group": false }
    },
    "zhihu_api": {
      "base_url": "https://developer.zhihu.com"
    },
    "web": {
      "tavily": {
        "enabled": false,
        "api_keys": [
          "YOUR_TAVILY_API_KEY"
        ],
        "max_results": 5
      },
      "deepseek_search": {
        "enabled": false,
        "api_key": "YOUR_DEEPSEEK_API_KEY",
        "max_results": 10
      },
      "zhihu_search": {
        "enabled": false,
        "access_secret": "YOUR_ZHIHU_ACCESS_SECRET",
        "max_results": 10
      },
      "serpapi": {
        "enabled": false,
        "api_key": "YOUR_SERPAPI_KEY",
        "max_results": 10
      },
      "proxy": ""
    },
    "mcp": {
      "enabled": false,
      "servers": {
        "context7": {
          "enabled": false,
          "type": "http",
          "url": "https://mcp.context7.com/mcp"
        },
        "filesystem": {
          "enabled": false,
          "command": "npx",
          "args": [
            "-y",
            "@modelcontextprotocol/server-filesystem",
            "/tmp"
          ]
        },
        "github": {
          "enabled": false,
          "command": "npx",
          "args": [
            "-y",
            "@modelcontextprotocol/server-github"
          ],
          "env": {
            "GITHUB_PERSONAL_ACCESS_TOKEN": "YOUR_TOKEN"
          }
        }
      }
    },
    "cron": {
      "exec_timeout_minutes": 5
    },
    "exec": {
      "enable_deny_patterns": true,
      "custom_deny_patterns": [],
      "custom_allow_patterns": []
    },
    "skills": {
      "registries": {
        "clawhub": {
          "enabled": true,
          "base_url": "https://clawhub.ai",
          "search_path": "/api/v1/search",
          "skills_path": "/api/v1/skills",
          "download_path": "/api/v1/download"
        }
      }
    }
  },
  "heartbeat": {
    "enabled": true,
    "interval": 30
  },
  "devices": {
    "enabled": false,
    "monitor_usb": true
  },
  "gateway": {
    "host": "127.0.0.1",
    "port": 18790,
    "log_level": "warn"
  },
  "channel_list": {
    "telegram": {
      "enabled": false,
      "type": "telegram",
      "allow_from": [
        "YOUR_USER_ID"
      ],
      "reasoning_channel_id": "",
      "settings": {
        "token": "YOUR_TELEGRAM_BOT_TOKEN",
        "base_url": "",
        "proxy": ""
      }
    },
    "discord": {
      "enabled": false,
      "type": "discord",
      "allow_from": [],
      "reasoning_channel_id": "",
      "group_trigger": {
        "mention_only": false
      },
      "settings": {
        "token": "YOUR_DISCORD_BOT_TOKEN",
        "proxy": ""
      }
    },
    "qq": {
      "enabled": false,
      "type": "qq",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "app_id": "YOUR_QQ_APP_ID",
        "app_secret": "YOUR_QQ_APP_SECRET"
      }
    },
    "maixcam": {
      "enabled": false,
      "type": "maixcam",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "host": "0.0.0.0",
        "port": 18790,
        "devices": [
          {
            "device_id": "cam-01",
            "secret": "YOUR_DEVICE_SECRET"
          }
        ]
      }
    },
    "whatsapp": {
      "enabled": false,
      "type": "whatsapp",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "bridge_url": "ws://localhost:3001",
        "use_native": false,
        "session_store_path": ""
      }
    },
    "feishu": {
      "enabled": false,
      "type": "feishu",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "app_id": "",
        "app_secret": "",
        "encrypt_key": "",
        "verification_token": ""
      }
    },
    "dingtalk": {
      "enabled": false,
      "type": "dingtalk",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "client_id": "YOUR_CLIENT_ID",
        "client_secret": "YOUR_CLIENT_SECRET"
      }
    },
    "slack": {
      "enabled": false,
      "type": "slack",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "bot_token": "xoxb-YOUR-BOT-TOKEN",
        "app_token": "xapp-YOUR-APP-TOKEN"
      }
    },
    "line": {
      "enabled": false,
      "type": "line",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "channel_secret": "YOUR_LINE_CHANNEL_SECRET",
        "channel_access_token": "YOUR_LINE_CHANNEL_ACCESS_TOKEN",
        "webhook_path": "/webhook/line"
      }
    },
    "onebot": {
      "enabled": false,
      "type": "onebot",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "ws_url": "ws://127.0.0.1:3001",
        "access_token": "",
        "reconnect_interval": 5,
        "group_trigger_prefix": []
      }
    },
    "wecom": {
      "enabled": false,
      "type": "wecom",
      "allow_from": [],
      "reasoning_channel_id": "",
      "settings": {
        "bot_id": "YOUR_BOT_ID",
        "secret": "YOUR_SECRET",
        "websocket_url": "wss://openws.work.weixin.qq.com",
        "send_thinking_message": true
      }
    },
}
}
```

## 字段说明

### `version`

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `version` | int | `0` | 配置架构版本。当前版本为 `3`。新配置应设置为 `3`。 |

### `agents.defaults`

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `workspace` | string | `~/.picoclaw/workspace` | Agent 工作目录（受 `PICOCLAW_HOME` 影响） |
| `restrict_to_workspace` | bool | `true` | 限制文件/命令访问在工作目录内 |
| `allow_read_outside_workspace` | bool | `false` | 允许读取工作目录以外的文件（`restrict_to_workspace` 为 true 时生效） |
| `model_name` | string | — | 默认模型名（必须在 `model_list` 中存在） |
| `model` | string | — | **已废弃**：请使用 `model_name` |
| `model_fallbacks` | array | [] | 备用模型名列表，主模型失败时按顺序尝试 |
| `max_tokens` | int | 32768 | 每次响应最大 token 数 |
| `temperature` | float | — | LLM 温度 0–2。在 Dashboard 留空保存会写入 `null` 恢复提供商默认值；显式 `0` 会保留 |
| `max_tool_iterations` | int | 50 | 每次请求最多工具调用次数 |
| `max_parallel_turns` | int | 1 | 最大并行会话轮次（1 = 串行，最大 8；同一会话始终串行） |
| `bot_language` | string | `zh` | 机器人固定命令/菜单/help/usage/错误语言：`zh`、`en`、`pt-BR`、`bn-IN`、`cs`；模型自由回复不强制 |
| `max_media_size` | int | 20971520 | 最大媒体文件大小（字节），默认 20MB |
| `image_model` | string | — | 图片生成使用的模型名 |
| `image_model_fallbacks` | array | [] | 图片生成备用模型 |
| `routing` | object | — | 智能模型路由设置（见下方） |

#### `routing`

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | 启用智能模型路由 |
| `light_model` | string | — | 用于简单任务的模型名（需在 `model_list` 中存在） |
| `threshold` | float | — | 复杂度评分阈值 [0,1]；评分 >= 阈值使用主模型，低于阈值使用 `light_model` |

启用后，PicoClaw 会根据消息的结构特征（长度、代码块、工具调用历史、对话深度、附件）对每条消息评分，将简单消息路由到更轻量/低成本的模型。

### `session`

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `dm_scope` | string | 由 `dimensions` 推导 | 私聊会话作用域预设：`per-channel-peer`、`per-channel`、`per-peer` 或 `global`。仅在 `dimensions` 为空时生效。 |
| `dimensions` | array | `[]` | 显式会话键维度（如 `["chat","topic"]`），优先于 `dm_scope`；自定义值会让 `dm_scope` 保持为空。 |
| `identity_links` | object | `{}` | 会话/身份解析的别名映射 |

Dashboard 会把没有匹配预设的自定义 `dimensions` 视为“自定义作用域”：保存其他无关设置时不会提交 `session.dm_scope`，保留现有维度与路由。只有显式切换预设才会提交新作用域；后端仅在 `dm_scope` 确实变化或补丁包含显式 `dimensions` 时才重建派生维度。

### `evolution`

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `llm_enabled` | bool | `false` | Evolution 冷路径/评判/草稿模型调用的独立开关；关闭时仅使用本地启发式。 |
| `llm_allowed_receivers` | array | `[]` | 授权接收方，格式为 `provider` 或 `provider/model`。空列表表示不进行任何外部模型调用；每次调用都会检查该列表，私密或缺少可信来源标记的记录不会外发。 |

支持通过 `picoclaw evolution status|run|backups|rollback`、`/api/evolution/*` 与后台页面手动触发单次冷路径运行、查看备份、预览差异（含漂移检测）并执行安全回滚（回滚前自动创建 `pre-rollback` 备份）。

### `backup`

可选的顶层归档加密与远端同步配置。密钥（`backup.encryption.passphrase`、`backup.remote.webdav.password`、`backup.remote.s3.secret_access_key`）仅存于 `.security.yml`。

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `encryption.enabled` | bool | `false` | 为新备份启用流式认证加密（`.tar.gz.enc`） |
| `encryption.kdf` | string | `"argon2id"` | 密钥派生算法 |
| `encryption.passphrase` | SecureString | `""` | 开启加密时至少 8 个字符（仅存于 `.security.yml`） |
| `remote.enabled` | bool | `false` | 启用远端备份同步 |
| `remote.provider` | string | `""` | `webdav` 或 `s3` |
| `remote.sync_memory` | bool | `false` | 同步记忆备份归档（强制要求 `encryption.enabled=true` 且已配置口令） |
| `remote.sync_full` | bool | `false` | 同步整机备份归档（强制要求 `encryption.enabled=true` 且已配置口令） |
| `remote.retention` | int | `5` | 远端按类型保留份数（`1–100`） |
| `remote.auto_sync` | bool | `false` | 新备份创建后自动同步 |
| `remote.webdav.*` | object | `{}` | `url`、`username`、`password`、`prefix`、`allow_insecure_http`、`allow_private_network` |
| `remote.s3.*` | object | `{}` | `endpoint`、`region`、`bucket`、`prefix`、`access_key_id`、`secret_access_key`、`use_path_style`、`allow_insecure_http`、`allow_private_network` |

本地遗留的明文 `.tar.gz` 会被安全跳过（绝不上传），记录到 `skipped_plaintext` 并在同步状态与控制台提示，不影响新生成的 `.tar.gz.enc` 正常上传与远端裁剪；上传前还会校验加密容器文件头以防改名伪装。WebDAV URL 或 S3 Endpoint 使用 `http://` 时，必须同时开启 `allow_insecure_http` 与 `allow_private_network`，且目标主机禁止为公网 IP 或解析出公网 IP（仅限局域网 NAS、回环、链路本地、IPv6 ULA、Tailscale/CGNAT 等私网地址）；HTTPS 重定向禁止降级为 HTTP。

CLI 命令（`memory remote test|list|sync|pull`）与同步状态详见[长期记忆](../memory.md#备份与还原)。

### `tools.knowledge`

可选的独立 SQLite RAG 知识库（`<workspace>/knowledge/rag.db`），与 `memory.db` Schema v4 完全分离。

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | 启用只读 `knowledge_search` 工具 |
| `chat_scope.private` | bool | `true` | 允许私聊使用 |
| `chat_scope.group` | bool | `false` | 允许群聊/公开渠道使用（强制仅访问 `shared` 集合） |
| `db_path` | string | `"knowledge/rag.db"` | 独立 SQLite 索引路径（相对于 workspace） |
| `embedding_model` | string | `""` | 可选向量模型别名；留空回退 `memory.embedding_model` |
| `max_file_size_mb` | int | `20` | 单文件入库上限（MiB） |
| `max_total_size_mb` | int | `512` | 托管原文档总容量上限（MiB） |
| `top_k` | int | `5` | `search` 默认返回分块数 |
| `min_score` | float | `0.15` | 最小相关度分数，范围 `(0, 1]` |

完整说明详见[工具配置](./tools.md#知识库toolsknowledge--knowledge_search)。

### `voice.tts`

`voice.tts.providers.<id>` 下的配置还支持：

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `private_host_whitelist` | array | `[]` | 显式允许 Qwen-Audio-TTS 或 Voice Studio 返回的私有/回环音频 URL 的 IP/CIDR 白名单；为空时阻止私有目的地。 |
| `allow_private_hosts` | bool | `false` | 显式允许自托管 TTS 音频 URL 使用任意私有目的地；下载守卫会检查初始 URL、重定向和实际拨号 IP。 |

### `model_list[]`

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `model_name` | string | 是 | 别名（在 `agents.defaults.model_name` 中引用） |
| `model` | string | 是 | `vendor/model-id` 格式。前导 `vendor/` 仅用于协议与默认 `api_base` 识别，不会原样发送给上游。 |
| `api_keys` | array | 视情况 | API 认证密钥（数组；支持多个密钥用于负载均衡）。基于 HTTP 的提供商必填，除非 `api_base` 指向本地服务。 |
| `api_base` | string | 否 | 覆盖默认 API 地址 |
| `enabled` | bool | 否 | 该模型条目是否启用。迁移期间默认为 `true`（有 API 密钥或名为 `local-model` 的模型自动启用）。设为 `false` 可禁用模型但不删除配置。 |
| `proxy` | string | 否 | 该模型的 HTTP/SOCKS 代理 |
| `request_timeout` | int | 否 | 请求超时时间（秒）；`<=0` 使用默认值 120s |
| `rpm` | int | 否 | 速率限制（每分钟请求数） |
| `max_tokens_field` | string | 否 | 覆盖 API 请求中的 max tokens 字段名 |
| `connect_mode` | string | 否 | 连接模式覆盖 |
| `workspace` | string | 否 | 模型级工作目录覆盖 |
| `thinking_level` | string | 否 | 扩展思考级别：`off`、`low`、`medium`、`high`、`xhigh` 或 `adaptive` |
| `fallbacks` | array | 否 | 故障转移备用模型名 |
| `extra_body` | object | 否 | 注入 API 请求体的额外字段 |
| `custom_headers` | object | 否 | 注入到该 provider 每次请求的额外 HTTP 头（仅 HTTP 类 provider 有效） |

:::note Schema V3 中 API Key 行为
在配置 schema V3 中，`config.json` 的 `model_list[].api_key` 不是合法字段，会触发严格未知字段校验失败。请使用 `api_keys`，并优先将真实密钥写入 `.security.yml`。从 V1 到 V2 迁移时，旧的 `api_key` 会合并进 `api_keys`。API 密钥支持 `SecureString` 格式：明文、`enc://<base64>`、`file://<path>`。详见[凭证加密](../credential-encryption.md)。
:::

### `gateway`

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `host` | string | `localhost` | 网关监听地址 |
| `port` | int | 18790 | 网关监听端口 |
| `log_level` | string | `warn` | 日志详细程度：`debug`、`info`、`warn`、`error`、`fatal`。也可通过 `PICOCLAW_LOG_LEVEL` 环境变量设置。 |
| `hot_reload` | bool | `false` | 启用配置热重载 |

设置 `host: "0.0.0.0"` 可让网关对外开放。

### 通用渠道字段

所有渠道均支持以下字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enabled` | bool | 启用/禁用该渠道 |
| `allow_from` | array | 允许使用机器人的用户 ID（留空时私聊由 `dm_policy` 决定） |
| `dm_policy` | string | 按渠道私聊接入策略：`pairing`（默认）、`allowlist` 或 `open`；仅作用于受控 IM 渠道，豁免 `pico`、`pico_client`、`maixcam`、`mqtt`、`slack_webhook`、`teams_webhook` |
| `reasoning_channel_id` | string | 专用于输出推理过程的频道/群组 ID |
| `group_trigger` | object | 群聊触发设置（见下方） |
| `placeholder` | object | 占位消息设置（见下方） |
| `typing` | object | 输入状态指示器设置（见下方） |

#### `group_trigger`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `mention_only` | bool | 仅在群聊中被 @ 时响应 |
| `prefixes` | array | 群聊中触发机器人的关键词前缀 |

#### `placeholder`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enabled` | bool | 启用占位消息 |
| `text` | string | 处理期间显示的占位文本（如"正在思考..."） |

支持的通道：飞书、Slack。

#### `typing`

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enabled` | bool | 处理期间显示"正在输入"状态 |

支持的通道：Slack。

## 安全配置

### .security.yml 文件

PicoClaw 支持专用的 `.security.yml` 文件来存储敏感凭证（API 密钥、令牌、密钥）。该文件与当前生效的 `config.json` 位于同一目录（如果使用 `PICOCLAW_CONFIG` 指定了自定义配置路径，也遵循该目录）。

### 密钥优先级顺序

解析凭证时，PicoClaw 按以下顺序应用值：

1. **环境变量**：最高优先级（`env.Parse` 在文件加载后执行）
2. **.security.yml**：覆盖 `config.json` 中同路径字段
3. **config.json**：基础值

对于 schema V3 的 `model_list`，`config.json` 中的单数 `api_key` 是非法字段，请使用 `.security.yml` + `api_keys`。

### 配置写入安全

Dashboard/API/CLI 的配置写入在独立 `config-write` 命名空间内通过跨进程锁串行化，锁目录位于配置文件同目录（默认是 `PICOCLAW_HOME/.locks`），因此保存设置不会与运行中 Gateway 持有的共享数据锁冲突。`config.json` 与 `.security.yml` 先备份为 `.bak-*`，再通过原子 rename 成对发布；若第二次发布失败，会恢复旧的配置对，避免元数据与密钥落在不同代次。`LoadConfig` 获取共享读锁，读者不会看到文件缺失或混合代次。并发迁移/修改会被重试或拒绝，不会静默覆盖较新的编辑。停用 MCP 服务器时，其 `headers` 与 `env` 仍可编辑保存；URL/命令校验只在该服务器启用时生效。

关于 `.security.yml` 的字段路径、映射规则和完整示例，请参考[`.security.yml 配置参考`](./security-reference.md)。

