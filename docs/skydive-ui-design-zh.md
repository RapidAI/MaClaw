# Skydive UI 设计：分层混合，不隐藏主界面

> 状态：**仅设计，未改任何代码。** 本文档回答「Skydive 在 MaClaw GUI 上展示，还是隐藏主界面、只展示一个小的操作条/控件/区域」这一问题，并给出目标分层与补齐缺口的优先级。
> 事实口径：上游结论来自一手来源（OpenAI 开发者文档、MiniSkydive 仓库 README 与平台指南）；MaClaw 现状以当前代码为准（文件与常量见 §3），视觉细节以 `skydive-work-preview.html` / `skydive-rail-preview.html` 预览页为准，本轮未重新渲染预览页。
> 上游来源：[OpenAI Skydive 开发者文档](https://developers.openai.com/codex/features/skydive)、[OpenAI Help Center：Using Skydive on Mac and Windows](https://help.openai.com/en/articles/20001745-using-skydive-on-your-mac)、[MiniSkydive 仓库](https://github.com/MiG-NJU/MiniSkydive)、[MiniSkydive Windows 指南](https://github.com/MiG-NJU/MiniSkydive/blob/main/docs/windows.zh-CN.md)。

## 1. 结论

**不隐藏主界面。采用三层分工：入口与治理在 MaClaw GUI 内，执行反馈在独立置顶小窗口，动作落点在屏幕叠加层。**

「小操作条」是工作卡的**折叠态**，不是替代主窗口的唯一界面。两上游的共同点不是「隐藏宿主」，而是把执行反馈从宿主窗口里**独立出来**：宿主窗口被目标应用压住时，反馈仍然看得见。

| 层 | 归属 | 职责 | 交互性 |
|---|---|---|---|
| L0 入口与治理 | MaClaw 主窗口内（侧栏 + 面板） | 同意、开启/停止、诊断、错误、设置 | 可交互 |
| L1 工作 HUD | 独立无边框置顶小窗口 | 状态、波形、转写、动作字幕、停止提示 | 纯只读、点击穿透 |
| L2 屏幕叠加层 | 全屏穿透画布 / 光标圈 | 落点指示、指向标注、字幕（可选） | 默认纯只读、点击穿透；绘画模式为暂停派发的例外态，见 §5.3 |

## 2. 上游形态（只取形态，不照抄）

### 2.1 OpenAI Skydive：宿主内入口 + 屏幕叠加层

- 内置在 ChatGPT 桌面端：侧边栏 profile 旁的 Skydive 按钮；快捷键重开（Mac `⌃Space`、Windows 默认 `Ctrl+Shift+Space`）；设置在 Settings → Integrations → Skydive（模型速度、鼠标速度、自定义指令、记忆重置）。
- 语音模式实时看屏听麦，话没说完即可开始点击/输入/滚动；屏幕上可显示文字、标注、绘图。
- 工作时可打字追指令（文本框）；点波形 / Stop 停止，`Esc×2` 停止；移鼠标或在别的 app 打字即夺回控制，暂停后可恢复。
- 启示：**宿主不隐藏**，入口留在宿主内，叠加层负责「正在做什么」的可见性，文本框负责「工作时继续给指令」。

### 2.2 MiniSkydive：独立悬浮条 + 全屏穿透画布

- 独立 app：底部悬浮条（右侧 `⚙` 配置模型/协议、虚拟 AI 光标开关）；全屏 `WS_EX_LAYERED | WS_EX_TRANSPARENT` 画布承载墨迹、底部字幕与虚拟 AI 鼠标光标。
- `Esc` 打断 / 清除标注，`Esc×2` 暂停监听，`⌥Space` 显示/隐藏控制面板，`⌥D` 绘画模式；说「在屏幕上圈出这个按钮」做标注。
- 启示：「只剩一条悬浮条」成立的前提是**它本身就是唯一界面**。MaClaw 是多功能工作台，Skydive 只是其中一个并行 owner，不能照搬「只剩悬浮条」。

## 3. MaClaw 现状（已是三层雏形）

| 层 | 现状 | 代码落点 |
|---|---|---|
| L0 | 侧栏 Skydive 按钮 + 316px 面板：首次同意卡、开启中、功能说明、诊断面板、持久错误条；工作时面板自动关闭 | `guiapp/frontend/src/components/layout/SkydiveRailButton.tsx`（`PANEL_WIDTH = 316`，`pressed` 变 true 时 `setPanelOpen(false)`）；`guiapp/frontend/src/components/skydive/SkydiveDiagnosticsPanel.tsx` |
| L1 | 440×340 无边框置顶工作卡：`WS_EX_NOACTIVATE` + 点击穿透；以主窗口为中心居中，主窗口移动/缩放时防抖重定位；截屏时隐藏、截屏后恢复；只读显示 chip、波形、「你说的」、字幕、停止提示 | `guiapp/skydive_work_window.go`（`skydiveWorkCardWidth = 440`、`skydiveWorkCardHeight = 340`、`skydiveWorkOrigin`、`skydiveWorkPhaseVisible`：仅 `on`/`acting` 显示）；`guiapp/frontend/src/components/skydive/SkydiveWorkWindow.tsx` |
| L2 | 48px 光标落点圈：置顶、`WS_EX_TRANSPARENT`、`WS_EX_NOACTIVATE`，只在点击预览后出现 | `guiapp/skydive_circle.go`（`skydiveCircleWindowSize = 48`） |
| 控制 | 语音：说「停止」；确认用「确认」/「继续」，取消确认用「算了」（不是停止）；任务运行时可问进度与内容；侧栏再按一次停止。确认只走语音短语，没有点击通道 | `guiapp/skydive_confirm.go`（`skydiveConfirmWindow = 10s`，过期默认拒绝）；`guiapp/skydive_question.go`（进度问题本地回答、内容问题只读文本模型调用，不派发动作；仅在任务运行时触发） |

核实：`guiapp/skydive*.go` 中没有 `hideMainWindow` 调用——Skydive 路径从不隐藏主窗口，只隐藏工作卡本身（截屏缝与停止时）。

## 4. 为什么不隐藏主窗口

1. **主窗口不是纯壳。** 会话、编程任务、预览、设置、诊断都在里面；Skydive 是独立 `owner=skydive` 的并行回路，解除不取消当前聊天或编程任务（见 `docs/skydive-live-desktop-plan-zh.md`）。隐藏它等于丢状态，还要付出切回成本。伴读窗口的 `hideMainWindowForFileCompanion` 是单例伴读的专用语义，不可类比。
2. **隐藏不增加可见性。** 工作对象是别的 app 的前台窗口，主窗口本来就被压在后台；真正的问题是「看不见反馈」，置顶工作卡已经解决。
3. **工作卡的居中锚点就是主窗口。** `skydiveWorkOrigin` 以主窗口矩形为中心计算卡片位置；隐藏主窗口，卡片失去居中锚点。截屏自排除、焦点不抢、点击穿透本身与主窗口存亡无关，但居中锚点依赖主窗口。
4. **停止与诊断的回路在主窗口里。** 再按一次侧栏按钮停、诊断面板读错误。隐藏后异常停止只能靠语音，现场排障变难。

## 5. 目标设计

### 5.1 L0 入口与治理层（GUI 内，保持）

- 侧栏按钮 + 面板继续拥有：同意、开启、arming、诊断、错误（面板内持久条 + 面板外 toast）。
- 借 OpenAI：模型速度、鼠标速度、自定义指令、记忆重置落到 L0 面板或现有设置页，**不塞进 L1 工作卡**。这些属于配置项：新增 config 键必须同时加 `AppConfig` 字段与 `PatchConfigFields` case（白名单门禁，见 §7 已定 4）；其中鼠标速度开工前需确认作用域——只作用于 Skydive owner，还是共享的 computer_use 路径。
- 非目标：L0 面板不做工作时实时转写/字幕的第二套显示——工作态归 L1，面板在工作时关闭是既定契约。注意：工作时点侧栏按钮会**停止** Skydive（`onClick` 在 `pressed` 时先开面板再 `disarm`），所以 L0 面板不是工作态的文本入口；§7 已定 1 决定改用小输入窗，面板契约保持不变，若要把面板改成「工作时可重开且不停止」属于契约变更，本文不改。

### 5.2 L1 工作 HUD（独立小窗口，升级现有工作卡）

- 保持 440×340、点击穿透、只读、零交互、截屏时隐藏。
- **位置可选**：居中主窗口（现状）/ 跟随前台窗口 / 屏幕右上角。模式在 arm 时选定；「跟随前台窗口」下卡片位置**随前台窗口矩形实时跟踪**（不是 arm 时定位一次），重定位走与主窗口重定位相同的串行队列 + 150ms 防抖。前台变化正是截屏隐藏/恢复高发时刻：截屏隐藏期间的重定位无害——恢复时以逻辑 `skydiveWorkCardShown` 标记为准，不依赖重定位是否完成。数据源为前台窗口矩形探针：现有探针只给窗口标题/ID、不给矩形，G3 需新增矩形探针（如 Windows `GetWindowRect`），不复用 beat 作用域探针。
- **迷你条折叠态**：收成约 320×56 的小条（仅波形 + 状态 chip + 停止提示），给小窗口和演示场景用。这是「小的操作条」的正确落点——它是 L1 的形态，不是 L0 的替代。
- **确认待执行态**：语音源的 Enter/Delete 键动作被挂起等待语音确认的 10s 窗口内（破坏性输入直接拒绝，不挂起），L1 显示待确认动作摘要 + 倒计时；过期默认拒绝时显示「已取消」。当前 L1 对挂起**完全无可见提示**（无状态、无字幕），漏听就只能等过期被拒。通道：status payload 新增 pending-confirm 字段（工具/键摘要 + `expiresAt`），挂起、放行、取消、过期各 bump 一次 status；L1 以 `expiresAt` 起客户端倒计时，不做服务端周期推送。**过期 sweeper 必须显式实现**：当前过期只在下一句确认/取消短语到来时才被发现；过期、取消清字段并写一条诊断；放行除暂停例外外清字段、提交成功才写诊断；三条终态均不发 status，挂起侧同理只记诊断——status payload 根本没有 pending-confirm 字段。挂起时 arm 一个 `time.AfterFunc(剩余时长)` 到期清字段并 bump；放行与取消同样清字段并 bump。例外：放行在暂停会话时保留挂起（`skydive_confirm.go:144-148`，不消费），目标设计须保留该例外、不得无条件清字段。timer 句柄随 pending-confirm 一起持有：放行、取消、disarm、arm 重置、新挂起替换旧挂起时先 `Stop()` 旧 timer 再清字段；到期回调同样须校验 `skydiveRT.pendingConfirm` 仍是同一 pending 才清，避免残留 timer 迟发误清下一个 pending 或多 bump 一次。前端 `SkydiveStatusPayload`/`reduceSkydiveStatus` 需同步新增该字段处理，L1 渲染走同一 reducer。
- 迷你条与完整卡只在 arm 前由 L0 偏好决定，**arm 内不切换**（位置模式同理）：切换状态归 arm 时刻的偏好所有，不在运行中途换形态，避免与确认态/前台跟踪争夺状态。默认完整卡。

### 5.3 L2 屏幕叠加层（升级光标圈）

- 保留 48px 落点圈（环形位图、无文本渲染路径）；「指向 + 短标签」走**独立的标签窗口**，标签来自已有的动作字幕通道，不新增模型调用。
- 可选绘画标注（借 MiniSkydive `⌥D`）：仅在 arm 内、由语音/快捷键开关；墨迹走独立全屏穿透画布。**绘画模式期间 Skydive 暂停派发动作**（只聆听/标注），`Esc` 退出绘画并恢复派发——绘画需要临时捕获指针，与「全屏穿透、永不抢焦点」冲突，故绘画模式是明确的例外态，不是默认态。
- 硬约束不变：除绘画模式这一例外态外，全屏穿透、截图自排除、永不抢焦点。**标签窗口与绘画画布必须登记进截屏排除**（现有排除只隐藏光标圈 + 工作卡），否则会出现在模型看到的画面里。

### 5.4 控制通道

- 语音为主：说停止 / 确认 / 取消 / 追问 / 新指令。
- **文本指令入口（补 OpenAI 文本框能力）**：工作卡保持穿透，不能加文本框（会吃掉目标 app 的点击）。默认走全局快捷键唤起的小输入窗（类 MiniSkydive 的 `⌥Space` 控制面板），提交后焦点交还目标窗口、麦克风不中断；唤起快捷键的 chord 与停止快捷键同轮评估（见 §7 待拍板），窗口与焦点交还接缝可先行。切回主窗口用 L0 面板不是零成本的备选：工作时点按钮会停止（见 §5.1），要用它必须先改「面板工作时可重开且不停止」契约，§7 已定 1 决定改用小输入窗、面板契约保持不变。
- **停止三保险**：语音「停止」+ 侧栏再按一次 + 全局快捷键（对应 OpenAI 的 `Esc×2` / 重开快捷键）。语音停止已可用，快捷键补的是「手不方便 / 麦克风不可用 / 主窗口被压后台时侧栏不可达」场景。接入 vendored wails3 已有的 `GlobalShortcutManager`（`application.GlobalShortcut`，Windows 经 `RegisterHotKey` 派发，guiapp 目前未使用），arm 时注册、disarm 时按 chord `Unregister` 注销（不使用 `UnregisterAll`，避免注销本应用其它快捷键），不手写 Win32 `RegisterHotKey`。`Esc×2` 不是 chord，该 manager 表达不了——倾向放弃、改用 chord（见 §7 待拍板）。当前缺第三条。

## 6. 缺口与优先级

| # | 缺口 | 优先级 | 理由 |
|---|---|---|---|
| G1 | L1 确认待执行态（动作摘要 + 倒计时 + status pending-confirm 字段） | P0 | 确认已是安全门，视觉不可见等于靠猜；不补则确认率低、过期拒率高 |
| G2 | 停止第三保险（全局快捷键） | P0 | 主窗口被压后台时，侧栏按钮不可达，语音是唯一通道；接入已有 `GlobalShortcutManager` 成本低，chord / 失败提示 / `Esc×2` 去留待选 |
| G3 | L1 位置可选（跟随前台窗口 / 屏幕右上角） | P1 | 全屏目标 app 时居中主窗口的卡片会压住操作区 |
| G4 | 文本指令入口 | P1 | 工作时只能语音，OpenAI 已验证文本追指令是刚需；已由 §7 已定 1 定为小输入窗，焦点交还接缝待新建，chord 与停止快捷键同轮评估 |
| G5 | L1 迷你条折叠态 | P1 | 小窗口/演示场景的「小操作条」诉求；实现上是 L1 的尺寸/内容变体 |
| G6 | L2 指向 + 短标签、可选绘画标注（独立标签窗口/画布 + 截屏排除登记） | P2 | 锦上添花；需新窗口与排除登记，不是光标圈的顺手扩展 |
| G7 | L0 设置项（模型速度、鼠标速度、自定义指令、记忆重置） | P2 | 治理完善；不影响工作时反馈 |

## 7. 决策

### 已定（本文拍板，不再开放）

1. **文本指令入口 = 全局快捷键唤起的小输入窗**（G4）。切回主窗口用 L0 面板要先改「工作时点按钮会停止」的契约（见 §5.1），成本高于新建小窗口。焦点交还：现有无 Skydive 专用前台恢复接缝（`revealMainWindow` 只管主窗口），G4 实现时**新建**该接缝并以 §8 手工清单验收。唤起快捷键的 chord 与停止快捷键同轮评估，见待拍板；窗口与焦点交还接缝可先行。
2. **L1 位置默认 = 居中主窗口**（现状）。跟随前台窗口与屏幕右上角是 P1 升级选项，arm 前可选、arm 内不切换。
3. **迷你条默认 = 完整卡**；迷你条为 arm 前 L0 偏好，arm 内不切换（见 §5.2）。
4. **持久化机制分两类**：L1 偏好（位置模式、迷你条默认）走 localStorage（沿用 `maclaw:skydive-consent` 先例），不新增 Go 配置键；停止快捷键组合与 G7 设置项走 config 键，必须同时加 `AppConfig` 字段与 `PatchConfigFields` case——漏 case 会让 `check-main-ui-guards` prebuild 失败。

### 待拍板（1 阻塞 G2 开工，2 为 G7 本地项不阻塞其他缺口；G4 窗口与焦点交还接缝可先行）

1. 停止快捷键与 G4 输入窗快捷键各选哪个 chord 组合、注册失败（与目标 app 冲突）时给什么可见提示？是否放弃 `Esc×2`（`GlobalShortcutManager` 表达不了 chord 以外的双击序列，倾向放弃）。评估未定前 G2 不开工，G4 的快捷键触发随同轮评估。
2. 鼠标速度的作用域（G7 本地项，不阻塞其他缺口）：只作用于 Skydive owner，还是共享的 `computer_use` 路径？开工前确认。

## 8. 验收标准

- 工作时（`on`/`acting`）L1 始终可见且不抢焦点、不吃点击；主窗口被目标 app 完全遮挡时仍可见。手工清单：遮挡主窗口后说话，卡片不消失、不抢焦点。
- 截屏观察中 L1/L2 不出现在模型看到的画面里（沿用现有 capture seam 的隐藏/恢复）。新增标签窗口与绘画画布必须登记进 full 作用域排除（`skydiveCaptureExclusionEnter`，CAPTUREBLT/PrintWindow 才能拍到 layered 窗口；thumbnail 作用域只藏光标圈、不适用），并各补一条 full 作用域排除测试。
- 确认挂起期间 L1 显示动作摘要与倒计时；语音确认/取消/过期三条路径各有可见反馈。status pending-confirm 字段补单元测试（挂起/放行/取消/过期各 bump 一次；timer `Stop()` 覆盖放行/取消/disarm/arm 重置/新挂起替换旧挂起且不双 bump；到期回调同指针校验），并覆盖前端 reducer 与 L1 渲染。
- 全局快捷键停止在主窗口不可见时仍生效。手工清单：主窗口被目标 app 完全遮挡时按停止快捷键，Skydive 停止；组合注册失败时给出可见提示，不静默。
- G3 位置模式：手工清单——选「跟随前台窗口」arm 后切到另一前台窗口，卡片跟随且防抖下不抖动；选「屏幕右上角」时卡片不压住目标窗口顶部工具栏。
- G5 迷你条：arm 前选迷你条后 arm，卡片为约 320×56、仅波形 + chip + 停止提示；截屏隐藏仍生效。
- G7 设置：`PatchConfigFields` 往返测试——写入后读回一致；漏 case 时 prebuild 失败（门禁测试）。
- 文本指令（若走小输入窗）在提交后焦点回到目标窗口，Skydive 不丢麦克风。手工清单：输入窗打开→提交→目标窗口恢复前台且仍在聆听。chord 未定前此验收以调试入口或临时 chord 唤起，先行期可验窗口与焦点交还，chord 定案后复验一次。
- 解除后 L1/L2 全部消失，L0 面板恢复；当前聊天/编程任务不受影响（既定契约回归，沿用 `skydive_takeover_test.go` / `skydive_test.go` 现有回归）。

## 9. 评审修订记录

- v1（2026-12-22）：初版。
- v2（2026-12-22，独立评审修订；本条引用为 v2 旧编号，v3 已改为已定/待拍板分栏）：评审结论 ACCEPT WITH FIXES。修正：L0 面板工作时点开会停止、不是零成本文本入口（§5.1/§5.4/§7 Q1）；「跟随前台窗口」改为位置实时跟踪 + 串行队列/150ms 防抖、截屏隐藏期重定位无害（§5.2）；确认态补 status pending-confirm 通道（§5.2/§6 G1）；标签与绘画改独立窗口并登记截屏排除、绘画模式为暂停派发的例外态（§5.3/§6 G6）；验收标准逐条绑定测试或手工清单、新增停止快捷键决策 §7 Q4；措辞收窄 §4 第 3 条锚点表述、删除未证实的「带自己的光标」、§3 控制行区分确认取消短语与停止及问答仅在任务运行时触发。
- v3（2026-12-22，第二轮独立评审修订）：评审结论 ACCEPT WITH FIXES，v2 修复全部落地、无新矛盾。补：确认过期 sweeper（挂起时 `time.AfterFunc` 到期 bump，放行同样 bump）与前端 reducer/L1 渲染覆盖（§5.2/§8）；前台矩形探针为 G3 新增 plumbing（现有探针只给标题/ID）（§5.2）；持久化机制分两类拍板——L1 偏好走 localStorage、快捷键与 G7 走 config 键 + `PatchConfigFields` case（§5.1/§7 已定 4）；停止快捷键接入已有 `GlobalShortcutManager`（arm 注册/disarm 注销，`Esc×2` 倾向放弃）（§5.4/§6 G2）；§7 已定/待拍板分栏——文本入口、位置默认、迷你条默认本文拍板，唯一待拍板为停止快捷键组合；§8 补 G3/G5/G7 验收与快捷键手工清单；焦点交还明确为 G4 新建接缝。
- v4（2026-12-22，第三轮独立评审修订）：评审结论 ACCEPT WITH FIXES，v3 修复全部落地、无新矛盾。补：§5.1 修正「§7 已定 5」断裂引用为已定 4 并更正 `onClick` 实际顺序（先开面板再 `disarm`）；待拍板扩为停止 + G4 输入窗两个 chord，G4 窗口/焦点交还接缝可先行（§5.4/§6 G4/§7）；确认取消路径补 bump，四路径各 bump 一次（§5.2/§8）；sweeper timer 句柄归属与各终态 `Stop()` 规则（§5.2）；disarm 按 chord `Unregister`、不用 `UnregisterAll`（§5.4）；G6 验收限定 full 作用域截屏排除（§8）；§9 v2 条目标注旧编号。
- v5（2026-12-22，第四轮独立评审修订）：评审结论 ACCEPT WITH FIXES，v4 修复全部落地、无新矛盾。修正 §5.2 现状基线——过期/取消/放行都清 `pendingConfirm` 但都不发 status、挂起侧同理，保留暂停会话放行例外；补 timer `Stop()` 清单的 arm 重置与到期回调同指针校验、§8 补对应测试（§5.2/§8）；§6 G2 理由与 §7 待拍板标题范围对齐（1 阻塞 G2 开工、2 为 G7 本地项不阻塞其他缺口，G4 窗口与焦点交还接缝可先行）；§7 待拍板加 G7 鼠标速度作用域本地项；§8 G4 验收标注 chord 未定期以调试入口/临时 chord 唤起；§9 v2 条目「§4.3」改「§4 第 3 条」。
- v6（2026-12-22，第五轮独立评审修订）：评审结论 ACCEPT WITH FIXES（无 MAJOR），v5 修订全部落地、无新矛盾。文字对齐：§5.2 基线首句收紧（过期/取消清字段写诊断，放行除暂停例外外清字段、提交成功才写诊断）；§8 timer 测试枚举补 arm 重置/disarm `Stop()`；§9 v5 条目与最终 §7 待拍板标题逐字对齐。
