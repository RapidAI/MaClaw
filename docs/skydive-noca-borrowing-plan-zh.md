# Skydive 改进计划（对照 NVIDIA NOCA）

> 日期：2026-12-24。基线：本仓库当前 HEAD（已落地 AnyDive A1–A14、MiniSkydive M1–M5）；对照仓库 [NVIDIA/NOCA](https://github.com/NVIDIA/NOCA)（NVIDIA-Labs Open Computer Agent，main 分支）。
> 评审口径：上游能力与实现均来自 `NVIDIA/NOCA` 源码与架构文档核实（给出文件+符号），本地缺口与接缝均以 `guiapp/skydive*.go` 逐行 grep/阅读核实并去重；未核实的底层细节显式标注为「审计门」。
> 状态：**已按用户确认口径全量实施（PR-1 至 PR-5）：新增独立 `window_geometry_changed`（M5 映射 `blocked`）、N5 采用 Go 代码层确定性反算、全量推进 PR-1–PR-5。**
>
> **实施与三轮 Review 回写（2026-12-24）**：
> - **N2**：新增独立常量 `skydiveReasonWindowGeometryChanged = "window_geometry_changed"`，入 M5 26 常量穷举映射（`blocked`）。
> - **N3b**：`done_unverified` 拦截时同步抑制 `Skydive 核对：<say>` 气泡，避免未核实完成语上屏。
> - **N4**：顶层与嵌套 `args` 中非 `nil` 非法数值均直接拒收（不静默落 `0`）；`p.Ref == ""` 时保留显式 `(0, 0)` 供 `zoom` 使用，同时避免 JSON 模板占位 `"x":0,"y":0` 遮蔽 `ref`。
> - **N5**：全分辨率 `ScreenshotB64` 仅在 `VisionWidth/VisionHeight` 与 `Meta.Width/Meta.Height` 精确匹配时启用；二次调用套独立 `skydiveModelTimeoutPartial`（15s）超时并接入 `skydiveRecordModelFailure`/`skydiveRecordModelSuccess`；反算坐标钳位回 `cropRect` 内；JSON-only 模式提示词改用 JSON zoom 格式；`SkydiveDiagnostics()` 透出 `zoom_used`。
> - **N6**：瞬时 EOF 匹配收紧为 `errors.Is(err, io.EOF/io.ErrUnexpectedEOF)` 与 `"unexpected eof"`/`": eof"`，避免 `"typeof"` 等子串误判。
> - **测试接缝**：`skydiveAskModelZoom`、`skydiveRetrySleepFn`、`skydiveWindowStateFn` 已纳入 `withSkydiveArmHooks` 自动恢复；全套 N1–N6 单测（含 `-race`）与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` 均通过。
>
> **第 1.1 版（2026-12-24 代码级自审修订）**：
> - **N1**：补齐 `skydive_confirm_test.go` 7 处 `skydiveParkPendingConfirm` 调用点迁移方案；明确 `observedRoot == 0` 兼容原则与切窗拒放时的停放清理+状态推送；停放时同步快照 `observedRect` 供 N2 复用。
> - **N2**：核实 `foregroundRoot` 全部 5 处构造点，补上 **`skydiveObserveHandoff` 透传 `observedRoot`/`observedRect`**（否则语音抢占复用观察时窗口漂移漏检）；新增 `skydiveWindowStateFn` 接缝并限定仅在 `beat.observedRect` 非零时触发几何/可见性检查，避免假句柄 `100` 打挂既有 `skydive_scope_test.go`；明确 `INSIDE_ROOT` 天然支持多显示器负物理坐标。
> - **N3a**：保留 `skydiveEffectVerdict(before, after)` 原签名不破坏 `skydive_effect_test.go`，新增 `skydiveEffectVerdictForCall`；给出物理点→64×36 网格精确换算公式；补 `skydiveFrame.foregroundRoot` 用于同尺寸窗口切换的焦点变化补判。
> - **N3b**：收窄硬守卫边界——仅在存在明确矛盾信号（`lastNoEffect == true` 或末步 `ResultOK == false`）且核对未给出非空 `evidence` 时降级为 `done_unverified`，避免打挂既有无 `evidence` 核对单测与“画面本就已完成”场景；明确不将 `evidence` 原文写入诊断环。
> - **N4**：修正“禁止负坐标”对多屏物理坐标的误伤（仅校验视觉空间输入坐标非负）；统一 `skydiveParseAction`、`skydiveParseActions`（数组）、`skydiveParseEmbeddedJSONActions` 三处 JSON 入口共用 `skydiveDecodeActionPayloadMap`；放宽 `computer_scroll` 默认参数不强校验非零（兼容 `skydive_dsl_test.go:84`）；补 DSL `skydiveDSLInt` 容忍尾部逗号与有限小数取整。
> - **N5**：增设 **PR-4 审计门**（核实 `skydiveObserveForWake` 原图分辨率来源，确保裁剪取自未压缩原图而非缩略图）；堵住 `zoom` 二次调用污染 A5 `lastModelImageHash` 参考图槽的隐患；限定共享单拍剩余 deadline 且二次返回 `zoom` 硬判 `none`。
> - **N6**：限定重试前检查剩余 deadline（≥5s）、等待使用可替换 `skydiveRetrySleepFn` 接缝响应 `ctx.Done()`、且不重复写入 `Phase:"model"` 诊断条目。

## 0. 定位差异与借鉴边界

NVIDIA NOCA 是面向 OSWorld / WebArena 等长任务基准的**多步自主计算机代理框架**（Go CLI + OpenShell Linux 沙箱 + Python Planner/Executor/Assessor + 目标机 HTTPS Computer/Browser/Terminal Controllers + SQLite 持久化）；本地 Skydive 是 Wails/Go 进程内的**低延迟实时语音桌面助手**（单决策者 `skydiveActorMu` + 注入锁 + 64×36 差分唤醒 + 局部/定稿语音闭环）。

二者架构体量不同，**不照搬** NOCA 的容器沙箱、独立微服务 Controller、DAG 规划器与 SQLite 持久化；但 NOCA 将**可靠性与安全性外置到模型之外的代码护栏**（确定性预检、局部裁剪放大、后置验证、证据门控、参数保守修复、审批状态绑定）与 Skydive 的安全合同完全同构，以下 6 项（N1–N6）可直接落地并带来显著收益。

## 1. 结论摘要

| 级别 | 借鉴项 | 上游证据（`NVIDIA/NOCA`） | 本地现状（已核实） | 处置 |
| --- | --- | --- | --- | --- |
| **P0** | **N1 审批停放状态绑定（消除确认期 TOCTOU）** | `agent/docs/architecture.md#approvals` + `controllers/computer_controller/core/reconciler.py` `_validate_state_binding` | `guiapp/skydive_confirm.go:114-135,233-256`：`skydivePendingConfirm` 未记录停放时的 `foregroundRoot`/`observedRect`；`skydiveReleasePendingConfirm` 放行时直接取**当下**的 `skydiveForegroundRoot()` 并新签 `observeGen`，若 10s 等待期内切窗或弹出高危对话框，语音“确认”会把 `Enter`/`Delete` 打进**新窗口** | **PR-1**，高危安全补洞 |
| **P0** | **N2 窗口几何漂移与可见性预检** | `controllers/computer_controller/core/reconciler.py:117-127,1029-1061`（`_COMMON_POINTER_CHECKS` + `_validate_recorded_geometry`：`ROOT_NOT_MINIMIZED`、`INSIDE_ROOT`、`VISUAL_GEOMETRY_CHANGED`） | `guiapp/skydive_scope.go`（A13）仅用 `WindowFromPoint` 校验 `hit_root == beat.foregroundRoot`；`skydive_scope_windows.go:70-84` 已有 `skydiveForegroundWindowRect()` 但仅用于工作卡片定位，未在观察/handoff 时快照、未在派发前校验窗口位移/缩放/最小化/越界 | **PR-1**（与 N1 合并） |
| **P1** | **N3a 局部 ROI 效果检测 + 前台根切换补判** | `controllers/computer_controller/contracts/verification.py:130-165`（`RegionChangedCondition`、`FocusVerificationCondition`） | `guiapp/skydive_effect.go:92-104` 仅对**整窗** 64×36 灰度网格求均值差（阈值 2.0）；大窗口内点击小复选框/输入框聚焦时整窗均值差常 `< 0.5`，易误判 `unchanged` 并在连续 2 次后误 disarm | **PR-2** |
| **P1** | **N3b 证据门控的完成核对** | `agent/src/noca_agent/planner.py:389-456`（`assess_task`、`RequirementOutcome.evidence`、`completion_gaps`） | `guiapp/skydive_wake.go:306-487`：`skydiveCheckPrompt` 不要求事实依据；即使最后一步失败或 `lastNoEffect == true`，核对模型返回 `"done":true` 也会直接 disarm 并提示“已完成” | **PR-2** |
| **P1** | **N4 动作参数保守修复与强校验** | `agent/src/noca_agent/argument_repair.py`（`decode_json_strings`、拒绝非有限数、保守解包字符串化容器） | `guiapp/skydive_dsl.go:22-37,138,152,175,228` + `skydive_wake.go:650-658,725-736`：3 处 JSON 解析均用强类型 `int`，`"x":"320"`、`320.5` 或字符串化 `args` 直接失败变 `none`；DSL 整数不认尾逗号/小数；`skydiveToolArgsValid` 未校验视觉坐标非负与 drag 起终点不同 | **PR-3** |
| **P1** | **N5 局部截图裁剪放大（`zoom` 只读步）** | `agent/src/noca_agent/visual_tools.py`（`zoom_screenshot`：本地裁剪已存原图 LANCZOS 放大 + 坐标映射、禁止二次 zoom、不刷新桌面状态） | Skydive 每拍仅传一张缩放后的全前台截图，高 DPI / 密集工具栏 / Excel 小单元格易点偏；无只读 `zoom` 动词 | **PR-4**（含原图分辨率审计门） |
| **P2** | **N6 瞬时模型错误分级快重试** | `agent/docs/guides/budgets-and-audit.md#retries-and-recovery`（HTTP 408/429/500/502/503/504 有限重试、遵守取消与剩余预算） | `skydiveCallModel` 遇偶发 429/502/连接重置直接计失败并吞掉当前语音定稿，用户被迫重说 | **PR-5**（可选） |

---

## 2. 逐项详细设计

### 2.1 N1 — 审批停放状态绑定（P0，安全修补）

**问题根因**：`skydiveParkPendingConfirm`（`guiapp/skydive_confirm.go:117`）在停放需确认动作（`Enter`/`Delete`）时只存了 `call`、`sig`、`expiresAt`，未绑定停放时刻的前景窗口根句柄 `observedRoot`（与几何快照 `observedRect`）。当操作者在 10 秒内说“确认”时，`skydiveReleasePendingConfirm`（`:233-256`）读取的是**当前**的 `skydiveForegroundRoot()`，导致等待期间如果窗口切换或弹出高危对话框，确认会错误地释放到新窗口。

**设计**：
1. `skydivePendingConfirm` 新增 `observedRoot uintptr` 与 `observedRect skydiveRect`。
2. 保持既有 `skydiveParkPendingConfirm(call skydiveToolCall, sig string)` 作为薄封装（委托 `skydiveParkPendingConfirmForBeat(nil, call, sig)`，零破坏 `guiapp/skydive_confirm_test.go` 现有 7 处调用：`:138, 158, 175, 196, 235, 239, 253`）；`skydive_wake.go:909` 的生产停放点改调 `skydiveParkPendingConfirmForBeat(beat, call, sig)`，捕获 `beat.foregroundRoot` 与 `beat.observedRect`。
3. `skydiveReleasePendingConfirm` 在清除 `pendingConfirm` 并 `skydivePublishStatus()` 之后、构造 `beat` 之前，于锁外读取当前 `curRoot := skydiveForegroundRoot()`：
   - 若 `pending.observedRoot != 0 && curRoot != 0 && curRoot != pending.observedRoot`：拒绝放行（该停放项已清除且工作卡片同步刷新，不会残留），记诊断 `Phase: "commit", Reason: skydiveReasonWindowChanged, Tool: pending.call.Tool`，向操作者弹 Toast（「前台窗口已切换，待确认操作已取消」），**不派发**。
   - 若 `pending.observedRoot == 0`（兼容无根单测或非 Windows 桩）或 `curRoot == pending.observedRoot`：正常放行，`beat.foregroundRoot = pending.observedRoot`（若为 0 则用 `curRoot`），`beat.observedRect = pending.observedRect`，照常走 `skydiveCommitAction` 全套闸门（含 N2 最小化/不可见校验）。

**接缝**：`guiapp/skydive_confirm.go`、`guiapp/skydive_wake.go:909`。
**回滚**：沿用 `MACLAW_SKYDIVE_CONFIRM=off`；此修补只收紧安全边界，不设单独放宽开关。
**测试**：`skydive_confirm_test.go` 新增：`TestSkydiveConfirmRefusesWhenForegroundWindowChanged`（断言不派发、清停放项、记 `window_changed`）、`TestSkydiveConfirmAllowsSameForegroundWindow`、`TestSkydiveConfirmAllowsWhenObservedRootUnknown`。

---

### 2.2 N2 — 窗口几何漂移与可见性预检（P0）

**上游做法**：NOCA `StrictReconciler`（`reconciler.py:117-127, 1029-1061`）在视觉指针动作前执行 `ROOT_EXISTS`、`ROOT_VISIBLE`、`ROOT_NOT_MINIMIZED`、`INSIDE_ROOT` 以及 `_validate_recorded_geometry`（比较观察时窗口 bounds 与当前 bounds，任一维度超过 `geometry_tolerance_px` 即以 `VISUAL_GEOMETRY_CHANGED` 拒绝）。

**本地设计**：
1. **观察快照与 handoff 透传**（核实全部 5 处 `foregroundRoot` 构造点）：
   - `skydiveBeat` 新增 `observedRect skydiveRect`；`skydiveObserveHandoff`（`guiapp/skydive.go:65-73`）同步新增 `observedRoot uintptr` 与 `observedRect skydiveRect`。
   - 新增辅助函数 `skydiveSnapshotForeground() (root uintptr, rect skydiveRect)`（调 `skydiveForegroundRoot()` 与 `skydiveForegroundRectFn()`；后者已在 `skydive_work_window.go:201` 指向 `skydiveForegroundWindowRect`）。
   - 构造点接入：
     - `skydiveRunVoiceBeatImpl`（`skydive_wake.go:1423,1484`）与 `skydiveRunWakeBeat`（`:1757`）：非 handoff 时在观察完成旁快照 `(root, rect)`；走 handoff 时从 `skydiveObserveHandoff` 取出**原观察时刻**的 `(root, rect)`（避免 handoff 期间窗口移动漏检）。
     - `skydivePartialOnce`（`skydive_partial.go:344`）：同步快照 `(root, rect)`。
     - `skydiveReleasePendingConfirm`（`skydive_confirm.go:251`）：复用 N1 停放时快照。
     - `skydive_localcmd.go:281`：本地命令不依赖模型观察像素坐标，保持 `observedRect` 为零值即可。
2. **平台探测扩展与测试接缝**：
   - Windows（`guiapp/skydive_scope_windows.go`）：新增 `skydiveWindowState(hwnd uintptr) (r skydiveRect, visible bool, minimized bool, ok bool)`，调用 `IsWindow`、`IsWindowVisible`、`IsIconic`、`GetWindowRect`（物理像素，支持多显示器负坐标）。
   - 非 Windows（`guiapp/skydive_scope_other.go`）：返回 `ok = false` 桩（未知不阻塞）；改完补跑 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`。
   - `guiapp/skydive_scope.go` 新增包级 seam `var skydiveWindowStateFn = skydiveWindowState`。
3. **预检规则**（放在 `skydiveScopeCheck` 内、紧接 `skydiveHitTest` 之后）：
   - **触发守卫**：仅当 `beat != nil && beat.foregroundRoot != 0 && beat.observedRect.W > 0 && beat.observedRect.H > 0` 时调用 `skydiveWindowStateFn(beat.foregroundRoot)`（既有 `skydive_scope_test.go` 使用假句柄 `100` 且 `observedRect` 为零值，100% 兼容不受影响）。若查询 `ok == false`，放行（未知不误杀）。
   - **可见性/最小化检查**（覆盖所有动作，含 `ref` 与键盘动作）：若 `!visible || minimized` → 拒绝并记诊断 `Phase:"commit", Reason:skydiveReasonWindowChanged`（日志注明 `subreason=minimized_or_hidden`）。
   - **几何漂移 + `INSIDE_ROOT` 检查**（**仅对像素坐标动作**生效，即调用携带数值坐标而非 `ref`；`ref` 语义动作由 UIA 在 handler 内部按最新控件位置解析或报 `stale_ref`，不因窗口微调阻断）：
     - 比较 `cur` 与 `beat.observedRect`：若 `|cur.X-obs.X| > tol || |cur.Y-obs.Y| > tol || |cur.W-obs.W| > tol || |cur.H-obs.H| > tol`（默认 `tol = 8` 物理像素，可用 `MACLAW_SKYDIVE_GEOMETRY_TOLERANCE_PX` 覆盖）→ 拒绝（日志注明 `subreason=geometry_changed`）。
     - 校验物理落点 `(px, py)` 落在 `cur` 内：`px >= cur.X && px < cur.X+cur.W && py >= cur.Y && py < cur.Y+cur.H`（天然支持多屏负坐标），越界 → 拒绝（日志注明 `subreason=outside_root`）。

**接缝**：`guiapp/skydive_scope.go`、`skydive_scope_windows.go`、`skydive_scope_other.go`、`skydive.go`、`skydive_wake.go`、`skydive_partial.go`。
**回滚**：沿用 `MACLAW_SKYDIVE_SCOPE=off`（或调大 `MACLAW_SKYDIVE_GEOMETRY_TOLERANCE_PX`）。
**测试**：`skydive_scope_test.go` 新增：窗口移动超 8px 拒绝像素点击、8px 内放行、窗口最小化拒绝、坐标越出窗口边界拒绝、多屏负坐标窗内点放行、`ref` 动作不受窗口微调 resize 阻塞；`skydive_v6_test.go` 补 handoff 透传 `observedRect` 单测。

---

### 2.3 N3a — 局部 ROI 效果检测 + 前台根切换补判（P1）

**上游做法**：NOCA `verification.py` 定义局部 `RegionChangedCondition` 与 `FocusVerificationCondition`，避免用全屏像素均值一刀切判断动作是否生效。

**本地设计**：
1. **保持既有签名兼容**：保留 `skydiveEffectVerdict(before, after skydiveFrame) string`（不破坏 `guiapp/skydive_effect_test.go:55,60`），新增 `skydiveEffectVerdictForCall(before, after skydiveFrame, call skydiveToolCall) string`，`skydive_wake.go:979` 改调后者。
2. **前台根句柄切换补判**：`skydiveFrame` 新增 `foregroundRoot uintptr`（在 `skydiveEffectCapture` 中顺手填 `skydiveForegroundRoot()`，单次系统调用耗时 < 1ms）。当 `before.foregroundRoot != 0 && after.foregroundRoot != 0 && before.foregroundRoot != after.foregroundRoot` 时，即使两窗尺寸完全相同且整窗均值差很小，也直接判 `skydiveEffectChanged`。
3. **局部 ROI 补判**（仅当整窗 `skydiveGridMeanAbsDiff < threshold` 且 `MACLAW_SKYDIVE_EFFECT_ROI != off` 时）：
   - 经 `skydiveCallPoint(call)` 获取物理落点 `(px, py, ok)`；仅当 `ok && before.meta.Width > 0 && before.meta.Height > 0` 且 `(px, py)` 在 `before.meta` 范围内时，映射到 64×36 网格坐标：
     `gx = (px - before.meta.OriginX) * skydiveDiffGridW / before.meta.Width`
     `gy = (py - before.meta.OriginY) * skydiveDiffGridH / before.meta.Height`
   - 取以 `(gx, gy)` 为中心的局部子网格（半宽 `rx = 4`、半高 `ry = 3`，即至多 9×7 格，钳位到 `[0, 64)×[0, 36)`，跳过被 `before.mask`/`after.mask` 排除的格），计算局部平均绝对亮度差 `roiMean`。
   - 若有效格数 > 0 且 `roiMean >= skydiveEffectROIThreshold`（默认 `3.5`，高于整窗阈值 `2.0` 以防局部单像素光标抖动误判），判 `skydiveEffectChanged`。

**接缝**：`guiapp/skydive_effect.go`、`guiapp/skydive_diff.go`（`skydiveFrame` 加字段）、`guiapp/skydive_wake.go:979`。
**回滚**：沿用 `MACLAW_SKYDIVE_EFFECT=off`；新增 `MACLAW_SKYDIVE_EFFECT_ROI=off` 单独关闭 ROI 补判。
**测试**：`skydive_effect_test.go` 新增：大窗中仅落点周边 3×3 格明显变化（整窗均值 `< 0.5`）→ ROI 判 `changed`；远离落点的无关闪烁 → 仍判 `unchanged`；同尺寸窗口切换（`foregroundRoot` 变化）→ 判 `changed`；无落点动作走原整窗逻辑。

---

### 2.4 N3b — 证据门控的完成核对（P1）

**上游做法**：NOCA `planner.py` `assess_task` 要求每个被判满足的 `RequirementOutcome` 必须附带非空 `evidence`，否则拒绝签发完成。

**本地设计**：
1. **提示词更新**：`skydiveCheckPrompt()`（`guiapp/skydive_wake.go:306`）在 JSON 示例中新增 `"evidence":""` 字段（要求：当 `done:true` 时，必须用不超过 30 字写出当前画面或最近成功步骤中**直接看到**的完成依据；若最后一步失败或无效果且画面未达标，必须设 `done:false`）。
2. **解析**：`skydiveCheckVerdict` 增加 `Evidence string`（经 `skydiveParseReason` 同口径脱敏+截断）；`parseSkydiveCheck` 提取 `evidence`（兼容别名 `proof`/`basis`）。
3. **代码层硬守卫**（`skydiveConsumeCheck`，`guiapp/skydive_wake.go:420-487`）：
   - 仅在核对判定 `done`（`verdict.Done || (verdict.ContinueSet && !verdict.Continue)`）且 `MACLAW_SKYDIVE_CHECK_EVIDENCE != off` 时检查矛盾红灯：
     - 锁内读取 `contradicted := skydiveRT.lastNoEffect || (len(skydiveRT.recentBeats) > 0 && !skydiveRT.recentBeats[len(skydiveRT.recentBeats)-1].ResultOK)`。
     - 若 `contradicted && verdict.Evidence == ""`：**拦截 disarm**，记诊断 `Phase: "check", CheckVerdict: "done_unverified"`（不存 `evidence` 原文，守住隐私口径），不弹“已完成” Toast、不调用 `skydiveDisarmWithReason`。
   - **兼容性保障**：无矛盾红灯时（包括现有全部核对单测、以及“画面本就已完成”的合法场景）维持原放行行为，零误伤；有红灯但模型明确给出非空 `evidence` 指出当前画面已满足时也允许放行，防死循环。

**接缝**：`guiapp/skydive_wake.go`（`skydiveCheckPrompt`、`parseSkydiveCheck`、`skydiveConsumeCheck`）。
**回滚**：`MACLAW_SKYDIVE_CHECK_EVIDENCE=off` 关硬守卫。
**测试**：`skydive_v6_test.go` 新增：`lastNoEffect=true` 且无 `evidence` 时 `done:true` 被拦截为 `done_unverified` 不 disarm；末步 `ResultOK=false` 且无 `evidence` 时被拦截；有红灯但给出非空 `evidence` 时放行；无红灯且无 `evidence` 时保持既有测试全部通过。

---

### 2.5 N4 — 动作参数保守修复与强校验（P1，小而美）

**上游做法**：NOCA `argument_repair.py` 只对声明类型为对象/数组/数值的字段做保守解析修复，拒绝 NaN/Inf/重复键，不猜自由文本，修复后仍走强校验。

**本地设计**：
1. **统一 JSON 保守解码**（`guiapp/skydive_dsl.go` + `guiapp/skydive_wake.go:650-658`）：
   - 新增 `skydiveDecodeActionPayloadMap(m map[string]interface{}) (skydiveActionPayload, bool)`，供 **3 处 JSON 入口共用**（`skydiveParseAction` 单对象、`skydiveParseActions` 数组 `[...]`、`skydiveParseEmbeddedJSONActions` 内嵌对象/数组）：
     - `x`/`y`/`delta_x`/`delta_y`：兼容 `float64`（仅有限数 `math.IsNaN/IsInf` 拒绝，四舍五入取整）与数字字符串（如 `"320"`、`"320.0"`）。
     - `args`：若模型将 `args` 编码为 JSON 字符串（首尾为 `{...}`），保守反序列化为 `map[string]interface{}`；非对象字符串忽略不猜。
     - `done`：复用 `skydiveCheckBool` 兼容 `"true"`/`1`。
2. **DSL 整数微容错**（`skydiveDSLInt`，`guiapp/skydive_dsl.go:228`）：
   - 剥离尾部逗号（如 `click 320, 240`），并兼容有限浮点数四舍五入（如 `click 320.0 240.0`），拒绝 `NaN`/`Inf`。
3. **入口参数校验**（`skydiveToolArgsValid`，`guiapp/skydive_wake.go:725-736`）：
   - 保持 `computer_type`/`computer_key` 现有非空校验。
   - `computer_click`：若携带像素坐标 `x`/`y`（视觉空间坐标），拒绝负值（`x < 0 || y < 0`）；注意**不校验**映射后的多屏物理坐标非负（多屏副屏物理坐标可为负）。
   - `computer_drag`：若携带像素坐标，拒绝负值，且起终点不得完全重合（`from_x == to_x && from_y == to_y`）。
   - `computer_scroll`：保留现状，不强制 `delta_x`/`delta_y` 非零（兼容 `skydive_dsl_test.go:84` 与 `cuHandleScroll` 默认值）。

**接缝**：`guiapp/skydive_dsl.go`、`guiapp/skydive_wake.go`。
**回滚**：`MACLAW_SKYDIVE_ARG_REPAIR=off` 关字符串解包/数字字符串修复。
**测试**：`skydive_dsl_test.go` 新增：单对象/数组/内嵌 JSON 中 `"x":"320"`、`320.5`、字符串化 `args` 修复成功；DSL `click 320, 240` 与 `click 320.0 240.0` 解析成功；负视觉坐标与零距离 drag 被 `skydiveToolArgsValid` 拦在派发前。

---

### 2.6 N5 — 局部截图裁剪放大 `zoom`（P1，高分屏精准度跃升）

**上游做法**：NOCA `visual_tools.py` `zoom_screenshot` 对已保存的原图做本地裁剪并 LANCZOS 放大（最大输出宽 1024/高 2048），返回精确映射；禁止二次 zoom、不改变桌面状态、最终点击仍须过新鲜度校验。

**开工前审计门（PR-4 第一步必须核实）**：
- 核实 `skydiveObserveForWake` 返回的 `image` 是否已按 `visionW × visionH` 降采样，以及能否在同拍内存里直接拿到**未降采样的全分辨率前台抓图**（如 `cuSession().LastObserve()` 原始截图字节）。若能拿到全分辨率原图，则把视觉空间 `(X, Y, W, H)` 映射到原图矩形裁剪放大（清晰度真正翻倍）；若原图已等于 `visionW × visionH`，仍可放大辅助小模型看清，但需在 PR-4 评审中写明收益上限。

**本地设计**：
1. **协议与语源限制**（仅视觉模式且有图时启用，**`partial` 语源禁用**）：
   - DSL 增加只读动词 `zoom X Y W H`（JSON 模式 `{"tool":"zoom","x":...,"y":...,"width":...,"height":...}`），坐标基于视觉空间 `[0, visionW) × [0, visionH)`。
   - `zoom` 不是会动前台的动作，不进 `skydiveCommitAction`，而在 `skydiveRunWakeBeat` / `skydiveRunVoiceBeatImpl` 中消费（`skydiveAskModel` 之后、`skydiveCommitBatch` 之前）。
2. **单拍执行闭环（每拍硬上限 1 次）**：
   - 首轮返回 `zoom X Y W H` 时：
     1. 校验 `W > 0 && H > 0`，钳位到 `[0, visionW] × [0, visionH]`（过小或越界退化为 `none`）。
     2. 内存中裁剪并按比例缩放到宽 ≤ 1024 / 高 ≤ 1024 的 PNG（不重新截屏、不碰桌面）。
     3. 复核 `beat.commitAllowed()` 且 `actorCtx.Err() == nil`（期间被新语音或屏幕变化打断则立刻作废）。
     4. **绕过 A5 参考图槽**：发起第二次模型调用时**不调用 `skydiveNoteModelImageSent`**、**不附带上一拍 `reference` 图**（防止裁剪图污染下一拍的 A5 参考图），且共享首轮剩余 deadline（剩余 < 3s 则放弃 zoom 直接结束本拍）。提示词明确禁止再次 zoom。
     5. 若二次返回仍为 `zoom`，硬判 `none`（防递归）。
     6. **代码层确定性坐标反算**：对二次返回的像素动作（`click`/`drag`/`scroll` 中的坐标），按公式反算回原视觉空间：`vx = X + round(cx * W / cropW)`、`vy = Y + round(cy * H / cropH)`（消除模型自己做浮点乘法的算术幻觉）；`ref` 动作不改坐标。
     7. 反算后的动作照常进 `skydiveCommitBatch` → `skydiveCommitAction`（过接管、N2 几何漂移、UIPI、N1 确认、N3a 效果检测全部闸门）。
3. **诊断**：`skydiveDiagEntry` 新增 `ZoomUsed bool`（可选），用于统计 zoom 触发率与落地成功率。

**接缝**：新增 `guiapp/skydive_zoom.go`（裁剪+坐标反算+专用二次调用）+ `guiapp/skydive_wake.go`（`skydiveRunVoiceBeatImpl` 与 `skydiveRunWakeBeat` 共用辅助 `skydiveResolveZoom`）。
**回滚**：`MACLAW_SKYDIVE_ZOOM=off`（关闭时提示词同步隐藏 `zoom` 动词）。
**测试**：新增 `guiapp/skydive_zoom_test.go`：裁剪与坐标反算精度、越界钳位、禁止二次 zoom、zoom 期间被新 partial 打断不提交、zoom 不污染 `lastModelImageHash`、`partial` 语源禁用 zoom。

---

### 2.7 N6 — 瞬时模型错误分级快重试（P2，可选）

**上游做法**：NOCA `budgets-and-audit.md` 对 HTTP 408/429/500/502/503/504 与连接超时在单次逻辑请求内做有限重试，且不重复消耗任务预算。

**本地设计**：
- 仅作用于 `voice` 与 `wake` 的 `skydiveCallModel`（**`partial` 与 `check` 永不重试**）。
- 新增 `skydiveIsTransientModelErr(err error) bool`：匹配 HTTP 429/502/503/504、EOF/connection reset/temporary network error；明确排除 `context.Canceled`、`context.DeadlineExceeded`、400/401/403/404。
- 命中且 `parent.Err() == nil`、且当前 `ctx` 剩余 deadline ≥ 5s 时，通过可替换接缝 `skydiveRetrySleepFn(ctx, delay)` 等待 500ms（响应 `ctx.Done()` 立刻返回），重试**至多 1 次**。
- 诊断口径：触发重试时记一条 `Phase: "model_retry"`；最终无论成功/失败只记一条 `Phase: "model"`（`ModelMs` 为整次逻辑调用总耗时），不重复记失败、不污染模型调用分母。

**接缝**：`guiapp/skydive_wake.go`（`skydiveCallModel` 内部，包裹实际请求调用）。
**回滚**：`MACLAW_SKYDIVE_MODEL_RETRY=off`。
**测试**：`skydive_v6_test.go` 新增：首调 503 + 次调成功不计 `modelFailures` 且仅 1 条 `Phase:"model"`；首调 401 不重试；剩余 deadline 不足 5s 不重试；等待期间被 `ctx` 取消立刻退出；`partial` 语源不触发重试。

---

## 3. PR 切片与实施顺序

| PR | 内容 | 优先级 | 前置 | 验收命令 / 关键验证 |
| --- | --- | --- | --- | --- |
| **PR-1** | **N1 审批状态绑定 + N2 窗口几何漂移/可见性预检（含 handoff 透传）** | P0 | 无 | `go test ./guiapp/ -run 'SkydiveConfirm\|SkydiveScope' -count=1` + `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` |
| **PR-2** | **N3a 局部 ROI 效果检测 + 前台根切换补判 + N3b 证据门控完成核对** | P1 | 无 | `go test ./guiapp/ -run 'SkydiveEffect\|SkydiveConsumeCheck\|SkydiveCheck' -count=1` |
| **PR-3** | **N4 动作参数保守修复（三处 JSON 统一 + DSL 微容错）与强校验** | P1 | 无 | `go test ./guiapp/ -run 'SkydiveDSL\|SkydiveParse\|SkydiveToolArgs' -count=1` |
| **PR-4** | **N5 局部截图裁剪放大 `zoom`（先关原图分辨率审计门）** | P1 | PR-1（确保 zoom 后点击受 N2 几何预检保护） | `go test ./guiapp/ -run 'SkydiveZoom' -count=1` + 高分屏小按钮手工实测 |
| **PR-5** | **N6 瞬时模型错误分级快重试** | P2 | 无 | `go test ./guiapp/ -run 'SkydiveModelRetry\|SkydiveCallModel' -count=1` |

顺序原则：先补 P0 安全与防误点护栏（N1/N2），再降误杀与防假完成（N3a/N3b），接着修解析损耗（N4），最后上唯一增加模型往返的精准定位能力（N5）与可选网络容错（N6）。每个 PR 独立可回滚，不破坏现行单决策者、注入锁、代次校验与隐私口径。

---

## 4. 可观测指标（均从诊断环直接计算）

- **N1 确认漂移拦截数**：`Phase:"commit"` 且 `Reason:"window_changed"` 来自确认放行的次数。
- **N2 几何漂移拦截率**：几何/最小化预检拒绝数 / 总坐标提交尝试数。
- **N3a 误杀下降**：`Phase:"effect"` 中 `Effect:"unchanged"` 占比及 `no_visible_effect` 触发 disarm 次数下降。
- **N3b 假完成拦截率**：`CheckVerdict:"done_unverified"` / `Phase:"check"` 总数。
- **N5 Zoom 有效率**：`ZoomUsed:true` 的提交成功率 vs 普通像素点击成功率。

---

## 5. 明确不借鉴项

| NOCA 机制 | 不借鉴原因 |
| --- | --- |
| OpenShell 沙箱 + Linux Landlock/seccomp（`_write_guard.py`） | Skydive 运行在用户本机 Windows/macOS Wails 进程内，无容器/Linux-only 运行时；跨进程沙箱会破坏低延迟与单二进制交付 |
| 独立 HTTPS Computer/Browser/Terminal Controllers（`:8000/:8001/:8002`） | 本地已有进程内 `corelib/computeruse` + `guiautomation`，拆成独立 HTTPS 服务会增加每拍延迟与证书/端口运维复杂度 |
| Planner → 并行 Executor DAG + SQLite 持久化任务状态机 | Skydive 定位是实时单步/短批语音闭环，复杂多步任务已通过 `escalate` 交回 MaClaw 主助手，不维护第二套规划器 |
| Context Compaction + `recall_context` 归档 | Skydive 使用有界内存环（`recentBeats` ≤ 12 条），无长上下文窗口膨胀问题 |
| NeMo Guardrails / 独立 Model Router | 属通用 LLM 路由层（`corelib`），非 Skydive 专属；若需接入应由 `corelib` 统一评审 |

---

## 6. 开工前确认点

1. **N2 拒绝原因码**：默认复用现有 `skydiveReasonWindowChanged`（不改 M5 穷举映射表），还是新增独立的 `window_geometry_changed`？
2. **N5 `zoom` 坐标换算**：默认采用 **Go 代码层确定性反算**（模型只需在放大图上标点），是否认可？
3. **实施范围**：按 PR-1 → PR-5 全量推进，还是先落地 P0+P1（PR-1 到 PR-4）？
