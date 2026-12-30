# PicoClaw 代码审计整改后续计划

> 文档状态：后续计划（1.2.7 整改完成后整理；1.3.0 Wave 1.3 收口 C-2、C-4、G-4、G-5、G-10；1.3.5 Phase 5B 收口 X-7；v1.3.8 收口 C-3、C-5、G-6、A-1、F-6、X-1、X-2；`v1.4.0`/`v1.4.1` 复核无新增未决审计项；剩余 S-4/S-7/S-8 为已确认保留边界，I-5 按 owner 决策不做，I-11 取消）
> 审计基线：`picoclaw-code-audit-report.md`（2026-12-24，HEAD `3c9556ef`）
> 代码基线：`v1.4.1`（自 `v1.3.8` `bedfb6a1` 以来无新增未决审计项；下文历史修复对应 `v1.2.7`、`v1.3.0` `8e5183ff`、`v1.3.5` `23c64fc7`、`v1.3.6`/`v1.3.7`、`v1.3.8`），主库 Schema v4、配置 Schema v3 不变
> 适用对象：开发、评审与发布人员

## 0. 结论

四个 Major 已全部处理：

- C-1：锁语义已在 `docs/guides/memory*` 与代码注释中说明（`4af229e0`）。
- M-1：`pinned_core` 的 `realm`/`layer` 变更受可信 Force 守卫，boundary supersede 走提案路径（`cc0672ea`）。
- M-2：Docker 镜像通过 compose `user:` 以非 root 运行（`bae2d856`、`a40c9c23`）。
- M-3：PR/Release 工作流移除 `pnpm audit` 的 `continue-on-error`，并补齐权限与显式 secrets（`4eec4bc8`）。

M-4/M-5 经复核为非问题；M-6/M-7 为已知权衡且失败会返回错误。Minor 中影响安全、数据一致性、可观测性或前端正确性的条目已修复。本次审计收口完成 C-3、C-5、G-6、A-1、F-6、X-1、X-2；剩余未处理项仅 S-4/S-7/S-8（已确认保留现状）与 I-5（owner 明确本次不做 macOS Developer ID/公证）。

I-11（技能包下载无来源签名校验）经 owner 决策**取消实施**：现有 HTTPS、GitHub 受信任主机检查、`skills`/工具开关、ClawHub 恶意标记（仅元数据）与归档解压资源限制已足够，不新增技能包签名格式、信任根或校验流程。I-5（macOS DMG Developer ID/公证）经 owner 决策本次不做，保留为已知发布基础设施边界。

## 1. 已修复条目对照

| 条目 | 处理提交 / 说明 |
|------|-----------------|
| M-1、R-6 | `cc0672ea` |
| M-2 | `bae2d856`、`a40c9c23` |
| M-3、I-1、I-2、I-3、I-13 | `4eec4bc8` |
| S-1、S-2、S-3、S-5、S-6、I-14 | `03b7772a` |
| R-2、R-3、R-4、R-5、R-7 | `0b46deea` |
| A-2 | `2041646e` |
| A-3、C-6、Cron 保存失败恢复 schedule | `f389a692` |
| C-2 之外的 I-4（TOS 回滚失败） | `d834f4ac` |
| I-6、I-7 | `e2d7fc00` |
| I-8、I-9、I-10 | `e816f723` |
| G-1、G-2、G-3、G-7、G-9 | `61c1a03f` |
| X-3、X-4、X-5、X-6 | `63d561cc` |
| F-1 至 F-4 | `f9c6c150` |
| F-5 聊天列表虚拟化 | `@tanstack/react-virtual` + `features/chat/virtualize.ts` |
| I-12 `/health` PID 暴露 | 方案 A：仅携带有效 Bearer token 的请求返回 PID，未认证探测只返回状态与运行时长 |
| C-2 | `8e5183ff`（v1.3.0）：`pkg/resourcelock/lock.go` 新增 `ReleaseErr` 保留首个错误，`Release` 记录告警日志 |
| C-4 | `8e5183ff`（v1.3.0）：`pkg/cron/service.go` 引入 `runningJobs` 与 `commitStoreLocked` 收口任务运行态与持久化单一所有权 |
| G-4、G-5、G-10 | `8e5183ff`（v1.3.0）：新增 `pkg/channels/bounded_cache.go` 共享有界缓存，接入 `pkg/channels/qq/qq.go` 与 `pkg/channels/weixin/quota.go` |
| X-7 | `23c64fc7`（v1.3.5）：清除 `web/backend/api/update.go` 中忽略的 `json.NewEncoder(w).Encode` 错误，统一使用响应写入辅助函数 |
| C-3 | 本次审计收口：`pkg/state` 改为锁内更新快照、锁外原子写盘；引入单调版本与 `saveMu` 防止旧快照覆盖新状态 |
| C-5 | 本次审计收口：`pkg/cron` `generateID` 回退路径加入进程内原子计数器，测试覆盖并发唯一性 |
| G-6 | 本次审计收口：`pkg/channels/matrix` `sentEvents` 改用 `BoundedCache` 2048 容量 LRU，避免满额整体清空 |
| A-1 | 本次审计收口：`pkg/heartbeat` `logf` 复用懒打开的文件句柄，`Stop` 时关闭，保持日志格式与路径 |
| F-6 | 本次审计收口：日志页轮询错误节流展示非侵入提示条，成功/SSE 重连后清除，5 语言文案与纯逻辑单测 |
| X-1 | 本次审计收口：DeltaChat RPC 使用独立生命周期 context + `exec.CommandContext`，请求取消不杀常驻进程 |
| X-2 | 本次审计收口：ProcessHook 使用独立生命周期 context + `exec.CommandContext`，保留 Close 超时 Kill 兜底 |

G-8 经代码核实为不实条目：微信 context token 与 state 已通过 `fileutil.WriteFileAtomic` 写入（0600），无需修复。

## 2. 未处理条目

### 2.1 安全与鉴权

| 条目 | 位置 | 当前状态与原因 | 后续方向 |
|------|------|----------------|----------|
| S-4 | `pkg/updater/updater_download.go` | 更新器只接受官方仓库并强制 SHA-256，但校验和与资产同源，无发布者签名；主人已明确移除 minisign，避免额外摩擦 | 若未来恢复签名校验，需独立设计密钥分发与升级路径，不在普通整改中引入 |
| S-7 | `pkg/tools/shell.go` | deny 正则只是辅助，真实隔离依赖 workspace 校验与 bwrap；已在 AGENTS §4.10 文档化 | 保持文档约束，不尝试用正则表达完整沙箱 |
| S-8 | `pkg/identity/identity.go` | 纯数字 allow-list 匹配沿用现有跨平台兼容语义 | 如需更严格身份匹配，需评估已有配置迁移与多渠道兼容 |

### 2.2 基础设施与发布边界

| 条目 | 位置 | 当前状态与原因 | 后续方向 |
|------|------|----------------|----------|
| I-5 | `.github/workflows/create_dmg.yml` | macOS DMG 使用 ad-hoc 签名，无 Developer ID / 公证；owner 明确本次不做 | 需要 Apple 开发者证书与 CI 密钥，属于发布基础设施独立工作 |

## 3. 约束与验证说明

- 本轮不改变主库 Schema v4、配置 Schema v3，不新增迁移链，不恢复 SILK 出站。
- I-11 已取消，不再作为待办跟踪；后续如需恢复，须重新提出完整设计与授权。
- 未处理条目均不在本次审计 Major 范围内；S-4/S-7/S-8 为已确认的保留边界，I-5 本次不做。涉及公共 API 签名、认证/鉴权、核心调度或供应链的修改需单独授权与回滚方案。
- 已修复条目均通过对应包测试；前端虚拟化通过 `pnpm run test`、`pnpm run lint`、`pnpm run format`、`pnpm run build`；I-12 通过 `pkg/health` 与 `web/backend/api` 测试及 `golangci-lint --new-from-rev=v1.2.6`。
- 后续处理未处理条目时，应补充对应单测/回归测试，并按 AGENTS §2.3 执行受影响包验证与文档同步。
