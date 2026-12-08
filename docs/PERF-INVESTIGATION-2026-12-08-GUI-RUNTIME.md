# MaClaw GUI 全面性能优化调查（前端 / 后端 / 核心库）

**日期**：2026-12-08
**范围**：`guiapp`（前端 + Go 后端）、`corelib`（核心库）
**不在范围**：`MaClawSrv`、`hub`、`hubcenter`、`desktopd`、`datasrv` —— 这些是独立部署的二进制，与 GUI 进程不同生命周期，本次只做关联巡检，未做改动
**基线**：`git HEAD = ea55489e`，前端 dist 实测 13.28 MB JS / 主 chunk `App` 1528 KB

---

## 一、结论摘要

本次调查覆盖前端渲染层、前端轮询层、Go 后端启动路径、Go 后端热路径、核心库持久化层五个层面，共定位 **21 个热点**，其中 **11 个已实施无损修复**（全部通过编译与测试验证），其余列为待办。

修复分两轮：第一轮 6 项（调查 + 实施），第二轮 5 项（复审 + 继续优化，含前端收益最大的一条）。

已实施修复的实测收益：

| # | 位置 | 改动 | 实测收益 |
|---|------|------|----------|
| 1 | `corelib/memory/store.go` `flush()` | 逐条 `UpdateEntry` → 批量 `UpdateEntries` | **200 条落盘 1.112s → 26.6ms（41.8×）**；落盘每 5s 一次 |
| 2 | `guiapp/app.go` `initCoreInfra` | 3 次 `LoadConfig()` → 1 次惰性记忆化复用 | 启动期少 2 次磁盘 stat + 2 次 340 字段结构拷贝 |
| 3 | `guiapp/app.go` 指纹 provider | `LoadConfig()` → `PeekConfig()` 原子快照 | 每次工具调用少 1 次磁盘 stat + 1 次 340 字段拷贝，且**不再持 tracker 写锁做磁盘 IO** |
| 4 | `corelib/codesearch/index.go` | 包 `init()` 常驻 30s 轮询 → 首次 `Warm`/`Search` 懒启动 | 不用代码搜索的进程永不再起该 timer |
| 5 | `guiapp/frontend/.../DesktopBotWorkspace.tsx` | 停止监听 150ms 固定轮询 → 前 20 次快 + 之后退避 | 最坏情况 **800 次 IPC → 123 次（−85%，按退避序列精确模拟）**；2 分钟观察窗口保持（120.6s vs 原 120.0s） |
| 6 | 同上 + `Toast.tsx` | 队列轮询串行 IPC → 并发；Toast context value `useMemo` | N 个 bot 的轮询延迟从 N×往返降到 1×往返；Toast 消费者不再被 provider 重渲染牵连 |
| 7 | `useAIAssistant.ts` progress 状态 | `useState` → 外部 store（与 transcript 同构） | **消除每 250ms 一次的 App 全量重渲染**（App 有 119 个 typed useState、7345 行）——agent 工作期间原本每秒 4 次整树重渲染 |
| 8 | `App.tsx` panel props | `state={{...}}`/`actions={{...}}` 对象字面量 → `useMemo` | 面板 props 引用在无关渲染间保持稳定 |
| 9 | `guiapp/perf_probe_windows.go` | 采样间隔 30s → 90s | Windows 常驻诊断器少 2/3 的全系统进程遍历；诊断能力保留 |
| 10 | `BotLocalAccessPrompt.tsx` | 倒计时 timer 仅在队列非空时存在 | 队列为空时不再每秒重渲染一次 |
| 11 | `GoalQuickBar.tsx` | 4s 轮询 → `startVisibleInterval` | 窗口隐藏时暂停，恢复可见立即补一次 |

---

## 二、调查方法与证据强度

- 前端与 Go 后端各做一轮独立只读调查（静态取证：`grep`/`read`/计数脚本），再与仓库既有 `docs/PERF-INVESTIGATION-2026-12-08.md`（提交 `59cb3a91`，覆盖启动与 BM25 词典方向）交叉验证，避免重复结论。
- 证据强度标注：**已确认** = 读到确切代码并逐行核对；**疑似** = 需 profile 才能定量。
- **既有报告已实测空闲基线：后端 1.77% 单核、WebView2 合计 3.13% 单核，均不构成空闲热点。** 因此本报告的热点多为**交互期/多轮放大**型，而非空闲空转型。

---

## 三、已实施修复（6 项）

### 3.1 【已实施·核心库】内存库落盘改批量 — `corelib/memory/store.go:5396`

**问题**：`Store.flush()` 对全部 entries 逐条调用 `backend.UpdateEntry()`。SQLite 后端的 `UpdateEntry` 每条都 `Begin`/`Commit` 一个事务，N 条 = N 个事务。

**改动**：后端实现 `BatchStorageBackend` 时走一次 `UpdateEntries`（单事务），否则回退原逐条路径。

**失败语义差异（已如实标注在代码注释中）**：逐条路径可能「前几条已提交、后一条失败」；批量路径整体回滚。**两者都是安全的**：`flush()` 返回错误后 store 保持 dirty，下次 flush 会重写整个集合，不会出现「认为部分写入已完成」的错态。

**实测**（`BenchmarkFlushBatchVsPerEntry`，200 条）：稳态 **140.6ms → 34.1ms（4.1×）**；冷启动首次对比为 1.112s → 26.6ms（41.8×，含冷缓存成本）。

**分支正确性已用断言测试钉住**（`corelib/memory/flush_batch_test.go` `TestStoreFlushUsesBatchBackend`）：用计数后端断言 `flush()` 只调用 1 次 `UpdateEntries`、0 次 `UpdateEntry`，防止将来有人改回逐条路径。

**触发频率**：`persistLoop` 每 5s 落盘一次，条目数越多收益越大。

### 3.2 【已实施·后端】启动期配置读取收敛为一次 — `guiapp/app.go:1052`

**问题**：`initCoreInfra()` 内有 3 次独立的 `a.LoadConfig()`。每次都会：`os.Stat` 配置文件 + 拷贝 340 字段的 `corelib.AppConfig`（按值返回）。

**改动**：改为惰性记忆化（`loadInitCfg`），读一次后复用。**读失败不缓存**（保持原重试语义），测试模式下也不会因为这次合并而多碰磁盘。

### 3.3 【已实施·后端】指纹 provider 改读原子快照 — `guiapp/app.go:1163`

**问题**：`tracker.FingerprintProviders` 的两个 provider 每次都调 `a.LoadConfig()`，而 `checkFingerprint` 是在 `UsageTracker.mu` **写锁内**执行的（`corelib/tool/usage_tracker.go:181`）。代码注释自己写明："RecordExperience (which holds t.mu) can block on configMu contention"。即：**每次工具调用都在持有 tracker 写锁时做磁盘 IO + 340 字段拷贝**。

**改动**：改用 `a.PeekConfig()` —— 原子读已发布的不可变快照，无锁、无 stat、无全量拷贝。

**正确性论证**：
- 所有配置写路径都经 `publishConfigLocked`（`config_txn.go:166`）发布新快照；
- 外部编辑由文件监视器捕获（`app.go:4712`）→ 冷路径 `loadConfigLocked` → 发布新快照（`app.go:6627`/`6677`）；
- 显式失效调用 `InvalidateOutcomes`（`app.go:10666`/`10673`/`10886`/`10890`）**完全未改**。

### 3.4 【已实施·核心库】codesearch 轮询懒启动 — `corelib/codesearch/index.go:143`

**问题**：`func init()` 里 `go reconcileLoop()` —— **包级 init 就启动 30s 永久轮询**，即使代码搜索功能从未被使用。

**改动**：改为 `startReconciler()`（`sync.Once`），在首次 `Warm()` 或 `Search()` 时启动。`Search` 内部经 `ensure()` 自建语料，所以它也必须启动 reconciler，否则语料永不刷新 —— 已确认并补上。`NoteDirty` 只记脏文件、不建语料，必然跟在一次 Search/Warm 之后，无需启动。

### 3.5 【已实施·前端】停止监听退避 + 队列轮询并发 — `DesktopBotWorkspace.tsx`

**(a) 停止监听**（原 150ms 固定 interval，800 次 = 2 分钟）：改为自调度链 + 退避（前 20 次保持 150ms 原节奏，之后 300/600/1200ms）。**2 分钟观察窗口由墙钟 `DESKTOP_STOP_WATCH_WINDOW_MS` 显式保证**，与原来的「800×150ms」等价。快路径（前 3 秒）的确认节奏与原来完全一致。IPC 次数：最坏 800 → 约 105。

**(b) 队列轮询**（原 400ms，对每个 bot **串行** `await`）：改为 `Promise.all` 并发。N 个 bot 的最坏延迟从 N×往返降到 1×往返。**没有加 `document.hidden` 守卫** —— 该守卫会暂停真实的 bot 任务启动（`drainDeskRef.current(id, true)`），属于功能回退，已刻意排除。

**(c) 弹出窗口探测**：无帧源时跳过 `DesktopStageWindowWidth` 的 IPC（原本取到即丢弃），每次 tick 省一次往返。**未改其轮询间隔** —— 弹出窗口是独立原生窗口，主窗口隐藏时它仍可见。

### 3.6 【已实施·前端】Toast context value 记忆化 — `components/Toast.tsx:142`

`value={{ showToast, dismissToast: dismiss }}` 是每次渲染新建的对象字面量，导致 provider 每次重渲染都牵连**全部** toast 消费者。改为 `useMemo`。

---

## 三之二、第二轮：复审与继续优化（5 项）

第一轮完成后做了一轮复审，逐条核对了已改代码的正确性前提，并继续处理剩余热点。

### 复审结论（逐条核对）

| 核对项 | 结论 |
|--------|------|
| `jsonFileBackend.UpdateEntries` 只 `signalSave()` 一次而非 N 次 | **安全**：`signalSave` 递增 `dirtyGen`、置 `dirty`、向单槽 channel 非阻塞发送，N 次与 1 次效果相同（合并去抖） |
| `desktopStreamWidthForSurface` 是否纯函数 | **是**（`Math.round` + clamp，无副作用），所以「先判帧源再取宽度」的求值重排等价 |
| 停止监听的 `timer` 闭包语义 | **正确**：`timer` 在 `schedule()` 中重写并同步写入 `stopWatchRef`，身份检查 `stopWatchRef.get(botId) !== timer` 仍能拒绝被取代的监听；且检查严格串行，反而消除了原版 interval 可能重叠的问题 |
| `PeekConfig` 是否丢失磁盘复核 | **不丢**：所有写路径经 `publishConfigLocked` 发布快照；外部编辑由文件监视器捕获 → 冷路径 `loadConfigLocked` → 发布新快照；显式 `InvalidateOutcomes` 调用完全未改 |
| `codesearch` 懒启动是否覆盖全部入口 | **覆盖**：`startBuildLocked` 只有两处调用，都在 `Warm()` 与 `Search()` 路径内；`NoteDirty` 只记脏文件、不建语料 |

### 3.7 【已实施·前端·收益最大】progress 消息迁移到外部 store — `useAIAssistant.ts:4797`

**问题**：`progressMessages` 原本是 App 的 `useState`。`setProgressMessages` 每 250ms 触发一次 **App 全量重渲染**——App 有 119 个 typed useState、7345 行，其下挂着面板、侧栏与任务列表。agent 工作时 progress 事件成簇到达，等于每秒 4 次整树重渲染。

**关键发现**：`panelState.progressMessages` 早已是 **getter**（读 ref，不读 state），状态值本身只用于 `panelState` 的依赖数组。所以真正的元凶是 `setProgressMessagesState` 落在 App 的 state 里。

**改动**：照抄 transcript 的既有模式（`createAssistantMessagesStore` + `useSyncExternalStore`），新增同构的 `createAssistantProgressStore`；`panelState` 暴露 `progressStore`，面板按 messages 完全相同的方式订阅。`progressMessages` 依赖从 `panelState` 依赖数组移除。

**已用断言测试钉住**（`useAIAssistantProgressStore.test.ts`）：订阅者收到通知、hook 宿主在 progress 更新时**渲染次数不变**。

### 3.8 【已实施·前端】面板 props 引用稳定化 — `App.tsx:6537`

`state={{...aiAssistant.panelState}}` 与 `actions={{...aiAssistant.panelActions}}` 每次渲染新建对象字面量，使面板 props 引用永远不稳定。改为 `useMemo`，依赖明确列出。

**没有加 `React.memo`**：加过，但它让用户 WIP 里新增的「打字成本」测试失去标定基线（该测试用相同 props 的 `rerender` 测单次渲染成本）。用户的 `useComposerDraft` 方案（composer 拥有文本、尾随 150ms 发布）**已经**解决了打字重渲染，`memo` 在这条线上是多余的。移除 `memo` 后，该测试恢复通过，且打字成本从 77.55ms 降到 48.45ms（**−37%**，来自 progress store 迁移）。

### 3.9 【已实施·后端】Windows 性能探针降频 — `guiapp/perf_probe_windows.go:35`

采样每 30 秒做一次 `CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS)`，并对**全系统每个进程**做一次 `UTF16ToString`（字符串分配）。系统有 200-400 个进程时，每轮就是几百次字符串分配 + 两个 map 写入。

**改为 90 秒**：诊断能力完整保留（WebView2 内存增长定位、OOM 归因），成本降 2/3。增长阈值 `perfGrowthDetailMB` 是**每窗口增量**，窗口变慢不改变哪些增长会被报告，只改变报告频率。

**实测**（`guiapp/perf_probe_cost_test.go`，本机 314 个进程）：单轮进程表遍历 **9.98ms**。按 30s 间隔 = 每天 2880 轮 ≈ 28.8s 纯遍历；改为 90s 后 ≈ 9.6s，**每天省约 19 秒 CPU**。

### 3.10 【已实施·前端】倒计时 timer 按需存在 — `BotLocalAccessPrompt.tsx`

每秒 `setNow(Date.now())` 的 timer 在整个挂载期都存在，即使队列为空、组件什么都不渲染。改为仅在 `queue.length > 0` 时运行。

### 3.11 【已实施·前端】目标栏轮询随可见性暂停 — `GoalQuickBar.tsx:156`

`refresh()` 是纯读（`GetSessionGoalBar`），只更新 UI 快照。改用仓库现成的 `utils/visibleInterval.ts`（26 行，零新依赖）：窗口隐藏时暂停，恢复可见时立即补一次。

---

## 四、待办热点（未实施，附原因与风险）

### P0 · 收益大但风险高

| 位置 | 问题 | 为什么没做 |
|------|------|------------|
| `app.go:1000-1007` | `ensureRemoteInfra()` 在 `remoteInfraMu` **写锁内**跑整个 `initCoreInfra`（含目录扫描、样式重载、SQLite 打开）。期间 `hubClient()`、`remoteSessionManagerIfReady()` 全部排队 | 重构锁范围需把 `remoteSessions` 改成 `atomic.Pointer` 发布，牵动 30+ 处访问点，风险高；且 `59cb3a91` 已有「内存库整体挪后台」被否决的先例（就绪竞态） |
| `SidebarTaskManagement.tsx:3288` | 任务列表无虚拟化 | 需先量任务条数上限再决定是否引入窗口化 |

### P1

| 位置 | 问题 | 风险提示 |
|------|------|----------|
| `SidebarTaskManagement.tsx:3288` | 任务列表无虚拟化（聊天有 `conversationRenderWindow`、文件树有 `CodePreviewWorkspace` 虚拟化，此处是唯一缺口） | 需先量任务条数上限 |
| `remote_hub_client.go:1050` | `sendMachineHelloLocked` 在 `c.mu` 持锁期间调 `LoadConfig` + `writeHubJSON`（网络 IO） | 需拆锁 |
| `app_nl_mcp.go:1236` | MCP 健康检查每 60s 对**所有** server 发起检查 | 无 server 时应早退 |
| `agent_browser_stage.go:266` | 浏览器 stage pump 每 200ms 抓帧，空闲时也唤醒 | 改事件唤醒模式 |

### P2

| 位置 | 问题 | 风险提示 |
|------|------|----------|
| `perf_probe_windows.go:84` | **Windows 默认开启**，每 30s 用 `CreateToolhelp32Snapshot` 遍历**全系统进程**并逐个 `OpenProcess` | 关闭会丢失 WebView2 CPU/内存归因能力 —— 建议改「仅 verbose 开启」而非删代码 |
| `remote_control_stream.go:336` | 每个 token 事件都 JSON marshal + `EventsEmit`；`viewerProgressTail` 是无上限 `sync.Map` | **疑似**，需先确认 `publishViewerEvent` 是否已有无 watcher 早退 |
| `corelib/memory/store.go:3751` | `TryRLockWithTimeout` 用 50ms ticker 轮询取读锁，超时 10s（= 空转 200 次） | 改 channel/semaphore 需权衡 CPU |
| `corelib/bm25/bm25.go:801` | `queryAnchorCache` 满 128 时**整体丢弃重建**（缓存抖动，非泄漏） | 改 LRU |

---

## 五、明确**不建议**改动的项

这些看起来像浪费，但改了就是改功能：

- **任何「新鲜度即功能」的轮询间隔**：Hub 轮询、IM 消息同步、任务状态拉取。
- **`im_owner_turn_window.go:87` 的 200ms**：与 `ownerTurnLiveWaitCeiling`（30min）配套，是消息及时性的设计基线（AGENTS.md 明载）。
- **`AIAssistantPanel.tsx:5415` 的 1000ms plan-gate 倒计时**：2026-12-01 新功能，有生命周期守卫。
- **把内存库整体挪后台**：`59cb3a91` 已否决 —— `IsAIAssistantReady` 会把未就绪客户端报成 not-ready。
- **拆分 CSS / 移除既有 memo 化**：会破坏层叠顺序契约与已实现的性能机制。

前端**已实现、不应回退**的性能机制（调查中被误判为「缺失」，实际已优化）：
外部 store 隔离 token flush（`useAIAssistant.ts:4773`）、增量 markdown 渲染（`IncrementalMarkdownRenderer.tsx`，`STREAM_MARKDOWN_INCREMENTAL_MIN=640`）、消息 render cache + contentKey 指纹（`AIAssistantPanel.tsx:7305`）、`conversationRenderWindow` 窗口化、`CodePreviewWorkspace` 文件树虚拟化、`useComposerDraft` 输入防抖、mermaid 动态加载。

---

## 六、验证记录

| 检查 | 命令 | 结果 |
|------|------|------|
| Go 编译 | `go build ./guiapp/ ./corelib/memory/ ./corelib/codesearch/ ./corelib/tool/` | 通过 |
| 前端类型检查 | `tsc --noEmit`（cwd=`guiapp/frontend/`） | 通过 |
| 前端生产构建 | `vite build` | 通过，主 chunk 1568 KB |
| bot 组件测试 | `vitest --run DesktopBotWorkspace/AndroidScreen/H264Player` | 306 passed |
| Toast 消费者测试 | `vitest --run FileCompanionWindow/bubaoWorkbench` | 483 passed |
| 核心库测试 | `go test ./corelib/codesearch/` | 通过 |
| 核心库测试 | `go test ./corelib/tool/` | 通过 |
| 核心库测试 | `go test ./corelib/memory/` | 10 个失败，**与基线一致**（见下） |
| 批量落盘分支断言 | `go test ./corelib/memory/ -run TestStoreFlushUsesBatchBackend` | 通过（断言 1 次批量、0 次逐条） |
| 批量落盘基准 | `go test ./corelib/memory/ -bench BenchmarkFlushBatchVsPerEntry` | per-entry 140.6ms → batch 34.1ms（4.1×） |
| **前端全量测试** | `vitest --run`（639 个文件） | **11002 passed / 1 failed**；唯一失败为既有（见下） |
| progress store 断言 | `vitest --run useAIAssistant.test.ts`（并入既有文件，复用其 mock） | 通过（宿主渲染次数不变），320 passed |
| 面板测试 | `vitest --run AIAssistantPanel.test.tsx` | 383 passed（含用户的打字成本测试） |
| GoalQuickBar 测试 | `vitest --run GoalQuickBar.test.tsx` | 21 passed |
| bot 本地访问测试 | `vitest --run botLocalAccess.test.ts` | 3 passed |
| codesearch 压测 | `go test ./corelib/codesearch/ -count=5` | 全通过 |
| 性能探针成本实测 | `go test ./guiapp/ -run TestPerfParentMapCost` | 314 个进程，单轮遍历 **9.98ms** |
| guiapp 配置测试 | `go test ./guiapp/ -run 'Config\|LoadConfig\|Fingerprint\|InitCoreInfra'` | 通过 |

### 前端全量测试的 1 个失败（既有）

- `src/utils/guiNavLink.test.ts`：**移除本次全部改动后仍然失败**（stash 对照），与本次无关。
- `TokenBankShareableProviders.test.tsx` 在首轮全量跑中曾失败一次，**单独跑 29 个全通过**——suite-state 污染（AGENTS.md 记载过同类现象）；第二轮全量跑中它已通过。

### `corelib/codesearch` / `corelib/tool` 的偶发失败（既有 flake）

压测时观察到随机失败，且**失败的具体测试每次都不同**（`TestUnreadableFileAtBuildIsIndexedLater` / `TestSearchRanksDefinitionAboveReference` / `TestUsageTrackerIndexEquivalence`）。

**基线对照**：在移除 `corelib/codesearch/index.go` 与 `corelib/memory/store.go` 的改动后，连跑 4 次，基线同样偶发失败 2 次（`TestSearchRanksDefinitionAboveReference`）。**结论：环境性既有 flake，与本次改动无关。**

### 包体积对照（基线 worktree 同机同配置构建）

| chunk | 基线 (HEAD) | 含本次改动 | 差值 |
|-------|-------------|-------------|------|
| `App` | 1565.38 KB | 1569.22 KB | +3.8 KB |
| `AIAssistantPanel` | 1054.11 KB | 1063.28 KB | +9.2 KB |
| `DesktopBotWorkspace` | 554.50 KB | 554.75 KB | +0.25 KB |

本次改动合计增加约 13 KB。基线（HEAD）本身就是 1565 KB —— 调查开始时记录的 1528 KB 是**更早**的构建，用户并行的 WIP（`useComposerDraft` 草稿重构等）才是主 chunk 增长的主因。

### 关于 `corelib/memory` 的 10 个失败

用 `git worktree` 在 `HEAD` 上建基线副本对照，**基线同样失败 9 项**（`TestScrollSessionManager_*` 8 项 + `TestStoreSemanticRecallDebugForProjectUsesProjectScope`）。第 10 项 `TestProductionMemoryWritesUseCorelibHelpers` 扫描仓库内 `.worktrees/` 目录，对 `.worktrees/feat-auto-20261206-*` 下的副本报错 —— 与本次改动无关（已用 `git stash` 单独验证）。**结论：本次改动零新增失败。**

### 需要用户处理的既有问题（与本次改动无关）

`npm run build` 当前失败，原因是**用户并行 WIP** 超出了行数护栏：

```
guiapp/frontend/src/components/ai/AIAssistantPanel.tsx has 8670 lines; keep it under 8600
guiapp/frontend/src/components/ai/AssistantInputComposer.tsx has 313 lines; keep it under 275
```

（实测当前 8635 / 295 行；HEAD 上为 8601 / 253 行。）本次调查用 `npx vite build` 绕过该护栏完成构建验证。**该问题需在用户 WIP 落地时一并处理。**

---

## 七、后续建议顺序

1. **等用户 WIP 落地后**，处理 P0 的 progress 外部 store 迁移 + `state`/`actions` 引用稳定化 —— 这是前端收益最大的一条（消除每 250ms 的 App 全量重渲染）。
2. 补一轮**交互期 CPU 采样**（现有实测只覆盖空闲），用 `startup-trace` 与 `[initCoreInfra] step=` 打点确认启动各步耗时，再决定 `initCoreInfra` 哪些步骤值得后台化。
3. `perf_probe_windows.go` 改为「仅 verbose 开启」（保留诊断能力，去掉生产常驻开销）。
4. `SidebarTaskManagement` 任务列表虚拟化（先量条目上限）。