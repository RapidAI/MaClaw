# Skydive 借鉴计划（对照 AnyDive）

> 日期：2026-12-20。基线：本仓库 HEAD `a6f05b8e`；对照仓库 [jd-opensource/AnyDive](https://github.com/jd-opensource/AnyDive) main 分支桌面端 `anydive/app/`。
> 上游引用口径：本文所有上游结论来自**源码阅读**（给出文件+函数名），不把 AnyDive README 的对比表当作设计依据；README 只在 §3 作为"上游声称的能力"引用。
> 评审对象：`guiapp/skydive.go`、`skydive_wake.go`、`skydive_partial.go`、`skydive_diff.go`、`skydive_memory.go`、`skydive_phrases.go`、`skydive_vad.go`、`skydive_asr.go`、`skydive_circle.go`、`skydive_circle_windows.go`、`skydive_work_window.go`、`guiapp/computer_use_capture.go`、`guiapp/tools_computer_use.go`、`guiapp/frontend_input_watch_windows.go`、`corelib/guiautomation/input_windows.go`、`guiapp/frontend/src/components/ai/skydivePartialClock.ts`、`skydiveMicrophone.ts`。
> 与既有文档的关系：`docs/skydive-review-improvement-plan-zh.md` 是对照 MiniSkydive 的评审（第 7 版）。本文**不重开**该文档的条目，只补 AnyDive 独有、且本地当前代码确实缺的项（差异见 §2）。两份文档互相链接。
>
> 第 1 版（2026-12-20 初稿）：核对 AnyDive main 分支源码与本地 HEAD `a6f05b8e`，落 A1–A14 共 14 项借鉴、Phase A/B/C、指标与验收门、风险回滚与 PR 切片。
>
> **当前为第 6 版**（第 5 轮评审修订，见 §12.5）。本轮的角度换了：前四轮查"接缝与门对不对"，本轮查"**指标算不算得出来**""**PR 切片有没有覆盖上一轮引入的新依赖**""**共享全局量归谁**"：**§6.1 的接管率分母会除零**（接管拒绝动作 ⇒ 不产生 `commit` 条目，最该看的场景恰恰算不出数）、**A5 的参考帧不是 skydive 私有的**（`lastModelImage` 由通用 computer_use 工具层写，只靠时间戳会取到别人的图）、**A7 漏了字幕滞后/端到端延迟所需的字段**、**§7.2 的 PR 切片没有覆盖第 5 版的新依赖**（`skydiveToolCall.Local` 由 PR-3 与 PR-6 共用）。另补 A4×A6 的交互（本地指令不写 `goal` 但置位 `taskActive`）与 §7.1 的三条新风险。**本轮仍只出设计，未改代码、未运行构建与测试。**
>
> 第 2 版（2026-12-20 第一轮计划评审修订）：A3 重做——原文的"一句只解码一次"与"≤2 次/句"指标在本地 live partial 路径下不可达，改为"解码窗口收缩 + 端点提前识别复用"；A2 补抓帧合同——前后帧必须由提交路径自己在同一接缝抓取（帧环会被并发 diff 循环污染）、必须套用既有掩码、必须隐藏圆窗与工作卡片；A1 补与既有 `systemInputIdleDuration` 的关系（明确不复用及原因）、上游等待复查的引用改到 `pilot/execute.js`、修正上游判定顺序（先物理点击后打字）；A6 补语源归属与 `skydiveRepeatsLastSig` 的显式豁免；A14 补确认通道（工作卡片是只读 HUD，不能承接点击）；A4 拆分"进度问句（本地答）"与"提问问句（无工具模型答）"；A5 补参考帧保留期与 rune 预算；A7 补前端指标的传输通道与绑定同步要求；§6 补可测口径与所需诊断字段；全文行号按 HEAD 重新核对；新增 §8 测试与验收补充、§12 评审记录。见 §12.1。
>
> 第 3 版（2026-12-20 第二轮计划评审修订）：A3 验收门再修——第 2 版的"解码音频秒数 ÷ 语音秒数 ≤2×"同样不可达（周期解码每 250ms 跑 W 秒窗口 ⇒ 约 4W 倍），改为**结构门 + ASR wall-clock RTF 门 + 相对基线门**；A2 抓帧合同升级为**引用计数的浮层排除器**（`skydiveHideCircleWindow`/`skydiveShowCircleWindow` 是无状态的 `ShowWindow` 开关，谁藏谁显都拦不住），diff 循环、PNG 路径与提交路径共用；A2×A6 的交互写死——"无效果拒答"只作用于**模型发起**的动作，本地指令同样豁免，且**用户动作的无效果绝不解除武装**；A1 补**排除 skydive 自己的注入**（本地走 `SendInput`，合成按键会更新异步键态，`GetAsyncKeyState` 分不出来；上游用 `ignored` 键码集合解决）；A4 补 `taskActive` 生命周期（`goal != ""` 不等于"有任务在跑"）与上游问句文案的更正；§6.1 修正三个算不出来的指标；§7.2 修正 PR-3/PR-9 的次序倒置；§8 按真实文件重写测试落点与基线命令；上游"提前 240ms"更正为**提前 280ms**；行号微调（`skydiveCaptureFrame` :83、`skydivePartialDue` :73）。见 §12.2。
>
> 第 4 版（2026-12-20 第三轮计划评审修订）：**A2 接缝重写**——第 3 版把"前后帧"都放在 `skydiveCommitLocked` 返回之后，落地后"前帧"其实抓在动作**已派发之后**，前后帧必然接近相同 ⇒ 恒判 unchanged、拒答永不触发；本版改为**前帧在 dispatch 之前**（`skydiveCommitLocked` 内、`skydiveRT.mu` 解锁后、`skydiveRunToolWithEntered` 之前）、**后帧在 dispatch 返回之后**，且后帧写回前必须**复核 epoch/armed**（复用 `skydive_wake.go:755-761` 的既有模式）。**A2 与既有不变式的关系写清**：`skydiveRepeatsLastSig`（`skydive_wake.go:486`，判定点 `:677`）**已经**会拒"上一条或近 6 条里出现过的 signature"，A2 的增量不是新增一条拒答路径，而是"**首次**无效果即拒 + 拒绝有 `reason` 可见 + 画面事实进 prompt"；无效果名单必须是**独立 map**（不能塞进 `failedSigs`——`skydiveRecordBeatOutcome` 的成功路径会 `delete` 它，`skydive_memory.go:193`）。**A2 清除点改正**：不能绑 `observeGen`——提交成功路径自己会 `observeGen++`（`skydive_wake.go:779`），那样标记会在下一次判定前被自己抹掉；必须绑"新一轮观察"这个独立事件。**A2 现状补正**：`skydiveCaptureFrame` 优先走 GDI 缩略图路径，而**缩略图路径既不藏圆窗也不藏工作卡片**（只有 PNG 路径 `captureComputerUseScreen` 藏，`computer_use_capture.go:80-95`），`skydiveReadForeground` 也**只藏圆窗**（`skydive_diff.go:192`/`:196`）——排除器必须覆盖两条路径并把**工作卡片**一起纳入。**A3 改点定位**：周期窗口的真实来源是 Go 侧 `SkydivePartialConfig` 的 `window_seconds`（`skydive_asr.go:133`），前端常量 `SKYDIVE_PARTIAL_WINDOW_SECONDS`（`skydivePartialClock.ts:9`）只是兜底；且**前端读不到环境变量**，开关只能经该既有通道下发。**A5 复用既有 `globalComputerUse.lastModelImage`**，不新增第二份 base64，也不使用帧环（帧环是 64×36 网格，不是 PNG）。**A1 锚点与注入键登记点**改为"派发后记录的指针位置"与"派发前按 `call.Args` 推出待注入 VK"，避免误报与测试盲区。**§6.1 接管率**改为同源口径。**§8 基线更正**为 HEAD 实际 155 个测试，并拆开与 A9 撞名的测试文件。**§10 更正**"本地决策记忆不存用户文本"的事实错误（本地存 ≤80 rune 脱敏后的用户原话，不存屏幕文本与工具参数原文）。见 §12.3。

> 第 5 版（2026-12-20 第四轮计划评审修订）：**A1 接管处置重映射**——第 4 版把"硬接管"映射成解除武装，但本地 disarm 是终态（会话与麦克风停止，用户必须重新点按才 Armed），而上游 AnyDive 命中接管只是 `Paused`；误判一次（用户只是碰了下鼠标、或按住一个修饰键）代价 = 整轮会话报废，代价不对称。本版改为**硬接管 → 软暂停**（复用既有 `skydiveRT.pausedUntil` / `skydivePausedLocked`，`skydive.go:254`/`:498`，`App.SkydivePause` `:815`），连续多次才升级 disarm，且**不新增任何前端状态**（`App.SkydivePause` 已写诊断 `Phase:"pause"` 并发状态负载）。**A3 性能门重算**——第 4 版的 RTF 门与结构门（窗口 ≤2s）不自洽：含 inflight 节流的完整模型是 `R(W)=min(W/P, 1/r)`、`RTF(W)=min(r·W/P, 1)`，**相对门 `R(2) ≤ R(6)/3` 只在未节流区（`r ≤ 1/24`）成立**，进入节流区恒失败；§6.1.1 重写为完整模型，性能门改为 **RTF ≤0.5（前提 `r ≤ 0.0625`）+ 实际解码周期 p95 ≤400ms**，并新增**能力门**（先测 `r`）。**A2 掩码签名更正**——`skydiveGridMeanAbsDiff` 必须与既有 `skydiveDiffTally(prev, next, prevMask, nextMask)`（`skydive_diff.go:322`）一样吃**两份掩码**（`skydiveBuildDiffMask` `:216` 依赖每帧自己的 meta，共用一份会拿后帧的裁剪几何遮前帧的格子）。**A6 拦截点点名**——命中判定必须在模型调用**之前**，否则"零模型"落空：Go 侧 `App.SkydiveFinishUtterance`（`skydive_partial.go:312`，`:314` 已处理停词/取消标注短语）与 `App.SkydiveHearPartial`（`:71`，`:76` → `:141` → `:195` → `:273` 模型调用）；前端**不做**本地指令匹配（否则绕过白名单与接管检查）。**A8 落点重写**——`finalizeEndpoint`（`skydivePartialClock.ts:239`）一进来就 `clearSentence()` + `sentenceGen++`（`:248-249`），**不能**在其中插合并窗；正确落点是端点判定处（tick 的端点分支 HEAD `:305-309`、VAD 的 `noteSpeechEnd()` `:366`），落成**可撤销的待定窗口**，并与 A3 的提前识别**共用同一个 `endpointPending` 状态机**；另补上「恢复说话必须显式撤销端点」与 `endpointSource` 来源标记。另：Phase B/C 表格补齐接缝名与测试点（§0 验收项 3）；§8 新增断言；§6.1 的指标行随本轮改动同步；A9 的隐私口径与 §10 对齐。**本版同时并入了独立审查子任务返回的 13 条发现（F1–F13，其中 5 条 critical）**：F1 补 A2 的"两帧取景不一致 → `effect_unknown`"；F2 把 A3 的性能门与相对门按**含 inflight 节流的完整模型**重写（并撤回初稿"R ≤0.5 一律不可达"的错误结论）；F3 支撑 A1 改软暂停；F4 纠正 A6 的"不变式自动继承"（nil beat 会跳过白名单/代次/预算）；F5 补 A8 的 tick 粒度与端点来源标记；F6 钉住 A1 判定点在解锁之后；F11 查出前端行号有两套互斥基线（HEAD 与工作树），已全量按 HEAD 重刷。见 §12.4 与 §12.4.2。

> 第 6 版（2026-12-20 第五轮计划评审修订）：**§6.1 接管率分母改正**——第 5 版的分母是"批内 `Phase=="commit"` 的条目数"，但**接管会拒绝动作，被拒的那次决策不产生 `commit` 条目**（HEAD 的诊断相位是 `commit`/`pause`/`model`/`check`/`partial`/`diff`/`escalate`，接管是 A1 新引入的 `control` 相位）⇒ 一批里全是接管时分母为 0，指标算不出来；改为**批内决策机会口径**（分母 = `commit` + `control`），并写明空批不产出比值型指标。**A5 参考帧加指纹**——核实 `globalComputerUse.lastModelImage` 是**通用 computer_use 工具层**写的（`tools_computer_use.go:1260`、`:1577` → `computer_use_vision.go:50-52`），`skydiveWrote`（`skydive.go:167`、判定 `:1180-1189`）只是快照/恢复的配对守卫、**不是来源标记** ⇒ 只靠时间戳会取到别的流程拍的图；改为**时间戳 + 指纹**（`lastModelImageHash`），指纹不匹配即不附参考帧，仍不新增第二份 base64。**A7 补字段**——`Disposition`（接管处置分布）、`OnsetAt`/`FirstCaptionMs`（字幕滞后与端到端延迟）、`EndpointSource`（端点来源）：第 5 版的 §6.1 有指标**没有字段来源**。**§7.2 PR 切片重写**——逐条补上第 5 版引入的新依赖（PR-1 软暂停与 streak、PR-3 取景门与抓帧硬预算、PR-4 能力门与复用条件、PR-6 `Local` 字段与已绑定 beat、PR-7 指纹、PR-8 端点来源与 tick 粒度、PR-10 新字段），并把"只有 PR-6 一处不变式变更"改成**不变式变更清单**（`Local` 由 PR-3/PR-6 共用：PR-3 先落地时本地豁免暂缓、PR-6 合流）。另补 A4×A6 交互与 §7.1 三条新风险。见 §12.5。

## 0. 本文档的验收清单

| # | 验收项 | 判据 |
| --- | --- | --- |
| 1 | 每条借鉴项可定位 | 同时给出上游文件+函数名与本地 `file:line` |
| 2 | 每条借鉴项有可观测后果 | 写明"不做会怎样"，且能落到一个诊断字段或 §6 的某个指标 |
| 3 | 每个 Phase 可执行 | 给出接缝名、测试点、环境变量回滚开关 |
| 4 | 不破坏现行安全合同 | 单决策者（`skydiveActorMu`）、注入锁、epoch/actorGen/observeGen 代次校验、来源白名单、租约、暂停/停止闩、**一拍一动作**全部保留；要放宽的必须显式写成"不变式变更"并配测试 |
| 5 | 明确不借鉴什么 | §10 给出清单与理由 |
| 6 | 上游结论来自源码 | 不以 README 宣传语作为设计依据 |
| 7 | 指标可测 | §6 每个指标都能从计划产出的诊断字段/埋点算出，不依赖人工观察；**算不出来的指标一律删掉，不留"以后再说"** |
| 8 | 测试落点真实存在 | §8 引用的测试文件必须是当前真实路径，或明确标注"新建"；基线数字以 HEAD 为准 |
| 9 | 前后端分工写清 | 凡是落在前端 TypeScript 的逻辑，**不得**假设前端能读进程环境变量；开关只能经既有 Go→前端通道下发 |
| 10 | 接缝时刻写死 | 每个新增接缝都要写明它在调用链里的**相对位置**（派发前/派发后、锁内/锁外），不能只写函数名 |

## 1. 结论摘要

AnyDive 值得借的不是模型能力，而是它在"人和代理共用一台机器"上的工程做法，外加一个本地完全没有的交互形态：**任务进行中问一句只读问题，回答完继续原任务**。

| 级别 | 借鉴项 | 上游证据 | 本地缺口 | 不做的后果 |
| --- | --- | --- | --- | --- |
| P0 | **A1 接管检测**：人还在用电脑就别抢 | `anydive/app/input-guard.js` `actionGuard` / `windowsTyping` | 没有任何"人是否在操作"的检测 | 人打字时 skydive 可能抢鼠标键盘（voice 源已允许 type/key） |
| P0 | **A2 动作效果校验**：看画面而不是信工具 | `app/controls/guard.js` `Guard.after` + `app/freefall/change.js` `diffScore` | 动作后不校验效果，失败靠工具输出字符串 | 工具"成功"但没点中 → 模型反复重试同一动作 |
| P0 | **A3 解码成本**：收缩窗口 + 端点提前识别 | `app/speech.js` `Speech.push` / `transcript` | 每 250ms 重跑一次 6s 尾窗，句尾再整段转写一次 | 每秒说话 4 次 6 秒解码 + 一次整段解码 |
| P0 | **A4 任务中途只读提问并续跑** | `app/pilot/session.js` `ask()` 的 progress / question 两个分支 | 只有内部核对，没有"用户问一句" | 用户问"到哪了"要么被当命令执行，要么无响应 |
| P1 | **A5 说话起始帧当参考帧** | `app/pilot/session.js` `speaking()` | 无参考帧，指代易错位 | "把这个移到右边"可能作用在已变化的界面上 |
| P1 | **A6 本地零模型指令表 + 上下文重复** | `app/commands.js`、`app/shortcuts.js` `LocalCommands` | 只有停/取消两类短语 | 高频指令每次都要截图 + 调模型 |
| P1 | **A7 诊断面板 + 出进程脱敏** | `app/windows/trace-view.js`、`app/freefall/redact.js` | 诊断环已有但前端零调用方 | 线上只能靠 reason 字符串猜是哪一段坏了 |
| P1 | **A8 片段合并窗口** | `app/dictation.js` `flush()` 的 `mergeMs` | 每句独立结算 | 一句话被切成三句 → 三次动作 |
| P1 | **A9 有界记忆降级 + 保留目标句** | `app/pilot/memory.js` `Memory.add` | 只留 6 条结构化记录，无目标句 | 多步任务丢失用户意图 |
| P2 | **A10 批处理动作协议** | `app/pilot/dsl.js` | 一拍一动作 | 模型往返延迟主导语音体验 |
| P2 | **A11 行式 DSL 取代自由 JSON** | `app/pilot/dsl.js` `parse` | 单 JSON 对象 + 字符串切分 | 解析容错与诊断都弱 |
| P2 | **A12 执行模式分级** | `app/input-guard.js` `limits` / `pointerMode` | 单一固定策略 | 无法按"人机共处程度"调节激进程度 |
| P2 | **A13 窗口命中测试** | `app/windows/scope.js` `WindowScope.check` | 只比前台窗口标题 | 点击落点可能根本不在目标窗口上 |
| P2 | **A14 语音输入的确认分级** | `app/freefall/safety.js` `verdict` | voice 源允许 type/key，无分级 | "按回车提交"没有二次确认与回退 |

## 2. 与旧评审文档（对照 MiniSkydive）的差异

`docs/skydive-review-improvement-plan-zh.md`（第 7 版，2026-12-19）里若干结论已被后续代码推翻。**本文以代码为准**，不再把这些列为待办：

| 旧文档结论 | 当前代码 | 证据 |
| --- | --- | --- |
| P0-1「voice 语源是死路径」 | 已上线：voice 决策以 `source: skydiveSourceVoice` 发起，由句尾定稿触发 | `skydive_wake.go:30`、`:1053`、`:1057`；`skydive_partial.go:312` |
| P0-2「partial 无去重 / 无噪声过滤」 | 已有规范化 key 去重与语气词过滤 | `skydive_partial.go:20`（`skydivePartialTextKey`）、`:40`（`skydivePartialTextIsNoise`）；前端镜像 `skydivePartialClock.ts:44`（`skydivePartialTextIsNoise`）、`:62`（`skydiveStopPhrase`） |
| P1-3「partial 整段 O(n²) 重算」 | 已改成 6s 尾窗（不是整段），但**仍是每 250ms 一次解码**，句尾还有一次整段转写 | `skydivePartialClock.ts:5`（250ms）、`:9`（`SKYDIVE_PARTIAL_WINDOW_SECONDS = 6`）、`:25`（`skydivePartialDue`）、`:185`（`windowSeconds`）、`:320-323`（周期解码走 `transcribePcm`） |
| P1-4「差分过敏感、无掩码、无退避」 | 已是 64×36 + \|ΔL\|≥15 容差 + 圆窗/时钟/任务栏掩码 + no-op 退避 | `skydive_diff.go:21-23`（网格与容差）、`:216`（`skydiveBuildDiffMask`）、`:322`（`skydiveDiffTally`）、`:440`（`skydiveDiffFrames`） |
| P1-5「每拍无状态、历史环死状态」 | 已有最近几步结构化上下文（≤6 条 / 360 rune）；32 帧环仍只有诊断侧读 | `skydive_memory.go:23`、`:26`、`:256`；`skydive_diff.go:285` |
| P1-6「三字段字符串核对」 | 已是 JSON 结构化核对；字符串匹配只是回退 | `skydive_wake.go:335`（`skydiveAskCheck`）、`:451`（`skydiveCheckSaysStop` 回退） |
| 「没有 beat 级诊断环」 | 已有 64 条诊断环 + `App.SkydiveDiagnostics()`（**前端零调用方**） | `skydive_memory.go:28`、`:316`、`:340`；绑定 `frontend/wailsjs/go/main/App.js:757` |

因此本文只写还缺的部分。

## 3. 能力对照矩阵

| 能力 | 本地现状 | AnyDive 参照（源码） | 处置 |
| --- | --- | --- | --- |
| 人机共处（接管检测） | 无 | `input-guard.js`：派发前查 physicalClick / typing / 指针位移，命中抛 `Takeover`；`windowsTyping(held, ignored)` **显式忽略代理自己注入的键码** | **A1（P0）** |
| 动作效果确认 | 只看工具输出字符串 `skydiveToolOutFailed`；另有一次模型核对 | `controls/guard.js` `after()`：动作前后各一帧，`diffScore` < 1.5 判定"无可见变化"并拒绝对应 signature（重新观察后清除） | **A2（P0）** |
| 差分度量 | 变化格占比 + \|ΔL\| 容差（答"变没变"） | `freefall/change.js`：96×60 灰度**平均绝对差**（答"变够不够多"） | **A2（P0）**：补幅度指标 |
| 语音解码成本 | 每 250ms 一次 6s 尾窗解码 + 句尾一次整段转写 | `speech.js`：端点前约 280ms 一次提前识别、句尾复用、整段只解码 1~2 次 | **A3（P0）** |
| 片段合并 | 无 | `dictation.js` `flush()`：句尾再等 ~230ms 合并后一段；停词不等 | **A8（P1）** |
| 语音延迟度量 | 无 | `dictation.js`：onset/endpoint/firstCaption/final/merge/total；`pilot/session.js`：p50/p95 汇总 | **A7（P1）** |
| 任务中途提问 | 无 | `pilot/session.js`：progress 分支本地答、question 分支 `tool_choice:"none"` + "No desktop actions"，goal 不变、继续跑 | **A4（P0）** |
| 参考帧 | 无 | `pilot/session.js` `speaking()`：开口瞬间的帧作为 referenceOnly 一并发送 | **A5（P1）** |
| 本地指令表 | 只有停/取消 | `commands.js` / `shortcuts.js`：双语短语表 + 15 秒内"再滚一次/再滚一点"（上游命中即清，只可复用一次） | **A6（P1）** |
| 决策记忆 | 6 条结构化记录，无目标句 | `pilot/memory.js`：30 轮全文，超预算降级为 75 字摘要对 | **A9（P1）** |
| 动作协议 | 单 JSON 对象，一拍一动作 | `pilot/dsl.js`：≤16 行批次，批尾必须 observe | **A10/A11（P2）** |
| 执行模式 | 单一策略 | `input-guard.js` `limits`：autonomous/smart/sensitive/standard/controller，5/5/5/10/16 px | **A12（P2）** |
| 窗口作用域 | 比前台标题 | `windows/scope.js`：边界逐字段相等 + `WindowFromPoint` 命中测试 | **A13（P2）** |
| 输入确认 | `cuHandleType` 兜底付款/密码 | `freefall/safety.js`：deny/confirm 分级 + 跨动作累计 | **A14（P2）** |
| 诊断面 | 64 条环 + 绑定，**无前端** | `windows/trace.js` / `trace-view.js`：实时面板（状态/耗时/被跳过命令/错误行高亮） | **A7（P1）** |
| 脱敏 | 诊断只存结构化字段（无原文） | `freefall/redact.js`：env 密钥、Bearer、api key、JWT、URL userinfo 全打码 | **A7（P1）**：保持"只存结构化"并加测试钉住 |

## 4. 评审发现与借鉴设计

### A1 接管检测：人还在用电脑，就别抢（P0）

**上游做法**。`anydive/app/input-guard.js` 的 `actionGuard()` 返回一个 `check()`，在**每次动作派发前**判定（上游顺序：先 `driver.physicalClick()`，再 `driver.typing()`，再指针位移）：

- `physicalClick()` → `Paused · Mouse click detected`（`watchClicks` 比点击计数）；
- `typing()` → `Paused · Keyboard input detected`。Windows 实现 `windowsTyping(held, ignored)` 扫虚拟键码 8..222（跳过 0xC3–0xDA），**并跳过 `ignored` 里的键码**——那是代理自己注入的键；
- 指针位移超过模式阈值 → `Paused · Pointer moved`（`limits`：smart/autonomous 5px、standard 10px、controller 16px；smart 另有"位移 ≥120px 立即接管""持续移动 300ms 接管""短暂抖动先等 225ms 安静"）。

命中即抛 `Takeover`，当前动作不派发。等待期的复查不在 `input-guard.js` 里，而在执行器 `app/pilot/execute.js` 的 `wait()`：它把等待切成 ≤40ms 的片，每片之后调一次 `check()`。

**本地现状**。skydive 全程没有任何"人是否在操作"的检测：

- 唤醒源之一就是画面变化（`skydive_diff.go` 的 diff wake），而人正在打字时画面本来就在变；
- 提交闸门 `skydiveCommitAction` → `skydiveCommitLocked`（`skydive_wake.go:658` 起）只校验白名单、动作预算、代次、退避、租约、验收占用，**完全不看人**；
- 语音源已允许 `computer_type` / `computer_key`（`skydive_wake.go:103-104`：voice 与空 source 分支 `return true`），即 skydive 会往人正在输入的窗口里打字；
- 仓库里**已有**一个全局输入探针 `systemInputIdleDuration()`（`frontend_input_watch_windows.go:27`，基于 `GetLastInputInfo`），但它的非 Windows 桩返回 **0**（`frontend_input_watch_other.go:12`），语义是"刚刚有输入"而不是"未知"——它是为 WebView2 看门狗设计的"机器是否空闲"，**不能直接用作 skydive 的接管闸门**（否则非 Windows 上会把每一次动作都拦掉）。本设计因此**不复用**它，而是另立一个语义明确的探针（见下）。

**后果**。人在 Excel 里写东西，skydive 因画面变化醒来，往同一个窗口点击或打字。人机无法共处——这是本次借鉴里唯一一个"不做就等于有事故风险"的项。

**借鉴设计**（新增 `guiapp/skydive_takeover_windows.go`（`//go:build windows`）+ `guiapp/skydive_takeover_other.go`（`//go:build !windows`））：

1. **探测缝**：

   ```go
   // skydiveHumanInputProbe reports whether a physical key or mouse button is
   // currently held, plus the pointer position. ok=false means "unknown"
   // (the non-Windows stub) and must never block an action.
   var skydiveHumanInputProbe = func() (keysHeld bool, buttonHeld bool, x, y int, ok bool)
   ```

   - `keysHeld`：扫 `GetAsyncKeyState` 8..222（跳过 0xC3–0xDA，与上游同口径）。**取位语义必须写死（第 5 版新增）**：`GetAsyncKeyState` 的**低位 0x01 = 当前处于按下**，**高位 0x02 = 上次调用以来曾按下**（边沿）。硬接管只认**低位**（当前按住）——上游的 `held(vk) < 0` 写法其语义取决于上游库的返回约定，**本地不直接照搬**；若误用高位语义，两次轮询之间"敲过又松开"的键会被算成接管，再叠加接管处置的代价会被放大；
   - `buttonHeld`：`GetAsyncKeyState(VK_LBUTTON / VK_RBUTTON)`；
   - 指针：`GetCursorPos`；
   - 非 Windows 桩返回 `ok=false` → **永不拦截**。

2. **必须排除 skydive 自己的注入（第 3 版新增）**。本地输入模拟器走 `SendInput`（`corelib/guiautomation/input_windows.go:24`、`:171`、`:253`），而 **SendInput 合成的按键会更新异步键态**，`GetAsyncKeyState` 分不出"人按的"和"代理按的"。上游正是为此保留 `ignored` 集合（`input-guard.js`：`if (!ignored?.has(vk) && held(vk) < 0) return true;`）。本地照做：

   - 新增 `skydiveInjectedKeys`（键码 → 计数），**登记点必须在派发接缝上，而不是工具处理器内部（第 4 版更正）**。第 3 版写"在 `cuHandleType`（`guiapp/tools_computer_use.go:2300`）/`cuHandleKey`（`:2472`）注入前登记"有两处问题：①`cuHandleType`/`cuHandleKey` 是**全应用共用**的 computer_use 工具处理器，skydive 的自我豁免逻辑写进通用工具层，会把"是谁注入的"这件事在别的调用方之间搅浑；②更关键——**闸门在派发之前判定**，而派发发生在 `skydiveCommitLocked` 内的 `skydiveRunToolWithEntered(...)`（`skydive_wake.go:736-742`），**那时注入已经发生完了**。真正需要豁免的是"**skydive 正在注入、键处于按下态**"这一瞬间，因此登记应当**包住派发动作本身**：
     - 进入派发前，根据本次动作推导"会按下哪些键"（`computer_type` 的字符键、`computer_key` 的组合键、鼠标键同理），把这些键码登记进 `skydiveInjectedKeys`（键码 → 计数）；
     - 派发返回后逐个销号。
     - 判定时（派发**之前**）跳过集合内的键码 ⇒ **硬接管只认物理输入**；
     - 若不做这个排除，skydive 自己的 `computer_type` / `computer_key` 会把自己判成"人在打字"，造成自伤式接管（最隐蔽的一种自伤：一旦发生，skydive 会在每次输入后自我中止）。
     - **这套集合在"只认当前按下"语义下作用有限（第 5 版补）**：探针在**派发之前**跑，而 skydive 自己的注入发生在派发**之中**（派发返回时按键已松开）⇒ 常态下集合是空的。它的价值是**兜底**：上一次派发若**仍在进行**（例如 `computer_type` 的分块打字尚未结束、注入键仍处于按下态），探针会误判成"人在打字"。因此集合必须**可被探针查询**（不是只在派发窗口内短暂存在），且**登记的键在注销前都要参与判定**。
     - 归属：本集合是 **skydive 私有**的，应放在 `guiapp/skydive_*.go` 一侧（例如包住 `skydiveRunToolWithEntered` 的调用点，或在 `skydiveDispatchTool`（`skydive_wake.go:904`）内），**不写进 `corelib/guiautomation`**（那是全应用输入层，不该知道 skydive）。

3. **锚点（第 4 版更正：锚点不能取在"观察时"）**：观察时刻的指针位置**不可用**——观察（`skydiveObserveForWake`，`skydive_wake.go:118` 起）发生在**模型决策之前**，而模型决策与派发之间可能隔着数秒；人在此期间正常移动鼠标是**常态**，用"观察位置 vs 派发位置"做差会把**正常使用**判成接管。
   正确锚点：**skydive 自己上一次移动指针之后的位置**（即代理已知的光标位置），派发前再取一次当前指针位置做差。实现上：每次代理派发**会移动指针**的工具后（`computer_click` / `computer_drag` / `computer_scroll_into_view`），记录一次 `GetCursorPos` 作为新的基线；派发前取当前指针与该基线比较。差值 > `skydiveTakeoverMovePx`（默认 8）⇒ 软接管。这样差值只反映"**人**在两次代理动作之间动了鼠标"，不会把模型思考期的人手正常活动算进来。
   补充：注入鼠标动作本身会短暂移动指针，基线必须在**该次注入完成之后**再取。**第 5 版补：会话刚开始（或刚解除武装）时还没有指针基线**——第一次探针**只记录基线、不做位移判定**，否则首判必然超出阈值、直接误报接管。

4. **判定位置（第 5 版更正：必须在解锁之后、派发之前，否则自死锁）**：提交闸门内、**`skydiveRT.mu.Unlock()` 之后（`skydive_wake.go:736`）、`skydiveRunToolWithEntered` 派发之前（`:737`）**，只对会动前台的工具生效（`skydiveMovesForeground`，`skydive_wake.go:580`）。**为什么不能写在锁内**：接管后的处置（无论 disarm 还是软暂停）都要**再次取 `skydiveRT.mu`**（`skydiveDisarmCore`，`skydive.go:706-707`；`App.SkydivePause`，`:816`），而 Go 的 `sync.Mutex` **不可重入**——在 `skydiveCommitLocked` 持锁期间调用会**自死锁**（该函数全程持锁直到 `:736` 才 Unlock）。A2 的两次抓帧同理（见 A2 落点）。

   - `keysHeld || buttonHeld` → **硬接管**：拒绝动作，原因 `human_takeover`（判定发生在**派发之前**，此时 `skydiveInjectedKeys` 为空或只含上一次派发残留，物理键判定可靠）。**接管后的处置见下一条（第 5 版更正）。**
   - 指针位移 > `skydiveTakeoverMovePx`（默认 8） → **软接管**：拒绝本次动作、保留武装，原因 `pointer_moved`；
   - 观察后前台窗口变了 → 沿用既有的 `foreground window changed` 拒绝（检查在 `computer_use_capture.go:441`，拒绝文案在 `:447`），不重复实现。
   - **接管后的处置（第 5 版更正："硬接管 = 解除武装"代价不对称）**：上游 AnyDive 命中接管时**只是 Paused**（`input-guard.js`：`Paused · Keyboard input detected`），**不结束会话**；第 4 版映射成 disarm，而 disarm 是**终态**——`skydiveDisarmWithReason`（`skydive.go:774`）→ `skydiveDisarmCore`，会话停止、麦克风停止，用户必须重新点按才 Armed。代价**不对称**：误判一次（用户只是碰了下鼠标、或按住一个修饰键）代价 = 整轮会话报废；上游同一场景代价 = 暂停几秒后自动恢复。
     本地**已有**对应的软暂停机制：`skydiveRT.pausedUntil` + `skydivePausedLocked`（`skydive.go:254`、`:498`）与 `App.SkydivePause(seconds)`（`:815`，**那是用户主动暂停的语义，接管路径不复用它，见下**）——它"保持武装与麦克风，只丢弃期间的决策"，正对上上游的 Paused 语义；提交闸门的第一道检查就是它（`skydive_wake.go:697`）。
     **建议映射（第 5 版）**：硬接管 → **软暂停**（复用 `skydiveRT.pausedUntil`，默认时长短且可配）+ 既有状态漏斗提示；**连续多次**硬接管才升级为 disarm。这条路径**不需要新增任何前端状态**——工作卡片本来就读 `skydive.phase`（前端 `SkydiveWorkWindow.tsx`）。
     **接管路径不直接调用 `App.SkydivePause`（第 5 版补）**：该方法除了设 `pausedUntil`（`:827`），还会 `skydiveCancelForControlLocked()`（`:828`）、清 `pendingWake`（`:829`）、清 `utterance`/`utteranceAt`（`:830-831`）、`skydiveResetPartialsLocked()`（`:832`），并且需要 `*App`——那是**用户主动暂停**的语义（丢掉在途语音）。接管语义要窄得多：只应**拒绝本次动作 + 设置 `pausedUntil` + 写诊断/发状态**，**不动在途语音**（人被接管时，语音多半就是他自己的讲话，更不该被当成指令丢掉）。实现上因此**直接写 `skydiveRT.pausedUntil`**（与提交闸门里 `skydivePausedLocked`（`skydive.go:498`）同一把锁下取/写），并**只写一条诊断条目**：`Phase:"control"` + `Reason:"human_takeover"`/`"pointer_moved"` + `Disposition:"pause"`/`"disarm"`（第 6 版更正：**不另写** `Phase:"pause"` 条目——否则同一次接管在诊断环里出现两条，§6.1 的"处置分布"会重复计数、而既有 `pause` 条目的 reason 是 `paused` 也分不出是不是接管）；但**状态负载照发**（`skydiveEmitStatusPayload`，`skydive.go:837`），工作卡片仍能显示"已暂停"。
     **参数与升级规则（第 5 版补）**：软暂停时长默认 5s（`MACLAW_SKYDIVE_TAKEOVER_PAUSE=5`）；连续硬接管计数 `takeoverStreak`（上限 `MACLAW_SKYDIVE_TAKEOVER_MAX=3`）达到上限才升级 disarm，计数在一次成功的决策后清零。
     **若产品坚持硬接管即 disarm**，必须补两项：①接管后**不自动重武装**（避免与"人还在用电脑"的判定打架）；②工作卡片给出"已停止，请重新点按"的明确提示，同样走既有状态漏斗，否则用户会以为 skydive 崩了。

5. **语源口径**：所有语源统一适用（wake / partial / voice）。上游没有 partial 路径，这是本地必须自己定的：**partial 也会点击**（`skydive_wake.go:97-101` 允许 click），所以 partial 的 click 同样要过接管检查。

6. **提示通道**：接管提示只能走**既有状态漏斗** `skydiveEmitStatusPayload` → `skydiveWorkWindowSyncStatus`（单串行队列、按意图去重、复查 `skydiveRT.armed`、由 `WindowRuntimeReady` 门控）。工作卡片是**只读 HUD**（`WS_EX_TRANSPARENT` 穿透、卡片不渲染任何交互控件），不能承接交互，只能显示一句话。
   - **暂停态已经有现成的提示通道**：软暂停走 `App.SkydivePause` → `skydiveDiagRecord(Phase:"pause", Reason:"paused")` → `skydiveEmitStatusPayload`（`skydive.go:829-834`），工作卡片已有 `phase` 概念（前端 `SkydiveWorkWindow.tsx` 读 `skydive.phase`）。因此"接管 → 软暂停"**不需要新增任何前端状态**，只需把接管事件映射到既有 pause 通道；这比"disarm + 新提示文案"改动面小得多。

7. **回滚**：`MACLAW_SKYDIVE_TAKEOVER=off`。沿用既有环境变量回滚口径（`MACLAW_SKYDIVE_VOICE=off`、`MACLAW_SKYDIVE_DIFF=legacy`），**不新增 Go 配置字段**，规避 `PatchConfigFields` 守卫。

8. **诊断**：命中写 `Phase:"control"`、`Reason:"human_takeover"/"pointer_moved"` 进诊断环（`skydive_memory.go:311`），并记录**接管瞬间的输入活跃度**（见 §6.1 的口径修订）。

**测试**（新建 `guiapp/skydive_takeover_test.go`）：替换探测缝后断言——物理按键按下时动作未派发（`out==""` 且调用计数 0）；**skydive 自己注入的键码不触发接管**（把该 vk 放进 `skydiveInjectedKeys` 后断言放行）；指针位移超阈值拒绝；位移在阈值内放行；`ok=false` 不拦截；非 Windows 桩不拦截；诊断环出现对应 reason；**硬接管后进入软暂停（`skydiveRT.armed` 仍为 true、`pausedUntil` 被设置），连续多次硬接管才升级为 disarm**；既有 `foreground window changed` 路径不受影响。

**风险与缓解**。误报：人只是碰了一下鼠标就被抢断。缓解三条——硬接管只认"物理键/按钮**当前处于按下状态**"；指针位移默认阈值放宽到 8px；阈值与开关可环境变量覆盖。

### A2 动作效果校验：别信"工具说成功"，看画面（P0）

**上游做法**。`app/controls/guard.js` 的 `Guard.after(step)`：每个改动性动作后再抓一帧，与动作前的缩略图算 `diffScore`（`app/freefall/change.js`：96×60 灰度**平均绝对差**，阈值 1.5）：

- < 1.5 → 返回 `"No visible change. Inspect the next image. Do not repeat this input or assume it worked."`，并置 `unverified`/`retry`——**下一次同样的 signature 直接拒**（`"Paused · That action had no visible effect."`）；
- 同一 signature 连做 ≥2 次而画面无进展 → `"Paused · Repeated input without screen progress."`；
- ≥ 阈值 → `"The screen changed. Check the result in the new image before continuing."`；
- 关键细节：**重新观察会清掉这些标记**（`observePixels` 清 `cached/repeated/retry/attempt`），所以"无效果"不是永久记账，而是"在下一次观察前有效"。

**本地现状**。

- 有差分，但只用来"要不要唤醒"：64×36 网格（`skydive_diff.go:21-22`）、\|ΔL\|≥15 容差（`:23`）、统计**变化格占比**（`skydiveDiffTally` `:322`、`skydiveDiffFrames` `:440`）；
- 动作之后**不校验效果**。失败判定靠工具输出字符串（`skydiveToolOutFailed`，`skydive_wake.go:606`），完成与否靠一次额外模型核对（`skydiveAskCheck`，`:335`）；
- 防重复的两道守卫都**不看画面是否变化**：`skydiveRepeatsLastSig`（`:486`，在 `:677` 判定）匹配的是 `lastAction` **或 `recentSigs` 里的任意一条**（最多 6 条，每次成功都追加，`skydive_memory.go:192`）；以及失败签名计数（`skydiveRepeatedFailedSig`）。

**后果**。工具返回成功但实际没点中（点到别的控件、焦点没进去、坐标偏了）时，模型拿到的信息是"成功"，于是再点一次同样的地方——无限循环且每次都烧一次模型调用。

**借鉴设计**：

1. **补一个幅度指标**。在现有 64×36 网格上加 `skydiveGridMeanAbsDiff(prev, next, prevMask, nextMask []byte) float64`（仅统计未被掩码的格子，0..255）。**签名要跟既有 `skydiveDiffTally` 对齐（第 5 版更正）**：既有实现是 `skydiveDiffTally(prev, next, prevMask, nextMask)`（`skydive_diff.go:322`）——**两份掩码，不是一份**。因为 `skydiveBuildDiffMask`（`:216`）依赖**每帧自己的 meta**（裁剪标题、屏幕几何），前后两帧若来自不同窗口/尺寸，掩码本身就不同；共用一份会拿后帧的裁剪几何去遮前帧的格子，掩错区域。判定规则也随之定死：**某格只要被任一帧的掩码排除，就不参与统计**（与 `skydiveDiffTally` 的 `skydiveMaskedAt(prevMask, i) || skydiveMaskedAt(nextMask, i)` 口径一致，`skydive_diff.go:317-319`）。理由：现有"变化格占比"答"变没变"（适合唤醒判定），A2 需要"变够不够多"（适合效果判定），两个指标互补而非替换。

2. **抓帧合同**（本项最容易做错的地方，第 2、3 版两次加严）：

   - **前后帧必须由提交路径自己在同一接缝抓取**：`skydiveCaptureFrame`（`skydive_diff.go:83`，测试可替换）。**不能**直接取帧环 `skydiveRT.frames` 的最新一张——diff 循环每 120ms 抓一次（并在退避时降到 400/800/1000ms，`skydive_diff.go:36`、`:44-46`），动作派发到后帧抓取之间它很可能已经抓到了"动作之后"的帧，于是前后都是后帧 → 永远判 unchanged → 下一拍把同一个 signature 拒掉。
   - **前后帧必须同源、且各自套自己的掩码**：两次都用**同一个** `skydiveCaptureFrame`（`skydive_diff.go:83`），每帧各自算一份 `skydiveBuildDiffMask`（`skydive_diff.go:216`，遮圆窗/时钟/任务栏），比较时**两份掩码一起生效**（见第 1 点的签名说明）。**两次必须落在同一条内部路径上**（同为 GDI 缩略图或同为 PNG）——两条路径的降采样方式不同，混用会让差值带上算法噪声。meta 未知（掩码为 nil）时**放弃比较**，记 `effect_unknown`，不猜。**两帧取景不一致时同样放弃比较（第 5 版新增）**：掩码由**每帧自己的 meta** 决定（`skydiveBuildDiffMask` 用 `meta.CropTitle` 选分支、用该帧的 `OriginX/OriginY/Width/Height` 把圆窗矩形投影到格子上，`skydive_diff.go:216`、`:266-269`），而裁剪矩形来自**前台窗口**（`computer_use_capture.go:146-171`）。所以"点击导致前台窗口变化"（打开链接、切任务栏）会让前后两帧的 64×36 网格**索引到不同的屏幕区域**——逐帧掩码也救不了：**两帧的 `OriginX/OriginY/Width/Height` 不一致就判 `effect_unknown`、不做比较**（圆窗矩形只有一份屏幕坐标快照，要落到两个不同 crop 上必须各投影一次）。这不影响"点击同一窗口内控件"这一主场景，但必须写进实现，否则最常见的误判来源会被漏掉。
   - **浮层排除必须是引用计数，不能是开关**：`skydiveHideCircleWindow`（`skydive_circle_windows.go:38`）在已隐藏时是空操作且**不记录状态**，`skydiveShowCircleWindow`（`:51`）只要圆窗"已放置"就显示——**不管是谁藏的**。两条"藏→抓→显"序列交错时：一方在另一方抓帧途中把圆环显示出来（像素进帧 → 差值虚高；若圆窗尚未"放置"，它也不在掩码里）；以及 `skydiveApplyRefresh` 藏起来的圆环被另一条序列复活。工作卡片稍好（`skydiveHideWorkCardForScreenWork`/`Restore`，`skydive_work_window.go:385`/`:396`，依据逻辑态 `skydiveWorkCardShown`），但仍有"已排队未执行"的窗口。
   - **两条抓帧路径的浮层处理并不相同（第 4 版补正，本项最容易漏）**：`skydiveCaptureFrame`（`skydive_diff.go:83`）**优先走 GDI 缩略图路径** `captureComputerUseThumb`（`computer_use_capture.go:146`），而该路径**既不藏圆窗也不藏工作卡片**；真正做隐藏的是 PNG 路径 `captureComputerUseScreen`（`:79`，隐藏动作在 `:80-95`）。差分循环另有自己的包装 `skydiveReadForeground`（`skydive_diff.go:184`），它**只藏圆窗**（`:192`/`:196`），**不藏工作卡片**。因此：排除器必须**同时覆盖缩略图路径与 PNG 路径**，且**把工作卡片纳入**（否则工作卡片浮在主窗口上、主窗口恰为前台时，卡片像素会进帧，判定恒为 changed）。"优先 GDI 缩略图"这一优化与"必须藏浮层"直接冲突——**排除器要包住的是 `skydiveCaptureFrame` 这个函数本身**，而不是它内部选中的某条路径。
     设计：把"藏/显"改成**引用计数的浮层排除器**（例如 `skydiveCaptureExclusion`：0→1 时真正藏，1→0 时恢复），**diff 循环、PNG 抓帧路径、提交路径的效果校验三处共用**；"谁藏的谁恢复"（进入时已是排除态则不重复藏）；圆窗矩形在**藏的那一刻**快照，供掩码使用。
   - **串行化**：再加一把互斥量，保证"藏→抓→显"不交错。diff 循环每 120ms 一次 GDI 抓帧，互斥等待可忽略。这是对既有 diff 循环的一处小改动，**必须单独成 PR 并回归差分相关测试**。
   - **位置（第 4 版重写：第 3 版把"前后帧"都放在提交成功之后，是不可实现的）**：效果校验需要**动作前**一帧与**动作后**一帧，而提交闸门内的顺序是"校验 → 派发 → 记账"（`skydiveCommitLocked`，`skydive_wake.go:695`：`skydiveRT.mu.Unlock()` → `skydiveRunToolWithEntered(...)` 派发（`:737-742`）→ `success` 判定（`:743`）→ 记账 `lastAction = sig`（`:760`）/`beat.actions++`（`:762-763`））。若把前后帧都放在 `skydiveCommitLocked` **返回之后**再抓，两帧都晚于派发，"前帧"里已经含有动作效果 ⇒ 前后必然几乎相同 ⇒ **永远判 unchanged、永远不触发拒答**，A2 形同虚设。
     正确落点（分列派发两侧）：
     - **前帧**：在 `skydiveCommitLocked` 内、**所有前置校验通过之后、`skydiveRunToolWithEntered` 派发之前**抓（即 `:736` 的 `skydiveRT.mu.Unlock()` **之后**、`:737` 派发**之前**；`:735` 是 `inFlightTools++`）。此时 `skydiveRT.mu` 已释放，抓帧不会与提交锁死锁；这一帧是动作前的真实画面。
     - **后帧**：在派发返回、`success` 判定之后抓（`:743` 之后）。
     - **后帧写回前必须复核代次**：派发期间可能落地一次 stop/解除武装，既有代码已经处理过这件事——`skydive_wake.go:753-759` 在派发后重新检查 `!skydiveRT.armed || beat.epoch != beat.epoch` 并放弃写入陈旧动作。效果判定必须**复用同一模式**：epoch 变了或已解除武装时，后帧结果**只作诊断、不写无效果名单、不解除武装**。
     - 失败动作（`success == false`）不做效果校验；只校验会移动前台的工具（`skydiveMovesForeground`，`:580`），与既有记账口径一致。
     - 成本：每个成功动作多**两次**抓帧（GDI 路径，无 PNG/base64 往返）+ 两次降采样 + 一次均值差。**注意这两次抓帧都发生在输入注入锁内**：`skydiveCommitAction` 用 `skydiveInjectEnter`/`skydiveInjectLeave` 包住整个 `skydiveCommitLocked`（`skydive_wake.go:680`/`:682`），而注入锁是**全局**的——抓帧耗时（§5 写的 300ms 超时 × 2）会被算进"全局禁止注入"的窗口，可能挡住用户自己的输入。**抓帧与两层锁的关系（第 5 版定稿）**：抓帧**在注入锁内**（`skydiveInjectEnter` `:680` → `Leave` `:682`），但**必须在 `skydiveRT.mu` 锁外**（`:736` 之后）——这两条锁的层级不能混。本计划**不改注入锁的覆盖范围**（那会让 diff 循环、PNG 路径、提交路径三处的浮层排除与输入注入互相穿插，风险大于收益，属独立 PR），而是**给抓帧定硬预算**：单帧 ≤150ms、前后两帧合计 ≤300ms，**超预算即判 `effect_unknown`、放弃本次效果校验**（绝不因抓帧慢而挡住用户输入）。

3. **判定与后果**（阈值 `skydiveEffectThreshold`，默认 2.0 平均绝对差；**必须先按 §6.2 标定**，上游的 1.5 是在 96×60 全屏上得到的，不能照搬）：

   - ≥ 阈值 → 记 `effect:changed`；
   - < 阈值 → 记 `effect:unchanged`，并把该 signature 计入"无效果"名单；**下一次同 signature 直接拒**。
   - **这条"下一次同 signature 直接拒"并不是新增能力，必须写清它与既有守卫的关系（第 4 版更正）**：`skydiveRepeatsLastSig`（`skydive_wake.go:486`，判定点 `:677`）**已经**在提交闸门里拒绝"与 `lastAction` 或 `recentSigs` 任意一条相同"的 signature（`recentSigs` 最多 6 条，`skydive_memory.go:192` 每次成功都追加）。也就是说：**模型在一次无效果动作之后若再发同一个 signature，今天就会被拒**。A2 的增量因此不是"多一条拒答路径"，而是三点：①把拒绝**提前到第一次**无效果之后（上游是"下一次同样的 signature 直接拒"，语义相同）；②拒绝时给出**可观测的 reason**（既有 `skydiveRepeatsLastSig` 分支 `:677` 直接 `return "", false`，**不写 reason**，诊断环里看不出为什么被拒）；③把"画面没变"这个事实**喂给模型**让它自己换招，而不是靠守卫替它猜。
   - **无效果名单必须与 `failedSigs` 分开，不能塞进同一张表**：`skydiveRecordBeatOutcome`（`skydive_memory.go:167`）在成功时执行 `delete(skydiveRT.failedSigs, sig)`（`:193`），在失败时 `failedSigs[sig]++`（`:201`）。"无效果"是一个**成功但没变化**的动作，塞进 `failedSigs` 会被下一次成功立刻抹掉，语义也错位。设计：新增独立容器（如 `skydiveRT.noEffectSigs`，带计数与"最近一次无效果的 signature"），单独判定、单独写 reason，**不复用也不修改** `skydiveRepeatedFailedSig` 的既有语义（`failedSigs[sig] >= 2` 仍只表示"工具连续失败两次"）。
   - **"无效果拒答"只作用于模型发起的动作**（不变式边界，第 3 版写死）：A6 的本地指令是**用户明确要求的**——"再向下滚动一次"在页面底部没有可见变化是正常结果；若照搬拒答规则，用户会被自己的指令锁死。因此"无效果"名单**豁免本地指令表命中的动作**（A6 已对重复守卫做了同类豁免，两处豁免必须同口径）：本地指令照常执行、照常记 `effect:unchanged`，连续 N 次（默认 3）无变化时只在工作卡片给一句提示，**不拒答、不解除武装**。
   - **用户动作的无效果绝不解除武装**："连续 2 次 unchanged → 解除武装"只对模型发起的动作生效。否则两次合法的用户滚动就能把整个会话解除掉。
   - **重新观察后清除无效果标记**（对标上游 `observePixels`/`after` 清 `retry/repeated`）：标记是"在下一次观察前有效"，不是永久记账。
   - **"重新观察"必须绑定到具体的观察事件，不能绑 `observeGen`（第 4 版更正，两条硬伤）**：①**提交成功路径自己就会 `observeGen++`**（`skydive_wake.go:779`，注释写明"The committed action produced a newer frame for this actor"）——若把清除条件写成"`observeGen` 变了就清"，那么**每一次成功动作都会把刚写下的无效果标记清掉**，标记永远活不到下一拍，A2 等于没做。②既有 `observeGen` 的语义是"观察代次"，而 `skydiveMarkWakeObserved`（`skydive.go:119`）与提交成功路径**都**会 bump 它，无法区分"模型重新观察了"与"我们刚做完一个动作"。设计：另立一个**只由模型主动观察触发**的计数（例如 `skydiveRT.observeRound`，仅在新的 `skydiveObserveForWake` 成功返回时自增），无效果标记记录创建时的 `observeRound`；新一轮观察后 `observeRound` 变化 → 标记失效。这样才与上游"重新观察才清"的语义对齐。

4. **把结论喂给模型**。下一拍 prompt 里加一条事实："上一个动作之后画面没有可见变化"，落在 `skydiveRecentBeatsPrompt`（`skydive_memory.go:256`）里，**必须计入既有的 360 rune 预算**（`:26`）与 6 条上限（`:23`）。

5. **成本与失败处理**。每个成功动作多两次缩略图抓帧（GDI 路径，无 PNG/base64 往返）+ 两次降采样 + 一次均值差。抓帧失败或超时（300ms）→ `effect_unknown`，不阻塞动作结果。

**测试**（新建 `guiapp/skydive_effect_test.go`）：用可控的假帧序列断言——变化足够 → `changed`；无变化 → `unchanged` 且同 signature 下一次被拒；**本地指令命中时不被拒**；**用户动作连续无变化不解除武装**（模型动作才解除）；重新观察后无效果标记被清；掩码缺失 → `effect_unknown` 且不产生误判；**并发帧环污染场景**：帧环里已有"动作后"帧时，前后帧仍取自提交路径自己的抓帧，判定不误判为 unchanged；**浮层排除交错场景**：两条藏/显序列交错时，帧里不出现圆环像素；效果事实进入下一拍 prompt 且不超 360 rune。

**第 4 版新增断言（前三项是本轮修掉的硬伤，必须有测试钉住）**：
1. **前后帧时机**：假抓帧序列记录调用顺序，断言**前帧在派发之前**抓到、后帧在派发之后抓到——即 `skydiveToolDispatch` 被调用时，前帧已经就位。若实现把两帧都放在派发之后，本断言失败。
2. **代次复核**：派发期间解除武装（epoch 变化）时，后帧**不得**写入无效果名单、**不得**解除武装，只写诊断（对齐既有 `skydive_wake.go:753-759` 的行为）。
3. **清除点不是 `observeGen`**：一次**成功**动作（会 `observeGen++`，`:779`）之后，无效果标记**仍然有效**；只有新一轮**模型观察**（新的 `observeRound`）才让它失效。
4. **无效果名单与 `failedSigs` 隔离**：一次"成功但无效果"的动作**不得**增加 `failedSigs`；随后该 signature 的一次**成功**动作也**不得**因此被 `skydiveRepeatedFailedSig` 拒绝（既有语义：只有工具连续失败两次才拒）。
5. **缩略图路径也要藏浮层**：假抓帧走 `captureComputerUseThumb` 路径时，帧里同样不得出现圆环/工作卡片像素。

### A3 解码成本：收缩窗口 + 端点提前识别（P0）

> **版本说明**。第 1 版写"一句只解码一次"、验收门"≤2 次/句"；第 2 版改成"解码音频秒数 ÷ 语音秒数 ≤2×"。两版都不可达：live partial 路径本来就要每 250ms 喂一次字幕与投机动作（`skydivePartialClock.ts:5`、`:25`、`:320-323`），周期解码没有被关掉。本版给出**可测**的替代门，并写明推导。（**第 4 版更正**：门按端点来源分开——本地端点有前端 RMS 与后端 Silero VAD 两条，只有 RMS 路径存在"提前识别"的可能，见下文 A3 第 2 点。）

**上游做法**。`app/speech.js` 的 `Speech.push(bytes)`（40ms 一块）：

- 连续 4 块响 → 开始说话（保留最多 14 块 ≈560ms 的**前导音频**）；
- 静音计数到 `pauseBlocks - 7` 时触发一次 `prepare()` + **提前识别**（本地识别模式 13 块 ⇒ 端点 520ms，提前识别在 240ms 静音处 ⇒ **实际提前量约 280ms**）：若音频 ≤150 块（6s）且尝试 <2 次，就把这段喂给识别器，结果挂在 `this.pending`；
- 说话继续 → 丢弃挂起结果；句尾 → `transcript(audio, signal, pending)` **优先复用挂起结果**，没有才整段识别。

**本地现状**。

- 周期解码：每 250ms 把当前缓冲的**最后 6 秒**（`windowSeconds`，默认 `SKYDIVE_PARTIAL_WINDOW_SECONDS = 6`，`skydivePartialClock.ts:9`、`:185`）重新编码后送 `transcribePcm` → SenseVoice 整段解码（`:320-323`）；
- 句尾转写：端点到达后 `finalizeEndpoint` 对**整句缓冲**再转写一次（注释明写 "the endpoint path below still transcribes the whole buffer for finish"）；
- 也就是说：句长 T 秒 ⇒ 约 4T 次 6 秒解码 + 1 次 T 秒整段解码。**单次最贵的一跳正是句尾那次整段转写。**

**后果**。CPU 与尾延迟随说话时长线性上升；长句尾声明显拖沓。

**借鉴设计**：

1. **杠杆一：周期解码的窗口按需收缩**。partial 只需要"最近这一句"，6 秒窗口在长句里反复重算同一段内容。把周期解码窗口从 6s 降到 **2s**。副作用：ASR 对超短/破碎输入的容错下降（6s 窗口能兜住一句被切碎的话，2s 不能）——**因此窗口长度要参与标定**（§6.2）。
   - **落点与回滚（第 4 版更正：前端读不到环境变量）**：窗口长度的**唯一真源**是 Go 侧 `App.SkydivePartialConfig()`（`skydive_asr.go:127`）返回的 `window_seconds`——它现在硬编码 `6`（`:133`），前端 `skydivePartialClock.ts` 在启动时通过 `skydiveBinding('SkydivePartialConfig')` 取回（`:544` 绑定、`:555`/`:557` 消费），并优先于本地常量 `SKYDIVE_PARTIAL_WINDOW_SECONDS = 6`（`:9`，仅在绑定缺失时兜底，`:185`）。所以：
     - **改 2s 只需改 Go 侧那一处常量**（`skydive_asr.go:133`），前端无需改动即生效；
     - **回滚开关必须放在 Go 侧**（如 `MACLAW_SKYDIVE_PARTIAL_WINDOW=6`），由 `SkydivePartialConfig` 读环境变量后下发——**前端 TypeScript 无法读取进程环境变量**（浏览器沙箱里没有 `process.env`）。第 3 版写的"可用环境变量调"若理解为前端读 env，是不可实现的；同理，A3/A8 的一切开关都必须经由 Go→前端的既有通道下发（`SkydivePartialConfig` 返回的 map，或 A7 的上报方法）。
     - **既有先例**：`MACLAW_SKYDIVE_PARTIAL_FULL=1` 正是这样回滚到旧整段 WAV 路径的（`skydive_asr.go:128-129`），前端 `use_pcm=false` 分支随之关闭窗口化（`:320`）。新开关应沿用这一模式。
     - **开关的落地字段（第 5 版补；第 0 验收项 9 要求钉住通道）**：`App.SkydivePartialConfig()` 返回的 map 增加两个键——`early_asr`（bool，A3 提前识别）、`merge_ms`（int，A8 合并窗；0 = 关闭），Go 侧分别读 `MACLAW_SKYDIVE_EARLY_ASR` 与 `MACLAW_SKYDIVE_MERGE`；窗口长度由 `MACLAW_SKYDIVE_PARTIAL_WINDOW` 控制（默认 6 = 现状）。**前端只消费这个 map，不各自读 env。**
2. **杠杆二：端点前的提前识别 + 句尾复用**。在 `skydivePartialClock.ts` 里，当静音累计距端点还差约 200–280ms 时，对当前缓冲发起**一次**识别并存 `pendingEarly`；句尾若 `pendingEarly` 已 resolve 且非空 → 直接复用，**取消那次整段转写**；期间若检测到说话恢复 → 丢弃 `pendingEarly`。
   - **落点（第 4 版补正：本地没有"端点前 280ms"这个时刻）**：上游的提前量来自它自己的**静音块计数**（`pauseBlocks - 7`）；本地的端点有两个来源——前端 RMS 静音阈值（`SKYDIVE_VAD_SILENCE_MS = 800`，`skydivePartialClock.ts:11`、`:182`）与**后端 Silero VAD**（`SkydiveVADFeed` 返回 `ended` → `clock.noteSpeechEnd()`，`:574` → `:366`）。后端 VAD 路径**没有**"静音块计数"这种可预测的提前量。因此本地只能：
     - 在**前端 RMS 静音**这条路径上，按本地自己的静音累计量估算"距端点约 200–280ms"（RMS 阈值 800ms ⇒ 触发点约 520–600ms 静音处）发起提前识别；
     - **后端 VAD 触发的端点无法提前**（它只在端点到达时才通知），这条路径**保留整段转写**，计入"兜底"。
     - 结论：**"句尾整段转写 = 0"这个门必须按端点来源分别统计**（前端 RMS 端点 vs 后端 VAD 端点），不能笼统要求 0。§6.1 的口径相应改为"**RMS 端点**的整段转写次数 = 0；VAD 端点允许兜底"。
   - **整段转写的真实入口（第 4 版补正）**：本地句尾转写走的是 `finalizeEndpoint` 里的 `handlers.transcribe(wav)`（`skydivePartialClock.ts:239` 起，其中 `:255` 调 `transcribe`），而**周期解码**走的是 `handlers.transcribePcm`（`:320-323`，仅在 `use_pcm` 为真时启用）。两者是**不同的 Go 入口**：前者 → `TranscribeAudioBase64`（`app_asr_transcribe.go:328`），后者 → `SkydiveTranscribePCM`（`skydive_asr.go:85`）。因此"取消那次整段转写"必须作用在 **`finalizeEndpoint` 的 `handlers.transcribe` 调用**上，不能指望复用 partial 的 PCM 结果（那是另一个入口、另一个 reqId 代次机制）。
   - **reqId 代次（第 4 版补正）**：`SkydiveTranscribePCM` 用 `skydivePartialReqSeq` 做"新请求作废旧请求"（`skydive_asr.go:99-107`，`:118` 再查一次）。提前识别若也走 PCM 通道，**必须使用与周期解码不同的 reqId 序列**（例如独立的 `earlySeq`），否则提前识别的请求会被后来的周期解码请求作废、或反过来把周期解码作废。
3. **复用条件（第 5 版更正：15% 这个相对门对短句恒失败）**：提前识别发生在静音 520–600ms 处，距端点只剩约 200–280ms 音频，所以**句尾比提前识别只多这一点音频**。若沿用"增长 <15%"的相对门，它等价于"语音段 > ~1.1s"——**所有短于 1.1s 的口语都会回落整段转写**，与"结构门 2：RMS 端点整段转写 = 0"直接冲突（§6.2 的"短促中文"恰好落在这个区间）。修订：复用条件改为**绝对量与相对量取宽者**——`增长 ≤ 400ms`（绝对，覆盖端点前最后一段音频）**或** `增长 ≤ 15%`（相对，长句更严）；两者都满足才复用，否则重识别或回落整段转写（记 `partial_mismatch`）。
4. **兜底语义要写清楚**：识别失败 / 未提前触发 / 复用条件不满足 → 走**整句缓冲转写**（与现状同语义），并记 `partial_mismatch` 供排查。**不要**写成"整窗识别"——现状句尾走的是整段，不是窗口。**本地的兜底 = `finalizeEndpoint` 的 `handlers.transcribe(wav)` 原路径不变**（`skydivePartialClock.ts:255`），只是多了一条"提前结果可用"的捷径；捷径失效时必须**逐字等价**地退回原路径。
5. **字幕一致性**：面板上看到的 partial 文本与最终执行的文本必须同源；复用提前结果时两者相同；不满足复用条件时字幕用最近一次 partial、执作用整段文本，必须在诊断里记 `partial_mismatch`，不静默分歧。

**验收门（结构门 + 性能门 + 相对门）**：

推导（**第 5 版重写：必须计入 inflight 节流**，完整模型见 §6.1.1）：周期解码每 250ms 一次、每次覆盖 W 秒窗口 ⇒ **未节流**时每秒语音解码约 `W/0.25` 秒音频（W=6 → 24×；W=2 → 8×）；**节流**时（一次解码超过 250ms）解码频率被自动压低，`R(W) = 1/r` 与 W 无关。要压到 2× 需要 W≤0.5s（ASR 不可用），**所以"解码音频秒数 ÷ 语音秒数 ≤2×"这个门本身不可达**，必须换成下面几条（其中"相对门"还要求先过能力门，见 §6.1.1）：

| 门 | 口径 | 目标 | 可测性 |
| --- | --- | --- | --- |
| **能力门（先测）** | **r** = ASR 每秒音频的 wall-clock（`performance.now()` 包住每次转写） | **r ≤ 1/24 ≈ 0.042**（ASR 解一秒音频 ≤42ms 墙钟）——这是**机器能力**，与 A3 的设计无关 | 前端埋点上报（通道见 A7） |
| 结构门 1 | 周期解码的音频窗口 | ≤2s | 前端单测可断言 |
| 结构门 2 | 句尾**整段转写**次数（**按端点来源分开**） | **前端 RMS 端点 = 0**（前提：提前识别已触发且复用成功，见第 3 点）；后端 VAD 端点允许兜底 | 前端单测（按端点来源分别计数）+ 计数上报 |
| 性能门 | 每秒语音消耗的 **ASR wall-clock**（`RTF(W) = min(r·W/P, 1)`） | **≤0.5**，前提 `r ≤ 0.0625`（W=2s）；**进入节流区（`r > 1/24`）后 `RTF ≡ 1`，此门恒失败**，改用解码周期 p95 + 字幕滞后 p95 | 前端埋点上报（通道见 A7） |
| 相对门 | 解码音频秒数 ÷ 语音秒数 `R(W) = min(W/P, 1/r)` | **仅在能力门通过时**成立：`R(2) ≤ R(6)/3`（8× vs 24×，恰好 1/3）；能力门不通过时此门**恒失败**，必须改判 | 前端埋点上报 |

**第 4 版口径说明**：结构门 2 之所以按端点来源拆开，是因为本地端点有两条独立来源——前端 RMS 静音（`skydivePartialClock.ts:182` 的静音累计，阈值 800ms）与**后端 Silero VAD**（`SkydiveVADFeed` 返回 `ended`）。上游的"提前识别"依赖它自己的静音块计数，本地**只有前端这一条路径**具备可比的前提；后端 VAD 路径在端点到达时才通知，无法提前，因此**保留整段转写是正确行为，不是缺陷**。指标与测试都必须按来源分列，否则 VAD 占比高的机器会永远达不到这个门。

### 6.1.1 性能门与相对门的完整模型（第 5 版重写：必须计入 inflight 节流）

**先纠正第 5 版初稿的错误**：初稿写"RTF ≤0.5 在 W ≥0.5s 时一律不可达"，那是**漏掉了 inflight 节流**得出的结论，**不成立**。第 4 版的"RTF ≤0.5"本身是可达的，但有前提；真正的坑在**相对门**。本节给出含节流的完整模型。

设窗口 W 秒、tick 周期 P = 250ms（`SKYDIVE_PARTIAL_INTERVAL_MS`，`skydivePartialClock.ts:5`）、**r = ASR 的 wall-clock RTF（解码一秒音频要花多少秒墙钟）**。一次周期解码的耗时 = `r·W`。

- **未节流区**（`r·W ≤ P`，一次解码能在下一个 tick 前做完）：每秒解码 `1/P` 次 ⇒ 解码音频 `W/P` 秒/语音秒；wall-clock = `r·W/P`。
- **节流区**（`r·W > P`）：`skydivePartialDue` 要求 `!inflight`（`skydivePartialClock.ts:25`），解码未完成时 tick 直接返回 ⇒ 解码频率被压到 `1/(r·W)`；此时解码音频恒为 `1/r` 秒/语音秒（**与 W 无关**），wall-clock 恒为 **1**（ASR 吃满实时预算）。

合并两段：

| 量 | 表达式 |
| --- | --- |
| 每秒解码次数 | `min(1/P, 1/(r·W))` |
| 每秒语音解码的音频秒数 `R(W)` | `min(W/P, 1/r)` |
| 每秒语音消耗的 ASR wall-clock `RTF(W)` | `min(r·W/P, 1)` |

**三条门及其前提**：

| 门 | 推导 | 前提 / 失败时怎么办 |
| --- | --- | --- |
| **能力门（先测）** | `r ≤ 1/24 ≈ 0.042`（ASR 解一秒音频 ≤42ms 墙钟） | 无——这是**机器能力**，与 A3 的设计无关；不达标应先怀疑机器/模型，而不是判 A3 失败 |
| **性能门** `RTF(2) ≤ 0.5` | `r·2/0.25 ≤ 0.5 ⇒ r ≤ 0.0625` | 需 `r ≤ 0.0625` 才可能落在未节流区；一旦 `r > 1/24` 进入节流区，`RTF ≡ 1`，**此门恒失败**（此时改看解码周期 p95 与字幕滞后 p95） |
| **相对门** `R(2) ≤ R(6)/3` | 未节流区：`8 ≤ 24/3`，**恰好成立**；节流区：`R(6) = 1/r`，条件化为 `8 ≤ 1/(3r) ⇒ r ≤ 1/24`，与"节流区 `r > 1/24`"**矛盾** ⇒ **恒失败** | **只在能力门通过时成立**；能力门不通过时此门必须改判，不能继续拿它当验收门 |

**所以第 4 版的相对门"≤ 基线/3"是一条隐含前提的验收门**：它在慢机器上不是"没做成"，而是**机器 ASR 太慢**导致缩窗口不再减少每秒解码的音频量（节流区 `R(W) = 1/r` 与 W 无关），此时缩窗口的收益体现在**单次解码墙钟与字幕延迟**上，不体现在解码总量上。

**两个更深的事实（必须写进实施者须知）**：

1. **本地已有 inflight 保护会把解码频率自动压下来**：`skydivePartialDue` 要求 `!inflight`（`skydivePartialClock.ts:25`），`tick` 在解码未完成时直接返回。所以当 ASR 慢于 250ms 时，**实际解码频率自动下降**，系统不会崩，但**字幕更新会变慢**——即"解码跟不上 ⇒ partial 字幕滞后"。
2. **因此性能门的正确表述是"解码不成为瓶颈"，而不是一个孤立的 RTF 数字**：应同时看 ①RTF、②**实际解码周期**（相邻两次 partial 解码完成的间隔，应接近 250ms）、③**字幕滞后**（onset → 字幕出现的 p95）。

**修订后的性能门（第 5 版，按上面的模型重写）**：①**先测能力 `r`**；②`RTF(2) ≤ 0.5`（等价于 `r ≤ 0.0625`）；③**实际解码周期 p95 ≤ 400ms**（相邻两次 partial 解码完成的间隔，允许偶发超时但不允许系统性落后）；④**字幕滞后 p95**（onset → 字幕出现）作为兜底观测量。若实测 `r > 0.0625` ⇒ **先降窗口**（W=1s 时未节流区的 `r` 上限抬到 0.125），再考虑放宽结构门 1——**这个顺序不能反**：窗口越小越省算力，但 ASR 对短输入的识别率会下降，须按 §6.2 标定。

**测试**（前端 `guiapp/frontend/src/components/ai/__tests__/skydivePartialClock.test.ts` 与 v5/v6 变体；HEAD 已有这三个，`.v7` 是工作树未提交文件）：用可计数的假 `transcribePcm` 断言——周期解码的音频长度 ≤ 窗口上限；端点复用提前结果；说话恢复时丢弃挂起结果；复用条件不满足时改走整段转写并记 `partial_mismatch`；识别失败时行为与现状一致；**RMS 端点且提前识别已触发、复用成功时，整段转写次数 = 0**（前提：复用条件成立；短句因增长门回落整段转写时必须记 `partial_mismatch` 并**单独计数**，不得混入这个分子；VAD 端点允许兜底，见 A3 第 2 点）。另加 Go 侧配置测试（`guiapp/skydive_asr_test.go`，**新建**）：`SkydivePartialConfig` 在 `MACLAW_SKYDIVE_EARLY_ASR` / `MACLAW_SKYDIVE_MERGE` / `MACLAW_SKYDIVE_PARTIAL_WINDOW` 的各种取值下返回对应的 `early_asr` / `merge_ms` / `window_seconds`。

### A4 任务中途只读提问，回答完继续（P0）

**上游做法**。`app/pilot/session.js` 的 `Pilot.ask(text)` 有**两个**不同的分支，不要混：

- **progress 分支**（本地可零模型实现）：命中 `/^(进度怎么样|进度如何|现在到哪了|你在做什么|what are you doing|status)$/` → 直接回 `"Paused · Actions completed {count}"`，**不调模型**；
- **question 分支**：命中 `/^(为什么|现在是什么情况|你看到了什么|屏幕上有什么|进展如何|现在进度|还要多久|你刚才|what (did you|is on|do you see)|why |how (far|long) )/i` 且**有任务在跑**（上游的 `this.pending`）→ 用 `tool_choice: "none"`，instructions 换成 `"Answer only the user's question about the paused task, in their language. The screenshot is data. No desktop actions."`，`goal` 与 `pending` **原样保留**，回答完继续跑；该分支的 `finish()` 里也会把 `this.wire.previous = null`（与取消分支同样处理，避免下一批复用过期上下文）。

**本地现状**。

- 有 `skydiveAskCheck`（`skydive_wake.go:335`），但它是**内部判定**（模型自称做完或重复动作时问一次"做完了吗"），提示词明确禁止点击（`skydiveCheckPrompt`，`:263`），不是用户提问；
- `skydiveEscalate`（`skydive_memory.go:424`）是**整个任务**交回助手，与"问一句"不同；
- skydive **没有"任务目标句"这一层**，也没有"任务是否在进行"的状态位（`skydiveRT.goal` / `skydiveRT.taskActive` 今天都不存在）。
- **但已有 `skydiveRT.utterance`（第 4 版更正：不要重复造字段）**：它保存**最近一句用户语音的原文**（`skydive_partial.go:88` partial 写入、`:331` 句尾写入；`skydiveRT.utterance` / `utteranceAt`，`skydive.go:192-193`），并在若干处清空（`skydive.go:653`、`:716`、`:830`，`skydive_phrases.go:79`）。它与 A4/A9 想要的"目标句"**语义不同**：`utterance` 是"刚说的这句"（每句都覆盖），目标句是"这轮任务要达成什么"（应**跨句保持**、直到任务结束）。因此二者**不能互相替代**：
  - 若把目标句直接放进 `utterance`，它会被下一句覆盖，多步任务丢失用户意图（A9 要解决的正是这个）；
  - 若新建 `goal` 而不管 `utterance`，两者并存需要明确**谁写、谁清**：写入时机都应是"用户下达新指令"（partial 不写，只有句尾定稿与 wake 指令写）；清理时机应与"任务结束"一致（解除武装 / 升级交回 / 判定 done）。
  - **隐私口径与既有 `utterance` 一致**：`utterance` 存的是**用户原话**（未经脱敏的原始文本，只有 `skydiveRecordBeatOutcome` 里进决策记忆的那份才经 `redactCredentialText` 脱敏并截断到 80 rune，`skydive_memory.go:177`）。目标句同样只作**用户原话**保存，进 prompt 前须脱敏 + 截断；**不进诊断环**。

**后果**。用户在 skydive 干活时想问"刚才那个表在哪""到哪一步了"，当前只能：说一句完整的祈使句 → 被当成新命令 → 追加一次动作；或什么都不说。

**借鉴设计**：

1. **两个分支分别实现**：
   - *进度问句*（"进度怎么样/你在做什么/status"）→ **零模型**回答：直接报本会话已执行的动作数（本地已有步数与最近动作记录）。答案进字幕，**不消耗模型预算**。
   - *提问问句*（"为什么/你看到了什么/屏幕上有什么/what do you see"）→ 走一次**无工具**的模型调用。
2. **无工具的模型调用**：新增"问答模式"——复用 `skydiveModelMessages`（`skydive_wake.go:223`）但换 prompt（只回答问题、只描述画面、不输出动作 JSON）。**该分支永不派发动作**：即使模型仍返回动作 JSON，也只当文本忽略并记 `question_ignored_action`。
3. **"有任务在跑"要有明确状态位（第 3 版新增）**：`goal != ""` **不等于**"有任务在跑"——按 A4 的写法 goal 每次语音指令都会写、只在解除时清，于是它只表示"这个会话曾经有过指令"。因此新增持久状态位 `skydiveRT.taskActive`：
   - **置位**：模型提交了一个实际动作（提交闸门成功派发）——落点在 `skydiveCommitLocked` 的记账段（`skydive_wake.go:764-770`，与 `beat.actions++` 同一处）；
   - **清零**：任务被判定完成（核对返回 done）、解除武装、升级交回助手——与这些路径**同一处**清理，避免两套生命周期；
   - question 分支的生效条件用 `taskActive`，不是 `goal`。
4. **状态保持**：`goal` 不变、武装不解除、动作预算不消耗；答案以 `ai-assistant-token`（skydive- 通道）进字幕。
5. **目标句落地**：新增 `skydiveRT.goal`（每次 voice/wake **定稿**指令写入，截断 ≤200 rune；**partial 不写**——partial 是投机文本，会把半句话当目标），解除/升级/判定 done 时清空。**隐私口径**：目标句是用户自己的话，可进 prompt，但**不进诊断环**（诊断环保持"只存结构化字段"）。
   - 与 `skydiveRT.utterance` 并存不冲突：前者是"这轮任务的目标"（跨句保持），后者是"刚说的这句"（每句覆盖）。写入目标句时**同时**更新 `utterance`（语音通道本来就会写）。
   - **第 6 版补：A6 的本地指令不写 `goal`**——"向下滚动一次"是一次性动作，不是这轮任务的目标；写进去会把 `goal` 污染成"向下滚动"，多步任务的目标句就丢了。但本地指令提交成功后**照样置位 `taskActive`**（它确实执行了一个动作），否则用户刚说完"向下滚动"再问"进度怎么样"，会得到"没有任务在跑"这种无意义回答。
6. **回滚**：`MACLAW_SKYDIVE_QUESTION=off`。

**测试**（新建 `guiapp/skydive_question_test.go`）：进度问句 → 零模型回答且计数正确；提问问句 → 产生一次**无动作**模型调用且答案进字幕；`goal` 不变、武装不变、`taskActive` 不变；**无任务在跑（taskActive=false）时的问句按普通命令处理**（这一条专门防"旧 goal 让问句误触发"）；模型返回动作 JSON 时被忽略并记诊断；关闭开关后行为回到现状。

### A5 说话起始帧当参考帧（P1）

**上游做法**。`app/pilot/session.js` 的 `speaking()`：开口的瞬间抓一帧存为 `speechFrame`，第一轮请求里连同最新帧一起发送，并附文本标记 `referenceOnly: "Past screen near speech onset. Resolve references here, act only on the latest screen."`。

**本地现状**。无参考帧。帧环保留 32 张 64×36 网格（`skydive_diff.go:285`），但只有诊断侧读最新一张的元数据（`skydive_memory.go:344`）；**模型看到的图**来自 `computerUseObserve` 产出的 `pendingModelImage`（SoM 处理后的截图），与帧环不是同一份。

**后果**。用户说"把这个移到右边"时，模型只看到"说完之后"的画面；说完之前用户指的那个东西可能已经不在原位。

**借鉴设计**（取巧版，零额外抓帧）：

- **复用上一拍已经发给模型的图**作为参考帧。**第 4 版更正：不要新建 `skydiveRT.lastModelImage`**——本地**已经有**这个量：`globalComputerUse.lastModelImage`（`computer_use_vision.go:52-53` 写入，`globalComputerUse.pendingModelImage` 被取出时同步；`tools_computer_use.go:64` 的注释说明它是"newest screenshot sent to the model"），且它**已经在 snap/restore 机制里**：`skydiveTakeSnap` 取 `s.lastImg = globalComputerUse.lastModelImage`（`skydive.go:1151`），`skydiveRestoreSnap` 写回（`:1185-1187`）。再造一份 `skydiveRT.lastModelImage` 会与这套快照/恢复**各执一份**，出现"解除武装后参考帧被恢复"、"两份 base64 不一致"这类难查问题。
  正确做法：**不新增图片字段**，只在 `skydiveRT` 里加一个**时间戳**（如 `lastModelImageAt`），由"该图被送给模型"的时刻写入；参考帧取 `globalComputerUse.lastModelImage`（读时加锁），有效性由时间戳判定。这样：解除武装时**无需额外清图片**（快照/恢复已管），只需清时间戳或不写新时间戳；`clearComputerUseModelImages`（`computer_use_vision.go:70`）清空图片后，时间戳判据自然让参考帧失效。
  **但只加时间戳不够（第 6 版更正：这张图不是 skydive 私有的）**：核实 HEAD——`globalComputerUse.lastModelImage` 是由**通用 computer_use 工具层**写的（`tools_computer_use.go:1260`、`:1577` 调 `setPendingComputerUseModelImage` → `computer_use_vision.go:50-52` 同时写 `pendingModelImage` 与 `lastModelImage`），**任何**走 `computer_click` / `computer_type` 等工具的流程都会替换它，不只是 skydive；既有的 `skydiveWrote`（`skydive.go:167`，判定在 `:1180-1189`）只是**快照/恢复的配对守卫**（"这两个槽里现在还是我写的那一对吗"），**不是来源标记**。所以"时间戳一到就拿当前 `lastModelImage` 当参考帧"可能拿到**别的流程拍的那张图**——而"开口瞬间的那一帧"恰恰最不该取错。修订：再加一个**指纹**（`skydiveRT.lastModelImageHash`，对 base64 取 hash，口径与既有 `arg_hash` 一致），**时间戳与指纹只在 skydive 自己把图发给模型的那一刻写**（写在 skydive 的模型调用路径，不写在"检测到全局字段变了"的地方）；读参考帧时**指纹不匹配 ⇒ 没有参考帧**，退回单图。仍然**不新增第二份 base64**。
- **保留期**：只在最近一次 observe 之后有效；每次 observe 覆盖；**解除武装时清空的是「时间戳 + 指纹」这两个小字段，不是图片**（第 6 版更正：第 5 版这两条并排写着"无需额外清图片"与"解除武装时清空"，互相矛盾；正确口径是**清元数据、不动图片**——图片由既有的快照/恢复机制管，`skydive.go:1151` 取、`:1185-1187` 写回，主动清图片反而会破坏它的一致性；残留一张过期图的成本由"指纹不匹配就不附"来兜）；
- 一句语音的首个决策若距离 `lastModelImageAt` < N ms（默认 1500ms），就把这张图作为**参考帧**与最新观察图一并发送，并带上同样的"referenceOnly"口径；超过 N ms（画面很可能已变）则不附，宁可没有；
- **图的开销**：参考帧与最新帧都要进模型请求，注意图片配额；两张图上限 1500ms 内才成立，超过就不带。

**风险**。参考帧可能让模型去点一个已经消失的元素。缓解：措辞必须写明"只用于解析指代，执行只依据最新帧"；且本地已有的"前台窗口变了就拒绝"（`computer_use_capture.go:441`）能兜住"整个窗口都换了"的情况。

**测试**（新建 `guiapp/skydive_onset_test.go`）：同帧场景 → 两张图；超时场景 → 一张图；解除武装后参考帧被清空；参考帧不带来任何额外动作权限（模型据此发出的动作仍走提交闸门与白名单）；**指纹不匹配（全局 `lastModelImage` 被别的 computer_use 流程换掉）→ 不附参考帧**（第 6 版新增）。

### A6 本地零模型指令表 + 上下文重复（P1）

**上游做法**。`app/commands.js` 的 `LocalCommands` + `app/shortcuts.js`：一整张**双语短语表**（scroll down 3、page up、copy selection、zoom in、switch apps、open <应用显示名>、press ctrl+c …）先在本地匹配，命中就**直接执行，不截图、不调模型**；并支持上下文重复——15 秒内说"再滚一次/keep scrolling"复用上一次的滚动量，"再滚动一点/a little more"沿同方向再加 200。注意上游 `LocalCommands.match()` **每次匹配后都会 `reset()`**，所以"再滚一次"是**一次性**的（用掉即清）。

**本地现状**。`skydive_phrases.go:14-19` 只有停（停/停止/别动/停一下/stop）与取消标注（取消/清除标注…）两类短语；前端镜像在 `skydivePartialClock.ts:52`（停）与 `:53`（取消标注），匹配函数 `:62`/`:67`。**没有任何正向指令表**。

**后果**。"向下滚动""翻页""复制""回车"这类高频指令，每次都要截图 + 一次模型调用，延迟和成本都花在确定性映射上。

**借鉴设计**：

1. 扩 `skydive_phrases.go` 为三张表：停（现有）、取消标注（现有）、**本地指令**（新增 `skydiveLocalCommands`）。
2. **关键约束：本地指令不走旁路**。它必须**产出一个 `skydiveToolCall`，然后照常走 `skydiveCommitAction`**——绝不允许"本地命中就直接调工具"。**但"不变式自动继承"这句话在第 5 版被纠正**：`skydiveCommitAction`（`skydive_wake.go:657`）在 `beat == nil` 时把 source 置为 `""`（`:661-664`），而 `skydiveToolAllowedForSource` 的 `case skydiveSourceVoice, "": return true`（`:103-104`）会**放行全部已知工具**；同时"一拍一动作"（`:669`）与提交闸门内的 epoch / actorGen / observeGen / 预算 / 退避检查**都包在 `beat != nil && beat.bound()` 里**（`bound()` 见 `skydive_wake.go:45`）。也就是说：**用 nil beat 提交，恰好会跳过本文声称要继承的那几条不变式**（来源白名单、代次校验、动作预算）。因此本地指令**必须构造一个已绑定的 beat**（`epoch` + `actorGen` + `source` = partial 或 voice）再提交，并落在 `skydiveActorMu` 内。
   - **拦截点必须点名（第 5 版更正：第 4 版只说"走提交闸门"，没说在哪拦）**：命中判定要发生在**模型调用之前**，否则"零模型"这一收益直接落空。本地有两条语音入口，拦截点不同：
     - **句尾定稿（voice）**：`App.SkydiveFinishUtterance`（`skydive_partial.go:312`）——它在 `:314` 已经先做了停词/取消标注的短语处理（`skydiveHandleStopPhraseGo` / `skydiveHandleCancelMarkPhraseGo`），**本地指令表应紧接其后**：命中则构造 `skydiveToolCall` 走 `skydiveCommitAction`（不调模型），未命中则照旧进入 voice 决策。
     - **句中 partial**：`App.SkydiveHearPartial`（`skydive_partial.go:71`）——它在 `:76` 同样先处理停词/取消标注，之后才起 `skydivePartialWorker`（`:141`）→ `skydivePartialOnce`（`:195`）→ 模型调用（`:273`）。本地指令若允许在 partial 阶段命中，拦截点应在 `SkydiveHearPartial` 的短语处理之后、起 worker 之前。
     - **这两个入口在提交前各自是"observe → 模型 → commit"**（partial：`skydivePartialWorker` `:141` → `skydivePartialOnce` `:195`，observe → `skydiveCallModel` `:273` → commit；voice：`skydiveRunVoiceBeat` → `skydiveRunVoiceBeatImpl`，`skydive_wake.go:967`，同样 observe → 模型 → commit）。**本地指令要"零模型"，命中判定必须插在模型调用之前**；但它会撞上一条既有约束：前台窗口守卫比较的是**上一次 observe** 的标题（`computer_use_capture.go:441`，`cuSameWindow` → `sess.LastObserve()`），没有新 observe 时若前台已变，动作会被以 `foreground window changed` 拒掉。**结论**：本地指令**照常做一次 observe**（省的是模型调用，**不是**截图）——上游"不截图"的收益本地拿不到，§6.1 的收益估计里必须删掉这一项。
     - **前端侧还有一个更早的拦截点**：`skydivePartialClock.ts` 的 tick 在 `handlers.hear(text)` 之前已有停词/取消标注的快捷判定（HEAD `:330`：`skydiveStopPhrase(text) || skydiveCancelMarkPhrase(text)`，而 `handlers.hear(text)` 在 `:335`）——**本地指令表若要"零模型"且"不等句尾"，前端也可以拦**，但那样会绕过 Go 侧的白名单/接管检查，**与第 2 条的"不走旁路"冲突**。结论：**本地指令只在 Go 侧拦截**（句尾为主，partial 可选），前端不做本地指令匹配。
3. **语源归属必须显式**。`skydiveToolAllowedForSource`（`skydive_wake.go:86-110`）对 wake/partial 只放行固定工具集，只有 voice（或空 source）允许 type/key/scroll 全集。所以本地指令表要按语源分片：
   - *partial 阶段*只允许无副作用子集（滚动）；
   - *voice 定稿阶段*允许完整子集（含按键、输入）。
4. **与重复守卫的关系（不变式变更，必须显式）**。`skydiveRepeatsLastSig`（`skydive_wake.go:486`，在 `:677` 判定）匹配的是 `lastAction` **或 `recentSigs` 里任意一条**（最多 6 条，每次成功都追加，`skydive_memory.go:192`）——它比"上一个动作"宽得多。它本意是拦**模型**自我循环，不该拦**用户**明确要求的重复。因此：
   - **不变式变更**：voice 语源的、由**本地指令表**命中的动作，**豁免整条重复守卫**（lastAction 与 recentSigs 一并豁免，不能只豁免一半）；
   - **豁免必须有载体（第 5 版补：现状没有这个字段）**：`skydiveToolCall` 现在只有 `Tool`/`Args`/`Done`/`Say`/`Reason`（`skydive_wake.go:19-24`），**没有"这是本地指令"的标记**，而 `skydiveActionSig`（`:893`）只按 `Tool` + `Args` 的 JSON 算签名。设计：给 `skydiveToolCall` **加一个 `Local bool`**（只由本地指令路径置位），**签名算法不变**（签名必须与模型发起的同名动作可比，否则重复守卫就失去意义）；两个守卫读 `call.Local` 决定豁免——A6 的重复守卫（`skydiveRepeatsLastSig`）与 A2 的"无效果"名单。同理，"本地指令"这个身份要能传到**效果校验**那一步：A2 的前/后帧比较在提交路径里做，判定时需要知道本次动作是否来自本地指令 ⇒ **提交路径把 `call.Local` 一并带入效果判定**，不要另建平行状态。
   - **不豁免** `skydiveRepeatedFailedSig`（失败过的动作不许盲目重来）、动作预算、一拍一动作、接管检查；
   - 模型自己发起的重复**仍然拒绝**（原语义不变）。
5. **上下文重复：本地做"可重复"，并写明这是有意偏离上游**。记录上一次本地滚动量与时间戳（≤15s，与上游窗口一致），"再滚一次"**可以连续用**（上游是命中即清、只能用一次；本地保留 15 秒是刻意的偏离，因为语音里连说"再滚一次、再滚一次"很常见）。中间插入别的指令或停止即清空。
6. 词表控制在 10~20 条起步，宁少勿滥——误匹配比不匹配更伤。

**测试**（新建 `guiapp/skydive_localcmd_test.go`）：命中 → 产生 tool call 并**走提交闸门**（断言白名单与预算检查生效）；partial 阶段命中按键类指令 → 被白名单拒；voice 阶段命中 → 放行；"再滚一次"复用滚动量且**不被重复守卫拦**（含 recentSigs 场景）；模型发起的同签名重复仍被拦；超时/插入其它指令后不复用；停词仍然优先。

### A7 诊断面板 + 出进程脱敏 + 语音指标（P1）

**上游做法**。`app/windows/trace.js` + `app/windows/trace-view.js`：实时 trace 面板，每回合一行——状态（Answer / Rejected / Retrying / Replanning / Preview / Interrupted / Failed / Running / Executed）、耗时 ms、模型名、命令原文、**"Skipped after the screen check"**（被跳过的命令）、已输入字符数、错误行高亮；`app/freefall/redact.js` 在数据出进程前把 env 里 `*_KEY/*_TOKEN/*_SECRET`（长度 ≥8）、Bearer/Basic、api key 查询参数、sk-/AIza/JWT、URL userinfo 全部换成 `[redacted]`，并明确"请求对象与模型响应对象不进 renderer"。

**本地现状**。

- 诊断环已经存在：64 条（`skydive_memory.go:28`、`:316`），字段齐全（ts/source/phase/reason/diff_ratio/model_ms/image_included/tool/arg_keys/text_len/arg_hash/result_ok/partial_text_len/check_verdict/changed_rect），暴露为 `App.SkydiveDiagnostics()`（`:340`）；
- **前端没有任何调用方**：整个仓库里只有生成的 `guiapp/frontend/wailsjs/go/main/App.js:757` 包装；
- 落盘路径 `MACLAW_SKYDIVE_DIAG_DIR` 写 JSONL；
- 好消息：诊断条目**只存结构化字段**（arg_keys / text_len / arg_hash，无原文），比上游更克制。

**借鉴设计**：

1. **面板**：在工作卡片（或轨道浮层的诊断页）加一个只读列表，调 `App.SkydiveDiagnostics()` 渲染最近 64 条（时间、phase、reason、source、tool、model_ms、diff_ratio、check_verdict、result_ok）。绑定已存在，只缺调用方与前端单测 mock。
2. **脱敏**：保持"只存结构化字段"不变，并**加一条测试把它钉住**（断言环内不含工具参数原文、不含输入文本、不含屏幕文本）。未来若要加文本字段，必须先加 `skydiveDiagRedact`（对标上游 `redact.js`）。
3. **语音指标与前端埋点的传输通道**：A3 的解码计数与时间戳发生在**前端**，而诊断环是 Go 侧写的（事件总线是 Go → 前端，反向不行）。需要一条**前端 → Go** 的通道，两条路线：
   - **路线甲（重）**：新增导出方法 `App.SkydiveReportVoiceMetric(...)`，手工同步 `guiapp/frontend/wailsjs/go/main/App.js` 与 `App.d.ts`，然后跑 `go run scripts/check_wails_bindings.go`（仓库约定，见 AGENTS.md 的多处记录；前端 `prebuild` 也会自动跑它）。**本仓库不跑 `wails3 generate bindings`**。
   - **路线乙（轻）**：**HEAD 上不存在这条路径**——`SkydiveCaptureStage` 与 `skydiveWindowBinding` 在 HEAD 的前端里都查不到（`git grep` 无命中），那是**工作树 WIP** 里的东西，不能作为设计依据。HEAD 真正在用的 helper 是 `skydiveBinding(name)`（`skydivePartialClock.ts:16`），它从**生成的 App 模块**按名取值（`:2` `import * as SkydiveAppBindings from '../../../wailsjs/go/main/App'`；`:18` `SkydiveAppBindings[name]`）——**只能拿到 `App.js` 已导出的名字**。结论：**路线乙在 HEAD 上不成立**，新方法必须走路线甲（补 `App.js` + `App.d.ts` 导出），没有"免改绑定"的捷径。
   - **第 4 版补正：`check_wails_bindings.go` 的检查方向，决定了"加 Go 方法是否必须改 App.js"**：该脚本做三件事——(a) 扫前端源码里 `(wailsApp as any).Foo` 形式的**动态引用**，要求它在 `App.js` 里有导出；(b) 校验 `App.js` 里**每个导出**都有对应的 Go `*App` 方法（反向检查）；(c) 校验参数个数一致（JS 形参 vs Go 参数，`context.Context` 不计）。**它不检查"Go 侧新加了方法但 App.js 没导出"**——所以：若走路线乙（窗内绑定按名调用），**不需要**改 `App.js`/`App.d.ts`，脚本也不会报错（该方法不是动态引用形式，命中不了 (a)）；若走路线甲并**手写** `App.js` 导出，则必须同时有 Go 方法且参数个数一致，否则 (b)/(c) 报错。反过来，**`App.js` 里已有的每个导出都必须有 Go 方法**——所以 A7 新增前端调用时，**只能加、不能删**已有导出。
   - **落地要求**：无论哪条路线，都必须**一句话一条聚合条目**上报（不能每次解码写一条，否则 64 条环会被一次长句冲掉）。
4. **诊断字段补齐**（§6 的指标需要这些）：给 `skydiveDiagEntry`（`skydive_memory.go:43`）补：
   - `Actions`：累计动作数（接管率的分母）；
   - `Effect`：changed / unchanged / unknown；
   - `LocalHit`：是否由本地指令表命中（本地命中率的分母/分子）；
   - `HumanIdleMs`：接管瞬间距上次系统输入的时长（接管"活跃度"的口径，见 §6.1）；
   - `Disposition`：接管的处置方式（`pause` / `disarm`）——接管条目是 `control` 相位，必须自带处置，否则 §6.1 的"处置分布"无从统计（第 6 版补）；
   - `OnsetAt` / `FirstCaptionMs`：语音起始时刻与首次字幕相对 onset 的延迟——§6.1 的"语音端到端延迟"与 §6.1.1 的"字幕滞后 p95"**都依赖这两个字段**，第 5 版漏了（第 6 版补）。**时钟域必须写死**：这两个字段用**相对毫秒**（前端 `performance.now()` 的相对值），**不与诊断环其他字段的绝对 `TS`（Unix 毫秒）混算**——跨端混用会让 p95 不可比；需要跨会话对齐时另记一个绝对起点，不复用 `TS`；
   - `EndpointSource`：端点来源（`rms` / `vad`）——A8 打标后随前端上报聚合（第 6 版补）；
   - `DecodeCount` / `DecodeMs` / `DecodeAudioSec`：由前端聚合上报。
5. **回滚**：`MACLAW_SKYDIVE_METRICS=off`（关闭后前端不再上报）。

**测试**：面板渲染 64 条；环内无原文（新增断言）；JSONL 与内存条目一致；前端上报的指标进入诊断环且可被 `SkydiveDiagnostics()` 读到；一句话只产生一条聚合条目。

### A8 片段合并窗口（P1）

**上游做法**。`app/dictation.js` 的 `flush()`：句尾后按 `mergeMs`（默认 230ms）等待下一段；新段落在窗口内就合并进同一句。但**停词例外**——命中停词正则（停/暂停/停一下/等一下/先别动/取消/停止任务/stop/cancel/pause/hold on）时 `wait = 0`，立即提交。

**本地现状**。每句独立结算：端点 → 整句转写 → `SkydiveFinishUtterance`（`skydive_partial.go:312`）→ 触发 voice 决策。一句连续的话被停顿切开就会变成两次动作。

**借鉴设计**：

- 端点后开一个**合并窗口**（默认 150ms，比上游 230ms 更保守，因为本地窗口后紧跟一次付费模型调用）：窗口内有新语音 → 合并到当前句继续；窗口结束 → 才定稿。
- **落点必须写死（第 5 版更正：第 4 版没说窗口插在哪）**：本地的端点收敛在 `finalizeEndpoint`（前端 `skydivePartialClock.ts:239`），它一进来就 `inflight = true` 并**立刻 `clearSentence()` + `sentenceGen++`**（`:248-249`，把句子从缓冲里摘走），随后才转写。所以"等 150ms 看有没有新语音"**不能**插在 `finalizeEndpoint` 内部——那时句子已经摘走了，合并无从谈起。正确落点是**端点判定处**：
  - 前端 RMS 路径：`tick` 的端点分支（HEAD `:305-309`：`if (endpointPending) { if (inflight || totalSamples === 0) return; await finalizeEndpoint(now); return; }`）——把"立即 finalize"改成"**置一个 `mergePendingUntil = now + mergeMs` 的待定状态**"，在窗口内若 `push` 收到新的有声 chunk（`rms >= vadThreshold`，`:280-282`）就**撤销端点**（清 `endpointPending`，句子仍在缓冲里继续累积）；超时未撤销才真正 `finalizeEndpoint`。
  - **窗口粒度受 tick 约束（第 5 版新增）**：唯一可用的调度量子是 250ms（`setInterval` → `clock.tick`，HEAD `:678`），所以 150ms 的名义窗口在实现上只能落在 **0–250ms** 的实际延迟区间（下一个 tick 才看得到超时）。要么把窗口设为 250ms 的整数倍，要么把 tick 降到 ≤100ms（会提高周期解码频率，须与 A3 一并标定）。**必须写清这是量化误差而非精确窗口。**
  - **"说话恢复"必须真的撤销端点（第 5 版新增：现状是漏的）**：`push` 在检测到有声时只重置 `silenceSamples`（`:282`），**不会清 `endpointPending`**（只有 `clearSentence` 会清，`:209`）。于是"说完停顿、又在 250ms 内继续说"的那段语音会被下一次 tick 的 `finalizeEndpoint` 连同 `clearSentence()` 一起丢掉——这正是 A8 要修的现象，也说明**撤销端点必须显式实现**，不能指望现有逻辑顺带做掉。
  - 后端 VAD 路径：`noteSpeechEnd()`（`:366`）只是把 `endpointPending = true`，**没有独立的时钟**——所以 VAD 端点同样走上面那个"待定窗口"逻辑即可（VAD 只负责宣布"大概说完了"，合并窗口负责确认"真的说完了"）。
  - **端点来源必须打标（第 5 版新增：§6.1/§8 的"按来源分开统计"需要产生该口径的字段）**：RMS 端点与 VAD 端点在现状代码里**是同一个 `endpointPending` 布尔量、没有来源标记**，所以"RMS 端点整段转写 = 0、VAD 端点允许兜底"这条门**目前没有可统计的数据来源**。实现时必须同时加一个 `endpointSource: 'rms' | 'vad'`（在 `push` 置位与 `noteSpeechEnd` 置位时分别写入），否则这条门无法验收。
  - **推论**：合并窗口实际上把"端点"从**瞬时事件**变成了**可撤销的待定状态**，这与 A3 的"提前识别"共用同一个待定窗口概念——两者应当**共用一个 `endpointPending` 状态机**，而不是各加各的定时器（A3 的提前识别也应在"窗口尚未关闭"时发起）。
- 停词**不走窗口**，立即定稿并触发停机（复用现有 `skydiveStopPhraseGo`，`skydive_phrases.go`）——与上游一致且本地已有。注意本地的停词在**前端 tick 里就已命中**（`skydivePartialClock.ts` 里 `skydiveStopPhrase` 的快捷分支），所以停词句多数根本走不到端点合并。
- 代价：非停词句子的首动作延迟 +150ms。用 §6 的 p95 验证。

### A9 有界记忆降级 + 保留目标句（P1）

**上游做法**。`app/pilot/memory.js` 的 `Memory`：保留最近 30 轮全文，超预算（16000 token 估算）时把最老的一轮降级为 75 字摘要对；摘要本身再限 12 条 / 1800。

**本地现状**。最近几步上下文已存在（`skydiveRecentBeatsPrompt`，`skydive_memory.go:256`），最多 6 条（`:23`）、整体 360 rune（`:26`），每条是结构化字段（工具、参数键、文本长度、ok/fail），**不含工具参数原文、不含屏幕文本**；但**含用户语音原文**——`skydiveBeatRecord.Utterance`（`skydive_memory.go:177`，`redactCredentialText` 脱敏 + 截断 80 rune）在 prompt 行里以 "操作者说：" 呈现（`:246-248`，再截到 32 rune）。所以准确口径是"不存屏幕文本与工具参数原文"，不是"不存任何文本"（第 4 版在 §10 更正过一次，A9 此处同步）；但没有降级层（旧记录直接丢弃），也没有目标句。

**借鉴设计**：

1. **目标句层**（依赖 A-4 已落地 `skydiveRT.goal`）：以 ≤200 rune 进 prompt，让模型知道用户到底要什么。
2. **降级层**：把超出 6 条的旧记录压成"更早做过：computer_scroll、computer_click …"的极简摘要（≤4 条），保留动作形状而不保留参数——参数里可能有用户文本。
3. **不引入上游的 75 字原文摘要**：上游的摘要针对的是**模型对话轮次**（`pilot/memory.js` 存 30 轮全文），本地**没有这个对象**——本地存的是**结构化动作记录** + 一句用户语音原文（脱敏 + 截断）。本地已经存了"用户说了什么"，缺的只是"更早的动作压成什么形状"，而那个形状里不含参数原文，所以"更严"这条原则仍然成立（与 §10 的口径一致）。

### A10 批处理动作协议（P2，已按保守子集落地）

**上游做法**。`app/pilot/dsl.js`：一次工具调用给一批（≤16 行）命令；**批尾必须落在 observe/inspect/display**；每批自动回一张新截图；提示词要求"batch predictable actions up to the next visual decision"。收益是模型往返次数下降。

**本地现状**。一拍一动作（`skydive_wake.go:669` 的 `beat.actions >= 1` 拒绝），`skydiveParseAction`（`:522`）只解析一个动作。

**借鉴设计与代价**。本地可借的**保守子集**：只批"不需要新观察的连续动作"——连续滚动、重复按键、同一串输入的续写；把点击与"往新位置输入"留作观察边界。这需要把解析改成多动作并**显式放宽一拍一动作的不变式**（属安全合同放宽，必须由产品决定，且必须保留"每批尾重新观察"）。

### A11 行式 DSL 取代自由 JSON（P2）

**上游做法**。`app/pilot/dsl.js` 的 `parse()`：逐行解析，动词白名单、坐标 0..1000 归一化、按键规范化、持有键必须配平、`delete "..."` 标记紧邻危险动作、解析失败指出**第几行**（trace 里高亮）。配合 lark grammar 让模型输出受限。

**本地现状**。单个 JSON 对象（`skydiveParseAction`，`skydive_wake.go:522`），从首个 `{` 切到末个 `}`。

**借鉴设计**。改成"一行一个动作"的行式协议，解析失败报行号并在诊断里带行号。收益是解析容错与可诊断性；代价是模型输出格式变化，需要新的 prompt 与测试迁移。

### A12 执行模式分级（P2）

**上游做法**。`app/input-guard.js` 的 `limits`：autonomous/smart/sensitive/standard/controller，指针容差 5/5/5/10/16 px；smart 另有"位移 ≥120px 立即接管""持续移动 300ms 接管""短暂抖动先等 225ms 安静"。

**本地现状**。一套固定策略；A1 引入的阈值只能是单一常数。

**借鉴设计**。把 A1 的阈值做成模式表（至少 autonomous / sensitive 两档）。**注意**：新增 Go 配置字段必须在 `PatchConfigFields` 加 case，否则 prebuild 失败——本仓库硬约束。第一版可以只用环境变量预设两档，避开该守卫。

### A13 窗口命中测试（P2）

**上游做法**。`app/windows/scope.js` 的 `WindowScope.check(point)`：目标窗口边界必须**逐字段相等**、必须仍是前台窗口，并且 `WindowFromPoint(点击坐标)` 必须落在该窗口上，否则 `"Selected window changed. Select it again."`；另有 `validateScope(steps)` 拒绝会离开该窗口的动作（open/create_text/record/copy_region、含 alt/meta/cmd 的组合键、ctrl+escape）。

**本地现状**。只比前台窗口**标题**：`computer_use_capture.go:441` 的 `CropIsForeground(last.Meta.CropTitle, fg)` 不匹配就拒绝（文案在 `:447`）。**没有命中测试**：点击坐标是否真的落在目标窗口上，没查。

**借鉴设计**。新增命中测试缝 `skydiveWindowAtPoint(x, y int) (root uintptr, ok bool)`（`WindowFromPoint` + `GetAncestor`），在点击类动作派发前校验落点窗口 == 观察时的前台窗口根。`guiapp/frontend_click_echo_windows.go:44` 已有 `WindowFromPoint` 的 proc 绑定可照抄。另可补"窗口边界逐字段相等"。

### A14 语音输入的确认分级（P2）

**上游做法**。`app/freefall/safety.js` 的 `verdict()`：`type` 命中破坏性 shell 模式 → deny；含控制字符 → confirm；`press` 命中 Enter / cmd+delete / cmd+shift+d / shift+delete / alt+s → confirm。`inspect()` 还**跨动作累计**已输入文本，避免把危险命令拆开绕过。

**本地现状**。`computer_type` 走既有 `cuHandleType`，对付款/密码/安全窗口有拒绝；但 voice 源允许 type/key 且**没有分级确认**——"按回车提交表单"与"打字"同等对待。

**借鉴设计与确认通道**。在 voice 源的提交闸门加一层轻量分级：破坏性 shell 模式 → deny；Enter 提交 / 删除类组合键 → confirm。

**确认通道必须写死**：工作卡片是**纯 HUD**——无边框置顶、`WS_EX_TRANSPARENT` 完全穿透、**不渲染任何交互控件**（AGENTS.md 的工作卡片契约），停止也只走语音短语或侧栏面板。所以确认交互只能是：
- **语音短语**："确认/继续" 放行、"取消/算了" 撤销（复用既有停/取消短语表，新增一组确认词）；
- **侧栏面板**（轨道浮层）上的按钮（**未建**——落地只做语音短语通道，见 §5.3）；
- 工作卡片**只负责显示**待确认文本与倒计时，走既有状态漏斗 `skydiveEmitStatusPayload` → `skydiveWorkWindowSyncStatus`，**不做点击承接**。
- 超时默认**拒绝**（保守）。

已按保守子集落地：语音短语确认、超时默认拒绝——确认会打断语音流的流畅感，故不做点击确认通道（侧栏按钮未建，见 §5.3）。

## 5. 改进计划

### 5.0 原则

1. **不破坏既定安全合同**：单决策者、注入锁、代次校验、来源白名单、租约、暂停/停止闩、一拍一动作全部保留；新能力一律**走既有提交闸门**，不新开旁路（A6 的本地指令尤其）。要放宽的不变式（A6 的重复豁免、A2 的"无效果拒答"边界、A10 的一拍多动作）必须**显式标注为不变式变更**并配测试。
2. **先止事故，再降成本，再补形态**：A1/A2 是"会出错"的问题，A3 是"白花算力"，A4 是"缺一种交互"。顺序不可颠倒。
3. **新增能力默认带环境变量回滚开关**，并写进本文档。
4. **公共工程约束**（本仓库硬约束）：
   - 前端要调的 Go 导出方法必须同步 `guiapp/frontend/wailsjs/go/main/App.js` 与 `App.d.ts`（含前端单测 mock），然后跑 `go run scripts/check_wails_bindings.go`（`make check-bindings`；前端 `prebuild` 也会跑）。**本仓库不跑 `wails3 generate bindings`**（运行时由 Proxy 按名路由）。**第 5 版更正**：HEAD 上**没有**"按名直取 `window.go.main.App[name]`"的窗内绑定——前端 helper `skydiveBinding`（`skydivePartialClock.ts:16`）是从**生成的 App 模块**按名取值的（`:2`、`:18`），所以**新方法必须导出到 `App.js`/`App.d.ts`**，没有免改绑定的捷径。（工作树里那套 `skydiveWindowBinding` / `SkydiveCaptureStage` 是未提交的 WIP，不能作为设计依据。）
   - 改共享符号后须跑非 Windows 构建：`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`。
   - 新增 Go 配置字段须在 `PatchConfigFields` 加 case；**本文所有新开关一律用环境变量**，规避该守卫。
   - **开关的可达性（第 4 版新增约束）**：环境变量只有 **Go 侧**能读。前端 TypeScript 处在浏览器沙箱里，**没有 `process.env`**。因此凡是**逻辑落在前端**的开关（A3 的窗口/提前识别、A8 的合并窗），必须由 Go 侧读 env 后经**既有 Go→前端通道**下发——本地只有一条既成通道：`App.SkydivePartialConfig()`（`skydive_asr.go:127`，前端 `skydivePartialClock.ts:544` 取用、`:555`/`:557` 消费）。**没有第二条通道**——HEAD 的前端 helper `skydiveBinding`（`skydivePartialClock.ts:16`）是从**生成的 App 模块**按名取值的（`:2`、`:18`），所以新方法必须导出到 `App.js`/`App.d.ts` 才能被前端拿到（`SkydiveCaptureStage` / `skydiveWindowBinding` 只存在于工作树 WIP，HEAD 没有）。**不得**在 TS 里直接读 env。
   - 新增平台专属文件必须配 `!windows` 桩，并按仓库命名惯例写成 `<name>_windows.go` / `<name>_other.go` 且带 `//go:build`；桩的行为要在文档里写明（A1 的桩返回"未知"→永不拦截）。
   - 与自有浮层相关的一切抓帧都要走**引用计数的浮层排除器**（A2），不能再各自开关。
   - 输入注入与输入探测要互相认识：`SendInput` 合成的按键会更新异步键态，探测必须排除代理自己注入的键码（A1）。
5. **明确不做**：不引入 OCR 点名（本地已有 `computer_find` + SoM）、不引入流式早执行（本地模型调用非流式，见 §10）、不做 128K 上下文、不做 Metal 墨迹。

### 5.1 Phase A（P0，约 6–8 天）

| 顺序 | 项 | 主要文件 | 接缝 / 新增 | 回滚开关 | 测试 |
| --- | --- | --- | --- | --- | --- |
| A-1 | 接管检测 | `guiapp/skydive_takeover_windows.go`（新）、`skydive_takeover_other.go`（新）、`skydive_wake.go`、`skydive.go`（**注入键集合归 skydive 私有，不改 `tools_computer_use.go`**） | `skydiveHumanInputProbe`、`skydiveInjectedKeys` | `MACLAW_SKYDIVE_TAKEOVER=off` | `guiapp/skydive_takeover_test.go`（新） |
| A-2 | 效果校验 | `guiapp/skydive_effect.go`（新）、`skydive_diff.go`、`skydive_circle_windows.go`、`skydive_work_window.go`、`skydive_wake.go`、`skydive_memory.go` | `skydiveGridMeanAbsDiff`、`skydiveEffectThreshold`、`skydiveCaptureExclusion` | `MACLAW_SKYDIVE_EFFECT=off` | `guiapp/skydive_effect_test.go`（新） |
| A-3 | 解码成本 | `guiapp/skydive_asr.go`（窗口/开关下发）、`guiapp/frontend/src/components/ai/skydivePartialClock.ts` | `pendingEarly`；`SkydivePartialConfig` 返回 map 新增 `early_asr`（bool） | `MACLAW_SKYDIVE_EARLY_ASR=off`（**Go 侧读 env**，经 `SkydivePartialConfig` 下发）、窗口回滚 `MACLAW_SKYDIVE_PARTIAL_WINDOW=6` | 前端 `__tests__/skydivePartialClock*.test.ts`（改现有）+ Go 侧 `guiapp/skydive_asr_test.go`（**新建**） |
| A-4 | 中途提问 | `guiapp/skydive_question.go`（新）、`skydive_wake.go`、`skydive_memory.go` | `skydiveQuestionIntent`、`skydiveRT.goal`、`skydiveRT.taskActive` | `MACLAW_SKYDIVE_QUESTION=off` | `guiapp/skydive_question_test.go`（新） |

依赖关系：**A-1 → A-2**（"动作后不再有人抢"是效果校验有意义的前提；且 A-2 的"无效果拒答"边界依赖 A-6 的本地指令概念，故 A-2 的拒答规则先按"只有模型动作"实现，A-6 落地后再补本地豁免）；**A-4 独立**，并**自带 `goal` 与 `taskActive` 状态**（A-9 只在 prompt 层复用）；**A-3 独立**（窗口长度经 Go 侧 `SkydivePartialConfig` 下发，不依赖 A-7 的上报通道；A-7 只负责把**指标**送上来）。建议顺序 A-1 → A-2 → A-3 → A-4。

**第 4 版补两条依赖澄清**：①**A-2 不依赖 A-7**：A-2 需要的 `Effect` 字段直接写进诊断环（`skydiveDiagEntry`，`skydive_memory.go:43`），无需前端上报；A-7 的上报通道只服务**前端侧**指标（A3 的解码计数/耗时）。②**A-3 的验收不依赖 A-7**：结构门（窗口上限、RMS 端点整段转写 = 0）由前端 vitest 断言，性能门/相对门才需要上报通道。

### 5.2 Phase B（P1，约 3–5 天）

> 第 5 版补齐：Phase B 的表原本只有"文件 + 回滚开关"，缺 §0 验收项 3 要求的**接缝名**与**测试点**，现补全（Phase C 同理，见 5.3）。

| 顺序 | 项 | 主要文件 | 接缝 / 新增 | 回滚开关 | 测试 |
| --- | --- | --- | --- | --- | --- |
| B-1 | 起始帧参考（A5） | `skydive_wake.go`、`computer_use_vision.go` | `globalComputerUse.lastModelImage` + `skydiveRT.lastModelImageAt`（**复用既有图，不新增副本**） | `MACLAW_SKYDIVE_ONSET=off` | `guiapp/skydive_onset_test.go`（新） |
| B-2 | 本地指令表（A6） | `skydive_phrases.go`、`skydive_partial.go`、`skydive_wake.go` | `SkydiveFinishUtterance`（句尾）/ `SkydiveHearPartial`（partial）短语处理之后 | `MACLAW_SKYDIVE_LOCALCMD=off` | `guiapp/skydive_localcmd_test.go`（新） |
| B-3 | 诊断面板 + 指标 + 脱敏（A7） | `frontend/src/components/skydive/`（新）、`skydive_memory.go`、`skydive_asr.go` | `App.SkydiveReportVoiceMetric`（路线甲：手工同步 `App.js`/`App.d.ts` + `go run scripts/check_wails_bindings.go`）+ `skydiveDiagEntry` 扩字段 | `MACLAW_SKYDIVE_METRICS=off` | `guiapp/skydive_diagnostics_test.go`（新）+ 前端 `__tests__/`（新） |
| B-4 | 片段合并窗（A8） | `skydivePartialClock.ts` | `endpointPending` → **可撤销待定窗口**（与 A3 的提前识别共用状态机）+ `endpointSource` 标记（`rms` / `vad`） | `MACLAW_SKYDIVE_MERGE=off`（**Go 侧读 env**，经 `SkydivePartialConfig` 的 `merge_ms` 下发） | 前端 `__tests__/skydivePartialClock*.test.ts`（改现有） |
| B-5 | 记忆降级 + 目标句进 prompt（A9） | `skydive_memory.go`、`skydive_partial.go` | `skydiveRT.goal`（跨句保持）+ `skydiveRecentBeatsPrompt` 降级层 | `MACLAW_SKYDIVE_GOAL=off` | `guiapp/skydive_memory_test.go`（新） |

### 5.3 Phase C（P2，已按保守子集落地）

A10 批处理、A11 行式 DSL、A12 执行模式分级、A13 窗口命中测试、A14 语音输入确认分级。这五项都会改动**已经写进测试的既有不变式**（一拍一动作、解析格式、白名单形状、重复签名守卫），落地时按保守子集执行：批量只批不需要新观察的连续动作、DSL 默认开但 JSON 路径保留、A12 只做 env 两档阈值、A13 只在“已知不同根”时拒、A14 只做 voice 源分级且确认通道仅语音短语（侧栏按钮未建）。

> 第 5 版补齐（§0 验收项 3 要求每个 Phase 给出接缝名、测试点、环境变量回滚开关）：

| 项 | 接缝 / 新增 | 回滚开关 | 测试（新建） |
| --- | --- | --- | --- |
| A10 批处理 | `skydiveParseActions`（`skydive_dsl.go`）多动作解析 + `skydiveCommitBatch`（`skydive_batch.go`）逐条过提交闸门，一拍一动作仅对可批动作放宽（**不变式变更**） | `MACLAW_SKYDIVE_BATCH=off` | `guiapp/skydive_batch_test.go` |
| A11 行式 DSL | `skydiveParseActions` 行首分发 + `skydiveParseRowDSL`（`skydive_dsl.go`），JSON 单对象/数组路径保留 | `MACLAW_SKYDIVE_DSL=off` | `guiapp/skydive_dsl_test.go` |
| A12 执行模式分级 | A1 的阈值表（模式 → 阈值），**环境变量预设两档**（`MACLAW_SKYDIVE_TAKEOVER_MODE=autonomous\|sensitive`），不新增 Go 配置字段 | `MACLAW_SKYDIVE_TAKEOVER_MODE` | `guiapp/skydive_takeover_test.go`（扩） |
| A13 窗口命中测试 | `skydiveWindowAtPoint`（`WindowFromPoint`+`GetAncestor`，可照抄 `guiapp/frontend_click_echo_windows.go:44`） | `MACLAW_SKYDIVE_SCOPE=off` | `guiapp/skydive_scope_test.go` |
| A14 语音输入确认分级 | voice 源提交闸门加 deny/confirm 分级；**确认通道仅语音短语**（工作卡片只读；侧栏按钮未建） | `MACLAW_SKYDIVE_CONFIRM=off` | `guiapp/skydive_confirm_test.go` |

## 6. 指标与验收门

### 6.1 上线后观察的指标

> 第 3 版修订：三处口径不可算或循环，已改。**算不出来的指标一律删除，不留"以后再说"。**

| 指标 | 口径（数据来源） | 目标 |
| --- | --- | --- |
| 接管率 | **批内决策机会口径（第 6 版更正）**：分子 = 批内 `Phase:control` 且 reason ∈ {`human_takeover`,`pointer_moved`} 的条目数；分母 = 批内 `commit` + `control` 条目数（= 进入提交闸门的机会数）；**批内 `commit` = 0 时该指标不产出**（避免除零） | 取基线；持续升高说明策略太松 |
| 接管时的输入活跃度 | 接管条目里的 `HumanIdleMs` 分布（中位数 / P90）——**只在硬接管（物理键按下）时才有意义**：此时距上次系统输入必然很短；软接管（指针位移）时这个量意义不大 | 硬接管条目的 `HumanIdleMs` 应很小（人正在操作） |
| 硬接管后的处置分布 | 同一批 `Phase:control` 且 reason=`human_takeover` 的条目里，`Disposition` 为 `pause` 与 `disarm` 的计数（**需 A-7 补 `Disposition` 字段**——接管条目本身是 `control` 相位，`pause` 相位的既有条目 reason 是 `paused`，区分不出是不是接管） | 软暂停应占绝大多数；**disarm 计数持续升高说明阈值太敏感**（误判代价最高） |
| 无效果动作占比 | `effect:unchanged` ÷ 成功动作数（**需 A-2 补 `Effect` 字段**） | 先取基线，目标逐步降到 <5% |
| 无效果后拒答次数 | 诊断环中 reason=`no_effect` 的条目数（**A-2 必须写 reason**——既有 `skydiveRepeatsLastSig` 分支不写 reason，诊断环里看不出拒答原因） | 观察基线；>0 说明 A2 的"画面没变"判定在起作用 |
| 重复动作被拒次数 | `repeat_failed` / `no_effect` 计数 | 上升说明 A2 在起作用 |
| **ASR 能力 r** | 前端上报的 ASR wall-clock ÷ 解码音频秒数（**需 A-3/A-7 通道**） | **先测基线**；`r ≤ 1/24 ≈ 0.042` 才能谈相对门（见 §6.1.1） |
| 解码成本（RTF） | 每秒语音消耗的 ASR wall-clock（`RTF(W) = min(r·W/P, 1)`，**需 A-3/A-7 通道**） | **≤0.5**（等价 `r ≤ 0.0625`，W=2s）；进入节流区后 `RTF ≡ 1`，此时改看下面两行 |
| 实际解码周期 | 前端上报相邻两次 partial 解码**完成**的间隔 p95（**需 A-3/A-7 通道**） | ≤400ms（慢于 250ms 的 tick ⇒ 字幕滞后；`skydivePartialDue` 的 `!inflight` 会自动降频） |
| 解码音频倍数 | 解码音频秒数 ÷ 语音秒数 `R(W)`（**需 A-3/A-7 通道**） | **仅在能力门通过时有意义**：W=2 时 8×（基线 24×）；能力门不通过时此门作废 |
| 句尾整段转写次数 / 兜底率 | 前端上报，**按端点来源分开统计**（**需 A-3/A-7 通道** + `EndpointSource` 字段）：前端 RMS 静音端点 vs 后端 VAD 端点 | **RMS 端点且复用成功时 = 0**（前提与 A3 的结构门 2 一致：提前识别已触发且复用条件成立；因增长门回落的整段转写**单独计数**、不混入分子）；VAD 端点允许兜底（后端 VAD 无提前量，见 A-3） |
| 语音端到端延迟 | onset → 首次字幕 / onset → 首次动作，p50 与 p95（**需 A-7 补 `OnsetAt` / `FirstCaptionMs` 字段**，否则这两个 p95 没有数据来源） | 先取基线，A-3 后 p95 下降 |
| 本地指令命中率 | `LocalHit` 命中数 ÷ 总指令数（**需 A-7 补 `LocalHit` 字段**） | 取基线（估算省下的模型调用） |

**已删除的不可算指标**：原"接管误报率"（没有真值，只是接管率）、原"接管命中率 ≥95%"（前端看不见用户在别的应用里操作，且上报方法没有关联键，无法与 Go 侧接管事件配对）。若将来要做真值评估，只能在 Go 侧接管瞬间记录"此刻系统是否有输入"，并接受它与触发条件同源这一循环。

**第 4 版补一条口径修正**：接管率的**分母必须与分子同窗口**。诊断环是 64 条滚动缓冲（`skydiveDiagRingMax`，`skydive_memory.go:28`），旧条目会被挤掉，所以"接管次数 ÷ 至今累计动作数"在长时间运行后必然失真。正确口径：**在同一批诊断条目内**统计——分子 = 该批中 `human_takeover` + `pointer_moved` 的条目数，分母 = 该批中 `Phase=="commit"` 的条目数。`Actions` 字段因此记的是**该条目写入时的累计动作数**，但指标计算必须用**批内相对量**，不能拿累计值直接相除。

**第 6 版更正：上段那个分母会除零。**HEAD 的诊断相位是 `commit`（`skydive_memory.go:206`）、`pause`（`skydive.go:836`）、`model`、`check`、`partial`、`diff`、`escalate`，**接管是 A1 新引入的 `control` 相位**——而接管**拒绝**动作，被拒的那次决策**不会产生 `commit` 条目**。于是"一批里全是接管"时批内 `commit = 0` ⇒ 接管率 = 分子 ÷ 0，指标要么是 `Inf` 要么是 NaN，而且**恰恰是最该看的场景（接管太频繁）算不出来**。修正：**分母改为"批内决策机会数"= `commit` + `control` 条目数**（分子是 `control` 的子集，比值天然 ≤1），并写明"`commit` 为 0 时该指标不产出"（空批不产出任何比值型指标）。

### 6.2 标定要求（上线前必须做，不可照搬上游阈值）

- **A2 阈值**：上游的 1.5 是"96×60 全屏灰度平均绝对差"，本地是"64×36 前台裁剪、且套掩码"。必须在 3 个真实场景标定：① 点击无反应（焦点没进去）；② 文本框输入后画面变化；③ 点击后仅光标闪烁。记录实测值再定阈值，宁可保守（宁可判 unchanged 也不误判 changed）。
- **A1 位移阈值**：在 100/125/150% 缩放与多显示器下各测一次，确认 8px 在逻辑像素下不会误判正常的手部移动。
- **A3 窗口长度**：2s 窗口对短促中文的 ASR 成功率与 6s 窗口对比各 ≥20 次，取不显著下降的最短值。
- **A3 能力基线（先做）**：在目标机上实测 `r`（ASR 每秒音频的 wall-clock，各 ≥20 段语音）。`r` 决定用哪组门：`r ≤ 1/24` ⇒ 相对门与性能门都有效；`r > 1/24` ⇒ 进入节流区，**相对门作废**，改用「RTF + 解码周期 p95 + 字幕滞后 p95」。
- **A3 解码成本**：实测 `RTF(2)` 与实际解码周期 p95。若 `r > 0.0625`，按 §6.1.1 的顺序**先缩窗口**（W=1s 时未节流区的 `r` 上限抬到 0.125），再谈放宽结构门；窗口每缩一次都要复测识别率（短促中文最容易退化）。

## 7. 执行顺序、风险与回滚

### 7.1 风险登记

| 风险 | 影响 | 缓解 |
| --- | --- | --- |
| 接管检测误报，人被反复打断 | 体验断裂 | 只认物理按下状态；排除代理自己注入的键码；位移阈值可调；环境变量一键关闭 |
| 代理把自己的注入误判成"人在打字" | skydive 每次输入后自我中止 | A-2 的 `skydiveInjectedKeys` 排除集合（第 3 版新增） |
| 效果校验阈值不当，误判 changed | 模型以为成功，其实没动 | 标定后再定；同源帧缺失时判 `effect_unknown` 而不是猜；前后帧由提交路径自己抓 |
| 效果校验把圆环/工作卡片算进差值 | 判定恒为 changed，校验形同虚设 | 引用计数的浮层排除器 + 同源掩码 + 抓帧串行化 |
| "无效果拒答"锁死用户的正常重复 | 用户连说两次"向下滚动"被拒 | 拒答只作用于模型动作；本地指令豁免；重新观察后清标记 |
| 解码窗口缩短后 ASR 质量下降 | 字幕与命令识别变差 | §6.2 标定；保留 6s 兜底开关 |
| 提前识别复用了一段不完整的文本 | 执行了半句话 | 增长 >15% 不复用；失败回落到整段转写 |
| 中途提问分支被模型用作动作通道 | 绕过白名单 | 问答分支永不派发；动作 JSON 被忽略并记诊断 |
| 本地指令表误匹配 | 执行了用户没说的话 | 词表保守；命中后仍走提交闸门与接管检查 |
| 合并窗口增加首动作延迟 | 体感变慢 | 窗口取 150ms；停词不走窗口；用 §6.1 的 p95 验证 |
| 效果校验的抓帧开销 | 每个成功动作多两次 GDI 抓帧（+降采样+均值差），且发生在**全局注入锁**内，可能挡住用户自己的输入 | 硬预算单帧 ≤150ms、合计 ≤300ms，超预算即判 `effect_unknown` 放弃校验；A-2 单独 PR，便于回退 |
| 接管软暂停期间丢掉用户语音 | 人被接管时正在说话，那句被当作"暂停期间的决策"丢弃，用户觉得"命令没反应" | 接管**只**拒绝动作 + 写 `pausedUntil`，**不清 `utterance`/partials**（区别于用户主动暂停）；暂停时长短（默认 5s）；状态漏斗提示"已暂停，等你说完" |
| `Local` 字段污染动作签名 | 若 `skydiveActionSig` 以后改成对整个 `skydiveToolCall` 求哈希，本地动作与模型动作的签名会不同 ⇒ 重复守卫**静默失效** | 签名算法**只按 `Tool`+`Args`**（`skydive_wake.go:893`），加字段时配测试钉住 |

### 7.2 建议 PR 切片

- PR-1 `skydive takeover guard`：探测缝（**低位取位语义**）+ 注入键排除集合（**skydive 私有**）+ 提交闸门接入（**判定点在 `skydiveRT.mu.Unlock()` 之后、派发之前**）+ **接管 → 软暂停**（直接写 `pausedUntil`，**不复用 `App.SkydivePause`**，见 A1）+ `takeoverStreak` 与两个新开关（`MACLAW_SKYDIVE_TAKEOVER_PAUSE` / `MACLAW_SKYDIVE_TAKEOVER_MAX`）+ 状态漏斗提示 + 诊断（`Phase:"control"` + `Reason:"human_takeover"`/`"pointer_moved"` + `Disposition`）+ 测试。
- PR-2 `skydive capture exclusion`：**引用计数的浮层排除器**（diff 循环、PNG 路径、提交路径共用）+ 圆窗矩形快照 + 抓帧串行化。**独立 PR，便于单独回退**。
- PR-3 `skydive effect check`：幅度指标（**双掩码签名**，与 `skydiveDiffTally` 一致）+ **前后抓帧合同（前帧在派发前、后帧在派发后、后帧写回复核代次）** + **两帧取景不一致 ⇒ `effect_unknown`** + **抓帧硬预算**（单帧 ≤150ms、合计 ≤300ms，超预算放弃校验）+ 无效果拒答（仅模型动作、**独立名单不与 `failedSigs` 混用**、拒绝写 reason）+ **新一轮观察**才清标记（不绑 `observeGen`）+ prompt 事实。
- PR-4 `skydive asr cost`：窗口收缩（**改 Go 侧 `SkydivePartialConfig` 的 `window_seconds`，回滚 env 在 Go 侧读**）+ 前端 RMS 端点的提前识别复用（**复用条件 = 绝对 ≤400ms 或相对 ≤15%，取宽者**）+ **前端本地断言**（结构门 1/2）与前端计数埋点（含**能力门 r** 的测量口径）。**验收门里的"前端上报"部分不在本 PR 落地**——那条通道属于 PR-10；本 PR 的验收完全由前端 vitest 断言承担（不依赖 Go 侧）。
- PR-5 `skydive question branch`：进度问句（零模型）+ 提问问句（无工具）+ `goal`/`taskActive` 状态（**本地指令不写 `goal`**、但置位 `taskActive`）。
- PR-6 `skydive local commands`：短语表 + 语源分片 + **已绑定 beat**（epoch/actorGen/source，nil beat 不允许）+ **`skydiveToolCall.Local` 字段**（豁免载体，签名算法不变）+ 重复守卫豁免（不变式变更，单独 PR 便于回退）+ 照常 observe。
- PR-7 `skydive onset reference frame`：参考帧保留与发送 + **指纹校验**（`lastModelImageHash`；全局图被别的流程换掉 ⇒ 不附参考帧）。
- PR-8 `skydive merge window`：片段合并窗（**可撤销待定窗口**）+ **`endpointSource` 标记**（`rms`/`vad`）+ **恢复说话必须显式撤销端点** + **tick 粒度约束**（250ms）。
- PR-9 `skydive goal memory`：目标句进 prompt + 记忆降级。
- PR-10 `skydive diagnostics panel`：前端面板 + 语音指标上报通道 + 诊断字段补齐（**含 `Disposition` / `OnsetAt` / `FirstCaptionMs` / `EndpointSource`**）+ 脱敏测试。

Phase C（A10–A14）在产品决策后按项各切一个 PR。

每个 PR 独立带环境变量回滚。

**不变式变更清单（第 6 版写死，取代"只有 PR-6 一处"的说法）**：①**PR-6** 引入 `skydiveToolCall.Local`，本地指令**豁免重复守卫**（整条：lastAction 与 recentSigs）与 **A2 的"无效果"名单**；②**PR-3** 若先于 PR-6 落地，A2 的本地豁免**没有载体**，先按"只有模型动作"实现，**豁免在 PR-6 合流**（PR-3 的描述里必须写明这条临时边界，避免两个 PR 互相等待）；③**PR-1** 新增 `takeoverStreak` 与接管→软暂停映射，**不解除武装**（连续 N 次才 disarm），因此**不触碰**任何被测试钉住的既有不变式；④A5/A8/A3 只新增字段与状态，不改既有不变式。

## 8. 测试与验收补充

> 第 3 版修订：原文引用的几个测试文件**当前并不存在**，且前端测试目录约定是 `__tests__/`。下表按真实路径重写，"新建"与"改现有"分开标。

| 项 | 测试落点 | 状态 | 关键断言 |
| --- | --- | --- | --- |
| A1 | `guiapp/skydive_takeover_test.go` | **新建** | 物理按键按下时动作未派发；**代理自己注入的键码不触发接管**；位移超阈拒绝；`ok=false` 不拦；诊断 reason；**接管后进入软暂停（`skydiveRT.pausedUntil` 被设置）且会话仍 armed**；连续多次接管才 disarm；既有 `foreground window changed` 路径不受影响 |
| A2 | `guiapp/skydive_effect_test.go` | **新建** | changed/unchanged/unknown 三态；**本地指令不被拒**；**用户动作连续无变化不解除武装**；重新观察清标记；帧环污染不误判；**浮层排除交错时帧里无圆环像素**；效果事实不超 360 rune |
| A3 | `guiapp/frontend/src/components/ai/__tests__/skydivePartialClock.test.ts`（HEAD 已有 `.test.ts` / `.v5` / `.v6` 三个；**`.v7` 是工作树未提交的新文件**，基线不算） + `guiapp/skydive_asr_test.go`（**新建**） | 前端**改现有**、Go 侧**新建** | 周期解码 ≤ 窗口上限；端点复用提前结果；说话恢复丢弃挂起；兜底走整段转写并记 `partial_mismatch`；**RMS 端点且复用成功时整段转写次数 = 0**（前提：提前识别已触发且复用条件成立；回落整段转写记 `partial_mismatch` 并单独计数）；VAD 端点允许兜底并计入分母（**端点来源由 `endpointSource` 标记区分**，否则这条门没有数据来源）；**Go 侧：`SkydivePartialConfig` 在 `MACLAW_SKYDIVE_EARLY_ASR` / `MACLAW_SKYDIVE_MERGE` / `MACLAW_SKYDIVE_PARTIAL_WINDOW` 各种取值下返回对应的 `early_asr` / `merge_ms` / `window_seconds`** |
| A4 | `guiapp/skydive_question_test.go` | **新建** | 进度问句零模型；提问问句无动作调用；goal/taskActive 不变；taskActive=false 时问句按普通命令处理；动作 JSON 被忽略 |
| A5 | `guiapp/skydive_onset_test.go` | **新建** | 两图/一图；解除后清空；参考帧不带来额外权限 |
| A6 | `guiapp/skydive_localcmd_test.go` | **新建** | 本地指令走提交闸门；**命中时不发起模型调用**（零模型收益可断言）；partial 阶段按键被白名单拒；"再滚一次"不被重复守卫拦（含 recentSigs 场景）；模型重复仍被拦；前端**不做**本地指令匹配 |
| A7 | `guiapp/frontend/src/components/skydive/__tests__/`（新）+ `guiapp/skydive_diagnostics_test.go`（**新建**） | 面板前端**新建**、Go 侧**新建** | 面板渲染 64 条；环内无原文；前端指标进入诊断环；一句话只一条聚合条目 |
| A8 | `guiapp/frontend/src/components/ai/__tests__/skydivePartialClock.test.ts` | **改现有** | 合并窗合并两句；**窗口内的新语音会撤销端点**（句子不被 `clearSentence` 摘走）；窗口超时才定稿；停词不走窗口；VAD 端点同样走待定窗口 |
| A9 | `guiapp/skydive_memory_test.go`（**新建**，与 A7 的 `skydive_diagnostics_test.go` 分开，避免同名冲突） | **新建** | 目标句进 prompt 且 ≤200 rune；降级摘要 ≤4 条且不含参数原文 |

**既有基线与被钉住的不变式**（改动必须让它们继续通过）：

- Go 侧 skydive 测试共 **155 个**（HEAD `a6f05b8e`，`go test ./guiapp/ -run TestSkydive`）：`skydive_test.go` 46、`skydive_v5_test.go` 22、`skydive_v6_test.go` 76、`skydive_work_window_test.go` **10**、`app_maclaw_llm_test.go` 1。（工作树里 `skydive_work_window_test.go` 另有未提交改动，会多出 2 个用例；基线以 HEAD 为准。第 3 版写的"156 个 / work_window 12"是把工作树状态当成了 HEAD。）
- 其中直接钉住本计划要碰的合同的用例：`TestSkydiveCommitRejectsStaleObserveAndActorGenerations`（`skydive_v5_test.go:246`，提交闸门）、`TestSkydiveSourceWhitelistRefusesDisallowedActions`（`:310`，来源白名单）、`TestSkydiveThreeFieldCheckTextIsConsumedNotClicked`（`:417`，核对不点击）。A2/A6 的不变式变更必须让这批用例继续通过；一旦需要改断言，必须在 PR 描述里写明"改的是哪条不变式、为什么"。
- 前端：`cd guiapp/frontend && npm test`（`vitest --run`，见 `guiapp/frontend/package.json`），skydive 相关用例在 `frontend/src/components/ai/__tests__/` 与 `frontend/src/components/layout/__tests__/`。
- **回归基线**：Phase A 开工前先取 `go test ./guiapp/ -run TestSkydive` 与前端 `npm test` 的全绿基线；每个 PR 结束后重跑。

**第 5 版新增断言（第四轮修掉的问题，必须钉住）**：

| # | 断言 | 对应问题 |
| --- | --- | --- |
| A2-6 | `skydiveGridMeanAbsDiff` 的签名与 `skydiveDiffTally` 一致（**两份掩码**）；前后帧各自算掩码；某格被任一帧掩码排除即不计入 | 掩码签名错误 |
| A3-7 | 周期解码的**实际间隔**（相邻两次完成之差）p95 ≤ 400ms；RTF 上报口径为"每秒语音消耗的 wall-clock" | RTF 门不可达 |
| A6-8 | 本地指令命中时**模型调用次数为 0**；未命中时才走模型 | 拦截点未点名 |
| A8-9 | 合并窗口内的新语音**撤销端点**（`sentenceGen` 不变、缓冲未被 `clearSentence` 清空） | 合并窗落点不可实现 |
| A1-10 | 接管后 `skydiveRT.armed` 仍为 true、`pausedUntil` 被设置、`skydiveRT.pausedUntil` 过期后自动恢复 | 接管处置代价不对称 |
| A1-11 | 接管判定发生在 `skydiveRT.mu.Unlock()` **之后**、派发之前（断言持锁期间未调用 disarm/pause，避免 `sync.Mutex` 不可重入导致的自死锁） | 判定位置会自死锁 |
| A1-12 | 接管软暂停**不清** `utterance`/partials（与用户主动暂停 `App.SkydivePause` 的语义不同，接管路径只写 `pausedUntil` + 诊断/状态）；`takeoverStreak` 未达上限时**不** disarm | 接管路径误用用户暂停语义，会丢掉在途语音 |
| A2-11 | 前后帧的 `OriginX/OriginY/Width/Height` 不一致时判 `effect_unknown`、**不做比较**（前台窗口变化场景） | 取景不一致导致系统性误判 |
| A2-12 | 抓帧耗时记在**输入注入锁**的账上：断言单帧抓帧超时 ≤150ms（或抓帧已移出注入锁） | 抓帧挡住用户输入 |
| A3-8 | 复用条件对短句（<1.1s）**不恒失败**：绝对增长 ≤400ms 或相对 ≤15% 取宽者；回落整段转写必须记 `partial_mismatch` | 15% 相对门对短句恒失败 |
| A3-9 | 上报 `r`（ASR 每秒音频的墙钟）并按 §6.1.1 的模型判定：**能力门 `r ≤ 1/24`** 通过时才断言相对门 `R(2) ≤ R(6)/3` | 门与节流区不自洽 |
| A6-11 | 本地指令提交的 beat **必须已绑定**（`epoch`/`actorGen`/`source` 非空）：断言不会构造 nil beat，且不走 `skydiveToolAllowedForSource("")` 的全放行分支 | nil beat 跳过白名单/代次/预算 |
| A6-12 | 本地指令**仍做一次 observe**（前台窗口守卫以最后一次 observe 为准），因此不能宣称"省掉截图" | 收益口径与守卫冲突 |
| A8-12 | `endpointSource`（`rms`/`vad`）存在且分别计数；RMS/VAD 两条端点路径都能产生该标记 | "按来源分列"没有数据来源 |
| A8-13 | 合并窗的实际延迟落在 tick 粒度内（0–250ms），停词与 `clearSentence` 不被误触发 | 窗口粒度与 tick 冲突 |
| A5-8 | 参考帧**指纹不匹配**（全局 `lastModelImage` 被别的 computer_use 流程换掉）⇒ 不附参考帧，退回单图 | 参考帧可能取到别人的图 |
| A6-13 | 本地指令**不写** `goal`，但提交成功后**置位** `taskActive` | 本地指令污染任务目标 |
| A7-4 | 诊断字段 `Disposition` / `OnsetAt` / `FirstCaptionMs` / `EndpointSource` 存在，且能被 `SkydiveDiagnostics()` 读到 | §6.1 的指标没有字段来源 |
| A2-13 | `effect_unknown`（掩码缺失 / 取景不一致 / 抓帧超预算）**不写**无效果名单、**不拒答**、**不解除武装** | 未知态被当成"无效果"误伤 |

**第 6 版新增断言（第五轮修掉的问题）**：

| # | 断言 | 对应问题 |
| --- | --- | --- |
| M-1 | 批内接管率的**分母 = `commit` + `control` 条目数**；批内 `commit` = 0 时该指标**不产出** | 接管率分母可能为 0 |
| M-2 | 接管条目自带 `Disposition`（`pause`/`disarm`），可与 `Phase:"pause"` 的普通暂停条目区分 | 处置分布算不出来 |
| M-3 | `skydiveActionSig` 对**本地指令与模型指令算出同一个签名**（只按 `Tool`+`Args`） | `Local` 字段污染签名 |
| M-4 | 接管软暂停**不**清 `utterance`/partials，`App.SkydivePause` 的清理副作用不发生在接管路径 | 接管会丢掉在途语音 |

## 9. 与 AnyDive 的参考映射

| 上游文件 | 本次取用的部分 | 对应本地落点 |
| --- | --- | --- |
| `app/input-guard.js` | `actionGuard` 派发前检查、`windowsTyping(held, ignored)`（含**忽略代理注入键码**）、`limits` 阈值表 | A1、A12 |
| `app/pilot/execute.js` | 每步前复查、`wait()` 每 ≤40ms 复查、60 字符分块打字与已输入字符数 | A1、A2（思路） |
| `app/controls/guard.js` | `Guard.after` 动作后 diff、`signature` 动作签名、重复无进展拒绝、**重新观察清标记** | A2 |
| `app/freefall/change.js` | `thumbnail` 96×60 灰度、`diffScore` 平均绝对差、`ChangeGate` 基线保持 | A2 |
| `app/speech.js` | `Speech.push` 提前识别（提前约 280ms）、`pending` 复用、前导音频 | A3 |
| `app/dictation.js` | `flush` 合并窗、停词例外、语音延迟指标 | A8、A7 |
| `app/pilot/session.js` | progress 分支（本地答）与 question 分支（无工具、goal 不变、`wire.previous` 清空）、`speaking()` 起始帧、预算、p50/p95 | A4、A5、A7 |
| `app/pilot/memory.js` | 降级为摘要、上下文预算 | A9 |
| `app/pilot/dsl.js` | 行式动作协议、批尾 observe、危险动作标记 | A10、A11、A14 |
| `app/pilot/stream.js` | 早执行白名单（**本地不具备前提，见 §10**） | 不借鉴 |
| `app/commands.js`、`app/shortcuts.js` | 双语短语表、15 秒窗口、"再滚一次"（上游命中即清、一次性） | A6 |
| `app/freefall/safety.js` | deny/confirm 分级、跨动作累计 | A14 |
| `app/windows/scope.js` | `WindowFromPoint` 命中测试、边界逐字段相等、作用域动作限制 | A13 |
| `app/windows/trace.js`、`trace-view.js` | 回合级 trace 面板、状态与耗时、被跳过的命令 | A7 |
| `app/freefall/redact.js` | 出进程脱敏 | A7 |
| `app/freefall/plan.js` | 编号化计划预览 | 不借鉴（本地已有工作卡片与落点圆环，见 §10） |
| `app/silero.js` | onnxruntime-web 跑 Silero | 不借鉴（本地后端已有 Silero，见 §10） |
| `app/label-worker.js`、`app/pointing.js` | OCR 点名定位 | 不借鉴（本地已有 `computer_find` + SoM） |

## 10. 明确不借鉴

| 上游做法 | 不借鉴的理由 |
| --- | --- |
| `pilot/stream.js` 的流式早执行 | 本地模型调用不是流式（`skydiveAskModelProd` 一次性请求），要借必须先改模型通道，代价远大于收益 |
| OCR 文字定位点击 | 本地已有 `computer_find` + SoM 标注，OCR 是重复建设 |
| `freefall/plan.js` 的编号计划预览 | 本地已有工作卡片（`skydive_work_window.go`）与落点圆环，编号预览是形态重复；真要编号化应在 A7 的面板里做 |
| onnxruntime-web 跑 Silero | 本地后端已有 Silero（`guiapp/skydive_vad.go`），Electron/WASM 路线不适用 |
| Electron / koffi FFI / desktopCapturer 整条栈 | 与本地 Go + Wails3 架构不符 |
| 机器人侧（LIBERO / RoboDojo / ROSWorld / 轨迹评分） | 与本地桌面代理场景无关 |
| `freefall/safety.js` 的 shell 破坏性模式 deny | 本地 `computer_type` 已走 `cuHandleType` 的付款/密码/安全窗口拒绝；shell 风险由既有工具面覆盖，**仅借其"Enter/删除类要确认"的分级思路**（A14） |
| 上游 `Memory` 的 75 字原文摘要 | 本地决策记忆**存**用户语音原文（`skydiveBeatRecord.Utterance`，`skydive_memory.go:177`，经 `redactCredentialText` 脱敏 + 截断 80 rune；prompt 里以"操作者说："呈现，`:246-248`），但**刻意不存屏幕文本与工具参数原文**（诊断环只存 `arg_keys`/`text_len`/`arg_hash`）。上游 75 字摘要针对的是**模型对话轮次**（`pilot/memory.js` 存 30 轮全文），本地根本没有"对话轮次"这个对象——本地存的是**结构化动作记录**。所以"不引入 75 字原文摘要"的理由不是"本地不存文本"（第 3 版这么写是**错的**），而是"上游那个对象在本地不存在" |

## 11. 评审方法备注

1. 上游结论全部来自 AnyDive main 分支源码阅读（`anydive/app/**`），README 的对比表只作为"上游声称的能力"在 §3 引用，未作为设计依据。
2. 本地现状结论以 **HEAD `a6f05b8e`** 的代码为准；本文所引行号经 grep/read 逐条核对（第 2、3、4 版各重新核对一遍）。**行号口径**：一律以 **HEAD** 为准，用 `git show HEAD:<path>` 定位——工作树里 `guiapp/frontend/src/components/ai/skydivePartialClock.ts`、`guiapp/skydive_asr.go`、`guiapp/skydive_work_window.go`、`guiapp/skydive_work_window_test.go`、`guiapp/frontend/wailsjs/go/main/App.js`、`App.d.ts` 等存在未提交 WIP，直接读工作树会得到**与本文不符的行号**（第 4 版统一修正了前端全部引用；**第 5 版再次全量复核：前端每一处行号都重新按 HEAD 定位**，并因此撤下两处依赖 WIP 的引用——`SkydiveCaptureStage` 与 `skydiveWindowBinding` 在 HEAD 不存在）。
3. 旧评审文档 `docs/skydive-review-improvement-plan-zh.md` 的多条结论已被后续代码推翻，本文 §2 逐条列出差异，避免两份文档互相打架。
4. 本文未运行构建与测试（本轮只出设计）；Phase A 开工时须先取 §8 的基线，并按 §6.2 完成标定。
5. 前两轮计划评审由独立审查执行，结论与修订见 §12.1、§12.2。
6. **第三轮（§12.3）的评审方式与前两轮不同**：两次委派独立审查子任务均因工具参数错误失败（`Tool 'run_code' arguments violate 'required'`），本轮改为**作者自查 + 逐条回代码核对**——把全文每个 `file:line` 在 HEAD `a6f05b8e` 上重新定位（用 `git show HEAD:<path>`，避免被工作树未提交的 WIP 带偏），并逐条核对调用链的时刻与归属。这比独立审查弱，**落地前建议再请一轮独立复核**，尤其是本轮改写的 A2 接缝。
7. **第四轮（§12.4）= 作者自查 + 独立审查，两者都并入第 5 版**：作者侧把每个落点在 HEAD `a6f05b8e` 上重新定位（派发前后帧、掩码口径、两个语音入口、`finalizeEndpoint` / `endpointPending` 状态机、暂停通道），并把 §6.1 的性能门按**含 inflight 节流的完整模型**重算、把指标行与 §10/A9 的口径统一。独立审查侧（第 4 轮委派的后台子任务）返回 **13 条发现（F1–F13）**，其中 F1 / F2 / F4 / F5 / F6 判定为 critical，逐条处置见 §12.4.2。**注意独立审查只能读工作树**（它无 shell，跑不了 `git show HEAD:`），所以它报的行号差异要与本文的 HEAD 口径逐条对齐：经核，F9（`skydive_work_window.go:430/441`）是**工作树 WIP 的行号**，HEAD 仍是 `:385/:396`（本文不改）；F11（前端两套互斥行号）成立，本文已全量按 HEAD 重刷。
8. **第五轮（§12.5）= 作者自查 + 逐条回代码核对**，重点换了一个角度：前四轮查的是"接缝对不对"，本轮查的是"**指标算不算得出来**""**PR 切片有没有覆盖上一轮引入的新依赖**""**共享全局量归谁**"。核对方式仍是 `git show HEAD:<path>`（本轮重点核了 `skydive_memory.go` 的诊断相位集合、`computer_use_vision.go`/`tools_computer_use.go` 的 `lastModelImage` 写入方、`skydive.go:167-171` 的 `skydiveWrote` 语义）。本轮**没有再委派独立审查子任务**（上一轮的 13 条已全部并入第 5 版）；**落地前建议对 A5 的指纹方案与 A2 的 `effect_unknown` 再请一轮独立复核**——这两处是本轮新增的，且都依赖既有全局状态的可变语义。

## 12. 评审记录

### 12.1 第一轮计划评审（第 2 版修订依据）

评审对象：第 1 版（2026-12-20 初稿）。评审方式：独立审查，逐条核对本地 HEAD `a6f05b8e` 的代码引用、AnyDive main 的上游行为、仓库硬约束（AGENTS.md）、可执行性与可测性、文档结构约定。

**发现与处置**：

| # | 级别 | 问题 | 处置（第 2 版） |
| --- | --- | --- | --- |
| 1 | critical | A3 的"一句只解码一次"与"≤2 次/句"在本地 live partial 路径下不可达（周期解码未被关掉） | A3 重做为"窗口收缩 + 端点提前识别复用"；验收门换成"解码成本 ≤2× 实时"与"句尾整段转写 = 0" |
| 2 | major | A3 兜底写错：现状句尾走的是**整段**转写，不是整窗 | A3 第 4 点改为"整句缓冲转写（与现状同语义）"，并写明代价 |
| 3 | major | A2 用帧环最新帧当基线不可靠（diff 循环并发抓帧会污染） | A2 改为提交路径自己在同一接缝抓前后帧，并说明并发污染场景的测试 |
| 4 | major | A2 未指定抓帧路径与掩码：缩略图路径不隐藏圆窗/工作卡片，判定会恒为 changed | A2 新增"抓帧合同"四条（自抓前后帧、同源同掩码、隐藏自有浮层、位置与超时） |
| 5 | major | A1 引入第二个输入探针，未说明与既有 `systemInputIdleDuration` 的关系（其非 Windows 桩返回 0 = "刚有输入"） | A1 写明不复用及原因，另立语义明确的探针 |
| 6 | major | A1 上游"等待期每 40ms 复查"的引用落错文件 | 改引 `app/pilot/execute.js` 的 `wait()`；并修正上游判定顺序（先 physicalClick 后 typing） |
| 7 | major | A6 的"再滚一次"会被 `skydiveRepeatsLastSig` 拦下；本地指令的语源归属未定 | A6 明确语源分片（partial 只放滚动，voice 放全集）+ 显式不变式变更（本地指令豁免重复守卫，但不豁免失败守卫/预算/接管） |
| 8 | major | A14 的"工作卡片上问一次"与卡片只读 HUD 契约冲突 | A14 确认通道改为语音短语 + 侧栏按钮；卡片只显示，走状态漏斗，超时默认拒绝 |
| 9 | major | A4 把上游 progress 分支与 question 分支混为一谈 | A4 拆成两个分支：进度问句零模型回答，提问问句走无工具模型调用 |
| 10 | minor | 多处行号不准（差分常量、`beat.actions>=1`、停词镜像、前台拒绝文案） | 第 2 版按 HEAD 逐条重新核对并更正（见 §2 与各节） |
| 11 | minor | 依赖描述自相矛盾；PR 切片缺 A5/A8 且把两件事塞一片 | §5.1 重写依赖（**A-4 自带 goal**，A-9 只在 prompt 层复用）；§7.2 拆成 PR-1..PR-9 |
| 12 | minor | 新文件命名缺 build tag，与仓库 `_windows.go`/`_other.go` 惯例不符 | A1 文件改为 `skydive_takeover_windows.go` / `skydive_takeover_other.go` 并注明 `//go:build` |
| 13 | minor | 提示文字若直接操作窗口会绕过状态漏斗 | A1/A14 明确只走 `skydiveEmitStatusPayload` → `skydiveWorkWindowSyncStatus` |
| 14 | minor | §6 多个指标没有数据来源（缺分母、缺前端→Go 通道） | A7 新增前端指标上报方法与绑定同步要求；§6 标注每个指标的数据来源与"需补的字段" |
| 15 | minor | A5 未定义参考帧保留期与预算 | A5 补"每次 observe 覆盖、解除时清空、1500ms 内有效" |
| 16 | minor | 文档结构未对齐同类计划（缺版本说明块、评审记录、测试与验收补充） | 补 §8 测试与验收补充、§12 评审记录与头部版本说明块 |

### 12.2 第二轮计划评审（第 3 版修订依据）

评审对象：第 2 版（2026-12-20）。评审方式：独立审查，重点验证第 1 轮修订是否成立，并复核第 1 轮未触及的引用与可测性。

**发现与处置**：

| # | 级别 | 问题 | 处置（第 3 版） |
| --- | --- | --- | --- |
| 1 | critical | 第 2 版的"解码音频秒数 ÷ 语音秒数 ≤2×"**同样不可达**（周期解码每 250ms 跑 W 秒窗口 ⇒ 约 4W 倍，W=2 已是 8×），且分子衡量的不是真实成本 | A3 验收门换成"结构门（窗口 ≤2s / 句尾整段转写 = 0）+ 性能门（ASR wall-clock RTF ≤0.5）+ 相对门（≤ 基线/3）"，并把 4W 推导写进文档 |
| 2 | critical | A2 的浮层藏/显**不是引用计数、也不恢复状态**：`skydiveHideCircleWindow`（`skydive_circle_windows.go:38`）已隐藏时是空操作，`skydiveShowCircleWindow`（`:51`）只要圆窗"已放置"就显示，不管谁藏的 | A2 抓帧合同升级为**引用计数的浮层排除器**，diff 循环 / PNG 路径 / 提交路径三处共用；圆窗矩形在藏的那一刻快照；加互斥量串行化"藏→抓→显" |
| 3 | critical | A2 的"无效果拒答"与 A6 的豁免口径未打通；且 `skydiveRepeatsLastSig` 匹配的是 `lastAction` **或 recentSigs 任意一条**（最多 6 条，`skydive_memory.go:192`），比"上一个动作"宽得多 | A2 写死"拒答只作用于模型发起的动作"，本地指令同样豁免，**用户动作的无效果绝不解除武装**；重新观察后清标记（对标上游）；A6 的豁免扩到整条守卫 |
| 4 | major | A1 未排除 skydive 自己的注入：本地走 `SendInput`（`corelib/guiautomation/input_windows.go:24`、`:171`、`:253`），合成按键会更新异步键态，`GetAsyncKeyState` 分不出来；上游用 `ignored` 键码集合解决 | A1 新增 `skydiveInjectedKeys`（键码→计数，注入前后登记/释放），硬接管只认物理输入 |
| 5 | major | A4 的"有任务在跑"未定义：`skydiveRT.goal` 今天不存在，且"每次指令都写 goal"意味着 `goal != ""` 只表示"曾经有过指令" | A4 新增持久状态位 `skydiveRT.taskActive`（提交动作置位；完成/解除/升级清零），question 分支用它判定 |
| 6 | major | §6.1 三个指标算不出来：接管"误报率"无真值、"命中率"前端看不见别的应用里的操作且无关联键、"本地命中率"缺 `LocalHit` 字段 | §6.1 重写：删除两个不可算指标，新增"接管时输入活跃度（`HumanIdleMs` 分布）"与 `LocalHit`/`Actions`/`Effect` 字段需求 |
| 7 | major | PR 次序倒置：PR-3（A3）的验收门依赖前端上报，而该通道在 PR-9 | PR-4 的验收改为**前端本地 vitest 断言**（结构门），Go 侧通道留给 PR-10；§7.2 重排为 PR-1..PR-10 |
| 8 | major | §8 引用的 4 个测试文件当前不存在，前端 vitest 基线实为空 | §8 按真实路径重写（新建 vs 改现有分开标），并补 Go 侧 156 个 `TestSkydive*` 基线与被钉住的不变式用例名 |
| 9 | minor | A4 上游文案与行为被写错：问句 instructions 是 "in **their** language"，且 question 分支的 `finish()` **确实**清了 `wire.previous` | A4 更正文案，并补上 `wire.previous` 清空这一条 |
| 10 | minor | A7 未给绑定同步的具体命令；本仓库并不跑 `wails3 generate bindings` | A7 给出"手工同步 App.js/App.d.ts + `go run scripts/check_wails_bindings.go`"（或走既有窗内绑定的轻路线），并引 AGENTS.md 的既有记录 |
| 11 | minor | 前端每次解码上报一条会冲掉 64 条诊断环 | A7 要求**一句话一条聚合条目** |
| 12 | minor | A6 与上游行为不一致未说明：上游 `LocalCommands.match()` 每次命中即 `reset()`，"再滚一次"是一次性的 | A6 写明本地保留 15 秒可重复是**有意偏离**，并写清清空规则 |
| 13 | minor | 上游提前识别的提前量算错：6 块静音（240ms）vs 端点 13 块（520ms）⇒ 提前约 280ms | A3 更正为"提前约 280ms" |
| 14 | minor | 行号微偏：`skydiveCaptureFrame` 在 `skydive_diff.go:83`（原写 :84）；前端行号当时按工作树 WIP 记（`skydivePartialDue` 记作 :73），**与本文声明的 HEAD 基线不符** | 第 3 版更正前者；**第 4 版统一前端行号为 HEAD 口径**（`skydivePartialDue` = `:25`），并新增一条全局约束（见 §11 备注 2） |

评审结论：第 2 版的方向成立，但验收门仍不可达、浮层藏显的并发模型不成立、探针会自伤、任务状态与指标口径仍悬空；第 3 版逐条修正后，A1–A4 的验收门均可测且不与既有不变式冲突（A2/A6 含 2 处显式标注的不变式变更）。

### 12.3 第三轮计划评审（第 4 版修订依据）

评审对象：第 3 版（2026-12-20）。评审方式：**本轮两次委派独立审查子任务均因工具参数错误失败**（`Tool 'run_code' arguments violate 'required'`），因此改为**作者自查 + 逐条回代码核对**：对全文引用的每个 `file:line` 在 HEAD `a6f05b8e` 上用 `git show HEAD:<path>` 重新定位（Go 侧 5 个测试文件的 `func TestSkydive` 计数、前端 `skydivePartialClock.ts` 的全部引用行、`skydive_wake.go`/`skydive_diff.go`/`skydive_memory.go`/`skydive_asr.go`/`computer_use_capture.go`/`skydive_circle_windows.go`/`skydive_work_window.go` 的接缝行号），并把工作树与 HEAD 的差异（`skydivePartialClock.ts`、`skydive_asr.go`、`skydive_work_window_test.go` 等未提交 WIP）单独标出。

**发现与处置**：

| # | 级别 | 问题 | 处置（第 4 版） |
| --- | --- | --- | --- |
| 1 | critical | **A2 的前后帧时机不可实现**：第 3 版把"前后帧"都放在 `skydiveCommitLocked` 返回之后抓取——那时动作**已经派发**，"前帧"里已含动作效果 ⇒ 前后必然几乎相同 ⇒ **永远判 unchanged、拒答永不触发**，A2 形同虚设 | A2 重写落点：**前帧在 `skydiveRunToolWithEntered` 派发之前**（`skydive_wake.go:735` 之后、`:736` 之前），**后帧在派发返回后**（`:743` 之后）；后帧写回前**复核 epoch/armed**（复用 `:753-759` 既有模式），否则陈旧结果会写进新一轮会话 |
| 2 | critical | **A2 的"无效果拒答"与既有 `skydiveRepeatsLastSig` 关系没写清**，且"复用 `skydiveRepeatedFailedSig` 的机制"是错的：该表在**成功**时被 `delete`（`skydive_memory.go:193`）、失败时才自增（`:201`），"成功但无变化"塞进去会被立刻抹掉 | A2 写清增量真身（首次即拒 / 拒答写 reason / 事实进 prompt），并规定**独立名单**（如 `noEffectSigs`），不复用也不修改 `failedSigs` 语义 |
| 3 | critical | **A2 的"重新观察后清标记"绑 `observeGen` 会自我清零**：提交成功路径自己就 `observeGen++`（`skydive_wake.go:779`），标记活不到下一拍 | 改绑**只由模型观察触发**的新计数 `observeRound`；并补测试断言"成功动作后标记仍有效、仅新一轮观察才失效" |
| 4 | major | **A2 的抓帧路径假设错误**：`skydiveCaptureFrame` 优先走 GDI 缩略图路径，而**该路径既不藏圆窗也不藏工作卡片**（隐藏只在 PNG 路径 `captureComputerUseScreen:80-95`）；`skydiveReadForeground` 也只藏圆窗 | A2 补正：排除器必须**包住 `skydiveCaptureFrame` 这个函数本身**，覆盖两条路径，并**纳入工作卡片**（否则卡片浮在主窗口上时判定恒为 changed） |
| 5 | major | **A1 的注入键登记点选错**：写在 `cuHandleType`/`cuHandleKey`（全应用共用的 computer_use 处理器）内部，且闸门在**派发之前**判定、那时注入已结束 | A1 改为**包住派发动作**的登记（进入派发前登记会按下的键码、返回后销号），集合归 skydive 私有，**不写进 `corelib/guiautomation`** |
| 6 | major | **A1 的指针锚点取在"观察时"不可用**：观察发生在模型决策之前，与派发之间隔着数秒，人在此期间正常动鼠标是常态 ⇒ 把正常使用判成接管 | 锚点改为**skydive 自己上次移动指针之后的位置**，派发前再取当前指针做差；注入完成后才更新基线 |
| 7 | major | **A3 的开关在前端不可达**：A3/A8 的逻辑在 TypeScript 里，浏览器沙箱**没有 `process.env`**；第 3 版"可用环境变量调"若理解为前端读 env 则不可实现 | 明确**窗口长度的唯一真源**是 Go 侧 `SkydivePartialConfig` 的 `window_seconds`（`skydive_asr.go:133`），改 2s 只改那一处；开关一律 Go 侧读 env 后经既有通道下发（先例 `MACLAW_SKYDIVE_PARTIAL_FULL`） |
| 8 | major | **A3 的"端点前 280ms"没有本地对应量**：上游靠静音块计数，本地端点有前端 RMS（800ms）与**后端 Silero VAD** 两条，后端 VAD **只在端点到达时通知**，无从提前 | A3 补正：提前识别只覆盖**前端 RMS 端点**（约 520–600ms 静音处触发），**VAD 端点保留整段转写并计入兜底**；§6.1/§8 的门改为"**RMS 端点 = 0，VAD 端点允许兜底**" |
| 9 | major | **A3 的"取消整段转写"指错了入口**：本地句尾走 `finalizeEndpoint` 的 `handlers.transcribe(wav)`（`skydivePartialClock.ts:255` → `TranscribeAudioBase64`），周期解码走 `transcribePcm`（`:320` → `SkydiveTranscribePCM`），是**两个 Go 入口**，不能指望复用 partial 的结果 | A3 写明捷径作用在 `finalizeEndpoint` 上；并补 PCM 通道的 reqId 代次约束（提前识别需独立 `earlySeq`，否则与周期解码互相作废，`skydive_asr.go:99-107`） |
| 10 | major | **A4/A9 会重复造 `goal`**：本地已有 `skydiveRT.utterance`（`skydive_partial.go:88`/`:331`）存最近一句用户原话；第 3 版称"skydive 不保留用户的目标句"并直接新建 `goal`，未说明二者语义差别 | A4/A9 写清：`utterance` = "刚说的这句"（每句覆盖），`goal` = "这轮任务的目标"（跨句保持）；写入只认**定稿**指令，partial 不写；清理与任务结束同生命周期；并纠正"本地不存用户文本"的事实（见 #12） |
| 11 | minor | **A5 会与既有 `globalComputerUse.lastModelImage` 重复**：该字段已存在且**已在 snap/restore 里**（`skydive.go:1151`/`:1185-1187`），再造一份会出现两份 base64 与"解除武装后被恢复"的错位 | A5 改为**不新增图片字段**，只在 `skydiveRT` 加时间戳，参考帧读既有 `globalComputerUse.lastModelImage`；解除武装由快照/恢复负责，无需额外清图 |
| 12 | minor | **§10 的隐私口径陈述与代码相反**：第 3 版写"本地决策记忆刻意不存用户文本"，但 `skydiveBeatRecord.Utterance`（`skydive_memory.go:177`）**存的就是脱敏后的用户原话**（≤80 rune），prompt 里还以"操作者说："呈现 | §10 更正为"存用户语音原文（脱敏+截断），不存屏幕文本与工具参数原文"；"不借鉴 75 字摘要"的理由改为"上游那个对象（对话轮次）在本地不存在" |
| 13 | minor | **§8 的测试基线数字把工作树当成了 HEAD**：`skydive_work_window_test.go` 在 HEAD 是 **10** 个用例（工作树未提交改动后才是 12），总数 **155** 而非 156；`.v7` 前端测试文件是工作树未跟踪文件；`skydive_memory_test.go` 被 A7 与 A9 同时占用 | §8 更正为 HEAD 口径 155 个（46/22/76/10/1），标注 `.v7` 不计入基线，A7 改用 `skydive_diagnostics_test.go`、A9 保留 `skydive_memory_test.go` |
| 14 | minor | **§6.1 接管率分母跨窗口**：诊断环是 64 条滚动缓冲，用"至今累计动作数"作分母会随时间失真；另缺"拒答次数"这一可观测项（既有重复守卫分支不写 reason） | 改为**批内相对量**（同批 commit 条目数作分母）；补"无效果后拒答次数"指标，并要求 A-2 写 reason |
| 15 | minor | **A7 的绑定同步方向没写清**：`check_wails_bindings.go` 只校验"前端动态引用 → App.js 导出"与"App.js 导出 → Go 方法 + 参数个数"两个方向，**不**校验"Go 有方法但 App.js 没有" | A7 写明检查方向与后果：走窗内绑定按名调用**不必**改 `App.js`/`App.d.ts`；走生成模块则必须补齐导出且参数个数一致；`App.js` 已有导出**只能加不能删** |
| 16 | minor | A1 判定位置未说明与注入豁免的先后 | 补：判定在派发之前进行，此刻 `skydiveInjectedKeys` 只可能含上次派发残留，物理键判定可靠 |

评审结论：第 3 版的**条目划分、优先级、验收门形态**成立，问题集中在"接缝的时刻与归属"与"跨端约束"两类。第 4 版逐条修正后：A2 的前后帧时机与清除点、A1 的锚点与注入登记、A3 的开关通道与端点来源、A4/A5/A9 的字段归属均可落地，且不新增任何对既有不变式的放宽（A2/A6 仍是仅有的 2 处显式不变式变更）。本轮仍**只出设计，未改代码、未运行构建与测试**。

### 12.4 第四轮计划评审（第 5 版修订依据）

评审对象：第 4 版（2026-12-20）。评审方式：**作者自查 + 逐条回代码核对 + 一次独立审查**（独立审查子任务于第 4 轮后台委派，其结果在本轮定稿前返回，逐条处置见 §12.4.2）。核对范围：本轮改动的落点（`skydive_wake.go` 的派发前后帧位置、`skydive_diff.go:317-322` 的掩码口径、`skydive_partial.go:71/312` 两个语音入口、`skydivePartialClock.ts` 的 `finalizeEndpoint` / `endpointPending`、`skydive.go:254/498/815` 的暂停通道）、§6 指标口径、A9 与 §10 的隐私口径一致性、Phase 表与 §0 验收项 3 的对齐。

### 12.4.1 作者自查发现

**发现与处置（第 5 版）**：

| # | 级别 | 问题 | 处置（第 5 版） |
| --- | --- | --- | --- |
| 1 | critical | **A1 的接管处置代价不对称**：第 4 版把"硬接管"映射成解除武装，但本地 `skydiveDisarmWithReason`（`skydive.go:774`）→ `skydiveDisarmCore` 是**终态**（会话停止、麦克风停止，用户必须重新点按才 Armed）；上游 AnyDive 命中接管**只是 `Paused`**（`input-guard.js`：`Paused · Keyboard input detected`）。误判一次（碰下鼠标 / 按住修饰键）的代价 = 整轮会话报废 | 改为**硬接管 → 软暂停**：复用既有 `skydiveRT.pausedUntil` / `skydivePausedLocked`（`skydive.go:254`、`:498`）与 `App.SkydivePause`（`:815`），连续多次硬接管才升级 disarm；**不新增任何前端状态**（`App.SkydivePause` 已写诊断 `Phase:"pause"` 并发状态负载，工作卡片本来就读 `skydive.phase`）。若产品坚持即 disarm，必须补"不自动重武装"与"已停止，请重新点按"提示（同样走既有状态漏斗） |
| 2 | critical | **A3 的性能门与结构门不自洽**：周期解码每 250ms 跑 W 秒窗口 ⇒ 每秒语音的 ASR wall-clock = `r × W / P`，要不超实时须 `r ≤ P/W`；W=2s ⇒ r ≤ 0.125，W=6s ⇒ r ≤ 0.042。**（本条在独立审查后修正：初稿的推导漏掉了 inflight 节流，最终结论见 §12.4.2 的 F2）** | 新增 **§6.1.1 完整模型**（含节流）：`R(W)=min(W/P, 1/r)`、`RTF(W)=min(r·W/P, 1)`；性能门改为 **RTF ≤0.5（前提 `r ≤ 0.0625`）且实际解码周期 p95 ≤400ms**，并新增**能力门**（先测 `r ≤ 1/24`）与相对门的适用前提；实测超标时**先降窗口**再谈放宽结构门 |
| 3 | major | **A2 的幅度指标掩码签名写错**：第 4 版写 `skydiveGridMeanAbsDiff(prev, next, prevMask)`，与既有 `skydiveDiffTally(prev, next, prevMask, nextMask)`（`skydive_diff.go:322`）不一致；`skydiveBuildDiffMask`（`:216`）依赖**每帧自己的 meta**，共用一份掩码会拿后帧的裁剪几何去遮前帧的格子 | 改为**双掩码**签名，排除规则沿用既有口径 `skydiveMaskedAt(prevMask, i) || skydiveMaskedAt(nextMask, i)`（`:317-319`）；§8 新增断言 A2-6 钉住 |
| 4 | major | **A6 的"零模型"收益没有点名拦截点**：第 4 版只说"命中就产 `skydiveToolCall` 走 `skydiveCommitAction`"，没说命中判定发生在哪；若判定落在模型调用之后，收益直接落空 | 点名两个 Go 侧入口：句尾定稿 `App.SkydiveFinishUtterance`（`skydive_partial.go:312`，`:314` 已先处理停词/取消标注短语）、句中 partial `App.SkydiveHearPartial`（`:71`，`:76` → worker `:141` → `:195` → 模型调用 `:273`）。前端**不做**本地指令匹配（前端 tick 的停词快捷判定 HEAD `:330` 保留，但本地指令表若在前端匹配就会绕过白名单与接管检查，与「不走旁路」冲突）；§8 新增断言 A6-8（命中时模型调用数 = 0） |
| 5 | major | **A8 的合并窗落点不可实现**：第 4 版说"端点后开 150ms 窗口"，但本地端点收敛在 `finalizeEndpoint`（`skydivePartialClock.ts:239`），它一进来就 `inflight = true` 并 **`clearSentence()` + `sentenceGen++`**（`:248-249`）——句子已被摘走，「等 150ms 看有没有新语音」无从谈起 | 落点改为**端点判定处**：tick 的端点分支（HEAD `:305-309`）改成置一个**可撤销的待定窗口** `mergePendingUntil = now + mergeMs`，窗口内若有新有声 chunk 则**撤销端点**（句子仍在缓冲里继续累积）；后端 VAD 的 `noteSpeechEnd()`（`:366`）走同一逻辑；并写明 A3 的提前识别与 A8 的合并窗**共用同一个 `endpointPending` 状态机**，不各加定时器；§8 新增断言 A8-9（窗口内新语音撤销端点、`sentenceGen` 不变） |
| 6 | minor | **A1 段落有两条与新写内容重复的 bullet**（"探针判定时跳过集合内的键码"、"否则 skydive 自己的 computer_type…"），与第 4 版新增的注入键登记段重复 | 删除重复项，只保留"登记点包住派发动作"这一条完整叙述 |
| 7 | minor | **Phase B/C 表格不满足 §0 验收项 3**：Phase B 只有"文件 + 回滚开关"，Phase C 干脆没有表格，缺**接缝名**与**测试点** | Phase B 扩为 6 列（顺序/项/主要文件/接缝·新增/回滚开关/测试）；Phase C 新增表格，逐项给出接缝、回滚开关与测试文件（A10–A14 全部用环境变量开关，不新增 Go 配置字段） |
| 8 | minor | **§6.1 的两行指标没跟上本轮改动**："解码成本 ≤0.5"（门已重算）与"硬接管后解除武装的次数"（A1 处置改成软暂停后该行失去对象） | 前者改为 **RTF ≤0.5（前提 `r ≤ 0.0625`）**并新增 **ASR 能力 r / 实际解码周期 p95 ≤400ms / 解码音频倍数**三行；后者改为「硬接管后的处置分布」（软暂停 vs 升级 disarm 各自计数） |
| 9 | minor | **A9 的隐私口径与 §10 矛盾**：A9 写"每条是结构化字段…不含文本"、"本地决策记忆刻意不存文本"，而 §10（第 4 版已更正）写的是**存用户语音原文**（`skydiveBeatRecord.Utterance`，`skydive_memory.go:177`，脱敏 + 截断 80 rune，prompt 里以"操作者说："呈现 `:246-248`） | A9 两处改口径：结构化的是**工具参数与屏幕文本**（不存），**用户语音原文是存的**（脱敏 + 截断）；"不引入上游 75 字摘要"的理由改为"上游那个对象（模型对话轮次）在本地不存在"，与 §10 一致 |
| 10 | minor | **§8 没有本轮新增断言的落点**：第 4 版新增的"第 4 版新增断言"表只覆盖上一轮的问题 | 新增"第 5 版新增断言"表 5 条（A2-6 掩码签名、A3-7 解码间隔 p95 ≤400ms、A6-8 命中时模型调用数 = 0、A8-9 窗口内新语音撤销端点、A1-10 接管后仍 armed 且 `pausedUntil` 被设置）；§8 的 A1 行同步改为"软暂停 + 连续多次才 disarm" |

### 12.4.2 独立审查发现（子任务返回的 13 条，逐条处置）

独立审查子任务**只能读工作树**（无 shell，跑不了 `git show HEAD:`），所以它的行号与本文的 HEAD 口径存在系统性偏差；下表逐条给出核对结论。

| # | 级别 | 问题 | 处置（第 5 版） |
| --- | --- | --- | --- |
| F1 | critical | **A2 的取景一致性**：掩码由**每帧自己的 meta** 决定（`skydiveBuildDiffMask` 用 `meta.CropTitle` 选分支、用该帧的 `OriginX/OriginY/Width/Height` 把圆窗矩形投影到格子上，`skydive_diff.go:216`、`:266-269`），裁剪矩形来自前台窗口；**点击导致前台窗口变化**时，前后两帧的 64×36 网格索引的是**不同的屏幕区域**，逐帧掩码也救不了 | A2 在双掩码之外补一条：**两帧的 `OriginX/OriginY/Width/Height` 不一致即判 `effect_unknown`、不做比较**；圆窗矩形只有一份屏幕坐标快照，落到两个不同 crop 上必须各投影一次；§8 新增断言 A2-11 |
| F2 | critical | **A3 的性能门与相对门互斥**：原推导漏掉了 inflight 节流。含节流的完整模型是 `R(W) = min(W/P, 1/r)`、`RTF(W) = min(r·W/P, 1)`；相对门 `R(2) ≤ R(6)/3` **只在未节流区（`r ≤ 1/24`）成立**，节流区恒失败 | §6.1.1 重写为完整模型，给出三条门各自的前提；A3 验收门表加**能力门**（先测 `r ≤ 1/24`）；相对门改为"仅在能力门通过时成立，否则作废"；§6.1 指标表补 ASR 能力 r / RTF / 解码周期 / 解码倍数四行；§8 新增断言 A3-9。**并据此撤回第 5 版初稿"R ≤0.5 一律不可达"的错误结论** |
| F3 | critical | **A1 硬接管 = 解除武装，与上游 `Paused` 不匹配**：本地 disarm 是终态（会话 + 麦克风停止、`goal`/`taskActive` 一并清零），上游只是暂停 | 已处置：改为**硬接管 → 软暂停**（复用 `skydiveRT.pausedUntil` / `skydivePausedLocked` / `App.SkydivePause`），连续多次才升级 disarm，**不新增前端状态**；§6.1 指标行改为"硬接管后的处置分布" |
| F4 | critical | **A6 的"不变式自动继承"不成立**：`skydiveCommitAction` 在 `beat == nil` 时把 source 置空（`:661-664`）→ `skydiveToolAllowedForSource("")` **全放行**（`:103-104`）；"一拍一动作"（`:669`）与 epoch/预算/退避检查都包在 `beat != nil && beat.bound()` 里（`:45`）——**nil beat 恰好跳过本文声称要继承的不变式** | A6 写明：**本地指令必须构造已绑定的 beat**（epoch + actorGen + source）并在 `skydiveActorMu` 内提交；点名真实接缝（partial：`skydivePartialOnce` `skydive_partial.go:195`；voice：`skydiveRunVoiceBeatImpl` `skydive_wake.go:967`）；§8 新增断言 A6-11 |
| F5 | major | **A8 合并窗在 250ms 的 tick 粒度下不可实现**；且"说话恢复"**不会**撤销端点（`push` 只重置 `silenceSamples`，`:282`；`endpointPending` 只有 `clearSentence` 会清，`:209`）；RMS 与 VAD 端点**无来源标记**，"按来源分列"没有数据来源 | A8 落点改写为 tick 的端点分支（HEAD `:305-309`），写明窗口量化误差（0–250ms）；补"恢复说话必须显式清 `endpointPending`"；补 `endpointSource`（`rms`/`vad`）标记；§8 新增断言 A8-12 / A8-13 |
| F6 | major | **A1 判定位置未钉"锁内/锁外"**：接管处置要**再次取 `skydiveRT.mu`**（`skydiveDisarmCore` `skydive.go:706-707`；`App.SkydivePause` `:816`），而 `sync.Mutex` **不可重入** ⇒ 在 `skydiveCommitLocked` 持锁期间调用会**自死锁**；另：注入锁是全局的（`skydiveInjectEnter`/`Leave`，`skydive_wake.go:680`/`:682`），A2 的抓帧耗时算在它头上 | A1 判定位置钉死为 `skydiveRT.mu.Unlock()` 之后（`:736`）、派发之前（`:737`）；A2 的两次抓帧同理在锁外；抓帧超时收紧到**单帧 ≤150ms**（或把抓帧移出注入锁，属独立 PR）；§8 新增断言 A1-11 / A2-12 |
| F7 | major | **A9 的隐私口径与 §10 自相矛盾**（A9 写"不含文本""刻意不存文本"，§10 写的是存用户语音原文） | 已处置：A9 两处改为"不存**工具参数原文**与**屏幕文本**；存用户语音原文（脱敏 + ≤80 rune，prompt 行里 ≤32 rune）"，与 §10 一致 |
| F8 | major | **§5.2 / §5.3 不满足 §0 验收项 3**（Phase B 缺接缝名与测试点，Phase C 没有表） | 已处置：Phase B 扩为 6 列；Phase C 新增表格（A10–A14 的接缝、回滚开关、测试文件） |
| F9 | minor | 报 `skydive_work_window.go` 的行号是 `:430`/`:441` | **不成立**：那是**工作树 WIP** 的行号——HEAD 仍是 `:385` / `:396`（`git show HEAD:guiapp/skydive_work_window.go` 核对；该文件在工作树已被修改，见 §11 备注 2）。本文维持原引用 |
| F10 | minor | 文档内部行号互不一致（§12.2 的 `:42`/`:55`、A2 的 `:764-770` 与 `:735`/`:736`、A1 的 `:103`） | 已处置：§12.2 改 `:38`/`:51`；A2 改 `:760`/`:762-763`、`:736`/`:737`；A1 改 `:103-104`。其余被点名的引用经逐条复核无误 |
| F11 | minor | **前端行号存在两套互斥基线**（`:513`/`:41`/`:774` 只在工作树成立） | 已处置：**全量按 HEAD 重刷**前端行号；撤下 `SkydiveCaptureStage` / `skydiveWindowBinding`（HEAD 不存在）两处引用；A7 的"路线乙"改为"**HEAD 上不成立**，新方法必须导出到 `App.js`/`App.d.ts`"；§5.0 原则同步更正 |
| F12 | minor | **A3/A8 的前端开关没有钉住下发通道** | 已处置：`SkydivePartialConfig()` 的 map 增加 `early_asr`（bool）与 `merge_ms`（int，0 = 关闭），Go 侧读 `MACLAW_SKYDIVE_EARLY_ASR` / `MACLAW_SKYDIVE_MERGE`；窗口由 `MACLAW_SKYDIVE_PARTIAL_WINDOW` 控制；§5.1 / §5.2 表格写明 |
| F13 | minor | **探针取位语义未规定**（`GetAsyncKeyState` 低位 = 当前按下、高位 = 曾按下）；**A3 的 15% 增长门对短句恒失败**（等价"语音段 > ~1.1s"）；**§8 缺 Go 侧测试文件名** | 已处置：硬接管只用**低位**（当前按住），高位不用；复用条件改为"**绝对 ≤400ms 或 相对 ≤15%，取宽者**"，并写明结构门 2 只对"提前识别已触发且复用成功"的句子成立；§8 的 A3 行补 `guiapp/skydive_asr_test.go`（新建） |

**评审结论（第 4 轮，含独立审查）**：第 4 版的**条目划分、优先级、接缝归属**成立，问题集中在四类——**门本身不自洽**（A3 的 RTF 与相对门）、**落点本身不成立**（A8 的合并窗、A6 的拦截点、A2 的掩码与取景）、**代价映射失衡**（A1 的 disarm）、**前提没被钉住**（A6 的 nil beat、A7 的绑定路线、A3/A8 的开关通道）。第 5 版逐条修正后：A3 的门改为"**先测能力 r，再按未节流/节流分区选门**"；A8 / A6 / A2 的落点改到真实可实现的位置，并补上被漏掉的实现约束（tick 粒度、端点来源标记、取景一致性、注入锁开销）；A1 的接管改为软暂停且判定点移到解锁之后（避免自死锁）；Phase 表补齐 §0 验收项 3 要求的接缝名与测试点；全文前端行号按 HEAD 全量重刷。独立审查的 13 条已**全部处置**，其中 2 条经核对为**不成立或仅在工作树成立**（F9、以及 F11 中依赖 WIP 的那部分），已在 §12.4.2 写明理由。

### 12.5 第五轮计划评审（第 6 版修订依据）

评审对象：第 5 版（2026-12-20）。评审方式：**作者自查 + 逐条回代码核对**（本轮未再委派独立审查子任务；上一轮的 13 条已并入第 5 版）。本轮**换了审查角度**：前四轮查"接缝的时刻与归属"，本轮查"**指标是否真的算得出来**""**上一轮引入的新依赖在 PR 层面落不落地**""**共享全局量到底归谁**"。核对方式仍是 `git show HEAD:<path>`；本轮重点核了三处：`skydive_memory.go` 的诊断相位集合、`computer_use_vision.go`/`tools_computer_use.go` 里 `lastModelImage` 的**写入方**、`skydive.go:167-171` 的 `skydiveWrote` 语义。

**发现与处置（第 6 版）**：

| # | 级别 | 问题 | 处置（第 6 版） |
| --- | --- | --- | --- |
| 1 | critical | **§6.1 的接管率分母会除零**：第 5 版写"分子 = 批内接管条目数，分母 = 批内 `Phase=="commit"` 的条目数"。但**接管会拒绝动作**，被拒的那次决策**不产生 `commit` 条目**；而 HEAD 的诊断相位集合是 `commit`（`skydive_memory.go:206`）、`pause`（`skydive.go:836`）、`model`、`check`、`partial`、`diff`、`escalate`——**接管是 A1 新引入的 `control` 相位**。于是"一批全是接管"时分子 > 0、分母 = 0，**恰恰是"接管过频"这个最该看的场景算不出数**（指标是 `Inf` 或 NaN） | 分母改为**批内决策机会数 = `commit` + `control`**（分子是 `control` 的子集，比值天然 ≤1）；写明"批内 `commit` = 0 时该指标不产出"，空批不产出任何比值型指标；§8 新增断言 M-1 |
| 2 | major | **A5 的参考帧可能根本不是 skydive 拍的**：核实 HEAD——`globalComputerUse.lastModelImage` 由**通用 computer_use 工具层**写（`tools_computer_use.go:1260`、`:1577` 调 `setPendingComputerUseModelImage` → `computer_use_vision.go:50-52` 同时写 `pendingModelImage` 与 `lastModelImage`），**任何**走 computer_use 工具的流程都会替换它；`skydiveWrote`（`skydive.go:167`，判定在 `:1180-1189`）只是**快照/恢复的配对守卫**（"这两个槽里还是我写的那一对吗"），**不是来源标记**。第 5 版的"时间戳一到就取当前图"会拿到**别的流程拍的那张图**——而"开口瞬间的帧"最不该取错 | 加**指纹** `skydiveRT.lastModelImageHash`（对 base64 取 hash，口径同既有 `arg_hash`），**时间戳与指纹只在 skydive 自己发图的那一刻写**（写在 skydive 的模型调用路径，不写在"检测到全局字段变了"的地方）；读参考帧时**指纹不匹配 ⇒ 没有参考帧**，退回单图；仍**不新增第二份 base64**；§8 新增断言 A5-8 |
| 3 | major | **§6.1 有指标没有字段来源**：A7 的字段清单只有 `DecodeCount`/`DecodeMs`/`DecodeAudioSec`，但 §6.1 要求"onset → 首次字幕 p95 / onset → 首次动作"、§6.1.1 要求"字幕滞后 p95"——**没有任何 onset 或字幕时间戳字段**，这两个 p95 算不出来；同理"硬接管后的处置分布"也没有字段：接管条目是 `control` 相位，既有 `pause` 相位条目的 reason 是 `paused`，分不出是不是接管 | A7 补 `OnsetAt` / `FirstCaptionMs`（字幕滞后与端到端延迟的来源）、`Disposition`（`pause`/`disarm`，接管处置分布的来源）、`EndpointSource`（`rms`/`vad`，A8 打标后随前端上报聚合）；§8 新增断言 A7-4 |
| 4 | major | **§7.2 的 PR 切片没有覆盖第 5 版引入的新依赖**：`skydiveToolCall.Local` 被 **PR-3**（A2 的本地豁免）与 **PR-6**（A6）共用，却没有指定由谁引入；PR-1 也没写接管→软暂停与 streak；PR-3 没写取景门与抓帧预算；PR-4 没写能力门与新复用条件；PR-7 没写指纹；PR-8 没写端点来源与 tick 粒度；PR-10 没写新字段。结尾那句"**除 PR-6 明确标注的不变式变更外**，不改任何被测试钉住的既有不变式"与第 5 版的实际变更（A1 新增状态、A2 的本地豁免、A6 的 `Local` 字段）也不符 | PR 切片逐条重写（PR-1..PR-10 各自补齐第 5/6 版引入的内容）；把结尾换成**不变式变更清单**：①`Local` 与两处豁免属 PR-6；②**PR-3 若先于 PR-6 落地**，A2 的本地豁免没有载体，先按"只有模型动作"实现、**PR-6 合流时再补**（写进 PR 描述，避免两个 PR 互相等待）；③PR-1 只新增状态、**不触碰**既有不变式；④A3/A5/A8 只新增字段与状态 |
| 5 | minor | **A4 的 `goal` 会被 A6 的本地指令污染**：A4 规定 `goal` 由"voice/wake **定稿**指令"写入，而 A6 的本地指令同样是 voice 定稿 ⇒ 说一句"向下滚动"就把任务目标写成"向下滚动" | 写明**本地指令不写 `goal`**（一次性动作不是这轮任务的目标），但**置位 `taskActive`**（它确实执行了动作，否则用户在本地指令后问"进度怎么样"会得到"没有任务在跑"的无意义回答）；§8 新增断言 A6-13 |
| 6 | minor | **§7.1 风险登记漏了第 5 版引入的三类风险**：每个成功动作多两次 GDI 抓帧（且在**全局注入锁**内，可能挡住用户输入）、接管软暂停期间用户的语音被丢弃（用户觉得"命令没反应"）、`Local` 字段若被签名算法纳入会让重复守卫**静默失效** | 补三条风险与缓解：抓帧**硬预算**（单帧 ≤150ms、合计 ≤300ms，超预算判 `effect_unknown` 放弃校验）；接管**只**拒绝动作 + 写 `pausedUntil`，**不清 `utterance`/partials**（区别于用户主动暂停）；签名算法**只按 `Tool`+`Args`**（`skydive_wake.go:893`） |
| 7 | minor | **`skydiveActionSig`（`skydive_wake.go:893`）若被改成对整个 `skydiveToolCall` 求哈希**，本地动作与模型动作的签名会不同 ⇒ 重复守卫**静默失效**（不报错、只是拦不住） | 写进 §7.2 的不变式变更清单；§8 新增断言 M-3（两种来源算出**同一个**签名） |

**评审结论（第 5 轮）**：第 5 版的**条目划分、优先级与接缝归属已经稳定**，本轮不再有接缝级缺陷。剩下的问题集中在三块——**指标与字段的闭环**（接管率分母、字幕滞后/端到端延迟的字段来源、接管处置分布的字段来源）、**共享全局量的归属**（`lastModelImage` 不是 skydive 私有的）、**上一轮新依赖在 PR 层面的落地**（`Local` 字段的归属与合流顺序）。第 6 版把这三块补齐后，§0 的 10 条验收项可以逐条核：每条指标都有字段来源、每个 Phase 都有接缝名与测试点、每个接缝都写明锁内锁外与派发前后、每个测试落点真实存在或明确标注"新建"、所有前端开关都经 `SkydivePartialConfig` 下发。本轮仍**只出设计，未改代码、未运行构建与测试**；**本轮未再委派独立审查**，A5 的指纹方案与 A2 的 `effect_unknown` 建议在开工前再请一轮独立复核。本轮仍**只出设计，未改代码、未运行构建与测试**。
