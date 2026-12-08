# MaClaw GUI 性能调查报告

调查日期：2026-12-08
调查对象：`guiapp`（Go 后端 + React 18 / Vite 前端，Wails3 嵌入 WebView2）
调查原则：**所有优化不得改变现有功能**（功能语义、轮询新鲜度、输出内容一律不动）

---

## 0. 结论速览（按「收益 × 安全性」排序）

| # | 热点 | 现状实测 | 收益 | 功能风险 | 建议 |
|---|------|---------|------|---------|------|
| P1 | 启动关键路径上的 gse 词典加载 + 231 条分词 | 词典 **1.94–3.11 s / 192 MiB**；`open-store` **2.24–3.51 s**（其中分词冷遍 1.5 s） | 高（**已实测**：`startup-done` 中位数 **6.80 s → 4.11 s**，配对 8/8 全胜，见 §10） | 低 | **已实施并实测**：方案 C（词典提前到进程最早期）+ 方案 B'（BM25 索引后台建，构造 **41 ms** 返回） |
| P2 | 资产服务器无压缩 | 启动闭包 **5.36 MB 原始** → gzip 后 1.39 MB | **负**（实测） | 中低 | **不做**：Windows 上资产是进程内投递，gzip 的 ~43 ms CPU > 省下的 ~1.4 ms 拷贝（见 §3.4） |
| P3 | Hub 轮询未按可见性暂停 | ~25 次/分钟，5 个端点各 ~4 次/分钟 | 中 | **中**（改新鲜度） | 需产品决策，本轮不改 |
| P4 | 启动 CSS 单文件 1.08 MB | 阻塞首屏样式解析 | 中 | **高**（层叠顺序） | 不建议动 |
| P5 | 稳态长任务 416/458 ms | 未归因 | 待查 | — | 需进一步取证 |

**收益边界（先说清，避免误解）**：

- **首屏可交互时间已经是 1.5–2.0 s**，P1 优化**不会让窗口更早出现**。
  P1 改善的是 `markAIAssistantReady`（AI 助手就绪），即「进去之后还要再等一会儿才能聊」的体感。
- **已实测的收益**（端到端 A/B 重启对照，17 份启动日志，详见 §10）：
  内存库构造从 **2.24–3.51 s 降到 41 ms**（真实数据目录，231 条）；
  整条启动链 `startup-done` 中位数 **6.80 s → 4.11 s（−40%）**，**配对 8/8 全部变快**；
  `open-store` 中位数 **3.66 s → 100 ms**。首屏 `first-paint` **没有系统性变差**
  （两侧中位数 754 ms vs 747 ms，配对差值中位数 +48 ms，落在噪声量级）。
- P2 的 gzip 省的是**传输与解码**，不省 JS/CSS 解析；必须实测确认收益再定优先级。

**明确排除的「伪热点」**（避免浪费工时）：

- **FPS 32**：本机显示适配器报告 32 Hz（Microsoft Remote Display Adapter 与 AMD Radeon 780M 均为 32），
  rAF 实测 31–32 fps 与硬件上限一致，**不是应用缺陷**。
- **WebView2「占 25% 核心」**：该数字是采样脚本的格式化 bug（`-f` 占位符写错，把窗口秒数打印成了百分比）。
  重测为 **3.13%**，与后端 1.77% 同量级，**不是热点**。
- **13.26 MB JS 总量**：那是全部 139 个 chunk 的总和（含 mermaid / cytoscape / xlsx / pdfjs 等懒加载页），
  **不在启动路径上**。
- **「内存库占了 1.2 GB」**：`ensureMemoryStore:ready heap=1528MiB` 包含了 `app.go:1489` 后台加载的
  609 MB `Qwen3-Embedding-0.6B-Q8_0.gguf`。其中**属于分词器的常驻堆是 192 MiB**（词典），
  按条目的分词只占 +0.1 MiB。

---

## 1. 测量方法与证据来源

| 证据 | 来源 | 用途 |
|------|------|------|
| 启动时间线 | `~/.maclaw/logs/maclaw.log` 的 `[perf] summary` / `[perf] mark=`（4 次启动） | 启动阶段耗时 |
| 渲染器指标 | 同上 `[frontend-diagnostic]`（longtask / fps / dom-size / renderer-memory） | 运行时卡顿 |
| 内存分配剖析 | 自建探针 + `go tool pprof -sample_index=inuse_space` | 归因常驻 vs 抖动 |
| 包体构成 | `vite build --sourcemap` + sourcemap 解码 | 启动包体闭包 |
| 实时 CPU | `Get-Process` 30 秒采样（后端 + 7 个 WebView2 进程） | 空闲占用 |
| Hub 轮询 | `maclaw.log` 中 `stage=gui.hub`（217.7 分钟窗口，5428 条） | 轮询频率 |

环境：16 CPU，Go 1.26.5，Windows 11（build 26300），虚拟显示器 32 Hz。

**注意**：所有绝对耗时均为本机（16 核 + 虚拟显示器）数值；低端机（用户报告的老 Win10 机器）会等比例放大耗时与内存压力。

---

## 2. P1：BM25 分词器（gse 词典加载）是启动第一瓶颈（最高收益）

### 2.1 事实链

启动时间线（4 次启动取自 `maclaw.log`）：

```
[perf] summary stages=html-ready=891ms,react-ready=937ms,dom-ready=909ms,first-paint=1.123s,interactive=1.953s
[perf] summary stages=html-ready=703ms,react-ready=736ms,dom-ready=712ms,first-paint=893ms,interactive=1.503s
[perf] summary stages=html-ready=773ms,react-ready=815ms,dom-ready=785ms,first-paint=971ms,interactive=1.51s
[perf] summary stages=html-ready=852ms,react-ready=893ms,dom-ready=864ms,first-paint=1.024s,interactive=1.742s
```

**窗口本身 1.5–2.0 s 即可交互**（`interactive`）。真正拖长的是它之后的后台启动，5.8–8.2 s 才结束：

```
[startup] prepareHubClientSync done in 5.4898784s (since startup begin: 6.4895121s)
[startup] prepareHubClientSync done in 7.2451424s (since startup begin: 8.032844s)
[startup] prepareHubClientSync done in 4.763479s  (since startup begin: 5.6605617s)
[startup] prepareHubClientSync done in 7.484853s  (since startup begin: 8.4045302s)
```

拆到子步骤（`guiapp/app.go:3253` → `prepareHubClientSync`）：

```
[prepareHubClientSync] ensureInteractionInfra done in 127.7685ms
[prepareHubClientSync] ensureIMHandler (pre-init) done in 5.3567969s   <- 主要成本
[prepareHubClientSync] total=5.4898784s
```

再拆一层（`guiapp/remote_hub_client.go:306`），确认是 **build**（handler 构造）而不是 wire（子系统接线）：

```
[boot] err=none [perf] ensureIMHandler build=5.29s wire=66ms     <- build 占 98.8%
[perf] im-wire step=memory-store took=50ms at=62ms              <- wire 里的内存库几乎免费
```

**同一次启动内**（按时间戳分组，非跨启动拼接）的内存库与词典数据：

```
[mem] ensureMemoryStore:start heap=59MiB   objects=227048
[perf] mem-store step=open-store took=3.508s
[bm25] dictionary loaded err=none took=3.113s
[mem] ensureMemoryStore:ready heap=1528MiB objects=2736004
```

**打开内存库本身就是第二个大头**（`[perf] mem-store step=open-store`，4 次启动）：

```
[perf] mem-store step=open-store took=3.508s
[perf] mem-store step=open-store took=2.637s
[perf] mem-store step=open-store took=2.237s
[perf] mem-store step=open-store took=2.575s
```

把它和词典时刻对齐（同一次启动内），可以看到**词典等待与分词都发生在这 2.2–3.5 s 里**：

```
[prepareHubClientSync] ensureInteractionInfra done in 2.7279156s   <- 被词典加载挡住
[bm25] dictionary loaded err=none took=2.238s
```

即：`ensureInteractionInfra` 本该是毫秒级的，它等的是词典；而词典加载完成的同一刻，
索引还要再做一遍 231 条分词。

**以进程启动为原点**看（`[perf] mark=` 全部以 `processStartMark` 为基准）：

```
html-ready 773–852 ms | first-paint 893–1024 ms | interactive 1.503–1.742 s | startup-done 5.834–8.605 s
```

`App.startup` 的 `[startup] begin` 落在**进程启动后约 116 ms**
（first-paint 标记 971 ms − 首屏等待 853 ms），而 `bm25.PrewarmDict()`（`app.go:3168`）
在**首屏等待之后**才调用 —— 也就是**进程启动后约 1.0 s** 才开始加载词典，
而词典在**进程启动后约 1.17 s** 就被索引用到。
**预热起得太晚，词典加载（1.94–3.11 s）整段都压在关键路径上。**

### 2.2 调用链（已逐层核实）

```
prepareHubClientSync                      guiapp/app.go:3253
  └─ hubClient.ensureIMHandler()          guiapp/remote_hub_client.go:274
       └─ NewIMMessageHandler(app, mgr)    guiapp/im_handler_wiring.go:806
            └─ app.ensureConversationMemory()        im_handler_wiring.go:818
                 └─ ensureRemoteInfra() → ensureConversationArchiver()   app.go:2410
                      └─ a.ensureMemoryStore()        app.go:2411 / 2580
                           └─ memory.OpenDataDirStore  corelib/memory/store_factory.go:39
                                └─ newSQLiteStore → newStoreFromEntries   store_factory.go:184/262
                                     └─ s.rebuildDerivedIndexesLocked(false)   store.go:2155
                                          └─ s.bm25.rebuild(s.entries)    store.go:2157
                                               └─ tokenizeDoc → Tokenize → Segment   bm25.go:938/614
                                                    └─ waitSeg()  ← 阻塞等词典加载完成
```

**关键机制**：`bm25.New()`（`corelib/bm25/bm25.go:96`）故意**不**等词典，注释写明
「Segment 已经会等，所以加载只发生一次」。但 `rebuildDerivedIndexesLocked` 在启动时**同步**调用
`s.bm25.rebuild(s.entries)`，于是 `tokenizeDoc` → `Tokenize` → `Segment` → `waitSeg()`
**在启动关键路径上同步等词典加载完**。

### 2.3 分配剖析（决定性证据，且已区分「固定成本」与「按条目成本」）

对真实 `~/.maclaw` 跑 `memory.OpenDataDirStore` 探针，`inuse_space`（GC 后**常驻**堆）：

```
Type:  inuse_space
Showing nodes accounting for 201.87MB, 100% of 201.87MB total
     51.67MB 24.49%  gse.(*Dictionary).AddToken
     49.50MB 23.46%  gse.(*Segmenter).SplitTextToWords
     36.71MB 17.40%  cedar.(*Cedar).addBlock
     35.50MB 16.82%  gse.(*Segmenter).segmentWords
     11.50MB  5.45%  gse.(*Segmenter).CalcToken
         0      0     bm25.(*Index).Rebuild              cum 193.27MB 95.74%
         0      0     bm25.tokenizeDoc                  cum 192.24MB 95.23%
```

**但 `pprof -peek` 显示这 192 MB 的绝大部分并不是「逐条分词」，而是词典本身**：

```
134.68MB 66.71%  gse.(*Segmenter).Reader     <- 读词典文件（LoadDict 路径）
              87.67MB  gse.(*Dictionary).AddToken
              37MB     gse.(*Segmenter).SplitTextToWords
  41MB 20.31%  gse.(*Segmenter).segmentWords   <- 来自 LoadDict→CalcToken
  0.50MB 0.25% gse.(*Segmenter).Cut           <- 真正逐条分词的量
```

独立测量进一步确认（同一进程内，GC 后保留量）：

```
COLD first tokenize: took=1.192s  retainedAfterGC=+192.4 MiB   <- 词典一次性加载
WARM tokenize 43KB : took=12.02ms tokens=48 retainedAfterGC=+0.0 MiB  <- 逐条分词不再占堆
Rebuild 231 docs   : took=2.414s  retainedAfterGC=+0.1 MiB
```

**结论（这是本报告最关键的一处修正）**：

- **固定成本**：gse 词典加载一次性 **1.19–3.11 s** + **约 192 MiB 常驻堆**，与条目数无关。
- **按条目成本**：231 条分词约 **2.4 s CPU**，但**几乎不占常驻堆**（+0.1 MiB）。
- **冷/热差（后补测，重要）**：这 2.4 s 里有相当一部分是**词典内存冷**造成的首遍惩罚 ——
  同一进程内首遍分词 **1.507 s**、第二遍只要 **0.27 s**（192 MiB 词典被冷遍一次之后就热了）。
  「分词慢」和「词典冷」其实是同一件事的两面，这也正是把它挪到后台收益如此直接的原因。
- 两者都在启动关键路径上（`ensureIMHandler build`），因此 `prepareHubClientSync` 实测 4.7–7.5 s，
  而 `app.go:3251` 的注释「fast, no network I/O」与实测严重不符 —— 该注释描述的是**设计意图**，不是实测。

### 2.4 现状已有的缓解措施

- `bm25.PrewarmDict()` 已在 `guiapp/app.go:3168`（GUI 路径）、`main_wails3.go:154`（TUI 路径）、
  `im_knowledge_auto_recall.go:86`、`file_companion_process.go:865` 调用（后台 goroutine 预热）。
- 但 GUI 的 `PrewarmDict()` 在 `app.go:3168`，**晚于** `prepareHubClientSync` 所在位置之前，
  且预热与 `ensureIMHandler` 的同步等待**撞在一起** —— 词典加载没有和别的启动工作并行起来。

### 2.5 已实施的优化（2026-12-08）

两项改动都**不改变任何功能语义**：词典还是同一份、token 还是同一批、索引内容还是同一份，
只是**同一份工作挪到了更早或更空的时间窗里**。

#### 方案 C：词典预热提前到进程最早期

`guiapp/main_wails3.go`：在 `app := NewApp()` 之前调用 `bm25.PrewarmDict()`。
`--quit` 单独启动不走这条路径（不为一次退出加载 192 MiB 词典）。

- 改动前：预热发生在**进程启动后约 1.0 s**（首屏等待之后）。
- 改动后：预热发生在**进程启动后约 0 s**，与 `NewApp()` / WebView2 引导并行。
- 词典内容、分词结果、索引内容**逐字节不变**；`app.go:3168` 的调用保留（覆盖不经 `Main` 的入口，
  例如测试、把文件伴随窗口提升为主窗口的路径）。

#### 方案 B'：BM25 索引后台建，且在 store 发布之前就锁定索引

`corelib/bm25/bm25.go` 新增 `Index.RebuildAsync`；`corelib/memory/bm25.go` 新增 `bm25Index.rebuildAsync`；
`corelib/memory/store.go` / `store_factory.go` 把**构造期**的索引构建改为
`rebuildDerivedIndexesAtStartupLocked`（BM25 后台构建，其余子索引仍同步构建）。

关键设计（这才是「不改功能」能成立的原因）：

- 后台 goroutine **在构造函数返回之前**就拿到 BM25 索引锁（`RebuildAsync` 内部握手）。
  因此读方一定会等到**完整索引**（不会看到半成品），写方一定**叠加在重建之上**（不会被覆盖）。
- 索引内容与 `Rebuild` 完全一致（同一个 `rebuildLocked` + 同一个 `docsHash`）。
- 重建期间到达的查询会阻塞，**与改造前「构造时同步建完」的等待语义相同**，
  只是等待发生在后台而不是调用方线程上。
- **没有**照抄 `scheduleAsyncRebuildLocked`：那条路径允许快照之后的并发写入被重建覆盖；
  这里改成**先抢锁再发布**，把那个窗口彻底关掉。

实测（真实 `~/.maclaw/memory`，231 条）：

| 指标 | 改造前 | 改造后 |
|------|--------|--------|
| `open-store`（构造返回） | **2.24–3.51 s**（真实日志）/ 2.7 s（探针，冷词典） | **41 ms** |
| 索引可用 | 同上（阻塞调用方） | 1.4 s（后台完成，期间查询自动等待） |
| 索引内容 | 231/231 条可检索 | **231/231 条可检索** |

**冷/热差**（同一进程内第二次分词只要 0.27 s）：词典的 192 MiB 常驻内存在第一次分词时要**冷遍**整个词典，
所以「首遍 1.5 s / 次遍 0.27 s」——这解释了为什么把它挪到后台收益如此直接。

**方案 A（不建议 / 需先解决既有决策冲突）**：把内存库整体挪到后台。
`guiapp/remote_hub_client.go:249-256` 的注释明确记录过这个方向的**历史结论**：

```
// This stays synchronous on purpose. IsAIAssistantReady/GetAIAssistantInitStatus
// treat a missing handler as "not ready", so returning before the handler
// exists reports the assistant as unready and makes callers self-heal a
// client that is already being built. Moving this to the background traded
// a startup win for a readiness race; the honest fix is to make handler
// construction itself cheaper, not to hide it.
```

即：**「藏到后台」这条路已经被走过并否决过**，理由是 `IsAIAssistantReady` 会把未就绪的客户端报成 not-ready。
因此方案 A **不能直接照搬**；若要走，必须先解决就绪竞态（而不是重复当年的错误）。
这也让**方案 C 相对更优**：它不隐藏任何东西，只是让同一份词典更早开始加载。

**收益边界（必须说清）**：

- 词典加载挡的是 `markAIAssistantReady`（`app.go:3256`）——即**AI 助手的「就绪」状态**，
  **不是窗口可交互**（窗口 1.5–2.0 s 就已 interactive）。
- 也就是说：优化后**首屏不会更早出现**，但**助手可以更早开始接受对话**。
  对低端机（用户报告的老 Win10），这 2–4 s 的差距是「进去之后还要再等一会儿才能聊」的体感来源。

**已完成的验证**：

1. `markAIAssistantReady` 仍在内存库可用之后调用（`app.go:3256` 的顺序不变）。
2. `go test ./corelib/bm25/... ./corelib/memory/...`：新增 4 个回归测试全部通过，
   覆盖「读方等到完整索引」「写方不被重建覆盖」两条不变量；`-race` 下两个包均干净。
3. `go build ./corelib/... ./guiapp/... ./MaClawSrv/... ./hub/... ./cmd/...` 通过。
4. `go test ./guiapp -run 'Memory|IMHandler|AssistantReady|Startup'`：命中 119 个用例，
   仅 `TestFileCompanionStartupQuitExitsWithoutWindow` 失败 —— **在未改动的 HEAD 基线上以同样方式失败**
   （该用例依赖包级全局退出控制器，单独运行时必然失败），**与本次改动无关**。
5. `corelib/memory` 全量套件的失败集合与基线**逐条一致**（9 个 `archive.db` 的 Windows TempDir 文件锁 flake，
   基线同样失败）；`TestProductionMemoryWritesUseCorelibHelpers` 属于环境噪声（会扫到其它 agent 的临时目录），
   在基线上是通过的。**零回归。**
6. **已补做**：用两个干净 worktree 做 **A/B 交替重启对照**（17 份启动日志，BEFORE/AFTER 各一侧），
   比对 `[perf] mark=startup-done` / `first-paint` / `interactive` 与 `mem-store step=open-store`
   —— 结果见 **§10**：`startup-done` 中位数 **6.80 s → 4.11 s**，配对 8/8 全部变快，首屏未见系统性变差。

---

### 2.6 第二轮复审：发现并修复了一个真实回归

对 §2.5 的两处改动做了一轮代码复审，发现一个**严重回归**：

**1. 后台 goroutine 里的 panic 会崩掉整个进程。**
`RebuildAsync` 把 `rebuildLocked` 放进了后台 goroutine，而 goroutine 里的未捕获 panic
会直接终止进程。改动前，同样的 panic 会一路冒泡到 `App.startup` 的 `recover`
（`main_wails3.go` 的 `main-window startup panic`），只记一条日志；
改动后它会变成**启动即崩溃**。
修复：goroutine 内 `recover` 并记录带堆栈的日志，索引保留上一代。

**2. 索引在 panic 时会变成半成品。**
`rebuildLocked` 原来边分词边写 `idx.docs`：中途 panic 会留下
「文档为空、`df` 是旧值」的坏索引，而且此时 store 已经发布出去了。
修复：改成先在局部变量里建好新一代，最后一次性换入。
正常路径**逐条不变**；异常路径从「坏索引」变成「保留上一代」。

**3. 顺带修掉的两处小问题**：`bm25Index` 的文档构造抽成共用的 `docsFor`（消除重复代码）；
`Main` 里的 `args[1:]` 加了长度保护。

**4. 给剩余的启动耗时加了分段打点。**
`NewIMMessageHandlerWithRuntime` 现在输出 `[perf] im-handler step=conversation-memory|confirmation-store|construct`，
沿用 `mem-store step=` 的既有做法。这样下一次真实启动就能直接看到
「IM handler 构造剩下的那段时间」到底花在哪，而不用再靠猜。

**5. `Stop()` 语义已核对。** 后台重建**故意不登记**到 `lastRebuildDone`，
所以 `Store.Stop()` 不会等它 —— 它只碰内存里的索引，不碰 backend 与归档。
已核对生产关停路径（`app.go:3946` 之后的 workflow / coding / OpenHuman / 定时任务各自关各自的 store），
**没有任何一步在 `Stop()` 之后查询这个索引**，因此不存在「Stop 之后查询被卡住」的情况。

**6. panic 恢复路径的顺序已逐一核对**（没有自动化用例：无法稳定制造 gse 的 panic）。
`RebuildAsync` 的 defer 注册顺序是 `close(done)` → `Unlock` → `recover`，
LIFO 下 **recover 先于解锁执行**（恢复时锁仍被持有）；
`rebuildLocked` 只在整代分词全部完成后才换入，因此 panic 时旧的一代完好无损。

---

## 3. P2：资产服务器不压缩（实测为负收益 —— 本轮不做）

### 3.1 事实

vendored wails3 的 `asset_fileserver.go:144` 用 `http.ServeContent` 直出，**全链路无 gzip**：

```go
http.ServeContent(rw, req, statInfo.Name(), statInfo.ModTime(), fileSeeker)
```

（`grep` 全仓：assetserver 包内只有 `.gz` 的 MIME 映射，无任何 `Content-Encoding` 写出。）

### 3.2 启动包体闭包（sourcemap 精确计算）

`index.html` 只引用 `index-*.js` + 2 个 CSS；`App` 是 `React.lazy` 但**首屏立即请求**。
静态闭包（含 App chunk 的静态依赖）：

```
   1519.5 KB  App-kNWsk6M0.js
   1129.6 KB  useNotifications-BCE9KuX8.js
    845.6 KB  index-B0KaP8PE.js
    632.2 KB  wails-COVnrzpB.js
    253.0 KB  katex-Dnb2-wCK.js
   1109.4 KB  CSS (katex-1_H5LqzO.css + index-D0BWWOZR.css)

  JS  raw 4.28 MB   gzip 1.23 MB
  CSS raw 1109.4 KB   gzip 161.9 KB
  TOTAL raw 5.36 MB   gzip 1.39 MB
```

即**每次启动传 5.36 MB 原始字节**，gzip 后只需 1.39 MB（省 74%）。

### 3.3 `useNotifications-*.js`（1.13 MB）到底是什么

名称来自 Rollup 的分块命名，**不代表内容**。sourcemap 解码结果：

- `src/components/ai` 下 **92 个模块**
- `node_modules/remark-rehype`（32）、`micromark-core-commonmark/lib`（22）、`property-information/lib`（17）、
  `mdast-util-to-markdown/lib`（12）、`micromark/lib`（9）、`react-markdown/lib`（4）等

即：**整条 Markdown 渲染栈（react-markdown + remark + micromark + mdast）被打进了启动必加载的共享块**。
它被 41 个 chunk 静态依赖（App、AIAssistantPanel、AppsPage、DesktopBotWorkspace…），所以无法单独懒加载。

**安全优化方向**：让 Markdown 渲染栈只在真正需要渲染 Markdown 时才加载。
这需要让 `CodePreviewMarkdown` / `AIAssistantPanel` 等引用方的 markdown 依赖走 `React.lazy` 边界，
属于**结构性重构**，收益大但回归面也大（Markdown 渲染是聊天主路径）。**本轮不建议做。**

### 3.4 复测后的结论：**不做 gzip**（前提不成立）

原先的判断是「每次启动传 5.36 MB 原始字节，gzip 后只要 1.39 MB」。
复测发现这个前提在 Windows 上**不成立**：

- **资产不走 socket**。vendored wails3 在 Windows 上用 `WebResourceRequested` 拦截
  `http://wails.localhost/*`（`third_party/wails3/pkg/application/webview_window_windows.go:2543`），
  响应在**进程内**交给 WebView2：没有网络往返，也没有带宽问题。
- **实测服务端成本**（`guiapp/frontend/dist` 全部 155 个 js/css/html，合计 14.92 MB）：

```
copy-only（读出再丢弃）      =    4 ms
gzip level=1（BestSpeed）    =  121 ms   (4.98 MB, 33.4%)
gzip level=-1（默认）        =  296 ms   (4.18 MB, 28.0%)
```

  按启动闭包 5.36 MB 折算：**gzip 要花约 43 ms CPU，而它省下的服务端拷贝只有约 1.4 ms**；
  浏览器侧还要再付一次解压。

  需要说清楚口径：上面的 4 ms 是**服务端读出再丢弃**的成本，
  **WebView2 跨进程投递这部分没有单独测**——它既可能让 gzip 有一点净赚，
  也可能被「43 ms 压缩 + 浏览器解压」吃掉。**所以这里能确定的是「gzip 不是免费的」，
  不能确定的是「它一定更慢」**；而要把这个不确定变成确定，需要一次带首屏打点的真实重启。
- 首屏的**整个**资产阶段实测只有约 100–200 ms（`html-ready` 773–852 ms → `first-paint` 893–1024 ms），
  gzip 能省下的那点时间连回本都做不到。

**结论：本轮不做 gzip。** 真正的启动杠杆在前端**少解析 JS**，而不是少传字节。
若将来前端改为远程分发（而非内嵌 FS），再重新评估；届时下面这四处冲突也要一并处理：

1. `fileCompanionBootMiddleware` 会 `header.Del("Content-Length")` 并重写 HTML body。
   gzip 包装层若在**外层**会与其 `Content-Length` 处理冲突；
   **gzip 层应放在最内层（紧贴 `next`）**，或显式跳过 HTML 路径。
2. `noStoreAssetMiddleware` 对 `/assets/` 下带哈希的文件设了 `immutable` 缓存 —— 压缩后必须保持该头不变。
3. `http.ServeContent` 自带 `Content-Length` 与 Range 支持；gzip 后必须删掉 `Content-Length` 并处理 Range 请求。
4. Chromium 对被拦截的自定义 scheme 请求未必带 `Accept-Encoding: gzip` —— 那样 gzip 层直接是空操作。

---

## 4. P3：Hub 轮询未按可见性暂停（收益中，功能风险中 —— 本轮不改）

### 4.1 事实

`maclaw.log` 中 `stage=gui.hub` 共 5428 条，窗口 217.7 分钟 → **24.9 次/分钟**：

| 端点 | 次数 | 次/分钟 | 平均耗时 | 最大耗时 |
|------|------|--------|---------|---------|
| /api/v1/bots/feed | 913 | 4.19 | 30 ms | 1509 ms |
| /api/v1/bots/cross-notes | 912 | 4.19 | 319 ms | 8383 ms |
| /api/v1/bots/main/inbox | 857 | 3.94 | 31 ms | 1878 ms |
| /api/v1/bots/said | 800 | 3.67 | 87 ms | 3311 ms |
| /api/v1/bots/assignments | 800 | 3.67 | 54 ms | 2085 ms |
| /api/v1/bots/pending | 256 | 1.18 | 365 ms | 4188 ms |
| /api/v1/bots/conversation?...wait=20 | 521 | 2.39 | **19.9 s** | 23.1 s |

驱动方已定位：

- `feed` / `cross-notes`：`DesktopBotWorkspace.tsx:9227-9269`，**每次轮询结束后再 setTimeout 4 s**（自调度，不是固定频率）。
- `said` / `assignments`：`components/bots/collab/useBotCollab.ts:11-45`，`COLLAB_POLL_MS = 5000` 固定间隔。
- `pending`：`App.tsx:393/409` 的 `PullDesktopBotDeliveries`（bots 页 20 s，其它页 60 s）。

### 4.2 为什么本轮不建议改

这些轮询的**新鲜度就是功能**。仓库已有 `utils/visibleInterval.ts`（页面隐藏时暂停），
但 `useBotCollab` 用的是裸 `setInterval`，`DesktopBotWorkspace` 的 cross-notes 循环也没有可见性门控。

改轮询频率/暂停策略 = **改变功能行为**（消息可能晚到、房间消息可能不刷新）。这与「不能影响现有功能」直接冲突。

**建议**：先由产品确认「页面隐藏时是否允许暂停轮询」。若允许，则是一个**收益明确、行为变化可被解释**的改动。
另外 `conversation?after=...&wait=20` 是 **long-poll**（每次约 20 s 服务端挂起），**不是**轮询过密，不应调整。

---

## 5. P4：启动 CSS 1.08 MB（收益中，功能风险高 —— 不建议动）

- `src/App.css` 由 `scripts/assemble-app-css.mjs` 按 `src/styles/app-css.manifest.json` 拼装 19 个分片。
- 最大的三块：`110-mc-app-shell.css` 412 KB、`90-im-channels-markdown.css` 183 KB、`100-pet-store-mc.css` 109 KB。
- 产物 `index-D0BWWOZR.css` = 1.08 MB，gzip 后 162 KB，**已在启动路径**。

拆分会**改变 CSS 层叠顺序**，而 manifest 顺序正是仓库用测试（`themeSchemesCss.test.ts`）钉死的契约。
属于高风险改动，**本轮不动**。若要做，必须先给层叠顺序加快照测试。

---

## 6. P5：稳态长任务 416 / 458 ms（未归因，需继续取证）

`maclaw.log` 中的独立长任务样本：

```
{ at:  223353, value: 284 }   { at: 2311046, value: 256 }
{ at:     642, value: 276 }   { at: 2898018, value: 416 }
{ at: 2933059, value: 458 }
```

其中 `at` 是渲染器时钟的毫秒偏移。416/458 ms 两条出现在 `at` 约 2.9M ms（约 48 分钟后）。
把 `ts` 与 `maclaw.log` 相邻行对齐后，只能看到**同期确有 Hub 轮询突发**（`cross-notes` 1281 ms、`pending` 1072 ms），
**但这是时间相关，不是因果**。渲染器侧 `longtask` 事件只带时长与偏移，**不带调用栈**。

**下一步取证建议**（不改代码即可做）：

1. 在 `perfReporting.ts` 的 `startLongTaskSampling` 里补充记录 `longtask` 的 attribution
   （Chromium 提供 `PerformanceLongAnimationFrameTiming` / `interactionId`），把长任务与具体交互/事件对上。
2. 或临时用 `MACLAW_HEAP_PROFILE=1` + DevTools Performance profile 复现。

在拿到归因之前，**不建议**对长任务做「优化」——那会是在猜。

---

## 7. 其它观察（非本次重点，供参考）

- **DOM 规模**：`app-mounted` 2746 节点，稳定态 2746–3002。规模正常，暂无证据指向 DOM 过大。
- **JS 堆**：`renderer-memory` 每分钟采样均为 `value: 6`（MB）。Chromium 对 `performance.memory` 做了量化，
  该值**不足以证明内存健康**，只是无异常信号。
- **后端常驻内存**：`MaClaw_amd64` working set **2.07 GB**。其中包含 609 MB 的
  `Qwen3-Embedding-0.6B-Q8_0.gguf`（`app.go:1489` 后台加载），
  以及 gse 词典 + BM25 索引的约 211 MB。**不是泄漏**，但低端机上是实打实的压力。
- **CPU**：空闲 30s 采样，后端 1.77% 单核，WebView2 合计 3.13% 单核 —— **均不构成热点**。

---

## 8. 落地顺序（1–2 已实施并复审，3 不做，4–5 待办）

1. **✅ P1 方案 C（词典预热提前到进程最早期）**：`main_wails3.go` 在 `app := NewApp()` 之前
   `bm25.PrewarmDict()`。**不隐藏任何东西，只是把串行变并行。**
2. **✅ P1 方案 B'（BM25 建索引移出启动路径）**：`Index.RebuildAsync` + 构造期
   `rebuildDerivedIndexesAtStartupLocked`（后台构建 + **发布前抢锁**）。
   `open-store` 2.24–3.51 s → **41 ms**，索引内容逐条一致。
   第二轮复审修掉了「后台 panic 崩进程」和「半成品索引」两个问题（§2.6）。
3. **❌ P2（gzip）不做**：实测进程内投递，gzip 的 ~43 ms CPU 换不到时间（§3.4）。
4. **P3 先要产品决策**（页面隐藏时是否允许暂停轮询），再动。
5. **P4 / P5 先补取证**，不盲改。
6. **前端真正的杠杆是「少解析 JS」**（§3.3：整条 Markdown 栈进了启动块）。
   属于结构性重构、回归面大，本轮不做，但这是下一轮最值得投入的方向。

**已完成（真实重启 A/B 对照，17 份启动日志）**：结果见 **§10**。
`startup-done` 中位数 **6.80 s → 4.11 s**，配对 8/8 全部变快；首屏 `first-paint` 无系统性变差。
新加的 `[perf] im-handler step=...` 打点指出**剩余耗时转移到了 IM handler 构造**：
`ensureIMHandler build+wire` 合计中位数 **5.73 s → 3.01 s** —— 索引构建本身已不在关键路径上，
但「等索引可用」这一段仍在（语义未改，见 §10.4）。

**本次改动的文件清单**：

| 文件 | 改动 |
|------|------|
| `guiapp/main_wails3.go` | 进程最早期预热 gse 词典（`--quit` 路径除外） |
| `guiapp/app.go` | 仅注释更新（`app.go:3168` 的预热保留，覆盖不经 `Main` 的入口） |
| `guiapp/im_handler_wiring.go` | 新增 `[perf] im-handler step=...` 分段打点（仅日志，无行为变化） |
| `corelib/bm25/bm25.go` | 新增 `Index.RebuildAsync`（后台重建 + 发布前抢锁 + panic 恢复）；`rebuildLocked` 改为整代换入 |
| `corelib/memory/bm25.go` | 新增 `bm25Index.rebuildAsync` 与共用的 `docsFor` |
| `corelib/memory/store.go` | 拆分 `rebuildDerivedIndexesLocked`，新增 `rebuildDerivedIndexesAtStartupLocked`；构造期改用它 |
| `corelib/memory/store_factory.go` | 同上（SQLite 构造路径） |
| `corelib/bm25/bm25_async_test.go` | 新增 2 个回归测试 |
| `corelib/memory/store_async_startup_test.go` | 新增 2 个回归测试 |

**不建议做的**：

- **P1 方案 A（把内存库整体挪到后台）**：`remote_hub_client.go:249-256` 已记录该方向被否决的历史结论
  （`IsAIAssistantReady` 会把未就绪客户端报成 not-ready，藏到后台会引入就绪竞态）。
- **拆 CSS（P4）**：会破坏 `app-css.manifest.json` 钉死的层叠顺序契约。
- **改轮询频率（P3）**：轮询新鲜度就是功能本身。

## 9. 本次调查未做的事

- 没有在低端机（用户报告的老 Win10）上复测；本机绝对数值会低估那台机器的痛楚。
- 没有为 P5 长任务定位到具体代码。
- **没有实现 P2 gzip**：复测发现前提不成立（§3.4），做它只会更慢。
- 没有动 P3 / P4（前者需要产品决策，后者会破坏 CSS 层叠顺序契约）。

### 9.1 验证结论（零回归）

每一类失败都做了**同条件基线对照**（在 `git worktree` 里检出未改动的 HEAD，
必要时复制同一份 `dist`），失败集合逐条一致：

| 失败 | 归属 |
|------|------|
| 8 个 `TestScrollSessionManager_*` + `TestStoreSemanticRecallDebugForProjectUsesProjectScope` | **既有**：Windows TempDir 清理时 `archive.db` 被占用（AGENTS.md 已记录该类 flake），基线同样失败 |
| `TestProductionMemoryWritesUseCorelibHelpers` | **环境噪声**：它遍历整个仓库根目录，把 `.worktrees/`、`.agent_tmp/`、`.diag/`、`.tmp/` 下其它 agent 的 scratch 副本一并纳入检查；报告的违规路径**全部**在上述目录里，主仓库树零违规，基线上通过 |
| `TestFileCompanionExportChatPDFRendersMath` | **既有/环境**：在未改动的 HEAD + 同一份 `dist` 上以完全相同的方式失败 |
| guiapp 定向套件里出现的 `--- FAIL` 行 | 来自测试自己派生的 helper 子进程（它用同样的 `-run` 再跑一遍），父包结果是 `ok` |

通过项：`go build ./corelib/... ./guiapp/... ./MaClawSrv/... ./hub/... ./cmd/...`；
`go vet ./corelib/bm25 ./corelib/memory`；`go test -race` 下 `corelib/bm25`、`corelib/memory` 干净；
新增 4 个回归测试全绿；`corelib/bm25` 全量套件 `ok`。
完整 `go test ./guiapp`（`-timeout 40m`，约 14,000 个用例）在**实现阶段**跑过一次，结果 `ok`；
本轮只新增了一行日志打点（`corelib/bm25`，≥50 ms 才打），未改动任何行为，未重跑该包。

---

## 10. 端到端实测：A/B 交替重启对照（2026-12-08 17:38–18:05）

### 10.1 为什么必须搭 A/B，而不是拿旧日志比

改完代码之后，报告里只剩「估算收益」，因为手头只有**同一份代码在不同时间的启动日志**，
而那段时间本机还有别的任务在跑（CPU 29%），噪声大到分不清差异来自代码还是负载。
所以本轮搭了一套受控对照：

| | BEFORE | AFTER |
|---|--------|-------|
| 代码 | `0e89db65`（= `59cb3a91^`，优化前） | `ab404730`（含优化） |
| 前端产物 | **同一份** `guiapp/frontend/dist` 快照：451 文件 / 21,632,593 字节，逐文件 SHA-256 集合完全相同 | 同左 |
| 构建参数 | `-tags wails3,desktop,production -ldflags "-s -w -H windowsgui -X main.version=8.6.0.12869"` | 同左 |
| 打点 | `mem-store step=` / `im-handler step=` / `ensureIMHandler build=/wire=`（两边一致） | 同左 |

两个 worktree 都建在仓库内 `.worktrees/` 下（`git worktree add --detach`）。
**两侧的唯一差异就是本次优化本身**：`0e89db65 → ab404730` 的 Go 差异文件共 10 个 ——
6 个生产文件（本次优化）+ 3 个本次新增的回归测试 + 1 个并发分支带进来的
`guiapp/bubao_route_test.go`（**纯测试文件，不进二进制**）。

> 说明：`[bm25] background rebuild done` 这一行**只有 AFTER 侧有**（优化前没有 `RebuildAsync`），
> 它只用于解释机制，**不参与统计**；统计只用两侧都有的公共指标。

### 10.2 测量方法

- 每次启动都按 `~/.maclaw/logs/maclaw.log` 的**字节偏移**切出本次启动的日志片
  （该日志是追加写；用 `Select-String` 跨启动抓取会把不同次启动的行混在一起 —— 踩过这个坑）。
- 退出走应用自带的 `--quit` 协议，保证下一轮不残留进程。
- A/B **交替**进行（BEFORE、AFTER、BEFORE、AFTER……），共 **17 份可分析的启动日志**
  （BEFORE 9 份 + AFTER 8 份）。
- 两侧的**第一跑**（换了 dist 之后）都会因为 **WebView2 资产缓存指纹变化、缓存全失效**而偏慢：
  AFTER 侧的 run1 **没有留下日志切片**（那一跑的切片未保留），因此 AFTER 的统计只含 run2–run9 共 8 份；
  BEFORE 侧的 run1 留有切片并**计入**它的中位数 —— 这个不对称让 AFTER 的数字更保守。
- **反向顺序对照**：第 8/9 轮故意**先跑 BEFORE 再跑 AFTER**，用来排除「后跑者吃亏」的顺序效应。
- 逐轮原始打点已落盘为 `docs/perf-startup-ab-2026-12-08.csv`（每行一次启动），便于复核与再统计。

### 10.3 结果（每格 = 一次启动）

| 指标 | AFTER (n=8) | BEFORE (n=9) |
|------|--------------|--------------|
| `startup-done` 中位数 | **4.105 s** | 6.799 s |
| `startup-done` 范围 | 3.677–4.812 s | 5.293–11.972 s |
| `open-store` 中位数 | **100 ms** | 3.661 s |
| `open-store` 范围 | 69–239 ms | 2.319–5.230 s |
| `first-paint` 中位数 | 747 ms | 754 ms |
| `first-paint` 范围 | 649–981 ms | 579–3,163 ms |
| `interactive` 中位数 | 1.516 s | 1.489 s |
| `interactive` 范围 | 1.373–1.924 s | 1.151–4.458 s |
| 词典加载中位数 | 3.081 s | 3.278 s |

**配对比较**（同序号、相邻启动，delta = BEFORE − AFTER，正数 = AFTER 更快）：

| 轮次 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 |
|------|---|---|---|---|---|---|---|---|
| `startup-done` delta | +1.36 s | +2.49 s | +3.08 s | +4.27 s | +6.53 s | +7.34 s | +3.86 s | +2.59 s |
| `first-paint` delta | −80 ms | +49 ms | −35 ms | +173 ms | +92 ms | +2445 ms | −227 ms | +46 ms |
| `interactive` delta | −623 ms | +12 ms | −40 ms | +11 ms | +116 ms | +2976 ms | +8 ms | −45 ms |

- `startup-done`：**8/8 全部为正** —— AFTER 每一对都更快。
- `open-store`：8/8 全部为正（+2.64 … +5.15 s）。
- `first-paint`：中位数 **+48 ms**（AFTER 略慢）；8 对里有 6 对的差值在 **±180 ms** 以内。
  唯一明显为正的是 run7（+2445 ms）—— 那一轮 BEFORE 自己的 `first-paint` 是 3.163 s 的离群值；
  唯一明显为负的是 run8（−227 ms，AFTER 0.981 s vs BEFORE 0.754 s）。
- `interactive`：配对中位数 **+10 ms**，两侧基本重合。
- **反向顺序对照**（run8/run9 先 BEFORE 后 AFTER）：BEFORE 8.046 s / 6.695 s，AFTER 4.19 s / 4.108 s。

### 10.4 机制核对（日志实证，不是推测）

- AFTER：`open-store` 只剩 **69–239 ms**；`[bm25] background rebuild done err=none docs=231`
  出现在 `startup-done` **之前**（8/8 次都提前 0.3–0.8 s）——
  索引确实是后台建的，且在启动完成前已经就位。
- AFTER 的**代价转移到了「等索引」**：`ensureIMHandler build+wire` 合计中位数 **3.01 s**
  （BEFORE 5.73 s）。其中 `build` 只有 11–123 ms（handler 本身变便宜了），
  `wire` 2.8–3.8 s —— 这一段在等后台重建出来的**完整索引**。
- BEFORE 侧 `ensureIMHandler build+wire` 合计中位数 5.73 s，其中 run2 的 `build` 本身就有 2.43 s；
  词典加载 2.557 s、`open-store` 2.876 s 全在关键路径上。
- 因此：**端到端改善幅度（−2.69 s）小于 `open-store` 单独的改善幅度（−3.56 s）** ——
  差值正是「构造不再阻塞，但仍在等同一份索引」。
  **读方必须拿到完整索引**是既有契约，本轮**没有**改这个语义。

### 10.5 首屏「没有变差」的判定口径（保守表述）

- `first-paint` 两侧中位数 754 ms（BEFORE）vs 747 ms（AFTER），配对差值中位数 **+48 ms**；
  `interactive` 配对中位数 **+10 ms**。
- 单轮差值里有三条离群值，方向相反：**run7 的 `first-paint` +2445 ms 与 `interactive` +2976 ms**
  （那一轮 BEFORE 自己慢：3.163 s / 4.458 s），**run2 的 `interactive` −623 ms**
  （那一轮 AFTER 自己慢：1.924 s，是 AFTER 侧 `interactive` 的最大值）。
  去掉这几条离群值，其余单轮差值都在 **±180 ms** 内。
- 结论：**没有可辨识的系统性变差**；但**也不能声称首屏更快** ——
  在 ~200 ms 以内，本实验**排除不了**轻微变慢。

### 10.6 附带发现：负载敏感度下降

BEFORE 随轮次退化（5.29 s → 11.97 s），而当时本机有并发任务（CPU 29%）；
AFTER 在**同样负载**下仍稳定在 **3.68–4.81 s**。
原因很直接：优化前那段是**同步分词**（吃满 CPU、且和 WebView2 引导抢核），
优化后它变成后台任务，主线程只等结果。
**不把它写成「耗时减半」**：收益大小取决于当时的机器负载。

### 10.7 最终交付的运行构建

优化后的代码构建成正式产物并跑起来：

- 二进制：`dist\MaClaw_amd64.exe`（174,677,504 字节，`FileVersion 8.6.0.12869`，与仓库 `build_number` 一致），
  构建自 `main@d36ff7e8`（含 `59cb3a91` 的优化与本报告的全部提交），构建参数与 A/B 两侧完全相同；
  嵌入的前端是**当前工作区的前端构建**（452 文件 / 22,239,922 字节，`index.html` 的 4 处引用全部可解析）——
  即 A/B 之后并行分支又产出的一版前端。**这版前端没有参与 A/B**（A/B 两侧用的是同一份 451 文件快照）。
- 旧实例用 `--quit` 协议优雅退出（`[exit-lifecycle] desktop shutdown complete`），替换二进制后重启；
  **运行中的实例就是这份 `main@d36ff7e8` 构建**。
- 换二进制后连续 3 次启动（同一份二进制）：

| | `first-paint` | `open-store` | `interactive` | `startup-done` |
|---|---|---|---|---|
| 第 1 次（换二进制） | 547 ms | 124 ms | 1.188 s | 3.183 s |
| 第 2 次 | 593 ms | 45 ms | 1.286 s | 3.121 s |
| 第 3 次 | 546 ms | 67 ms | 1.211 s | 3.187 s |

  稳态 `startup-done` **3.12–3.19 s**，与 AFTER 的 A/B 中位数（4.105 s）一致甚至更好
  —— 这台机器此刻比 A/B 期间更空闲。
- 更早一版安装（`main@2e87ddde` + 451 文件前端快照）的 3 次热启动是
  `startup-done` 4.112 / 3.538 / 2.957 s，与上表同一量级。
- 新二进制**已经带上**本轮新增的诊断打点：`[bm25] background rebuild done err=none docs=231 took=2.8s`
  稳定出现在 `startup-done` 之前 0.3–0.4 s；空 store 的重建耗时 <50 ms 因此不打，
  测试输出不再被淹没（这正是打点加阈值的原因）。

### 10.8 本轮新增的代码改动

只有一行日志打点（`corelib/bm25/bm25.go`）：后台重建完成后打
`[bm25] background rebuild done err=none docs=N took=…`，且**只在耗时 ≥ 50 ms 时才打**
（否则每个空 store 重建都会打一行，测试输出会被淹没 —— 实测踩过）。
它不改变任何行为，只让「索引在后台建完了没有」可观测。

