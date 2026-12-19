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

---

## 16. 实现进展与验证记录（2026-12-19）

状态图例：✅ 完成；🟡 部分完成（已说明剩余项）；⬜ 未做。

### 16.1 分项状态

| 任务 | 状态 | 说明 |
|---|---|---|
| Phase 1 corelib/sqlitex 共用层 | ✅ | `corelib/sqlitex/`（config/metrics/busy/txguard/tx/connector/checkpoint/maintenance/migrate/coalesce/batcher/provider）落地；hub 与 hubcenter 的 `internal/store/sqlite/provider.go` 改为兼容层（类型别名 + 包装），旧 `batcher.go` / `write_coalesce.go` / `provider_pragma_test.go` 已删除；配置新增 `checkpoint_truncate_every`、`auto_vacuum` / `incremental_vacuum_pages`（hub）与 `checkpoint_truncate_every` / `coalesce_flush_ms` / `coalesce_max_batch`（hubcenter）并映射到 Provider。 |
| P2-1 心跳 coalescer | ✅ | hubcenter `hubRepo.UpdateHeartbeat` 走 coalescer（key `hub_heartbeat:<hubID>`），保留 `heartbeatWriteThrottle` 第一层。第二十轮修复共用层 `WriteCoalescer` 关闭语义：`Close` 与 `Set` 的竞态不再把写入落进无人刷写的 `pending`，最后刷写失败的残余条目计入 `dropped` 且 `Close` 返回后 `pending==0`，并发 `Close` 安全等待且不重复关闭 channel；`hubRepo.UpdateHeartbeat` 接线未变。第二十三轮修复在途周期刷写被 `Close` 取消的问题：`Close` 不再调用 cancel 中断正在执行的刷写事务，改为等待其在自身 `flushTimeout` 内完成后对残余 pending 做最终刷写，避免已接受条目被误计失败、消耗重试预算或被丢弃（见 §38）。 |
| P2-2 批处理失败分类/事务/超时/ExecBatch | ✅ | 共用层 WriteBatcher 已含失败分类重试退避、15s flush 超时、panic 隔离、`ExecBatch` 一次入批、写池 `_txlock=immediate` + `WithImmediateTx`。新增泛型 `sqlitex.DomainBatcher[T,R]`（`corelib/sqlitex/domain_batcher.go`）封装队列、flush 窗口、逐调用方回执、15s flush 超时、panic 隔离与并发 flush 串行化；`BillingWriteBatcher` 改为薄适配层，保留 `WriteBillingBatch(ctx, usages, attempts)` 原契约与 `inserted` 回填、sentinel 错误行为。资金路径事务 `LLMBillingBatchRepo.WriteBillingBatch` 未改动（仍显式 BeginTx/Commit，避免在 commit 返回 busy 时用 `WithImmediateTx` 重试产生写入歧义）。 |
| P2-3 写队列分级/指标 | ✅ | sqlitex WriteBatcher 三队列（interactive/bulk/background）、队列满背压、已取消 job 入队早退/出队丢弃、`Stats` 暴露队列深度/容量/吞吐/失败/重试；coalescer 暴露 pending/flushed/dropped/requeued。第二十二轮加固关闭语义：`enqueue` 与 `Close` 用 RWMutex + `closed` 门控，关闭后不接受的写入返回 `ErrWriteBatcherClosed`，已入队写入在 `Close` 返回前刷写完成；并发 `Close` 统一等待最终 drain；`Close` 不再取消在途 flush 事务（避免已接受写入得到虚假的 SQLite `interrupted (9)`）；`checkpointer.close` 用 `sync.Once` 保证并发关闭安全。 |
| P2-4 检查点/auto_vacuum | ✅ | 两服务配置与 Provider 映射完成（见 Phase 1 行），hubcenter 历史清理后按 `incremental_vacuum_pages` 释放页。 |
| P2-5 读池隔离/查询超时/EXPLAIN 回归 | ✅ | 新增 EXPLAIN 回归 `TestHeartbeatLogTenantTimeIndexUsed` 与 `TestLLMUsageReportAggregateQueriesUseReportIndices`；`sqlitex.Config` 新增 `ReportReadOpenConns/ReportReadIdleConns`，`Provider.Report` 为独立只读报表池（0 禁用并回退 Read 池），hub/hubcenter 配置默认 4/2 与 2/1；新增 `sqlitex.DefaultQueryTimeout=30s` 与 `WithQueryTimeout`（已有 deadline 保持）；报表池每条连接追加 `PRAGMA query_only = ON`（拒绝写入，读取正常）；hub 报表仓库与路由 `usage-report`/`usage-reconciliation`/`cloud-workspaces/audit/export` 使用报表池并统一查询超时；迁移新增 `idx_llm_usage_report_sources_scope (tenant_id, scope, hour)`，entries 命中 `idx_llm_usage_report_entries_scope`、provider/pricing 命中既有 covering key 索引且无 `SCAN llm_usage_report_`。 |
| P2-6 基线调参 | 🟡 | 调参所需配置项已具备（read 连接数、`report_read_open_conns`/`report_read_idle_conns`、`cache_size_kb`、`mmap_size_bytes`、`checkpoint_interval_sec`/`checkpoint_truncate_every`、`coalesce_flush_ms`/`coalesce_max_batch`、`batch_flush_ms`/`batch_max_size`/`batch_queue_size` 等），`hub/configs/config.example.yaml` 与 `hubcenter/configs/config.example.yaml` 已补充示例值与说明；实际数值仍待 Phase 0 生产基线（RSS 余量、WAL/freelist 趋势、busy 重试、报表延迟）后确定。第十三轮补充调参口径与执行手册（§28）：单连接页缓存预算 = `cache_size_kb × (max_read_open_conns + report_read_open_conns + 1 writer)`，当前示例 hub `32768 × (8+4+1) ≈ 416 MiB`、hubcenter `8192 × (4+2+1) = 56 MiB`；生产取值按 `tools/hubperf baseline` 采集结果填入，本项维持 🟡。第十四轮补充真实本地服务采样与并发读池对比（§29）：本机 hubcenter 空闲 RSS≈1.75 GiB，但 Go heap inuse 仅约 41 MiB，主要来自本地嵌入模型（Qwen3-Embedding-0.6B-Q8_0.gguf，639 MB，进程内已加载），与 SQLite 页缓存预算无关，P2-6 核算应单独计入该项；并发 GetByID 读池 4 vs 8 本地基准 3 次样本噪声大、8 连接未见收益（中位数约 52 µs vs 152 µs），示例配置维持 4，结论仍待生产基线确认。生产数值仍待 Phase 0 生产基线。 |
| P2-7 HB-1 心跳清单/注册快照 | ✅ | hub 侧：`capability_inventory.go` 管理员清单内容摘要、revision 仅内容变化才推进、`capabilities_digest` 与旧全量字段双写；`runPass` 每轮只调一次 `ListUsers` 共享心跳与 Token Bank；心跳载荷 >32KiB 时先向 `POST /api/hubs/{id}/inventory` 上传 gzip+base64 分片（digest 校验），成功后发送带 `inventory_sharded:true` 的瘦身心跳，上传失败回退完整 legacy payload 兼容旧 hubcenter。hubcenter 侧：`registerHeartbeatHub` 锁外快速路径、实例指纹去重、摘要相同跳过同步；新增分片暂存/校验/重组与 `ApplyHubInventory`（幂等 digest、锁内重新鉴权、完整 caps 落库）；瘦心跳合并 stored inventory，缺库存时 `skipInventorySync` 防止误删。第八轮补齐验证：`hubcenter/internal/httpapi/hub_inventory_handler_test.go` 走真实路由+SQLite+hubs.Service 覆盖两片 gzip 上传→`received`/`applied`→落库内容与 digest、重放幂等，以及错密钥/未知 Hub 401、digest 不匹配/坏 gzip/坏 JSON 400、非法分片字段/坏 base64 400、待确认 409、禁用 401（鉴权缓存命中后禁用 423）与 nil 服务 503；两侧 `inventory_shard_test.go` 新增相同输入的固定摘要向量（`19f290…2c93`），钉住 Hub 与 HubCenter 独立实现的 digest 一致性。第九轮补齐差量批量：`syncHubTenantUserEmailInventory` 与 `syncHubTenantAdminEmailInventory` 改为每次同步只 `listHubUserLinksByHub` 读一次、与期望清单 diff，仅对新增/变化/删除的链接写库与发 HA op；用户清单候选邮箱的管理员链接检查走批量 `ListByEmails`（可选接口，缺省回退逐邮箱 `ListByEmail`）；仓储提供 `ApplyHubUserLinkChanges` 时删除与 upsert 在同一 `WithImmediateTx` 事务提交，提交成功后才发 HA op，不支持时逐行回退；结果相同清单重复同步零写入、零 HA op。遗留（第九轮复核发现）：hub 侧 `sendHeartbeatWithUsers` 每轮仍无条件调用 `registrationCapabilitiesWithUsers`；载荷 ≤32KiB 时发送完整清单、>32KiB 时每轮重新分片上传（未按 `capabilities_digest` 跳过），稳态心跳体仍可能 >4KiB 且大 Hub 每 30s 重传库存。第十一轮补齐（跨版本协商摘要瘦心跳）：hubcenter 心跳响应新增 `inventory_digest_supported:true` 与按需 `inventory_resend_required:true`；hub 注册记录按 baseURL 记住已协商支持与已投递 digest（仅成功心跳且响应明确声明支持时记录，baseURL 变化或响应未声明即回落完整清单）。同一 baseURL 且 digest 未变时发送带顶层字段 `inventory_digest_only:true` 的瘦心跳（省略 `user_emails`/`tenant_user_emails`/`tenant_admin_emails`，capabilities 内保留 `inventory_sharded:true` 兼容标记、不再写入 `inventory_digest_only` 能力键，且不再每轮上传分片；载荷与大小判定按模式惰性构建）；hubcenter 仅在 stored capabilities 的 `capabilities_digest` 与传入 digest 相同且存有重清单时合并存储清单并走原 fast path，否则保持存储行不变、跳过同步并要求重传；`inventory_sharded` 瘦心跳缺 stored 库存时同样要求重传。旧 hubcenter 不返回支持字段时新 hub 始终走完整/分片 legacy 路径；旧 hub 不带新标记时新 hubcenter 行为不变；混合版本负载均衡下 digest 瘦心跳携带 `inventory_sharded` 标记可被上一版支持分片的 hubcenter 安全合并，仍存在轮询到更旧（不支持分片）节点的残留风险，需按 §7 灰度先升 hubcenter 再升 hub。第三轮复核进一步将 hubcenter 稳态心跳的注册快照比较改为结构体 `reflect.DeepEqual`（不再整份编码 `CapabilitiesJSON`），并在 capabilities 语义相等时保留原存储字符串、跳过整份清单的 `json.Marshal`（语义比较安全回退编码）。第四轮复核让心跳 HTTP 响应复用服务层已读的 hub 行（每稳态心跳少 3 次 `GetByID`，即少读 3 次含大 `CapabilitiesJSON` 的整行），并将 HA 实例指纹由整对象 `json.Marshal` 改为双 `maphash` 流式字段哈希（字符串零分配且不转义，未识别字段类型回退 JSON）。第五轮补齐残留：digest-only 稳态心跳对存储 capabilities 走无状态选择性解析（`parseStoredCapabilitiesSlim`/`tryApplyDigestOnlyCapabilities`），跳过 `user_emails`/`tenant_user_emails`/`tenant_admin_emails` 重清单的展开解码与每邮箱分配，非重键语义一致时保留原 JSON；摘要不匹配/缺库存直接要求重传；非重字段、派生 corporate domain 或管理员 revision 规则不一致时回退完整解码合并路径，行为等价且不引入跨请求缓存。第六轮复核修复路由同步路径的全文解码回退：稳态心跳末尾 `finishUnchangedHeartbeat → syncDomainRoutes` 原仍以 `hubCapabilities(hub)` 解码整份存储 capabilities（含重清单），抵消上一轮选择性解析；现改为 `hubCapabilitiesSlim`（`parseStoredCapabilitiesSlim` 瘦视图，空/坏 JSON 回退完整解码），并由 `heartbeatUpdatePlan.capabilitiesForDomains` 复用 digest-only 解析结果或本轮新 capabilities，经 `syncDomainRoutesWithCapabilities` 传入，每心跳不再二次解析、也不再展开重清单。第七轮复核优化：`parseStoredCapabilitiesSlim` 跳过重清单改用零拷贝丢弃型 `UnmarshalJSON`（不再把整段重清单复制进 `json.RawMessage`，仍由 encoding/json 完整校验语法，畸形值回退）；新增 `hubCapabilitiesSlimOrFull`，让只读路径 `PublicBranding`/`hubBrandingFromCapabilities`、`dashboardRouteDomains`、`ResolveHubTenantDisplayNames`、`hubCorporateDomains`、`hubUserCount`/`hubMachineCount` 只解析非重键（畸形 JSON 保留各自原回退行为）。测试与验证见 §26。 |
| P2-8 HB-2 Token Bank 自动补款 | ✅ | `runPass` 共用一次 `ListUsers`；新增 `ResolveTokenBankServiceGroupFromRegistry` 复用每轮一次注册表解析；序号整张 map 每轮快照读 1 次，确认窗口用 `AdvanceTokenBankAutoSeqCurrent` 单次持锁 CAS；保留“扣款前在新鲜注册表上重判”；新增累计计数、仅在 confirms/debits > 0 时打印 pass 日志。第七轮补齐：新增全局管理员端点 `GET /api/admin/center/token-bank-auto/stats`（`stats`: passes/confirms/debits/registry_loads；`settings`: enabled/max_per_withdraw_micro/service_group_id，与 `/api/admin/center/status` 同用 `requireGlobalAdminAllowTenantQuery`），并补应急关闭说明（系统设置 `token_bank_auto_withdraw` 写入 `{"enabled":false}`，详见 §22）。 |
| P2-9 HB-3 域路由差量同步 | ✅ | `syncDomainRoutes` 改为 `route.ID` 集合 diff：保留 `hdr_admin_` 管理员前缀路由，既有路由保留 `created_at`，内容未变不写不追加 op，变化才 Upsert/Delete/HA 追加并 `markRoutesDirty`；`recordHubInstance` 指纹去重。含 `heartbeat_diff_test.go` 单测（无变化零写入零 HA op、新增/删除/改名、管理员保留）。路由差量写入改走单事务批处理：`syncDomainRoutes` 先收集删除 ID 与 upsert 列表，通过可选接口 `hubDomainRouteBatchApplier` 调用仓储 `ApplyHubDomainRouteChanges`（`hubDomainRouteRepo` 用单个 `BeginTx` 先删后写；仓储不支持时回退逐行 `DeleteByID`/`Upsert`），HA 的删除/追加 op 仅在事务提交成功后发出；upsert 含 nil/空 ID 时在开事务前拒绝，空批次 no-op。未接入 `sqlitex.WriteBatcher`（其 `ExecContext` 要等 flush 窗口，会在 `tenantAdminInventoryMu` 内放大等待）。新增 `route_batch_test.go` 与 `hub_domain_route_batch_test.go`。 |
| P3-1 注册表/账务水位与快照 | ✅ | 新增 `store.LLMServiceRegistryWatermarkRepository.HasQueuedMeteredGrants` 及 SQLite 实现（SQL 判断同 owner+group 存在活动窗口 + 未来计量授予；无法在 SQL 判定的时间格式按候选保守处理），`llmservice.HasQueuedMeteredGrants` 供 bootstrap 维护循环先点查水位，无候选租户跳过全量 `LoadServiceRegistry`；无探针的 JSON 文档模式自动回退原路径。测试 `TestHasQueuedMeteredGrantsWatermark` 覆盖偏移时区、单一排队授予、token_bank 来源、过期窗口。第十轮补充官方计费对账水位：`store.BillingReservationWatermarkRepository.HasSentBillingReservations` + SQLite 实现（复用部分索引 `idx_llm_service_billing_reservations_sent`，先 `ensureImported` 再判定 `sent_at <> '' AND status = ''`），`ReconcileSentOfficialBillingReservations` 在无待对账预留时跳过每分钟每租户的 `loadCachedLLMServiceRegistry`；探针错误或无探针仓库仍回退完整加载。第十二轮补齐读路径缓存迁移：新增 `hub/internal/llmservice/registry_cache.go`（`atomic.Value` 持有只读加载器钩子 `SetServiceRegistryReadOnlyLoader` 与 `LoadCachedServiceRegistryReadOnly`，未注册时回退 `LoadServiceRegistry`）并在 `hub/internal/httpapi/llm_runtime_cache.go` 的 `init()` 中把 `store.SystemSettingsRepository` 适配到 `loadCachedLLMServiceRegistryReadOnly`，跨包共享 HTTP 运行时缓存与 `SaveRegistry` 失效；新增无副作用 `llmservice.SystemFreeServiceGroupReady` 并让 `EnsureSystemFreeServiceGroup` 在已就绪时早退；拆分 `collectLLMServiceProviderReferenceIssuesNormalized` 使只读快照路径不再调用 `Normalize()` 就地修改。迁移为只读缓存的请求路径包括：销售卡统计、config agent 的服务组列表/推荐服务组校验/system-free 读取与在线测试、LLM endpoint API key 列表/创建校验、LLM providers GET/销售卡列表/导出/redeem 后能力带发布、在线帮助全局管理员服务组检查与分组列表、平台租户模型组列表/员工服务组校验、用户推荐相关读取、`im/system_free_llm.go` 与 `invitation/service.go` 的注册表读取；`system_free_handlers.go` 新增 `loadSystemFreeRegistryRead`（缓存快照就绪直接返回，未就绪走原新鲜加载+Ensure+保存+失效）。对会就地修改注册表的调用方（`checkin_handlers.go` 经 `EffectiveServiceGroupIDsForUser` 触发 `Normalize`、config agent 的 `EnsureSystemFreeServiceGroup`）改用克隆缓存 `loadCachedLLMServiceRegistry`；写/资金/维护路径（token bank、计费、发卡/兑换写、注册表更新、config agent 写、platform 写、reset voucher、online help 锁内写等）以及要求立即可见任意路径写入的管理校验 `online_help.go:validateOnlineHelpServiceGroup` 有意保留新鲜加载，不纳入共享只读缓存。新增测试：`hub/internal/llmservice/system_free_ready_test.go`、`registry_cache_test.go`、`hub/internal/httpapi/llm_registry_readonly_cache_test.go`（钩子共享/回退、缓存命中、normalized collector 不修改输入等）。 |
| P3-2 锁分片/运行时缓存原子快照 | ✅ | `globalLLMRuntimeCache` 读路径改为 `atomic.Pointer` 不可变快照（COW 写、无 RLock 读，generation 随快照发布），provider/service registry 与 prompt cache 的读写/失效全部切换；跨包只读注册表缓存复用同一套原子快照与失效（见 P3-1）。`serviceRegistryMu` 按租户分片经评估后按维护者要求明确不实施：保留全局锁以维持既有锁顺序契约（账务 stripe / tokenBankGrantMu / serviceRegistryMu），不引入跨租户锁分片风险，本项按“原子快照已完成、锁分片明确不做”闭环。第二十一轮修复加载错误滞留：provider/service 注册表加载失败（存储 JSON 损坏或仓库瞬时错误）不再写入缓存，修复数据后无需失效即可在下次请求恢复；缓存条目移除 `err` 字段，命中时统一返回 `nil` 错误。第二十四轮补齐 prompt 配置缓存：调用方上下文已取消/超时时 `loadCachedHubLLMPromptCacheConfig` 不再把默认回退配置写入 60 秒缓存，避免覆盖租户真实配置直到 TTL 到期；真实存储错误/未设置值仍按既有行为缓存默认回退（见 §39）。 |
| P3-3 后台循环统一调度 | ✅ | 新增 `corelib/bgsched`：单 goroutine/单 timer 驱动多任务，支持 interval、InitialDelay 错峰、按任务名确定性 Jitter、本地时间窗 `Window`（含跨夜）、`Skip` 空转短路探针、panic 隔离与 `Stats` 计数。接入：hubcenter 应用级循环（expired-cleanup、db-maintenance、route-reconciliation、ha-history-prune）合并进一个 scheduler；hubcenter LLM 绑定清理与 Token Bank 缓存对账合并；hub 应用级（knowledge-share-expiry、billing-outbox-retention）与后台 LLM 循环（official-billing-reconcile、llm-registry-maintenance）合并。长任务下一次触发按完成时间 + Interval 计算（不会耗时超 interval 后背靠背重跑）；Skip 探针 panic 隔离并计数。HA prober/syncer/usage-sync 等事件驱动或自带退避的循环保留各自实现。 |
| P3-4 HA 自适应拉取/gzip 分档 | ✅ | `Syncer` 按 peer 空闲退避（连续 2 次空拉取后倍增，上限 60s，任何数据/错误复位）；`writeJSONMaybeGzip` 与流式写出均按估计大小分档（<1KiB 明文、<64KiB BestSpeed、≥64KiB Default）；同实体短时变更合并沿用 `replacePendingPushOpLocked` 与 `CoalesceOps`；超大单 op 通过 P3-9 SkillMarket/SkillHub 增量快照与排除会话/token 对象治理（旧版本混跑期全量快照仍可能较大，灰度需先升 follower 再升 leader）。 |
| P3-5 序列化池/复用 | ✅ | `marshalPayload`/`jsonEncodedSizePooled`/`takePeerPushBatchBySize`/`pushOpsToPeer` 池化 buffer+encoder；gzip 解压复用 reader/buffer 池；`trimOpsToByteBudgetWithSize` 返回保留 ops 的编码字节数，避免二次编码；新增 `writeJSONStreamMaybeGzip`：池化 sink 改为 `io.Writer`，大响应直接流式编码到 response/gzip（32KiB bufio）并按估计大小选 gzip 档位，`HAOpsPullHandler`/`HASnapshotPullHandler` 接入；编码中途失败只记录日志（header 已写）。 |
| P3-6 日志与诊断降级 | ✅ | 既有：HB-2 pass 仅在确认/扣款时输出、coalescer 失败 1 分钟节流、清理零删除不 emit、hub 心跳成功日志按授权签名变化或 10 分钟节流、ws 机器心跳按会话数/间隔变化或周期日志。第六轮新增 `corelib/lograte` 按 key 限频：hub center 的 ve 授权降级拒绝/用量同步失败/邀请码 reconcile 与 sync 失败，hubcenter HA syncer 的 op log gap/快照追平/无快照头/apply 失败/响应过大反复日志均采样节流。第七轮完成诊断 failure event 批写：`FailureEventRecorder.Record` 250ms 窗口/256 条分块缓冲，SQLite `CreateBatch` 单事务多行插入，失败批次保留重试、限频错误日志、队列上限 4096 溢出计数；`RecordSync` 供一次性调用（推荐奖励失败路径）；`Flush`/`Close`/`Stats`；hub `App.Close()`（由 `cmd/hub/main.go` 在 HTTP Shutdown 后调用）与 hubcenter `App.Close()`（关闭 provider 前）刷写缓冲；router 内 cloudworkspace 记录器由定时器自行刷写（详见 §22）。 |
| P3-7 驱动评估 | ✅ | 在独立临时模块用相同 schema/索引/pragma 对比 `modernc.org/sqlite v1.46.1` 与 `github.com/mattn/go-sqlite3 v1.14.47`（本机 Windows amd64 + gcc，CGO_ENABLED=1，50k 行种子，300ms×2）：PointSelect modernc≈13.9–14.0µs vs cgo≈10.6–11.1µs；SingleUpdate≈13.0–13.4µs vs 9.6–9.7µs；RangeAggregate≈2.41–2.74ms vs 1.93–2.39ms；BatchInsert≈3.03–3.45ms vs 2.49ms（另一次离群 571ms）。结论：cgo 仅约 10%–30% 优势且范围/批量波动大，不值得承担 CGO 工具链、Windows 构建与安全面成本；主线保持 modernc，如 Phase 0 生产 pprof 证实 SQLite CPU 主导再按 benchstat 基线评估 cgo 灰度。 |
| P3-8 CPU-9/DB-8 | ✅ | CPU-9：`botmgmt.dispatchSweep` 按 8 分片 sweep（重试/again=true 用户始终包含，空闲用户每 8 tick ≈16min 扫一次，远小于 `dispatchMaxAge=2h`）。DB-8：`device.Runtime` 缓存每设备上次用量快照，`handleMachineHeartbeat` 先比缓存跳过 `RecordUserTokenUsageSnapshot`，写入成功才更新缓存、失败重试不丢。 |
| P3-9 DB-10 | ✅ | `ha_repo.ListLatestMetaByEntityTypes` 只选 `seq/entity_type/occurred_at` 不读 `payload_json`；`listAdminSyncDetailOps` 优先使用；`localSyncRecordCounts` 30s 缓存并返回副本。 |
| P3-9 DB-9 | ✅ | `ApplyRemoteOps` 批路径：`AppliedOpIDs` / `EntityVersions`（IN 分块批量查询）预加载，实体写入仍走 `applyEntityOp` 保留 25 类实体语义，op 日志/版本/applied 标记由 `RecordRemoteBookkeeping` 每批一个 `WithImmediateTx` 写事务落盘；批事务失败转逐 op 写回退，预加载失败整体回退原逐 op 路径；批内过期/重复 op 只记 applied 不写 op 日志。含 `remote_ops_batch_test.go`（4 个路径测试）与 `ha_batch_test.go`（幂等重复记账、批量读取）。 |
| P3-9 HA-1 | ✅ | 过渡期措施保持（SkillMarket/SkillHub emitSync 300ms debounce+generation、过期清理无删除不 emit、`LoadSnapshot` 全表无变化跳过、`upsertSnapshotUser` 邮箱索引预取）。本轮完成增量与排除：SkillMarket 新增 `sm_ha_changes` 触发器变更日志 + `sm_ha_apply_guard` 抑制回放 + debounce 增量收集/白名单删除（未逐一改 60+ 写调用点，写调用点由触发器中立记录；排除表不装触发器）；SkillHub 快照增加 `Delta`/`Deleted*` 字段，`LoadSnapshot` 走 `applyDeltaSnapshot` 与基线记忆；Snapshot/Dump/Count 排除 `sm_sessions`、`sm_auth_tokens`、`sm_session_revocations`（不复制、不传播删除，旧完整快照仍兼容加载）；仅在 recorder 确认后消费变更日志。灰度依赖先升 follower 再升 leader。 |
| P3-10 CPU-10 排行榜刷新 | ✅ | 新增迁移索引 `idx_heartbeat_log_tenant_at (tenant_id, heartbeat_at)`；`SummarizeUserDurationsRanges` 一次心跳扫描服务多周期并在内存按周期切分（接口缺失时回退逐周期）；`mergeUserRankingRows` 用 `ListIdentitiesByUsers` 批量拉取全部租户身份并通过 `identityOwnerByAccount` 解析绑定邮箱/手机，消除 N+1（接口缺失时回退逐用户查询）；过期 heartbeat 行清理沿用既有 `RecordHeartbeat` 每 500 次概率删除 90 天前行的逻辑；新增可选探针 `HasUserUsageInRange`（`user_usage_daily` 正用量或 `machine_heartbeat_log` 非空 user 行），刷新跳过无用量租户并写入空周期缓存，探针失败回退原计算；刷新日志包含 computed/total、skipped、queries 与耗时。第二十五轮加固 `RankingCache` 生命周期与单飞路径：`GetOrCompute` 计算中 panic 也会在 defer 中注销 inflight 并关闭 done，后续同 key 请求可重新计算而不是等待到自身 ctx 超时返回 nil；`Start`/`Stop` 使用 `sync.Once`，并发/重复调用不再重复关闭 channel 触发 panic（仍要求先 `Start` 再 `Stop`，见 §40）。 |
| Phase 0 基线/压测脚本/benchstat | 🟡 | P0-3 本机基准部分完成：新增 `hubcenter/internal/store/sqlite/perf_baseline_test.go`（GetByID、200 路由列表、2 删 3 写路由批量事务、500 条 HA op 拉取 200 条、HA op 本地追加）并运行两服务 `go test -count=3 -run '^$' -bench . -benchmem`，原始输出保存于 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`（本机开发机数据，波动明显，非生产阈值，不能冻结 §4.1 指标）。其余仍需生产/独立基准环境：生产 pprof（6060/6061）、RSS/GOMAXPROCS/WAL/维护日志序列、生产环境 benchstat 阈值冻结与生产门禁执行。第九轮补充 3 个 P2-7 用户链接基准（`BenchmarkHubUserLinkListByHubID`/`ListByEmails`/`ApplyChanges`）并重跑刷新基线文件的 hubcenter 段。第十二轮补齐可重复本地工具与脚本：`tools/hubperf`（`benchgate` 比较 `go test -bench` 基准中位数并按阈值 JSON 判 ns/B/allocs 回退、支持每基准阈值/忽略清单/缺失基准开关/JSON 报告；`loadgen` 场景化 HTTP 加权回放，支持 `${VAR}` 展开、body_file、并发/时长/预热/请求数上限、蓄水池延迟分位与阈值；`wsload` 基于 gorilla/websocket 的连接压测，支持消息/间隔/响应等待/自动重连/阈值，读写截止时间受上下文约束）；`corelib/sqlitex/perf_benchmark_test.go` 新增共用层基准（`BenchmarkExecImmediateSingleInsert`、`BenchmarkWriteBatcherExecBatch32`）；`scripts/perf/` 新增 `run-hub-benchmarks.ps1`、`check-hub-benchmark-gate.ps1`、`run-hub-loadgen.ps1`、`run-hub-wsload.ps1`；`docs/benchmarks/` 新增阈值与回放场景示例 JSON。本地已通过 benchgate 对同一基线自比较（30 项比较全 ok）与基准采集脚本冒烟。第十三轮新增 `tools/hubperf baseline` 子命令与 `scripts/perf/collect-hub-baseline.ps1`：可一键采集 hub/hubcenter 的 CPU/heap/allocs/goroutine pprof、SQLite 主库/`-wal`/`-shm` 大小、进程 RSS/私有内存/线程数（Linux `/proc`、Windows PowerShell）并解析 hubcenter 维护日志序列，输出 JSON/Markdown 报告；本地 mock 采集与 `-strict` 路径已测试。第十四轮在真实本地 hub/hubcenter 进程上端到端执行 `hubperf baseline -strict`（8 个 profile 文件、进程指标含 Windows Peak RSS、SQLite 主库/WAL/SHM、维护日志 1 条，0 错误），报告归档于 `docs/benchmarks/hub-hubcenter-local-live-baseline-2026-12-19/`；`wsload` 新增 `-message-file` 支持 JSON 对象/字符串数组按序发送，补 WS 握手+心跳示例与入口解析回放请求。第十五轮示例回放场景补齐 LLM 流式请求（`stream:true`、`Accept: text/event-stream`），`check-hub-benchmark-gate.ps1 -UseBenchstat` 可调用官方 `benchstat` 生成 CSV 供 `benchgate -benchstat-csv` 做统计显著性对照。第十八轮复核修复 `wsload` 未提供消息时空转并误记 `ok` 的问题（`-message`/`-message-file` 至少提供一项，展开为空或消息数组全空直接报错），`run-hub-wsload.ps1`/`run-hub-soak.ps1` 同步必填校验，`run-hub-soak.ps1` 读取损坏/空的子报告改为容错记录并照常输出汇总。仍需生产/独立基准环境实际执行采集与数值冻结：生产 pprof（6060/6061）、RSS/GOMAXPROCS/WAL/维护日志序列、生产 benchstat 阈值冻结与 P2-6 生产数值调参。 |
| Phase 4 负载验证/CI 门禁/灰度 | 🟡 | 本地 CI 门禁工具链已就绪：`tools/hubperf benchgate` + `scripts/perf/check-hub-benchmark-gate.ps1` 可比较基线与当前基准输出并在 ns/op、B/op、allocs/op 回退超阈值时返回非零退出码，`docs/benchmarks/hub-benchmark-thresholds.example.json` 提供默认/单基准/忽略清单示例（本地门禁同时支持 `benchgate` 中位数比较与官方 `benchstat` 统计对照：`-benchstat-csv` / `check-hub-benchmark-gate.ps1 -UseBenchstat`，样本≥4 采用 benchstat 显著性结论，样本不足回退中位数；生产阈值冻结仍用 benchstat 口径），`run-hub-benchmarks.ps1` 可重采 hub/hubcenter/sqlitex 基准，`run-hub-loadgen.ps1`/`run-hub-wsload.ps1` 提供可重复回放与压测入口（含阈值校验与 JSON 报告）。EXPLAIN 回归与各包回归已通过。第十三轮新增 `scripts/perf/run-hub-soak.ps1`（默认 2h，并行编排 loadgen/wsload、周期采样 RSS/私有内存/线程数与 SQLite db/WAL 字节并汇出 `soak-summary.json`/`soak-summary.md`，子进程失败返回非零退出码）与生产采集/调参/灰度操作手册（§28），本地 4 秒冒烟通过；第十四轮 `run-hub-wsload.ps1` / `run-hub-soak.ps1` 支持消息文件参数，真实本地 baseline 采集链路（pprof/进程/SQLite/维护日志）端到端跑通。第十五轮 `benchgate -benchstat-csv` + `check-hub-benchmark-gate.ps1 -UseBenchstat` 落地官方 benchstat 统计比较门禁（本地 `go run golang.org/x/perf/cmd/benchstat@latest` 可用；合成基线验证显著回退、不显著、样本不足回退三条路径），并在真实本地 hub 服务上完成 20 秒 soak 冒烟（entry-probe 并发 8，62385 请求、8 个收尾取消，5 次采样，报告归档 `docs/benchmarks/hub-hubcenter-local-soak-smoke-2026-12-19/`）。第十六轮新增独立 CI 工作流 `.github/workflows/hub-perf-gate.yml`（PR 路径触发 + `workflow_dispatch`；`explain-regression` job 运行 `corelib/sqlitex` 全量测试与 hub EXPLAIN QUERY PLAN 回归用例；`bench-gate` job 在同一 runner 上以 `git merge-base` 建 base worktree，先 base 后 head 各采 6 个样本运行 hub/hubcenter/sqlitex 关键基准，`benchstat -format csv` 生成统计对照（失败则回退中位数），由 `tools/hubperf benchgate` 按 `docs/benchmarks/hub-benchmark-thresholds.example.json` 判回退，原始输出与门禁报告上传 artifact；本地已通过 YAML 结构校验、bash 语法检查、Linux 交叉编译与内嵌脚本冒烟，GitHub 远端首跑与生产阈值冻结仍待环境执行；第十七轮复核加固：基线解析优先取 PR 合并提交第一父（避免 `pull_request.base.sha` 停留在开 PR 时的旧基线），`run-bench.sh` 按预期基准清单逐个校验确实产出结果（漏跑/改名直接失败），`benchstat` 固定版本 `v0.0.0-20261209194708-331cfee220ce`（工作流与 `check-hub-benchmark-gate.ps1` 同步），PR 触发路径补充 `go.mod`/`go.sum`）。第十九轮修复 `loadgen` 阶段截止取消被误计为错误的问题（`context.WithTimeout` 到期产生的 `DeadlineExceeded` 未按阶段结束丢弃，导致干净回放出现虚假 `error_rate`，§30 本地 soak 冒烟中的 8 个错误与该行为相符；现与 `wsload` 阶段结束口径一致，短回放 errors=0）。仍需压测环境实际执行 2h soak（写队列不堆积、内存稳定、HA 滞后收敛）、基于生产/独立安静环境的 benchstat 阈值冻结与生产滚动灰度。 |

### 16.2 验证记录（2026-12-19，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `go test -count=1 ./corelib/sqlitex/`：ok（19.6s，Phase 1 阶段运行）。
- hub/hubcenter `internal/store/sqlite` 全量非 stress 测试（Phase 1 阶段）：hub 222.480s exit 0；hubcenter 457.469s exit 0（跳过 10K/50K/100K 压力用例）。
- `go test -count=1 -timeout 15m ./hub/internal/center/ ./hub/internal/llmservice/`：ok（2.623s / 5.440s，HB-1/HB-2）。
- `go test -count=1 -timeout 8m -run "Ranking|Rankings" ./hub/internal/httpapi/`：ok（3.076s，CPU-10）。
- `go test -count=1 -timeout 8m -run "Duration|Heartbeat|UserUsage|Ranking|Summarize" ./hub/internal/store/sqlite/`：ok（54.854s，CPU-10）。
- `go test -count=1 -timeout 8m -run "TestHeartbeatLogTenantTimeIndexUsed" ./hub/internal/store/sqlite/`：ok（0.724s，P2-5 EXPLAIN 回归）。
- `go test -count=1 -timeout 8m -run "TestHasQueuedMeteredGrantsWatermark" ./hub/internal/store/sqlite/`：ok（1.576s，P3-1 水位）。
- `go test -count=1 -timeout 8m -run "Dispatch|Sweep" ./hub/internal/botmgmt/`：ok（1.006s，CPU-9）；`go test -count=1 -timeout 5m -run "Heartbeat" ./hub/internal/ws/`：ok（1.540s，DB-8）。
- `go test -count=1 -timeout 8m -run "TestLLMRuntimeCache|TestSaveHubLLMPromptCacheConfigInvalidatesRuntimeCache|TestClearHubLLMPromptCacheHandlerPurgesRuntimeCache" ./hub/internal/httpapi/`：ok（73.790s，P3-2）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/ha/`：ok（3.156s，DB-9/HA-1/DB-10 回归）；`go test -count=1 -timeout 10m ./hubcenter/internal/hubs/`：ok（83.715s，HB-1/HB-3 回归）。
- `go test -count=1 -timeout 8m -run "Sync|EmitSync|Cleanup|Expired" ./hubcenter/internal/skillmarket/`：ok（3.454s，HA-1 debounce/清理短路）。
- `go test -count=1 -timeout 8m -run "TestHASyncOpRepo" ./hubcenter/internal/store/sqlite/`：ok（70.128s，DB-9/DB-10）；`go test -count=1 -timeout 8m -run "TestHASyncOpRepoRemoteBookkeepingBatch|TestHASyncOpRepoAppendRemoteIfMissing" ./hubcenter/internal/store/sqlite/`：ok（23.172s）。
- 说明：期间一次 `go test ./hub/internal/httpapi/` 因工作区无关并发改动 `corelib/pptx/import_rich.go` 语法错误失败，该文件恢复后重跑通过；本次未修改该文件。

### 16.3 本轮主要改动文件

- hub：`internal/center/{service.go,token_bank.go,capability_inventory.go}`、`internal/llmservice/{registry.go,token_bank_grant.go}`、`internal/httpapi/{llm_runtime_cache.go,user_rankings_cache.go,user_rankings_handler.go}`、`internal/store/{store.go,llm_service_registry.go}`、`internal/store/sqlite/{migrations.go,repositories_stub.go,llm_service_registry.go,perf_regression_test.go,llm_service_registry_watermark_test.go}`、`internal/device/runtime.go`、`internal/ws/handlers_machine.go`、`internal/botmgmt/bot_dispatch.go`、`internal/app/bootstrap.go`。
- hubcenter：`internal/hubs/{service.go,service_test.go,heartbeat_diff_test.go}`、`internal/ha/{service.go,remote_ops_batch_test.go}`、`internal/skillmarket/{ha_sync.go,store.go,store_auth.go}`、`internal/store/store.go`、`internal/store/sqlite/{ha_repo.go,repositories_stub.go,ha_batch_test.go}`。
- 共用层 `corelib/sqlitex/` 与两服务 `provider.go` 兼容层已在工作区就绪（Phase 1 提交内容包括它们）。

---

## 17. 第二轮审查与修复记录（2026-12-19 `review/fix/optimize`）

对 §16 未提交改动逐文件复审后，修复以下问题并补充回归测试：

1. **接口注释错位**：`hub/internal/store/llm_service_registry.go` 中新增的 `LLMServiceRegistryWatermarkRepository` 原插在 `LLMServiceRegistryRepository` 文档注释与接口定义之间，导致原注释绑到 Watermark 接口、Repository 无注释；已把 Watermark 接口移到 Repository 接口之后并恢复注释归属。
2. **心跳快速路径并发竞态（HB-1/HB-3）**：`registerHeartbeatHub` 的锁外快速路径原直接使用锁外读取的旧 `hub` 快照执行 `recordHubInstance`/`syncDomainRoutes`，并发管理员写或注册更新（含 HA 应用）后可能回写旧路由/旧 HA 快照或绕过禁用检查。现快速路径判定无变化后再 `GetByID` 复读一次：若行已变化或凭据/状态不再满足（secret 轮换、pending、disabled）则落回 `tenantAdminInventoryMu` 加锁慢路径，未变化才用最新行进入 `finishUnchangedHeartbeat`。同时修复注释中误写入的反斜杠转义。
3. **HA 实例指纹缓存健壮性**：`recordHubInstance` 原来在 `AppendHubInstance`（void）失败后仍缓存指纹，且 `hubInstanceSyncFingerprint` 失败返回空串也会被缓存，导致 HA 追加失败后直到下次字段变化才重试。现新增可选接口 `hubInstanceErrorAppender`（`ha.Service.AppendHubInstanceError` 返回错误，原 void 方法保留兼容），仅追加成功后写缓存；空指纹不缓存。另在 `InvalidateHubAuth` 中清掉该 hub 的指纹，覆盖 HA 应用与本地写导致的陈旧快照/回退内容场景。
4. **Token Bank 序号推进错误语义（HB-2）**：`ackDeliveredAutoSeqsFrom` 在 `AdvanceTokenBankAutoSeqCurrent` 失败时按“head 未知”处理返回 `-1`（不再返回旧正序号），并增加负序号入口保护；`runTokenBankAutoOnce` 仅在 `seq >= 0` 时更新本轮本地 `autoSeqs`，避免在未知 head 上继续扣款。
5. **运行时缓存 COW 写放大（P3-2 优化）**：`llm_runtime_cache.go` 原每次写/失效都克隆 providers/services/promptConfig 三张 map；改为 `llmRuntimeCacheUpdate` 按需克隆（只克隆本次访问的 map，其余 map 与上一快照共享），保持 `atomic.Pointer` 无锁读语义。
6. **排行榜批量身份解析回退（CPU-10）**：`mergeUserRankingRows` 增加 `batchIdentitiesLoaded` 标记，只有 `ListIdentitiesByUsers` 成功时才跳过 `GetByTenantIdentity` 回退（避免批量身份查询失败时漏解析绑定邮箱/手机）；手机账号统一用 `userRankingPhoneAccount` 归一化（容忍存储值带 `phone:` 前缀），与批量索引键保持一致。
7. **HA 追加入口防御**：`appendOpPrepared` 补上 `entityType`/`entityID` 非空校验（原只有 `appendOp` 有）。
8. **管理员清单 revision 稳定性（HB-1）**：`tenantAdminEmailsByTenant` 改为返回 `(map, ok)`；`tenantAdminInventoryRevision` 在 `ListAllTenantAdmins` 失败时返回 `adminRevision.current()`，不推进 revision/digest，避免瞬时读失败让无变化心跳看起来发生变化。

### 17.1 新增测试

- `hubcenter/internal/hubs/heartbeat_diff_test.go`：
  - `TestHeartbeatFastPathFallsBackWhenRowChangedAfterUnlockedRead`：模拟首次解锁读取拿到旧行、复读拿到并发写入后的新行，验证心跳落到加锁慢路径并把更新写到最新行。
  - `TestRecordHubInstanceFingerprintCache`：验证 HA 追加失败不缓存、成功后缓存复用、`InvalidateHubAuth` 后重新追加。

### 17.2 验证记录（本轮）

- `go vet ./hub/internal/store/ ./hub/internal/center/ ./hub/internal/httpapi/ ./hubcenter/internal/hubs/ ./hubcenter/internal/ha/`：通过。
- `go test -count=1 -timeout 12m ./hubcenter/internal/hubs/`：ok（11.859s，全包，含新增 2 个测试）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/ha/`：ok（1.532s）。
- `go test -count=1 -timeout 10m ./hub/internal/center/ ./hub/internal/llmservice/`：ok（1.784s / 2.070s）。
- `go test -count=1 -timeout 15m ./hub/internal/httpapi/`：ok（892.709s，全包，确认排行榜/运行时缓存改动无其他回归）。
- `go test -count=1 -timeout 15m ./hub/internal/httpapi/ -run 'TestPublicUserRankings|TestMyRanking|TestLLMRuntimeCache|TestSaveHubLLMPromptCacheConfigInvalidatesRuntimeCache|TestClearHubLLMPromptCacheHandlerPurgesRuntimeCache|TestUserRanking|TestSortUserRanking|TestAssignUserRanking|TestNormalizeUserRanking|TestGetUserRankings|TestLLMUsageReportPinsSystemUserOutsideRanking'`：ok（4.613s）。
- `go test -count=1 -timeout 10m ./hub/internal/store/sqlite/ -run 'TestHasQueuedMeteredGrantsWatermark|TestHeartbeatLogTenantTimeIndexUsed'`：ok（0.721s）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/skillmarket/ -run 'Sync|EmitSync|Cleanup|Expired'`：ok（3.428s）。

### 17.3 本轮额外改动文件

- 除 §16.3 已列文件外：`hubcenter/internal/hubs/auth_cache.go`（`InvalidateHubAuth` 清理 hub 实例 HA 指纹）；`hubcenter/internal/hubs/heartbeat_diff_test.go`（新增回归测试）。

---

## 18. 第三轮推进（2026-12-19 继续完成未完成任务）

按文档剩余项落地 P3-4（部分）、P3-5（部分）、P3-10（完成）：

1. **P3-4 HA 自适应拉取间隔**：`hubcenter/internal/ha/syncer.go` 新增 `peerIdleState{streak, nextAt}` 与 `stateMu`/`nowFn`。`syncPeer` 仅在完整一轮未拉取到任何 op/快照且 backlog=0 时记为 idle（错误路径复位）；首次 idle 保持基础节奏，第 2 次起按 `interval` 倍增设置 `nextAt`（上限 `maxIdlePullInterval=60s`，原基础间隔 5s 生效为 10s→20s→40s→60s）；`syncAll` 通过 `peerSyncDue` 跳过未到期 peer；有 op 应用、快照追平或错误立即清零 streak 与 `nextAt`。
2. **P3-4 载荷大小分档 gzip**：`hubcenter/internal/httpapi/ha_sync_handlers.go` 的 `writeJSONMaybeGzip` 改为：`< haGzipMinBytes(1KB)` 直接明文（含 `Vary: Accept-Encoding`）；`1KB–64KB` 使用 `gzip.BestSpeed`；`≥64KB` 使用默认压缩级别；gzip writer 按档位分池复用。原有小载荷 gzip 测试已改为断言小载荷不压缩，并新增中/大载荷 gzip 分档用例。
3. **P3-4 同实体短时变更合并现状确认**：发送侧 `replacePendingPushOpLocked` 在入队时按 `(entity_type, entity_id)` 用更高版本 op 替换待发 op，`pushOpsToPeer` 发送前与 `HAOpsPullHandler` 响应前均调用 `CoalesceOps`（仅 LWW 实体、保留 append-only），本轮未改动语义，仅在文档中明确覆盖；超大单 op 的根本治理（SkillMarket 整库快照）仍属 P3-9 未完成项。
4. **P3-5 序列化/解压/压缩池化**：
   - `hubcenter/internal/ha/service.go`：`marshalPayload` 改用 `sync.Pool` 的 `bytes.Buffer` 与可重定向 sink 的池化 `json.Encoder`（去掉末尾换行保持与原 `json.Marshal` 字节一致），按 `haMarshalBufferMaxPoolCap(1MB)` 限制回池容量；`takePeerPushBatchBySize` 用同一套池化 encoder 的 `jsonEncodedSizePooled` 做精确计长（保留原 `json.Marshal` 语义与批大小上限，去掉 `pushMu` 临界区内的逐 op 分配）。
   - `hubcenter/internal/httpapi/ha_sync_handlers.go`：池化 `bytes.Buffer`、`json.Encoder`（标准库 Encoder 无 `Reset`，新增 `haJSONEncoderSink` 重定向目标 buffer 实现复用）、`gzip.Writer`（BestSpeed/Default 两池）；`trimOpsToByteBudget` 使用 `jsonEncodedSizePooled`（`json.Marshal` 等价长度，不逐 op 分配新切片）。
   - `hubcenter/internal/ha/syncer.go`：gzip 解压复用 `gzip.Reader`（`pooledGzipReader.reset`）与 `bytes.Buffer`（解压后 `json.Unmarshal`，保留原错误语义）。
   - JSON 序列化均发生在写事务与锁外（`appendOp`/`appendSnapshotUpsertIfChanged` 先序列化再调用 `appendOpPrepared`/`AppendLocalWithVersion`）；大响应流式化未做。
5. **P3-10 排行榜跳过无用量租户与刷新日志**：`RankingCache` 通过可选接口 `userUsagePresenceProbe.HasUserUsageInRange` 以最宽窗口（monthly）一次性探测租户是否有正 token 用量行或非空 user 心跳；无用量租户跳过 3 个周期的聚合，并直接写入空的 daily/weekly/monthly 缓存条目（请求不再落到按需计算）；探针出错时打印日志并回退原计算路径。`computeEntries` 返回查询计数，刷新日志输出 `refreshed entries for computed/total tenants (skipped idle, queries) in elapsed`。SQLite 实现 `sessionRepo.HasUserUsageInRange`：`user_usage_daily` 四类 token 合计 > 0 或 `machine_heartbeat_log` 在 `[start,end)` 有 `TRIM(user_id) <> ''` 的行。

### 18.1 新增/更新测试

- `hubcenter/internal/httpapi/ha_sync_handlers_test.go`：小载荷不压缩断言（原 gzip 用例调整）；新增 `TestHAOpsPullGzipsLargePayloadBySizeTier`（2KB/80KB 分档 gzip 并解码校验）。
- `hubcenter/internal/ha/syncer_test.go`：`TestSyncPeerAdaptiveIdleBackoffAndReset`（首次不降频、第 2 次 2×→20s、`syncAll` 倒退期内零请求、错误复位）；`TestPullOpsDecompressesGzipAcrossPooledReaders`（8 并发复用解压池）。
- `hubcenter/internal/ha/ha_serialization_test.go`：`TestMarshalPayloadMatchesJSONMarshalBytes`（含 HTML/引号/换行/中文载荷的字节与 hash 与 `json.Marshal` 一致）；`TestTakePeerPushBatchBySizeCountsEscapedPayloadJSON`（嵌套 JSON 引号/换行转义后精确计长，批不超预算且队列不丢 op）。
- `hub/internal/httpapi/user_rankings_cache_test.go`：`TestRankingCacheSkipsIdleTenants`（空闲租户零聚合调用且写入 3 条空缓存）、`TestRankingCacheProbeErrorFallsBackToCompute`。
- `hub/internal/store/sqlite/ranking_usage_probe_test.go`：`TestSessionRepositoryHasUserUsageInRange`（空租户、心跳窗口内外、跨租户、仅 token 增量用量）。

### 18.2 验证记录（本轮）

- `go vet ./hubcenter/internal/ha/ ./hubcenter/internal/httpapi/ ./hub/internal/httpapi/ ./hub/internal/store/sqlite/`：通过。
- `go test -count=1 -timeout 5m -run "TestHAOpsPull|TestTrimOpsToByteBudget|TestHASnapshot" ./hubcenter/internal/httpapi/`：ok（0.855s）。
- `go test -count=1 -timeout 5m -run "TestSyncPeerAdaptive|TestPullOpsDecompresses|TestTakePeerPushBatchBySize|TestEnqueuePushOp" ./hubcenter/internal/ha/`：ok（0.397s）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/ha/`：ok（2.963s，全包）；修正计长后复跑 `-run "TestMarshalPayloadMatches|TestTakePeerPushBatchBySize|TestSyncPeerAdaptive|TestPullOpsDecompresses"`：ok（0.463s）。
- `go test -count=1 -timeout 10m -run "TestRankingCache|TestPublicUserRankings|TestMyRanking" ./hub/internal/httpapi/`：ok（1.328s）。
- `go test -count=1 -timeout 10m -run "TestPublicUserRankings|TestMyRanking|TestUserRanking|TestSortUserRanking|TestAssignUserRanking|TestNormalizeUserRanking|TestGetUserRankings|TestRankingCache|TestLLMUsageReportPinsSystemUserOutsideRanking|TestLLMRuntimeCache" ./hub/internal/httpapi/`：ok（11.641s）。
- `go test -count=1 -timeout 10m -run "TestSessionRepositoryHasUserUsageInRange|TestHeartbeatLogTenantTimeIndexUsed|TestSessionRepositorySummarizeUserDurations" ./hub/internal/store/sqlite/`：ok（19.502s）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/httpapi/`：全包仅 `TestAdminPageKeepsStyleAndScriptSplit` / `TestAdminPageSplitScriptOrder` 失败（两者读取 `hubcenter/web/admin/index.html` 与静态资源校验脚本/CSS 拆分契约；本轮改动文件与其无交集，未改动这些文件，其基线状态未进一步核实）；HA 相关用例均通过。

### 18.3 本轮改动文件

- `hubcenter/internal/ha/syncer.go`、`hubcenter/internal/ha/syncer_test.go`、`hubcenter/internal/ha/service.go`、`hubcenter/internal/ha/ha_serialization_test.go`。
- `hubcenter/internal/httpapi/ha_sync_handlers.go`、`hubcenter/internal/httpapi/ha_sync_handlers_test.go`。
- `hub/internal/httpapi/user_rankings_cache.go`、`hub/internal/httpapi/user_rankings_cache_test.go`。
- `hub/internal/store/sqlite/repositories_stub.go`、`hub/internal/store/sqlite/ranking_usage_probe_test.go`。

---

## 19. 第四轮推进（2026-12-19 继续推进）

1. **P3-9 HA-1 SkillHub 快照发射防抖**：`hubcenter/internal/skill/ha_sync.go` 的 `emitSync`/`runSyncEmission` 按 SkillMarket 同构加入 300ms 合并窗口与 `syncGen` generation 去重（`SkillStore.syncGen`），持续写入不再背靠背执行整份内存目录 dump；保留 panic 恢复与 pending 续跑语义。新增 `TestSkillHubEmitSyncDebouncesRapidWrites`（5 次突发 emit 只产生 1 次快照），既有 `TestSkillHubEmitSyncCoalescesConcurrentSnapshots` 通过。
2. **P3-9 HA-1 `LoadSnapshot` 兑换卡改 ON CONFLICT upsert**：`upsertSnapshotRedeemCard` 改为单条 `INSERT INTO sm_credit_redeem_cards ... ON CONFLICT(id) DO UPDATE SET ... WHERE <等价条件>`，条件用 SQL 表达原 `shouldApplySnapshotRedeemCard` 语义：本地终态不可降级为 active、来包终态总是获胜、其余按 `MAX(issued_at, exported_at, redeemed_at, revoked_at)` 比较版本，版本相同用 `status || char(0) || exported_at || ...` 做平局比较；删除逐行 SELECT 与 Go 侧比对辅助函数。新增 `TestLoadSnapshotRedeemCardUpsertSemantics` 覆盖版本高低、终态不可降级、终态新覆盖、版本相同按状态/`exported_by` 平局裁决等 8 个用例。
3. **P3-9 HA-1 `LoadSnapshot` 无变化写入跳过**：
   - `sm_credits_transactions` 由 `INSERT OR REPLACE` 改为 `INSERT ... ON CONFLICT(id) DO UPDATE SET ... WHERE 任一字段 <> excluded`：所有字段 `NOT NULL DEFAULT ''` 故无 NULL 比较陷阱；既保留原 REPLACE 的覆盖语义（存在更新路径时仍能纠正），又让内容相同的行不再删除重插，避免每份快照把全部历史流水整行重写。
   - `sm_admin_config`、`sm_auth_tokens`、`sm_sessions`、`sm_session_revocations` 由 `INSERT OR REPLACE` 改为 `ON CONFLICT DO UPDATE ... WHERE` 字段有差异才更新。
   - `sm_users` 的 upsert `WHERE` 从 `excluded.updated_at >= sm_users.updated_at` 扩展为「严格更新，或时间戳相等且任一字段变化」，时间戳相等且内容相同不再重写整行。
   - 新增 `TestLoadSnapshotNoopReloadSkipsWrites`：在 `sm_users`/`sm_credits_transactions`/`sm_admin_config`/`sm_credit_redeem_cards` 上挂触发器写计数，断言首次加载有写入、第二次相同快照重放 0 行写入。

### 19.1 验证记录（本轮）

- `go vet ./hubcenter/internal/skillmarket/ ./hubcenter/internal/skill/`：通过。
- `go test -count=1 -timeout 5m -run "TestLoadSnapshotNoopReloadSkipsWrites|TestLoadSnapshotRedeemCardUpsertSemantics|TestCreditRedeem|TestSkillMarketLoadSnapshot" ./hubcenter/internal/skillmarket/`：ok（0.840s）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/skillmarket/`：ok（98.437s，全包）。
- `go test -count=5 -timeout 5m -run TestSkillHubEmitSync ./hubcenter/internal/skill/`：ok（7.414s，5 次稳定）。
- `go test -count=1 -timeout 5m ./hubcenter/internal/skill/`：ok（1.829s，全包，含 debounce 新测试）。
- `go build ./hubcenter/...`：通过。
- 流水表 SQL 由 `DO NOTHING` 调整为条件 `DO UPDATE ... WHERE` 后复跑：`go vet ./hubcenter/internal/skillmarket/ ./hubcenter/internal/skill/` 通过；定向用例（`TestLoadSnapshotNoopReloadSkipsWrites|TestLoadSnapshotRedeemCardUpsertSemantics`）ok（1.408s）；最终代码状态下复跑全包：`./hubcenter/internal/skillmarket/` ok（27.090s）、`./hubcenter/internal/skill/` ok（1.767s）、`go build ./hubcenter/...` 通过。

### 19.2 本轮改动文件

- `hubcenter/internal/skill/ha_sync.go`、`hubcenter/internal/skill/store.go`、`hubcenter/internal/skill/ha_sync_test.go`。
- `hubcenter/internal/skillmarket/ha_sync.go`、`hubcenter/internal/skillmarket/redeem_card_snapshot_test.go`、`hubcenter/internal/skillmarket/snapshot_noop_test.go`。

---

## 20. 第五轮推进（2026-12-19 继续推进）

1. **P3-9 HA-1 `LoadSnapshot` 其余表跳过无变化写入**：`hubcenter/internal/skillmarket/ha_sync.go`
   - `sm_submissions`、`sm_ratings`、`sm_uploader_tiers`、`sm_pending_key_orders`、`sm_notification_sequences` 的 `ON CONFLICT ... WHERE excluded.updated_at >= local.updated_at` 扩展为「严格更新，或时间戳相等且任一业务字段不同」，相同快照重放不再重写。
   - `sm_purchase_records`、`sm_api_keys` 原本无 `WHERE` 的表补「任一列与 `excluded` 不同」条件（对 `key_status`/`status`/`api_key_id`/`buyer_email`/`assigned_at` 的保护性 `CASE` 保持不变；仅当来包字段确有差异时才执行 UPDATE）。
   - `sm_suite_purchases` 用 `CASE` 的有效新状态与本地状态比较，保护 `refunded` 不被回退的同时跳过无变化写入；`sm_problem_report_tombstones` 仅在 `deleted_at` 不同时更新。
   - 新增/扩展 `snapshot_noop_test.go`：对 16 张表挂 INSERT/UPDATE/DELETE 触发器计数，断言首次加载有写入、相同快照重放 0 行写入；并新增 `TestLoadSnapshotUserEmailAliasIndex` 验证同邮箱（大小写不敏感）不同 id 的新旧裁决与别名映射。
2. **P3-9 HA-1 `upsertSnapshotUser` 邮箱索引预取**：`LoadSnapshot` 开始处用一次 `SELECT id, email, updated_at FROM sm_users ORDER BY email COLLATE NOCASE, created_at` 构建 `snapshotUserIndex`（`email → id`，`id → {email, updated_at}`），替代每个快照用户一次的 `WHERE email = ? COLLATE NOCASE LIMIT 1`；同一事务内按写入/删除维护索引（新用户行可被后续行看到，被判旧的来包保留本地时间戳）。同邮箱别名接管、引用迁移、删除旧行、`userIDAliases` 映射语义不变。
3. **P3-6 hub 心跳成功日志节流**：`hub/internal/center/service.go` 的 `sendHeartbeatWithUsers` 每次成功心跳原先无条件 `log.Printf("[center] heartbeat OK ... body_snippet=...")`（每 30 秒一次 + 最长 800 字节响应体）。现构造授权相关响应签名（`DigitalEmployeeAuthorization`、`DigitalEmployeeAuthorizations` 数量、排序后的 `Authorizations` key、`VisibilityLock`），仅当签名变化或距上次输出满 `heartbeatOKLogInterval = 10m` 时输出；新增纯函数 `heartbeatOKLogDue` 与 `TestHeartbeatOKLogDue`、`TestLogHeartbeatOKThrottlesUnchangedResponse`。
4. **P3-5 HA 推送批次池化序列化**：`hubcenter/internal/ha/service.go` 的 `pushOpsToPeer` 将 `json.Marshal(map[string]any{"ops": ops})` 改为池化 `bytes.Buffer` + 池化 `json.Encoder` 编码结构体（单字段 `ops`，去掉编码器尾部换行；`defer putHAMarshalBuffer` 在请求完成返回后归还）。新增 `TestPushOpsToPeerSerializesPooledBodyLikeJSONMarshal` 用 `httptest` 捕获请求体，断言与旧 `json.Marshal` 输出逐字节一致且鉴权头保持。

### 20.1 验证记录（本轮）

- `gofmt -l`（本轮改动文件）：无输出。
- `go build ./hubcenter/... ./hub/...`：通过。
- `go vet ./hubcenter/internal/ha/ ./hubcenter/internal/skillmarket/ ./hub/internal/center/`：通过。
- `go test -count=1 -timeout 10m ./hubcenter/internal/ha/`：ok（1.486s；加入新推送测试后复跑 2.325s）。
- `go test -count=1 -timeout 10m ./hub/internal/center/`：ok（1.928s，全包）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/skillmarket/`：ok（47.115s，全包）。
- 重复稳定性：`go test -count=3 -run "TestHeartbeatOKLogDue|TestLogHeartbeatOKThrottlesUnchangedResponse" ./hub/internal/center/` ok（0.328s）；`go test -count=3 -run "TestLoadSnapshotNoopReloadSkipsWrites|TestLoadSnapshotUserEmailAliasIndex|TestLoadSnapshotRedeemCardUpsertSemantics" ./hubcenter/internal/skillmarket/` ok（0.541s）。

### 20.2 本轮改动文件

- `hubcenter/internal/skillmarket/ha_sync.go`、`hubcenter/internal/skillmarket/snapshot_noop_test.go`。
- `hub/internal/center/service.go`、`hub/internal/center/heartbeat_log_test.go`。
- `hubcenter/internal/ha/service.go`、`hubcenter/internal/ha/ha_serialization_test.go`。

---

## 21. 第六轮推进（2026-12-19，推进剩余项）

本轮按用户要求推进剩余任务：P3-9 HA-1 增量与排除、P3-4/P3-5 大响应流式化与超大单 op 瘦身、P2-2 薄适配、P2-5 报表读池/查询超时、P2-6 配置示例、P2-7 分片清单接口、P3-3 后台调度、P3-6 高频日志采样、P3-7 驱动评估；P3-2 按用户要求暂不动 `serviceRegistryMu`。

1. **P3-9 HA-1 SkillMarket 实体增量与排除表**（`hubcenter/internal/skillmarket/ha_delta.go`、`ha_sync.go`、`store.go`、`apikey_service.go`、`notification_service.go`）
   - 新增 `sm_ha_changes` 变更日志表：由各实体表上的 AFTER INSERT/UPDATE/DELETE 触发器写入 `(entity_type, entity_id, op, seq)`；回放期间通过 `sm_ha_apply_guard` 抑制触发器写入，避免应用远端快照产生回声；`LoadSnapshot` 补齐触发器/日志表初始化并兼容已存在数据库。
   - 增量采用 debounce 窗口内收集变更日志生成部分快照（`collectSnapshotDelta`）与白名单删除（`applySnapshotDelete`），保持原 `EntitySkillMarketSnapshot` 类型与版本顺序；仅在 recorder 成功确认后消费变更日志（`AppendSkillMarketSnapshotError`），失败保留日志待下次重试。
   - `Snapshot`/`DumpSnapshot`/`CountSnapshotRecords` 明确排除 `sm_sessions`、`sm_auth_tokens`、`sm_session_revocations`：这三类高频小对象不跨节点复制，增量跳过、删除不传播；`LoadSnapshot` 仍兼容旧完整快照（旧快照里的这些表仍可加载或被忽略）。
   - 此前轮次的 `LoadSnapshot` 全表无变化跳过与 `upsertSnapshotUser` 邮箱索引预取继续生效；测试 `auth_service_test.go` 在测试库补种子变更日志、`store_test.go` 测试库 `SetMaxOpenConns(1)` 避免 `:memory:` 多连接各自独立库；新增 `ha_delta_test.go`。
2. **P3-9 HA-1 SkillHub 增量快照**（`hubcenter/internal/skill/ha_sync.go`、`store.go`）
   - `Snapshot` 增加 `Delta`、`DeletedSkills`、`DeletedSuites`、`DeletedSuiteVersions`、`DeletedRatings`；新增 `diffSkillSnapshots`/`applyDeltaSnapshot`/`rememberSyncBaseline`，`LoadSnapshot` 对带 `Delta` 的快照走增量应用，对旧完整快照保持原路径；新增 `ha_delta_test.go`。
   - 兼容风险：新旧协议混跑期间 leader 若先升级可能发送旧 follower 不认识的字段/增量语义；灰度顺序为**先升级所有 follower，再升级 leader**（与 §7 一致）。
3. **P3-4/P3-5 大响应流式化与超大单 op 瘦身**（`hubcenter/internal/httpapi/ha_sync_handlers.go`）
   - 池化 `json.Encoder` 的 sink 由 `*bytes.Buffer` 改为 `io.Writer`，新增 `getHAJSONWriterEncoder`；保留 `getHAJSONEncoder` 兼容。
   - 新增 `writeJSONStreamMaybeGzip(w, r, status, estimatedBytes, payload)`：直接以 `json.Encoder` 流式写到 response/gzip（`bufio` 32KiB），按估计大小选 `<1KiB` 明文、`<64KiB` `BestSpeed`、`>=64KiB` Default 池；编码错误只记录日志（header 已写）。
   - `trimOpsToByteBudgetWithSize` 返回保留 ops 的编码字节总数（`trimOpsToByteBudget` 委托保持测试兼容）；`HAOpsPullHandler` 用 `opsEncodedBytes+256`、`HASnapshotPullHandler` 用 `len(PayloadJSON)+512` 估计大小选择流式 gzip 档位。
   - 超大单 op 瘦身由 HA-1 增量快照与排除会话/token 对象共同实现（SkillHub 增量 + SkillMarket 增量白名单）；旧版本混跑期首次全量快照仍可能较大，依赖灰度顺序。
4. **P2-2 BillingWriteBatcher 薄适配**（`corelib/sqlitex/domain_batcher.go`、`hubcenter/internal/llmservice/write_batcher.go`、`write_batcher_test.go`）
   - 新增泛型 `sqlitex.DomainBatcher[T,R]`/`DomainBatchFunc`：队列/flush 窗口聚合/逐调用方结果回执/15s flush 超时/`writeMu` 并发串行化/队列满同步回退/panic 隔离与结果数量不匹配错误；`defaultFlushTimeout` 复用同包 `batcher.go` 常量。
   - `BillingWriteBatcher` 只保留 `writer` 与 `core`：`runBatch` 维持 `WriteBillingBatch(ctx, usages, attempts)` 原契约，`inserted` 按 attempt 位置回填，保留 `errBillingBatchWriterMissing`/`errBillingBatchResultMismatch`/`errBillingBatchWriterPanicked`；`writeUsage`/`writeAttempt` 签名与 nil 行为不变。
   - 资金路径谨慎：`hubcenter/internal/store/sqlite/llm_billing_batch_repo.go` 的 `WriteBillingBatch` 事务/重试语义未改（仍显式 BeginTx/Commit），避免 `WithImmediateTx` 在 commit 返回 busy 时重试带来资金写入歧义。
5. **P2-5 报表独立只读池与统一查询超时**
   - `corelib/sqlitex/config.go` 新增 `ReportReadOpenConns`/`ReportReadIdleConns`（默认 idle 跟随 open；`MemoryBudgetBytes` 计入 report 连接）；`provider.go` 新增 `Provider.Report *sql.DB`（仅 `ReportReadOpenConns>0` 时打开，`Close` 关闭）。
   - 新增 `corelib/sqlitex/query_timeout.go`：`DefaultQueryTimeout=30s`、`WithQueryTimeout(ctx, timeout)`（已有 deadline 保持）。hub 配置默认 `report_read_open_conns=4`/`idle=2`，hubcenter 默认 2/1，bootstrap 均传入 Provider。
   - hub `LLMUsageReportRepository` 使用报表池作为读连接并对 `LLMUsageReportImported`/`LoadLLMUsageReportRows`/`AggregateLLMUsageUserTotals` 加 `WithQueryTimeout`；`NewRouterWithReadDB` 新增 `hubReportDB` 参数（`NewRouter` 传 nil，bootstrap 传 `provider.Report`），router fallback 到 `hubReadDB`；新增 `hub/internal/httpapi/query_timeout.go` 包裹 `usage-report`/`usage-reconciliation`/`cloud-workspaces/audit/export`。
   - 迁移新增 `idx_llm_usage_report_sources_scope ON llm_usage_report_sources(tenant_id, scope, hour)`；entries 走既有 `idx_llm_usage_report_entries_scope`，provider_multipliers/pricing 走既有 covering key 索引（尝试新增的未被 SQLite 查询计划选用的索引已移除）；新增 `TestLLMUsageReportAggregateQueriesUseReportIndices` 断言无 `SCAN llm_usage_report_`。
6. **P2-7 HB-1 分片清单接口**
   - hub 新增 `hub/internal/center/inventory_shard.go`：`inventory_sharded` 标记、`shardedCapabilities`（去掉 3 个 email 列表 + marker）、`inventoryShardChunks`（JSON→gzip BestSpeed→base64 切 512KiB 片，digest 取 caps 内或重算）、`uploadInventoryShards` 顺序 POST。`sendHeartbeatWithUsers` 在心跳载荷 >32KiB 时先上传分片，全部 2xx 后发送瘦身心跳；任何上传失败回退完整 legacy payload，保证旧 hubcenter 兼容。
   - hubcenter 新增 `POST /api/hubs/{id}/inventory`（`hubcenter/internal/httpapi/hub_inventory_handler.go`）：先 `VerifyHubSecret`，分片暂存（4MiB body、512KiB chunk、64 片、16MiB compressed、64MiB raw、10 分钟过期清理），齐片后拼接/可选 gzip 解压/JSON 解析/`ApplyHubInventory`；路由在心跳路由后注册。
   - hubcenter `hubcenter/internal/hubs/inventory_shard.go`：`CapabilityInventoryDigest` 与 hub 同算法；`ApplyHubInventory` 校验 digest、锁内重新鉴权、管理员 revision 规则、完整 caps 落库、必要时同步用户/管理员清单、相同 JSON 幂等返回；`mergeShardedHeartbeatCapabilities` 合并 stored inventory、剥离 marker、恢复 email 列表与缺失的 count/revision；若 stored 缺 inventory 则 `skipInventorySync=true` 防止误删。新增两侧 `inventory_shard_test.go`。
7. **P3-3 后台循环统一调度**
   - 新增 `corelib/bgsched`：`Scheduler` 单 goroutine+单 timer 驱动任务，支持 `Interval`、`InitialDelay` 错峰、按任务名确定性 `Jitter`、`Window` 本地时间窗（含跨夜与 `NextOpen`）、`Skip` 空转短路探针、panic 隔离、`Stats`；`Run(ctx)` 随 ctx 退出。新增 `scheduler_test.go`。
   - hubcenter：`background_scheduler.go` 将 expired-cleanup（5m）、db-maintenance（1m，启动后延迟 3s 错峰）、route-reconciliation（6h，延迟 2m）、ha-history-prune（配置 interval，延迟 5s）合并为一个 scheduler；`llm_init.go` 将 token-bank-cache-reconcile（启动执行+30m）与 llm-binding-cleanup（1m）合并为一个 scheduler，删除旧 ticker goroutine。
   - hub：`app.go` 将 knowledge-share-expiry（1h）与 billing-outbox-retention（24h，延迟 2m+jitter）合并；`bootstrap.go` 将 official-billing-reconcile（1m，延迟 4s）与 llm-registry-maintenance（5m，延迟 9s）合并进一个 scheduler。
   - 评审保留的循环：HA prober/syncer、llm usage/token bank ledger flush、provider monitor、ranking cache 等具有独立退避/事件通知/状态机，未强行合并。
8. **P3-6 高频日志采样/节流**
   - 新增 `corelib/lograte`：`Limiter.Allow(key, interval)` 首条必出、窗口内重复丢弃、按 key 过期清理与条目上限；新增 `limiter_test.go`。
   - hub `internal/center/service.go`：ve 授权降级拒绝（10m/baseURL）、user usage sync 失败（5m/baseURL）、邀请码 reconcile 失败（5m）、邀请码 sync 失败（5m/method+baseURL）改为限频日志。
   - hubcenter `internal/ha/syncer.go`：op log gap、快照追平失败、无快照头、apply pulled ops 失败、响应体过大反复日志按节点/序列/limit 限频。
   - 既有节流继续生效：hub 心跳成功日志、ws 机器心跳日志、HB-2 pass 日志、coalescer 失败日志。
   - P3-6 仍标 🟡 的唯一剩余项：诊断 failure event 仍同步 `Create`（写量低、失败需立即可见，未改为批写）。
9. **P2-6 配置示例**
   - `hub/configs/config.example.yaml` 与 `hubcenter/configs/config.example.yaml` 的 `database` 段补充 `report_read_open_conns`/`report_read_idle_conns`、`batch_flush_ms`/`batch_max_size`/`batch_queue_size`、`cache_size_kb`/`mmap_size_bytes`、`checkpoint_interval_sec`/`checkpoint_truncate_every`、`coalesce_flush_ms`/`coalesce_max_batch` 示例值与 P2-6 说明注释（仅示例文件，未改生产 `config.yaml`）。数值待 Phase 0 生产基线后定参。
10. **P3-7 驱动评估结论**
    - 在独立临时模块（不修改主模块 `go.mod`/`go.sum`）用相同表结构、索引与 pragma（WAL、synchronous=NORMAL、cache_size=-16384、max open conns=1，50k 行种子）对比 `modernc.org/sqlite v1.46.1` 与 `github.com/mattn/go-sqlite3 v1.14.47`（Windows amd64、gcc、CGO_ENABLED=1、`-benchtime=300ms -count=2`）：

| 基准（每次操作） | modernc | cgo (go-sqlite3) | 观察 |
|---|---|---|---|
| PointSelect（主键点查） | 13.89–13.99µs | 10.56–11.08µs | cgo 快约 20% |
| SingleUpdate（单行 UPDATE） | 13.01–13.39µs | 9.60–9.65µs | cgo 快约 28% |
| RangeAggregate（索引范围 GROUP BY） | 2.41–2.74ms | 1.93–2.39ms | 波动较大，cgo 约 10%–25% 快 |
| BatchInsert（50 行事务批写） | 3.03–3.45ms | 2.49ms（另一次离群 571ms） | 噪声大，cgo 无明显数量级优势 |

    - 结论：主基准下 cgo 仅约 10%–30% 优势，范围/批写受 WAL/磁盘/AV 抖动影响显著，未达到替换 modernc 纯 Go 驱动的收益门槛；反而需要承担 CGO 工具链、Windows 交叉编译、`gcc` 构建与安全维护成本。**主线继续使用 `modernc.org/sqlite`，不切换**；若 Phase 0 生产 pprof 显示 SQLite CPU 为绝对主导，再在独立环境用 benchstat 冻结基线并评估 cgo 条件构建的灰度方案（不在主线直接替换）。
11. **P3-2**：按用户要求保持现状（`serviceRegistryMu` 不按租户分片，避免破坏锁顺序契约：账务 stripe / `tokenBankGrantMu` / `serviceRegistryMu`）；`globalLLMRuntimeCache` 原子快照已在上一阶段完成。
12. **Phase 0/4**：生产 pprof、2h soak、benchstat 门禁与滚动灰度仍需生产/独立基准环境，本机无法完成（用户已确认）。

### 21.1 新增/更新测试

- `corelib/bgsched/scheduler_test.go`：任务运行、panic 隔离、Skip 空转短路、参数校验、时间窗 Contains/NextOpen、确定性 Jitter。
- `corelib/lograte/limiter_test.go`：首条放行、窗口内丢弃、独立 key、时钟推进、nil/零间隔、条目上限。
- `hubcenter/internal/skillmarket/ha_delta_test.go`、`hubcenter/internal/skill/ha_delta_test.go`：增量快照、删除白名单、排除表与兼容加载。
- `hubcenter/internal/hubs/inventory_shard_test.go`、`hub/internal/center/inventory_shard_test.go`：完整清单落库/瘦心跳合并、digest 不匹配拒绝、缺库存标记、分片 gzip+base64 往返与上传校验。
- `hubcenter/internal/llmservice/write_batcher_test.go` 更新为通过 `sqlitex.DomainBatcher` 控制窗口/批大小，并保留并发 flush 使用 `writeAttempt`。
- `hub/internal/store/sqlite/perf_regression_test.go` 新增 `TestLLMUsageReportAggregateQueriesUseReportIndices`。

### 21.2 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt`（本轮修改目录/文件）：无输出。
- `go build ./corelib/bgsched/ ./corelib/lograte/ ./corelib/sqlitex/ ./hub/... ./hubcenter/...`：通过。
- `go vet ./corelib/bgsched/ ./corelib/lograte/ ./corelib/sqlitex/ ./hub/internal/app/ ./hub/internal/center/ ./hub/internal/config/ ./hub/internal/httpapi/ ./hubcenter/internal/app/ ./hubcenter/internal/config/ ./hubcenter/internal/ha/ ./hubcenter/internal/hubs/ ./hubcenter/internal/httpapi/ ./hubcenter/internal/llmservice/`：通过。
- `go test -count=1 -timeout 12m ./corelib/bgsched/ ./corelib/lograte/ ./hubcenter/internal/app/ ./hub/internal/app/ ./hub/internal/center/ ./hubcenter/internal/ha/ ./hub/internal/config/ ./hubcenter/internal/config/ ./hubcenter/internal/llmservice/`：ok（0.717s / 1.224s / 171.961s / 1.070s / 2.054s / 1.679s / no test files / 0.918s / 22.375s）。
- `go test -count=0 ./hub/internal/httpapi/ ./hubcenter/internal/httpapi/ ./hub/internal/store/sqlite/ ./hubcenter/internal/store/sqlite/ ./hub/internal/ws/ ./hub/internal/device/`：全部测试二进制编译通过。
- `go test -count=1 -timeout 10m ./hubcenter/internal/httpapi/ -run 'TestHAOpsPull|TestHASnapshotPull|TestTrimOpsToByteBudget|TestHAOpsApply|TestHubInventory|TestHubHeartbeat|TestHAInventory'`：ok（1.200s）。
- `go test -count=1 -timeout 10m ./hubcenter/internal/hubs/ -run 'TestApplyHubInventory|TestMergeSharded|TestInventoryShard|TestHeartbeat|TestSyncHub'`：ok（2.131s）；此前 `-run 'TestHeartbeat|TestCapabilities|TestSyncHub'` 全量 ok（58.528s）。
- `go test -count=1 -timeout 10m ./hub/internal/ws/ ./hub/internal/device/ -run 'TestHeartbeat|TestTokenUsage|TestUpsert|TestMarkOnline'`：ok（0.307s / 0.308s）。
- `go test -count=1 -timeout 5m ./hub/internal/httpapi/ -run 'TestLLMUsageReport|TestUsageReconciliation|TestAdminCloudWorkspaceAuditExport'`：ok（2.006s）。
- 收尾修复后复跑：`go test -count=1 -timeout 8m ./corelib/bgsched/ ./corelib/lograte/ ./corelib/sqlitex/` ok（0.749s / 0.746s / 2.831s，含新增 `TestReportPoolIsQueryOnlyAndServesReads` 与 scheduler Skip panic 用例）；`go test -count=1 -timeout 8m ./hubcenter/internal/skillmarket/ -run 'TestDumpSnapshotExcludes|TestEmitSyncEmitsOnlyChangedRows|TestLoadSnapshotAppliesDeletes|TestDeltaSnapshot|TestLoadSnapshotNoop|TestLoadSnapshotUserEmailAliasIndex'` ok（1.908s）；`go build ./corelib/... ./hubcenter/internal/skillmarket/` 通过。
- 本轮功能包定向测试：`./hubcenter/internal/skillmarket/` 全包 ok（63.387s）；`./hubcenter/internal/skill/` 全包 ok（2.726s）；`./corelib/sqlitex/ -run TestWithImmediateTxRetriesWhileBusy` ok（4.033s）；`./hubcenter/internal/llmservice/ -run TestBillingWriteBatcher` ok（0.469s）；`./hubcenter/internal/store/sqlite/ -run TestWriteBillingBatch` ok（14.925s）；`./hub/internal/store/sqlite/ -run 'TestLLMUsageReport|TestLLMUsageUserTotals|TestHeartbeatLogTenantTimeIndexUsed|TestViewerTokensTokenHashIndexUsed'` ok（14.209s）；`./hubcenter/internal/ha/` 全包 ok（1.544s）；`./hub/internal/center/` 全包 ok（2.600s）。
- 说明：本机 `corelib/sqlitex` 的 `TestWithImmediateTxRetriesWhileBusy` 属既有 timing 敏感用例，曾偶发超时一次，重跑通过；`hubcenter/internal/httpapi` 全包仍存在与本计划无交集的静态拆分契约用例失败（基线未核实），本轮未改动相关静态资源。

### 21.3 本轮改动文件

- 新增：`corelib/bgsched/scheduler.go`、`corelib/bgsched/scheduler_test.go`、`corelib/lograte/limiter.go`、`corelib/lograte/limiter_test.go`、`corelib/sqlitex/domain_batcher.go`、`corelib/sqlitex/query_timeout.go`、`corelib/sqlitex/report_pool_test.go`、`hub/internal/center/inventory_shard.go`、`hub/internal/center/inventory_shard_test.go`、`hub/internal/httpapi/query_timeout.go`、`hubcenter/internal/hubs/inventory_shard.go`、`hubcenter/internal/hubs/inventory_shard_test.go`、`hubcenter/internal/httpapi/hub_inventory_handler.go`、`hubcenter/internal/app/background_scheduler.go`、`hubcenter/internal/skillmarket/ha_delta.go`、`hubcenter/internal/skillmarket/ha_delta_test.go`、`hubcenter/internal/skill/ha_delta_test.go`、`hubcenter/internal/hubs/heartbeat_diff_test.go` 等。
- 修改：`corelib/sqlitex/{config.go,provider.go}`；`hub/internal/config/config.go`、`hub/internal/app/{bootstrap.go,app.go}`、`hub/internal/httpapi/router.go`、`hub/internal/store/sqlite/{llm_usage_reports.go,repositories_stub.go,migrations.go,perf_regression_test.go}`、`hub/internal/center/service.go`、`hub/internal/center/capability_inventory.go`、`hubcenter/internal/config/config.go`、`hubcenter/internal/app/{bootstrap.go,llm_init.go,token_bank_ledger_sync.go,db_maintenance.go}`、`hubcenter/internal/hubs/service.go`、`hubcenter/internal/httpapi/{router.go,ha_sync_handlers.go}`、`hubcenter/internal/llmservice/{write_batcher.go,write_batcher_test.go}`、`hubcenter/internal/ha/{service.go,syncer.go}`、`hubcenter/internal/skillmarket/{ha_sync.go,store.go,apikey_service.go,notification_service.go,auth_service_test.go,store_test.go}`、`hubcenter/internal/skill/{ha_sync.go,store.go,ha_sync_test.go}`、`hub/configs/config.example.yaml`、`hubcenter/configs/config.example.yaml`。
- 说明：本轮未触碰工作区中与计划无关的并发改动（guiapp、corelib/pptx、hubcenter/web 等）；未修改生产 `config.yaml` 与任何生产凭据。

## 22. 第七轮推进（2026-12-19，收尾 P3-6 与 P2-8 剩余项）

本轮完成第六轮遗留的两项收尾；P3-2 仍按用户要求未动 `serviceRegistryMu`，P2-6 数值调参仍待 Phase 0 生产基线，Phase 0/4 受环境限制未做。已知边界仍在文档中保留：HA 单个 op 超过 `haMaxSignedBodyBytes`（128MiB）的推送/拉取上限依赖 HA-1 增量快照避免，本轮未新增分块传输。

1. **P3-6 诊断 failure event 改批写**（`hub/internal/diagnostics/failure_logs.go`、`hubcenter/internal/diagnostics/failure_logs.go`、两服务 `internal/store/sqlite/repositories_stub.go`）
   - `FailureEventRecorder.Record` 不再同步 `Create`：事件进入内存队列，250ms 窗口（`failureEventBatchWindow`）触发定时刷写，单次事务按 256 条分块（`failureEventBatchChunk`）；调用方不等待 SQLite，突发失败事件合并成批量写事务。
   - 新增 `FailureEventBatchCreator` 可选接口，两服务 SQLite `failureEventLogRepo.CreateBatch` 在单个 `WithImmediateTx` 事务内用 prepared statement 批量插入 `failure_event_logs`（整批原子，任何一行失败整批回滚）；仓储未实现该接口时回退逐行 `Create`，失败时只重试失败行及其后行，避免已写入行主键重复。
   - 失败批次保留在队列中、2s 后重试（`failureEventRetryDelay`）；写失败日志用 `lograte` 按 30s 限频；队列上限 4096（溢出丢弃并计数，1 分钟限频告警）；新增 `Stats()`（recorded/pending/batches/flushed/failed_batches/dropped）。
   - `RecordSync` 保留同步写入供一次性 recorder 使用（`hub/internal/httpapi/user_referral_handlers.go` 的推荐奖励失败记录改用 `RecordSync`，语义仍是请求内立即落库）；`Flush(ctx)` 供显式刷写与测试；`Close(ctx)` 停止定时器并刷写（之后 `Record` 回退同步写）。
   - 优雅退出：hub `App.Close()` 在 `hub/cmd/hub/main.go` HTTP `Shutdown` 后调用以刷写缓冲；hubcenter `App.Close()` 在关闭 `Provider` 前调用 `FailureEventRecorder.Close`。`hub/internal/httpapi/router.go` 为 cloudworkspace 单独构造的记录器未接入 `App.Close()`，优雅退出与非优雅退出均依赖 250ms 定时器刷写，进程退出时最多损失最后一个窗口（中心服务记录器已由 `App.Close()` 刷写）；若与定时器刷写并发，`Close` 的 `flushMu` 串行化保证仍有最后一次重试机会。
   - event ID 改为进程内严格递增（`nextFailureEventID` CAS），避免同一时钟刻度生成重复主键导致整批事务反复失败；`DetailsJSON` 仍缺省为 `{}`。
2. **P2-8 独立诊断指标导出与应急关闭说明**
   - 新增全局管理员端点 `GET /api/admin/center/token-bank-auto/stats`（`hub/internal/httpapi/token_bank_handlers.go` 的 `GetCenterTokenBankAutoStatsHandler`，路由与 `/api/admin/center/status` 同样使用 `requireGlobalAdminAllowTenantQuery`），返回：
     - `stats`: `passes` / `confirms` / `debits` / `registry_loads`（`center.Service.TokenBankAutoStats()` 已有计数首次获得 HTTP 导出）；
     - `settings`: `enabled` / `max_per_withdraw_micro` / `service_group_id`（与 `GET /api/token-bank/auto` 同口径的当前生效值，含缺省值）。
   - 应急关闭开关说明：
     - 开关文档为系统设置 key `token_bank_auto_withdraw`（`system_settings` 表，值存于 `value_json` 列）。应急关闭写入 `{"enabled":false}`（保留其它既有字段，如 `service_group_id`），例如：
       `INSERT INTO system_settings (key, value_json, updated_at) VALUES ('token_bank_auto_withdraw', '{"enabled":false}', strftime('%Y-%m-%dT%H:%M:%SZ','now')) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at;`
       写入后可通过新端点确认 `settings.enabled=false`。
     - 生效范围：下一轮心跳后台 `runTokenBankAutoOnce` 与准入缺口 `PullTokenBankForAdmissionShortfall` 都会读取该设置并在 `enabled=false` 时跳过自动补款/自动补足（设置读取或解析失败时自动路径同样不执行）；已经发起的 HubCenter 确认/扣款不被中断；手动提取 `POST /api/token-bank/withdraw` 不检查该开关、仍可用。
     - 恢复：把文档改回 `{"enabled":true,...}`（或删除该行，缺省文档默认开启；仅缺 `enabled` 字段会被解析为关闭，恢复时需显式写 `true`）。
     - 辅助限流：`PUT /api/token-bank/auto` 只修改本机单次自动提现上限 `max_per_withdraw_micro` 并保留文档其它字段（不会改变 `enabled`），不是应急关闭开关。

### 22.1 新增/更新测试

- `hub/internal/diagnostics/failure_logs_test.go`、`hubcenter/internal/diagnostics/failure_logs_test.go`：40 条事件合并为 1 次事务（`batches=1`）；300 条事件跨 256 分块（2 批）且 ID 唯一；定时窗口自动刷写（3 条 1 批）；批次失败保留 5 条等待重试且成功后不重复写入；无批量接口仓储逐行回退（第 2 行失败后只重试剩余 3 行、无重复）；`RecordSync` 立即写与 `Close` 后 `Record` 回退同步写。
- `hub/internal/store/sqlite/failure_logs_batch_test.go`、`hubcenter/internal/store/sqlite/failure_logs_batch_test.go`：`CreateBatch` 批量插入 3 行（跳过 nil、空批 no-op）；重复主键整批回滚不留部分行。
- `hub/internal/httpapi/token_bank_auto_stats_test.go`：stats 含 4 个计数键；`settings.enabled=false` 与上限/分组回显；切换 `enabled=true` 后回显更新；nil centerSvc 返回 503。
- `hub/internal/httpapi/admin_middleware_test.go`：管理员路由矩阵补充 `GET /api/admin/center/token-bank-auto/stats`（租户管理员 403）。
- 更新 `hub/internal/cloudworkspace/gc_test.go`：调用 `svc.Failures.Flush(ctx)` 后再断言 failure log 行（原先依赖同步落库）。

### 22.2 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l`（本轮改动 Go 文件）：无输出（已格式化）。
- `go build ./hub/... ./hubcenter/...`：通过。
- `go vet ./hub/internal/diagnostics/ ./hub/internal/store/sqlite/ ./hub/internal/httpapi/ ./hub/internal/cloudworkspace/ ./hub/internal/app/ ./hub/cmd/hub/ ./hubcenter/internal/diagnostics/ ./hubcenter/internal/store/sqlite/ ./hubcenter/internal/app/`：通过。
- `go test -count=1 -timeout 5m ./hub/internal/diagnostics/ ./hubcenter/internal/diagnostics/`：ok（1.197s / 0.745s）。
- `go test -count=1 -timeout 5m -run 'TestFailureEventLogRepoCreateBatch' ./hub/internal/store/sqlite/`：ok（0.518s）；`./hubcenter/internal/store/sqlite/`：ok（0.337s）。
- `go test -count=1 -timeout 8m ./hub/internal/cloudworkspace/`：ok（40.388s）。
- `go test -count=1 -timeout 8m -run 'TestCenterTokenBankAutoStats' ./hub/internal/httpapi/`：ok（4.174s）。
- `go test -count=1 -timeout 10m -run 'TestTenantAdminSystemSettingsAreTenantScoped' ./hub/internal/httpapi/`：ok（1.461s）。
- `go test -count=1 -timeout 5m ./hub/internal/app/`：ok（0.836s）；`go test -count=1 -timeout 12m ./hubcenter/internal/app/`：ok（38.514s，全包）；`go test -count=1 -timeout 8m ./hubcenter/internal/ha/`：ok（1.578s）。
- `go test -count=1 -timeout 10m -run 'TestReconcileUserReferralRewards|TestWriteReferral' ./hub/internal/httpapi/`：ok（1.750s）；`go test -count=1 -timeout 5m -run 'TestReferralRegistrationKeepsSuccessWhenRewardProcessingFails' ./hub/internal/httpapi/`：ok（1.236s）；`go test -count=1 -timeout 10m -run 'TestCloudWorkspace|TestAdminCloudWorkspace|TestUserReferral' ./hub/internal/httpapi/`：ok（23.502s）。
- 说明：本轮未跑 `hub/internal/httpapi` 与 `hubcenter/internal/httpapi` 全包（前者全量约 15 分钟，后者存在与本计划无关的静态拆分契约用例失败且基线未变）；未重跑两服务 `internal/store/sqlite` 全量（约 4–8 分钟）。

### 22.3 本轮改动文件

- hub：`internal/diagnostics/{failure_logs.go,failure_logs_test.go}`、`internal/store/sqlite/{repositories_stub.go,failure_logs_batch_test.go}`、`internal/httpapi/{token_bank_handlers.go,router.go,user_referral_handlers.go,token_bank_auto_stats_test.go,admin_middleware_test.go}`、`internal/cloudworkspace/gc_test.go`、`internal/app/{app.go,bootstrap.go}`、`cmd/hub/main.go`。
- hubcenter：`internal/diagnostics/{failure_logs.go,failure_logs_test.go}`、`internal/store/sqlite/{repositories_stub.go,failure_logs_batch_test.go}`、`internal/app/{app.go,bootstrap.go}`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产 `config.yaml` 与任何生产凭据；`go.mod`/`go.sum` 未改动。

## 23. 第八轮推进（2026-12-19，P2-9 路由批量写入、HB-1 端到端验证与 P0-3 本机基准）

本轮完成三项：补齐 P2-9 中“路由表写入改走批处理”的缺口；为 P2-7 的分片清单接口补 HTTP 端到端测试与两侧摘要固定向量；按 Phase 0 P0-3 采集本机 SQLite 基准。P3-2 仍按用户要求未动 `serviceRegistryMu`；P3-1 读路径不可变快照因返回对象会被计费/资金路径原地修改后保存，本轮未引入共享缓存；Phase 0 其余生产项（pprof/RSS/WAL/回放脚本）与 Phase 4 仍受环境限制。

1. **P2-9 路由差量写入单事务批处理**
   - `hubcenter/internal/hubs/service.go`：`syncDomainRoutes` 先收集 `deleteIDs`（按既有列表顺序，结果确定）与 `upserts`，当路由仓储实现可选接口 `hubDomainRouteBatchApplier`（`ApplyHubDomainRouteChanges(ctx, deleteIDs, upserts) error`）时一次提交；未实现时回退逐行 `DeleteByID` / `Upsert`。HA 的 `DeleteHubDomainRoute` / `AppendHubDomainRoute` 改为在数据库事务提交成功之后才追加，数据库写失败不再留下部分 HA op；无变化心跳仍然零写入、零 op。
   - `hubcenter/internal/store/sqlite/repositories_stub.go`：`hubDomainRouteRepo.ApplyHubDomainRouteChanges` 在单个 `BeginTx` 事务内先执行 DELETE、再批量 Upsert（`normalizeStoreTenantID` 与原 `Upsert` 一致）；upsert 列表含 nil 或空 ID 时在开启事务前拒绝，避免坏批次先删除既有路由；空批次直接返回 nil。
   - 未把路由写入接入 `sqlitex.WriteBatcher`：其 `ExecContext` 要等待 flush 窗口（默认 100ms），而路由写入位于 `tenantAdminInventoryMu` 临界区内；显式单事务既合并同一次心跳的多行变更，又不引入额外等待。
2. **P2-7 分片清单接口端到端测试与跨包摘要固定向量**
   - 新增 `hubcenter/internal/httpapi/hub_inventory_handler_test.go`：走真实路由 + SQLite `hubs.Service`，覆盖两片 gzip+base64 上传（第一片 `received:1/count:2`，第二片 `applied:true/count:2`）、落库 `user_emails` 与 `capabilities_digest`、重放同一上传保持落库内容不变；拒绝分支覆盖错密钥 401 `HUB_UNREGISTERED`、未知 Hub 401、digest 不匹配 400 `INVALID_INVENTORY`、坏 gzip 400、坏明文 JSON 400、非法分片字段 400 `INVALID_INVENTORY_CHUNK`、坏 base64 400、待确认 Hub 409 `HUB_PENDING_CONFIRMATION`、禁用 Hub 401（`verifyHubSecret` 将禁用 Hub 视为未授权）、鉴权缓存预热后直接经仓储禁用返回 423 `HUB_DISABLED`、nil service 返回 503。
   - 两侧 `inventory_shard_test.go` 增加同一份输入与同一硬编码期望值（`19f2903440e46739b7339d76a1d47a035c5b7149a9a876905cc63e68394a2c93`）的 `TestCapabilityInventoryDigestMatchesSharedVector`，验证 `capabilities_digest` 键被忽略且 Hub 侧 `inventoryShardChunks` 在缺 digest 时重算得到同一值；两个包不能互相 import，固定向量用于防止任一侧重构后 digest 漂移。
3. **Phase 0 P0-3 本机基准（部分完成）**
   - 新增 `hubcenter/internal/store/sqlite/perf_baseline_test.go`：`BenchmarkHubRepoGetByID`、`BenchmarkHubDomainRouteListByHubID`（200 条路由）、`BenchmarkHubDomainRouteApplyChanges`（2 删 3 写单事务）、`BenchmarkHASyncOpRepoListAfterSeq`（500 条 op，取 200 条）、`BenchmarkHASyncOpRepoAppendLocal`。
   - 运行 `go test -count=3 -run '^$' -bench . -benchmem -benchtime=1s`（两服务 `internal/store/sqlite`），原始输出保存为 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`。本机（Windows amd64，AMD Ryzen 7 8745HS，GOMAXPROCS=16）观测：hub `BenchmarkRecordUserTokenUsageSnapshot_IdleHeartbeat` 约 11.7–22.2µs/op、`BenchmarkMutateLLMServiceRegistry_300Grants` 约 9.0–10.1ms/op；hubcenter `BenchmarkHubRepoGetByID` 约 45–85µs/op、`BenchmarkHubDomainRouteListByHubID` 约 0.77–0.85ms/op、`BenchmarkHubDomainRouteApplyChanges` 约 0.28–0.35ms/op、`BenchmarkHASyncOpRepoListAfterSeq` 约 0.34–0.87ms/op、`BenchmarkHASyncOpRepoAppendLocal` 约 0.39–0.47ms/op。数据仅作本机回归对比，波动明显，不是生产阈值。

### 23.1 新增/更新测试

- `hubcenter/internal/hubs/route_batch_test.go`：批量路径初始同步 1 次事务 3 upsert、无变化 0 次写入、改名+删除 1 批 1 删 1 写并正确发出 HA op 与落库；批量失败时不落库且不发 HA op。
- `hubcenter/internal/store/sqlite/hub_domain_route_batch_test.go`：同一事务内删除、更新（保留 created_at、写入 tenant_id）与新增路由；含 nil upsert 的批在开事务前被拒绝且不删除既有行；空批次 no-op。
- `hubcenter/internal/httpapi/hub_inventory_handler_test.go`：分片上传端到端、幂等重放、401/409/423/400/503 拒绝分支。
- `hub/internal/center/inventory_shard_test.go`、`hubcenter/internal/hubs/inventory_shard_test.go`：两侧共享固定摘要向量。
- `hubcenter/internal/store/sqlite/perf_baseline_test.go`：hubcenter SQLite 5 个高频路径基准。

### 23.2 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -w` 本轮改动 Go 文件后无格式差异。
- `go vet ./hubcenter/internal/hubs/ ./hubcenter/internal/store/sqlite/ ./hubcenter/internal/httpapi/ ./hub/internal/center/`：通过。
- `go test -count=1 -timeout 12m ./hubcenter/internal/hubs/`：ok（11.360s，全包）。
- `go test -count=1 -timeout 8m ./hub/internal/center/`：ok（2.841s，全包）。
- `go test -count=1 -timeout 8m -run 'TestHubDomainRouteRepoApplyChanges' ./hubcenter/internal/store/sqlite/`：ok（0.325s）。
- `go test -count=1 -timeout 8m -run 'TestHubInventoryHandler' ./hubcenter/internal/httpapi/`：ok（0.521s）；`-run 'TestHAOpsPull|TestHASnapshotPull|TestTrimOpsToByteBudget|TestHAOpsApply|TestHubInventory|TestHubHeartbeat|TestHAInventory|TestRegisterHub'`：ok（1.157s）。
- `go test -count=1 -timeout 8m -run 'TestHeartbeat|TestSyncDomainRoutes' ./hubcenter/internal/hubs/`：ok（1.384s）。
- `go test -count=0 ./hubcenter/internal/store/sqlite/ ./hubcenter/internal/httpapi/`：测试二进制编译通过。
- 基准运行：`go test -count=3 -run '^$' -bench . -benchmem -benchtime=1s ./hub/internal/store/sqlite/` ok（17.341s）；`./hubcenter/internal/store/sqlite/` ok（37.598s）；结果已写入 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`。
- 说明：未跑两服务 `internal/httpapi` 与 `internal/store/sqlite` 全量包（前述原因与耗时）；本轮未改动 HA、计费与生产配置。

### 23.3 本轮改动文件

- hub：`internal/center/inventory_shard_test.go`。
- hubcenter：`internal/hubs/{service.go,route_batch_test.go,inventory_shard_test.go}`、`internal/store/sqlite/{repositories_stub.go,hub_domain_route_batch_test.go,perf_baseline_test.go}`、`internal/httpapi/hub_inventory_handler_test.go`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`、`docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`。
- 说明：本轮未触碰工作区中与计划无关的并发改动（guiapp、corelib/pptx、hubcenter/web 等）；未修改生产 `config.yaml` 与任何生产凭据；`go.mod`/`go.sum` 未改动。
## 24. 第九轮推进（2026-12-19，P2-7 用户/管理员清单差量批量同步）

本轮补齐第八轮复核时发现的 P2-7 残留缺口：能力清单摘要变化后，`syncHubTenantUserEmailInventory` 仍对清单内每个邮箱逐个 `ListByEmail` + `Upsert` + HA append，`syncHubTenantAdminEmailInventory` 也对每个管理员邮箱逐个 `Upsert`（且无条件删除不存在的 legacy 用户链接并发出 HA delete）。本轮改为一次读全量链接 + 期望清单 diff + 单事务批量应用。P3-2 仍按用户要求未动 `serviceRegistryMu`；P3-1 读路径不可变快照与 P2-6 生产调参、Phase 0 其余生产项、Phase 4 仍受环境或风险约束未推进。

1. **用户邮箱清单差量 + 单事务批量**
   - `hubcenter/internal/hubs/service.go`：`syncHubTenantUserEmailInventory` 先 `listHubUserLinksByHub` 读一次构建 `existingByID`，按归一化 tenant/email 去重并保留 `routeChecker.allowed` 过滤（不允许的邮箱仍走既有按范围删除 `deleteHubUserLinksByScope`，记录 `removedIDs` 防止本轮清理重复删除与重复 HA delete）；期望链接用 `primaryUserLinkIDForTenant`，`hubUserLinkMatchesInventory` 判定已一致的链接直接跳过（不写库、不发 HA op、不改 `created_at`/`updated_at`）；仅对新增或变化的候选调用 `adminManagedUserLinkEmails` 检查管理员托管链接（migration 链接跨租户阻止、admin user 链接仅同租户阻止，语义与旧逐邮箱检查一致）。
   - 新增可选接口 `hubUserLinkBatchEmailLister.ListByEmails(ctx, emails)`：候选邮箱一次批量查询管理员链接；仓储未实现时回退逐邮箱 `ListByEmail`。候选为空时零查询。
   - 新增可选接口 `hubUserLinkBatchApplier.ApplyHubUserLinkChanges(ctx, deleteIDs, upserts)` 与辅助 `applyHubUserLinkChanges`：仓储实现时删除与 upsert 在单事务提交，HA 的 `DeleteHubUserLink`/`AppendHubUserLink` 仅在数据库提交成功后发出（先 upsert 后 delete，与旧调用顺序一致）；未实现时回退逐行 `Upsert`/`DeleteByID`；无变化直接返回，不写库不发 op。
2. **管理员邮箱清单差量 + 单事务批量**
   - `syncHubTenantAdminEmailInventory` 同样一次 `listHubUserLinksByHub` 读全量链接，对管理员邮箱去重并仅写入新增/变化的管理员链接；仅当该邮箱不是普通用户且 `existingByID` 中确实存在 legacy `hul_user_` 链接时才删除（旧实现对不存在的 ID 也执行 DeleteByID 并发 HA delete，现不再产生空操作）；清理不再出现在清单中的管理员链接后统一走 `applyHubUserLinkChanges`。
3. **SQLite 仓储批量读取与单事务应用**
   - `hubcenter/internal/store/sqlite/repositories_stub.go`：`hubUserLinkRepo.ListByEmails` 对邮箱 trim+lower 去重、跳过空串，按 400 分块执行 `WHERE lower(email) IN (...)`（`readDB`，排序 `is_default DESC, updated_at DESC`）。
   - `hubUserLinkRepo.ApplyHubUserLinkChanges` 在开启事务前拒绝含 nil 或空 ID 的 upsert（坏批次不会先删除既有行），空批次 no-op；`WithImmediateTx` 内先 DELETE 再批量 Upsert（`normalizeStoreTenantID`、`boolToInt`，`ON CONFLICT(id)` 更新 hub_id/tenant_id/email/is_default/updated_at 而不改 created_at，与既有 `Upsert` 一致）。未接入 `sqlitex.WriteBatcher`，原因与 P2-9 路由批处理相同：flush 窗口等待会被放大到 `tenantAdminInventoryMu` 临界区。
4. **P0-3 本机基准补充**
   - `hubcenter/internal/store/sqlite/perf_baseline_test.go` 新增 `BenchmarkHubUserLinkListByHubID`（200 条链接）、`BenchmarkHubUserLinkListByEmails`（40 个邮箱）、`BenchmarkHubUserLinkApplyChanges`（1 删 1 写单事务）。
   - 重跑 `go test -count=3 -run '^$' -bench . -benchmem -benchtime=1s ./hubcenter/internal/store/sqlite/`（ok 57.080s）并刷新 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt` 的 hubcenter 段（hub 段保留先前采样）。本机观测：`HubUserLinkListByHubID` 约 0.735–0.840ms/op、`HubUserLinkListByEmails` 约 0.224–0.257ms/op、`HubUserLinkApplyChanges` 约 0.257–0.274ms/op；其余条目同机复测：GetByID 约 52–89µs/op、RouteList 约 0.657–0.679ms/op、RouteApply 约 0.257–0.269ms/op、HASyncOpListAfterSeq 约 0.584–0.730ms/op、HASyncOpAppendLocal 约 0.435–0.495ms/op。数据仍是本机回归基线，波动明显，不是生产阈值。

### 24.1 新增/更新测试

- `hubcenter/internal/store/sqlite/hub_user_link_batch_test.go`：`TestHubUserLinkRepoListByEmails` 覆盖大小写/重复/空串/缺失邮箱与 `nil` 输入；`TestHubUserLinkRepoApplyChanges` 覆盖同一事务删除 + 更新（保留 `created_at`）+ 新增、nil upsert 在事务前被拒绝且不删除既有行、空批次 no-op。
- `hubcenter/internal/hubs/inventory_sync_test.go`：`TestSyncHubTenantUserEmailInventoryDiffsInOneBatch`（40 邮箱首次一次批量 40 upsert、`ListByEmail` 0 次、`ListByEmails` 1 次查 40 邮箱、HA append 40；相同清单再次同步零写入/零 HA/零管理员链接查询且既有链接 `updated_at` 不变；删 1 加 1 时 1 次批量 1 写 1 删、`ListByEmails` 仅查 1 个新邮箱、HA 1 append + 1 delete 并验证落库）；`TestSyncHubUserInventoriesRespectsAdminManagedLinks`（另一 Hub 的 admin 链接与 migration 链接阻止创建普通用户链接，仅未被阻止邮箱被写入）；`TestSyncHubUserInventoriesAdminInventoryDiffs`（首次 `batchUpserts=2` 含用户与管理员，二次同清单零写入/零 HA，移除管理员后 1 次批量 1 删且 HA delete 为管理员链接 ID、DB 确认删除）；`TestSyncHubTenantUserEmailInventoryBatchFailureLeavesRowsUntouched`（批量失败返回错误、无 HA op、无链接落库）。
- `hubcenter/internal/store/sqlite/perf_baseline_test.go`：新增 3 个用户链接同步路径基准。

### 24.2 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -w` 本轮改动 Go 文件后 `gofmt -l` 无输出。
- `go vet ./hubcenter/internal/hubs/ ./hubcenter/internal/store/sqlite/ ./hubcenter/internal/httpapi/ ./hub/internal/center/`：通过。
- `go test -count=1 -timeout 5m -run 'TestHubUserLinkRepoListByEmails|TestHubUserLinkRepoApplyChanges' ./hubcenter/internal/store/sqlite/`：ok（0.833s）。
- `go test -count=1 -timeout 8m -run 'TestSyncHubTenantUserEmailInventory|TestSyncHubUserInventories' ./hubcenter/internal/hubs/`：ok（0.738s）。
- `go test -count=1 -timeout 12m ./hubcenter/internal/hubs/`：ok（11.072s，全包）。
- `go test -count=1 -timeout 10m -run 'TestHAOpsPull|TestHASnapshotPull|TestTrimOpsToByteBudget|TestHAOpsApply|TestHubInventory|TestHubHeartbeat|TestHAInventory|TestRegisterHub' ./hubcenter/internal/httpapi/`：ok（1.146s）。
- `go build ./hub/... ./hubcenter/...`：通过。
- 基准：`go test -count=3 -run '^$' -bench . -benchmem -benchtime=1s ./hubcenter/internal/store/sqlite/`：ok（57.080s），输出已写入 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`（确认制表符为真实字符、无字面量 `\t`）。
- 说明：未跑两服务 `internal/httpapi` 与 `internal/store/sqlite` 全量包（耗时较长，且 hubcenter httpapi 存在与本计划无关的静态拆分契约基线失败）；本轮未改动 HA 协议、计费事务语义与生产配置。

### 24.3 本轮改动文件

- hubcenter：`internal/hubs/{service.go,inventory_sync_test.go}`、`internal/store/sqlite/{repositories_stub.go,hub_user_link_batch_test.go,perf_baseline_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`、`docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产 `config.yaml` 与任何生产凭据；`go.mod`/`go.sum` 未改动。
## 25. 第十轮推进（2026-12-19，P3-1 官方计费对账水位短路；P2-7 残留复核）

本轮完成 P3-1 中官方计费后台对账的读放大治理：`runOfficialBillingReconciliationOnce` 每分钟遍历活跃租户调用 `ReconcileSentOfficialBillingReservations`，此前每个租户都会先 `loadCachedLLMServiceRegistry` 加载并解析注册表（document + grants + reservations，60s TTL 与 1 分钟循环叠加后基本每分钟全量加载一次），即使没有任何“已发送、待对账”的预留。本轮在加载前增加一次索引水位探针，无待对账预留时直接返回。同轮复核发现 P2-7 仍有 hub 侧心跳载荷未按摘要跳过的残留，已在状态表改为 🟡 并记录，未在本轮实现。

1. **官方计费对账水位探针（P3-1/CPU-1）**
   - `hub/internal/store/llm_service_registry.go`：新增可选接口 `BillingReservationWatermarkRepository.HasSentBillingReservations(ctx, tenantID, settingsKey) (bool, error)`；契约与 `LLMServiceRegistryWatermarkRepository` 相同：必须对 `SentBillingReservations(reg)` 可能非空的情况返回 true（可存在假阳性，不能有假阴性）。
   - `hub/internal/store/sqlite/llm_service_registry.go`：`llmServiceRegistryRepo.HasSentBillingReservations` 先执行 `ensureImported(ctx, tenantID, settingsKey)`（与既有水位探针一致，避免尚未导入的 legacy JSON 文档被漏判），再用 `SELECT EXISTS (... WHERE tenant_id = ? AND sent_at <> '' AND status = '')` 判定；谓词与部分索引 `idx_llm_service_billing_reservations_sent (tenant_id, sent_at, status) WHERE sent_at <> '' AND status = ''` 及 `SentBillingReservations` 的过滤条件（`!SentAt.IsZero()` 且状态为空）一致。畸形时间行最多造成假阳性，不会跳过真实待对账预留。
   - `hub/internal/llmservice/registry.go`：新增 `HasSentBillingReservations(ctx, system)`，当设置仓库仍为 JSON 文档模式或仓储未实现探针时返回 `supported=false, pending=true`，调用方回退完整加载。
   - `hub/internal/httpapi/llm_credit_billing.go`：`ReconcileSentOfficialBillingReservations` 在 `loadCachedLLMServiceRegistry` 前调用探针；仅当 `supported && err == nil && !pending` 时直接返回零结果。探针返回错误时不跳过（落入原有完整加载与对账路径），保持掉线响应的恢复语义不变。
2. **P2-7 残留复核（未实现，留待下一轮）**
   - hub 侧 `sendHeartbeatWithUsers` 每轮无条件调用 `registrationCapabilitiesWithUsers` 计算完整清单；`capabilitiesJSON` ≤32KiB 时发送完整清单（心跳体随用户数增长，稳态可超过 §3.4 验收的 4KiB），>32KiB 时每轮调用 `uploadInventoryShards` 重新压缩、分片上传完整库存，未按 `capabilities_digest` 判断清单是否变化。
   - 补齐需要跨版本兼容设计（例如由 hubcenter 在心跳响应/注册能力中声明支持摘要引用，hub 仅在对方支持且周期校验时发送不带清单的瘦心跳；旧 hubcenter 继续收到完整清单）。本轮不改动该协议，状态表 P2-7 调整为 🟡。

### 25.1 新增/更新测试

- `hub/internal/store/sqlite/llm_service_registry_watermark_test.go`：新增 `TestHasSentBillingReservationsWatermark` 覆盖空租户、仅未发送预留、已发送待对账预留、终态 `usage_unresolved` 证据行、终态与待对账混合五种情形；新增 `TestHasSentBillingReservationsWatermarkUsesPartialIndex` 用 `EXPLAIN QUERY PLAN` 断言使用 `idx_llm_service_billing_reservations_sent`。
- `hub/internal/httpapi/llm_billing_reconcile_probe_test.go`：`TestReconcileOfficialBillingReservationsSkipsLoadWithoutSentReservation`（探针 false 时零注册表加载、零结果）、`...LoadsWhenProbeReportsPending`（探针 true 时加载注册表）、`...FallsBackWhenProbeFails`（探针报错时仍回退加载，保证恢复不被跳过）。

### 25.2 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -w` 本轮改动 Go 文件后 `gofmt -l` 无输出。
- `go vet ./hub/internal/store/ ./hub/internal/store/sqlite/ ./hub/internal/llmservice/ ./hub/internal/httpapi/ ./hub/internal/app/`：通过。
- `go test -count=1 -timeout 5m -run 'TestHasSentBillingReservationsWatermark|TestHasQueuedMeteredGrantsWatermark' ./hub/internal/store/sqlite/`：ok（0.720s）。
- `go test -count=1 -timeout 8m -run 'TestReconcileOfficialBillingReservations' ./hub/internal/httpapi/`：ok（0.286s，含既有 JSON 文档模式对账用例与新增探针用例）。
- `go test -count=1 -timeout 10m ./hub/internal/llmservice/`：ok（1.396s，全包）。
- `go test -count=1 -timeout 10m ./hub/internal/app/`：ok（0.769s，全包）。
- `go build ./hub/...`：通过。
- 说明：未跑 `hub/internal/httpapi` 与 `hub/internal/store/sqlite` 全量包（耗时较长，且周期内已运行相关定向用例与受影响包全量）；本轮未改动计费事务语义、生产配置或数据库 schema（直接复用既有部分索引）。

### 25.3 本轮改动文件

- hub：`internal/store/llm_service_registry.go`、`internal/store/sqlite/{llm_service_registry.go,llm_service_registry_watermark_test.go}`、`internal/llmservice/registry.go`、`internal/httpapi/{llm_credit_billing.go,llm_billing_reconcile_probe_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产 `config.yaml` 与任何生产凭据；`go.mod`/`go.sum` 未改动。
## 26. 第十一轮推进（2026-12-19，P2-7 闭环：hub 侧稳态摘要瘦心跳与跨版本协商）

本轮闭环 P2-7 遗留的 hub 侧稳态心跳重传问题：此前 `sendHeartbeatWithUsers` 每轮都发送完整清单（≤32KiB）或重新分片上传（>32KiB）。本轮在心跳响应上增加显式能力协商，hub 仅在同一个已确认支持的 hubcenter 地址上、且当前 `capabilities_digest` 与上次成功投递一致时，发送不带重清单的顶层 `inventory_digest_only:true` 瘦心跳；hubcenter 仅在其存储行能确认该摘要与库存时复用存储清单，否则保持行不变并要求重传。P2-7 状态表改回 ✅。

1. **hub 端：心跳摘要协商与瘦心跳（`hub/internal/center/{inventory_shard.go,service.go}`）**
   - `shardedCapabilities` 统一构造瘦清单（去掉 `user_emails`/`tenant_user_emails`/`tenant_admin_emails`，保留 `inventory_sharded:true`），同时服务分片上传与 digest 稳态两种瘦心跳；digest 标记改由心跳顶层字段 `inventory_digest_only:true` 携带（由 `buildHeartbeatPayload(caps, digestOnly)` 写入），不进入 capabilities，旧 hubcenter 未知顶层字段直接忽略且不会把未知能力键写进存储行。`inventory_sharded:true` 仍保留，供混合版本负载均衡下上一版支持分片的 hubcenter 合并 stored inventory。
   - `registrationRecord` 新增 `inventory_digest_supported_base_url` / `inventory_digest_delivered_base_url` / `inventory_digest_delivered`；心跳 200 响应解析 `inventory_digest_supported` 与 `inventory_resend_required`：仅当响应明确声明支持且未要求重传时记录该 baseURL 已投递当前 digest；要求重传时保留支持地址但清空已投递 digest（下一次发完整清单/分片）；响应未声明支持则全部清空（旧 hubcenter 继续收到完整清单）；hubcenter 判定 `HUB_UNREGISTERED` 清空注册记录时一并清空这三个协商字段，避免残留旧摘要状态。
   - `sendHeartbeatWithUsers` 按每次尝试的 baseURL 选择载荷：同一 baseURL 支持且已投递 digest 等于当前 digest 时直接发 digest 瘦心跳（不再上传分片）；否则沿用原路径（≤32KiB 完整 legacy payload；>32KiB 先上传分片，成功才发 `inventory_sharded` 瘦心跳，失败回退完整 payload）。`orderedCenterBaseURLs` 切换到另一节点时因支持/投递地址不匹配自动回退完整清单。载荷（legacy 完整 / sharded 瘦 / digest 瘦）与 32KiB 大小判定全部按模式惰性构建并缓存：digest 稳态不再为发送端构建完整 capabilities 信封与用不到的分片条目。
2. **hubcenter 端：摘要校验、安全合并与重传指令（`hubcenter/internal/hubs/{inventory_shard.go,service.go}`、`internal/httpapi/router.go`）**
   - 新增响应常量 `HeartbeatResponseInventoryDigestSupportedKey = "inventory_digest_supported"`、`HeartbeatResponseInventoryResendRequiredKey = "inventory_resend_required"`；`HubHeartbeatRequest`/`HeartbeatHubUpdate` 新增顶层 `InventoryDigestOnly` 字段（不进入 capabilities；复核修正为不纳入 `heartbeatHasRegistrationUpdate`，仅带该标记而无 capabilities 的请求不改写注册字段）；`mergeShardedHeartbeatCapabilities` 剥离 `inventory_sharded`，并抽出 `hasStoredInventoryCapabilities`。
   - 新增 `digestOnlyInventoryMatches(existing, incoming)`：要求传入 `capabilities_digest` 非空、与存储行 `capabilities_digest` 完全一致，且存储行仍带 `user_emails`/`tenant_user_emails` 重清单（hubcenter 会在存储后叠加 corporate email domain 与管理员 revision 保留，不能重算 digest）。
   - `applyHeartbeatUpdateToHub`：`update.InventoryDigestOnly` 为真时不匹配时不改写 `hub.CapabilitiesJSON`（保留原库存），置 `plan.skipInventorySync=true` 与 `plan.inventoryResendRequired=true`；匹配时按分片瘦心跳同一逻辑合并 stored inventory；`inventory_sharded` 瘦心跳若 `hasInventory=false` 也置 `inventoryResendRequired=true`（并继续 skipInventorySync）。
   - `registerHeartbeatHub` 返回重传标记（锁外快速路径与锁内慢路径均传递 `plan.inventoryResendRequired`）；新增 `HeartbeatResult{InventoryResendRequired}` 与 `HeartbeatHubWithSecretResult`，原 `HeartbeatHubWithSecret` 保持签名不变。
   - `HubHeartbeatHandler` 200 响应始终带 `inventory_digest_supported:true`，仅在需要重传时附加 `inventory_resend_required:true`；其余授权/可见性响应字段不变。
   - `heartbeatHasRegistrationUpdate` 不为单独的 `inventory_digest_only` 标记触发注册字段更新：该标记必须与 `capabilities` 一起到达才生效，避免缺少 capabilities 的请求把 `base_url`/`host`/`port` 等字段改写为空。
3. **兼容矩阵**
   - 新 hub → 旧 hubcenter（不返回 `inventory_digest_supported`）：hub 不进入 digest-only，继续发送完整清单；>32KiB 时仍先试分片接口，旧节点无该接口则上传失败回退完整 payload。响应缺字段会清空记录的协商状态。
   - 旧 hub → 新 hubcenter：不带 `inventory_digest_only`，按原完整/分片路径处理，行为不变；仅多收到一个被旧 hub 忽略的响应字段。
   - 混合版本负载均衡：digest 瘦心跳携带 `inventory_sharded:true`，上一版支持分片的 hubcenter 也可安全合并 stored inventory：它忽略未知的顶层 `inventory_digest_only` 字段，capabilities 内只有它认识的 `inventory_sharded` 标记（合并时剥离、不落库），不会在存储行留下未知能力键；其响应不含支持字段，hub 下一次自动回落完整清单。若轮询到更老的不支持分片的节点仍可能把缺失清单视为空，属于灰度残留风险（§7：先升 hubcenter 再升 hub，避免新旧分片协议节点混跑）。
4. **测试与验证**
   - hub 新增 `hub/internal/center/inventory_digest_heartbeat_test.go`：`TestSendHeartbeatNegotiatesDigestOnlySlimHeartbeat`（首次完整 → 协商后第二次顶层 `inventory_digest_only:true` 瘦心跳、capabilities 内仅保留 `inventory_sharded` 且不含 `inventory_digest_only` 键、无分片/清单上传、体 ≤4KiB 且明显小于完整体）、`TestSendHeartbeatSkipsInventoryUploadForUnchangedLargeInventory`（1200 用户清单 >32KiB：首次分片上传 + `inventory_sharded` 瘦心跳，第二次直接顶层 digest 瘦心跳（capabilities 保留 `inventory_sharded` 标记、无 digest 能力键）、`/inventory` 上传次数不增且体 ≤4KiB）、`TestSendHeartbeatKeepsInventoryInlineWithoutDigestNegotiation`（旧响应无支持字段保持完整）、`TestSendHeartbeatResendsFullInventoryWhenHubCenterRequiresResend`（收到重传要求清空已投递 digest、下一次完整）、`TestSendHeartbeatSendsFullInventoryWhenDigestChanges`（清单变化重新完整发送并推进 digest）、`TestSendHeartbeatFallsBackToFullInventoryOnOtherBaseURL`（主节点 409 回退到另一节点先发完整、被确认后才发 digest 瘦心跳）、`TestSendHeartbeatClearsDigestNegotiationWhenHubIsUnregistered`（`HUB_UNREGISTERED` 清空注册记录时同步清空协商字段）。
   - hubcenter 新增 `hubcenter/internal/hubs/inventory_shard_test.go` 用例：`TestDigestOnlyHeartbeatRestoresStoredInventoryAndReportsSupport`（合并 stored 清单、不改写存储 JSON、不落库标记、无需重传）、`TestDigestOnlyHeartbeatRequestsResendWhenStoredInventoryMissingOrStale`（无库存与摘要不匹配均要求重传且不改写存储行，覆盖快速路径）、`TestShardedHeartbeatWithoutStoredInventoryRequestsResend`（旧分片瘦心跳缺 stored 库存同样要求重传）；`hubcenter/internal/httpapi/hub_heartbeat_digest_test.go`：`TestHubHeartbeatNegotiatesDigestOnlyAndRequestsResend`（真实路由：完整心跳响应 `inventory_digest_supported=true` → 顶层 digest-only 保持库存 → 过期摘要返回 `inventory_resend_required=true` 且不改写存储）、`TestHeartbeatDigestFlagAloneDoesNotRewriteRegistration`（只带顶层摘要标记、无 capabilities 的心跳不改写 `base_url`/`host`/`port`/capabilities）。
   - 验证：见 §26.1。
5. **复核修复与 hubcenter 心跳热路径优化（第三轮 review/fix/optimize）**
   - 复核修复（前两次）：digest 标记改为心跳顶层字段（旧 hubcenter 忽略未知顶层字段、不会污染存储 capabilities）；`heartbeatHasRegistrationUpdate` 移除 `InventoryDigestOnly` 条件；hub 收到 `HUB_UNREGISTERED` 时同步清空 `inventory_digest_supported_base_url`/`inventory_digest_delivered_base_url`/`inventory_digest_delivered`；对应回归用例见 §26 测试项。
   - 热路径一（`hubcenter/internal/hubs/service.go`）：`sameHubRegistration` 由“对两份 `HubInstance` 各做一次 `json.Marshal`（整份 `CapabilitiesJSON` 会被重新转义编码）再比较字符串”改为 `reflect.DeepEqual` 比较去掉心跳时间戳后的结构体副本；`LastSeenAt`/`UpdatedAt` 仍忽略，`CreatedAt` 与 `DigitalEmployeeAuthorizationExpiresAt` 改用 `time.Time.Equal`（`sameOptionalTime`）比较瞬时并清零，避免两次独立 SQLite 读取因同一时刻的 `*time.Location` 不同而误判为变更。稳态心跳的注册快照比较不再编码大清单，共享同一底层字符串的 `CapabilitiesJSON` 比较为 O(1)。
   - 热路径二（`hubcenter/internal/hubs/{inventory_shard.go,service.go}`）：`applyHeartbeatUpdateToHub` 写入 capabilities 前先做语义相等判定 `capabilitiesJSONEqual(existingCapabilities, capabilities)`：逐键递归比较字符串/布尔/`[]any`/`[]string`/`map[string]any`/整数与浮点（跨整型-浮点仅在 ±2^53 精确整数范围内比较，超界返回 false 回退编码）；分片/digest 合并直接引用 stored 切片时，同型切片首元素地址相同即判定相等（稳态不必遍历大清单）；未识别类型（如 `map[string]int`、结构体等）一律返回 false 走原 `json.Marshal` 路径，不会漏更新。语义相等时保留存储行原 `CapabilitiesJSON` 字符串（包括非规范空白）并跳过整份清单的重新编码；存储行原值为空时仍按旧行为编码为 `{}`。只有语义变化才改写 `CapabilitiesJSON` 并触发慢路径清单核对；稳态心跳整份清单不变时既不编码也不写库，仍走 `finishUnchangedHeartbeat`。
   - 新增测试（补在既有 `hubcenter/internal/hubs/inventory_shard_test.go`）：`TestCapabilitiesJSONEqual`（同型/跨型切片、整型与解码 float 相等、±2^53 外大整数不误判、缺键/多键、嵌套 map、非字符串列表、未识别 `map[string]int` 回退、共享切片）、`TestSameHubRegistrationIgnoresHeartbeatTimestamps`（忽略 `LastSeenAt`/`UpdatedAt`、同瞬时跨时区相等、`BaseURL`/`CapabilitiesJSON`/授权过期变化可检出、nil 处理）、`TestHeartbeatSemanticallyEqualCapabilitiesPreservesStoredJSON`（非规范空白 JSON 在语义相等心跳后逐字节保留、两次真实 `GetByID` 读取 `sameHubRegistration` 相等、清单变化仍改写落库）。
   - 残留（已在第 7 项补齐）：hubcenter 稳态 digest 心跳曾需整份解码存储行 `CapabilitiesJSON` 以校验摘要并合并重清单；后续复核改为无状态选择性解析，不引入跨请求解码缓存。
6. **第四轮复核：心跳响应行复用与 HA 指纹零编码哈希**
   - 响应行复用：`HeartbeatResult` 新增只读字段 `Hub *store.HubInstance`（`HeartbeatHubWithSecretResult` 返回本次心跳读取/更新后的行）；`HubHeartbeatHandler` 的数字员工授权、可见性锁、`allow_external_providers` 三个响应块改为直接基于该行构建，不再各调用一次 `GetByID`（这些调用会再次读取整行、含大 `CapabilitiesJSON`）。服务层新增 `HubDigitalEmployeeAuthorizationsForHub` 与 `HubVisibilityAuthorityForHub`，原 `HubDigitalEmployeeAuthorizations`/`HubVisibilityAuthority` 保留并复用同一实现；`hubcenter/internal/httpapi/hub_heartbeat_digest_test.go` 新增 `TestHubHeartbeatReusesHubRowForResponseFields`（计数包装 `store.HubRepository` 断言稳态心跳 `GetByID` 恰为 2 次：心跳服务自身解锁探测 + 重读/慢路径当前行，并验证响应仍返回锁定可见性）。
   - HA 指纹：`hubInstanceSyncFingerprint` 不再每次心跳 `json.Marshal(&copyHub)`（会把整份 `CapabilitiesJSON` 转义并分配大缓冲），改为双 `maphash`（两个进程级随机种子合成 128 位指纹）按结构体字段顺序流式写入：字符串经 `WriteString` 带长度前缀零分配、时间按 `Unix/Nanosecond`（同瞬时跨时区一致）、未识别字段类型回退 JSON 以保证未来新增字段不会被指纹漏掉；忽略 `LastSeenAt`/`CreatedAt`/`UpdatedAt` 的语义不变。新增 `hubcenter/internal/hubs/hub_fingerprint_test.go`：`TestHubInstanceSyncFingerprintIgnoresHeartbeatTimestamps`（确定性、忽略心跳时间戳与跨时区同瞬时、`CapabilitiesJSON`/`BaseURL`/`authorization expires` 变化可检出、nil 返回空）与 `TestHubInstanceSyncFingerprintCoversReplicatedFields`（反射遍历所有非忽略字段逐一变更，确保每个 HA 复制字段都改变指纹）。指纹仅存于进程内 `sync.Map` 缓存、不持久化，随机种子不影响跨进程/跨节点判断；未改变心跳响应字段、摘要协商协议、HA 复制内容或数据库 schema。

7. **第五轮补齐残留：digest-only 稳态无重清单解码快速路径（`hubcenter/internal/hubs/{inventory_shard.go,service.go}`）**
   - `parseStoredCapabilitiesSlim`：用 `json.Decoder` 顶层 token 流遍历存储 capabilities；非重键按正常 `any` 解码（与 `json.Unmarshal` 同类型：float64/[]any/map[string]any），`user_emails`/`tenant_user_emails`/`tenant_admin_emails` 只校验并跳过（复用单个 `json.RawMessage` 缓冲，不展开每邮箱字符串/map），仅记录存在性；空串、`null`、非对象、语法错误、尾部多余数据均返回 `ok=false`，调用方回退原完整解码路径，行为保持完全一致。
   - `tryApplyDigestOnlyCapabilities`：入参含任何重键即回退完整路径；否则按与 `digestOnlyInventoryMatches` 相同规则校验 digest 与库存存在性（不匹配直接 `skipInventorySync` + `inventoryResendRequired`，行保持不变）；匹配后在不含重键的视图上重放 `mergeShardedHeartbeatCapabilities` 的计数/revision 回填、`capabilitiesWithCorporateEmailDomains` 叠加与管理员 revision 保留规则（重清单按构造与存储行相同，无需解码），再用 `capabilitiesJSONEqual` 比较非重键；语义一致返回 `digestOnlyUnchanged`（保留存储原 JSON 字符串，`plan.capabilities` 保持 nil，未变化行不会进入清单核对）；非重键或派生字段不一致返回 `digestOnlyFallback`，由完整解码/合并/编码路径写回并同步清单。
   - `applyHeartbeatUpdateToHub`：`update.InventoryDigestOnly` 为真时先走上述快速路径，仅 `digestOnlyFallback` 才执行 `hubCapabilities(hub)` 整份解码；原 `digestOnlyInventoryMatches`/`mergeShardedHeartbeatCapabilities` 仍保留用于分片瘦心跳与回退路径，分片上传兼容协议不变。
   - 新增测试：`TestParseStoredCapabilitiesSlimSkipsHeavyLists`（重清单不进入 `values`、重键存在性记录、非重键类型与 `json.Unmarshal` 一致、空对象有效、空串/`null`/坏 JSON/数组/尾部垃圾均回退）、`TestTryApplyDigestOnlyCapabilitiesHandlesSteadyStateResendAndFallback`（稳态 unchanged 且 `plan.capabilities`/标志位正确、已存 corporate domain 语义一致、新 domain 或入参重键回退、旧管理员 revision 保留且 `applyTenantAdminInventory=false`、过期 digest/缺库存 resend、坏 JSON 回退）、`TestDigestOnlyHeartbeatAppliesCorporateDomainChangePreservingInventory`（域名变更回退完整路径写回并保留 `user_emails`/`tenant_admin_emails`，随后稳态心跳不再改写 JSON）、`TestApplyHeartbeatUpdateToHubUsesSlimDigestPathWithoutDecodingHeavyLists`（白盒断言 `applyHeartbeatUpdateToHub` 在 digest-only 稳态下 `plan.capabilities` 为 nil、存储 JSON 不变且 `applyTenantAdminInventory=true`）；`digestOnlyTestCapabilities` 改为 JSON 解码类型（float64/map[string]any），使既有 digest 服务测试与 HTTP 测试实际覆盖快速路径。
8. **第六轮复核修复：路由同步不再整份解码存储清单（`hubcenter/internal/hubs/{inventory_shard.go,service.go,inventory_shard_test.go}`）**
   - 问题：第五轮让 digest-only 稳态心跳在注册快照阶段跳过重清单解码，但同一心跳末尾 `finishUnchangedHeartbeat → syncDomainRoutes` 仍调用 `hubCapabilities(hub)` 对存储 capabilities 做完整 `json.Unmarshal`（含 `user_emails`/`tenant_user_emails`/`tenant_admin_emails` 重清单），且 `syncDomainRoutes` 在稳态心跳每次都会执行，等于把上一轮省下的重清单展开又做了回来。
   - 修复：新增 `hubCapabilitiesSlim(hub)`，复用 `parseStoredCapabilitiesSlim` 只解码非重键，空串/`null`/坏 JSON 返回 `ok=false` 由调用方回退 `hubCapabilities` 保持原行为；`syncDomainRoutes` 拆为薄包装与 `syncDomainRoutesWithCapabilities(ctx, hub, domains, now, caps)`，`caps==nil` 时优先瘦解析（回退完整解析），否则直接使用调用方已解码视图。`heartbeatUpdatePlan` 新增 `capabilitiesForDomains`：digest-only 快速路径（unchanged/resend，存储行不改写）复用 `stored.values`，完整合并路径复用本轮新 `capabilities`；`finishUnchangedHeartbeat` 与 `registerHeartbeatHub` 慢路径传入该视图，`tryApplyDigestOnlyCapabilities` 回退完整路径时不写入该字段（避免使用改写前的旧视图）。
   - 语义保持：`parseStoredCapabilitiesSlim` 遇到空/坏 JSON 回退完整解码，与旧 `hubCapabilities` 行为一致；`capabilitiesForDomains` 仅在存储 JSON 未改写（digest 快速路径）或已生成新 `capabilities`（完整路径）时设置，其他路径传 nil 由路由同步自行瘦解析；路由 diff、管理员路由保留、单事务批写与 HA 语义未改，心跳协议与响应字段未变。
   - 新增测试（`hubcenter/internal/hubs/inventory_shard_test.go`）：`TestHubCapabilitiesSlimRoutesViewWithoutHeavyLists`（瘦视图保留 `tenant_domains`/`tenant_domain_source`、不含三个重键，坏 JSON 与空文档返回 false）、`TestSyncDomainRoutesUsesSlimStoredCapabilitiesAndReusesPlanView`（无预计算视图时通过瘦解析创建租户域路由、不把重清单当路由；传入预计算视图时以该视图为准，证明未再解析存储行）、`TestDigestOnlyHeartbeatSyncsTenantDomainRoutesFromSlimView`（`ApplyHubInventory` 后 digest-only 稳态心跳不改写存储 JSON，路由同步按瘦视图创建租户域路由）；并扩展现有 `TestApplyHeartbeatUpdateToHubUsesSlimDigestPathWithoutDecodingHeavyLists`，断言 `plan.capabilitiesForDomains` 非空且不含重键。
9. **第七轮复核优化：零拷贝跳过重清单与只读路径瘦解析（`hubcenter/internal/hubs/{inventory_shard.go,service.go,branding.go,capabilities_slim_test.go}`）**
   - 零拷贝跳过：`parseStoredCapabilitiesSlim` 原先把每个重清单值 `Decode` 进复用的 `json.RawMessage`，虽然不解析每封邮箱字符串，但仍把最大重清单的整段 JSON 复制进额外缓冲；现改用 `skippedCapabilityValue`（`UnmarshalJSON([]byte) error` 直接丢弃，encoding/json 在调用前完整扫描并校验语法），去掉该复制，畸形重清单值仍返回 `ok=false` 回退完整路径。
   - 只读路径瘦解析：新增 `hubCapabilitiesSlimOrFull`（优先选择性解析，空/坏 JSON 回退 `hubCapabilities`）。切换为只解析非重键的调用点：`hubBrandingFromCapabilities`（`PublicBranding` 公共页面请求原先逐 Hub 完整解码大清单仅取 `tenant_logos`/`tenant_names`）、`dashboardRouteDomains`、`ResolveHubTenantDisplayNames`、`hubCorporateDomains`、`hubUserCount`/`hubMachineCount`（这两个保持“坏 JSON 返回 fallback/0”的原语义：仅瘦解析成功时走瘦视图，否则走原完整解码逻辑）；`syncDomainRoutesWithCapabilities` 的 nil 视图也改用该 helper。需要重清单的路径（`ApplyHubInventory`、完整心跳合并、`ListUserDashboard`、`ListEnterpriseMailDomains` 的租户发现等）保持完整解码不变。
   - 新增测试（`hubcenter/internal/hubs/capabilities_slim_test.go`）：`TestParseStoredCapabilitiesSlimStillRejectsMalformedHeavyValues`（重清单内部畸形 JSON 仍被拒绝、合法重清单只记录存在性不进入 values、数值仍为 float64）、`TestReadOnlyCapabilityReadersSkipHeavyLists`（含重清单的存储行下品牌、企业域名、用户/机器计数、租户域名均正确；畸形 JSON 下品牌为空、计数回退、企业域名为空，保持原行为）。

### 26.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -w` 本轮改动 Go 文件后 `gofmt -l` 无输出。
- `go vet ./hub/internal/center/ ./hubcenter/internal/hubs/ ./hubcenter/internal/httpapi/`：通过。
- `go test -count=1 -timeout 5m -run 'TestParseStoredCapabilitiesSlim|TestTryApplyDigestOnlyCapabilities|TestDigestOnlyHeartbeat|TestHubInstanceSyncFingerprint|TestCapabilitiesJSONEqual|TestSameHubRegistrationIgnoresHeartbeatTimestamps|TestHeartbeatSemanticallyEqualCapabilitiesPreservesStoredJSON' ./hubcenter/internal/hubs/`：ok（0.764s，选择性解析/摘要/热路径定向用例全通过）；新增白盒用例 `TestApplyHeartbeatUpdateToHubUsesSlimDigestPathWithoutDecodingHeavyLists` 单独运行：ok（0.696s，改用独立临时 GOCACHE 以避开共享构建缓存瞬时缺失文件错误）。
- `go test -count=1 -timeout 5m -run 'TestHubHeartbeatReusesHubRowForResponseFields|TestHubHeartbeatNegotiatesDigestOnlyAndRequestsResend|TestHeartbeatDigestFlagAloneDoesNotRewriteRegistration|TestHeartbeatResponseReportsVisibilityLock' ./hubcenter/internal/httpapi/`：ok（0.643s）。
- `go test -count=1 -timeout 10m ./hub/internal/center/`：ok（1.882s，全包，含新增 7 个心跳摘要用例）。
- `go test -count=1 -timeout 12m ./hubcenter/internal/hubs/`：ok（16.540s，全包，含新增 11 个摘要/分片/热路径/指纹/选择性解析用例；耗时随机器负载波动）。
- `go test -count=1 -timeout 10m -run 'Heartbeat|RegisterHub|HubInventory' ./hubcenter/internal/httpapi/`：ok（2.340s，含新增 `TestHubHeartbeatNegotiatesDigestOnlyAndRequestsResend`（HTTP 顶层 `inventory_digest_only` 标记）、`TestHeartbeatDigestFlagAloneDoesNotRewriteRegistration`、`TestHubHeartbeatReusesHubRowForResponseFields` 与既有 `TestHeartbeatResponseReportsVisibilityLock`、`TestHubInventoryHandler*`）。
- `go build ./hub/... ./hubcenter/...`：通过；`git diff --check`：通过（仅输出工作区无关文件 `scripts/check-main-ui-guards.mjs` 的 LF/CRLF 提示，退出码 0）。
- 第六轮复核（路由同步瘦视图）：`gofmt -l` 改动文件无输出；`go vet ./hubcenter/internal/hubs/` 通过；定向用例 `go test -count=1 -timeout 5m -run 'TestHubCapabilitiesSlimRoutesViewWithoutHeavyLists|TestSyncDomainRoutesUsesSlimStoredCapabilitiesAndReusesPlanView|TestDigestOnlyHeartbeatSyncsTenantDomainRoutesFromSlimView|TestApplyHeartbeatUpdateToHubUsesSlimDigestPathWithoutDecodingHeavyLists|TestDigestOnlyHeartbeat|TestTryApplyDigestOnlyCapabilities' ./hubcenter/internal/hubs/`：ok（0.800s）；全量回归 `go test -count=1 -timeout 12m ./hubcenter/internal/hubs/`：ok（12.903s）；`go test -count=1 -timeout 10m ./hub/internal/center/`：ok（2.200s）；`go test -count=1 -timeout 10m -run 'Heartbeat|RegisterHub|HubInventory' ./hubcenter/internal/httpapi/`：ok（2.306s）；`go build ./hub/... ./hubcenter/...`：通过；`git diff --check` 通过（仅无关文件 LF/CRLF 提示）。
- 第七轮复核（零拷贝跳过与只读路径瘦解析）：`gofmt -l` 无输出；`go vet ./hubcenter/internal/hubs/` 通过；定向用例 `go test -count=1 -timeout 5m -run 'TestParseStoredCapabilitiesSlim|TestReadOnlyCapabilityReadersSkipHeavyLists|TestHubCapabilitiesSlimRoutesViewWithoutHeavyLists|TestSyncDomainRoutesUsesSlimStoredCapabilitiesAndReusesPlanView|TestDigestOnlyHeartbeatSyncsTenantDomainRoutesFromSlimView' ./hubcenter/internal/hubs/`：ok（0.444s）；全量回归 `go test -count=1 -timeout 12m ./hubcenter/internal/hubs/`：ok（9.061s）；`go test -count=1 -timeout 10m ./hub/internal/center/`：ok（1.819s）；`go test -count=1 -timeout 10m -run 'Heartbeat|RegisterHub|HubInventory|Branding' ./hubcenter/internal/httpapi/`：ok（3.371s）；`go build ./hub/... ./hubcenter/...`：通过；`git diff --check` 通过（仅无关文件 LF/CRLF 提示）。
- 说明：未跑 `hubcenter/internal/httpapi` 全量包（存在与计划无关的静态拆分契约基线失败，耗时亦长）；本轮未修改数据库 schema、生产配置或凭据。

### 26.2 本轮改动文件

- hub：`internal/center/{inventory_shard.go,service.go,inventory_digest_heartbeat_test.go}`。
- hubcenter：`internal/hubs/{inventory_shard.go,service.go,branding.go,capabilities_slim_test.go,inventory_shard_test.go,hub_fingerprint_test.go}`、`internal/httpapi/{router.go,hub_heartbeat_digest_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产 `config.yaml` 与任何生产凭据；`go.mod`/`go.sum` 未改动。

## 27. 第十二轮推进（2026-12-19，P3-1 读路径缓存闭环与 Phase 0/4 工具脚本）

本轮完成计划中本机可落地的剩余项：P3-1 请求只读路径迁移到共享注册表缓存快照、Phase 0 的本地基准/回放/门禁工具与脚本、Phase 4 的本地 CI 门禁入口；并按维护者此前要求明确 P3-2 的 `serviceRegistryMu` 保留全局锁、不做分片。

1. **P3-1 注册表读路径缓存（`hub/internal/llmservice`、`hub/internal/httpapi`、`hub/internal/im`、`hub/internal/invitation`）**
   - 新增 `llmservice/registry_cache.go`：`SetServiceRegistryReadOnlyLoader` 以 `atomic.Value` 注册跨包只读加载器，`LoadCachedServiceRegistryReadOnly` 在已注册时复用 HTTP 运行时缓存快照、未注册时回退 `LoadServiceRegistry`，避免在 `llmservice` 引入 `httpapi` 依赖环。
   - `httpapi/llm_runtime_cache.go` 的 `init()` 注册加载器（基于 `store.SystemSettingsRepository` 调用 `loadCachedLLMServiceRegistryReadOnly`），与 IM、邀请码等跨包路径共享同一快照与 `SaveRegistry` 失效。
   - `llmservice/system_free.go` 新增无副作用 `SystemFreeServiceGroupReady`（镜像 `EnsureSystemFreeServiceGroup` 的全部条件），`EnsureSystemFreeServiceGroup` 就绪时直接返回，供只读路径判断缓存快照是否可直接使用；未就绪时由系统免费读取路径加载新鲜可写副本执行 Ensure 并保存失效。
   - `httpapi/llm_service_provider_linkage.go` 拆出 `collectLLMServiceProviderReferenceIssuesNormalized`，只读快照路径不再调用 `Normalize()` 修改共享对象；旧包装函数保持原语义。
   - 请求读路径迁移：`card_store_handlers.go`（销售卡统计）、`config_agent_handlers.go`（服务组列表、推荐服务组校验、system-free 读取与在线测试）、`llm_endpoint_api_keys.go`（列表与创建校验）、`llm_provider_handlers.go`（providers GET、销售卡列表/导出、redeem 后能力带发布）、`online_help_global_admin.go`（全局服务组判定与分组列表）、`platform_handlers.go`（租户模型组列表与员工服务组校验）、`user_referral_handlers.go`、`system_free_handlers.go`（新增只读辅助 `loadSystemFreeRegistryRead`）、`workflow_draft_llm_handler.go`、`im/system_free_llm.go`（`ResolveHubLLMConfig`/`systemFreeUsesMaClaw`）、`invitation/service.go`。
   - 保持新鲜加载的路径：会就地修改注册表的调用方改用克隆缓存 `loadCachedLLMServiceRegistry`（`checkin_handlers.go`、config agent 的 Ensure 路径）；写/资金/维护路径（token bank、计费回写、发卡兑换写、注册表更新、system-free 更新、platform/reset voucher 写等）保持原新鲜加载；`online_help.go:validateOnlineHelpServiceGroup` 因既有契约要求任意路径写库后立即可见（测试直接 `scoped.Set` 绕过缓存失效）而恢复新鲜读取并加注释。
   - 新增测试：`hub/internal/llmservice/system_free_ready_test.go`（Ready/Ensure 条件一致、Ready 时 Ensure 不改 JSON）、`registry_cache_test.go`（注册加载器使用与回退）、`hub/internal/httpapi/llm_registry_readonly_cache_test.go`（跨包钩子共享缓存、平台服务组校验命中只读快照、系统免费读取复用就绪快照、normalized collector 不修改输入）。
2. **Phase 0/4 本地工具与脚本（`tools/hubperf`、`corelib/sqlitex`、`scripts/perf`、`docs/benchmarks`）**
   - `tools/hubperf/main.go`：CLI 入口，子命令 `benchgate`、`loadgen`、`wsload`。
   - `tools/hubperf/benchgate.go`：解析 `go test -bench` 输出（`pkg:` 分区、`-16` 等 GOMAXPROCS 后缀归一化、带 `MB/s` 的 `SetBytes` 输出行），取中位数比较 `ns/op`、`B/op`、`allocs/op`；支持阈值 JSON（默认 + 单基准覆盖 + `ignore` + `min_abs_*`）、缺失基准默认判回退（`-allow-missing` 可关闭）、新增基准仅记录、文本/JSON 报告与 `-report` 落盘；失败返回错误使退出码为 1。
   - `tools/hubperf/loadstats.go` 与 `loadgen.go`：蓄水池采样延迟分位数（p50/p95/p99/max/mean）、错误率/状态码/RPS 汇总与阈值校验；HTTP 回放场景 JSON 支持 `base_url`、加权请求、`${VAR}` 环境变量展开（缺变量报变量名）、`body_file`（相对路径按场景文件所在目录解析）、并发/时长/预热/请求数上限/单请求超时、失败计入网络错误与 `>=400`。
   - `tools/hubperf/wsload.go`：基于 `github.com/gorilla/websocket` 的 WS 连接压测，支持消息载荷、间隔、等待响应、断线重连与阈值校验；读写截止时间受上下文 deadline 约束，收尾时上下文到期的等待不误计为错误。
   - `corelib/sqlitex/perf_benchmark_test.go`：新增 `BenchmarkExecImmediateSingleInsert` 与 `BenchmarkWriteBatcherExecBatch32`（单写者、WAL、`ExecBatch` 32 条更新），补齐全共用层基准。
   - `scripts/perf/`：`run-hub-benchmarks.ps1`（重采 hub/hubcenter，`-IncludeSqlitex` 可选 sqlitex，UTF-8 无 BOM 输出注释/结果）、`check-hub-benchmark-gate.ps1`（调用 `go run ./tools/hubperf benchgate` 并透传退出码）、`run-hub-loadgen.ps1`、`run-hub-wsload.ps1`。
   - `docs/benchmarks/hub-benchmark-thresholds.example.json`（默认 15%/15%/10% 与最小绝对回退、单基准覆盖示例）、`hub-hubcenter-replay-scenario.example.json`（管理列表、LLM 管理服务、HA ops 拉取、LLM 代理回放；全部使用 `${ENV}` 占位符，不含真实凭据）。

### 27.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l` 本轮改动 Go 文件无输出；`go vet ./tools/hubperf/ ./corelib/sqlitex/ ./hub/internal/llmservice/ ./hub/internal/httpapi/ ./hub/internal/im/ ./hub/internal/invitation/` 通过。
- `go build ./hub/... ./hubcenter/...`：通过；`git diff --check`：退出码 0（仅输出工作区无关文件的 CRLF 提示）。
- `go test -count=1 -timeout 3m ./tools/hubperf/`：ok（2.506s；解析/门禁通过/回退/缺失/阈值覆盖、MB/s 输出解析、环境变量展开与缺失、body_file 相对场景目录解析、loadgen 20 请求无错误、wsload echo 服务器无错误、阈值汇总）。
- `go test -count=1 -timeout 5m ./corelib/sqlitex/`：ok（3.811s 全包）。
- `go test -count=1 -run '^$' -bench 'BenchmarkExecImmediateSingleInsert|BenchmarkWriteBatcherExecBatch32' -benchmem -benchtime=200ms ./corelib/sqlitex/`：ok（3.088s；本机冒烟约 `94513 ns/op` / `506800 ns/op`，仅作工具冒烟，不作为冻结阈值）。
- 脚本与示例校验：四个 `.ps1` 通过 PowerShell Parser 语法检查；两个示例 JSON 通过 `ConvertFrom-Json`；`scripts/perf/check-hub-benchmark-gate.ps1` 以 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt` 自比较通过（30 项比较全部 ok，退出码 0）；`scripts/perf/run-hub-benchmarks.ps1 -Filter '^BenchmarkHubRepoGetByID$' -Count 1 -BenchTime 1x -OutFile <temp>` 冒烟写出成功（退出码 0）；`scripts/perf/run-hub-loadgen.ps1` 以示例场景对本地临时 HTTP 服务跑 5 请求成功（total=5 errors=0 passed=true，退出码 0，报告落盘）；`scripts/perf/run-hub-wsload.ps1` 指向不可达地址冒烟确认参数透传与失败退出码（报告 total=1 errors=1 passed=false，退出码 1，符合阈值失败预期）。
- P3-1 回归：`go test -count=1 -timeout 8m ./hub/internal/llmservice/` ok（2.946s，全包）；`go test -count=1 -timeout 10m -run <llm_runtime_cache_test.go 与 admin_users_registry_load_test.go 全部 Test 函数正则> ./hub/internal/httpapi/` ok（3.216s）；`go test -count=1 ./hub/internal/im/ ./hub/internal/invitation/` 先前 ok（26.049s / 0.263s）；受影响测试文件（checkin_handlers/card_store/config_agent/llm_endpoint_api_keys/online_help/platform/user_referral/供应商与卡密/workflow+system_free+新缓存用例）先前均已通过。
- 说明：生产 pprof/RSS/GOMAXPROCS/WAL/维护日志、2h soak 实际执行、生产 benchstat 阈值冻结、P2-6 生产数值调参与生产滚动灰度仍受环境限制未执行；`hubcenter/internal/httpapi` 全量包未跑（存在与计划无关的静态拆分契约基线失败且耗时较长）；未改生产配置/凭据，未改 `go.mod`/`go.sum`，未 commit/push。

### 27.2 本轮改动文件

- hub：`internal/llmservice/{registry_cache.go,registry_cache_test.go,system_free.go,system_free_ready_test.go}`；`internal/httpapi/{llm_runtime_cache.go,llm_service_provider_linkage.go,card_store_handlers.go,checkin_handlers.go,config_agent_handlers.go,llm_endpoint_api_keys.go,llm_provider_handlers.go,online_help.go,online_help_global_admin.go,platform_handlers.go,user_referral_handlers.go,system_free_handlers.go,workflow_draft_llm_handler.go,llm_registry_readonly_cache_test.go}`；`internal/im/system_free_llm.go`；`internal/invitation/service.go`。
- corelib：`sqlitex/perf_benchmark_test.go`。
- tools：`hubperf/{main.go,benchgate.go,loadstats.go,loadgen.go,wsload.go,main_test.go}`。
- scripts：`perf/{run-hub-benchmarks.ps1,check-hub-benchmark-gate.ps1,run-hub-loadgen.ps1,run-hub-wsload.ps1}`。
- docs：`docs/benchmarks/{hub-benchmark-thresholds.example.json,hub-hubcenter-replay-scenario.example.json}`、`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产 `config.yaml` 与任何生产凭据；`go.mod`/`go.sum` 未改动；未 commit/push。

## 28. 第十三轮推进（2026-12-19，Phase 0/4 生产采集与 soak 编排补齐）

本轮继续清理文档未完成项中本机可实现的部分：补齐生产基线一键采集工具（P0-1）、2 小时 soak 采样编排脚本（Phase 4）以及生产采集/调参/灰度操作手册；实际生产 pprof/RSS/WAL 采集、2h soak 执行、生产 benchstat 阈值冻结、P2-6 数值与生产滚动灰度仍受环境限制（需要生产或独立压测环境）。

1. **P0-1 生产基线采集（`tools/hubperf/{baseline.go,baseline_test.go,main.go}`、`scripts/perf/collect-hub-baseline.ps1`）**
   - 新增 `hubperf baseline` 子命令：默认从 `http://127.0.0.1:6060` 与 `6061` 下载 CPU profile（`profile?seconds=N`）、heap、allocs、goroutine（`debug=2`），保存为 `hub-*`/`hubcenter-*` 文件并记录字节数与错误；支持 `-skip-profiles`/`-skip-hub`/`-skip-hubcenter`。
   - 同时采集 SQLite 主库/`-wal`/`-shm` 大小（`-hub-db`/`-hubcenter-db`）、进程 RSS/Peak RSS/私有内存/线程数（Linux 读取 `/proc/<pid>/status` 并尽量从 `/proc/<pid>/environ` 读取 `GOMAXPROCS`；Windows 通过 PowerShell `Get-Process` 获取 WorkingSet/Private/Threads，不读取目标进程的 `GOMAXPROCS` 环境值，报告记录宿主 NumCPU 与说明）、以及从 hubcenter 日志按行提取 `[hubcenter][db] maintenance file_bytes=...` 序列（正则解析全部字段，保留首末样本与最近 1000 条，原始匹配行写入 `hubcenter-maintenance.log`）。
   - 输出 `baseline-report.json` 与可读 `baseline-summary.md`（profiles/进程/SQLite/维护日志/错误/说明）；`-strict` 在任一请求失败时返回非零退出码。`scripts/perf/collect-hub-baseline.ps1` 为 Windows 侧参数包装。
   - 测试 `baseline_test.go`：维护日志解析（含畸形行/尾随 conversion 文本）、`/proc` status 解析、SQLite 文件尺寸、mock pprof 服务器集成（8 个文件与 JSON/Markdown 报告、维护首末样本、raw 文件）、`-strict` 失败路径与当前进程 RSS 采集。
2. **Phase 4 soak 编排（`scripts/perf/run-hub-soak.ps1`）**
   - 默认 `Duration=2h`、`Warmup=30s`、`SampleIntervalSec=60`；构建 `tools/hubperf` 后按需以并行后台任务启动 `loadgen`（场景回放）与 `wsload`（WS 压测），按采样周期把进程 RSS/私有内存/线程数与 SQLite db/WAL 字节写入 `soak-samples.jsonl`，采集子进程退出码与日志，并把 loadgen/wsload 报告的 total/errors/passed/p99/rps 汇入 `soak-summary.json`/`soak-summary.md`，任一子进程失败时脚本退出码非零。
   - 本地 4 秒冒烟（临时 HTTP 服务 + `-SkipWsload`）：退出码 0、`sample_count=6`、`loadgen_exit=0`、`loadgen_total=1524`、`passed=True`，汇总文件正常生成。
   - 说明：该脚本采样进程 RSS/私有内存/线程数、SQLite db/WAL 字节与 loadgen/wsload 报告，不直接采集写队列深度与 HA 复制滞后；这两项需在 soak 期间通过诊断接口/日志按第 3 项验收。
3. **剩余生产项操作手册（本机不可执行，供运维按序执行）**
   - 生产基线：在目标主机（pprof 仅 loopback）执行 `go run ./tools/hubperf baseline -out baseline-capture/<date> -profile-seconds 30 -hub-db <hub.db> -hubcenter-db <hubcenter.db> -hubcenter-log <hubcenter.log> -hub-pid <hub-pid> -hubcenter-pid <hc-pid> -strict`（Windows 可改用 `scripts/perf/collect-hub-baseline.ps1 -OutDir <dir> -HubDbPath <hub.db> -HubCenterDbPath <hubcenter.db> -HubCenterLogPath <hubcenter.log> -HubPid <hub-pid> -HubCenterPid <hc-pid> -Strict`，该脚本参数为 PowerShell 命名风格），随后用 `go tool pprof -top` 查看 CPU/heap，并将 `baseline-summary.md` 与 §4.1 指标对照；在业务高峰与低谷各采样一次可得到基线与差值。
   - 基准冻结：在安静/独立环境运行 `scripts/perf/run-hub-benchmarks.ps1 -Count 3` 生成基线，再对新版本输出运行 `scripts/perf/check-hub-benchmark-gate.ps1 -Baseline ... -Current ... -Thresholds ...`；需要 benchstat 口径时可直接用 `go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261209194708-331cfee220ce -format csv <baseline> <current>`（或已安装 `benchstat`；工作流与 `check-hub-benchmark-gate.ps1` 已固定该版本，避免上游更新改变 CSV 格式），也可给门禁加 `-UseBenchstat` 让 `check-hub-benchmark-gate.ps1` 生成 CSV 并传给 `benchgate -benchstat-csv` 做统计显著性比较（样本≥4 采用 benchstat 结论，样本不足回退中位数；建议基准采集用 `-Count 6` 以上以满足 benchstat 的置信区间口径）；冻结阈值仍以安静环境的 benchstat 结果为准。
   - 负载与 2h soak：`powershell -File scripts/perf/run-hub-soak.ps1 -Scenario docs/benchmarks/hub-hubcenter-replay-scenario.example.json -BaseUrl <url> -WsUrl <ws-url> -WsMessageFile docs/benchmarks/ws-heartbeat-messages.example.json -Duration 2h -Warmup 30s -SampleIntervalSec 60 -HubProcessId <pid> -HubCenterProcessId <pid> -HubDbPath <hub.db> -HubCenterDbPath <hubcenter.db> -OutDir soak-results`；验收：`loadgen/wsload passed=true`、错误率不升、p99 不劣化、`soak-summary.md` 中 RSS/WAL 无持续单调增长、HA 复制滞后回到稳态；可在 soak 前后各执行一次 `tools/hubperf baseline` 做 pprof/heap 对照。
   - 生产灰度：按 §6 Phase 4 顺序 hub 先灰一台、hubcenter 按 hc-3 → hc-2 → hc-1；每步观察 pprof CPU、WAL/file/freelist/pending_ops、busy 重试与写队列、接口 p95/p99、HA 复制滞后；回滚触发器：`SQLITE_BUSY`/重试持续上升、p99 回退超阈值、WAL/文件持续增长不回落、HA lag 不收敛或错误率上升。
   - P2-6 调参口径（待基线数据填表）：单连接页缓存预算 = `cache_size_kb × (max_read_open_conns + report_read_open_conns + 1 writer)`；当前示例 hub `32768 × (8 + 4 + 1) ≈ 416 MiB`，hubcenter `8192 × (4 + 2 + 1) = 56 MiB`（`mmap_size` 另计地址空间/页驻留）。仅在 RSS 余量充足且报表/列表 p99 高、读连接等待明显时把 hubcenter `max_read_open_conns` 4→8；WAL/freelist 或检查点耗时升高时优先调 `checkpoint_interval_sec`/`checkpoint_truncate_every` 与 `coalesce_flush_ms`/`batch_flush_ms`，`max_write_open_conns` 始终为 1。

### 28.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l tools/hubperf` 无输出；`go build ./tools/hubperf/`、`go vet ./tools/hubperf/` 通过；`go test -count=1 -timeout 3m ./tools/hubperf/` ok（2.583s，含本轮新增 baseline 测试）。
- baseline 定向测试（`-run 'Baseline|Maintenance|ProcStatus|SQLiteFiles|ProcessMetrics'`）ok（3.817s）；其中 mock pprof 集成生成 8 个 profile 文件、JSON/Markdown 报告与 3 条维护日志匹配（2 条解析成功、1 条畸形），`-strict` 返回错误、非严格模式继续产出报告。
- 脚本：`collect-hub-baseline.ps1` 与 `run-hub-soak.ps1` 通过 PowerShell Parser 语法检查；`collect-hub-baseline.ps1 -SkipProfiles -OutDir <temp>` 退出码 0 且生成 `baseline-report.json`；`run-hub-soak.ps1` 本地 4 秒冒烟（HTTP 200 临时服务，`-SkipWsload`，`MaxErrorRate=1`）退出码 0，`soak-summary.json` 生成且 `sample_count=6`、`loadgen_exit=0`、`loadgen_total=1524`、`passed=true`。
- 说明：生产/独立环境上的真实 pprof/RSS/GOMAXPROCS/WAL/维护日志采集、2h soak 实际执行、生产 benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；本轮未修改 hub/hubcenter 业务代码或生产配置/凭据，未改 `go.mod`/`go.sum`，未 commit/push。

### 28.2 本轮改动文件

- tools：`hubperf/{baseline.go,baseline_test.go,main.go}`。
- scripts：`perf/{collect-hub-baseline.ps1,run-hub-soak.ps1}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 29. 第十四轮推进（2026-12-19，真实本地服务端到端基线 + 回放场景补全 + P2-6 本地读池对比）

本轮继续清理文档未完成项中本机可执行的部分：在真实启动的本地 hub/hubcenter 进程上端到端运行基线采集工具并归档报告；补齐 P0-2 回放缺口（WS 握手+心跳序列、入口解析请求）；对 P2-6 做一次本地并发读池对比。生产 pprof/RSS/GOMAXPROCS/WAL/维护日志采集、2h soak 实际执行、生产 benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需生产或独立压测环境（§28 第 3 项手册保持有效）。

1. **真实本地服务端到端基线（Phase 0 本地验证）**
   - 用临时配置启动本机真实 `hub`（pprof 127.0.0.1:6060）与 `hubcenter`（pprof 127.0.0.1:6061），执行 `hubperf baseline -strict -profile-seconds 2`：8 个 profile（CPU/heap/allocs/goroutine × 2 服务）全部下载成功，0 错误；采集到进程 RSS/Peak RSS/Private/Threads（Windows 由 PowerShell `Get-Process` 读取，新增 `PeakWorkingSet64` 填 `peak_rss_bytes`）、SQLite 主库/`-wal`/`-shm` 大小，并从 hubcenter 日志解析出 1 条 `[hubcenter][db] maintenance file_bytes=...`（`auto_vacuum=INCREMENTAL pending_ops=0`）。
   - 归档：`docs/benchmarks/hub-hubcenter-local-live-baseline-2026-12-19/{baseline-report.json,baseline-summary.md,hubcenter-maintenance.log}`（二进制 profile 未入库）。
   - 观察：本机 hub RSS≈60 MiB；hubcenter RSS≈1.75 GiB 而 heap inuse 仅约 41 MiB（heap profile top 为 `corelib/embedding` 的 `Qwen3Embedder`/`Q8Tensor.PrepareScales`），本地 `~/.maclaw/models/Qwen3-Embedding-0.6B-Q8_0.gguf`（639 MB）在启动时经 `hubcenter/internal/app/llm_init.go` 的 `EnsureEmbeddingModelDownload` → `warmSharedEmbeddingModel` 加载进进程（`HUBCENTER_EMBEDDING_AUTO=off` 仍会预热本地共享模型），说明进程 RSS 受嵌入模型运行时主导、不能直接当作 SQLite 页缓存基线；`baseline` 的 Notes 已补充“Windows RSS 为 WorkingSet64，包含常驻 mmap 页，需与 heap profile 对照”的说明；`hubcenter/configs/config.example.yaml` 的 P2-6 注释也补充“进程 RSS 还包含本地嵌入模型（mmap），与本项页缓存预算分开核算”。
   - 限制：该报告是本机开发机（Windows amd64，NumCPU=16）真实进程数据，仅证明采集链路在真实 pprof/日志/文件上端到端可用，**不能**当作 §4.1 生产阈值或冻结生产 benchstat 基线；生产采集仍按 §28 第 3 项手册在目标主机执行。`free_bytes=0` 出现在 Windows 本地维护日志中（`dbmaint.FreeBytes` 平台实现），Linux 生产主机应返回真实磁盘余量。

2. **P0-2 回放场景补全（`tools/hubperf/wsload.go`、`docs/benchmarks/`、`scripts/perf/`）**
   - `wsload` 新增 `-message-file`：支持 JSON 数组（对象按紧凑 JSON 发送、字符串原样发送）或纯文本，按顺序在一次迭代内发送多条消息（如先 `auth.machine` 再 `machine.heartbeat`），`${VAR}` 占位符在加载时展开；与 `-message` 互斥；空数组/非法 JSON 报错。
   - 新增 `docs/benchmarks/ws-heartbeat-messages.example.json`（`auth.machine` + `machine.heartbeat`，使用 `${HUB_MACHINE_ID}`/`${HUB_MACHINE_TOKEN}`）；`docs/benchmarks/hub-hubcenter-replay-scenario.example.json` 增加 `entry-probe` 请求（`POST /api/entry/probe`，body `{"email":"${ENTRY_PROBE_EMAIL}"}`）；未绑定邮箱返回 200 与 `not_found`（不计入 loadgen 错误），多租户下未带 `tenant_id` 的同名邮箱会返回 400，压测时占位邮箱应选已绑定或全局唯一地址。
   - HA op 追加说明：hubcenter 未提供直接 HTTP 追加端点（仅 `GET /api/internal/ha/ops`、`GET /api/internal/ha/snapshot`、`POST /api/internal/ha/ops/apply`、`GET /api/internal/ha/public-key`），HA 追加由真实写路径/WS 机器心跳产生；soak 回放时 `loadgen` 的写请求与 `wsload` 心跳序列会驱动本地写与 HA op，验证 HA lag 需按 §28 手册在 hubcenter 诊断/日志观察。
   - `scripts/perf/run-hub-wsload.ps1` 新增 `-MessageFile`，`scripts/perf/run-hub-soak.ps1` 新增 `-WsMessageFile` 并透传 `-message-file`。

3. **P2-6 本地并发读池对比（`hubcenter/internal/store/sqlite/perf_baseline_test.go`）**
   - 新增 `BenchmarkHubRepoGetByIDParallelReadPool`（子基准 `read_conns_4`/`read_conns_8`，`RunParallel` 并发读同一 hub 行），本地 `-benchtime=300ms -count=3`：4 连接 38208/60401/52528 ns/op，8 连接 152131/270911/67535 ns/op，分配均为 3895–3907 B/op、109 allocs/op。本机 3 次样本噪声较大（8 连接单次区间 67–271 µs），8 连接未见收益；暂不改示例 `max_read_open_conns: 4`，该对比仅作本地参考，生产取值仍待 Phase 0 生产基线（§28 调参口径）。
   - 结果已追加到 `docs/benchmarks/hub-hubcenter-local-baseline-2026-12-19.txt`。

### 29.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l tools/hubperf hubcenter/internal/store/sqlite/perf_baseline_test.go` 无输出；`go build ./tools/hubperf/`、`go vet ./tools/hubperf/` 通过。
- `go test -count=1 -timeout 3m ./tools/hubperf/`：ok（2.158s；含 `-message-file` 对象数组回放 echo 服务器测试、互斥/空数组/坏 JSON/纯文本占位符用例，以及 Windows 进程指标解析用例）。
- `go test -run '^$' -bench '^BenchmarkHubRepoGetByIDParallelReadPool$' -benchmem -benchtime=300ms -count=3 ./hubcenter/internal/store/sqlite/`：ok（10.079s，结果见上文）。
- 真实本地服务端到端：临时配置启动 `hub.exe`/`hubcenter.exe`，`hubperf baseline -strict -profile-seconds 2` 退出码 0，`profiles=8 errors=0`，报告归档于 `docs/benchmarks/hub-hubcenter-local-live-baseline-2026-12-19/`。
- 脚本与示例：`run-hub-wsload.ps1`、`run-hub-soak.ps1` 通过 PowerShell Parser 语法检查（0 错误）；三个示例 JSON 通过 `ConvertFrom-Json`；`run-hub-wsload.ps1 -MessageFile docs/benchmarks/ws-heartbeat-messages.example.json` 与 `run-hub-soak.ps1 -SkipLoadgen -WsMessageFile ...` 冒烟退出码 0（不可达 WS URL 下 `MaxErrorRate=1` 通过，soak 汇总 `sample_count=3`、`wsload_exit=0`、`has_ws_report=true`），确认参数透传与消息文件解析。
- 说明：生产/独立环境上的真实采集、2h soak 执行、生产 benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；本轮未修改 hub/hubcenter 业务代码逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`，未 commit/push。

### 29.2 本轮改动文件

- tools：`hubperf/{wsload.go,main.go,baseline.go,main_test.go,baseline_test.go}`。
- hubcenter：`internal/store/sqlite/perf_baseline_test.go`、`configs/config.example.yaml`（仅注释）。
- scripts：`perf/{run-hub-wsload.ps1,run-hub-soak.ps1}`。
- docs：`docs/benchmarks/{hub-hubcenter-replay-scenario.example.json,ws-heartbeat-messages.example.json,hub-hubcenter-local-baseline-2026-12-19.txt}`、`docs/benchmarks/hub-hubcenter-local-live-baseline-2026-12-19/{baseline-report.json,baseline-summary.md,hubcenter-maintenance.log}`、`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 30. 第十五轮推进（2026-12-19，benchstat 统计门禁 + 流式回放示例 + 真实本地短时 soak）

本轮继续把剩余项中本机可执行的部分收口：为 CI 门禁补上官方 `benchstat` 统计比较路径（此前仅有中位数 `benchgate` 替代），补齐 P0-2 的 LLM 流式回放示例，并在真实本地 hub 服务上完成一次短时 soak 冒烟。剩余的生产 pprof/RSS/WAL 采集、benchstat 生产阈值冻结、P2-6 生产数值与 2 小时长稳/生产灰度仍受环境限制（§28 第 3 项手册保持有效）。

1. **benchstat 统计门禁（`tools/hubperf/benchgate.go`、`scripts/perf/check-hub-benchmark-gate.ps1`）**
   - `benchgate` 新增 `-benchstat-csv FILE`：解析 `benchstat -format csv` 输出（按 `pkg:` 分段、`sec/op`→`ns/op`、跳过 `geomean`、从 `p=... n=...` 解析样本数），对样本数 ≥4 的行采用 benchstat 的统计显著性结论（`vs base` 为 `~` 视为无显著变化；显著回退再与阈值 JSON 的百分比/绝对回退比较，报告 `source:"benchstat"`）；样本不足 4 或 CSV 缺行时回退到原中位数比较（`source:"median-fallback"`），保证 `-count=3` 的旧基线仍可用，同时建议 CI 采 `-count>=6`（benchstat 置信区间与 p 值口径）。
   - `check-hub-benchmark-gate.ps1` 新增 `-UseBenchstat`（可选 `-Benchstat` 指定可执行文件、`-Alpha` 默认 0.05）：本机无 benchstat 时自动 `go run golang.org/x/perf/cmd/benchstat@latest -format csv` 生成临时 CSV 传入 `benchgate -benchstat-csv`，结束后清理临时文件；`docs/benchmarks/hub-benchmark-thresholds.example.json` 继续作为阈值配置。
   - 本地验证：现有 3 样本基线自比较 36 项比较全部 `ok`（脚本走 median fallback，退出码 0）；8 样本合成基线 `+19.93%` 回退被 benchstat 判为显著并被门禁拒绝（`source=benchstat status=regressed`，退出码 1）；不显著场景（`~`）即使原始中位数翻倍也通过；`n=3` 的 `~` 回退中位数后抓出回退（符合设计）。
2. **P0-2 流式回放示例（`docs/benchmarks/hub-hubcenter-replay-scenario.example.json`）**
   - 新增 `llm-proxy-stream-replay` 请求（`/api/llm/v1/chat/completions`，`stream:true`，`Accept: text/event-stream`）；`loadgen` 读完整个 SSE 响应并计入延迟/状态码，补齐“LLM 代理流式回放”的示例覆盖（流式首字节延迟未单列，p95/p99 为完整流耗时）。
3. **真实本地服务短时 soak 冒烟（Phase 4 编排验证）**
   - 用临时配置启动真实 `hub.exe`/`hubcenter.exe`，以 `POST /api/entry/probe`（未绑定邮箱返回 200 `not_found`）构造场景，经 `scripts/perf/run-hub-soak.ps1 -Concurrency 8 -Duration 20s -SampleIntervalSec 5` 执行：`loadgen` 完成 62385 请求、200 状态 62377、错误 8（均为测量截止时的收尾取消，`error_rate=0.000128`）、rps≈3119、p50/p95/p99=1.07/7.63/30.75ms，`loadgen_exit=0`；5 次采样记录 hub RSS 60.3→83.5 MiB、hubcenter RSS 1.87 GiB 稳定、hub WAL 8.25 MB、hubcenter 维护库 WAL 4.47 MB 不变；报告归档于 `docs/benchmarks/hub-hubcenter-local-soak-smoke-2026-12-19/{soak-summary.json,soak-summary.md,loadgen-report.json}`。
   - 边界：该冒烟只覆盖入口解析读路径与编排/采样链路，未覆盖认证管理接口、WS 心跳、LLM 代理与 HA 跨节点复制，也不能替代 2 小时长稳与生产灰度验收；`MaxErrorRate=0` 在 `loadgen` 中是“禁用错误率阈值”，严格验收应设具体阈值（如 `0.01`）。

### 30.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l tools/hubperf` 无输出；`go vet ./tools/hubperf/` 通过；`go test -count=1 -timeout 3m ./tools/hubperf/` ok（2.634s，含新增 `TestParseBenchstatCSV`、`TestRunBenchGateUsesBenchstatCSV`）。
- `check-hub-benchmark-gate.ps1`、`run-hub-wsload.ps1`、`run-hub-soak.ps1` PowerShell Parser 检查 0 错误；`hub-hubcenter-replay-scenario.example.json` 通过 `ConvertFrom-Json`。
- benchstat 门禁实测：`-UseBenchstat` 自比较 36 项 `ok`（退出码 0）；8 样本合成 `+19.93%` 显著回退被拒（退出码 1，`report.comparisons[0].source=benchstat`）；不显著与 `n=3` 回退路径符合预期。
- 真实本地 soak：20 秒运行退出码 0，`soak-summary.json/md` 与 `loadgen-report.json` 已归档；`loadgen total=62385 errors=8 p99=30.749ms rps=3119.17`。
- 说明：生产/独立压测环境上的真实 2h soak、生产 benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`，未 commit/push。

### 30.2 本轮改动文件

- tools：`hubperf/{benchgate.go,main.go,main_test.go}`。
- scripts：`perf/check-hub-benchmark-gate.ps1`。
- docs：`docs/benchmarks/{hub-hubcenter-replay-scenario.example.json,hub-hubcenter-local-soak-smoke-2026-12-19/{soak-summary.json,soak-summary.md,loadgen-report.json}}`、`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 31. 第十六轮推进（2026-12-19，hub 性能 CI 门禁工作流）

本轮落地 Phase 4 的 CI 门禁部分：新增独立工作流 `.github/workflows/hub-perf-gate.yml`，在 PR 改动 hub/hubcenter/sqlitex/基准工具/脚本/基准文档时自动运行 EXPLAIN 回归与 benchstat 统计基准门禁；实际远端 PR 首跑、生产/独立安静环境阈值冻结与生产滚动灰度仍需环境执行（§28 第 3 项手册保持有效）。

1. **工作流触发与权限**
   - `on.pull_request.paths`：`hub/**`、`hubcenter/**`、`corelib/sqlitex/**`、`tools/hubperf/**`、`scripts/perf/**`、`docs/benchmarks/**`、`.github/workflows/hub-perf-gate.yml`；另支持 `workflow_dispatch`（此时基准以 HEAD 自身为基线）。
   - `permissions: contents: read`，不使用 secrets、部署或 `pull_request_target`；`concurrency` 按 `pr-check` 同样口径按键取消旧运行。
2. **`explain-regression` job（ubuntu-latest，15 分钟超时）**
   - `go test -count=1 -timeout 5m ./corelib/sqlitex/`；`go test -count=1 -timeout 5m -run '^(TestHeartbeatLogTenantTimeIndexUsed|TestLLMUsageReportAggregateQueriesUseReportIndices)$' ./hub/internal/store/sqlite/`。
3. **`bench-gate` job（ubuntu-latest，45 分钟超时，`GOMAXPROCS=2`）**
   - `fetch-depth: 0` 检出后用 `git merge-base "$EVENT_BASE_SHA" HEAD` 解析对比基线（失败回退 HEAD，并以 `git cat-file -e` 校验），`git worktree add --detach` 建 base worktree；先在同一 runner 上跑 base 再跑 head，避免跨机器噪声。
   - 内嵌 `run-bench.sh` 对三包各跑 `-count=6 -run '^$' -bench '<选定基准>' -benchmem -benchtime=300ms`：hub `BenchmarkRecordUserTokenUsageSnapshot_IdleHeartbeat`/`BenchmarkMutateLLMServiceRegistry_300Grants`；hubcenter `BenchmarkHubRepoGetByID`/`BenchmarkHubDomainRouteApplyChanges`/`BenchmarkHASyncOpRepoAppendLocal`/`BenchmarkHubUserLinkApplyChanges`；sqlitex `BenchmarkExecImmediateSingleInsert`/`BenchmarkWriteBatcherExecBatch32`。
   - `go run golang.org/x/perf/cmd/benchstat@latest -format csv base.txt head.txt` 生成统计对照（失败或空输出则回退中位数），随后 `go run ./tools/hubperf benchgate -baseline ... -current ... -thresholds docs/benchmarks/hub-benchmark-thresholds.example.json -report ...`，有 CSV 时追加 `-benchstat-csv`；原始基准输出、`benchstat.csv`、`benchstat.err` 与 `gate-report.json` 通过 `actions/upload-artifact@v7` 上传（`if: always()`、`if-no-files-found: ignore`）。

### 31.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `python scripts/check-workflow-yaml.py .github/workflows/hub-perf-gate.yml`：`ok`，`all workflow files valid`（PyYAML 6.0.3；无 tab、LF 换行）。
- 将工作流 6 个多行 `run:` 块导出为临时脚本后 `bash -n` 全部退出码 0；内嵌 `run-bench.sh` 提取后 `bash -n` 退出码 0。
- `go test -list` 三包基准正则：分别列出 2/4/2 个基准，与正则完全一致；`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c` 三包交叉编译测试二进制退出码均为 0。
- 内嵌 `run-bench.sh` 以 `-count=1 -benchtime=10ms` 替换后实跑：退出码 0，输出包含 3 个 `# package:` 段与 8 个基准行；`go run ./tools/hubperf benchgate` 以该输出自比较：`passed=true regressions=0 comparisons=24 missing=0 new=0`，退出码 0。
- 说明：工作流尚未在 GitHub Actions 远端实际运行（本地无法触发）；生产/独立安静环境 benchstat 阈值冻结、2h soak 与生产滚动灰度仍需按 §28 第 3 项手册执行；本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`，未 commit/push。

### 31.2 本轮改动文件

- ci：`.github/workflows/hub-perf-gate.yml`（新增）。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 32. 第十七轮推进（2026-12-19，CI 门禁复核与加固）

对第十六轮新增的性能门禁做了一次复核，修复了基线选择与基准漏跑两个隐患，并固定 benchstat 版本、补充依赖变更触发路径。

1. **基线解析修复（`Resolve comparison base`）**
   - 原实现只用 `git merge-base "$EVENT_BASE_SHA" HEAD`：`pull_request.base.sha` 可能是开 PR 时的旧基线，而 checkout 的 HEAD 是 GitHub 把 PR 合并到当前 base tip 的合并提交，merge-base 会退回旧基线，把主分支后来的无关提交算进本次对比。改为与 `pr-check.yml` 同口径：`HEAD` 有 ≥2 个父提交时取第一父（实际合入的 base），单父提交时回退 `merge-base(EVENT_BASE_SHA, HEAD)`，仍失败则取 HEAD（`workflow_dispatch` 自比较），并用 `git cat-file -e` 校验对象存在。
   - 本地用临时 git 仓库验证了三种情形：合并提交 + 旧 `EVENT_BASE_SHA` 取第一父、单父 PR head 取 `merge-base`、`workflow_dispatch` 空 base 取 HEAD，均符合预期。
2. **基准发射校验（内嵌 `run-bench.sh`）**
   - 原脚本只跑 `go test -bench`，若基准改名/正则不匹配，`go test` 退出码仍为 0 且无 Benchmark 行（新加基准场景下两边都缺会静默放过）。改为 `run_section` 按清单传入预期基准名：自动拼 `^(A|B)$` 正则、只在该段输出中检查每个预期基准都实际出现（按 `-N` 后缀归一化），缺失即非零退出；`set -euo pipefail` 保证套件失败直接中断。
   - 本地冒烟：短参数（`-count=1 -benchtime=10ms`）实跑退出码 0、8 个基准全部出现；把其中一个预期名替换为不存在的名称后退出码 1，stderr 含 `did not emit`。
3. **benchstat 版本固定**
   - 工作流 job 环境变量 `BENCHSTAT_VERSION: v0.0.0-20261209194708-331cfee220ce`，`benchstat` 调用改为 `go run "golang.org/x/perf/cmd/benchstat@${BENCHSTAT_VERSION}"`，避免上游 `@latest` 更新悄悄改变 `-format csv` 列格式；`scripts/perf/check-hub-benchmark-gate.ps1` 同步新增 `-BenchstatVersion`（同默认值），仍可用 `-Benchstat` 指向本机可执行文件。
   - 本地以固定版本运行 `check-hub-benchmark-gate.ps1 -UseBenchstat` 自比较现有 3 样本基线：36 项比较全部 `ok`，退出码 0，报告记录 `benchstat_csv`。
4. **触发路径补齐**
   - `on.pull_request.paths` 增加 `go.mod`、`go.sum`，依赖变更（可能影响 SQLite/JSON 性能）也进入性能门禁。

### 32.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `python scripts/check-workflow-yaml.py .github/workflows/hub-perf-gate.yml`：`ok`；更新后 6 个多行 `run:` 块与内嵌 `run-bench.sh` 提取后 `bash -n` 全部退出码 0。
- 内嵌 `run-bench.sh` 短参数实跑：退出码 0、3 个 `# package:` 段与 8 个基准行；负例（替换一个预期基准名）退出码 1 且报 `did not emit`。
- 临时 git 仓库基线解析验证：合并提交+旧 base SHA → 第一父；单父 PR head → merge-base；单父+空 `EVENT_BASE_SHA`（dispatch）→ HEAD；均通过且 `git cat-file -e` 校验生效。
- `check-hub-benchmark-gate.ps1` PowerShell Parser 0 错误；`-UseBenchstat` 固定版本自比较 36 项 `ok`，退出码 0。
- 说明：工作流仍未在 GitHub Actions 远端实际运行；生产/独立安静环境阈值冻结、2h soak 与生产滚动灰度仍需按 §28 第 3 项手册执行；本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`，未 commit/push。

### 32.2 本轮改动文件

- ci：`.github/workflows/hub-perf-gate.yml`。
- scripts：`perf/check-hub-benchmark-gate.ps1`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 33. 第十八轮推进（2026-12-19，压测工具链复核与修复）

继续对 `tools/hubperf` 与 `scripts/perf` 做复核，修复了 `wsload` 空消息空转误记成功与 soak 汇总对损坏子报告不健壮两个问题。

1. **`wsload` 空消息空转（`tools/hubperf/wsload.go`）**
   - 原实现在既未传 `-message` 也未传 `-message-file` 时 `messages` 为空，发送循环一次不执行却每次迭代都 `total++`、记 `ok` 与近零延迟，产生看似高 RPS 的虚假报告；`-message "${EMPTY}"` 展开为空或消息数组全为空串时同样会空转。
   - 修复：`runWSLoad` 要求消息列表非空（错误 `either -message or -message-file is required`）；`loadWSMessages` 跳过展开后为空的数组元素、全部为空时报错，`-message` 展开为空也报错；`main.go` usage 标注 `(-message STR|-message-file FILE)` 必选。
   - 回归测试 `TestRunWSLoadRequiresMessage`（缺消息、全空数组、空展开三条路径）。
2. **脚本必填校验与 soak 报告容错（`scripts/perf/`）**
   - `run-hub-wsload.ps1` 与 `run-hub-soak.ps1`（未 `-SkipWsload` 时）校验 `-Message`/`-MessageFile`、`-WsMessage`/`-WsMessageFile` 至少提供一项，避免压测脚本静默跑出无意义结果。
   - `run-hub-soak.ps1` 读取 `loadgen-report.json`/`wsload-report.json` 改为逐项 `try/catch`：报告为空或损坏时在汇总中记录 `report unreadable: ...` 并继续写出 `soak-summary.json`/`soak-summary.md`，不再中途抛错丢失整段采样与退出码。
   - 计划文档 §28 第 3 项 soak 命令补充 `-WsMessageFile docs/benchmarks/ws-heartbeat-messages.example.json`。

### 33.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l tools/hubperf` 无输出；`go vet ./tools/hubperf/` 通过；`go test -count=1 -timeout 3m ./tools/hubperf/` ok（2.696s，含新增 `TestRunWSLoadRequiresMessage`）。
- `scripts/perf/*.ps1` 六个脚本 PowerShell Parser 全部 0 错误。
- 错误路径冒烟：`go run ./tools/hubperf wsload -url ... -duration 100ms` 退出码 1 且提示 `either -message or -message-file is required`；`run-hub-wsload.ps1 -Url ...` 与 `run-hub-soak.ps1 -Scenario ... -WsUrl ...` 均退出码 1 并提示缺少消息参数。
- `run-hub-soak.ps1 -SkipLoadgen -WsUrl ws://127.0.0.1:1/ws -WsMessage ping -Duration 1s -MaxErrorRate 1` 短冒烟退出码 0，`soak-summary.json` 生成（`samples=4`、`wsload_exit=0`、`has_report=True`）。
- 说明：本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；未 commit/push。

### 33.2 本轮改动文件

- tools：`hubperf/{wsload.go,main.go,main_test.go}`。
- scripts：`perf/{run-hub-wsload.ps1,run-hub-soak.ps1}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 34. 第十九轮推进（2026-12-19，压测工具阶段结束语义修复与复核）

继续对计划内性能改动与压测工具做复核：重新审阅了运行时缓存（`hub/internal/httpapi/llm_runtime_cache.go`、`hub/internal/llmservice/registry_cache.go`）、`corelib/bgsched`、`corelib/sqlitex/domain_batcher.go`、`hub/internal/center/capability_inventory.go` 等生产代码，未发现新缺陷；在 `tools/hubperf/loadgen.go` 发现并修复一处阶段结束统计缺陷。

1. **`loadgen` 把测量截止取消误计为服务端错误（`tools/hubperf/loadgen.go`）**
   - 现象：干净服务端上的短时回放出现少量 `errors`（§30 本地 soak 冒烟 62385 请求中 8 个错误与该行为相符，当轮记录为测量截止时的收尾取消），`error_rate` 不为 0，严格 `-max-error-rate` 可能误判失败。
   - 根因：测量阶段由 `context.WithTimeout` 驱动，截止时在途请求被取消，`client.Do` 返回包装 `context.DeadlineExceeded` 的错误；原过滤只写 `ctx.Err() != nil && errors.Is(doErr, context.Canceled)`，而 `WithTimeout` 到期产生的是 `DeadlineExceeded`，该分支对主路径不生效，随后 `total++`/`errors++`（响应体读到一半被截止同样记错）。
   - 修复：与 `wsload` 阶段结束口径对齐——`client.Do` 出错且阶段上下文已结束（`ctx.Err() != nil`）时直接丢弃该在途请求（不计 `total`/`errors`）；`io.Copy` 读响应体因阶段截止中断也同样丢弃。阶段上下文仍有效时的客户端超时（`-timeout`）、连接失败、HTTP ≥400 仍按错误统计。
2. **回归测试**
   - 新增 `TestRunLoadGenPhaseDeadlineIsNotAnError`：本地慢处理器（80ms）保证截止瞬间有在途请求，`-duration 250ms -max-error-rate 0.000001`，断言 `errors==0`、`total>0`、`passed=true`；修复前该用例实测 `total=4 errors=2 error_rate=0.500000` 失败，修复后通过。

### 34.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- 回归用例先红后绿：修复前 `TestRunLoadGenPhaseDeadlineIsNotAnError` 失败（`total=4 errors=2 error_rate=0.500000`）；修复后 `gofmt -l tools/hubperf` 无输出、`go vet ./tools/hubperf/` 通过、`go test -count=1 -timeout 3m ./tools/hubperf/` ok（2.646s），该用例 `-count=10` 连续 10 次通过（3.007s），最终时长调整为 250ms 后复跑通过。
- 负向冒烟（连接拒绝 `http://127.0.0.1:1`，`-duration 300ms -max-error-rate 0.000001`）：退出码 1，`total=1528 errors=1528 error_rate=1.000000 passed=false`，确认阶段上下文仍有效时的真实连接失败仍被计入错误。
- 真实 CLI 冒烟（Python 本地慢 HTTP 服务，80ms 处理，`loadgen -concurrency 2 -duration 300ms -max-error-rate 0.000001`）：退出码 0，`total=6 errors=0 error_rate=0.000000 status_codes 200=6 passed=true`。
- 相关包回归：`go test -count=1 ./corelib/bgsched/ ./corelib/sqlitex/ ./hub/internal/llmservice/ ./hub/internal/center/ ./hub/internal/invitation/ ./hub/internal/im/` 全部 ok（0.2s–22.1s）；`hub/internal/httpapi` 只读注册表缓存 4 个用例（`TestCrossPackageReadOnlyRegistryLoaderSharesHTTPCache`、`TestValidatePlatformEmployeeServiceGroupUsesCachedReadOnlySnapshot`、`TestLoadSystemFreeRegistryReadReusesCachedReadySnapshot`、`TestCollectLLMServiceProviderReferenceIssuesNormalizedDoesNotMutate`）ok（0.201s）。
- 说明：本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 34.2 本轮改动文件

- tools：`hubperf/{loadgen.go,main_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 35. 第二十轮推进（2026-12-19，sqlitex WriteCoalescer 关闭语义修复）

继续复核共用层 `corelib/sqlitex`（P2-1/P2-2/P2-3 的底层实现），修复 `WriteCoalescer` 关闭路径的关联缺陷。

1. **关闭竞态、残余 pending 与并发 Close（`corelib/sqlitex/coalesce.go`）**
   - 原实现 `Set` 先无锁检查 `stop` 再取 `mu` 写入 `pending`，`Close` 关闭 `stop` 后由后台 goroutine 做最后一次 flush 并退出；`Set` 在检查通过后、取锁前若与 `Close` 交错，会把条目写入最后一次 flush 已换出的新 `pending`，此后无人再刷写、也不计入 `dropped`，`PendingCount()` 永久非零且统计失真。
   - 最后一次 flush 若失败（如数据库已关闭或 busy），`requeue` 会把条目放回 `pending`，但 flusher 已退出，条目同样永久滞留。
   - 并发调用 `Close` 时多个调用方都能通过无锁 `select default` 分支，重复 `close(c.stop)` 触发 panic（文档声称可多次调用，仅顺序调用成立）。
   - 修复：`WriteCoalescer` 增加受 `mu` 保护的 `closed` 标志；`Close` 在锁内检查并置位 `closed`（并发的后续 `Close` 等待 `<-c.done` 后再返回），`Set` 在锁内检查 `closed` 后直接记 `dropped` 不再入队；后台 goroutine 在停止分支的最后一次 flush 之后调用 `dropStrandedPending()`，把失败最后刷写重新排队的残余条目清空并计入 `dropped`，保证 `Close` 返回后 `pending == 0` 且已接受的写入都被刷写或计入丢弃。正常写入、刷写、有界重试与毒条目隔离语义未变。
2. **回归测试（`corelib/sqlitex/sqlitex_test.go`）**
   - `TestWriteCoalescerCloseDropsStrandedPendingAndRejectsLaterWrites`：已关闭数据库 + 长刷写间隔 + 高重试预算，断言 `Close` 后 `pending==0`、`requeued>0` 且 `dropped>0`，随后 `Set` 立即计入 `dropped`，再次 `Close` 幂等。
   - `TestWriteCoalescerCloseIsConcurrencySafe`：8 个 goroutine 同时 `Close` 无 panic。

### 35.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -w corelib/sqlitex` 后 `gofmt -l corelib/sqlitex` 无输出；`go vet ./corelib/sqlitex/` 通过。
- 定向测试 `go test -count=1 -timeout 3m -run 'TestWriteCoalescer|TestProviderStatsExposeCounters' ./corelib/sqlitex/` ok（1.311s，含两个新增用例）。
- 全量 `go test -count=1 -timeout 5m ./corelib/sqlitex/` ok（2.404s）；`CGO_ENABLED=1 go test -race -count=1 -timeout 5m -run 'TestWriteCoalescer|TestProviderStatsExposeCounters' ./corelib/sqlitex/` ok（3.435s，无竞态报告）。
- 说明：本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 35.2 本轮改动文件

- corelib：`sqlitex/{coalesce.go,sqlitex_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 36. 第二十一轮推进（2026-12-19，运行时缓存不再缓存加载错误）

继续复核 `hub/internal/httpapi/llm_runtime_cache.go` 的 P3-1/P3-2 运行时缓存，修复加载失败被缓存 60 秒的问题。

1. **加载错误不再进入缓存（`hub/internal/httpapi/llm_runtime_cache.go`）**
   - 现象：provider/service 注册表加载返回错误时（例如存储的注册表 JSON 损坏或存储层瞬时读取失败），原实现仍把 `err` 与 `loadedAt` 一起写入原子快照缓存；之后 60 秒内同一租户的每次 `loadCachedLLMProviderRegistry*` / `loadCachedLLMServiceRegistry*` 都直接命中缓存并返回这个旧错误，即使存储随后已修复，也仍然失败直到 TTL 到期或被某个写路径失效。
   - 修复：仅当加载成功（`err == nil`）时才写入 provider/service 缓存；加载失败时直接返回本次错误、不发布缓存条目（并发 miss 仍由各自 singleflight 合并，不会形成重试风暴）。缓存条目结构移除不再需要的 `err` 字段，`peekCachedLLMProviderRegistry`/`peekCachedLLMServiceRegistry` 改为返回 `(value, ok)`，各调用点成功命中时返回 `nil` 错误。有效期、写时失效、generation 防旧值回灌与克隆逻辑不变。
2. **回归测试（`hub/internal/httpapi/llm_runtime_cache_test.go`）**
   - 新增 `TestLLMRuntimeCacheDoesNotPinLoadErrors`：先写入畸形 provider 注册表 JSON 并加载得到解码错误，再直接修复存储（不调用失效），下一次 `loadCachedLLMProviderRegistry` 立即恢复成功；service 注册表用 `loadCachedLLMServiceRegistryReadOnly` 验证同一路径。

### 36.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- `gofmt -l hub/internal/httpapi/llm_runtime_cache.go hub/internal/httpapi/llm_runtime_cache_test.go` 无输出；`go vet ./hub/internal/httpapi/` 通过。
- 定向测试：`go test -count=1 -timeout 5m -run '^(TestLLMRuntimeCache.*|TestSaveHubLLMPromptCacheConfigInvalidatesRuntimeCache|TestTokenBankGrantInvalidatesServiceRegistryCache|TestCloneLLMProviderRegistryOwnsNestedMutableFields|TestCloneLLMServiceRegistryOwnsNestedMutableFields|TestCloneLLMServiceRegistryOwnsVoucherAndReservationSlices|TestCrossPackageReadOnlyRegistryLoaderSharesHTTPCache|TestValidatePlatformEmployeeServiceGroupUsesCachedReadOnlySnapshot|TestLoadSystemFreeRegistryReadReusesCachedReadySnapshot|TestCollectLLMServiceProviderReferenceIssuesNormalizedDoesNotMutate)$' ./hub/internal/httpapi/` ok（0.244s，含新增用例）。
- 说明：本轮未修改生产配置/凭据、数据库 schema、`go.mod`/`go.sum`，未修改其他 hub/hubcenter 业务逻辑；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 36.2 本轮改动文件

- hub：`internal/httpapi/{llm_runtime_cache.go,llm_runtime_cache_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 37. 第二十二轮推进（2026-12-19，sqlitex WriteBatcher/checkpointer 关闭语义加固）

继续复核共用层 `corelib/sqlitex` 的关闭路径，修复 `WriteBatcher` 入队与 `Close` 的竞态以及并发 `Close` 问题，并同步加固 `checkpointer.close`。

1. **WriteBatcher 入队/关闭门控与在途 flush 语义（`corelib/sqlitex/batcher.go`）**
   - 原实现 `enqueue` 的 `select` 同时等待 `lane <- job` 与 `<-b.stop`：`Close` 关闭 `stop` 后、run 循环退出前，恰好在此时入队的 job 可能成功进入 lane 或直接返回零值（误判成功），而 run 循环可能已经完成最后一次 drain，导致调用方在 `wait` 中永久阻塞；`Close` 无保护地重复关闭 `stop` 在并发调用时会 panic。
   - 修复：`WriteBatcher` 增加 `closeMu sync.RWMutex` 与受其保护的 `closed` 标志。`enqueue` 在 `RLock` 下检查 `closed`（已关闭返回 `ErrWriteBatcherClosed`），并在整个入队 `select` 期间持读锁，去掉 `<-b.stop` 分支；`Close` 在写锁下检查并置位 `closed`，首个调用者关闭 `stop` 并等待 `<-b.done`，其余并发调用者释放锁后同样等待 `<-b.done`，保证所有 `Close` 调用都只在最终 drain/flush 完成后返回。
   - 在途 flush 不再被 `Close` 取消：原 `Close` 调用 `b.cancel()` 会取消 run 循环周期性/满批 flush 的父上下文 `baseCtx`，正在执行的 `tx.ExecContext`/`tx.Commit` 会以 SQLite `interrupted (9)` 失败，已接受且调用方上下文仍有效的写入因此得到虚假错误。现移除 `baseCtx`/`cancel`，周期性/满批 flush 使用 `context.Background()`，每次 `flushAttempt` 仍受 `flushTimeout`（15s）与 busy 重试退避约束；`Close` 等待在途 flush 结束后，再在停止分支用独立的 `batcherStopFlushWindow`（10s）上下文刷写剩余队列，使已接受写入获得真实结果（成功或真实 SQL 错误）。
2. **checkpointer 并发关闭（`corelib/sqlitex/checkpoint.go`）**
   - `checkpointer` 增加 `closeOnce sync.Once`，`close` 只关闭一次 `stop` 并等待 `<-c.done`，并发调用不再重复关闭 channel 触发 panic；正常 tick、PASSIVE/TRUNCATE checkpoint 与 incremental_vacuum 行为不变。
3. **回归测试（`corelib/sqlitex/sqlitex_test.go`）**
   - `TestWriteBatcherCloseIsConcurrencySafeAndRejectsLaterWrites`：8 个 goroutine 并发 `Close` 无 panic；关闭前已提交的写入在 `Close` 返回时已落库；关闭后的 `ExecContext` 返回 `ErrWriteBatcherClosed`。
   - `TestWriteBatcherConcurrentWritesAndCloseDoNotHang`：4 个 worker 各写 50 行（3s 写超时）期间触发 `Close`，所有写入要么成功、要么在关闭后被拒绝（`ErrWriteBatcherClosed`），不得出现挂起或 `interrupted (9)` 等虚假错误，且确有写入被拒绝。
   - `TestCheckpointerCloseIsConcurrencySafe`：4 个 goroutine 并发 `cp.close()`，随后再次 `cp.close()` 幂等返回。

### 37.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- 修复前实跑失败：在 `Close` 仍调用取消在途 flush 的版本下，`TestWriteBatcherConcurrentWritesAndCloseDoNotHang` 报 `unexpected error after Close race: interrupted (9)` 且 `expected at least one write to be rejected after Close`。
- 修复后：`gofmt -w corelib/sqlitex` 后 `gofmt -l corelib/sqlitex` 无输出；`go vet ./corelib/sqlitex/` 通过。
- 定向测试 `go test -count=1 -timeout 3m -run '^(TestWriteBatcher.*|TestWriteCoalescer.*|TestCheckpointer.*|TestProviderStatsExposeCounters)$' ./corelib/sqlitex/` ok（2.223s）。
- 全量 `go test -count=1 -timeout 5m ./corelib/sqlitex/` ok（2.430s）；`CGO_ENABLED=1 go test -race -count=1 -timeout 5m -run '^(TestWriteBatcher.*|TestWriteCoalescer.*|TestCheckpointer.*|TestProviderStatsExposeCounters)$' ./corelib/sqlitex/` ok（3.439s，无竞态报告）。
- 新增三个并发关闭用例 `go test -count=20 -timeout 5m -run '^(TestWriteBatcherCloseIsConcurrencySafeAndRejectsLaterWrites|TestWriteBatcherConcurrentWritesAndCloseDoNotHang|TestCheckpointerCloseIsConcurrencySafe)$' ./corelib/sqlitex/` ok（3.517s，20 次连续通过）。
- 依赖包构建 `go build ./hub/internal/store/sqlite/ ./hubcenter/internal/store/sqlite/ ./hub/internal/httpapi/ ./hubcenter/internal/httpapi/ ./corelib/sqlitex/` 通过。
- 说明：本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 37.2 本轮改动文件

- corelib：`sqlitex/{batcher.go,checkpoint.go,sqlitex_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 38. 第二十三轮推进（2026-12-19，sqlitex WriteCoalescer 不取消在途刷写）

继续复核共用层 `corelib/sqlitex` 的关闭路径。上一轮已让 `WriteBatcher.Close` 不再取消在途 flush，本轮发现同类的 `WriteCoalescer` 仍保留 `c.cancel()` 行为并修复。

1. **在途周期刷写不再被 `Close` 取消（`corelib/sqlitex/coalesce.go`）**
   - 现象：`WriteCoalescer.Close` 置位 `closed` 并关闭 `stop` 后调用 `c.cancel()`，取消 `baseCtx` —— 而周期性刷写（`run` 的 ticker 分支）正是以 `baseCtx` 作为事务超时的父上下文。若 `Close` 恰好与一次周期刷写重叠，正在执行的 `tx.ExecContext`/`tx.Commit` 会被中断（`interrupted (9)` / `context canceled`），`flushBatch` 把它当作一次真实失败计入 `failures` 并 `requeue`；`requeue` 会递增条目的 `attempts`，从而无谓消耗有限的重试预算。配置 `MaxRetries` 较低（或此前已有真实 busy 失败）时，最终刷写一旦再失败，条目就会因超出重试上限而被丢弃。若中断发生在毒条目隔离（`isolate`）过程中，尚未隔离的健康条目也会被当作失败直接 `dropped`。此外 `tx.Commit` 被取消后重排条目存在提交结果歧义，虽 coalescer 仅用于 latest-writer-wins 更新，仍应避免无谓重放。
   - 修复：移除 `baseCtx`/`cancel` 字段及 `Close` 中的 `c.cancel()`；ticker 周期刷写改用 `context.Background()` 作为父上下文，每次 `flushBatch` 仍由 `context.WithTimeout(parent, c.flushTimeout)`（默认 15s）有界，busy/失败重试与毒条目隔离逻辑不变。`Close` 等待在途刷写在自身超时内完成，再在停止分支用全新的有界上下文刷写剩余 `pending`，最后 `dropStrandedPending` 清点失败残余并计入 `dropped`。语义与第二十二轮 `WriteBatcher.Close` 对齐：已接受条目得到真实结果，不因关闭产生虚假失败。
2. **回归测试（`corelib/sqlitex/sqlitex_test.go`）**
   - 新增 `TestWriteCoalescerCloseDoesNotCancelInflightFlush`：通过 `modernc.org/sqlite` 的 `RegisterScalarFunction` 注册阻塞标量函数 `maclaw_test_block_flush`（在 SQL 执行期间向测试发送已开始信号后等待 release 通道），使用默认驱动 `sql.Open("sqlite", "file:...?_pragma=busy_timeout(3000)")` 建立独立文件库（`newTestProvider` 的 connector 自建 `&sqlite3.Driver{}`，不会加载默认驱动上注册的 UDF）。用例在周期刷写已进入阻塞函数后并发调用 `Close`，等待 50ms 再释放刷写，断言 `requeued==0`、`dropped==0`、`pending==0`、`flushed==1`、`failures==0`，且目标行已落库。

### 38.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- 修复前实跑失败（临时恢复 `Close` 调用 `c.cancel()` 的旧行为，运行上述最终回归用例）：`inflight flush disturbed by Close: pending=0 flushed=0 dropped=1 requeued=1 failures=2`（0.09s）。
- 修复后：`gofmt -w corelib/sqlitex` 后 `gofmt -l corelib/sqlitex` 无输出；`go vet ./corelib/sqlitex/` 通过。
- 定向测试 `go test -count=1 -timeout 3m -run '^(TestWriteCoalescer.*|TestWriteBatcher.*|TestCheckpointer.*|TestProviderStatsExposeCounters)$' ./corelib/sqlitex/` ok（1.854s）。
- 全量 `go test -count=1 -timeout 5m ./corelib/sqlitex/` ok（2.613s）；`CGO_ENABLED=1 go test -race -count=1 -timeout 5m -run '^(TestWriteCoalescer.*|TestWriteBatcher.*|TestCheckpointer.*|TestProviderStatsExposeCounters)$' ./corelib/sqlitex/` ok（3.631s，无竞态报告）。
- 新增用例重复运行 `go test -count=10 -timeout 3m -run '^TestWriteCoalescerCloseDoesNotCancelInflightFlush$' ./corelib/sqlitex/` ok（2.417s，10 次连续通过）。
- 依赖包构建 `go build ./hub/internal/store/sqlite/ ./hubcenter/internal/store/sqlite/ ./hub/internal/httpapi/ ./hubcenter/internal/httpapi/ ./corelib/sqlitex/` 通过。
- 说明：本轮未修改 hub/hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 38.2 本轮改动文件

- corelib：`sqlitex/{coalesce.go,sqlitex_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 39. 第二十四轮推进（2026-12-19，prompt 配置缓存不缓存取消上下文的回退结果）

继续复核 `hub/internal/httpapi/llm_runtime_cache.go` 的运行时缓存语义，修复 `loadCachedHubLLMPromptCacheConfig` 在调用方上下文已结束时把默认回退写入缓存的问题。

1. **取消/超时上下文的回退配置不再进入 60s 缓存（`hub/internal/httpapi/llm_runtime_cache.go`）**
   - 现象：`LoadHubLLMPromptCacheConfig(ctx, system)` 在 `system.Get` 返回错误（含 `ctx.Err()`）或值为空时返回默认配置；`loadCachedHubLLMPromptCacheConfig` 对其结果无条件写入运行时缓存 60 秒。若某个请求的 `ctx` 在读取设置时已取消或超时，本次读失败得到的默认回退（`Enabled/TTLSeconds/MemoryMaxEntries/...` 均与租户存储值不同）会被整份缓存，后续其他请求在 TTL 内都拿到默认配置（可能意外关闭 prompt 缓存或重置内存/磁盘限额），直到 60 秒 TTL 到期或被写路径失效。
   - 修复：`loadCachedHubLLMPromptCacheConfig` 仅在 `ctx == nil || ctx.Err() == nil` 时发布缓存条目；上下文已结束的读取仍返回本次回退配置，但不污染共享缓存。单飞/代际校验不变；真实存储错误或未设置值且上下文仍有效时，继续沿用既有默认回退缓存行为（第二十一轮明确保留的范围）。
2. **回归测试（`hub/internal/httpapi/llm_runtime_cache_test.go`）**
   - 新增 `TestLLMRuntimeCacheDoesNotCachePromptConfigForCanceledContext`：用 `ctxAwarePromptCacheSettings` 包装测试设置仓库（ctx 已结束时 `Get` 返回 `ctx.Err()`，模拟 SQLite 仓库行为）；先保存 `Enabled=true TTLSeconds=77 MemoryMaxEntries=13` 的真实配置并失效缓存，再以一个已取消的 `ctx` 调用 `loadCachedHubLLMPromptCacheConfig` 得到回退配置，随后用正常 `ctx` 再次加载，断言返回的是存储值（TTL=77、MemoryMaxEntries=13、Enabled=true）而非被缓存的默认值。

### 39.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- 修复前实跑失败：`TestLLMRuntimeCacheDoesNotCachePromptConfigForCanceledContext` 报 `prompt cache config after canceled read = {Enabled:true TTLSeconds:1800 MemoryMaxEntries:256 ...}, want stored TTL=77 MemoryMaxEntries=13 Enabled=true`。
- 修复后：`gofmt -w hub/internal/httpapi/llm_runtime_cache.go hub/internal/httpapi/llm_runtime_cache_test.go` 后 `gofmt -l` 无输出；`go vet ./hub/internal/httpapi/` 通过。
- 新用例 `go test -count=1 -timeout 5m -v -run '^TestLLMRuntimeCacheDoesNotCachePromptConfigForCanceledContext$' ./hub/internal/httpapi/` ok（0.221s）；`-count=10` 连续通过（0.244s）。
- 运行时缓存定向回归（`TestLLMRuntimeCache.*`、`TestSaveHubLLMPromptCacheConfigInvalidatesRuntimeCache`、`TestTokenBankGrantInvalidatesServiceRegistryCache`、克隆/跨包只读快照等 14 个用例）ok（0.217s）；prompt 缓存配置处理器相关用例（`TestHubLLMPromptCacheConfigHandlers*`、`TestSaveHubLLMPromptCacheConfigInvalidatesRuntimeCache`、`TestLLMRuntimeCacheAvoidsRepeatedSettingsReads`）ok（0.245s）。
- `go build ./hub/internal/httpapi/` 通过；`git diff --check` 对相关改动文件无告警。
- 说明：本轮未修改 hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 39.2 本轮改动文件

- hub：`internal/httpapi/{llm_runtime_cache.go,llm_runtime_cache_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。

## 40. 第二十五轮推进（2026-12-19，RankingCache 单飞清理与启停幂等）

继续复核 P3-10 的 `hub/internal/httpapi/user_rankings_cache.go`，修复排行榜缓存的 inflight 泄漏与启停并发问题。

1. **`GetOrCompute` 在计算 panic 时不再把 key 永久留在 inflight（`hub/internal/httpapi/user_rankings_cache.go`）**
   - 现象：`GetOrCompute` 注册 `inflight[key]` 后直接调用 `computeEntry`，只在正常返回后删除 inflight 并 `close(inf.done)`。若底层仓库实现发生 panic（handler goroutine 被 net/http 恢复），inflight 条目和未关闭的 `done` 会永久残留：之后同一 key 的请求在缓存未命中时都会进入等待分支，只能等到各自请求 ctx 结束并返回 nil，无法重新计算，直到进程重启或后台刷新恰好覆盖该 key。等待者还可能读取到 `inf.result == nil` 而静默返回空排行。
   - 修复：注册 inflight 后立即用 `defer` 保证在函数退出（含 panic）时持锁按身份匹配（`rc.inflight[key] == inf`）注销条目并关闭 `inf.done`；正常路径仍先缓存结果并写入 `inf.result` 再返回，关闭 channel 发生在其后，等待者的 happens-before 不变。panic 后同 key 的下一次 `GetOrCompute` 可重新计算。
2. **`Start`/`Stop` 幂等与并发安全（同一文件）**
   - 现象：`Start` 每次都 `go rc.loop()`，`Stop` 直接 `close(rc.stopCh)`；并发或多处重复调用 `Stop` 会重复关闭 channel 触发 panic，重复 `Start` 会启动多个 loop 并在退出时重复关闭 `stopped`。
   - 修复：新增 `startOnce`/`stopOnce sync.Once`，`Start` 只启动一个后台 loop，`Stop` 只关闭一次 `stopCh` 并等待 `<-stopped`。仍按既有文档要求先 `Start` 再 `Stop`。
3. **回归测试（`hub/internal/httpapi/user_rankings_cache_test.go`）**
   - 新增 `TestRankingCacheGetOrComputeRecoversAfterPanic`：`panicOnceRankingSessions` 首次 `SummarizeUserTokenUsage` panic、之后返回 42 tokens；第一次 `GetOrCompute` 用 recover 断言确实 panic，第二次带 250ms 超时调用断言在超时前正常返回 1 行 42 tokens（修复前会等到 ctx 超时返回 nil）。
   - 新增 `TestRankingCacheStopIsIdempotent`：`Start` 后 4 个 goroutine 并发 `Stop`，随后再调用一次 `Stop`，断言无 panic 且全部返回。

### 40.1 验证记录（本轮，Windows / PowerShell，工作区 `D:\workprj\aicoder`）

- 修复前实跑失败：`TestRankingCacheGetOrComputeRecoversAfterPanic` 报 `ranking key stayed wedged in inflight after computeEntry panicked`（0.25s 后超时返回 nil）；`TestRankingCacheStopIsIdempotent` 触发 `panic: close of closed channel`（`user_rankings_cache.go:110`）。
- 修复后：`gofmt -w hub/internal/httpapi/user_rankings_cache.go hub/internal/httpapi/user_rankings_cache_test.go` 后 `gofmt -l` 无输出；`go vet ./hub/internal/httpapi/` 通过。
- `TestRankingCache*` 全部通过（`go test -count=1 -timeout 2m -v -run '^TestRankingCache' ./hub/internal/httpapi/` ok，0.224s）；两个新用例 `-count=10` 连续通过（0.228s）。
- 排行榜相关处理器回归 `go test -count=1 -timeout 5m -run 'Ranking|Rankings' ./hub/internal/httpapi/` ok（0.828s）。
- `CGO_ENABLED=1 go test -race -count=1 -timeout 5m -run '^TestRankingCache' ./hub/internal/httpapi/` ok（4.726s，无竞态报告）。
- `go build ./hub/internal/httpapi/` 通过；`git diff --check` 对相关改动文件无告警。
- 说明：本轮未修改 hubcenter 业务逻辑、生产配置/凭据、数据库 schema、`go.mod`/`go.sum`；工作流远端首跑、生产/独立环境 2h soak、benchstat 阈值冻结、P2-6 生产数值与生产滚动灰度仍需按 §28 第 3 项手册执行；未 commit/push。

### 40.2 本轮改动文件

- hub：`internal/httpapi/{user_rankings_cache.go,user_rankings_cache_test.go}`。
- docs：`docs/hub-hubcenter-runtime-performance-optimization-plan-2026-12-19-zh.md`。
- 说明：本轮未触碰工作区中与计划无关的并发改动；未修改生产配置、数据库 schema 或凭据；未 commit/push。
