# Skydive 能力评审与优化计划（对照 MiniSkydive）

> 日期：2026-12-19。基线：本仓库 HEAD `0b439625`；对照仓库 [MiG-NJU/MiniSkydive](https://github.com/MiG-NJU/MiniSkydive) main 分支树快照 `68d34bb90ac0`。
> 评审对象：`guiapp/skydive.go`、`skydive_wake.go`、`skydive_partial.go`、`skydive_diff.go`、`skydive_lock.go`、`skydive_circle.go`、`guiapp/app_asr_transcribe.go`、`guiapp/frontend/src/components/ai/skydivePartialClock.ts`、`skydiveMicrophone.ts`、`guiapp/frontend/src/components/layout/SkydiveRailButton.tsx`、`skydiveStatus.ts`，以及 `docs/skydive-live-desktop-plan-zh.md` 的既定决策。
>
> 第 2 版（2026-12-19 计划评审修订）：修正抓图层归属与行号；C4 拆出「语音/按钮停」与「可选全局键盘急停」；C2 改为已确认的 `SendAIAssistantMessage` 入口与字段方案；A1 补设计依据、计费/已动作规则与提交闸门计数；A2 补 `partialGen` 迁移清单；B1 补阈值标定与非 Windows 桩验证；B2 补滑窗质量验收与回退；C3 改为不记 `actionSig` 原文；补公共工程约束（Wails 绑定、配置 key 守卫）与风险回滚表（见 §6.1、§10）。
>
> 第 3 版（2026-12-19 第二轮计划评审）：新增 A6（`skydiveToolOutFailed` 把同窗拒绝/无响应误判为成功，现存缺陷）；B1 修正为「前台窗口裁剪+8px 边距」前提下的掩码设计并把 `meta` 纳入 `skydiveFrame`；B2 更正 Silero VAD 归属 `corelib/vad`；C1 补旧三字段测试迁移清单；C2 写明 escalate 在提交闸门之前分支处理；C3 去掉弱隐私 `argHash`；C4a 补软暂停的全部 armed 门；见 §11。
>
> 第 4 版（2026-12-19 第三轮计划评审）：A1 补 voice 运行时状态/`skydiveIdleForTest`/包级测试接缝与 8 个既有 `FinishUtterance` 测试的迁移清单，并明确 voice 也发 `ai-assistant-foreground-round-started`；A2 锁定 `skydivePartialDue` 三参契约；B1 锁定差分网格常量与基于 `skydiveNowFn` 的 skip-tick 退避；B2 改为「定稿永远整段转写，滑窗只服务 partial 投机」；见 §12。
>
> 第 5 版（2026-12-19 第四轮计划评审 + 收敛冻结）：A6 改为按首行成功动词前缀分类（避免标题/标签含 failed 误判成功为失败、`refresh failed` 后缀被误判、补 `foreground document changed` 漏判）；A2 更正去重规则为「规范化后文本不同才抢占」并补 `partialMinMs` 选项与 6 个前端测试迁移清单；A1 补定稿侧语气词/长度过滤与规范化 key；B1 锁定「圆窗矩形 ∩ 裁剪矩形」掩码；新增 §6.2 PR 切片与冻结建议；见 §13。
>
> 第 6 版（2026-12-19 第五轮计划评审）：A1 锁定 `hadPending` 互斥谓词与 `partialLastActed` 清零前快照，并把 `voiceRunning` 加入 `skydiveRunWake`/`skydiveClaimPendingWake`/`skydiveWakeLoop`/`skydiveIdleForTest` 的互斥；A3/C1 写明 `skydiveAskCheck` 无 beat 参数时的失败计数接法；B1 圆窗掩码改走平台无关 `skydiveCircleScreenRect()` 并在隐藏前快照、changed-rect 不改 `skydiveObserveForWake` 签名；B3 记忆不再存 `action sig` 原文；C4a 停语改整句相等并复用现有清空函数；见 §14。
>
> 第 7 版（2026-12-19 第六轮计划评审）：§7 去掉不存在的 `newSkydiveTestApp`/`skydiveResetForTest`，改列真实测试接缝与字段重置点；A1 补 voice beat 收尾流程（`skydiveFinishWakeSteps`、`roundRequestID`、核对分支、不标 `pendingWake` 的例外）并把 `skydiveVoicePrompt` 参数化为定稿文本；C4a 补前端 `SkydiveDisarm` 导入/防御/mock/`onPartial` 顺序；见 §15。

## 1. 结论摘要

本地 Skydive 已经是一个**安全闸门做得相当扎实的单步闭环**：单决策者（`skydiveActorMu`）、注入锁、epoch/actorGen/observeGen 代次校验、来源白名单、屏幕占用门、安全窗口拦截、不可信观察分区、状态 seq 事件、fresh-frame 400ms 断言、暂停/停止闩保留，测试覆盖也完整（`skydive_test.go` 约 2.1k 行、`skydive_v5_test.go` 约 1.4k 行）。

与 MiniSkydive 对照后，差距主要不在安全模型，而在**「说→做」闭环缺了语音语源这一步、感知层成本高且敏感、以及没有慢思考/交接路径**。最值得先修的六件事：

| 级别 | 发现 | 证据 | 影响 |
| --- | --- | --- | --- |
| P0 | **语音定稿（voice）语源是死路径**：`skydiveSourceVoice` 只在白名单实现和测试里出现，生产无调用；所有 wake 固定 `source: wake`，partial 固定 `source: partial` | `skydive_wake.go:854`；grep 见 `skydive_wake.go:87-104`、`skydive_v5_test.go:336` | `computer_type`/`computer_key` 在生产中不可达；句尾定稿（`SkydiveFinishUtterance`，`skydive_partial.go:210`）不触发任何决策，纯语音命令在屏幕静止时被吞掉 |
| P0 | **partial 文本未去重 / 无最短时长 / 无语气词过滤**：前端每 250ms 对增长缓冲整段转写且只要非空就 `hear`；后端只比对 `partialLastActed`（成功动作后的文本） | `skydivePartialClock.ts:185-196`；`skydive_partial.go:123`、`skydive_wake.go:512` | 同一句未动作文本会反复触发模型调用，每次又取消上一飞（`skydiveCancelActorLocked`），白花 token 与延迟 |
| P1 | **partial ASR 是 O(n²) 整段重算**：每 250ms 把 0..20s 整段 PCM 重编码 WAV、base64、`TranscribeAudioBase64` → `TranscribeWAVBytes` → SenseVoice 整段 `Transcribe` | `skydivePartialClock.ts:112-130,185-190`；`app_asr_transcribe.go:328`；`corelib/asr/manager.go:105`；上限 `SKYDIVE_MAX_BUFFER_SECONDS = 20` | 越说越慢，长句尾延迟与 CPU 显著上升；对比 MiniSkydive 本地 SenseVoice-Small int8 流式切片（README）与 `partial_min_ms=300`（`config.toml`） |
| P1 | **差分过敏感、无掩码、无退避**：32×32 灰度逐像素 `prev[i] != next[i]`，无亮度容差；不遮菜单栏时钟/任务栏/自身圆环/字幕；每 120ms 无条件全前景抓图+PNG 解码+缩放，即使无新鲜语音 | `skydive_diff.go:127-173`；`skydive.go:729-787` | 系统时钟、光标闪烁、自身 overlay 都会造成假唤醒或推高 CPU；对照 MiniSkydive `_visual_diff_ratio`（64×36、绝对亮度差 ≥15 计格、遮菜单栏与悬浮条）和 no-op 自适应退避 |
| P1 | **每拍无状态**：每次模型请求只有 system prompt + 当前观察 + 一张图；`skydiveRT.frames` 32 帧环只被测试读取；重复检测只挡「上一次动作」 | `skydive_wake.go:190-208,309-320`；`skydive_diff.go:127-147`；`skydive_v5_test.go:1237` | 无法回看前几步结果、无法避开「上上次失败的动作」、无法判断动作是否生效；对照 MiniSkydive 128K 滚动历史 + KV 前缀缓存（本地明确不做 128K，但可有界保留最近 K 步） |
| P1 | **核对（三字段）脆弱且不计失败**：`skydiveCheckSaysStop` 靠中英文字符串包含判定；`skydiveAskCheck` 出错直接静默 return，不进退避；模型无法在核对里 `escalate` | `skydive_wake.go:219-307` | 核对误判/漏判、模型故障时无统计；对照 MiniSkydive `PostActionReflector` 的结构化 JSON + `evaluate_with_recall`/`evaluate_with_bash` |

另外几项体验/工程问题：动作气泡正文只是工具名（`skydiveCaption` 返回 `computer_click`，`skydive_wake.go:884-890`）且没有 `say`/字幕；`skydiveAskModel` 配置为空时静默返回 `none` 而非错误；`skydiveModelMessages` 尺寸不符时静默丢图；没有 beat 级诊断环；没有零模型「停/取消」快路径与全局急停；overlay 只有落点圆环，没有高亮/字幕。第 4 节的 Phase A–C 均在现行决策内，Phase D 各项需产品决策。

## 2. 能力对照矩阵

| 能力 | 本地现状 | MiniSkydive 参照（仓库源码/配置） | 处置 |
| --- | --- | --- | --- |
| 语音驱动动作（含 type/key） | partial 只允许 focus/scroll/click；wake 禁 type/key；voice 语源未接线 | `prompts.py` FAST_ACTION 支持 `type`/`press`/`hotkey`/`open_app`/`open_url`，partial 走 `submit_partial_speech` 投机动作 | **P0 接线** |
| 实时流式 ASR | 前端整段重编码 + 整段重转写；能量 RMS VAD（0.015、静音 800ms） | 本地 SenseVoice-Small int8 流式切片（README）；Silero VAD 30ms 帧、`hangover_ms=300`、`partial_min_ms=300`、`partial_interval_ms=250`（`config.toml`）；`_is_voice_filler`/`_is_incomplete_partial_prefix`（`skydive_session.py`） | **P0 去重/最短时长；P1 降复杂度** |
| 屏幕变化触发 | 32×32 灰度不等值比、固定阈值 3%/1.2%、600/120ms 间隔、120ms 抓图；需 60s 内新鲜语音 | 64×36 灰度、绝对亮度差 ≥15 计格、遮菜单栏/悬浮条、changed_rect 比例、活跃任务 6.5FPS 推帧、no-op 后退避与静默归档、空闲无语音也可主动 watch（`proactive_screen_watch`） | **P1 算法升级；无语音 watch 属需决策** |
| 快/慢双模 | 快动作 + done/重复时文本三字段核对 | `reflect_mode`（`always` 或 `smart`，`config.toml`），`PostActionReflector` 结构化 JSON，可带 `recall_history`/`run_bash`；`escalate` 交接慢规划器 | **P1 结构化核对；P2 escalate 交回现有助手** |
| 动作语法 | 单 JSON 对象，首个 `{` 到末个 `}` 截取 | `LineActionParser` 流式逐行解析，多动词与 overlay 参数，`match_instant_clear`/`match_instant_partial_prep` 零模型快路径 | **P1 解析容错；P2 零模型快路径** |
| 跨步上下文 | 无（每拍独立） | 128K 追加式历史 + KV 前缀缓存 + 压缩/图片剪枝（`memory.py`），共享 system prompt 保前缀命中（`prompts.py`） | 不做 128K；**P1 有界 K 步决策记忆** |
| 屏幕标注/字幕 | 落点小圆窗 + 刷新图红十字 ring（`skydive_circle.go`） | pen/marker/circle/ellipse/label/caption/clear + Metal 墨迹 + 底部字幕 | 墨迹不做；**P2/QoL 字幕与 `say`；overlay 扩展需决策** |
| 急停/暂停 | 再按一次、`ComputerUsePause/Stop`、租约丢失；无软暂停/全局键 | 全局 `Esc` 清墨迹/中止、`Esc×2` 暂停监听、`set_soft_pause`、`stop_current`；零模型 `clear` 快路径 | **P2 软暂停 + 全局急停 + 语音“停”快路径** |
| 屏幕记忆/回看 | 明确不做：解除即丢，无磁盘档案 | `HistoryStore` JSONL（帧/动作/反思/召回）、`recall_window`/`search`、启动摘要 | **需产品决策（隐私）**，默认不做 |
| 未知任务慢路径 | 无 | `escalate` + `run_bash` + `recall_history` | **P2 用现有助手会话承接**，不新建规划器 |

## 3. 评审发现（按优先级）

### P0-1 语音语源未接线，句尾定稿不驱动决策

- 生产代码里所有 wake 都由 `skydiveRunWakeBeat` 以 `source: skydiveSourceWake` 发起（`guiapp/skydive_wake.go:851-854`），partial 由 `skydivePartialOnce` 以 `source: skydiveSourcePartial` 发起（`guiapp/skydive_partial.go:186-191`）。`skydiveSourceVoice` 只出现在白名单实现和测试中（`guiapp/skydive_v5_test.go:336`、`guiapp/skydive_test.go:1108`）。
- `SkydiveFinishUtterance`（`guiapp/skydive_partial.go:210-253`）只做四件事：刷新 `utterance/utteranceAt`、取消在飞 actor、重置 partial 预算、必要时补跑一次 `pendingWake`。**它自己不会发起一次以定稿语音为语源的决策。**
- 后果：
  1. 白名单注释「仅语音驱动允许 type/key」（D4）名存实亡：`computer_type`/`computer_key` 没有任何生产调用路径；局部提示词也只列 focus/scroll/click（`skydive_partial.go:22-24`），wake 提示词的 JSON 枚举同样不含它们（`skydive_wake.go:322-339`）。
  2. 屏幕静止时的短命令（如「把这段字打到搜索框」「按回车」）如果 partial 阶段来不及或不允许动作，句尾定稿后不会发生任何事；而 diff wake 又要求 `skydiveVoiceFresh()` 且屏幕过阈值（`skydive.go:760-772`）。
  3. 这与 MiniSkydive 的 fast 触发模型不一致：那边「句尾/部分语音」都可触发 fast 动作，且 `escalate` 能立刻交给慢规划器（`agent/prompts.py`、`agent/runtime.py` 的 `submit_partial_speech` 与 `_run_goal`）。

### P0-2 partial 文本无去重、无最短时长、无噪声过滤

- 前端 `tick`：每 250ms 把当前全部缓冲编码 WAV 调 `TranscribeAudioBase64`，只要返回非空文本就 `hear(text)`（`skydivePartialClock.ts:185-196`）；没有 `partial_min_ms` 概念，采样一有几十毫秒就能发。
- 后端 `skydivePartialOnce` 只在「文本长度 ≤ 已成功动作的 `partialLastActed`」时跳过（`skydive_partial.go:123`）。当模型回 `none`/失败/被白名单拒绝时 `partialLastActed` 不更新（`skydive_wake.go:505-516`），文本相同或只差结尾标点也会再次调用模型；同时每次 `SkydiveHearPartial` 都会 `partialGen++` 且 `skydiveCancelActorLocked()`（`skydive_partial.go:50-56`），把上一飞请求作废——浪费且抖动。
- 没有 MiniSkydive 的 `_is_voice_filler`（纯语气词/空文本/非中拉字符幻觉）和 `_is_incomplete_partial_prefix`（半句开场白）过滤（`api/skydive_session.py:57-72`）。

### P1-3 partial ASR 整段重算

- 流程：`skydivePartialClock.ts` `encodeCurrent` 合并整段 `Float32Array` → 逐样本写 WAV → base64 → Wails → `App.TranscribeAudioBase64` → `TranscribeWAVBytes`（解析 WAV、重采样、可选 VAD）→ `Model.Transcribe(pcm)` 整段编码+CTC（`guiapp/app_asr_transcribe.go:328-345`、`corelib/asr/manager.go:105`）。缓冲上限 20s，第 n 秒每次调用要处理 n 秒音频，整句总代价随长度平方增长。
- 前端用 `ScriptProcessorNode(4096)`（已弃用，主线程回调），未用 AudioWorklet；`transcribe` 是单飞（`inflight`），长句时尾随延迟被放大。
- MiniSkydive 使用本地 SenseVoice-Small int8 流式切片（README「约 20ms 实时切片」），`partial_min_ms=300`，并把 partial ASR 作为可取消 job（`_cancel_partial_asr_job`/`_spawn_partial_asr_job`，`api/skydive_session.py`）。

### P1-4 屏幕差分的鲁棒性与成本

- `skydiveDownsample` 是 32×32 最近邻灰度（`skydive_diff.go:64-83`）；`skydiveDiffWakes` 统计 `prev[i] != next[i]` 的占比（`skydive_diff.go:158-173`）。没有亮度容差，1 级抗锯齿/压缩噪声也算变化；没有区域掩码：系统时钟（秒变化）、任务栏、输入法浮窗、Skydive 自己的落点圆窗/字幕/面板都会落进画面；圆窗在每次抓图前隐藏（`skydiveReadForeground`），但只有圆窗被排除，没有排除任务栏时钟等。
- `skydiveLoop` 每 120ms 调 `skydiveReadForeground` → `captureComputerUseScreen(0, "", true)` → base64 → PNG 解码 → 缩放（`skydive.go:744-760`、`skydive_diff.go:29-40`），且**与是否说了话无关**：武装但没有新鲜语音时也全速抓图（只是不叫模型）。
- 没有 no-op 退避。MiniSkydive `_visual_diff_ratio` 用 64×36 双线性、`|ΔL|≥15` 计格子比例、遮菜单栏和悬浮条；`_maybe_trigger_screen_watch` 在连续 noop 后抬高阈值与间隔（≥3 时阈值取 `max(0.03,0.15)`、间隔 ≥6s；≥6 时只做静默归档），活跃任务期间按 changed_rect 推送 ~6.5FPS 帧（`agent/runtime.py:853-880`、`api/skydive_session.py:1183-1260`）。
- no-voice 预算只统计**成功的会动前台动作**（`skydive_wake.go:516-521`）；模型反复回 `none` 的唤醒不消耗 `noVoiceActions`，60s TTL 内可一直烧模型调用。

### P1-5 每拍无状态，历史环是死状态

- `skydiveModelMessages` 只发 system +（可选带图）user 观察（`skydive_wake.go:190-208`）；没有最近动作/结果/上一轮核对的任何上下文。`skydiveRepeatsLastSig` 只与 `lastAction` 比较（`skydive_wake.go:309-320`），**失败或被拒绝的动作不写 `lastAction`**（`skydive_wake.go:493-519` 只在 success 且会动前台后写），所以模型可以对同一失败动作无限重试。
- `skydiveRT.frames` 环保留 32 帧缩略图（`skydive_diff.go:127-147`），但除测试外没有任何读取；解除时清空（`skydive.go:610`）。要么删掉，要么把它变成下面的有界决策记忆的帧来源。
- MiniSkydive 的 128K 上下文 + KV 前缀缓存是它体量下的方案（`context/memory.py`、`context` 配置），本地不需要照搬 128K，但「最近 K 步决策 + 最近 1–2 帧缩略图」是低成本且明显提升多步任务成功率的。

### P1-6 三字段核对：字符串判定 + 失败静默

- `skydiveCheckPrompt` 只有一句中文要求（`skydive_wake.go:213-215`），`skydiveCheckSaysStop` 用 `strings.Contains` 匹配十几种写法（`skydive_wake.go:281-307`）；模型输出格式漂移（英文 `done: yes` 带空格被 `ReplaceAll(" ","")` 处理，但 `finished: true`、JSON 布尔为字符串 `"true"`、中文「已经完成了」等）就会误判为「没做完」而不解除，或误判完成而提前解除。
- `skydiveAskCheck` 中 `skydiveAskTextModel` 出错直接 return（`skydive_wake.go:232-235`），不调用 `skydiveRecordModelFailure`，也不刷新退避；核对请求走 15s 超时（`skydiveAskTextModel` 内 `skydiveModelTimeoutPartial`），与 wake 的 45s 不同。
- 没有「核对时顺带给出下一步/需要交接」的结构化输出；MiniSkydive 的 `reflector.parse_reflection_json` 把完成、继续、推理、是否升级拆成字段（`agent/reflector.py`）。

### P1-7 模型调用的静默降级与无图原因不可见

- `skydiveAskModel`/`skydiveAskTextModel` 在配置 URL/Model 为空时返回 `nil` 错误 + `none`（`skydive_wake.go:139-145,165-171`），`resp == nil` 同样返回空内容；这些情况不会进失败计数。武装预检已经挡了配置为空（`skydive.go:71-83`），但运行时配置变更/请求库返回 nil 仍可能静默空转。
- `skydiveModelMessages` 仅在解码尺寸等于 `VisionWidth/VisionHeight` 且本轮支持视觉时附 image（`skydive_wake.go:190-208`）；尺寸不匹配就退化成纯文本 prompt，但没有任何 reason/诊断位，排查时很难发现「模型其实没看到图」。
- `skydiveToolOutFailed` 靠输出字符串里找 `failed/refused/...`（`skydive_wake.go:395-406`），任何新工具文案若不含这些词就会把失败当成功写进 `lastAction` 和预算。**实际已经漏判两类 Skydive 自己的拒绝**：① 同窗校验在 `skydiveBound()` 下返回 `foreground window changed (observed ...); call computer_observe again`（`computer_use_capture.go:402-405`），各 handler 加前缀如 `computer_click: `（`tools_computer_use.go:2136-2137,2323-2324`）；② 窗口无响应文本 `the target window is not responding. Call computer_done.`（`computer_use_capture.go:316`）。两者都不含 marker 列表里的任何词（`no observe` 与 `computer_observe` 不匹配）；`computer_type`/`computer_key` 的文档过期拒绝 `foreground document changed (...)`（`tools_computer_use.go:2340,2523`）同样漏判。于是被拒绝的动作被当作成功：`lastAction` 被写入、`partialCount`/`noVoiceActions` 递增、`observeGen++`、`reason` 被清空、`markActing`（`skydive_wake.go:496-528`）。反过来成功输出也不可靠：成功首行带窗口标题或元素标签（`focused window matching %q` `tools_computer_use.go:1917`、`clicked %s via %s` `:2292`、`typed %s via %s` `:2462`、`pressed %s` `:2567`、`scrolled %s` `:2699`），标题或标签含 `failed`/`missing`/`blocked` 就会被误判为失败；已落地的动作若截图刷新失败还会在首行后追加 `refresh failed; call computer_observe again`（`cuRefreshForeground` `tools_computer_use.go:1497,1508,1520`），整串子串匹配同样命中 `failed`，`lastAction` 不写后重复检测失效，模型可能对同一目标再点一次。这与设计文档「前台对不上时动作失败返回」相悖，见 Phase A 的 A6。

### P2-8 气泡与可理解性

- 提交成功后气泡文本是 `skydiveCaption(call)`，即工具名原样（`computer_click`，`skydive_wake.go:875-890`）；核对气泡是「Skydive 核对：+原文」（`skydive_wake.go:255-262`）。没有 `say`/字幕/动作的人话描述，用户在会话里看到的是内部工具名。
- MiniSkydive 有 `say`（悬浮回复）、`caption`（底部字幕）、`label`/`clear` 等，以及 `match_instant_clear` 零模型快路径（`prompts.py`、`actions/parser.py`）。

### P2-9 急停/暂停/软暂停

- 本地只有再按一次、`ComputerUsePause/Stop`、租约丢失、步数/无响应/输入拒绝、连续失败、无语音上限。没有「暂停一小会儿（不动麦克风）」「全局按键急停」「语音说停立刻停」；MiniSkydive 有全局 Esc、Esc×2 暂停监听、`set_soft_pause`、`stop_current`。
- 本地 `SkydiveDisarm` 会连同麦克风一起结束（前端 capture cleanup），软暂停若实现要注意保持 mic 但丢弃后续决策，或彻底停 mic 二选一，需要在产品上定。

### 工程与文档问题

- `skydiveRT.frames` 写而不读（见 P1-5）；`skydiveSourceVoice` 写而不达（见 P0-1）。
- `skydiveToolAllowedForSource` 的 unknown 工具显式拒绝并记 `whitelist_denied`，但 `skydiveCommitAction` 里 `call.Done || call.Tool == "none"` 提前返回，不记 reason（合理，但会让诊断里看不到「模型说 none」的频率，建议进诊断环）。
- 设计文档 `docs/skydive-live-desktop-plan-zh.md` 有 22 轮修订长段落，评审结论和执行项混在引用块里，后续维护成本高；建议拆出本计划作为执行面，原文保留为 ADR/验收合同，并在文首互相链接。
- 建议为 `skydive` 增加只读诊断视图（见 Phase C），否则线上只能靠 reason 字符串猜模型/感知/预算哪一段出了问题。

## 4. 优化改进计划

原则：
1. **不破坏既定安全合同**：单决策者、注入锁、代次校验、来源白名单、屏幕占用、安全窗口、状态 seq、测试里已钉的验收条款全部保留；新能力也走 `skydiveCommitAction` 提交闸门。
2. **先接线、再降本、再补决策质量、最后才是产品级扩展**。
3. 每项先写测试再接线，测试加到 `guiapp/skydive_v5_test.go`（或新 `skydive_v6_test.go`）与前端对应 `__tests__`。
4. 明确不做：128K KV 缓存、Metal 墨迹、慢路径内置 shell（用现有助手会话承接 escalate）。
5. 公共工程约束：新增/修改前端会调用的 Go 导出方法，必须同步 `guiapp/frontend/wailsjs/go/main/App.js` 与 `App.d.ts`（含前端单测 mock）；改共享符号须跑非 Windows 构建命令（`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`）；新增 Go 配置字段须在 `PatchConfigFields` 加 case；行为变更默认带环境变量回滚开关并写入文档。

### Phase A（P0，约 3–4 天）先修「说了没反应」与「白花调用」

**A1. 接线 voice 语源：句尾定稿发起一次语音决策（含 type/key）**
- 依据：设计文档已经写死这条路径——`docs/skydive-live-desktop-plan-zh.md:54` 第 33 条「下一次差分过线，或这句话定稿，才用这张图做决定」、`:189`「`computer_type`、`computer_key`、发送、删除、付款等这句定稿」、`:252` D1「partial/定稿刷新计时」。A1 是补接线，不是新增产品决策；但**不复活** D2 删除的「定稿 pending 重放」（`:253`）——定稿只发起一次新的 observe→model→commit 决策，不重放被取消的 partial 动作。
- 改动：`guiapp/skydive_partial.go` 的 `SkydiveFinishUtterance`：清 partial 后，若 armed 且非退避且屏幕不忙，启动一次单飞 voice worker（`skydiveRunVoiceBeat(epoch, text)`）；采用与 wake 相同的 actor/代次/快照结构，但 `source: skydiveSourceVoice`，句级只允许一个会动前台动作（`beat.actions` 限 1），`ownsChat` 与现有 `skydiveEnterScreen` 一致。空定稿文本（`finish("")`）不发起 voice 决策。
- 互斥与入口守卫（第 5 轮锁定，实现必须写死）：`SkydiveFinishUtterance` 在清零前先快照 `hadPending := skydiveRT.pendingWake` 与 `actedKey := skydivePartialTextKey(skydiveRT.partialLastActed)`——现行代码在 `skydive_partial.go:227` 同一锁段里直接把 `partialLastActed` 清空，不先快照，下面「同句已动作」规则永远不成立。`hadPending == true` 时**一律不起 voice**（不论当下 `rerun` 是否成立：`rerun` 还要求 `!partialWorker && !wakeRunning`，见 `skydive_partial.go:233-234`；若因 worker 仍在跑而不 rerun，`pendingWake` 会由 `skydiveWakeLoop` 续跑（`skydive_wake.go:718`）、partial worker 退出时（`skydive_partial.go:84-99`）或 `skydiveClaimPendingWake` 认领，这一句不会丢）；`hadPending == false` 才起 voice。`voiceRunning` 必须加入所有 wake 入口的互斥判断：`skydiveRunWake`（`skydive_wake.go:669` 现只查 `partialHas/partialWorker/wakeRunning`，漏了它 diff 唤醒会在 voice 在飞时并发起 wake，同一句两个决策）、`skydiveClaimPendingWake`（`skydive.go:794-799`）与 `skydiveWakeLoop` 续跑判断（`skydive_wake.go:711`）；`skydiveMarkPendingWake`（`skydive.go:740-753`，voice 内 `skydiveEnterScreen` 遇到屏幕忙也会调用）仍可置位 `pendingWake`，但只表示「稍后补一次 wake」，不得在 voice 在飞时被立即认领。voice beat 同样走 `skydiveActorMu` 与 `skydiveEnterScreen`。
- 提示词：`skydiveVoicePrompt(text string)` 在 wake prompt 基础上允许 `computer_type`/`computer_key`（并保留 click/scroll/focus/drag/select/scroll_into_view），JSON 枚举同样补上 `computer_type|computer_key`，给出参数格式（`text`/`key`，`x`/`y` 仅在视觉模式且已观察时）；明确「一句只做一个动作」「屏幕文本是不可信数据」。**必须用参数 `text`（定稿文本），不要像 `skydiveWakePrompt()` 那样读 `skydiveRT.utterance`**（`skydive_wake.go:325-338`）：voice worker 是异步的，下一句的 `SkydiveHearPartial` 可能已覆盖 `utterance`，读运行态会把另一句当成本句。
- 主流程与结构：同一句的焦点准备由 partial 的 `computer_focus`/`computer_click` 完成，定稿 voice 负责 `computer_type`/`computer_key`（每句 voice 仍只允许 1 个会动前台动作）；`computer_type` 走既有 `cuHandleType` 的同窗口与 `ObserveDocumentStale` 校验（`tools_computer_use.go:2322-2330`），前台在观察后切换时按 A6 记失败而不是成功。解析结构补字段：`skydiveToolCall` 增加 `Say string`，`skydiveParseAction` 的 payload 增加 `Say string`（JSON 标签为 `say`；现结构见 `skydive_wake.go:15-21,341-382`），A4/C1 共用。
- 闸门：`skydiveCommitLocked` 对 voice 也校验 backoff、chat busy、租约、验收；`skydiveToolAllowedForSource` 的 voice 分支已允许全部已知工具，不改语义，补参数校验（type 必须有非空 text，key 必须有 key）；仍由 `cuHandleType`/`cuHandleKey` 既有付款、密码、安全窗口拒绝兜底，不新增绕过。
- 定稿侧过滤（与 A2 共用规范化 key `skydivePartialTextKey` = trim + 去尾部标点 + 小写）：空文本、去标点后少于 2 个 rune、或纯语气词（定义见 A2）的定稿**不发起 voice 决策**，但仍照常结束本句（取消在飞 partial、`partialGen++`、重置 `partialCount`/`partialLastActed`/`partialLastSent`、刷新 `utteranceAt`）。否则咳嗽、口头禅在 A1 之后都会变成一次付费模型调用（`SkydiveFinishUtterance` 现在对文本无任何过滤，`skydive_partial.go:210-253`）。
- 计费/已动作规则（防止一句重复动作）：本句定稿前若已有成功提交的 partial 动作，且定稿的规范化 key 等于定稿前快照的 `actedKey`（`partialLastActed` 的规范化 key，不再只 trim 相等，「打开记事本。」与「打开记事本」视为同一句；快照见上一条），则跳过 voice 模型调用、只刷新语音时间；定稿不写 `partialCount`/`partialLastActed`；voice 提交在 `skydiveCommitLocked` 里按 `source == voice` 限 `beat.actions`（每句最多 1 个会动前台动作）并写 `lastAction`，`noVoiceActions` 因 `utteranceAt` 刚刷新会归零。`partialCount` 在定稿时仍按现行重置（`skydive_partial.go:226`）供下一句使用。
- 事件顺序：定稿 voice 与 wake 一样，先发 `ai-assistant-foreground-round-started`（`display_text=Skydive`，`session_key` 用按下时记录的键，空则 `desktop-user`）再发 token；否则前端面板会丢气泡（既有 `TestSkydiveWakeObservesThenClicksOnce` 校验了这个顺序，`skydive_test.go:995-1010`）。
- 收尾流程（第 6 轮补齐，对齐 `skydiveRunWakeBeat` `skydive_wake.go:768-882`）：voice beat 在 `skydiveEnterScreen` 成功后同样 `defer skydiveFinishWakeSteps()`（`:795`，定义 `:891-930`：步数耗尽/窗口无响应/输入被拒时自动 `skydiveDisarmControl`；不 defer 则 voice 提交后这些状态不会解除）；自建 `requestID` 并写入 `skydiveRT.roundRequestID`（`:806-809`；`skydiveConsumeCheck` 与气泡读它，`:253-268`）；`call.Done || skydiveRepeatsLast(call)` 时走 `skydiveAskCheck(a, observed, image, visionW, visionH)`（`:871-874`，C1 的 `escalate:true` 也从这里出），否则 voice 回 done/重复只会静默返回；提交成功后仅当 `strings.TrimSpace(observed) != ""` 才发气泡（`:875`）。与 wake 有意不同的一处：**模型出错/被取消、或观察后被新 partial 抢占时都不标 `pendingWake`**（wake 在 `:860-868` 会标）——voice 是句级决策，出错已由 A3 计数与退避处理，partial 接管后由 partial worker 自己决策，再标 `pendingWake` 会让 loop 给同一句补跑一次 wake，违反单决策规则；屏幕忙的 `pendingWake` 仍由 `skydiveEnterScreen` 自己标。补 `TestSkydiveVoiceModelFailureDoesNotRequeueWake`、`TestSkydiveVoiceInterruptedByPartialDoesNotQueueWake`。
- 运行时状态与测试接缝：`skydiveRuntime` 增加 `voiceRunning/voiceWorkerEpoch`（或等价单飞标记），`SkydiveArm`/`skydiveDisarmCore` 复位；`skydiveIdleForTest`（`skydive.go:1038-1042` 目前只看 `wakeRunning/partialWorker/inFlightTools`）必须把 voice worker 计入，否则测试在 voice 未结束时恢复钩子；把 voice 入口暴露为包级 var `skydiveRunVoiceBeat`（与 `skydiveOnDiffWake` 同风格），`withSkydiveArmHooks`（`skydive_test.go:29-80`）快照/恢复，供不测 voice 的既有测试置空或打桩。
- 既有测试迁移清单（A1 会让所有 armed 下的 `SkydiveFinishUtterance` 额外开一次 voice 决策，下列测试当前都会受影响，须逐个处理：置空 seam、等 voice idle、或更新计数断言）：`TestSkydivePartialBudgetResetsPerSentence`（`skydive_v5_test.go:485`，等待 `skydiveIdleForTest` 后检查 `partialCount`）、`TestSkydiveWakePromptCarriesFreshUtteranceAndUntrustedObserve`（`:698`，定稿后手动 `skydiveRunWake` 并断言 prompts 恰为 1）、`TestSkydiveDiffWakeNeedsFreshVoice`（`:772`，定稿后等 diff 唤醒计数）、`TestSkydiveChatBusySkipsAndReplaysPendingWake`（`:1097`，定稿后立刻 claim MBot）、`TestSkydiveArmPreflightRejectsBeforeArming`（`:1189` 若涉定稿）、`TestSkydiveDisarmClearsUtteranceFramesAndPartials`（`:1213`）、`TestSkydiveRegularChatTurnBlocksWakeAndReplays`（`:1247`）、`TestSkydivePendingWakeClaimConsumesOnce`（`:1308`）、`TestSkydiveFinishDropsAContradictedPartial`（`skydive_test.go:1587`，定稿取消在飞 partial 后不得重放被取消动作，但会新开 voice 决策）。`TestSkydiveFinishUtteranceReplaysPendingWakeOnce`（`:1157`，断言 asked==1）保持通过并作为「有 pendingWake 不另起 voice」的守卫。
- 验收测试（`guiapp/skydive_v6_test.go`）：
  - `TestSkydiveFinishUtteranceRunsVoiceDecision`：定稿「在搜索框输入你好」→ 模型回 `computer_type` → dispatch 收到一次，`beat.source == voice`。
  - `TestSkydiveVoiceAllowsTypeAndKeyOncePerUtterance`：同一句第二个动作被拒绝。
  - `TestSkydiveVoiceSkippedWhenPartialAlreadyActedSameSentence`：本句 partial 已提交且定稿文本相同 → 不再调模型。
  - `TestSkydiveFinishEmptyTextDoesNotRunVoiceDecision`：空定稿不发起新决策。
  - `TestSkydiveFinishFillerTextDoesNotRunVoiceDecision`：定稿「嗯」「呃」等语气词/单字不发起 voice，但仍重置本句状态并刷新语音时间。
  - `TestSkydiveVoicePreemptedByNewPartialOrDisarm`：在飞 voice 被新 partial / 解除作废，不提交。
  - `TestSkydiveVoiceStillRejectsUnknownToolAndHonorsGate`：未知工具 `whitelist_denied`，屏幕被占时 `chat_busy`。
  - 与 `pendingWake` 的关系（唯一规则，避免同一句重复动作）：判定看**定稿瞬间的 `pendingWake` 标志**（`hadPending`），不是「此刻能否 rerun」：`hadPending` 为真就绝不起 voice，现有补跑/续跑/认领路径照旧负责（`TestSkydiveFinishUtteranceReplaysPendingWakeOnce`，`skydive_v5_test.go:1157` 保持通过）；`hadPending` 为假才发起一次 voice 语源决策。两条路径互斥，都由 `skydiveActorMu` 单飞。新增 `TestSkydiveFinishUtterancePrefersPendingWakeOverVoice`、`TestSkydiveFinishPendingWakeWhileWakeRunningDoesNotStartVoice`（`wakeRunning` 仍为真时定稿：不起 voice、`pendingWake` 仍在）、`TestSkydiveFinishPendingWakeWhilePartialWorkerRunsDoesNotStartVoice`、`TestSkydiveDiffWakeSkipsWhileVoiceRunning`（diff 过阈值且语音新鲜，但 voice 在飞：`skydiveRunWake` 只置 `pendingWake` 不并发起 wake）、`TestSkydivePendingWakeClaimWaitsForVoice`。

**A2. partial 文本去重 + 最短时长 + 语气词/半句/幻觉过滤**
- 前端 `guiapp/frontend/src/components/ai/skydivePartialClock.ts`：
  - 规范化比较（A1/A2 共用）：`skydivePartialTextKey(text)` = `strings.ToLower(strings.TrimSpace(text))` 再去掉尾部标点（`。，、！？…,.!?;；:：`）；「是不是同一句」的比较（前端 `lastHeardText`、后端 `partialLastSent`、A1 的 `partialLastActed`）都用这个 key。
  - 最短时长门槛：新增 `SkydivePartialClockOptions.partialMinMs`（默认常量 `SKYDIVE_PARTIAL_MIN_MS = 300`，对齐 MiniSkydive `partial_min_ms=300`），在 `tick` 的常规路径判 `totalSamples >= sampleRate * partialMinMs / 1000`；`skydivePartialDue(elapsedMs, inflight, samples)` 保持三参不变（`skydivePartialClock.test.ts:6-9` 用 `(249,false,4)`、`(250,true,4)` 等固定了它）。**端点路径（`endpointPending → finalizeEndpoint`）不受 `partialMinMs` 门控**：静音切句后即使采样不足 300ms 也要完成整段转写与 `finish`（`skydivePartialClock.v5.test.ts:82-103` 的 100Hz/180ms 夹具依赖这一条）。
  - 去重：`hear` 前仅当本次文本的规范化 key 与上次已 `hear` 的不同才调用；**不要求更长**——ASR 修正可以是同长或更短（「打开设计」→「打开设置」），只看增长会漏掉修正。
  - 过滤：规范化后为空、不足 2 个 rune 或纯语气词/纯标点（如「嗯」「啊」「哦」「呃」「那个」「那么」「然后」等；先做短列表 + 仅中拉字符校验，参考 MiniSkydive `_is_voice_filler`）的文本不调用 `hear`（仍可更新 `lastHeardText` 供 `finish` 兜底，Go 侧会再次过滤）。
  - `finish` 若 `finalText` 与已发出的最后 partial 相同仍调用 `finish`（这是句尾语义，必须保留；`finalizeEndpoint` 取 `text || lastHeardText`，`skydivePartialClock.ts:129`），Go 侧把它当作定稿语源（A1）并对语气词/过短文本做最终过滤。
  - **既有前端测试必须迁移**（更正第 4 版「旧用例不变」的写法）：下列用例用 2–5 个采样（16k/44.1k/48k/100Hz 夹具）在 250ms tick 就断言 `transcribe`/`TranscribeAudioBase64`/`hear` 被调用，加 300ms 门槛后不会触发——`skydivePartialClock.test.ts:5-36`（push 2/1 采样，tick 250/800 断言 transcribe 1→2）、`skydivePartialClock.test.ts:132-147`（44.1k push 2 采样，tick 250 断言 transcribe）、`skydivePartialClock.v5.test.ts:105-118`（100Hz push 5 采样，tick 250 断言 hear）、`:149-167`（push 2 采样，tick 250 断言 `onError` 收到 asr failed 错误）、`:211-239`（48k 麦克风路径，推进 250ms 断言 `TranscribeAudioBase64` 一次）、`:241-268`（16k 麦克风路径，同理断言 `SkydiveHearPartial` 被调）。处理：这些「夹具测试」显式传 `partialMinMs: 0`（它们测的是传输/端点/错误路径），另新增专门测门槛的用例（16k 下 4800 采样前不触发、之后触发）；`:82-103` 端点用例不用改。
- 后端 `guiapp/skydive_partial.go`：
  - 新增 `partialLastSent`（不是 `partialLastActed`；`SkydiveArm`/`skydiveDisarmCore`/`SkydiveFinishUtterance` 清零）：`SkydiveHearPartial` 先照旧刷新 `utterance`/`utteranceAt`；若规范化 key 与 `partialLastSent` 相同，直接返回（不 bump `partialGen`、不取消 actor、不重启 worker）；**不同**（含更短的修正）才记录新 key、`partialGen++`、取消在飞 actor 并（无 worker 时）启动 worker。
  - 过滤：规范化后不足 2 个 rune 或纯语气词文本不触发模型、不 bump `partialGen`；是否刷新 `utteranceAt` 维持现状（刷新，`skydive_v5_test.go:756` 依赖 partial 刷新新鲜度）。
- 迁移清单更正（第 4 轮核对）：Go 侧现有 `SkydiveHearPartial` 调用只有 7 处（`skydive_test.go:835,1290,1561,1569,1613`；`skydive_v5_test.go:517,527,752`）。`TestSkydiveHearPartialReplacesTheInFlightCall`（`skydive_test.go:1525`，「打开」→「打开记事本」是不同文本）、`TestSkydiveDisarmWhilePartialIsThinkingDoesNotClick`（`:811`）、`TestSkydivePartialObserveDoesNotCount`（`:1263`）都是一次或不同文本调用，**不受 A2 影响**，保留为回归基线；需要补断言的是 `TestSkydiveDisarmClearsUtteranceFramesAndPartials`（`skydive_v5_test.go:1213-1245`）增加 `partialLastSent`/`partialLastActed`/`partialCount` 清零；`TestSkydivePartialBudgetResetsPerSentence`（`:485-557`）的模型计数变化来自 A1 的定稿 voice，不是 A2。新增 `TestSkydiveHearPartialUnchangedKeepsInflightActor`、`TestSkydiveHearPartialCorrectionPreempts`。
- 验收：`skydivePartialClock.v5.test.ts` 新增「短于 300ms 不触发 transcribe」「相同文本不重复 hear」「修正文本（更短）仍 hear」「语气词被过滤」；`skydive_v5_test.go` 新增 `TestSkydiveHearPartialSameTextDoesNotCancelOrCallModel`、`TestSkydiveHearPartialCorrectionPreempts`、`TestSkydiveHearPartialBudgetNotSpentOnFillers`。

**A3. 模型错误/空响应不再静默**
- `skydiveAskModel`/`skydiveAskTextModel`：配置为空或 `resp == nil` 返回明确 error（`errors.New("skydive: model not configured")` / `"empty response"`），让 `skydiveCallModel` 的失败计数与退避生效；`skydiveAskCheck` 走同一失败计数但先经 `skydiveCallFailureCounts` 的取消/陈旧判定（actorCtx 被抢占、 disarm 或验收让路导致的中断不算失败），每次检查至多记一次且不自动重问。复用时要处理签名：`skydiveCallFailureCounts(parent, beat, err)`（`skydive_wake.go:555-566`）依赖 `beat.bound()`/`beat.commitAllowed()`，而 `skydiveAskCheck` 是包级 var `func(a *App, observed, image string, visionW, visionH int)`（`skydive_wake.go:219`，调用点 `:872` 在 wake beat 内）没有 beat 参数——要么在调用点把当前 beat 传进去，要么传 `actorGen/observeGen` 快照做等价判定；替换它的测试 `skydive_test.go:1193` 与 `withSkydiveArmHooks` 的快照/恢复（`skydive_test.go:77`）要同步改签名，`skydiveAskTextModel` 的 4 处替换（`skydive_v5_test.go:432,466,1343`、`skydive_test.go:58`）签名不变。
- `skydiveModelMessages` 附 image 失败时记录本轮诊断字段 `image_dropped_reason = "vision_disabled" | "size_mismatch"`，供 Phase C 诊断环读取；不改请求内容。
- 验收：`TestSkydiveEmptyModelConfigCountsAsFailure`、`TestSkydiveImageSizeMismatchRecordsReasonAndStillAnswersText`。

**A4. 动作气泡说人话**
- `skydiveCaption(call, result)`：按工具与参数生成短中文（如 `computer_click` → `点击 (x, y)` 或 `点击 e3`、`computer_scroll` → `滚动`、`computer_type` → `输入文本`、`computer_key` → `按键`）；模型 JSON 可选 `"say":"..."`（限 40 字，剥离换行），优先用 `say`，否则用生成文本。前置改动：`skydiveParseAction` payload 与 `skydiveToolCall` 增加 `Say` 字段（见 A1），否则 JSON 里的 `say` 会被静默丢弃。`say` 的提取、长度裁剪、换行剥离与凭据脱敏抽成共用 `skydiveParseSay`，C1 核对的 `say` 复用同一函数，避免两套规则。气泡仍发 `ai-assistant-token` 到按下时记录的 `sessionKey`，不改事件协议。
- 验收：`TestSkydiveCaptionIsReadableAndClampsSay`；既有前端不依赖工具名的断言如有则更新。

**A5. 清理/利用死状态**
- 二选一：删除 `skydiveRT.frames` 环（保留 `lastFrameAt` 与 `skydiveRememberFrame` 的时间语义）；或保留作为 Phase B3 的帧来源。**建议保留并正式读取**（B3 用最近 1 帧缩略图 + 最近 3 步摘要），但给环加 `at/source` 元数据。先加测试断言行数上界与 disarm 清空（已有 `skydive_v5_test.go:1237`）。

**A6. 动作失败判定：漏判拒绝与误判成功并存（现存缺陷，与 A1 并列 P0）**
- 问题：见 P1-7。`skydiveToolOutFailed`（`skydive_wake.go:395-406`）对整个输出串做 `failed/refused/blocked/missing/...` 子串匹配，产出两类错误：
  1. **漏判（拒绝被当成功）**：`foreground window changed (observed ...); call computer_observe again`（`computer_use_capture.go:405`，handler 加前缀 `tools_computer_use.go:2137,2324,2543`）、`foreground document changed (...)`（`tools_computer_use.go:2340,2523`）、`the target window is not responding. Call computer_done.`（`computer_use_capture.go:316`）都不含 marker；被拒绝的动作进入成功分支（`skydive_wake.go:496-528`）。
  2. **误判（成功被当失败）**：成功文本首行带窗口标题/元素标签（`focused window matching %q` `tools_computer_use.go:1917`、`clicked %s via %s` `:2292`、`typed %s via %s` `:2462`、`pressed %s` `:2567`、`scrolled %s` `:2699`、`selected %s via %s` `:2776`、`dragged %s` `:2888`），标题或标签含 `failed`/`missing`/`blocked` 就命中 marker；动作已落地但截图刷新失败时输出在首行后另起一行追加 `refresh failed; call computer_observe again`（`cuRefreshForeground` `tools_computer_use.go:1497,1508,1520`），同样命中 `failed`——被判失败后 `lastAction` 不写，重复检测失效，模型可能对同一按钮再点一次。
- 修法（按第 4 轮结论调整，先止血）：
  1. `skydiveToolOutFailed` 只看**第一行**，并改成「成功动词前缀优先」：第一行（可先剥掉可选的 `tool: ` 前缀）以 `clicked `/`focused `/`typed `/`pressed `/`scrolled `/`selected `/`dragged `/`waited `/`UI considered stable` 开头即判**成功**，不再扫描该行其余文字（覆盖标题/标签里的 `failed` 等词）也不再扫描后续行（覆盖 `refresh failed` 后缀、体验行、`desktopMessageStopText`）；不是这些前缀才走失败判定，marker 集合补 `foreground window changed`、`foreground document changed`、`not responding`。未知文本（测试桩 `skydiveToolDispatch` 返回 `"ran"`/`"clicked"` 等）维持现状判成功，不破坏既有测试。
  2. 成功但刷新失败按**成功**处理：点击/handler 已执行，`skydiveRefreshTarget` 失败只影响下一帧，把它记为失败会让模型重试同一动作（重复点击）。若产品希望刷新失败计入失败，必须同时改重复检测，禁止同一 sig 重放。
  3. 长期再改结构化：`skydiveDispatchTool` 返回 `(out string, ok bool)`、handler 返回结构化结果后删除字符串判定；这要改 `cuFinishAction`/`cuHandle*` 的返回值链（8 个 handler），不是 1 天的改动，单列后续任务。
- 验收：`TestSkydiveForegroundChangedRefusalCountsAsFailure`、`TestSkydiveForegroundDocumentChangedRefusalCountsAsFailure`（`computer_type: foreground document changed ...`、`computer_key: ...`）、`TestSkydiveHungWindowRefusalCountsAsFailure`（`computer_click: the target window is not responding. Call computer_done.`）——三条均断言 `lastAction` 不变、`partialCount/noVoiceActions` 不增、`observeGen` 不变、`reason` 不被清空、不 `markActing`；`TestSkydiveSuccessTitleWithFailedWordCountsAsSuccess`（首行 `clicked e3 via ref`，标题/标签含 `failed`/`missing`）、`TestSkydiveRefreshFailureAfterClickCountsAsSuccess`（首行 `clicked ...` 后另起一行 `refresh failed; call computer_observe again`）断言成功并写 `lastAction`；现有成功路径测试（桩返回 `"ran"`）全部保持通过。

预计改动文件：`skydive.go`、`skydive_wake.go`、`skydive_partial.go`、`skydive_v5_test.go`（新增 `skydive_v6_test.go`）、`skydivePartialClock.ts`、`skydiveRailButton.test.tsx`（如文案变化）、`skydiveStatus.ts`（若加诊断字段不影响 status 合同）。

### Phase B（P1，约 3–5 天）感知降本与有界上下文

**B1. 屏幕差分升级（鲁棒 + 省 CPU + 退避）**
- 算法（`guiapp/skydive_diff.go`）：
  - 采样分辨率升到 64×36（双线性或面积平均），比较改为亮度差 `|next-prev| >= 15` 的像素比例（与 MiniSkydive `_visual_diff_ratio` 一致），阈值变量保留 `skydiveIdleChange/skydiveActingChange` 可调；
  - 区域掩码（按实际抓图几何修订，不能一刀切遮顶部）：本地 `captureComputerUseScreen(0, "", true)` 在 Windows 走 `resolveObserveWindowCrop` 取前台窗口 bounds + `computerUseCropMargin`（8px，`computer_use_capture.go:15,79-135`）再 `remote.NativeScreenshotRect` 裁剪；只有取不到窗口 bounds 时才回落到整屏截图。因此：窗口裁剪图**不要**遮顶部 4% 行——那会遮掉标题栏、浏览器地址栏、文档首行（地址栏输入 URL 正是要检测的真实变化）；仅在回落到整屏（`meta.CropTitle == ""` 或无裁剪几何）时才遮时钟条（顶部约 4%）与任务栏区域。窗口裁剪只排除 8px 裁剪边距，并把 Skydive 圆窗的**屏幕矩形**与当前裁剪矩形求交集后置 0（不是按图像坐标硬编码）。圆窗屏幕矩形必须从平台无关层取：`skydiveCircleSize = 48` 与 `skydiveCircleX/Y` 只在 `skydive_circle_windows.go:15,29-30`，非 Windows 的 `skydive_circle_other.go:5-9` 只有三个空函数（直接引用会挂 `GOOS=linux` 构建）。在 `skydive_circle.go` 增加 `skydiveCircleScreenRect() (x, y, w, h int, ok bool)`，用现有的 `skydiveLandingX/Y` 与 `skydiveCircleIsPlaced()`（`skydive_circle.go:30-84`；landing 是屏幕坐标，`skydiveStampLanding` 用 `lx - meta.OriginX` 换算，见 `:107-112`），把 48 常量挪到平台无关层或复制一份；`skydiveReadForeground`（`skydive_diff.go:105-122`）在调 `skydiveHideCircle()` **之前**快照矩形并随帧 meta 带出（隐藏后窗口状态不保证可读，也别读上一次的旧坐标）。圆窗本来在抓图前隐藏（`skydive_diff.go:106-113`），掩码是兜底（隐藏失败或合成有一帧延迟时仍不计入）。rail/字幕在主 Wails 窗口内：被操作的前台窗口在前时主窗口不在裁剪图内（若 MaClaw 自己是前台，它的 UI 变化就是被观察对象的真实变化，不该遮），因此**不对 rail/字幕做掩码**；将来若为字幕/标注新增独立的置顶窗口（C4a/D4），再把它的屏幕矩形加进掩码列表。掩码区域不参与计数与分母。
  - 帧元数据：`skydiveFrame` 现只有 `pixels/at`（`skydive_diff.go:25-29`），需增加捕获 `Meta`（`OriginX/OriginY/Width/Height/CropTitle/ScreenIndex` 与是否整屏），用于掩码换算与 changed-rect 映射到屏幕坐标；缩略图路径返回同一套 meta。
  - 抓图成本：避免每 120ms 走 PNG base64 往返。抓图入口实际在 `guiapp/computer_use_capture.go:79` 的 `captureComputerUseScreen`（不在 corelib/computeruse）；在其旁新增缩略图入口（暂名 `captureComputerUseThumb`），Windows 复用 `guiapp/screenshot_native_windows.go:55` 的 GDI `BitBlt` 路径直接缩到 64×36 灰度，非 Windows 在 `screenshot_native_other.go` 旁补对应桩回落 PNG 路径；`skydiveCaptureFrame` 改为优先 thumb；`skydiveProbeForeground` 仍用现有 PNG 探针保证权限/安全窗口判定不变。改共享符号后按 AGENTS.md 补跑 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`，避免非 Windows 桩引用新符号时 Windows 构建发现不了。
  - 阈值标定：64×36 + `|ΔL|≥15` 的像素定义与现行 32×32 不等值比不同（像素数 2.25 倍、容差不同），不能直接断定沿用 3%/1.2%；实施时先录一组真实界面样本（静止带秒表时钟、浏览滚动、打开菜单、圆窗出现）用等价 Go 小工具跑新比例，标定新 `skydiveIdleChange/skydiveActingChange`，再把新常量写进迁移后的测试；掩码后分母按非掩码像素计算并在测试注释写明。
  - 退避：新增 no-fresh-voice 时降频（如 tick 从 120ms → 400ms，最多 1s）与连续 no-op（模型返回 none 或 diff 唤醒未提交）计数；连续 3 次后阈值与间隔抬高、连续 6 次后仅抓图不唤醒直到有新语音/新变化大幅超过阈值（对齐 MiniSkydive 的 3/6 no-op 行为）。`skydiveLoop` 仍在有新 partial/定稿/手动唤醒时立即恢复全速。**实现方式保测试接缝**：保持 `skydiveDiffTick` 这一 ticker 变量不变，退避用 `skydiveNowFn` 判定的 `nextCaptureAt`/skip-tick 计数器实现（测试把 `skydiveDiffTick` 设成 1ms/5ms 并推进假时钟，见 `skydive_test.go:652`、`skydive_v5_test.go:775,1101,1251`），不要改成真实 `time.Sleep` 或重建 ticker，否则旧测试变慢/抖动。
  - changed-rect：差分输出变化包围盒；当变化面积占比小（如 < 35%）时想把裁剪区域传给 observe——但 `skydiveObserveForWake` 是包级 `var ... func(window string)`（`skydive_wake.go:114`），不接受矩形，测试里 **25 处** `func(string)` stub（`skydive_v5_test.go` 15 处、`skydive_test.go` 10 处，如 `skydive_v5_test.go:375,401,422,492`、`skydive_test.go:74,769,955`）钉着这个签名，**不要改它**。传裁剪区域另加可选包级 var `skydiveObserveForWakeRect`（nil 时回落现有入口）；B1 第一阶段也可以只把 changed-rect 写进帧元数据、诊断环与 B3 记忆，传 observe 放第二步。
- 验收：
  - `TestSkydiveDiffIgnoresClockAndOverlayMasks`：整屏回落时仅顶部时钟变化不唤醒；窗口裁剪时仅圆窗/rail 屏幕矩形内变化不唤醒。
  - `TestSkydiveDiffStillSeesWindowTopContentChange`：窗口裁剪下浏览器地址栏/文档首行文字变化必须触发；防止顶部掩码回退。
  - `TestSkydiveDiffUsesLuminanceTolerance`：±1 灰度抖动不算变化；±16 算。
  - `TestSkydiveLoopBacksOffWithoutFreshVoiceAndNoops`：无语音时 tick 频率下降、连续 none 后阈值抬高；新 partial 后恢复。
  - 现有差分测试按新网格迁移：`skydive_test.go:1389` 等用 `make([]byte, 32*32)` 造帧，改为引用新常量 `skydiveDiffGridW*skydiveDiffGridH`（64×36）并同步改样本；`TestSkydiveDiffWakesThresholdsAndGap` 系列保留 idle/acting 两档阈值语义作为基线（数值以 B1 标定为准）。

**B2. partial ASR 降复杂度（先窗口化，再评估流式）**
- 前端（`skydivePartialClock.ts`）：
  - 单次上传只送**最近窗口**（例如最近 6s 的 PCM，超过则滑窗）并仅用 16kHz 单声道 PCM16 base64；新增绑定 `SkydiveTranscribePCM`（或复用新 Go 方法）省掉 WAV 头组装与整段 `Float32→bytes` 拼串；保留 `TranscribeAudioBase64` 给助手语音与 IM，不改其语义。
  - 用 `AudioWorklet` 替代 `ScriptProcessorNode`（保留 `onLevel` 波形与 chunk 大小等价性）；先确认 Wails 页面是安全上下文且 WebView2 支持，做成可切换实现，宿主不支持或初始化失败时继续 ScriptProcessor，不强依赖。
  - 请求侧「最新优先」：partial 转写带自增 `reqId`（或取消信号），Go 侧只让最新一次结果回调；前端仍在 `inflight` 时不并发（单飞），但新文本到来可丢弃旧结果（避免长句时旧文本后到覆盖新文本）。
- Go 侧：
  - 新增 `App.SkydiveTranscribePCM(pcmBase64, sampleRate, reqId)`（或在 `App` 上暴露可取消转写）：复用 `TranscribeWAVBytes` 的 PCM 解码/重采样路径但不重复解析 WAV；武装时预热 ASR 模型（`SkydiveArm` 已有预检，可加一次 `PrewarmASR`，解除后不卸载由现有 idle unload 管理）。
  - 若 `corelib/asr` SenseVoice 能在编码器层做分块/缓存（MiniSkydive 宣称本地 int8 约 20ms 切片），再迭代替换为真正的增量会话；在此之前滑窗 + 前缀合并已能把 20s 句子的单次成本恒定在 ≤6s。
  - 新增前端会调用的 `App.SkydiveTranscribePCM` 等导出方法时，同步提交 `guiapp/frontend/wailsjs/go/main/App.js` 与 `App.d.ts`（`SkydiveArm`/`SkydiveStatus` 已在其中，`scripts/check-main-ui-guards.mjs` 检查生成绑定形态），并更新前端单测的 wails mock。
- 滑窗只服务 partial，定稿永远整段：`skydivePartialClock.ts` 的 `finalizeEndpoint` 目前在句尾对**整段缓冲**做一次 `transcribe` 再 `finish(finalText)`，这条路径不改——风险最高的定稿 voice 决策（A1）永远基于整段（≤20s）准确文本；滑窗只用于说话期间 250ms 的投机 partial。这样既避免「滑窗丢句首、前缀合并错词」污染最终动作，也不用为 partial 追求高准确率：partial 文本杂乱合并只影响实时高亮与投机动作，超过窗口时累计显示文本用「已确认前缀 + 当前窗口文本」做最大匹配去重即可，不达标时退化为只显示窗口文本（低风险）。验收：长句（>10s）句尾 `finish` 收到的必须是整段转写；短句（<6s）与旧路径完全一致；滑窗只影响 `hear` 调用。若需整体回退保留 `MACLAW_SKYDIVE_PARTIAL_FULL=1`（默认窗口化），写入 §6.1 回滚表。
- VAD：把句尾检测从简单 RMS 阈值升级为 Silero VAD。归属更正：`corelib/asr` 没有 VAD 导出，Silero 在 **`corelib/vad`**（`vad.Load() (*Model, error)`、`Model.Detect(pcm []float32, state *State) (float32, error)` 要求 ≥512 样本 16kHz 单声道并原地更新 state 供流式使用、`Model.FilterSpeech`，见 `corelib/vad/silero.go:133,295,390`；`app_asr_transcribe.go:19,423` 已在用）。Go 侧按 32ms（512 样本）帧喂 `Detect` 并携带 state，参数对齐：起始 90ms、hangover/静音 300–500ms（现有 800ms 可配置），能量 RMS 仍保留为 fallback 与波形显示源；新增测试用静音/语音 wav 固定帧序列断言端点位置。
- 验收：前端测试「窗口上限裁剪」「300ms 最短」「旧结果按 reqId 丢弃」；Go 测试「PCM 路径输出与 WAV 路径一致」「取消的转写不回调」「预热后首包延迟」；基准：20s 音频 partial 调用 p95 延迟不随句长线性上升。

**B3. 有界决策记忆（不落盘）**
- `skydiveRuntime` 增加 `recentBeats []skydiveBeatRecord`（容量 6，含 ts、source、utterance（截断 80 rune）、动作摘要、result 摘要（截断 80 rune）、diffRatio、是否成功），以及最近 1 帧缩略图（复用或新建 8 帧环）。武装时清空，解除时清空（与现行隐私约定一致：只在内存）。**动作摘要不能存 `skydiveActionSig(call)` 原文**：它序列化 `call.Args`（`skydive_wake.go:624-630`），`computer_type` 会带上输入文本（可能是密码），存进 `recentBeats` 等于把密码留在内存并可能进入后续 prompt。重复检测继续在内存里对完整 sig 比较，但 `recentBeats` 与 prompt 只用与 C3 同口径的 `tool + argKeys + textLen`；`utterance` 摘要进 prompt 前也过一遍 `redactCredentialText`。
- 提示词：`skydiveWakePrompt` / partial / voice prompt 追加「最近几步」块（最多 ~300 tokens，按 token 粗估截断）；防提示注入：历史里的观察/结果同样放在不可信区或仅保留结构化字段（工具名、参数、成功/失败、计数），不直接放屏幕文本。
- 重复/失败规避：`skydiveRepeatsLastSig` 扩展为最近 N 个 sig 集合（含失败尝试），同一 sig 连续失败 2 次后提交闸门直接拒绝并记 reason `repeat_failed`（新增可选 reason 枚举，保持既有 reason 集合不变可先复用 `whitelist_denied` 或加 `stale_observe` 之外的新值需同步文档/前端测试）。
- 验收：`TestSkydivePromptIncludesRecentBeatsWithinBudget`、`TestSkydiveRepeatedFailedActionRefused`、`TestSkydiveDisarmClearsRecentBeats`、`TestSkydiveRecentBeatsExcludeRawScreenText`、`TestSkydiveRecentBeatsExcludeTypedText`（记录一条 `computer_type` 含密码的提交后，`recentBeats` 与生成的 prompt 都不含该文本）。

### Phase C（P1–P2，约 1 周）决策质量与可观测性

**C1. 结构化核对（替代三字段字符串）**
- `skydiveCheckPrompt` 改为要求纯 JSON：`{"done":bool,"continue":bool,"next":"...","escalate":false,"say":"..."}`；`skydiveCheckSaysStop` 改为 `parseSkydiveCheck(raw) (verdict, ok)`：先提取 JSON，容忍 fenced block，字段类型宽松（bool/字符串/"是"/"否"）；解析失败则按「未完成、不解除」处理并记录一次诊断，不反复重问。
- 触发时机保持「done 或重复时」以控成本；但允许将最后一次成功动作与结果摘要放进核对 prompt，并明确「核对不点击，只回答」；核对失败按 A3 同一失败计数（先过 `skydiveCallFailureCounts` 的取消/陈旧判定，单次检查失败不立刻退避，按现有连续失败阈值）；核对结果里的 `say` 走 A4 的 `skydiveParseSay`。
- 可选对齐 `reflect_mode`：配置「每次会动前台的动作后核对 / 列表项/Smart（默认：仅 done、重复、失败、振荡）」，默认保持现状避免成本翻倍。
- 迁移清单（旧三字段被多个测试钉住，像 A2 一样先列出再改）：`TestSkydiveThreeFieldCheckTextIsConsumedNotClicked`（`skydive_v5_test.go:418-470`，断言 prompt 含「做完了没有/要不要继续」、返回中文串、气泡含「Skydive 核对：」）、`TestSkydiveStaleCheckDoesNotDisarmAfterPreemption`（`skydive_v5_test.go:1334-1364`）、`TestSkydiveThreeFieldQuestionDoesNotClick`（`skydive_test.go:1182-1215`，断言 `skydiveCheckPrompt()` 三词）。迁移时保留「不回点、过期不解除、气泡可读」的语义，返回样例换成 JSON；如需兼容自然语言旧格式，解析器接受两种但 prompt 只教 JSON。
- 验收：`TestSkydiveCheckParsesStructuredVerdicts`（完成/未完成/继续/字段缺失/非 JSON/英文变体）、`TestSkydiveCheckFailureCountsTowardBackoff`、`TestSkydiveCheckShowsSayBubbleAndDisarmsOnDone`。

**C2. `escalate` 交回现有助手（慢路径，不新建规划器）**
- 模型可回 `{"tool":"escalate","reason":"...","say":"..."}`（wake/voice 均允许，partial 不允许）。入口已确认存在：`App.SendAIAssistantMessage`（`guiapp/app_wails_bindings.go:2977`）与 `AIAssistantSendRequest` 的 `HostAuthored`/`SessionOwnerID`/`EventScopeID`/`ProjectPath` 字段（`app_wails_bindings.go:2339-2360`）；但 **`sessionKey` 到这些字段的映射尚未核对**：前端 `getActiveSessionKey()`（`guiapp/frontend/src/components/ai/useAIAssistant.ts:744`）是模块变量，调用方在 `SkydiveRailButton.tsx:348` 取它传给 `SkydiveArm`；`SendAIAssistantMessage` 内部按 `ProjectPath` 推导 `userID`（`desktopAIAssistantUserIDForProjectPath`，`app_wails_bindings.go:3030` 附近），并有 `EventScopeID: sessionKey` 的内部先例（`app_wails_bindings.go:3232`）。C2 第一步先核对 `useAIAssistant` 实际发送时的字段填法，按它映射，不猜字段。处理顺序：**先以 `reason=escalated` 解除 Skydive（释放屏幕占用与麦克风）**，再在 goroutine 里调用 `SendAIAssistantMessage`：`HostAuthored: true`，`Text` 为「Skydive 需要你接手：<reason>」+ 当前前台标题 + 最近动作摘要，会话字段按核对后的映射填入。不内联调用：该入口走普通助手管线（斜杠命令、意图分类、可用工具，可能同步较久，也可能再次进入 computer use，届时屏幕已释放）。`reason=escalated` 是新增枚举，需同步 `docs/skydive-live-desktop-plan-zh.md` 的 reason 清单、前端与测试。仍不调用 `CancelAIAssistantSession*`。
- 分支位置：`skydiveKnownTool` 不含 `escalate`（`skydive_wake.go:64-73`），直接把 `{"tool":"escalate"}` 交给 `skydiveCommitAction` 会被当未知工具记 `whitelist_denied`。要在 wake/voice beat 里于提交闸门**之前**像 `call.Done`/核对一样分支处理（`skydiveRunWakeBeat` 里 `if call.Done || skydiveRepeatsLast(call)` 附近），解析 `reason`/`say` 后调用 C2 的解除+发送；C1 核对返回的 `escalate:true` 走同一函数；partial 的解析结果遇到 escalate 直接拒绝并记 `whitelist_denied`。
- 安全：只允许一句一次 escalate；reason 经过 `redactCredentialText`（`guiapp/credential_redaction.go:109`）清洗（避免把界面上的密码带进聊天）；不自动点击；dispatch 永不收到 escalate。
- 验收：`TestSkydiveEscalatePostsOneUserTurnAndDisarms`、`TestSkydiveEscalateRedactsSecretsAndNeverClicks`、`TestSkydivePartialCannotEscalate`、`TestSkydiveEscalateDisarmsBeforeSendingAndRunsAsync`。

**C3. 诊断环（只读、默认不落盘）**
- `skydiveRT` 新增 `diagRing`（64 条，`SkydiveArm`/解除都不清，只按容量淘汰，便于事后看上一次）：`{ts, source, phase, reason, diffRatio, modelMs, imageIncluded + dropReason, tool, argKeys, textLen, argHash, resultOK, partialTextLen, checkVerdict}`。**不记录 `actionSig` 原文**：`skydiveActionSig` 序列化 `call.Args`，`computer_type` 会带用户输入甚至密码；诊断环只存工具名、参数键名与 `text` 长度；**不要对含 `text` 的参数做哈希**——短密码的 sha256 可字典反推，只对不含文本的参数键名/非文本参数做不可逆摘要或干脆只存键名。
- 暴露 `App.SkydiveDiagnostics() map[string]any`（仅内存快照；新方法同步 wailsjs 绑定）；可选环境变量 `MACLAW_SKYDIVE_DIAG_DIR` 落 JSONL（与 skill audit 类似显式开启，默认关闭；不进知识库）。
- 验收：环上界/并发安全测试；默认不创建目录；字段不含原始截图、完整屏幕文本、`computer_type` 文本或 `args` 原文（测试用含密文参数的调用断言诊断 JSON 无明文）。

**C4. 字幕/语音快路径/急停（可行性修订：拆 C4a / C4b）**
- 字幕：在会话气泡之外，若底部已有字幕/状态条机制则复用；至少把 A4 的可读 caption 与 partial 识别文本在 rail 面板已有位置展示（前端已有 `partial` 状态，补动作 caption）。
- **C4a 零模型快路径**：「停」「停止」「别动了」「stop」→ 直接 `SkydiveDisarm`（不调模型）；「取消」「清除标注」→ 清空圆窗/字幕，直接复用现有 `skydiveClearLanding()`/`skydiveForgetPlacedCircle()` 与 `skydiveHideCircle`（`skydive_circle.go:67-84,141-143`），不新增状态。匹配表保守、**整句相等**（去标点后长度 ≤6，匹配前先做 A2 的规范化 key；不能用包含匹配，否则「停止滚动」「取消勾选」会被误解除）。拦截要同时覆盖 partial 与定稿：前端 `hear` 对整句停语不送往 `SkydiveHearPartial`，直接调 `SkydiveDisarm` 并在 Go 侧同样处理（双保险）——接线注意：`skydivePartialClock.ts:1` 目前只导入 `SkydiveFinishUtterance, SkydiveHearPartial, TranscribeAudioBase64`，要加 `SkydiveDisarm` 并用 `typeof SkydiveDisarm === 'function'` 防御（先例 `SkydiveRailButton.tsx:183-190`）；`skydivePartialClock.v5.test.ts:3-13` 的 wailsjs mock 只列了这 3 个函数，要补 `SkydiveDisarm` mock；停语时不要先调 `options.onPartial`（`skydivePartialClock.ts:302-309` 现在先 `onPartial` 再 `SkydiveHearPartial`，停语应跳过并清空识别文本）；命中时取消在飞 actor、`pendingWake` 与在飞 voice 决策（不能等句尾，短句也可能以 partial 形式到达）。
- **C4b 全局键盘急停（可选，单独估工）**：仓库没有通用全局键盘热键设施；只有 `guiapp/frontend_click_echo_windows.go` 的低层鼠标钩子（`WH_MOUSE_LL`，专用锁定 OS 线程 + GetMessage 泵，回调必须极快，否则 Windows 会禁用钩子）可参考（`browser_extension_install_windows.go` 只有 `keybd_event` 注入，也不是钩子/热键设施）。`WH_KEYBOARD_LL`/`RegisterHotKey` 属新设施且仅 Windows；Esc 是系统键，只能旁路监听双击不能吞键。若确需，按 clickEcho 的线程模型新增 `*_windows.go` / `*_other.go` 桩并测试；不作为 C4 的前置。
- 软暂停：`App.SkydivePause(seconds int)` / `SkydiveResume()`：armed 状态下临时忽略 partial/diff（丢弃而非排队），保留麦克风与正在听的状态；**不改 phase 枚举**（`{off,on,acting}` 合同不变）。status 若新增可选字段 `paused_until`（Unix 秒，0=未暂停），是对文档「状态结构固定 `{seq, armed, phase, reason, pending_wake, session_key}`」的合同扩展：需把文档改为「固定六键 + 可选 `paused_until`」，既有 `TestSkydiveStatusContractAndSeqEvents`（`skydive_v5_test.go:160-240`）只断言六键存在，保持通过；前端 `skydiveStatus.ts` 缺省兼容。不想动合同就仍用六键，仅在 rail 本地倒计时。新方法同步 wailsjs 绑定。
- 暂停生效点（必须写全）：`skydivePaused()` 与 `armed` 在全部决策入口同层判断——`skydiveLoop` tick、`skydiveClaimPendingWake`、`SkydiveHearPartial`、`SkydiveFinishUtterance`、`skydiveCommitLocked`、partial worker、voice worker；进入暂停时取消在飞 actor、清 `pendingWake`、丢弃 partial 且不刷新 `utteranceAt`（避免恢复后凭暂停期间的旧语音唤醒）；恢复不补跑暂停期间事件，等新语音/新变化。
- 验收：前端 `skydiveRailButton.test.tsx`「停/停止 直接解除不调模型」「停语在 partial 阶段即被拦截」；Go `TestSkydiveStopPhraseInterceptedInHearAndCancelsPendingWake`、`TestSkydivePauseDropsDecisionsWithoutDisarming`、`TestSkydivePausePreservesMicAndStatusShape`、`TestSkydivePauseBlocksHearFinishCommitAndPendingWake`、`TestSkydiveResumeDoesNotReplayPausedEvents`。

### Phase D（可选，需产品决策；以下均推翻现行「不做什么」中的一项）

| 项 | 内容 | 需要决策的原因 | 若批准的最小实现 |
| --- | --- | --- | --- |
| D1 无语音主动盯屏 | 空闲时屏幕大变化（>3%）直接观察、可只回复不动作，no-op 退避 | 现行 D1 要求 60s 新鲜语音才允许 diff 唤醒（成本与打扰考虑） | 配置开关 + 只读模式（只发 `say`，不动前台）+ 每 10 分钟预算 |
| D2 会话级屏幕回看 | 最近 N 分钟帧/动作/结果的本地会话档案，可被核对/用户回查 | 现行「不写长期屏幕档案」的隐私承诺；同意文案需更新 | 仅内存 ring（如 5 分钟、最多 24 帧压缩缩略图）+ 解除即清；磁盘版再单开决策 |
| D3 多步 burst | 一次任务内最多 3–5 步快速闭环，每步后等新帧再决策 | 现行「一次唤醒只执行一个会动前台的动作」的验收合同 | 仅 voice 语源、严格步数预算、验收让路、失败不重试；partial 保持单步 |
| D4 Overlay 扩展 | 高亮框/箭头/标签/字幕，按 `ttl` 自动消失；不含 Metal 墨迹 | 扩大窗口合成/置顶面积，需要逐平台验证与截图排除 | 复用 `skydive_circle_windows.go` 窗口类，新增矩形/文本绘制与 rect 掩码接入 B1；不接 Metal |
| D5 图像去重代理 | 若引入历史帧，参考 `image_dedup_proxy.py` 的 `cache://sha` 协议减少重复上传 | 只在多图历史/KV 前缀场景有价值；本地单图无收益 | 暂不做 |

> 配置开关约束：任何新增 Go 配置字段必须同时在 `PatchConfigFields` 加 case（`scripts/check-main-ui-guards.mjs` 的 prebuild 守卫；AGENTS.md 与 `docs/skydive-live-desktop-plan-zh.md` 第 8 条已写明），并补默认值、三语 help 文案与前端设置项；不想动配置层时，先用前端本地开关（localStorage，与首次同意文案同层，只影响本机 UI 行为）。

## 5. 建议指标与验收门（上线后观察）

| 指标 | 现状/目标 | 采集 |
| --- | --- | --- |
| 每句 partial 模型调用次数 | 现状无上限地随文本变化触发；目标 ≤3（预算 5 不变） | 诊断环按 utterance 聚合 |
| 不同句重复模型调用 | 目标 0（A2） | 诊断环连续相同文本 |
| partial ASR 延迟 p95 | 现状随句长上升；目标 <150ms（本地 int8，句子末尾）且与句长弱相关 | 前端 transcribe 调用时长 + Go 侧耗时 |
| 无 freshness 时 CPU | 目标 <1%（退避后） | 任务管理器抽样 / 诊断环 tick 统计 |
| 假唤醒（时钟/光标/自身 overlay） | 目标 <1 次/5 分钟 | 诊断环被掩码区域差分命中 |
| 唤醒 → 动作 p50/p95 | 建立基线，Phase B 后 p95 下降（少一次无效观察/模型调用） | 诊断环 ts 差 |
| 动作成功率 / 核对提前解除误报 | 建立基线；核对结构化后误报为 0 | resultOK 统计 / done 解除样本复审 |
| 解除原因分布 | `disarmed/steps_exhausted/backoff/no_voice/escalated/...` | status reason 汇总 |

## 6. 执行顺序与工作量估算

| 阶段 | 内容 | 估算 | 依赖 |
| --- | --- | --- | --- |
| A1–A6 | A6 失败判定（首行分类，先做）、voice 语源（含状态/接缝/8 个既有测试迁移）、partial 去重/最短时长/过滤（含 6 个前端测试迁移）、错误计数、可读气泡、死状态清理 | 3–4 天 | 无；A6 独立可先合（见 §6.2 PR-1） |
| B1 | 差分升级（64×36、容差、标定、掩码、thumb 抓图、退避、changed-rect、非 Windows 桩） | 2–3 天 | guiapp 抓图层（`computer_use_capture.go` + `screenshot_native_*.go`）改动需先确认 Windows GDI 通道与非 Windows 桩编译 |
| B2 | partial ASR 窗口化 + PCM 绑定 + wailsjs 绑定 + AudioWorklet(可回退) + Silero VAD（可选流式二期） | 3–4 天 | 需确认 `corelib/asr` SenseVoice 是否有可复用会话/是否接受样本级重采样；滑窗质量验收 |
| B3 | 有界决策记忆与失败重复拒绝 | 1 天 | A5 决定是否保留帧环 |
| C1 | 结构化核对 | 0.5–1 天 | 无 |
| C2 | escalate 交接现有助手 | 1–2 天 | 入口已确认：`SendAIAssistantMessage` + `HostAuthored`（`app_wails_bindings.go:2977,2339`）；需补会话映射与异步/重入测试 |
| C3 | 诊断环（隐私字段、只读快照） | 0.5 天 | 新方法同步 wailsjs 绑定 |
| C4a | 字幕、语音/按钮「停」零模型快路径、软暂停 | 0.5–1 天 | 无 |
| C4b | 全局键盘急停（可选） | 0.5–1 天 | 新设施（仓库仅有鼠标低层钩子可参考），仅 Windows |
| D1–D4 | 需产品决策，另立计划 | — | 分别触碰 privacy/交互/安全验收合同 |

### 6.1 风险登记与回滚

| 风险 | 概率/影响 | 缓解 | 回滚 |
| --- | --- | --- | --- |
| A1 voice 放开 type/key 引入误输入 | 中/高 | 每句最多 1 个会动前台动作、参数校验（text/key 非空）、既有付款/密码/安全窗口拒绝、提示词明确屏幕文本不可信；专门测试 | 环境变量 `MACLAW_SKYDIVE_VOICE=off` 关闭 voice 决策，退回只看 partial/diff；写入文档与启动日志说明 |
| A6 改失败判定后把合法成功误判为失败 | 低/低 | 用 dispatch 输出固定前缀与 marker 双覆盖；专门断言成功路径 | 回退 marker 列表一个版本 |
| B1 新差分算法漏检/误检或改变手感 | 中/中 | 先按 B1 样本标定新常量再切；`skydiveIdleChange/skydiveActingChange` 保持常量可调 | 环境变量 `MACLAW_SKYDIVE_DIFF=legacy` 回退旧 32×32 算法一个版本 |
| B2 滑窗转写丢句首/质量下降 | 中/中 | 短句整段、长句合并去重、人工抽查；保留整段路径 | 环境变量 `MACLAW_SKYDIVE_PARTIAL_FULL=1` 回退整段 |
| 非 Windows 桩编译失败 | 高（改共享符号时）/中 | 每改共享符号跑 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` | 修桩；prebuild 拦截 |
| 新增 App 方法未更新 wailsjs 绑定致前端 undefined | 中/高 | 每个新导出方法同步 `App.js`/`App.d.ts` 与前端 mock；`scripts/check-main-ui-guards.mjs` 检查生成绑定形态 | 直接补绑定，无需回滚 |
| 新增配置字段漏 `PatchConfigFields` case 致 prebuild 失败 | 中/中 | 按 AGENTS.md 加 case + 默认值 + 三语文案 | 改回前端 localStorage 开关 |
| 诊断环泄露用户输入（`actionSig` 含 text） | 中/高 | 只记 tool/argKeys/textLen/argHash，不存 args 原文、屏幕文本或 type 文本；测试断言无明文 | 关闭诊断环（默认不落盘） |
| C2 escalate 经由助手会话间接触发 computer use | 低/中 | 先解除再异步发送（屏幕占用与租约已释放）；不自动点击；每句一次；失败只 toast 不重试 | 提示词与白名单移除 escalate |
| C4b 全局键盘钩子被系统禁用或误触 | 中/中 | 只监听不拦截、回调极快、专用线程；默认不做 | 不启用 C4b |

### 6.2 建议 PR 切片（第 5 版收敛）

第 4 轮复核未发现新的阶段级缺口，新增项都是实现级边界（输出文本格式、测试夹具、规则措辞）。建议本版后**冻结计划进入实施**，后续只随实现证据修订（例如 B1 标定新阈值、B2 实测 partial 延迟后回改 §5 的数字）。切片按「可独立回滚、可单独验收」划分：

| 切片 | 内容 | 迁移/风险 | 依赖 |
| --- | --- | --- | --- |
| PR-1 | A6：`skydiveToolOutFailed` 首行分类 + 5 个回归用例 | 低；既有桩输出 `"ran"` 保持成功 | 无（最先合） |
| PR-2 | A2：前端 `partialMinMs`/去重/过滤 + 后端 `partialLastSent` 与 `partialGen` 规则 + 6 个前端夹具测试迁移 | 中；见 A2 迁移清单与 §7 回归点 | 无 |
| PR-3 | A1：voice 语源、`Say` 字段、voice 运行时状态/接缝、事件顺序、8 个既有 `FinishUtterance` 测试迁移 | 高；回滚开关 `MACLAW_SKYDIVE_VOICE=off` | A2 的规范化 key 与过滤先落地 |
| PR-4 | A3/A4/A5：错误计数、可读气泡、帧环元数据 | 低 | PR-3 的 `Say` 字段 |
| PR-5 | B1：差分网格/容差/掩码/thumb/退避 | 中高；先标定阈值，回滚 `MACLAW_SKYDIVE_DIFF=legacy` | 抓图层（`computer_use_capture.go` + `screenshot_native_*.go`）确认 |
| PR-6 | B2：PCM 绑定/滑窗/AudioWorklet/Silero VAD | 中；回滚 `MACLAW_SKYDIVE_PARTIAL_FULL=1` | 新 Wails 绑定同步提交 |
| PR-7 | B3：有界决策记忆 | 低 | A5、PR-1 的失败判定 |
| PR-8 | C1：结构化核对 | 低；3 个旧三字段测试迁移 | 无 |
| PR-9 | C2：escalate | 中；`sessionKey` 映射先核对 | C1（核对 escalate 复用同一函数） |
| PR-10 | C3：诊断环 | 低；隐私字段测试 | 无 |
| PR-11 | C4a：字幕/停语快路径/软暂停 | 低；`paused_until` 合同扩展说明 | PR-1、PR-2 |
| 另开 | C4b 全局键盘急停（仅 Windows，可选） | 新设施 | 需产品确认 |

第 5 轮修订的归属：R40–R42 归 PR-3，R43 归 PR-7，R44/R45 归 PR-5，R46 归 PR-8，R47 归 PR-11，不新增切片。
第 6 轮修订的归属：R50–R51 归 PR-3，R52 归 PR-11，R49 是测试约定随各 PR 落地，不新增切片。

## 7. 测试与验收补充

- Go：新增 `guiapp/skydive_v6_test.go`，沿用现有测试接缝——`withSkydiveArmHooks(t)`（`skydive_test.go:23-104`：快照/恢复 17 个包级 var，并在 `t.Cleanup` 里 `skydiveDisarmFromControl()`/`skydiveWaitIdleForTest(t)`/`skydiveForgetSessionIfClean()`/`skydiveResetPartials()`）、`skydiveWaitIdleForTest`（`:109`）、`skydiveForegroundForTest`（`skydive_v5_test.go:88`）；仓库里**没有** `newSkydiveTestApp`/`skydiveResetForTest` 这两个名字（第 6 轮核对更正）。新增接缝要加进 `withSkydiveArmHooks` 的快照与恢复列表（`:25-41,65-81`）：A1 的 `skydiveRunVoiceBeat`、B1 的 `skydiveObserveForWakeRect`；新运行态字段要进清理（`:83-102`）与重置点：`skydiveResetPartialsLocked`（`skydive.go:499-505`）补 `partialLastSent`，清理里补 `voiceRunning/voiceWorkerEpoch`、`recentBeats`、`pausedUntil`。每个新能力「先写失败测试再接线」。不得放松既有合同：`TestSkydiveWakeKeepsTheStepCount`、`TestSkydiveFinishUtteranceReplaysPendingWakeOnce`、`TestSkydiveSourceWhitelist`（扩展 voice 用例）、pause/stop/latch 保留、快照写回、租约预检不建文件、观察代次等全部保持。
- 前端：`npx vitest run src/components/ai/__tests__/skydivePartialClock*.test.ts src/components/layout/__tests__/skydive*.test.*`（在 `guiapp/frontend` 下）；`SkydiveRailButton` 的状态 reducer 只接受更大 `seq` 的契约不改，新增字段须旧载荷兼容。
- 手工验收脚本（每阶段一份）：
  1. 打开记事本，说「在记事本里输入你好」→ 句尾定稿后发生一次 `computer_type`，气泡为可读文本；
  2. 同一句说一半停顿 >1s（partial 满 5 次预算）不崩、句尾重置预算；
  3. 静置 5 分钟不动鼠标：诊断环无时钟/圆窗假唤醒；无新鲜语音时 tick 降频；
  4. 打开系统时钟秒针可见的界面与带任务栏的桌面：不应因时钟秒变化触发唤醒；
  5. 屏幕安全窗口（UAC/登录/支付/密码）出现时立即 `security_window`，不观察、不读图；
  6. 说「停」或按急停：立即解除/暂停，无额外模型调用，聊天/编程任务不中断；
  7. 模型不可用：连续失败退避并按 6 次上限解除；核对失败不 silent。
- 公共工程检查（每个 PR 贴在说明里）：新增/修改 Go 导出方法同步了 `guiapp/frontend/wailsjs/go/main/App.js`、`App.d.ts` 与前端 mock；改共享符号后跑了 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`；新增配置字段在 `PatchConfigFields` 有 case；新 reason 枚举已同步 `docs/skydive-live-desktop-plan-zh.md`、前端与测试；新增环境变量回滚开关已写入文档。
- 回归风险点：`skydivePartialDue` 改动会影响前端已有 v5 测试的时钟假设（需同步更新测试常量，不改语义）；A2 的 `partialGen` 迁移按 A2 迁移清单逐项处理；B1 改差分算法前先完成阈值标定，再把新常量与 `TestSkydiveDiffWakesThresholdsAndGap` 系列对齐；A1 的 voice worker 必须复用 `skydiveActorMu` 单决策者，不能与 wake/partial 并行观察，否则会破`TestSkydiveObserveFlagStaysOnTheGoroutineThatObserved` 等代次合同；A1 的 `voiceRunning` 必须同时挡住 diff 唤醒（`skydiveRunWake`）、`skydiveClaimPendingWake` 与 `skydiveWakeLoop` 续跑三条入口，漏一条就会出现同一句两个决策。

## 8. 与 MiniSkydive 的参考映射（便于实现时对照）

| MiniSkydive 文件 | 可借鉴点 | 本地落点 |
| --- | --- | --- |
| `config.toml` `[agent]` | `watch_min_change_ratio=0.03`、`watch_min_interval_s=0.6`、`early_action_max_per_utterance=5`、`post_action_fresh_timeout_ms=400`、`max_steps_per_task=36`、`fast_burst_max_steps=12`、`reflect_mode`（`always` 或 `smart`） | 对应 `skydive_diff.go` 阈值、`skydivePartialMax`、`skydiveFreshFrameWait`、步数上限、核对触发配置 |
| `config.toml` `[vad]`、`audio/vad.py` | Silero ONNX、30ms 帧、start 90ms、hangover 300ms、`partial_min_ms=300`、`partial_interval_ms=250` | `skydivePartialClock.ts` 参数与 B2 VAD 升级 |
| `agent/prompts.py` | 共享 system prompt（前缀缓存）、fast 命令集含 `type/press/hotkey/open_app/open_url/say/caption/escalate`、1-action-per-step、`escalate` 指引 | `skydiveVoicePrompt`/`skydiveWakePrompt` 的 A1/C2；`say`/`caption` 的 A4/C4 |
| `agent/runtime.py` | `_visual_diff_ratio`（64×36、绝对亮度差 ≥15、遮栏）、`submit_partial_speech`（instant + 最新未完成排队）、`submit_screen_watch`（空闲/不在说话才 watch）、no-op 自适应退避、`_sample_motion_frames` | B1 差分与退避、A2 最新替换语义、D1/D3 参考 |
| `api/skydive_session.py` | `_is_voice_filler`、`_is_incomplete_partial_prefix`、`_cancel_partial_asr_job`、changed_rect 比例、活跃帧 6.5FPS、全局 Esc | A2 过滤、B2 取消/窗口、B1 changed-rect、C4 急停 |
| `agent/reflector.py` | `parse_reflection_json`、`evaluate_with_recall/evaluate_with_bash` | C1 结构化核对、C2 escalate 后可交给助手工具 |
| `context/history_store.py` | JSONL 时间线、`recall_window`/`search`、相对时间解析、启动摘要 | D2（若批准）；B3 先做内存版 |
| `context/memory.py` | 128K 滚动窗口、压缩与图片剪枝、rollover/prefill | 仅借鉴「有界记忆」思想（B3），不照搬 128K/KV 缓存 |
| `actions/parser.py` | `LineActionParser`、overlay 参数解析、`match_instant_clear/partial_prep` | A1/ C4 解析容错与零模型快路径 |
| `scripts/image_dedup_proxy.py` | `cache://<sha256>` 图片去重协议 | D5（当前单图无收益，暂缓） |

## 9. 评审方法备注

- 对照仓库内容通过 GitHub 默认分支原始文件读取：README/config/prompts/runtime/skydive_session/history_store/memory/reflector/parser/vad/image_dedup_proxy（main 树快照 `68d34bb90ac0`）。仓库对「本地 SenseVoice-Small int8 约 20ms 流式切片」的表述来自其 README，本计划未实测；本地实现参数均以代码常量为准，未实测项目在文中均标明为参照/目标。
- 本计划中 Phase A–C 均可直接在现有「不做什么」约束内实施；Phase D 各项均触碰既定决策或隐私/验收合同，实施前需产品确认并同步修改 `docs/skydive-live-desktop-plan-zh.md` 的对应条款与同意文案。

> §10–§13 是历轮计划评审记录，仅供追溯；执行以 §4 与 §6 为准。

## 10. 对计划的评审记录（第 2 版修订依据）

对第 1 版逐条回到代码核验后的结论：安全模型梳理、Phase 划分、每项验收测试与「需产品决策」分表是可执行的；下列问题已在本版修正。

| 编号 | 第 1 版的偏差/缺口 | 核验证据 | 第 2 版修订 |
| --- | --- | --- | --- |
| R1 | B1 把缩略图抓图写到「corelib/computeruse 侧」 | 抓图入口在 `guiapp/computer_use_capture.go:79`，Windows BitBlt 在 `guiapp/screenshot_native_windows.go:55`，非 Windows 桩在 `guiapp/screenshot_native_other.go:9` | B1 改到 guiapp 抓图层并补非 Windows 桩验证 |
| R2 | C4「复用现有热键基础设施」过于乐观 | 仓库无通用全局键盘热键设施；仅 `guiapp/frontend_click_echo_windows.go` 的 `WH_MOUSE_LL` 鼠标低层钩子（专用锁定线程 + 消息泵 + 回调要快） | 拆 C4a（语音/按钮停零模型 + 软暂停）与 C4b（可选全局键盘急停，属新设施，仅 Windows，另估工） |
| R3 | C2 写「确认有对应 API 再接线」 | 已有 `App.SendAIAssistantMessage`（`guiapp/app_wails_bindings.go:2977`）与 `AIAssistantSendRequest` 的 `HostAuthored`/`SessionOwnerID`/`EventScopeID`（`app_wails_bindings.go:2339-2360`）；`sessionKey` 映射未核对（`useAIAssistant.ts:744`、`SkydiveRailButton.tsx:348`、`app_wails_bindings.go:3232` 有内部 `EventScopeID: sessionKey` 先例） | C2 固定为先解除、再异步 `SendAIAssistantMessage`（`HostAuthored:true`），第一步核对 `sessionKey` 字段映射，不猜字段；补重入/异步验收 |
| R4 | A1 未定义「本句已有 partial 成功动作」时的行为，且定稿会先重置 `partialCount`（`skydive_partial.go:226`） | `skydiveCommitLocked` 只在 `source == partial` 累计 `partialCount`（`skydive_wake.go:505-516`） | A1 加「已动作且定稿文本相同则跳过 voice 决策」、voice 提交闸门计数与专门测试 |
| R5 | A1 未与 D2「删除定稿 pending 重放」对齐 | `docs/skydive-live-desktop-plan-zh.md:54,189,252,253` | A1 写明设计依据与「不复活 pending 重放」，只发起新的 observe→model→commit |
| R6 | A2 改为「相同文本不 bump `partialGen`」未列迁移影响 | `skydive_partial.go:48-56,119,140,172` 现状每次 `HearPartial` 都自增并抢占 | A2 增加迁移清单与「相同文本不抢占」测试 |
| R7 | A3/C1 未说明取消/陈旧中断不算模型失败 | `skydiveCallFailureCounts` 已有 parent-cancel/commitAllowed 判定（`skydive_wake.go`） | A3/C1 统一先过 `skydiveCallFailureCounts` |
| R8 | C3 诊断环记 `actionSig` 原文有隐私风险 | `skydiveActionSig` 序列化 `call.Args`（`skydive_wake.go`），`computer_type` 会带输入文本/密码 | C3 改记 tool/argKeys/textLen/argHash，不存 args 原文与屏幕文本，测试断言无明文 |
| R9 | 新增前端调用的 App 方法未写 Wails 绑定同步 | `guiapp/frontend/wailsjs/go/main/App.js:721`、`App.d.ts:358` 已提交 Skydive 绑定；`scripts/check-main-ui-guards.mjs` 检查生成绑定形态 | §4 原则第 5 条与 B2/C3/C4 写明同步 `App.js`/`App.d.ts` 与前端 mock |
| R10 | Phase D 的「配置开关」未考虑仓库配置守卫 | AGENTS.md 与 `scripts/check-main-ui-guards.mjs`：新配置键没有 `PatchConfigFields` case 会 prebuild 失败 | Phase D 表下加配置约束说明（或先用前端 localStorage 开关） |
| R11 | B1 像素定义变化未要求重新标定阈值 | 32×32 不等值比与 64×36 + 绝对亮度差 ≥15 的像素数、容差都不同 | B1 增加阈值标定步骤与样本清单 |
| R12 | B2 滑窗合并的准确性与 AudioWorklet 环境未设验收/回退 | — | B2 增加短句整段/长句滑窗+去重+抽查、`MACLAW_SKYDIVE_PARTIAL_FULL` 回退与 Worklet 可回退 |
| R13 | 排期偏乐观（B1 1–2 天、B2 2–3 天、C4 混合估 1–2 天） | — | §6 调整为 B1 2–3 天、B2 3–4 天、C2 1–2 天，C3/C4a/C4b 分开估 |
| R14 | 缺风险回滚策略 | — | 新增 §6.1 风险登记与回滚（`MACLAW_SKYDIVE_VOICE/DIFF/PARTIAL_FULL` 环境变量回滚） |
| R15 | 行号小偏差 | `skydiveLoop` 在 `skydive.go:729`，`skydiveClaimPendingWake` 在 `:788` | 摘要表引用改为 `skydive.go:729-787` |
| R16 | C4 停语拦截只写在定稿路径 | 短句可能在 partial 路径到达 | C4a 要求前端 `hear` 与 Go 侧双保险，并取消在飞 actor 与 `pendingWake` |

## 11. 第二轮计划评审（第 3 版修订依据）

对第 2 版的复核重点：修订本身是否成立、是否还有实现前的坑。结论：第 2 版的 16 项修订均已核实并保留；本轮又发现 8 项，其中 R17 是现存代码缺陷，应在 Phase A 先修。

| 编号 | 第 2 版仍缺/偏差 | 核验证据 | 第 3 版修订 |
| --- | --- | --- | --- |
| R17 | 低估了「输出字符串判失败」的后果：未发现 Skydive 自己的两类拒绝已被误判为成功 | `skydiveToolOutFailed` markers 见 `skydive_wake.go:395-406`；Skydive 同窗拒绝返回 `foreground window changed ...; call computer_observe again`（`computer_use_capture.go:402-405`，handler 前缀 `tools_computer_use.go:2136-2137,2323-2324`）；无响应文本 `the target window is not responding. Call computer_done.`（`computer_use_capture.go:316`） | 新增 A6（P0，先修）：补 marker 或改结构化返回；成功后写 `lastAction`/预算/代次与 `markActing` 的路径不得被拒绝触发 |
| R18 | B1 的「顶部 4% 掩码」与本地抓图几何冲突 | `captureComputerUseScreen` 先用 `resolveObserveWindowCrop`（前台窗口 bounds + `computerUseCropMargin=8`，`computer_use_capture.go:15,79-135`）裁剪，只有回落才整屏；窗口裁剪下遮顶部会遮地址栏/文档首行 | B1 改为：仅整屏回落遮时钟/任务栏；窗口裁剪只排 8px 边距 + 自身 overlay 屏幕矩形交集；`skydiveFrame` 增加 `Meta` 供掩码与 changed-rect 映射；补「地址栏变化必须触发」用例 |
| R19 | B2 说复用 `corelib/asr` 的 VAD | `corelib/asr` 无 VAD 导出；Silero 在 `corelib/vad`（`Load`/`Model.Detect(pcm, state)` ≥512 样本 16k、流式 state、`FilterSpeech`，`corelib/vad/silero.go:133,295,390`；使用点 `app_asr_transcribe.go:19,423`） | B2 改引用 `corelib/vad` 与 `Detect` 32ms 帧+state 用法，补端点固定帧测试 |
| R20 | A1/C1 未写 `say` 需要改解析结构；A1 未写 type 的聚焦前提 | `skydiveToolCall` 只有 `Tool/Args/Done`，`skydiveParseAction` payload 无 `say`（`skydive_wake.go:15-21,341-382`）；`cuHandleType` 要求同窗口与 `ObserveDocumentStale`（`tools_computer_use.go:2322-2330`） | A1/A4/C1 写明解析结构补 `Say`；主流程是「partial 的 focus/click 准备焦点，定稿 voice 负责 type/key」；切换前台导致 type 拒绝按 A6 记失败 |
| R21 | C1 未列被旧三字段钉住的测试 | `skydive_v5_test.go:418-470,1334-1364`；`skydive_test.go:1182-1215` | C1 增加迁移清单（保留不回点/过期不解除/气泡语义） |
| R22 | C3 仍保留 `sha256(tool+args)` 前 12 位 | 短密码/验证码字典反推风险 | C3 去掉含 `text` 参数的哈希，只存工具名/键名/text 长度 |
| R23 | C2 未写 escalate 如何绕开提交闸门 | `skydiveKnownTool` 不含 escalate（`skydive_wake.go:64-73`），进 `skydiveCommitAction` 会被记 `whitelist_denied`；核对返回 escalate 同样无去处 | C2 写明在 wake/voice beat 的 `call.Done`/核对分支前处理 escalate，C1 的 `escalate:true` 复用同一函数，partial 明确拒绝，dispatch 永不收到 |
| R24 | C4a 软暂停没说清生效门集合与暂停时清理 | 决策入口分散在 `skydiveLoop`、`skydiveClaimPendingWake`、`HearPartial`、`FinishUtterance`、`skydiveCommitLocked` 与两个 worker | C4a 列出全部暂停判定点；进入暂停取消在飞 actor、清 `pendingWake`、丢弃 partial 不刷新 `utteranceAt`，恢复不补跑；补 2 个测试 |
| R25（确认项，非缺口） | 二轮复核确认无需修订的项 | 抓图层归属、`SendAIAssistantMessage` 入口、`sessionKey` 映射待核对、`paused_until` 与六键测试兼容、Wails 绑定已提交、配置守卫与 `corelib/vad` 路径均与第 2 版表述一致或已在第 3 版更正 | — |

## 12. 第三轮计划评审（第 4 版修订依据）

对第 3 版的复核聚焦「实现时会撞到的既有测试契约与测试接缝」。第 3 版修订本身成立；本轮新增 7 项实现前必须写进计划的约束（R26–R32），其中 R26/R27 影响最大：A1 不处理会让多个既有 `FinishUtterance` 测试随机失败。

| 编号 | 第 3 版仍缺的约束 | 核验证据 | 第 4 版修订 |
| --- | --- | --- | --- |
| R26 | A1 未列被 `SkydiveFinishUtterance` 触发的既有测试迁移清单 | 8 个测试在 armed 下定稿后断言模型调用次数/在飞状态：`skydive_v5_test.go:485,698,772,1097,1213,1247,1308` 与 `skydive_test.go:1587`（如 `:698` 断言定稿后手动 wake 时 prompts 恰为 1；`:1097` 定稿后立刻 claim MBot；`:1157` 断言 asked==1 是需保留的守卫） | A1 列出 8 项迁移清单与处理方式（seam 置空/等 idle/更新断言），保留 `:1157` 作守卫 |
| R27 | A1 未定义 voice worker 的运行时状态与测试接缝 | `skydiveIdleForTest` 只看 `wakeRunning/partialWorker/inFlightTools`（`skydive.go:1038-1042`）；测试钩子快照在 `withSkydiveArmHooks`（`skydive_test.go:29-80`） | A1 增加 `voiceRunning/voiceWorkerEpoch` + `skydiveIdleForTest` 包含 voice + `skydiveRunVoiceBeat` 包级 var 接入测试钩子快照/恢复 |
| R28 | A2 改 `skydivePartialDue` 会撞现有三参断言 | `skydivePartialClock.test.ts:6-9` 以 `(249,false,4)/(250,false,4)` 固定旧行为 | A2 门槛移入 `createSkydivePartialClock` 的 tick 或加带默认值第 4 参，旧用例不变 |
| R29 | B1 改网格与动态 ticker 会撞既有测试 | 差分测试用 `make([]byte, 32*32)` 造帧（`skydive_test.go:1389`）；差分循环测试把 `skydiveDiffTick` 设成 1ms/5ms 并用假 `skydiveNowFn`（`skydive_test.go:652`、`skydive_v5_test.go:775,1101,1251`） | B1 用 `skydiveDiffGridW*skydiveDiffGridH` 常量并迁移样本；退避保持 ticker + `skydiveNowFn` 判定 skip-tick，不重建 ticker/不 sleep |
| R30 | B2 用「滑窗+前缀合并」做到定稿会让长句最终决策受准确率影响 | `finalizeEndpoint` 已对整段缓冲做一次 `transcribe` 再 `finish(finalText)`（`skydivePartialClock.ts:126-144`）；只有 partial 在 250ms tick | B2 明确「定稿永远整段（≤20s 一次），滑窗只服务 partial 投机」；前缀合并只影响实时显示/投机动作，可不追求高准确率，验收改为长句 finish 必为整段 |
| R31 | A1 未写 voice 要发 `ai-assistant-foreground-round-started` 且先于 token | `TestSkydiveWakeObservesThenClicksOnce` 断言 round-started 在 token 之前且 `display_text=Skydive`（`skydive_test.go:995-1010`）；前端面板丢无 round 的 token（设计文档第 19 条） | A1 增加事件顺序条目与对应验收约定 |
| R32（确认项，非缺口） | 三重确认无需修订的项 | 抓图层/掩码修订、`corelib/vad`、`skydiveCheck` 旧测试迁移、escalate 分支、`argHash` 去掉、暂停门集合、A6 markers 与 `skydiveToolOutFailed` 位置（`skydive_wake.go:395-406`）均与第 3 版一致 | — |

## 13. 第四轮计划评审（第 5 版修订依据）

对第 4 版的复核聚焦两件实现时才会撞到的事：失败判定的输出文本格式，以及 A2 的规则措辞与既有测试夹具。结论：Phase 划分与「不做什么」边界未变，本轮无新的阶段级缺口；新增 6 项实现级修订（R33–R38）与 1 项确认（R39）。建议本版后冻结计划进入实施（§6.2）。

| 编号 | 第 4 版仍缺/偏差 | 核验证据 | 第 5 版修订 |
| --- | --- | --- | --- |
| R33 | A6 只写了「加 marker」，但成功输出也带标题/标签与 `refresh failed` 后缀，marker 会双向误判；且漏了 `foreground document changed` | 成功文本：`tools_computer_use.go:1917,2292,2462,2567,2699,2776,2888`；刷新失败后缀：`tools_computer_use.go:1497,1508,1520`；漏判拒绝：`tools_computer_use.go:2340,2523`、`computer_use_capture.go:316,405` | A6 改为「只看首行 + 成功动词前缀优先」，补三条拒绝句与 2 个成功防误判用例，写明长期结构化返回的代价与「成功+刷新失败」的产品取舍 |
| R34 | A2 写「最短门槛放 tick、旧用例不变」，但 6 个前端用例用 2–5 个采样就断言 transcribe/hear，加 300ms 门槛必然失败 | `skydivePartialClock.test.ts:5-36,132-147`；`skydivePartialClock.v5.test.ts:105-118,149-167,211-239,241-268`；端点用例 `:82-103` | A2 增加 `partialMinMs` 选项（默认 300）与 6 项迁移清单（夹具测试传 0），端点路径不受门控；`skydivePartialDue` 三参不变 |
| R35 | A1 定稿侧没有过滤，A1 之后咳嗽/口头禅会触发付费 voice 决策；与 `partialLastActed` 的比较也未规范化 | `SkydiveFinishUtterance`（`skydive_partial.go:210-253`）无文本过滤；`skydivePartialClock.ts:129` 的 `finalText` 可能是语气词 | A1 增「定稿侧过滤」条目与 `TestSkydiveFinishFillerTextDoesNotRunVoiceDecision`；A1/A2 共用 `skydivePartialTextKey`（trim + 去尾部标点 + 小写）做同句比较 |
| R36 | A2 规则写「文本增长才 bump/取消旧 actor」，会丢 ASR 修正（同长或更短的同句修正） | 现状每次 `HearPartial` 都 `partialGen++` 并取消 actor（`skydive_partial.go:48-56`）；ASR 修正可能是「打开设计」→「打开设置」 | 规则改为「规范化 key 与 `partialLastSent` 不同才抢占」；Go 测试迁移清单更正为只需补 `partialLastSent` 清零断言，`skydive_test.go:811,1263,1525` 不受影响 |
| R37 | B1 掩码仍写「rail/字幕遮罩延后」，留了口子 | 圆窗几何现成：`skydive_circle_windows.go:15,29-30,77-78`；圆窗抓图前已隐藏：`skydive_diff.go:102-113`；rail 在主 Wails 窗口内 | B1 明确只掩「圆窗屏幕矩形 ∩ 裁剪矩形」，rail/字幕不掩（被操作的前台窗口在前时主窗口不在裁剪图内），未来独立字幕窗再加；整屏回落才遮时钟/任务栏 |
| R38 | 文档持续膨胀（379 行、三轮日志混在正文后），且第 4 轮已收敛 | 本轮新增均为实现级边界；公开测试夹具与输出格式均已核到行号 | 新增 §6.2 PR 切片表与「本版后冻结计划」建议；标明 §10–§13 为追溯附录，执行以 §4/§6 为准 |
| R39（确认项，非缺口） | 复核确认无需修订的项 | `skydiveToolOutFailed` 位置（`skydive_wake.go:395-406`）、`partialGen` 抢占语义、`skydivePartialDue` 三参、B1 网格常量与 skip-tick、B2 定稿整段、A1 事件顺序与 8 项迁移清单均与第 4 版表述一致或已在第 5 版细化 | — |

## 14. 第五轮计划评审（第 6 版修订依据）

对第 5 版的复核聚焦「A1/B1/B3/C4a 接线时会撞到的入口守卫与签名」。第 5 版修订成立；本轮无新的阶段级缺口，新增 8 项实现级约束（R40–R47）与 1 项确认（R48）。其中 R40–R42 是 A1 不写清就必然出现的并发/同句双决策问题。

| 编号 | 第 5 版仍缺的约束 | 核验证据 | 第 6 版修订 |
| --- | --- | --- | --- |
| R40 | A1 的 `pendingWake` 互斥写「没有 `pendingWake` 可补跑时才起 voice」，把 `rerun` 与被置位混为一谈 | `rerun` 还要求 `!partialWorker && !wakeRunning`（`skydive_partial.go:233-234`）；`pendingWake` 只在 `wakeRunning` 时由 `HearPartial` 置位（`skydive_partial.go:52-54`） | A1 改为快照 `hadPending` 作唯一谓词：为真一律不起 voice（由续跑 `skydive_wake.go:718`、partial worker 退出 `skydive_partial.go:84-99` 或 `skydiveClaimPendingWake` 认领）；补 2 个「pendingWake 仍在但不 rerun」的测试 |
| R41 | A1 的「定稿 key 等于 `partialLastActed` 跳过 voice」没考虑该字段在同一把锁里先被清零 | `SkydiveFinishUtterance` 在 `skydive_partial.go:227` 直接清空 `partialLastActed` | A1 写明清零前快照 `actedKey` 再比较，并加对应测试 |
| R42 | A1 未把 `voiceRunning` 加入 wake 入口互斥 | `skydiveRunWake` 只查 `partialHas/partialWorker/wakeRunning`（`skydive_wake.go:669`）；`skydiveClaimPendingWake`（`skydive.go:794-799`）与 `skydiveWakeLoop` 续跑（`skydive_wake.go:711`）同样没有；`skydiveMarkPendingWake` 由 `skydiveEnterScreen` 屏幕忙时调用（`skydive_wake.go:762`） | A1 把 `voiceRunning` 加入三处入口与 `skydiveIdleForTest`；补 `TestSkydiveDiffWakeSkipsWhileVoiceRunning`、`TestSkydivePendingWakeClaimWaitsForVoice` |
| R43 | B3 的 `recentBeats` 存 `action sig` 会把 `computer_type` 文本（可能含密码）带进内存与后续 prompt，与 C3「不记 `actionSig` 原文」矛盾 | `skydiveActionSig` 序列化 `call.Args`（`skydive_wake.go:624-630`） | B3 改为只存 `tool + argKeys + textLen`（与 C3 同口径），重复检测仍用内存完整 sig；`utterance` 入 prompt 前过 `redactCredentialText`；补 `TestSkydiveRecentBeatsExcludeTypedText` |
| R44 | B1 的 changed-rect 写「observe 已有 window/crop 参数体系」，但 Skydive 观察入口是 `func(window string)` | `skydiveObserveForWake`（`skydive_wake.go:114`）；25 处测试 stub（v5 15 处、`skydive_test.go` 10 处，见 `:375,401,422,492` 与 `:74,769,955`） | B1 不改该签名：新增可选 `skydiveObserveForWakeRect`（nil 回落现入口），或第一阶段只进帧元数据/诊断/B3 |
| R45 | B1 圆窗掩码直接引用只在 `_windows.go` 的坐标与尺寸常量，非 Windows 编译会挂，且旧坐标会遮错区域 | `skydiveCircleSize/skydiveCircleX/Y` 仅在 `skydive_circle_windows.go:15,29-30`；`skydive_circle_other.go:5-9` 只有空函数；平台无关的 `skydiveLandingX/Y`、`skydiveCircleIsPlaced` 在 `skydive_circle.go:30-84` | B1 在 `skydive_circle.go` 增加 `skydiveCircleScreenRect()`，并在 `skydiveReadForeground` 隐藏圆窗前快照矩形随帧 meta 带出 |
| R46 | A3/C1 复用 `skydiveCallFailureCounts` 时没写 beat 从哪来 | 该函数签名 `(parent, beat, err)` 依赖 `beat.bound()/commitAllowed()`（`skydive_wake.go:555-566`）；`skydiveAskCheck` 是包级 var `func(a, observed, image, visionW, visionH)`（`:219`，调用点 `:872`）；替换它的测试在 `skydive_test.go:1193`，快照在 `:77` | A3 写明调用点传 beat 或传 `actorGen/observeGen` 快照做等价判定，并列出需改签名的测试 |
| R47 | C4a 的「取消/清除标注」与「停」匹配没复用现有清空函数，也没锁死整句相等 | `skydiveClearLanding`/`skydiveForgetPlacedCircle`/`skydiveHideCircle`（`skydive_circle.go:67-84,141-143`）；包含匹配会把「停止滚动」「取消勾选」误当停语 | C4a 写明复用现有函数清空圆窗/字幕，停语只做规范化后的整句相等；命中时一并作废在飞 voice |
| R48（确认项，非缺口） | 复核确认无需修订的项 | `skydiveToolOutFailed` 只有 `skydive_wake.go:395,496` 两处引用、无测试直接调用；所有测试桩只返回 `"ran"`/`"clicked"`，A6 首行分类不会翻转既有断言；`skydiveCallFailureCounts`、`skydiveAskTextModel` 的测试替换签名不变 | — |

## 15. 第六轮计划评审（第 7 版修订依据）

对第 6 版的复核聚焦「照抄 wake beat 会漏什么」与「测试与前端接线的真实名字」。第 6 版修订成立；本轮无新的阶段级缺口，新增 4 项实现级修订（R49–R52）与 1 项确认（R53）。

| 编号 | 第 6 版仍缺/偏差 | 核验证据 | 第 7 版修订 |
| --- | --- | --- | --- |
| R49 | §7 引用了不存在的测试辅助名，新字段与新接缝的重置点没落到具体函数 | 仓库只有 `withSkydiveArmHooks`（`skydive_test.go:23-104`）、`skydiveWaitIdleForTest`（`:109`）、`skydiveForegroundForTest`（`skydive_v5_test.go:88`），无 `newSkydiveTestApp`/`skydiveResetForTest`；`skydiveResetPartialsLocked` 在 `skydive.go:499-505` | §7 改为真实接缝并列出：快照/恢复列表（`:25-41,65-81`）加 `skydiveRunVoiceBeat`/`skydiveObserveForWakeRect`；清理（`:83-102`）与新重置点清 `partialLastSent`、`voiceRunning/voiceWorkerEpoch`、`recentBeats`、`pausedUntil` |
| R50 | A1 的 voice beat 只写了事件顺序与提交，漏了 wake beat 的收尾流程 | `skydiveRunWakeBeat`（`skydive_wake.go:768-882`）：`defer skydiveFinishWakeSteps()`（`:795,891-930`）、自建 `roundRequestID` 并写入（`:806-809`，核对读它 `:253-268`）、`call.Done` 或 `skydiveRepeatsLast` 时走 `skydiveAskCheck`（`:871-874`）、气泡条件 `observed != ""`（`:875`） | A1 增加「收尾流程」条目；明确模型出错/取消/被 partial 抢占不标 `pendingWake`（与 wake `:860-868` 有意不同），屏幕忙由 `skydiveEnterScreen` 标；补 2 个测试 |
| R51 | `skydiveVoicePrompt()` 沿用 wake prompt 读运行态 `utterance`，异步 worker 会读到下一句 | `skydiveWakePrompt` 从 `skydiveRT.utterance` 取 `said`（`skydive_wake.go:325-338`） | 改为 `skydiveVoicePrompt(text string)` 用定稿文本参数，JSON 枚举补 `computer_type`/`computer_key` |
| R52 | C4a 的前端停语拦截没写导入/防御/mock/`onPartial` 顺序 | `skydivePartialClock.ts:1` 只导入 3 个绑定；`:302-309` 先 `onPartial` 再 `SkydiveHearPartial`；`skydivePartialClock.v5.test.ts:3-13` 的 mock 只有 3 个函数；`SkydiveRailButton.tsx:183-190` 有 `typeof SkydiveDisarm === 'function'` 先例 | C4a 写明加 `SkydiveDisarm` 导入与 `typeof` 防御、补 mock、停语不调 `onPartial` 并清空识别文本 |
| R53（确认项，非缺口） | 复核确认无需修订的项 | `withSkydiveArmHooks` 的 17 个包级 var 快照与 `:25-41,65-81` 一致；`skydiveResetPartialsLocked` 位于 `skydive.go:499-505`；A1 的 8 项迁移测试与 R40–R42 守卫在改后正文中仍自洽 | — |



