# 记忆模块运行时缺陷分析与改进方案（2026-12-30，Review 终版）

## 1. 背景与证据来源

本文档基于本地运行目录 `~/.maclaw` 在 **2026-12-30 13:49 ~ 17:21** 的实时日志与存储快照，经过多轮源码深度核查、并发安全与测试契约评审后，形成可直接落地的分阶段改进方案。

- **日志文件**：`~/.maclaw/logs/maclaw.log`（约 2.85 MB）
- **记忆存储**：`~/.maclaw/memory/memory.db`（主库 34.6 MB / WAL 24.6 MB）、`~/.maclaw/memory/archive.db`（主库 2.23 MB / WAL 4.38 MB）及同目录下 JSON 文件
- **数据库快照摘要**：
  - `memory.db`：`memories` 共 **738** 行（活跃 285 行、软删 453 行、休眠 10 行、`superseded=0`）；活跃记忆缺失 embedding 为 **0**；`quick_check=ok`
  - `memories_fts`：**279** 行，而 `memories_fts_rowid` 与 `DISTINCT id` 均为 **275** 行（存在 **4** 条重复索引 ID）
  - `archive.db`：`archive_entries` 共 **178** 行，`quick_check=ok`，已停止写入 `entry_json` 但列定义仍残留
  - **SQLite 驱动版本**：`go.mod` 使用 `modernc.org/sqlite v1.46.1`（支持 `ALTER TABLE ... DROP COLUMN`）

---

## 2. 缺陷总览

| 编号 | 优先级 | 缺陷标题 | 核心影响 | 精确涉及文件 |
| --- | --- | --- | --- | --- |
| M-1 | **P0** | `online_extractor` 吞掉 `ctx` 错误 + 30s 共享超时导致重复抽取 | 同一请求最多重跑 7 次，浪费 token；且 `classifyOperation` 超时被伪装为 `OpNoop` | `corelib/memory/online_extraction_queue.go`、`corelib/memory/online_extractor.go`、`corelib/memory/types.go`、`guiapp/conversation_archiver.go` |
| M-2 | **P0** | `memoryPipeline` 定时调度被高频重置导致严重饥饿 | 3.5 小时内调度 42 次仅执行 1 次，压缩/整理/衰减维护几乎停摆 | `guiapp/app.go`、`guiapp/app_maclaw_llm.go`、`guiapp/foreground_agent_qos.go`、`corelib/memory/pipeline.go` |
| M-3 | **P1** | `memories_fts` 索引出现重复 ID 记录 | 4 条记忆在 FTS 中各存 2 次，影响 BM25 召回排序与去重 | `corelib/memory/backend_sqlite.go` |
| M-4 | **P1** | 记忆模块仍存在实时 JSON/JSONL 文件与 JSON 列持久化 | 违反仓库 2026-12-26 全局禁 JSON 存储规范 | `corelib/memory/online_extraction_queue.go`、`corelib/memory/project_index.go`、`corelib/memory/archive.go`、`corelib/memory/backend_sqlite.go`、`corelib/memory/store.go`、`corelib/memory/store_factory.go` |
| M-5 | **P1** | `qwen3-embed` 在内存尖峰期初始化回退 CPU-SIMD 且不可恢复 | 向量化变慢，进一步放大 M-1 超时压力 | `corelib/embedding/qwen3_vulkan.go`、`corelib/embedding/embed_accel_log.go` |
| M-6 | **P2** | `prompt_prefix` 日志全输出空串 SHA256 且缺少会话标识 | GUI 仅用 `PrepareConversationPrefix` 固定空 `AGENTS.md`，日志全是 `e3b0c442...` 无法诊断 | `guiapp/im_system_prompt.go`、`corelib/agent/prompt_prefix.go` |
| M-7 | **P2** | `memory.db-wal` / `archive.db-wal` 长期未 checkpoint | WAL 占比过高（`archive.db-wal` 约为正式库 2 倍），全模块无 checkpoint 钩子 | `corelib/memory/backend_sqlite.go`、`corelib/memory/archive.go`、`corelib/memory/pipeline.go`、`corelib/memory/store.go` |
| M-8 | **P2** | `conversation_memory` 日志路径与实际 SQLite 后端矛盾 | 打印 `.json` 路径却标注 `storage=sqlite`，误导故障排查 | `corelib/agent/conversation_memory.go`、`guiapp/app.go` |

---

## 3. 分项改进方案

### M-1（P0）：修复 `online_extractor` / `online_extraction_queue` 超时判定、错误吞没与重试机制

#### 现象与证据
- `maclaw.log` 在 `15:43:50 ~ 16:06:03` 记录同一请求被保留重试 **6 次**，直到第 7 次才清空队列；`16:02:47` 同一秒先后打印：
  ```text
  [online_extractor] completed: extracted=2 added=0 updated=1 deleted=0 noop=1
  [online_extraction_queue] retained failed request owner="desktop-user" attempts=6
  ```

#### 根因分析（源码核实）
1. **隐藏根因——`online_extractor.go:374-380` 吞掉 `ctx` 取消/超时错误**：
   `classifyOperation` 触发 `context.DeadlineExceeded` 或 `context.Canceled` 时被静默转为 `(OpNoop, nil)`，使 `result.Errors == 0`、`result.Noops++`，输出误导性的 `completed` 日志；而队列层看到 `ctx.Err() != nil` 又将其判为失败重跑。
2. **超时预算与下游实际等待链不匹配**：
   - `online_extraction_queue.go:263` 对整批仅给硬编码 `30s`。
   - 而 `guiapp/conversation_archiver.go:228-238` 的 `archiverLLMCaller.ChatCallContext` 每次调用都要经历：**`waitForForegroundAgentIdle` 等待 + `llm-scheduler` 槽位排队 + `http.Client{Timeout: 60s}`**。任何超过 30s 的单次排队+调用都会被队列层强行截断。
3. **Phase 2 静默退出（`online_extractor.go:199-203`）**：检测到 `ctx.Done()` 直接 `return result`，不输出中止原因和进度。
4. **正常前台抢占被计入异常重试**：前台交互触发 `preempt_background` 取消后台请求时，队列同样递增 `attempts`。

#### 改进方案
1. **修复 `classifyAndApply` 错误分类（防静默丢弃）**：
   - 当 `classifyOperation` 返回的错误满足 `errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)`（或 `ctx.Err() != nil`）时，**必须向上返回错误并终止 Phase 2 循环**，严禁伪装为 `OpNoop`。
   - 仅对非取消类的 LLM 响应格式/解析失败保持 `OpNoop` 防污染降级，并打印警告日志。
2. **对齐下游 `60s` 调用预算的分层超时**：
   - 队列层创建受 `Stop()` 控制的总上限上下文 `batchCtx`（上限 `180s`，避免与下游 `60s` 单次调用冲突）。
   - `extractAndIntegrate` 内部为 Phase 1 派生 `60s` 子超时，为每条 Phase 2 `classifyAndApply` 派生 `60s` 子超时（与 `archiverLLMCaller` 的 `60s` HTTP 超时对齐，留足空闲等待与槽位排队余量）。
3. **按真实完成状态判定成败与幂等收尾**：
   - 在 `OnlineExtractionResult`（`corelib/memory/types.go:508`）中补充 `ProcessedFacts`、`Aborted`、`AbortReason`（`preempted` / `deadline_exceeded` / `stopped` / `error`）。
   - 在 `online_extractor.go:186` 统计 `result.ExtractedFacts` 之前先过滤掉 `strings.TrimSpace(fact.Content) == ""` 的空白项（原代码在 L207 `continue` 跳过空白项），避免因空白 fact 导致 `ProcessedFacts < ExtractedFacts` 误判整批失败。
   - 仅当 `!result.Aborted && result.Errors == 0 && result.ProcessedFacts == result.ExtractedFacts` 时判定整批成功并从队列移除。
   - 若 Phase 2 中途因 `ctx.Done()` 提前退出，显式输出结构化日志（`phase=phase2 processed=X/Y added=... updated=... reason=... elapsed=...`）。
   - 幂等性说明：单次超时放宽至 `60s` 且消除错误吞没后，极少数中途中断重跑时，已落库 fact 会经相似度检索被自然归类为 `OpNoop`，无需引入复杂的分片 fact 持久化状态机。
4. **区分抢占取消与真实失败的重试/独立死信表策略**：
   - **正确识别下游 `llm-scheduler` 抢占（关键细节）**：`guiapp/llm_concurrency_scheduler.go:346` 的 `preempt_background` 取消的是调度器租约的**子上下文**，此时队列层 `batchCtx.Err()` 仍为 `nil`，取消错误只通过 LLM 调用返回值（`errors.Is(err, context.Canceled)`）传回 `extractAndIntegrate`。因此需由 `extractAndIntegrate` 在下游返回 `context.Canceled`（且非 `batchCtx` 超时）时标记 `result.AbortReason = "preempted"`，队列层据此（以及 `batchCtx` 被非 `stopped` 取消时）识别抢占。
   - 被前台抢占取消：使用短退避（如 `10s`），**不递增 `attempts` 死信计数**（另记 `preempt_count` 供观测），防止正常高频对话将后台抽取打入死信。
   - 真实超时/LLM 错误：采用指数退避（生产默认 `30s -> 1m -> 2m -> 5m`，上限 `15m`，保留包内可注入 `retryBackoff` 钩子供单测毫秒级验证）+ `maxAttempts = 5`。
   - **独立死信表（防 `request_key` 主键冲突 + 保留在途新消息）**：超限后在同一事务内**仅将本次失败的 `processed` 批次**迁入独立的 `online_extraction_dead_letters`（自增 `id` 主键），并复用 `online_extraction_queue.go:339-350` 的 `processedIDs` 扣减逻辑保留执行期间新追加或超出单批上限（20 条）的未处理消息；仅当剩余消息为空时才从 `online_extraction_queue` 删除该 `request_key`，否则重置 `attempts = 0`、`preempt_count = 0` 继续处理新消息。

#### 验证计划
- 单元测试：`classifyOperation` 返回 `context.DeadlineExceeded` → 断言不再计入 `Noops`，而是 `Errors > 0`、`Aborted == true` 且中断循环。
- 单元测试：Phase 1 耗时 25s + 2 条 Phase 2 各耗时 20s → 在分层预算下整批成功清空队列。
- 单元测试：被前台取消 3 次 → `attempts` 保持 0 且不进死信；真实失败 5 次 → 迁入死信表，且随后同一 `ownerID` 的新消息可正常入队并抽取成功。
- 单元测试：Phase 2 中途取消 → 日志包含 `phase=phase2`、`processed=1/2` 与明确 `reason`。

---

### M-2（P0）：解决 `memoryPipeline` 定时调度饥饿问题

#### 现象与证据
- 13:49:25 ~ 17:21:37 共打印 `[agent-qos] schedule_memory_pipeline seq=1..42 delay=10m0s`，全程仅真正执行 **1 次**。

#### 根因分析（源码核实）
1. **`guiapp/app.go:1709-1730` 无上限重置 + 强制抬高短延迟**：
   - 每次调用 `triggerMemoryPipelineSoon` 都 `Stop()` 旧 timer 并重新顺延 `10m0s`，形成 debounce starvation。
   - L1716 将 7 处显式传入 `45s` 的调用方（`app_project_search.go:6595`、`im_compression_lifecycle.go:23`、`im_task_context_adapter.go:233`、`im_task_sediment.go:168`、`im_tools_misc.go:2285`、`semantic_memory_manage.go:176`、`workflow_artifact_saver.go:130`）无差别拉长到 `10m`。
   - `corelib/memory/pipeline.go:350` 的 `Pipeline.TriggerSoon` 存在同样无上限重置逻辑。
2. **高频无关触发源**：
   - `guiapp/app_maclaw_llm.go` 中 **7 处** OAuth token 刷新（L4843/4862/4894/4939/4959/5076/5088）调用 `SaveMaclawLLMProviders` → L1849 调用 `a.refreshMemoryEvolutionLLM()` → `guiapp/app.go:2354` **无条件**重置 10m 定时器。

#### 改进方案
1. **最大等待上限（`maxWait`）+ `earliest-wins` 调度语义**：
   - 在 `App`（及 `Pipeline.TriggerSoon`）中维护 `memoryPipelineFirstScheduledAt`、`memoryPipelineNextFireAt`、`memoryPipelinePeriodic`（标识 `app.go:1803` 的 6h 常规周期槽）与 `memoryPipelineRetryActive`（标识当前是否处于 `rescheduleMemoryPipelineRun` 的 `30s` 空闲重试退避期）。
   - `maxWait` 解析规则：`App` 默认 `20m`，当测试覆写 `a.memoryPipelineDebounce > 0`（如 `app_project_search_test.go` 设 `1ms`/`10ms`）时按 `2 * a.memoryPipelineDebounce` 缩放（支持 `a.memoryPipelineMaxWait` 显式覆写）；`Pipeline.TriggerSoon(delay)` 自身按 `min(max(2*delay, 10ms), 20m)` 计算 `maxWait`，既保 `pipeline_trigger_test.go` 的 `20ms` 突发合并，又防长周期饥饿。
   - 计算候选触发时间：`targetAt = min(now + delay, firstScheduledAt + maxWait)`，若 `targetAt.Before(now)` 则钳制为 `now`（防负延迟）。
   - **取更早原则 + 防前台繁忙期忙等**：
     - 若当前处于空闲重试退避期（`memoryPipelineRetryActive == true` 且 `memoryPipelineNextFireAt.After(now)`），仅当调用方**原始 `now + delay`** 严格早于 `memoryPipelineNextFireAt`（兼容 `TestTriggerMemoryPipelineWaitsForGlobalQuietPeriod` 静默期结束后以 `1ms` 唤醒）时才覆盖重试定时器，**禁止**因 `firstScheduledAt + maxWait` 已过期而把 `30s` 重试覆写为 `0s` 触发忙等自旋。
     - 非重试态下，若当前已有非周期 timer 且 `memoryPipelineNextFireAt <= targetAt`，保持现有 timer 不重置；仅当 `memoryPipelineTimer == nil`、当前为 `6h` 周期槽被业务事件提前、或 `targetAt < memoryPipelineNextFireAt` 时重设 timer。
   - `rescheduleMemoryPipelineRun`（`app.go:1849`）同步设置 `memoryPipelineRetryActive = true` 与 `memoryPipelineNextFireAt = now + retryDelay`，防止 `30s` 重试被随后的 `10m` 触发覆盖或被过期 `maxWait` 打断。
   - 维护真正开始执行时（以及 `Pipeline.Stop()` / `Pipeline.TriggerSoon` 回调触发时）清空 `firstScheduledAt`、`nextFireAt` 与 `retryActive`；若因前台抢占被 `cancelMemoryPipelineRun`（`foreground_agent_qos.go:55`）中止，重排时保留原 `firstScheduledAt`（不再把 `maxWait` 归零重算）。
2. **基于有效指纹的单点解耦（覆盖全部 OAuth 刷新路径）**：
   - 在 `App` 维护由 `memoryPipelineScheduleMu` 保护的 `memoryEvolutionLLMFingerprint`（仅包含 `configured`、`providerName`、`url`、`model`、`protocol`，**不包含** `AccessToken`/`RefreshToken`/`TokenExpiresAt`，确保与并发 OAuth 续期路径 `-race` 安全）。
   - `refreshMemoryEvolutionLLM()`（`app.go:2329`）仅在首次创建 `memoryMaintenance` 或该指纹真正变化时，才调用 `triggerMemoryPipelineSoon`；所有 7 处 OAuth token 续期及未来凭据刷新天然不再重置记忆维护定时器。
3. **恢复短延迟语义并补充可观测日志**：
   - 移除 `app.go:1716` 对 `< 10m` 延迟的一刀切抬高，保留调用方显式短延迟（如 `45s`）。
   - 扩展 `triggerMemoryPipelineSoonWithReason(delay, reason)`，日志打印 `seq`、`reason`、`delay`、`reset=true/false`、`age`。

#### 验证计划
- 单元测试：每 2 分钟调用 `triggerMemoryPipelineSoon(10m)` 共 10 次 → 在 `maxWait` 到达时必然触发且出现 `reset=false`。
- 单元测试：已有 `45s` 短延迟或 `30s` 空闲重试时再收到 `10m` 常规调度 → 保留更早的触发时间不被推迟。
- 单元测试：仅变更 OAuth token 调用 `SaveMaclawLLMProviders` → 指纹不变，不递增 `memoryPipelineScheduleSeq`。
- 回归 `app_project_search_test.go` 等现有快速单测，确保 `memoryPipelineDebounce = 1ms` 路径无超时回归。

---

### M-3（P1）：修复 `memories_fts` 重复索引与一致性防护（保 O(log N) 性能与 CJK 分词）

#### 现象与证据
- `memories_fts` = **279** 行，`memories_fts_rowid` = **275** 行，`COUNT(DISTINCT id)` = **275** 行（4 个重复 ID）；10 条 `dormant=1` 活跃记忆均不在 FTS 中（符合 `Entry.IsActive()` 语义）。

#### 根因分析（源码核实）
- `backend_sqlite.go:137-161` 的 `ensureMemoriesFTSRowidMap` 使用 `INSERT OR REPLACE INTO memories_fts_rowid(id, fts_rowid) SELECT id, rowid FROM memories_fts`，同 `id` 多行时映射表只保留最后一条 `fts_rowid`，其余孤儿行此后永远无法经 `WHERE rowid = ?` 删除。
- **两大实现约束**：
  1. **性能约束**：`id` 在 FTS5 中是 `UNINDEXED` 列，正常写入热路径**严禁**无条件执行 `DELETE FROM memories_fts WHERE id = ?`（否则退化为全表扫描，破坏 `fts_rowid_perf_test.go`）。
  2. **分词约束**：FTS 文本由 `sqliteFTSText(entry)` 生成（包含 `corebm25.Tokenize` 的 CJK 词元），重建时**严禁**用纯 SQL `INSERT INTO memories_fts SELECT id, content FROM memories`（否则破坏中文分词召回），必须走 `scanEntry` + `sqliteFTSText`。

#### 改进方案
1. **启动一致性自检与事务重建（`ensureMemoriesFTSIntegrity`，避免大库每次全扫 FTS5）**：
   - 在 `createMemoryTables(db)` 阶段（并发访问开始前）先做 O(1)/索引级快检：`ftsCount`（`SELECT COUNT(*) FROM memories_fts`）、`mapCount`（`SELECT COUNT(*) FROM memories_fts_rowid`）、`activeCount`（`SELECT COUNT(*) FROM memories WHERE deleted_at IS NULL AND dormant = 0 AND superseded = 0 AND TRIM(id) != ''`）。
   - 仅当三者不一致，或首次升级尚未写入 `memory_meta('fts_integrity_v2') = '1'` 时，才执行 `SELECT COUNT(DISTINCT id) FROM memories_fts` 深度去重校验，避免干净大库每次启动全表扫描 FTS5。
   - 发现任意不一致时，先读取活跃非 `dormant` 非 `superseded` 行并经 `scanEntry` 预计算 `sqliteFTSText(e)`，再在单事务内清空并重建 `memories_fts` 与 `memories_fts_rowid`，最后标记 `fts_integrity_v2 = '1'` 并记录修复日志。
2. **热路径保持 O(log N)，双删除路径异常分支自愈**：
   - 正常 upsert 保持 `memories_fts_rowid` → `DELETE FROM memories_fts WHERE rowid = ?`。
   - 同步覆盖**批量预编译路径** `(*sqliteMemoryFTSStmts).delete`（`backend_sqlite.go:649-668`）与**单条事务路径** `sqliteDeleteFTSTx`（`backend_sqlite.go:718-738`）：仅当 `DELETE FROM memories_fts WHERE rowid = ?` 返回 `RowsAffected == 0`（映射脱节）时，在该异常分支兜底执行一次 `DELETE FROM memories_fts WHERE id = ?` 并记告警日志。

#### 验证计划
- 单元测试：构造含重复 `id` 脏库 → 重新打开 `NewSQLiteBackend`，断言 `ftsCount == distinctCount == mapCount == activeCount` 且中文关键词 FTS 召回正常。
- 回归 `fts_rowid_perf_test.go` 与并发 upsert 测试，验证无执行计划退化。

---

### M-4（P1）：清理记忆模块残余 JSON/JSONL 文件与 JSON 列（合规改造 + 单连接复用 + 兼容全测试模式）

#### 源码核实与关键架构约束
- **单连接复用约束（防 `SQLITE_BUSY`）**：`sqliteBackend` 对 `memory.db` 使用 `db.SetMaxOpenConns(1)`（`backend_sqlite.go:55`）。同进程内 `online_extraction_queue` 与 `task_prefs` **必须复用 `sqliteBackend` 的同一个 `*sql.DB`**，严禁再各自 `sql.Open("sqlite", memory.db)` 争抢文件锁。
- **非 SQLite 兼容约束（防破坏 `NewStore(".../memories.json")` 重启持久化单测）**：`online_extraction_queue_test.go:108` 的 `TestExtractionQueueRetriesAfterRestart` 通过 `NewStore(filepath.Join(t.TempDir(), "memories.json"))` 创建 `Store`（此时 `store.backend` 非 `*sqliteBackend`）。因此当 `store.backend` 不是 `*sqliteBackend` 但有目录路径时，队列与 `ProjectIndex` 应打开独立的小型 `.db` 文件（`online_extraction_queue.db` / `task_prefs.db`，`ownsDB = true`），并在 `Stop()` / `Close()` 时关闭——既保证**零 `.json` 写入**，又保持所有重启恢复测试 100% 绿灯。
- **逐项现状**：
  1. `online-extraction-queue.json`（`online_extraction_queue.go:61,436`）：仍在实时写 JSON。
  2. `task_prefs.json`（`project_index.go:80,112-130,1106`）：仍在实时写 JSON；`TaskPref` 完整字段含 **`Name`, `Pinned`, `Hidden`, `Archived`, `LLMProviderID`, `LLMModel`, `LLMCodingProviderID`, `LLMCodingModel`**。
  3. `archive.json.transitions.jsonl`（`archive.go:57,1014`）：仍在实时追加 JSONL。
  4. `archive_entries.entry_json`（`archive.go:838,884`）：已停止写入（均写 `''`），无索引引用，可直接 `DROP COLUMN`。
  5. `memories.extra`（及 `archive_entries.extra`）：`backend_sqlite.go:1007-1021` 含 12 个字段，且 `tags`/`entities` 同为 JSON 列。
  6. `ai_assistant_conversation.json`（`guiapp/app.go:2664-2685`）：底层已切 `.db`，仅作逻辑基准路径，日志归入 M-8 修正。

#### 分阶段改造方案

**M-4a：消除所有实时 JSON/JSONL 文件写入 + 删 `entry_json` 列（优先落地）**
1. **`online_extraction_queue` SQLite 化**：
   - 生产 SQLite 模式下复用 `sqliteBackend.db`（`memory.db`），非 SQLite 有路径模式下打开独立 `online_extraction_queue.db`（`ownsDB = true`，在 `queue.stop()` 关闭）。
   - 建表（活跃队列与死信彻底分离，避免 `request_key` 主键冲突，并完整覆盖 `WriteContext` 全部 5 个字段：`owner_id`、`project_path`、`source`、`session_id`、`turn_id`）：
     - `online_extraction_queue(request_key TEXT PRIMARY KEY, owner_id TEXT, project_path TEXT, source TEXT, session_id TEXT, turn_id TEXT, summary TEXT, reference_time TEXT, attempts INTEGER, preempt_count INTEGER, not_before TEXT, last_error TEXT, created_at TEXT, updated_at TEXT)`
     - `online_extraction_queue_messages(request_key TEXT, seq INTEGER, msg_id TEXT, role TEXT, content TEXT, PRIMARY KEY(request_key, seq))`
     - `online_extraction_dead_letters(id INTEGER PRIMARY KEY AUTOINCREMENT, request_key TEXT, owner_id TEXT, project_path TEXT, source TEXT, session_id TEXT, turn_id TEXT, summary TEXT, reference_time TEXT, attempts INTEGER, last_error TEXT, message_count INTEGER, created_at TEXT, dead_lettered_at TEXT)`
     - `online_extraction_dead_letter_messages(dead_letter_id INTEGER, seq INTEGER, msg_id TEXT, role TEXT, content TEXT, PRIMARY KEY(dead_letter_id, seq))`
   - 启动一次性只读导入旧 `online-extraction-queue.json`，成功后重命名为 `.migrated`。
   - **退出顺序保障（`store.go:3759-3815`）**：`Store.Stop()` 当前未停止 `s.onlineExtractor`；共享 `sqliteBackend.db` 后，必须在 `Store.Stop()` 调用 `s.backend.Close()` **之前**先幂等调用 `oe.Stop()`（排空队列 worker）及 `s.projIndex.Close()`，防止退出阶段 worker 访问已关闭的 `*sql.DB`。
   - **测试适配**：`guiapp/im_online_extraction_queue_test.go:40` 当前直接 `os.ReadFile("online-extraction-queue.json")` 校验队列落盘，迁移后同步改为校验 SQLite `online_extraction_queue` 表持久化。
2. **`task_prefs` SQLite 化**：
   - 新增 `NewProjectIndexWithDB(db *sql.DB, legacyDir string)`，通过 `store_factory.go:266` 的 `newStoreFromEntries` 透传已打开的 `sqliteBackend.db`（`ownsDB = false`），在构造阶段即完成单连接复用。
   - 独立调用 `NewProjectIndex(dir)`（或 `store.go:359` 非 SQLite 模式）使用 `filepath.Join(dir, "task_prefs.db")`（`ownsDB = true`），并在 `ProjectIndex.Close()`（由 `Store.Stop()` 在 `backend.Close()` 之前调用）中释放连接。
   - 建表：`task_prefs(project_path TEXT PRIMARY KEY, name TEXT, pinned INTEGER, hidden INTEGER, archived INTEGER, llm_provider_id TEXT, llm_model TEXT, llm_coding_provider_id TEXT, llm_coding_model TEXT, updated_at TEXT)`。
   - 一次性迁移顺序（兼容 `project_index_test.go:770/818/843`）：先读旧 `task_prefs.json`（及 `task_names.json`）→ 执行 `normalizeTaskPrefs` 规范斜杠路径合并 → 若 `version < 1` 执行 `migrateTaskPrefsToCodingBase` → 事务写入 `task_prefs` 表并 commit → 最后将旧 `.json` 重命名为 `.migrated`。
   - 测试适配与 Windows 句柄释放清单：
     - `guiapp/app_project_search_test.go:337-354` 当前直接读取 `task_prefs.json` 模拟重启恢复，`corelib/memory/project_index_test.go:1085-1091`（`TestTaskPrefsMigrationMaterializesLegacyFollow`）直接回读 `task_prefs.json` 断言 `"version": 1`，迁移后需同步改为校验 SQLite 持久化与 `.migrated` 重命名。
     - `project_index_test.go:780/832/852/1077/1093` 在 `t.TempDir()` 中调用 `NewProjectIndex(dir)` 后需补充 `t.Cleanup(func() { _ = pi.Close() })`，防止 Windows 下未关闭的 `task_prefs.db` 句柄导致临时目录清理失败。
3. **`archive.json.transitions.jsonl` 迁入 `archive.db`**：
   - 在 `archive.db` 新增 `archive_transitions(id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp TEXT, action TEXT, count INTEGER)` 与 `archive_transition_items(transition_id INTEGER, entry_id TEXT, PRIMARY KEY(transition_id, entry_id))`，由 `ArchiveStore` 复用 `a.db` 写入。
   - 同步更新 `store_archive_property_test.go:616` 校验 SQLite 审计表。
4. **移除 `archive_entries.entry_json` 列（防新库建表启动崩溃）**：
   - `ensureArchiveRelationalSchema`（`archive.go:550-603`）在 `archive.go:597` 查询 `length(entry_json) > 0` 前，**必须先检查 `existingCols["entry_json"]`**（已由 L559 `PRAGMA table_info` 收集）；新库建表移除 `entry_json` 列后若跳过该判断，首次启动会直接报 `no such column: entry_json`。
   - 仅当 `existingCols["entry_json"]` 存在时执行存量回填与 `ALTER TABLE archive_entries DROP COLUMN entry_json`，并从 `CREATE TABLE` DDL 与 `archiveUpsertSQL` 中彻底移除。

**M-4b：拆解 `memories.extra` / `tags` / `entities`（独立 `relational_v2` 迁移）**
- 标量字段提升为 `memories`（及 `archive_entries`）强类型列：`parent_id`, `valid_at`, `invalid_at`, `derived_kind`, `interval_start`, `interval_end`, `stability_*`, `boundary_*`。
- 一对多集合拆为关联表：`memory_tags`、`memory_entities`、`memory_relations`、`memory_children`、`memory_evidence`、`memory_versions`（同步适配 `ArchiveStore` 共用的 `scanEntry`）。
- 事务内迁移 + 抽样/计数回读校验一致后写入 `schema_version = relational_v2`，再 `DROP COLUMN extra/tags/entities`。

---

### M-5（P1）：缓解 `qwen3-embed` 低内存回退 CPU-SIMD 与并发安全的可恢复机制

#### 现象与源码核实
- `corelib/embedding/qwen3_vulkan.go:132-139` 仅在 `initVulkan()` 初始化阶段校验 `avail < qwen3VKWeightBytes(q) + 256<<20`（~728 MB），且拒绝时不立即打日志；一旦被拒，该实例生命周期内永不恢复 Vulkan。
- **并发安全与生命周期约束（`device_select.go:157-182`、`accel.go:288-335`、`qwen3.go:737-758`）**：
  1. `initBackends()` 会启停 `embedAccelLog` ticker，**不能**在推理并发期间直接调用。
  2. `Qwen3Embedder.ApplyAccel`（`accel.go:294`）使用 `q.accelMu` 串行化运行时 GPU 启停；`Close()`（`qwen3.go:739-758`）通过 `q.inflight.close()` 排空在途调用后再释放 `q.mmap` 与 `q.q8pArena`。后台恢复若不进入 `q.inflight` 且不持 `q.accelMu`，会与 `Close()` 发生权重内存 UAF 崩溃，或与 `ApplyAccel(false)` 竞态导致新创建的 Vulkan 设备永久泄漏。

#### 改进方案
1. **单飞保护 + 生命周期锁护航 + 滞回阈值/冷却期的可恢复 Vulkan 探针**：
   - 在 `Qwen3Embedder` 增加 `vkLowMemRejected atomic.Bool`、`vkRecovering atomic.Bool`、`lastVKRetryUnix atomic.Int64`（冷却 `5~10m`）；`initVulkan()` 因低内存被拒时立即打印告警日志（含 `need`/`avail`）。
   - 当系统可用内存恢复至 `need + 256 MB`（滞回缓冲防抖动）且冷却期已过时，经 `vkRecovering.CompareAndSwap(false, true)` 单飞保护在后台执行恢复：
     - 先通过 `q.inflight` 登记在途引用（防 `Close()` 提前释放 `mmap`/`q8pArena`）并加锁 `q.accelMu`（防与 `ApplyAccel` 并发创建双份设备），二次检查 `!q.isClosed() && q.accelOn.Load() && q.vkGPU.Load() == nil` 后仅调用 `q.initVulkan()`；
     - 返回后对照 `accel.go:326-334` 再次检查 `q.isClosed() || !q.accelOn.Load()`，若恢复期间被关闭或关闭加速，立即 `q.vkGPU.Swap(nil)` 并 `g.shutdown()` 杜绝泄漏。
2. **CPU-SIMD 回退态降载 + 内存尖峰定位**：
   - 检测到 embedder 处于 CPU-SIMD 回退态时，降低后台 `memoryPipeline`/`online_extractor` 批量向量化并发。
   - 核查运行期是否存在非必要的 `Qwen3Embedder` 重复创建，并结合 `MACLAW_HEAP_PROFILE=1` 定位 `1704 MB` 内存尖峰来源。

---

### M-6（P2）：修复 `prompt_prefix` 全空串 SHA256 日志与 GUI 前缀可观测性

#### 根因分析（源码核实）
- `corelib/agent/prompt_prefix.go:474/490/505/532` 全部分支均已调用 `fillPrefixHashes`。
- 真实原因：`guiapp/im_system_prompt.go:242-249` 的 `appendPinnedAgentsMD` 每轮仅传 `ProvideSystem: true` 与 `System: ReadAgentsMD("")`（无 `AGENTS.md` 时为空串），且 `logPromptSegment`（`prompt_prefix.go:668`）未输出 `conversation_id`/`bot_id`，并把未提供分段也哈希为 `sha256:e3b0c442...`。

#### 改进方案
1. **修正 `logPromptSegment` 输出语义（不改动 `PromptPrefixDecision` 结构体字段契约）**：
   - 保持 `fillPrefixHashes` 对 `PromptPrefixDecision` 各 `*Hash` 字段的计算逻辑完全不变（确保 `prompt_prefix_test.go:28/61` 断言零破坏）。
   - 将 `logPromptSegment` 签名扩展为 `logPromptSegment(req PromptPrefixRequest, pin *promptPrefixPin, d PromptPrefixDecision)`（覆盖 `prompt_prefix.go:477/497/506/533` 全部 4 处调用点），输出 `conversation_id`、`bot_id`，对 `Provide*` 为 false 且未固定的分段输出 `-` 而非空串 SHA256，已固定为空输出 `empty`；对全空且无变化的 `agents:` 探测调用跳过重复日志刷屏。
2. **后续演进**：对照 `corelib/agentservice/core_agent_executor.go:2167-2179`，评估将 GUI 主对话的完整 4 分段接入 `PrepareConversationPrefix`。

---

### M-7（P2）：补充 SQLite WAL 周期 checkpoint 与有效空间回收策略

#### 现象与源码核实
- `corelib/memory` 中 `wal_checkpoint` 与 `wal_autocheckpoint` 均为 **0 命中**；`Store.Stop()`（`store.go:3806-3814`）已安全排空 `syncLoop` 和 `rebuildDone` 后再调用 `s.archive.Stop()` 与 `s.backend.Close()`，适合作为退出 checkpoint 钩子。
- **关键 SQLite 陷阱**：存量库默认 `auto_vacuum = 0 (NONE)`，直接执行 `PRAGMA incremental_vacuum` 是**静默无操作（no-op）**，必须先执行一次 `PRAGMA auto_vacuum = INCREMENTAL; VACUUM;` 才会真正生效。

#### 改进方案
1. **DSN 显式配置 + 可选扩展接口（不污染 `StorageBackend` 主接口）**：
   - `NewSQLiteBackend`（`backend_sqlite.go:46`）与 `ArchiveStore.openDB`（`archive.go:471`）的 DSN 显式加入 `_pragma=wal_autocheckpoint(1000)`。
   - 遵循 `corelib/memory/backend.go:52-63` 的可选扩展接口模式（如 `BatchStorageBackend`），定义包内可选接口 `sqliteMaintenanceBackend`（提供 `Checkpoint(truncate bool)` 与 `MaintainSpace(ctx)`）及 `sqliteDBProvider`（提供 `DB() *sql.DB`），零破坏所有测试 mock backend。
2. **双触发点挂钩**：
   - `Pipeline.RunOnce` 维护收尾（Step 7）对 `memory.db` 与 `archive.db` 执行一次非阻塞 checkpoint。
   - `sqliteBackend.Close()` 与 `ArchiveStore.Stop()` 关闭 `db` 前执行 `PRAGMA wal_checkpoint(TRUNCATE)`，确保优雅退出后 WAL 归零。
3. **有效的低频空间回收**：
   - 空闲维护时检查 `PRAGMA freelist_count` / `PRAGMA page_count` 与 `PRAGMA auto_vacuum`：
     - 若 `freelist` 占比 > 20% 且距上次回收 ≥ 24h：若 `auto_vacuum == 0` 且库体积 < 200 MB，执行一次 `PRAGMA auto_vacuum = INCREMENTAL; VACUUM;` 切换模式并回收空闲页；此后均只需轻量 `PRAGMA incremental_vacuum(200)`。

---

### M-8（P2）：修正 `conversation_memory` 日志路径与存储后端表述

#### 源码核实
- 实际代码位于 **`corelib/agent/conversation_memory.go:4179`**（非 `guiapp/conversation_memory.go`），同源启动日志位于 **`guiapp/app.go:2669, 2679`**。

#### 改进方案
- `corelib/agent/conversation_memory.go:4179` 在 `storage=sqlite` 时输出真实库路径与逻辑会话键：`db=%q session_key=%q storage=sqlite`。
- `guiapp/app.go:2669, 2679` 输出 `db_path="...ai_assistant_conversation.db"`（仅当旧 `.json` 存在待迁移时附加 `legacy_json=...`）。

---

## 4. 实施路线图与验收标准

### 第一阶段（P0，立即修复）
1. **M-1**：修复 `classifyAndApply` 吞掉 `ctx` 错误；按 `archiverLLMCaller` 的 `60s` 预算重构分层超时（批次上限 `180s`、单阶段 `60s`）；区分前台抢占与真实失败；补齐中止日志与独立死信表（`maxAttempts=5`）。
2. **M-2**：`triggerMemoryPipelineSoon` 与 `Pipeline.TriggerSoon` 接入 `maxWait`（兼容测试 `memoryPipelineDebounce` 缩放）+ `earliest-wins`；`refreshMemoryEvolutionLLM` 引入不含 token 的有效配置指纹；恢复 `45s` 短延迟语义并同步保护 `rescheduleMemoryPipelineRun` 的 `30s` 重试。

**验收标准**：
- 模拟长时间运行（≥ 1 小时且伴随周期性 OAuth token 刷新），`memoryPipeline` 按 `maxWait` 正常触发，不再出现“42 次调度仅跑 1 次”；现有 `app_project_search_test.go` 全绿。
- 模拟 `online_extractor` 慢响应或部分超时，不再出现 `completed: ...` 后紧跟 `retained failed request` 的矛盾日志，也不再将超时 fact 静默吞为 `OpNoop`；死信后同一 `ownerID` 新消息可正常抽取。

### 第二阶段（P1，稳定性与合规）
3. **M-3**：上线 `ensureMemoriesFTSIntegrity` 启动自检与 `sqliteFTSText` 事务重建，保持写入热路径 O(log N)，清理现网 4 条重复记录。
4. **M-4a**：生产 SQLite 复用 `memory.db` 单连接（非 SQLite 单测用独立 `.db`）完成 `online-extraction-queue.json`、`task_prefs.json`（含 `pinned/hidden/archived` 全字段）迁移；在 `archive.db` 迁入 `archive_transitions` 并 `DROP COLUMN entry_json`。
5. **M-5**：增加 `qwen3-embed` 低内存拒绝日志与单飞滞回可恢复探针，并排查 1704 MB 内存尖峰。
6. **M-4b**：推进 `memories.extra`（全部 12 字段）及 `tags`/`entities` 的 `relational_v2` 拆表迁移。

**验收标准**：
- `memories_fts` 总行数、`DISTINCT id`、`memories_fts_rowid` 行数与活跃非 `dormant` 非 `superseded` 记忆数四者严格相等；`fts_rowid_perf_test.go` 与中文 FTS 召回测试全绿。
- `~/.maclaw/memory/` 下不再产生或更新任何业务 `.json` / `.jsonl` 文件，`TestExtractionQueueRetriesAfterRestart` 全绿，且无多连接争锁导致的 `SQLITE_BUSY`。

### 第三阶段（P2，可观测性与运维整洁）
7. **M-6**：修正 `logPromptSegment` 对未提供分段的输出并补齐 `conversation_id`/`bot_id`，消除 `appendPinnedAgentsMD` 空 hash 噪音日志。
8. **M-7**：配置 `wal_autocheckpoint(1000)`，挂钩 `Pipeline.RunOnce` 收尾与 `Close()`/`Stop()` 的 `wal_checkpoint(TRUNCATE)`，并按 `auto_vacuum` 状态执行有效空间回收。
9. **M-8**：修正 `corelib/agent/conversation_memory.go:4179` 与 `guiapp/app.go:2669,2679` 的日志路径字段。

**验收标准**：
- `prompt_segment` 日志带会话标识且不再刷屏空串 SHA256。
- `memory.db-wal` / `archive.db-wal` 在空闲维护或优雅退出后回落归零，不再长期大于主库体积。
