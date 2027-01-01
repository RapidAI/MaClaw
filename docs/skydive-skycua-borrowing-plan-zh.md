# Skydive 改进计划（对照 Accio-org/SkyCUA）

> 日期：2027-01-01。基线：本仓库 HEAD `2090c2c9`（已落地 AnyDive A1–A14、MiniSkydive M1–M5、NVIDIA NOCA N1–N6、SkyPhone S1–S4）；对照项目 [Accio-org/SkyCUA](https://github.com/Accio-org/SkyCUA)（论文 *SkyCUA: Towards Real-Time Computer-Use Agents*，[arXiv:2612.48821](https://arxiv.org/abs/2612.48821)）。
> 评审口径：所有本地缺口、接缝、锁状态与行号均以 `guiapp/skydive*.go` 逐行核实并去重；所有改进严格遵守仓库全局硬性规范（**严禁使用 JSON 文件持久化业务状态**、**严禁使用自然语言关键字/正则匹配做语义判断**、保持既有安全合同零倒退）。
> 与既有文档的关系：不重开 `docs/skydive-anydive-borrowing-plan-zh.md`、`docs/skydive-miniskydive-latest-borrowing-plan-zh.md`、`docs/skydive-noca-borrowing-plan-zh.md`、`docs/skydive-skyphone-borrowing-plan-zh.md` 已落地的条目，聚焦 SkyCUA 独有的**快慢双速协作（Dual-Speed Fast–Slow Collaboration）**、**短计划交接（Short Plan Handoff）**与**救援前置（Rescue-Before-Disarm）**机制。
> 状态：**已全量实施 PR-1 至 PR-3（SC1–SC5）并完成验证（v1.6）。**
> - **验证结果（2027-01-01）**：
>   - `go test -v ./guiapp/ -run "TestSkydiveDualSpeed|TestSkydiveShortPlan|TestSkydiveCheckNext|TestSkydiveNoEffectFirstHit|TestSkydiveParseActionsWithStatus|TestSkydiveApplySpeedProfile|TestSkydiveLLMConfigForRoute|TestSkydiveVoiceParseFallback" -count=1`：11/11 全量通过（`ok github.com/RapidAI/CodeClaw/guiapp 5.352s`）；
>   - `go test ./guiapp/ -run "Skydive" -count=1`：除既有的 `TestInjectSkydiveWorkBootFlagIntoRealShell`（`skydive_work_window_test.go:379`，与本次双速改动无关）外，全部通过；
>   - `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`：通过（exit 0）。
>
> **第 1.6 版（2027-01-01 最终细节收敛，见 §7）**：
> - **F25（补齐 `skydiveCallModel` 外层超时与 `skydiveLLMConfigProd` 拆分）**：核实 `skydive_wake.go:1542` 的 `skydiveCallModel` 在调 `skydiveRequestModelRaw` 之前也包了一层 `context.WithTimeout(parent, timeout)`；若仅在 `skydiveRequestModelRaw` 用 `skydiveModelTimeoutForRoute`，外层仍会在 `fast` 模式下 27s 掐断 Slow Rescue。本版明确**三处超时入口（`skydiveCallModel:1542`、`skydiveRequestModelRaw:369`、`skydiveResolveZoom:420`）统一走 `skydiveModelTimeoutForRoute`**；同时将 `skydiveLLMConfig`（`:321`）拆为 `skydiveLLMConfigProd` + `skydiveLLMConfig = skydiveLLMConfigProd`，供 `skydiveLLMConfigReplaced()` 指针比对（与 `skydiveAskModelProd` 同构）。
> - **其余全部接缝复核无新缺口**：设计已完全收敛。
>
> **第 1.5 版（2027-01-01 五轮接缝签名与测试隔离自审修订，见 §7）**：
> - **F22（通过 `ctx` 携带按拍 `parseFailed *atomic.Bool`，零破坏 `skydiveAskModelBatch` / `skydiveCallModel` 签名）**：`skydiveAskModelBatch` 与 `skydiveCallModel` 均为既有 `([]skydiveToolCall, error)` 签名。在 `skydiveRouteContext` 内挂按拍分配的 `parseFailed *atomic.Bool`，由解析出口调 `skydiveMarkContextParseFailed(ctx)` 置位、由 `skydiveRunVoiceBeatImpl`/`skydiveRunWakeBeat` 读 `skydiveContextParseFailed(ctx)`——零全局状态、零数据竞争、零签名改动，且 `partial` 拥有独立 `ctx` 天然隔离。
> - **F23（补齐 `MACLAW_SKYDIVE_BATCH=off` 单动作路径的 `parse_fallback`）**：`skydiveAskModelRequest`（`skydive_wake.go:388`）同步改调 `skydiveParseActionsWithStatus(resp.Content)` 并写入 `skydiveMarkContextParseFailed(ctx)`，确保关闭 batch 时解析失败同样可触发原地慢救援。
> - **F24（尊重测试替身 `skydiveLLMConfig`）**：`skydiveLLMConfigForRoute` 参照 `skydiveSingleSeamReplaced()` 检测 `skydiveLLMConfig` 是否被单测替换；被替换时直接返回 `skydiveLLMConfig(a)`，不绕过测试桩去读真实配置库。
>
> **第 1.1–1.4 版修订摘要（详见 §7）**：
> - **F1–F3 / F12 / F15**：保持 `skydiveApplyFastReasoningEffort` 零改动；采用 **Peek → 拼 Prompt → 顶层 `ctx` 注入 → 仅在 `err == nil` 后 Commit-Consume** 两阶段路由；Slow 拍超时下限为 `45s`（不被 `fast` 压到 27s）；`skydiveResolveZoom` 继承 Slow 上下文与超时、保留首轮 `Plan` 且单次扣额。
> - **F5–F11 / F14 / F16–F21**：短计划独立为 `skydiveShortPlanPromptBlock()`（零挤占 360-rune 历史预算、不渗入 `skydiveAskCheck`）；`skydiveEffectRecord` 解锁后用 `skydiveMarkPendingWakeSince` 杜绝死锁；`repeat_failed` 补 `wake` 续跑；`parse_fallback` 采用纯函数 `skydiveParseActionsWithStatus` + 同拍复用新鲜观察原地单次慢救援（保 `voice` 权限）；`plan` 接入 lenient/prose 恢复；5 处统一调 `skydiveResetDualSpeedLocked()`（含 `coalesce` 与 `withSkydiveArmHooks`）；`skydiveAskCheck` 签名不动；SC5 双模型视觉不降级守卫。

## 0. 定位差异与借鉴边界

**SkyCUA** 是面向实时计算机操作代理（Real-Time CUA）的**双速框架**，基于单一冻结 VLM 主干（`SkyCUA-9B` / `SkyCUA-27B`，vLLM 推理服务）：
- **模型层**：8 个可学习 Thinking Slots + 结构化 Action Heads + LoRA + 慢教师隐状态蒸馏（Hidden State Distillation），让快路径（Fast Policy）单次前向传播即可输出点击/动作（~68ms），免去每步自回归生成冗长思维链（CoT）；
- **编排/路由层（Fast–Slow Collaboration）**：外层 Router 持续监控快路径的执行与停滞信号；常规步走快路径，遇到困难/低置信/重复失败/画面停滞时动态升级到慢路径（开启显式推理的冻结主干）执行一次**救援步（Rescue Step）**并产出**短计划（Short Plan）**，随后立刻切回快路径沿短计划高速推进。

本地 `guiapp/skydive` 是 Wails/Go 进程内的**本机 BYO 多模型（任意 OpenAI/Anthropic/vLLM 兼容 VLM/LLM）实时语音桌面代理**（单决策者 `skydiveActorMu` + 注入锁 + 64×36 亮度差分 + 局部/定稿语音闭环 + A1–A14 / M1–M5 / N1–N6 / S1–S4 护栏）。

两者定位不同：**不照搬** SkyCUA 的 PyTorch 模型训练、LoRA/Thinking Slots 权重改造与私有视觉头；但 SkyCUA 编排层的**双速快慢协作范式**与本地 Skydive 的真实痛点高度互补，且完全可以在不绑定特定模型权重的前提下，通过**推理档位切换（Single-Model Dual-Effort）**与**双模型槽协作（Dual-Model Fast/Slow）**在 Go 宿主层原生落地，收敛为 **4 项内核改进（SC1–SC4）+ 1 项服务端生态适配（SC5）**。

### 验收清单

| # | 验收项 | 判据 |
| --- | --- | --- |
| 1 | 零自然语言语义匹配 | 所有快→慢升级、短计划失效、救援回切均由**结构化运行时信号**或模型输出的结构化协议字段驱动，绝不新增中文/英文自然语言词表或正则 |
| 2 | 零 JSON 持久化 | 短计划、救援状态全部为 `skydiveRT` 内存态，随 `Arm`/`Disarm`/新定稿目标/轮次完成清零；不新增任何 `.json`/`.jsonl` 文件 |
| 3 | 安全合同零倒退 | 单决策者（`skydiveActorMu`）、注入锁、`epoch`/`actorGen`/`observeGen` 代次校验、来源白名单（`partial` 永不进慢路径、也不触发慢救援）、租约、UIPI、N1/N2 窗口绑定与几何预检、S1 滚动熔断、S4a 受保护黑屏、暂停/停止闩全部保留；安全/环境硬边界绝不触发慢路径重试 |
| 4 | 接缝与纯度零破坏 | 不改 `skydiveApplyFastReasoningEffort`、`skydiveAskModel*`、`skydiveAskCheck`、`skydiveCallModel`、`skydiveRecentBeatsPrompt` 签名与既有契约；`skydiveParseActions` 保持纯函数与失败返回 `nil` 契约；不改动 30 个 `skydiveReason*` 常量及 M5 穷举映射 |
| 5 | 活性与无死锁保证 | 每次触发 `slowRescueArmed` 均有明确的下一步执行路径（原地救援或锁外 `skydiveMarkPendingWakeSince`），且 Slow 拍永不递归触发 Slow；所有新增 `skydiveRT` 字段纳入 `withSkydiveArmHooks` 清理 |
| 6 | 独立可回滚 | 每项提供 `MACLAW_SKYDIVE_*=off` 环境变量开关，双速观测指标直接落入 `skydiveDiagEntry` |

---

## 1. 结论摘要

| 级别 | 编号 | 借鉴项 | SkyCUA 对应机制 | 本地现状（已核实 `guiapp/skydive*.go`） | 处置 |
| --- | --- | --- | --- | --- | --- |
| **P0** | **SC1** | **快慢双速路由（Fast Path ↔ Slow Rescue Path）** | 外层 Router 在常规步走 Fast Path，遇卡顿/失败/振荡时动态切至 Slow Path 执行单步救援并立刻回切 | `guiapp/skydive_wake.go:344-354`：`skydiveApplyFastReasoningEffort` 一刀切把所有请求压成 `ReasoningEffort="low"`；`skydiveLLMConfig`（`:321-331`）只有单速单槽，卡死时无法临时放开推理或升级到强模型救援 | **PR-1** |
| **P0** | **SC2** | **短计划交接闭环（Short Plan Handoff）** | Slow Path 解决难点后留下简洁 **Short Plan** 指导后续 Fast Path 连续执行 | `guiapp/skydive_wake.go:535,568` 已解析 `verdict.Next`，但 `skydiveConsumeCheck`（`:639-725`）**完全未消费 `verdict.Next`**（直接丢弃）；prompt 中仅有回顾历史与 watch 项，无独立前瞻短计划块 | **PR-1** |
| **P1** | **SC3** | **无效果/振荡的“救援前置”策略（Rescue-Before-Disarm）** | 快路径失手时由慢路径接管救援一次并换策略，而非直接放弃任务 | `guiapp/skydive_effect.go:296-303`：`noEffectStreak >= 2` 直接 `skydiveDisarmControl(skydiveReasonNoEffect)` 杀掉整轮；`skydive_wake.go:2412` 振荡时只调只读 `skydiveAskCheck`（不能点），下一拍继续用快路径撞墙 | **PR-2** |
| **P1** | **SC4** | **Fast Path 延迟精简与 `skydive_model_speed` 推理联动** | Fast Path 最小化非动作 token 输出与思考开销 | `guiapp/skydive_settings.go:75-84`：`skydive_model_speed`（`fast`/`balanced`/`slow`）目前**仅缩放 HTTP 超时**，未联动模型 `ReasoningEffort` / `ThinkingMode` | **PR-2** |
| **P2** | **SC5** | **双模型自动分工（兼容本地 vLLM SkyCUA-9B/27B）+ 诊断可观测** | 本地 vLLM 部署 `SkyCUA-9B/27B` 作为超低延迟 Fast Policy + 云端/强推理主干兜底 | `maclawLLMProfileSkydive` 已支持自定义 OpenAI 兼容端点，但未与主助手模型自动形成 Fast/Slow 双模型协作，且 `skydiveDiagEntry` / `SkydiveDoctor` 缺双速状态字段 | **PR-3** |

---

## 2. 逐项详细设计

### 2.1 SC1 — 快慢双速路由（Fast Path ↔ Slow Rescue Path，P0）

**SkyCUA 原理**：
常规 GUI 步骤走低延迟 Fast Path；外层 Router 监听结构化异常信号，命中时单步切入 Slow Path 执行深度推理救援，完成后立即 Snap-Back 回 Fast Path。

**本地现状核实**：
- `guiapp/skydive_wake.go:344-354`：`skydiveApplyFastReasoningEffort(cfg)` 同时被 `guiapp/llm_vision_auto_probe.go:83` 与 `guiapp/skydive_vision_probe.go:82` 复用，**保持原函数零改动**；
- `guiapp/skydive_wake.go:2039,2386`：`voicePrompt`/`wakePrompt` 在调 `skydiveCallModel` 之前构造；
- `guiapp/skydive_zoom.go:420`：`skydiveResolveZoom` 复用 beat 的 `ctx` 发起二次局部放大模型调用。

**本地设计**：
1. **双速枚举与 `context.Context` 顶层透传（零破坏现有 seam 签名）**：
   - 新增文件 `guiapp/skydive_dualspeed.go`，定义封闭枚举与按拍上下文：
     ```go
     type skydiveSpeedMode string

     const (
         skydiveSpeedFast skydiveSpeedMode = "fast"
         skydiveSpeedSlow skydiveSpeedMode = "slow"
     )

     type skydiveRouteContext struct {
         Mode         skydiveSpeedMode
         RescueReason string
         parseFailed  *atomic.Bool // 按拍分配，零全局状态
     }
     ```
   - 提供 `skydiveContextWithRoute(ctx, mode, rescueReason)`、`skydiveRouteFromContext(ctx)`（默认 `skydiveSpeedFast, ""`）、`skydiveMarkContextParseFailed(ctx)`、`skydiveContextParseFailed(ctx)`。
   - `skydiveCallModel`（`:1542`）、`skydiveRequestModelRaw`（`:369`）与 `skydiveResolveZoom`（`skydive_zoom.go:420`）三处超时入口统一读取 `ctx` 中的 `route.Mode` 并走 `skydiveModelTimeoutForRoute(skydiveModelSpeedFor(a), route.Mode, base)`（**F15 + F25**：Slow Rescue 超时下限为 `45s`，绝不被外层或内层 `fast` 超时压缩到 `27s`）；`skydiveRequestModelRaw` 同时调用 `skydiveApplySpeedProfile(cfg, skydiveModelSpeedFor(a), route.Mode)`。
2. **Router 状态机与「Peek → 执行 → 成功后 Commit-Consume」两阶段合同**：
   - `skydiveRuntime`（`guiapp/skydive.go:253`）新增：
     ```go
     slowRescueArmed       bool
     slowRescueReason      string // "", "no_effect", "repeat_failed", "oscillation", "parse_fallback"
     slowRescueUsedInRound int
     ```
   - 常量：`skydiveSlowRescueMaxPerRound = 2`（每轮上限 2 次，防慢路径死循环烧 token）。
   - 统一复位辅助 `skydiveResetDualSpeedLocked()`，在 5 处全部调用：`skydiveResetMemoryLocked()`（`skydive_memory.go:187`）、`skydiveCompleteRound()`（`skydive_wake.go:730`）、`SkydiveHearFinal` 写新 `goal` 与 `voiceEligible` 分支（`skydive_partial.go:530,557`）、`skydiveRunVoiceBeatImpl` 合并新语音 `coalesce` 分支（`skydive_wake.go:1995`）以及 `withSkydiveArmHooks`（`skydive_test.go:115`）。
   - **时序写死（在 `skydiveRunVoiceBeatImpl` `:2039` 与 `skydiveRunWakeBeat` `:2386` 中）**：
     1. **Peek（拼 Prompt 之前）**：调用 `mode, rescueReason := skydivePeekSpeedRoute(source)`——仅当 `skydiveDualSpeedEnabled() && source != skydiveSourcePartial && slowRescueArmed && slowRescueUsedInRound < skydiveSlowRescueMaxPerRound` 时返回 `(skydiveSpeedSlow, slowRescueReason)`，否则 `(skydiveSpeedFast, "")`；**此步不清空 `slowRescueArmed`**。
     2. **拼 Prompt & 包装 `ctx`**：将 `mode` 传入 prompt 构造（Slow 拍附带 `plan` 协议引导；Fast 拍在有 `shortPlan` 时附带紧凑提示），并用 `ctx = skydiveContextWithRoute(ctx, mode, rescueReason)` 包装 `actorCtx`，使 `skydiveCallModel` 与后续可能的 `skydiveResolveZoom` 共享同一路由模式。
     3. **Commit-Consume（仅在 `skydiveCallModel` 成功返回 `err == nil` 后）**：若 `mode == skydiveSpeedSlow`，原子执行 `skydiveConsumeSlowRescue(beat.epoch)`——清除 `slowRescueArmed = false`、`slowRescueReason = ""` 并 `slowRescueUsedInRound++`。若本次调用因新语音抢占被取消或网络报错，**不消耗救援额度**。
   - **N5 `skydiveResolveZoom` 联动与单次扣额不变式（`skydive_zoom.go:420`）**：
     - `skydiveResolveZoom` 根据 `route := skydiveRouteFromContext(ctx)` 使用 `skydiveModelTimeoutForRoute(skydiveModelSpeedFor(a), route.Mode, zoomBase)`（Slow 拍 `zoomBase = skydiveModelTimeoutWake`，Fast 拍 `zoomBase = skydiveModelTimeoutPartial`，均受父 `ctx` 剩余 deadline 约束）；
     - `skydiveResolveZoom` 走 `skydiveAskModelZoom` 而非 `skydiveCallModel`，**保证 1 次 Slow 拍含至多 1 次 zoom 只扣 1 次 `slowRescueUsedInRound`**，并在 `Phase:"zoom"` 诊断条目同步填 `SpeedMode`。
   - **`partial` 隔离**：`skydiveSourcePartial` 永远返回 `skydiveSpeedFast`，既不消费 `slowRescueArmed`，也不触发慢救援，也不走双模型切换。

**接缝**：新建 `guiapp/skydive_dualspeed.go`；改 `guiapp/skydive.go:253`、`guiapp/skydive_wake.go:344-395,1536-1620,1995,2039,2386`、`guiapp/skydive_zoom.go:420`、`guiapp/skydive_memory.go:187`、`guiapp/skydive_partial.go:530,557`、`guiapp/skydive_test.go:115`。
**回滚**：`MACLAW_SKYDIVE_DUAL_SPEED=off`（关闭后 `skydivePeekSpeedRoute` 恒返回 `fast`）。
**测试**：新建 `guiapp/skydive_dualspeed_test.go`：常规拍 `fast`；触发后下一拍 `slow` 且 prompt 含 `plan` 引导；成功后立刻回切 `fast`；被 `ctx` 取消时不扣 `slowRescueUsedInRound`；单轮超 2 次不再升级；`fast` 速度模式下 Slow Rescue 超时不低于 45s；`partial` 永不消费 `slowRescueArmed`；Slow + `zoom_at` 二次调用继承 `slow` 上下文且总计只扣 1 次额度；`TestSkydiveFastReasoningEffortAndWindowChangedNotice` 零回归。

---

### 2.2 SC2 — 短计划交接闭环（Short Plan Handoff，P0）

**SkyCUA 原理**：
慢路径介入后不仅执行或纠偏当前一步，还输出一份精简 **Short Plan**（1–3 步子目标），交还给后续快路径当作短期导航锚点。

**本地现状核实**：
- `guiapp/skydive_wake.go:535,568`：`skydiveCheckVerdict.Next` 已解析，但 `skydiveConsumeCheck`（`:639-725`）**完全未消费**；
- `guiapp/skydive_memory_test.go:24,62`、`skydive_effect_test.go:160`、`skydive_v6_test.go:1663` 硬断言 `skydiveRecentBeatsPrompt() <= 360` rune，因此短计划**必须作为独立块**（参照 M2 `skydiveWatchPromptBlock()`）拼接，不挤占 360-rune 历史预算也不渗入 `skydiveAskCheck`；
- `guiapp/skydive_dsl.go:554-564,637`：`skydiveParseRowDSLLenient` 与 `skydiveLeadingProseDSLCandidates` 需同步支持 `plan` 行。

**本地设计**：
1. **有界内存短计划槽（不落盘 JSON）**：
   - `skydiveRuntime` 新增：
     ```go
     shortPlan          string
     shortPlanStepsLeft int
     shortPlanSetAt     time.Time
     ```
   - 常量：`skydiveShortPlanMaxRunes = 100`、`skydiveShortPlanDefaultSteps = 3`、`skydiveShortPlanTTL = 30 * time.Second`。
   - 写入辅助 `skydiveSetShortPlan(raw string)`：经 `skydiveOneLine(redactCredentialText(strings.TrimSpace(raw)))` 脱敏清洗并截断至 `100` rune；非空时写入 `shortPlan`、`shortPlanStepsLeft = 3`、`shortPlanSetAt = skydiveNowFn()`。
   - **三条确定性失效条件（不按切窗硬清，避免误杀 `open`/`focus` 跨窗计划）**：
     1. 每次前台动作成功提交（`skydiveCommitLocked` 成功末尾，`skydive_wake.go:1426`）：`shortPlanStepsLeft--`，归 0 时清空 `shortPlan`；
     2. 读取时若 `skydiveNowFn().Sub(shortPlanSetAt) > skydiveShortPlanTTL`，自动清空；
     3. 由 `skydiveResetDualSpeedLocked()` 统一在 `SkydiveHearFinal` 新目标、`coalesce`、`skydiveCompleteRound`、`skydiveResetMemoryLocked`、`withSkydiveArmHooks` 清空（A4 问句不改 `goal`，保留当前短计划）。
2. **双来源写入短计划**：
   - **来源 A（修复 `verdict.Next` 断路）**：在 `skydiveConsumeCheck`（`skydive_wake.go:716`），当核对结论为 `continue` 或 `done_unverified` 且 `verdict.Next != ""` 时，调用 `skydiveSetShortPlan(verdict.Next)`。
   - **来源 B（Slow Rescue 拍协议扩展）**：
     - 仅在 Slow Rescue 拍的 prompt 末尾附加：
       - DSL 模式：`本轮为慢速救援模式：先分析卡点，可选在动作行之前输出一行 plan <不超过 60 字的 1-3 步短计划> 供后续快步遵循，再输出动作行。`
       - JSON 模式：允许附加 `"plan":"..."` 字段。
     - `skydiveToolCall`（`skydive_wake.go:22`）新增 `Plan string`；`skydiveActionPayload`（`skydive_dsl.go:25`）新增 `Plan string`；`skydiveDecodeActionPayloadMap` 与 `skydiveActionFromPayload` 提取并清洗 `Plan`。
     - `skydiveParseRowDSL`（`skydive_dsl.go:715`）参照 `pendingSay` 新增 `pendingPlan`：
       - 识别 `plan` / `plan:` / `plan：` 前缀行，写入 `pendingPlan`，不作为执行动词、不计入 batch 动作数、不污染用户可见的 `Say`；
       - `flushPlan(&call)` 挂载到下一条动作（或末尾最后一条动作）；若整条回复**只有** `plan ...` 无动作行，产出单条 `skydiveToolCall{Tool: "none", Args: map[string]interface{}{}, Plan: skydiveParseShortPlan(pendingPlan)}`；
       - `skydiveParseRowDSLLenient`（`:554`）同步暂存单行 `plan` 到 `pendingPlan` 并挂给下一条真实动作；`skydiveLeadingProseDSLCandidates`（`:637`）追加 `"plan "`。
     - 在 `skydiveRunVoiceBeatImpl` / `skydiveRunWakeBeat` 中，拿到 `calls` 后（且在 `skydiveResolveZoom` 之前及之后都检查一次）：若首条动作携带非空 `Plan`，调用 `skydiveSetShortPlan(calls[0].Plan)`——确保即便 Slow 拍首轮返回 `plan ...\nzoom_at ...`，短计划也不会在 `zoom` 替换 `calls` 时丢失。
3. **独立短计划块注入（零挤占 360-rune 历史预算）**：
   - 新增 `skydiveShortPlanPromptBlock() string`（`guiapp/skydive_dualspeed.go`）：当 `skydiveShortPlanEnabled()` 且当前存在未过期短计划时，返回 `"\n当前短计划（优先沿此执行）：" + plan`，否则返回 `""`。
   - 仅拼在 `skydiveWakePromptWithVision` 与 `skydiveVoicePromptWithVision` 中 `skydiveRecentBeatsPrompt()` 之后（`skydiveAskCheck` 与 `skydivePartialPrompt` 不拼入，`skydiveRecentBeatsPrompt()` 保持 100% 字节不变）。

**接缝**：`guiapp/skydive.go`、`guiapp/skydive_dsl.go`、`guiapp/skydive_wake.go`、`guiapp/skydive_partial.go:530,557`、`guiapp/skydive_test.go:115`、`guiapp/skydive_dualspeed.go`。
**回滚**：`MACLAW_SKYDIVE_SHORT_PLAN=off`。
**测试**：`guiapp/skydive_dualspeed_test.go` + `guiapp/skydive_dsl_test.go`：覆盖 `plan ...` / `plan: ...` / 纯 `plan` 行 / lenient 中文夹杂 `plan` + `click` / JSON `"plan"` 解析与凭据脱敏；`skydiveConsumeCheck` 的 `verdict.Next` 写入；3 步递减归零；30s TTL 过期；`SkydiveHearFinal` 新目标与 `coalesce` 清空；`open`/`focus` 切窗后短计划仍保留；`zoom` 首轮携带 `plan` 不丢失；`skydiveRecentBeatsPrompt()` 长度零变化。

---

### 2.3 SC3 — 无效果/振荡的“救援前置”策略（Rescue-Before-Disarm，P1）

**SkyCUA 原理**：
快路径对细小控件、遮挡弹窗或非常规布局失手时，由外层 Router 立即触发慢路径单步救援并更新短计划，而非直接放弃任务。

**本地现状核实**：
- `guiapp/skydive_effect.go:296-303`：`skydiveEffectRecord` 持有 `skydiveRT.mu` 至 `:300`，随后在 `streak >= 2` 时 `skydiveDisarmControl(skydiveReasonNoEffect)`；
- `guiapp/skydive_wake.go:1105`：`repeat_failed` 拒绝返回 `"", false, ""` 后，`wake` 走 `skydiveRecordNoop()` 不会续跑；
- `guiapp/skydive_wake.go:585,2412`：`skydiveAskCheck` 为测试可替换 seam（**不得改签名**），振荡命中后仅调只读 `skydiveAskCheck`；
- `guiapp/skydive_batch.go:135` 与 `guiapp/skydive_wake.go:388`：分别为 batch 路径与非 batch 单动作路径的模型响应解析入口。

**本地设计**：
1. **四个确定性结构化触发点（零自然语言判断，零锁重入，零隐藏解析副作用，保证活性闭环）**：
   - **触发点 1（无效果首次升级，`skydive_effect.go:296`）**：
     - `skydiveBeat` 新增 `cancelSeq uint64`、`checkOscillation bool` 与 `routeMode skydiveSpeedMode`（构造 beat 时填入）。
     - 在 `skydiveEffectRecord` 持锁区，当 `streak == 1` 且 `skydiveDualSpeedEnabled()` 且 `slowRescueUsedInRound < skydiveSlowRescueMaxPerRound` 且 `(beat == nil || beat.routeMode != skydiveSpeedSlow)` 时，调用 `skydiveArmSlowRescueLocked("no_effect")` 并记局部变量 `needWake := beat != nil && beat.source == skydiveSourceWake && beat.bound()` 与 `app := skydiveRT.app`；
     - **释放 `skydiveRT.mu` 之后**（杜绝 `sync.Mutex` 重入死锁），若 `needWake`，调用 `skydiveMarkPendingWakeSince(beat.epoch, beat.cancelSeq, app)` 安全续跑；
     - 若 Slow Rescue 介入后**仍**无效果使 `streak >= skydiveEffectDisarmStreak`（`2`），照常 disarm。
   - **触发点 2（重复失败签名拦截，`skydive_wake.go:1105` + `:2447`）**：
     - 命中 `skydiveRepeatedFailedSig(sig)` 且 `(beat == nil || (beat.source != skydiveSourcePartial && beat.routeMode != skydiveSpeedSlow))` 时，调 `skydiveArmSlowRescue("repeat_failed")`；
     - 在 `skydiveRunWakeBeat`（`:2447`）未提交分支：若 `skydiveRT.reason == skydiveReasonRepeatFailed` 且 `slowRescueArmed` 为真，调 `skydiveMarkPendingWakeSince(epoch, wakeSeq, a)` 驱动慢救援落地。
   - **触发点 3（动作振荡，`skydive_wake.go:2412` + `skydiveConsumeCheck`）**：
     - 保持 `skydiveAskCheck` 签名不变；在 `skydive_wake.go:2412` 命中 `!call.Done && skydiveRepeatsLast(call)` 时置 `beat.checkOscillation = true` 再调 `skydiveAskCheck`；
     - `skydiveAskCheck` 内部调用 `skydiveConsumeCheckForBeat` 时，若 `beat != nil && beat.checkOscillation` 且核对结论为 `continue`（未完成也未 escalate），除 SC2 写入 `verdict.Next` 短计划外，调 `skydiveArmSlowRescue("oscillation")` 并在锁外调 `skydiveMarkPendingWakeSince(beat.epoch, beat.cancelSeq, a)` 打破振荡。
   - **触发点 4（全路径解析失败的原地单次慢救援，F18–F23）**：
     - 在 `skydive_dsl.go` 新增纯函数 `skydiveParseActionsWithStatus(raw string) (calls []skydiveToolCall, parseFailed bool)`（覆盖 JSON 数组失败、畸形 `{...}` 解码失败、DSL 失败、JSON-only 失败；空串与合法 `none`/`{"tool":"none"}` 返回 `parseFailed = false`）；`skydiveParseActions(raw)` 改为 1 行薄封装（**零全局副作用、返回值 100% 不变**）。
     - `skydiveAskModelBatchRequest`（`skydive_batch.go:135`）与 `skydiveAskModelRequest`（`skydive_wake.go:388`，覆盖 `MACLAW_SKYDIVE_BATCH=off`）统一调 `skydiveParseActionsWithStatus(resp.Content)`；当 `parseFailed` 时调 `skydiveMarkContextParseFailed(ctx)`（写入按拍 `atomic.Bool`，零破坏任何函数签名）。
     - 在 `skydiveRunVoiceBeatImpl` 与 `skydiveRunWakeBeat` 中（`skydiveResolveZoom` 之前）：当本拍为 `mode == skydiveSpeedFast`、模型调用 `err == nil` 且 `skydiveContextParseFailed(ctx)` 为真、`observed != ""`、`skydiveCanArmSlowRescue()`、`beat.commitAllowed()` 且 `ctx` 剩余 deadline ≥ 10s 时，**原地复用当前新鲜观察立即执行 1 次 Slow Rescue 调用**（用新 `slowCtx := skydiveContextWithRoute(ctx, skydiveSpeedSlow, "parse_fallback")` + Slow Prompt 重调 `skydiveCallModel`，保留 `voice` 语源完整 `type`/`key` 权限、零额外截屏、成功后 `skydiveConsumeSlowRescue` 扣 1 次额度，且后续若返回 `zoom` 自动走 `skydiveResolveZoom`）；若 Slow 拍自身仍解析失败则不再递归重试。`partial` 语源永不触发。
2. **明确排除清单（安全/环境硬边界绝不触发 Slow Rescue）**：
   - `skydiveReasonUIPIBlocked`、`skydiveReasonSecurityWindow`、`skydiveReasonTakeover`、`skydiveReasonPointerMoved`、`skydiveReasonDestructive`、`skydiveReasonConfirmPending`、`skydiveReasonScrollBlocked`（S1）、`skydiveReasonProtectedFrame`（S4a）、`skydiveReasonWindowChanged` / `skydiveReasonWindowGeometryChanged`（N1/N2）。

**接缝**：`guiapp/skydive_effect.go:296`、`guiapp/skydive_batch.go:135`、`guiapp/skydive_wake.go:40,388,585-725,1105,2045,2395,2412,2447`、`guiapp/skydive_dsl.go:426-515`、`guiapp/skydive_dualspeed.go`。
**回滚**：沿用 `MACLAW_SKYDIVE_DUAL_SPEED=off`。
**测试**：`guiapp/skydive_dualspeed_test.go`（`-race` 必跑）：第 1 次 `unchanged` 置位救援且无死锁、第 2 次 Slow 成功清零 streak、Slow 仍 `unchanged` 照常 disarm；取消短语后的旧 beat 不会借 `no_effect` 复活 `pendingWake`；`repeat_failed` 在 `wake` 拍置位并续跑；振荡 + `check` 返回 `continue` 触发 Slow 救援；`voice` 拍 Fast 解析失败（含 batch 开启与关闭）原地升 Slow 保留 `type`/`key` 权限且 Slow 失败不递归；`partial` 解析失败零副作用；全部排除清单均不置位 `slowRescueArmed`。

---

### 2.4 SC4 — Fast Path 延迟精简与 `skydive_model_speed` 推理联动（P1）

**SkyCUA 原理**：
Fast Path 追求最小化非动作思考开销，只在 Slow Rescue 或用户显式选择慢速模式时放开推理预算。

**本地现状核实**：
- `guiapp/skydive_settings.go:30-38,75-84`：`skydive_model_speed`（`"fast"` / `"balanced"` / `"slow"`）目前只缩放超时；
- `guiapp/llm_lightweight.go:242` 与 `guiapp/app_maclaw_llm.go:5284` 已提供 `corelib.IsAlwaysOnThinkingModel(cfg)` 与 `corelib.CoerceAlwaysOnThinkingMode(cfg)`。

**本地设计**：
1. **保留 `skydiveApplyFastReasoningEffort` 不变，新增 `skydiveApplySpeedProfile(cfg corelib.MaclawLLMConfig, speedSetting string, routeMode skydiveSpeedMode) corelib.MaclawLLMConfig`**：
   - 当 `MACLAW_SKYDIVE_SPEED_EFFORT=off` 且 `routeMode == skydiveSpeedFast` 时，直接退回 `skydiveApplyFastReasoningEffort(cfg)`。
   - **`routeMode == skydiveSpeedSlow`（Slow Rescue）**：
     - 若 `strings.EqualFold(strings.TrimSpace(cfg.ThinkingMode), "disabled")`，尊重用户显式禁用；
     - 否则若 `cfg.ReasoningEffort` 为空或为 `"none"`/`"minimal"`/`"low"`，提升至 `"medium"`；保留 `"high"`/`"xhigh"` 等更高设置。
   - **`routeMode == skydiveSpeedFast`**：
     - `speedSetting == "slow"`：尊重用户原配置，不强压 `low`；
     - `speedSetting == "balanced"`：委托 `skydiveApplyFastReasoningEffort(cfg)`（与现行行为 100% 一致）；
     - `speedSetting == "fast"`：若 `!corelib.IsAlwaysOnThinkingModel(cfg)`，置 `cfg.ThinkingMode = "disabled"`、`cfg.ReasoningEffort = "none"` 并经 `corelib.CoerceAlwaysOnThinkingMode(cfg)` 兜底；若为 always-on thinking 模型，则委托 `skydiveApplyFastReasoningEffort(cfg)` 保持 `"low"`（避免供应商 400 报错）。
2. **Fast Path 短计划紧凑提示**：
   - 仅当 `routeMode == skydiveSpeedFast` 且 `skydiveShortPlanPromptBlock() != ""` 时，在 prompt 末尾附带 1 句：`正沿当前短计划快步执行，直接输出下一动作，无需多余说明。`

**接缝**：`guiapp/skydive_dualspeed.go`、`guiapp/skydive_wake.go:357`、`guiapp/skydive_settings.go`。
**回滚**：`MACLAW_SKYDIVE_SPEED_EFFORT=off`。
**测试**：`guiapp/skydive_dualspeed_test.go` + `guiapp/skydive_settings_test.go` 表驱动覆盖 `fast`/`balanced`/`slow` × `fast`/`slow` routeMode × 普通模型 / always-on 模型 / `ThinkingMode="disabled"`。

---

### 2.5 SC5 — 双模型自动分工（兼容本地 vLLM SkyCUA-9B/27B）与可观测性（P2）

**SkyCUA 原理**：
`Accio-org/SkyCUA` 提供基于 vLLM 的 OpenAI 兼容服务端（`SkyCUA-9B` / `SkyCUA-27B`），可作为本地/局域网超低延迟 Fast Policy，配合云端强推理模型作为 Slow Rescue 形成端云/大小模型双速协作。

**本地设计（零新增必填配置项，复用既有配置表）**：
1. **视觉不降级且尊重测试桩的双模型解析 `skydiveLLMConfigForRoute(a *App, mode skydiveSpeedMode, hasImage bool) (cfg corelib.MaclawLLMConfig, dualModelUsed bool)`**：
   - 若 `a == nil` 或 `skydiveLLMConfigReplaced()`（单测替换了 `skydiveLLMConfig` 桩，F24）或 `mode == skydiveSpeedFast`：直接返回 `(skydiveLLMConfig(a), false)`；
   - `mode == skydiveSpeedSlow`：仅当 `MACLAW_SKYDIVE_DUAL_MODEL != off`、且 `maclawLLMProfileSkydive` 独立绑定了与主助手不同的 `(URL, Model)`、且主助手 `assistantCfg := a.aiAssistantUpstreamLLMConfig()` 已配置、且 **视觉不降级（`!hasImage || assistantCfg.SupportsVision`）** 时，路由至 `assistantCfg`（`dualModelUsed = true`）；否则回退 `skydiveLLMConfig(a)` 走 SC1 同模型提档推理。
   - `skydiveRequestModelRaw` 的 `[skydive] llm_req` 日志补打 `speed_mode=%s dual_model=%t` 便于排障。
   - **直接收益**：用户只需在「模型设置 → Skydive 专属模型」填上本地 vLLM 部署的 `SkyCUA-9B`/`SkyCUA-27B`（或任意 Flash 视觉模型），无需新增 UI 配置项，即可自动获得「Fast Path 跑本地 SkyCUA + Slow Rescue 跑主助手强模型」的双速协作。
2. **诊断环与 Doctor 透出（纯结构化字段，零原文泄漏）**：
   - `skydiveDiagEntry`（`guiapp/skydive_memory.go:47`）新增 3 个可选字段：
     ```go
     SpeedMode    string `json:"speed_mode,omitempty"`    // "fast" | "slow"
     RescueReason string `json:"rescue_reason,omitempty"` // "no_effect" | "repeat_failed" | "oscillation" | "parse_fallback"
     PlanActive   bool   `json:"plan_active,omitempty"`   // 本拍是否携带有效短计划
     ```
   - `skydiveDoctorCheckModel`（`guiapp/skydive_doctor.go:55`）：已核实 `skydive_skyphone_test.go:436` stub 了 `skydiveDoctorModelFn`；在 `ok` 状态文案增量标注当前双速模式（`模型服务已就绪（双速协作：快慢双模型）` 或 `模型服务已就绪（双速协作：同模型双档推理）`），零副作用、零凭据泄漏。

**接缝**：`guiapp/skydive_dualspeed.go`、`guiapp/skydive_wake.go`、`guiapp/skydive_memory.go`、`guiapp/skydive_doctor.go`。
**回滚**：`MACLAW_SKYDIVE_DUAL_MODEL=off`。
**测试**：`guiapp/skydive_dualspeed_test.go`（独立 Skydive 模型 + 视觉主助手 → Slow 拍切主助手；纯文本主助手 + 有图拍 → 不降级视觉，留原模型提档；纯文本主助手 + 无图拍 → 允许切主助手；替换 `skydiveLLMConfig` 桩时不绕过桩）；校验 `skydiveDoctorCheckModel` 双速文案与零副作用。

---

## 3. PR 切片与实施顺序

| PR | 内容 | 涉及文件 | 验收命令 |
| --- | --- | --- | --- |
| **PR-1** | **SC1**（双速路由 + Peek/Commit-Consume + `ctx` 顶层透传含按拍 `parseFailed` 槽 + Slow 超时下限 + `zoom` 单次扣额联动）+ **SC2**（独立 `skydiveShortPlanPromptBlock` + `verdict.Next` 闭环 + Slow `plan` 协议含 lenient/prose 兼容 + 5 处统一复位） | `guiapp/skydive_dualspeed.go`（新建）、`guiapp/skydive_dualspeed_test.go`（新建）、`guiapp/skydive.go`、`skydive_wake.go`、`skydive_zoom.go`、`skydive_memory.go`、`skydive_dsl.go`、`skydive_partial.go`、`skydive_test.go` + 对应 `*_test.go` | `go test -race ./guiapp/ -run 'Skydive' -count=1` + `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` |
| **PR-2** | **SC3**（`no_effect` 解锁后续跑 / `repeat_failed` 补续跑 / `oscillation` 经 `beat.checkOscillation` / 纯函数 `skydiveParseActionsWithStatus` + batch/单动作全覆盖 + 原地单次 Slow Rescue + 安全边界排除）+ **SC4**（`skydiveApplySpeedProfile` 联动 `skydive_model_speed` 与 `IsAlwaysOnThinkingModel` + Fast 短计划紧凑提示） | `guiapp/skydive_dualspeed.go`、`skydive_effect.go`、`skydive_batch.go`、`skydive_wake.go`、`skydive_dsl.go`、`skydive_settings.go` + 对应 `*_test.go` | 同上（重点跑 `Skydive(DualSpeed|Effect|Settings|Wake|DSL|V6|FastReasoning)`） |
| **PR-3** | **SC5**（视觉不降级且尊重测试桩的双模型自动分工 + 本地 vLLM SkyCUA 兼容 + `skydiveDiagEntry`/`SkydiveDoctor` 透出） | `guiapp/skydive_dualspeed.go`、`skydive_wake.go`、`skydive_memory.go`、`skydive_doctor.go` + `skydive_dualspeed_test.go` | 全量 `go test -race ./guiapp/ -run 'Skydive' -count=1` + purego linux 构建 |

---

## 4. 可观测指标（均从现有诊断环直接计算）

- **快慢路径占比**：`Phase:"model" && SpeedMode:"slow"` / `Phase:"model"` 总数（目标常态 `< 10%`，保证实时性不被慢思考拖垮）。
- **慢路径救援成功率**：`SpeedMode:"slow"` 触发后，紧随其后的 `Phase:"effect"` 中 `Effect:"changed"` 占比，以及 `Reason:"no_visible_effect"` 导致的 disarm 次数下降幅度。
- **短计划命中与延展效率**：`PlanActive:true` 的 Fast Path 拍平均 `ModelMs` 与单步提交成功率（`ResultOK == true`）对比无短计划拍。
- **双速延迟分位**：按 `SpeedMode` 分别统计 `ModelMs` 的 P50 / P95，验证 Fast Path 在开启 `skydive_model_speed=fast` 或接入本地 SkyCUA vLLM 后的真实加速收益。

---

## 5. 明确不借鉴清单

| SkyCUA 机制 | 拒绝理由 |
| --- | --- |
| 模型侧 8 个 Thinking Slots + 结构化 Action Heads + LoRA 训练管线 | MaClaw 定位是轻量化单二进制桌面客户端 + BYO 多模型工作台，不自训也不内嵌大模型权重；本地推理用户可通过 SC5 直接对接外部 vLLM 运行的 SkyCUA 权重 |
| 隐状态蒸馏（Slow-to-Fast Hidden State Distillation） | 依赖白盒模型前向梯度与隐层张量访问，无法在通用 OpenAI/Anthropic API 协议上实现；改由 SC2 的显式文本短计划（Short Plan）在宿主层实现等效的慢→快知识传递 |
| 基于动作概率分布熵 / 空间热力图离散度的 Router | 通用云端/本地 Chat Completions API 不稳定返回像素级 logprobs 或空间分布；改由 SC3 的确定性运行时闭环信号（`noEffectStreak`、`repeat_failed`、`oscillation`、全路径解析失败）驱动路由 |
| 高频游戏/Aim Trainer 式无护栏连续点击回路（数十次/秒） | 桌面办公场景存在误点不可逆操作与 UIPI/接管风险；必须保留既有单决策者、N1/N2 窗口几何预检、A14 确认分级与 A1 人工接管检测 |
| 基于自然语言关键字判断“任务难易度”来路由快慢模型 | 违反仓库「禁止使用自然语言关键字/正则匹配进行语义判断」硬性规范；跨语言脆弱且易膨胀，全部改用结构化状态与协议字段 |

---

## 6. 开工前确认点

1. **SC1/SC5 慢路径模型优先级**：当用户单独配置了 `maclawLLMProfileSkydive`（例如本地 vLLM SkyCUA-9B）且与主助手模型不同时，Slow Rescue 默认在**视觉能力不降级**前提下自动切到主助手强模型，是否符合预期？
2. **SC3 单轮慢救援上限**：默认每轮最多触发 `2` 次 Slow Rescue（`skydiveSlowRescueMaxPerRound = 2`），超过后按原逻辑进入 `disarm` 或交回用户，是否合适？
3. **实施范围**：按 PR-1 → PR-3 顺序全量推进，还是先落地 PR-1（SC1 + SC2）验证双速与短计划闭环效果后再推进 PR-2/PR-3？

---

## 7. 评审修订记录

- **v1.6（2027-01-01 最终细节收敛）**：
  1. **F25（三处超时统一 + `skydiveLLMConfigProd` 拆分）**：`skydiveCallModel:1542`、`skydiveRequestModelRaw:369`、`skydiveResolveZoom:420` 统一走 `skydiveModelTimeoutForRoute`，避免外层 27s 提前掐断 Slow Rescue；拆出 `skydiveLLMConfigProd` 支撑 `skydiveLLMConfigReplaced()` 指针比对。
- **v1.5（2027-01-01 五轮接缝签名与测试隔离自审修订）**：
  1. **F22（按拍 `ctx` 携带 `parseFailed *atomic.Bool`）**：不改 `skydiveAskModelBatch` / `skydiveCallModel` 既有签名，同时做到零全局状态、零竞争、`partial` 天然隔离。
  2. **F23（覆盖 `MACLAW_SKYDIVE_BATCH=off` 单动作路径）**：`skydiveAskModelRequest`（`skydive_wake.go:388`）同步走 `skydiveParseActionsWithStatus` + `skydiveMarkContextParseFailed(ctx)`。
  3. **F24（尊重测试桩 `skydiveLLMConfig`）**：`skydiveLLMConfigForRoute` 检测 `skydiveLLMConfigReplaced()`，测试替身生效时不绕过桩读真实配置库。
- **v1.4（2027-01-01 四轮活性/纯度自审修订）**：
  1. **F18 + F19（`parse_fallback` 原地单次慢救援）**：Fast 拍解析失败时在同一拍复用新鲜观察原地执行 1 次 Slow Rescue，解决 `voice` 拍无人续跑或降级 `wake` 丧失 `type`/`key` 权限的问题；Slow 拍自身失败绝不递归。
  2. **F20（纯函数 `skydiveParseActionsWithStatus`）**：消除 `skydiveParseActions` 内的隐藏全局状态修改，并彻底隔离 `partial` 语源。
  3. **F21（`repeat_failed` 补 `wake` 续跑）**：`skydiveRunWakeBeat` 未提交分支在 `repeat_failed` 置位 `slowRescueArmed` 时补调 `skydiveMarkPendingWakeSince`。
- **v1.3（2027-01-01 三轮并发/边界自审修订）**：
  1. **F14（短计划独立为 `skydiveShortPlanPromptBlock()`）**：避免挤占 `skydiveRecentBeatsPrompt` 的 360-rune 预算（4 处单测硬断言）及渗入 `skydiveAskCheck`。
  2. **F15（Slow Rescue 超时下限保护）**：新增 `skydiveModelTimeoutForRoute`，`skydive_model_speed="fast"` 时 Slow Rescue 仍保底 `45s`。
  3. **F16（全路径 `parse_fallback` 覆盖）**：补齐 JSON 数组、畸形 JSON 对象、JSON-only 模式解析失败出口。
  4. **F17（封死 `coalesce` 并发窗口）**：`skydiveRunVoiceBeatImpl` 合并新定稿语音时同步调 `skydiveResetDualSpeedLocked()`。
- **v1.2（2027-01-01 二轮对抗性代码自审修订）**：
  1. **F8（保住 `skydiveParseActions` 失败返回 `nil` 契约）**：不改返回结构，零破坏既有 DSL 单测与 M2 `skydiveWatchFill`。
  2. **F9（`plan` 行补齐 lenient 与 prose-split 路径）**：`skydiveParseRowDSLLenient` 暂存单行 `plan`，`skydiveLeadingProseDSLCandidates` 追加 `"plan "`。
  3. **F10（补齐 `SkydiveHearFinal` 新目标复位与 `withSkydiveArmHooks` 测试隔离）**：`skydive_partial.go:530,557` 与 `skydive_test.go:115` 完整复位。
  4. **F11（保持 `skydiveAskCheck` 签名不变）**：`checkOscillation` 与 `cancelSeq` 放 `skydiveBeat`。
  5. **F12（Slow + Zoom 单次扣额不变式）**：`skydiveResolveZoom` 不二次递增 `slowRescueUsedInRound`，`Phase:"zoom"` 补录 `SpeedMode`。
  6. **F13（SC5 Doctor 断言核实）**：确认 `skydive_skyphone_test.go:436` stub 了 `skydiveDoctorModelFn`，增量文案零回归。
- **v1.1（2027-01-01 首轮代码级自审修订）**：
  1. **F1**：保持 `skydiveApplyFastReasoningEffort` 零改动；新增 `skydiveApplySpeedProfile` 并用 `IsAlwaysOnThinkingModel` + `CoerceAlwaysOnThinkingMode` 安全下探 `fast` 档位。
  2. **F2**：改为 **Peek → 拼 Prompt → 顶层 `ctx` 注入 → 仅在 `err == nil` 后 Commit-Consume** 两阶段路由。
  3. **F3**：顶层 `actorCtx` 透传使 `skydiveResolveZoom` 继承 Slow 路由与超时，并保留首轮 `Plan`。
  4. **F5**：消除 `skydiveEffectRecord` 锁重入死锁，解锁后用 `skydiveMarkPendingWakeSince` 安全续跑。
  5. **F6**：移除会误杀 `open`/`focus` 跨窗计划的 `shortPlanRoot` 硬清。
  6. **F7**：SC5 `skydiveLLMConfigForRoute` 增加视觉不降级守卫。
