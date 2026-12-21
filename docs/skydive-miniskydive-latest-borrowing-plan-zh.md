# Skydive 改进计划（对照 MiniSkydive 最新代码 v0.2）

> 日期：2026-12-21。基线：本仓库 HEAD `06b33ee3`（含 AnyDive A1–A14 落地 `3b82e0f3`、A3 早识别/A4 问句/A6 本地命令 `2fdc41cb`）；对照仓库 [MiG-NJU/MiniSkydive](https://github.com/MiG-NJU/MiniSkydive) main 分支 HEAD `19013b5`（v0.2.0 合并后）。旧评审 `docs/skydive-review-improvement-plan-zh.md` 的对照基线是 `68d34bb90ac0`——本文只覆盖该快照之后新增/改动的内容（52 个文件、+7619/-417），不重开旧文档与 `docs/skydive-anydive-borrowing-plan-zh.md` 的条目。
> 评审口径：上游结论全部来自源码 diff 阅读（给出文件+函数名），不采信 README 对比表；本地“缺口”以当前代码 grep/阅读核实，未核实的写成“审计门”而非断言。
> 状态：**仅计划，未改任何代码。等用户确认后再按 PR 切片开工。**
> 第 1.1 版（2026-12-21 文档评审修订）：关闭三个审计门——M3 的 `llmSimpleResponse` 已保留 `ReasoningContent`（`guiapp/llm_request_helper.go:57-63,89`），PR-1 只需改 skydive 侧接缝；M6 经逐行核实判定**已满足、无需代码**（§2.6）；M1 接缝改到 `skydiveCommitLocked` 已解锁的接管判定区、逐个批量调用预检，并补坐标解析与拒绝计数规则；M2 填充改为语言无关的“定稿句入清单、清理时剪枝”，不再依赖短语词表；M4 明确 `AsrMs` 与前端 `decodeMs` 的分工、fresh-frame 路径改指 `skydiveEffectCapture`。

## 0. 验收清单（写计划时的判据）

| # | 判据 |
| --- | --- |
| 1 | 每条借鉴项同时给出上游文件+函数与本地 `file:line`（或明确写“本地无等价物，已 grep 核实”） |
| 2 | 每条项写明“已落地则不做”——与 `3b82e0f3`（A1–A14）、`2fdc41cb`（A3/A4/A6）、`900e5c51`（人工接管/采集看门狗）逐项去重 |
| 3 | 每个 Phase 有接缝（相对位置：派发前/派发后、锁内/锁外）、测试点、环境变量回滚开关 |
| 4 | 不破坏现行安全合同：单决策者、注入锁、epoch/actorGen/observeGen 代次校验、来源白名单、租约、暂停/停止闩、一拍一动作（M2 的 cleanup 调用须在提交闸门外单独评审） |
| 5 | 明确不借鉴什么（§5），含理由 |
| 6 | 指标可测：只保留能从诊断环字段算出的指标 |
| 7 | 上游有缺陷的点（watch 列表从未被填充，见 M2）先指出再设计，不照抄 |

## 1. 结论摘要

自旧基线以来上游 52 个文件改动中，约 3/4 是平台扩张（Linux x86_64 安装包与 `linux_executor.py` 881 行、Android AEC/NS 与音频锁拆分、macOS `AVAudioEngine` 崩溃修复），对本地 Go/Wails 桌面端无可借鉴价值。真正与本地 Skydive 架构同构、可借鉴的只有 5 项：

| 级别 | 借鉴项 | 上游证据 | 本地现状（已核实） | 处置 |
| --- | --- | --- | --- | --- |
| P0 | **M1 Windows UIPI 完整性预检**：注入前查目标窗口进程完整性，被 UIPI 静默丢弃时给出可操作拒绝而非“成功” | `actions/windows_executor.py` `check_windows_uipi_target` / `get_process_integrity_info`（`7b612e6`），门控 click/mouse_down/up/drag/ink/scroll/type/press/hotkey，**放行 move** | `corelib/guiautomation/input_windows.go:150-159` 只在 `SendInput` 返回 `ERROR_ACCESS_DENIED` 后映射为 `ErrInputDenied`；grep 全仓无 `OpenProcessToken`/`GetTokenInformation`/UIPI 等价物 | **Phase A**，skydive 提交路径先行 |
| P1 | **M2 主动监视状态清理 + 监视清单**：watch 报警说完后用低思考模型只清已履行的那一条、保住未完成的嵌套监视 | `agent/runtime.py` `_active_watch_items` + `agent/reflector.py` `cleanup_proactive_state`（Design 2） | 本地有 `goal`/`taskActive`（A4，`guiapp/skydive.go:230-234`）与 diff 唤醒，但无监视清单、无说后清理 | **Phase B**，须先补“填充”设计（见 §2.2 缺陷） |
| P1 | **M3 核对空内容回退**：模型只回 reasoning、content 为空时判“继续、看最新截图”而非当无效 JSON 静默停在原地 | `agent/reflector.py` `_run_reflect_turn` 空 content + `reasoning_content` 分支 | `guiapp/skydive_wake.go:344-375` `parseSkydiveCheck` 空串直接 `ok=false`；`skydiveConsumeCheck` 只记 `CheckVerdict:"empty"` 并保持武装（`skydive_wake.go:445-450`）；生产入口 `skydiveAskTextModelProd`（`skydive_wake.go:239-259`）只返回 `resp.Content`，但底层 `llmSimpleResponse` 已带 `ReasoningContent`（`guiapp/llm_request_helper.go:57-63`） | **Phase A**，只改 skydive 侧接缝（§2.3） |
| P2 | **M4 真实耗时分段进诊断环**：用实测 ack/app/net/ASR/TTFT 替换写死的占位值 | `api/skydive_session.py` `_SkydiveWireExecutor.execute` 的 `clock.report` 重写（旧值 `obs=10.0, net=5.0`） | `guiapp/skydive_metrics.go` 只有语音侧 decode 聚合指标；`skydiveDiagEntry`（`guiapp/skydive_memory.go:60-92`）无 ack/exec/ASR 分段字段 | **Phase B**，纯诊断、无行为变更 |
| P2 | **M5 会话终态分类**：终态带 outcome/reason（completed/max_steps/paused/error/cancelled/superseded） | `api/skydive_session.py` `_close_active_tasks(outcome=, reason=)` + `task.outcome` 事件 | 本地有 `skydiveReason*` 闩，但诊断环无统一终态字段/计数 | **Phase C**，可与 M4 合并 |
| — | **M6 临时探针（noop 不污染记忆）** | `context/memory.py` `messages_with_ephemeral_user`（Design 3） | 已核实：`recentBeats` 只在提交时写；`frames` 环生产消费面仅 `SkydiveDiagnostics` 取最新一条元数据（`guiapp/skydive_memory.go:438-440`）；`skydiveRunWakeBeat` 的 none/done/重复路径只 `skydiveRecordNoop` + `skydiveAskCheck`，不回写任何 prompt 状态（`guiapp/skydive_wake.go:1350-1470`） | **已满足，不做**（§2.6） |
| — | 不借鉴：Realtime 桥、虚拟光标、Linux/Android、token 清洗与 OpenCode 头 | §5 | — | 明确不做/需产品决策 |

## 2. 逐项设计

### 2.1 M1 — Windows UIPI 完整性预检（Phase A，优先）

**上游做法**：`check_windows_uipi_target(px, py)` 先读自身 token 完整性（UIAccess 或 ≥High 直接放行）；再对命中子窗口（`WindowFromPoint`）与顶层根窗口（`GetAncestor(GA_ROOT)`）的 PID 读完整性，访问被拒或目标 RID > 自身 RID 即拒绝并返回可读原因（exe 名+标题+完整性标签+“请手动接管或重启为管理员”）。`WindowsExecutor.execute` 在每个会真正注入的动词前调 `_guard_uipi`，**唯独 move 不查**（只移动不注入，允许把光标移到高完整性窗口上方）。

**本地落点与接缝**（需在开工时确认其一，计划默认取前者）：

1. 推荐：新增 `corelib/guiautomation/uipi_windows.go`（+ `_other.go` 桩），暴露 `CheckUIPIAllowed(px, py) (bool, string)`（坐标缺失时传 `0,0` 表示查前台窗口，对应上游键盘动词路径）。接缝在 `skydiveCommitLocked`（`guiapp/skydive_wake.go:718`）已解锁的接管判定区——与 `skydiveTakeoverJudge` 并列、位于 `skydiveScopeCheck`/`skydiveConfirmGate` 之后、`skydiveRunToolWithEntered` 派发**之前**；`skydiveCommitBatch` 逐个调用提交，故批量里每个动作各预检一次。拒绝时记诊断 `Phase:"commit", Reason:"uipi_blocked"` 并以 `skydiveReasonUIPIBlocked` 返回（不进 `skydiveRecordBeatOutcome`、不记成功 beat、不计入 A2 的 `noEffectSigs`——UIPI 拒绝是环境事实，不是动作无效果；是否计入 `failedSigs` 退避由 PR-2 评审定，默认不计，避免把权限问题误读成动作失败循环）。这样先只保护 skydive，不改通用 computer_use 工具的既有行为。
2. 备选：直接放进 `input_windows.go` 的每次注入前。收益面更大，但会改变全部 GUI 自动化工具的失败语义（原来事后 `ERROR_ACCESS_DENIED`，现在事前拒绝），风险高于收益，列为 M1 的可选扩围，需单独评审。

**必须保留的细节**：move 豁免（本地对应 `computer_focus` 的纯定位语义与 `skydiveMovesForeground` 的非注入类，PR-2 须逐工具对齐上游门控表：click/scroll/type/key/drag 查、focus 不查）；访问被拒（`ERROR_ACCESS_DENIED`）等同高完整性；自身 UIAccess/High 直接放行；预检本身失败（API 缺失）时放行（与上游同口径，避免把不可用的 API 变成总闸）。**坐标解析（PR-2 第一步）**：`skydiveCommitLocked` 拿到的 `call.Args` 是视觉空间坐标，派发时由 `cuHandleClick` 等再映射为物理像素；预检必须复用同一映射得到物理点再查 `WindowFromPoint`，不得直接拿视觉坐标查窗口。映射复用不了时退回“查前台窗口”这一格（比不查强、比错查安全），并在 PR-2 评审中写死。**不做**“自动以管理员重启”——上游 `relaunch_windows_as_admin` 依赖 Python 解释器语义，本地有单实例/单飞锁与启动重定向，重启语义与权限边界须另议，M1 只做预检+可读拒绝。

**回滚**：`MACLAW_SKYDIVE_UIPI_PRECHECK=off` 关预检（默认开）。**测试**：注入可替换的预检接缝函数（沿用 `skydiveAskModel` 的 var 接缝模式）单测“目标更高→拒绝且不派发、move→放行、预检报错→放行”；Windows 构建需先生成 `guiapp/resource_windows_amd64.syso`（见 AGENTS.md 构建说明），并补跑 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` 验证桩文件（共享符号改名曾在此翻车）。

### 2.2 M2 — 主动监视状态清理（Phase B）

**上游缺陷先说清**：`_active_watch_items` 在上游只在三处被触碰——初始化为空、`stop_current` 时清空、`cleanup_proactive_state` 返回后赋值。**全仓没有任何地方在用户提出监视请求时往里加条目**（已 grep `runtime.py`/`api/*.py` 核实），即上游这套机制在当前 HEAD 下实际上是空转的：`active_watch_block` 永远为空，cleanup 永远拿到空 `current_watches`。照抄等于引入死代码。本计划把“填充”作为 M2 的第一步设计，而非假设上游已解决。

**本地设计**：

1. **填充（语言无关，不用词表）**：每条定稿（voice）句在武装且 diff 监视开启时，都把规范化后的目标句（≤80 rune、脱敏，与 `skydiveBeatRecord.Utterance` 同口径）追加到 `skydiveRT.watchItems`（上限 6 条，超限丢最旧）——不猜“这句是不是监视意图”（`skydive_phrases.go` 只有停/取消两类整句短语，本就没有监视词表；按词表猜会重蹈上游“从不填充”的覆辙且绑死一种语言）。是否真的是监视，由第 3 步的清理调用按上下文剪枝：普通指令的条目在首次 say/清理时自然被判为已解决或直接由 cleanup 移除。partial 不写（与 A4 的 goal 规则一致）；问句（A4 只读回答）不写。
2. **提示**：diff 唤醒 prompt 在已有“最近几步”块之外追加“正在监视：…”清单（计入同一 360-rune 预算，超限先保清单、后降级 beats）。
3. **清理**：仅当本次唤醒以 say 类输出收尾、且清单非空、且未被取消时，用 `skydiveAskTextModel` 走一次低思考清理调用（严格 JSON：`resolved_items`/`remaining_active_watches`/`should_keep_watching`，别名容忍同 M3）；解析失败或调用出错时**保留原清单**（与上游 fallback 一致），且调用失败按 `skydiveCallFailureCounts` 计入与核对共用的模型失败退避（`skydiveRecordModelFailure`）——清理是模型调用，不应有免费失败。调用在提交闸门外、核对之前、**不持 `skydiveActorMu`**（与 `skydiveAskCheck` 同为闸门外调用），取消/代次校验复用 `skydiveAskCheck` 的 `stillCurrent` 模式，返回后复核 `armed`/`actorGen` 再写回清单。
4. **清空**：disarm 与 user_stop/nack 时随 `skydiveResetMemoryLocked` 一并清（上游只清 stop/nack，本地 disarm 已清全部记忆，统一清更简单且安全）。

**回滚**：`MACLAW_SKYDIVE_WATCH_CLEANUP=off`（默认开，但仅当清单非空时才产生任何模型调用）。**测试**：填充（监视句 vs 普通指令）、say 后清理只删已履行条目、解析失败保留清单、取消时不调用。**隐私口径**：清单存的是用户原话截断版（与 beats 现状一致），不存屏幕文本；诊断只记条数与 verdict，不记条目原文。

### 2.3 M3 — 核对空内容回退 + 别名容忍（Phase A，小）

**审计已关闭**：`llmSimpleResponse` 已保留 `ReasoningContent`（`guiapp/llm_request_helper.go:57-63,89`），且 `doSimpleLLMRequest` 的全部返回路径都经 `finishSimpleLLMTextUsage` 透传它。PR-1 不动通用 LLM 层，只把 skydive 侧的 `skydiveAskTextModel`（`guiapp/skydive_wake.go:239`）改为同时返回“有无 reasoning”（建议新接缝 `skydiveAskTextModelWithReasoning` 返回 `(string, bool, error)`，旧 `skydiveAskTextModel` 保留为薄封装以免动 `guiapp/skydive_question.go:136` 的问句调用方；若改签名则两处调用方同步改）。

**改动**：`skydiveAskTextModelProd` 内部拿到 reasoning 存在性后，`skydiveConsumeCheck` 在 `raw == "" && hasReasoning` 时产出 verdict `Continue=true`，诊断 `CheckVerdict:"continue_reasoning_only"`（不再记 `empty`），不 disarm。同时 `parseSkydiveCheck` 增加上游同款别名：`need_continue`→`continue`、`next_action_plan`→`next`。**边界**：空 content 且无 reasoning 保持现状（记 `empty`、保持武装）；有 content 但 JSON 解析失败保持现状（走 `skydiveCheckSaysStop` 兜底）——只补“只有推理、没有正文”这一格。

**测试**：空 content+有 reasoning→继续；空 content+无 reasoning→现状；别名 JSON 正确映射。**回滚**：无环境变量（行为只在原先静默空转的路径上收紧，不放宽任何闸门）。

### 2.4 M4 — 真实耗时分段（Phase B，纯诊断）

上游 `clock.report` 旧实现写死 `obs=10.0, net=5.0`，新实现用实测值：`ack_ms`（派发到回执）、`app`（客户端执行毫秒，由回执带回）、`net=ack-app`、`fb`（本地兜底执行毫秒）、`asr_ms`、`inf`=TTFT。本地 `skydiveDiagEntry` 目前只有 `ModelMs`，`SkydiveReportVoiceMetric` 只覆盖 ASR 解码聚合。

**设计**：给 `skydiveDiagEntry` 增加 `AckMs`/`ExecMs`/`FallbackMs`/`ConfirmMs`（全为 int64 毫秒，零值=未测得）；提交路径在 `skydiveCommitLocked` 派发前后（`skydiveRunToolWithEntered` 返回后）回填 ack/exec，`FallbackMs` 仅在派发走本地兜底时填。**ASR 分工写死**：前端 `SkydiveReportVoiceMetric` 已报每句聚合的 `decodeMs`/`decodeAudioSec`/`onsetAt`/`firstCaptionMs`（`skydivePartialClock.ts:1008-1015`），后端**不**再加 `AsrMs`——上游 `asr_ms` 是单次转写耗时，本地前端聚合已覆盖同一口径，重复字段只会产生两个互相打架的数。M4 的 ASR 侧无后端改动。fresh-frame 路径指 `skydiveEffectCapture`（`guiapp/skydive_effect.go:83`，A2 前后帧抓取），在 `skydiveEffectRecord`（`:123`）旁新增 `Phase:"fresh_frame"` 条目带 `ok`+`ConfirmMs`，对应上游 `frame.confirmed`。`SkydiveDiagnostics()` 透出新字段。**不改任何决策行为**，指标口径：p95 ack、fallback 占比、fresh_frame 成功率——均可直接从诊断环算出。

**回滚**：`MACLAW_SKYDIVE_DIAG_TIMING=off` 关新字段回填（环本身不受影响）。**测试**：提交路径回填、fresh_frame 成功/超时各一条、Diagnostics 透出。

### 2.5 M5 — 会话终态分类（Phase C，可并入 M4）

上游 `_close_active_tasks` 统一带 `outcome`（completed/max_steps/paused/error/cancelled/superseded）与 `reason`，并发 `task.outcome` 事件。本地 `skydiveReason*` 已有闩值但散落在 disarm 路径。**设计**：在 disarm 汇聚点（`skydiveDisarmWithReason`）把 reason 映射到闭合词表 outcome（未命中映射记 `other` 而非丢弃），写一条 `Phase:"session_end"` 诊断；`SkydiveDiagnostics()` 增 `last_outcome`。不新增前端事件（工作卡片已有状态负载，M5 只补诊断可观测性）。

### 2.6 M6 — 临时探针：已满足，不做

上游 Design 3 的价值是：静默 watch 的 noop 探针不把“观察文本+截图”写进滚动记忆，保住后续调用的 KV 前缀 100% 不变。逐行核实后本地已无此问题：`skydiveRunWakeBeat` 的 none/done/重复路径只 `skydiveRecordNoop`（计数）+ `skydiveAskCheck`，观察文本只作当轮一次性参数；`skydiveWakePrompt` 的持久状态只有 `utterance`（当前句）与 `skydiveRecentBeatsPrompt`（仅提交时写的 beats），`skydiveRT.frames` 环生产消费面仅 `SkydiveDiagnostics` 取最新一条元数据（不含像素）。本地每次模型调用本就没有 KV 前缀缓存，观察文本不回写即等价于上游的 ephemeral 探针。**结论：不做代码**；若 PR-4 改动 prompt 组装时引入了观察回写，须回写本文档并重开本节。

## 3. PR 切片与顺序

| PR | 内容 | 前置 | 验收 |
| --- | --- | --- | --- |
| PR-1 | M3 核对空内容回退 + 别名（审计已关闭，只改 skydive 接缝） | 无 | 新增 3 个核对单测；`go test ./guiapp/ -run 'Check\|SkydiveConsumeCheck' -count=1` |
| PR-2 | M1 UIPI 预检（skydive 路径） | 无 | 注入接缝单测 + Windows 构建 + purego linux 构建 |
| PR-3 | M4 耗时分段 + fresh_frame 诊断 | 无（与 PR-1/2 独立） | 诊断字段单测；`SkydiveDiagnostics` 透出 |
| PR-4 | M2 监视清单填充 + prompt + 清理 | PR-3（诊断字段先行，便于观测清理调用） | 填充/清理/取消单测；手动验证“盯着下载进度”场景 |
| PR-5 | M5 终态分类（或并入 PR-3） | PR-3 | 映射表单测 |
| — | M6 | — | **已满足，不做**（§2.6，评审关闭） |

顺序原则：先做两个零行为放宽的小项（M3/M4），再上唯一的安全语义变更（M1），最后做唯一新增模型调用的项（M2）。每个 PR 独立可回滚（环境变量开关或诊断-only）。

## 4. 指标（只保留可从诊断环算出的）

- UIPI 预检拒绝率：`Reason:"uipi_blocked"` 条目 / commit 尝试条目（分母含被拒，沿用 AnyDive 计划的同源口径，避免除零）。
- 核对回退命中率：`CheckVerdict:"continue_reasoning_only"` / check 总条目。
- 监视清理：清理调用次数、清单长度变化（新增 `WatchItemsBefore/After` 计数字段，PR-4 落地）、解析失败保留率。
- 耗时：ack_ms / fresh_frame confirm_ms 的 p95（从 `MACLAW_SKYDIVE_DIAG_DIR` 的 JSONL 离线算）。

## 5. 明确不借鉴

| 不借 | 理由 |
| --- | --- |
| Realtime 桥（`llm/realtime_bridge.py`，OpenAI Realtime / Gemini Live，801 行） | 本地架构是本地 SenseVoice ASR + 聊天模型 VLM（`skydiveAskModel`）+ Wails 进程内调用；Realtime 意味着云端实时音频流、第二条决策路径（破坏单决策者）、新的供应商配置面与计费/隐私边界。**需产品决策**，不在本计划内；若运营方要做，另立 RFC |
| 虚拟 AI 光标（`cursor.move` 平滑轨迹） | 本地已有落点圆环（`skydive_circle.go`）+ 工作卡片，圆环在抓图时还要被排除器隐藏；再加一条平滑光标轨迹与现有“落点标记”语义重叠、且需改抓图排除规则。列为可选 QoL，Phase C 之后评估，不进 PR-1..5 |
| Linux 执行器 / Android AEC·NS / macOS 崩溃修复 | 平台扩张，本地已有 Linux 桩与 macOS 授权接线（`0ddde248`），无同构缺口 |
| `config.py` token 清洗与 `llm/client.py` 的 OpenCode 头 / `chat_template_kwargs` 按端点门控 | 属通用 LLM 客户端层（corelib），非 Skydive 专属；本地 skydive 模型调用走 `doSimpleLLMRequest` 既有路径，是否已有等价清洗需在 corelib 评审中核实，**移交 corelib 评审**，不塞进 Skydive PR |
| 抓图质量可配（`335c926` / `19013b5`） | 本地抓图质量由 `captureDesktopScreenshot` / GDI 缩略图路径决定，未核实是否有可调旋钮；先在 PR-3 审计中顺带确认，不预设要做 |
| 上游 watch 清理的“照抄版”（无填充） | 见 §2.2：上游当前 HEAD 下清单从未被填充，照抄即死代码 |

## 6. 风险与回滚

- **M1 误判**：目标进程完整性读取失败（权限）按上游口径等同高完整性拒绝；若误伤高频场景，`MACLAW_SKYDIVE_UIPI_PRECHECK=off` 立即回滚，且拒绝信息含 exe/标题便于定位。
- **M2 误判监视意图**：误填充只多一条 prompt 清单行与一次清理调用，不影响动作闸门；误清理（把未完成条目删掉）靠“解析失败保留原清单”兜底，但模型误判仍可能删错——PR-4 验收须含人工场景验证，默认行为保守（清单长度变化进诊断，可复盘）。
- **M3**：只在原先静默空转的路径上收紧，无放宽。
- **M4/M5**：诊断-only，无行为变更。
- **通用**：所有新增诊断字段只含计数/时长/闭合词表，不含用户原话、屏幕文本或工具参数原文（与 `skydive_memory.go` 现行隐私口径一致）；Windows 改动后按 AGENTS.md 补跑 purego linux 构建。

## 7. 开工前确认点

1. M1 接缝取 §2.1 的方案 1（skydive 路径）还是方案 2（通用注入前）？计划默认方案 1。
2. M2 默认开启（仅清单非空时才产生模型调用）是否接受，还是先以 `MACLAW_SKYDIVE_WATCH_CLEANUP=off` 默认关、验证后再开？（填充本身无模型调用；默认开时普通定稿句也会进清单，靠清理剪枝。）
3. M5 是否并入 PR-3，还是单独 PR-5？计划默认并入 PR-3（同为诊断-only）。
4. 抓图质量可配是否要纳入 PR-3 审计范围？计划默认顺带审计、不预设实现。

---

*本文档只做计划。确认 §7 的 4 个点（或直接回复“按默认开工”）后，再按 §3 的 PR 顺序实施；实施时如发现本地等价物与本文不符，以代码为准并回写本文档修订注。*
