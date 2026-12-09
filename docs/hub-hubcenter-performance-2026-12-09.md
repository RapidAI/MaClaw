# hub / hubcenter 用户信息加载慢：定位、修复与上线（2026-12-09）

## 结论

管理后台「用户管理」加载慢的根因在 hub 侧，不是 hubcenter：用户列表接口
对**每个用户**重新读取并解析一次 2 MB 的服务注册表 JSON，224 个用户就是
224 次整行读取 + 解析。修复后同一接口从「每用户一次」降为「每租户一次」，
生产实测 **0.39 ~ 0.44 s**。

## 根因与修复

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| 1 | hub/internal/httpapi/management_handlers.go | ListUsersHandler 在用户循环内调用未缓存的 ResolveServiceStatusForUserID → 每用户读+解析 2 MB 注册表 | 按租户加载一次注册表并复用（loadCachedLLMServiceRegistry + ResolveStatusFromRegistryForUser）；加载失败不按租户缓存 |
| 2 | hub/internal/llmservice/service.go | normalizeBillingTimezone 每次 time.LoadLocation（Go 不缓存，约 41 µs/次） | 通过校验的 IANA 时区名进 sync.Map |
| 3 | hub/internal/httpapi/llm_usage_reports.go | 用量报表 40 MB blob 每 5 s 读缓存过期就整份重解析（820 ms） | flush 后发布不可变的「按用户用量快照」，读路径变成 map 查找；快照 5 分钟 TTL |
| 4 | hubcenter/internal/skillmarket/store.go | sm_users.email COLLATE NOCASE 查询全表扫描 | 补索引 idx_sm_users_email_nocase_created |
| 5 | hubcenter/internal/entry/route_snapshot.go | buildRouteSnapshotFromItems 对**每个邮箱**重新解析整份 hub capabilities JSON | 每 hub 只解析一次（hubCapabilities），查租户变成 map 查找 |
| 6 | hub/internal/llmservice/registry.go + hub/internal/store/sqlite/repositories_stub.go | 服务注册表「读→合并→写」不在一个事务里，进程外的写者能夹在中间把 token-bank grant 丢掉 | 新增 MutateSetting：读当前值 → 改 → 写回，一个事务（BEGIN IMMEDIATE + 忙重试） |

## 生产实测（hub.mypapers.top，224 个用户）

| 接口 | 修复后 | 备注 |
|---|---|---|
| GET /api/admin/users | 0.385 ~ 0.444 s（734 KB 响应） | 冷读（注册表缓存过期）0.52 s，热读 0.39 s |
| GET /api/admin/blocklist | 1 ms | |
| GET /api/admin/invites | 1 ~ 3 ms | |

修复前该接口每次页面加载要付 224 × (2 MB 读 + 解析) ≈ 30 s 量级的 CPU。

hubcenter 侧：capabilities 解析基准 **85 ms → 0.38 ms（221×）**；部署后
hubcenter CPU 3.27% → 1.53% 一个核，profile 里 tenantIDForHubEmail 消失。

load average：18 ~ 19（会话开始，含一个卡死的 python3）→ 5.1。

## 上线状态

- hub：@  hub.mypapers.top，PID 21108，version 12875 / commit a425365f-dirty，
  备份 @  maclaw-hub.bak-registry-transaction-20261209-201629
- hubcenter：@  hc-1（hub.mypapers.top:9388），PID 14000，healthz 200，
  备份 @  maclaw-hubcenter.bak-route-snapshot-parse-20261209-194051
- hubcenter 的 hc-2（hubs.maclaw.top）与 hc-3（hubs2.maclaw.top）在另外两台
  机器上，本次没有凭据，未滚动；混合版本集群是 HA 的常态，hub 心跳与
  路由快照都不受影响。

## 测试

新增 12 个用例（hub/httpapi 2、hub/llmservice 3、hub/store/sqlite 2、
hubcenter/skillmarket 2、hubcenter/entry 3），全部通过。受影响的四个包
（httpapi / llmservice / store-sqlite / center）回归通过。两处失败与本次
改动无关，均在干净树上同样失败：hub 的
TestMobileSearchWithoutABotRunnerAnswersTheAssistantItself（需要真实模型
服务，502）与 hubcenter 的两个 admin bundle 脚本顺序断言。

## 剩余项（未做，按收益/风险排序）

1. **token bank 反复解析 2 MB 注册表**：稳态下占 hub CPU 的 40%
   （每 30 s 一轮，每轮约 16 次读+解析）。要降本得让 token bank 复用已加载
   的注册表，或把 billing_ledger（占注册表 88% 体积：2000 条 = 1.8 MB）从
   注册表里搬走——账本已经在 llm_billing_ledger 表里（PRIMARY KEY
   (tenant_id, request_id)），点查走索引。
2. **40 MB 用量报表每 20 s 整行重写**：flush 一次读 42 MB + 写 42 MB。
   按天分行存储（用表不用 blob）能把写入量降两个数量级，是本仓库
   「本地存储直接用 SQLite」规则的下一处落地。
3. **hubcenter hc-2 / hc-3 滚动升级**（需要那两台机器的 root 凭据）。

## 记录

AGENTS.md 新增「本地存储：直接用 SQLite，写入走事务 (hub + hubcenter)」一节：
能用表就别再造 JSON blob；读-改-写必须在一个事务里；事务里别干重活；
事务要先拿写锁（BEGIN IMMEDIATE），否则并发写会 SQLITE_BUSY_SNAPSHOT。
