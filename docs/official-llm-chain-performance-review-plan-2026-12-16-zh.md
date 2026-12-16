# MaClaw 官方服务链路性能评审与详细设计（GUI → Hub → HubCenter）

版本：v2（详细设计稿） 2026-12-16
基于：v1 评审计划 + 代码逐行复核
范围：官方 LLM 请求链路（/api/llm/v1/chat/completions、/responses，流式与非流式）、Hub 计费热路径、HubCenter 代理/鉴权/存储、流式网关。不含管理后台页面性能与模型内部推理优化。

## 0. 相对 v1 的代码复核修正

1. **SaveRegistry 不是整表重写，但仍然是重操作**：仓库路径下 grants / reservations / ledger 已分表（hub/internal/store/sqlite/llm_service_registry.go:16-22），事务内按差量更新行；但每次保存仍会：
   - 在进程级 llmCreditChargeMu + serviceRegistryMu 下执行（llm_credit_billing.go:1505-1546、1528-1545；llm_usage_buffer.go:570-574）；
   - 调用 SaveRegistry 前先在内存中 marshal 整份注册表配置文档（registry.go:614-638 → registryDocumentJSON）；
   - 事务内重新加载该租户全部 document、grants、reservations，执行 Normalize、syncGrants 全量 diff、syncReservations 全量 diff、appendLedger（llm_service_registry.go:147-211、583-859）；
   - 保存后通过 afterServiceRegistrySave 钩子清空运行时缓存（llm_runtime_cache.go:239-249）。
2. **结算在请求收尾同步发生**：enqueueLLMUsageRecordWithBilling 末尾直接调用 flushCreditChargesDetailed 处理当前这一笔（llm_usage_buffer.go:159-178、564-746），并非等 20 秒后台批处理；后台 accumulator 只兜底非请求作用域。因此一个付费请求至少有 **3 次 SaveRegistry**：预留成功、markLLMBillingReservationSent、收尾结算；流式时最后一块还要等扣费落定（llm_provider_handlers.go:3104-3112）。
3. **缓存失效后的重新加载非常重**：loadLLMServiceRegistryOnce 调用的 llmservice.LoadRegistry 会连 ledger 一起加载（llm_runtime_cache.go:192-217；registry.go:324-335），随后 TrimBillingLedgerForRegistry 必要时再次 SaveRegistry，最后还会 clone（llm_runtime_cache.go:189、326-359）。上一次保存刚把缓存删掉，下一次请求就要重走这条路径。
4. **HubCenter 报价是进程内一次性 token**：ProxyQuoteStore 绑定精确请求 JSON 的 sha256 摘要，Claim 即删除且不可复用（hubcenter/internal/llmservice/proxy.go:249-359）。后续的“合并派发”方案不能简单复用或放宽 quote，需要等价或更强的约束设计。
5. **HubCenter 热路径还有同步 SQLite 写**：UsageRecorderImpl.RecordUsage 同步 repo.Insert（stats.go:181-231）；完成时 recordProxyBillingAttempt 同步写 llm_proxy_billing_attempts（proxy.go:972-1011；store/sqlite/llm_repo.go:940-966）。
6. **HubCenter 上游 HTTP 客户端接近默认配置**：hubcenter/internal/app/llm_init.go:210-215 的 http.Client 只有裸 Transport（默认 MaxIdleConnsPerHost=2）与 Client.Timeout=180s；Client.Timeout 覆盖响应体读取，会截断长流，连接池对并发流也不够。
7. **Hub 侧运行时缓存缓存的是“完整注册表（含账本）”并逐请求 clone**，不是配置级快照；设计上必须拆开配置快照与动态账务状态。

## 1. 目标与非目标

### 目标（建议 SLO，Phase 0 基线后冻结）
| 指标 | 目标 |
|---|---|
| 官方流式请求 TTFT P95 | 较基线下降 30%~50%（消除 Hub 准入持久化等待 + 至少 1 个跨服务 RTT） |
| 同 P95 延迟下官方 LLM 吞吐 | 单 Hub 实例 ≥ 2x |
| Hub 准入路径 P95（鉴权后到派发前） | < 20ms，且对并发度不敏感 |
| 每付费官方请求热路径 SaveRegistry / 整份注册表读写 | 0 次 |
| 每（流式）用户请求 Hub→HubCenter HTTP 调用数 | 由 2 次（quote + completion）降为 1 次 |
| HubCenter 稳态每请求 hub 记录查库 | 0 次（缓存命中） |
| 流式网关每千 token CPU / 堆分配 | 下降 ≥ 50% |
| 计费不变量 | 不双扣、不漏扣、派发边界可恢复、账本幂等、对账零差异 |

### 非目标
- 不改变模型路由业务语义（WRR 同倍率池、失败切换、余额不足降 Ceiling、服务组别名等）。
- 不改变 GUI 使用的 OpenAI 兼容接口契约；不改变上游服务商协议。
- 不引入跨地域就近转发、不把账务迁到外部数据库（仍为本地 SQLite，除非后续专门评审）。

## 2. 现状链路与成本模型（复核后）

~~~
GUI (viewer token / API key)
  │ POST /api/llm/v1/chat/completions  (stream=true)
  ▼
Hub
  A 鉴权 authenticateLLMEndpointRequest            (API key: 查 key + 查/建系统用户)
  B 限流 + 下游并发槽位
  C 读 body + Unmarshal + 计费预留 reconcile
  D 载入并 clone service/provider 注册表（含账本）
  E 逐模型计费资格过滤 / 用户组链查询
  F prepareOfficialLLMRequestPricingQuote ──► HC POST /api/llm/v1/quotes   [RTT #1]
  G reserve 成功 → SaveRegistry #1（全局锁 + 清缓存）
  H markLLMBillingReservationSent → SaveRegistry #2（全局锁，缓存未命中重载 + 清缓存）
  I 流式首字保护 → ForwardStreamViaMaClawWithQuote ──► HC POST /chat/completions [RTT #2]
  │                                                   └─► 上游 SSE
  │   HC 逐事件解析/重写/Flush（先缓冲到首个业务事件，支持换供应商）
  │   Hub 再逐事件解析/重写/Flush（保留尾块等待扣费）
  J 收尾 enqueueLLMUsageRecordWithBilling
      → flushCreditChargesDetailed → SaveRegistry #3（全局锁，再次重载/清缓存）
      → RecordSettlement (llm_billing_ledger INSERT OR IGNORE) + outbox
      → persistLLMUsageRecords + proxy billing attempt (HC侧同步 INSERT)
~~~

单请求准入阶段的关键事实（全部有代码依据，见第 8 节索引）：
- 一个付费官方请求在进入上游前至少：2 次 Hub→HubCenter HTTPS 往返 + 3 次带全局锁的注册表保存；加上后续请求因缓存被清空产生的完整注册表（含 ledger）重载/解析。
- 余额偏紧触发 fitOfficialForwardToBalance 时最多再多 1~2 次 quote 往返（llm_credit_billing.go:393-489）；降级 tier 或 400 兼容重试会再次 refit/quote（llm_provider_handlers.go:2766-2860、4721-4774）。

## 3. 评审发现（按优先级，含证据）

### F1 [P0] Hub 计费热路径与整份注册表/账本耦合
- 预留、sent 标记、结算三处都走与整份注册表相同的进程级锁与持久化路径（llm_credit_billing.go:1393-1423、1505-1549；llm_usage_buffer.go:564-577）；结算对请求同步执行（llm_usage_buffer.go:159-178）。
- SaveRegistry 每次在事务里重读全部 document/grants/reservations 并 normalize + 全量 diff（sqlite/llm_service_registry.go:147-211），配置文档每次重新 marshal（registry.go:614-638）。
- 每次保存都会清空运行时缓存（llm_runtime_cache.go:239-249），下一次请求的加载路径含完整 ledger、可能触发再次保存（llm_runtime_cache.go:192-217）。
- 结论：无论 HubCenter 如何扩容，Hub 进程内已形成“单写者 + 全量加载/序列化”的串行瓶颈；并发请求在准入处排队，TTFT 包含 SQLite 写与解析。

### F2 [P0] 每请求串行 quote 往返与多重再报价
- 准入报价（llm_credit_billing.go:312-358）、fit 再报价（:393-489）、tier/兼容重试再报价（llm_provider_handlers.go:4721-4774、2766-2860），全部发生在首个上游 token 之前。
- Quote 端点自身是完整路由准备（proxy_handler.go:132-228）：同样做鉴权、读注册表、匹配服务组/模型、授权与绑节点检查，并写入进程内 quote store；HubCenter QPS 与 CPU 近似翻倍。
- 报价失败在准入阶段被静默忽略（:333-338），但派发阶段仍会重试报价，错误语义与延迟抖动不一致。

### F3 [P0/P1] HubCenter 每请求查库鉴权与写锁内注册表刷新
- RequireHubMachine → VerifyHubSecret → hubs.GetByID 每请求一次查库（hubcenter/internal/httpapi/llm_routes.go:182-204；hubcenter/internal/hubs/service.go:422-454）；quote + completion 为 2 次，重试更多。
- Service.LoadRegistry 30s TTL，过期后在互斥锁内同步 Get + 整份 JSON Unmarshal（hubcenter/internal/llmservice/registry.go:87-135）；过期瞬间所有并发请求排队，无 singleflight、无陈旧读。
- TryBind/节点绑定失败时 fail-open（app/llm_init.go:217-226），与本性能设计无关但属 HA 一致性风险，建议单独评估。

### F4 [P1] 两层 SSE 逐事件解析/重写/Flush
- HubCenter：逐行 Scanner、事件拼装、JSON 处理、逐事件 Flush（hubcenter/internal/llmservice/proxy.go:2097-2271）；提交前缓冲以支持换供应商（正确性要求，需保留其语义）。
- Hub：再次 Scanner 解析、事件拼接、rewriteOpenAIStreamLine、每次 Write 后 Flush（llm_provider_handlers.go:3056-3134、2982-3006）。
- 影响：网关 CPU/分配随 token 事件数线性增长；单事件多一跳网络/调度抖动。

### F5 [P1] Hub 热路径重复计算与分配
- 逐请求 clone 注册表快照（llm_runtime_cache.go:310-359）；入口 body 读+Unmarshal 后再多次 Marshal（llm_credit_billing.go:326-332；llm_provider_handlers.go:2767、4727）；HubCenter 再解析一次（proxy_handler.go:149-158）。
- 结算中再次 ResolveUserGroupChain（llm_credit_billing.go:2330-2335）；API key 路径每请求 ensureHubSystemLLMUser 查用户表（llm_endpoint_api_keys.go:160-217）。
- 官方对账 reconcilePendingOfficialBillingReservations 在请求线程执行（llm_provider_handlers.go:1591；llm_credit_billing.go:1759-1770），有 sent 记录时会在首字前引入对账 RTT。

### F6 [P1] HubCenter 热路径同步写与上游连接池
- UsageRecorderImpl.RecordUsage 同步 repo.Insert（stats.go:181-231），proxy billing attempt 同步 INSERT OR IGNORE（llm_repo.go:940-966），每个完成请求至少 2 次 SQLite 写（与写入锁竞争）。
- 上游 HTTPClient 为裸 Transport（默认 MaxIdleConnsPerHost=2）、Timeout=180s（llm_init.go:210-215）：高并发到同一上游域名时连接复用不足；长流超过 180s 会被客户端超时截断（若未另行处理流式上下文）。

### F7 [P2] 观测与压测基线缺失
- Hub/HubCenter 已有 127.0.0.1:6060 pprof（hub/cmd/hub/main.go:138-150），但无统一分阶段耗时字段/指标与可重复压测套件；优化收益无法量化。

## 4. 详细设计

### 4.1 设计原则
1. **配置与账务分离**：配置快照只读、按事件/版本失效；余额、预留、账本是窄行事务，不进配置缓存。
2. **请求路径 O(1) 行写**：每次数据库操作只涉及本次请求的 1~数行，不加载整份注册表/账本。
3. **安全语义不变**：预留持久化 → sent 标记持久化 → 上游派发；幂等键在数据库层；不因性能放宽条目一致性。
4. **单次跨服务派发**：普通路径不再先 quote 后 forward；用签名定价快照 + 版本校验取代逐请求 quote，且 fail-closed。
5. **可观测优先**：任何改动都可由分阶段计时与压测结果验证；按能力协商与开关灰度上线。

### 4.2 Hub 账务独立化（Phase 1）

#### 4.2.1 数据模型：复用并收口现有关系表
已存在（hub/internal/store/sqlite/migrations.go:363-456）：llm_service_grants、llm_service_grant_usage_events、llm_service_billing_reservations、llm_service_billing_ledger、llm_service_registry_imports；另有 llm_billing_ledger、llm_billing_outbox（llm_billing_ledger.go:19-134）与 llm_usage_records。

设计决策：
- **账本单一权威**：把 llm_billing_ledger 作为唯一不可变结算事实表（已有 (tenant_id, request_id) 唯一性与 INSERT OR IGNORE 幂等语义，RecordSettlement 可用）；llm_service_billing_ledger 在过渡期保留为展示/兼容投影，热路径不再写入；后台投影任务从 llm_billing_ledger 回填，最后下线投影读。需要同步修改 Usage Stats/管理端读取路径（读 llm_billing_ledger 或兼容视图）。
- **预留表新增/显式索引**：
  - llm_service_billing_reservations 增加唯一部分索引：UNIQUE(tenant_id, lower(request_id)) WHERE status = ''（活动预留唯一；终态 usage_unresolved 可并存，符合现有“重试可建新 hold”的语义）。
  - 预留扫描索引：(tenant_id, email, status, expires_at)；对账扫描索引：(tenant_id, sent_at, status) WHERE sent_at <> '' AND status = ''。
  - llm_service_grants 增加 (tenant_id, email) / (tenant_id, user_id) 索引（若现有查询以全表/租户扫描为主）。上线前对存量重复/空 request_id 行做清理脚本与校验。
- **不再把余额字段仅当配置缓存一部分读取**：余额/用量动态值以 grants 行为准，读取路径按用户窄查询或内存增量投影（见 4.2.2）。

#### 4.2.2 新仓储接口（窄事务）

~~~go
// hub/internal/store/llm_service_registry.go 扩展（示意）
type LLMBillingRepository interface {
    // 预留：短事务内读该用户 grants + live reservations，按现有纯函数规则计算可用额度，
    // 插入 reservation，返回实际冻结额度；request_id 重放返回原结果。
    ReserveBilling(ctx context.Context, tenantID string, in BillingReserveInput) (BillingReserveResult, error)

    // 派发边界：单行 UPDATE sent_at / provider_id / multipliers（WHERE status='' 且 sent_at 为空），
    // 不再读写注册表文档与其他表。
    MarkReservationSent(ctx context.Context, tenantID, requestID string, detail BillingSentDetail, now time.Time) error

    // 结算：一个短事务内完成
    //   INSERT OR IGNORE llm_billing_ledger（幂等）
    //   UPDATE 相关 grant 的 credits_used / period_usage / usage_events（仅本次命中的 grant 行）
    //   UPDATE/DELETE 本请求 reservation
    //   INSERT OR IGNORE llm_billing_outbox（Finalized / DebtRaised）
    // 若 ledger 行已存在：读取并返回既有 deducted（重放/修复语义）。
    SettleBilling(ctx context.Context, tenantID string, in BillingSettlement) (BillingSettleResult, error)

    // 释放未派发预留 / 标记 lost-response 为 usage_unresolved：单行 UPDATE/DELETE。
    ReleaseReservation(ctx, tenantID, requestID, reason, now) error
    MarkReservationUsageUnresolved(ctx, tenantID, requestID, now) error

    // 准入与对账所需的窄读：该用户 grants + live reservations + 按需的 ledger 存在性点查。
    LoadUserBillingState(ctx context.Context, tenantID string, account BillingAccountRef) (UserBillingState, error)
}
~~~

实现要点：
- 新增 SQLite 实现（新文件 hub/internal/store/sqlite/llm_billing_rows.go），沿用 beginImmediate + busy retry（sqlite/busy.go 已有机制）；所有函数单事务、短事务，事务内不做 JSON 大文档序列化。
- ReserveBilling：事务内从 llm_service_grants 读取该用户/邮箱命中的 grants（通常个位数行）与活动 reservations，构造轻量视图复用 llmservice 现有纯计算函数（availableCreditsForServiceGroups、billingEligibilityForServiceGroups、new-user-limit voucher 规则等）；为保持行为一致，实现时优先抽出纯函数避免复制业务判断。若某些规则跨用户共享（卡片/系统免费/limits 元数据），这些静态元数据来自配置快照（4.2.3），动态数值只查这几张表。
- 锁策略：
  - 去掉请求路径的 llmCreditChargeMu 与 LockServiceRegistryMutation；改为按 tenant 分片的进程内互斥（或在同一 SQLite 写事务/单写者 goroutine 上串行），避免无谓排队；多进程同时写同一 SQLite 的场景由 DB 写锁与唯一索引兜底。
  - 写事务仅包含 1~几行变更，目标 P99 事务耗时 < 5ms；若压测显示单写连接饱和，再把 usage/outbox/非关键投影写入批量化，但 reserve/sent/ledger 必须保持请求内持久化。
- 崩溃恢复窗口：
  | 崩溃点 | 恢复 |
  |---|---|
  | Reserve 后、MarkSent 前 | 过期清理释放 hold（现有 prune 语义），无上游副作用 |
  | MarkSent 后、收到响应前 | 后台对账扫描 sent 且未结算行，调 HubCenter billing-attempts / 对账接口（现有逻辑改为窄读扫描） |
  | 结算事务中 | 单事务原子；重放靠 ledger 唯一键 INSERT OR IGNORE 幂等 |
  | 结算后、usage 镜像/outbox 重试 | 镜像用幂等 INSERT（ExecuteRecord / outbox 唯一键）修复；不重复扣费 |
- 请求收尾：SettleBilling 同步执行（保持尾块等待扣费落定的反逃费语义），但只是一次窄事务，不再清空任何配置缓存；流式尾块延迟 = 一次窄事务 + 一次批量 usage/attempt flush（见 4.4）。

#### 4.2.3 配置快照与动态状态拆分
- 运行时缓存改为两类：
  1) **ConfigSnapshot**（不可变）：服务组、模型、路由、授权绑定、卡/券元数据、分组倍率等，来自 LoadServiceRegistry（不加载 ledger）。按 tenant 发布 atomic 指针 + generation；读路径直接返回指针（不 clone）；仅在配置/授权相关写入（发卡、绑定、模型路由、系统免费配置等）后失效。可保留 60s 保守 TTL 兜底。
  2) **动态账务**：余额、预留、用量只通过窄查询/内存增量投影获得，不放进 ConfigSnapshot。
- Provider 注册表快照同样用不可变指针；clone 只发生在构建/更新时（替换当前 cloneLLMProviderRegistry 每请求调用）。
- 删除 loadLLMServiceRegistryOnce 中的 TrimBillingLedgerForRegistry 落库副作用与 PromoteQueuedMeteredGrants 请求路径保存；改为后台维护任务（按租户低频），并去掉 LoadRegistry 携带全量 ledger 的热路径读取。
- 保留 SaveRegistry 旧路径用于未迁移的配置写入；新增能力开关（如系统设置/环境变量 llm_billing_row_mode）控制账务走窄表还是旧 SaveRegistry，用于灰度与回滚。双写期间以窄表为准，旧路径读取需兼容（过渡期可由后台投影同步）。

#### 4.2.4 改动文件与函数（Phase 1 清单）
- hub/internal/httpapi/llm_credit_billing.go：
  - 预留（:1393-1423 附近）替换为 repo.ReserveBilling（先保留业务纯函数计算，repo 只落行）；
  - markLLMBillingReservationSent（:1505-1549）替换为 repo.MarkReservationSent；
  - flushCreditChargesDetailed（:564-746）请求路径替换为 repo.SettleBilling + 批量 usage/outbox；
  - releaseUnsettledLLMBillingReservation / releaseKnownUnbilledLLMBillingReservation / markReconciledNotFoundBillingReservation（:1434-1595）替换为单行接口；
  - reconcilePendingOfficialBillingReservations（:1759-1770）从请求路径移除，改为后台循环 + 窄读扫描。
- hub/internal/httpapi/llm_runtime_cache.go：拆分配置快照缓存与 provider 快照；移除每请求 clone 与加载 ledger 路径。
- hub/internal/llmservice/registry.go：账本权威切换的兼容读取；保留纯函数。
- hub/internal/store/llm_service_registry.go + sqlite/llm_service_registry.go、llm_billing_ledger.go：新增接口与实现、迁移索引。
- 测试：现有 billing/service/registry 测试套件全部保留，新增并发预留不超卖、重复结算幂等、三处崩溃窗口恢复、双模式开关对照。

### 4.3 签名定价快照与单次派发（Phase 3，结构性收益）

#### 4.3.1 目标流程
~~~
Hub 启动/定期：GET /api/llm/v1/pricing-snapshot（带 hub 凭据）或心跳响应携带版本号
  → 校验 HMAC 签名、缓存不可变快照（版本 version、valid_until、按 tenant/group/model 的路由与价格）

用户请求到达 Hub：
  1) 鉴权/限流/配置快照（无全局锁）
  2) 本地按快照选择候选（保持现有 WRR/同倍率池/优先级/健康过滤策略，或按快照路由集合计算上限）
  3) 本地计算 worst-case 预留（取快照候选路由最高价；余额不足本地降输出上限，不再 requote）
  4) repo.ReserveBilling 持久化 hold（窄事务）
  5) repo.MarkReservationSent 持久化 sent 边界（窄事务）
  6) 单次 POST /api/llm/v1/chat/completions，带：
     X-Hub-ID / Authorization / X-Tenant-ID / X-MaClaw-Request-ID
     X-MaClaw-Pricing-Version: <version>
  7) HubCenter：
     鉴权（命中缓存）→ 读当前定价状态计算/比对版本
     若版本不一致或已过期 → 409 PRICING_STALE（不派发、不扣费）
     若租户绑定其他节点 → 409 TENANT_BOUND_TO_NODE（现状）
     校验快照内该模型存在等价路由/价格 → 选路（健康/WRR）→ 直接派发上游
     流式按现有语义透传；响应/trailer 携带最终计费事实证明（现有 TokenPricingSnapshot）
  8) Hub 收尾：repo.SettleBilling 窄事务结算；若收到 409 PRICING_STALE：
     刷新快照，重算预留（释放旧 hold/更新 reservation）后仅重试一次；仍失败按现有错误返回
~~~

#### 4.3.2 快照协议定义（新）
- 端点：GET /api/llm/v1/pricing-snapshot，RequireHubMachine 鉴权。
  - 请求参数：可选 tenant_id / service_group_id / model 过滤，或返回该 hub 关联租户的官方路由快照；建议按租户分片缓存与返回，避免大响应。
  - 响应字段（JSON）：
    - version：内容版本号（对规范化后的官方路由/定价状态做 SHA-256，可由 HA 同步后的确定性状态算出，不依赖节点本地时间），任何影响计费/路由的配置变更或时段价切换都会改变版本；
    - issued_at、valid_until：valid_until 取下一时段价边界与 now+30s 的较早者；
    - routes[]：tenant_id、service_group_id、logical_model、client_model 别名、provider_id（含 token-bank member 逻辑 ID）、upstream_model、billing_mode、pricing（ResolvedTokenPricing）、pricing_source、provider_multiplier、capability_multiplier、capacity/stream capability、权重/优先级/健康策略参数或等效分组标识；
    - signature：HMAC-SHA256(canonical_bytes, key=HKDF(hub_secret 或 cluster_secret, "pricing-snapshot"))，绑定 hub_id；Hub 只做完整性校验，HubCenter 决策仍以自身状态为准。
- 版本一致性：
  - HubCenter 收到 X-MaClaw-Pricing-Version 后，与当前实时官方定价状态版本比较（只比较版本，不信任 Hub 传来的价格）；一致才允许按该快照对应的路由集合与价格派发；不一致返回 409 + 当前 version（可同时返回紧凑快照或让 Hub 重新 GET），Hub 刷新后只重试一次。
  - 时段价在 valid_until 边界改变版本；Hub 必须在本地也用 valid_until 限制快照可用性。
  - HA：版本来自待复制/已同步的数据状态；节点落后导致版本不一致时自然落到 409 刷新（fail-closed），不会按错误价格派发。
- 兼容与协商：
  - 上线顺序：先发布支持 snapshot 端点与版本头的 HubCenter；Hub 启动探测（快照 GET 成功且签名可验）才启用 snapshot 模式，否则走现有 quote+forward；探测结果缓存，404 时指数退避重探。
  - 旧 Hub 永远走 legacy；保留 /api/llm/v1/quotes 与 quote store。
  - 开关：Hub 侧 llm_pricing_snapshot_mode=off|shadow|on；shadow 仅拉取/校验快照并记录与 quote 结果的差异不改流程。

#### 4.3.3 预留与结算语义保持
- 现有 quote 的作用：冻结路线/价格用于准入预留与 digest 绑定防替换正文；snapshot 模式以「版本绑定 + 路由/价格集合约束 + HubCenter 版本比对」等价实现：
  - 版本绑定保证价格未被篡改/过期；
  - HubCenter 选路限制在快照对应版本的路由集合内（逻辑模型到 provider/member 集合）；正文不再需要 digest token 绑定，因为价格约束不是对某一次 token 承诺，而是对当前版本价格表的实时校验；若担心 Hub 先拿快照后价格表未变但选路漂移，HubCenter 仍只按自身实时状态计费并回传最终计费事实，Hub 准入按快照同版本价格上限预留，实际结算以最终事实为准（与现有 failover 后按实际 provider 计费一致）。
  - 余额不足：Hub 本地用快照价格计算输出上限并改写 body（现有 applyLLMQuoteOutputCeiling / fitLLMQuoteToAvailableBalance 的本地部分），不再发 requote HTTP；需要确保改写后快照版本仍有效（改写输出上限不涉及价格表）。
  - 若快照中模型/路由已不存在（配置变更未及时同步导致 409/404），回退 legacy quote 一次或按现有无可用路由错误返回。
- 失败路径预算：snapshot 请求本身只剩 1 次 Hub→HubCenter 调用；409 刷新重试最多 1 次；其余失败直接返回，不在首字前无界重试。

#### 4.3.4 替代方案与否决理由
- 预取 quote（发请求前先要 quote）：仍是一次 RTT 且与请求体强绑定，无法在生成请求体前完成；拒绝。
- 放宽 quote token（多次复用、跨请求复用）：破坏单次承诺与防篡改语义；拒绝。
- 把 HubCenter 路由表内嵌到 Hub 并完全本地计价后不再向 HubCenter 校验：价格/路由漂移风险不可控；本设计保留版本校验（fail-closed）并由 HubCenter 最终定价。

### 4.4 HubCenter 读路径、鉴权缓存与写入批量化（Phase 2）

#### 4.4.1 Hub 凭据验证缓存
- 在 hubcenter/internal/hubs.Service 内新增 cache：
  - key: hubID；value: {secretHash, disabled, status, loadedAt, generation}；分片 map + LRU（4096 条）+ TTL 30s；
  - VerifyHubSecret：命中则常量时间比较 hash 并检查 disabled；未命中走 GetByID 并回填（singleflight 合并同 hubID 并发 miss）；
  - 失效钩子：hub 更新/禁用/删除/密钥轮换、HA 应用变更事件处调用 InvalidateHubAuth(hubID)；TTL 作为兜底，把禁用生效时延限制在 ≤30s（如需更严格可缩短到 5~10s）；
  - 负结果不缓存或仅 1s，避免暴力尝试穿透；指标记录命中率、miss 加载耗时、失效次数。
- 效果：每个 Hub 请求省一次 SQLite 查询；Phase 3 后每请求本来就只剩 1 次 HubCenter 调用。

#### 4.4.2 注册表不可变快照
- hubcenter/internal/llmservice.Service 改为 atomic.Pointer[Registry] + generation + loadedAt + refresh singleflight：
  - LoadRegistry 读路径永远只做原子读取与 TTL 检查；过期时返回旧快照并触发后台 singleflight 刷新（最多陈旧 2×TTL；从未加载过才同步阻塞加载一次）。
  - SaveRegistry 先持久化，再构建并原子替换新快照（generation+1）；读路径不持锁。
  - 消除 30s 周期性写锁内 Get+JSON 解析毛刺；quote 与 completion 共享同一快照。

#### 4.4.3 热路径同步写合并
- 现状：每请求 completion 收尾同步 RecordUsage INSERT + recordProxyBillingAttempt INSERT（两层 SQLite 写）。
- 设计：HubCenter 进程内新增 BillingWriteBatcher：
  - 请求路径只入队两条记录（usage record + billing attempt）并拿到完成 future；
  - 单 goroutine 每批最多 64 条或 2~5ms 合并的事务写入（usage 批 + attempts 批同一事务），减少 fsync/锁次数；队列有界（如 4096），满时回退同步写并打点；
  - 关于尾块：流式在写最终 [DONE]/trailer 前等待本请求 future（确保 attempts 已持久化，维持“最终 trailer 丢失仍可查询 billing-attempts”的恢复语义）；非流式在写响应前等待；批内 amortize 后尾延迟增加趋近 0~数毫秒，吞吐提升；
  - HA usage 同步 sink 仅在 Insert 成功后触发（保持顺序），批量提交后按序回调。
- 若评测显示等待 future 对 P95 有可见影响，可把 attempt/usage 改为“先入队、尾块不等待，仅依赖 trailer 结算 + 后台重试”；需计费正确性评审确认后开启。

#### 4.4.4 上游 HTTP 客户端
- HubCenter→上游 provider 使用共享 Transport 池（不要用裸默认值和全局限时）：
  - MaxIdleConns >= 512，MaxIdleConnsPerHost >= 64（按峰值并发调），IdleConnTimeout 90s，TLSHandshakeTimeout 10s，ForceAttemptHTTP2=true（上游支持时）；
  - 对流式 SSE 设置 DisableCompression=true（避免 Go Transport 透明 gzip 缓冲影响首字/流式）并显式 Accept: text/event-stream；
  - 不设置 http.Client.Timeout 覆盖整个流：头部等待用 Transport.ResponseHeaderTimeout（如 60~120s）或请求级 context；流式读用 body idle timeout 看门狗（现有 keepalive/首字超时机制），非流式保留整体超时。
- Hub→HubCenter 已经是 NewHubHTTPClient（corelib/remote/tls.go:141-167：MaxIdleConnsPerHost 32、ForceAttemptHTTP2；建议按并发提高到 ≥64 并核对 HTTP/2 流上限）。

### 4.5 Hub 请求热路径瘦身（Phase 1/4）
- 配置快照共享只读引用；请求体保持 []byte，至多解析一次；为每个候选路由缓存已序列化 payload（quote 阶段生成的 body 若未改写直接复用；兼容重试仅在 body 变化时重新 Marshal）。
- 静态授权缓存：key = tenant + user/email + configGeneration；缓存 AuthorizedModels、用户组链、service group 静态绑定；TTL 30~60s + 配置/授权事件失效；余额/预留状态不进缓存，仍走 4.2 窄查询。
- API key 与系统用户缓存：key hash→principal、tenant→sys_user 缓存 TTL 30s，减少每请求 GetByTenantEmail/GetByID；用户禁用/改密事件失效。
- reconcile 移入后台循环（按 sent reservations 索引扫描，每 N 秒/按租户）；请求线程只读一个内存/窄表标记决定是否顺带触发，不阻塞首字。
- 结算/usage records：用量记录写入走批量缓冲队列（现有 persistLLMUsageRecords 可按需异步/批量，保证失败重试与 outbox）；不再阻塞尾块等待（若评审确认允许）。

### 4.6 流式网关快路径（Phase 4）

#### 4.6.1 设计
- 共用 SSE 事件扫描器（新内部包，如 corelib/ssefast 或各自实现 + 统一测试向量）：
  - 基于 []byte 扫描空行切分事件；保留行结构、注释行、多 data 行、CRLF/LF；
  - 仅当事件字节包含需要处理的键（"usage"、"model"、"finish_reason"、"error" 或 responseModel 需改写）时做 JSON 解析/改写；否则原样写出；
  - 复用缓冲（sync.Pool / 每连接固定缓冲），避免逐事件 bytes.Buffer、string 拼接与 line 拷贝。
- Flush 策略：
  - HubCenter：保持“首个业务事件提交前缓冲（failover buffer）”语义；提交后每次从上游 Read 得到的多事件合并为一次 Write + 一次 Flush（若只含一个事件则立即 Flush，不增加 TTFT）；心跳仅在上游静默时发送。
  - Hub：保留首行失败切换保护与尾块扣费等待；中间态透传，按读取批次合并 Flush；keepalive 与业务写继续共享串行化写锁。
- 正确性用例（golden fixtures）：text deltas、reasoning_content、tool_calls 分片、多 data 行、注释行、usage 事件、[DONE]、上游中途断开、上游返回非 SSE 的 JSON 回退、400 降级重试、超时切换供应商、长流超 180s。

#### 4.6.2 验收
- 压测下每千 token 的网关 CPU 与 alloc/op 降低 ≥ 50%，TTFT 不劣化；尾块不晚于基线。

### 4.7 观测、指标与压测（Phase 0）
- 结构化计时字段（日志/指标），request_id 贯穿 Hub→HubCenter：
  - Hub：hub_auth_ms、hub_admission_ms、hub_quote_ms、hub_billing_reserve_ms、hub_billing_sent_ms、hub_forward_wait_ms、hub_first_token_ms、hub_tail_settle_ms；
  - HubCenter：hc_auth_ms、hc_registry_ms、hc_route_ms、hc_upstream_first_token_ms、hc_write_batch_ms；
  - 计数/直方图：quote_total{result}、pricing_stale_total、auth_cache_hit、snapshot_version、sqlite_busy_retries、settle_batch_size。
- 压测套件（建议 scripts/official_llm_loadtest/）：mock 上游（可配 TTFB、token 间隔、错误率、SSE 格式、超长流）+ 拓扑脚本（Hub→HubCenter 单节点/双节点 HA→mock）；场景：
  1) 10/50/200 并发流式请求，固定输出长度；
  2) 非流式 RPS 阶梯；
  3) 余额恰好的 requote 路径；
  4) HubCenter 绑节点重定向与上游 failover；
  5) 长时间流（>180s）与客户端中断。
  输出 JSON 报告（TTFT/端到端 P50/P95/P99、吞吐、错误率、CPU/RSS、alloc、SQLite 事务耗时），作为每阶段回归门槛。
- 复用 pprof 采集 CPU/mutex/block profile；开启 SQLite busy 日志与计数。

## 5. 实施路线与任务拆分

| 阶段 | 任务 | 交付/开关 | 依赖 | 估算 |
|---|---|---|---|---|
| P0 基线 | 压测套件 + mock 上游 + 分阶段计时埋点 | 基线报告 | 无 | 1~2 人日 |
| P1 账务独立 | 1.1 新仓储接口 + SQLite 窄事务实现 + 索引/迁移（4.2.1/4.2.2）<br>1.2 预留/sent/结算/释放/对账接入窄接口，去请求路径全局锁<br>1.3 拆分配置快照与动态账务，去逐请求 clone/ledger 加载<br>1.4 旧路径保留开关与双写/回滚<br>1.5 并发/幂等/崩溃注入/对账测试 | llm_billing_row_mode=off/on；默认先灰度 | P0 | 5~8 人日 |
| P2 HubCenter 读路径与 I/O | 2.1 hub 凭据缓存（失效钩子+TTL）<br>2.2 注册表原子快照 + singleflight 刷新<br>2.3 上游 Transport 池化/去掉 180s 流超时<br>2.4 usage+attempt 批量写入与尾块 future | 配置开关/灰度 | 可与 P1 并行 | 3~5 人日 |
| P3 定价快照单次派发 | 3.1 快照协议与签名/版本设计评审定稿<br>3.2 HubCenter 快照端点、版本校验、409 语义<br>3.3 Hub 快照拉取/缓存/验签、本地预留与一次重试<br>3.4 能力协商、shadow、legacy 回退与滚动升级演练 | llm_pricing_snapshot_mode=off/shadow/on | P1（本地预留）、P2（版本共享/缓存） | 1~2 周 |
| P4 流式与请求瘦身 | 4.1 SSE 快速扫描/透传/合并 Flush（两层）<br>4.2 静态授权/API key 缓存、请求体复用、对账后台化<br>4.3 golden SSE 与长流测试 | 开关按模块 | P1 | 3~5 人日 |
| P5 收口与容量 | 5.1 网关/nginx SSE 不缓冲、超时、连接复用核查<br>5.2 GUI→Hub 客户端复用/重试退避核查（遵守 Retry-After）<br>5.3 灰度发布、告警、容量建议 | 上线报告 | P1~P4 | 2~3 人日 |

上线顺序建议：先 P0 → P1（计费主矛盾，独立可回滚）→ P2（HubCenter 缓存与连接池，低风险高收益）→ P3（结构性，必须按能力协商滚动）→ P4 → P5。

## 6. 测试与验收

### 6.1 验收指标（基线后冻结数值）
- Hub 准入到派发前 P95 < 20ms；热路径 SaveRegistry 次数 = 0；两把全局锁不再出现在请求准入/sent/结算路径（block/mutex profile 验证）。
- 官方付费请求标准路径 Hub→HubCenter 调用次数 = 1；quote 仅存在于 legacy/快照不可用时；409 重试 ≤ 1。
- HubCenter 稳态鉴权查库/请求 = 0；注册表 30s 周期尾延迟毛刺消除（P99.9 收敛）。
- 固定并发流式吞吐 ≥ 2x；每千 token 网关 CPU/alloc ≥ -50%；TTFT P95 减少 ≥ 1 跨服务 RTT + Hub 持久化等待。
- 计费不变量全部通过：并发不超卖、重复请求幂等、结算失败可重试、sent 丢失响应可对账、双模式结果一致。

### 6.2 测试清单
- 单元/集成：仓储窄事务（SQLite 真实临时库），双写模式切换，字段/索引迁移；HubCenter 缓存命中/失效/TTL；快照签名、版本不一致 409、409 后单次重试；SSE golden 向量。
- 并发与竞态：-race；同用户 N 并发请求余额不超卖；重复 request_id 并发结算只扣一次；管理员改配置与请求并发（快照替换无数据竞争）。
- 崩溃注入：在 reserve/sent/settle/outbox 各步之间模拟进程终止并重启，验证恢复与对账。
- 兼容矩阵：旧 Hub+新 HC、新 Hub+旧 HC、混合 HA 节点（版本不一致 → 409 刷新，不按错价派发）。
- 性能回归：第 4.7 节压测场景全部作为门槛；记录与上一阶段差异。

## 7. 风险、回滚与待确认

### 风险与缓解
- 计费正确性是安全边界：P1 与 P3 必须先过计费设计评审；任何“异步/合并”改动保留同步持久化的派发边界与幂等账本；旧 SaveRegistry 路径保留开关与离线对账脚本。
- SQLite 单写者：P1 后每付费请求约 3 个小写事务（reserve INSERT、sent UPDATE、settle 事务）+ 批量 usage/outbox。若压测显示写连接饱和，再评估按租户分组提交/单写者队列或把非关键投影移出同步路径；不得为吞吐取消 sent/ledger 的持久化。
- 快照签名密钥：需确定使用 hub secret 派生还是 cluster secret；轮换策略与旧快照失效；响应不得包含 provider 密钥。
- HA 版本一致性：version 必须由待同步/已同步的确定性状态计算；落后节点必须导致 409 刷新而不是错误计价。
- 兼容性：P3 依赖新 HubCenter 能力探测；旧 HubCenter 404 时永远回退 legacy；回滚只需关闭 Hub 侧开关（HubCenter 新端点保留不影响旧流程）。

### 待确认问题（评审输入）
1. 结算账本单一权威选择 llm_billing_ledger 后，哪些后台/统计查询仍直接读 llm_service_billing_ledger / 注册表内存视图？需要切换清单与双读期长度。
2. Hub 是否存在多进程共享同一 SQLite 的部署形态（决定锁与恢复设计边界）。
3. 流式上游典型最长持续时间与各区域网络 RTT 基线，用于确定 ResponseHeaderTimeout/首字超时预算。
4. P3 快照分发方式：拉取端点 + 定时刷新，还是随现有 hub heartbeat/sync 响应附带版本号与快照？需要与 HA 同步设计对齐。
5. HubCenter 的 usage+billing attempt 批写等待策略（尾块前等待 vs 仅靠 trailer + 后台修复）需计费/审计确认。

## 8. 代码位置索引（复核后）
- Hub 入口/流式：hub/internal/httpapi/llm_provider_handlers.go（1399-1820、2620-2870、2918-3134、4530+、4721-4774、5691-5716）
- Hub 计费：hub/internal/httpapi/llm_credit_billing.go（312-489、1393-1423、1434-1595、1759-1770、2300-2410）；llm_usage_buffer.go（60-67、84-178、559-807）
- Hub 缓存：hub/internal/httpapi/llm_runtime_cache.go（19-26、76-158、160-249、310-359）
- Hub 注册表/仓储：hub/internal/llmservice/registry.go（324-432、504-638）；hub/internal/store/llm_service_registry.go（72-300）；hub/internal/store/sqlite/llm_service_registry.go（1-215、583-859、1034-1114）；llm_billing_ledger.go（1-160）
- Hub 预留状态机：hub/internal/llmservice/service.go（3087-3265）
- Hub→HubCenter 客户端：hub/internal/llmservice/maclaw_builtin.go（418-560、660+）；hub/internal/httpapi/maclaw_dispatch.go（57-182）；corelib/remote/tls.go（141-167）
- HubCenter 路由/鉴权：hubcenter/internal/httpapi/llm_routes.go（32-45、182-220）；hubcenter/internal/hubs/service.go（422-454）
- HubCenter 代理/报价/流式：hubcenter/internal/llmservice/proxy_handler.go（27-111、129-228、294-360）；proxy.go（249-359、470-540、960-1012、1263-1275、2097-2271）；registry.go（87-169）；stats.go（181-231）
- HubCenter 启动/客户端：hubcenter/internal/app/llm_init.go（190-228）；hubcenter/internal/store/sqlite/llm_repo.go（940-966）
- 既有文档：docs/hub-hubcenter-performance-2026-12-09.md、docs/hub-sqlite-performance-optimization-plan.md、docs/response-latency-optimization.md、docs/design/llm-prompt-cache-service-improvement-zh.md
