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
- NPU 首次编译的冷启动：`sensevoice_npu.go` 有编译缓存，但首次编译是一次性停顿，需在设置页显示「NPU 图编译中」并允许用户选择「等待加速」或「先用 CPU」
- NNAPI 图编译放到**后台线程**，不阻塞 ASR 首次就绪

**3.4.3 性能遥测（当前完全空白）**

新增 `mobilebot/lib/core/voice_metrics.dart`，并让 FFI 侧回传：

| 指标 | 用途 |
| --- | --- |
| ASR RTF（实时率 = 音频时长 / 推理耗时） | 判断是否达实时。**建议阈值（待实测校准）**：>0.5 视为不合格 |
| ASR 首字延迟（音频结束→文本可用） | 体感直接来源 |
| TTS 首音频延迟（提交→第一段出声） | 对讲体感 |
| TTS 合成速度（字符/秒） | 决定是否需要分段预合成 |
| 当前后端标签：`npu` / `cpu-i8mm` / `cpu-sdot` / `cpu-avx2` / `system` | 让加速可见 |

上报到独立遥测端点或本地日志 + 「我的 → 诊断」页展示。参照 `corelib/agentruntime/metrics.go:46-47` 的 `FirstTokenMilliseconds` 形状。

**3.4.4 开关与可见性**

- 「我的 → 语音」新增：**识别引擎**（系统 / 本地）、**合成引擎**（系统 / Kokoro）、**硬件加速**（自动 / CPU / NPU）、**实时转写**（开/关）
- 复用现有 `voice.asr.engine` / `voice.tts.engine` 偏好键（`core/voice_engine.dart:92`、`:109`），新增 `voice.asr.hwaccel`（对齐环境变量 `MACLAW_SENSEVOICE_NPU` / `MACLAW_Q8P_ISA` 的语义）
- 当前后端标签常驻显示在助手页顶部（如「本地识别 · NPU」）

**验收（阈值是本计划提出的目标值，需在 M4 第一步实测后校准）**

- iOS 打包后本地识别可用，**目标** RTF < 0.3
- Android 高端机命中 NPU，中端机命中 `i8mm`
- 「我的 → 诊断」能看到 ASR/TTS 实时率与当前后端

---

### 3.5 【P1】流式与性能

| 现状 | 目标 | 改动 |
| --- | --- | --- |
| 助手 1.6s 轮询 job（`assistant_screen.dart:67`） | SSE 增量 | 改用 `/api/mobile/search` SSE（3.3） |
| 助手无 token 流 | 首字 < 1s | 同上 |
| Bot 页 20s journal 长轮询 + 1.6s run 轮询（`bot_chat_controller.dart:227-233`） | 保持长轮询但缩短感知延迟 | 保留 `wait=20`（Hub 侧一次最多挂 ~25s），仅把 run 轮询在有 `delta` 时降频 |
| 附件上传 1.2s 轮询 | 事件化 | 复用现有 `PATCH /api/mobile/documents/upload/{taskId}/result` |
| 首屏模型下载无进度 | 可见 | `voiceEngine.downloadProgress`（`voice_engine.dart:85`）已在，但只在设置页显示；改为助手页顶部一条进度条 |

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
| 空态不统一 | `app.dart:283` 用裸 `CircularProgressIndicator`；助手页/Bot 页各自手绘空态 | 统一用 `ui_kit.dart` 的 `EmptyState` / `SkeletonList` |
| 深链依赖 `state.extra` | `app.dart:156-177`、`:178-200`、`:201-223` 进程重启后退化为错误页 | 改为按 id 重新解析 |
| `flutter_tts` 进程级通道争用 | `core/speech_readback.dart:76-240` 用 `Expando` 打补丁 | 对讲上线后优先走 Kokoro（自有 FFI，无通道争用），系统 TTS 降级为备选 |
| 朗读有损 | `core/speech_text.dart` 480 字摘要 / 1200 硬上限 | 对讲场景改为分段流式朗读（`voice_engine.dart` 的 `speakSegments` 已支持分段预合成） |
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
| **M3 对讲** | 长按说话、松手发送、上滑取消、打断、并行 ASR/TTS、宠物三态 | 对讲可用 | M0 |
| **M4 加速** | iOS 通路 + Metal ios 约束 + 遥测 + 诊断页 + 开关 | iOS 本地识别可用 | 独立，可并行 |
| **M5 收口** | 视觉统一（`MessageBubble` 收敛、抽屉/卡片定稿）、深链修复、测试补齐 | 可发版 | M1–M4 |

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
lib/app.dart                          # 顶栏 + 助手容器
lib/core/chat_ui.dart                 # MessageBubble / ChatComposer / 新增 AssistantTurn/CitationBlock/VoiceOrb
lib/core/dictation.dart                # → 收敛为 core/voice_session.dart
lib/core/voice_session.dart           # 新增：统一语音会话控制器
lib/core/voice_talk.dart              # 新增：长按/松手/上滑取消手势
lib/core/voice_engine.dart            # ASR/TTS 双 worker
lib/core/voice_worker.dart            # 拆成 ASR/TTS 两个常驻 isolate
lib/core/voice_metrics.dart           # 新增：RTF / 首字延迟 / 后端标签
lib/core/native_voice.dart            # iOS 可用性 + 后端标签
lib/features/assistant/assistant_screen.dart   # 改造成会话容器
lib/features/assistant/session_drawer.dart     # 新增
lib/features/assistant/assistant_api.dart      # 会话 API
lib/features/bots/bot_chat_screen.dart # 改用 voice_session
lib/features/remote/remote_task_screen.dart # 改用 voice_session
lib/core/theme.dart / ui_kit.dart      # 视觉 token + 新组件
native/voiceffi/main.go                # mu → muTTS / muASR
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
corelib/npu/nnapi/                        # iOS 侧降级路径确认
mobilebot/native/perfcpus/                # iOS 等价实现
~~~
