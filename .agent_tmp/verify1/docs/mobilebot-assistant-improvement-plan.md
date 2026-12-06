# MaClaw Bot 移动端改进计划 —— 中间「助手」豆包化重构

> 目标客户端：**`mobilebot`（MaclawGo）** — 底栏中间即「助手」Tab（`app.dart:354-377` 的 `_CenterTabIcon` C 位圆盘）。
> 后端：Hub（`hub/internal/httpapi`）。端侧模型：`corelib/asr` / `corelib/tts/kokoro`。
> 本文所有结论均来自代码勘查，引用格式为 `文件:行号`。

---

## 0. 结论摘要

三条主线，全部以现有功能为基线做增量，不做推倒重来：

| 主线 | 一句话 | 最大杠杆（已存在、只需接线） |
| --- | --- | --- |
| **A. 中间助手豆包化** | 主会话 + 多个会话，侧滑会话列表，跨设备同步 | Hub 已有 `/api/mobile/search` SSE 端点（`router.go:998`），已支持 `delta`/`tool_call`/`tool_result` 流式与引用 |
| **B. 语音对讲** | 按住说话直接发送、可打断、跨会话多任务 | Bot 聊天页已有豆包式自动发送+朗读循环（`bot_chat_screen.dart:78`），只是没搬到中间助手 |
| **C. 端侧语音加速** | 手机端 ASR/TTS 跑满硬件 | Android 已具备 Q8 int8（i8mm/sdot）+ NEON 汇编核 + NNAPI NPU（`sensevoice_npu.go:29`）；缺 iOS 通路、遥测与可见性 |

**当前最影响「顺手」的三件事（按影响排序）**

1. **中间助手不是流式的**：`assistant_screen.dart:67-68` 固定 1.6s 轮询 `/api/mobile/agent/jobs`，一次回答要等整段跑完才出现。Hub 端 `mobile_handlers.go:3416` 的 `emit` 已经能吐 `delta` 增量，**客户端却没用**。
2. **没有会话概念**：`mobileAgentJobRecord`（`mobile_agent_jobs.go:37-64`）无 `session_id`，历史只在前端保留最近 20 条（`assistant_screen.dart:_history()`）。换设备、换 App 都丢。
3. **语音是「听写」不是「对讲」**：中间助手点麦克风 → 识别文本写进输入框 → 还要再点发送（`assistant_screen.dart:988-1000` + `chat_ui.dart:222-234`）。豆包式对讲在 Bot 聊天页有（`bot_chat_screen.dart:445`），但绑死在单个 Bot 上。

> **进度**：M1 流式（§5.2）、M2 会话（§5.3）、M3 对讲 + 会话内多任务（§5.4）已落地；**M4 端侧加速进行中**——M4a 遥测 + 诊断卡片 + 后端标签条、M4b-1 细粒度后端标签（可选导出）、M4b-2 硬件加速开关（自动 / CPU / NPU）、M4b-3 TTS 侧后端标签（可选导出 `VoiceTTSBackend`）与「同一个开关也管朗读」已落地（§5.5），M4b 余下（iOS 通路 / 真机数值）；**M5 收口**——M5-1 深链按 id 重新解析（§5.6）、M5-2 朗读不再半路截断（§5.7）、M5-3 空态统一、M5-4 实时转写（§5.8）已落地；M5 剩下的只有 M4 余下（iOS 通路 / 真机校准），那两件本机做不了。**M6 语音准备过程可见**——首屏下载进度条、「正在准备本地模型」、首次加速说明与「先用 CPU」指引（§5.9）已落地；收口三处也补完：引擎阶段回调的槽位归属、超时文案本地化、下载失败留「重试」且失败状态能清掉（§5.9 M6-4）。**M7 外部深链入口**——`maclaw://app/<路由>` 可以从外面把 App 叫到指定页面（房间 / 云端任务 / 远控任务 / 助手页），链接在 App 还没准备好时等它准备好，进程被杀后导航栈也恢复（§5.10）。

### 0.1 本计划的假设与待确认项

调查与写计划过程中，有三处是**我基于证据做的推断，不是你确认过的需求**，开工前请复核：

| 项 | 我的解读 | 依据 | 若不对则影响 |
| --- | --- | --- | --- |
| 「多个任务」 | ① 一条会话内可并发多个后台任务；② 语音可按「让张三 …」路由到指定 Bot/任务 | Bot 侧已有任务分配（`GET /api/v1/bots/assignments`）与队列（`bot_api.dart:1046`）；助手侧目前一个 job 对一轮问答 | §3.1 会话任务模型、§3.2.2 路由规则 |
| 「主会话」 | 固定置顶、不可删除的首个会话，作为默认落点 | 豆包式产品惯例 + 现有「助手」Tab 本身就是默认入口 | §3.1.1 主会话 id 与生命周期 |
| 「硬件加速」 | 手机端 ASR/TTS 跑满已有 NEON/SDOT/SMMLA/NNAPI 通路，而不是给聊天模型做端侧推理 | 你确认「加速的是手机端跑的语音识别，语音合成模型」；仓库内聊天模型无本地实现 | §3.4 全部内容 |

另有两处**需要在开工时实测/编译才能确认**，本计划标注为待验证而非既成事实：

- iOS Metal：`darwin || ios` 构建约束改完是否真能在 iOS 工具链编过、GPU 是否被选中，需真机验证
- 端侧 RTF / 首字延迟：仓库内无任何实测数据，所有数值目标均为**本计划提出的建议值**，M4 第一步先补遥测再校准

---

## 1. 现状基线

### 1.1 信息架构

底栏 5 个 Tab（`app.dart:394-401`、`:471-513`）：

| # | Tab | 路由 | 页面 |
| --- | --- | --- | --- |
| 1 | Bot | `/` | `BotsScreen` |
| 2 | 远控 | `/remote` | `RemoteScreen` |
| **3** | **助手（C 位）** | `/assistant` | `AssistantScreen` |
| 4 | 状态 | `/status` | `StatusScreen` |
| 5 | 我的 | `/account` | `AccountScreen` |

「助手」已用 `_CenterTabIcon`（`app.dart:354-377`）做了 44×44 圆盘标记，但**只是 Tab 图标装饰**，不是悬浮按钮，没有全局语音入口。

### 1.2 中间助手页现状

`features/assistant/assistant_screen.dart`（40KB），注释自述「免建 Bot 的直接问答（豆包式入口）」（`:55`）：

- 发送：`POST /api/mobile/agent/jobs` → 轮询 `GET /api/mobile/agent/jobs/{jobId}`，间隔 1600ms、期限 6m30s（`:67-68`、`:201-203`）
- 附件：`POST /api/mobile/documents/upload` → 轮询 upload task（1200ms）
- 语音：**仅听写**。`_dictate()` → 系统 ASR（`speech_to_text`）→ 文本写进 `_inputCtrl` → 用户再点发送；系统不可用回退本地 SenseVoice（`asr_fallback.dart`）
- 朗读：`speakReplyReadback`（`core/speech_readback.dart:24`），默认开启，可关
- 渲染：`_bubble` 自绘（`:950+`），**未复用** `core/chat_ui.dart` 已有的 `MessageBubble`

### 1.3 语音实现：同一能力散落三处

| 实现 | 位置 | 语义 | 使用方 |
| --- | --- | --- | --- |
| `ComposerDictation` | `core/dictation.dart:34` | 识别文本写入输入框 | **仅** `remote_task_screen.dart:129` |
| 助手页内联副本 | `assistant_screen.dart:360-540` | 识别文本写入输入框 | 中间助手 |
| Bot 页内联副本 | `bot_chat_screen.dart:242-460` | 识别即自动发送 + 朗读 + 重听 | Bot 聊天页 |

`core/dictation.dart:4-10` 的文件头已经写明「三份副本会漂移」是已知风险，但至今没收敛。

### 1.4 后端能力盘点（Hub `router.go`）

**已具备（客户端未用或用得不好）**

| 路由 | 行 | 能力 |
| --- | --- | --- |
| `POST /api/mobile/search` | 998 | **同一个端点同时覆盖两种模式**：请求体带 `async:true` → 入队后台 job（202 + `job_id`，`mobile_handlers.go:2803`）；否则走 **SSE 流式**（`mobile_handlers.go:2877` → `mobileStreamAgentSearchAnswer:3378`），事件含 `delta` 增量 + `tool_call`/`tool_result` + citations，`meta.tools` = web_search/web_fetch/skills/mcp/memory/files（`:3399-3402`） |
| `GET/PUT /api/mobile/agent/mcp` | 1023-1026 | 手机端 MCP 配置 + 健康检查 |
| `GET /api/mobile/agent/skills` | 1027 | 技能列表 / reseed |
| `GET/POST /api/mobile/agent/knowledge/*` | 1029-1030 | 知识库状态 / 导入 |

移动端 Agent 的**网络搜索已经通了**：`mobile_agent.go:41-96` 定义 `web_search`（query/max_results）与 `web_fetch`（url/max_chars）两个工具，`mobile_agent.go:252` 派发到 `mobileToolWebSearch`；`corelib/websearch/`（`search.go` 69KB、`strategy.go` 48KB、`fetch.go` 44KB）提供多引擎、Chrome 渲染抓取、Hub 镜像下载。**手机上没有任何入口告诉用户「这条答案是搜来的」**。

**缺失**

- 无 `/api/mobile/agent/sessions` 之类的会话接口 → 多会话无处落地
- `mobileAgentJobRecord`（`mobile_agent_jobs.go:37-64`）无 `session_id`
- `mobile_agent_jobs.go:16` 的设计注释写明「short→sync SSE；long→后台 job」，**SSE 只用在 search 侧，job 侧仍只有轮询**

### 1.5 端侧语音硬件加速：EXISTS / MISSING

**EXISTS（比预期强很多）**

- Q8 量化 int8 矩阵核：`corelib/embedding/tensor` 的 q8p 路径，桌面 `avx512`/`avxvnni`/`avx2`，ARM `i8mm`/`sdot`（`q8pTileX2I8MM`、`quantX2RowNEON`）
- Kokoro ARM64 手写汇编核：`corelib/tts/kokoro/kernels_arm64.s`（19KB）、`dot_strided_fma4_dispatch_arm64.go`、`conv_fused_amd64.s`、`fastmath.go` 自实现 sin/exp/tanh 绕开 libm
- SenseVoice NNAPI NPU：`corelib/asr/sensevoice_npu.go:29-31` 把整个 SAN-M encoder + CTC argmax 编译成**一张 NNAPI 图**，带编译产物缓存（`nnapi.CacheDir` + `svNPUCacheToken()`），失败自动回落 Go 核
- NNAPI 运行时自带：`corelib/npu/nnapi/`（`compile_android.go` 25KB、`eval.go`、`session.go`、`builder.go`、`wire.go`），`dl_android.go` 为 `//go:build android && cgo`
- **TTS 侧也有 NPU 通路，但只覆盖编码器**：`corelib/tts/kokoro/albert_npu.go:48` 把 PL-BERT 文本编码器编译成 NNAPI 图（带缓存与数值自检 `albertNPUSelfCheck`），而 `corelib/tts/kokoro/model.go:22` 明确写着「The vocoder stays on CPU」——声码器仍是 CPU，Kokoro 的 SIMD 核只在 `android + arm64` 生效（`corelib/tts/kokoro/ops.go:504`）
- 大核调度：`mobilebot/native/perfcpus/perfcpus.go` 读 `/sys/devices/system/cpu/cpu*/cpu_capacity`，把 GOMAXPROCS 压到大核数
- 移动端 FFI 已内置手写 ARM64 优化：`mobilebot/native/voiceffi/main.go` 文件头逐条列出 int8×int8 SDOT（骁龙 855+）、SMMLA（8 Gen 1/8 Elite）、GEMM 化 1×1 conv、NEON 4 通道 dot、float32 自实现三角函数等

**MISSING**

| 缺口 | 证据 | 影响 |
| --- | --- | --- |
| **iOS 完全没有本地语音引擎** | `core/native_voice.dart:87-91` `probe()` 在 `!Platform.isAndroid || isOhos` 时直接返回「no bundled voice library on this platform」；`tool/build_voice.cmd` 只出 Android NDK 的 `arm64-v8a`/`x86_64` | iOS 有系统级语音输入/输出（`core/platform.dart:14`、`:19` 的 `supportsVoiceInput/Output` 含 `Platform.isIOS`），但**没有本地 SenseVoice / Kokoro** |
| **Metal 路径在 iOS 上不可达** | `corelib/tts/kokoro/metal_darwin.go:1` 与 `corelib/asr/sensevoice_metal_darwin.go:1` 均为 `//go:build darwin`；Go 的 `GOOS=ios` 不匹配 `darwin` | 即使补出 iOS .so，也只会命中 `metal_other.go` 空实现 |
| 32 位 Android（armeabi-v7a）跳过 | `build_voice.cmd` 注释「kokoro simd kernels only exist for arm64/amd64」 | 老机型无本地引擎 |
| **零性能遥测** | 无 RTF、无首字延迟、无分阶段耗时；`perfcpus` 只调 `GOMAXPROCS`，不测量不上报 | 加速效果不可见，无法定位瓶颈 |
| NPU/ISA 状态对用户不可见 | 只有环境变量 `MACLAW_SENSEVOICE_NPU`/`MACLAW_Q8P_ISA` 能关；UI 不显示当前后端 | 加速与否全靠猜 |
| **ASR 与 TTS 被一把全局锁串行** | `native/voiceffi/main.go` 的 `mu sync.Mutex` 包住全部导出函数 | 对讲时无法「边播边听」，无法打断；`voice_engine.dart:495` 的 45s 转写超时会独占语音 worker 45 秒 |
| 模型体积 | `core/voice_assets.dart:26-29`：kokoro 主模型 + 6 个音色包 + SenseVoice Q8 GGUF，合计约 330MB | 首次启动需后台下载 |

### 1.6 视觉资产与调性冲突

- WorkBuddy 参考：`.workbuddy/ui-mockup/workbench-mockup.html`（桌面工作台）。语法 = 冷钢蓝 `#2f6fbc` + 近白冷灰底 + **发丝描边代替阴影** + **选中项用 3px 左侧蓝轨**（非填充高亮）+ 4px 间距栅格 + 8/10/14px 圆角
- mobilebot 现有 token（`core/theme.dart`）：seed `#5B8DEF`、primary `#2F5BD8`/`#9DB7F5`、canvas `#F6F7FB`/`#0E1116`、Inter 字体、间距 4–24、圆角 10/14/18/24
- 可直接复用的豆包式组件：`chat_ui.dart:14` `MessageBubble`（助手侧为**无气泡平铺正文**、仅用户侧填充气泡）、`chat_ui.dart:95` `ChatComposer`、`features/remote/remote_task_screen.dart:2702-2743` `_AssistantTurn`（左侧头像 + 可折叠思考块 + 产出卡片）、`core/ui_kit.dart` 的 `AppBadge`/`EmptyState`/`SkeletonList`
- 吉祥物：`guiapp/petpack/bundled/{clawmate,ragdoll,mini-claw,focus-claw,dev-claw}/native/` 已备齐 **idle / listening / speaking / thinking / quiet / done / alert** 七种状态 × 5 套皮肤 —— 正好是对讲界面需要的全部状态
- ⚠️ **调性冲突**：`PRODUCT.md` 明列反例「soft consumer-app whimsy」「no emoji-heavy UI」。本计划取豆包的**布局与交互语法**（会话抽屉、头像、留白、卡片化产出），不取其消费级配色与拟物动效；保留钢蓝 + 发丝描边 + 左侧蓝轨的产品语言

---

## 2. 目标体验

### 2.1 中间助手（豆包式）

~~~text
┌─────────────────────────────────┐
│ ☰  助手                     ⋯   │  ← 顶栏：左滑出会话抽屉，右上进入设置
├─────────────────────────────────┤
│                                 │
│         （主会话：一条连续流）      │  ← 主会话永远在首位，新会话置顶后归位
│                                 │
│  [助手头像] 正文按 Markdown 流式渲染 │
│             ▸ 思考过程（可折叠）      │
│             ▸ 引用来源（3 条）        │  ← 网络搜索可见
│             ▸ 产出文件卡片            │
├─────────────────────────────────┤
│ ＋ 📎                    🎤  ↑   │  ← 🎤 长按对讲
└─────────────────────────────────┘
~~~

- **主会话**：默认落点，永久保留，不删除
- **多个会话**：侧滑抽屉（豆包式）列出历史会话，支持新建 / 切换 / 重命名 / 删除；会话状态由 Hub 持有，手机与桌面同源
- **会话内多任务**：一条会话内可并发多个后台任务（如「查一下 X 并总结」「同时把 Y 发给张三」），任务卡片挂在会话流里，可单独取消/查看

### 2.2 语音对讲（不是听写）

| 能力 | 交互 | 现状 |
| --- | --- | --- |
| 按住说话 | 长按 🎤 起录，**松手直接发送**，不落输入框 | 无（现在是点击→文字→再点发送） |
| 松手发送 | 松手即提交，文本不经过输入框 | 无 |
| 上滑取消 | 上滑手势取消本轮，提示「松开取消」 | 无 |
| 打断 | TTS 朗读中再次按住 → 立即停止朗读并开始录音 | 无 |
| 全双工 | ASR 与 TTS 并行，不再互斥 | 无（FFI 全局锁） |
| 多任务 | 语音可路由到当前会话或指定 Bot/任务 | 无（`bot_chat_screen.dart:537` 只重听同一个 Bot） |

### 2.3 网络搜索

- 助手回复内标注「已联网检索」，展开可见引用标题 + 域名 + 摘要
- 语音回答时也播报来源（「根据 XX 的报道…」）
- 搜索开关与引擎在「我的 → 模型与搜索」里

---

## 3. 改进计划

### 3.1 【P0】中间助手豆包化：主会话 + 多会话

**3.1.1 Hub 新增会话层**

| 新增路由 | 用途 |
| --- | --- |
| `GET /api/mobile/agent/sessions` | 列出会话（含主会话、首条摘要、更新时间、进行中任务数） |
| `POST /api/mobile/agent/sessions` | 新建会话 |
| `PATCH /api/mobile/agent/sessions/{id}` | 重命名 / 置顶 / 归档 |
| `DELETE /api/mobile/agent/sessions/{id}` | 删除（非主会话） |
| `GET /api/mobile/agent/sessions/{id}/messages` | 分页拉历史消息 |
| `GET /api/mobile/agent/sessions/{id}/tasks` | 会话内后台任务列表 |

改动点：

- `mobileAgentJobRecord`（`mobile_agent_jobs.go:37-64`）增加 `SessionID string`
- `mobileAgentJobCreateRequest`（`:66-72`）增加 `session_id`、`client_title`
- 新增 `hub/internal/httpapi/mobile_agent_sessions.go`；持久化沿用 Hub 既有 store（`hub/internal/httpapi/data/mobile-agent/` 下已有 `state/store.db`）
- 主会话固定 id（如 `main`），首轮自动创建，不可删除
- 旧数据兼容：无 `session_id` 的历史 job 归入主会话

**3.1.2 客户端**

- 新增 `mobilebot/lib/features/assistant/session_store.dart`：会话列表 provider + 本地镜像缓存（离线可读列表）
- `AssistantScreen` 由「单条消息列表」改为「会话容器 + 当前会话流」
- 新增侧滑抽屉 `SessionDrawer`：会话列表 + 新建按钮 + 搜索
- 顶栏左侧汉堡 → 开抽屉；标题显示当前会话名
- 改造 `app.dart:394-401`：助手仍是 C 位，但顶栏可下拉/左滑出抽屉（豆包式在 ChatGPT/Doubao 里都是抽屉，不是独立 Tab）

**验收**

- 主会话 + 至少 5 个子会话可创建、切换、重命名、删除、重启后仍在
- 同一账号在手机与桌面看到同一份会话列表
- 切会话时进行中的任务不丢，后台继续跑

---

### 3.2 【P0】语音对讲引擎（多任务 + 可打断）

**3.2.1 先收敛，再扩展（消除三份副本）**

把 `core/dictation.dart` 的 `ComposerDictation` 提升为唯一的语音会话控制器 `core/voice_session.dart`，新增：

- `VoiceSessionMode { dictation, talk }` —— 保留听写语义（供远控/文档等场景），新增对讲语义
- `VoiceSessionController`：统一持有代次、看门狗、引擎回退、录音、状态回调
- 三个调用方全部改用它，删除 `assistant_screen.dart:360-540` 与 `bot_chat_screen.dart:242-460` 的内联副本

> 依据 `core/dictation.dart:4-10` 的既有判断：不先收敛就做对讲，会出现第四份副本。

**3.2.2 对讲交互**

- 新增 `core/voice_talk.dart`：长按手势 → 录音 → 松手提交；上滑取消
- 手势识别放 `core/voice_talk.dart`，UI 由 `chat_ui.dart` 的 `ChatComposer` 承接（新增 `onTalkStart/onTalkEnd/onTalkCancel`）
- **打断**：TTS 播放中按住 🎤 → `VoiceEngine.stopSpeaking()` 立即停 → 起录；朗读侧新增 `bargeIn` 语义（现有 `stopSpeaking()` 已具备基础，需在播放期间感知）
- **多任务路由**：语音提交目标 = 当前会话；若当前会话内存在运行中的 Bot 任务，按前缀规则（「让张三 …」）路由到对应 Bot/任务，其余进当前会话
- 语音会话状态用 `guiapp/petpack` 的 `listening/speaking/thinking` 三态贴图或等效动画，作为助手头像状态

**3.2.3 ASR/TTS 并行（对讲的前提）**

- `native/voiceffi/main.go`：把单把 `mu` 拆成**两把锁**——`muTTS` / `muASR`，模型各自 `SetUnloadDelay(0)` 常驻
- `corelib/tts.Manager` 与 `corelib/asr.Manager` 本就独立，拆锁无副作用
- `core/voice_worker.dart`：目前是**单个常驻 isolate**（`voice_engine.dart` 注释「one resident worker isolate」），需扩为 ASR worker + TTS worker 两个，否则 Dart 侧仍会串行

**验收**

- 按住说话松手即发送，输入框不落文本
- 朗读中按住可立即打断并开始录音
- 一条会话内可并行 3 个后台任务，语音可指定路由

---

### 3.3 【P0】网络搜索与工具可见性

- **接线**：中间助手改用 `POST /api/mobile/search` 的 **SSE 分支**（`mobile_handlers.go:3378` `mobileStreamAgentSearchAnswer`），而非轮询 `/api/mobile/agent/jobs`
  - 一次性拿到：`delta` 令牌增量、`tool_call`/`tool_result` 过程、citations、`meta.tools` 全量工具面
  - **同一个端点即可覆盖长任务**：请求体带 `async:true` 时 Hub 返回 202 + `job_id` 并入队后台 job（`mobile_handlers.go:2803-2830`），客户端展示任务卡片并继续轮询 `/api/mobile/agent/jobs/{jobId}`
- **搜索可见**：复用 `remote_task_screen.dart:2702` 的 `_AssistantTurn` 结构，加「已联网检索 · 3 个来源」折叠块，列出标题/域名/摘要
- **语音播报**：朗读文本在有引用时追加来源前缀
- **降级**：Hub 侧 `mobileRunAgentLoop` 已有 core-agent → legacy 双路（`mobile_agent.go:126-131`），web 工具不可用时给出明确说明而不是静默

**验收**

- 回答首字 **目标** < 1s 上屏（对比现状：整段跑完才出；该阈值需按实际链路压测校准）
- 「今天上海天气」这类问题能命中 `web_search` 且界面标注来源
- 网络不可用时明确提示「未联网，仅基于模型知识」

---

### 3.4 【P1】端侧语音模型硬件加速

**3.4.1 iOS 通路（最大缺口）**

| 改动 | 文件 | 说明 |
| --- | --- | --- |
| Metal 打通 iOS | `corelib/tts/kokoro/metal_darwin.go:1`、`corelib/asr/sensevoice_metal_darwin.go:1` | 约束改 `//go:build darwin || ios`，配套 `metal_other.go` 改 `//go:build !darwin && !ios`；iOS 侧 Metal 的 `MTLCreateSystemDefaultDevice` 需在真机可用。**注意**：Go 的 `GOOS=ios` 与 `darwin` 是不同构建目标，改完必须在 iOS 工具链上实编译验证（本地无法只靠改约束确认） |
| 产出 iOS 静态库 | 新增 `mobilebot/tool/build_voice_ios.sh` | `-buildmode=c-archive` → XCFramework，产物进 `mobilebot/ios/Runner/` |
| Dart 侧放开平台 | `core/native_voice.dart:39` | `usable` 从「仅 Android」改为「Android 或 iOS」，需新增 iOS 导出符号探测（`_requiredExports` 同构） |
| iOS 大核调度 | 新增 iOS 侧 `perfcpus` 等价 | iOS 无 `cpu_capacity`，改用 `sysctlbyname("hw.ncpu")` + `hw.perflevel0.physicalcpu`（Apple Silicon 有性能核/能效核两级） |

**3.4.2 Android 补齐**

- armeabi-v7a：`build_voice.cmd` 现因「kokoro simd kernels only exist for arm64/amd64」跳过；需在 `kernels_arm64.s` 之外补 v7 通用路径，或明确在 UI 标注「32 位机型走系统识别」
- NPU 首次编译的冷启动：`sensevoice_npu.go` 有编译缓存，但首次编译是一次性停顿，需在设置页显示「NPU 图编译中」并允许用户选择「等待加速」或「先用 CPU」 | ✅ **M6-2 / M6-3 已落地一半**（§5.9）：界面分开说「正在准备本地模型…」，设置页给了「先用 CPU」的指引；**把图编译挪到后台线程**那一问没做（要真机才验证得了）
- NNAPI 图编译放到**后台线程**，不阻塞 ASR 首次就绪

**3.4.3 性能遥测（✅ M4a 已落地，见 §5.5）**

新增 `mobilebot/lib/core/voice_metrics.dart`，在 **Dart 侧**围着 FFI 调用测量（Go 的导出符号是冻结的，不能为了报时再加导出）：

| 指标 | 用途 |
| --- | --- |
| ASR RTF（实时率 = **推理耗时 / 音频时长**） | 判断是否达实时：RTF < 1 表示引擎跟得上说话的语速。**建议阈值（待实测校准）**：>0.5 视为不合格，目标 <0.3 |
| ASR 推理耗时（音频结束→文本可用） | 体感直接来源。实测口径 = FFI 调用往返，**不含模型加载** |
| TTS 合成就绪（提交→第一段音频**就绪**） | 对讲体感。注意是「就绪」不是「出声」——播放器还要晚一拍 |
| TTS 合成速度（字符/秒） | 决定是否需要分段预合成 |
| 当前后端标签 | 让加速可见。✅ **M4b-1 已落地**：Go 侧新增 `VoiceASRBackend` 可选导出（Dart 侧 try/catch 查找，旧 .so 仍可用），标签取自**已加载**模型：`npu` / `metal` / `cpu-i8mm` / `cpu-sdot` / `cpu-avx2` / `cpu` |

本轮落地：**数据只落本地**（SharedPreferences `mobilebot.voice.metrics`，保留最近 40 条），在**语音设置页的「诊断」卡片**里展示——不是计划原文写的独立「我的 → 诊断」页，数据全是语音相关的，另开一页反而更绕。不做遥测上传：后端没有契约，且语音内容涉隐私。参照 `corelib/agentruntime/metrics.go:46-47` 的 `FirstTokenMilliseconds` 形状。

**3.4.4 开关与可见性**

- 「我的 → 语音」：**识别引擎**（系统 / 本地）与**合成引擎**（系统 / Kokoro）✅ 已有（`voice.asr.engine` / `voice.tts.engine` 偏好键）；**硬件加速**开关 ✅ **M4b-2 已落地**（自动 / CPU / NPU）：Go 侧原来用 `os.Getenv("MACLAW_SENSEVOICE_NPU")` 读**进程环境**，App 改不了、导出符号又冻结，所以偏好改走**文件**（模型旁边的 `<model>.hwaccel`，见 §5.5）；**实时转写** ✅ **M5-4 已落地**（§5.8）：「我的 → 语音」里加一个开关（默认开），**助手页**按住说话时识别出的文字**实时显示在聊天区**（用户气泡原地更新），关掉就退回输入框上方那行细状态。**只有系统识别有 partial**——本地 SenseVoice 是录完再转写，这条路上开关没有东西可显示
- 当前后端标签常驻显示在助手页顶部 ✅ 已落地：**App 级**（系统识别 / 本地识别 · Kokoro / 系统音色）+ **细粒度**（M4b-1 的可选导出：「本地识别 · npu」），且**仅在 `NativeVoice.usable` 为真时渲染**（设备根本没有本地引擎时，这条标签只是废话）

**验收（阈值是本计划提出的目标值，需在 M4 第一步实测后校准）**

- iOS 打包后本地识别可用，**目标** RTF < 0.3（**待实测校准**）
- Android 高端机命中 NPU，中端机命中 `i8mm`（**M4b，待真机验证**）
- 语音设置页的「诊断」卡片能看到 ASR 的实时率 / 推理耗时、TTS 的合成就绪 / 合成速度与当前后端 ✅ **M4a 已落地**

---

### 3.5 【P1】流式与性能

| 现状 | 目标 | 改动 |
| --- | --- | --- |
| 助手 1.6s 轮询 job（`assistant_screen.dart:67`） | SSE 增量 | 改用 `/api/mobile/search` SSE（3.3） |
| 助手无 token 流 | 首字 < 1s | 同上 |
| Bot 页 20s journal 长轮询 + 1.6s run 轮询（`bot_chat_controller.dart:227-233`） | 保持长轮询但缩短感知延迟 | 保留 `wait=20`（Hub 侧一次最多挂 ~25s），仅把 run 轮询在有 `delta` 时降频 |
| 附件上传 1.2s 轮询 | 事件化 | 复用现有 `PATCH /api/mobile/documents/upload/{taskId}/result` |
| 首屏模型下载无进度 | 可见 | `voiceEngine.downloadProgress`（`voice_engine.dart:85`）已在，但只在设置页显示；改为助手页顶部一条进度条 | ✅ **M6-1 已落地**（§5.9） |

---

### 3.6 【P1】视觉体系：WorkBuddy 语法 + 豆包布局

**保留（mobilebot 现有 token）**：seed `#5B8DEF`、primary `#2F5BD8`/`#9DB7F5`、canvas `#F6F7FB`/`#0E1116`、Inter、圆角 10/14/18/24、间距 4–24。

**引入（WorkBuddy 语法）**

- 选中项用 **3px 左侧蓝轨 + 白卡**，不用整块填充高亮
- **发丝描边代替阴影**（现有卡片已是 elevation 0 + 描边，保持）
- 会话抽屉：标题 15/600、正文 13.5/600、元信息 12、标签 10px；圆角 8（卡片）/ 10（容器）/ 999（胶囊）
- 主色沿用产品钢蓝系（WorkBuddy 的 `#2f6fbc` 与 mobilebot 的 `#2F5BD8` 同族，无需换色）

**新增（豆包式组件）**

| 组件 | 落点 | 复用 |
| --- | --- | --- |
| `SessionDrawer` | `features/assistant/session_drawer.dart` | 新建（参考 `features/remote/history_rows.dart` 的行样式） |
| `ConversationHeader` | `features/assistant/` | 新建 |
| `AssistantTurn` | `core/chat_ui.dart` | **从 `remote_task_screen.dart:2703` 提取**（左侧 30px 圆角方头像 + `auto_awesome` 图标 + 可折叠思考块 + 产出卡片） |
| `CitationBlock` | `core/chat_ui.dart` | 新建 |
| `TaskCard` | `core/ui_kit.dart` | 新建（会话内后台任务） |
| `VoiceOrb` | `core/chat_ui.dart` | 新建；对讲中的大圆麦克风 + 波形，使用 `guiapp/petpack` 的 listening/speaking 贴图或等效动画 |

**统一**

- `assistant_screen.dart:950+` 的自绘 `_bubble` → 改用 `chat_ui.dart` 的 `MessageBubble`（助手侧无气泡平铺正文，用户侧填充气泡），与 Bot 页统一
- 深浅色双主题对齐（当前 `app.dart:49-50` 未设 `themeMode`，跟随系统，保持）

**验收**

- 助手页与 Bot 聊天页的气泡、间距、字号完全一致
- 会话抽屉在深浅色下都通过 WCAG AA

---

### 3.7 【P2】顺手度与工程治理

| 项 | 现状 | 动作 |
| --- | --- | --- |
| 语音三副本 | `dictation.dart` + 两份内联 | 收敛为 `core/voice_session.dart`（3.2.1） |
| 空态不统一 | `app.dart` 用裸 `CircularProgressIndicator`；助手页/Bot 页各自手绘空态 | ✅ **M5-3 已落地**（§5.8）：新增 `SkeletonList`（列表）/ `SkeletonMessages`（聊天）/ `AppLoading`（单块等待）三个共享件；Bot 页空态改用 `EmptyState`（头像走 `leading` 插槽） |
| 深链依赖 `state.extra` | `app.dart:157-183`、`:184-222`、`:223-271` 进程重启后退化为错误页 | 改为按 id 重新解析 ✅ **M5-1 已落地**（§5.6；Bot 路由本来就这么做） |
| `flutter_tts` 进程级通道争用 | `core/speech_readback.dart:76-240` 用 `Expando` 打补丁 | 对讲上线后优先走 Kokoro（自有 FFI，无通道争用），系统 TTS 降级为备选 |
| 朗读有损 | `core/speech_text.dart` 480 字摘要 / 1200 硬上限 | 对讲场景改为分段流式朗读（`voice_engine.dart` 的 `speakSegments` 已支持分段预合成） ✅ **M5-2 已落地**（§5.7：语音回合整段朗读 + 「继续」接着念） |
| 测试 | 现有 40 个测试文件（`assistant_voice_test.dart`、`dictation_status_test.dart` 等） | 新增：会话持久化、SSE 解析、对讲手势状态机、RTF 指标 |

---

## 4. 接口契约

### 4.1 新增：会话

~~~http
GET  /api/mobile/agent/sessions
→ { "sessions": [ { "id":"main","title":"新对话","primary":true,"updated_at":"...","active_tasks":0 } ] }

POST /api/mobile/agent/sessions
→ 201 { "id":"s_xxx","title":"..." }

PATCH  /api/mobile/agent/sessions/{id}          # rename / pin / archive
DELETE /api/mobile/agent/sessions/{id}
GET   /api/mobile/agent/sessions/{id}/messages?after=&limit=
GET   /api/mobile/agent/sessions/{id}/tasks
~~~

### 4.2 变更：job 携带会话

~~~json
POST /api/mobile/agent/jobs
{ "query":"...", "session_id":"s_xxx", "messages":[...], "document_id":"..." }
→ 202 { "job_id":"...", "session_id":"s_xxx" }
~~~

### 4.3 复用：SSE 搜索（不改协议）

~~~text
POST /api/mobile/search      Accept: text/event-stream
event: delta         { "text":"..." }        # 令牌增量
event: tool_call    { "id","name","arguments" }
event: tool_result  { "id","name","result" }
event: done         { "answer","citations","request_id","agent":true }
~~~

---

## 5. 里程碑

| 阶段 | 内容 | 交付物 | 依赖 |
| --- | --- | --- | --- |
| **M0 地基** | 语音三副本收敛为 `voice_session.dart`；FFI 锁拆分；bot chat 改用新控制器 | 行为等价重构 ✅ 已落地 | — |
| **M1 流式** | 助手改 SSE；思考块、引用块、工具过程上屏 ✅ 已落地 | 助手页首字 < 1s（阈值待实测） | Hub SSE 已具备 |
| **M2 会话** | Hub 会话接口 + 客户端会话抽屉 + 多会话切换 ✅ 已落地 | 主会话 + N 子会话 | M1 |
| **M3 对讲** | 长按说话、松手发送、上滑取消、打断、并行 ASR/TTS、宠物三态 ✅ 已落地 | 对讲可用 + 会话内多任务可单独取消 | M0 |
| **M4 加速** | M4a 遥测 + 诊断卡片 + 后端标签条 ✅；M4b-1 细粒度后端标签（可选导出 `VoiceASRBackend`）✅；M4b-2 硬件加速开关（自动 / CPU / NPU）✅；M4b-3 TTS 侧后端标签（可选导出 `VoiceTTSBackend`）+ 同一个开关也管朗读 ✅；M4b 余下：iOS 通路 / Metal ios 约束 | iOS 本地识别可用 | 独立，可并行 |
| **M5 收口** | 视觉统一（`MessageBubble` 收敛、抽屉/卡片定稿）✅ 随 M2/M3 落地；深链修复 ✅ **M5-1**（按 id 重新解析）；朗读有损 ✅ **M5-2**（语音回合整段朗读 + 「继续」接着念）；空态统一 ✅ **M5-3**；实时转写 ✅ **M5-4** | 可发版（剩下的 iOS 通路 / 真机校准本机做不了） | M1–M4 |
| **M6 可见性** | 语音准备过程可见：首屏下载进度条 ✅ **M6-1**（§3.5）、加载模型与识别分开说 ✅ **M6-2**、首次加速说明与「先用 CPU」指引 ✅ **M6-3**（§3.4.2）、失败可重试 + 超时说人话 ✅ **M6-4**（§5.9） | 用户知道引擎在干什么 | M5 |
| **M7 外部入口** | 外部深链入口：`maclaw://` scheme + Android intent-filter + 链接按 id 落页 + 状态恢复 ✅ 已落地（§5.10） | 外面点链接能把 App 叫到那个页面 | M5 |

建议 **M0 → M1 → M2 → M3** 串行（都碰语音/助手主链路），**M4 可与 M1–M3 并行**（独立的原生层工作）。

### 5.1 M0 实施记录（已落地）

**改动面**

- 新增 `lib/core/voice_session.dart`：`VoiceSessionController`（会话代次 / 看门狗 / 引擎回退 / 录音 / 电平 / 状态文案）、`VoiceSessionMode{dictation,talk}`、`VoiceSessionSink`（`onPreview` / `onTurnText` / `onEmptyTurn` / `onTurnFailed`）、`ComposerVoiceSink`、`ComposerDictation`、`DictationMessages`。
- 删除 `lib/core/dictation.dart`（原三副本之一，已无引用）。
- `assistant_screen.dart`：删掉页内听写副本，改用控制器（听写模式）。
- `bot_chat_screen.dart`：删掉页内两份实现（输入框听写 + 语音助手），改用同一控制器；输入框麦克风 = 听写模式，语音助手 = 对话模式，切换只换 `mode` 与 `sink`，不重开麦克风。
- `remote_task_screen.dart`：继续用 `ComposerDictation`（未改行为）。
- `native/voiceffi/main.go`：全局 `mu` 拆成 `muTTS` / `muASR` / `muErr`（仅内部锁，**导出符号一个没动**——`jniLibs` 的 .so 是 gitignored 本地产物，Dart 侧 `_requiredExports` 8 个符号必须原样）。

**两种模式的差别只有两处**：什么结束一轮（听写 = 第一个非空词；对话 = finalResult 或终态），以及空轮意味着什么（听写 = 提示「没听清」；对话 = 安静地再听一轮）。这是 `bot_chat_screen.dart` 能同时承载两种交互的关键。

**行为差异清单（刻意为之，逐条可追）**

| # | 差异 | 原行为 | 现在 | 理由 |
| --- | --- | --- | --- | --- |
| 1 | 听写收口后聆听态 | 卡在「聆听中」，要再点一次 | 收口即清 | 计划里唯一预告过的改动 |
| 2 | 对话模式「插话」提前结束本轮 | **按代码路径推断**（未在真机复现）：`_noteListenCallback()` 加代后，后续结果/终态回调全被 `listenCallbackStillCurrent` 拒掉，已听到的词不会发出；空轮也不重听 | 听到的词照发；空轮重听 | 原路径读起来是坏的，不修则对讲不可用 |
| 3 | 转写失败提示 | bot 页「语音识别失败」 | 「语音识别失败：{引擎原话}」 | 与助手页统一，能区分「模型加载失败」和「没开麦」 |
| 4 | 音频太短 | 助手页报时长，bot 页报「没听清」 | 保持各页原措辞（`DictationMessages.tooShortWith` 可选） | 措辞归页面，不强行统一 |
| 5 | 对话模式系统识别 | 只试一次 on-device | on-device 被拒后自动改用默认识别器 | 控制器统一为「先端上、失败再默认」 |
| 6 | 「本地还占着麦」防御守卫（bot 页 `_localDictate`） | 显式检查并报错 | 由控制器的 `listening`/`_busy` 守卫取代 | 同一处只会有一场会话 |

**未修（留给 M1/M3）**：听写路径在首个非空识别词后 `_retire()`，后续 partial 被丢弃、终态状态被忽略——「识别词可能被截断为首个 partial」在三页共有。控制器保留了原语义，M0 不改。

**验证**：`flutter analyze` 无 issue；新增 `test/voice_session_test.dart`（14 例，覆盖两种模式的收口/空轮/插话/丢弃/无副作用）；`flutter test` 全量通过（M0 落地时 407 例）。

### 5.2 M1 实施记录（已落地）

**改动面**

- 新增 `features/assistant/assistant_sse.dart`：SSE 帧解析（纯函数）+ 事件模型（`AssistantMeta` / `AssistantToolCall` / `AssistantToolResult` / `AssistantDelta` / `AssistantDone` / `AssistantError`）+ `SearchSource`。未知事件名返回 null，坏 JSON 不炸一轮。
- 新增 `features/assistant/assistant_sources.dart`：可折叠的来源块（`SourceRow` + `AssistantSources`），标题/域名/摘要，点击打开链接；发丝描边、无阴影、无 emoji，守产品钢蓝语言。
- `features/assistant/assistant_api.dart`：新增 `streamAnswer()`（`POST /api/mobile/search` + `stream:true`），沿用 `remote_api.dart` 的既有读法（裸 HttpClient + `text/event-stream` 校验 + 行式帧读取）；新增 `AssistantTurnSource` 接口与 `assistantTurnProvider`（可注入，便于测试）。
- `features/assistant/assistant_screen.dart`：`_send` 改走 `_runTurn`（SSE 消费）；保留 `_runJobTurn`（旧 Hub 无流式路由时回退到 job 端点）；消息模型加 `sources` / `error`；回答下方渲染工具过程折叠块 + 来源块；无来源时明说「未联网，仅基于模型知识」；朗读时带一句来源前缀。
- 新增文案（4 个 arb）：`asstSourcesTitle` / `asstNoWeb` / `asstToolCalled` / `asstThinkingTitle` / `asstSpeakSources`。

**Hub 侧零改动**：`/api/mobile/search` 的 SSE 分支（`mobile_handlers.go:2877` → `mobileStreamAgentSearchAnswer`）本来就是 `meta → tool_call/tool_result → delta → done`，只是手机端一直没接。

**顺手修掉的一个既有缺陷**：助手页 `dispose()` 里用了 `ref.read(voiceEngineProvider)`（widget 卸载后 `ref` 不可用），在 widget 测试里必崩。现在引擎实例在 `initState` 取一次并缓存（bot 页同款问题在 M0 已修）。

**两处降级口径**：

- 只有**一个事件都没到**才回退到 job 端点。只要 `meta`/`tool_call`/`delta` 到了，说明 Hub 已经在跑这一轮，再问一次就是重复提问——那种情况按「流断在途中」处理，保留已收到的文本并给出错误。
- 朗读时来源的分隔符按语言：中文用顿号，其余用逗号+空格。

**验证**

- `flutter analyze` 无 issue
- 新增 `test/assistant_sse_test.dart`（14 例：帧解析 + 六种事件映射 + 坏帧容错）
- 新增 `test/assistant_sse_transport_test.dart`（4 例：本地 HttpServer 真的吐 SSE 帧 → 事件；无流式路由 → 明确报错而不是静默；401 → 会话失效；请求体与 Accept 头正确）
- 新增 `test/assistant_screen_test.dart`（5 例：流式上屏、来源块展开、无来源提示、流断在文本前 / 文本后 / 工具步骤后三种降级）
- 新增 `test/assistant_sources_test.dart`（8 例：空列表不占位、折叠/展开、点击回调、深浅主题窄气泡渲染）
- `flutter test` 全量 438 例通过（M0 的 407 + 本次新增 31）

**未验证**：`首字 < 1s` 这个目标值没有实测——需要一个真 Hub + 真机的链路压测，本地只能证明「不再等整段跑完才出字」。

**未做（留给 M2/M3）**：来源块目前只在助手页；Bot 页仍走 job 轮询；长按对讲、上滑取消、打断、ASR/TTS 并行仍是 M3。

### 5.3 M2 实施记录（已落地）

**改动面**

Hub 侧（`hub/internal/httpapi/`）

- 新增 `mobile_agent_sessions.go`：会话/消息表读写 + 6 个路由的 handler + `mobileRecordSessionTurn`（一轮问答落库）+ `mobileAgentSessionEnsureMain`（主会话按需创建）。
- `mobile_state_store.go`：两张表进 `mobileStateSchema`；owner purge 覆盖会话表。
- `mobile_agent_jobs.go`：`mobileAgentJobRecord.SessionID` + `mobileAgentJobCreateRequest.session_id`（wire `session_id`）；job 终态落轮次。
- `mobile_handlers.go`：`mobileSearchRequest.SessionID` → `mobileStreamAgentSearchAnswer`；SSE 落轮次。
- `router.go`：6 条路由注册。

客户端（`mobilebot/`）

- 新增 `features/assistant/session_store.dart`：`AssistantSession` / `SessionMessage` / `SessionTask` 模型；`AssistantSessionApi`（HTTP）与 `AssistantSessionSource`（接口，测试可注入）；`AssistantSessionsController`（NotifierProvider `assistantSessionsProvider`）+ SharedPreferences 离线镜像（`mobilebot.assistant.sessions`）。
- 新增 `features/assistant/session_drawer.dart`：`SessionDrawer` + `SessionRow`——列表、搜索、新建、行内菜单（重命名 / 删除，主会话不给删除）；选中行用 3px 左侧蓝轨 + 低透明主色洗，不是饱和填充。
- `assistant_screen.dart`：顶栏左侧汉堡开抽屉、标题显示当前会话名；`_send` / `_runTurn` / `_runJobTurn` 携带 `session_id`；新增 `_bootstrapSessions` / `_loadSessionMessages` / `_selectSession` / `_newSession` / `_renameSession` / `_deleteSession`；历史按页倒着补齐（最多 5 页 × 100 条）。
- `assistant_api.dart`：`streamAnswer` / `createJob` 增加 `sessionId` 参数（wire `session_id`）。
- 新增文案（10 条 × 4 语言）：`asstSessions` / `asstSessionNew` / `asstSessionSearch` / `asstSessionRename` / `asstSessionDelete` / `asstSessionDeleteConfirm` / `asstSessionNameHint` / `asstSessionMain` / `asstSessionMessages(n)` / `asstSessionBusy(n)`。

**Hub 契约（本次落地）**

| Method + path | 请求 | 响应 |
| --- | --- | --- |
| `GET /api/mobile/agent/sessions` | — | `{"sessions":[…],"count":N,"active_session_id":"main"}` |
| `POST /api/mobile/agent/sessions` | `{"title":"…"}` | 201 `{"session":{…}}` |
| `PATCH /api/mobile/agent/sessions/{id}` | `{"title":"…","pinned":true}` | `{"session":{…}}` |
| `DELETE /api/mobile/agent/sessions/{id}` | — | `{"deleted":true}`；主会话 → 400 `MAIN_SESSION_PROTECTED` |
| `GET /api/mobile/agent/sessions/{id}/messages` | `?limit=100&before=<RFC3339Nano>` | `{"messages":[…],"count":N,"has_more":false}` |
| `GET /api/mobile/agent/sessions/{id}/tasks` | — | `{"tasks":[…]}` |

会话对象 `id/title/is_main/pinned/message_count/active_tasks/created_at/updated_at`；消息对象 `id/session_id/role/text/sources[{title,url,snippet}]/created_at`；任务对象 `job_id/status/query/created_at/updated_at`。排序：置顶优先，再 `updated_at` 倒序（id 升序做稳定 tiebreak），客户端直接按收到的顺序渲染。

**三个值得记的设计决定**

1. **两张表没进 `mobileEntityTables`**。那个列表还驱动着「旧 JSON 迁移后每张表都有行」的既有断言；新表在旧格式里根本不存在，进去会让 `TestMobileStateMigrationAndIncrementalReopen` 失败。改法是新增 `mobileAgentSessionTables`，并让 `mobilePurgeTables()` = entity 表 + 会话表，owner purge 语义完全等价（`TestMobileAgentSessionPurgeDeletesOwnerRows` 覆盖）。
2. **消息时间戳用 RFC3339Nano**。客户端用 `?before=` 倒着翻页，Hub 的过滤是纳秒级的 `created_at < ?`；若 payload 里是秒级截断的 RFC3339，下一页会把「和当前页最老一条同秒」的消息整批跳过。
3. **离线镜像只兜底**。Hub 在线时列表与历史以 Hub 为准；不可达时读 SharedPreferences 镜像让抽屉不至于空白。镜像恢复放在 `refresh()` 里而不是 `build()` 里——provider 不能在自己的 build 期间写 state。

**界面快照**

- `docs/mobilebot-assistant-main.png`：中间助手页（顶栏汉堡 + 当前会话名、空状态与三条建议、底部输入条）。
- `docs/mobilebot-assistant-drawer.png`：会话抽屉（搜索框、当前会话的 3px 蓝轨 + 低透明洗、每行的消息数 / 进行中任务数、行内 ⋮ 菜单）。

> 快照由无头 widget 测试渲染（390×844 逻辑像素 ×2）。仓库里没有 Inter 字体文件，渲染时临时加载了系统黑体代替，因此字形与真机略有出入；布局、间距、描边与配色与代码一致。

**行为差异（刻意为之）**

| # | 差异 | 原行为 | 现在 | 理由 |
| --- | --- | --- | --- | --- |
| 1 | 顶栏「+」 | 清空当前对话（本地） | 在 Hub 上新建一个会话并切过去 | 豆包式多会话；会话必须存在 Hub 上才能跨设备 |
| 2 | Hub 不可达时点「+」 | 清空 | 仍清空（本地兜底），不静默失败 | 离线也要能用 |
| 3 | 顶栏标题 | 固定「助手」 | 当前会话名（首问自动命名，最长 40 runes） | 一眼知道自己在哪条会话里 |
| 4 | 切会话 | — | 清空消息区并载入该会话的历史 | 会话之间内容不串 |

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **454 例通过**（M1 的 438 + 抽屉 11 + 助手页会话 5）
- 新增 `test/session_drawer_test.dart`（11 例：列表渲染、搜索过滤、当前行蓝轨与洗色、重命名预填与确认、空名不可确认、删除二次确认、主会话不给删除、真实抽屉里不溢出）
- `test/assistant_screen_test.dart` 扩到 10 例（新增：轮次落到当前会话、载入已存历史、「+」向 Hub 要新会话、无 Hub 时仍能开新对话、抽屉切换会话并载入其历史）
- `gofmt -l`（6 个 Hub 文件）无输出；`go vet ./hub/internal/httpapi/` 干净；`go build ./hub/...` 干净
- `go test ./hub/internal/httpapi/ -run 'TestMobileAgentSession' -count=1 -timeout 10m` → **8 例 PASS**（主会话按需创建且受保护、增删改查与排序、轮次落库与自动命名、消息分页、删除连带消息、跨账号 404、owner purge、无 session_id 落主会话）
- 相邻切片 `TestMobileState|TestMobileAgentJob|TestMobileSearch|TestMobileJobs` 全部 PASS

**已知限制（M2 的边界，下一版处理）**

| # | 限制 | 原因 | 影响 |
| --- | --- | --- | --- |
| 1 | 一轮问答进行中不能切会话 / 不能新建 | 实时流的回调写进页面自己的 `_messages`；切走会把这一轮丢掉 | 计划里的「切会话时进行中的任务不丢」只对**后台 job** 成立（Hub 侧按 `session_id` 归属，job 继续跑，`active_tasks` 能看到）；**正在流式输出的那一轮**会被挡住 |
| 2 | 历史最多回补 5 页 × 100 条（500 轮） | `_historyPages` / `_historyPageSize`，防止一次拉爆 | 超长会话看不到最早期；需要「加载更早」按钮（留 M5） |
| 3 | 极端情况下同一轮会落库两次 | Hub 侧 SSE 的 `recordTurn` 在答案产出后调用；若响应已生成但连接在客户端读到第一帧前断开，客户端会走 job 兜底再问一次 | 极窄窗口；客户端断连会取消 `r.Context()`，多数情况下 Hub 侧不会落库 |
| 4 | `pinned` 只有 Hub 端支持 | 客户端没做置顶入口 | 抽屉顺序仍按 Hub 返回的顺序渲染 |

**未验证**：真机 + 真 Hub 的端到端没跑过——「同一账号在手机与桌面看到同一份会话列表」这条验收需要两台设备/一个真实 Hub，本地只能证明接口与状态机对得上。

**未做（留给 M3/M5）**：会话内并发任务的卡片与单独取消（Hub 侧已按 `session_id` 归属 job，UI 还没画任务卡）；`pinned` Hub 支持但客户端没入口；长按对讲、上滑取消、打断仍是 M3。

### 5.4 M3 实施记录（已落地）

**改动面**

Hub 侧（`hub/internal/httpapi/`）

- `mobile_agent_jobs.go`：新增 `mobileAgentJobStatusCancelled`；新增取消注册表 `mobileAgentJobCancels`（jobId → `context.CancelFunc`，自带锁，不与 purge 锁交叉）；`mobileAgentJobCancel`（校验 owner 与租户 → 置 cancelled → 触发正在跑的那次 Hub 调用取消）；`mobileAgentJobWasCancelled`（防止「最后一刻取消」被 runner 复活成 ready 答案）；runner 注册/注销 cancel 函数，`runErr` 分支把 ctx 取消判成 cancelled 而不是 failed。
- `router.go`：注册 `DELETE /api/mobile/agent/jobs/{jobId}`。

客户端（`mobilebot/`）

- 新增 `core/voice_talk.dart`：`TalkPressOutcome{tap,hold,cancelled}`；`TalkGesture`（上滑 64px 武装取消、按住 320ms 判 hold、时钟可注入以便测试）；`TalkVoiceSink`（实时假设走 `onHypothesis`，不落输入框）。
- `core/chat_ui.dart`：`ChatComposer` 新增 `onTalkStart/onTalkMove/onTalkEnd/onTalkCancel/talkCancelArmed`（全部可选，旧 `onMic` 行为保留）；新增 `_TalkMicButton`（用 `Listener` 原始指针事件——`GestureDetector` 里 tap 与竖直拖拽会互相竞争，拖拽会吃掉 tap）；新增 `queueWhileSending`（一轮进行中发送按钮仍可用）。
- `core/voice_worker.dart`：拆成 ASR / TTS 两个常驻 isolate（各自 `_starting/_isolate/_epoch`），这是全双工的前提；公开 API 未删，新增 `debugTtsGeneration/debugAsrGeneration/debugTtsWorker/debugAsrWorker/debugSleepTts/debugSleepAsr` 测试缝。
- `features/assistant/assistant_screen.dart`：对讲接入（talk 模式、长按发送、轻点落输入框、上滑取消、按住即打断朗读）；会话内并行后台任务（任务卡片 + 2s 轮询 + 单独取消）；助手头像三态（listening / speaking / thinking）。
- `features/assistant/assistant_api.dart`：`AssistantTurnSource.cancelJob` + `AssistantApi.cancelJob`（DELETE）。
- 新增文案（8 条 × 4 语言）：`talkHoldToSpeak` / `talkReleaseToSend` / `talkReleaseCancel` / `talkTurnCancelled` / `asstTaskQueued` / `asstTaskRunning` / `asstTaskCancelled` / `asstTaskLost`。

**Hub 契约（本次新增）**

| Method + path | 请求 | 响应 |
| --- | --- | --- |
| `DELETE /api/mobile/agent/jobs/{jobId}` | — | 200 `{"cancelled":true,"job_id":"…"}`；别人的任务 → 404 `JOB_NOT_FOUND`；已结束的任务 → 409 `JOB_NOT_CANCELLABLE` |

**三个值得记的设计决定**

1. **丢弃的一轮必须用插件的 `cancel()`，不能用 `stop()`**。speech_to_text 的语义写得很清楚：`stop()` 是「让识别器补发 final result」，`cancel()` 才是「不要 final result」。被上滑取消的一轮原来走的是 `stop()`——等于向平台索要一段用户刚刚扔掉的话。改成 `cancel()` 之后，丢弃路径也不再挂那个 2 秒的 final-result 看门狗。
2. **一轮只投递一次文本**。`_finishTurn`（final result）已经把词交给 sink，抬手时 `_close(deliver:true)` 会再交一次。今天页面侧是幂等的（后写覆盖前写），但 sink 的契约是脏的：加 `_delivered` 闸门，一轮的文本只投一次。
3. **测试里的平台 mock 必须按 method 分派**。blanket `(_) async => true` 让插件以为 `initialize` 成功 → `stop()` 无条件挂 2 秒看门狗 → 测试结束仍有 pending timer；同一个 mock 还让 `locales()` 返回 bool，插件 `locale.split(':')` 抛异常 → `localeCount=0` → 系统识别整条路径在测试里从没跑起来。改成按 method 分派（`initialize`→true、`has_permission`→true、`locales`→`['zh_CN:中文','en_US:English']`、`listen`→true）之后，系统识别路径才真的被测到。

**顺手修掉的真缺陷**（M3 之前就在）

| # | 缺陷 | 后果 |
| --- | --- | --- |
| 1 | 丢弃的一轮仍向平台索要 final result（`stop()` 而非 `cancel()`） | 上滑取消后，平台仍可能补发一段被丢弃的话 |
| 2 | 一轮的文本被投递两次（`_finishTurn` + `_close`） | sink 契约脏；任何按次计数的 sink 都会错 |
| 3 | 后台任务没有单独取消的出口 | 一个会话里跑着三个任务，只能干等 |

**行为差异（刻意为之）**

| # | 差异 | 原行为 | 现在 | 理由 |
| --- | --- | --- | --- | --- |
| 1 | 麦克风 | 轻点开关听写，词落输入框 | 按住说话（松手即发送）；轻点仍落输入框；上滑取消这一轮 | §3.2.2 的对讲语义 |
| 2 | 发送按钮 | 一轮进行中禁用 | 保持可用，新问题进后台任务 | 「一个会话多个任务」 |
| 3 | 后台任务 | 无 | 会话内任务卡片（状态 + 单独取消），完成后答案落回对话 | §3.2.2 多任务 |
| 4 | 助手头像 | 固定星形 | 三态：聆听（麦克风）/ 说话（音量）/ 思考（转圈） | §3.2.2 宠物三态的等效实现 |
| 5 | 后台任务失联 | — | 连续 3 次轮询失败或超过 7 分钟，卡片撤掉并提示「后台任务已失联」 | Hub 重启会丢 job，卡片不能永远等着 |

**界面快照**

- `docs/mobilebot-assistant-talk.png`：对讲中——按住麦克风，麦克风变红，实时假设（`上海今天天气怎么样`）显示在输入条上方而不是输入框里。
- `docs/mobilebot-assistant-talk-cancel.png`：上滑取消——状态行变成「松开取消」，麦克风键换成红色 ✕。
- `docs/mobilebot-assistant-tasks.png`：会话内多任务——对话里两条提问与思考中的助手，输入条上方是后台任务卡片（问题 + 「进行中」+ 取消）。

> 快照由无头 widget 测试渲染（390×844 逻辑像素 ×2）。仓库的 Inter 只覆盖拉丁字形，渲染时用系统黑体顶替 CJK，因此中文字形与真机略有出入；布局、间距、描边与配色与代码一致。

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **478 例通过**（M3 涉及的三个文件：`test/voice_talk_test.dart` 16 例手势状态机、`test/voice_worker_test.dart` 5 例双 isolate（并发实测 `serial=604 ms / concurrent=301 ms`）、`test/assistant_screen_test.dart` 17 例页面流程）
- `gofmt -l`（Hub 3 个改动文件）无输出；`go vet ./hub/internal/httpapi/` 干净；`go build ./hub/...` 干净
- `go test ./hub/internal/httpapi/ -run 'TestMobileAgentJob' -count=1 -timeout 10m` → PASS（含新增取消用例：取消一个任务后同会话另一个仍在跑、别人的任务 404、已结束的任务 409）

**已知限制（M3 的边界）**

| # | 限制 | 原因 | 影响 |
| --- | --- | --- | --- |
| 1 | 语音没有按前缀路由到指定 Bot | §3.2.2 的「让张三 …」前缀规则没做 | 多任务只做到了「进后台」，没做到「进某个 Bot」 |
| 2 | 前台那一轮不能取消 | SSE 是长连接，取消要断流 | 只能打断朗读，等它自己结束 |
| 3 | 没有「长任务自动升级后台」的策略 | 客户端只在「上一轮还在跑」时才进后台 | 一轮很长的任务不会自己转后台 |
| 4 | 头像三态是图标 + 配色，不是 petpack 贴图 | mobilebot 没有宠物素材 | §3.2.2 允许「等效动画」，可读性等价 |
| 5 | 任务卡片只显示状态，不显示 Hub 侧的思考轨迹 | 轮询只取 `status` | 过程不可见；`thinking` 字段已解析但没画 |
| 6 | 一轮运行期间麦克风是禁用的 | `_TalkMicButton(enabled: !busy)`；计划只要求打断朗读 | 打断朗读可用（朗读发生在轮次之后）；要打断正在跑的那一轮得断流，留 M5 |
| 7 | 对讲手势没有接到 Bot 聊天页 | 那一页的语音助手是连续聆听循环（听→说→再听），麦克风是插话键，改成长按会打断这个循环 | M3 只改了中间助手页；Bot 页的对讲复用留给 M5 |

**未验证**：真机 + 真 Hub 的端到端没跑过——「按住说话 → 松手发送 → 上滑取消」的手感、后台任务的真并行度，都要真机确认。

### 5.5 M4 实施记录（进行中：M4a + M4b-1 + M4b-2 + M4b-3 已落地）

M4 分两步走：**M4a 先测**（遥测 + 可见性），**M4b 再优化**（iOS 通路 + Metal 约束 + 硬件加速开关）。顺序不能反——手机还没说过自己跑多快，为不存在的问题写内核是浪费。M4b 里先做的是**细粒度后端标签**：它本身不提速，但它是后面每一项加速工作的验收手段。

#### M4a：遥测与可见性（已落地）

**改动面**

客户端（`mobilebot/`）

- 新增 `core/voice_metrics.dart`：`VoiceMetricSample`（kind / inferMs / audioMs / chars / readyMs / backend / at，派生 `rtf = inferMs / audioMs` 与 `charsPerSecond`）；`VoiceMetrics`（环形缓冲 40 条 + SharedPreferences 持久化 key `mobilebot.voice.metrics` + `revision` 通知 + `load` / `save` / `clear`）；`voiceMetricsProvider`（普通 Provider，创建即读存储）。
- `core/voice_engine.dart`：`VoiceEngine.metrics` 注入点（null 则完全不测量）；`transcribe()` 从 `onTranscribeStage('transcribing')` 起计时（**排除模型加载**），`audioMs = pcm16.length ~/ 32`（16 kHz s16le mono = 32000 B/s），backend `sensevoice`；`speakSegments()` 测首段就绪与各段推理耗时之和 + 字符数，**只在队列正常排空时记录**（被取消的半截回复说明不了什么），backend `kokoro`；新增纯函数 `voiceEngineLabels()`（后端标签的选择逻辑，无真机也能测）。
- 新增 `features/account/voice_diagnostics_card.dart`：`VoiceDiagnosticsCard`（空态 / ASR 组 / TTS 组 / 清空按钮）。
- `features/account/voice_settings_sheet.dart`：语音设置页底部加「诊断」卡片。
- 新增 `features/assistant/assistant_engine_strip.dart`：`AssistantEngineStrip`（两个 `AppBadge` 药丸标签：识别后端 + 合成后端）。
- `features/assistant/assistant_screen.dart`：助手页顶部挂这条标签条（`NativeVoice.usable` 为真才渲染）；`_refreshLiveEngines()` 解析「真正在跑」的引擎（读偏好 + 模型是否就绪），朗读回退到系统音色后自动纠正标签。
- 新增文案（9 条 × 4 语言）：`vsDiagnostics` / `vsDiagEmpty` / `vsDiagRtf` / `vsDiagInfer` / `vsDiagReady` / `vsDiagSpeed` / `vsDiagClear` / `vsDiagBackend` / `asstEngineLocal`。

**口径与阈值（全部待真机校准）**

| 指标 | 口径 | 建议阈值 |
| --- | --- | --- |
| ASR 实时率 RTF | `推理耗时 / 音频时长`；< 1 = 跟得上说话速度 | 目标 < 0.3；> 0.5 不合格 |
| ASR 推理耗时 | FFI 调用往返，**不含模型加载** | —— |
| TTS 合成就绪 | 提交文本 → 第一段音频**就绪**（不是出声） | —— |
| TTS 合成速度 | 字符 / 秒（吞吐：段落是提前合成的） | —— |

> 仓库内没有任何实测数据，上表的阈值是**本计划提出的目标值**。M4a 的作用就是把它变成真机上的数字。

**三个设计决定**

1. **度量放在 Dart 侧、围着 FFI 调用做**。Go 的导出符号是冻结的（`jniLibs` 的 .so 是 gitignored 本地产物，设备上跑的是旧库），不能为了报时再加一个导出。代价是拿不到「第一段音频真正出声」的精确时刻，只能报「就绪」——所以 UI 文案如实写「合成就绪」，不写「首音频延迟」。
2. **模型加载不计入推理耗时**。第一次推理付的是加载权重的钱，算进去会让首样本毫无参考价值。计时从 `onTranscribeStage('transcribing')` 起算。
3. **存储的读写有顺序**。存储里放着上一次会话的样本，读之前就写会把它们抹掉。所以：读没完成时的写入**推迟**到读完成之后；清空发生在读之前时，读回来的旧样本**不再恢复**。

**已知限制（M4a 的边界）**

| # | 限制 | 原因 | 影响 |
| --- | --- | --- | --- |
| 1 | 后端标签只有 App 级（系统识别 / 本地识别 · Kokoro / 系统音色） | 细粒度真值在 Go 侧（`corelib/asr/sensevoice_npu.go:72` `NPUBackend()`、`corelib/asr/sensevoice_metal.go:107` `GPUBackend()`），Dart 侧没有可读的导出 | ✅ **M4b-1 已解决**：新增可选导出 `VoiceASRBackend`（旧 .so 查不到就显示 App 级标签） |
| 2 | `voice.asr.hwaccel` 开关做不了 | Go 侧用 `os.Getenv("MACLAW_SENSEVOICE_NPU")` 读**进程环境**（`corelib/asr/sensevoice_npu.go:32`），Dart 的 `Platform.environment` 只读 | 不做「看着能用」的假开关；要么改 Go 侧接口（M4b），要么这个开关不做 |
| 3 | 所有阈值未校准 | 本机没有 Android 真机 | 目标值必须真机实测后再改 |
| 4 | iOS 通路仍未打通 | `GOOS=ios` 需要 macOS / Xcode 工具链 | §3.4.1 留 M4b |

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **495 例通过**（新增 `test/voice_metrics_test.dart` 11 例：RTF 数学 / 合成速度 / 环形缓冲上限 / 持久化往返 / 清空后不复活 / 读与写并发时的合并；`test/voice_diagnostics_test.dart` 4 例：空态 / 数值上屏 / 清空按钮 / 后端标签选择；`test/assistant_engine_strip_test.dart` 2 例：本地 / 系统两种标签）

**界面快照**

- `docs/mobilebot-assistant-engine-strip.png`：助手页顶部的后端标签条（「本地识别 · npu」+「Kokoro」两个淡蓝药丸标签；细粒度后端来自 M4b-1 的可选导出）。
- `docs/mobilebot-assistant-diagnostics.png`：语音设置页底部的「诊断」卡片——语音识别组（实时率 / 推理耗时 / 后端 `sensevoice · npu`）与朗读组（合成就绪 / 合成速度 / 后端），右下角「清空」。

> 快照由无头 widget 测试渲染（390 逻辑像素宽 ×2）。仓库的 Inter 只覆盖拉丁字形，渲染时用系统黑体顶替 CJK，因此中文字形与真机略有出入；布局、间距、描边与配色与代码一致。

#### M4b-1：细粒度后端标签（已落地）

**为什么先做这一件**：§3.4.3 的最后一行是「让加速可见」——手机跑的是 NPU、Metal 还是 CPU，只有 Go 侧知道。它本身不提速，但它是后面每一项加速工作的**验收手段**：没有标签，开了也不知道开在哪。

**改动面**

Go（`corelib/` + `mobilebot/native/`）

- 新增 `corelib/asr/backend.go`：`Manager.BackendLabel()`——用 `modelmanager.Peek()` 取**已加载**的模型（不触发加载，也不付加载的钱）；SenseVoice 走 `NPUBackend()` / `GPUBackend()`（读加速器字段时持模型锁），CPU 路径用 `tensor.Q8PISAName()`（`i8mm` / `sdot` / `avx2` / `off`）；命名逻辑抽成纯函数 `backendLabel(npu, gpu, isa)`。
- 新增 `corelib/asr/backend_test.go`：7 条命名 + 一条「模型没加载时必须为空——不许猜」。
- `mobilebot/native/voiceffi/main.go`：新增 `//export VoiceASRBackend`。**库的导出从 8 个变成 9 个，但 Dart 侧的必需列表一个没动。**

客户端（`mobilebot/`）

- `core/native_voice.dart`：`NativeVoice.asrBackend()`——**可选查找**（try/catch）：用户设备上那份旧库查不到这个符号，就返回空字符串，App 照常用；`requiredExports` 暴露给测试，锁住「必需符号不变」这条规矩。
- `core/voice_worker.dart`：新增 `asrBackend` op——**在 ASR worker 那个 isolate 里读**，不去赌「同进程的另一个 isolate 能不能看见 Go 侧状态」。
- `core/voice_metrics.dart`：样本加 `accel` 字段（老记录读出来是空串，向后兼容）。
- `core/voice_engine.dart`：推理**结束之后**再读标签（不计入推理耗时）写进样本；`voiceEngineLabels()` 增加 `accel` 参数。
- `features/assistant/assistant_engine_strip.dart`：标签条读 metrics → 「本地识别 · npu」；`features/account/voice_diagnostics_card.dart`：后端行显示「sensevoice · npu」。

**冻结符号这条规矩怎么守住的**

| 规矩 | 怎么验的 |
| --- | --- |
| Dart 侧必需导出仍是原来 8 个 | `test/native_voice_backend_test.dart` 断言 `requiredExports` 逐个相等，且**不含** `VoiceASRBackend` |
| 旧 .so 不能因此不可用 | `NativeVoice.asrBackend()` 的 try/catch：符号缺失 → 返回 `''`；`probe()` 不受影响 |
| 新导出真的进了库 | `llvm-nm -D` 读编译产物：旧 8 个导出 + `VoiceASRBackend` 都在 |

**验证**

- `gofmt -l` 无输出；`go vet ./corelib/asr/ ./mobilebot/native/voiceffi/` 干净；`go build ./corelib/asr/ ./mobilebot/native/voiceffi/` 干净
- `go test ./corelib/asr/ -run 'TestBackendLabel|TestManagerBackendLabel' -count=1` → PASS
- `mobilebot\tool\build_voice.cmd` → arm64-v8a + x86_64 的 `libmaclaw_voice.so` 编译通过（NDK 28.2.13676358）；`llvm-nm -D` 确认导出集合 = 旧 8 个 + `VoiceASRBackend`
- `flutter analyze`：**No issues found**；`flutter test` 全量 **503 例通过**（新增 `test/native_voice_backend_test.dart` 4 例）

**M4b 仍待做**

| # | 待做 | 卡在哪 |
| --- | --- | --- |
| 1 | TTS 侧的细粒度后端（Kokoro 的 Metal / NEON） | ✅ **M4b-3 已解决**（Android 的 `npu` 与 CPU 路径；Kokoro 的 Metal 路径见 M4b-3 的待做表） |
| 3 | iOS 通路（Metal `//go:build ios` + XCFramework 打包） | `GOOS=ios` 需要 macOS / Xcode 工具链，本机无法编译验证 |
| 4 | 真实 RTF / 延迟数值 | 需要 Android 真机；所有阈值仍是「待实测校准」 |

#### M4b-2：硬件加速开关（已落地）

**约束**：Go 侧用 `os.Getenv("MACLAW_SENSEVOICE_NPU")` 读**进程环境**（`corelib/asr/sensevoice_npu.go:32`），App 改不了；导出符号又是冻结的（用户设备上跑的是旧 .so）。所以偏好既不能走环境变量，也不能走新签名——**只能走文件**。

**改动面**

Go（`corelib/npu/nnapi/`）

- 新增 `accel_pref.go`：`AccelAuto` / `AccelCPU` / `AccelNPU`、`AccelPrefSuffix = ".hwaccel"`、`AccelPrefPath(modelPath)`、`ReadAccelPref(modelPath)`、`AccelAllowed(modelPath)`。
  - **这段逻辑在 M4b-3 时从 `corelib/asr/` 搬到这里**：识别模型与朗读模型读的是同一份偏好，放在 asr 里就不对了。
  - **读不到 / 读不懂 = 没有偏好**（保持旧行为）。绝不因此让加载失败——加载失败会让 App 删掉模型重新下 330MB。
- `sensevoice_npu.go`：`initNPU()` 在环境变量判断**之前**先看 App 偏好；`cpu` 直接跳过加速器（省一次图编译停顿和那份显存）。
- 新增 `hwaccel_test.go`：三种取值、未知取值、空路径。

客户端（`mobilebot/`）

- `core/voice_engine.dart`：新增 `AsrAccel{auto,cpu,npu}`、偏好键 `voice.asr.hwaccel`、`setAsrAccel()`（存偏好 + 写文件 + 重载模型）、`reloadAsr()`。
- `core/voice_assets.dart`：`writeAsrAccelPref()`（M4b-3 改名 `writeAccelPref()`）——把偏好写进模型旁边的 `<model>.hwaccel`（与 Go 侧同一个后缀；语音目录只按固定文件名取用，不会清理这个文件）。
- `core/voice_worker.dart`：新增 `unloadAsr` op——模型在 worker 那个 isolate 里加载，也要在那里卸。
- `features/account/voice_settings_sheet.dart`：识别卡里挂「硬件加速」三段开关（自动 / CPU / NPU）；选了 NPU 但实际没生效时，下面一行说明「NPU 未生效，当前跑的是 cpu-i8mm」。
- 新增 `features/account/voice_accel_switch.dart`：`VoiceAccelSwitch`（开关 + 那行说明）——独立出来，因为它在**有本地引擎的设备上才有意义**，而这一段必须能被测到。
- 新增文案（6 条 × 4 语言）：`vsAccelTitle` / `vsAccelAuto` / `vsAccelCpu` / `vsAccelNpu` / `vsAccelNpuNotActive` / `vsAccelSaveFailed`。
- **写不进去就不改**：`setAsrAccel()` 先写文件、写不成功就**什么都不改**（偏好值、内存值都不动）并回报失败——引擎读的是文件，文件没写成却把开关拨过去，那就是骗人。设置页这时显示一行错误提示，开关停在原来那一档。

**三个值到底差在哪（说清楚，不夸大）**

| 取值 | 引擎侧 | 用户看到的 |
| --- | --- | --- |
| 自动 | 设备有加速器就试，失败静默退回 CPU | 标签条显示**实际**后端（`npu` / `cpu-i8mm`…） |
| CPU | **不编译也不使用**加速器（省一次图编译停顿和那份显存） | 同上 |
| NPU | 与「自动」相同（都会试加速器） | **没生效会被明确告知**（设置页一行说明当前实际后端） |

> 「自动」和「NPU」在引擎侧行为相同——差别在**承诺**：选 NPU 就等于要求「没生效你要告诉我」。真正的加速收益仍然要等真机实测（RTF 未校准）。

**重载的时序（容易写错的地方）**

加速器的选择发生在**模型加载时**，所以改偏好后必须重载模型。但重载会和正在跑的识别打架：模型在识别中途被卸掉，那一次识别就废了，而且引擎还会以为「模型还在」——下一次识别直接失败，直到重启。处理办法：

- 引擎记住「正在跑几个识别」（`_asrBusy`）；重载时若不为 0，就**推迟**到这次识别结束（`_asrReloadPending`），由识别的 `finally` 执行。
- 重载时先 `_asrLoaded = false` 再卸，避免「引擎以为模型还在、库里其实没有」的坏状态。

**验证**

- `gofmt -l` 无输出；`go vet ./corelib/asr/`、`go build ./corelib/asr/ ./mobilebot/native/voiceffi/` 干净
- `go test ./corelib/npu/nnapi/ -run TestReadAccelPref -count=1` → PASS（M4b-3 后偏好逻辑在 nnapi；ASR 侧的标签测试仍在 `corelib/asr/`）
- `mobilebot\tool\build_voice.cmd` → arm64-v8a + x86_64 编译通过（NDK 28.2.13676358）
- `flutter analyze`：**No issues found**；`flutter test` 全量 **513 例通过**（新增 `test/voice_accel_test.dart` 4 例、`test/voice_accel_switch_test.dart` 6 例）

**界面快照**

- `docs/mobilebot-assistant-accel-switch.png`：语音设置页的识别卡——上面是「系统识别 / 本地 SenseVoice」，下面是「硬件加速」三段开关（选到 NPU），再下面那行红字说明「NPU 未生效，当前跑的是 cpu-i8mm」。

#### M4b-3：TTS 侧后端标签 + 同一个开关也管朗读（已落地）

**为什么做这一件**：M4b-1 只给了识别侧一个「我实际跑在什么上」的标签，朗读侧还停在 App 级标签（只有「Kokoro」三个字）。手机跑的是 NPU（PL-BERT 文本编码器）还是纯 CPU 声码器，只有 Go 侧知道——而 §3.4.3 的验收手段恰恰是「让加速可见」。这一件还顺手修掉一个会让开关说谎的洞：加速偏好原本只写给识别模型，朗读模型根本不读它。

**改动面**

Go（`corelib/tts/`）

- 新增 `corelib/tts/kokoro/backend.go`：`Model.BackendLabel()`——标签存在 `atomic.Value` 里（加速器的状态在合成时决定，标签却在另一个 goroutine 读，普通字段会数据竞争）；标签为空时回落 CPU 路径，纯函数 `cpuBackendLabel(simd, arch)`：arm64 → `neon`、amd64 → `avx2`、其余 → `scalar`。
- `corelib/tts/kokoro/model.go`：`Model` 结构体加 `backend atomic.Value // string`。
- `corelib/tts/kokoro/albert_npu.go`：`initAlbertNPU()` 先查 `nnapi.AccelAllowed(m.weightsPath)`（不通过 → 原因写进 `albertNPUReason`）；成功时存 `npu`；退回 CPU（`m.albert = nil`）与 `ReleaseNPU()` 都把标签**清空**——加速器没了还留着「npu」标签就是撒谎。
- `corelib/tts/manager.go`：`Manager.BackendLabel()`——用 `mgr.kokoro.Peek()` 取**已加载**的模型（不触发加载，也不付加载的钱；`modelmanager/manager.go:201-205`）。
- 新增 `corelib/tts/kokoro/backend_test.go`：CPU 标签表 + 加速器优先 + 空标签回落 + nil 模型。
- `mobilebot/native/voiceffi/main.go`：新增 `//export VoiceTTSBackend`（锁 `muTTS`，不是 `muASR`——两个引擎各有各的锁）。**库的导出从 9 个变成 10 个，Dart 侧的必需列表一个没动。**

客户端（`mobilebot/`）

- `core/native_voice.dart`：`NativeVoice.ttsBackend()`；`asrBackend()` 与它共用一个 `_optionalBackend(symbol)`——两个可选导出共用一个测试缝，缝的签名因此改成 `String? Function(String symbol)?`。
- `core/voice_worker.dart`：新增 `ttsBackend` op——**在 TTS worker 那个 isolate 里读**，不去赌「同进程的另一个 isolate 能不能看见 Go 侧状态」。
- `core/voice_metrics.dart`：`recordTts()` 带 `accel`（样本 JSON 里本来就有 `accel` 字段，老记录读出来是空串，向后兼容）。
- `core/voice_engine.dart`：`_ttsAccel()`（合成**结束之后**再读，不计入合成耗时）；`voiceEngineLabels()` 增加 `ttsAccel` → 标签条显示「Kokoro · npu」；`speakSegments()` 的样本带上路径。
- `core/voice_assets.dart`：`writeAsrAccelPref()` → `writeAccelPref()`——**一个偏好管两个模型**：识别模型与 Kokoro 模型旁边各写一份 `<model>.hwaccel`（Go 侧两个引擎都读它；Kokoro 读的是 `m.weightsPath` 加后缀，和 Dart 写的路径逐字相同）。
- `core/voice_engine.dart`：`setAsrAccel()` 写完偏好后让**朗读模型也重新加载**（`_ttsLoaded = false` + `_ttsVoiceGen++`）——加速器的选择在模型加载时生效，不重载的话「CPU」对朗读就是一句空话。
- `core/voice_assets.dart`：`writeAccelPref()` 要么两处都写成功、要么两处都回滚——只写进一个模型的选择，是「引擎没收到却显示出来了」。
- `features/assistant/assistant_engine_strip.dart`：TTS 药丸读 `metrics.lastTts?.accel`；`features/account/voice_diagnostics_card.dart`：朗读组后端行显示「kokoro · neon」。
- `features/account/voice_accel_switch.dart`：NPU 的承诺现在**同时覆盖两个本地引擎**——开关会说「NPU 未生效，当前跑的是 …」，所以识别侧与朗读侧任一没走 NPU 都要说出来；系统识别 / 系统音色没有加速器，不被追究。
- `features/account/voice_settings_sheet.dart`：把当前在用的两个引擎告诉开关。

**冻结符号这条规矩（M4b-3 仍然守着）**

| 规矩 | 怎么验的 |
| --- | --- |
| Dart 侧必需导出仍是原来 8 个 | `test/native_voice_backend_test.dart` 断言 `requiredExports` 逐个相等，且**不含** `VoiceASRBackend` / `VoiceTTSBackend` |
| 旧 .so 不能因此不可用 | 两个 `*Backend()` 的 try/catch：符号缺失 → 返回 `''`；`probe()` 不受影响 |
| 新导出真的进了库 | `llvm-nm -D --defined-only` 读编译产物：旧 8 个 + `VoiceASRBackend` + `VoiceTTSBackend` 都在（10 个） |

**验证**

- `gofmt -l` 对**本次改动的文件**无输出（`corelib/tts/kokoro/backend.go`、`backend_test.go`、`albert_npu.go`、`model.go`、`corelib/tts/manager.go`、`corelib/npu/nnapi/accel_pref.go`、`accel_pref_test.go`、`corelib/asr/sensevoice_npu.go`、`mobilebot/native/voiceffi/main.go`）；`go vet` / `go build` 干净。
  - 注：`gofmt -l corelib/asr/` 另会列出 `m4a2_test.go`、`sensevoice_diag_test.go`、`zz_steady_probe_test.go`——这三个**本次之前就已存在**、本次没碰过的未格式化测试文件，不算在本次改动里。
- `go test ./corelib/tts/kokoro/ -run 'TestCPUBackendLabel|TestBackendLabel' -count=1` → PASS；`go test ./corelib/npu/nnapi/ -run TestReadAccelPref -count=1` → PASS
- `mobilebot\tool\build_voice.cmd` → arm64-v8a + x86_64 编译通过（NDK 28.2.13676358）
- `flutter analyze`：**No issues found**；`flutter test` 全量 **522 例通过**（比 M4b-2 的 513 例多 9 例：`test/native_voice_backend_test.dart` 5 例、`test/voice_accel_test.dart` 7 例、`test/voice_accel_switch_test.dart` 9 例、`test/voice_diagnostics_test.dart` 6 例、`test/assistant_engine_strip_test.dart` 4 例）

**界面快照**

- `docs/mobilebot-assistant-tts-backend.png`：M4b-3 的三个可见面——助手页顶部的标签条（「本地识别 · npu」与「Kokoro · neon」，**两个引擎各自说出自己跑在什么上**）、语音设置页的「硬件加速」开关（选到 NPU，下面那行红字说「NPU 未生效，当前跑的是 neon」——朗读侧没走 NPU 也要说出来）、语音设置页的诊断卡片（识别组「sensevoice · npu」/ 朗读组「kokoro · neon」）。

> 快照由无头 widget 测试渲染（390 逻辑像素宽 ×2）。仓库的 Inter 只覆盖拉丁字形，渲染时用系统黑体顶替 CJK，因此中文字形与真机略有出入；布局、间距、描边与配色与代码一致。

**M4 仍待做**

| # | 待做 | 卡在哪 |
| --- | --- | --- |
| 1 | iOS 通路（Metal `//go:build ios` 约束 + `tool/build_voice_ios.sh` XCFramework 打包） | `GOOS=ios` 需要 macOS / Xcode 工具链，本机无法编译验证 |
| 2 | Kokoro 的 Metal 标签 | `metal_darwin.go` 是 darwin-only，改它在本机编不过；本轮只覆盖 Android 的 `npu` 与 CPU 路径 |
| 3 | 真实 RTF / 延迟数值 | 需要 Android 真机；所有阈值仍是「待实测校准」 |

### 5.6 M5 实施记录（进行中：M5-1 深链按 id 重新解析已落地）

M5 是收口：视觉统一、深链修复、测试补齐。视觉那一半（`MessageBubble` 收敛、助手页气泡与 Bot 页统一）随 M2/M3 已经落地（`assistant_screen.dart:1232` 的 `_bubble` 现在返回 `MessageBubble`）。这一轮先做**深链**——它是唯一一个「对象一旦拿不回来就整页废掉」的问题。

#### M5-1：深链按 id 重新解析（已落地）

**问题**：`/rooms/:rid`、`/cloud/task`、`/remote/task` 三条路由把**对象**放在 `state.extra` 里。`extra` 是运行时的对象，不是链接的一部分：路由能被重新进入时（外部链接、通知、恢复的路由栈），手里只有路由地址，没有对象，于是落进「找不到」错误页。

值得注意的是，**Bot 路由早就是这个问题的解法**：`app.dart:363` 的 `_BotRoute` 「按 id 在已加载的列表里解析那个 Bot」——它从来不依赖 `extra`。这一轮把剩下三条路由改成同一套做法。

**改动面**

- 新增 `core/deep_link.dart`：`DeepLinkScreen<T>`——一个「先按 id 取回对象、再挂屏」的壳。
  - 三种结局各有各的样子：**加载中**（转圈）、**对象没了**（调用方的「找不到」页）、**取回失败**（说明原因 + 重试按钮）。
  - **网络失败不算「找不到」**：说成「找不到」会让用户去找一个其实还在的任务。所以失败页给出原因，并可以重试。
- `app.dart`：三条路由改为按 id 重新取回。
  - `/rooms/:rid`：路径里本来就有房间 id → `botApi.rooms()` 里按 id 找。
  - `/cloud/task`：id 放进查询串（`?i=<instanceId>&t=<taskId>`）→ `cloudInstancesProvider` 找实例、`cloudTasksProvider(instanceId)` 找任务。
  - `/remote/task`：查询串带 `?g=<grantId>&p=<taskPath>&n=<taskName>` → `remoteApi.state()` 找授权（任务路径可能带斜杠，必须转义）、`remoteTasksProvider(grantId)` 补上任务标题。
- `features/cloud/cloud_screen.dart`：`cloudTaskLocation(instanceId, taskId)`——**id 写进链接的位置只有这一处**。
- `features/remote/remote_screen.dart`：`remoteTaskLocation(grantId, taskPath, taskName)`；三个进入点（新建任务、任务列表、任务抽屉）都改用它。
- `app.dart`：三处重复的「找不到」页抽成 `_DeepLinkMissing`（一句话 + 返回按钮）。
- 新增文案（1 条 × 4 语言）：`deepLinkLoadFailed`（带 `{reason}` 占位）。

**四件容易写错的地方**

| # | 坑 | 现在的做法 |
| --- | --- | --- |
| 1 | 链接的键名在两个文件里各写一遍，改名就静默断链 | 键名是**共享常量**（`cloudTaskInstanceKey` / `cloudTaskIdKey` / `remoteTaskGrantKey` / `remoteTaskPathKey` / `remoteTaskNameKey`），写链接的和读链接的用同一份；测试按常量回读链接 |
| 2 | 同一个路由换了一个 id，旧的答案还挂在屏上 | 每条路由给 `DeepLinkScreen` 一个 `key`（`room-<rid>` / `cloud-<instanceId>/<taskId>` / `remote-<grantId>/<taskPath>`）——key 变了就是新屏，新屏重新取回 |
| 3 | 链接里没有任务路径，却打开了一个空路径的会话 | `pickRemoteTaskLink()` 遇到空路径返回 null → 落进「找不到」页 |
| 4 | 取回逻辑埋在路由闭包里，没法测 | 取回拆成**纯函数**：`pickRoom()`、`pickCloudTaskLink()`、`pickRemoteTaskLink()`（各自住在自己的 models 文件里），路由只负责取数据再调用它们 |
| 5 | 实例/授权已经没了，却先去拉它的任务列表 | 早退：`pickCloudInstance()` / `pickRemoteGrant()` 为空就直接返回 null——否则会打一次注定失败的 Hub 请求，而它的失败会显示成「打不开」而不是「找不到」 |

**为什么 id 放查询串而不是路径里**：云端与远程任务的 id 里可能带斜杠（远程任务的任务路径就是路径），路径参数要转义还要处理通配符；查询串统一用 `Uri.encodeComponent` 转义，读回来就是原值。房间 id 本来就在路径里，所以保持不动。

**说清楚边界**

- App **今天还没有外部深链入口**：没有 `app_links`/`uni_links`，主 Activity 上也没有 VIEW intent-filter，`MaterialApp.router` 也没设 `restorationScopeId`（所以路由栈不会被系统恢复）。这一轮做的是**让这三条路由可以被重新进入**：链接本身带齐了 id，谁进来都能把对象取回来。真正「从外面点进来」还需要另配 intent-filter 与 `app_links`，那是另一件事。
- 三条路由的**路径没变**，变的是查询串——所以已有的 `test/cloud_agent_test.dart`（自建 `/cloud/task` 路由）与 `test/bot_route_scope_test.dart`（整包 `MaclawGoApp`）照旧通过。

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **533 例通过**（新增 `test/deep_link_test.dart` 11 例：取回成功 / 对象没了 / 取回失败 + 重试 / 加载中 / 换 key 重新取回 / 真 GoRouter 里换查询串重新取回 / 链接与路由共用键名 / 房间·云端·远程三处「按 id 找」与「链接指向空路径 → 找不到」）
- 测试当场抓到一个真 bug：`setState(() => _future = widget.resolve())` 的箭头函数把 Future 返回给了 `setState`（Flutter 拒绝这种回调），已改成块体。

**M5 仍待做**

| # | 待做 | 说明 |
| --- | --- | --- |
| 1 | 空态统一 | ✅ **M5-3 已落地**（§5.8） |
| 2 | 朗读有损 | ✅ **M5-2 已落地**（§5.7）：语音回合整段朗读，超出部分可「继续」接着念 |
| 3 | 实时转写 | ✅ **M5-4 已落地**（§5.8） |
| 4 | M4 余下 | iOS 通路与真机数值校准（见下） |

**iOS 通路：本机确认过的结论**

`GOOS=ios` 在 Windows 上**连类型检查都做不了**：`corelib/onnxrt` 依赖 `purego`，而 purego 在 iOS 上强制 cgo（`purego/is_ios.go:13`），cgo 又需要 macOS/Xcode 工具链；`CGO_ENABLED=0` 连纯 Go 那半都编不出来。因此 `corelib/tts/kokoro/metal_darwin.go`、`corelib/asr/sensevoice_metal_darwin.go`、`corelib/onnxrt/metal_darwin.go` 的 `//go:build darwin` 约束**无法在本机验证地**改成 `darwin || ios`——改了也证明不了能编过。这一步必须在一台 Mac 上做：改约束 → `-buildmode=c-archive` 出 XCFramework → 进 `mobilebot/ios/Runner/`，再由 Dart 侧放开 iOS 平台判定。

### 5.7 M5 实施记录（M5-1 深链按 id 重新解析、M5-2 朗读不再半路截断 已落地）

#### M5-2：朗读不再被压成摘要（已落地）

**问题**：读报只有一套策略：任何超过 480 字的回复都会被压成前几句话的摘要，末尾念一句「……以上是要点，完整内容请看屏幕」。**看屏幕**这个建议在两种场景里是死路——

- 手机就在手里，但人正在开车、走路或做别的事：他没法去看屏幕；
- 而且 480 字太短：一次正常的口语回答（600 字）会被砍掉一半。

更糟的是：这套「屏幕策略」被**两种场景共用**——打字问的、按住说话问的，是同一段话、同一段摘要。

**改动面**

- `core/speech_text.dart`：
  - 拆出 `plainText()`（只去 markdown，不做长度策略）；`plainTextForSpeech()` 保持原样（屏幕策略，一个字都没变）。
  - 新增 `SpeechScope{ screen, voice }` 与 `SpeechPlan{ spoken, remainder }`；`planSpeech(markdown, {scope})` 决定「念什么、剩下什么」。
  - **voice 策略**：整段念，**不做摘要**；上限 `voiceSpeechLimitChars = 1200`（约四分钟语音），超出的部分在**句子边界**切开，作为 `remainder` 交回调用方，并在末尾念一句「……还有更多，要我继续念吗？」（新文案 `speechMoreToRead` × 4 语言）。
  - 新增 `isContinueReadingCue()`：只认「继续 / 接着念 / 继续念 / 接着读 / 继续读 / 念完 / 接着说」这几个**确切的词**——关于内容说的「继续」必须照常进 agent。
- `core/speech_readback.dart`：`speakReplyReadback()` 接受 `scope` 与 `onRemainder`；其余行为不变。
- `features/assistant/assistant_screen.dart`：
  - `_Msg` 记下这一轮**是不是用声音问的**（`fromVoice`）：语音问的回复走 voice 策略，打字问的仍走屏幕策略。
  - 朗读停下时，没念完的部分留在 `_readbackRemainder`。
  - 下一个语音回合说的是「继续」时，**念剩下那段**，而不是去问 agent（只有「确实有剩余」且「词正好是继续」才拦）。
  - 新增测试缝 `AssistantScreen.voiceOutputSupported`：宿主机没有声音，测试要页面真的会朗读才能验证这条链路。
- `features/bots/bot_chat_screen.dart`：**不改**。Bot 页的读报是「看着屏幕聊天」的场景，摘要策略仍然合适。

**说清楚边界**

- 1200 字是**建议值待实测校准**（按中文约每秒 5 字算约四分钟）——这个数该按真机听感定，不是拍脑袋。
- 打断（按下麦克风）会停掉朗读；被打断的那部分**不会**自动接着念——「继续」念的是「超出预算没念完」的那部分，不是「被打断的那部分」。
- 语音回合之外的朗读（Bot 页、后台任务的结果）仍然是摘要策略。

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **538 例通过**（新增 5 例：`test/speech_text_test.dart` 3 例——voice 策略整段朗读 / 超长时切开并留下 remainder / 「继续」只认确切词；`test/speech_readback_test.dart` 1 例——voice 策略把整段送到引擎并交回剩余；`test/assistant_screen_test.dart` 1 例——**端到端**：按住说话问 → 长回答整段念出并留下剩余 → 再说「继续」→ 念出剩余，且 agent 没有被再问一次）

**M5 仍待做**

| # | 待做 | 说明 |
| --- | --- | --- |
| 1 | 空态统一 | ✅ **M5-3 已落地**（§5.8） |
| 2 | 实时转写 | ✅ **M5-4 已落地**（§5.8） |
| 3 | M4 余下 | iOS 通路与真机数值校准（见 §5.6） |

### 5.8 M5 实施记录（续：M5-3 空态统一、M5-4 实时转写 已落地）

#### M5-3：空态统一（已落地）

**问题**：同一个 App 里「还没有内容」和「正在加载」有两套以上的写法：列表页写裸的 `CircularProgressIndicator`，Bot 页自己手绘空态，每页的等待圈大小粗细都不一样。看上去像三个 App 拼起来的。

**改动面**

- `core/ui_kit.dart`（新增三个共享件，**全 App 只有这一份**）：
  - `SkeletonList`（已有）：卡片 / 列表页的加载骨架。
  - `SkeletonMessages`（新）：聊天页的加载骨架——几个左右交替的气泡。卡片列表在聊天页上是错的屏幕，骨架得跟着页面长什么样。
  - `AppLoading`（新）：单块等待的统一形状（一个 24px、主色、2.4 粗的圈）。
  - `EmptyState` 加了三个口子：`leading`（用页面自己的脸替掉那个淡蓝圆圈——Bot 页放 Bot 头像）、`titleStyle`（让「和 小助 说点什么开始吧」这种主标题仍然是大字）、`hintMaxLines`（简介仍然截三行）。
- 落点（**所有页面级的等待**都归到这三个件里）：
  - `app.dart`（Bot 路由解析中）→ `AppLoading`；
  - `features/rooms/rooms_screen.dart`（房间列表 + 单个房间）→ `SkeletonList`；
  - `features/cloud/cloud_screen.dart`（三处：实例列表、任务列表、任务详情）→ `SkeletonList`；
  - `features/bots/bot_llm_screen.dart` → `SkeletonList`；
  - `features/bots/bot_desktop_screen.dart` → `AppLoading`；
  - `features/bots/bot_desktop_android.dart`（等第一帧）→ `AppLoading(centered: false)`，下面那行状态字照旧；
  - `features/bots/bot_chat_screen.dart`（历史加载中）→ `SkeletonMessages`；
  - `features/bots/bot_chat_screen.dart`（空态）→ `EmptyState` + `leading: BotAvatar(...)`；
  - `features/remote/remote_screen.dart`（设备列表与任务列表）→ `AppLoading`；
  - `features/remote/remote_task_screen.dart`（任务详情 → `AppLoading`，侧边任务面板 → `SkeletonList`）；
  - `features/bots/bot_settings_screen.dart`（Bot 设置页）→ `AppLoading`；
  - `features/account/update_dialog.dart`（检查更新中）→ `AppLoading`。
- **刻意没动的是「行内的小转圈」**：`grep -n CircularProgressIndicator mobilebot/lib` 现在剩下的每一处都在「这一小块在动」的场景里——发送 / 登录 / 保存等按钮里的、附件上传的、消息里的「正在写」、助手头像的思考态、工具步骤里的、状态行里的进度、演示页里的预览、mermaid 图渲染中的那个、远控任务面板里的几行、启动闪屏。它们不是「这一页在等」，统一它们只会把差别抹平。`core/deep_link.dart` 的默认加载态也保持原样：它要按路由给不同的加载形状。

**一个坑（记下来）**：`SkeletonBox` 的微光是 flutter_animate 的无限循环，它会留一个 pending timer；测试里 `tester.pump()`（不传时长）**不推进时钟**，测试结尾就会报「Timer is still pending」。要么 `pump(Duration(milliseconds: 16))`，要么别把骨架挂在 `pumpAndSettle` 后面。

#### M5-4：实时转写（已落地）

**问题**：§3.4.4 里「实时转写」一直挂着没做。按住说话时，识别到的文字只出现在输入框上方那一行细状态里，页面上看不到「我在说什么」——豆包式对讲最该有的那一眼没有。

**改动面**

- `core/voice_engine.dart`：新增偏好 `voice.asr.liveTranscript`（默认**开**）+ `liveTranscript` 字段 + `setLiveTranscript()`。
- `features/account/voice_live_transcript_switch.dart`（新增）：「实时转写」那一行**单独一个组件**（和 `voice_accel_switch.dart` 同款做法）——能单独测，也能保证设置页里两行开关长得一样。
- `features/account/voice_settings_sheet.dart`：「我的 → 语音」的识别引擎卡片里放这个组件。
- `features/assistant/assistant_screen.dart`：
  - 按住说话时，识别出的文字实时显示为**聊天区里的一个用户气泡**（原地更新——它就是松手后真正发出去的那条气泡）。气泡长在列表最下面，所以页面会跟着它走：气泡出现时一定跟到底，之后只有人本来就在底部时才继续跟（往上翻看旧回答的人不会被拽回来）。
  - 打开时，输入框上方那行改说「松开发送 / 松开取消」，不再重复一遍识别到的字；关掉时退回原样（字只在那行里）。
  - 开关在**每一轮开始时**读：语音设置页可以在助手页活着的时候改它。
- `core/voice_engine.dart` 的 `ensurePrefs()` 改成**缓存那次读取的 Future**：第二个调用者等的是同一次读取，不会拿到「字段还没填」的半成品。助手页在每一轮开始时 `await _engine.ensurePrefs()` 再读这个开关——否则「页面刚打开就按住说话」的第一轮会用默认值（开），而不是用户存的那一档。
- 新文案：`vsLiveTranscript` / `vsLiveTranscriptHint` × 4 语言 + `flutter gen-l10n`。

**说清楚边界**

- **只有系统识别有 partial**：本地 SenseVoice 是「录完再转写」，中间没有流式结果，所以走本地引擎时这个开关没有东西可显示。开关的副标题里写明了「系统识别可用」。
- Bot 页**不做**：它是「看着屏幕聊天」的场景（没有按住说话这个手势），策略与助手页不同。
- 实时转写显示的是**识别假设**，不是最终文本——识别器自己也会改口；松手后气泡由真正发出去的那条取代。

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **549 例通过**（新增 11 例：`test/empty_state_test.dart` 3 例——Bot 页用共享空态且保住头像 / 聊天骨架是气泡不是卡片 / 统一等待块只有一个圈；`test/voice_live_transcript_test.dart` 2 例——默认开 / 改了能活过重启；`test/voice_live_transcript_switch_test.dart` 3 例——开关那一行的文案与范围 / 拨动会回报新值 / 忙时不可改；`test/assistant_screen_test.dart` 3 例——**端到端**：按住说话 → 字实时出现在聊天区、状态行不再重复 / 关掉后字只留在状态行 / **页面刚打开（偏好还在读）就按住说话，仍然按用户存的那一档来**）

**界面快照**

- `docs/mobilebot-assistant-live-transcript.png`：按住说话时，识别到的文字实时显示在聊天区（右侧用户气泡，尾部一个小麦克风图标），输入框上方那行改成「松开发送」。
- `docs/mobilebot-empty-state.png`：Bot 页空态——共享的 `EmptyState` 骨架 + Bot 自己的头像 + 问候语。

### 5.9 M6 实施记录（语音准备过程可见，已落地）

M5 收口之后，剩下能在本机做、又不靠真机的那一块是**「引擎在干什么，用户看不见」**：

- 首屏几百 MB 的模型在后台下载，用户只看到 App 安静地待着（§3.5）；
- 第一次本地识别要先编译加速图，界面只说「识别中…」，看着像卡死了（§3.4.2）。

#### M6-1：首屏模型下载进度条上助手页顶部（§3.5）

`voiceEngine.downloadProgress` 早就在（`voice_engine.dart:136`），但只有语音设置页在显示它——首屏那几百 MB 的下载对用户是**完全看不见**的。

- 新增 `features/assistant/assistant_voice_progress.dart`：`AssistantVoiceProgress`，一条细进度条 + 一行阶段文字。阶段文案直接用引擎给的（`下载 Kokoro 模型` / `下载音色包` / `解压音色包` / `下载 SenseVoice 模型`），旁边带百分比。
- 助手页把它挂在顶部（引擎标签条上方）：下载结束后自己消失；失败时（`progress < 0`）显示引擎给的原因，**不画进度条**——一条永远不动的条比一句话更让人困惑。

#### M6-2：加载模型与真正在识别，是两件事（§3.4.2）

引擎早就报阶段了（`onTranscribeStage`：`loading` → `transcribing` → `done`），但会话只把 `transcribing` 当信号，`loading` 被丢掉了——于是「正在加载权重 + 编译加速图」和「正在推理」在界面上长得一模一样。

- `core/voice_engine.dart`：`_ensureAsrLoaded()` 现在有**自己的超时** `modelLoadTimeout = 120s`（**建议阈值待实测校准**）。第一次加载要编译加速图，给它单独的界限；卡死的编译不该把「正在准备本地模型」永远挂在屏幕上。（原来只有推理有 45s 上限，加载没有。）
- `core/voice_session.dart`：会话记住 `preparing`（加载中），`statusText(..., preparing: ...)` 在这段时间说「正在准备本地模型…」而不是「识别中…」。三个页面（助手 / Bot / 远控任务）都把这句话传下去。
- 新文案 `chatPreparingModel` × 4 语言。

#### M6-3：首次加速编译的说明与「先用 CPU」的指引（§3.4.2）

- 语音设置页的硬件加速开关下面补一句：首次本地识别要先编译加速模型（可能要等一会儿）；想立刻开始就先选 CPU——**CPU 会一直用到你改回自动或 NPU**（偏好落在模型旁的文件里，不是只这一次）。
- 新文案 `vsAccelFirstRunHint` × 4 语言。

#### M6-4 收口：三处「看得见却说不清」的地方（§5.9）

评审后补的三处都不是新功能，是**同一条链路上没说完的话**：

1. **引擎阶段回调只有一个槽位**。`VoiceEngine.onTranscribeStage` 是单个回调，两个聊天页可以同时活着：后一个会话占了槽位，先退出的那一个若顺手清空，后一轮就再也听不到「正在加载」——界面退回「识别中…」或干脆没反应。现在会话记住自己装进去的那个回调（`_stageHandler`），**只有槽位还是自己的才清**（`voice_session.dart:_removeStageHandler`）。
2. **超时是英文**。`StateError('model load timed out')` 经 `transcribeFailedWith` 冒泡成「识别失败：Bad state: model load timed out」——框架的前缀不是解释。两个超时现在都走 `VoiceTimeout`（`voice_engine.dart`），文案是本地化的：`voiceModelLoadTimeout`（加载超时，可稍后重试或改用系统识别）/ `voiceTranscribeTimeout`（识别超时，请再说一次）× 4 语言。
   - 顺带：加载超时后**丢掉卡住的那次加载**（`_asrLoadGen` + `_asrLoading = null`），下一次开口才是**真的重试**，而不是复用同一个永远不会完成的 future；旧加载晚到的 `finally` 也不会清掉新加载的槽位。
3. **下载失败会永远留一条红线**。`autoEnsure` 失败后把 `downloadProgress` 留在 `progress: -1`，助手页顶部从此常驻一条红字，且**无处可去**。现在：失败那一行**带一个「重试」按钮**（`AssistantVoiceProgress.onRetry`），点一下重新拉模型；引擎侧 `autoEnsure` 进场时**只清失败态**（`progress < 0`），进行中的下载**不动**——否则第二个调用者会把正在跑的进度条抹掉。
   - 失败原因默认**两行**（末尾省略号）：原因里带着失败的 URL 与原始异常，两行放不下。但一行以「…」结尾等于什么都没说——所以点那行文字（或右边的小箭头）**展开全文**，再点收起。

**收口时又补的两处（同一批评审里发现的）**

- **被丢掉的那次加载，晚回来时不能删文件**。加载超时后我们丢弃了这次加载（见第 2 点），但它的 future 可能还在跑，晚点失败时原本会 `rejectAsrFile()`——那会把**新加载刚用上的模型文件删掉**，下一次要重下 330 MB。现在只有**最新那次加载**（`gen == _asrLoadGen`）才能清快照、才能删文件。
- **对讲模式不能对超时保持沉默**。对讲模式里一次识别失败是「安静地再听一次」，这是对的；但**超时不是「没听清」**——用户等了一分半钟却什么都没发生。现在 `VoiceTimeout` 在对讲模式也会说一句（`识别失败：本地模型加载超时…`），然后才安静地重听。

**文案**

- `voiceStageDownloadFailedRetry` → `voiceStageDownloadFailed`（原句「稍后在语音引擎里重试」已不成立——重试按钮就在这一行上）
- 新增 `voiceModelLoadTimeout` / `voiceTranscribeTimeout`
- × 4 语言（zh / zh_Hant / en / mn），`flutter gen-l10n` 已重跑

**说清楚边界**

- 「正在准备本地模型」是**本地引擎**的阶段：系统识别没有模型要准备。
- 120 秒是建议阈值，待真机校准。
- 超时后丢掉的是**Dart 侧**那次加载；Go 侧若真卡死（`muASR` 持锁），下一次加载仍会在同一把锁后排队——这条只能靠真机验证。
- 对讲模式那句超时提示**没有单测**：走本地识别路径要真机原生库，宿主测试里 `localAsrReady()` 恒为 false，那条分支只能靠真机与代码走查确认。
- 「下载进行中不抹掉进度条」这条测试在宿主上只覆盖**清理规则**（只清失败态）；**第二个调用者加入同一次下载**的那条路径要真机原生库才走得到。
- 引擎标签条与失败提示的**上下顺序**（标签条在上）只在真机上出现过一次（`NativeVoice.usable` 在宿主恒为 false，标签条根本不画）。
- Go 侧那一问（把 NNAPI 图编译放到后台线程、不阻塞 ASR 首次就绪）本轮**没做**：它要真机才能验证编译线程与首帧的关系，改了也证明不了。

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **564 例通过**（M6 主体新增 5 例 + 收口新增 10 例）：
  - `test/voice_session_test.dart` 2 例——阶段槽位归属（先退出的会话不能抢走后一个的槽位）/ 只有占着槽位的会话听得到阶段
  - `test/assistant_voice_progress_test.dart` 5 例——失败留「重试」按钮 / 点它真的重试 / 不能重试时按钮不出现 / 重试清掉失败态、进行中的下载不动 / 失败原因可展开
  - `test/voice_timeout_test.dart` 3 例——两个超时各自的本地化文案，没有「Bad state」前缀

**界面快照**

- `docs/mobilebot-assistant-voice-progress.png`：助手页顶部一条下载进度（「下载 Kokoro 模型」+ 百分比），输入框上方那行是「正在准备本地模型…」。
- `docs/mobilebot-assistant-voice-progress-failed.png`：助手页**首屏**（主会话）——顶部一条红色失败原因（两行，末尾省略号）+ 右侧「重试」按钮，下面是空态（直接提问 / 三个示例）与输入框（390 逻辑宽实拍，无溢出无裁切）。**注意**：这台机器上 `NativeVoice.usable` 恒为 false，所以引擎标签条没画出来——真机上它在这条失败提示**上方**。

### 5.10 M7 实施记录（外部深链入口，已落地）

M6 之后，App 还剩一个明显的缺口：**外面点不进来**。M5-1 让三条路由「可以被重新进入」，但那说的是 App 还活着的时候；从浏览器、邮件、消息里点一个链接，App 根本不知道自己被叫醒了。

#### 链接长什么样

`maclaw://app/<App 自己的路由>`——链接后面的路径就是 App 自己的路径，所以链接读起来像它要打开的那个页面：

| 链接 | 打开 |
| --- | --- |
| `maclaw://app/rooms/42` | 房间 42 |
| `maclaw://app/cloud/task?i=<实例>&t=<任务>` | 云端任务 |
| `maclaw://app/remote/task?g=<授权>&p=<路径>&n=<名字>` | 远控任务 |
| `maclaw://app/assistant` | 助手页 |

- 手写的链接常漏掉 host，`maclaw:///rooms/42` 也认——所以 Android 清单里**只钉了 scheme**（`<data android:scheme="maclaw"/>`），`maclaw://` 本来就是这个 App 的 scheme。
- **缺 id 的链接不认**（`maclaw://app/rooms` 没有房间号，那不是链接，是笔误）——它落在一个说清楚了的「打不开」页面上，而不是一个空白页。
- 链接里的查询键与路由用的是**同一批常量**：`core/app_links.dart` 是唯一的出处，功能侧（`cloud_models.dart` / `remote_models.dart`）的常量是它的别名。两边各写各的，早晚会对不上——加了一条测试盯着这件事。

#### 客户端怎么听见链接（`core/app_links.dart` + `MainActivity.kt`）

- **没有加 `app_links` 插件**：仓库里已经有自己的平台通道（`maclawgo/update`），深链沿用同一套做法，不给发布版多加一个依赖。
- 原生侧两个通道：`maclawgo/deeplink`（方法通道，取**启动链接**）与 `maclawgo/deeplink/events`（事件通道，推**运行中来的链接**）。
- **交接口令**：链接在 Dart 侧订阅之前到达，就没人知道它。原生侧把没交出去的链接留着，谁先来谁取——Dart 侧先问「启动链接」或先订阅事件流，都只会拿到一次，不会拿两次。启动 intent 在 `configureFlutterEngine` 里**读一次**：`onNewIntent` 会换掉 intent，之后再读就拿错了链接。
- Activity 是 `singleTop`：App 在前台时再来一个链接走 `onNewIntent`，不会开出第二个 Activity。

#### 链接怎么落到屏幕上（`app.dart`）

链接到达时 App 往往**还没准备好**：账号还没加载完（路由把所有页面弹回 `/splash`），或者人还没登录（弹回 `/login`）。这时候把链接直接 `go()` 过去等于扔掉——所以：

- 链接先落在 `pendingRoute` 里；
- **只有 redirect 决定 App 去哪**：redirect 拿到 `pendingRoute` 且「已加载 + 已登录」时把它交出去。redirect 是唯一的决定点——另起一次导航会和 redirect 抢，链接就留在半路（这是实现时真踩到的：splash 回 `/` 的那次导航会把链接盖掉）。
- 没登录时链接不丢：登录完成后 session 变化 → redirect 重跑 → 链接被交出去。

#### 状态恢复（`restorationScopeId`）

`MaterialApp.router` 原来没有 `restorationScopeId`：进程被杀之后 Android 恢复 Activity，App 回到首页，人得自己再找一遍。现在设了 `restorationScopeId: 'maclawgo'`，导航栈跟着恢复——而 M5-1 的「按 id 重新解析」正好是恢复后能重建页面的前提（`extra` 没了就按 id 再取一次）。

#### 说清楚边界

- **iOS 还没做**：iOS 要在 `Info.plist` 注册 URL scheme，并在 `AppDelegate` 里把 URL 交给通道——本机（Windows）编不了 iOS，写了也证明不了。Android 这一侧是完整的。
- **链接不带凭据**：链接里只有 id（远控那条多一个任务路径与名字），页面自己按 id 去 Hub 取东西；token 不会出现在链接里。
- **没登录时链接会等**：这是有意的——人点了那个页面，登录完应该到那个页面，而不是首页。凭据过期也一样：链接要等重新验证通过（那个页面本来会拿到 401）。
- **App 正在前台时点同一条链接**：会重新走一遍（相当于刷新那个页面），不会叠一个页面。

**验证**

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **582 例通过**（新增 18 例）：
  - `test/external_link_test.dart` 13 例——四种链接各归其位 / 手写链接漏 host 也认 / 别人的 scheme 与 host 不认 / 缺 id 不认 / 不认识的路不认 / 链接的查询键与路由用的是同一批 / 平台通道的启动链接、运行中来的链接、没有原生侧不算错
  - `test/external_link_app_test.dart` 5 例——冷启动的链接等账号加载完才打开 / 没登录时来的链接等登录完才打开 / 运行中来的链接直接打开 / 凭据过期时先重新验证、链接等着 / 打不开的链接说清楚而不是什么都不发生
- Android 侧：`cd mobilebot\android; .\gradlew.bat :app:compileDebugKotlin` → **BUILD SUCCESSFUL in 8m 14s**；`:app:processDebugMainManifest` → **BUILD SUCCESSFUL in 38s**，合并后的清单里能看到 `<data android:scheme="maclaw" />`（`build/app/intermediates/merged_manifests/debug/processDebugManifest/AndroidManifest.xml`）

**界面快照**

- `docs/mobilebot-assistant-unsupported-link.png`：打不开的链接落在哪个页面。

---

## 6. 风险与取舍

| 风险 | 说明 | 应对 |
| --- | --- | --- |
| `/api/mobile/search` 是「搜索」语义 | 端点名为 search，但 `mobileStreamAgentSearchAnswer` 实际跑的是完整 agent（含 skills/mcp/memory） | 不改 Hub 语义，客户端按 SSE 事件封装；若后续觉得命名别扭，另开 Hub 侧别名路由 |
| 会话层引入 Hub 状态写入 | `mobile-agent/` 目录下已有 `state/store.db` | 会话表沿用同一 store，不新建 DB |
| iOS Metal 打通后仍可能不被选中 | iOS 设备 GPU 可用但 Metal 编译需真机 | 加 `kokoro.AccelNote()` 同款后端标签上报，UI 明示当前是否 GPU |
| 端侧加速收益不确定 | RTF 未实测，`bench_synthesize_test.go` 只在仓库内 | M4 第一步就是补遥测，**先测再优化**，避免为不存在的问题写内核 |
| 语音三副本收敛会动到 Bot 页 | 影响面超出中间助手 | M0 独立提交，保证行为等价，靠 `bot_chat_controller_test.dart` 等既有测试兜底 |
| 消费级观感与 `PRODUCT.md` 冲突 | 豆包风格偏消费级 | 明确只取布局与交互语法，配色/描边/动效守产品语言（见 1.6） |
| 32 位 Android 投入产出比低 | armeabi-v7a 需新写内核 | 先在设置页明示「32 位机型使用系统识别」，按真实用户占比再决定 |

---

## 7. 附录：受影响文件清单

**客户端（mobilebot）**

~~~text
lib/app.dart                          # 顶栏 + 助手容器 + 深链路由（按 id 重新解析，M5-1）
lib/core/chat_ui.dart                 # MessageBubble / ChatComposer / 新增 AssistantTurn/CitationBlock/VoiceOrb
lib/core/dictation.dart                # → 收敛为 core/voice_session.dart
lib/core/voice_session.dart           # 新增：统一语音会话控制器
lib/core/voice_talk.dart              # 新增：长按/松手/上滑取消手势
lib/core/voice_engine.dart            # ASR/TTS 双 worker；M6-2/4：加载超时、VoiceTimeout 本地化、失败态可清
lib/core/voice_worker.dart            # 拆成 ASR/TTS 两个常驻 isolate
lib/core/voice_metrics.dart           # 新增：RTF / 推理耗时 / 合成速度（M4a 已落地）
lib/core/voice_assets.dart              # 模型与偏好文件（M4b-2/3：<model>.hwaccel，两个模型各一份）
lib/core/speech_text.dart                # 读报文本：屏幕策略（摘要）/ 语音策略（整段 + 剩余，M5-2）
lib/core/native_voice.dart            # iOS 可用性 + 后端标签（M4b-1/3：VoiceASRBackend / VoiceTTSBackend，两个都是可选导出）
lib/features/assistant/assistant_screen.dart   # 改造成会话容器
lib/features/assistant/session_drawer.dart     # 新增
lib/features/account/voice_diagnostics_card.dart  # 新增：语音设置页的诊断卡片（M4a）
lib/features/account/voice_accel_switch.dart     # 新增：硬件加速开关（M4b-2）
lib/features/account/voice_live_transcript_switch.dart # 新增：实时转写开关（M5-4）
lib/features/account/voice_settings_sheet.dart  # 实时转写开关（M5-4）
lib/features/assistant/assistant_engine_strip.dart # 新增：助手页顶部的后端标签条（M4a）
lib/features/assistant/assistant_voice_progress.dart # 新增：首屏语音模型下载进度条（M6-1）；M6-4：失败态带「重试」
lib/features/assistant/assistant_api.dart      # 会话 API
lib/features/bots/bot_chat_screen.dart # 改用 voice_session；M5-3：聊天骨架 + 共享空态
lib/features/bots/bot_llm_screen.dart   # M5-3：列表骨架
lib/features/bots/bot_desktop_screen.dart # M5-3：统一等待块
lib/features/rooms/rooms_screen.dart    # M5-3：列表骨架
lib/features/cloud/cloud_screen.dart    # M5-3：三处加载态统一
lib/features/remote/remote_task_screen.dart # 改用 voice_session
lib/core/theme.dart / ui_kit.dart      # 视觉 token + 新组件；M5-3：SkeletonMessages / AppLoading / EmptyState.leading
lib/l10n/app_{zh,en,zh_Hant,mn}.arb     # 文案；M5-4：vsLiveTranscript / vsLiveTranscriptHint；M6-4：voiceModelLoadTimeout / voiceTranscribeTimeout / voiceStageDownloadFailed
lib/core/deep_link.dart                # 新增：按 id 取回对象再挂屏（M5-1）；M7：UnsupportedLinkScreen
lib/core/app_links.dart                # 新增：外部链接词汇 + 平台通道（M7：scheme/host、路由映射、共享查询键）
native/voiceffi/main.go                # mu → muTTS / muASR；M4b-1 新增可选导出 VoiceASRBackend；M4b-3 新增可选导出 VoiceTTSBackend
android/app/src/main/AndroidManifest.xml # M7：maclaw:// 的 VIEW intent-filter
android/app/src/main/kotlin/top/maclaw/mobilebot/MainActivity.kt # M7：深链通道 + onNewIntent
tool/build_voice.cmd                   # armeabi-v7a
tool/build_voice_ios.sh                # 新增
~~~

**Hub**

~~~text
hub/internal/httpapi/router.go                    # 注册会话路由
hub/internal/httpapi/mobile_agent_sessions.go     # 新增
hub/internal/httpapi/mobile_agent_jobs.go         # job 增加 session_id
~~~

**corelib（端侧加速）**

~~~text
corelib/tts/kokoro/metal_darwin.go       # → darwin || ios
corelib/tts/kokoro/metal_other.go        # → !darwin && !ios
corelib/asr/sensevoice_metal_darwin.go   # → darwin || ios
corelib/asr/sensevoice_metal_other.go    # → !darwin && !ios
corelib/npu/nnapi/                        # iOS 侧降级路径确认；M4b-2/3：accel_pref.go（两个引擎共用的加速偏好）
corelib/tts/kokoro/backend.go              # 新增：朗读侧后端标签（M4b-3）
corelib/tts/kokoro/albert_npu.go           # 读加速偏好；成功存 npu，退出时清空
corelib/tts/manager.go                     # Manager.BackendLabel()（Peek 已加载的模型）
mobilebot/native/perfcpus/                # iOS 等价实现
~~~
