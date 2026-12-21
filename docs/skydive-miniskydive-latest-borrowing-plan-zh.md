# Skydive 改进计划（对照 MiniSkydive 最新代码 v0.2）

> 日期：2026-12-21。基线：本仓库 HEAD `06b33ee3`（含 AnyDive A1–A14 落地 `3b82e0f3`、A3 早识别/A4 问句/A6 本地命令 `2fdc41cb`）；对照仓库 [MiG-NJU/MiniSkydive](https://github.com/MiG-NJU/MiniSkydive) main 分支 HEAD `19013b5`（v0.2.0 合并后）。旧评审 `docs/skydive-review-improvement-plan-zh.md` 的对照基线是 `68d34bb90ac0`——本文只覆盖该快照之后新增/改动的内容（52 个文件、+7619/-417），不重开旧文档与 `docs/skydive-anydive-borrowing-plan-zh.md` 的条目。
> 评审口径：上游结论全部来自源码 diff 阅读（给出文件+函数名），不采信 README 对比表；本地“缺口”以当前代码 grep/阅读核实，未核实的写成“审计门”而非断言。
> 状态：**仅计划，未改任何代码。等用户确认后再按 PR 切片开工。**
> 第 1.12 版（2026-12-21 第五轮查缺补漏回写）：M2 清理调用的“低思考”无本地落地——`skydiveAskTextModel` 是核对/问句/清理共用的接缝，`simpleLLMRequestOptions` 无思考档位字段；corelib 的 `MaclawLLMConfig.ReasoningEffort`/`ThinkingMode` 是操作者级配置，per-request 降档需克隆配置并走各端点的努力处理（§5 的 corelib 边界），清理现以操作者配置原样调用，未单独降档。Windows 生产 GUI 二进制构建已于 2026-12-21 验证：以 HEAD 版本号重新生成 syso 后，`go build -tags 'wails3,desktop,production' -H windowsgui`（CGO_ENABLED=1）成功产出 `dist/MaClaw_amd64.exe`；未跑全量 `build_win.bat`（会改版本文件、删 dist 并打包 NSIS/VSIX/arm64），前端 dist 与 node_modules 已就位。Windows 代码的编译亦由 win32 主机上的 `go test ./guiapp/` 与 purego linux 构建覆盖。
> 第 1.11 版（2026-12-21 实施查缺补漏回写）：M2 清理调用实际仍在 `skydiveRunWakeBeat` 持 `skydiveActorMu` 的函数体内（与 `skydiveCallModel`、`skydiveAskCheck` 同口径），§2.2 “不持 `skydiveActorMu`” 的表述作废——disarm/stop 只取 `skydiveRT.mu` 并取消 actor ctx，清理写回另有 `stillCurrent` 守卫，故无害；`MACLAW_SKYDIVE_WATCH_CLEANUP=off` 现为整个 M2 的总开关（填充、提示块、清理调用一并关闭），此前仅关清理调用、填充仍会把条目滞留在提示词中的缺口已补。
> 第 1.1 版（2026-12-21 文档评审修订）：关闭三个审计门——M3 的 `llmSimpleResponse` 已保留 `ReasoningContent`（`guiapp/llm_request_helper.go:57-63,89`），PR-1 只需改 skydive 侧接缝；M6 经逐行核实判定**已满足、无需代码**（§2.6）；M1 接缝改到 `skydiveCommitLocked` 已解锁的接管判定区、逐个批量调用预检，并补坐标解析与拒绝计数规则；M2 填充改为语言无关的“定稿句入清单、清理时剪枝”，不再依赖短语词表；M4 明确 `AsrMs` 与前端 `decodeMs` 的分工、fresh-frame 路径改指 `skydiveEffectCapture`。
> 第 1.2 版（2026-12-21 第二轮评审修订）：M2 填充收紧为“模型判 say/none 的定稿句才入清单”（全量入清单会把普通指令写进监视提示词、且清理只在 say 收尾时跑，条目会滞留）；M4 的 `AckMs`/`ExecMs`/`FallbackMs` 收敛为单个 `DispatchMs`（本地派发是进程内 `skydiveDispatchTool`→`cuHandle*`，没有上游 wire 回执与本地兜底两段）；M5 词表改为从本地 24 个 `skydiveReason*` 常量推出并要求穷举映射测试；M1 补 UIPI 拒绝不计 `noopStreak` 的规则。
> 第 1.3 版（2026-12-21 第三轮评审修订）：M5 补齐漏掉的 `pointer_moved`/`no_visible_effect`（现 24 个常量全覆盖）；M2 清单块挂在 `skydiveWakePrompt` 而非共享的 `skydiveRecentBeatsPrompt`（后者被核对提示词复用且有 ≤360 rune 测试钉死），并钉死填充的两个插入点与 say 提交后的清理触发点；M1 签名改为 `(px, py int, hasPoint bool)`（`(0,0)` 是合法像素），focus 不查的理由改写为实测的“窗口激活 API 而非 SendInput”，门控表补 `scroll_into_view`/`select`；M4 计时落点改到 `skydiveRunToolWithEntered` 内 `callWithComputerUseOwner` 上下（外层还含快照/恢复开销），经运行时字段回填以覆盖派发后提前返回；M5 汇聚点核实为 `skydiveDisarmCore`（经 `skydiveDisarmWithReason` 入口）。
> 第 1.4 版（2026-12-21 第四轮评审修订）：M2 填充插入点补上 `calls[0].Tool == "none"` 的未提交分支（单调用路径下 `none` 不走 `len(calls)==0`，而是被 `skydiveCommitAction` 在 `skydive_wake.go:677` 拒绝后落入未提交分支），并钉死填充用的 utterance 须在 beat 开始时快照、不得在模型返回后重读 `skydiveRT.utterance`；M3 核对提示词补 `reason` 键（原提示词不索要、escalate 时 reason 恒为空）与别名集改为 `should_continue`/`need_continue`/`next_action_plan`/`next_step`；M4 回填点改到 `skydiveRecordBeatOutcome` 内读取并清零 `lastDispatchMs`（该函数在代次提前返回之前执行，天然覆盖）；M1 的 `blocked` 标志改为经 `skydiveCommitAction` 第三返回值透传（现状拒绝原因只经 `skydiveSetReason` 副作用通道走，`skydiveCommitBatch` 丢弃它）。
> 第 1.5 版（2026-12-21 第五轮评审修订）：一致性收口——M5 穷举计数 24→25 并补 `uipi_blocked`→`blocked`（M1 新增的 `skydiveReasonUIPIBlocked`）；M2 补 `skydiveRuntime.watchItems` 字段定义（`guiapp/skydive.go:214`）与 `skydiveResetMemoryLocked`（`guiapp/skydive_memory.go:176`）清零点、诊断 `WatchItemsBefore/After` 只记条数；填充加 `utteranceAt`/`actionAt` 守卫（已执行过的句子不再被 diff-wake 的 none beat 二次入清单，`actionAt` 仅由 `cuFinishAction`/`skydivePreviewClick` 经 `skydiveMarkActionTime` 写入）；清理提示词改用独立 builder；删除与 §2.4/§3 不一致的“抓图质量可配 PR-3 审计”承诺（§5 改为不做、不审计，§7 确认点 4 个→3 个）；修正 §1/§2.2/§7 中“say/none 填充”的过时措辞（填充只在模型判不动作的 none/Done/重复分支，say 只是清理触发条件）。
> 第 1.6 版（2026-12-21 第六轮评审修订）：顺序与口径收口——§3 顺序原则句改为与 PR 表一致（M3→M1→M4/M5→M2）；UIPI 预检拒绝诊断改用独立 `Phase:"uipi_precheck"`，§4 拒绝率分母不再重复计数；§0 判据 3 的“环境变量回滚”放宽为“回滚方式（开关或诊断-only 说明）”，与 §2.3/§2.5 的诊断-only 口径一致；M2 填充删除 `call.Done`（模型已判完成、非待履行监视，且核对判 done 时 disarm 会清空清单，填充是死代码），只保留 none/重复；M4 回填点行号订正为 `skydive_wake.go:823` 调用、代次提前返回在其后。
> 第 1.9 版（2026-12-21 第九轮评审修订）：M4 计时落点修正——原拟放进 `skydiveRunToolWithEntered` 内侧，但该函数还被 `skydiveObserveForWake`（`skydive_wake.go:140`）观察路径共用，会把观察耗时误记为派发；改在 `skydiveCommitLocked` 的调用点（`skydive_wake.go:802`）上下计时，快照开销计入 `DispatchMs` 的口径在 PR-3 写死。其余承重符号（`skydiveCallFailureCounts`、`skydiveRecordModelFailure`、`skydiveEffectFrameBudget`、`skydiveRecentBeatsPromptRunes=360`）经 grep 复核无漂移。
> 第 1.10 版（2026-12-21 第十轮评审修订）：M2 清理落点订正——原写“核对之前”不成立：已提交分支（`skydive_wake.go:1471-1479`）不调 `skydiveAskCheck`（核对只在 Done/重复分支），清理改钉在已提交分支 caption 发出之后、注入锁之外；清理解析的别名容忍改写为按 M3 口径自带、不复用 `parseSkydiveCheck`，PR-4 前置仍为 PR-3。
> 第 1.7 版（2026-12-21 第七轮评审修订）：§2.1 调用方清单订正——`skydiveCommitAction` 生产调用方共 5 处（`skydiveBeatPerform`、`skydiveCommitBatch`、`skydive_confirm.go:171`、`skydive_localcmd.go:295`、`skydive_partial.go:316`），另有约 37 处测试调用点须同步改签名；未提交分支行号 1481→1480；`utteranceAt`/`actionAt` 守卫补保守方向说明（`skydivePreviewClick` 在派发前写 `actionAt`，被拒点击也会触发守卫，宁可少填一句、不影响闸门）。其余行号（`skydiveCommitLocked:718`、`skydiveWakePrompt:546`、`skydiveCheckPrompt:306`、`parseSkydiveCheck:344`、`skydiveEffectCapture:83`/`skydiveEffectRecord:123`、`skydive_memory.go:438-440`、`skydive_question.go:136` 等）经 grep 批量复核无漂移。
> 第 1.8 版（2026-12-21 第八轮评审修订）：引用漂移订正——`skydiveConsumeCheck` 的 `CheckVerdict:"empty"` 在 `skydive_wake.go:435-439`（原写 445-450）；`llmSimpleResponse` 结构体在 `llm_request_helper.go:60`（原写 57-63，`ReasoningContent` 赋值 `:89` 不变）；`cuFocusWindowByID` 的 `ActivateWindow` 在 `computer_use_focus_id.go:32`（原写 35）；§2.1 补 `skydiveCommitBatch` 的 `blocked` 返回调用方（生产仅 `skydive_wake.go:1202` 与 `:1471`，另有 4 处批量测试须同步）。预检接缝的锁状态经 `skydive_wake.go:718-800` 复核无误：接管判定前已解锁，`ScopeCheck`/`ConfirmGate` 之后、派发之前仍无锁。

## 0. 验收清单（写计划时的判据）

| # | 判据 |
| --- | --- |
| 1 | 每条借鉴项同时给出上游文件+函数与本地 `file:line`（或明确写“本地无等价物，已 grep 核实”） |
| 2 | 每条项写明“已落地则不做”——与 `3b82e0f3`（A1–A14）、`2fdc41cb`（A3/A4/A6）、`900e5c51`（人工接管/采集看门狗）逐项去重 |
| 3 | 每个 Phase 有接缝（相对位置：派发前/派发后、锁内/锁外）、测试点、回滚方式（环境变量开关；诊断-only 项以“无需开关”说明） |
| 4 | 不破坏现行安全合同：单决策者、注入锁、epoch/actorGen/observeGen 代次校验、来源白名单、租约、暂停/停止闩、一拍一动作（M2 的 cleanup 调用须在提交闸门外单独评审） |
| 5 | 明确不借鉴什么（§5），含理由 |
| 6 | 指标可测：只保留能从诊断环字段算出的指标 |
| 7 | 上游有缺陷的点（watch 列表从未被填充，见 M2）先指出再设计，不照抄 |

## 1. 结论摘要

自旧基线以来上游 52 个文件改动中，约 3/4 是平台扩张（Linux x86_64 安装包与 `linux_executor.py` 881 行、Android AEC/NS 与音频锁拆分、macOS `AVAudioEngine` 崩溃修复），对本地 Go/Wails 桌面端无可借鉴价值。真正与本地 Skydive 架构同构、可借鉴的只有 5 项：

| 级别 | 借鉴项 | 上游证据 | 本地现状（已核实） | 处置 |
| --- | --- | --- | --- | --- |
| P0 | **M1 Windows UIPI 完整性预检**：注入前查目标窗口进程完整性，被 UIPI 静默丢弃时给出可操作拒绝而非“成功” | `actions/windows_executor.py` `check_windows_uipi_target` / `get_process_integrity_info`（`7b612e6`），门控 click/mouse_down/up/drag/ink/scroll/type/press/hotkey，**放行 move** | `corelib/guiautomation/input_windows.go:150-159` 只在 `SendInput` 返回 `ERROR_ACCESS_DENIED` 后映射为 `ErrInputDenied`；grep 全仓无 `OpenProcessToken`/`GetTokenInformation`/UIPI 等价物 | **Phase A**，skydive 提交路径先行 |
| P1 | **M2 主动监视状态清理 + 监视清单**：watch 报警说完后用低思考模型只清已履行的那一条、保住未完成的嵌套监视 | `agent/runtime.py` `_active_watch_items` + `agent/reflector.py` `cleanup_proactive_state`（Design 2） | 本地有 `goal`/`taskActive`（A4，`guiapp/skydive.go:230-234`）与 diff 唤醒，但无监视清单、无说后清理 | **Phase B**，填充设计见 §2.2（上游缺陷与本地填充方案） |
| P1 | **M3 核对空内容回退**：模型只回 reasoning、content 为空时判“继续、看最新截图”而非当无效 JSON 静默停在原地 | `agent/reflector.py` `_run_reflect_turn` 空 content + `reasoning_content` 分支 | `guiapp/skydive_wake.go:344-375` `parseSkydiveCheck` 空串直接 `ok=false`；`skydiveConsumeCheck` 只记 `CheckVerdict:"empty"` 并保持武装（`skydive_wake.go:435-439`）；生产入口 `skydiveAskTextModelProd`（`skydive_wake.go:239-259`）只返回 `resp.Content`，但底层 `llmSimpleResponse` 已带 `ReasoningContent`（`guiapp/llm_request_helper.go:60`） | **Phase A**，只改 skydive 侧接缝（§2.3） |
| P2 | **M4 真实耗时分段进诊断环**：用实测 dispatch/fresh-frame 耗时补齐诊断环（上游 `clock.report` 旧实现写死 `obs=10.0, net=5.0`） | `api/skydive_session.py` `_SkydiveWireExecutor.execute` 的 `clock.report` 重写 | `guiapp/skydive_metrics.go` 只有前端报来的语音 decode 聚合；`skydiveDiagEntry`（`guiapp/skydive_memory.go:60-92`）无 dispatch/effect 耗时字段 | **Phase B**，纯诊断、无行为变更 |
| P2 | **M5 会话终态分类**：终态带 outcome/reason（completed/max_steps/paused/error/cancelled/superseded） | `api/skydive_session.py` `_close_active_tasks(outcome=, reason=)` + `task.outcome` 事件 | 本地有 `skydiveReason*` 闩，但诊断环无统一终态字段/计数 | **Phase C**，可与 M4 合并 |
| — | **M6 临时探针（noop 不污染记忆）** | `context/memory.py` `messages_with_ephemeral_user`（Design 3） | 已核实：`recentBeats` 只在提交时写；`frames` 环生产消费面仅 `SkydiveDiagnostics` 取最新一条元数据（`guiapp/skydive_memory.go:438-440`）；`skydiveRunWakeBeat` 的 none/done/重复路径只 `skydiveRecordNoop` + `skydiveAskCheck`，不回写任何 prompt 状态（`guiapp/skydive_wake.go:1350-1470`） | **已满足，不做**（§2.6） |
| — | 不借鉴：Realtime 桥、虚拟光标、Linux/Android、token 清洗与 OpenCode 头 | §5 | — | 明确不做/需产品决策 |

## 2. 逐项设计

### 2.1 M1 — Windows UIPI 完整性预检（Phase A，优先）

**上游做法**：`check_windows_uipi_target(px, py)` 先读自身 token 完整性（UIAccess 或 ≥High 直接放行）；再对命中子窗口（`WindowFromPoint`）与顶层根窗口（`GetAncestor(GA_ROOT)`）的 PID 读完整性，访问被拒或目标 RID > 自身 RID 即拒绝并返回可读原因（exe 名+标题+完整性标签+“请手动接管或重启为管理员”）。`WindowsExecutor.execute` 在每个会真正注入的动词前调 `_guard_uipi`，**唯独 move 不查**（只移动不注入，允许把光标移到高完整性窗口上方）。

**本地落点与接缝**（需在开工时确认其一，计划默认取前者）：

1. 推荐：新增 `corelib/guiautomation/uipi_windows.go`（+ `_other.go` 桩），暴露 `CheckUIPIAllowed(px, py int, hasPoint bool) (bool, string)`（`hasPoint=false` 时查前台窗口，对应上游键盘动词路径；不用 `(0,0)` 表缺失——`(0,0)` 是合法像素）。接缝在 `skydiveCommitLocked`（`guiapp/skydive_wake.go:718`）已解锁的接管判定区——与 `skydiveTakeoverJudge` 并列、位于 `skydiveScopeCheck`/`skydiveConfirmGate` 之后、`skydiveRunToolWithEntered` 派发**之前**；`skydiveCommitBatch` 逐个调用提交，故批量里每个动作各预检一次。拒绝时记诊断 `Phase:"uipi_precheck", Reason:"uipi_blocked"` 并以 `skydiveReasonUIPIBlocked` 返回（独立 Phase，避免 §4 拒绝率分母把拒绝条目重复计入 `Phase:"commit"`；不进 `skydiveRecordBeatOutcome`、不记成功 beat、不计入 A2 的 `noEffectSigs`——UIPI 拒绝是环境事实，不是动作无效果；是否计入 `failedSigs` 退避由 PR-2 评审定，默认不计，避免把权限问题误读成动作失败循环）。**且不得计入 `noopStreak`**：`skydiveRunWakeBeat` 的未提交分支（`guiapp/skydive_wake.go:1480`）对所有未提交一律 `skydiveRecordNoop()`，UIPI 拒绝须区分出来。现状拒绝原因不经返回值传出——`skydiveCommitLocked` 的 `reason` 只经 `skydiveCommitAction` 的 `skydiveSetReason` 副作用通道走，`skydiveCommitBatch` 丢弃它。故 PR-2 把 `skydiveCommitAction` 改为第三返回值透传 `reason`（生产调用方共 5 处：`skydiveBeatPerform`、`skydiveCommitBatch`、`skydive_confirm.go:171` 的确认放行、`skydive_localcmd.go:295` 的本地命令与 `skydive_partial.go:316` 的 partial 派发——后三者丢弃第三返回值即可；另有约 37 处测试调用点须同步改签名，Go 编译会强制清零），`skydiveCommitBatch` 再把 `reason == skydiveReasonUIPIBlocked` 汇总为 `blocked` 标志返回（生产调用方仅 `skydive_wake.go:1202` 与 `:1471`，另有 4 处批量测试须同步）；wake 层在 `blocked` 时跳过 `skydiveRecordNoop`——否则高完整性窗口前每拍都误增 noop 计数、逼近退避。这样先只保护 skydive，不改通用 computer_use 工具的既有行为。
2. 备选：直接放进 `input_windows.go` 的每次注入前。收益面更大，但会改变全部 GUI 自动化工具的失败语义（原来事后 `ERROR_ACCESS_DENIED`，现在事前拒绝），风险高于收益，列为 M1 的可选扩围，需单独评审。

**必须保留的细节**：门控表按本地实现核实——查 click/scroll/type/key/drag/scroll_into_view/select（走注入模拟器）；不查 focus（`cuFocusWindowByID` 经 `accessibility.ActivateWindow` 激活窗口，`guiapp/computer_use_focus_id.go:17,32`，不走 `SendInput`，UIPI 注入门控不适用），不查 none/done/escalate；访问被拒（`ERROR_ACCESS_DENIED`）等同高完整性；自身 UIAccess/High 直接放行；预检本身失败（API 缺失）时放行（与上游同口径，避免把不可用的 API 变成总闸）。**坐标解析（PR-2 第一步）**：`skydiveCommitLocked` 拿到的 `call.Args` 是视觉空间坐标，派发时由 `cuHandleClick` 等再映射为物理像素；预检必须复用同一映射得到物理点再查 `WindowFromPoint`，不得直接拿视觉坐标查窗口。映射复用不了时退回“查前台窗口”这一格（比不查强、比错查安全），并在 PR-2 评审中写死。**不做**“自动以管理员重启”——上游 `relaunch_windows_as_admin` 依赖 Python 解释器语义，本地有单实例/单飞锁与启动重定向，重启语义与权限边界须另议，M1 只做预检+可读拒绝。

**回滚**：`MACLAW_SKYDIVE_UIPI_PRECHECK=off` 关预检（默认开）。**测试**：注入可替换的预检接缝函数（沿用 `skydiveAskModel` 的 var 接缝模式）单测“目标更高→拒绝且不派发、move→放行、预检报错→放行”；Windows 构建需先生成 `guiapp/resource_windows_amd64.syso`（见 AGENTS.md 构建说明），并补跑 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` 验证桩文件（共享符号改名曾在此翻车）。

### 2.2 M2 — 主动监视状态清理（Phase B）

**上游缺陷先说清**：`_active_watch_items` 在上游只在三处被触碰——初始化为空、`stop_current` 时清空、`cleanup_proactive_state` 返回后赋值。**全仓没有任何地方在用户提出监视请求时往里加条目**（已 grep `runtime.py`/`api/*.py` 核实），即上游这套机制在当前 HEAD 下实际上是空转的：`active_watch_block` 永远为空，cleanup 永远拿到空 `current_watches`。照抄等于引入死代码。本计划把“填充”作为 M2 的第一步设计，而非假设上游已解决。

**本地设计**：

1. **填充（由模型判定，不猜词表）**：填充点在 `skydiveRunWakeBeat` 的三个“模型判不动作”位置——`len(calls) == 0` 提前返回处（仅 `err == nil` 时；批量路径空回复）、`skydiveRepeatsLast(call)` 分支（`guiapp/skydive_wake.go:1466`），以及 `skydiveCommitBatch` 未提交分支里 `calls[0].Tool == "none"` 的子情形（单调用路径下 `none` 是 `[]skydiveToolCall{{Tool: "none"}}`，在 `skydive_wake.go:677` 被拒后落入未提交分支，不走 `len(calls)==0`）。`call.Done` 不入清单：模型已判任务完成，该句不是待履行的监视；且核对判 done 时会 disarm 清空清单（`skydive_wake.go:484-487`），在 Done 分支填充是死代码。填充文本取 beat 开始时在锁内快照的 `utterance`（与 `skydiveWakePrompt` 内部同源），**不得**在模型返回后重读 `skydiveRT.utterance`——下一句可能已替换它（`skydiveVoicePrompt` 的注释已记录此竞态）。规范化后（≤80 rune、脱敏，与 `skydiveBeatRecord.Utterance` 同口径）追加到 `skydiveRT.watchItems`（上限 6 条，超限丢最旧；与现有条目相同则不重复加）。提交了动作的调用不入清单（包括带 Say 的提交——Say 是动作的说明，不是监视请求）；未提交分支里除 `none` 外的拒绝（安全拒绝、退避、重复等）不入清单。不用猜“这句是不是监视意图”（`skydive_phrases.go` 只有停/取消两类整句短语，本就没有监视词表；按词表猜会重蹈上游“从不填充”的覆辙且绑死一种语言）。voice/partial 提示词不带清单，故 voice/partial beat 不填充（PR-4 只服务 diff 唤醒）；partial 不写（与 A4 的 goal 规则一致）；问句（A4 只读回答）不写。**已执行过的句子不重复入清单**：填充前锁内比较 beat 开始时快照的 `utteranceAt` 与 `skydiveRT.actionAt`——快照 `utteranceAt` 为零、或 `actionAt` 非零且 `!utteranceAt.After(actionAt)` 时，该句已被 voice/partial beat 执行过（`cuFinishAction` 与 `skydivePreviewClick` 经 `skydiveMarkActionTime` 写 `actionAt`，`guiapp/skydive.go:1226-1230`），跳过填充；否则已执行的句子会在 `utterance` 仍新鲜时被 diff-wake 的 none beat 二次入清单。`skydivePreviewClick` 在派发前就写 `actionAt`，被拒的点击也会触发该守卫——方向是保守的（宁可少填一句，不影响任何闸门）；如需精确到派发成功，须另记成功时刻字段，PR-4 不做。**字段定义**：`skydiveRuntime` 新增 `watchItems []string`（`guiapp/skydive.go:214` 的结构体中，与 `goal`/`taskActive` 并列）；`skydiveDiagEntry` 新增 `WatchItemsBefore`/`WatchItemsAfter` 两个 int 字段，只写在清理调用的诊断条目上、只记条数不记条目原文（与 §6 隐私口径一致）。
2. **提示**：清单块**追加在 `skydiveWakePrompt`（`guiapp/skydive_wake.go:546`）内部**、紧跟 `skydiveRecentBeatsPrompt()` 之后，带独立上限（如 `skydiveWatchPromptRunes = 120`）——**不得**放进 `skydiveRecentBeatsPrompt` 本身：该函数被 `skydiveAskCheck` 的核对提示词复用（`guiapp/skydive_wake.go:395`），且有 ≤360 rune 的测试钉死（`guiapp/skydive_memory_test.go:24`）；清单进了核对提示词既污染核对、又会挤掉 beats。voice/partial 提示词不带清单。
3. **清理**：仅当 `skydiveRunWakeBeat` 提交成功且 `call.Say` 非空（即 say 随动作发出，`guiapp/skydive_wake.go:1473-1480` 的 caption 分支）时触发，且清单非空、且未被取消时，用 `skydiveAskTextModel` 走一次低思考清理调用（严格 JSON：`resolved_items`/`remaining_active_watches`/`should_keep_watching`，别名容忍按 M3 的口径在清理解析里自带（清理 JSON 结构与核对不同，不复用 `parseSkydiveCheck`，故 PR-4 不依赖 PR-1）；清理提示词用独立 builder（如 `skydiveWatchCleanupPrompt`），不复用 `skydiveCheckPrompt`、不带 `skydiveRecentBeatsPrompt`（核对提示词的语义与结构不适用）；解析失败或调用出错时**保留原清单**（与上游 fallback 一致），且调用失败按 `skydiveCallFailureCounts` 计入与核对共用的模型失败退避（`skydiveRecordModelFailure`）——清理是模型调用，不应有免费失败。调用在 `skydiveRunWakeBeat` 的已提交分支内（`skydive_wake.go:1471-1479`，caption 发出之后）、提交闸门（`skydiveCommitLocked` 的注入锁已释放）之外；仍在 `skydiveRunWakeBeat` 持 `skydiveActorMu` 的函数体内（与 `skydiveCallModel`、`skydiveAskCheck` 同口径，见 1.11 版注：disarm/stop 只取 `skydiveRT.mu` 并取消 actor ctx，写回另有 `stillCurrent` 守卫）——该分支不调 `skydiveAskCheck`（核对只在 Done/重复分支），不存在与核对的先后问题；取消/代次校验复用 `skydiveAskCheck` 的 `stillCurrent` 模式，返回后复核 `armed`/`actorGen` 再写回清单。
4. **清空**：`skydiveDisarmCore` 经 `skydiveResetMemoryLocked`（`guiapp/skydive_memory.go:176`）清，新增 `watchItems = nil`；user_stop 等停止路径都经 `skydiveDisarmControl` 进入同一汇聚点，故一并清（上游只清 stop/nack，本地 disarm 已清全部记忆，统一清更简单且安全）。

**回滚**：`MACLAW_SKYDIVE_WATCH_CLEANUP=off`（默认开，但仅当清单非空时才产生任何模型调用）。**测试**：提交动作的定稿句不入清单（含带 Say 的提交）、none/重复分支的定稿句入清单且去重、Done 分支不入清单、已执行过的句子（`actionAt` 不早于 `utteranceAt`）不入清单、say 后清理只删已履行条目、解析失败保留清单、取消时不调用。**隐私口径**：清单存的是用户原话截断版（与 beats 现状一致），不存屏幕文本；诊断只记条数与 verdict，不记条目原文。

### 2.3 M3 — 核对空内容回退 + 别名容忍（Phase A，小）

**审计已关闭**：`llmSimpleResponse` 已保留 `ReasoningContent`（`guiapp/llm_request_helper.go:60,89`），且 `doSimpleLLMRequest` 的全部返回路径都经 `finishSimpleLLMTextUsage` 透传它。PR-1 不动通用 LLM 层，只把 skydive 侧的 `skydiveAskTextModel`（`guiapp/skydive_wake.go:239`）改为同时返回“有无 reasoning”（建议新接缝 `skydiveAskTextModelWithReasoning` 返回 `(string, bool, error)`，旧 `skydiveAskTextModel` 保留为薄封装以免动 `guiapp/skydive_question.go:136` 的问句调用方；若改签名则两处调用方同步改）。

**改动**：`skydiveAskTextModelProd` 内部拿到 reasoning 存在性后，`skydiveConsumeCheck` 在 `raw == "" && hasReasoning` 时产出 verdict `Continue=true`，诊断 `CheckVerdict:"continue_reasoning_only"`（不再记 `empty`），不 disarm。同时 `parseSkydiveCheck` 增加别名集（按上游 `reflector.py` 的映射口径）：`continue` ← `should_continue`/`need_continue`，`next` ← `next_action_plan`/`next_step`（首个命中的键优先）；并把 `reason` 键加进 `skydiveCheckPrompt` 的示例 JSON——现提示词（`guiapp/skydive_wake.go:306`）不索要 reason，escalate 时 `verdict.Reason` 恒为空、只能回退到 Say。**边界**：空 content 且无 reasoning 保持现状（记 `empty`、保持武装）；有 content 但 JSON 解析失败保持现状（走 `skydiveCheckSaysStop` 兜底）——只补“只有推理、没有正文”这一格。

**测试**：空 content+有 reasoning→继续；空 content+无 reasoning→现状；别名 JSON 正确映射。**回滚**：无环境变量（行为只在原先静默空转的路径上收紧，不放宽任何闸门）。

### 2.4 M4 — 真实耗时分段（Phase B，纯诊断）

上游 `clock.report` 旧实现写死 `obs=10.0, net=5.0`，新实现用实测值：`ack_ms`（派发到回执）、`app`（客户端执行毫秒，由回执带回）、`net=ack-app`、`fb`（本地兜底执行毫秒）、`asr_ms`、`inf`=TTFT。本地 `skydiveDiagEntry` 目前只有 `ModelMs`，`SkydiveReportVoiceMetric` 只覆盖 ASR 解码聚合。

**设计**：给 `skydiveDiagEntry` 增加 `DispatchMs`/`ConfirmMs`（全为 int64 毫秒，零值=未测得）。上游的 ack（派发→回执）与 app（客户端执行）两段在本地不存在——派发是进程内 `skydiveDispatchTool`→`cuHandle*` 同步调用，没有 wire 回执，也没有上游那样的本地兜底执行路径，故 `AckMs`/`ExecMs`/`FallbackMs` 三字段不设。`DispatchMs` 的计时点在 `skydiveCommitLocked` 的 `skydiveRunToolWithEntered` 调用（`guiapp/skydive_wake.go:802`）上下、只包这一行——**不放进 `skydiveRunToolWithEntered` 本身**：该函数还被 `skydiveObserveForWake`（`skydive_wake.go:140`）的观察路径共用，内侧计时会把观察耗时误记为派发耗时。代价是 `skydiveTakeSnap`/`skydiveRestoreSnap` 快照与 quiet 标志的开销计入 `DispatchMs`，该口径在 PR-3 写死。计时结果写入 `skydiveRT.lastDispatchMs`（用 `skydiveRT.mu` 写，派发期间该锁已释放、无死锁），由 `skydiveRecordBeatOutcome`（`guiapp/skydive_wake.go:823` 调用）在写 commit 诊断条目时读取并**清零**——该调用位于派发后的代次提前返回**之前**，故提前返回的派发同样留痕，清零则防止上一拍的值泄漏到下一条条目。**ASR 分工写死**：前端 `SkydiveReportVoiceMetric` 已报每句聚合的 `decodeMs`/`decodeAudioSec`/`onsetAt`/`firstCaptionMs`（`skydivePartialClock.ts:1008-1015`），后端**不**再加 `AsrMs`——上游 `asr_ms` 是单次转写耗时，本地前端聚合已覆盖同一口径，重复字段只会产生两个互相打架的数。M4 的 ASR 侧无后端改动。fresh-frame 路径指 `skydiveEffectCapture`（`guiapp/skydive_effect.go:83`，A2 前后帧抓取），在 `skydiveEffectRecord`（`:123`）旁新增 `Phase:"fresh_frame"` 条目带 `ok`+`ConfirmMs`，对应上游 `frame.confirmed`；`ok` 与 `ConfirmMs` 直接复用已有的 `afterElapsed` 与“`err == nil` 且未超 `skydiveEffectFrameBudget`”判定，不新增抓图。`SkydiveDiagnostics()` 透出新字段。**不改任何决策行为**，指标口径：dispatch_ms 与 fresh_frame confirm_ms 的 p95、fresh_frame 成功率——均可直接从诊断环算出。

**回滚**：`MACLAW_SKYDIVE_DIAG_TIMING=off` 关新字段回填（环本身不受影响）。**测试**：提交路径回填、fresh_frame 成功/超时各一条、Diagnostics 透出。

### 2.5 M5 — 会话终态分类（Phase C，可并入 M4）

上游 `_close_active_tasks` 统一带 `outcome`（completed/max_steps/paused/error/cancelled/superseded）与 `reason`，并发 `task.outcome` 事件。本地 `skydiveReason*` 已有闩值但散落在 disarm 路径。**设计**：词表从本地 `skydiveReason*` 常量（`guiapp/skydive.go:68-91` 现共 24 个；PR-2 新增 `skydiveReasonUIPIBlocked` 后共 25 个）推出，不照搬上游的 `completed/max_steps/…`（本地没有对应的 `paused` 终态语义，`paused` 是软暂停闩而非会话终态）。映射：`done`→`completed`；`escalated`→`handed_back`；`steps_exhausted`→`max_steps`；`stale_observe`/`partial_budget`/`no_voice`→`superseded`；`disarmed`/`stopped`→`cancelled`；`lease_lost`/`security_window`/`whitelist_denied`/`destructive_denied`/`human_takeover`/`window_changed`→`blocked`；`mic_failed`/`window_hung`/`backoff`/`chat_busy`/`input_denied`/`repeat_failed`/`confirm_pending`/`no_visible_effect`→`error`；`paused`→`paused`（仅当 disarm 原因确为它时）；`pointer_moved`（接管判定的指针位移拒绝）→`blocked`；`uipi_blocked`（M1 预检拒绝）→`blocked`（防御性穷举：现设计下预检拒绝只记 reason、不 disarm，此映射供将来若以该原因 disarm 时用，穷举测试仍须覆盖）。汇聚点核实：所有 disarm 调用都经 `skydiveDisarmWithReason`（`guiapp/skydive.go:879`）进入 `skydiveDisarmCore`（`:800`），无绕过调用——PR-5 第一步仍须以 grep 复核一次。映射写在 `skydiveDisarmCore`，写一条 `Phase:"session_end"` 诊断（`Reason`=原始 reason，新增 `Outcome` 字段）。映射测试要求**穷举** 25 个常量（新增常量未映射时测试失败，不允许静默落 `other`；`other` 只作防御兜底）。`SkydiveDiagnostics()` 增 `last_outcome`。不新增前端事件（工作卡片已有状态负载，M5 只补诊断可观测性）。**回滚**：诊断-only，无环境变量开关（与 §2.3 同口径，关掉 `Phase:"session_end"` 写入即回滚）。

### 2.6 M6 — 临时探针：已满足，不做

上游 Design 3 的价值是：静默 watch 的 noop 探针不把“观察文本+截图”写进滚动记忆，保住后续调用的 KV 前缀 100% 不变。逐行核实后本地已无此问题：`skydiveRunWakeBeat` 的 none/done/重复路径只 `skydiveRecordNoop`（计数）+ `skydiveAskCheck`，观察文本只作当轮一次性参数；`skydiveWakePrompt` 的持久状态只有 `utterance`（当前句）与 `skydiveRecentBeatsPrompt`（仅提交时写的 beats），`skydiveRT.frames` 环生产消费面仅 `SkydiveDiagnostics` 取最新一条元数据（不含像素）。本地每次模型调用本就没有 KV 前缀缓存，观察文本不回写即等价于上游的 ephemeral 探针。**结论：不做代码**；若 PR-4 改动 prompt 组装时引入了观察回写，须回写本文档并重开本节。

## 3. PR 切片与顺序

| PR | 内容 | 前置 | 验收 |
| --- | --- | --- | --- |
| PR-1 | M3 核对空内容回退 + 别名（审计已关闭，只改 skydive 接缝） | 无 | 新增 3 个核对单测；`go test ./guiapp/ -run 'Check\|SkydiveConsumeCheck' -count=1` |
| PR-2 | M1 UIPI 预检（skydive 路径） | 无 | 注入接缝单测 + 全部 `skydiveCommitAction` 调用方（含测试）同步改签名 + Windows 构建 + purego linux 构建 |
| PR-3 | M4 耗时分段 + fresh_frame 诊断 | 无（与 PR-1 独立；若 M5 并入本 PR，须 PR-2 先行以引入 `skydiveReasonUIPIBlocked`） | 诊断字段单测；`SkydiveDiagnostics` 透出 |
| PR-4 | M2 监视清单填充 + prompt + 清理 | PR-3（诊断字段先行，便于观测清理调用） | 填充/清理/取消单测；手动验证“盯着下载进度”场景 |
| PR-5 | M5 终态分类（或并入 PR-3） | PR-2、PR-3（并入 PR-3 时 PR-2 须先行） | 映射表单测 |
| — | M6 | — | **已满足，不做**（§2.6，评审关闭） |

顺序原则（与上表一致）：先做零行为放宽的小项（M3），再上唯一的安全语义变更（M1），随后是纯诊断项（M4、M5），最后做唯一新增模型调用的项（M2）。每个 PR 独立可回滚（环境变量开关或诊断-only）。

## 4. 指标（只保留可从诊断环算出的）

- UIPI 预检拒绝率：`Phase:"uipi_precheck"` 条目 /（`Phase:"commit"` 条目 + `Phase:"uipi_precheck"` 条目）（分母含被拒，沿用 AnyDive 计划的同源口径，避免除零；`Phase:"commit"` 条目由 `skydiveRecordBeatOutcome` 与确认/范围拒绝路径产生，预检拒绝用独立 `Phase:"uipi_precheck"`，故分母不重复计数）。
- 核对回退命中率：`CheckVerdict:"continue_reasoning_only"` / check 总条目。
- 监视清理：清理调用次数、清单长度变化（新增 `WatchItemsBefore/After` 计数字段，PR-4 落地）、解析失败保留率。
- 耗时：dispatch_ms / fresh_frame confirm_ms 的 p95（从 `MACLAW_SKYDIVE_DIAG_DIR` 的 JSONL 离线算）。

## 5. 明确不借鉴

| 不借 | 理由 |
| --- | --- |
| Realtime 桥（`llm/realtime_bridge.py`，OpenAI Realtime / Gemini Live，801 行） | 本地架构是本地 SenseVoice ASR + 聊天模型 VLM（`skydiveAskModel`）+ Wails 进程内调用；Realtime 意味着云端实时音频流、第二条决策路径（破坏单决策者）、新的供应商配置面与计费/隐私边界。**需产品决策**，不在本计划内；若运营方要做，另立 RFC |
| 虚拟 AI 光标（`cursor.move` 平滑轨迹） | 本地已有落点圆环（`skydive_circle.go`）+ 工作卡片，圆环在抓图时还要被排除器隐藏；再加一条平滑光标轨迹与现有“落点标记”语义重叠、且需改抓图排除规则。列为可选 QoL，Phase C 之后评估，不进 PR-1..5 |
| Linux 执行器 / Android AEC·NS / macOS 崩溃修复 | 平台扩张，本地已有 Linux 桩与 macOS 授权接线（`0ddde248`），无同构缺口 |
| `config.py` token 清洗与 `llm/client.py` 的 OpenCode 头 / `chat_template_kwargs` 按端点门控 | 属通用 LLM 客户端层（corelib），非 Skydive 专属；本地 skydive 模型调用走 `doSimpleLLMRequest` 既有路径，是否已有等价清洗需在 corelib 评审中核实，**移交 corelib 评审**，不塞进 Skydive PR |
| 抓图质量可配（`335c926` / `19013b5`） | 本地抓图质量由 `captureDesktopScreenshot` / GDI 缩略图路径决定，未核实是否有可调旋钮；本计划不做、不在 PR-3 审计，如需可调另立项评审 |
| 上游 watch 清理的“照抄版”（无填充） | 见 §2.2：上游当前 HEAD 下清单从未被填充，照抄即死代码 |

## 6. 风险与回滚

- **M1 误判**：目标进程完整性读取失败（权限）按上游口径等同高完整性拒绝；若误伤高频场景，`MACLAW_SKYDIVE_UIPI_PRECHECK=off` 立即回滚，且拒绝信息含 exe/标题便于定位。
- **M2 误判监视意图**：误填充只多一条 prompt 清单行与一次清理调用，不影响动作闸门；误清理（把未完成条目删掉）靠“解析失败保留原清单”兜底，但模型误判仍可能删错——PR-4 验收须含人工场景验证，默认行为保守（清单长度变化进诊断，可复盘）。
- **M3**：只在原先静默空转的路径上收紧，无放宽。
- **M4/M5**：诊断-only，无行为变更。
- **通用**：所有新增诊断字段只含计数/时长/闭合词表，不含用户原话、屏幕文本或工具参数原文（与 `skydive_memory.go` 现行隐私口径一致）；Windows 改动后按 AGENTS.md 补跑 purego linux 构建。

## 7. 开工前确认点

1. M1 接缝取 §2.1 的方案 1（skydive 路径）还是方案 2（通用注入前）？计划默认方案 1。
2. M2 默认开启（填充只在模型判不动作的 none/重复分支触发、清理仅在提交成功且 Say 非空、清单非空时产生模型调用）是否接受，还是先以 `MACLAW_SKYDIVE_WATCH_CLEANUP=off` 默认关、验证后再开？
3. M5 是否并入 PR-3，还是单独 PR-5？计划默认并入 PR-3（同为诊断-only）。

---

*本文档只做计划。确认 §7 的 3 个点（或直接回复“按默认开工”）后，再按 §3 的 PR 顺序实施；实施时如发现本地等价物与本文不符，以代码为准并回写本文档修订注。*
