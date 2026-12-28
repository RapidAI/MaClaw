# Skydive 改进计划（对照 qybaihe/skyphone）

> 日期：2026-12-28。基线：本仓库 HEAD `a95515cb`（已落地 AnyDive A1–A14、MiniSkydive M1–M5、NVIDIA NOCA N1–N6）；对照仓库 [qybaihe/skyphone](https://github.com/qybaihe/skyphone) `main` 分支 HEAD `cb024df`（v0.3.2）。
> 评审口径：所有上游结论均来自 `qybaihe/skyphone` **源码阅读**（给出文件 + 符号），不采信 README 宣传语；所有本地缺口、接缝、锁状态与行号均以 `guiapp/skydive*.go` 逐行核实并去重。
> 与既有文档的关系：不重开 `docs/skydive-anydive-borrowing-plan-zh.md`、`docs/skydive-miniskydive-latest-borrowing-plan-zh.md`、`docs/skydive-noca-borrowing-plan-zh.md` 已落地的条目，只保留 `skyphone` 独有、本地确实缺口且与现行安全合同兼容的改进项。
> 状态：**已全量实施 PR-1 至 PR-3（S1、S2、S3、S4a、S4b）并完成验证。**
> - **验证结果（2026-12-28）**：
>   - `go test ./guiapp/ -run "Skydive" -count=1` 全量通过（`ok github.com/RapidAI/CodeClaw/guiapp 10.414s`）；
>   - `go test -race -v ./guiapp/ -run "TestSkydive(ScrollSpread|ScrollBoundary|ScrollGuard|DSLZoomAt|ZoomRectFromCenter|LabelHoldFor|GuideCircle|DSLPoint|ProtectedBlackFrame|Doctor|Outcome)" -count=1`：新增 10 项单测与 M5 穷举映射测试全量通过（0 data race）；
>   - `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` 通过（exit 0）；
>   - 前端 Vitest（`SkydiveDiagnosticsPanel.test.tsx` + `SkydiveLabelWindow.test.tsx`）6/6 通过。
>
> **第 1.1 版（2026-12-28 代码级自审修订，见 §7）**：
> - **S1 接缝重写**：初稿将 `scrollBlocked` 拦截放在 `skydiveCommitAction`（`skydive_wake.go:1089`）并读 `skydiveRT.frames` 判画面是否变化——但 `skydiveRT.frames` 仅由后台 diff ticker 写入，voice beat 期间可能陈旧或为空；且 `skydiveEffectRecord` 签名不接收 `afterFrame`。本版改为：**在 `skydiveCommitLocked` 抓完 `beforeFrame` 之后、`skydiveRegisterInjectedKeys`/`inFlightTools++`/`skydiveRunToolWithEntered` 之前**直接拿刚拍好的 `beforeFrame`（零额外抓屏、同源 64×36 网格与掩码）比对 `scrollBlockedFrame`；写熔断时保留 `skydiveEffectRecord` 原签名兼容既有单测，新增内部辅助 `skydiveRecordScrollBlock`；同时明确 S1 相对既有 `noEffectSigs` 的真实增量（按方向而非精确 `delta_y` 签名熔断、跨 observe round 保持 4s、且不递增 `noEffectStreak`）。
> - **S2 接缝补全**：核实 `skydive_dsl.go:84` 的 `skydiveNumericArgKeys` 与 `:189-205` 的显式 `0` 保留规则——`center_x`/`center_y` 须加入 `skydiveNumericArgKeys` 并按 `hasCX`/`hasCY` 显式写入（否则 `center_x: 0` 会被零值丢弃）；DSL `zoom_at` 直接产出 `Tool: "zoom"`，与既有 `skydiveResolveZoom`（`skydive_zoom.go:315`）及反递归守卫无缝复用；增加负坐标/越界中心点拒绝。
> - **S3 修复三处真实缺陷**：
>   1. 禁止复用 `skydivePreviewClick`（`skydive_circle.go:42` 会写 `actionAt` 污染 M2 监视清单守卫，并置位 `skydiveLandingSet` 导致下次刷新把红圈烧进截图），改为新增 `skydiveShowGuideCircle(x, y int, hold time.Duration)`，仅置位 `skydiveCirclePlaced` 接入截屏排除器并随 TTL 自动隐藏；
>   2. 补齐三套坐标空间转换：视觉坐标 → 物理像素（复用 `skydiveUIPIPixelPoint` / `MapVisionClick`）供 `skydiveShowGuideCircle`，物理像素 → DIP（经 `skydivePrimaryScreenSizeFn` 返回的 `scale`）供 `skydiveShowGuidanceLabel`（`win.SetPosition` 吃 DIP，`skydive_label.go:30,168`）；
>   3. 明确 `skydive_point` 绕过 `SendInput` 注入锁、Confirm 与 Takeover（`skydiveUIPIToolGated` 本身已为白名单，天然不拦截），但仍须过 `epoch`/`actorGen`/`observeGen` 与 N2 `skydiveScopeCheckReason`，且返回 `success = true` 避免 `skydiveRunWakeBeat` 误计 `noopStreak` 或误填 M2 `watchItems`。
> - **S4 落点收紧**：`skydiveFrameAllBlack` 阈值收紧为 `maxLuma <= 2`（避免暗色终端误报），并在 `skydiveCommitLocked` 的 `afterFrame` 处（`skydive_wake.go:1264`）调用以保留 `skydiveEffectVerdictForCall` 原签名不变；补齐每轮限频提示复位点（`skydiveResetMemoryLocked`）。

## 0. 定位差异与借鉴边界

`qybaihe/skyphone` 是面向 **Android 手机 / iOS 模拟器** 的云端桥接客户端（Rust 单二进制 CLI + Tauri 桌面端 + Android 独立 APK）：将设备画面经 scrcpy 零转码推流（WebRTC + H.264/HEVC + Opus）至 ChatGPT 官方云端 Skydive Realtime 引擎，并将云端下发的控制/标注指令落到本地 ADB / 无障碍服务执行，同时暴露本地 stdio MCP Server。

本地 `guiapp/skydive` 是 Wails/Go 进程内的**本机多模型（BYO LLM/VLM）实时语音桌面代理**（单决策者 `skydiveActorMu` + 注入锁 + 64×36 亮度差分 + 局部/定稿语音闭环 + A1–A14 / M1–M5 / N1–N6 护栏）。

两者架构与目标平台不同，**不照搬**其 WebRTC 推流、ChatGPT OAuth/Codex 登录复用、H.264 比特流解析、Android 独立 APK/LSPosed 及“无确认墙”策略；经过代码级自审去重与裁剪后，真正高价值、低风险、与现有安全合同同构的可借鉴点收敛为 **4 项内核改进（S1–S4）+ 1 项生态扩展方向（S5）**。

### 验收清单

| # | 验收项 | 判据 |
| --- | --- | --- |
| 1 | 每项可定位 | 同时给出上游文件 + 符号与本地 `file:line` |
| 2 | 不破坏现行安全合同 | 单决策者（`skydiveActorMu`）、注入锁、epoch/actorGen/observeGen 代次校验、来源白名单、租约、UIPI、N1/N2 窗口绑定与几何预检、暂停/停止闩、截屏排除器全部保留 |
| 3 | 接缝时刻写死 | 明确每个改动点在锁内/锁外、派发前/派发后、以及 `inFlightTools`/`injectedKeys` 的相对位置 |
| 4 | 穷举映射同步 | 凡新增 `skydiveReason*` 常量（当前共 28 个，`guiapp/skydive.go:88-117`），必须同步更新 `skydiveOutcomeForReason`（`guiapp/skydive_outcome.go`）及穷举单测 |
| 5 | 独立可回滚 | 每项给出环境变量回滚开关或“诊断-only”说明 |
| 6 | 明确不借鉴清单 | §6 给出明确不借项及理由，防止后续误引入过度设计或安全倒退 |

---

## 1. 结论摘要

| 级别 | 编号 | 借鉴项 | 上游证据（`qybaihe/skyphone`） | 本地现状（已核实） | 处置 |
| --- | --- | --- | --- | --- | --- |
| **P0/P1** | **S1** | **`computer_scroll` 空间分布门 + 同屏方向级短熔断** | `src/skydive/motion.rs`（`Frame::changed`、`Blocked` / `suppress`）、`android/.../input/ScrollFeedback.kt` | `guiapp/skydive_effect.go:180-202,228-265`：`computer_scroll` 仅看整窗均值差（易被局部视频/loading 骗过），且静态滚到底连试 2 次（尤其换不同 `delta_y` 绕过 `noEffectSigs`）即触发 `skydiveEffectDisarmStreak = 2` 误杀整轮会话 | **PR-1** |
| **P1** | **S2** | **N5 `zoom` 增加「中心点 + 语义档位」缩放语法** | `src/screenshot.rs`（`CropRequest::Zoom`、`ZoomSize`: `small=1/6, medium=1/3, large=1/2`） | `guiapp/skydive_zoom.go:315`、`guiapp/skydive_dsl.go:25-42`：仅支持 `zoom X Y W H` 矩形四参数，模型心算左上角与宽高易偏 | **PR-1** |
| **P1** | **S3** | **轻量「只指不点」引导动词 `skydive_point` + 标签按字数自适应 TTL** | `src/skydive/marks.rs`（只读指引不点击）、`android/.../marks/BoardMetrics.java`（`expiresAt`） | `guiapp/skydive_label.go:33` 固定 `skydiveLabelHold = 2600ms`；有点击圈与短标签、有人画画板，但无 AI 主动“只指不点”引导动词 | **PR-2** |
| **P2** | **S4** | **全黑/受保护帧轻量守卫 + 结构化启动自检（`doctor`）** | `src/adapt.rs`（静态页与受保护黑屏区分思路）、`src/doctor.rs`（`DoctorCheck { id, status, message, detail, fix }`） | `guiapp/skydive_effect.go:180` 对 `BitBlt` 全黑受保护窗可能误判 `unchanged` 进而 disarm；诊断环已有但缺启动前结构化体检 | **PR-2**（全黑帧） / **PR-3**（`doctor`） |
| **P3** | **S5** | **手机端控制生态复用（MCP 挂接，不进 `guiapp/skydive` 内核）** | `src/mcp.rs`（`list_notifications`、`tap_text`、`launch_app`、`screenshot`） | 本仓库无移动端控制能力 | 架构备忘（§3） |

---

## 2. 逐项详细设计

### 2.1 S1 — `computer_scroll` 空间分布门 + 同屏方向级短熔断（P0/P1）

**上游做法**：
- `src/skydive/motion.rs` 的 `Frame::changed` 在 40×56 亮度网格上，不仅要求变化像素数 `>= 44`，还要求变化跨 `columns.count_ones() >= 7 && rows.count_ones() >= 8`，明确注释 *"Require distributed changes. Ignore a small spinner, cursor or ticking clock."*；
- `Feedback::block` / `Feedback::suppress` 在滚动确认无变化后，对 `(direction, frame)` 设 4 秒临时熔断（`Blocked`），同屏同向后续滚动直接快速拒绝；画变或换向自动解除；
- **刻意不借**：`motion.rs` 里的“单次无变化自动减距重试”面向 Android 触摸滑动边缘手势避让，桌面鼠标滚轮不存在该问题，反而可能多滚过头并增加延迟，**不引入**。

**本地现状与既有 `noEffectSigs` 的增量边界**：
- `guiapp/skydive_wake.go:1089` 的 `skydiveNoEffectBlocked(sig, call.Local)` 已能拦住**完全相同参数签名**的重复动作，但它有两个盲区：
  1. `computer_scroll` 改了 `delta_y`（例如 `-300` → `-600`）或换了悬停点 `(x, y)` 就会生成新 `sig`，直接绕过 `noEffectSigs`；
  2. `noEffectSigs` 在下一轮 `observeRound` 清空，而 `noEffectStreak`（`guiapp/skydive_effect.go:258-265`）跨轮累计——模型滑到底多试一次不同幅度就会触发 `skydiveEffectDisarmStreak = 2` 直接 disarm 整轮会话。
- S1 的真实增量：**按方向归一化熔断 + 跨 observe round 保持 4 秒（画面未变时）+ 滚到底不递增 `noEffectStreak`**。

**本地设计**：
1. **空间分布门（仅作用于 `computer_scroll`，绝不作用于点击/输入）**：
   - 在 `guiapp/skydive_effect.go` 新增纯函数 `skydiveGridSpread(prev, next, prevMask, nextMask []byte) (changedCells, cols, rows int)`，按既有 `skydiveDiffLumTolerance`（`guiapp/skydive_diff.go:22`）统计 64×36 网格中非掩码变化格的列覆盖数（`uint64` 位图 `colsMask |= 1 << gx`）与行覆盖数（`uint64` 位图 `rowsMask |= 1 << gy`）。
   - 在 `skydiveEffectVerdictForCall`（`guiapp/skydive_effect.go:180`）中，当 `call.Tool == "computer_scroll"` 且 `foregroundRoot` 未变、整窗 `skydiveGridMeanAbsDiff >= threshold` 时：若 `skydiveScrollGuardEnabled()` 为真，额外要求 `cols >= skydiveScrollMinChangedCols`（默认 `8`）且 `rows >= skydiveScrollMinChangedRows`（默认 `6`）；不满足则判 `skydiveEffectUnchanged`。
   - **保护 N3a 不变式**：`computer_click` / `computer_type` / `computer_key` / `computer_drag` 完全走原路径，不进空间分布门，小复选框与输入框光标仍由局部 ROI 保护。
2. **方向归一化与状态字段**：
   - 新增 `skydiveScrollDirection(args map[string]interface{}) string`：先查显式字符串 `direction`（`"up"`/`"down"`/`"left"`/`"right"`），再按 `delta_x`/`delta_y`（兼容 `dx`/`dy`）主轴归为 `"up"`/`"down"`/`"left"`/`"right"`（全 0 返回 `""`）。
   - `skydiveRuntime`（`guiapp/skydive.go:253`）新增：
     ```go
     scrollBlockedDir   string
     scrollBlockedRoot  uintptr
     scrollBlockedFrame skydiveFrame
     scrollBlockedUntil time.Time
     ```
     在 `skydiveResetMemoryLocked()`（`guiapp/skydive_memory.go:187`）中清零。
3. **接缝时刻（零额外抓屏、无 `inFlightTools` / `injectedKeys` 泄漏）**：
   - **前置微调**：在 `skydiveCommitLocked`（`guiapp/skydive_wake.go:1200-1226`）中，把 `beforeFrame` 抓取提前到 `skydiveRegisterInjectedKeys` 与 `skydiveRT.inFlightTools++` **之前**（仍在 `skydiveRT.mu` 解锁态、UIPI 预检之后，原有锁语义完全不变）。
   - **拦截点（派发前、`beforeFrame` 刚抓好之后、`skydiveRegisterInjectedKeys` 之前）**：
     - 当 `skydiveScrollGuardEnabled() && call.Tool == "computer_scroll" && !call.Local` 时，调用 `skydiveScrollDirectionBlocked(call, beforeFrame)`：
       - 命中条件：`dir != ""`、`dir == scrollBlockedDir`、`skydiveNowFn().Before(scrollBlockedUntil)`、`beforeFrame.foregroundRoot != 0 && beforeFrame.foregroundRoot == scrollBlockedRoot`（若 `beforeFrame.foregroundRoot == 0` 则退回比较 `beat.foregroundRoot`），且 `beforeFrame` 与 `scrollBlockedFrame` 尺寸一致、未发生分布式变化（`!skydiveFrameScrollChanged(scrollBlockedFrame, beforeFrame)`）。
       - 命中：记诊断 `Phase:"commit", Reason:skydiveReasonScrollBlocked, Tool:"computer_scroll"`，直接返回 `("computer_scroll: refused, already at scroll boundary in direction " + dir, false, false, skydiveReasonScrollBlocked)`（**不进 `SendInput`、不增 `inFlightTools`、不触发 disarm**）。
       - 未命中（反方向、窗口切换、画面已变或超 4s）：清空 `scrollBlocked*` 并照常派发。
   - **写入点（派发后、`skydive_wake.go:1265`）**：
     - 保持 `skydiveEffectRecord(beat, call, sig, verdict)` 原签名不变（零破坏既有 `skydive_effect_test.go`），在 `skydiveEffectRecord` 内对 `skydiveScrollGuardEnabled() && call.Tool == "computer_scroll" && !call.Local && verdict == skydiveEffectUnchanged` 分支**跳过 `noEffectStreak++` 与 disarm**（仍记诊断与 `noEffectSigs[sig]++`）；并在 `skydive_wake.go:1268` 紧随其后调 `skydiveRecordScrollBlock(beat, call, verdict, afterFrame)` 写入/清空 `scrollBlocked*`（带 `beat.epoch` 复核）。
   - **wake 层 noop 豁免**：`skydiveCommitBatch` 沿用 M1 UIPI 的 `blocked` 标志口径（`reason == skydiveReasonUIPIBlocked || reason == skydiveReasonScrollBlocked` 不误增 `noopStreak`），避免滚到底被当成连续 noop 退避。
   - **常量与 M5 穷举映射**：`guiapp/skydive.go` 新增 `skydiveReasonScrollBlocked = "scroll_blocked"`（总常量 28→29）；`guiapp/skydive_outcome.go` 映射至 `"blocked"`，同步更新穷举单测。

**接缝**：`guiapp/skydive_effect.go`、`guiapp/skydive_wake.go:1200-1270`、`guiapp/skydive.go:115,253`、`guiapp/skydive_memory.go:187`、`guiapp/skydive_outcome.go`。
**回滚**：`MACLAW_SKYDIVE_SCROLL_GUARD=off` 关闭空间分布门与方向熔断（退回原 A2 逻辑）。
**测试**：`guiapp/skydive_effect_test.go` 新增：局部 5×5 高对比动画不骗过 scroll 空间分布门；全页滚动（≥8 列且 ≥6 行）判 `changed`；点击局部 ROI 不受分布门影响；scroll 到底后换不同 `delta_y` 同向滚动被 4s 熔断且不 disarm；反方向立即放行；`beforeFrame` 画面变化立即解除熔断；`call.Local == true` 豁免熔断；`skydive_outcome` 穷举测试通过。

---

### 2.2 S2 — N5 `zoom` 补齐「中心点 + 语义档位」缩放语法（P1）

**上游做法**：`src/screenshot.rs` 定义互斥的 `CropRequest::Rect { x, y, width, height }` 与 `CropRequest::Zoom { center_x, center_y, size }`，其中 `ZoomSize::divisor()` 将 `small` / `medium` / `large` 映射为屏幕尺寸的 `1/6` / `1/3` / `1/2`。

**本地现状核实**：
- `guiapp/skydive_zoom.go:315` 的 `skydiveResolveZoom` 按 `calls[0].Tool == "zoom"` 统一处理单次局部缩放并硬拦截二次 `zoom` 递归；
- `guiapp/skydive_dsl.go:84` 的 `skydiveNumericArgKeys` 控制 N4 嵌套 `args` 数值修复白名单，`:189-205` 通过 `_, hasX := m["x"]` 保留显式 `0` 坐标。

**本地设计**：
1. **语法与 JSON 扩展（纯增量，与 `x y w h` 互斥，统一产出 `Tool: "zoom"`）**：
   - **DSL**：新增 `zoom_at CX CY [small|medium|large]`（省略档位默认 `medium`），解析为 `skydiveToolCall{Tool: "zoom", Args: {"center_x": CX, "center_y": CY, "size": size}}`；既有 `zoom X Y W H` 保持不变。因为 `Tool` 仍为 `"zoom"`，白名单、N5 单次防递归（`followCalls[0].Tool == "zoom"`）与 `ZoomUsed` 诊断自动复用。
   - **JSON**：
     - `skydiveActionPayload` 新增 `CenterX int`、`CenterY int`、`Size string`；
     - `skydiveNumericArgKeys`（`guiapp/skydive_dsl.go:84`）追加 `"center_x", "center_y"`；
     - `skydiveDecodeActionPayloadMap` 参照 `:189-205` 的 `hasX`/`hasY` 方式显式检测 `_, hasCX := m["center_x"]`、`_, hasCY := m["center_y"]`，确保 `center_x: 0` 或 `center_y: 0` 不被零值吞掉；
     - 互斥校验：同时携带 `center_x`/`center_y` 与 `width`/`height` 时判非法返回 `none`。
2. **矩形换算（纯函数，放 `guiapp/skydive_zoom.go`）**：
   - 新增 `skydiveZoomRectFromCenter(cx, cy int, size string, visionW, visionH int) (skydiveRect, bool)`：
     - 校验 `visionW > 0 && visionH > 0 && cx >= 0 && cy >= 0 && cx < visionW && cy < visionH`（负坐标/越界直接拒绝，与 N4 一致）；
     - 档位除数：`""` / `"medium"` → `3`、`"small"` → `6`、`"large"` → `2`（其他字符串返回 `false`）；
     - `w = max(32, visionW/div)`、`h = max(32, visionH/div)`（不超过 `visionW`/`visionH`）；
     - `x = clamp(cx - w/2, 0, visionW - w)`、`y = clamp(cy - h/2, 0, visionH - h)`（贴边时平移保完整框尺寸，不裁成细条）。
   - `skydiveResolveZoom`（`guiapp/skydive_zoom.go:329-336`）优先检测 `center_x`/`center_y`，命中则调 `skydiveZoomRectFromCenter` 得到 `(x, y, w, h)`，否则走原有 `x, y, width, height` 解析；其余裁剪、放大、反算、A5 参考帧隔离与 15s 超时完全不变。
3. **提示词微调**：在视觉模式 DSL/JSON 提示词的 `zoom` 说明中补一句 `zoom_at CX CY small|medium|large`（推荐优先用中心点+档位）。

**接缝**：`guiapp/skydive_zoom.go`、`guiapp/skydive_dsl.go`、`guiapp/skydive_wake.go`（提示词行）。
**回滚**：沿用 `MACLAW_SKYDIVE_ZOOM=off`。
**测试**：`guiapp/skydive_dsl_test.go`（`zoom_at` 默认档位、三档位、`center_x=0` 显式零值、非法档位、JSON 与 `width/height` 互斥冲突拒绝）；`skydive_zoom` 单测覆盖居中、贴边平移、负坐标拒绝及反算坐标一致性。

---

### 2.3 S3 — 轻量「只指不点」引导动词 `skydive_point` + 标签按字数自适应 TTL（P1）

**上游做法**：
- `src/skydive/marks.rs`（`configure`）区分“只讲解/标注不点击”与物理操作；
- `android/.../marks/BoardMetrics.java`（`expiresAt`）按文本长度线性计算标签停留时间：`min(45_000L, 12_000L + length * 180L)`。

**本地现状与关键避坑核实**：
1. **`skydivePreviewClick` 不可直接复用**（`guiapp/skydive_circle.go:42-55`）：它会调用 `skydiveMarkActionTime()`（写 `skydiveRT.actionAt`，影响 M2 监视清单守卫与 diff 动作期窗口），且置位 `skydiveLandingSet = true`（导致 `skydiveStampLanding` 在下一次刷新截图中把红圈永久烧进发给模型的图片），并且本身没有自动隐藏定时器（靠点击后的 `skydiveApplyRefresh` 才隐藏）。
2. **三套坐标空间**：模型输出是视觉空间 `(vx, vy)`；圈窗 `skydivePlaceCircle` 吃物理像素 `(px, py)`；标签窗 `skydiveShowPointerLabel` 经 Wails3 `win.SetPosition` 吃 DIP `(dx, dy)`（`guiapp/skydive_label.go:30,168`）。
3. **白名单与安全合同**：`skydiveUIPIToolGated`（`guiapp/skydive_uipi.go:27-34`）已是显式白名单，天然不拦截 `skydive_point`；但 `skydiveCommitLocked` 里的 `skydiveTakeoverJudgeForBeat` 与 `skydiveConfirmGate` 默认覆盖所有进来的调用，须显式豁免只读指引。

**本地设计（不新建全屏矢量画布，零截屏自激风险）**：
1. **无副作用引导圈（`guiapp/skydive_circle.go`）**：
   - 新增 `skydiveShowGuideCircle(px, py int, hold time.Duration)`：
     - **不调 `skydiveMarkActionTime()`**、**不置位 `skydiveLandingSet`**；
     - 仅写 `skydiveLandingX = px`、`skydiveLandingY = py`、`skydiveCirclePlaced = true`（保持 `skydiveCircleScreenRect()` 与 `skydive_capture_exclusion.go` 截屏排除器完全生效）；
     - 调 `skydivePlaceCircle(px, py)` + `skydiveShowCircle()`，并挂一个带代次守卫的 `time.AfterFunc(hold, ...)` 到期后调用 `skydiveForgetPlacedCircle()` + `skydiveHideCircle()`（任何后续物理点击或 disarm 立即取消定时器并收起）。
2. **标签按字数自适应 TTL（`guiapp/skydive_label.go`）**：
   - 新增 `skydiveLabelHoldFor(text string, guidance bool) time.Duration`：
     - `guidance == false`（普通点击预览）：维持 `2600ms`；
     - `guidance == true`（只读指引）：`clamp(3000ms + utf8.RuneCountInString(text)*150ms, 3000ms, 12000ms)`。
   - 保持 `skydiveShowPointerLabel(x, y int, text string)` 原签名不变，新增 `skydiveShowGuidanceLabel(dipX, dipY int, text string) time.Duration`（返回实际 `hold` 供 `skydiveShowGuideCircle` 对齐超时）。
3. **只读引导动词 `skydive_point`（DSL 简写 `point X Y "说明"`）**：
   - **来源与校验**：仅允许 `voice` 与 `wake`（禁止 `partial` 防止半句乱闪）；`skydiveMovesForeground("skydive_point") == false`；`skydiveToolArgsValid` 要求非负视觉坐标 `(x, y)`。
   - **执行接缝（在 `skydiveCommitLocked` 内，独立只读快路径）**：
     - 仍走 `skydiveRT.mu` 下的 `suppressed` / `armed` / `epoch` / `actorGen` / `observeGen` / `lease` / `acceptanceDriving` 检查；
     - 仍走 `skydiveScopeCheckReason(beat, call)`（保证落点在当前观察的前台窗口内、窗口未最小化或几何漂移）；
     - **跳过** `skydiveTakeoverJudgeForBeat`、`skydiveConfirmGate`、`skydiveUIPICheck`、`skydiveInjectEnter/Leave`、`beforeFrame/afterFrame` 效果检测；
     - **坐标转换**：经 `skydiveUIPIPixelPoint(sess, call.Args, "x", "y")`（或复用同源 `sess.MapVisionClick`）得物理像素 `(px, py)`；再读 `_, _, scale, ok := skydivePrimaryScreenSizeFn()`（`scale <= 0` 回退 `1.0`）算 DIP `dx = round(px/scale), dy = round(py/scale)`；
     - 文本取 `call.Args["text"]` 或 `call.Say`（经 `skydiveParseSay` 脱敏，放宽只读说明上限至 60 rune），先调 `hold := skydiveShowGuidanceLabel(dx, dy, text)` 再调 `skydiveShowGuideCircle(px, py, hold)`；
     - 返回 `("pointed at ...", true, false, "")`：因 `success == true` 且 `skydiveMovesForeground == false`，`skydiveCommitLocked` 在 `:1275` 提前返回——**不递增 `actionCount`/`noVoiceActions`、不设 `taskActive`、不 bump `observeGen`**，但调用方仍把该拍视为已处理（不误增 `noopStreak`、不误入 M2 `watchItems`，并照常输出 `call.Say` 气泡）。
   - **不碰 A4 边界**：`guiapp/skydive_question.go` 保持纯文本只读回答不变。

**接缝**：`guiapp/skydive_circle.go`、`guiapp/skydive_label.go`、`guiapp/skydive_dsl.go`、`guiapp/skydive_wake.go`。
**回滚**：`MACLAW_SKYDIVE_POINT=off` 关 `skydive_point` 动词（默认开）；普通点击标签保持 `2600ms`。
**测试**：`guiapp/skydive_label_paint_test.go`（TTL 边界 3s/12s、普通点击维持 2.6s、guide circle 不写 `actionAt` 且不置位 `skydiveLandingSet` 且到期自动隐藏）；`guiapp/skydive_dsl_test.go`（`point X Y "文本"` 解析）；`skydive_wake` 单测验证 `skydive_point` 不调 `SendInput`、不被 Takeover/UIPI/Confirm 阻塞、越界被 scope 拒绝、`partial` 被白名单拒绝、多 DPI 缩放换算正确。

---

### 2.4 S4 — 全黑/受保护帧轻量守卫 + 结构化启动自检（`doctor`）（P2）

**上游做法**：
- `src/adapt.rs` 区分“受保护黑屏（`FLAG_SECURE`）”与“普通静态页”；
- `src/doctor.rs` 将所有前置条件收口为结构化 `DoctorCheck { id, status: ok|warn|fail, message, detail, fix }`，并对敏感字段强制脱敏。

**本地设计**：
1. **全黑/受保护帧守卫（S4a，~15 行，随 PR-2 落地）**：
   - 在 `guiapp/skydive_effect.go` 新增 `skydiveFrameAllBlack(pixels, mask []byte) bool`：遍历未掩码格，统计有效格数 `counted` 与最大亮度 `maxLuma`；仅当 `counted > 0 && maxLuma <= 2` 时返回 `true`（暗色主题终端/IDE 哪怕只有一行暗灰字，`maxLuma` 也远大于 2；DRM/UAC/受保护表面 `BitBlt` 全黑时 `maxLuma == 0`）。
   - **接缝（保持 `skydiveEffectVerdictForCall` 原签名不变）**：在 `skydive_wake.go:1264` 抓完 `afterFrame` 之后、调用 `skydiveEffectVerdictForCall` 之前：若 `skydiveFrameAllBlack(afterFrame.pixels, afterFrame.mask)` 为真，直接记诊断 `Phase:"effect", Tool:call.Tool, Effect:skydiveEffectUnknown, Reason:skydiveReasonProtectedFrame, ResultOK:true`，**不进 `noEffectStreak`**，并按每轮武装限频一次（`skydiveRT.protectedFrameNotified bool`，在 `skydiveResetMemoryLocked` 清零）弹 Toast「当前窗口受保护无法截屏，请手动操作」。
   - **常量与 M5 穷举映射**：`guiapp/skydive.go` 新增 `skydiveReasonProtectedFrame = "protected_black_frame"`，`guiapp/skydive_outcome.go` 映射至 `"blocked"`，同步更新穷举单测。
2. **结构化启动自检 `SkydiveDoctor()`（S4b，独立 PR-3）**：
   - 新增只读方法 `App.SkydiveDoctor() SkydiveDoctorReport`（**零副作用**：不写配置、不改 `asr_enabled`、不触发下载、不领取租约）：
     - `model_service`：模型服务是否配置、是否支持视觉（`ok` / `warn` 文本降级 / `fail` 未配置）；
     - `asr_ready`：ASR 开关与 SenseVoice 模型就绪态（`ok` / `warn` 开启时将自动补齐 / `fail`）；
     - `mic_available`：麦克风是否被助手语音占用；
     - `capture_permission`：Windows 前台裁剪 / macOS 辅助功能与录屏权限状态；
     - `uipi_foreground`：当前前台窗口完整性是否高于自身；
     - `stop_shortcut`：全局急停快捷键注册状态。
   - 每项返回 `{ id, status, message, fix }`，严禁携带 token、凭据、用户名路径或屏幕文本原文；前端 [SkydiveDiagnosticsPanel.tsx](file:///d:/workprj/aicoder/guiapp/frontend/src/components/skydive/SkydiveDiagnosticsPanel.tsx) 顶部直接渲染自检摘要条。

**接缝**：S4a 改 `guiapp/skydive_effect.go`、`guiapp/skydive_wake.go:1264`、`guiapp/skydive.go`、`guiapp/skydive_memory.go`、`guiapp/skydive_outcome.go`；S4b 新建 `guiapp/skydive_doctor.go` + `guiapp/skydive_doctor_test.go` + `SkydiveDiagnosticsPanel.tsx`。
**回滚**：S4a 沿用 `MACLAW_SKYDIVE_EFFECT=off`；S4b 纯只读诊断，无行为变更。
**测试**：`guiapp/skydive_effect_test.go`（全黑 `afterFrame` 走 `protected_black_frame` 且不计 `noEffectStreak`、暗色非全黑界面 `maxLuma=20` 不误触发、每轮仅提示一次）；`guiapp/skydive_doctor_test.go`（各检查项 `ok/warn/fail` + 零副作用断言）。

---

## 3. S5 生态扩展备忘（P3，不进 `guiapp/skydive` 内核）

若未来 MaClaw 需要让代理顺手控制 Android 手机（例如读取短信验证码/微信通知、在手机上点按钮），`skyphone` 的本地 stdio MCP Server（`src/mcp.rs`，**不依赖 ChatGPT 付费账号**）提供了现成且干净的边界：
- `list_notifications`：直接拉取通知栏结构化内容（比截屏翻通知栏快且稳）；
- `tap_text`：经 UIAutomator 按文本/描述点击；
- `launch_app`：内置常用中英文 App 别名映射；
- `screenshot`：支持 `center_x/center_y + small/medium/large` 裁剪放大。

**建议策略**：在 MaClaw MCP 层按需挂接或复用外部 `skyphone` MCP 能力，**不在 `guiapp` 内核里重写 scrcpy / ADB 协议栈**。

---

## 4. PR 切片与实施顺序

| PR | 内容 | 涉及文件 | 验收命令 |
| --- | --- | --- | --- |
| **PR-1** | **S1**（`computer_scroll` 空间分布门 + 4s 同屏方向熔断）+ **S2**（`zoom_at` 中心点语义缩放） | `guiapp/skydive_effect.go`、`skydive_wake.go`、`skydive.go`、`skydive_memory.go`、`skydive_outcome.go`、`skydive_zoom.go`、`skydive_dsl.go` + 对应 `*_test.go` | `go test -race ./guiapp/ -run 'Skydive' -count=1` + `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/` |
| **PR-2** | **S3**（`skydive_point` 只指不点引导动词 + 自适应标签 TTL + 无副作用引导圈）+ **S4a**（全黑/受保护帧守卫） | `guiapp/skydive_circle.go`、`skydive_label.go`、`skydive_dsl.go`、`skydive_wake.go`、`skydive_effect.go`、`skydive.go`、`skydive_memory.go`、`skydive_outcome.go` + 对应 `*_test.go` | 同上 + `SkydiveLabelWindow` 前端单测 |
| **PR-3** | **S4b**（`App.SkydiveDoctor()` 结构化自检 + 诊断面板顶部体检条） | `guiapp/skydive_doctor.go`（新建）、`guiapp/skydive_doctor_test.go`（新建）、`guiapp/frontend/src/components/skydive/SkydiveDiagnosticsPanel.tsx` | Go 单测 + 前端 Vitest + purego linux 构建 |

---

## 5. 可观测指标（均直接从现有诊断环算出）

- **滚动熔断命中率**：`Phase:"commit" && Reason:"scroll_blocked"` 条目数 / `Tool:"computer_scroll"` 总决策条目数；同步观察 `Reason:"no_visible_effect"` 导致的 disarm 次数是否下降。
- **语义缩放使用率**：沿用 N5 `zoom_used` 诊断字段，对比 `zoom_at` 上线前后二次调用后的点击成功率（`ResultOK == true && Effect == "changed"`）。
- **只读指引使用率与安全性**：`Tool:"skydive_point"` 条目数，且断言其路径下物理注入（`DispatchMs`）计数为 0。
- **受保护黑屏拦截数**：`Phase:"effect" && Reason:"protected_black_frame"` 条目数。

---

## 6. 明确不借鉴清单

| 不借项 | 上游位置 | 拒绝理由 |
| --- | --- | --- |
| 直连 ChatGPT 官方 Skydive WebRTC 协议 & Codex OAuth 导入 | `src/skydive/handshake.rs`、`src/auth.rs` | 强绑定第三方付费订阅与非公开协议，违背 MaClaw 本机多模型、可控的定位 |
| “无确认墙、无白名单、无限流”的放开策略 | `README.md`、`src/skydive/mod.rs` | 我们已有的接管检测（A1）、确认分级（A14/N1）、UIPI（M1）与 Policy 是核心安全护栏，绝不倒退 |
| `CaptionCoalescer` 66ms 流式标注合批 | `android/.../marks/CaptionCoalescer.java` | 本地 `skydiveAskModel` 为非流式完整返回，无 `begin/delta` 标注流，引入即死代码 |
| 桌面端滚动「减距重试」 | `src/skydive/motion.rs`（`Feedback::execute`） | 为 Android 触摸边缘手势避让设计；桌面鼠标滚轮重试易滚过头且徒增延迟 |
| 全屏矢量标注画布（一步到位） | `android/.../marks/Board.java` | 桌面端必须与 `skydive_capture_exclusion.go` 深度联动防截屏自激；S3 复用现有 circle+label 已覆盖主要“指给我看”场景 |
| H.264/HEVC 比特流黑屏解析与自适应码率 | `src/adapt.rs`（`BlankStreamDetector`）、`src/reconnect.rs`（`AdaptiveBitrate`） | 桌面端走本机 GDI/缩略图截屏，不经过视频编码推流 |
| Android 独立 APK & LSPosed `FLAG_SECURE` 绕过 | `android/.../lsposed/PrivacyModule.java` | 纯移动端方案，且绕过系统安全屏存在明显安全与合规风险 |
| `SessionHealthGuard` 3s 无障碍重连状态机（Windows 主路径） | `android/.../service/SessionHealthGuard.kt` | 面向 Android `AccessibilityService` 被杀自动 rebind；仅在未来强化 macOS 权限/热插拔麦克风抖动时作为可选参考 |

---

## 7. 评审修订记录

- **v1.1（2026-12-28 代码级自审修订）**：
  1. **F1（S1 接缝与帧新鲜度）**：将 `scrollBlocked` 拦截从 `skydiveCommitAction`（依赖可能陈旧的 `skydiveRT.frames`）移入 `skydiveCommitLocked`，在 `beforeFrame` 刚抓完后、`skydiveRegisterInjectedKeys`/`inFlightTools++` 之前直接比对 `beforeFrame`，零额外抓屏且无部分注册泄漏；保留 `skydiveEffectRecord` 原签名兼容既有单测；补齐 `skydiveCommitBatch` 的 `blocked` 标志透传以防误增 `noopStreak`。
  2. **F2（S2 显式零值与单工具名复用）**：补上 `skydiveNumericArgKeys` 追加 `"center_x", "center_y"` 与 `hasCX`/`hasCY` 显式零值保留；DSL `zoom_at` 统一产出 `Tool: "zoom"`，直接复用 `skydiveResolveZoom` 防递归逻辑。
  3. **F3（S3 `skydivePreviewClick` 副作用与坐标空间转换）**：发现 `skydivePreviewClick` 会写 `actionAt`、置位 `skydiveLandingSet` 且无自动隐藏定时器，改为新增无副作用 `skydiveShowGuideCircle`；补齐视觉像素 → 物理像素 → DIP 三段转换；显式写死 `skydive_point` 绕过 Takeover/Confirm/UIPI/注入锁但保留 `epoch` 与 N2 `scope` 校验。
  4. **F4（S4 全黑帧阈值与签名兼容）**：阈值收紧为 `maxLuma <= 2`，改在 `skydive_wake.go:1264` 拦截以保留 `skydiveEffectVerdictForCall` 原签名不变，补齐每轮限频标记在 `skydiveResetMemoryLocked` 中的复位点。
