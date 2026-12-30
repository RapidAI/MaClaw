# 模型服务不可达故障分析与改进方案

> 日期：2026-12-30
> 来源诊断包：`https://hubs.mypapers.top/api/v1/problem-reports/d/da17578bd93d5228567ace96fe200fa866c7fec167458a6f583fe73505009b9d/diagnostics.zip`
> 涉及模块：`corelib/llm`、`corelib/agent`、`guiapp`（工作流编排 / 故障报告 / 诊断日志）

---

## 1. 背景与现场核查

### 1.1 故障现象

- 故障报告 `bugreports.txt`：`模型服务不可达错误`。
- 截图 `screen_shot.png` 展示的是任务「封装跨平台SDK并端到端测试」的历史步骤记录：
  - `步骤 1: 盘点 SDK 结构与跨平台风险`
  - `已跳过 盘点 SDK 结构与跨平台风险: 模型服务暂时不可达，重试后仍失败，本步骤已暂停。发送「继续」可从本步骤恢复执行。`
- 当前模型端点：`https://codegen.qianxin-inc.cn/api/v1/chat/completions`（`vendor/deepseek-v4-flash`）。

### 1.2 日志核查与证据边界

- 诊断包中的 `logs/maclaw.log` 从 `2026/12/30 09:55:25` 开始，启动时触发 `daily_diagnostics_reset=1`，前一天日志已被清空。
- `2026/12/30 10:18:04` 用户恢复执行时：
  - `T1`（盘点 SDK 结构与跨平台风险）已勾选完成；
  - `T2`（统一跨平台构建与导出配置）于 `10:30:48` 完成；
  - `T3`（修复平台相关源码）在 `10:40:04` 仍持续返回 `status=200`。
- **证据缺口**：诊断包中没有 T1 当时触发「模型服务暂时不可达」的原始 HTTP/网络报错行。
- 当天日志仅能观察到：
  - LLM 侧报错均为 `context canceled`（Skydive 抢占/取消、`localrelay` 取消），非模型服务不可达；
  - 后台连接 `hub.maclaw.top` / `107.172.86.131:443` 多次出现 `wsarecv` 连接超时与 `TLS handshake timeout`，表明本机当时公网链路存在抖动（需注意与内网模型端点 `codegen.qianxin-inc.cn` 区分）。

---

## 2. 原理分析：是否可以通过延时重试解决

### 2.1 结论

**不能一概而论；在当前代码已有重试预算的前提下，继续盲目增加延时重试通常不能解决问题。**

### 2.2 当前已有的重试机制

| 层级 | 位置 | 策略 |
| --- | --- | --- |
| 主循环 `llmContinuationBudget` | `corelib/agent/loop.go:950-977`、`corelib/agent/llm_helper.go:74-179` | 快速指数退避 `maxLLMRetries = 5` 次（生产延时固定为 **`2s, 4s, 8s, 16s, 32s`**，合计 `62s`）+ 平缓续试 `maxTransientContinuations = 40` 次，每次 `maxLLMRetryBackoff = 32s`（仅 sleep 合计 `1280s ≈ 21.3min`，不含请求本身超时）；等待期间调用 `ParkLLMRetry` 释放前景调度槽 |
| 周期额度限流 | `corelib/agent/llm_helper.go:74-80` | 最多等待 `maxPeriodLimitWaits = 8` 次（最长 `6h`），遵循 Hub 返回的等待窗口 |
| DNS 不可解析止损 | `corelib/agent/llm_helper.go:90-93` | `unresolvableEndpointWindow = 90s`，避免等待无法自愈的 DNS 错误 |
| 403 永久/瞬时区分（底层） | `corelib/llm/forbidden_retry.go:10-63` | `IsPermanentForbiddenError` 已区分永久拒绝（`content_policy`、区域限制、`no active model service entitlement`、`permission_error`）与 Hub HA 鉴权同步抖动造成的瞬时 `403` |
| 轻量子调用分类重试 | `corelib/llm/error_policy.go:134-161` | `rate_limit`/`server_busy` 最多 3 次（1s/4s）；`network`/`stream_idle`/`stream_timeout` 最多 2 次（1s）；`auth`/`quota`/`permission`/`cancelled` 不重试 |
| SubAgent 编排层 Fallback | `guiapp/coding_subagent_orchestrator.go:84-119,188-227` | 失败且 `subAgentResultHasNoSideEffects(result)` 为真、`!codingTaskIsReadOnlyKind(task)` 时，通过 `codingSubAgentFallbackConfig` 切到另一角色槽重试 1 次（**已内置 `codingConfigSameModel` 防同模型空转**） |

> 注：以上 `5 + 40 × 32s` 仅指退避等待时间；若每次请求叠加客户端超时（如 `llmRouteTimeout` 默认 `≥ 240s`），单次故障回合的墙钟总跨度可达数十分钟。

### 2.3 按故障类型判断延时重试的有效性

| 故障类型 | 延时重试是否有效 | 说明 |
| --- | --- | --- |
| `429` 限流 / `502`/`503`/`504` 短时抖动 / 短暂 `EOF`、重置 | 有效 | 属于瞬时毛刺；**现有 `2/4/8/16/32s + 40 × 32s` 预算已基本覆盖** |
| 带 `Retry-After` 的额度窗口 | 有效（精准等待） | 应遵循服务端返回的恢复时间，而非盲目固定退避 |
| 内网/VPN/代理中断、DNS 解析失败 | 无效 | 等待不会修复路由或 DNS；应快速止损并给出网络排查提示 |
| `403` 永久拒绝（内容审核、区域限制、`no active model service entitlement`） | 无效 | 确定性拒绝，继续等待只会拖延暴露原因（底层 `IsPermanentForbiddenError` 已明确标为不可重试） |
| 请求体过大 / 网关固定超时 | 无效 | 相同 prompt 重发仍会以同样耗时超时或断开，需缩减上下文或拆小步骤 |
| 服务端长时宕机 | 不划算 | 超过几十分钟仍未恢复，客户端死等不如清晰暂停并引导切换模型 |

---

## 3. 代码现状问题清单

1. **错误原因被固定文案覆盖，根因完全丢失**
   - `guiapp/workflow_v2_integration.go:3820-3829`（`codingWorkbenchStepOutcome`，调用点在 `guiapp/workflow_v2_integration.go:4885`）在 `isSubAgentTransientProviderError(v1Result.Error)` 为真时，直接用固定提示覆盖了 `resultErr` 和 `stepSummary`，用户与排查者都看不到原始 HTTP 状态码、错误码、超时类型或端点。
2. **错误分类与底层策略矛盾，且编排层重复维护文本匹配**
   - `guiapp/coding_subagent_orchestrator.go:732-779`（`isSubAgentTransientProviderError`）在编排层单独维护了一套字符串匹配规则，把 `429`、`5xx`、网络超时与 `llm_model_forbidden` / `no active model service entitlement`（403 权益/权限）混入同一类别。
   - **关键矛盾**：底层 `corelib/llm/forbidden_retry.go:31-32` 已明确将 `no active model service entitlement` 列为 `permanentForbiddenMarkers`（退避无法修复的永久 403），但编排层 `isSubAgentTransientProviderError` 仍把它当成“暂时不可达”重试并输出错误引导文案。
   - 同时也不符合仓库“结构化信号优先，避免自然语言/文本关键字匹配”的规范。
3. **跨天启动直接清空前日诊断日志**
   - `guiapp/bugreport_gui.go:140-168`（`resetDiagnosticsForDailyOpen`）每天首次启动会调用 `clearBugReportDiagnostics()`（实现位于 `guiapp/app.go:13618`）。用户隔天回头就历史截图报障时，现场日志已丢失。
   - 需注意：`clearBugReportDiagnostics()` 同时被 `SetBugReportEnabled(true)`（开启新故障报告会话）和 `resetDiagnosticsForDailyOpen()` 共用，且在 Windows 上做了 `closeLogSinksLocked` → 清理 → `rebindDiagnosticLogSinksLocked` 与 `isSymlinkPath` 防护。
4. **只读任务被排除在 fallback 容灾之外**
   - `guiapp/coding_subagent_orchestrator.go:188-190` 的 fallback 条件包含 `!codingTaskIsReadOnlyKind(task)`（`coding_workbench_plan.go:3483-3489` 中定义为 `TaskKindExplore || TaskKindReview`）。
   - 像 T1「盘点 SDK 结构与跨平台风险」这类只读分析任务本身没有工作区写入副作用，却无法在主模型故障时切到备选角色槽重试 1 次（且 `codingSubAgentFallbackConfig` 已经内置了同模型检查与 `coding`/`review` 双向切换）。
5. **历史跳过卡片缺少时间戳与最新状态联动**
   - 截图中上方历史卡片仍停留在「步骤 1 已跳过……发送『继续』可从本步骤恢复执行」，而底部进度条已是 `步骤 1/5 · T3 进行中`，容易误导用户以为任务仍卡在 T1。

---

## 4. 改进方案

### P0-1：透传并展示结构化脱敏故障摘要

- **目标**：让「重试后仍失败」既对用户友好，又不丢排查根因。
- **改动方向**：
  - 在 `CodingSubAgentResult`（`guiapp/coding_subagent.go:332`）中**复用**已有字段 `RouteModel`、`RouteSource`、`RouteTask`、`RouteReason`，并补充最小化的结构化脱敏错误字段（不包含 API Key、请求体、敏感 header）：
    - `ErrorClass`（`llm.LLMErrorClass`）
    - `HTTPStatus`（如 `0`、`403`、`429`、`502`、`504`）
    - `ErrorCode`（协议固定错误码，如 `llm_model_forbidden`、`llm_endpoint_user_rate_limited`）
    - `EndpointHost`
    - `RetryAttempts`、`ElapsedMs`
    - `FallbackAttempted`、`FallbackErrorClass`
  - `codingWorkbenchStepOutcome`（`guiapp/workflow_v2_integration.go:3820`）生成文案时，不再丢弃上述信息，而是在用户提示后追加简短原因摘要（或在 UI 折叠详情中展示），例如：
    - `模型服务暂时不可达，已重试 5 次（耗时 Xs）后仍失败（HTTP 504 / endpoint=codegen.qianxin-inc.cn / model=vendor/deepseek-v4-flash）。`
- **持久化约束**：
  - 如需随任务/步骤落盘，必须使用 **SQLite 强类型关系列**（按字段读写/索引），**禁止**新增 `.json` / `.jsonl` 文件或整对象 `*_json` Blob 列。

### P0-2：统一复用 `corelib/llm` 结构化错误分类，消除 403 矛盾

- **目标**：消除编排层散落的文本匹配词表与底层 `forbidden_retry.go` 的判定矛盾，区分瞬时故障与确定性拒绝。
- **改动方向**：
  - 优先读取上游返回的 `llm.LLMErrorClass`、`*llm.HTTPStatusError` 状态码与 `llm.IsPermanentForbiddenError(err)`；仅在历史兼容或缺少结构化字段时回退到 `corelib/llm.ClassifyLLMErrorText`。
  - **移除矛盾规则**：删除 `isSubAgentTransientProviderError` 中与 `corelib/llm/forbidden_retry.go` 冲突的 `no active model service entitlement` 永久权益拒绝匹配，使其不再走“暂时不可达”分支。
  - 按 `LLMErrorClass` 分流提示文案与重试策略：
    - `rate_limit` / `server_busy`：提示「限流或服务繁忙」；若存在 `Retry-After`，展示预计恢复时间。
    - `network`（DNS / 连接失败 / TLS 超时）：提示「网络连接/代理/VPN 异常」，DNS 维持 `unresolvableEndpointWindow = 90s` 快速止损。
    - `permission` / `quota` / `auth`：从「模型服务暂时不可达」中拆出，提示检查模型授权、额度或密钥；仅对 `IsPermanentForbiddenError == false` 的 Hub HA 瞬时 403 保留有界重试。
    - `stream_idle` / `stream_timeout`：提示「模型响应超时」，建议缩减上下文或拆小步骤。
- **规范对齐**：
  - 不新增面向自然语言短语的正则或词表匹配，仅匹配结构化状态枚举、HTTP 状态码与协议固定错误码。

### P1-1：诊断日志保留策略优化（避免隔天无现场，不破坏现有开关契约）

- **目标**：在控制磁盘占用的前提下，确保用户隔天提交历史故障报告时仍能追溯根因。
- **改动方向**：
  - 将 `resetDiagnosticsForDailyOpen`（`guiapp/bugreport_gui.go:140`）与 `SetBugReportEnabled(true)` 的清理语义解耦：
    - `SetBugReportEnabled(true)` 保持既有“开启新故障报告会话时清空旧日志”行为不变（避免影响 `TestSetBugReportEnabled*` 与 `TestMaybeClearDiagnosticsForNewDay*` 契约）；
    - `resetDiagnosticsForDailyOpen` 改为**滚动归档**（至少保留前 1 日 `logs` / `trajectories` 归档，或按总体积上限淘汰），并沿用 `clearBugReportDiagnostics` 现有的 Windows 句柄先关后开（`closeLogSinksLocked` / `rebindDiagnosticLogSinksLocked`）与 `isSymlinkPath` 安全校验。
  - 同时依托 P0-1 的 SQLite 步骤级故障记录，即便日志滚动淘汰，步骤自身仍保留当时的结构化错误摘要与时间戳。

### P1-2：评估并放开只读任务的备选槽 fallback

- **目标**：让无副作用的只读分析/盘点任务（如 T1）也能享受单次模型容灾。
- **改动方向**：
  - 复核 `guiapp/coding_subagent_orchestrator.go:188-190` 排除 `codingTaskIsReadOnlyKind(task)` 的历史原因。
  - `codingSubAgentFallbackConfig`（`guiapp/coding_subagent_orchestrator.go:84-109`）**已经**实现了 `coding` ↔ `review` 双向切换与 `codingConfigSameModel` 防空转校验；若复核无阻断性约束，直接移除 `!codingTaskIsReadOnlyKind(task)` 限制即可，同时根据任务当前角色传入正确的 `fromRole`（而非硬编码 `codingModelRoleCoding`）。

### P2-1：历史步骤跳过卡片增加时间戳与恢复状态联动

- **目标**：消除“上方卡片显示已跳过、底部进度条已跑后续步骤”的视觉歧义。
- **改动方向**：
  - 在步骤暂停/跳过/失败卡片上展示发生时间（如 `12/29 18:24`）；
  - 当该步骤在后续执行中已转为 `running` / `passed` 时，在原历史卡片上标记「已于后续恢复执行 / 已完成」并弱化提示语「发送『继续』可从本步骤恢复执行」。

### P2-2：重试预算保持克制，按类别补齐自适应止损

- **目标**：避免在确定不会自愈的故障上长时间挂起。
- **改动方向**：
  - **保持**现有 `maxLLMRetries = 5`（`2/4/8/16/32s`）、`maxTransientContinuations = 40`、`maxLLMRetryBackoff = 32s` 不再上调；
  - 参考 `unresolvableEndpointWindow = 90s`，对连续相同且无进展的故障（如确定性 `403`、持续相同 TLS 握手拒绝或连接拒绝）设置更短的墙钟止损窗口，提前交回控制权并给出可执行排查建议（检查 VPN/代理、切换模型、检查授权）。

---

## 5. 建议实施顺序与验证方案

### 5.1 实施顺序

1. **第一阶段（P0）**：在 `CodingSubAgentResult` 补充脱敏结构化错误字段（复用 `RouteModel`）→ 复用 `LLMErrorClass` 与 `IsPermanentForbiddenError` 并移除编排层矛盾规则 → 更新 `codingWorkbenchStepOutcome` 保留根因摘要。
2. **第二阶段（P1）**：解耦 `resetDiagnosticsForDailyOpen` 滚动归档（保持 `SetBugReportEnabled` 契约与 Windows/symlink 防护）→ 复核并放开只读任务 fallback（修正 `fromRole`）。
3. **第三阶段（P2）**：前端历史跳过卡片时间戳与状态联动 + 连续确定性错误自适应止损。

### 5.2 验证与测试点

- **单元测试**：
  - `guiapp/coding_exec_retry_test.go`（`TestCodingWorkbenchStepOutcome`）：
    - **兼容约束**：现有断言要求瞬时失败分支保持 `stepSummary == resultErr`、`stepStatus == codingStepSkipped` 且文案保留 `"继续"`（以保证 `codingPlanStepNeedsResume` 为真）；
    - 新增用例覆盖 `429`、`504`、`403 llm_model_forbidden`、`403 no active model service entitlement`、`DNS`、`TLS handshake timeout`，验证输出不同提示且保留脱敏状态码/原因，不吞根因；
  - `guiapp/coding_subagent_orchestrator_test.go`：验证只读任务在主槽失败且备选槽不同 endpoint/model 时能触发 1 次 fallback，同 endpoint/model 时不空转；验证 `no active model service entitlement` 不再被误判为瞬时故障；
  - `corelib/agent/llm_helper_test.go`：验证确定性错误在短止损窗口内退出，不消耗完整 40 次平缓续试；
  - `guiapp/app_config_test.go` / `bugreport_gui` 相关测试：验证 `SetBugReportEnabled*` / `MaybeClearDiagnosticsForNewDay*` 原有契约不变，且跨天重置保留前 1 日归档并受总容量上限约束。
- **规范检查**：
  - 确认未新增 `.json` / `.jsonl` 持久化文件或 SQLite 整对象 JSON 列；
  - 确认未在业务分支中新增自然语言关键字/正则匹配。
- **手工回归**：
  - 模拟主模型端点返回 `503`、`429 (Retry-After)`、`403`（瞬时 HA 拒绝 vs 永久 `entitlement` 拒绝）、不可解析域名，确认 UI 文案准确、耗时符合止损预期、导出诊断包能看到完整时间线与原因。
