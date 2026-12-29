# MaClaw GUI 记忆管理与上下文压缩诊断及优化方案

- **日期**：2026-12-29（代码对照 Review 终稿）
- **审计范围**：本机运行日志（`~/.maclaw/logs/maclaw.log`）、当日 4 份完整对话轨迹（`~/.maclaw/trajectories/2026-12-29_*.json`），以及源码中三条上下文压缩路径与关联模块：
  1. 主会话循环压缩：`guiapp/im_conversation_trim.go`、`guiapp/im_conversation_summary_extract.go`、`guiapp/im_history_persistence.go`、`guiapp/im_agent_loop_shared.go`
  2. 编程子 Agent 压缩：`guiapp/coding_subagent_compaction.go`（`SubAgentCompactor`）、`corelib/agent/conversation_trim.go`
  3. 交接备忘录新路径（默认关闭）：`guiapp/handoff_chat_trim.go`、`corelib/agent/handoff_memo.go`（`MACLAW_HANDOFF_MEMO`）
  4. 关联恢复与检索模块：`guiapp/im_inflight_recovery.go`、`guiapp/content_retrieval_order.go`、`guiapp/im_system_prompt_gui_sections.go`

---

## 一、核心结论

从日志实证与源码逐行核对来看，当前 MaClaw GUI 的记忆管理与上下文压缩**已经对 Agent（尤其是编程与调试类长任务）造成了实质性能力伤害**，且在两条执行路径上呈现不同形态：

| 路径 / 模块 | 问题类型 | 核心症状（日志 + 代码实证） | 对 Agent 能力的影响 |
| :--- | :--- | :--- | :--- |
| **主会话循环**（用户直接做脚本开发、ADB/SSH 排障时走此路径） | **未正确压缩 + 垃圾膨胀** | 5 份旧压缩占位块无限堆叠，占非系统上下文 **45.5%**（22.5KB / 49.4KB）；含 **215 处源码硬编码乱码**；`<read-files>` 被查询词污染 | 有效上下文被垃圾占满、信噪比暴跌、长任务语义断裂 |
| **主会话循环** | **过早 / 过分裁剪** | 按固定条数（40~48 条）提前触发压缩；`finalizeRecentCut` 将尾窗强缩至 `30%` 并切分工具组 | 编程/多工具会话十几轮即丢失前文细节，被迫重复探索 |
| **编程子 Agent（`SubAgentCompactor`）** | **缺少旧输出折叠 + 写任务失忆** | `read_file`（96~256KB）与 `bash`（16KB）缺少类似 `FoldComputerUseObserves` 的旧输出折叠层；`buildCompactionSummary` 的笔记/失败工具采集**仅对只读任务开启**，写代码任务被跳过；`HandoffMemoCoding` 仅留 2 轮 / 15% | 读 2~3 个大文件即击穿 64K 触发全量压缩；写任务丢失根因结论与失败工具记录，触发 *Compaction Amnesia* |
| **外围记忆 / 知识库 / 检查点** | **慢失败空转 + 后台恢复盲区 + Prompt 膨胀** | `knowledge_search` 故障时反复重试 10 轮才 `no_progress`；无关查询注入 14.5KB 噪音；后台/队友消息遇到交互会话未决 `inflight-recovery` 槽位时首轮推理后直接 `hard_exit`；`## 已注册 Skill` 无上限全量注入导致 System Prompt 达 47.2KB | 任务中断、高 token 浪费、挤占工作窗口 |

---

## 二、日志实证与源码根因定位

### 2.1 主会话循环：未正确压缩（越压越胖 + 乱码污染）

#### 现象（轨迹 `2026-12-29_16-05-56.146_chat_18f5aaebd972837c.json`）
- 这是一个包含 Android APK 调试、`dd_play2.py` / `dd_play3.py` / `_probe*.py` 编写与 SSH/ADB 排查的真实长会话，非系统消息总长 `49,397` 字节。
- 对话中同时存在 **5 份未被替换的 `[...中间的工具调用和执行细节已省略...]` 占位块**（entry `[7]` 183B、`[15]` 6,260B、`[21]` 1,373B、`[25]` 2,011B、`[29]` 12,647B），**合计 `22,474` 字节（占非系统上下文 45.5%），累计 215 处乱码**（`- 鏂囦欢璺緞:`、`- 鏁版嵁缁熻:`）。
- 占位块内部没有任何语义摘要，充斥大量空 `## 对话轮次`、重复的 `<read-files>`（内含非路径文本 `APK 钻石迷情 gem match-3 flutter v1.0.0`），以及把报错文本半截当路径抓取的噪音（如 `C:\Users\ma139\Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1，因为在此系统上禁止运行脚`）。

#### 源码根因（三个缺陷叠加）
1. **旧压缩块被永久钉死为 Tier-1 锚点**
   - `guiapp/im_agent_loop_shared.go`（`trimCheckpointHistory`、`providerValidCheckpointHistory`、`visibleCheckpointHandoff`，L13000-L13065）：每次工具批处理同步落盘时，以 `summarizer=nil` 调用 `trimHistoryWithSummaryPrecomputed`，随后将分隔符 `Role` 改为 `"user"`，并把未摘要的原始 `CompactionSource` 展平塞入 `Content`。
   - `guiapp/im_conversation_trim.go`（`extractTurnBoundaryIndices`，L1876-L1922）：下次压缩时，所有 `Role=="user"` 且 `isSyntheticUserMessage(e)==true` 的旧压缩块会被收入 `syntheticTurns` 并选进 Tier-1 `outsideSet`（连带其后续工具调用组一起被 `expandedSet` 展开保留）。结果**历史压缩块永远不会被淘汰**，每触发一次压缩就在上下文里新增一块。
2. **源码硬编码 UTF-8→GBK 乱码**
   - `guiapp/im_conversation_summary_extract.go`（L82、L88、L113、L144）：`"鏂囦欢璺緞: "`（原意 `"文件路径: "`）、`"鏁版嵁缁熻: "`（原意 `"数据统计: "`）及 `containsDataStatistic` 中的中文关键词表（`"璁烘枃"` 等）均已损坏为乱码。中文统计行永远无法命中，反而是带数字和英文 `file` 的报错行被误判为“数据统计”塞入上下文。
3. **`<read-files>` 参数回退污染**
   - `guiapp/im_conversation_summary_extract.go`（`extractKeyToolArg`，L320-L377）：处理 `read_file` 时若 `path`/`file_path` 为空，未直接返回空字符串，而是落入末尾通用 fallback 返回了 `args["query"]`。`compactionFileLists`（`guiapp/im_conversation_trim.go` L998-L1020）将其视为文件路径写入 `<read-files>`，并在后续每次压缩中无条件向后复制。

### 2.2 主会话循环：过早触发与过分裁剪

1. **按条数硬触发不适配工具密集循环**
   - `corelib/agent/conversation_memory.go`（L32）定义 `MaxConversationTurns = 40`，`guiapp/im_history_persistence.go`（L53-L60）持久化上限封顶在 `48` 条 / `48K` tokens。
   - 多工具调用场景（每轮 1 条 assistant + 2~3 条 tool_result）不到 15 轮即触发压缩（日志 `maclaw.log` L239-L240 实录：`[compaction] trigger=auto entries=50->30`）。
   - 新路径 `guiapp/handoff_chat_trim.go`（`trimHistoryWithHandoffMemo`，默认关闭）虽已采用单 `<handoff-memo>` 块解决堆叠，但仍保留 `MaxConversationTurns = 40` 条数触发器。
2. **尾窗口强制收缩至 30%**
   - `guiapp/im_conversation_trim.go`（`finalizeRecentCut`，L1455-L1545）：只要存在 token 预算，便强制将最近保留窗口收紧到 `maxTokens * 3 / 10`，必要时还会切分边界工具调用组并截断最后一条工具输出。
3. **`goal` 等结构化状态工具落入默认 4KB 截断**
   - `corelib/agent/conversation_trim.go`（L964、L1166-L1250）中 `goal` 未注册独立预算类，落入 `MaxToolResultLen = 4096`。在 `13:55` 轨迹中，`goal` 返回 `7,779` 字节被截断至 `2,225` 字符，迫使 Agent 多花一轮调 `read_tool_result` 回读。

### 2.3 编程子 Agent（`SubAgentCompactor`）：架构不对称导致的“过早全量压缩”与“写任务失忆”

`guiapp/coding_subagent_compaction.go` 已具备多项成熟机制：基于 token 比例（75%）+ 提供商实报 `lastPromptTokens` 触发、16K 滞回防抖、单块原地替换、区分读写任务上限（64K / 76K）、保留最多 6 条历史失败命令（`olderFailed`，L975-L1003）、以及无损落盘至 `read_tool_result`。

对照源码后，识别出 **3 处精确的架构不对称短板**：
1. **工具输出折叠层存在严重不对称（最大根因）**
   - `corelib/agent/conversation_trim.go`（L990-L1047）给 `computer_observe`（32KB）和 `browser`（32KB）专门配套了 `FoldComputerUseObserves` / `FoldBrowserObservations`（旧截图/旧探针原地指纹折叠，只保留最新一次全量）。
   - 然而 `read_file` 单次内联预算高达 **`96 KiB`（随窗口放大最高 `256 KiB`）**、`bash`/`ssh` 为 **`16 KiB`**、`web_fetch` 为 **`32 KiB`**——体积是桌面/浏览器观察的 **3~8 倍**，却**完全没有旧输出折叠机制**。
   - 结果：编程任务连续读 2~3 个大文件或跑几次构建日志，就会直接击穿 `64K` 上限并跳入全量压缩，把 5 轮之前的全部推理链抹掉。
2. **`buildCompactionSummary` 的笔记与失败工具采集仅对只读任务开启**
   - `guiapp/coding_subagent_compaction.go`（L1005-L1025）：`collectReadOnlyCompactionNotes`（保留历史推理结论/笔记）和 `collectCompactionFailedToolCalls`（保留失败的工具调用如无效路径/正则/编辑目标）被包在 `if !expectsMutation` 分支内。
   - 写代码任务（`expectsMutation == true`）虽然保留了 `olderFailed` shell 命令，却**跳过了所有 assistant 推理笔记与非 shell 失败工具调用**，且无 LLM 语义交接摘要，导致复杂重构/调试时出现 *Compaction Amnesia*（`guiapp/coding_subagent.go` L1439 注释亦明确记录了该现象）。
3. **大窗口封顶偏紧，且 `MACLAW_HANDOFF_MEMO=coding` 过于激进**
   - 默认模式在 128K~256K+ 模型上触发线封顶在 `64K`、保留尾窗封顶在 `24K / 5 轮`；
   - `HandoffMemoCoding()` 模式进一步下压至 **45% 触发（48K 封顶）+ 仅保留 2 轮 / 15%（16K 封顶）**，容易频繁破坏工作记忆与 Prompt Cache。

### 2.4 外围记忆、知识库与检查点的连带伤害（精确根因与安全护栏）

1. **`## 已注册 Skill` 无上限全量注入导致 System Prompt 膨胀**
   - `guiapp/im_system_prompt_gui_sections.go`（L454-L490）：`for _, s := range runnable` 与 `for _, s := range guided` 无上限遍历输出全部已注册 Skill。随着 `skill_evolution_enabled` 默认开启，已学习技能库持续增长，线性膨胀每轮 System Prompt（`13:55` 轨迹已达 `47,245` 字符，Skill 节独占 `20,598` 字符，23 轮累计消耗 `481,298` input tokens）。
2. **知识库故障慢失败 + 正常查询噪音注入**
   - `guiapp/content_retrieval_order.go`（L531-L537）对 `trusted_knowledge_read_unavailable` **刻意采用 fail-closed 策略**（不因知识库报错而静默放行 ssh/网络）。但当前仅靠循环 `no_progress` 兜底，导致 `14:02` 轨迹空转 **10 轮（消耗 34K tokens）** 才中止。
   - `15:54` 轨迹中，查询“北京天气，生成pdf”时，`knowledge_search` 注入 `14,518` 字节完全无关的个人简历/论文命中，使简单查询耗费 `88,846` input tokens。
3. **后台/队友消息遇到交互会话未决 `inflight-recovery` 槽位的盲区**
   - `guiapp/im_inflight_recovery.go`（L25-L31、L47、L108、L130-L167）：
     - `previousLoopReturned()` 对 `msg.IsBackground` 固定返回 `false`，导致 `recoverAfterPreviousLoop()` 跳过崩溃锁/槽位清理；
     - `applyAppExitAutoResumeDecision()` 同样跳过 `msg.IsBackground`；
     - `retireScheduledOwnerRecoveryState()` 仅覆盖 `isScheduledTaskConversationOwner`（定时任务），不覆盖交互会话 `desktop-user`。
   - 当 `desktop-user` 存在未处理的 `inflight-recovery-*` 槽位、且此时收到**后台/队友消息**（`16:05` 轨迹 entry `[78]` 来自 `angrybird`）时，新 run 既不自动恢复也不提前拦截，白跑完 1 轮 25K token 推理后在 `OnToolBatchStarting` 触发 `ErrInFlightCheckpointRunConflict`（`corelib/agent/conversation_memory.go` L475）直接 `hard_exit`。

---

## 三、主流编程 Agent 压缩机制对照

| 维度 | 当前 MaClaw GUI | Claude Code / Codex CLI / OpenCode 主流实践 | 改进方向 |
| :--- | :--- | :--- | :--- |
| **触发机制** | 主循环：条数（40~48）+ 48K；SubAgent：75% + 64K | **纯 Token 占比驱动**（75%~85%），不用固定条数截断工具循环 | 取消工具循环 40/48 条硬限，按有效窗口比例放宽大窗口封顶 |
| **分级压缩与 Cache 保护** | 仅折叠桌面/浏览器截图；`read_file`/`bash` 无折叠，直接全量压缩 | **两阶段批处理压缩**：Stage 1 按高/低水位**批量**折叠旧工具大输出并冻结前缀（保 Prompt Cache），不足再进 Stage 2 | 补齐 `FoldOldToolOutputs`（与 `FoldComputerUseObserves` 对称）；**严禁每轮滑动改写前缀** |
| **摘要数量** | 主循环同步检查点 5 块堆叠 | **单滚动检查点（Single Rolling Summary）**：上下文永远最多 1 份摘要 | 禁止旧压缩块入 Tier-1 锚点，并去重合并 `recentStart` 内残留旧块 |
| **摘要质量** | 主循环同步路径无摘要且含乱码；SubAgent 写任务跳过笔记与失败工具采集 | **结构化编程交接单**（目标、已确认根因、已改文件及意图、Dead Ends、下一步）+ 真实路径列表 | 立即将笔记/失败工具采集扩展至写任务（零成本），并在低频 Stage 2 引入限时轻量 LLM 交接单 |
| **Thinking / 协议兼容** | 已有 DeepSeek `reasoning_content` 保留规则 | 绝不破坏 `assistant(tool_calls)` ↔ `tool(tool_call_id)` 配对与思考链 | Stage 1 仅改写 `role="tool"` 内容，不动 `assistant` 的 `tool_calls` 与 `reasoning_content` |

---

## 四、架构护栏与不可违背约束（Non-Goals / Invariants）

1. **无损底线不变**：继续保留 `read_tool_result` 无损落盘句柄与加密 checkpoint，压缩/折叠永远不销毁原始数据。
2. **安全门控不变**：
   - 维持 `content_retrieval_order.go` 的 fail-closed 原则，不得因知识库报错而静默放开 ssh/网络（改为**快速失败**）。
   - 维持 `ErrInFlightCheckpointRunConflict` 对**并发活跃 run** 的 fencing 护栏，绝不覆盖仍在运行的任务检查点。
3. **存储与 Skill 契约不变**：
   - 遵守仓库全局 SQLite 规范，严禁新增 `.json` / `.jsonl` 持久化文件；压缩观测指标仅写日志或现有 SQLite 统计表。
   - 瘦身 `## 已注册 Skill` 时，不得破坏 `AGENTS.md` 中“learned skill 原始请求保留在 description 中作为 identity”及 `registeredSkillDescription` 契约。
4. **模型协议兼容不变**：不得破坏 `tool_calls` / `tool_call_id` 配对；含工具调用的对话中完整保留 DeepSeek `reasoning_content`。

---

## 五、分阶段优化实施方案

### 阶段 1：P0 止血修复（零架构风险，优先落地）

1. **根除主循环压缩块堆叠**
   - **改动文件**：`guiapp/im_conversation_trim.go`、`guiapp/im_agent_loop_shared.go`
   - **具体改动**：
     - `extractTurnBoundaryIndices()` 显式跳过 `isCompactionHandoffEntry(e)`，使其落入 `carried` 并由 `previousCompactionSummary(carried)` 合并；同时在 `previousCompactionSummary()`（L885-L915）补齐兜底：若重载后的旧占位块 `CompactionSource` 为空且 `Content` 以 `compactionPlaceholder` 开头（非 `compactionRecoveryPrefix`），需剥离占位头、`<read-files>` 块与 `[tool_result_handle]` 后提取正文参与合并，防止进程重启后再压缩时静默丢失前序进度。
     - `trimHistoryWithSummaryPrecomputed()` 组装 `result` 时，若 `recentStart` 内部仍残留旧压缩块，吸收其内容并去重（若该旧块后紧跟 `providerValidCheckpointHistory` 注入的合成回复 `"好的，我已了解之前的工作摘要。"`，须一并成对移除），严格保证输出中 `count(compaction_entries) <= 1`。
     - `providerValidCheckpointHistory()` 对 `visibleCheckpointHandoff` 施加上限（如 `<= 4000` runes），禁止将未摘要的原始 `CompactionSource` 无限展平拼入可见消息。
   - **回归测试**：连续 5 次触发 `trimCheckpointHistory`，断言分隔符数量恒为 `1`、总长度有界且无重复 `<read-files>`。

2. **修复源码乱码与 `<read-files>` 路径污染**
   - **改动文件**：`guiapp/im_conversation_summary_extract.go`、`guiapp/im_conversation_trim.go`
   - **具体改动**：
     - 修复 `im_conversation_summary_extract.go`（L82、L88、L113、L144）全部乱码字面量（`"文件路径: "`、`"数据统计: "` 及中文关键词表）。
     - 路径抽取增加合法性校验：剔除含中文报错句尾（如 `，因为...`）或未闭合中文括号（如 `（10418`）的伪路径。
     - `extractKeyToolArg()` 对 `agentToolKindReadFile` / `WriteFile` / `EditFile` 未匹配到 `path`/`file_path` 时直接 `return ""`，阻断落入 fallback 把 `query` 当路径返回。
   - **回归测试**（当前 `guiapp/*test*.go` 中对 `extractKeyDataFromEntries` 与 `extractTurnBoundaryIndices` 均**零单测覆盖**，这是乱码与堆叠 Bug 漏网的直接原因）：
     - 新增 `guiapp/im_conversation_summary_extract_test.go`：覆盖中文统计行命中、无乱码断言、`read_file({"path":"","query":"..."})` 不污染 `<read-files>`、伪路径过滤。
     - 扩充 `guiapp/im_conversation_trim_anchor_test.go`：覆盖 `extractTurnBoundaryIndices` 跳过 `isCompactionHandoffEntry`。

3. **补齐 `SubAgentCompactor` 写任务笔记与失败工具采集（零 LLM 成本）**
   - **改动文件**：`guiapp/coding_subagent_compaction.go`（L1005-L1025、L1097-L1127）
   - **具体改动**：
     - 去掉 `collectReadOnlyCompactionNotes` 与 `collectCompactionFailedToolCalls` 的 `if !expectsMutation` 限制，使写代码任务在静态压缩时同样保留最近 6~8 条关键推理结论与失败工具调用记录；
     - 同步扩充 `looksLikeCompactionFailedToolResult()`，覆盖写任务高频失败模式（如 `edit_file` 目标片段未匹配/多处匹配、写入权限错误等），避免压缩后重复提交相同的失败编辑。

4. **修复后台/队友消息的 `inflight-recovery` 盲区 & 知识库故障快速失败**
   - **改动文件**：`guiapp/im_inflight_recovery.go`、`guiapp/im_agent_loop_shared.go`、`guiapp/content_retrieval_order.go`
   - **具体改动**：
     - **恢复槽位前置分流**：在进入首轮 LLM 调用前检查 `UnfinishedSlots()`；若遇到并发活跃 run 直接前置拒绝；若在交互会话收到后台/队友消息且存在未决 `inflight-recovery-*` 槽位，则按策略前置延迟排队或显式提示冲突，**绝不白跑一轮 25K token 推理后再在 `OnToolBatchStarting` 崩掉**。
     - **知识库快速失败（保持 fail-closed）**：`runContentKnowledgeSearch` 记录连续 `trusted_knowledge_read_unavailable` 次数，达到 2 次即终止循环并返回清晰错误提示（替代 10 轮空转）；同时在 `guiapp/semantic_knowledge_read.go` 的 `readTrustedKnowledge`（L105-L135）与 `semanticTrustedKnowledgeReadProjectionWithAssets`（L148-L176）中补齐最低相关性得分过滤与总输出字节上限，阻断无关长文噪音（当前实现无得分过滤且全量拼接 8 条 `SearchEvidenceText`）。

---

### 阶段 2：P1 引入 Cache 友好的两阶段压缩（`FoldOldToolOutputs` / Micro-compaction）

- **改动文件**：新增 `corelib/agent/tool_output_prune.go`（与现有 `corelib/agent/computer_use_observe_fold.go` 完全对称），统一接入两处：
  1. `corelib/agent/context_checkpoint.go`（`CheckpointConversation` 内紧接 `FoldComputerUseObserves` 之后、进入 `buildCheckpointGroups` 之前——一次性覆盖主 GUI 循环、TUI 与 `CompressionHook`）；
  2. `guiapp/coding_subagent_compaction.go`（`TransformConversation` 中 L1304 `h.compactor.ShouldCompact(out)` 之前、`collapsePerRound` 之后，新增 `h.compactor.MicroCompact(out)`；若发生裁剪则更新 `out` 与 `changed=true`，再交由 `ShouldCompact(out)` 自然重算是否仍需升级 Stage 2）。
- **双形态 API 与现有辅助函数复用**：
  - 复用 `corelib/agent/computer_use_observe_fold.go` 已有的 `toolCallNamesFromMessage`、`checkpointToolMessageID`、`replaceMessageContent` 辅助函数；
  - 对称提供两套入口：`FoldOldToolOutputs(msgs []interface{}, opts FoldToolOutputsOptions)`（用于运行态循环）与 `FoldOldToolOutputEntries(entries []ConversationEntry, opts FoldToolOutputsOptions)`（用于持久化/检查点重载，防止重启后已折叠内容复活）。
- **核心设计（高/低水位批处理，保护 Prompt/KV Cache，且与两条路径的 Stage 2 阈值对齐）**：
  1. **高水位触发（关键对齐）**：
     - **主循环（`CheckpointConversation`）**：当前 `defaultCheckpointThresholdPct = 50`（封顶 `48K`），若 Stage 1 设在 60% 会被 50% 的 Stage 2 抢跑绕过。因此需**同步将 Stage 2 `defaultCheckpointThresholdPct` 上调至 `70%~75%`（大窗口封顶 `80K~96K`）**，并将 Stage 1 触发线设在 **`50%~55%`（封顶 `48K~56K`）**。
     - **编程子 Agent（`SubAgentCompactor`）**：Stage 2 已在 `75%`（大窗口封顶上调至 `96K~112K`），Stage 1 触发线设在 **`55%~60%`（封顶 `56K~64K`）**。
     - 低于 Stage 1 高水位时**完全不动历史前缀**，确保 100% Prompt/KV Cache 命中。
  2. **保护区**：最近 `K` 个完整 assistant-tool 轮次（编程态 `K = 6~8`，普通态 `K = 4~6`）保持原样不动。
  3. **批量原地折叠**：一次性扫描保护区之前的 `role="tool"` 消息，仅对大体积输出（`read_file`、`grep`、`bash`、`ssh`、`web_fetch`、`knowledge_search` 等且长度 > 1024 字节）原地替换为单行存根：
     - 严格保留 `assistant` 的 `content`、`tool_calls` 参数、`reasoning_content` 与 `tool_call_id` 配对；
     - 存根保留路径/行范围/退出码/末尾错误行及 `read_tool_result` handle ID（若已落盘）；
     - 严格幂等（已带 `[micro-compacted ...]` 前缀不重复处理）。
  4. **低水位滞回与双调用方/状态机对接约束**：
     - **`CheckpointConversation` 全部调用方清单（全仓仅 2 处非测试调用）**：
       - `guiapp/im_agent_loop_round_prep.go`（L493，`compactAgentLoopConversation`）
       - `corelib/agent/compress.go`（L111，`CompressionHook.TransformConversation`）
       - **必改点**：① 遵循 `opts.DryRun`（`ContextCheckpointShadow` 影子模式下不改写 `Conversation`，仅评估日志）；② 非 DryRun 时若 Stage 1 折叠后降至 Stage 2 阈值以下，返回 `Applied=false, Reason="micro_compacted"` 与折叠后的 `Conversation`；③ **上述两处调用方的 `switch checkpoint.Reason` 白名单必须同步加入 `"micro_compacted"`**，否则会误回退到旧版 `TrimConversation` / `trimConversation`；④ `corelib/agent/compress.go`（L88-L96）的热路径前置门控 `checkpointTriggerExceeded` 必须同步下调至 Stage 1 水位，否则 `CompressionHook`（TUI/CLI）会在 50%~55% 区间直接 `return nil` 绕过 Stage 1。
     - **`SubAgentCompactor` 状态机对接**：若 Stage 1 成功压低至 Stage 2 阈值以下，**清零 `c.lastPromptTokens = 0`、`c.forceCompact = false`、`c.sealedEstimate = 0`**，但**严禁递增 `c.compactionCount`**（否则会误触发 `coding_subagent.go` L2764-L2774 的 `compactedInWave` → `wantCompactionChurn` 提前收敛警告）；若 Stage 1 无可折叠项或仍超阈值，**不得设置 `c.stalled = true` 或 `c.sealedEstimate`**，直接透传进入 Stage 2 全量压缩。

---

### 阶段 3：P1 调优 Stage 2 全量压缩与编程语义交接

1. **工具循环取消低条数硬截断（全仓 5 处触发点同步对齐）**
   - 经全仓排查，`MaxConversationTurns = 40` / `48` 的硬条数截断分布在 5 处：`guiapp/im_history_persistence.go`（L60）、`guiapp/im_agent_loop_shared.go`（L13005 `trimCheckpointHistory`）、`guiapp/handoff_chat_trim.go`（L35）、`corelib/agent/conversation_trim.go`（L540 `TrimHistory`，被 `guiapp/coding_agent_resume.go` L546 编程恢复路径直接调用）及 `corelib/agent/handoff_chat.go`（L461）。
   - 对含工具调用的会话统一取消 `40`/`48` 条固定条数硬触发（避免改了持久化层却被 `trimCheckpointHistory` 或 `coding_agent_resume.go` 重新砍回 40 条），改为**纯 token 预算驱动** + 高兜底条数上限（`160~200` 条）。
2. **放宽过度紧缩的预算参数**
   - 主循环 `finalizeRecentCut`：尾窗比例从 `30%` 放宽至 `45%~50%`。
   - `SubAgentCompactor`：在 128K+ 大窗口模型上，将 Stage 2 触发封顶从 `64K` 上调至 `96K~112K`（仍受 `75%` 窗口比例约束），保留尾窗封顶从 `24K` 上调至 `32K~40K`。
   - 若后续计划将 `MACLAW_HANDOFF_MEMO=coding` 转正，先将当前 `0.45 触发 / 2 轮 / 15%（16K）` 回调至 `0.65~0.75 触发 / 4~5 轮 / 25%~30%`。
   - 在 `corelib/agent/conversation_trim.go` 中为 `goal` 工具注册独立预算（`8KB~12KB`），避免目标状态本身触发 4KB 截断导致额外 `read_tool_result` 往返。
3. **编程 SubAgent 补齐限时 LLM 语义交接摘要**
   - 经 Stage 1 过滤后 Stage 2 触发频率已显著降低，在 Stage 2 引入 1 次限时（3~5s 超时，失败/超时无感降级为阶段 1 增强后的静态锚点）的轻量模型调用，按固定 5 段模板输出交接单：
     1. **当前目标与验收标准**
     2. **已确认根因与关键代码位置**（精确到 `文件:符号/行号`）
     3. **已修改文件与变更意图**
     4. **已尝试但失败的路径（Dead Ends）**
     5. **下一步精确动作**

---

### 阶段 4：P2 系统提示瘦身与压缩可观测性

1. **System Prompt 减重（遵守 Skill 契约）**
   - 针对 `guiapp/im_system_prompt_gui_sections.go`（L454）中 `## 已注册 Skill`（当前 `20.6KB`）：保持 `registeredSkillDescription` 与学习技能 identity 契约不变，改为**按意图 top-K 注入详细行（如 top 15~20）+ 其余仅列紧凑名称索引**（通过 `manage_skill` / `tools_search` 按需展开），预计为所有会话直接释放 ~10K tokens 固定开销。
2. **压缩质量可观测指标（日志埋点）**
   - 在 `[compaction]` / `[coding-subagent-compaction]` 日志中统一记录：
     - `stage`（`micro` vs `full`）、`trigger`（`token` / `prompt_usage` / `entry_cap`）
     - `before_tokens -> after_tokens`、`saved_pct`、`duration_ms`、`summary_mode`（`llm` vs `static_fallback`）
     - **`re_read_after_compact`（黄金指标）**：直接复用 `guiapp/coding_subagent.go`（L2764-L2774）已有的 `readCountsInWave`、`compactedInWave`、`topFile/topCount` 统计并输出到日志，无需另建状态结构，用于持续量化验证是否仍存在“过分压缩”。

---

## 六、实施顺序与验收标准

| 批次 | 内容 | 核心验收标准 |
| :--- | :--- | :--- |
| **第 1 批（P0）** | 阶段 1 全部修复 + 回归单测 | ① 连续 5 次同步 checkpoint 后分隔符恒为 1 块、无乱码、`<read-files>` 无查询词；② `SubAgentCompactor` 写任务保留笔记与失败工具记录；③ 后台/队友消息遇到未决 `inflight-recovery` 不再首轮推理后崩溃；④ 知识库故障 2 次内快速失败（保持 fail-closed） |
| **第 2 批（P1）** | 阶段 2 `FoldOldToolOutputs` + 阶段 3 参数放宽与 `goal` 预算 | ① 低于 Stage 1 触发水位（主循环 50%~55% / 编程子 Agent 55%~60%）前缀零变更（Prompt Cache 命中率不受影响）；② Stage 1 批折叠后全量压缩频率下降 ≥50%；③ DeepSeek `reasoning_content` 与 `tool_calls` 配对单测 100% 通过 |
| **第 3 批（P1/P2）** | 阶段 3 编程语义交接单 + 阶段 4 Skill Prompt 瘦身与监控 | ① System Prompt 体积下降 ≥35%；② 日志可观测 `stage` 与 `re_read_after_compact` 指标；③ 长编程任务 `re_read_after_compact` 显著下降 |
