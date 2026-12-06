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

> **进度**：M1 流式（§5.2）、M2 会话（§5.3）、M3 对讲 + 会话内多任务（§5.4）已落地；**M4 端侧加速进行中**——M4a 遥测 + 诊断卡片 + 后端标签条、M4b-1 细粒度后端标签（可选导出）、M4b-2 硬件加速开关（自动 / CPU / NPU）、M4b-3 TTS 侧后端标签（可选导出 `VoiceTTSBackend`）与「同一个开关也管朗读」已落地（§5.5），M4b 余下（iOS 通路 / 真机数值）；**M5 收口**——M5-1 深链按 id 重新解析（§5.6）、M5-2 朗读不再半路截断（§5.7）、M5-3 空态统一、M5-4 实时转写（§5.8）已落地；M5 剩下的只有 M4 余下（iOS 通路 / 真机校准），那两件本机做不了。**M6 语音准备过程可见**——首屏下载进度条、「正在准备本地模型」、首次加速说明与「先用 CPU」指引（§5.9）已落地；收口三处也补完：引擎阶段回调的槽位归属、超时文案本地化、下载失败留「重试」且失败状态能清掉（§5.9 M6-4）。**M7 外部深链入口**——`maclaw://app/<路由>` 可以从外面把 App 叫到指定页面（房间 / 云端任务 / 远控任务 / 助手页），链接在 App 还没准备好时等它准备好，进程被杀后导航栈也恢复（§5.10）。**M8 会话层收口**——会话可置顶（抽屉行首图钉 + 菜单项）、历史改成「开屏一页 + 按需加载更早」（前插时人在顶部不补偿，位置是精确的）（§5.11）。**M9 前缀路由**——一句「让张三 帮我查天气」直接交给那个人自己的 Bot 跑：Hub 侧新增 bot 目标（归属校验、SSE 答案、会话记归属、后台 job 也走 Bot），客户端侧新增纯函数前缀解析与气泡上的 Bot 标记（§5.12）。**M10 轮次生命周期**——前台那一轮可以停（取消订阅 → 关连接 → Hub 侧停活）、长任务自动转后台（本地降级：任务卡 + 输入框解锁，答案落回它被问的位置）、任务卡显示 Hub 侧的思考轨迹（§5.13）。**M11 实时通道**——手机端接上 Hub 已经有的 realtime 推送：附件上传与后台任务卡从「定时轮询」变成「推送优先、轮询兜底」，Hub 侧只补了推送 payload 里缺的思考轨迹（§5.14）。**M12 NPU 图编译挪后台线程**——第一次本地识别不再等加速器把图编出来（CPU 先跑、编好了自动切 NPU），设置页会说「NPU 图编译中」（§5.15）。**M13 Bot 页 run 轮询降频**——run 轮询按「Hub 还在报状态」降频：短轮次全程 1.6s 不变，长轮次 4s / 8s，没动静立刻回快档；答案仍然走 run 轮询的 200，口径与取舍写在 §5.16。**M14 视觉体系收口**——三个聊天面（助手页 / Bot 页 / 远控页）统一走 `core/chat_ui.dart` 的 `ChatTurn`：0.82 屏宽、bottom md 间距、助手头像 30px 圆角方（保留 M3 的三态）；来源块搬进共享层；气泡与会话抽屉的对比度按 WCAG 公式实算，深浅两套都过 AA（§5.17）。**M15 对讲大圆麦克风**——§3.6 最后一个共享件：对讲时在输入栏上方升起一颗 96px 的球，球心是浅色圆盘上的麦克风，球外是一圈跟着输入电平走的径向条（系统识别不产电平时球自己呼吸）；球说「松开发送 / 松开取消」，输入栏那行改说听到的词；轻点不闪球；球只吃对话区的空间，手指按着的麦克风键一帧不动（§5.18）。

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
- NPU 首次编译的冷启动：`sensevoice_npu.go` 有编译缓存，但首次编译是一次性停顿，需在设置页显示「NPU 图编译中」并允许用户选择「等待加速」或「先用 CPU」 | ✅ **M12 已落地**（§5.15）：图编译挪到后台线程，**第一次识别不再等它**（先用 CPU，编好了自动切 NPU），设置页显示「NPU 图编译中」；M6-2 / M6-3 的界面分开说「正在准备本地模型…」与「先用 CPU」指引仍在（§5.9） |
- NNAPI 图编译放到**后台线程**，不阻塞 ASR 首次就绪 | ✅ **M12 已落地**（§5.15）：编译在 goroutine 里跑，模型先以 CPU 路径可用；状态机（compiling / ready / failed）经一个**可选**导出报到设置页 |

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
| Bot 页 20s journal 长轮询 + 1.6s run 轮询（`bot_chat_controller.dart:227-233`） | 保持长轮询；run 轮询降频（代价：答案最多晚 2.4s 上屏、进度行最多 4s 刷新一次） | ✅ **M13 已落地**（§5.16）：保留 `wait=20`（Hub 侧一次最多挂 ~25s）；run 轮询改成「Hub 还在报状态才降频」——短轮次全程 1.6s 不变，跑久了的轮次 4s / 8s，一旦没动静立刻回快档。**口径的方向改了**：run 轮询的 200 就是答案本身（journal 里没有 Hub 自己写的回复），所以「安静」时必须快问，「还在报状态」才敢降频 |
| 附件上传 1.2s 轮询 | 事件化 | ✅ **M11 已落地**（§5.14）：走 Hub 已有的 realtime 推送（`document_task` 事件，payload 与状态接口同形状），**没有新增端点**；轮询保留作兜底 |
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

| 组件 | 落点 | 复用 | 状态 |
| --- | --- | --- | --- |
| `SessionDrawer` | `features/assistant/session_drawer.dart` | 新建（参考 `features/remote/history_rows.dart` 的行样式） | ✅ M2/M8 |
| `ConversationHeader` | `features/assistant/` | 新建 | ❌ 没抽：助手页顶栏就是 AppBar + 会话名，抽一层只多一层壳（§5.17） |
| `AssistantTurn` | `core/chat_ui.dart` | **从 `remote_task_screen.dart:2703` 提取**（左侧 30px 圆角方头像 + `auto_awesome` 图标 + 可折叠思考块 + 产出卡片） | ✅ M14 落地，但**改叫 `ChatTurn`**：它服务两种角色，叫 AssistantTurn 名不副实（§5.17） |
| `CitationBlock` | `core/chat_ui.dart` | 新建 | ✅ M14：从助手页的 `AssistantSources` 搬来，那个文件删了（§5.17） |
| `TaskCard` | `core/ui_kit.dart` | 新建（会话内后台任务） | ❌ 没抽：它绑着会话内的后台任务模型，搬进共享层等于让 `core/` 知道会话状态（§5.17） |
| `VoiceOrb` | `core/chat_ui.dart` | 新建；对讲中的大圆麦克风 + 波形，使用 `guiapp/petpack` 的 listening/speaking 贴图或等效动画 | ✅ **M15 已落地**（§5.18）：选了等效动画，不是 petpack 贴图——贴图没有「说话的波形」这一态，还会把桌面宠物的消费级观感带进聊天页。球心是浅色圆盘上的麦克风（发丝描边），球外是一圈**跟着输入电平走的径向条**；系统识别不产电平时球自己呼吸。轻点不闪球（按住 320ms 才出现） |

**统一**

- `assistant_screen.dart:950+` 的自绘 `_bubble` → 改用 `chat_ui.dart` 的 `MessageBubble`（助手侧无气泡平铺正文，用户侧填充气泡），与 Bot 页统一 ✅ **M14 已落地**：三个聊天面统一走 `ChatTurn`（0.82 屏宽 / bottom md 间距 / 助手头像 30px 圆角方），原来三套数收成一套（§5.17）
- 深浅色双主题对齐（当前 `app.dart:49-50` 未设 `themeMode`，跟随系统，保持）

**验收**

- 助手页与 Bot 聊天页的气泡、间距、字号完全一致 ✅ **M14 已落地**：助手页 / Bot 页 / 远控页统一走 `core/chat_ui.dart` 的 `ChatTurn`；对比度按 WCAG 2.1 公式实算，深浅两套主题各 5 组全部 ≥ 4.5:1（`mobilebot/test/chat_visual_test.dart`）
- 会话抽屉在深浅色下都通过 WCAG AA ✅ **M14 已落地**：同上，深浅两套各 5 组（用户气泡 / 助手正文 / 抽屉元信息 / 头像图标 / 来源块标题）全部过线，现在被测试钉住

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

> **M8 已收口**：限制 2 与限制 4 在 §5.11 收掉（开屏一页 + 「加载更早」；抽屉置顶入口）。限制 1 与限制 3 仍然成立。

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

> ⚠️ **前两张图是 M3 的样子，后来变了**：「松开发送 / 松开取消」这句话在 **M5-4** 之后不再长在输入栏上方（实时转写开着时，词直接进对话流），在 **M15** 之后更是归了对讲球所有（§5.18）。现行样子看 `docs/mobilebot-assistant-live-transcript.png` 与 `docs/mobilebot-assistant-talk-orb.png`。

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

> 这张表里的限制 1 已由 **M9** 关闭（§5.12）；限制 **2 / 3 / 5** 已由 **M10** 关闭（§5.13）。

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

### 5.11 M8 实施记录（会话层收口，已落地）

M7 之后，会话层还剩两件 M2 当年就记下、但一直没做的收口：

- **限制 2**：历史最多回补 5 页 × 100 条，超长会话看不到最早期；
- **限制 4**：`pinned` 只有 Hub 端支持，客户端没有置顶入口。

这次把两件一起收掉，并且在写的过程中发现会话层有三个既有缺陷。

#### 勘查：Hub 侧早就齐了，缺的只是客户端

| 能力 | Hub 侧 | 客户端（改前） |
| --- | --- | --- |
| 会话列表排序 | `mobile_agent_sessions.go:296-311`：置顶优先 → `updated_at` 倒序 → id 升序 tiebreak | 按收到的顺序渲染，本来就对 |
| 置顶写入 | `:336-338` `mobileAgentSessionUpdate(…, pinned)`；`:353-355` 落库；`:724-748` PATCH 处理器 | **没有入口** |
| 历史翻页 | `:377-418` `?limit=&before=<RFC3339Nano>`，页内 oldest-first，`has_more` | **一次性回补 5 页** |

所以 M8 一行 Hub 代码都没改——这是 M2 契约一次给足的回报：Hub 给足能力，客户端按需接。

#### M8-1：置顶

- 抽屉每行行首多一个**图钉**（`session_drawer.dart:429`，13px，`onSurfaceVariant`，语义标签是本地化的「已置顶」）——不是徽章，是一个安静的小标记。
- 行内 ⋮ 菜单多一项「置顶 / 取消置顶」（`session_drawer.dart:264`、`:380-385`），随当前状态换词。
- 点了之后走 `AssistantSessionsController.pin(id, pinned)`（`session_store.dart:410`）→ `PATCH /api/mobile/agent/sessions/{id}` → 刷新列表。
- **客户端不自己排序**：置顶后的顺序是 Hub 给的。客户端再排一次就会和 Hub 的口径漂移。

#### M8-2：「加载更早」

- 开屏只拉**一页**（`_historyPageSize = 100`，`assistant_screen.dart:120`）。开屏要快，旧轮次一次点击就到。
- 历史顶部多一行「加载更早」（`_LoadEarlierRow`，`assistant_screen.dart:1957`）。点了按 `before=<最老一条的时间戳>` 往前翻一页，前插到列表最前面。
- 前插后没有更早的了，这一行自己消失（`has_more` 为 false，或这一页没带来新东西）。
- 失败会说清楚（「加载更早的历史失败」），并且**按钮还在**——失败不等于历史到头。

#### 顺手修掉的三个既有缺陷

1. **超过 100 轮的历史顺序是乱的**。旧的 `_loadSessionMessages` 循环 5 页，把 `[最新页][更旧页]` 直接拼在一起，于是页与页之间是倒着的。新设计（一页开屏 + 按需前插）天然按时间顺序，缺陷随之消失。
2. **会话打开停在最旧的一条**。列表从上往下排，加载完历史没有滚到底——人回到一条会话，看到的是一百轮之前的第一句话。现在加载完落到最新一条（`_scrollToEndSettled`，`assistant_screen.dart:323`）。
3. **翻页途中切会话会把「加载更早」卡死**。旧页回来时发现会话已经换了就直接丢弃，却没把 `_loadingHistory` 放下，按钮从此一直是灰的。现在丢弃时会把标志复位（`assistant_screen.dart:1223` 附近）。

#### 一个值得记的技术决定：前插之后怎么保持位置

懒加载列表的 `maxScrollExtent` 是**估算值**（没量过的高处条目按平均高度估），所以「按 extent 差值补偿」天生有误差——实测在 4000 多像素的列表上，50 条前插能偏 50 多像素。

所以规则改成两条：

- **人在顶部**（`_loadEarlierTopSlack = 56` 像素以内，`assistant_screen.dart:355`）：**不补偿**。他要的就是更早的轮次，新轮次长在顶上，视野不用动，结果是精确的。
- **人已经往下读了**：尽力补偿（按 extent 差值），误差在列表高度的百分之几以内；总比整段内容被顶走强。

#### 验证

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **591 例通过**（M7 的 582 + 本次 9）
- 新增 `test/assistant_session_history_test.dart` 6 例：
  - 开屏只拉一页（`limit=100`、无游标）、并且停在最新一条；
  - 点「加载更早」→ 第二次请求带 `before=最老一条`、更早的轮次前插且顺序正确、按钮随后消失；
  - 读得更靠下时前插，读者看的那一轮还在屏幕上、也没有被顶走；
  - 翻页失败 → 说出失败原因、按钮仍可用；
  - 翻页途中切会话 → 旧页被丢弃、另一条会话的轮次不受影响、按钮不卡死；
  - 抽屉置顶 → Hub 收到 `pinned=true`、抽屉出现图钉。
- `test/session_drawer_test.dart` 扩到 14 例（新增：置顶标记与语义标签、菜单「置顶 / 取消置顶」、没有置顶回调时菜单里没有这一项）
- 既有用例未改动，全部仍通过。

#### 界面快照

- `docs/mobilebot-assistant-session-pinned.png`：抽屉里置顶的会话——行首一个小图钉，不是一块徽章；当前会话仍是 3px 蓝轨 + 低透明洗。
- `docs/mobilebot-assistant-load-earlier.png`：历史顶部的「加载更早」——它在轮次**上面**，所以更早的轮次是从上面长出来的。

#### 已知边界

- **时间戳精度**：Hub 存纳秒、客户端游标是微秒（`DateTime`）。落在同一微秒里的两条轮次会跳过一条——一轮问答之间差 1 毫秒（用户轮 `now`、助手轮 `now+1ms`，`mobile_agent_sessions.go:556`/`:570`），实际不会发生。
- **真机未验证**：翻页的手感、置顶的多设备同步（手机置顶 → 桌面列表也置顶）都要连真 Hub 与两台设备。
- **会话层没有平台分支**：iOS 侧不需要额外工作（与 M7 的 iOS 深链缺口无关）。

### 5.12 M9 实施记录（前缀路由：把一句话交给指定的 Bot，已落地）

M8 之后，助手页还差一件 §2.1 早就写下的事：**「同时把 Y 发给张三」**。人在助手里问一句，这件事由谁来做，现在只能整条丢给助手。

这一轮做的就是这个：**一句话里带上收件人**。

#### 为什么走 Hub，而不是客户端直连 Bot

Bot 是 Hub 侧的一等公民（每个 Bot 就是一个 MaClawSrv agent 实例），但助手页的轮次生命周期（SSE / 后台 job / 会话归属 / 任务卡）是助手页自己的一套。三条路：

| 方案 | 结论 |
| --- | --- |
| 客户端直连 Bot 的 run 轮询接口 | 要在手机里**再建一套**轮次生命周期，和 M10（前台那轮可取消 / 长任务转后台）打架 |
| 不做 | 「让某个 Bot 做事」这件事继续没有入口 |
| **Hub 加 bot 目标**：移动端搜索带 `bot_id`，Hub 用该 Bot 自己的实例、工具、记忆跑这一轮，答案照样走 SSE | **采纳**（用户选定） |

第三条能复用现成的一切：答案的形状还是 `meta → delta → done`，轮次照样落进会话，后台任务照样是 job。

#### 勘查（先看清楚 Hub 已经有什么）

| 事实 | 证据 |
| --- | --- |
| 移动端搜索**没有** bot 字段，agent loop 也没有 bot 参数 | `mobile_handlers.go:2747` `mobileSearchRequest`、`mobile_agent.go:103` `mobileRunAgentLoop` |
| Hub 的 Bot = 一个 MaClawSrv agent 实例（id/name/instance_id/desktop_mode/node_id…），**人设不在 Hub** | `hub/internal/botmgmt/service.go:121` |
| Bot 的同步问答入口 | `hub/internal/botmgmt/access.go:655` `PostMessagePhaseIn`；`bot_user_handler.go:557` 证明不带 `Prefer: respond-async` 时 Hub 同步等 run 完再 200 |
| 答案的形状 | `botmgmt/access.go:158` `Reply{Text, SendToUser, Files, Images, TaskOutcome}` |
| router 里 `botSvc` 本来就在作用域内 | `router.go:998`（search）、`:1009-1014`（agent jobs） |
| 客户端已经有一份自己的 Bot 列表 | `mobilebot/lib/features/bots/bots_controller.dart:166` `botsProvider` |

#### Hub 侧

- **新增 `hub/internal/httpapi/mobile_search_bot.go`**：`mobileBotRunner` 接口（`PostMessagePhaseIn` + `BotsForUser`）、归属校验（`:43`）、跑一轮并取答案（`:86`）、SSE 包装（`:237`）。
- `mobileSearchRequest` 加 `bot_id` 与 `client_message_id`（`mobile_handlers.go:2772`）；`MobileSearchHandler(identity, runner, llmHandlers...)`。
- **bot 分支在联网搜索之前**（`mobile_handlers.go:2819`）：一句给 Bot 的话不是搜索，搜索失败不该把它吞掉。
- **归属校验**：目标必须在这个人自己的 Bot 列表里，否则 `404 BOT_NOT_FOUND`（不是别人的 Bot 就没资格进流水线）；账号没开通 Bot 功能是 `403 BOT_DISABLED`。
- **后台任务也走 Bot**（`mobile_agent_jobs.go:628` `mobileRunAgentBotJob`）：job 记录带 `bot_id`/`bot_name`，任务卡上写一行「→ 张三」说明谁在忙。
- **会话轮次记归属**（`mobile_agent_sessions.go:521` `mobileRecordSessionTurnForBot`）：问题与答案两条消息都带 `bot_id`/`bot_name`，消息负载里一起给客户端（`mobileAgentMessagePayload`）。

#### 客户端侧

- **新增 `mobilebot/lib/features/assistant/bot_route.dart`**：纯函数 `parseBotRoute(text, bots)`（`:32`）。只有**显式标记**才算地址：「让张三 …」「问李四 …」「@王五 …」。
- `assistant_api.dart`：`streamAnswer` / `createJob` 加 `botId` 与 `clientMessageId`，落到请求体的 `bot_id` / `client_message_id`。
- `assistant_screen.dart`：发送前解析（`:395`、`:416`），用户气泡上多一行机器人图标 + Bot 名（`:1642`），**重试保持同一个目标**。

#### 四个值得记的决定

1. **只认显式标记**。「让 / 问 / @」三个词，不认「张三，帮我……」这种裸称呼。把一句普通问句悄悄路由走，比不路由坏得多。
2. **名字后面要有分隔符**（空格 / 逗号 / 冒号）。否则「让张三丰讲个笑话」会被读成「张三」+「丰讲个笑话」。没有分隔符就当普通问题。
3. **每一轮一个 `client_message_id`**。SSE 断了退回 job 路由时，用的是同一把钥匙——srv 会重放同一轮，而不是把同一个问题跑两遍。证据在 Hub 侧：`hub/internal/botmgmt/access.go:1219-1227` 把它放进请求体的 `client_message_id`，注释写明「A repeated key replays the run it already started」；MaClawSrv 侧它就是 `Idempotency-Key`（`MaClawSrv/API_MANUAL.md:5633`）。
4. **`continue_session` 传 Bot 自己的 id**。srv 的语义是「the bot id itself means a new, independent message」（`hub/internal/botmgmt/desktop_admit.go:323-334`）：这一轮是这个 Bot 的主会话里的一条**新消息**（主会话正忙时另开一个线程），不去碰 sticky / 内容路由那套启发式，行为可预期。Bot 的主会话里仍有它之前那几轮，所以上下文还在。

#### 验证

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **605 例通过**（M8 后的 591 + 本次 14）
- 新增 `test/bot_route_test.dart` **10 例**：三种前缀、逗号当分隔符、最长名优先、没有分隔符不算地址、只以名字开头不算地址、不是自己的 Bot 不算地址、没有问句不算地址、空问题 / 空列表、去地址必须在开头。
- `test/assistant_screen_test.dart` 新增 **2 例**：带地址的问题带着 `bot_id` 走、气泡上出现 Bot 名；没有地址的问题照旧给助手（`bot_id` 为空）。
- Hub：新增 `hub/internal/httpapi/mobile_search_bot_test.go` **8 例**：SSE 帧顺序（meta/delta/done）与 `bot_id`/`bot_name`、轮次落进会话且带归属、外人的 Bot 被拒（且**一次都没被问**）、job 跑 Bot 并把答案落进会话、job 也拒外人的 Bot、没有 runner 时助手自己的路仍然通、带附件的一轮被拒（搜索与 job 两条路，Bot 一次都没被问）。
- 客户端解析层：`test/assistant_sse_test.dart` 新增 **1 例**，把 Hub 为 Bot 写的那几帧（`citations: null`、没有 `tool_events`、`llm_mode=maclaw_bot`、多出来的 `bot_id`/`bot_name`）原样喂进解析器——确认这一轮读起来和普通轮次一样。
- 客户端重试：`test/assistant_screen_test.dart` 新增 **1 例**——失败的轮次点「重试」之后**仍然交给同一个 Bot**（称呼已经不在气泡里了，目标必须记在这一轮上）。
- `go vet ./hub/internal/httpapi/` 通过；`go test ./hub/internal/httpapi/ -run 'TestMobileAgent|TestMobileSearch|TestMobileBot'` 通过。

#### 界面快照

- `docs/mobilebot-assistant-bot-route.png`：助手页里一句「让张三 帮我查一下明天天气」——用户气泡第一行是机器人图标 + Bot 名，第二行是**去掉称呼之后**的问题；下面是这个 Bot 的回答。称呼被吃掉了，但气泡上写着它交给了谁，所以那句话的意思没有丢。
#### 已知边界

- **Bot 没有 token 流**：答案在 run 结束**一次性**到达。SSE 的形状不变（`meta → delta → done`），但 delta 是一整段，不是逐字。
- **SSE 断开 = 这一轮死掉**：`r.Context()` 随客户端断开而取消，Bot 的 run 会跟着停。M10 把「长任务自动转后台」补上了（§5.13），但它是**本地降级**（这一轮继续跑在同一条流上）：App 被系统杀掉这一轮仍然没了，真正的跨进程续跑留给后续。
- **Bot 产出的文件/截图先落在 Bot 自己的会话里**，移动端这一轮只拿文本。
- **带附件的一轮不能交给 Bot**：Bot 的流水线只吃一段文字，绑定的草稿或录音会在路上被丢掉——那等于让用户以为自己的文档被读过。所以 Hub 明确拒绝（`400 BOT_ATTACHMENT_UNSUPPORTED`，搜索与 job 两条路都拒），而不是假装读过。客户端这轮没做「附件 + Bot」的组合提示，留给 M10 一起处理。
- **Bot 列表是异步的**：客户端首屏如果还没加载完 Bot 列表，第一句话里的前缀认不出来（照旧给助手）。列表在助手页打开时就开始加载（`initState` 里 `ref.read(botsProvider)`）。
- **真机 + 真 Hub 端到端没跑过**：Bot 真的跑一轮要连真 srv 与真 Bot。

### 5.13 M10 实施记录（轮次生命周期：前台可取消 / 长任务转后台 / 任务卡显示思考轨迹，已落地）

M3 留下的三条限制（§5.4 的 2 / 3 / 5）在这一轮一起收掉。它们其实是同一件事：**一轮的生命周期由客户端说了算**。之前那一轮是「发出去就没法管了」——不能停、跑久了只能干等、过程看不见。

#### 先证伪：`async*` 根本停不下来

动手前先量了一次「取消到底能不能生效」。结论是不能，而且不是「慢」，是**永不返回**：

| 测的东西 | 结果 |
| --- | --- |
| `async*` 生成器挂在 `await for` 上（等下一行），取消订阅 | `cancel()` 的 future **2 秒后仍未完成**，`finally` **没跑** |
| `async*` 生成器挂在 `await` 上，取消订阅 | 同上 |

（探针脚本跑完即删。）

这意味着：原来 `streamAnswer` 写成 `async*`，里面的 `finally { client.close(force: true); }` **在取消时根本不会执行**——连接不会关，Hub 侧 `r.Context()` 不会取消，服务端会继续把这一轮算完、继续烧 token。「加个停止按钮」如果只改客户端 UI，是假的。

所以 M10 的第一步不是 UI，是**把流改成可立刻打断的形状**。

#### 传输层：控制器，不是生成器

`assistant_api.dart` 的 `streamAnswer` 从 `async*` 改成 `StreamController`：

- `controller.onCancel` → `client.close(force: true)`：断连即刻发生，Hub 立刻看到请求上下文没了（委派 provider 用的是 `http.NewRequestWithContext(ctx, …)`，ctx 一取消，LLM 调用就中止）。
- 取消**不 await**：`StreamSubscription.cancel()` 只有在流关闭之后才会完成（实测），等它等于等这一轮结束。断连本身是同步发生的，等的是没有意义的。

这条同时修掉一个更隐蔽的问题：之前**断开连接不等于取消**——`await for` 结束后才 `finally` 关客户端，中间那段时间服务端一直在跑。

#### 轮次生命周期：`_TurnHandle`

`assistant_screen.dart` 里那一轮从「一个 `await for`」变成「一个句柄」：

| 部件 | 职责 |
| --- | --- |
| `_TurnHandle` | 这一轮的订阅、结束信号、是否被人停过、是否收到过东西、后台任务 |
| `_runTurn` | 订阅、收事件、收尾；**「什么都没收到 → 退回 job」与「收到过 → 绝不问第二遍」两条规则原样保留** |
| `_stopForegroundTurn` | 取消订阅 → 关连接 → Hub 停活；气泡标「已停止」；**绝不退回 job** |
| `_demoteTurn` | 长任务转后台 |
| `_stopLiveTask` / `_dropTask` | 停 / 丢一个后台任务 |

两条最容易写错的规则都保住了：

1. **取消绝不退回 job**。退回 job 意味着「同一句话再问一遍」——人刚点了停止，结果后台又跑了一遍。
2. **什么都没收到才退回 job**。收到过就说明 Hub 已经在跑这一轮，再问一次就是跑两遍。

另外，取消订阅**不会触发 `onDone`**，所以结束信号由取消方自己放（`handle.done.complete()`），否则 `_busy` 永远卡住，停止按钮点完还在。

还有一处容易漏的：取消可能正好落在**退回 job 的路上**（流断了、job 刚建好）。这时 `_runJobTurn` 必须在 `createJob` 返回后先看一句「这一轮是不是已经被人停了」，是就把 job 也停掉——否则 Hub 上会留一个没人等的 job，它照样跑完、照样烧 token、照样把答案写进会话。

#### 顺手修掉的两处口径

1. **正文在写的时候就上屏**。原来 pending 的气泡只有一个转圈和工具步骤，正文要等这一轮结束才出现——M1 记的「不再等整段跑完才出字」其实只做到了「不再等整段跑完才拿到字」。现在 delta 到的文字直接渲染在气泡里（`MermaidMarkdown` 本来就是给流式正文准备的），降级规则「已经在写答案的轮次留在前台」也才看得见。
2. **答案落回它被问的会话**。降级之后这一轮还活着，人是可以切会话的；这时答案落进当前会话就是落错地方了。现在按 `task.sessionId` 判：不是当前会话就不插进气泡（Hub 已经把它记在那个会话里了）。

#### 长任务转后台：本地降级，不交 Hub

「一轮很长的任务不会自己转后台」有两种做法：

| 方案 | 结论 |
| --- | --- |
| 把这一轮交给 Hub job（断流后 job 续跑） | 助手自己的 agent 没有每轮幂等键 → **同一轮会重跑**，答案晚到、token 双花；Bot 路径因为有 `client_message_id` 才不重复（§5.12 决定 3） |
| **本地降级**：这一轮继续跑在流上，只是从「前台」搬到「后台卡片」 | **采纳**。零 Hub 改动、零重复劳动、零延迟回退 |

降级规则（`AssistantScreen.debugBackgroundAfter`，默认 45s，**建议阈值待实测校准**）：

- **只有还没开始写答案的那一轮才降级**。已经在吐字的轮次不需要第二个界面，搬走反而添乱。
- 降级后：气泡撤走 → 换成任务卡；**输入框解锁**（人可以接着问，下一轮是独立的一轮，不是排队）；任务卡上有问题、「后台进行中」、**思考轨迹**和一个「取消」。
- 这一轮结束时答案**落回它原来被问的位置**，不是掉到对话末尾。
- 任务卡有 7 分钟期限；超了或者流没了，卡片撤掉并提示「后台任务已失联」（和 Hub job 失联同一条口径）。

#### 任务卡显示思考轨迹

§5.4 限制 5 的原文是「`thinking` 字段已解析但没画」。现在画了：

- **Hub job**：轮询本来就在取 `status`，`AgentJob.progress` 已经解析了 Hub 的 `thinking` 数组（`mobile_agent_jobs.go:380-384` 只在任务还活着时给），把它接到卡片上即可。
- **长任务降级**：这一轮的工具步骤本来就流过来了（`tool_call` 事件），降级时一起搬进卡片。

卡片上显示的是最后 3 行（`_ThinkingTrace._visible = 3`），再多就把气泡撑满整屏了。

#### 值得记的决定

1. **「长任务转后台」选本地降级，不选交 Hub job**。理由见上：助手自己的 agent 没有每轮幂等键，交出去就是重跑。
2. **停止不弹 toast，气泡自己说「已停止」**。toast 会盖住输入框——而这恰恰是这一轮刚给用户腾出来的地方。
3. **降级也不弹 toast**，改成卡片上的状态词「后台进行中」。同上：那一轮刚把输入框解锁，不该立刻用一条提示把它盖住。
4. **取消不等 `cancel()` 完成**。实测它要等流关闭，等它等于这一轮还在跑。
5. **降级只搬走「还没开始写答案」的轮次**。

#### 验证

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **616 例通过**（M9 后的 605 + 本次 11）
- `test/assistant_screen_test.dart` 新增 **10 例**：
  - 前台那一轮可以停：点停止 → 流被取消、**不退回 job**、气泡写「已停止」、没有「重试」。
  - 长任务转后台：卡片出现（「后台进行中」）、**停止按钮消失**（输入框解锁）、下一问是独立的一轮（两次流、零个 job）、这一轮的答案落回对话。
  - 任务卡显示思考轨迹：降级后卡片上能看见「调用 web_search」。
  - Hub job 的卡片显示 Hub 下发的轨迹。
  - 已经在写答案的那一轮**留在前台**（不会被降级）。
  - 正文在写的时候就上屏。
  - 离开页面会把这一轮停掉（Hub 不再为一个没人读的答案干活）。
  - 任务卡上的「取消」能停掉一个后台轮次。
  - 一个永远不回来的后台任务会按时撤掉卡片并提示「后台任务已失联」。
  - 后台轮次的答案落回**它被问的位置**，不是掉到对话末尾。
- `test/assistant_sse_transport_test.dart` 新增 **1 例**，把整条承重链路钉住：**取消订阅 → 客户端真的关掉连接**。用裸 `ServerSocket`（`HttpServer` 那一侧是半关闭的，写还写得进去，看不见客户端走了），服务端读到 EOF 才算「客户端真的走了」。这一例之前只是读源码推断的，现在是跑出来的。

#### 界面快照

- `docs/mobilebot-assistant-turn-stop.png`：前台那一轮跑着，输入框右边多了一个**停止**按钮（发送按钮旁边）。
- `docs/mobilebot-assistant-task-trace.png`：长任务降级后的任务卡——问题 + 「后台进行中」+ 思考轨迹（「思考中 / 调用 web_search / 调用 web_fetch」）+「取消」；输入框已解锁，停止按钮收起。

#### 已知边界

- **降级是本地的**：App 被系统杀掉，这一轮就没了（连接断掉，Hub 那边也会停——客户端确实会关连接，这一点有测试钉住；Hub 侧 ctx 取消后 executor 停活是读源码确认的，`mobile_core_agent.go:374` / `:675`，没有 Go 单测）。跨进程续跑要 Hub 侧支持「把这一轮交给 job」，本轮没做。
- **降级阈值 45s 是建议值**（`AssistantScreen.debugBackgroundAfter`），**待实测校准**。
- **旧 Hub（没有流式路由）不会降级**：那种情况下这一轮走的是 job 回退路径，前台一直被占着，直到 job 出答案。
- **降级后这一轮不朗读**：答案落在屏幕上；后台的语音会盖住人正在问的下一轮。
- **真机 + 真 Hub 端到端没跑过**：停止按钮是否真的让服务端停下、45 秒是否合适，都要真机确认。

### 5.14 M11 实施记录（实时通道：手机端接上 Hub 的推送，已落地）

§3.5「流式与性能」剩下的那一行：**附件上传 1.2s 轮询 → 事件化**。M10 之后助手页已经能在等 Hub 了，但等的方式仍然是「每隔一会儿问一次」——上传 1.2 秒一次、后台任务卡 2 秒一次。手机上这种轮询既费电又让界面慢半拍。

这一轮的做法是：**手机端接上 Hub 已经有的推送通道**，让 Hub 主动说「好了」。

#### 勘查：Hub 早就有这条通道

| 位置 | 是什么 |
| --- | --- |
| `hub/internal/httpapi/router.go:997` | `GET /api/mobile/realtime` 路由 |
| `hub/internal/httpapi/mobile_handlers.go:888` | `MobileRealtimeHandler`：`authenticateViewerRequest` 之后把连接升级成 WebSocket |
| `hub/internal/httpapi/user_handlers.go:67` | 认证读的是 `Authorization: Bearer …`（和普通接口同一把钥匙） |
| `hub/internal/httpapi/mobile_handlers.go:711` | `mobileRealtimeBroadcast`：按租户 + 用户推给这个账号的连接 |
| `hub/internal/httpapi/mobile_handlers.go:783` | `mobileRealtimeDocumentTaskEvent`：`document_task` 事件，payload 和 `GET /api/mobile/documents/upload/{taskId}` **同形状** |
| `hub/internal/httpapi/mobile_agent_jobs.go` | `assistant_job` 事件，payload 是 `mobileAgentJobPayload` |

Hub 用 `conn.WriteJSON` 一条一个 JSON 写。所以 M11 **不需要新端点、不需要新事件类型**。

但客户端这边是空的：`mobilebot/lib` 里当时**没有任何 WebSocket 用法**，`pubspec.yaml` 里也没有这个依赖。所以 M11 的第一步是**新增一个通道客户端**，不是改造已有的东西。

#### 新增 `lib/core/mobile_realtime.dart`

| 部件 | 职责 |
| --- | --- |
| `RealtimeEvent` | 一帧 = 一个事件：`type` / `taskId` / `task`（payload）；`tryParse` 对不是我们的帧返回 null |
| `MobileRealtimeClient` | `start` / `stop` / `dispose`；断线自己回来，退避 1/2/5/10/30 秒 |
| `_wsUri` | Hub 说的是 WebSocket，http(s) 要改成 ws(s) |
| `mobileRealtimeProvider` | 按账号一个；账号换掉，这个通道一起 dispose |

两个容易写错的地方：

1. **凭据要进握手请求头**。Hub 侧 `authenticateViewerRequest` 读的就是 `Authorization` 头，所以 `IOWebSocketChannel.connect` 必须带 `headers`（`web_socket_channel` 的 `WebSocketChannel.connect` **没有** headers 参数，要用 `package:web_socket_channel/io.dart` 的 `IOWebSocketChannel.connect`）。
2. **断线不是失败，是常态**。手机网络说变就变，所以通道自己回来：前几次快点回来（1/2/5 秒），后面别硬撑（10/30 秒）。**建议阈值待实测校准**。

#### 两条轮询改成「推送优先、轮询兜底」

| 原来 | 现在 |
| --- | --- |
| 上传每 1.2s 问一次 `GET /api/mobile/documents/upload/{taskId}` | 先等 `document_task` 推送；1.2s 内没来才问一次 |
| 后台任务卡每 2s 问一次 job 状态 | Hub 推 `assistant_job`：说 ready 就取答案落地，说 running 就把轨迹更新到卡上；推送不来就照旧轮询 |

轮询**没有删**。它是网：通道被网关挡掉、被系统掐掉、Hub 版本旧没有这条路由时，行为退回今天的样子，不会更差。

上传那一轮抽成了单独一个函数 `lib/features/assistant/upload_wait.dart` 的 `waitForDocumentUpload`——它只依赖一个「问状态」的回调和一个通道，于是**不用在界面测试里驱动文件选择器**就能单独测它。

#### Hub 侧只加了一个函数

`mobileAgentJobRealtimePayload`（`hub/internal/httpapi/mobile_agent_jobs.go`）：在 `mobileAgentJobPayload` 的基础上，**Progress 非空时把 `thinking` 轨迹放进 payload**，两个广播点（状态更新、进度追加）改用它。

为什么要多这一步：状态接口的 `thinking` **只在任务还活着时给**（`mobile_agent_jobs.go:395` 的 `mobileJobIsActive(job.Status) && len(job.Progress) > 0`），而推送在终态也会发。卡片要在「ready」那一刻还留着轨迹，所以推送的 payload 得自己带上。

#### 值得记的决定

1. **不动 Hub 协议**。Hub 已经有 realtime 通道和 `document_task` / `assistant_job` 两类事件，M11 只补了推送 payload 里缺的那一块。没有新端点、没有新事件类型、没有新鉴权方式。
2. **推送只说「这一刻发生了什么」，不搬答案**。`assistant_job` 说 ready 之后，客户端仍然走一次 `GET /api/mobile/agent/jobs/{id}` 取答案：答案字段在 Hub 的统一 job 列表里本来就是可选项，取一次最省心，也不怕推送丢帧。
3. **「推送早到」不能丢**。上传那一轮，`uploadDocument` 返回之后才订阅，Hub 完全可能在订阅之前就把 `document_task` 推过来了。所以通道按 (type, taskId) **记住最后一条事件**，等的人先看缓存再看流；缓存里的事件**取出即删**——否则等待循环会对着同一帧空转。
4. **通道按需开**。没有人等的时候不占着一条 socket：`_syncRealtime` 判「有上传或有活动任务」才 `start`，否则 `stop`。
5. **推送只是把「早知道」变快，不改变「谁说了算」**。落地、去重、失败提示仍然走原来那套（`_landTask` / `_landJobTask` 的落地守卫照旧）。
6. **通道跟着账号走**。通道是按账号建的（`mobileRealtimeProvider` watch `apiClientProvider`），所以换账号时通道会被换掉；助手页用 `ref.listen` 跟着换订阅，否则会守着一个没人回答的旧通道。页面关掉时通道一起关——没人等推送就不占着一条 socket。

#### 验证

- `flutter analyze`：**No issues found**
- `flutter test` 全量 **634 例通过**（M10 后的 616 + 本次 18）
- 新增 `test/mobile_realtime_test.dart`（**9 例**）：帧解析（Hub 的格式 / 坏 JSON / 非对象 / 没有 type）；通道带凭据打开（wss + `Authorization: Bearer`）；一帧变成事件；坏帧被忽略；早到的推送不丢（而且**只发一次**）；断线自己回来；停了的通道不再回来；Hub 不在时客户端不炸。
- 新增 `test/mobile_realtime_transport_test.dart`（**3 例**）：**真 socket**——凭据真的进了握手请求头，一帧真的变成了事件，Hub 掐掉连接之后客户端自己重新握手（带上同一把凭据）。这一段之前只有读源码推断。
- 新增 `test/upload_wait_test.dart`（**4 例**）：推送来了就**不轮询**；通道安静就轮询；别人的推送不算数；早到的推送不丢。
- `test/assistant_screen_test.dart` 新增 **2 例**：推送说 ready → 答案在 2 秒轮询**之前**就落地（用 `getJobCalls == 1` 钉住「是推送带来的，不是轮询带来的」）；推送里的思考轨迹当场上卡。
- Hub：`go test ./hub/internal/httpapi/ -run TestMobileAgentJob` 通过；新增 **1 例**钉住「推送 payload 带轨迹 / 状态接口在终态时不带 / 没轨迹的 job 不带」。

#### 已知边界

- **Bot 页 run 轮询没动**（§3.5 的另一行「Bot 页 run 轮询在有 delta 时降频」）：Hub 还没广播 bot run 事件，客户端侧只能自己退避；而且这句的口径本身含混——run 轮询返回的是 202 + activity/status_line/process，**没有 delta 字段**，「有 delta 时降频」没有对应物。要先定清口径再动，别猜。
- **真机 + 真 Hub 端到端没跑过**：WebSocket 在真机网络下（弱网、切后台、省电模式）稳不稳、重连退避合不合适，都要真机测。
- **`web_socket_channel` 是新增依赖**（`pubspec.yaml` 里 `^3.0.3`）。这是产品可接受性上的一个决定点，之前没有单独确认过。
- **通道按账号一个，现在由助手页独占**：别的页面将来要用推送，得先把「谁开谁关」的约定改掉（现在是助手页的 `_syncRealtime` 说了算）。
- **反代可能挡掉 WebSocket**：`/api/mobile/realtime` 和普通接口同一个域名，升级握手没放行的话通道连不上——因为有轮询兜底，界面退回今天的样子。

### 5.15 M12 实施记录（NPU 图编译不再挡住 ASR 首次就绪，已落地）

§3.4.2 剩下的那一行：**NNAPI 图编译放到后台线程，不阻塞 ASR 首次就绪**。

#### 卡点在哪

| 位置 | 事实 |
| --- | --- |
| `corelib/asr/sensevoice.go:169` | `NewSenseVoice` 里调 `initNPU()`——模型加载的一部分 |
| `corelib/asr/manager.go` | `Manager.Transcribe` → `mm.Acquire()` → 第一次识别才加载模型 |
| `corelib/npu/nnapi/compile_android.go:52` | 首次 SAN-M 编译的提示超时是 **180 秒**（HTP 上的首次编译「可能超过一分钟」是驱动自己的注释） |

所以真实链路是：**第一次本地识别要等加速器把图编出来**。人举着麦克风，几十秒没有回音。图编译的结果有缓存（NNAPI `setCaching` + 32 字节 token），所以这是一次性等待——但一次性等待一分钟，正是计划里点名的那件事。

#### 决定：CPU 先跑，加速器后到

编译从加载路径上摘下来：

- `initNPU`（`corelib/asr/sensevoice_npu.go:78`）只做**便宜的判断**（读模型旁边的 `.hwaccel` 偏好、探测加速器），然后起一个 goroutine 就返回。
- 权重复制完 → **模型立刻可用**，第一次识别走 CPU 路径，马上有回音。
- goroutine 里（`compileNPU`，`sensevoice_npu.go:106`）建图 → 编译 → 自检 → 通过了才把 session 装上。

**便宜的判断留在当前线程是有意的**：关了加速器的人要当场知道，不能等一个永远不会开始的编译。

#### 自检必须占住模型锁

`svNPUSelfCheck` 跑的是「图 vs CPU 内核」的数值对比，它会**摘掉 int8/Q4 权重面板**（`detachQuantPanels`）并借用编码器的 scratch。如果它和一次识别同时跑，CPU 路径会看到被摘掉的面板 → 结果不对。所以自检在 `m.mu` 下跑：

- 撞上自检的那次识别要等它跑完——**最多一秒，对面是一分钟**；
- 编译本身**不占锁**（它只读权重），所以自检之外的时间识别照跑不误。

#### 关闭模型 vs 还在编译：这是用-after-free 换来的坑

编译要从 **mmap 的 GGUF 文件**里读权重（`svLinearF32` 直接返回权重切片，`uploadPlan` 在 `Compile` 里把它们拷进 ashmem）。如果在编译读的时候把文件 unmap 掉，读的就是已释放的内存。

所以 `Close()`（`corelib/asr/sensevoice.go:174`）**不等编译**：

- 标记模型已关闭 → 编译晚到时**释放自己的图**，不装进一个已经关掉的模型；
- **文件继续映射着**，等编译结束再 unmap（一个小 goroutine 干这件事）。

取舍很清楚：宁可让映射多留一会儿（进程退出就都没了），也不能让编译读到已释放的内存。

#### 状态从 Go 到手机

| 层 | 做什么 |
| --- | --- |
| `corelib/asr/sensevoice_npu.go` | 状态机：`npuState` ∈ `""` / `"compiling"` / `"ready"` / `"failed"`，外加 `npuReason` |
| `corelib/asr/backend.go:32` | `Manager.NPUState()` |
| `mobilebot/native/voiceffi/main.go:300` | **可选**导出 `VoiceASRNPUState` |
| `mobilebot/lib/core/native_voice.dart` | `asrNpuState()`——防御性查找，老库答空 |
| `mobilebot/lib/core/voice_worker.dart` | `asrNpuState` 这一趟 worker 往返 |
| `mobilebot/lib/core/voice_engine.dart` | **只在编译期间**看这个状态（3 秒一轮，编译结束自己停），写进 metrics |
| `mobilebot/lib/features/account/voice_accel_switch.dart` | 设置页显示「NPU 图编译中，编译好后自动启用」 |

**新导出是可选的**：必需导出清单是冻结的（`native_voice.dart` 的 `_requiredExports`），设备上还跑着旧 `.so`。所以 `VoiceASRNPUState` 只查不找，老库没有这个符号时答空，行为退回今天。

#### 顺手改掉一句已经不对的提示

设置页原来写着「首次用本地识别会先编译加速模型，**要等一会儿**；想立刻开始就先选 CPU」。编译挪到后台之后这句**已经不成立**了——识别不等了。于是改成：自动或 NPU 档会在后台编译加速模型，识别先用 CPU 跑，编好了自动切到 NPU；选 CPU 就一直用 CPU。

注意新措辞是**三档都成立**的：CPU 档根本不编译，说「会自动编译」就是假的。

#### 验证

- `go test ./corelib/asr/`：**ok**（NPU 相关 8 例，其中 4 例新）；`go test -race ./corelib/asr/ -run TestSenseVoiceNPU`：**ok**（后台编译与读取之间没有竞态）；`go vet ./corelib/asr/ ./mobilebot/native/voiceffi/` 干净；`gofmt` 干净
- `flutter analyze`：**No issues found**
- **android 交叉编译通过**：`GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./corelib/npu/nnapi/ ./corelib/asr/` 结果 **ok**。NNAPI 那一侧是纯 Go（cgo 只在 `native/voiceffi`），所以改动的两个包至少在 android 目标上过了类型检查——真机上真去编译图的那一段仍然要设备才能验证
- `flutter test` 全量 **643 例通过**（M11 后的 634 + 本次 9）
- 新增 Go **4 例**（`corelib/asr/sensevoice_npu_compile_test.go`）：
  - **编译不挡加载**：假编译卡住时 `initNPU` 立刻返回、状态是 `compiling`、加速器**还没生效**（CPU 路径在跑）；放行后状态变 `ready`、后端变成 `htp`。
  - **编译失败**：状态 `failed`、原因留在 `npuReason`、CPU 路径继续（不假装有加速器）。
  - **没有加速器**：状态 `failed`、**根本没有编译**。
  - **编译中被 Close**：`Close()` **不等待**编译（2 秒上限）、图被释放、没有装进已经关掉的模型。
- **watch 是有上限的**：编译要是不回来（驱动卡住），看门狗读满 120 次（3 秒一轮，约 6 分钟）就自己停，并把「编译中」这句话收掉——不能让手机一直问下去。
- 新增 Dart **9 例**：
  - `native_voice_backend_test.dart`：新导出**不在**冻结清单里；状态从**自己的**符号读（不和后端标签混）；老库没有这个符号时答空。
  - `voice_engine_npu_state_test.dart`：watch 记录状态；编译结束后自己停；编译永远不来时到上限就放弃（并把「编译中」收掉）；`dispose` 后停；没有 metrics 时不白问。
  - `voice_accel_switch_test.dart`：编译中说「编译中」；编译结束后收起；系统识别时不显示（它没有图要编译）。

#### 界面快照

- `docs/mobilebot-assistant-npu-compiling.png`：语音设置页的「硬件加速」整块——档位在「自动」，下面一行是活的状态「NPU 图编译中，编译好后自动启用」，再下面一行是那句解释。两行都是弱色，靠**间距**分开（脚注上方留了一个 `AppSpacing.sm`），不然两行会读成一块。

#### 已知边界

- **真机没跑过**：android 的 `.so` 在本机构不出来（`tool/build_voice.cmd` 要 NDK），NNAPI 那一侧的编译路径一行都没在设备上跑过。这里钉住的是**状态机与时序**，不是「图真的编出来了」。
- **老 `.so` 上这个改动等于没生效**：设备现在跑的还是旧库，图编译仍然堵在加载里（旧库本来就是这样）；新库装上之后，「不挡加载」和「NPU 图编译中」才出现。
- **自检会短暂占住模型锁**：第一次识别如果正好撞上自检要等它跑完（≈1s）。比一分钟好，但仍然是等待。
- **关闭模型时文件还挂着**：编译没结束就 Close 的话，GGUF 映射会留到编译结束。这是上面那个取舍的另一半。
- **iOS 通路依旧没做**（只能在 Mac 上做，见 §3.4.1）。

### 5.16 M13 实施记录（Bot 页 run 轮询降频，已落地）

§3.5 剩下的一行：**Bot 页 run 轮询降频**。计划原文写的是「在有 `delta` 时降频」，但 run 轮询的响应里**没有 delta 字段**——所以这一行先把口径定清楚再动（§5.14 的已知边界就是这么写的）。

#### 先证伪：「答案走 journal」是错的

动这一行之前先查了一件承重的事：**手机上答案到底从哪来**。

- `hub/internal/botmgmt/conversation_sync.go:16-17` 的注释写得很直白：journal 存的是**各客户端自己写的投影**（"Each client still writes its own transcript"），Hub 自己**不写** bot 的回复。
- 手机这一轮的答案，是 `GET /api/v1/bots/{id}/runs/{runId}` 返回 **200** 时那一版（`hub/internal/httpapi/bot_user_handler.go:700`；202 分支在 `:672-698`）。

结论：**run 轮询就是答案的主通道**。降频不是「少问几次无所谓」——降频就是**答案晚到**。这条不查清，降频会直接把「1.6s 上屏」变成「4s 上屏」。

#### 口径：什么算「有动静」

202 的 body 里 Hub 只报这几样（`bot_user_handler.go:678-695`）：

| 字段 | 含义 |
| --- | --- |
| `activity` | 当前步骤短语（`:678`） |
| `scan_reason` / `scan_direction` | 待处理的扫码提示（`:682`） |
| `status_line` | 状态行（`:686`） |
| `process` | 过程行列表（`:694`） |

**「有动静」= 这几样拼成的指纹和上次不一样。**

这里有个坑：客户端原来只缓存**非空**的 activity / process（`bot_api.dart:317`、`:322`），于是「Hub 不再报状态」和「状态没变」在客户端看来是一回事。指纹必须从 **202 的原始 body 现算**，空的也照记。

#### 定下来的四条规则

1. **短轮次全程 1.6s**：这一轮跑不到 `botPollBusyAfter`（6s）就不降频——最常见的短问答一点不变。
2. **有动静、且已经跑了一会儿 → 降频**（4s；再跑过 `botPollSlowerAfter`（2min）→ 8s）：Hub 还在报状态，说明这一轮还在产出，1.6s 再问一次没有意义。
3. **没动静 → 回快档 1.6s**：可能正在收尾或正在写答案，答案随时可能落地，宁可多问一次。
4. **轮询出错 → 档位不动**：网络抖一下不该把间隔放大。

（这四条规则的数值出厂值见 `hub_config.dart`；档位取舍已定，记录在下方已知边界第一条。）

#### 为什么是「有动静才降频」，不是反过来

反过来（安静时降频、忙时快问）看着更省电，但它会把**答案落地那一刻**放在最慢的档上——那正是最不该慢的时候。

「有动静才降频」有个自洽的性质：**Hub 报状态 = 这一轮刚换了一个步骤 = 答案至少还差一步**；一旦 Hub 安静下来（不再报状态），策略立刻回快档，答案一落地就能在 1.6s 内被看见。

代价是清楚的，两条都摆在这里：

- **答案上屏**：答案要等下一个轮询点才被看见。今天最多等 1.6s，慢档最多等 4s、超长轮次最多等 8s —— 也就是**最多晚 2.4s（超长轮次 6.4s）**。
- **顶部进度行**：这一轮还在报状态时，步骤短语最多 4s 才刷新一次（超长轮次 8s）。

#### 落地

- 新增 `mobilebot/lib/features/bots/bot_poll_backoff.dart`：纯计算的策略（`fast` / `slow` / `slower` / `busyAfter` / `slowerAfter` 都能注入），不碰 Timer，好测也好校准。
- `mobilebot/lib/core/hub_config.dart`：新增 `botPollIntervalSlow`（4s）、`botPollIntervalSlower`（8s）、`botPollBusyAfter`（6s）、`botPollSlowerAfter`（2min）。
- `mobilebot/lib/features/bots/bot_api.dart`：202 分支现算状态指纹（`runSignalFor`，`:334` / `:375`），200 与取消时清掉；媒体探测（`bot_chat_controller.dart:650`）传 `trackSignal: false` —— 它不是那个 watch，不许写指纹。
- `mobilebot/lib/features/bots/bot_chat_controller.dart`：`_pollRun`（`:1149`）按策略定时；出错沿用当前档；换一轮就重来（不把上一轮的计数带过来）；重新看着这一轮先快问一次；结算只清自己那一轮（同步落地的那条回复不会误清上一轮）。
- **没有改 Hub**：不新增端点、不改协议、不动 `hub/internal/botmgmt`（那一侧要广播 bot run 事件才谈得上推送，超出本次授权范围）。

#### 验证

- 新增 `mobilebot/test/bot_poll_backoff_test.dart`（**9 例**）：首轮快档；状态没变一直快档；短轮次不变；有动静降频；超长轮次更慢档；降频后状态不再变回快档；出错档位不动；**出厂档位（1.6s / 1.6s / 4s / 8s）**；档位大小关系。
- `mobilebot/test/bot_chat_controller_test.dart` 新增 **2 例**：还在报状态的轮次间隔真的变长（头几轮快、之后慢）；安静的轮次全程保持快间隔（答案随时可能落地）。
- `flutter analyze` 无 issue；`flutter test` 全量 **654 例**通过（原 643）。

#### 已知边界

- **档位已定（2026-12-06）**：出厂值维持——快档 1.6s / 慢档 4s / 更慢档 8s，`busyAfter` 6s、`slowerAfter` 2min。取舍收口如下，数值是否要动等真机数据，不预先调：
  - **答案尾巴有保底**：Hub 写回复前必先安静（最后一段状态报完 → 指纹不再变 → 立刻回快档），所以多数轮次的答案落在 1.6s 窗口里。慢档只咬一种形状：「最后一步刚换、答案立刻跟着到」——那时最多晚 2.4s（8s 档最多 6.4s），且只发生在以分钟计的轮次上。
  - **8s 是上限，不再往上调**：顶部步骤短语在 8s 档已经是可容忍的最大滞后，再慢观看者会以为卡死；且答案尾延迟将超过 2min 轮次的 5%。
  - **保留 8s 档、不并进 4s**：持续换步骤的轮次里，8s 把请求率再砍一半；更关键的是 8s 是第一个能让蜂窝射频在两次轮询之间真正回到 idle 的间隔（射频尾巴计时约 5-10s，4s 做不到）——省电的实质收益在这一档。
  - **6s / 2min 的含义**：6s ≈ 三四个快问快答全程跟手；2min 之后「还在动」才稳定等于「长任务」，而不是「答案正在慢慢写」。
  - **考虑过并否掉**：给 8s 档加「连续 N 次有动静才进」的门槛。现设计里「一次没动静就回快档」已经自我纠偏，为此加状态机只换边际的尾延迟收益、测试面变大——真机数据若显示 8s 尾延迟真的咬到人才重开。
  - **实测口径不变**：Bot 页开着不动 1 分钟，数 Hub 收到的 run 轮询。预期参照：全程安静 ≈ 37 次/分钟（策略刻意不动它，与不降频持平）；持续有动静 ≈ 17 次（前 6s 四次 1.6s，之后 4s），2min 之后 ≈ 7-8 次/分钟。实测若比不降频省不到三成，要回头改的是策略而不是数字——真正的解法在 Hub 侧广播 bot run 事件（见下一条边界）。
- **安静的长轮次没有省到**：一个卡在长工具调用里的轮次，Hub 不报状态 → 策略一直快档 → 1.6s 一次。这是刻意的：答案随时可能落地。
- **没做推送**：Hub 不广播 bot run 事件（`hub/internal/botmgmt` 未授权，且与并行开发冲突），所以这次只是「少问」，不是「不用问」。真正的解法在 Hub 侧。
- **桌面端没动**：桌面 GUI 的 run 轮询是另一套代码，本次只改手机端。

### 5.17 M14 实施记录（视觉体系收口：一条回复只有一个出处，已落地）

§3.6 是计划里最后一块本机能做的视觉工作。它排在后面，不是因为不重要，而是因为**它的验收要等前面几块落地才测得准**：气泡、间距、字号「完全一致」这件事，得三个聊天面都真的存在、都有内容，才谈得上比。

#### 勘查：计划点名的六个共享件，只有一个真的存在

| 计划里的组件 | 勘查结果 |
| --- | --- |
| `SessionDrawer` | ✅ 已有（`features/assistant/session_drawer.dart`，M2/M8） |
| `AssistantTurn` | ❌ 只有远控页私有的 `_AssistantTurn`（`remote_task_screen.dart:2712`） |
| `CitationBlock` | ❌ 只有助手页私有的 `AssistantSources`（`features/assistant/assistant_sources.dart`） |
| `TaskCard` | ❌ 只有助手页私有的 `_TaskStrip`（`assistant_screen.dart:2356`） |
| `VoiceOrb` | ❌ 没有；对讲状态由输入栏的麦克风按钮承担 |
| `ConversationHeader` | ❌ 没有独立组件；助手页顶栏就是 AppBar + 会话名（`assistant_screen.dart:1913`） |

更要紧的是**三个聊天面的几何各不相同**：

| 页面 | 宽度 | 纵向间距 | 头像 |
| --- | --- | --- | --- |
| 助手页 | 0.78 屏宽 | `symmetric(vertical: 4)` | 28px 圆 + 三态 |
| Bot 页 | 0.82 屏宽 | 默认（bottom md） | `BotAvatar(radius: 15)` |
| 远控页 | 0.84 屏宽 | `symmetric(vertical: sm)` | 30px 圆角方 |

所以 §3.6 的验收「助手页与 Bot 聊天页的气泡、间距、字号完全一致」**当时是没达成的**——不是差一点，是三套数。

#### 决定：共享的是「一条回复的骨架」，不是页面

抽组件最容易走偏的地方，是把**页面自己的内容**也搬进共享层。这里不做那件事：

- 共享层只管**几何与身份**：多宽、间距多少、助手那一轮戴什么头像。
- **内容永远归调用方**：助手页塞思考轨迹与来源块，远控页塞文件卡，Bot 页塞计划 chip。

所以共享件的形状是「几何 + 头像 + 一个内容槽」，不是一个装满东西的转述。

#### 三个决定

1. **三态留着，形状换成计划写的圆角方。** M3 做的三态（聆听 / 朗读 / 思考）是有用的：用户不用读字就知道助手在干什么，测试也钉着（`assistant_screen_test.dart:1179`）。计划里写的「30px 圆角方 + auto_awesome」是 M3 之前画的草图。两者不冲突：**圆角方 + 四态**，顺手让助手页和远控页的头像收敛成同一个形状。
2. **名字叫 `ChatTurn`，不叫 `AssistantTurn`。** 它服务两种角色（人的那一轮也走它），叫 `AssistantTurn` 名不副实。
3. **来源块搬进 `core/`，`TaskCard` 不搬。** `CitationBlock` 是聊天词汇（引用挂在答案下面），搬进 `core/chat_ui.dart` 合理。`TaskCard` 绑着会话内的后台任务模型（`_AssistantTask`），搬进共享层等于让 `core/` 知道会话的任务状态——这一条**不做**，记在下面的已知边界里。

#### 落地

- `mobilebot/lib/core/chat_ui.dart`：
  - 共享几何 `chatBubbleWidthFactor = 0.82` / `chatBubbleMargin`（bottom md）；
  - `AssistantAvatarState` + `AssistantAvatar`（30px 圆角方，四态，`Key('assistant-avatar')` 不变）；
  - `ChatTurn`（几何 + 身份 + 内容槽，`leading` 可换成别的头像）；
  - `CitationBlock` + `SourceRow`（从 `features/assistant/assistant_sources.dart` 搬来，那个文件删除）。
- 三个页面改用 `ChatTurn`：助手页（`assistant_screen.dart`）、Bot 页（`bot_chat_screen.dart`）、远控任务页（`remote_task_screen.dart`）。三套几何收成一套。
- 助手页顺手把三态头像从私有类换成共享类（圆形 → 圆角方，30px）。

#### 验收：对比度是算出来的，不是看出来的

§3.6 的第二条验收是「会话抽屉在深浅色下都通过 WCAG AA」。这条不能靠肉眼，所以写了真算的测试（`mobilebot/test/chat_visual_test.dart`，**13 例**）：

- WCAG 2.1 相对亮度公式实算对比度，深浅两套主题各查 5 组：用户气泡（`onPrimary`/`primary`）、助手正文（`onSurface`/`surface`）、会话抽屉元信息（`onSurfaceVariant`/`surface`）、助手头像图标（`primary`/`primaryContainer`）、来源块标题（`primary` 压在浅一层的画布上）——**全部 ≥ 4.5:1**。原来就达标，现在被钉住了。
- 一个 turn 的宽度 = 0.82 屏宽、间距 = 共享值（长答案被这个宽度卡住，不是被屏幕卡住）。
- 助手头像是圆角方，四态各有各的图标；助手那一轮带头像、人的那一轮不带。

#### 界面快照

- `docs/mobilebot-assistant-shared-turns.png`：共享骨架的深浅两套 —— 人的气泡（实心主色、右侧）、助手的正文（左对齐、无气泡）、三态头像，以及头像四态（idle / 聆听 / 朗读 / 思考）。三个页面现在画的就是这一套。

#### 验证

- `flutter analyze` 无 issue；`flutter test` 全量 **667 例**通过（原 654）。
- 受影响页面的既有测试（`assistant_screen_test.dart`、`bot_chat_screen_test.dart`、`remote_control_test.dart`、`session_drawer_test.dart`、`assistant_sources_test.dart`）全绿；来源块那套测试跟着改名成 `CitationBlock` 并换到新落点。

#### 已知边界

- **`TaskCard` 没抽**：它绑着会话内的后台任务模型（`_AssistantTask`），抽进共享层会让 `core/` 知道会话状态。留在助手页。
- **`VoiceOrb` 当时没做**：计划写的是「对讲中的大圆麦克风 + 波形」。M14 收口时它还是一块独立的视觉决定，没有夹进那次收口。**M15 单独做了**（§5.18）——用的是等效动画（跟着电平走的径向条），不是 petpack 贴图。
- **`ConversationHeader` 没抽**：助手页顶栏已经是 AppBar + 会话名，抽一层只会多一层壳。
- **远控页也跟着换了**：它的助手那一轮现在用共享头像（30px 圆角方，静止时是 `auto_awesome`），形状与之前一致，只是 idle 态图标从 `auto_awesome_rounded` 变成 `auto_awesome`（和助手页同款）。
- **没有真机截图**：这是 Flutter 侧的渲染快照，真机上的字体与圆角仍要看实机。

### 5.18 M15 实施记录（对讲大圆麦克风 VoiceOrb，已落地）

§3.6 点名的六个共享件里，当时只有 `SessionDrawer` 已经有了（M2/M8）；M14 落地了 `ChatTurn` 与 `CitationBlock` 两个；`ConversationHeader` 与 `TaskCard` 没抽（§5.17）。剩下 `VoiceOrb` 是纯视觉件，没有数据模型耦合，所以单独一轮做完。

#### 勘查：对讲时，手指按着的那个按钮最怕被挤走

对讲的输入在输入栏的麦克风键上（`chat_ui.dart` 的 `_TalkMicButton` 用 `Listener` 读原始指针事件——`GestureDetector` 里 tap 与竖直拖拽会互相竞争）。大圆球一进场，最大的风险不是好不好看，是**把正在被按住的按钮挪走**：手指按在旧位置，按钮却上移，人会以为没按住。

三条约束，逐条落到代码：

1. **球放在 `Expanded`（对话区）之后、输入栏之前**（`assistant_screen.dart` 的 body Column）。Column 里 `Expanded` 吸收高度差 → 球拿走的是对话区的空间，输入栏钉在底部不动。
2. **球是可选的一行**（`if (_talkHeld)`）：它出现或消失，不改变输入栏自己的高度。
3. **输入栏上方那行状态文字把「松开发送」交出去**：对讲时球说这句话，那行改说听到的词（且仅当实时转写关着）。这行在输入栏**内部**——但输入栏在页面 Column 的最下面、底部对齐：它长高是**往上**长，输入行与麦克风键留在原位。

#### 决定：波形是真的，不是贴图

计划写的是「大圆麦克风 + 波形，使用 `guiapp/petpack` 的 listening/speaking 贴图或等效动画」。这里选了**等效动画**，而且是等效里信息量最大的那种：

- petpack 是桌面宠物的 7 态 × 5 套皮肤贴图，手机端没打包；把它拉进聊天页会带来 `PRODUCT.md` 反例里点名的「soft consumer-app whimsy」（§1.6）。
- 贴图也没有「说话的波形」这一态：球要的不是「第几种状态」，而是**此刻麦克风听到多少**。
- 所以：球心是一枚压在浅色圆盘上的麦克风（发丝描边、无阴影，守产品语言），球外是一圈**跟着输入电平走的径向条**——安静时是一圈细短条，响时是三瓣的花（`waveformBarLength`，纯函数，可测）。
- 系统识别这条路不产 PCM，电平恒为 null（`voice_session.dart:178`），球就自己呼吸（0.12→0.30），不会看起来卡死；本地识别有真实电平时，环由电平驱动，**呼吸的动画控制器就停掉**——不做每帧重建。

#### 提示语只有一个出处

球说「松开发送 / 松开取消」，输入栏上方那行只说听到的词。改之前，那行在说话时说的是「松开发送」——现在这句话归球了，两处不重复。

#### 轻点不闪球

按住满 `TalkGesture.holdDuration`（320ms）之后球才出现（`_talkHeld` + `_talkHoldTimer`）。轻点（词落输入框）只按几十毫秒，闪一颗 96px 的球很难看。

#### 评审顺手补的两处防御

- **第二根手指**：`_TalkMicButton` 原来没有按下指针的守卫——第二根手指落在同一个按钮上会再跑一遍 `_talkStart`，把这一轮重来（球会闪一下再回来）。现在按钮记着拥有这次按下的指针（`_pointer`），第二根手指的按下/移动/抬起都不碰这一轮；页面侧也加了 `_talking` 的守卫。
- **提示语的宽度**：提示文字原来没有上限，蒙文那句是全包最长的一条。现在它被限在球的 3 倍宽内、最多两行、超出省略——译文再长也不会把球撑宽。

#### 复查又补的两处

这一轮又按代码审了一遍（对照评审意见 + 全量 diff 通读），补了两处真问题：

- **抬手被吞掉，对讲会卡住**：`_TalkMicButton` 的抬手处理先看 `enabled`。按钮在手指按下的这半秒里如果被禁用（比如另一个手发了问题、页面进入 busy），抬手就被丢掉，`onEnd` 不触发 → 这一轮永远不结束（`_talking` 一直为真）。现在抬手/取消只认「是不是这次按下的那个指针」，不再看 `enabled`：按下时按钮是亮的，这轮就一定会结束。（回归测试放在 `test/chat_composer_test.dart`：**去掉**这个修复，测试就红。）
- **手指滑动时整页重建**：`_talkMove` 原来每个 pointer move 事件都 `setState` 一次——手指在麦克风上滑一下是每秒几十次事件，等于把整个对话流重建几十次。现在只在**取消状态真的翻转**时重建（页面上只有那一处依赖它）。测试钉住了语义：滑 30px（不到 64px 的取消距离）提示不变，滑到 70px 才翻成「松开取消」。

#### 审计又补的六处

这一轮又请了一个只读审计子任务，把 `mobilebot/` 的未提交 diff 通读了一遍。六条发现逐条回到当前代码里复核之后才动手——有的改代码，有的改行为，有的只能收进边界：

1. **降级到后台的轮次，每个 token 还在整页重建 + 拽滚动**（高）。轮次降级之后，答案其实已经不在页面上了（它跟着卡片走，落地时才进对话），但流式 delta 仍然每个 token `setState` 一次并 `_scrollToEnd()`——**读者正在翻历史时会被拽回底部**，而且重建的是一张根本看不到这段文字的页面。现在 `handle.task != null`（已降级）时只累加文字，不重建、不拽滚动。（回归测试「a background turn does not drag the reader to the bottom」：**去掉**修复，读者的位置从 1837 被拽到 2058，测试就红。）
2. **页面销毁时 `await handle.done.future` 永久悬挂**（中）。取消订阅不会派发 `onDone`，所以离开页面时那一轮的前台 turn 会永远等下去（状态、handle、消息一起挂着）。`dispose()` 里给前台 turn 和每个 task handle 都补上 `done.complete()`。
3. **停止一轮会把它已经吐出来的字整段丢掉**（中）。被停止的轮次原样清空文本，已到屏的字忽然消失。改成先渲染已经到达的内容，再显示「已停止」——和豆包/ChatGPT 一致。这是**行为变更**，既有测试的样本与断言随之改了。
4. **换账号后新的 realtime client 从未 start**（中低）。`ref.listen(mobileRealtimeProvider, …)` 的回调末尾补 `_syncRealtime()`。
5. **NPU 编译状态轮询塞在识别 worker 的串行队列里**（中低）。一次状态读要排在识别任务后面，编译好了也要等当前识别跑完才看得到。收敛版：`voice_engine.dart` 加 `_npuReadInFlight` 守卫，**同时只允许一个状态读在途**（用例：`voice_engine_npu_state_test.dart`）。彻底解耦要动 Go 侧的 `muASR`（改 corelib + 换设备上的 .so），本机做不了 → 记进边界。
6. **被放弃的 bot 轮次跟踪条目泄漏**（低）。`BotApi.forgetRun(runId)` 清掉 `_lastRunSignal/_lastRunActivity/_lastRunProcess`；`bot_chat_controller.dart` 换轮时 `_forgetRun(previous)`。

#### 验收

- 新增 `mobilebot/test/voice_orb_test.dart`（**6 例**）：球上有麦克风与提示；武装取消时提示与配色一起翻红；电平确实进到画笔里（画笔对象会换，且 `shouldRepaint` 为真）；波形随电平变长且不越出环；环有三个软瓣（瓣在 π/6，谷在 0，一整圈之后回到同一根条）；最长的译文（蒙文）不撑宽球。
- `assistant_screen_test.dart` **+7 例**：按住 → 球出现在输入栏上方、提示是「松开发送」，且**麦克风键的位置一帧不变**（球只吃对话区的空间）；上滑 → 球变成「松开取消」；实时转写关着时那行要显示听到的词、输入栏因此高一行，**麦克风键仍然一帧不变**（输入栏底部对齐，长高是往上长）；第二根手指落在同一个按钮上，这一轮不重来；滑 30px 不武装取消、滑到 70px 才武装；降级到后台的轮次**不把读者拽回底部**（去掉修复，读者的位置从 1837 被拽到 2058）；后台轮次的答案**完整落进对话**（流式 delta 一字不丢）。另改 3 例：轻点不闪球；实时转写开着时那行不再说「松开发送」；被停止的轮次保留已经到达的文字。
- 新增 `mobilebot/test/chat_composer_test.dart`（**2 例**）：按钮在手指按下的半秒里被禁用，抬手仍然结束这一轮（去掉修复就红）；反之，按下就没开始的按钮，抬手也不该结束任何一轮。
- `chat_visual_test.dart` **+4 例**（深浅各 2）：球的麦克风图标压在浅色圆盘上、取消态的图标与提示文字，**全部 ≥ 4.5:1**。

#### 界面快照

- `docs/mobilebot-assistant-talk-orb.png`：对讲中的球——钢蓝的波形环、浅色圆盘上的麦克风、下面一行「松开发送」，再下面是输入栏。
- `docs/mobilebot-assistant-talk-orb-cancel.png`：上滑武装取消——球与提示整体翻红，输入栏的麦克风键换成 ✕。

> 快照由无头 widget 测试渲染（390 逻辑宽 ×2）。仓库的 Inter 只覆盖拉丁字形，CJK 用系统黑体顶替，因此中文字形与真机略有出入；布局、描边与配色与代码一致。

#### 验证

- `flutter analyze` 无 issue（63.7s）；`flutter test` 全量 **687 例**通过（原 667，新增 20）。
- 受影响页面的既有测试（`assistant_screen_test.dart`、`chat_visual_test.dart`）全绿。

#### 已知边界

- **只做助手页**：Bot 页没接对讲手势（那一页的语音助手是连续聆听循环，麦克风是插话键，改成长按会打断这个循环），所以球只在中间助手页出现。
- **输入栏长高也不挪按钮**：实时转写关着时那行要显示听到的词，输入栏因此高一行。输入栏在页面 Column 的最下面、底部对齐，所以它**往上**长——输入行与麦克风键留在原位（测试钉住的就是这一条：按钮的 y 一帧不变，手势照样归它，上滑照样能武装取消）。
- **按住的前 320ms 没有文字提示**：球满 320ms 才升起（否则轻点会闪一颗 96px 的球），那行又不接手「松开发送」——这半秒里只有麦克风键变红。这是刻意的：轻点并不发送，那半秒里说「松开发送」是假的；按住之后球升起，这句话跟着球走。
- **波形跟的是归一化电平**（`normalizeListenLevel(rms)`，按 `lastLevelPublish` 节流发布），不是频谱：它说明「麦克风听到了多少」，不说明「听到了什么」。
- **没有真机截图**：这是 Flutter 侧的渲染快照；球在真机上的呼吸节奏、波形密度与手指遮挡仍要看实机。
- **NPU 状态读只做了收敛版**：Dart 侧同时只允许一个状态读在途，编译状态不再排在识别任务后面。彻底解耦（状态读彻底离开识别 worker 的串行队列）要动 Go 侧的 `muASR`——改 corelib、换设备上的 .so，本机做不了也没法验证。
- **后台轮次那条用例不能用 `pumpAndSettle`**：输入框的光标一直在闪，settle 会把测试时钟推十分钟（fake clock），后台任务的死线（7 分钟）当场到期，轮次被放弃、答案永远不来。用例改用有界的 `pump`。
- **`dispose()` 补 `done.complete()` 没有单独用例**：挂起的等待在 widget 测试里看不见（页面都没了，断言什么？）。它靠既有的「离开页面会停掉这一轮」兜着。

---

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
lib/core/chat_ui.dart                 # MessageBubble / ChatComposer；M10：onStop 接上前台那一轮的停止按钮；M14：共享几何（chatBubbleWidthFactor / chatBubbleMargin）+ AssistantAvatar（三态·圆角方）+ ChatTurn + CitationBlock；M15：VoiceOrb（对讲大圆麦克风 + 跟着电平走的波形环，waveformBarLength 是纯函数）
lib/core/dictation.dart                # → 收敛为 core/voice_session.dart
lib/core/voice_session.dart           # 新增：统一语音会话控制器
lib/core/voice_worker.dart             # M12：asrNpuState 这一趟 worker 往返
lib/core/native_voice.dart             # M12：asrNpuState（可选导出的防御性查找）
lib/core/voice_talk.dart              # 新增：长按/松手/上滑取消手势
lib/core/voice_engine.dart            # ASR/TTS 双 worker；M6-2/4：加载超时、VoiceTimeout 本地化、失败态可清；M12：加速器编译状态的 watch（只在编译期间）；复查：编译状态读加 _npuReadInFlight 守卫（同时只允许一个状态读在途）
lib/core/voice_worker.dart            # 拆成 ASR/TTS 两个常驻 isolate
lib/core/voice_metrics.dart           # 新增：RTF / 推理耗时 / 合成速度（M4a 已落地）；M12：npuState（加速器编译的活状态）
lib/core/voice_assets.dart              # 模型与偏好文件（M4b-2/3：<model>.hwaccel，两个模型各一份）
lib/core/speech_text.dart                # 读报文本：屏幕策略（摘要）/ 语音策略（整段 + 剩余，M5-2）
lib/core/native_voice.dart            # iOS 可用性 + 后端标签（M4b-1/3：VoiceASRBackend / VoiceTTSBackend，两个都是可选导出）
lib/features/assistant/assistant_screen.dart   # 改造成会话容器；M9：发送前解析前缀、气泡上的 Bot 标记、重试保持目标；M10：_TurnHandle 轮次句柄、前台可停、长任务转后台、任务卡思考轨迹；M11：订阅推送通道、推送落地答案与轨迹、按需开关通道；M14：改走共享 ChatTurn，三态头像换成共享件（圆形→圆角方）；M15：对讲时升起大圆球（按住 320ms 才出现，轻点不闪）、状态行改说听到的词；复查：降级到后台的轮次不再每个 token 重建+拽滚动（只累加文字）、dispose 补 done.complete()、停止的轮次保留已到达的文字、换账号后重新 _syncRealtime()
lib/core/mobile_realtime.dart        # 新增；M11：Hub 推送通道（断线退避、按需开关、早到的推送缓存、按账号一个）
lib/features/assistant/upload_wait.dart # 新增；M11：等附件解析（推送优先、轮询兜底）
pubspec.yaml                          # M11：新增依赖 web_socket_channel ^3.0.3
lib/features/assistant/session_drawer.dart     # 新增；M8：置顶标记与「置顶/取消置顶」菜单项；M14：行内文字的对比度被 WCAG 测试钉住
lib/features/assistant/session_store.dart       # 新增；M8：AssistantSessionsController.pin；M9：SessionMessage 带 bot_id/bot_name
lib/features/account/voice_diagnostics_card.dart  # 新增：语音设置页的诊断卡片（M4a）
lib/features/account/voice_accel_switch.dart     # 新增：硬件加速开关（M4b-2）；M12：「NPU 图编译中」提示
lib/features/account/voice_live_transcript_switch.dart # 新增：实时转写开关（M5-4）
lib/features/account/voice_settings_sheet.dart  # 实时转写开关（M5-4）
lib/features/assistant/assistant_engine_strip.dart # 新增：助手页顶部的后端标签条（M4a）
lib/features/assistant/assistant_voice_progress.dart # 新增：首屏语音模型下载进度条（M6-1）；M6-4：失败态带「重试」
lib/features/assistant/assistant_api.dart      # 会话 API；M9：streamAnswer/createJob 带 bot_id 与 client_message_id；M10：streamAnswer 改控制器（取消即断连）
lib/features/assistant/bot_route.dart             # 新增；M9：前缀解析（让/问/@ + 最长名优先）
lib/features/bots/bot_chat_screen.dart # 改用 voice_session；M5-3：聊天骨架 + 共享空态；M14：改走共享 ChatTurn（几何与助手页对齐）
lib/features/bots/bot_llm_screen.dart   # M5-3：列表骨架
lib/features/bots/bot_desktop_screen.dart # M5-3：统一等待块
lib/features/bots/bot_chat_controller.dart # M13：_pollRun 按降频策略定时（短轮次跟手不变）；复查：换轮时 _forgetRun(previous)，不留跟踪条目
lib/features/bots/bot_api.dart             # M13：202 的状态指纹（runSignalFor）；复查：forgetRun 清掉被放弃那一轮的跟踪
lib/features/bots/bot_poll_backoff.dart    # 新增；M13：run 轮询降频策略（纯计算，不碰 Timer）
lib/core/hub_config.dart                   # M13：降频档常量（slow / slower / busyAfter / slowerAfter）
test/voice_orb_test.dart                    # 新增；M15：对讲球的组件测试（状态、电平进画笔、波形几何、译文不撑宽球）
test/chat_composer_test.dart                # 新增；M15：对讲键的契约（按下开始、抬手一定结束这一轮）
test/chat_visual_test.dart                  # 新增；M14：共享骨架的 WCAG 对比度（深浅各查 5 组）+ M15 的球（深浅各 2 组）
test/voice_engine_npu_state_test.dart       # 新增；M12：NPU 编译状态读（同时只允许一个状态读在途）
test/assistant_screen_test.dart             # M9-M15 页面流程；复查：后台轮次不拽滚动 + 答案完整落屏、停止保留已到达文字
lib/features/rooms/rooms_screen.dart    # M5-3：列表骨架
lib/features/cloud/cloud_screen.dart    # M5-3：三处加载态统一
lib/features/remote/remote_task_screen.dart # 改用 voice_session；M14：助手那一轮改走共享 ChatTurn + 共享头像
lib/core/theme.dart / ui_kit.dart      # 视觉 token + 新组件；M5-3：SkeletonMessages / AppLoading / EmptyState.leading
lib/l10n/app_{zh,en,zh_Hant,mn}.arb     # 文案；M5-4：vsLiveTranscript / vsLiveTranscriptHint；M6-4：voiceModelLoadTimeout / voiceTranscribeTimeout / voiceStageDownloadFailed；M10：asstTurnStopped / asstTaskBackground；M12：vsNpuCompiling + 改写 vsAccelFirstRunHint（不再说「要等一会儿」）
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
hub/internal/httpapi/mobile_agent_jobs.go         # job 增加 session_id；M9：job 走 bot（BotID/BotName）；M11：推送 payload 带 thinking 轨迹（mobileAgentJobRealtimePayload）
hub/internal/httpapi/mobile_search_bot.go           # 新增；M9：bot 目标（归属校验 / SSE / 答案抽取）
hub/internal/httpapi/mobile_handlers.go             # M9：mobileSearchRequest 的 bot_id 与 bot 分支；M11 复用既有 realtime 通道（document_task 事件），未改协议
hub/internal/httpapi/mobile_agent_sessions.go       # M9：会话轮次记 bot 归属（bot_id / bot_name）
~~~

**corelib（端侧加速）**

~~~text
corelib/tts/kokoro/metal_darwin.go       # → darwin || ios
corelib/tts/kokoro/metal_other.go        # → !darwin && !ios
corelib/asr/sensevoice_metal_darwin.go   # → darwin || ios
corelib/asr/sensevoice_metal_other.go    # → !darwin && !ios
corelib/npu/nnapi/                        # iOS 侧降级路径确认；M4b-2/3：accel_pref.go（两个引擎共用的加速偏好）
corelib/asr/sensevoice_npu.go              # M12：图编译挪后台线程 + 状态机（compiling / ready / failed）与自检占锁
corelib/asr/sensevoice.go                  # M12：Close 与后台编译的映射时序（文件留到编译结束再 unmap）
corelib/asr/backend.go                     # M12：Manager.NPUState（给可选导出用）
mobilebot/native/voiceffi/main.go         # M12：可选导出 VoiceASRNPUState（不在冻结清单里）
corelib/tts/kokoro/backend.go              # 新增：朗读侧后端标签（M4b-3）
corelib/tts/kokoro/albert_npu.go           # 读加速偏好；成功存 npu，退出时清空
corelib/tts/manager.go                     # Manager.BackendLabel()（Peek 已加载的模型）
mobilebot/native/perfcpus/                # iOS 等价实现
~~~
