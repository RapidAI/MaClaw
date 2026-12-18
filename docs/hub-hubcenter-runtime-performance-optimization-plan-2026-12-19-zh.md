# Hub / HubCenter 运行性能分析与优化计划（2026-12-19）

> 范围：`hub/`、`hubcenter/` 两个服务的运行期性能（CPU、内存分配、SQLite 资源与并发能力），以及把两边重复/分叉的 SQLite 接入能力下沉为 `corelib` 共用层。
> 本文只做分析与计划，不包含代码改动。
> 关联文档：
> - `docs/hub-hubcenter-performance-2026-12-09.md`（用户列表慢、注册表事务、路由快照等已完成修复）
> - `docs/official-llm-chain-performance-review-plan-2026-12-16-zh.md`（官方 LLM 链路热路径评审 F1–F7，本文不重复其分析，只纳入排期与共用数据库层改造）
> - `docs/hub-sqlite-performance-optimization-plan.md`、`docs/hubcenter-ha-sqlite-io-reduction-plan.md`（历史方案）

---

## 0. 结论摘要

1. **两个服务的 SQLite 接入层已经分叉**：`hub` 与 `hubcenter` 各有一份 Provider，`batcher.go` 内容完全相同（哈希一致），但 `hub` 独有 `WriteCoalescer`、DSN pragma 注入，`hubcenter` 独有 `txResetConn` 事务保护、`BEGIN IMMEDIATE` 约定、`incremental_vacuum` / `TRUNCATE` 检查点、`DisableCheckpointer`。同一个并发问题在一侧修好了，另一侧没有；这正是把数据库能力抽到 `corelib` 的直接理由。此外，批处理/写合并存在三套互不复用的实现（store `writeBatcher`、hub `WriteCoalescer`、hubcenter `llmservice.BillingWriteBatcher`，见 §2.7），确认与失败语义各不相同。
2. **单写者（`max_write_open_conns = 1`）是所有写路径的硬上限**，hubcenter 还在配置校验中强制为 1（token bank 资金路径要求串行写）。提升并发能力的主路径不是加写连接，而是：**减少写事务次数（coalesce）、减少批内语句数、缩短事务、隔离读池、按优先级排队**。
3. **CPU 侧的历史 profile 指向"大 JSON 文档反复加载/解析"与"计费/账务与注册表耦合"**。2026-12-09 之后注册表账本已迁入关系表（`llm_service_registry.go`），注册表文档、用量报表、访问日志等也已从 JSON blob 迁出，因此这条结论需要用 Phase 0 的 pprof 复核；仍可确定的结构性成本是：服务注册表文档仍以 JSON 保存在 `system_settings`，读路径依赖 60s TTL 缓存 + singleflight 兜底（`hub/internal/httpapi/llm_runtime_cache.go`），后台维护循环每 5 分钟按租户全量 `LoadServiceRegistry` 一次，属空转候选。
4. **后台循环数量多、频率高、彼此独立**：hub 约 30+ 个 `time.NewTicker`，hubcenter 的 DB maintenance 每分钟、LLM registry 探针每 5 分钟/租户、官方计费对账每分钟/租户、HA syncer 按 `sync_interval_seconds`（生产配 5s）轮询。它们与请求路径争用同一个写连接。
5. **先建基线，再做四阶段治理**：
   - Phase 0：补齐 SQLite/批处理/HA/pprof 观测，建立压测与基线。
   - Phase 1：`corelib/sqlitex` 共用数据库层，hub 与 hubcenter 切换并合并双份实现。
   - Phase 2：SQLite 并发与写路径治理（coalescer、事务形态、检查点、读池）。
   - Phase 3：CPU 热点治理（注册表缓存/维护循环、HA 复制开销、锁分片、序列化分配）。
   - Phase 4：负载验证与回归门禁（benchmark 对比、soak、验收指标冻结）。
6. **第二轮复审（§10）**：逐条核对了代码断言与行号，补入三套批处理实现对照（§2.7）、`hub` 页缓存只覆盖单连接、coalescer 静默丢弃、batcher flush 无超时等新发现；阶段划分与优先级排序未变。
7. **第三轮复审新增 P0 发现 HB-1（§3.4、§11）**：hub 每 30 秒心跳携带全量用户/管理员/租户/机器清单；hubcenter 每次心跳在全局锁内做 capabilities 解析/重写、注册行写入、`authCache` 失效，并对清单中**每个邮箱**做一次读查询 + 一次直写 `Upsert` + 一次 HA 去重事务。成本与租户内用户数成正比、24/7 常驻；载荷还逼近心跳接口 64KiB 请求上限。已加入 Phase 2（P2-7）与优先级总表。
8. **第四轮复审（§3.5、§12）**：核对了 WS/device 长连接写路径（写批处理、广播预序列化、心跳节流与元数据去重均良好，记为不变量），新增两个 P2 项 CPU-9（botmgmt 每 2 分钟遍历全部已见用户、全局锁内 `loadForUser`）与 DB-8（机器心跳用量快照读前检查可内存化），并确认 hubcenter 上传限流器不在请求热路径。
9. **第五轮复审新增 P0 发现 HB-2（§3.6、§13）**：与 `sendHeartbeat` 同处一个 30s 心跳循环的 `RunTokenBankAutoOnce` 默认开启（设置缺失时 `Enabled=true`），每轮固定 2 次全量 `LoadServiceRegistry`（`ResolveTokenBankServiceGroup` 内一次 + 快照一次，均无缓存直读仓库并整份 JSON 解析）+ 1 次全量 `ListUsers`（与 HB-1 叠加成每 30s 两次全量用户扫描）+ 每用户一次 `TokenBankAutoSeq`（持全局 `tokenBankGrantMu` 读 settings 并反序列化整张序号 map）；每个需补款的候选用户还会在判定前与扣款前各重载一次注册表。代码注释所称“每轮只解析一次”仅在无候选稳态成立。已加入 Phase 2（P2-8）与优先级总表。同时确认 hubcenter HA 推送队列（debounce + 按预算批量 + 失败回退 pull）与 `routesDirty` 门控路由刷新为已核实的良好设计，不立项。
10. **第六轮复审新增 HA-1（§3.7、§14）与 CPU-10、DB-9、DB-10（§3.7/§3.8）**：`SkillMarket` 每次写变更（登录建会话、评分、购买、积分交易、卡密、退款、鉴权 token、5 分钟清理……60+ 处 `emitSync` 调用）都会触发 `DumpSnapshot`（18 张表逐表全量 `SELECT`）+ 整库 `json.Marshal` + SHA-256，内容变化时再 `marshalPayload` **二次整库序列化**并把整库快照作为单个 HA op 落库广播，对端 `LoadSnapshot` 在单写事务内逐行对比重写全库；持续写入时 dump 循环背靠背运行（HA-1，P1）。同时新增：HA 远端 op 逐 op 直写不批量化（DB-9，P2）、HA 管理状态每次请求 20+ 次逐表 `COUNT(*)` 且加载最新 op 的 `payload_json`（含整库快照，DB-10，P2）、排行榜缓存每 5 分钟 3×租户 扫描 `machine_heartbeat_log` 且缺 `(tenant_id, heartbeat_at)` 索引并逐用户 N+1 查身份（CPU-10，P2）。已加入 Phase 3（P3-9、P3-10）与优先级总表。
11. **第七轮复审新增 P0 发现 HB-3（§3.9、§15）**：与 HB-1 同一心跳路径（`registerHeartbeatHub` 内、`tenantAdminInventoryMu` 之下）的 `syncDomainRoutes` 每次都读取该 Hub 现有路由 → `DeleteByHubID` 删除全部域路由 → 逐条重新 `Upsert`（`created_at`/`updated_at` 写成 `now`）→ 逐条追加 HA op（均不经批处理）。由于每次先发 delete op 再发带新时间戳的 upsert op，`appendLocalWithVersion` 的规范化去重被打破，**每个心跳周期每条域路由产生 2 条 HA op（各自一个 `BEGIN IMMEDIATE`）**，管理员保留路由每次心跳至少 1 次空 `BEGIN IMMEDIATE`，`recordHubInstance` 同样每次心跳 1 次空 `BEGIN IMMEDIATE`；这些 op 属于 `entityAffectsRouteSnapshot`，对端每次拉取应用后触发 `entry.Rebuild`（6 次全表 `ListAll` + 构建两份快照）。已加入 Phase 2（P2-9）与优先级总表；并顺带确认 hub LLM 用量/访问日志累加器为良好设计（§3.9 正面对照）。

---

## 1. 现状与负载模型

### 1.1 职责与入口

| 服务 | 主要职责 | 运行期负载特征 |
|---|---|---|
| hub（`hub/cmd/hub`） | 机器注册/WS 长连接、会话缓存与转发、移动端 API、管理后台、IM 机器人、工作流、LLM 网关与计费、中心注册 | WS 心跳高频小写；HTTP API 读多写少但单次响应大（管理列表）；LLM 代理流式请求；后台定时任务多 |
| hubcenter（`hubcenter/cmd/hubcenter`） | 多 hub 目录与入口解析、心跳、平台治理、SkillMarket/PetStore/ExpertMarket、LLM 注册表与代理、Token Bank、Gossip、HA 3 节点复制 | 心跳/入口解析读多；HA op log 持续写与拉取；SkillMarket 写事务；LLM 代理计费与用量落库 |

### 1.2 生产配置快照（来自 `deploy/rendered-configs-temp-q50b/`）

- hubcenter（hc-1/hc-2/hc-3 三节点）：
  - `wal: true`、`auto_vacuum: incremental`、`busy_timeout_ms: 10000`
  - `max_read_open_conns: 4`、`max_write_open_conns: 1`
  - `ha.sync_interval_seconds: 5`、`push_debounce_seconds: 5`、`pull_batch_size: 100`（注释：1000 ops 时响应可超过 128MiB 上限）
  - `heartbeat_sync_min_interval_seconds: 600`、`history_retention_days: 0.5`、`history_max_retained_ops: 20000`、`history_prune_interval_minutes: 10`、`history_prune_batch_size: 20000`
- hub（hub2-maclaw）：
  - `wal: true`、`busy_timeout_ms: 5000`、`max_read_open_conns: 8`、`max_write_open_conns: 1`
  - `center.heartbeat_interval_sec: 30`

### 1.3 覆盖范围与未覆盖

- **本文已做代码级取证的范围**：hub 与 hubcenter 的 SQLite Provider / 批处理 / 合并 / 检查点 / 事务保护、后台定时循环清单、HA 复制与裁剪、LLM 运行时缓存与注册表维护循环、hubcenter 心跳写路径（节流 + 认证缓存）、hub→hubcenter 心跳与能力清单/用户路由清单同步链路（§3.4，第三轮新增）、hub 心跳循环内附带的 Token Bank 自动补款（§3.6，第五轮新增）、SkillMarket/SkillHub 的 HA 全量快照复制与远端 op 应用、HA 管理状态查询、hub 排行榜缓存刷新与工作流后台循环（§3.7/§3.8，第六轮新增）、hubcenter 心跳路径的域路由重写与 HA 去重事务、hub LLM 用量/访问日志累加器（§3.9，第七轮新增）、pprof 与现有基准资产、生产渲染配置。
- **只到目录级、尚未逐一取证的范围**（实施前需要各自补一次 pprof/慢查询取证，本文不臆测其占比）：`hub/internal/botmgmt` 除 dispatch sweep 与 desktop queue（§3.5）外的其余模块、`hub/internal/workflow` 仅核对了超时/确认/提醒/孤儿修复循环与审批查询（§3.8）、`hub/internal/httpapi/mobile_handlers.go` 等大文件里的具体 handler；hubcenter 的 PetStore / ExpertMarket 与 SkillMarket 共用的 `credits_service.go` 事务与检索（§3.7 已取证）、Gossip 缓存。它们同样受 §3 的写路径与锁原则约束，但优先级需由 Phase 0 的实测数据决定。
- **官方 LLM 链路**（GUI → Hub → HubCenter）的逐请求热路径分析已由 2026-12-16 文档覆盖，本文不重复。

### 1.4 已在 2026-12-09 / 2026-12-16 修复或评审的事项（避免重复立项）

- 管理后台用户列表按用户重复解析 2 MB 注册表、时区 `time.LoadLocation`、用量报表整份重解析、`sm_users.email` 全表扫描、路由快照按邮箱重复解析、注册表读改写不在事务内（`docs/hub-hubcenter-performance-2026-12-09.md`）。
- 注册表账本 / 用量报表 / 访问日志 / 卡密订单等已从 JSON blob 迁入关系表（`hub/internal/app/bootstrap.go` 中 `MigrateLLMServiceRegistriesToTables`、`MigrateLLMUsageReportsToTables`、`MigrateLLMEndpointAccessLogsToTables`、`MigrateHubJSONRegistriesToTables`）。
- 官方 LLM 链路：Hub 计费热路径与整份注册表耦合、每请求串行 quote、HubCenter 每请求查库鉴权、SSE 逐事件重写、上游连接池等（`docs/official-llm-chain-performance-review-plan-2026-12-16-zh.md` 的 F1–F7，已单独有详细设计）。

---

## 2. 现状技术画像（代码级）

### 2.1 SQLite Provider 对照

| 能力 | hub（`hub/internal/store/sqlite/provider.go`） | hubcenter（`hubcenter/internal/store/sqlite/provider.go`） |
|---|---|---|
| 连接池 | Write/Read 两个 `*sql.DB`，`ConnMaxLifetime 30m` | 同上 |
| 连接级 pragma | DSN 追加 `_pragma=busy_timeout/foreign_keys/synchronous/temp_store`，写连接追加 `wal_autocheckpoint(2000)`；**`cache_size`（`:249`）与 `mmap_size`（`:262`）由 `applyPragmas` 通过池级 `Exec` 各执行一次，只落到当时取出的一个连接**，池中其余连接使用 SQLite 默认页缓存 | 自定义 `pragmaConnector` 在每次 `Connect` 时执行 `foreign_keys/busy_timeout/synchronous/temp_store/cache_size/wal_autocheckpoint`（`:523-540`）；`txResetConn` 防御 raw BEGIN 泄漏；`mmap_size` 同样只在 writer 连接 `Exec` 一次（`:571`） |
| 数据库级 pragma | `applyPragmas`：`journal_mode=WAL`、`wal_autocheckpoint=2000`（`:246`，与 DSN 写连接设置重复但幂等）、可选 `cache_size`、`mmap_size` | `applyDatabasePragmas`：`auto_vacuum` **必须先于** `journal_mode=WAL`（`:548-551` 注释：WAL 改写头部后 auto_vacuum 会被静默拒绝，已在 modernc v1.46.1 上实证） |
| 写批处理 | `writeBatcher`（`batcher.go`） | 同样的 `writeBatcher`（文件内容逐字节一致，哈希 `32D03C0B…`） |
| 写合并（last-write-wins） | `WriteCoalescer`：5s 冲刷、512 条/事务；用于 `machineRepo.UpdateHeartbeat`（`machine_hb:<id>`）与 `sessionRepo.UpdatePreview`（`session_preview:<id>`） | **没有** `WriteCoalescer`（`Coalesce` 仅作为 SQL `COALESCE()` 出现） |
| 检查点 | 每 60s 一次 `wal_checkpoint(PASSIVE)`（在 Read 池执行） | 每 60s：平时 `PASSIVE`，每第 10 次 `TRUNCATE`；`auto_vacuum=incremental` 时每次 `incremental_vacuum(1024)`；`DisableCheckpointer` 供离线维护 |
| 忙重试/事务保护 | 无独立封装；注释要求事务先拿写锁 | `busy.go` + `txResetConn`（`BeginTx` 重试 nested tx、追踪未结束事务、`ResetSession` 回滚遗留事务） |
| 默认值（`internal/config/config.go`） | busy 10s、read 16 / idle 8、write 1 / idle 1、batch 100ms / 128 条 / 队列 4096、cache 32 MB、mmap 256 MB、checkpoint 60s、coalesce 5000ms / 512 条 | busy 10s、read 8 / idle 4、write 1 / idle 1（校验必须为 1）、batch 100ms / 128 条 / 队列 4096、cache 8 MB、mmap 64 MB、checkpoint 60s、`auto_vacuum=incremental`、维护窗口开启 |
| 事务形态约定 | 代码注释要求 `BEGIN IMMEDIATE`（`repositories_stub.go:432,471` 附近） | `appendLocalWithVersion` 等使用 `BEGIN IMMEDIATE + SELECT + INSERT`；`batcher` 使用 `BeginTx(ctx,nil)` |

> 结论：两个 Provider 已经演化出两套互不兼容的能力集。`hub` 有 coalescer 但没有 `txResetConn` 与 incremental vacuum；`hubcenter` 有事务保护和自动回收但没有 coalescer。任何一项数据库层优化都得做两遍，且容易只修一边。

### 2.2 写路径分类（决定并发治理方式）

| 类别 | 例子 | 适合的写入方式 |
|---|---|---|
| 事务性资金/一致性路径 | Token Bank 扣款/结算、HA `appendLocalWithVersion`、卡密兑换 | 直写（带 `BEGIN IMMEDIATE` + 忙重试），短事务，不可合并 |
| 高频幂等/最后值生效 | hub：机器心跳 `last_seen_at`、会话预览增量；hubcenter：hub 心跳 `UpdateHeartbeat`、状态列 | WriteCoalescer（按 key 保留最后值，一次 flush 一个事务） |
| 追加型日志/事件 | 审计日志、失败事件、LLM 用量与访问日志、HA 复制 op、Token Bank ledger 同步批次 | writeBatcher（当前 100ms / 128 条 / 队列 4096）或上层缓冲（15s / 200 条） |
| 大对象文档 | `system_settings` 中的服务注册表文档、其他尚未迁移的 JSON 设置 | 迁移到关系表；缓存 + 代际失效；写路径只写变更部分 |

### 2.3 后台循环与定时任务（节选，均为 `time.NewTicker` 实测清单）

hub：
- `hub/internal/app/bootstrap.go`：10 分钟（:232）、30 秒（:644，maclaw provider 刷新，`refreshHubCenterCandidates`）、1 分钟（:1066，官方计费对账 `runOfficialBillingReconciliationLoop`）、5 分钟（:1132，注册表维护 `runLLMServiceRegistryMaintenanceLoop`）、30 分钟（:1489）
- `hub/internal/center/service.go:1731`：中心心跳循环（生产 30s，ticker `:1773`），`runPass` 每轮依次执行 `sendHeartbeat`（`:1757`）与 `RunTokenBankAutoOnce`（`:1761`），两段负载落在同一 tick 上
- `hub/internal/store/sqlite/provider.go`：60s checkpoint；`write_coalesce.go`：5s flush
- `hub/internal/httpapi/llm_usage_buffer.go`：用量 flush（`a.interval`）；`llm_endpoint_access_logs.go`：访问日志 flush；`user_rankings_cache.go:63-65,93-107`：排行榜缓存刷新（默认 5 分钟，按租户 × 日/周/月三个周期重算，见 §3.8 CPU-10）；`llm_provider_handlers.go`：监控 ticker
- `hub/internal/device/runtime.go`：10 分钟；`hub/internal/ws/handlers_machine.go`：ping；`hub/internal/workflow`：5 分钟 / reconcile；`hub/internal/session`：1 分钟；`hub/internal/notification`：1 分钟；`hub/internal/digitalasset`/`cloudworkspace`/`repomaint`/`ve` 等各自清理/GC 循环

hubcenter：
- `hubcenter/internal/app/db_maintenance.go:56`：每分钟读 `auto_vacuum`、`freelist_count`、`local_maintenance_state`、文件大小、复制状态
- `hubcenter/internal/app/bootstrap.go:236-248`：5 分钟通知/试用清理与 SkillMarket 清理（`DeleteExpiredAuthTokens` / `DeleteExpiredSessions` 成功后调用 `emitSync`，触发全库快照导出，见 §3.7 HA-1）；`:478,520` 等：6 小时、HA history pruner（默认 10 分钟）、HA prober、`runRouteReconciliationLoop`
- `hubcenter/internal/app/llm_usage_sync.go`：15s / 200 条批量 HA 同步；`token_bank_ledger_sync.go`：15s / 200 条
- `hubcenter/internal/ha/syncer.go:143`：按 `interval`（生产 5s）轮询对端拉取；`ha/prober.go:35`
- `hubcenter/internal/httpapi/llm_provider_monitor.go`：每分钟；`problem_report_handlers.go`：24 小时；`token_bank_claim_route.go`：清扫；`hubcenter/internal/llmservice`：`write_batcher.go` 自有批处理

### 2.4 读路径与缓存

- hub：`llm_runtime_cache.go` —— 全进程 `globalLLMRuntimeCache`（`sync.RWMutex` + `generation`），按租户缓存 provider/service registry 与 prompt 配置，`llmRuntimeCacheTTL = 60s`，并发 miss 用 `singleflight` 合并；注释明确指出"注册表是数 MB～数十 MB 的 JSON 文档"。
- hub：`hub/internal/llmservice/registry.go:511-540` —— 全局 `serviceRegistryMu` 串行化注册表读改写与计费结算；`LoadServiceRegistry` 走关系表（document + grants + reservations 一个只读事务）。
- hubcenter：`hubs` 有认证缓存（`auth_cache.go`，TTL 30s，写后失效）与心跳写节流（`service.go:371,1147`，避免每分钟重复写同一行）。
- hubcenter：`entry` 路由快照（`entryService.Rebuild`）内存化，入口解析走快照。

### 2.5 HA 复制

- `hubcenter/internal/ha/syncer.go`：`pullOpsResponseBodyLimit = 128MiB`、`maxPullBatchSize = 50000`、`maxConcurrentPeerSyncs = 16`、`peerPullTimeout = 120s`；HTTP/1.1 固定（避免 wedged h2），gzip。
- op 追加：`ha_repo.go:appendLocalWithVersion` —— `BEGIN IMMEDIATE` + 查询当前行 (`SELECT op_type, payload_json, payload_hash`) + 去重判断 + `SELECT version` + `INSERT INTO ha_sync_ops`；`Append` 走 `execWrite(batch)`。
- 历史清理：`PruneHistory` 按时间与条数裁剪，配置为保留 0.5 天 / 最多 20000 条 / 每 10 分钟一批 20000 条；`AutoVacuum=incremental` 释放页。
- 设计文档：`docs/hubcenter-ha-lightweight-replication.md`、`docs/hubcenter-ha-sqlite-io-reduction-plan.md`。

### 2.6 观测能力现状

- pprof：hub `127.0.0.1:6060`（`hub/cmd/hub/main.go`），hubcenter `127.0.0.1:6061`（`hubcenter/cmd/hubcenter/main.go:451-462`）。两者只能本机访问，无长期采集脚本。
- 压测/基准：`hub/internal/store/sqlite/stress_test.go`、`stress_realistic_test.go`、`perf_regression_test.go`（含 `BenchmarkRecordUserTokenUsageSnapshot_IdleHeartbeat` 等与 `EXPLAIN QUERY PLAN` 断言）；`hubcenter/internal/store/sqlite/stress_hubcenter_test.go`、`busy_test.go`、`provider_pragma_test.go`。未见覆盖 HTTP/WS/HA 的端到端负载脚本。
- 已有日志可用的基线数据：hubcenter 的 DB maintenance 会按 `metrics_every` 打印 `[hubcenter][db] maintenance file_bytes=… wal_bytes=… freelist_pages=… auto_vacuum=… pending_ops=… ack_known=… ack_seq=… free_bytes=…`（`hubcenter/internal/app/db_maintenance.go:119`），Phase 0 可直接从现网日志提取这些值作为基线，不必等新指标。
- 指标缺口：未见统一的 SQLite 指标（`sql.DBStats`、批处理队列深度、coalescer pending、busy 重试次数、flush 耗时、HA 复制滞后）暴露；现有 maintenance 日志每分钟一次且只有 hubcenter 侧。

---

### 2.7 批处理 / 写合并的三套实现

| 实现 | 位置 | 参数 | 确认与失败语义 |
|---|---|---|---|
| store `writeBatcher`（hub 与 hubcenter 各一份，内容相同） | `hub/internal/store/sqlite/batcher.go`、`hubcenter/internal/store/sqlite/batcher.go` | 100ms 窗口 / 128 条 / 队列 4096 | 调用方逐个等待 `job.result`；`BeginTx(context.Background(), nil)` 无 flush 超时、不随停机取消（`:179`）；flush 前与重放前检查 `job.ctx.Done()`（`:191,230`）；任一语句失败 → 整批回滚 → 其余逐条重放（`:216`） |
| hub `WriteCoalescer` | `hub/internal/store/sqlite/write_coalesce.go` | 5s 冲刷 / 512 条/事务 | 按 key 保留最后值；`BeginTx(ctx, nil)` + 30s 超时（`:170`）；**begin/commit 失败只打日志并丢弃本轮 pending**（已 swap 出去的 map 不重排）；单条失败 → 回滚整批 → `flushBatchSkipFailing` 重新开事务并逐条隔离（`:194-230`）；无调用方确认、无指标 |
| hubcenter `llmservice.BillingWriteBatcher` | `hubcenter/internal/llmservice/write_batcher.go` | 3ms 窗口 / 64 条 / 队列 4096 / 15s flush 超时（`:24-27`） | 每个 job 有 `done` 回执；`writeMu` 串行化 worker 与队列满时的同步回退（`:52-55,126-130`）；writer panic 隔离；结果数量不匹配显式报错。是三者中语义最完整的一套，corelib 批处理应吸收其确认/超时/隔离设计 |

> 观察：三者都使用 deferred `BeginTx`，都没有 `BEGIN IMMEDIATE`；只有 store batcher 被两边共享，另两套无法被对方复用。

---

## 3. 问题清单（按影响与确定性排序）

### 3.1 存储层（DB）

**DB-1【P0】SQLite Provider 双实现分叉，能力互不覆盖。**
- 证据：`hub/internal/store/sqlite/batcher.go` 与 `hubcenter/internal/store/sqlite/batcher.go` 完全相同；此外批处理/写合并共有三套互不复用的实现（§2.7）；Provider 能力对照见 §2.1。
- 影响：同一类问题（事务泄漏、忙重试、检查点、写合并）需修两遍；默认值不一致导致两服务性能画像不可比；hub 缺少 `txResetConn` 保护而 hubcenter 的写连接问题在 hub 侧可能复现。
- 方向：`corelib` 统一实现（§5）。

**DB-2【P0】hubcenter 没有 WriteCoalescer，高频最后值写入仍逐条进出批事务。**
- 证据：hubcenter 全仓库没有 last-write-wins coalescer（只有 LLM 计费专用、批量但不合并的 `llmservice.BillingWriteBatcher`）；`hubRepo.UpdateHeartbeat` 通过 `execWrite(batch)` 入批（`hubcenter/internal/store/sqlite/repositories_stub.go:820`）；`hubs.Service` 已有心跳写节流与 30s 认证缓存（`hubs/service.go:371,439,1147`），但节流窗口内仍产生独立 UPDATE 语句。
- 影响：在单写者 + 100ms 批窗口下，语句数决定事务内 CPU 与锁持有时间；这里存在可观的语句数削减空间（按 key 合并后每 flush 至多每个 hub 一条）。
- 方向：引入共用 coalescer，把 `last_seen_at`/`status` 等最后值列改为按 key 合并；保留节流作为第一层。

**DB-3【P0】事务形态与失败处理不统一，写延迟尾部被批处理放大。**
- 证据：`writeBatcher.flush` 与 `WriteCoalescer.flushBatch` 都用 deferred `BeginTx(..., nil)`（`batcher.go:179`、`write_coalesce.go:170`），且 batcher 的 ctx 是 `context.Background()`（无 flush 超时、不随停机取消）；batcher 在"批内任一 job 失败 → 整批回滚 → 其余 job 逐条重放"（`batcher.go:216`）；coalescer 在 begin/commit 失败时只打日志并丢弃本轮 pending（无重排、无计数）；hubcenter 通过 `BEGIN IMMEDIATE` 约定与 `txResetConn` 规避 WAL 下 `SQLITE_BUSY_SNAPSHOT`；hub 仅注释约定。三套实现见 §2.7。
- 影响：WAL 下 deferred 事务先读后写可能直接失败；批失败重放会把一次尾部失败放大成整批延迟；写锁被占用超过 busy_timeout 时 batcher 的 flush 可能长时间卡住；coalescer 的静默丢弃使写入丢失不可观测。
- 方向：共用层统一提供 `WithImmediateTx`/`ExecImmediate` 与忙重试；批 flush 使用带超时的 `BEGIN IMMEDIATE`；失败重放前先分类（约束错误 vs 忙/锁），忙错误走指数退避而非逐条立即重放；coalescer 失败改为有界重排并计入指标。

**DB-4【P1】读池与缓存配置两套默认值，且生产配置偏保守。**
- 证据：默认 hub read 16 / cache 32MB / mmap 256MB；hubcenter read 8 / cache 8MB / mmap 64MB；生产 hc 配置 read 4。另外 hub 的 `cache_size` 与 `mmap_size` 用池级 `Exec` 只覆盖一个连接（§2.1），读池其余连接实际用 SQLite 默认页缓存——配置值与生效值不一致，且随连接重建漂移；hubcenter 的 connector 保证每个连接都生效（其默认配置注释已按 `8MiB × (readers + writer)` 对 8GB 主机估算过内存）。
- 影响：hubcenter 读并发上限低，报表/列表类查询与请求路径争抢 4 个连接；hub 的 cache 配置名不副实。共用层统一用 connector 后，`cache_size ×（read + write 连接数）` 才是真实内存占用，调参必须先算这个乘积。

**DB-5【P1】检查点/WAL/空闲页回收策略不对称。**
- 证据：hub 仅 `PASSIVE`；hubcenter 有 `TRUNCATE` 每 10 次 + `incremental_vacuum`，且把 `wal_autocheckpoint` 也装到读连接上（`:536`，读连接不写，属无害冗余）；hub 不支持 `auto_vacuum` 配置项。
- 影响：hub 长跑后 WAL 文件与 freelist 可能只涨不缩（未测量，需基线确认）。
- 方向：共用检查点策略，默认 `PASSIVE` + 低频 `TRUNCATE` + 可选 `incremental_vacuum`；hub 补齐配置。

**DB-6【P0】数据库层指标缺失。**
- 证据：无 `sql.DBStats` 采集、无慢查询日志、无批处理 flush 统计、无 coalescer 队列统计、无 busy 重试计数。
- 影响：无法证明优化收益，也无法提前发现 WAL 膨胀/写队列堆积。
- 方向：共用层内置 hook，最先做（Phase 0 的一部分可先用 pprof + 临时日志，Phase 1 固化为指标）。

**DB-7【P2】纯 Go 驱动 CPU 成本未评估。**
- 证据：`go.mod` 使用 `modernc.org/sqlite v1.46.1`（纯 Go 转译实现），仓库约 150 个文件直接或间接使用；未见与 cgo SQLite 的基准对比。
- 影响：SQLite 密集型接口的 CPU 可能被驱动层放大（常见量级 1.3–2×，需实测）。
- 方向：用同一批基准分别构建 modernc 与 cgo（`mattn/go-sqlite3` 或 bundled sqlite）版本，以 pprof CPU 与 QPS 决定是否在 Linux 生产构建启用 cgo；不纳入 Phase 1，避免与结构优化混在一起归因。

### 3.2 CPU 热路径

**CPU-1【P0】大 JSON 文档仍占据读路径与后台循环（占比待 Phase 0 pprof 复核）。**
- 证据：`llm_runtime_cache.go` 注释直言注册表是"数 MB～数十 MB 的 JSON 文档"，TTL 60s（注册表账本已迁表，但文档本身仍是 JSON）；`runLLMServiceRegistryMaintenanceLoop`（`bootstrap.go:1073`）每 5 分钟对每个活跃租户执行一次**未加锁的全量 `LoadServiceRegistry`** 探针（读 document + grants + reservations 只读事务）；`runOfficialBillingReconciliationLoop` 每分钟每租户扫描。
- 影响：TTL 到期瞬间的并发 miss 由 singleflight 合并，但仍是每个租户每 60s 至少一次完整加载；后台探针在无待办租户上纯属空转。
- 方向：给注册表/账务状态增加轻量"待办水位"（dirty/pending 标记或计数列），维护循环先点查水位再决定是否全量加载；注册表写路径发布不可变快照并用代际号失效，读路径零解析。

**CPU-2【P1】注册表/计费耦合与全局锁（与 12-16 文档 F1/F3 同一根因）。**
- 证据：`llmservice.registry.go` 全局 `serviceRegistryMu`；`LoadServiceRegistry` 在计费、Token Bank、维护循环多处调用。
- 影响：跨租户串行化；计费热路径混入注册表加载。
- 方向：按 12-16 文档的"账务独立化"设计推进；本文补充：`serviceRegistryMu` 至少改为按租户分片锁，降低跨租户相互阻塞。

**CPU-3【P1】后台定时循环数量多、无错峰、无空转短路。**
- 证据：见 §2.3。hubcenter DB maintenance 每分钟都执行 `PRAGMA auto_vacuum` / `freelist_count` 读取 + 文件大小 + 状态表读取；通知/试用清理每 5 分钟一次全表扫描；路由重建循环独立运行。
- 影响：这些查询与写连接/读池争用；租户越多，乘法越明显。
- 方向：统一调度器（Phase 2/3）：同类任务合并一次扫描；按租户列表缓存 + 变化检测；空结果短路（先查 `COUNT` 或 watermark）；把维护类任务挪到低频/低峰窗口（已有 dbmaint window 概念，可推广）。

**CPU-4【P1】HA 复制的序列化、去重与轮询成本。**
- 证据：`appendLocalWithVersion` 每次 append 一个事务（BEGIN IMMEDIATE + 2 次 SELECT + INSERT）；`syncer` 每 5s 轮询对端；ops 载荷为 JSON + gzip；pull 单次响应上限 128MiB，历史上因超大响应死锁过（`syncer.go` 注释）。
- 影响：高频实体变更（心跳/状态/用量批次）在 3 节点上被放大为 3 份 append + 3 份 pull；大载荷走 JSON 编解码与 gzip CPU。
- 方向：变更驱动推送优先（push debounce 已存在，调小轮询频率或空轮询快速返回）；合并同一实体短时间内的多次变更（与 coalescer 思路一致）；对超大实体分片；gzip 级别按载荷大小分档；游标 `has_more=false` 时降低轮询频率（自适应间隔）。

**CPU-5【P2】序列化/加密/缓冲的重复分配。**
- 证据：大量 `json.Marshal/Unmarshal`、gzip `Writer` 每次新建、SSE/代理逐事件处理（详见 12-16 文档 F4/F5/F6）。
- 方向：`sync.Pool` 复用 buffer、`json.Encoder`、gzip writer；避免在事务与锁内做 JSON/加解密；大响应改用流式编码。

**CPU-6【P2】日志与诊断写入的批量与级别。**
- 证据：失败事件、审计、访问日志、用量记录均为独立仓库写入；hub/hubcenter 均依赖 `log.Printf` 热路径日志（部分循环每次都会打印）。
- 方向：统一批处理写入；高频路径日志降级为采样或 debug；避免每请求格式化日志。

### 3.3 并发与负载能力

**CC-1【P0】单写者缺少优先级与背压语义。**
- 证据：`writeBatcher` 队列固定 4096，队列满时 `ExecContext` 在 `b.jobs <- job` 上阻塞直到有空位或 ctx 取消；调用方在等待结果时取消会直接返回，但 job 仍留在队列中，flush 时命中 `job.ctx.Done()` 被跳过并回填 `ctx.Err()`（`batcher.go:191,230`）；`flush` 无单批耗时上限、ctx 不可取消（`:179`）；请求路径直写、HA append、后台 flush 全部落到同一个写连接。
- 影响：突发写入时交互请求排在批量任务后；重试风暴可能打满队列并让调用方在入队处阻塞；写锁等待时长直接放大成调用延迟。
- 方向：共用层加入分队列（interactive / bulk / background）+ 权重；批大小按耗时自适应；保留 `ctx.Done()` 跳过检查并补"队列中已取消 job 的早退与计数"；队列深度、入队等待、flush 耗时、丢弃计数出指标。

**CC-2【P1】读路径缺少隔离与超时。**
- 证据：读请求与后台统计/列表查询共用同一 `Read` 池；未见统一查询超时约定。
- 方向：报表/导出类查询走独立只读连接或低优先级池；统一 `context.WithTimeout`；对已知全表扫描加 `EXPLAIN QUERY PLAN` 回归用例（`perf_regression_test.go` 已有范式，可扩展到 hubcenter）。

**CC-3【P2】全局锁粒度。**
- 证据：`serviceRegistryMu` 全局；`globalLLMRuntimeCache.mu` 全局；hubcenter `authCache` 已是单 hub 粒度（正向样例）。
- 方向：按租户/按 key 分片；缓存读路径改用原子指针替换整张只读快照，避免读写锁争用。

**CC-4【P2】HTTP/进程层资源边界。**
- 证据：hub `http.Server` 仅设 `ReadHeaderTimeout 10s`、`IdleTimeout 2m`（长连接 relay 需要不设 WriteTimeout）；hubcenter 有 `SoftMemoryLimitMB`（默认 1536）设置 `GOMEMLIMIT`。
- 方向：对非流式路由设置单请求超时中间件；hub 评估引入同样的软内存上限；压测时关注 goroutine 数与堆增长。

### 3.4 心跳与注册链路（第三轮复审新增）

**HB-1【P0】hub→hubcenter 的 30 秒心跳携带全量清单；hubcenter 对每个邮箱逐条读+写，且整段在全局锁内。**

- 证据（hub 侧）：
  - 心跳循环：`hub/internal/center/service.go:1731`（`startHeartbeatLoop`），间隔取 `center.heartbeat_interval_sec`（生产配置 30s，ticker 在 `:1773`）；每轮执行 `sendHeartbeat`（`:2751`）与 `RunTokenBankAutoOnce`。
  - `sendHeartbeat` 每轮调用 `registrationCapabilities(ctx)`（`:2609`）并把结果整体放进 POST body（`"capabilities": s.registrationCapabilities(ctx)`）。`registrationCapabilities` **没有任何缓存或变更检测**，每次依次：
    - `s.users.ListUsers(ctx)`（`:2617`）：全量用户读库，遍历去重、按租户分组并两次 `sort.Strings`，输出 `user_emails`、`user_count`、`tenant_user_counts`、`tenant_user_emails`；
    - `s.admins.ListAllTenantAdmins(ctx)`（`:2661`）：全部租户管理员，输出 `tenant_admin_emails`、`tenant_admin_counts`、`tenant_admin_inventory_revision`（每次都是 `time.Now()`，`:2750` 附近）；
    - `s.tenants.List(ctx)`：全部租户名称/域名/Logo；
    - `s.machines.ListAllMachines(ctx)`（`:2728`）：全部机器，输出 `machine_count`、`tenant_machine_counts`。
  - 心跳失败时按 `orderedCenterBaseURLs` 依次重试多个中心地址，每次都携带同一份大载荷（`sendHeartbeat` 的 `for _, baseURL := range baseURLs`）。
  - 成功分支每次还打印一条含 `body_snippet`（最多 800 字符）的日志。
- 证据（hubcenter 侧）：
  - hub 心跳体始终带 `base_url`/`visibility`/`capabilities`，因此 `heartbeatHasRegistrationUpdate(req)`（`hubcenter/internal/httpapi/router.go`，`capabilities != nil` 即真）恒为 true → `update != nil`。
  - `registerHeartbeatHub`（`hubcenter/internal/hubs/service.go:1061`）在入口处**持有进程级 `tenantAdminInventoryMu`（`:355,1062-1063`）直到函数返回**，覆盖读取、写库与清单同步全程。
  - 锁内动作：`GetByID`；解析已有 capabilities（`hubCapabilities(hub)`）+ 合并新 capabilities + `json.Marshal` 回写 `hub.CapabilitiesJSON`；`updateHubRegistration`（`:428` → `s.hubs.UpdateRegistration` 每次心跳写 hub 行，并 `InvalidateHubAuth` 使 30s 的 `authCache` 每次心跳都被清空）；`syncDomainRoutes`（`:4533`）；`syncHubUserInventoriesFromCapabilities`（`:3883`）→ `syncHubTenantUserEmailInventory`（`:3943`）：**对清单里的每个邮箱**执行 `s.links.ListByEmail(ctx, email)`（N 次读查询）、`s.links.Upsert(...)`（`repositories_stub.go` 中 `INSERT ... ON CONFLICT(id) DO UPDATE ... updated_at = excluded.updated_at`，`UpdatedAt` 写成 `now`，且是 `r.db.ExecContext` 直写、不经批处理，每个邮箱一个隐式写事务）、`s.sync.AppendHubUserLink(ctx, link)`；随后 `listHubUserLinksByHub` 全量对照并删除过期项；管理清单再走一遍；最后 `ensureDefaultHubRegistrationPolicy`。
  - `AppendHubUserLink` → `AppendUpsert` → `appendOp` → `appendLocalWithVersion`（`ha_repo.go:26`）：有内存 hash 预检与规范化去重（`:138-170`，忽略 `updated_at`/`created_at`/`last_seen_at`），重复项多数不会新增 op；但 `link.UpdatedAt` 每次都是 now，传入的 `op.PayloadHash` 随之变化，预检不命中，每次仍打开 `BEGIN IMMEDIATE` 事务做 `SELECT` 比对再 `COMMIT`——**写锁事务次数仍与"用户数 × 心跳频率"成正比**。
  - 锁外：`SyncHubHeartbeat` 有 `heartbeat_sync_min_interval`（生产 600s）节流；`refreshRoutes` 由 `routesDirty` 标志门控（`:5039-5047`），清单变更会置脏后触发路由快照重建。
  - 载荷边界：心跳接口用 `decodeLimitedJSON`，`defaultJSONBodyLimit = 64 << 10`（`hubcenter/internal/httpapi/json_decode.go:11`）。capabilities 内嵌全量邮箱数组，随用户数线性增长且多层 map 冗余；按每个邮箱约 25–35 字节估算，约 1800–2500 个邮箱即逼近 64KiB（估算，需以现网数据核实），一旦超限或接近超限，心跳可能被拒或迫使大 Hub 拆分——这是容量风险而不只是性能问题。
- 影响：
  - 常驻 CPU/IO 与租户用户数线性相关：一个 224 用户的 Hub，每 30s 在 hub 侧做 4 次全表/全量读取 + 排序 + JSON，在 hubcenter 侧做约 224 次读查询 + 224 次直写事务 + 224 次 HA 去重事务（有 HA 时），此外 hub 行写入与认证缓存失效各一次。数字随用户数增长，且大多数心跳内容与上一轮完全相同。
  - `tenantAdminInventoryMu` 是进程级锁：多个 Hub 的心跳在 hubcenter 上串行执行，心跳尖峰会互相排队，并与请求路径争用读池与唯一写连接。
  - `InvalidateHubAuth` 每次心跳生效，使 `authCache`（TTL 30s）在心跳周期 ≤30s 时基本不再命中。
- 方向（细节见 P2-7）：
  1. hub 侧把清单与心跳解耦：对用户/管理员/租户/机器清单计算稳定摘要（排序后 hash）或修订号；心跳只带 `inventory_digest`，仅当摘要变化时才附带全量清单；`registrationCapabilities` 结果做短期缓存（变更时失效）。
  2. 清单超过阈值时走独立、可压缩（gzip）的分片接口（如 `POST /api/hubs/{id}/inventory`），避免受 64KiB JSON 限制，心跳体保持恒定小包。
  3. hubcenter 侧先比对摘要/revision，相同则**整段跳过** `syncHubUserInventoriesFromCapabilities`；需要同步时，先一次 `listHubUserLinksByHub` 建 map 对照，只对差异项批量 `Upsert`/`Delete`（单事务、经批处理），消除"每邮箱一次 `ListByEmail` + 一次直写"。
  4. `updateHubRegistration` 仅在注册字段确实变化时写库并失效 `authCache`；未变化时只走 `heartbeatWriteThrottle` + coalescer 更新 `last_seen_at`。
  5. 收窄 `tenantAdminInventoryMu`：只保护 capabilities 的读-改-写；清单同步、HA append、`syncDomainRoutes` 移到锁外，必要时按 `hubID` 分片加锁。
  6. 验收：稳态心跳请求体 < 4KiB 且与用户数无关；hubcenter 每个心跳的 SQLite 读查询数与写事务数为常数；`authCache` 命中率 > 95%；大 Hub（≥2000 用户）心跳成功率 100%。

### 3.5 长连接与后台扫描（第四轮复审）

- **WS-1【已确认的良好实践，改造时作为不变量保留】**
  - 机器 WebSocket 写路径：每个连接有带缓冲的发送通道与 `collectWriteBatch` 批量写（`hub/internal/ws/handlers_machine.go:148-348`）；广播先由 `marshalWSBroadcast` 序列化一次再投递（`:911,945`），没有按连接重复序列化。
  - 机器心跳：`device.Service.Heartbeat`（`hub/internal/device/runtime.go:428-498`）每机器 5 秒接受一次、元数据用 `lastMetadataWrite` 去重后才写库、`UpdateHeartbeat` 走写合并器；心跳日志按连接每分钟最多一条（`ws/handlers_machine.go:87,1310`）。
  - 用量快照：`sessionRepo.RecordUserTokenUsageSnapshot` 在拿写连接前先做一次只读预检，快照未变化直接返回（`hub/internal/store/sqlite/repositories_stub.go`），并有基准 `BenchmarkRecordUserTokenUsageSnapshot_IdleHeartbeat`。
  - 结论：WS/device 主路径没有发现需要立项的写放大或序列化热点；后续重构（含 §5 共用层迁移）须以现有回归测试锁住以上行为。

**CPU-9【P2】botmgmt 后台 sweep 与进程级 `s.mu`：每 2 分钟遍历启动以来见过的全部用户。**
- 证据：`hub/internal/botmgmt/bot_dispatch.go:45`（`sweepEvery = 2 * time.Minute`），`dispatchSweep`（`:140` 附近）每次 tick 复制 `dispatch.users` 并对每个用户调用 `kickDispatch`；`dispatchLoop` → `dispatchOnce`（`:315`）→ `dispatchJobOnceBot` → `pickDispatchJob`，而 `pickDispatchJob` 入口即取全局 `s.mu.Lock()` 并调用 `loadForUser(ctx, tenantID, userID)` 读取该用户的机器人记录（含 `CrossNotes` 扫描）。空闲用户每轮 1 次 `loadForUser`，有活跃任务的用户一轮最多 8 次（`dispatchParallelMax = 8`）。
- 影响：成本 O(已见用户数) / 2 分钟且全部串行在 botmgmt 的全局互斥锁上，与消息收发路径争锁；重启后 `dispatch.users` 只增不减。量级为 P2（每用户每轮一次记录读取），但用户数上千时是稳定的常驻 CPU/IO，且锁持有时间会被单次 `loadForUser` 放大。
- 方向：以变更驱动 kick 为主、低频 sweep 仅作兜底；sweep 前用内存标记跳过无待办用户（例如无未处理 note、近 N 分钟无交互）；`loadForUser` 结果在 sweep 间复用或按用户分片锁替代全局 `s.mu`；给 sweep 耗时与 `loadForUser` 次数出指标。

**DB-8【P2】机器心跳携带用量时的快照读前检查：每次心跳一次读查询。**
- 证据：`ws/handlers_machine.go:1304` 的 `handleMachineHeartbeat` 在 `payload.LLMTokenUsage != nil` 时调用 `Sessions.RecordUserTokenUsageSnapshot(...)`；`RecordUserTokenUsageSnapshot` 的读前预检每次对 `session_token_usage_snapshots` 做一次 `SELECT`（未变化则跳过写事务）。
- 影响：按 1000 台机器、30 秒心跳估算约 33 次/秒读查询，量级不大，但完全可以在内存中判定。
- 方向：在 `device.Runtime` 里按机器缓存上次已落库的快照（沿用 `lastMetadataWrite` 的模式），网关先比对、相同直接跳过整次调用；用现有 `BenchmarkRecordUserTokenUsageSnapshot_IdleHeartbeat` 验证收益。

**正面对照（无需立项）**：`desktopQueueLoop` 每 30 秒只遍历内存中非空的 `s.desktopQueues`（`hub/internal/botmgmt/desktop_queue.go:138-160`），不是全表扫描；hubcenter 的 `RateLimiter.CheckRateLimit`（`hubcenter/internal/skillmarket/rate_limiter.go:32-67`）仅在上传/提交路径调用（等级查询 + 配置读 + 两次计数查询），不在常规请求热路径上。

### 3.6 心跳周期内的 Token Bank 自动补款（第五轮复审新增）

**HB-2【P0，占比待 Phase 0 pprof 复核】hub 每 30 秒心跳在同一 pass 里执行 Token Bank 自动补款：固定 2 次全量注册表解析 + 1 次全量用户扫描 + 每用户一次设置读，候选用户还会各自触发额外的注册表重载。**

- 证据：
  - 调用点与默认开关：`startHeartbeatLoop`（`hub/internal/center/service.go:1731`）的 `runPass` 先 `sendHeartbeat(ctx)`（`:1757`）再 `RunTokenBankAutoOnce(ctx)`（`:1761`）；`LoadTokenBankAutoSettings`（`hub/internal/llmservice/token_bank_grant.go:322-323`）在设置文档缺失时返回 `TokenBankAutoSettings{Enabled: true, ...}`，即**默认开启**。
  - 每轮固定成本（`hub/internal/center/token_bank.go:189-290`）：
    1. `LoadTokenBankAutoSettings`（`:193`）→ 一次 settings 读；
    2. `ResolveTokenBankServiceGroup`（`:197`）内部直接 `LoadServiceRegistry`（`token_bank_grant.go:392`）；`LoadServiceRegistry`（`hub/internal/llmservice/registry.go:406`）无缓存、无 singleflight，每次都走 `repo.LoadLLMServiceRegistryConfig` 读 document + grants + reservations 并 `registryFromState` 做一次 `json.Unmarshal`；
    3. `s.users.ListUsers(ctx)`（`token_bank.go:205`）：与同 tick 的 `registrationCapabilities`（`center/service.go:2617`）各做一次全量用户扫描，即每 30s 两次全量 `ListUsers`；
    4. `LoadServiceRegistry` 快照（`:216`）——每轮固定的第 2 次全量装载。注释（`:210-215`）说明此处已由“每用户解析”改为“每轮一次”，但同一轮里 `ResolveTokenBankServiceGroup` 已经先加载过一次，两次加载之间没有任何复用。
  - 每用户成本（循环 `:220-288`）：`ackDeliveredAutoSeqsTouched`（`:234` → `token_bank.go:323-355`）对每个用户无条件调用 `llmservice.TokenBankAutoSeq`（`token_bank_grant.go:596-603`）：拿进程级 `tokenBankGrantMu`，再 `loadTokenBankAutoSeq` 读一次 settings 并**反序列化整张 `email\n组 → seq` JSON map**（`:631-646`）。`UserNeedsTokenBankAutoTopUp`（`token_bank_grant.go:441`）经 `userCreditCoverage` 只读已加载的 `reg`，不额外查库——这一点是良好设计。若当前序号已有落库 grant 需要确认，则额外产生 `FinishTokenBankGrant` RPC 与 `AdvanceTokenBankAutoSeq`（`:608-625`：持锁读整张 map、改一个键、整体 `json.Marshal` 写回）。
  - 候选用户的放大（`:247-273`）：`UserNeedsTokenBankAutoTopUp` 为真时，**每次**都会 `LoadServiceRegistry` 重载（`:251`）后再次判定；拉取返回非“已知空/不足”错误时再重载一次（`:267`）。因此一轮里全量注册表解析次数 ≈ 2 + 2 × 候选用户数 + 1 × 产生确认的用户数；只有“所有用户余额充足且无确认”的稳态才等于 2。按注释（`:212`）记录的 208 用户 / 2.3 MB 注册表事故规模，每多一个候选用户就多解析约 2.3 MB JSON——量级待 Phase 0 实测，但结构上与“每轮只解析一次”的设计意图不符。
  - 推算例（估算，待基线与现网用户余额分布核实）：200 用户、注册表 2.3 MB、自动补款默认开启、心跳 30s——稳态每 30s ≈ 2 × 2.3 MB JSON 解析 + 2 次全量用户表扫描（与 HB-1 叠加）+ 200 次 settings 读（每次整张 seq map 反序列化，串行在 `tokenBankGrantMu` 上）；若其中 20 个用户低于阈值，再加约 40 次注册表装载（≈ 90 MB JSON 解析 / 30s）与相应 RPC。
- 影响：
  - 与 HB-1 叠加在同一条 30s 心跳链路上：`ListUsers` 全量扫描 ×2、全量注册表解析固定 ×2（有候选时按候选数线性放大）、每用户一次设置读，常驻 CPU/IO 与租户用户数成正比。
  - 这里的注册表读取**绕过**了 `llm_runtime_cache.go` 的 60s TTL 缓存与 singleflight，直接命中仓库 + JSON 解析，与 CPU-1 是同一热点但触发更频繁；`tokenBankGrantMu` 同时被自动补款读路径与 token bank 授予/扣款写路径持有，用户数越多持锁时间越长。
  - 资金正确性依赖“扣款前在新鲜注册表上再次判定”（`:250-257`），这一不变量必须保留；可优化的是装载次数、用户扫描次数、每用户设置读以及“先内存过滤再重载”的顺序。
- 方向（细节见 P2-8）：
  1. 每轮一次装载并复用：`ResolveTokenBankServiceGroup` 接受已加载的 `*Registry`（或先在 token bank 侧加载一次，同时用于选组与快照），消除首轮重复装载。
  2. 注册表读取走共享快照/缓存：与 P3-1 的不可变快照 + 代际失效、`llm_runtime_cache.go` 的 singleflight 机制合并，使 `RunTokenBankAutoOnce`、`registrationCapabilities`、计费路径共用同一快照源，而不是各自直连仓库。
  3. 自动序号不再每用户读 settings：整张 seq map 每轮读一次并在内存持有；`AdvanceTokenBankAutoSeq` 只写变更（或把 seq 迁入独立关系表，按 `(email, group)` 行 upsert），避免每次推进重写整张 map；锁改为按 key 分片或把设置读移出全局锁。
  4. 先过滤候选再重载：以当前快照对全部用户做内存判定，只有判定需要补款或存在待确认 grant 的用户才进入“重载 → 再判定 → 扣款”路径，并保留扣款前重判；无候选时整轮只取一次快照（命中快照缓存），零解析。
  5. 用户列表去重：在 `runPass` 里取一次 `ListUsers`，供 `RunTokenBankAutoOnce` 与 `registrationCapabilities` 共用，把每 30s 两次全量扫描降为一次；HB-1 清单摘要缓存落地后用户列表也进入缓存。
  6. 可观测与应急开关：每轮输出 `registry_loads / list_users_ms / seq_reads / candidates / pulls / duration_ms` 诊断日志或指标；把 `LoadTokenBankAutoSettings.Enabled=false` 作为线上应急关闭手段写入运维说明。
  7. 验收：稳态（无候选、无确认）一轮全量注册表解析 0 次（命中快照）或至多 1 次；`ListUsers` 每 30s ≤ 1 次；有候选时每个候选仅 1 次扣款前必要重载；`tokenBankGrantMu` 持锁时间不再随用户数线性增长；200 用户 / 2.3 MB 注册表规模下心跳 pass 耗时 p95 < 50ms（目标值以基线为准）。

**正面对照（第五轮核实，无需立项）**：
- hubcenter HA 本地推送队列（`hubcenter/internal/ha/service.go` 的 `broadcastLocalOp` / `enqueuePushOp` / `runPeerPushQueue`）：push 有 debounce，按 `haMaxPushBodyBudget` 走 `takePeerPushBatchBySize` 批量发送，失败批次由 `deferPeerPushBatch` 回退给 pull sync，避免失败重试风暴。
- hubcenter 路由刷新受门控：`HeartbeatHubWithSecret` 中 `refreshRoutes` 由 `routesDirty` 标志决定（`hubcenter/internal/hubs/service.go:5039-5054`），`markRoutesDirty`（`:414`）来自 `SetRouteSnapshotRefresher` 初始化，并非每次心跳强制重建路由快照——HB-1 中每次心跳阻塞的根因是注册行写入与逐邮箱清单同步，不是路由重建。
- hub 自动补款的内存判定（`userCreditCoverage` / `UserNeedsTokenBankAutoTopUp`）只读已加载注册表；“扣款前重载确认”是资金正确性要求，改造中必须保留。

### 3.7 HA 全量快照复制与远端 op 应用（第六轮复审新增）

**HA-1【P1】SkillMarket（及 SkillHub）每次写变更都触发整库快照导出、两次整库 JSON 序列化与整库 HA op 广播，对端整库重放。**

- 证据：
  - 触发面：`skillmarket.Store.emitSync`（`hubcenter/internal/skillmarket/ha_sync.go:97-130`）在几乎所有写操作后被调用，共 60+ 处，覆盖登录建会话、注销/吊销、密码修改、鉴权 token、用户/积分/评分/购买/提交/卡密/退款、API Key 分配、通知序列、问题报告，以及 5 分钟清理（`store_auth.go:65,85,110,119,149,174,189,216,243`、`store_user.go:24,51`、`store_credits.go:15`、`store_rating.go:19`、`store_purchase.go:23,52,61`、`store_submission.go:23,66,141`、`credits_service.go:91,133,186,302,337,372,400`、`apikey_service.go:108,131,149,181`、`redeem_cards_service.go:72,137,156,201`、`refund_service.go:130,206`、`notification_service.go:77,86,134`、`store_problem_reports.go:34,86,127,179,215,239,251`、`store_config.go:30`、`store_skill_id_ownership.go:111,137,154`；清理循环见 `hubcenter/internal/app/bootstrap.go:236-248`）。`CreateSession` 成功即 `emitSync`（`store_auth.go:144-152`），清理函数即使删除 0 行也无条件 `emitSync`（`:116-121,236-245`）。
  - 并发形态：`emitSync` 用 `beginSyncEmission` 做单飞合并，但循环体 `runSyncEmission` 结束前若 `syncPending` 置位就**立刻再 dump 一轮**（`ha_sync.go:119-129,180-200`）——只要 SkillMarket 持续有写操作，就有一个 goroutine 在后台背靠背执行整库 dump。
  - 单次发射成本：
    1. `DumpSnapshot`（`ha_sync.go:243-304`）逐表执行 **18 条全表 `SELECT`**（`dumpUsers` `:667-682`、`dumpTransactions` `:684-701`、`dumpRedeemCards` `:703-720` 等，无分页、无增量、不在同一只读事务内），把全表逐行 Scan 进内存；
    2. `AppendSkillMarketSnapshot` → `appendSnapshotUpsertIfChanged`（`hubcenter/internal/ha/service.go:3443-3470`）：对整份快照 `json.Marshal` + `sha256.Sum256` 与上次 hash 比较（相同则仅省去 append，dump/序列化/哈希成本已付出）；
    3. 变化时 `AppendUpsert` → `appendOp`（`service.go:1705-1707,1718-1759`）再次 `marshalPayload(payload)`（**第二次整库 JSON 序列化**）→ `AppendLocalWithVersion`（`hubcenter/internal/store/sqlite/ha_repo.go:26`，`BEGIN IMMEDIATE` + 去重比较 + `INSERT INTO ha_sync_ops`，整库 JSON 作为单行 payload 落库）→ `broadcastLocalOp` 入推送队列；
    4. 对端 `applySkillMarketSnapshotOp`（`service.go:2929`）→ `skillmarket.LoadSnapshot`（`ha_sync.go:306` 起）：在**单个写事务**里逐项对比再写全表（例如 `upsertSnapshotRedeemCard` `:722-747` 每行先 `SELECT` 一次再 `INSERT/UPDATE`），O(全表行数) 次读+写全部占着唯一写连接。
  - SkillHub 同构：`skill.SkillStore` 写操作共 10 处调用 `emitSync`（`hubcenter/internal/skill/store.go:186,309,594,735,762,779,844,1296,1317,1345`），每次 `DumpSnapshot` 整份内存目录并序列化整份快照（`hubcenter/internal/skill/ha_sync.go:80-98,120` 起）；数据在内存中，成本低于 SkillMarket，但同样整份序列化与整份 op 落库。
- 影响：
  - 成本 ≈ `SkillMarket 总行数 × 写操作次数`：一次登录（建会话）就触发一次 18 表全量导出 + 整库序列化 + SHA-256，即使 hash 未变化也照付 CPU 与读池；任一真实变更都会产生一份包含全部用户、积分流水、会话、token、问题报告等表的整库 JSON HA op，写入 `ha_sync_ops`（单行多 MB 级，待基线核实）并进入 push/pull 队列与对端 `LoadSnapshot` 的整库重放。
  - 与 §2.5 的历史裁剪叠加：生产 `history_max_retained_ops=20000`、保留 0.5 天，整库 op 会把 WAL、`ha_sync_ops` 与对端追平时间一起放大；对端重放占住 `max_write_open_conns=1` 的唯一写连接，期间在线写请求排队。
  - 注：当前 HA 设计已经具备兜底通道 `ForceBroadcastSkillMarketSnapshot`（`service.go:3664-3688`，历史裁剪/离线过久后的 catch-up）与 `ForceBroadcastSkillHubSnapshot`（`:3494-3520`），说明“整库快照”本应只用于初始化与追赶，而非每次写变更的常态通道。
- 方向（细节见 P3-9）：
  1. 写路径改为**实体级增量 op**（按用户、积分交易、购买/退款、评分、会话、API Key、卡密、问题报告等实体发单实体 upsert/delete op，复用现有 `applyEntityOp` 分派）；全量快照仅保留给 seed 与 force-broadcast catch-up。
  2. 过渡期：`emitSync` 加 debounce（200–500ms 合并窗口，而非 pending 立即背靠背 dump）；会话/鉴权 token/过期清理等高频小对象不参与整库广播（单独 op 或明确不复制）；hash 未变时跳过（需先只算变更集而非整库）；把 `appendSnapshotUpsertIfChanged` 已序列化的 `data` 直接交给 `appendOp`，消除第二次 `marshalPayload`。
  3. 对端：`LoadSnapshot` 改为只应用差异表/行，逐行 `SELECT` 比对改为 `INSERT ... ON CONFLICT DO UPDATE` 配合版本/时间条件，缩短大事务持锁时间。
  4. 验收：单条 SkillMarket 业务写（评分/购买/会话创建等）不再触发 18 次全表 `SELECT` 与整库双重 JSON；`ha_sync_ops` 中 SkillMarket op 的平均 payload 字节数下降 ≥ 90%（目标值按基线定）；对端 apply 无整库大事务长持锁。

**DB-9【P2】HA 远端 op 应用逐 op 直写事务，绕过写批处理；整批 `ApplyRemoteOps` 不合并事务。**
- 证据：`ApplyRemoteOps`（`hubcenter/internal/ha/service.go:2167-2185`）对批内每个 op 调用 `applyRemoteOp`（`:2192-2238`）：`HasApplied`（读池，`ha_repo.go:1066-1072`）、`versions.Get`（读）、`AppendRemoteIfMissing`（`ha_repo.go:200-223`：`r.db.ExecContext` 直接执行 `INSERT OR IGNORE INTO ha_sync_ops ...`，**每个 op 一个隐式写事务，未经 `execWrite`/批处理**）、`applyEntityOp`（实体各自写入）、`versions.Upsert`、`MarkApplied`（`ha_repo.go:1074-1080`，走 `execWrite` 批处理）。`MarkApplied` 已批量化、路由重建在批尾只做一次（`:2179-2183`）是正确设计。
- 影响：拉取批（生产 `pull_batch_size=100`，上限 50000）内每个 op 至少 1 次直写事务 + 2 次读查询；追平/补拉时会在唯一写连接上堆积大量串行小事务，拉长追平时间并与在线请求争写锁。
- 方向：批内聚合同批 op：`AppendRemoteIfMissing` 走批处理或在一个 `BEGIN IMMEDIATE`（每 N 个 op 一批）内提交 op 行与实体变更；`HasApplied`/`versions.Get` 在批开始时用一次 `IN` 查询批量取回；保持幂等（`INSERT OR IGNORE`/`ON CONFLICT DO NOTHING`/版本比较），批失败回退逐 op 以保留部分进度语义。

**DB-10【P2】HA 管理状态每次请求执行 20+ 次逐表 `COUNT(*)`，并加载最新快照 op 的大 `payload_json`。**
- 证据：`GetAdminStatus`（`hubcenter/internal/ha/service.go:1471`）每次调用 `listAdminSyncDetailOps`（`:1488` → `:1416-1424` → `hubcenter/internal/store/sqlite/ha_repo.go:256-296` 的 `ListLatestByEntityTypes`，`SELECT ... payload_json ...` 取出每个实体类型最新 op 的完整 payload，包括 SkillMarket/SkillHub 的整库快照；`buildAdminSyncDetails`（`:1329-1348`）只用 `Seq/OccurredAt/EntityType`，payload 取来即弃）与 `localSyncRecordCounts`（`:1208` 起，经 `:1555` 使用）：其中 SkillMarket 18 张表逐表 `SELECT COUNT(1)`（`skillmarket/ha_sync.go:205-241`）、Gossip 2 张表（`repositories_stub.go:2371-2381`），再加路由/系统设置/算力市场等 `Count`/`List`。
- 影响：管理后台若定期轮询 HA 状态，每次轮询都重扫多张业务表并反序列化/传输整库快照 payload（与 HA-1 的整库 op 叠加后更明显）。
- 方向：状态查询只选所需列（`seq, entity_type, occurred_at` 等，不取 `payload_json`）；各分类计数改为 30s 缓存、维护计数表，或由 `sqlite_master`/`MAX(seq)` 近似替代逐表 `COUNT(*)`。

**正面对照（第六轮核实，无需立项）**：HA 远端应用的路由重建在 `ApplyRemoteOps` 批尾只触发一次（`service.go:2173-2183`），不是每 op 重建；`HasApplied` 用读池、`MarkApplied` 走 `execWrite` 批处理（`ha_repo.go:1066-1080`）；`applyRemoteOp` 对过期/重复 op 只记 applied 不写 op 日志（`:2210-2222`，注释说明防止裁剪历史回流）。

### 3.8 后台刷新与循环（第六轮复审新增）

**CPU-10【P2】排行榜缓存每 5 分钟刷新：按租户 × 3 个周期重复扫描 `machine_heartbeat_log`（缺 `(tenant_id, heartbeat_at)` 索引），并逐用户 N+1 查身份。**
- 证据：`RankingCache` 默认 5 分钟刷新（`hub/internal/httpapi/user_rankings_cache.go:63-65,93-107`），`refresh`（`:111-168`）对每个租户 × daily/weekly/monthly 调 `computeEntry`（`:208-240`）：`SummarizeUserTokenUsage`（`hub/internal/store/sqlite/repositories_stub.go:3569-3657`，`user_usage_daily` 聚合 + 分批 `IN` 查 `users`/`user_identities`）与 `SummarizeUserDurations`（`:3697` 起，查询 `WHERE tenant_id = ? AND heartbeat_at >= ? AND heartbeat_at < ? ORDER BY user_id, heartbeat_at` 读 `machine_heartbeat_log`，Go 内逐行计算间隔）。索引只有 `idx_heartbeat_log_tenant_user_at (tenant_id, user_id, heartbeat_at)` 与 `idx_heartbeat_log_cleanup (heartbeat_at)`（`hub/internal/store/sqlite/migrations.go:1578-1579`）——谓词是 `tenant_id` 等值 + `heartbeat_at` 范围，缺少 `(tenant_id, heartbeat_at)` 前导，无法沿索引直接定位区间，且 monthly 的区间包含 daily/weekly，三个周期把同一批历史行重复扫 3 遍。
- `mergeUserRankingRows`（`hub/internal/httpapi/user_rankings_handler.go:129-205`）：对每个出现过的 userID 调 `rankingDisplayAccountForUser`（`:207` 起）→ `users.ListIdentitiesByUser`（`repositories_stub.go:1010-1030`，一次一查）——每个租户每个周期都按用户数 N+1 查询；仓库已有批量接口 `ListIdentitiesByUsers`（`:1032` 起，500 一批的 `IN` 查询）未使用；无 userID 的 token 行还逐条 `users.GetByTenantIdentity`（`:157`，`repositories_stub.go:984`）。
- 影响：周期读放大 ≈ 每 5 分钟 × 租户户数 ×（3 次心跳历史区间扫描 + N 次身份单查），与请求路径共用读池（生产 hubcenter read 4）。量级待 Phase 0 实测，但缺索引与 N+1 是确定的结构性成本。
- 方向：新增 `(tenant_id, heartbeat_at)`（或 `(tenant_id, heartbeat_at, user_id)`）索引并清理过期 heartbeat 行；三个周期合并为一次 monthly 区间扫描、在内存中按日/周窗口切分累加；`mergeUserRankingRows` 先收集全部 userID 批量 `ListIdentitiesByUsers` 与一次 `GetByTenantIdentity` 批量回填，消除 N+1；按租户活跃度跳过无用量租户，并给刷新耗时/查询数加日志。

**正面对照（第六轮核实，无需立项）**：
- SkillMarket 搜索走 FTS5（`sm_skill_fts`）+ 索引元数据表 `sm_skill_index`（`hubcenter/internal/skillmarket/search_service.go:69-107,119-159`），不是 `LIKE` 全表扫描；索引更新在单事务内完成。
- 工作流后台循环查询均有索引可用：`TimeoutTicker` 每 5 分钟 `GetPendingApprovals`（`hub/internal/store/sqlite/instance_store.go:184-215`，`status`/`node_type` 过滤命中 `idx_node_exec_status`，`migrations.go:1228-1229`）；`ConfirmationTracker` 每 5 分钟 `FindOverdue`（`hub/internal/workflow/confirmation_store.go:182-202`，`tenant_id + status`）与每小时 `FindCompletedWithoutConfirmations`（`instance_store.go:224-236`，`idx_wf_inst_tenant_status` + `idx_confirm_instance`，`migrations.go:1215,1285`）；`ReviewNotificationService` 每小时检查待审提交（`review_notifications.go:124` 起）；通知定时发布器每分钟 `PublishDue`（`notification/service.go:235-252`）；会话回收 `reapStaleSessions` 只遍历内存缓存（`session/service.go:842-864`）。
- 排行榜缓存的 `GetOrCompute` 有 inflight 去重与启动预热（`user_rankings_cache.go:93-107,265-321`），结构本身合理，问题集中在 `computeEntry`/`mergeUserRankingRows` 的查询成本（CPU-10）。

### 3.9 心跳路径的域路由重写与 HA op 放大（第七轮复审新增）

**HB-3【P0】hubcenter 每次心跳都无条件重写该 Hub 的全部域路由；delete→upsert 交替加时间戳变化打破 HA 去重，导致每心跳每域路由 2 条 HA op、每心跳至少一次空 `BEGIN IMMEDIATE`，对端因此每个同步周期重建路由快照。**

- 证据：
  - 调用链：`HeartbeatHubWithSecret`（`hubcenter/internal/hubs/service.go:1041-1054`）→ `registerHeartbeatHub`（`:1061`，入口即持进程级 `tenantAdminInventoryMu`）→ `update != nil`（hub 心跳体始终带 capabilities，见 HB-1）时依次执行 `updateHubRegistration`（`:1130`）、`recordHubInstance`（`:1133`）、`syncDomainRoutes(ctx, hub, corporateEmailDomains, now)`（`:1134`）、用户清单同步（`:1137-1145`）；锁外 `SyncHubHeartbeat`（节流 600s，`:1050`）与 `s.refreshRoutes(ctx)`（仅 `routesDirty` 为真才重建，`:1052`、`:5039-5047`）。
  - `syncDomainRoutes`（`hubs/service.go:4533-4609`）每次执行：`listHubDomainRoutesByHub` 读现有路由（`:4541`）→ 把所有非管理员路由记入 `removedRouteIDs`（`:4543-4552`）→ `s.routes.DeleteByHubID(ctx, hub.ID)` 删除该 Hub 全部路由行（`:4561`；`repositories_stub.go:1731-1737` 为 `r.db.ExecContext` 直写 DELETE，**未经 `writeBatcher`**）→ 对每个 corporate domain 重建路由并 `Upsert`（`:4575-4582`，`CreatedAt: now, UpdatedAt: now` `:4576`）→ 对每个租户域路由 `Upsert`（`:4584-4598`，`CreatedAt: now, UpdatedAt: now` `:4590`）→ 对保留的管理员路由改 `route.UpdatedAt = now` 后 `Upsert`（`:4599-4607`）。`hubDomainRouteRepo.Upsert`（`repositories_stub.go:1595-1618`）同样是直接 `ExecContext`，未走 `r.batch`。
  - 每次 `Upsert` 都伴随 HA 追加：`s.sync.AppendHubDomainRoute`（`:4580-4582,4594-4596,4604-4606`，函数见 `ha/service.go:3321-3331`）与对每个被删路由的 `s.sync.DeleteHubDomainRoute`（`:4565-4573`，函数见 `ha/service.go:3427-3432`）。
  - 去重为何失效：`AppendUpsert` → `appendOp`（`ha/service.go:1718-1759`）→ `AppendLocalWithVersion` → `appendLocalWithVersion`（`ha_repo.go:26-135`）：内存预检只在 `PayloadHash` 相同且等于上次缓存时生效（`:35-41`），而路由载荷带 `created_at`/`updated_at = now`，哈希每次心跳都变，预检必不命中；随后开 `BEGIN IMMEDIATE`（`:49`）查最新 op（`:63-70`）并用 `haPayloadEquivalent`（`:138-170`，规范化时仅去掉 `updated_at`/`created_at`，且要求 `op_type` 相同）判断：
    - **域路由 / 租户域路由**：每次心跳先 `AppendDelete`（载荷 `{"id":...}`），最新 op 是上一次的 upsert（`op_type` 不同、载荷不等价）→ **插入 delete op**；随后 `AppendUpsert` 带新时间戳，最新 op 是刚插入的 delete（不等价）→ **插入 upsert op**。即**每心跳每域路由 2 条 HA op、2 次 `BEGIN IMMEDIATE` 写事务**（`:96-125` 写 `ha_entity_versions` + `ha_sync_ops`）。
    - **管理员保留路由**：上一次 op 是 upsert，规范化载荷相等 → 不插 op，但**每次心跳仍执行一次 `BEGIN IMMEDIATE` + SELECT + COMMIT 空事务**（`:49-81`）。
  - `recordHubInstance`（`:1133`）→ `AppendHubInstance`（`ha/service.go:3285-3293`）在心跳里把 `LastSeenAt`/`UpdatedAt = now` 的 hub 实体发往 HA：内存预检不命中 → `BEGIN IMMEDIATE` → 规范化载荷（`normalizedNoisyHAPayload` 去掉 `updated_at`/`created_at`/`last_seen_at`，`ha_repo.go:156-170`）与原 op 相等 → 提交空事务；**每心跳一次空写事务**。
  - 对端放大：`EntityHubDomainRoute` 与 `EntityHubInstance` 都在 `entityAffectsRouteSnapshot`（`ha/service.go:2240-2247`）内；对端 `ApplyRemoteOps`（`:2167-2185`）每批只要应用了任一此类 op 就调用 `s.refresher.Rebuild(ctx)`（`:2181-2183`）。`entry.Service.Rebuild`（`hubcenter/internal/entry/service.go:154-187`）对 `hubs` / `links` / `routes` / `blockedEmails` / `blockedIPs` 各做一次全量 `ListAll`（`:155-174`）、读注册策略（`:175`），并对 `snap` 与 `adminSnap` 各调一次 `loadInvitationCodeRoutes`（即 `invitationCodeRoutes.ListAll` 执行两次，`:178-183,189-209`），最后构建并替换两份路由快照。生产 HA `sync_interval_seconds=5`，意味着只要任一 Hub 心跳产生上述 op，所有节点每个同步周期都会做一次 6–7 次全表读取 + 全量快照重建。
  - 本地节点缺口：`syncDomainRoutes` 自身不调用 `markRoutesDirty`，`HeartbeatHubWithSecret` 末尾的 `refreshRoutes(ctx)` 仅在 `routesDirty.Swap(false)` 为真时重建（`:5039-5047`），因此本地路由快照不会因心跳中的域路由变化而重建（除非其他路径置脏）——这是顺带发现的一致性问题，建议在 HB-3 修复时一并处理。
- 影响：
  - 单 Hub 单次心跳的写放大约为：1 次 DELETE + (D + T + A) 次直写 Upsert（D=corporate domains，T=租户域路由，A=管理员保留路由）+ (D + T) × 2 条 HA op（每条 1 次 `BEGIN IMMEDIATE` + 2 次 SELECT + 2 次写）+ A 次空 `BEGIN IMMEDIATE` + 1 次 `hub_instance` 空 `BEGIN IMMEDIATE`，且全部在进程级 `tenantAdminInventoryMu` 临界区内——D/T/A 越大，锁持有时间与单写队列占用越长，其他 Hub 心跳、管理员变更排队。
  - 即使路由集合完全没有变化，上述写入与 op 也每 30s 重复一次（与 HB-1 叠加）；集群侧每条 op 都要被对端拉取、应用并触发路由快照全量重建，N 个 Hub 心跳意味着整个集群每个同步周期都在重建路由快照，同时 `ha_sync_ops`、WAL 被无实际变化的 op 持续填充。
- 方向（细节见 P2-9）：
  1. `syncDomainRoutes` 改为**集合差异同步**：先按 `route.ID` 建现有路由 map，计算目标集合（域路由、租户域路由、管理员保留路由），只在新增/删除/字段变化时执行 DELETE / Upsert / `AppendDelete` / `AppendUpsert`；集合一致直接返回 `changed=false`，不删不写不追加 op。
  2. 既有路由的 `created_at` 保留原值，内容未变时不更新 `updated_at`；管理员保留路由只在确实变化时写库和追加 op。
  3. `AppendHubInstance` 在心跳路径仅在注册字段变化时调用（`last_seen_at` 交由 `SyncHubHeartbeat` 的节流同步），或让载荷哈希不包含 `last_seen_at`/`updated_at`，使内存预检命中，消除每心跳一次空 `BEGIN IMMEDIATE`。
  4. `syncDomainRoutes` 返回 `changed`；`registerHeartbeatHub` 在 `changed` 时标记路由脏（`markRoutesDirty`），由心跳末尾的 `refreshRoutes` 重建，顺带补齐本地快照不重建的缺口；HA 路由 op 只在实际变化时产生。
  5. 验收：路由集合未变的心跳对域路由/实例产生 0 条 HA op、0 次 `BEGIN IMMEDIATE`；路由变化时 op 数 = 实际变化行数；对端在无变化心跳期间不重建 `entry` 路由快照；`ha_sync_ops` 中 `hub_domain_route` 类 op 的日增量下降至与真实变更一致。

**正面对照（第七轮核实，无需立项）**：
- hub LLM 用量与访问日志累加器：待写缓冲在 flush 时整体 swap 后按租户写，失败 requeue（`hub/internal/httpapi/llm_usage_buffer.go:248-258,376-404`、`llm_endpoint_access_logs.go:110-160`）；访问日志表路径只追加本批条目与计数、不重读重写整份文档（`:366-388`）；用量按 provider 用量 / 积分扣费 / 用量报表分批落库。次要观察：两者后台 flush 用 `context.Background()` 且无单次超时（受 `busy_timeout` 限制），ticker 循环不监听退出信号（进程生命周期内常驻）。
- hubcenter 入口解析读取内存快照（`entry/service.go:262` 起），本身是正确设计；其 `Rebuild` 的开销（6 次全表加载 + 构建两份快照）只在脏或 HA 应用路由 op 时触发——问题在于 HB-3 让其被无变更的心跳反复触发。

---

## 4. 目标与验收指标

### 4.1 目标（Phase 0 基线后冻结数值）

1. **CPU**：在相同负载回放下，hub 与 hubcenter 进程 CPU（核秒/千请求）下降 ≥ 30%；SQLite 相关符号在 pprof 中的占比可解释。
2. **SQLite 写并发**：单写者不增加（保持 1）；同一负载下写事务次数下降 ≥ 50%，平均批内语句数上升；`SQLITE_BUSY`/重试次数不上升；WAL 文件大小稳定在阈值内。
3. **延迟**：核心接口 p95 不劣化，写队列等待 p99 下降或持平。
4. **可维护性**：hub/hubcenter 的 SQLite Provider 代码只存在于 `corelib` 一处，两边仅保留配置映射与业务仓库；共用层单测覆盖率不低于现有两份之和。
5. **负载能力**：同等硬件与 CPU 预算下，压测吞吐 ≥ 现状 1.5×（目标值按基线调整），长稳 2 小时无写队列持续堆积、无 WAL 失控。

### 4.2 观测口径（必须统一后再比）

| 指标 | 来源 | 说明 |
|---|---|---|
| 进程 CPU / goroutines / heap | pprof 6060 / 6061 + `runtime/metrics` | 采样窗口固定 30s |
| 写事务次数 / 批大小分布 / flush 耗时 | 共用层 hook | 按 interactive/batch/coalesce 分类 |
| busy 重试次数与最终失败数 | 共用层 hook | 区分 `SQLITE_BUSY` 与 `SQLITE_BUSY_SNAPSHOT` |
| 读查询耗时 top-N /  slow query | 共用层 hook | 阈值可配（默认 100ms） |
| coalescer pending / batcher queue depth | 共用层 | 暴露当前值与峰值 |
| 检查点耗时 / WAL 字节 / freelist 页 | 检查点循环 + 现有 dbmaint | hubcenter 已有部分 |
| 注册表加载次数 / 耗时 | hub 缓存层 | 按租户与触发原因 |
| Token Bank 自动补款每轮注册表装载次数 / 候选数 / 耗时 | hub 诊断日志（P2-8） | 与心跳同窗口采集 |
| HA 复制滞后（ops 数/秒）与 pull 批大小 | hubcenter HA | 已有游标，补指标 |
| HA 各实体 op 的平均/最大 payload 字节数、单批 apply 的写事务数与耗时 | hubcenter HA 诊断 | 第六轮新增（HA-1 / DB-9） |
| 排行榜缓存刷新耗时 / 每轮查询次数 | hub 诊断日志 | 第六轮新增（CPU-10） |
| 路由快照 Rebuild 次数 / 原因 / 耗时 | hubcenter 诊断 | 第七轮新增（HB-3） |

---

## 5. corelib 共用数据库能力设计

### 5.1 目标与非目标

- 目标：把"如何可靠、可观测、可并发地使用 SQLite"沉淀为 `corelib` 的一个无业务依赖的包，供 hub、hubcenter 直接使用；未来 MaClawSrv / datasrv / `corelib/agentservice` 等 SQLite 使用方可渐进接入。
- 非目标：不把各服务的表结构、迁移脚本、仓库接口搬进 corelib；corelib 只提供连接、pragma、事务、批处理、合并、检查点、指标、迁移执行器接口。
- 与现有 `corelib/database/manager.go` 的关系：该包是面向用户数据源的**多引擎适配器管理器**（SQLite/MySQL/PostgreSQL/SQL Server 的 profile、审批、异步任务、结果集管理），不是服务内部存储的连接/并发层，也没有 Writer/Reader 双池、批处理与合并。因此新建同级的 `corelib/sqlitex`（或 `corelib/store/sqlitex`），不把运行期存储能力塞进 `manager.go`。

### 5.2 建议包与文件布局

```
corelib/sqlitex/
  config.go        Config 与默认值、校验（含 write conns == 1 的可选约束）
  provider.go      Provider{Write, Read, Batch, Coalesce} + Open/Close/Stats
  connector.go     pragmaConnector（每次 Connect 应用 pragma）
  txguard.go       txResetConn/trackedTx（来自 hubcenter 的防泄漏实现）
  busy.go          IsBusy / BusySnapshot 判定
  tx.go            WithImmediateTx / WithReadTx / ExecImmediate（含忙重试与退避）
  batcher.go        WriteBatcher（来自现有 batcher.go，吸收 BillingWriteBatcher 的逐 job 回执 / flush 超时 / panic 隔离 / 队列满同步回退）
  coalesce.go       WriteCoalescer（来自 hub；失败语义改为有界重排）
  checkpoint.go     Checkpointer（PASSIVE/TRUNCATE/incremental_vacuum 可配）
  maintenance.go    AutoVacuumMode/FreelistCount/Vacuum 等只读辅助
  metrics.go        Hooks 接口与默认 no-op 实现
  migrate.go        Migration 执行器接口（按版本号执行、记录表；各服务提供 SQL）
  sqlitex_test.go   共用行为测试 + 参数化压测/基准
```

### 5.3 关键 API 草案

```go
package sqlitex

type Config struct {
    DSN                    string
    WAL                    bool
    BusyTimeoutMS          int
    MaxReadOpenConns       int
    MaxReadIdleConns       int
    MaxWriteOpenConns      int
    MaxWriteIdleConns      int
    BatchFlushMS           int
    BatchMaxSize           int
    BatchQueueSize         int
    CoalesceFlushMS        int
    CoalesceMaxBatch       int
    CacheSizeKB            int
    MmapSizeBytes          int64
    CheckpointIntervalSec  int
    CheckpointTruncateEvery int
    IncrementalVacuumPages int
    AutoVacuum             string // "", "none", "full", "incremental"
    DisableCheckpointer    bool
    Hooks                  Hooks
}

type Hooks interface {
    OnWrite(kind WriteKind, statements int, d time.Duration, err error)
    OnBusyRetry(kind string, attempt int, err error)
    OnSlowQuery(query string, d time.Duration)
    OnFlush(kind WriteKind, pending int, d time.Duration, err error)
}

type Stats struct {
    WriteDB, ReadDB                    sql.DBStats
    BatchQueueDepth, BatchQueueCap     int
    BatchFlushed, BatchStatements      uint64
    BatchFailures, BatchRetries        uint64
    CoalescePending, CoalesceFlushed   int
    CoalesceDropped, CoalesceRequeued  uint64
    BusyRetries, BusyFailures          uint64
    CheckpointTotal, CheckpointLastMS  uint64
}

type Provider struct {
    Write    *sql.DB
    Read     *sql.DB
    Batch    *WriteBatcher
    Coalesce *WriteCoalescer
}

func NewProvider(cfg Config) (*Provider, error)
func (p *Provider) Close() error
func (p *Provider) Stats() Stats // sql.DBStats + 队列/合并/重试计数

func WithImmediateTx(ctx context.Context, db *sql.DB, opts ..., fn func(tx *sql.Tx) error) error
func ExecImmediate(ctx context.Context, db *sql.DB, query string, args ...any) (sql.Result, error)

func (b *WriteBatcher) ExecContext(ctx context.Context, query string, args ...any) error
func (b *WriteBatcher) ExecBatch(ctx context.Context, stmts []Stmt) []error // 新：同实体多条语句一次入批

func (c *WriteCoalescer) Set(key, query string, args ...any)
func (c *WriteCoalescer) Pending() int
```

### 5.4 行为统一决策（把两边差异收敛成单一语义）

| 分歧点 | 统一选择 | 依据 |
|---|---|---|
| pragma 应用方式 | 统一用 `pragmaConnector` 在每次 `Connect` 应用全部连接级 pragma（含 `cache_size`）；兼容 DSN 已有 `_pragma` 不重复注入；`auto_vacuum` 仅在 writer 上先于 `journal_mode=WAL` 执行；`mmap_size` 失败不阻断启动但记录一次日志 | 修复 hub `cache_size`/`mmap_size` 只覆盖一个连接的问题；顺序约束来自 hubcenter 的实测注释（`:548`） |
| 检查点 | 默认 `PASSIVE` 每 tick，`CheckpointTruncateEvery` 次后 `TRUNCATE`；`IncrementalVacuumPages > 0` 且 `auto_vacuum=incremental` 时执行 `incremental_vacuum(chunk)`（Query + 全量 Next 才会真正执行，沿用 hubcenter 注释） | 合并两套优点 |
| 事务保护 | 启用 `txResetConn` | 防止 raw BEGIN 泄漏导致后续 `cannot start a transaction within a transaction` |
| 忙重试 | `WithImmediateTx` 内建 `SQLITE_BUSY`/`SQLITE_BUSY_SNAPSHOT` 重试（默认 3 次，50–200ms 抖动退避，总时长受 ctx 约束） | 两边都需要，目前只有 hubcenter 有零散实现 |
| 批失败重放 | 先区分约束类错误（逐条定位）与忙/锁类错误（整批退避重试）；重放必须保留每个 job 的 ctx 取消检查 | 避免把瞬时锁错误放大成逐条风暴 |
| `WriteCoalescer` | 两边都启用；hubcenter 先接入 `hubRepo.UpdateHeartbeat` 等最后值列 | hub 已验证该模式 |
| `WriteCoalescer` 失败语义 | begin/commit 失败时有界重排（保留本轮 pending 到下一轮，设最大重试次数与丢弃计数）；单条失败回滚后隔离重放；全部进入 `Hooks`/`Stats` | 现状静默丢弃且不可观测（`write_coalesce.go:170-192`） |
| 批处理确认/超时/隔离 | 保留逐 job 回执；flush 统一 15s 超时（吸收 `BillingWriteBatcher`）；worker panic 隔离；队列满时的同步回退由调用方策略决定；flush ctx 随 `Close` 取消 | 三套实现收敛为一套语义（§2.7） |
| 指标 | `Hooks` 注入，hub/hubcenter 在各自诊断端点暴露文本或 JSON | 不把监控栈强加给 corelib |

### 5.5 迁移步骤（每一步可独立合入与回滚）

1. 新建 `corelib/sqlitex`，把现有 `batcher.go`、`write_coalesce.go`、`provider.go` 的通用部分搬入；先保留原包 API 不变。
2. hub 与 hubcenter 的 `internal/store/sqlite` 改为 `type Provider = sqlitex.Provider` + `Config` 字段映射；删除重复 `batcher.go`。
3. 把两边已有的 `provider_pragma_test.go`、`busy_test.go`、`stress*_test.go` 参数化后移入 `sqlitex` 作为共用测试集；原包测试保留配置映射断言。
4. hub 补 `txResetConn` 与 `incremental_vacuum` 配置，并修复 `cache_size`/`mmap_size` 只覆盖单连接的问题；hubcenter 补 `Coalesce` 配置与 `UpdateHeartbeat` 合并；`llmservice.BillingWriteBatcher` 改为 `sqlitex` 批处理之上的薄适配层，保留其逐 job 回执与超时语义。
5. 在 hub/hubcenter 诊断端点输出 `Provider.Stats()` 与 `Hooks` 计数；用 Phase 0 的回放负载对比迁移前后（预期行为等价、指标口径一致）。
6. 后续再推动 MaClawSrv / datasrv 等调用方接入（另行立项）。

---

## 6. 分阶段优化计划

### Phase 0：基线与观测（P0，建议 3–5 人日）

| 任务 | 内容 | 产出/验收 |
|---|---|---|
| P0-1 | 采集生产 pprof（`go tool pprof http://127.0.0.1:6060/debug/pprof/profile?seconds=30`、6061 同理）与 heap/goroutine；同时记录进程 RSS、GOMAXPROCS、SQLite 文件与 WAL 大小；从现网日志提取 hubcenter `[hubcenter][db] maintenance …`（file_bytes / wal_bytes / freelist_pages / pending_ops）序列 | 基线报告：top CPU 符号、SQLite 相关占比、WAL/freelist 趋势 |
| P0-2 | 写一个回放/压测脚本（Go 或 k6）：WS 心跳、管理列表、入口解析、注册表读取、HA ops 追加与拉取、LLM 代理流式回放 | 可重复的基准负载与结果表 |
| P0-3 | 跑通现有基准：`go test -bench . -benchmem ./hub/internal/store/sqlite ./hubcenter/internal/store/sqlite`，记录基线 | benchstat 基线文件入库 |
| P0-4 | 在关键路径加临时计时或直接进入 Phase 1 的 Hooks（推荐后者，避免两遍改动） | 写事务数/tx 分布、busy 次数、各后台循环耗时 |
| P0-5 | 冻结 §4.1 的数值指标 | 基线阈值表 |

### Phase 1：corelib 共用数据库层（P0，建议 5–8 人日）

- 按 §5 设计实现 `corelib/sqlitex`，完成 hub/hubcenter 切换；批处理层按 §2.7 吸收三套实现的差异决策（逐 job 回执、15s flush 超时、panic 隔离、coalescer 有界重排），并补齐 `Stats` / `Hooks`。
- 验收：现有 `hub/internal/store/sqlite`、`hubcenter/internal/store/sqlite` 全量测试通过；两份 Provider 代码删除；`provider_pragma_test`、`busy_test`、`stress*` 用例在共用层通过；新增用例覆盖 `cache_size` 在全部连接生效、`auto_vacuum` 先于 WAL、coalescer 失败重排；基线对比无性能回退（CPU 波动 < 3%）。

### Phase 2：SQLite 并发与写路径治理（P0/P1，建议 8–12 人日）

| 任务 | 内容 | 预期收益 |
|---|---|---|
| P2-1 | hubcenter 接入 coalescer：`hubRepo.UpdateHeartbeat`、其余最后值状态列；`heartbeatWriteThrottle` 保留为第一层 | 心跳类 UPDATE 语句数按活跃 hub 合并，写事务次数下降 |
| P2-2 | 批处理失败分类与退避；`BEGIN IMMEDIATE` 统一；flush 超时；`ExecBatch` 让同事务多条语句一次入批 | 尾部延迟下降，busy 失败可控 |
| P2-3 | 写队列分级（interactive/bulk/background）+ 队列深度/等待时间指标；已取消 job 清理 | 突发负载下交互延迟稳定 |
| P2-4 | hub 引入 `TRUNCATE`/incremental vacuum 配置；两服务检查点参数统一并按基线调优 | WAL/freelist 稳定 |
| P2-5 | 读池隔离：报表/导出走独立只读池；统一查询超时；对列表/报表查询补 `EXPLAIN QUERY PLAN` 回归 | 读并发提升，长查询不阻塞请求 |
| P2-6 | 基于基线的参数调整：hubcenter read 4→8（若内存允许）、`cache_size`、`mmap_size`、`coalesce_flush_ms`、`batch_flush_ms` | 按实测数据定参，写入配置示例 |
| P2-7 | **心跳链路治理（HB-1，见 §3.4）**：hub 清单摘要/缓存/变更才发 + 独立分片清单接口；hubcenter 摘要相同跳过同步、一次建 map 做差异批量 Upsert/Delete、`UpdateRegistration` 仅变化时写、缩小 `tenantAdminInventoryMu` 临界区、避免每心跳清空 `authCache` | 心跳成本与用户数解耦；解除全局锁串行；消除每邮箱直写与读放大；修复 64KiB 载荷上限风险 |
| P2-8 | **心跳周期内 Token Bank 自动补款收敛（HB-2，见 §3.6）**：`runPass` 共用一次 `ListUsers`；`ResolveTokenBankServiceGroup` 复用首轮注册表；注册表加载走共享快照/缓存（与 P3-1 合并实施）；自动序号整张 map 每轮读一次、推进改增量写或迁关系表、锁分片；先内存过滤候选再重载（保留扣款前确认）；补每轮诊断指标与应急关闭说明 | 稳态每 30s 注册表解析 2 次 → 0–1 次；`ListUsers` 减半；无候选零重载；`tokenBankGrantMu` 持锁时间与用户数解耦 |
| P2-9 | **心跳域路由差量同步（HB-3，见 §3.9）**：`syncDomainRoutes` 改集合 diff，仅对新增/删除/变化路由执行 DELETE/Upsert 与 HA 追加；无变化直接返回 `changed=false`；既有路由保留 `created_at`、无变化不更新 `updated_at`；`AppendHubInstance` 仅注册字段变化时发或哈希剔除 `last_seen_at`/`updated_at`；`changed` 时 `markRoutesDirty` 并补本地快照重建；路由表写入改走批处理 | 无变化心跳的域路由/实例 HA op 与空 `BEGIN IMMEDIATE` 降为 0；`tenantAdminInventoryMu` 临界区缩短；对端不再因无变化心跳重建路由快照 |

### Phase 3：CPU 热点治理（P1/P2，建议 8–12 人日）

| 任务 | 内容 | 预期收益 |
|---|---|---|
| P3-1 | 注册表/账务快照化：读路径只读不可变快照 + 代际失效；维护循环先查水位/dirty 标记再决定加载；减少每 60s 必然重载 | 去掉空转 CPU 与 TTL 到期尖峰 |
| P3-2 | `serviceRegistryMu` 按租户分片；`globalLLMRuntimeCache` 读路径用原子快照 | 降低跨租户与读写锁争用 |
| P3-3 | 后台循环统一调度：合并同频任务、错峰、空转短路（COUNT/水位先行）、低频窗口；评审并减少可去掉的循环 | 后台 CPU 与写争用下降 |
| P3-4 | HA 复制：自适应拉取间隔（无变更降频）、同实体短时变更合并、载荷大小分档 gzip、避免超大单 op | HA CPU 与网络下降，复制滞后稳定 |
| P3-5 | 序列化与分配：`sync.Pool` 复用 buffer/encoder/gzip writer；事务与锁外做 JSON/加解密；大响应流式化 | 分配次数与 GC CPU 下降（与 12-16 文档 F4–F6 合并执行） |
| P3-6 | 日志与诊断：高频路径降级/采样；诊断数据走批写 | 小但确定的 CPU/IO 收益 |
| P3-7 | 驱动评估：同基准对比 modernc 与 cgo SQLite 构建，给出是否切换的结论（测量驱动，不在主线上直接替换） | 可能获得最大单项 SQLite CPU 降幅 |
| P3-8 | 后台扫描与全局锁收口（CPU-9、DB-8）：botmgmt sweep 改为变更驱动 + 空转短路 + 按用户分片/超时；机器用量快照在 runtime 内存缓存上次值，跳过读前检查 | 去掉 O(用户数)/2min 的锁内读；省掉每次心跳的一次读查询 |
| P3-9 | **HA 复制治理（HA-1、DB-9、DB-10，见 §3.7）**：SkillMarket/SkillHub 写路径改为实体级增量 op（快照只留 seed 与 force-broadcast）；过渡期 `emitSync` 加 debounce 并排除会话/token 等高频小对象，复用已序列化字节消除二次 `json.Marshal`；`ApplyRemoteOps` 按批合并写事务、批内一次 `IN` 查 applied/versions、`AppendRemoteIfMissing` 改批量；`GetAdminStatus` 不取 `payload_json`、逐表 COUNT 改 30s 缓存/维护计数 | 单条 SkillMarket 写不再触发 18 表全量导出与双序列化；HA op 平均体积降一个量级；追平批写事务数从 O(op 数) 降到 O(批数)；状态请求不再加载整库快照与全表计数 |
| P3-10 | **排行榜缓存刷新降本（CPU-10，见 §3.8）**：补 `machine_heartbeat_log(tenant_id, heartbeat_at)` 索引并清理过期行；三周期合并为一次区间扫描后内存切分；`mergeUserRankingRows` 改用 `ListIdentitiesByUsers` 批量查询；跳过无用量租户 | 每 5 分钟从 3×租户 次历史扫描 + 逐用户 N+1 变为每租户一次扫描 + 常数次批量查询 |

### Phase 4：负载验证与回归门禁（P1，建议 3–5 人日）

- 用 Phase 0 的回放脚本跑改造后版本：吞吐、p95/p99、CPU、写事务数、busy 次数、WAL 大小对照基线。
- 2 小时 soak：无写队列持续堆积、内存无持续增长、HA 复制滞后回到稳态。
- CI 门禁：`sqlitex` 共用基准 + `hub`/`hubcenter` 关键 benchmark 用 benchstat 比较，回退超过阈值即失败；`EXPLAIN QUERY PLAN` 回归用例必须保持通过。
- 生产灰度：单节点滚动（hub 先灰一台；hubcenter 按 hc-3 → hc-2 → hc-1），观察 pprof、WAL、busy 指标后再全量。

---

## 7. 风险与回滚

| 风险 | 缓解 |
|---|---|
| 共用层迁移改变事务/pragma 行为，导致数据正确性问题 | 行为对齐测试先行；Provider 切换与 coalescer 接入拆成两个独立变更；token bank 资金路径禁止合并 |
| coalescer 在进程崩溃时丢失最后几秒的最后值写入 | 仅用于可重算/可重发字段（last_seen_at、status、preview）；关键字段不走 coalescer；Close 时同步 flush（现有实现已如此） |
| coalescer 在写锁短暂不可用（begin/commit 失败）时丢数据且不可见 | 共用层改为有界重排 + 丢弃计数指标；仅用于最后值字段，丢一轮可由下一次心跳/预览覆盖 |
| 批处理重试策略改动放大失败范围 | 约束错误与锁错误分类；保留现有"逐条重放"作为约束错误路径；灰度观察 busy 指标 |
| WAL 增大或 checkpoint 卡顿 | 检查点保持在读池；TRUNCATE 低频；按 WAL 字节指标设告警 |
| HB-1 改造期间新旧 Hub 清单协议并存 | 新字段（digest/分片接口）与旧全量字段双写一个版本周期；hubcenter 对不带摘要的旧 Hub 保留现有路径；灰度先升 hubcenter 再升 hub |
| HB-2 改造弱化或误删“扣款前在新鲜注册表上重判”，导致自动补款重复扣款或基于旧快照决策 | 明确不变量：`UserNeedsTokenBankAutoTopUp` 的首次判定只用于过滤候选，实际扣款前必须在新鲜快照上重判（保留 `token_bank.go:250-257` 语义）；共用快照时带代际号，过期即重载；补资金路径单测（重复 tick 幂等、授予/扣款并发、确认窗口回退） |
| HA-1 增量 op 与历史全量快照 op 并存（滚动升级、裁剪后 catch-up） | 保留 SkillMarket/SkillHub 全量快照 op 作为初始化与 force-broadcast 兜底，新节点继续兼容 `LoadSnapshot` 应用路径；增量 op 使用新实体类型/版本字段，旧快照应用路径不改语义；实体级 op 幂等（按 id + 版本/时间比较）；灰度先升 follower 再升 leader |
| DB-9 批合并写事务失败时整批回滚，丢失部分已应用的远端 op 进度 | 批内操作保持幂等（`INSERT OR IGNORE` / `ON CONFLICT DO NOTHING` / 版本比较）；批失败时回退为逐 op 应用以保留现有部分进度语义；控制批大小（50–100 op）与超时，避免长持唯一写锁 |
| HB-3 差量同步遗漏删除项导致旧域路由残留（或误删管理员路由） | 以 `route.ID` 集合 diff 实现并保留管理员前缀保留规则；单测覆盖：无变化心跳零写入零 op、域新增/删除/改名、租户域路由变更、管理员路由保留；灰度期间对比 `ha_sync_ops` 增长率与路由解析结果一致性 |
| cgo 切换带来构建复杂度 | 仅作为 Phase 3 评估项，有基准结论再讨论；默认构建不变 |
| 读池连接数增加导致内存/文件句柄上升 | 共用层提供内存预算校验（连接数 × cache）；先测量后调参 |

---

## 8. 优先级总表

| 编号 | 优先级 | 阶段 | 工作量（人日，估） | 依赖 |
|---|---|---|---|---|
| DB-1 / 共用层 | P0 | Phase 1 | 5–8 | Phase 0 的 Hooks 口径 |
| DB-6 观测 | P0 | Phase 0 + Phase 1 | 2 | 无 |
| DB-2 coalescer（hubcenter） | P0 | Phase 2 | 2 | Phase 1 |
| DB-3 事务形态统一 | P0 | Phase 2 | 2–3 | Phase 1 |
| CC-1 写队列分级 | P0 | Phase 2 | 2–3 | Phase 1 |
| HB-1 心跳全量清单与逐邮箱同步 | P0 | Phase 2 | 4–6 | Phase 1 的指标；可与 Phase 1 并行设计 |
| HB-2 心跳周期 Token Bank 自动补款 | P0 | Phase 2 | 3–5 | Phase 1 指标；与 HB-1 / CPU-1 共享注册表快照方案 |
| HA-1 SkillMarket/SkillHub 全量快照 HA 复制 | P1 | Phase 3 | 4–6 | Phase 0 的 op 尺寸分布；与 CPU-4 同批实施 |
| DB-9 HA 远端 op 应用逐 op 直写 | P2 | Phase 3 | 1–2 | 与 HA-1 同批 |
| DB-10 HA 管理状态逐表 COUNT 与 payload 加载 | P2 | Phase 3 | 1 | 无 |
| CPU-10 排行榜缓存刷新（缺索引 + N+1） | P2 | Phase 3 | 1–2 | 无 |
| HB-3 心跳路径域路由重写与 HA op 放大 | P0 | Phase 2 | 2–3 | 与 HB-1 同函数同锁，建议同一批改动 |
| CPU-9 botmgmt sweep 与全局锁 | P2 | Phase 3 | 1–2 | Phase 0 指标 |
| DB-8 心跳用量快照读前检查内存化 | P2 | Phase 3 | 1 | 无 |
| CPU-1 注册表读/维护空转 | P0 | Phase 3 | 3–5 | 基线 pprof 确认占比 |
| CPU-2 / CC-3 锁分片 | P1 | Phase 3 | 2 | CPU-1 快照化 |
| DB-4 / DB-5 / CC-2 配置与读隔离 | P1 | Phase 2 | 2–3 | 基线 |
| CPU-3 后台调度 | P1 | Phase 3 | 3 | 指标 |
| CPU-4 HA 复制 | P1 | Phase 3 | 3 | 指标 |
| CPU-5 / CPU-6 分配与日志 | P2 | Phase 3 | 2–3 | 无 |
| DB-7 驱动评估 | P2 | Phase 3 | 2–3 | 独立基准 |
| Phase 4 验证与门禁 | P1 | Phase 4 | 3–5 | 全部 |

---

## 9. 附录：证据索引与采集命令

### 9.1 关键代码位置

- hub Provider / 合并 / 检查点：`hub/internal/store/sqlite/provider.go`（连接 pragma `:162-190`，`applyPragmas` `:234-266`，`cache_size` `:249`，`mmap_size` `:262`）、`write_coalesce.go`（`flush` `:134`，`flushBatch` `:162-192`，`flushBatchSkipFailing` `:194`）、`batcher.go`（`flush` `:176-240`，`BeginTx(context.Background(), nil)` `:179`）、`repositories_stub.go`（`machineRepo.UpdateHeartbeat`、`sessionRepo.UpdatePreview`）
- hub SQLite 默认配置：`hub/internal/config/config.go:160-172`
- hubcenter Provider / 事务保护 / 检查点：`hubcenter/internal/store/sqlite/provider.go`（`connectionPragmas` `:523-540`，`applyDatabasePragmas` 顺序注释 `:548-551`，`mmap_size` `:571`）、`busy.go`、`batcher.go`（与 hub 同哈希）；LLM 计费批处理 `hubcenter/internal/llmservice/write_batcher.go:24-27,52-55,126-130`
- hubcenter SQLite 默认配置与写连接校验：`hubcenter/internal/config/config.go:157-173,222`
- hubcenter 心跳：`hubcenter/internal/hubs/service.go:989-1160`（节流与写路径）、`hubcenter/internal/store/sqlite/repositories_stub.go:820`（`UpdateHeartbeat`）；认证缓存 `hubcenter/internal/hubs/auth_cache.go`
- hub 运行时缓存与注册表：`hub/internal/httpapi/llm_runtime_cache.go:19-26`（TTL 常量与注释）；加载路径 `hub/internal/llmservice/registry.go:329-437`（`LoadRegistry` / `LoadServiceRegistry` / `registryFromState` 的 `json.Unmarshal`）、`:520`（`var serviceRegistryMu`）、`hub/internal/store/sqlite/llm_service_registry.go:72-135`（`loadRegistryState`：先 `ensureImported` 读一次 document，再在读事务里取 document + grants + reservations，可选 ledger）
- hub 后台循环：`hub/internal/app/bootstrap.go:232,644,1031,1066,1073,1132,1489`
- hub 心跳附带的 Token Bank 自动补款（HB-2）：`hub/internal/center/service.go:1731-1782`（`startHeartbeatLoop` 的 `runPass` 调 `sendHeartbeat:1757` 与 `RunTokenBankAutoOnce:1761`）、`hub/internal/center/token_bank.go:189-290`（`RunTokenBankAutoOnce`）、`:323-355`（`ackDeliveredAutoSeqsTouched`：每用户 `TokenBankAutoSeq` + 确认窗口）、`hub/internal/llmservice/token_bank_grant.go:322-345`（`LoadTokenBankAutoSettings` 缺失即默认开启）、`:391-415`（`ResolveTokenBankServiceGroup` 内加载注册表）、`:596-646`（`TokenBankAutoSeq`/`AdvanceTokenBankAutoSeq`/`loadTokenBankAutoSeq`，持 `tokenBankGrantMu`）、`hub/internal/llmservice/registry.go:406`（`LoadServiceRegistry` 无缓存直读仓库）
- hubcenter 后台循环：`hubcenter/internal/app/db_maintenance.go:56`、`hubcenter/internal/app/bootstrap.go:236,478,520`、`llm_usage_sync.go`、`token_bank_ledger_sync.go`
- HA：`hubcenter/internal/ha/syncer.go`（常量与间隔）、`hubcenter/internal/store/sqlite/ha_repo.go`（`appendLocalWithVersion`、`ListAfterSeq`、`PruneHistory`）
- SkillMarket/SkillHub HA 快照复制与远端 op 应用（HA-1/DB-9/DB-10）：`hubcenter/internal/skillmarket/ha_sync.go:97-130`（`emitSync`/`runSyncEmission` 背靠背 dump）、`:243-304`（`DumpSnapshot` 18 张表逐表全量 `SELECT`）、`:306` 起（`LoadSnapshot` 单事务逐项对比写）、`:722-747`（`upsertSnapshotRedeemCard` 逐行 SELECT 后写）、`:205-241`（`CountSnapshotRecords` 18 次 `COUNT(1)`）；`hubcenter/internal/skillmarket/store_auth.go:65,85,110,119,149,174,189,216,243`、`store_user.go:24,51`、`store_credits.go:15`、`store_rating.go:19`、`store_purchase.go:23,52,61`、`store_submission.go:23,66,141`、`credits_service.go:91,133,186,302,337,372,400`、`apikey_service.go:108,131,149,181`、`redeem_cards_service.go:72,137,156,201`、`refund_service.go:130,206`、`notification_service.go:77,86,134`、`store_problem_reports.go:34,86,127,179,215,239,251`、`store_config.go:30`、`store_skill_id_ownership.go:111,137,154`（60+ 处 `emitSync`）；`hubcenter/internal/ha/service.go:3443-3470`（`appendSnapshotUpsertIfChanged`：整库 Marshal + SHA-256）、`:1705-1707,1718-1759`（`appendOp` 再次 `marshalPayload` 并 `AppendLocalWithVersion`）、`:2167-2238`（`ApplyRemoteOps`/`applyRemoteOp`）、`:1208` 起（`localSyncRecordCounts` 逐表 COUNT）、`:1416-1424`（`listAdminSyncDetailOps`）、`:1329-1348`（`buildAdminSyncDetails`）、`:1471-1555`（`GetAdminStatus`）、`:2929`（`applySkillMarketSnapshotOp`）、`:3664-3688`（`ForceBroadcastSkillMarketSnapshot`）；`hubcenter/internal/store/sqlite/ha_repo.go:26`（`AppendLocalWithVersion`）、`:200-223`（`AppendRemoteIfMissing` 直写 `r.db.ExecContext`）、`:256-296`（`ListLatestByEntityTypes` 读取 `payload_json`）、`:1066-1080`（`HasApplied` 读池 / `MarkApplied` 走 `execWrite`）；`hubcenter/internal/app/bootstrap.go:236-248`（5 分钟清理 → `emitSync`）；`hubcenter/internal/skill/ha_sync.go:80-98,120` 与 `hubcenter/internal/skill/store.go:186,309,594,735,762,779,844,1296,1317,1345`；`hubcenter/internal/skillmarket/search_service.go:69-107,119-159`（FTS5 搜索索引）
- 排行榜缓存（CPU-10）：`hub/internal/httpapi/user_rankings_cache.go:63-65`（默认 5min）、`:93-107`（`loop` 与启动预热）、`:111-168`（按租户 × 三周期 refresh）、`:208-240`（`computeEntry`）、`:265-321`（`GetOrCompute` inflight 去重）；`hub/internal/store/sqlite/repositories_stub.go:3569-3657`（`SummarizeUserTokenUsage`）、`:3697` 起（`SummarizeUserDurations` 扫 `machine_heartbeat_log`）、`:984`（`GetByTenantIdentity`）、`:1010-1030`（`ListIdentitiesByUser` 单查）、`:1032` 起（`ListIdentitiesByUsers` 批量）；`hub/internal/httpapi/user_rankings_handler.go:129-205`（`mergeUserRankingRows` 逐用户调 `rankingDisplayAccountForUser`）、`:207` 起；`hub/internal/store/sqlite/migrations.go:1578-1579`（heartbeat 索引 `(tenant_id, user_id, heartbeat_at)` / `(heartbeat_at)`）、`:1228-1229,1215,1285`（工作流循环索引）；`hub/internal/workflow/timeout_ticker.go:25-30,57-63`、`confirmation_store.go:182-202`、`confirmation_tracker.go:214,538-544`、`review_notifications.go:124`、`hub/internal/notification/service.go:235-252`、`hub/internal/session/service.go:842-864`
- 心跳路径域路由重写与 HA op 放大（HB-3）：`hubcenter/internal/hubs/service.go:1041-1054`（`HeartbeatHubWithSecret`）、`:1061-1169`（`registerHeartbeatHub`：`recordHubInstance:1133`、`syncDomainRoutes:1134`、`refreshRoutes:1052`）、`:4533-4609`（`syncDomainRoutes`：`listHubDomainRoutesByHub:4541`、`DeleteByHubID:4561`、重建域路由 `:4575-4598`、保留管理员路由 `:4599-4607`、HA 追加 `:4565-4573,4580-4582,4594-4596,4604-4606`）、`:5039-5061`（`refreshRoutes` / `refreshRoutesForce` / `markRoutesDirty`）、`:2240-2247`（`entityAffectsRouteSnapshot`）、`:2167-2185`（`ApplyRemoteOps` 批尾 Rebuild）、`:3285-3293`（`AppendHubInstance`）、`:3321-3331`（`AppendHubDomainRoute`）、`:3427-3432`（`DeleteHubDomainRoute`）、`:1718-1759`（`appendOp`）；`hubcenter/internal/store/sqlite/ha_repo.go:26-135`（`appendLocalWithVersion`：内存预检 `:35-41`、`BEGIN IMMEDIATE` `:49`、等价判断 `:71`）、`:138-170`（`haPayloadEquivalent` / `normalizedNoisyHAPayload`）；`hubcenter/internal/store/sqlite/repositories_stub.go:1595-1618`（`hubDomainRouteRepo.Upsert` 直写）、`:1731-1737`（`DeleteByHubID` 直写）；`hubcenter/internal/entry/service.go:154-187,189-209`（`Rebuild` 全表加载与两次 `loadInvitationCodeRoutes`）、`:262` 起（内存快照解析）；`hub/internal/httpapi/llm_usage_buffer.go:248-258,376-404`、`llm_endpoint_access_logs.go:110-160,366-388`（累加器正面对照）
- pprof：`hub/cmd/hub/main.go`（127.0.0.1:6060）、`hubcenter/cmd/hubcenter/main.go:451-462`（127.0.0.1:6061）
- 现有基准/压测：`hub/internal/store/sqlite/perf_regression_test.go`、`stress_test.go`、`stress_realistic_test.go`；`hubcenter/internal/store/sqlite/stress_hubcenter_test.go`、`busy_test.go`、`provider_pragma_test.go`

### 9.2 采集命令（在对应主机本机执行）

```sh
# hub CPU（30 秒）
go tool pprof -top -seconds=30 "http://127.0.0.1:6060/debug/pprof/profile?seconds=30"
# hub 堆与 goroutine 快照
curl -s "http://127.0.0.1:6060/debug/pprof/heap" -o hub_heap.pb.gz
curl -s "http://127.0.0.1:6060/debug/pprof/goroutine?debug=1" -o hub_goroutines.txt

# hubcenter CPU（30 秒）
go tool pprof -top -seconds=30 "http://127.0.0.1:6061/debug/pprof/profile?seconds=30"

# 现有 SQLite 基准（仓库根目录）
go test -run '^$' -bench . -benchmem ./hub/internal/store/sqlite ./hubcenter/internal/store/sqlite
```

> 说明：文档中的性能数字除已标注"生产实测"的历史文档外，均为待 Phase 0 基线确认的推断，不在实施前当作结论。

---

## 10. 第二轮复审修订记录（2026-12-19）

复审方式：对文档中的每条代码断言重新读源码核对，并补读先前未展开的 `write_coalesce.go` 收尾、两边 `provider.go` 尾部 pragma、`hubcenter/internal/llmservice/write_batcher.go`、`llm_service_registry.go` 读路径。

修订与新增：

1. **新增 §2.7 三套批处理/写合并实现对照**：store `writeBatcher`（两边共享）、hub `WriteCoalescer`、hubcenter `llmservice.BillingWriteBatcher`（3ms / 64 条 / 15s 超时 / 逐 job 回执 / `writeMu` / panic 隔离）。corelib 批处理设计改为吸收第三者的确认、超时、隔离语义（§5.2、§5.4、§5.5、Phase 1）。
2. **修正并强化 DB-4**：hub 的 `cache_size` 与 `mmap_size` 通过池级 `db.Exec` 设置，只会落到当时的一个连接（`hub/internal/store/sqlite/provider.go:249,262`），读池其余连接用 SQLite 默认页缓存；hubcenter 的 `pragmaConnector` 则对每个连接生效。给出"内存 = `cache_size` × 连接数"的正确调参口径。
3. **修正 DB-3 / 新增失败语义**：`WriteCoalescer.flushBatch` 同样是 deferred `BeginTx`，且 begin/commit 失败只打日志、丢弃本轮 pending（`write_coalesce.go:170-192`）；`writeBatcher.flush` 的 ctx 是 `context.Background()`、无超时（`batcher.go:179`）。§5.4 与 §7 增加对应的统一决策与风险项。
4. **修正 CC-1 对取消 job 的描述**：取消后的 job 不会被执行，而是在 flush 时被 `job.ctx.Done()` 跳过并回填 `ctx.Err()`（`batcher.go:191,230`）；补充队列满时调用方在入队处阻塞的事实。
5. **补充 pragma 顺序约束**：`auto_vacuum` 必须先在 writer 上执行、再切 `journal_mode=WAL`（`hubcenter/internal/store/sqlite/provider.go:548-551` 的实证注释），已写入 §2.1 与 §5.4。
6. **修正行号引用**：`llm_runtime_cache.go` TTL 常量在 `:26`（原写 21-27 改为 19-26）；`serviceRegistryMu` 定义在 `registry.go:520`（原写 511-540）；新增 `loadRegistryState`（`llm_service_registry.go:72-135`）与 `registryFromState`（`registry.go:424` 附近）证据，确认每次加载的查询序列为"ensureImported 读一次 document + 读事务内 3–4 次查询 + 一次 `json.Unmarshal`"。
7. **Phase 0 补充现成基线来源**：hubcenter DB maintenance 日志（`db_maintenance.go:119`）可直接提取 WAL/freelist/pending_ops 序列，不必等新指标落地。
8. **未改动的结论**：阶段划分、P0/P1/P2 排序与工作量估算经核对后保持不变；DB-7（cgo 驱动评估）仍为独立测量项，不与结构优化混合归因。

---

## 11. 第三轮复审新增（2026-12-19）

复审范围：前两轮未展开的 hub→hubcenter 心跳与能力清单链路、hubcenter 心跳处理与用户路由清单同步、HA 去重路径、请求体大小限制。

新增与更新：

1. **新增 P0 发现 HB-1（§3.4）**：hub 每 30s 心跳全量扫描用户/管理员/租户/机器并把全量邮箱清单放进心跳体；hubcenter 每次心跳在进程级 `tenantAdminInventoryMu` 内解析/重写 capabilities、写 hub 行、失效 `authCache`，并对每个邮箱执行 `ListByEmail` 读 + 直写 `Upsert`（每邮箱一个写事务）+ `AppendHubUserLink`（`updated_at` 每次变化导致 HA 内存 hash 预检不命中，仍开 `BEGIN IMMEDIATE` 事务做规范化去重）。成本与用户数线性相关、24/7 常驻。
2. **载荷上限风险**：心跳接口 `defaultJSONBodyLimit = 64KiB`（`json_decode.go:11`），而 capabilities 含全量邮箱列表，估算 1800–2500 个邮箱即逼近上限（估算值，需现网核实）。
3. **计划更新**：§8 优先级总表新增 HB-1（P0，Phase 2，4–6 人日）；Phase 2 新增 P2-7 任务；§7 新增新旧清单协议并存的兼容风险；§0 摘要与 §1.3 覆盖范围同步更新。
4. **未改动**：其余问题编号、Phase 0/1/3/4 任务与 DB-7 结论不变。HB-1 的修复方案以摘要/变更驱动、差异批量同步、缩小锁为核心，不依赖 Phase 1 的代码落盘即可先行设计，但落地建议复用 Phase 1 的批处理与指标能力。

---

## 12. 第四轮复审记录（2026-12-19）

复审范围：hub WS/device 长连接写路径、机器心跳落库路径、botmgmt 后台扫描入口、hubcenter 上传限流器与公共中间件。

1. **确认的良好实践（写入 §3.5 WS-1，作为回归不变量）**：WS 每连接发送通道 + `collectWriteBatch` 批写；广播 `marshalWSBroadcast` 预序列化一次；机器心跳 5s 接受节流、`lastMetadataWrite` 元数据去重、`UpdateHeartbeat` 走 coalescer、日志按连接每分钟一条；`RecordUserTokenUsageSnapshot` 写前只读预检。
2. **新增 CPU-9（P2）**：botmgmt `dispatchSweep` 每 2 分钟遍历启动以来全部用户，`pickDispatchJob` 在全局 `s.mu` 内 `loadForUser`；建议变更驱动 + 空转短路 + 分片锁，已加入 Phase 3 的 P3-8 与 §8 总表。
3. **新增 DB-8（P2）**：机器心跳带 `LLMTokenUsage` 时每次一次快照读查询，建议在 `device.Runtime` 内存缓存上次快照；已加入 P3-8 与 §8 总表。
4. **排除项**：`desktopQueueLoop` 只遍历非空内存队列、hubcenter `RateLimiter` 仅在上传路径使用，均无需立项。
5. **未改动**：HB-1 仍为本仓库当前最高优先级的运行期性能问题；其余问题编号与估算不变。

---

## 13. 第五轮复审记录（2026-12-19）

复审范围：hub 心跳循环（`startHeartbeatLoop` 的 `runPass`）中与 `sendHeartbeat` 同 tick 执行的 `RunTokenBankAutoOnce`、Token Bank 自动补款所用的注册表/用户列表/自动序号读取方式，以及 hubcenter HA 推送队列与路由刷新门控。

1. **新增 P0 发现 HB-2（§3.6）**：`RunTokenBankAutoOnce`（`hub/internal/center/token_bank.go:189`）默认开启（`LoadTokenBankAutoSettings` 缺失返回 `Enabled: true`），每 30s 与 `sendHeartbeat` 同一 `runPass` 执行。每轮固定 2 次全量 `LoadServiceRegistry`（`ResolveTokenBankServiceGroup` 内一次 + 快照一次，均无缓存直读仓库并整份 JSON 解析）、1 次全量 `ListUsers`（与 HB-1 的 `registrationCapabilities` 叠加为每 30s 两次全量扫描）、每用户 1 次 `TokenBankAutoSeq`（持全局 `tokenBankGrantMu` 读 settings 并反序列化整张序号 map）；每个需补款候选用户在判定前（`:251`）与扣款前各触发一次注册表重载，拉取后按结果（`:267`）再重载。代码注释所称“每轮解析一次”（`:210-215`）只在无候选稳态成立。
2. **修正与边界**：`UserNeedsTokenBankAutoTopUp` / `userCreditCoverage` 只读内存快照，不产生额外查询（良好）；“扣款前在新鲜注册表上重判”是资金正确性不变量，优化只能调整过滤顺序与快照来源，不能移除该重判。
3. **计划更新**：§8 新增 HB-2（P0，Phase 2，3–5 人日，与 HB-1 / CPU-1 共享快照方案）；Phase 2 新增 P2-8；§7 新增“弱化扣款前重判”的风险与缓解；§0、§1.3、§2.3、§4.2、§9.1 同步补充。
4. **正面对照（不立项）**：hubcenter HA 本地推送队列（`broadcastLocalOp` / `enqueuePushOp` / `runPeerPushQueue`：debounce + 按 `haMaxPushBodyBudget` 批量发送 + 失败回退 pull）；hub 心跳路径的 `refreshRoutes` 受 `routesDirty` 门控（`hubs/service.go:5039-5054`）、`markRoutesDirty`（`:414`）来自初始化而非每次心跳——路由快照不会被每次心跳重建。
5. **未改动**：HB-1 仍为最高优先级；其余问题编号、Phase 0/1/3/4 任务与 DB-7 结论不变。HB-2 与 HB-1、CPU-1 在注册表快照上有共同改造点，建议实施时先定共享快照接口，再分别接入心跳清单与自动补款两条路径。

---

## 14. 第六轮复审记录（2026-12-19）

复审范围：§1.3 中“只到目录级”的 hubcenter SkillMarket 写事务/检索/HA 同步、PetStore 与 ExpertMarket 共用的 `credits_service`、Gossip 计数；hubcenter HA 远端 op 应用与管理状态查询；hub 排行榜缓存刷新与工作流/通知/会话后台循环。

1. **新增 P1 发现 HA-1（§3.7）**：`skillmarket.Store.emitSync` 在 60+ 处写操作后触发（登录建会话、注销、密码、token、用户/积分/评分/购买/提交/卡密/退款、API Key、通知序列、问题报告、5 分钟清理）；`runSyncEmission` 在持续写入时背靠背执行 `DumpSnapshot`（18 张表逐表全量 SELECT）→ `appendSnapshotUpsertIfChanged` 整库 `json.Marshal` + SHA-256 → `appendOp` 再次 `marshalPayload` → `AppendLocalWithVersion` 将整库 JSON 作为单行 HA op 落库并广播 → 对端 `LoadSnapshot` 单事务逐行对比重写全库。SkillHub 同构（10 处 `emitSync`，内存目录整份 dump）。全量快照本应只用于 seed 与 force-broadcast catch-up。已加入 §8（P1，Phase 3，4–6 人日）、Phase 3 P3-9、§7 兼容风险。
2. **新增 DB-9（P2）**：`ApplyRemoteOps` 逐 op 调用 `applyRemoteOp`，其中 `AppendRemoteIfMissing` 用 `r.db.ExecContext` 直写（每 op 一个隐式写事务），`HasApplied`/`versions.Get` 每 op 各一次读；`MarkApplied`/批尾路由重建已是好的批处理设计。建议批内合并事务与 `IN` 批量查询，加入 P3-9 与 §8。
3. **新增 DB-10（P2）**：`GetAdminStatus` 每次请求执行 `ListLatestByEntityTypes`（读取每个实体最新 op 的 `payload_json`，含整库快照 payload 但调用方不使用）与 `localSyncRecordCounts`（SkillMarket 18 表 + Gossip 2 表逐表 `COUNT(*)` 等 20+ 次计数）。建议只选所需列、计数缓存/维护表。加入 P3-9 与 §8。
4. **新增 CPU-10（P2）**：排行榜缓存每 5 分钟按租户 × 日/周/月三周期重算；`SummarizeUserDurations` 按 `tenant_id + heartbeat_at` 扫 `machine_heartbeat_log`，但索引只有 `(tenant_id, user_id, heartbeat_at)` 与 `(heartbeat_at)`，缺 `(tenant_id, heartbeat_at)` 导致全租户历史扫描且三周期重复 3 遍；`mergeUserRankingRows` 逐用户调 `ListIdentitiesByUser`（已有批量 `ListIdentitiesByUsers` 未用）。已加入 CPU-10、Phase 3 P3-10、§8。
5. **正面对照（不立项）**：SkillMarket 搜索走 FTS5 + `sm_skill_index`；工作流超时/确认/提醒/孤儿修复循环、通知定时发布、会话回收均命中索引或只遍历内存缓存（详见 §3.8）；排行榜缓存的 inflight 去重与启动预热结构合理。
6. **未改动**：HB-1、HB-2 仍为最高优先级（P0，Phase 2）；DB-1..DB-8、CPU-1..CPU-9、CC-1..CC-4 的编号与结论不变；Phase 0/1/2/4 任务不变。HA-1 与 CPU-4（HA 复制成本）同源，建议 P3-4 与 P3-9 同批实施，先测 op 尺寸分布再决定增量 op 粒度。

---

## 15. 第七轮复审记录（2026-12-19）

复审范围：HB-1 心跳链路中此前未展开的 `syncDomainRoutes` 与 `recordHubInstance` 写库/HA 追加路径、`appendLocalWithVersion` 的去重与事务形态、`entry.Service.Rebuild` 的加载范围，以及 hub LLM 用量/访问日志累加器的刷写实现。

1. **新增 P0 发现 HB-3（§3.9）**：`registerHeartbeatHub`（`hubs/service.go:1061`）在 `tenantAdminInventoryMu` 内、每次心跳（`update != nil`）调用 `syncDomainRoutes`（`:1134`）。该方法每次都 `DeleteByHubID` 删除该 Hub 全部域路由后重建：域路由 / 租户域路由 / 保留管理员路由逐条 `Upsert`（`created_at`/`updated_at` 写成 `now`，直写不经批处理），且先对每条被删路由 `AppendDelete`、再对每条重建路由 `AppendHubDomainRoute`。由于 delete→upsert 交替且 upsert 时间戳每次变化，`appendLocalWithVersion` 的内存 hash 预检与规范化等价判断都失效：每心跳每域路由 2 条 HA op（各 1 次 `BEGIN IMMEDIATE`），管理员路由每心跳 1 次空 `BEGIN IMMEDIATE`；`recordHubInstance`（`:1133`）因 `LastSeenAt/UpdatedAt` 变化同样每心跳 1 次空 `BEGIN IMMEDIATE`。
2. **对端连锁**：`EntityHubDomainRoute`/`EntityHubInstance` 属于 `entityAffectsRouteSnapshot`，对端 `ApplyRemoteOps` 每批应用后触发 `entry.Service.Rebuild`：6 次全表 `ListAll`（hubs/links/routes/blockedEmails/blockedIPs + 策略）+ `loadInvitationCodeRoutes` 执行两次 + 构建两份路由快照；生产 sync 5s，因此 N 个 Hub 心跳会让整个集群每个同步周期重建路由快照，`ha_sync_ops`/WAL 被无变化的 op 持续填充。
3. **顺带的一致性发现**：`syncDomainRoutes` 不置 `routesDirty`，心跳末 `refreshRoutes` 仅在脏时重建（`:5039-5047`），本地路由快照不会因心跳域路由变化而重建；建议 HB-3 修复时让 `syncDomainRoutes` 返回 `changed`，变化时置脏并在心跳末重建。
4. **计划更新**：§8 新增 HB-3（P0，Phase 2，2–3 人日，与 HB-1 同函数同锁建议同批改动）；Phase 2 新增 P2-9；§7 增加差量同步漏删/误删风险与单测要求；§4.2 增加路由快照 Rebuild 指标；§9.1 补充证据索引。
5. **正面对照（不立项）**：hub LLM 用量累加器（20s flush）与访问日志累加器（5s flush）采用缓冲 swap + 失败 requeue，访问日志表路径只追加本批条目与计数（`llm_usage_buffer.go:376-404`、`llm_endpoint_access_logs.go:133-160,366-388`）；仅记录两点次要观察（后台 flush 用 `context.Background()` 无单次超时；ticker 循环不监听退出信号）。
6. **未改动**：HB-1、HB-2、HA-1 与其余问题编号、结论及 Phase 0/1/3/4 任务不变。HB-3 是 HB-1 同一临界区内的直接放大项，建议 P2-7 与 P2-9 一起实施、一起验收（无变化心跳的 SQLite 写事务与 HA op 均为 0）。
