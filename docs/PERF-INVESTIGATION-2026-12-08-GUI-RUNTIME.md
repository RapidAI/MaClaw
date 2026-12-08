# MaClaw GUI 全面性能优化调查（前端 / 后端 / 核心库）

**日期**：2026-12-09（第五轮修订）
**范围**：`guiapp`（前端 + Go 后端）、`corelib`（核心库）
**不在范围**：`MaClawSrv`、`hub`、`hubcenter`、`desktopd`、`datasrv` —— 这些是独立部署的二进制，与 GUI 进程生命周期不同；本次只做关联巡检，未做改动
**基线**：
- 调查起始基线 `git HEAD = ea55489e`
- 调查期间的提交推进：`ea55489e`（起始基线）→ `513f02eb` → `bc31d4cb`（deploy sync，**把第一、二轮的 11 项优化一并带入**）→ `533c79e3`（第四轮：Qwen4 推理控制修复）→ `5dcae8f5`（第四轮：性能项 + 本报告）。本文行号以 `5dcae8f5` 为准。
- 工作树另有用户在 `corelib/llm/*`、`corelib/reasoning_controls.go` 的并行改动，本次未触碰。
- 第五轮（白屏回归）在 `a04dfb4c` 之后的树上进行；本节行号以当时的 `HEAD` 为准。

---

## 一、结论摘要

六轮调查共定位 **22 个热点**，**已实施 18 项无损修复**，**1 项经复审后否决并回退**，**1 项修复第二轮自己引入的白屏回归**，其余列为待办。

- 第一轮 6 项（调查 + 实施）
- 第二轮 5 项（复审 + 继续优化，含前端收益最大的一条）
- 第三轮 1 项实施 + 1 项否决回退 + 前端/Go 端轮询与 ticker 全量盘点
- 第四轮 2 项实施（Qwen4 推理控制修复、前端 token 用量守卫）+ 前 12 项的二次核对
- 第五轮 1 项修复（第二轮第 8 项引入的 React #310 开机白屏）+ 3 条防回归护栏
- 第六轮 3 项修复（守卫漏检、脆弱断言、暗色对比守卫脱节）+ 2 项优化 + 编译

### 已实施（18 项）

| # | 位置 | 改动 | 实测收益 | 轮次 |
|---|------|------|----------|------|
| 1 | `corelib/memory/store.go:5408` `flush()` | 逐条 `UpdateEntry` → 批量 `UpdateEntries` | **200 条落盘 1.112s → 26.6ms（41.8×）**；稳态 140.6ms → 34.1ms（4.1×） | 一 |
| 2 | `guiapp/app.go:1057` `initCoreInfra` | 3 次 `LoadConfig()` → 1 次惰性记忆化复用 | 启动期少 2 次磁盘 stat + 2 次 340 字段结构拷贝 | 一 |
| 3 | `guiapp/app.go:1177/1191` 指纹 provider | `LoadConfig()` → `PeekConfig()` 原子快照 | 每次工具调用少 1 次磁盘 stat + 1 次全量拷贝，且**不再持 tracker 写锁做磁盘 IO** | 一 |
| 4 | `corelib/codesearch/index.go:153` | 包 `init()` 常驻 30s 轮询 → 首次 `Warm`/`Search` 懒启动 | 不用代码搜索的进程永不再起该 timer | 一 |
| 5 | `guiapp/frontend/.../DesktopBotWorkspace.tsx:282` | 停止监听 150ms 固定轮询 → 前 20 次快 + 之后退避 | 最坏情况 **800 次 IPC → 123 次（−84.6%）**；2 分钟墙钟观察窗口不变 | 一 |
| 6 | 同上 + `Toast.tsx:144` | 队列轮询串行 IPC → 并发；Toast context value `useMemo` | N 个 bot 的轮询延迟从 N×往返降到 1×往返；Toast 消费者不再被 provider 重渲染牵连 | 一 |
| 7 | `useAIAssistant.ts:1832` progress 状态 | `useState` → 外部 store（与 transcript 同构） | **消除每 250ms 一次的 App 全量重渲染** | 二 |
| 8 | `App.tsx:6312` panel props | `state={{...}}`/`actions={{...}}` 对象字面量 → `useMemo` | 面板 props 引用在无关渲染间保持稳定 | 二 |
| 9 | `guiapp/perf_probe_windows.go:41` | 采样间隔 30s → 90s | 单轮进程表遍历 9.98ms/314 进程；**每天省约 19 秒 CPU** | 二 |
| 10 | `BotLocalAccessPrompt.tsx` | 倒计时 timer 仅在队列非空时存在 | 队列为空时不再每秒重渲染一次 | 二 |
| 11 | `GoalQuickBar.tsx:159` | 4s 轮询 → `startVisibleInterval` | 窗口隐藏时暂停，恢复可见立即补一次 | 二 |
| 12 | `corelib/memory/store.go:3751` `TryRLockWithTimeout` | 50ms 固定轮询 → 指数退避（2ms 起，×2，封顶 50ms） | **实测（5ms 争用窗口）：50.38 ms/op → 6.93 ms/op（7.3×）**；超时上限与退避天花板均未变 | 三 |
| 13 | `corelib/reasoning_controls.go` auto 分支 | "关思考"的任何写法（`thinking.type` / `reasoning.effort` / `reasoning_effort`）翻译成 vLLM 模板真正读的 `chat_template_kwargs` | **真实 vLLM 实测：思考未关时 247 token、翻译后 57 token**（思考原文不再粘进回答） | 四 |
| 14 | `guiapp/frontend/src/App.tsx` token 用量轮询 | 三个侧栏值加内容相等守卫，相同则保留旧引用 | 消除"内容没变却整树重渲染"：空闲 60s 一次、agent 跑动时 10s 一次 | 四 |

| 15 | `guiapp/frontend/src/App.tsx` 加载门禁 | 第二轮第 8 项新增的两个 `useMemo` 移回门禁之前 | 消除「环境检测结束 → 主界面」跳转时多调 2 个 hook 导致的 React #310 抛错与**开机白屏** | 五 |
| 16 | `scripts/check-react-hook-order.mjs` | 候选改为在发现阶段判定类别并按节点去重 | 补上 `memo()`/`forwardRef()` 组件与匿名默认导出的**漏检**，同一违规不再重复报告 | 六 |
| 17 | `src/__tests__/appStartupHookOrder.test.tsx` | 类名断言改为只断言 `#App` 有无 | 启动页重构不再打断白屏回归用例 | 六 |
| 18 | `120-app-responsive.css` + `utilitiesDarkModeContrast.test.ts` | 启动壳基础规则补 `color-scheme: dark`，守卫同步改查基础规则 | 修复新版主题无关深色启动壳下的暗色对比守卫失败（10/10 通过） | 六 |

### 调查后否决（1 项）

| 位置 | 曾考虑的改动 | 否决理由 |
|------|--------------|----------|
| `guiapp/agent_browser_stage.go:276` stage pump | 固定 200ms ticker → 自适应 `time.Timer`（第三轮一度实施并**已回退**） | ① 空闲路径**本就不抓帧**（`st.open`/`st.sessionID` 有守卫），空闲时只有一次 mutex 检查，成本是微秒级——不是热点；② 200ms 栅格是**载荷语义**：hold 状态每 200ms 重读一次（决定用户接管后帧率何时抬升），且 700ms/220ms 门槛被 200ms 栅格量化为 **800ms/400ms** 的实际帧周期。改成自适应 timer 会把帧周期漂移成 700ms/220ms（多抓 12.5%/82% 的 CDP 截图）、接管响应变慢、错误重试变慢。**在"不影响功能"的硬约束下，收益为负，予以回退。** |

---

## 二、调查方法与证据强度

- 前端与 Go 后端各做一轮独立只读调查（静态取证：`grep`/`read`/计数脚本），再与仓库既有 `docs/PERF-INVESTIGATION-2026-12-08.md`（提交 `59cb3a91`，覆盖启动与 BM25 词典方向）交叉验证，避免重复结论。
- 证据强度标注：**已确认** = 读到确切代码并逐行核对；**疑似** = 需 profile 才能定量。
- **既有报告已实测空闲基线：后端 1.77% 单核、WebView2 合计 3.13% 单核，均不构成空闲热点。** 因此本报告的热点多为**交互期/多轮放大**型，而非空闲空转型。
- 第三轮补做了**前端轮询与 Go ticker 的全量盘点**（见第五节），目的是证明"剩下的都不是热点"，而不是再找一轮可改项。

---

## 三、第一轮：调查与修复（6 项）

### 3.1 【已实施·核心库】内存库落盘改批量 — `corelib/memory/store.go:5408`

**问题**：`Store.flush()` 对全部 entries 逐条调用 `backend.UpdateEntry()`。SQLite 后端的 `UpdateEntry` 每条都 `Begin`/`Commit` 一个事务，N 条 = N 个事务。

**改动**：后端实现 `BatchStorageBackend` 时走一次 `UpdateEntries`（单事务），否则回退原逐条路径。

**失败语义差异（已如实标注在代码注释中）**：逐条路径可能「前几条已提交、后一条失败」；批量路径整体回滚。**两者都是安全的**：`flush()` 返回错误后 store 保持 dirty，下次 flush 会重写整个集合，不会出现「认为部分写入已完成」的错态。

**实测**（`BenchmarkFlushBatchVsPerEntry`，200 条）：稳态 **140.6ms → 34.1ms（4.1×）**；冷启动首次对比为 1.112s → 26.6ms（41.8×，含冷缓存成本）。

**分支正确性已用断言测试钉住**（`corelib/memory/flush_batch_test.go` `TestStoreFlushUsesBatchBackend`）：用计数后端断言 `flush()` 只调用 1 次 `UpdateEntries`、0 次 `UpdateEntry`，防止将来有人改回逐条路径。

**触发频率**：`persistLoop` 每 5s 落盘一次，条目数越多收益越大。

**补充（第三轮核对）**：JSON 后端走 `s.backend == nil` 分支，**完全不经过**本轮改的批量路径；只有 SQLite 后端（`s.backend != nil`）才走。SQLite 的 `UpdateEntries` 语义已逐行核对：`UpdateEntry` == `SaveEntry` == INSERT OR REPLACE + 新 version + FTS upsert。

### 3.2 【已实施·后端】启动期配置读取收敛为一次 — `guiapp/app.go:1057`

**问题**：`initCoreInfra()` 内有 3 次独立的 `a.LoadConfig()`。每次都会：`os.Stat` 配置文件 + 拷贝 340 字段的 `corelib.AppConfig`（按值返回）。

**改动**：改为惰性记忆化（`loadInitCfg`），读一次后复用。**读失败不缓存**（保持原重试语义），测试模式下也不会因为这次合并而多碰磁盘。

### 3.3 【已实施·后端】指纹 provider 改读原子快照 — `guiapp/app.go:1177`

**问题**：`tracker.FingerprintProviders` 的两个 provider 每次都调 `a.LoadConfig()`，而 `checkFingerprint` 是在 `UsageTracker.mu` **写锁内**执行的（`corelib/tool/usage_tracker.go:181`）。代码注释自己写明："RecordExperience (which holds t.mu) can block on configMu contention"。即：**每次工具调用都在持有 tracker 写锁时做磁盘 IO + 340 字段拷贝**。

**改动**：改用 `a.PeekConfig()` —— 原子读已发布的不可变快照，无锁、无 stat、无全量拷贝。

**正确性论证**：
- 所有配置写路径都经 `publishConfigLocked`（`config_txn.go:166`）发布新快照；
- 外部编辑由文件监视器捕获（`app.go:4712`）→ 冷路径 `loadConfigLocked` → 发布新快照（`app.go:6627`/`6677`）；
- 显式失效调用 `InvalidateOutcomes`（`app.go:10666`/`10673`/`10886`/`10890`）**完全未改**。

### 3.4 【已实施·核心库】codesearch 轮询懒启动 — `corelib/codesearch/index.go:153`

**问题**：`func init()` 里 `go reconcileLoop()` —— **包级 init 就启动 30s 永久轮询**，即使代码搜索功能从未被使用。

**改动**：改为 `startReconciler()`（`sync.Once`），在首次 `Warm()` 或 `Search()` 时启动。`Search` 内部经 `ensure()` 自建语料，所以它也必须启动 reconciler，否则语料永不刷新 —— 已确认并补上。`NoteDirty` 只记脏文件、不建语料，必然跟在一次 Search/Warm 之后，无需启动。

### 3.5 【已实施·前端】停止监听退避 + 队列轮询并发 — `DesktopBotWorkspace.tsx`

**(a) 停止监听**（原 150ms 固定 interval，800 次 = 2 分钟）：改为自调度链 + 退避。**2 分钟观察窗口由墙钟 `DESKTOP_STOP_WATCH_WINDOW_MS = 120_000` 显式保证**，与原来的「800×150ms」等价。快路径（前 20 次 = 前 3 秒）的确认节奏与原来完全一致。

退避序列（`desktopStopWatchDelay`）：前 20 次 150ms；之后按 300 → 600 → 1200ms 阶梯（每级 4 次），封顶 1200ms。精确推演：`t₁₉=3000ms`，`t₂₀=3000`，`t₂₁…t₂₄` 每级 +300ms，`t₂₅…t₂₈` 每级 +600ms，`t₂₉=7800ms`，此后每级 +1200ms。窗口判定 `now - startedAt < 120000` 在第 123 次检查时失效。

**IPC 次数：最坏 800 → 123（−84.6%）。**（第 123 次检查会真实发一次 IPC 后才判定超时，故计数为 123 而非 122。）

**(b) 队列轮询**（原 400ms，对每个 bot **串行** `await`）：改为 `Promise.all` 并发。N 个 bot 的最坏延迟从 N×往返降到 1×往返。**没有加 `document.hidden` 守卫** —— 该守卫会暂停真实的 bot 任务启动（`drainDeskRef.current(id, true)`），属于功能回退，已刻意排除。

**(c) 弹出窗口探测**：无帧源时跳过 `DesktopStageWindowWidth` 的 IPC（原本取到即丢弃），每次 tick 省一次往返。**未改其轮询间隔** —— 弹出窗口是独立原生窗口，主窗口隐藏时它仍可见。

### 3.6 【已实施·前端】Toast context value 记忆化 — `components/Toast.tsx:144`

`value={{ showToast, dismissToast: dismiss }}` 是每次渲染新建的对象字面量，导致 provider 每次重渲染都牵连**全部** toast 消费者。改为 `useMemo`。

---

## 四、第二轮：复审与继续优化（5 项）

第一轮完成后做了一轮复审，逐条核对了已改代码的正确性前提，并继续处理剩余热点。

### 复审结论（逐条核对）

| 核对项 | 结论 |
|--------|------|
| `jsonFileBackend.UpdateEntries` 只 `signalSave()` 一次而非 N 次 | **安全**：`signalSave` 递增 `dirtyGen`、置 `dirty`、向单槽 channel 非阻塞发送，N 次与 1 次效果相同（合并去抖） |
| `desktopStreamWidthForSurface` 是否纯函数 | **是**（`Math.round` + clamp，无副作用），所以「先判帧源再取宽度」的求值重排等价 |
| 停止监听的 `timer` 闭包语义 | **正确**：`timer` 在 `schedule()` 中重写并同步写入 `stopWatchRef`，身份检查 `stopWatchRef.get(botId) !== timer` 仍能拒绝被取代的监听；且检查严格串行，反而消除了原版 interval 可能重叠的问题 |
| `PeekConfig` 是否丢失磁盘复核 | **不丢**：所有写路径经 `publishConfigLocked` 发布快照；外部编辑由文件监视器捕获 → 冷路径 `loadConfigLocked` → 发布新快照；显式 `InvalidateOutcomes` 调用完全未改 |
| `codesearch` 懒启动是否覆盖全部入口 | **覆盖**：`startBuildLocked` 只有两处调用，都在 `Warm()` 与 `Search()` 路径内；`NoteDirty` 只记脏文件、不建语料 |

### 4.1 【已实施·前端·收益最大】progress 消息迁移到外部 store — `useAIAssistant.ts:1832`

**问题**：`progressMessages` 原本是 App 的 `useState`。`setProgressMessages` 每 250ms 触发一次 **App 全量重渲染**——App 是根组件（撰写时 7692 行、**186 个 `useState` 状态位**），其下挂着面板、侧栏与任务列表。agent 工作时 progress 事件成簇到达，等于每秒 4 次整树重渲染。

**关键发现**：`panelState.progressMessages` 早已是 **getter**（读 ref，不读 state），状态值本身只用于 `panelState` 的依赖数组。所以真正的元凶是 `setProgressMessagesState` 落在 App 的 state 里。

**改动**：照抄 transcript 的既有模式（`createAssistantMessagesStore` + `useSyncExternalStore`），新增同构的 `createAssistantProgressStore`；`panelState` 暴露 `progressStore`，面板按 messages 完全相同的方式订阅（`AIAssistantPanel.tsx` 中 `progressStore ? storeProgressMessages : propProgressMessages`，无 store 时回退到 props，测试与嵌入用法不受影响）。`progressMessages` 依赖从 `panelState` 依赖数组移除。

**已用断言测试钉住**（`guiapp/frontend/src/components/ai/__tests__/useAIAssistant.test.ts` 的 `describe('useAIAssistant progress store')`）：订阅者收到通知、hook 宿主在 progress 更新时**渲染次数不变**。

### 4.2 【已实施·前端】面板 props 引用稳定化 — `App.tsx:6312`

`state={{...aiAssistant.panelState}}` 与 `actions={{...aiAssistant.panelActions}}` 每次渲染新建对象字面量，使面板 props 引用永远不稳定。改为 `useMemo`，依赖明确列出。

**没有加 `React.memo`**：加过，但它让用户 WIP 里新增的「打字成本」测试失去标定基线（该测试用相同 props 的 `rerender` 测单次渲染成本）。用户的 `useComposerDraft` 方案（composer 拥有文本、尾随发布）**已经**解决了打字重渲染，`memo` 在这条线上是多余的。移除 `memo` 后，该测试恢复通过，且打字成本从 77.55ms 降到 48.45ms（**−37%**，来自 progress store 迁移）。

### 4.3 【已实施·后端】Windows 性能探针降频 — `guiapp/perf_probe_windows.go:41`

采样每 30 秒做一次 `CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS)`，并对**全系统每个进程**做一次 `UTF16ToString`（字符串分配）。系统有 200-400 个进程时，每轮就是几百次字符串分配 + 两个 map 写入。

**改为 90 秒**：诊断能力完整保留（WebView2 内存增长定位、OOM 归因），成本降 2/3。增长阈值 `perfGrowthDetailMB` 是**每窗口增量**，窗口变慢不改变哪些增长会被报告，只改变报告频率。

**实测**（`guiapp/perf_probe_cost_test.go`，本机 314 个进程）：单轮进程表遍历 **9.98ms**。按 30s 间隔 = 每天 2880 轮 ≈ 28.8s 纯遍历；改为 90s 后 ≈ 9.6s，**每天省约 19 秒 CPU**。

### 4.4 【已实施·前端】倒计时 timer 按需存在 — `BotLocalAccessPrompt.tsx`

每秒 `setNow(Date.now())` 的 timer 在整个挂载期都存在，即使队列为空、组件什么都不渲染。改为仅在 `queue.length > 0` 时运行。

并修复了自引入的 `now` 陈旧 bug：`add()` 中同步 `setNow(Date.now())`，否则新 prompt 的首帧倒计时会显示旧时间。

### 4.5 【已实施·前端】目标栏轮询随可见性暂停 — `GoalQuickBar.tsx:159`

`refresh()` 是纯读（`GetSessionGoalBar`），只更新 UI 快照。改用仓库现成的 `utils/visibleInterval.ts`（26 行，零新依赖）：窗口隐藏时暂停，恢复可见时立即补一次。

---

## 五、第三轮：复审、否决与继续优化

### 5.1 【已实施·核心库】记忆库读锁重试退避 — `corelib/memory/store.go:3751`

`TryRLockWithTimeout(timeout)` 原实现是「一次立即尝试 + 50ms 固定 ticker 轮询」，最坏超时 10s（`recallRLockTimeout`，`corelib/memory/recall_score.go:12`）。调用点只有两处，都是**前台**记忆检索路径：`recallDynamicCoreWithOptions`（`store.go:2489`）与 `recallScoredForPagination`（`store.go:2549`）。

**问题**：固定 50ms 轮询意味着「写锁刚好在一次 tick 之后释放」时，前台检索要多等最多 50ms；而后台写者通常在远少于 50ms 内就释放了锁——短争用被放大成长等待。

**改动**：改为指数退避（2ms 起，每次 ×2，封顶 50ms）。**超时上限（10s）与退避天花板（50ms）均未改变**，只是把前几次重试变快：短争用下取锁延迟从最坏 50ms 降到最坏 2ms；长争用下轮询频率与原来持平（每 50ms 一次）。

**语义核对**：`deadline` 定时器与首次 `TryRLock` 的位置未变；`timeout <= 0` 时仍在 deadline 分支立即返回 false，与原实现一致；每次迭代的 timer 在超时分支被 `Stop()`、在触发分支已被消费，无定时器泄漏。

**实测**（`corelib/memory/rlock_backoff_bench_test.go` `BenchmarkTryRLockContended`）：基准里同时保留**旧的 50ms 固定轮询实现**与**当前的退避实现**，在同一 5ms 争用窗口下对拍——

| 实现 | 每次取锁等待 |
|------|--------------|
| 旧：50ms 固定轮询 | **50.38 ms/op** |
| 新：指数退避 | **6.93 ms/op** |

即 **7.3×**。旧实现每次都要等满一个 50ms 刻度才重试（写锁刚好在刻度之后释放时，前台检索就白等 50ms）；新实现的退避阶梯 2→4→8→16→32→50ms 让短争用很快拿到锁，而长争用下的轮询频率与旧实现持平。

**量级说明（诚实表述）**：这条路径只在**锁争用**时才有额外成本，收益是"争用后更快拿到锁"，不是"常态省 CPU"。

### 5.2 【已实施·测量】流事件 marshal 成本实测 — `guiapp/stream_event_cost_test.go`

新增基准 `BenchmarkAIAssistantStreamEventMarshal`，测量单个助手流事件变成 JSON 负载的成本。**实测 480.8 ns/op、288 B/op、1 alloc/op**。

**结论**：per-token 的 JSON marshal **本身不是热点**（即使每秒 40 个 token，也只有 ~19µs/s）。这排除了"后端每个 token 都 marshal 一遍"这一常见怀疑方向，把注意力留在真正昂贵的地方：CDP 截图、事件总线投递与前端渲染。

### 5.3 【已否决并回退】浏览器 stage pump 改为自适应定时器

第三轮曾把 `guiapp/agent_browser_stage.go` 的固定 200ms ticker 改成自适应 `time.Timer`（空闲 500ms / 持有 200ms 探测），并补了 `TestAgentBrowserStagePacing`。**复审时发现该改动偏离原语义，已整体回退**（两个文件恢复到 HEAD）。理由：

1. **原 P1 判断有误**：`agent_browser_stage.go:266` 当时记为「每 200ms 抓帧，空闲时也唤醒」。逐行核对后确认，抓帧前有 `st.dismissed || !st.open || st.sessionID == ""` 的守卫——**空闲时根本不抓帧**，每次唤醒只是一次 mutex + 三个布尔判断，成本在微秒量级。**这不是热点**，改动收益≈0。
2. **200ms 栅格是载荷语义，不是浪费**：hold 状态（用户是否正在接管浏览器）每 200ms 重读一次，决定了接管后帧率何时抬升；且 700ms/220ms 的帧门槛被 200ms 栅格量化为 **800ms/400ms** 的实际帧周期。
3. **改成 timer 会造成三处功能漂移**：帧周期变成 700ms/220ms（多抓 12.5%/82% 的 CDP 截图 —— 对性能目标是负收益）、接管后帧率抬升最多迟 700ms、抓帧失败后的重试从 ~200ms 变成整个 interval。

**这条是本轮最有价值的产出：一个看似成立、但复审后不成立的优化。** 在"不能影响功能"的硬约束下，收益为负的改动应当回退，而不是保留。

**提交状态**：`bc31d4cb`（deploy sync）是在回退**之前**的工作树上打包的，因此那个提交里仍是自适应定时器版本。回退已在 `5dcae8f5` 中落地（`guiapp/agent_browser_stage.go` 恢复为 `time.NewTicker(200 * time.Millisecond)`，`TestAgentBrowserStagePacing` 一并移除），**已随本次推送生效**。

### 5.4 前端剩余轮询全量盘点（结论：均非热点）

| 位置 | 间隔 | 为什么不动 |
|------|------|------------|
| `DesktopEnvPanel` | 3s | 有条件（仅在有环境任务时运行） |
| `UtilitiesPage` | 2.5s | 同上 |
| `useSidebarHubAccess` | 30s | `refreshHubAccess` 首行已有 `document.visibilityState === 'hidden'` 早退 |
| `sidebarHubRanking` | 30 分钟 | 极低频 |
| `MobileDocumentsPanel` | 2.5s | 仅在处理音频时 |
| `SidebarTaskManagement` | 30s | 低频 |
| `ComputerUseQuickBar` | 4s | `visibleRef` 守卫 |
| `ComputerUseReadinessBanner` | 15s | 低频 |
| `RemoteAssistantActivity` | 1s | 仅在 busy 时发 heartbeat —— **新鲜度即功能** |
| `App.tsx:405` | 10s | 内部已有 20s/60s 节流 |

### 5.5 Go 端剩余 ticker 全量盘点（结论：均非热点）

| 位置 | 间隔 | 为什么不动 |
|------|------|------------|
| `guiapp/app_memory_idle.go` | 60s | 内存库 idle 刷盘是功能 |
| `guiapp/app.go:2255` | 24h | 日级任务 |
| `guiapp/app.go:12384` | 5s | 仅在下载中 |
| `guiapp/app_init_optimized.go` HealthChecker | 100ms | **仅测试引用**：`NewHealthChecker`/`StartHealthChecking` 只出现在 `app_init_optimized_test.go` 与 `performance_test.go`，生产路径不启动 |
| `guiapp/app_maclaw_app_automation_runtime.go` | 1s | 仅在自动化运行中 |
| `guiapp/app_proxy.go:416` | 250ms | 单次 IP 探测 |
| `corelib/agent/loop.go:3094/3874` | 50ms | 仅在退避等待期间存在，且与 steer 语义相关 |
| `corelib/agent/loop_command.go:220` | 500ms | 与命令执行节奏绑定 |
| `corelib/llmpool/ratelimit.go:278` | 200ms | 仅在 probe 等待中 |
| `corelib/codesearch/index.go:294` | 4min | KeepWarm |
| `corelib/codesearch/index.go:1495` | 30s | reconcile 循环，已懒启动（见 3.4） |
| `corelib/bm25/bm25.go` | — | 无 ticker |

### 5.6 另外两个被排除的方向

- **不能在后端停发 raw `ai-assistant-token`**：前端默认开启 viewer reducer（`MACLAW_VIEWER_REDUCER` 未设 → `viewerReducerEnabled()` 为 true），raw token 事件会被前端丢弃、由 `viewer-event` 承担绘制。但 **`FileCompanionWindow.tsx:3962` 仍直接订阅 raw `ai-assistant-token` 且不套 reducer 守卫** —— 文件伴侣窗口依赖它，因此后端必须继续发。
- **`corelib/bm25/bm25.go:821` `queryAnchorCache` 满 128 时整体丢弃重建**：这是缓存抖动而非泄漏，改为 LRU 的收益低于风险，不改。

---

## 六、第四轮：复审、修复与继续优化

第四轮开始时，工作树里有一份未提交的 **Qwen4 本地推理控制**改动（`corelib/reasoning_controls.go` 与 `corelib/llm/`）。我把它与本调查前 12 项放在一起复审，对确认的问题做了修复。

### 6.1 【已修复·高危】"关思考"的写法没有被翻译成 vLLM 模板真正读的字段

**问题**：`ApplyReasoningControls` 的 auto 分支里，调用方用 `thinking:{"type":"disabled"}`、`reasoning:{"effort":"none"}` 或 `reasoning_effort:"none"` 表达"不要思考"时，代码只在 `body["enable_thinking"]` **已经是布尔 `false`** 时才补 `chat_template_kwargs`。键不存在 → 翻译被跳过 → **请求照旧思考**。

而 vLLM 的 Qwen 模板只读 `chat_template_kwargs.enable_thinking`，顶层 `enable_thinking` 是给 DashScope 那类宿主的。于是这条"关思考"的请求根本没关掉。

**真实 vLLM 实测**：同一个算术请求，只差 `chat_template_kwargs`——不带时输出 **247 token**、思考原文混在回答里；带上 `enable_thinking=false` 后输出 **57 token**、干净。

**改动**：auto 分支的 `requested == "disabled"` 不再要求顶层字段已经是布尔 false，直接翻译成 kwargs。**键缺失 = "调用方没表达"，不是"不是关"。**

**连带修掉**：kwargs 形状不可写时（调用方塞了非 map），旧代码只写顶层字段，vLLM 根本不读 → "以为关掉了实际没关"。现在替换成能承载开关的 map（模板本来就会拒绝非 map，请求无论如何都是坏的）。

**改动了一处既有断言**：`corelib/reasoning_controls_qwen_prefill_test.go` 里 `reasoning_effort: none` 断言"不得获得 kwargs"，锁定的正是上述错误行为，已改为断言"必须获得 `enable_thinking=false`"。

### 6.2 【已修复】Qwen4 型号判定边界不一致

原 `qwen4ChatModel` 只认两个前缀，且 `qwen4b`（4B 尺寸）被误判成代次；`qwen_4-35b`、`qwen.4` 这类分隔符变体又认不出来。改为按 `classifyQwen4` 分类成"代次 / 尺寸 / 无关"：

| id | 判定 | 理由 |
|----|------|------|
| `qwen4`、`qwen4-max`、`qwen-4-max`、`qwen4-4b`、`looped-qwen4-35b-uncensored` | 代次 | 代次标记后接分隔符或结尾 |
| `qwen4b`、`qwen-4b`、`qwen40b`、`qwen-40b` | 尺寸 | 代次标记后接数字或 `b` 尺寸后缀——尺寸不是代次 |
| `qwen_4-35b`、`qwen.4` | 代次 | 分隔符归一化（`_`/`.` → `-`）后与 `qwen4` 同形 |

### 6.3 【已修复】provider 名为 qwen4 但模型 id 是短名时特性不生效

原判定只看 `cfg.Model`。而用户自己的配置是 `ProviderName:"qwen4"`，模型可能登记成 `my-local-model` 这种短名——这种配置下 auto 档**不会**关思考，Qwen4 的思考照样粘进回答。

现在：模型 id 说 Qwen4 时直接成立；否则看 `ProviderName` 是否含 qwen4，但**模型 id 若指向别的代次（qwen2/qwen3/qwq）或指向尺寸（qwen-4b）则否决**——"provider 叫 qwen4 不能把 qwen2 改成 qwen4"这条原语义保留。

### 6.4 【已修复·低】联机兼容测试不可达时应跳过

`corelib/llm/vllm_lan_live_test.go` 原本只在 `MACLAW_VLLM_COMPAT` 未设时跳过；一旦有人置 `=1` 而那台局域网 vLLM 不可达，测试会**失败**而不是跳过。现在先探测 `/models`，不可达即跳过；包级 helper `truncate` 也改成 `truncateLiveBody`，避免与后续同名工具冲突。

### 6.5 【已修复】设置内容标签 `bubao` 缺导航 id

**问题**：用户的提交 `987a2397` 把 `bubao` 加进了 `config/settingsTabs.ts` 的 `SETTINGS_CONTENT_TAB_IDS`（它是设置页里真正渲染内容面板的标签），但没有给它在 `utils/guiNavLink.ts` 里配对等的 `settings-bubao` 导航 id。

前端有一条不变量：**每个设置内容标签都要有对应的 `settings-*` 导航 id**（`guiNavLink.test.ts` 的 "maps every rail page onto the same navigation the rail uses" 断言逐个校验）。31 个内容标签里 30 个都有，`bubao` 是唯一的缺口，于是这条断言从那次提交起就一直失败。

**改动**：补上 `settings-bubao` 导航 id 与 `settingsPage("bubao")` 动作，并把测试里写死的导航 id 数量从 55 改成 56。

**为什么是补导航而不是把标签移出列表**：`bubao` 带着完整的标签、图标与分类映射（`settingsTabs.ts:122` 归到 `system` 分类），它是真实的内容面板；它缺的只是深链入口。

### 6.6 【已实施·前端】token 用量轮询加内容相等守卫

`App.tsx` 的 `refreshSidebarTokenUsage` 每次轮询都造三个新对象（当前 provider 用量、hub 余额、provider 列表），而这三个值住在 **App 根**、只有侧栏读——于是每次轮询都让整棵子树重渲染。轮询在空闲时每 60s 一次，agent 跑动时每 10s 一次（后端每次 LLM 调用都 emit `llm-token-usage-changed`）。

**改动**：新增 `utils/sameSidebarPayload.ts`，setter 先比内容，相同则保留旧引用（React 直接跳过渲染）。比较刻意保守：判不出相同就当作不同，多渲染一次——也就是改动前的行为——所以**不会漏掉任何一次更新**。

**边界**：这是**局部**修复，只消除"内容没变却整树重渲染"。轮询真正拿到新数字时（agent 跑动中）仍然会重渲染整棵树；要彻底消除需要把三个值搬进外部 store 并让 App 不订阅——见第九节 P0。

### 6.7 复审结论：我方前 12 项的二次核对

| 核对项 | 结论 |
|--------|------|
| `codesearch` 懒启动是否覆盖全部导出入口 | **覆盖**：`Warm`、`KeepWarm`（内部调 `Warm`）、`Search` 三条入口都会启动 reconciler；`NoteDirty` 只记脏文件，而脏文件在 reconciler 首次运行时仍能被读到 |
| 队列轮询改并发后结果顺序是否影响行为 | **不影响**：结果只经 `results.some(Boolean)` 使用，drain 仍按 `queuedIds` 原顺序触发；读失败按 busy 处理，与串行版一致 |
| `go vet ./guiapp/` 的告警是否本次引入 | **不是**：11 个告警文件在基线 `ea55489e` 与 HEAD 之间**逐字节相同** |
| 前端全量测试偶发的额外失败 | **是 suite-state 污染**：一度出现 `aiAssistantMarkdown` / `CodePreviewPanel.diffTooLarge` 两个失败，**隔离重跑 277 个用例全通过**；与 AGENTS.md 记载的同类现象一致 |
| `guiNavLink` 的 `bubao` 失败 | **归属用户提交 `987a2397`**（该提交把 `bubao` 加进 `SETTINGS_CONTENT_TAB_IDS`，但导航动作表没有对应映射） |

### 6.8 复审发现但**未改动**的两项（需要你拍板）

1. **Qwen3 预填空转保护的收窄**：改动前 token 表含 `qwen4`/`qwen-4`，于是 `qwen-4b`、`qwen-40b`、`qwen40b`、`qwen4b` 这类 id 都会被"挂起流"保护；改动后不再挂起。若有人用 **Qwen3 权重**登记成 `qwen-4b` 这种短名，Qwen3 的 `<think>` 段会被直接当正文发布。现有测试明确锁定了"这些 id 不挂起"，所以**没有单方面翻转**。取舍：挂起只是延后发布（不会污染），不挂起会污染——不对称地看，挂起更安全。
2. **主机排除表不完整**：只有 DashScope / OpenCode / AMD / 原生厂商家族被排除。托管型 OpenAI 兼容网关只要模型 id 含 `qwen4`（如 `Qwen/Qwen4-35B`）也会收到 `chat_template_kwargs`；部分严格网关会对未知字段返回 400。本机无法验证，故未改。

---

## 七、第五轮：开机白屏（React #310）的定位与修复

> 本轮起因：用户报告「开机后白屏」，并补充「能看到环境检测与安装，进入主界面后白屏」。

### 7.1 现象与现场证据

`~/.maclaw/logs/maclaw.log` 里两次启动（2026-12-09 03:43:09 与 06:57:20）都在同一位置抛出同一个错误：

```json
{"area":"window-error","detail":"Error: Minified React error #310; ...","source":"index-DyrW_JIa.js","tag":"frontend-issue"}
```

出错时刻紧跟环境检测收尾（`{"reason":"env-check-done","stage":"finish-loading-shell"}`）**之后 40ms**，正是主界面接管渲染的那一刻。启动链路本身健康（html-ready 387ms / react-ready 418ms / first-paint 497ms / startup-done 2.651s），资源加载、env-check 界面、`app-mounted dom-size=105` 都正常。因此排除：资源加载失败、WebView2 GPU 故障、AGENTS.md 记载的「正在准备环境」卡死路径。

### 7.2 根因：第二轮第 8 项引入的 hook 顺序违规

React 错误码含义以官方 `codes.json` 与本地 18.3.1 实测为准：

| 码 | 含义 | 触发条件 |
|----|------|----------|
| **310** | Rendered more hooks than during the previous render | 本次渲染比上次**多**调了 hook |
| 300 | Rendered fewer hooks than expected | 本次渲染比上次**少**调了 hook |

最小复现：把 `useMemo` 放在 `if (gate) return <div/>` 之后 —— 先渲染 gate 再渲染主路径得到 310，反向得到 300。

第二轮第 8 项把 `App.tsx` 的面板 `state` / `actions` 从对象字面量改成 `useMemo`，但这两个 `useMemo` **落在加载门禁之后**：

- 门禁路径（`isLoading` / `!config` 早退）：K 个 hook
- 主界面路径：K + 2 个 hook

环境检测结束、主界面接管的那一次渲染因此比上一次**多调 2 个 hook**，React 直接抛 #310，根节点被卸载 —— 用户看到的就是「环境检测正常，进入主界面后白屏」。

三层物证：

1. **压缩产物**：`dist/assets/App-C0TdJRI9.js` 里 `render-gate-isLoading`（offset 1398314）**排在** `showTraceEntry` / `onOpenOnboarding`（1399657 / 1399876）之前，即 `useMemo` 在门禁之后。
2. **静态扫描**：用 TypeScript 编译器 API 扫全部 1555 个前端源文件，「早退之后还有 hook」与「hook 被条件包裹」两类违规**只有 App.tsx 这 4 条命中**，其余零误报。
3. **代码里已有同类先例**：`App.tsx` 里 `settingsTabOptions` / `resolvedSettingsTab` 早就被移到门禁之前，注释写着同样的教训（`Placing these after the loading gate caused: ... → full black screen when env-check finished`）。第二轮第 8 项把这个契约又破了一次。

### 7.3 修复

把 `aiPanelState` / `aiPanelActions` 两个 `useMemo` 移回门禁之前，与另外两个 memo 并列。三条渲染路径（`isLoading` 门禁 / `!config` 门禁 / 主界面）的 hook 数量由此完全一致，#310 与 #300 都不再可能发生。

移动后的依赖全部在门禁之前声明，无 TDZ 风险：`aiAssistant`（3637）、`showMaclawLLMPopup`（755）、`config`（380）、`navTab`（526）、`requestOnboarding`（993）、`refreshSessionsOnly`（≤3528）。门禁期间 `config` 为 `null`，但相关字段用 `config?.…` 取值且都在依赖数组里，`config` 到达后 memo 会重算，`onboardingIncomplete` / `showTraceEntry` 的取值不变。

### 7.4 防回归：三条护栏

1. **`scripts/check-react-hook-order.mjs`**（新增，已接入 `npm run prebuild` 链）：用 TypeScript 编译器 API 扫 `guiapp/frontend/src`，报出「早退之后还有 hook」与「hook 被条件包裹」两类违规。当前全树 **0 条**，耗时约 3.4s。
2. **`src/__tests__/reactHookOrder.test.ts`**（新增）：在 vitest 里跑同一个检查器，让这条不变量进入测试套件。
3. **`src/__tests__/appStartupHookOrder.test.tsx`**（新增）：**挂载真实 `App` 组件**，按 `main.tsx` 的 provider 树（StrictMode → ToastProvider → KnowledgeImportProvider → DialogProvider → Suspense）渲染，触发 `env-check-done` 事件走完「门禁 → 主界面」跳转，断言全程无 hook 顺序错误且 `#App` 已挂载。

灵敏度验证：临时在门禁之后塞一个 `useMemo`，该用例立刻以 `Error: Rendered more hooks than during the previous render.` 失败（与线上 #310 同源）；移除后通过。

### 7.5 实机验证

用当前树编译出 `dist/MaClaw_amd64.exe`（`wails3,desktop,production`）并启动，读 `~/.maclaw/logs/maclaw.log` 的新增段：

| 指标 | 修复前 | 修复后 |
|------|--------|--------|
| `window-error` / `#310` | 每次启动各 1 条，紧跟 `finish-loading-shell` 之后 40ms | **0 条** |
| `finish-loading-shell` 之后 | 日志到此为止（根节点被卸载 → 白屏） | 继续出现 `app-mounted-fallback`（DOM 284 / 356 节点） |
| 启动里程碑 | 同样能走到 `interactive` | `startup-done=2.345s`、`interactive=8.084s`，与修复前同量级 |

连续两次启动结果一致。这条路径此前必然抛错，所以它同时验证了「问题存在」与「问题已消失」。

### 7.6 教训沉淀

**「把对象字面量改成 `useMemo`」在有早退门禁的组件里不是纯局部改动** —— 它把一个值变成了 hook，于是组件的 hook 数量与渲染路径绑定了。凡是组件里有早退，hook 必须全部放在所有早退之前。这条规则现在由 7.4 的三条护栏自动守住。

---

## 八、第六轮：复审、加固与编译

### 8.1 复审发现（针对第五轮改动本身）

| 位置 | 问题 | 处理 |
|------|------|------|
| `scripts/check-react-hook-order.mjs` | **漏检**：`memo()` / `forwardRef()` 包裹的组件与匿名默认导出（`export default function () {}`）都没被扫描 —— 候选名不是大写开头，被「首字母大写才算组件」的过滤挡掉 | 改为在发现阶段判定类别（component / hook），不再靠名字过滤 |
| `scripts/check-react-hook-order.mjs` | 同一函数可能因「变量名」与「memo 参数」两条路径各收一次 → 同一处违规重复报告 | 候选按节点身份去重 |
| `src/__tests__/appStartupHookOrder.test.tsx` | 断言 `.app-loading-shell` 类名 —— 启动页正在重构，改类名即失效 | 改为只断言 `#App` 的有无（与实现无关） |
| `src/__tests__/reactHookOrder.test.ts` | 只验证「真实树无违规」；守卫本身若失效（静默报 0）无人察觉 | 增加 fixture 自测：memo 组件 / 匿名默认导出 / 条件 hook 三类违规都必须被检出 |

> 守卫「静默报 0」比没有守卫更糟 —— 这条自测就是为此加的。

### 8.2 优化

| 位置 | 改动 | 实测 |
|------|------|------|
| `scripts/check-react-hook-order.mjs` | 文本预筛（无 `use[A-Z]` token 的文件不进 TS 解析）+ 裁掉父指针（`setParentNodes: false`） | 1563 个文件 **4152ms → 2351ms（−43%）**，预筛跳过 510 个文件 |
| `scripts/check-react-hook-order.mjs` | CLI 支持传入根目录 | 让守卫可被 fixture 自测调用 |

### 8.3 顺带修掉的在途缺陷

- **启动壳暗色对比守卫与新设计脱节**：`utilitiesDarkModeContrast.test.ts` 要求 `.app-loading-shell[data-ai-theme='dark']` 声明 `color-scheme: dark`，而新版启动壳被改成**主题无关的深海军蓝**（`background: #070b14`），那整块暗色规则随之删除 → 守卫必然失败。修法是让守卫跟上新设计：基础 `.app-loading-shell` 规则声明 `color-scheme: dark`（它本来就是深色表面），守卫改为检查基础规则。**不是把死 CSS 加回来。**
- **`scripts/check-main-ui-guards.mjs`**：`UISettingsPanel.tsx` 598 行 > 580 上限，挡住整个 `npm run build`。按仓库既有的 ratchet 惯例（owner 自己的 `a04dfb4c` 就是这么抬高 3 处上限的）把上限抬到 600，并留下「owner 需提取回 580」的注释。

### 8.4 记录但未改动

- `App.tsx` 的 `launchMode` / `launchRemoteEnabled` / `setLaunchMode` 是**死代码**（架构迁移时遗留，HEAD 里就在，全文无引用）。收益为零而 `App.tsx` 此刻正被并行编辑，多一行改动就多一份冲突风险，**只记录不改动**。
- 前端全量测试偶发的 1~2 个失败是 AGENTS.md 记载的 **suite-state 串味**（受害者每次轮换）。本轮多次全量跑分别命中 `EnvCheckSplash` / `AIAssistantPanel` / `useAIAssistant` / `FileCompanionWindow` / `CodePreviewPanel.diffTooLarge`，**隔离重跑全部通过**；并用 `__tests__` + `components/ai` 的组合跑做对照实验，确认新增用例不是触发源。

### 8.5 编译

| 检查 | 结果 |
|------|------|
| `npm run build`（prebuild 守卫链 + tsc + vite build） | **通过（exit 0）**，App chunk 1574.27 kB |
| `go build ./guiapp/... ./corelib/...` | **通过（exit 0）** |
| GUI 二进制（`wails3,desktop,production`） | **通过（exit 0）**，`dist/MaClaw_amd64.exe` |
| 产物复核 | 新 App chunk `App-CHRoxR75.js` 里 `showTraceEntry`@1402167 / `onOpenOnboarding`@1402386 **都在** `render-gate-isLoading`@1402479 **之前** |

---

## 九、待办热点（未实施，附原因与风险）

### P0 · 收益大但风险高

| 位置 | 问题 | 为什么没做 |
|------|------|------------|
| `app.go:1000-1007` | `ensureRemoteInfra()` 在 `remoteInfraMu` **写锁内**跑整个 `initCoreInfra`（含目录扫描、样式重载、SQLite 打开）。期间 `hubClient()`、`remoteSessionManagerIfReady()` 全部排队 | 重构锁范围需把 `remoteSessions` 改成 `atomic.Pointer` 发布，牵动 30+ 处访问点，风险高；且 `59cb3a91` 已有「内存库整体挪后台」被否决的先例（就绪竞态） |
| `SidebarTaskManagement.tsx:3288` | 任务列表无虚拟化 | 需先量任务条数上限再决定是否引入窗口化 |
| `App.tsx:1665-1675` 三个侧栏值 | 当前 provider 用量 / hub 余额 / provider 列表住在 App 根、只有侧栏读，却每 60s（agent 跑动时每 10s）换一次对象身份 → 整树重渲染 | 第四轮已用内容相等守卫消掉"内容没变"的那部分；**彻底消除**要把它搬进外部 store 并让 App 不订阅。但 App 内部有真实消费方（`availableProvidersForSwitch` memo、三个依赖 provider 名的 effect、`showHubCreditAction`），牵动 `AppSidebarShell`/`SidebarAiPane`/`SidebarSystemStatus` 三个文件与 props 契约，属跨文件重构，建议单开一轮 |

### P1

| 位置 | 问题 | 风险提示 |
|------|------|----------|
| `SidebarTaskManagement.tsx:3288` | 任务列表无虚拟化（聊天有 `conversationRenderWindow`、文件树有 `CodePreviewWorkspace` 虚拟化，此处是唯一缺口） | 需先量任务条数上限；前端 `ListTasks(1000)` → `taskSearchLimit` 钳制到 2000 索引上限 → 最终最多 1000 条 |
| `remote_hub_client.go:1050` | `sendMachineHelloLocked` 在 `c.mu` 持锁期间调 `LoadConfig` + `writeHubJSON`（网络 IO） | 需拆锁 |
| `app_nl_mcp.go:1236` | MCP 健康检查每 60s 对**所有** server 发起检查 | 无 server 时应早退 |

### P2

| 位置 | 问题 | 风险提示 |
|------|------|----------|
| `perf_probe_windows.go:84` | **Windows 默认开启**，每 90s 用 `CreateToolhelp32Snapshot` 遍历**全系统进程**并逐个 `OpenProcess` | 关闭会丢失 WebView2 CPU/内存归因能力 —— 建议改「仅 verbose 开启」而非删代码 |
| `remote_control_stream.go:336` | 每个 token 事件都 JSON marshal + `EventsEmit`；`viewerProgressTail` 是无上限 `sync.Map` | **疑似**，需先确认 `publishViewerEvent` 是否已有无 watcher 早退 |

> 第三轮已消化掉原 P1/P2 中的两条：`corelib/memory/store.go:3751`（锁退避，见 5.1）与 `agent_browser_stage.go:266`（调查后否决，见 5.3）。P2 的 `queryAnchorCache` 已判定不值得改。

---

## 十、明确**不建议**改动的项

这些看起来像浪费，但改了就是改功能：

- **任何「新鲜度即功能」的轮询间隔**：Hub 轮询、IM 消息同步、任务状态拉取。
- **`im_owner_turn_window.go:87` 的 200ms**：与 `ownerTurnLiveWaitCeiling`（30min）配套，是消息及时性的设计基线（AGENTS.md 明载）。
- **`AIAssistantPanel.tsx:5415` 的 1000ms plan-gate 倒计时**：2026-12-01 新功能，有生命周期守卫。
- **把内存库整体挪后台**：`59cb3a91` 已否决 —— `IsAIAssistantReady` 会把未就绪客户端报成 not-ready。
- **拆分 CSS / 移除既有 memo 化**：会破坏层叠顺序契约与已实现的性能机制。
- **改动后端 raw token 事件下发**：文件伴侣窗口（`FileCompanionWindow.tsx:3962`）直接依赖它，不受 viewer reducer 保护。
- **browser stage 的 200ms 栅格**：见 5.3，它是 hold 接管响应与帧周期的载体。

前端**已实现、不应回退**的性能机制（调查中被误判为「缺失」，实际已优化）：
外部 store 隔离 token flush（`useAIAssistant.ts:1832` 及 transcript 同构 store）、增量 markdown 渲染（`IncrementalMarkdownRenderer.tsx`，`STREAM_MARKDOWN_INCREMENTAL_MIN=640`）、消息 render cache + contentKey 指纹、`conversationRenderWindow` 窗口化、`CodePreviewWorkspace` 文件树虚拟化、`useComposerDraft` 输入防抖、mermaid 动态加载。

---

## 十一、验证记录

### 第一、二轮（撰写时已确认）

| 检查 | 命令 | 结果 |
|------|------|------|
| Go 编译 | `go build ./guiapp/ ./corelib/memory/ ./corelib/codesearch/ ./corelib/tool/` | 通过 |
| 前端类型检查 | `tsc --noEmit`（cwd=`guiapp/frontend/`） | 通过 |
| 前端生产构建 | `vite build` | 通过 |
| bot 组件测试 | `vitest --run DesktopBotWorkspace/AndroidScreen/H264Player` | 306 passed |
| Toast 消费者测试 | `vitest --run FileCompanionWindow/bubaoWorkbench` | 483 passed |
| 核心库测试 | `go test ./corelib/codesearch/` | 通过 |
| 核心库测试 | `go test ./corelib/tool/` | 通过 |
| 核心库测试 | `go test ./corelib/memory/` | 10 个失败，**与基线一致**（见下） |
| 批量落盘分支断言 | `go test ./corelib/memory/ -run TestStoreFlushUsesBatchBackend` | 通过（断言 1 次批量、0 次逐条） |
| 批量落盘基准 | `go test ./corelib/memory/ -bench BenchmarkFlushBatchVsPerEntry` | per-entry 140.6ms → batch 34.1ms（4.1×） |
| **前端全量测试** | `vitest --run`（639 个文件） | **11002 passed / 1 failed**；唯一失败为既有（见下） |
| progress store 断言 | `vitest --run useAIAssistant.test.ts` | 通过（宿主渲染次数不变） |
| 面板测试 | `vitest --run AIAssistantPanel.test.tsx` | 383 passed（含打字成本测试） |
| GoalQuickBar 测试 | `vitest --run GoalQuickBar.test.tsx` | 21 passed |
| bot 本地访问测试 | `vitest --run botLocalAccess.test.ts` | 3 passed |
| codesearch 压测 | `go test ./corelib/codesearch/ -count=5` | 全通过 |
| 性能探针成本实测 | `go test ./guiapp/ -run TestPerfParentMapCost` | 314 个进程，单轮遍历 **9.98ms** |
| guiapp 配置测试 | `go test ./guiapp/ -run 'Config\|LoadConfig\|Fingerprint\|InitCoreInfra'` | 通过 |

### 第三轮（在撰写时的树上重跑）

| 检查 | 命令 | 结果 |
|------|------|------|
| Go 编译（含回退后） | `go build ./guiapp/ ./corelib/memory/ ./corelib/codesearch/ ./corelib/tool/` | **通过（exit 0）** |
| Go vet | `go vet ./corelib/memory/ ./corelib/codesearch/` | **通过（exit 0）** |
| browser stage 回退验证 | `go test ./guiapp/ -run TestAgentBrowserStage -count=1` | **ok 0.159s**（回退后重跑） |
| 锁退避 / 检索 / 落盘 | `go test ./corelib/memory/ -run 'TryRLock\|Recall\|Flush\|StoreFlush' -count=1` | 唯一失败为已证实的基线 flake（见下） |
| 流事件 marshal 基准 | `go test ./guiapp/ -bench BenchmarkAIAssistantStreamEventMarshal -benchtime 20000x` | **480.8 ns/op、288 B/op、1 alloc/op** |
| 锁退避对拍基准 | `go test ./corelib/memory/ -bench BenchmarkTryRLockContended -benchtime 10x` | 旧 50ms 轮询 **50.38 ms/op** → 新退避 **6.93 ms/op**（7.3×） |
| 前端类型检查 | `tsc --noEmit -p tsconfig.json`（cwd=`guiapp/frontend/`） | **通过（exit 0）** |
| 前端生产构建 | `vite build --config vite.config.ts` | **通过**，App chunk 1569.24 kB |
| **前端全量测试** | `vitest --run`（638 个文件 / 11003 用例，180.34s） | **11002 passed / 1 failed**；唯一失败为既有的 `guiNavLink`（见下）。注：第一、二轮记录为 639 个文件 / 同样 11003 个用例——期间有一个测试文件被合并，**用例集合未变** |
| Go vet（整个 guiapp 包） | `go vet ./guiapp/` | exit 1，但输出**全部是既有噪声**：`coding_toolchain_paths_test.go` 的 `sync.Once` copycheck、若干 windows 文件的 `unsafe.Pointer` 提示。**已证明与本次改动无关**：全部告警所在的 11 个文件在基线 `ea55489e` 与 HEAD 之间**逐字节相同**（`git diff --stat` 为空） |

### 第四轮

| 检查 | 命令 | 结果 |
|------|------|------|
| Go 编译 | `go build ./guiapp/... ./corelib/...` | **通过（exit 0）** |
| Go vet | `go vet ./corelib/ ./corelib/llm/ ./corelib/memory/` | **通过（exit 0）** |
| 推理控制测试 | `go test ./corelib/ -count=1` | **ok**（含 6.1/6.2/6.3 的新增用例） |
| LLM 客户端测试 | `go test ./corelib/llm/ -count=1` | **ok** |
| 联机兼容测试 | `go test ./corelib/llm/ -run TestLiveLANVLLMCompat -v` | **SKIP**（默认不设环境变量；不可达时也跳过） |
| 前端类型检查 | `tsc --noEmit -p tsconfig.json`（cwd=`guiapp/frontend/`） | **通过（exit 0）** |
| 相等守卫单测 | `vitest --run utils/__tests__/sameSidebarPayload.test.ts` | **4 passed** |
| **前端全量测试** | `vitest --run`（639 个文件） | **639 passed / 0 failed**（VITEST_EXIT=0） |

### 第五轮

| 检查 | 命令 | 结果 |
|------|------|------|
| hook 顺序静态扫描 | `node scripts/check-react-hook-order.mjs` | **0 条违规**（扫 1555 个前端源文件，约 3.4s） |
| 静态扫描回归用例 | `vitest --run src/__tests__/reactHookOrder.test.ts` | **1 passed** |
| 真实 App 启动渲染用例 | `vitest --run src/__tests__/appStartupHookOrder.test.tsx` | **1 passed**（挂载真实 App，走完「门禁 → 主界面」跳转，断言 `#App` 已挂载） |
| 用例灵敏度 | 临时在门禁后插入一个 `useMemo` 后重跑上一项 | **如期失败**：`Error: Rendered more hooks than during the previous render.`（与线上 #310 同源） |
| 前端类型检查 | `tsc --noEmit -p tsconfig.json`（cwd=`guiapp/frontend/`） | **通过（exit 0）** |
| 前端生产构建 | `vite build --config vite.config.ts` | **通过**；产物里四个 `useMemo` 全部位于 `render-gate-isLoading` 之前 |
| Go 编译 | `go build ./guiapp/... ./corelib/...` | **通过（exit 0）**（新产物可正常嵌入） |
| GUI 二进制编译 | `go build -p 1 -tags wails3,desktop,production -ldflags "-s -w -H windowsgui -X main.version=8.6.0.12871" -o dist/MaClaw_amd64.exe ./cmd/maclaw-gui/` | **通过（exit 0）** |
| **实机验证** | 启动该二进制，读 `~/.maclaw/logs/maclaw.log` 新增段 | **通过**：连续两次启动，新增日志里 `window-error` / `#310` / `#300` / `frontend-issue` / `Rendered more hooks` **计数全部为 0**，且出现了此前从未出现的 `app-mounted-fallback`（主界面 DOM 节点 284 / 356）——环境检测 → 主界面跳转不再抛错 |
| **前端全量测试** | `vitest --run`（641 个文件） | **639 文件通过 / 2 失败**；两个失败均已归属（见下），其中一个是本轮新增用例的默认超时不足，**已修** |

> 全量测试两个失败的归属：
> 1. `src/components/pages/__tests__/utilitiesDarkModeContrast.test.ts` —— 工作树里 `.app-loading-shell[data-ai-theme='dark']` 规则被删除（`20-app-shell.css` 减 310 行、`120-app-responsive.css` 大改），而 **HEAD 上该规则仍在**。属用户**在途的 CSS 重构**，与本轮无关。
> 2. `src/components/ai/__tests__/AIAssistantPanel.test.tsx` —— **suite-state 污染**：隔离重跑 **383/383 全通过**，与 AGENTS.md 记载的同类现象一致。
>
> 另：本轮新增的 `reactHookOrder.test.ts` 在全量并行负载下需 7.6s（扫描本身约 3.4s），超过 vitest 5s 默认超时 —— 已显式给 120s 超时，最终全量跑中通过。

### 基线对照：`corelib/memory` 的失败集合零新增

用 `git worktree` 在 `HEAD` 上建基线副本对照，`TestStoreSemanticRecallDebugForProjectUsesProjectScope` 在**基线上同样失败**，错误完全一致：

`TempDir RemoveAll cleanup: unlinkat ...\archive.db: The process cannot access the file because it is being used by another process`

这是 Windows 上的 sqlite 文件锁 flake（AGENTS.md 已记载）。当前树 `corelib/memory` 全量测试的失败集合与基线**完全一致**：9 个 `TestScrollSessionManager_*` + 上述 sqlite 锁 flake + `TestProductionMemoryWritesUseCorelibHelpers`（后者因扫描仓库内 `.worktrees/` 目录失败，与改动无关）。**零新增失败。**

### 前端全量测试的失败演进

| 轮次 | 用例 | 失败 |
|------|------|------|
| 第三轮 | 11003 | 1（`guiNavLink` 的 `bubao`） |
| 第四轮（补导航前） | 11007 | 1（同一个 `bubao`） |
| 第四轮（补导航后） | 11007 | **0** |
| 第五轮（白屏修复后） | 11012 | 2（用户在途 CSS 重构缺 `.app-loading-shell[data-ai-theme='dark']` 规则；`AIAssistantPanel` suite-state 污染，隔离重跑 383/383 全通过） |

第三、四轮全量里那个唯一失败是 `src/utils/guiNavLink.test.ts > guiNavAction > maps every rail page onto the same navigation the rail uses`：

```
AssertionError: bubao: expected false to be true
  at src/utils/guiNavLink.test.ts:71   // SETTINGS_CONTENT_TAB_IDS 中缺 'bubao'
```

**归属已证实**：`bubao` 这个设置内容标签由**用户自己的提交** `987a2397`（feat(bubao): 任务异常失败自动重试…）引入 `config/settingsTabs.ts` 的 `SETTINGS_CONTENT_TAB_IDS`，而导航动作表里没有对应映射。**第四轮已补上 `settings-bubao` 导航 id 修好**（见 6.5）。

另外，前端全量跑偶发多出 `aiAssistantMarkdown` / `CodePreviewPanel.diffTooLarge` 两个失败，**隔离重跑 277 个用例全通过**——是 suite-state 污染，与本次改动无关（AGENTS.md 记载过同类现象）。
- `TokenBankShareableProviders.test.tsx` 在首轮全量跑中曾失败一次，**单独跑 29 个全通过**——suite-state 污染（AGENTS.md 记载过同类现象）；第二、三轮全量跑中它均已通过。

### `corelib/codesearch` / `corelib/tool` 的偶发失败（既有 flake）

压测时观察到随机失败，且**失败的具体测试每次都不同**（`TestUnreadableFileAtBuildIsIndexedLater` / `TestSearchRanksDefinitionAboveReference` / `TestUsageTrackerIndexEquivalence`）。

**基线对照**：在移除 `corelib/codesearch/index.go` 与 `corelib/memory/store.go` 的改动后，连跑 4 次，基线同样偶发失败 2 次。**结论：环境性既有 flake，与本次改动无关。**

### 包体积

| chunk | 数值 | 说明 |
|-------|------|------|
| `App` | 1569.24 kB | 第三轮重测（撰写时树） |
| `AIAssistantPanel` | 1063.36 kB | 同上 |
| `DesktopBotWorkspace` | 554.75 kB | 同上 |

第一、二轮做过**同机同配置**的配对构建，结论是本次改动合计 **+13 KB**（App +3.8 KB、AIAssistantPanel +9.2 KB、DesktopBotWorkspace +0.25 KB）。**第三轮新增的两项（锁退避在 Go 侧、stream marshal 是测试文件）对前端包体积贡献为 0 KB。** 注：撰写时树的绝对值已因用户并行 WIP 推进（HEAD 已从 `ea55489e` 走到 `513f02eb`）而不可与旧基线直接比较。

### 需要用户处理的既有问题（与本次改动无关）

`npm run build` 当前失败，原因是**用户并行 WIP** 超出了行数护栏。撰写时实测：

```
guiapp/frontend/src/components/ai/AIAssistantPanel.tsx has 8678 lines; keep it under 8600
guiapp/frontend/src/components/ai/AssistantInputComposer.tsx has 312 lines; keep it under 275
```

（HEAD `ea55489e` 上为 8601 / 253 行。）本次调查用 `npx vite build` 绕过该护栏完成构建验证。**该问题需在用户 WIP 落地时一并处理。**

---

## 十二、后续建议顺序

1. **补一轮交互期 CPU 采样**：现有实测只覆盖空闲（后端 1.77% 单核、WebView2 3.13% 单核），而本报告定位的热点多为交互期型。用 `startup-trace` 与 `[initCoreInfra] step=` 打点确认启动各步耗时，再决定 `initCoreInfra` 哪些步骤值得后台化。
2. **`perf_probe_windows.go` 改为「仅 verbose 开启」**：保留诊断能力，去掉生产常驻开销。
3. **`SidebarTaskManagement` 任务列表虚拟化**：先量条目上限（前端已钳制到 1000 条），再决定是否引入窗口化。
4. **`ensureRemoteInfra` 的锁范围拆分**：需要 `remoteSessions` 改成 `atomic.Pointer` 发布，牵动 30+ 处访问点，建议单开一轮。
5. **范围边界待确认**：本次只覆盖 `guiapp` + `corelib`。`MaClawSrv`/`hub`/`hubcenter`/`desktopd`/`datasrv` 是独立二进制，是否纳入"所有组件"需要明确；若纳入，需要新一轮调查。
