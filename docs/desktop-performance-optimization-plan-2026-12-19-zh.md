# MaClaw 桌面端性能优化方案（2026-12-19）

> Review 对象：桌面 GUI（guiapp Go 后端 + guiapp/frontend React 前端，Wails3/WebView2）。
> Hub / MaClawSrv 另有专项文档（docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md），本方案不重复。
> 所有基线数字均为 2026-12-19 在本机实测（运行实例：TigerClaw.exe 8.8.0.12981，本机品牌构建，与当前工作区源码的对应关系未核对；PID 20384），测量方法见附录 A。
>
> **更正（同日 17:50）**：下文标为「空闲」的采样实际是在**后台编码子代理轮次运行期间**采集的（任务 16:19:48 开始，17:43 已到 iteration 887，17:49 仍活跃）——应用当时并不空闲。新发现与已落地的诊断见 §6；真正的空闲复测须等轮次结束后进行。

## 0. 结论摘要

1. **长编码轮次期间主窗口渲染进程主线程饱和，这是当前最大的 CPU 问题。** 两次 15 秒窗口（轮次进行中）：两个 WebView2 渲染进程合计烧掉 21.4s / 25.1s CPU（约 1.4–1.7 个核），Go 后端仅 0.83s / 0.09s。应用自带报告证实：主窗口每分钟 34–69 个 long task、主线程工作量 40–60 秒、单条最长 10.9 秒、fps 掉到 1；同期转录渲染窗口工作正常（仅挂载 5 条消息）。
2. **内存：Go 进程 Private 1.73GB / WS 2.40GB 是最大单项常驻；渲染进程在编码轮次期间也持续变大。** 约 22 分钟内（轮次进行中）进程树 WS 从 3633MB 涨到 4313MB，其中渲染进程 2824 从 260MB 涨到 659MB（约 20MB/分钟），40644 从 361MB 涨到 529MB；主窗口 dom_nodes 同步以 +500–1000/分钟增长。泄漏点尚未定位，已加 dom_regions 诊断（§6）。
3. **启动到可交互 8.24s**，长尾是环境检查（约 7.45s）；first-paint 878ms 健康，瓶颈不在前端加载。
4. **消息本地预处理已经很快**（im_pre_execution 2ms、entry_context 约 1ms）——2026-05 文档记录的首字 47s 问题已修复；剩余首字延迟主要来自 LLM 网络与供应商。
5. **磁盘占用约 47GB**，其中 data/exclusive 一项 40.5GB，且未被现有系统清理机制覆盖。
6. **前端构建体积是有意设计但可压缩**：主 JS 1.74MB + 主 CSS 1.23MB（49,306 行生成文件）；mermaid/cytoscape/wardley/katex 等重库已拆为懒加载 chunk。

## 1. 实测基线（2026-12-19，本机）

### 1.1 进程树内存（TigerClaw PID 20384 及全部后代，共 16 进程）

| 进程 | WS | Private | 线程 | 累计 CPU | 说明 |
|---|---|---|---|---|---|
| TigerClaw.exe（Go 后端，主进程） | 2399.5 MB | 1728.4 MB | 39 | 68.5s | 最大常驻项 |
| msedgewebview2 40644 | 361.2 MB | 207.0 MB | 30 | 25.9s | 渲染进程 |
| msedgewebview2 2824 | 259.6 MB | 182.5 MB | 29 | 2.5s | 渲染进程 |
| msedgewebview2 43108 | 188.9 MB | 61.2 MB | 34 | 49.2s | 渲染进程（空闲 CPU 最高） |
| msedgewebview2 38696 | 149.2 MB | 41.1 MB | 67 | 3.6s | 浏览器进程 |
| node.exe ×2 | 58.0 + 36.8 MB | — | 13×2 | 约 0 | 附属进程（身份待确认） |
| 其余渲染进程 ×4 | 各 13–41 MB | — | — | 约 0 | |
| maclaw-uia-sidecar | 33.5 MB | 23.3 MB | 11 | 0.2s | |
| **合计** | **3633.3 MB** | **2345.9 MB** | **307** | **151.1s** | |

另：独立的 maclaw-data-srv 进程 WS 仅 9.9MB、CPU 0，不构成负担。

**增长快照（约 22 分钟后复测，同一实例）**：树 WS 3633→4313MB（进程数 16→14）；渲染进程 2824：260→659MB（Private 592MB）；40644：361→529MB；29252：26→95MB；累计 CPU：43108 49→406s、40644 26→228s、Go 后端 68→83s。

观察：Go 进程 WS(2399.5) − Private(1728.4) 约 671MB 差值，与 mmap 模型权重量级吻合（Qwen3-Embedding-0.6B-Q8 609.5MB + sensevoice 242.4MB；corelib/embedding 的 gemma 路径明确用 mmap 持有 Q8 权重）。**若成立，WS 中相当一部分是可回收的文件映射页；真正的常驻压力看 Private 1.73GB。**此为假设，需堆剖析证实（见 P2）。

### 1.2 CPU 归因（15 秒窗口；⚠ 两次均在后台编码轮次进行中采集，非空闲）

| 进程 | 15s 内 CPU | 折合 |
|---|---|---|
| msedgewebview2 43108（渲染） | 12.89s | 约 86% 单核 |
| msedgewebview2 40644（渲染） | 7.11s | 约 47% 单核 |
| TigerClaw.exe（Go 后端） | 0.83s | 约 5.5% |
| 其余全部 | 约 0.36s | — |
| **合计** | **21.39s** | **约 1.4 核** |

同期 20 秒窗口 WS 从 3763MB 增至 3800MB（+36.5MB）：空闲期内存仍在增长。

**第二次窗口（约 22 分钟后，启动预热/系统清理均已结束）**：合计 25.05s/15s——43108 = 16.36s（超过单核）、40644 = 8.47s、Go 后端 = 0.09s。两次实测一致且更热，配合累计 CPU 的增长（§1.1 快照），确认是与预热无关的持续消耗。

**渲染器健康（同期，应用自带报告）**：主窗口 longtask 每分钟 34–69 个、主线程工作量合计 40–60 秒、单条最长 10.9s；fps 突发采样掉到 1（采样窗被拉长到 8.4s，说明主线程阻塞）；dom_nodes 42,917→44,889（+500–1000/分钟）。而转录渲染窗口工作正常（ai-scroll msgs:5）、编码时间线有 300 条上限、进度消息有 capLiveProgressMessages 上限、每 flush 的 collapse 函数为轻量 O(n)——DOM 增长源尚未定位（§6）。

### 1.3 启动时间线（maclaw.log，16:19:33 起）

- startup-done = 3.874s；html-ready = 777ms；react-ready = 809ms；dom-ready = 787ms；first-paint = 878ms；**interactive = 8.24s**
- env-check-done 指标值 = 7454ms —— interactive 被环境检查卡到约 7.4s
- app-mounted 时 DOM 仅 91 节点；启动后约 22s 才触发 computer-use warmup（后台，不抢首屏）

### 1.4 消息处理链路（16:19:48 实测一条消息）

- im_pre_execution elapsed = 2ms（preflight 1.0ms，entry_context 999.6µs）——本地预处理不构成瓶颈。

### 1.5 磁盘占用（~/.maclaw，合计约 47GB）

| 目录 | 大小 | 备注 |
|---|---|---|
| data/exclusive | **40500 MB** | 任务专属工作目录（含 13 份 84MB ONNX 模型等）；**未被系统清理覆盖** |
| data/tinytex | 693 MB | |
| data/tools | 555 MB | |
| data/cache | 378 MB | |
| data/sessions | 266 MB | |
| data/tool_results | 255 MB | |
| data/tasks | 240 MB | |
| data/session-transcripts | 181 MB | |
| data/audit | 103 MB | |
| models | 1389 MB | Qwen3-Embedding 609MB、sensevoice 242MB |
| python | 865 MB | |
| browser-profile + browser-debug-profile | 426 MB | |
| cache | 164 MB | |
| workspace | 175 MB | |
| semantic-routing | 134 MB | |
| logs | 44 MB | |

### 1.6 前端构建产物（guiapp/frontend/dist：453 文件 / 21.9MB）

- 主 JS App-*.js 1737KB —— vite.config 注释明确为**有意单主 chunk**（react + 编辑器 + 图表栈），告警线 2500KB
- 主 CSS index-*.css 1225KB —— 由 49,306 行的生成文件 App.css 打包而来（含各主题 scheme 块）
- 懒加载 chunk 正常存在：AIAssistantPanel 1058KB、DesktopBotWorkspace 612KB、mermaid 593KB、wardley 483KB、cytoscape 432KB；设置面板经 appLazyComponents.ts 全部 lazy
- 启动视频 maclaw-open.mp4 573KB

## 2. 已完成的优化（本方案不重复立项）

以下均有代码/文档证据，避免重复建设：

- **流式渲染 O(n²) 修复**：StreamLane 去重、80ms flush、300 条时间线帽、messages 不入 React state（AGENTS.md「WebView renderer OOM」节）。
- **OOPIF h264 内存增长修复**：DesktopBotH264Player 文档内实现 + 隐藏 60s 卸载 iframe（同节）。
- **空闲内存释放**：guiapp/app_memory_idle.go（空闲 10 分钟触发 ReleaseMemory）；MACLAW_GO_MEMLIMIT_MB 软堆帽；guiapp/perf_probe_windows.go 90s 采样 + 单窗口 >128MB 增长按 PID dump；前端 perfReporting.ts（js-heap/dom_nodes 每 60s、fps 采样）。
- **启动阻塞修复**：docs/gui-startup-optimization-plan.md（2026-05，53.8s 卡死 / 首字 47s）——今日实测 entry_context 约 1ms，表明已落地。
- **本地推理 CPU 预算**：docs/local-inference-cpu-optimization.md——embedding 线程数拐点（4 线程）、Vulkan GPU 门控、pooled head 复用 Layer 2 前向均已调优。

## 3. 问题清单与优化方案

优先级按影响面与证据强度排列。每项含证据、动作、验证。

### P1【CPU·高】长编码轮次期间主窗口渲染进程主线程饱和

**证据**：1.2 节两次归因表与同期渲染器健康数据。后台编码轮次进行中，主窗口每分钟 34–69 个 long task、主线程工作量 40–60 秒、单条最长 10.9s、fps 掉到 1、dom_nodes +500–1000/分钟；Go 后端同期几乎安静（0.09–0.83s/15s）。增长源尚未定位：转录渲染窗口（msgs:5）、编码时间线 300 条上限、进度消息上限、collapse 函数（轻量 O(n)）均已排除。

**动作**：
1. **定位 DOM 增长源**（诊断已落地，见 §6）：重建前端并重启后跑一个编码轮次，maclaw.log 的 renderer-memory 行带 dom_regions 字段（各区域节点数，沿最重路径下钻 5 层）；对比相邻两次报告找出增长子树，再对症处理（对该子树虚拟化/折叠，或降低每 flush 的重渲染范围）。
2. **渲染进程↔窗口对应**：逐一关闭宠物窗/伴读窗/浮动窗复测 1.2 节脚本，把 43108/40644/2824 对应到窗口；仓库已有 tools/cursorprobe。2824（659MB、低 CPU）不得无证据认领。
3. **次要：常驻动画/轮询审计**：前端 473 处 setInterval/setTimeout、25+ 个 infinite 动画、标题宠物时钟以布局框而非可见性停走（BubaoTitlePet.tsx:617 注释）。门控常驻动画于 hidden/失焦；无条件轮询改用 startVisibleInterval（utils/visibleInterval.ts）。
4. **视频解码**：确认启动视频首次播放后（循环虽静音）元素在隐藏时停止解码。

**预期目标**：编码轮次期间主窗口渲染进程 CPU 降到与流式更新相称的水平（定位后设定具体目标）；原「空闲 <10% 单核」目标改为轮次结束后复测空闲窗口再定。
**风险**：低-中。动画门控有回归测试需补用例；渲染路径改动须过 vitest 与 ui-guards。
**验证**：附录 A 脚本前后对比 + perfReporting 的 fps/longtasks/dom_regions 报告。

### P2【内存·高】Go 进程 Private 1.73GB，构成未知

**证据**：1.1 节。WS−Private 差约 671MB 与 mmap 模型权重量级吻合（假设，待证）。候选常驻项：embedding 量化 arena、会话/消息缓冲（AGENTS.md 已记载 agent loop 缓冲数小时后仍抬高 RSS）、semantic-routing 索引（磁盘 134MB，加载后内存占用未知）、工具/技能注册表、sqlite 页缓存、codegraph 进程内引擎、两个 node 附属进程。

**动作**：
1. **堆剖析先行**：在运行实例上开 MACLAW_HEAP_PROFILE 抓 heap dump，对比 live heap 与 Private 1.73GB 的差值，列出 Top 分配者。没有这一步，后续所有内存改动都是盲改。
2. 依剖析结果对症处理：会话/消息保留上限、每轮缓冲及时释放、确认模型权重确为 mmap 未复制进堆。
3. **默认 GOMEMLIMIT**：目前仅环境变量生效；建议在 8GB 以上内存机器上默认约 2GB 软帽（保留 MACLAW_GO_MEMLIMIT_MB 覆盖语义），让 GC 更早回收而非让堆向默认目标翻倍。
4. 扩大空闲释放范围：现有 loop 只覆盖 GC 垃圾与 scratch arena，把各缓存（semantic-routing、工具索引）纳入空闲释放清单。

**预期目标**：剖析后设定（先测 live heap，再定目标；不预设百分比）。
**风险**：中。软堆帽会影响 coding 轮峰值分配，需 soak 验证（24h 空闲 + 一轮重度编码）。
**验证**：heap profile diff；WS/Private 曲线；[perf] self_mem_mb 采样。

### P3【内存·中】WebView2 树约 1.06GB、8 个渲染进程

**证据**：1.1 节进程表与增长快照。渲染进程 2824 在约 22 分钟内 WS 260→659MB（约 20MB/分钟），与 AGENTS.md 记载的既往渲染进程内存爬升模式类似，疑似泄漏。主窗、文件伴读共用同一 bundle，另有宠物/浮动/skydive 窗口；每个窗口一个渲染进程。两个 node 附属进程（58+37MB）身份未明（CommandLine 查询为空）。

**动作**：
1. **优先定位渲染进程 2824 的内存增长**（约 20MB/分钟）：确认其对应窗口，观察 DOM/分离节点是否随时间增长；若复现既往爬升模式，按 AGENTS.md OOM 节的排查路径处理。
2. 窗口生命周期审计：不用的窗口销毁而非隐藏；确认隐藏窗口不保留渲染进程；文件伴读关闭后是否真正释放。
3. 确认两个 node 附属进程的退出时机（任务结束即退，不常驻）。
4. 每窗口 DOM 规模核查（主窗已有 dom_nodes 报告，其他窗口没有）。

**验证**：进程树计数与 WS 合计前后对比。

### P4【响应·高】启动 interactive 8.24s，env-check 长尾约 7.45s

**证据**：1.3 节。interactive 被 env-check-done 门控到 7.45s；前端本身 878ms 已 first-paint。

**动作**：
1. **给 env-check 加分步计时**（bootlog 已有 step 计时模板，形如 [initCoreInfra] step=... took=... at=...），找出最慢子项。
2. 独立检查并行化；**缓存上次验证结果**（结合组件 mtime / 配置哈希），重启时先信任缓存放行、后台再复核，不一致才提示。
3. 产品取舍（需确认）：是否允许 env-check 完成前工作台即可交互（降级模式 + 状态提示），还是维持现状。当前品牌 splash 视频播到 env-check-done，若提前放行需同步调整 splash 收尾逻辑（hideBootSplash 时钟交接契约）。

**预期目标**：interactive 5s 以内（并行 + 缓存生效时）。
**风险**：低-中。降级模式需要明确 UI 提示，避免环境未就绪就干活。

### P5【磁盘·中】40.5GB exclusive 未被清理覆盖

**证据**：guiapp/system_cleanup.go 的分类不含 exclusive/tasks；见 1.5 节。exclusive 目录是任务工作数据（含用户实验模型），删除不可逆。

**动作**：
1. 为 exclusive（按账龄）、data/cache、browser-profile、过期 session-transcripts / tool_results 增加清理分类。
2. 走已有清理 UI（GetSystemCleanupStatus / CleanSystemCleanupNow），默认保守（长 grace、需用户勾选），不做静默自动删除任务数据。
3. 清理状态面板展示各类占用大小，让用户看得见 40GB 在哪。

**验证**：dry-run 报告 + 磁盘对比。

### P6【前端·中】主 chunk 1.74MB + 主 CSS 1.23MB

**证据**：1.6 节；vite.config 注释为有意设计；App.css 为生成文件（49,306 行，含多主题 scheme 块）；App.tsx 7,495 行巨型组件。

**动作**：
1. 核实 mermaid/cytoscape/wardley/katex chunk 确为按需加载（modulePreload:false 已设，检查无静态 import 把它们拉进主 chunk）。
2. CSS 按主题拆分：只注入当前主题 scheme 块，其余主题懒注入；首屏关键 CSS 内联、其余延后（降低低端机首帧解析成本；当前 first-paint 878ms 尚可，此项面向低配机器）。
3. App.tsx 拆分属可维护性项：在性能改动波及处顺带做，不单独启动大重构。

### P7【响应·中】首字延迟：剩余部分在 LLM 网络

**证据**：1.4 节本地路径已 2ms 级；2026-05 方案的 UIC/task-context 项已落地（entry_context 约 1ms）。

**动作**：
1. 核实答案缓存（docs/answer-cache-design-zh.md）命中路径在桌面端启用，重复问题走缓存。
2. 确认首条消息立即进度提示仍在（2026-05 方案第 4 项）。
3. 短任务路由到快模型（现有模型路由能力），长推理任务才用重模型——减少感知延迟。

**验证**：im_perf_trace 各 stage 计时 + 用户感知抽检。

## 4. 实施顺序

| 阶段 | 内容 | 改动量 |
|---|---|---|
| **Phase 0 测量**（1–2 天，不改代码） | P2 堆剖析、P1 渲染进程归因（逐窗关闭复测）、P4 env-check 分步计时、P3 窗口清单 | 零 |
| **Phase 1 快赢** | P1 动画/轮询门控、P5 清理分类、P4 env-check 缓存、P2 默认 GOMEMLIMIT | 小-中 |
| **Phase 2 结构性** | P2 保留修复（依剖析）、P3 窗口生命周期、P6 CSS 拆分 | 中 |
| **Phase 3 防护** | 把空闲 CPU / 树 WS 预算接入 perf probe 告警（复用 >128MB 增长 dump 机制），防回归 | 小 |

Phase 0 是硬前置：P1 不定位就改是盲改，P2 不剖析就定不出内存目标。

## 5. 验证协议

| 指标 | 工具 | 基线（本方案实测） | 目标 |
|---|---|---|---|
| 树 CPU（15s 窗口） | 附录 A 脚本 | 编码轮次期间 21.4–25.1s（约 1.4–1.7 核）；真空闲未测 | 定位后：轮次期间大幅下降；空闲值待轮次结束后复测 |
| 空闲 WS 增长（20s） | 附录 A 脚本 | +36.5MB | 约 0（无空闲增长） |
| Go Private 内存 | Get-Process / perf probe self_mem_mb | 1728MB | 剖析后定 |
| 启动 interactive | maclaw.log [perf] summary | 8.24s | 5s 以内 |
| 首字/首反馈 | im_perf_trace、前端进度提示 | 本地 2ms | 保持；首反馈 100ms 以内 |
| 前端 js-heap / dom_nodes | perfReporting（每 60s） | 已有报告 | 空闲期不增长 |

复测方法：同一台机器、相同窗口状态，每项前后各采样 3 次取中位。目标是工程目标而非承诺值；P2 的内存目标必须在 Phase 0 剖析后回填。

## 6. 同日 17:50 更新：更正、新发现与已落地诊断

- **测量情境更正**：§0/§1 的「空闲」采样实际在后台编码子代理轮次进行中采集（任务 16:19:48 开始，17:43 iteration 887，17:49 仍活跃）。真空闲复测须等轮次结束。
- **新发现**：主窗口渲染进程在长编码轮次中主线程饱和（§1.2 的 longtask/fps/dom_nodes 数据）；CPU 大头在此，而非常驻动画。dom_nodes 增长源未定位。
- **已排除**：转录渲染窗口（ai-scroll msgs:5，视口 712px 下生效）、编码时间线 300 条上限（insertCodingTimelineItem）、进度消息上限（capLiveProgressMessages）、collapseDuplicatePendingUnfinishedSlots / collapseHostGoalChecklist（轻量 O(n)）。
- **已落地**：guiapp/frontend/src/perfReporting.ts 的 renderer-memory 报告（每分钟一次）新增 dom_regions 字段——按区域统计 DOM 节点数、沿最重路径下钻至多 5 层、标签无页面内容；新增 3 个单元测试（perfReporting.domRegions.test.ts）全部通过，tsc 与编码守卫通过。
- **下一步**：① 等当前编码轮次结束；② 重建前端并重启应用；③ 跑一个编码轮次，对比相邻 renderer-memory 行的 dom_regions 定位增长子树；④ 对症处理；⑤ 复测真空闲窗口并回填 §1 基线。
- **未动**：Go 进程 1.73GB Private 的具体分配来源（需 MACLAW_HEAP_PROFILE，见 P2）；进程 2824/43108/40644 与窗口的对应关系。

## 附录 A：复测脚本（PowerShell，已在本机验证可用）

进程树内存采样（把进程名换成被测实例）：

    $roots = Get-CimInstance Win32_Process | Where-Object { $_.Name -eq 'TigerClaw.exe' -or $_.Name -eq 'MaClaw.exe' }
    $all = @($roots); $changed = $true
    while ($changed) {
      $changed = $false
      foreach ($p in @($all)) {
        foreach ($k in (Get-CimInstance Win32_Process | Where-Object { $_.ParentProcessId -eq $p.ProcessId })) {
          if ($all.ProcessId -notcontains $k.ProcessId) { $all += $k; $changed = $true }
        }
      }
    }
    $procs = $all | ForEach-Object { Get-Process -Id $_.ProcessId -ErrorAction SilentlyContinue } | Where-Object { $_ }
    Write-Output ('Tree: procs=' + $procs.Count + ' WS=' + [math]::Round(($procs | Measure-Object WorkingSet64 -Sum).Sum/1MB,1) + 'MB')
    $procs | Sort-Object WorkingSet64 -Descending | Select-Object -First 20 ProcessName, Id, @{n='WS_MB';e={[math]::Round($_.WorkingSet64/1MB,1)}}, @{n='CPUsec';e={[math]::Round($_.CPU,1)}} | Format-Table -AutoSize

空闲 CPU 归因：对树内每个 PID 记录 Get-Process 的 CPU 值，间隔 15s 后再采一次，按 PID 求差排序，即可复现 1.2 节归因表（本方案所用脚本在 .agent_tmp/perf_tree.ps1 与 .agent_tmp/perf_cpuattr.ps1，已验证）。

## 附录 B：证据索引

- 空闲 CPU 归因 / 进程树：本机实测（附录 A 脚本），2026-12-19 16:20–16:45 两次采样。
- 启动时间线：~/.maclaw/logs/maclaw.log 16:19:40 的 [perf] summary 行。
- 消息链路：同日志 16:19:48 的 im_perf_trace 行。
- 已修复项：AGENTS.md「WebView renderer OOM (frontend stream hot path)」节；guiapp/app_memory_idle.go、guiapp/perf_probe_windows.go、guiapp/frontend/src/perfReporting.ts、guiapp/frontend/src/utils/visibleInterval.ts。
- 既有文档：docs/gui-startup-optimization-plan.md、docs/local-inference-cpu-optimization.md、docs/answer-cache-design-zh.md、maclaw_memory_and_tool_scheduling.md。
- 清理覆盖缺口：guiapp/system_cleanup.go（分类函数无 exclusive/tasks）。
- 前端轮询/动画：guiapp/frontend/src 共 473 处 setInterval/setTimeout（180 文件，不含测试文件）；App.css 的 infinite 动画清单（可用 grep 检索 animation 加 infinite）。
