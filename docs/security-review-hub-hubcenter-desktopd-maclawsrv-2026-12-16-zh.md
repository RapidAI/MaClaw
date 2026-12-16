# Hub / HubCenter / Desktopd / MaClawSrv 安全审查与数据库访问优化报告（2026-12-16）

范围：`hub/`、`hubcenter/`、`desktopd/`、`MaClawSrv/` 四个 Go 服务的对外/对内 HTTP·WS 接口、鉴权与授权边界，以及 SQLite/JSON 存储访问路径。
方法：路由注册与鉴权包装对照、鉴权/令牌/密钥实现核查、高危 handler 抽查（平台接入、桌面服务、账户/资金、知识库导入、管理端登录与初始化、第三方中继）、SQL 与索引检查。`corelib/localrelay` 的相关问题已在 `docs/mbot-local-access-review-plan-zh.md` 修复，本报告不重复。

## 1. 最高风险摘要

| 编号 | 服务 | 级别 | 问题 | 状态 |
|---|---|---|---|---|
| HUB-1 | hub | P0 | `/api/platform/providers/register` 用请求体自带公钥验签并置 active，可覆盖已有 provider → 跨租户接管 | **已缓解**（防覆盖劫持 + 可选注册密钥；默认自注册仍兼容） |
| HC-1 | hubcenter | P0 | `POST /api/v1/account/verify` 匿名即可把任意邮箱置为 verified | **本次已修复**（要求管理员 token） |
| HC-2 | hubcenter | P0 | `/api/v1/account/{email}`、`/ensure` 匿名可查任意账户资金并无限建号领体验券 | 已加 IP 限流；协议改造待做 |
| MS-1 | MaClawSrv | P1 | 知识库目录导入接受任意服务器路径，可索引 `state/admin_state.db` 等 | **本次已修复** |
| MS-2 | MaClawSrv | P1 | 未设 `MACLAW_ADMIN_SETUP_TOKEN` 时 setup token 校验恒通过，首个访问者可抢占管理员 | **本次已修复**（无 token 仅允许直连回环） |
| DD-1 | desktopd | P1 | 首个管理员 setup 仅看 `RemoteAddr`，官方 nginx 反代下公网可抢占 | **本次已修复** |
| DD-2 | desktopd | P1 | 未设 `DESKTOPD_ADDR` 时默认监听 `:18081` 明文暴露 0.0.0.0 | **本次已修复**（默认回环，Dockerfile 显式 :18081） |
| HUB-2 | hub | P1 | `MACLAW_DESKTOP_API_TOKEN` 为全局共享 token，桌面服务接口直接信任 body 中 tenant/user | 待修复 |
| HC-3/4/5 | hubcenter | P1 | 管理端登录无限流、admin token 无过期、限流键可被请求头伪造绕过 | **本次已修复** |
| MS-3 | MaClawSrv | P1 | 管理员登录/登出对 admin_users/admin_sessions 全表 DELETE+重插，存在并发回写复活已吊销会话 | **本次已修复**（互斥 + 定向写） |

## 2. 安全发现

### 2.1 Hub

**HUB-1（P0）平台 provider 自注册可伪造并接管租户**
- 证据：`hub/internal/httpapi/router.go:372` 无鉴权包装；`hub/internal/httpapi/platform_handlers.go:131-188` 使用 `verifyPlatformSignature(..., req.PublicKey)`（请求体自带的公钥）验签，写入 `RegistrationStatus: "active"`；`:177-179` 若 platform_id 已存在直接整体覆盖（含 PublicKeyPEM），仅保留 CreatedAt。
- 利用路径：攻击者自生成 RSA 密钥对 → 自选 platform_id 注册并直接 active → 调用 `POST /api/platform/tenants`（`:229-253`，只校验 provider active，返回全部租户）→ `POST /api/platform/source-users/{id}/viewer-token`（`:1104`，租户只做存在性校验）为任意用户签发 viewer token。对已存在的合法 provider，还可直接覆盖其公钥完成身份劫持。
- 修复建议：注册须预共享注册密钥或写为 pending 由管理员审批；禁止未持旧私钥签名时覆盖已有 provider；provider 与允许的租户域绑定，并在 `platformTenantIDAllowed` 中按 provider 校验；所有平台接口补审计日志。

**HUB-2（P1）桌面服务 API 全局共享 token，无用户粒度**
- 证据：`hub/internal/httpapi/desktop_admin_handler.go:918-940` `authorizeDesktopAPI` 仅比对单一 `MACLAW_DESKTOP_API_TOKEN`；edge node token 分支只校验租户级 `edgeBodyTenantAllowed`（`:947` 起）。`/api/v1/desktop-services/bash|file|http` 等接口信任 body/query 的 tenant_id/user_id。
- 影响：持有全局 token 即可对任意租户/用户容器执行命令、读写文件；节点 token 可在本租户内冒充任意用户。
- 修复建议：按租户/节点签发独立 token 并做 user_id 白名单校验；短期票据 + 审计；全局 token 仅保留给运维且限制来源 IP。

**HUB-3（P1）平台请求 nonce 读改写竞态**
- 证据：`hub/internal/httpapi/platform_handlers.go:2378-2412` 每次读整份 JSON、清理过期项、写回，无事务/互斥。并发相同 nonce 可同时通过重放检查。
- 修复建议：nonce 落独立表 `(platform_id, nonce)` 主键原子 INSERT，并定期 `DELETE WHERE ts < cutoff`。

**HUB-4（P1）验证码发送仅按邮箱冷却**
- 证据：`hub/internal/httpapi/bind_handler.go:86-118,283` 冷却键仅 tenant+email（60s），不同邮箱可无限触发邮件/短信。
- 修复建议：增加 IP 与全局限流、每日配额与响应时间均一化。

**HUB-5（P2，已修复）卡密复核 token 非常量时间比较**
- 证据：`hub/internal/httpapi/card_store_handlers.go:1602-1608` 原用 `strings.EqualFold` 比较 SHA-256 摘要。
- 修复：改为 `subtle.ConstantTimeCompare`（见第 4 节）。

**HUB-6（P2）其他加固项**
- `local_relay_handler.go:29-33`、`edge_handler.go:42-46` WS `CheckOrigin` 恒真；当前用 header 鉴权风险低，建议校验 Origin。
- `router.go:1572`、`public_user_rankings_handler.go:82`、`static.go:231` 通配 CORS。
- `meeting_worker_command_unix.go:12-15` 通过 `sh -c` 执行运维配置命令，建议参数数组直接 exec。

### 2.2 HubCenter

**HC-1（P0，已修复）匿名将任意账户置为 verified**
- 证据：原 `hubcenter/internal/httpapi/router.go:1157` 公开注册 `POST /api/v1/account/verify`；`skillmarket_handlers.go:628-646` 无任何证明校验，`skillmarket/user_service.go:134-150` 直接 `UpdateUserStatus(..., "verified", req.Method)`，method 由请求方自报。
- 修复：路由改为 `RequireAdmin(adminService, smHandlers.VerifyAccount)`，仅平台管理员可调用。仓库内未发现公开客户端调用方。

**HC-2（P0，待修复）公开账户接口泄露资金字段 + 无限建号领券**
- 证据：`router.go:1155-1157` 公开注册 `POST /api/v1/account/ensure`、`GET /api/v1/account/{email}`、`POST /api/v1/account/verify`；`skillmarket_handlers.go:593-625` 直接返回完整 `SkillMarketUser`（含 credits、settled_credits、pending_settlement、debt、voucher_*，`skillmarket/types.go:8-22`）；`user_service.go:34-63` 不存在即创建并赠 3 张体验券。
- 影响：可按邮箱枚举任意账户的资金状况；可批量创建账户刷体验券。仓库内 `guiapp/skillmarket_client.go:655-682` 与 `tui/commands/skillmarket.go:282-290` 仍按“仅邮箱”调用这些旧接口，因此本次未直接收紧，需要客户端同步改为会话绑定接口（如 `/api/v1/credits/account` 已有实现）。
- 修复建议：新客户端改用会话绑定接口，旧接口只能读公开字段且 `ensure` 加 IP 限流/关闭赠送；迁移完成后下线旧路由。

**HC-3（P1）管理端登录/初始化无限流**
- 证据：`router.go:890-891` `/api/admin/setup` 与 `/api/admin/login` 未包限流中间件；`admin_handlers.go:65-126`。新实例暴露公网时 setup 可被抢先初始化。
- 修复建议：登录按 IP+账号失败限流/锁定；setup 要求一次性引导 token 或仅回环访问。

**HC-4（P1）管理员 token 无过期校验**
- 证据：`hubcenter/internal/auth/admin_service.go:46-51` payload 有 `IssuedAt`，但 `parseToken`（`:350-380`）与 `Authenticate`（`:186-208`）从不检查有效期；登录响应仍声明 `expires_in: 7200`。
- 修复建议：在 `Authenticate` 校验 `IssuedAt + adminTokenTTL > now`，前端 401 后重新登录。

**HC-5（P1）限流键可被伪造绕过**
- 证据：`hubcenter/internal/httpapi/gossip_ratelimit.go:66-78` 优先取客户端可任意设置的 `X-Machine-ID`；缺省才用 `clientIPFromRequest`，而 `request_meta.go:11-35` 无条件信任 `X-Forwarded-For` / `X-Real-IP`。登录、注册、找回密码、gossip 写限流与 IP 黑名单都可换头绕过。
- 修复建议：仅从受信代理（可配置 CIDR）解析 XFF；限流键不接受客户端头，按真实源 IP + 账号双桶。

**HC-6（P1）第三方扫码中继匿名且无独立限流**
- 证据：`router.go:967-969` 公开路由；`third_party_relay.go:92-95,131-257` `sessions` 上限 256 为全局共享，`deliver` 仅凭 session_id，`poll_token` 依赖 64-bit 截断哈希。
- 修复建议：按 IP 限流与会话配额；deliver 绑定扫码侧凭据；加长 poll token。

**HC-7（P2）其他**
- `skill_handlers.go:778-798` / `skill/remote_import.go` 后台 URL 导入无内网/元数据地址与重定向校验（需管理员，SSRF）。
- `hubs/service.go:438` Hub secret 哈希比较已改为常量时间（见第 4 节）；建议心跳/同步接口统一只收 Authorization 头，不再接受 body `hub_secret`。
- `router.go:944,965-966` `/api/entry/resolve`、`/resolve-domain`、`/api/hubs/register` 无频率限制，可枚举路由/邮件轰炸。
- `router.go:1154` `GET /api/v1/skill-submissions/{id}` 匿名返回完整提交对象，建议绑定提交者会话。

### 2.3 Desktopd

**DD-1（P1）反代部署后管理员 setup 可被公网抢占**
- 证据：`desktopd/admin.go:645-648` 要求 `isLoopbackRemote(r)`；`:1453-1474` 只看 `r.RemoteAddr`。`desktopd/deploy/nginx-dockerd.conf.example:45-46` 将整个 `/`（含 `/admin`）反代到 `127.0.0.1:18081`，上游看到的 `RemoteAddr` 恒为回环。
- 影响：未初始化实例上任意公网访问者可 `POST /admin/api/setup` 创建管理员，随后通过 `/admin/api/overview` 拿到 token 并下发/读文件。同时登录限速 IP 桶塌缩到 127.0.0.1，可被用于锁死管理员。
- 修复建议：nginx 单独 `location /admin` 仅 `allow 127.0.0.1`；代码仅在信任代理时解析 `X-Real-IP`，或管理口与业务口拆分到不同监听。

**DD-2（P1）默认监听 `:18081` 明文暴露**
- 证据：`desktopd/cmd/desktopd/main.go:32-35` 未设 `DESKTOPD_ADDR` 时使用 `:18081`（与 `deploy/desktopd.env.example:7` 建议的 `127.0.0.1:18081` 相反）；会话 cookie 无 Secure（`admin.go:376-383`）。
- 修复建议：默认改 `127.0.0.1:18081`；反代场景按 `X-Forwarded-Proto` 设置 Secure。

**DD-3（P2）其他**
- `hublink.go:180-222` 允许 `http://` Hub 注册，明文外发 DesktopdKey 与 SrvAdmin；非回环应强制 https。
- `main.go:212-219` 非隔离模式创建 `Anonymous:true` 出网代理（`forwardproxy.go:1556-1573` 仅校验目标为私网，无调用方鉴权）；建议限定源 IP 为容器子网或恢复 token。
- `main.go:116` + `isolation.go:53-54` 用户隔离默认关闭；多租户部署应默认开启。
- 容器内 agent 为 root（`image/Dockerfile:9`、`Dockerfile.v2:204`），exec/shell 未降权，supervisor `file_write` 跟随符号链接；建议降权 + `no-new-privileges` + `O_NOFOLLOW`。
- `redroid_h264_ws.go:59-91` 原来用 `!=` 比较派生 token 且不向 Hub 复核撤销；本次已改常量时间比较（见第 4 节），撤销复核与 gate TTL 仍待补。

### 2.4 MaClawSrv

**MS-1（P1）任意服务器目录读取（知识库目录导入）**
- 证据：`MaClawSrv/http_knowledge.go:554-587` 用户提交任意 `path`，仅 `os.Stat` 后即以 `RootPath: req.Path, Recursive: true` 导入；路由 `http_routes_user.go:157` 为 `withPrincipal`。可把 `state/admin_state.db`、日志、其他租户数据索引进自己知识库再检索/导出。
- 修复建议：限制路径必须位于配置的知识库导入根/租户工作区内，用 `filepath.Rel` 拒绝绝对路径、`..` 与符号链接逃逸；多租户模式关闭该接口或限制 owner。

**MS-2（P1）管理员初始化可被抢占**
- 证据：`MaClawSrv/admin_auth.go:541-551` `adminSetupTokenValid` 在环境变量为空时直接返回 true；`handleAdminBootstrapInitialize`（`:154-184`）仅检查“未初始化”且检查与保存非原子。若服务通过反代/隧道可达，首个访问者即可创建 owner。
- 修复建议：始终要求一次性随机 setup token（启动生成写 0600 文件或打印到本机控制台）；初始化流程加进程锁/事务串行化。

**MS-3（P1）管理员会话/用户表全表重写存在竞态与写放大**
- 证据：`MaClawSrv/admin_auth.go:251-274`（登录读全表→改→写回）对比 `:473-485`（登出/吊销）、`:365-380`（改密）；`admin_state_sqlite.go:563-595` 与 `:684-713` 每次全表 `DELETE` + 逐行重插。
- 影响：并发登录与登出/改密交错时，旧列表回写可“复活”已吊销会话或写回旧密码哈希；每次登录写放大为 O(用户+会话数)。
- 修复建议：改为定向 `INSERT`/`UPDATE`（last_login_at、revoked_at）与过期会话条件删除，写事务或版本号 CAS。

**MS-4（P2）第三方网关无效 token 可刷爆**
- 证据：`thirdparty_gateway.go:420-476` 校验失败结果不缓存且无限流，每次遍历全部活跃用户并逐个读配置。
- 修复建议：token 哈希索引/唯一查询与失败短 TTL 缓存 + IP 限流。

**MS-5（P2）令牌签发限流可绕过并污染共享桶**
- 证据：`http.go:1387-1410` `limitKey := clientIP + ":" + in.APIKey`，APIKey 由调用方控制；可无限换键并填满 `http_auth_limiter.go:14-58` 的 1 万键上限，影响同进程管理员登录。
- 修复建议：按 IP 建桶、账号单独桶，并对限流表容量做淘汰保护。

**MS-6（P2）operator 可访问过多敏感读/诊断接口**
- 证据：`admin_logs.go:148,197`、`admin_support.go:43`、`admin_service_config.go:101`、`admin_ops.go:382,694` 仅 `withAdmin`，未 `requireAdminOwner`；可下载日志、生成 support bundle、读环境配置、触发沙箱诊断。
- 修复建议：敏感读与诊断接口显式 owner-only。

**MS-7（P2）其他**
- `device_pairing.go:112-230` 6 位配对码仅按 IP 6 次/分钟，`pair/voice` 未认证即调 ASR；建议按配对码累计失败作废与全局限流。
- `admin_auth.go:887-899` `requireAdminOwner` 重复查询已由 `withAdmin` 写入 context 的用户；每次会话查询还执行两次 marker 查询；`handleAdminBootstrapStatus`（`admin_auth.go:130-150`）匿名可触发全量读库。
- `admin_ops.go:1425-1436` 沙箱安装仍经 `sh -c` + `sudo -n`；建议白名单二进制参数数组。
- `http.go:2725-2735` `requestClientIP` 只取 RemoteAddr，反代后限流退化；建议仅对已配置代理启用 XFF。

## 3. 数据库访问优化

### Hub
1. **`card_store_orders` JSON 整文档读写**（`card_store_handlers.go:2444-2467,2602-2611`）：每次查单/查重码/下单都整份 `system.Get + Unmarshal`，写入整表 `Marshal + Set`，且读改写无事务，并发下单会丢更新。建议建表 + `order_no` 唯一索引，事务内参数化读写；延迟从 O(历史订单) 降为 O(1)。
2. **平台 provider/nonce 注册表同为 JSON 文档**（`platform_handlers.go:2413-2439,2378-2412`）：每个签名请求全量解析并改写 nonce 表，是 SQLite 写热点，同时造成 HUB-3 竞态。建议拆表，nonce 原子 INSERT、定期清理。
3. **`systemRepo.Get` 无缓存**（`store/sqlite/repositories_stub.go:404-417`）：`llmservice.LoadRegistry` 在多处每次请求调用；`tenantAdminScopeActive`（`admin_middleware.go:53-79`）每管理请求查一次租户。建议热点 key 进程内缓存 + Set 失效，租户状态短 TTL 缓存。
4. **审计表缺复合索引**（`audit_store.go:164-174`）：按 `tenant_id + decision ORDER BY timestamp` 查询，建议加 `(tenant_id, decision, timestamp)` 复合索引。
5. **动态 SQL 标识符**：`tenant_user_migration.go:2167,2176`、`audit_store.go:192`、`pg_audit_store.go:193`、`repositories_stub.go:554` 用 `fmt.Sprintf` 拼表名/where；当前离线调用均为内部常量，但建议统一引用标识符 + where 白名单。

### HubCenter
1. **gossip 列表缺索引**（已补，见第 4 节）：`ListPosts/ListFlaggedPosts/ListAllPosts`（`repositories_stub.go:2315-2369,2476-2503`）按 `flagged + created_at DESC` 排序；新增 `idx_gossip_posts_flagged_created_at(flagged, created_at DESC)` 与 `idx_gossip_comments_post_created_at(post_id, created_at)`，避免匿名公开列表全表扫描+临时排序。
2. **`sm_users` 邮箱搜索索引失效**（`repositories_stub.go:2234` `lower(trim(email)) LIKE ?`）：建议持久化 `email_norm` 列并建索引；`failure_event_logs` 六列 `LIKE %…%`（`:2656-2667`）建议 FTS5 或先按时间窗过滤。
3. **Hub 心跳 N+1**（`router.go:325-356`）：`ListByHub` 后按每个 tenant 循环 `BuildTenantAuthorizationStatus`，内部再按别名查询；建议一次取出按 hub 分组的全部授权在内存归并。
4. **HA 拉取内存放大**（`ha_sync_handlers.go:74-102`）：limit 最大 50000 先全部读入再裁剪，建议把 byte budget 与分页下推到 SQL。

### Desktopd
- 无 SQL/sqlite，状态为 JSON 文件（0600/0700 + tmp+rename，已有写锁）。
- `tokenAccepted`（`admin.go:1402-1418`）每个 `/v1/*` 请求都触发一次 `os.Stat`（`admin.go:194-224`）；建议 token 列表纯内存写穿缓存，文件变更事件刷新。另 `handleTokens` 对共享 slice 直接 `append`，建议先拷贝再追加。

### MaClawSrv
1. **管理员鉴权重复查询**：`withAdmin`（`http.go:1843-1860`）已查 `getAdminSessionUser` 并写 context，`requireAdminOwner`（`admin_auth.go:887-899`）再次查库；每次会话查询还执行两次导入标记查询（`admin_state_sqlite.go:743-765`）。复用 context + 缓存 marker 可把 owner 请求 6+ 次 SQL 降到约 2 次。
2. **登录/登出全表重写**（见 MS-3）：定向 INSERT/UPDATE，消除 O(用户+会话) 写放大与竞态。
3. **`admin_users.username` 无索引**（`admin_state_sqlite.go:147-159`）：登录按用户名全表扫描。本次已补 `idx_admin_users_username`。
4. **连接池串行**：`admin_state_sqlite.go:81-90` `SetMaxOpenConns(1)` 使 WAL 下读也串行，且未设 `cache_size`/`temp_store`；可拆分读写连接或补 PRAGMA（需回归验证 Windows 文件锁行为）。
5. **未认证状态接口放大**：`handleAdminBootstrapStatus` 每次读 bootstrap + 全量 admin_users，可缓存或改 `SELECT EXISTS(...)`。
6. **沙箱配置逐行写 + 3 次全表读**（`admin_state_sqlite.go:996-1022,1049-1110`）：改批量写与 JOIN/按需查询，固定 3~4 次往返。

## 4. 本次已落地修复与验证

1. `hubcenter/internal/httpapi/router.go`：`POST /api/v1/account/verify` 改为 `RequireAdmin(adminService, ...)`，堵住匿名置 verified。
2. `hubcenter/internal/store/sqlite/migrations.go`：新增 gossip 索引；`flagged` 相关索引放在 `ensureGossipFlaggedColumn` 之后，避免新库迁移因缺列失败。
3. `hubcenter/internal/hubs/service.go`：Hub secret 摘要比较改为 `subtle.ConstantTimeCompare`。
4. `hub/internal/httpapi/card_store_handlers.go`：卡密复核 token 摘要比较改为 `subtle.ConstantTimeCompare`。
5. `desktopd/redroid_h264_ws.go`：H.264 流派生 token 比较改为 `subtle.ConstantTimeCompare`。
6. `MaClawSrv/admin_state_sqlite.go`：新增 `idx_admin_users_username` 索引。

验证：
- `go build ./hubcenter/internal/hubs/ ./hubcenter/internal/httpapi/ ./hubcenter/internal/store/sqlite/ ./hub/internal/httpapi/ ./desktopd/ ./MaClawSrv/` 通过。
- `go test ./hubcenter/internal/hubs/ ./hubcenter/internal/store/sqlite/ -run 'Secret|Gossip' -count=1` 通过。
- `go test ./MaClawSrv/ -run 'AdminState|AdminUsers' -count=1` 通过。
- `go test ./desktopd/ -run 'Secret|Gossip|Redroid|H264' -count=1` 通过。
- 未运行四个服务的全量测试；未对修复后的 `VerifyAccount` 路由新增专门回归测试（建议补一条匿名 401/管理员 200 的 router 测试）。

## 5. 后续修复优先级建议

1. HUB-1 平台自注册信任模型（P0，架构改动）。
2. HC-2 公开账户接口改为会话绑定，需同步 guiapp/tui/前端客户端。
3. MS-1 知识库导入路径限制；MS-2 / HC-3 / DD-1 setup 抢占防护。
4. DD-2 默认监听回环；HUB-2 桌面服务 token 粒度拆分。
5. HC-4 admin token 过期、HC-5 限流键修复；MS-3 管理员表定向写入改造。
6. 数据库改造：Hub card_store/平台注册表拆表，MaClawSrv 鉴权查询复用，HubCenter 心跳 N+1 与邮箱规范化列。

## 6. 第二轮修复（review/fix/optimize，2026-12-16 续）

### 6.1 hub
- `platform_handlers.go`：已存在 provider 的覆盖/更新必须由已存储公钥验签通过，或携带正确的 `X-VE-Registration-Secret`（环境变量 `MACLAW_PLATFORM_REGISTRATION_SECRET`，常量时间比较）；未通过返回 403 且不改注册表。用旧私钥签名可轮换公钥。
- 配置 `MACLAW_PLATFORM_REGISTRATION_SECRET` 后，新注册与更新都必须携带匹配请求头；未配置时保留旧兼容模式（部署需以网络边界/升级客户端补足）。
- `recordPlatformRequestNonce` 的读改写加进程内互斥，同进程并发相同 nonce 仅成功一次。
- 新增测试覆盖：不同密钥覆盖被拒且公钥不变、旧私钥轮换被接受、注册密钥缺失/错误/正确、并发 nonce 仅一次通过。

### 6.2 hubcenter
- 管理员 token 增加 2h TTL（允许 1 分钟时钟偏差）校验，过期返回 `ErrInvalidAdminCredentials`。
- `clientIPFromRequest` 仅在直连对端为回环或命中 `MACLAW_TRUSTED_PROXIES`（IP/CIDR）时信任转发头，`X-Forwarded-For` 从右往左剥离可信代理取第一个非可信地址；非法条目回退到对端地址。
- 限流键改为仅取 `clientIPFromRequest`，不再使用客户端可控的 `X-Machine-ID`。
- `POST /api/admin/setup`、`POST /api/admin/login` 增加 20 次/分钟/IP 限流；`POST /api/v1/account/ensure`、`GET /api/v1/account/{email}` 增加 60 次/分钟/IP 限流（旧客户端协议未改）。
- 新增 request_meta/rate_limit 测试；两个既有 blocked-ip 测试改为回环 RemoteAddr 以匹配新的可信代理解析。

### 6.3 desktopd
- 未设 `DESKTOPD_ADDR` 时默认监听改为 `127.0.0.1:18081`；`desktopd/Dockerfile` 显式 `ENV DESKTOPD_ADDR=:18081`，保留容器发布端口能力；README 同步说明。
- `isLoopbackRemote` 同时要求所有转发头（`X-Real-IP`/`X-Forwarded-For`/`Forwarded`）中的地址均为回环，阻断本机反向代理把公网请求伪装成本地 setup；非法转发头按远程处理。
- `clientIP` 对回环代理优先取 `X-Real-IP`，否则取转发链最后 hop，修正登录限速桶塌缩；非回环对端忽略转发头。
- 会话 cookie 在 TLS 或 `X-Forwarded-Proto: https` 时设置 `Secure`；`handleTokens` 追加前复制共享 slice。
- `deploy/nginx-dockerd.conf.example` 新增仅允许回环的 `location /admin`。
- 新增测试覆盖转发头伪装的 setup 拒绝、回环放行、clientIP 优先级、Secure cookie、nginx /admin 配置。

### 6.4 MaClawSrv
- 未配置 `MACLAW_ADMIN_SETUP_TOKEN` 时，首次管理员初始化仅允许直连回环请求（RemoteAddr 回环且无指向非回环的转发头）；远程部署必须配置该环境变量（保持常量时间比较）。初始化检查与写入加进程级互斥。
- 知识库目录导入路径校验：解析符号链接后，禁止导入服务器 `DataRoot` 内任何目录（含 `state`、`logs`、数据库与其他租户数据）；远程调用仅允许 `MACLAW_KNOWLEDGE_IMPORT_ROOTS` 内的目录，未配置时拒绝；直连本机操作员可导入其他本地目录。
- 管理员用户/会话读改写加进程级互斥（`adminStateMu`），覆盖 bootstrap、登录、登出、改密、创建/更新用户、吊销会话，消除并发回写复活已吊销会话/旧密码哈希。
- 登录路径定向写：`updateAdminUserLastLogin` 仅 UPDATE 两个时间列；`appendAdminSession` 仅删除被裁剪的会话并 INSERT 新会话（旧合成 ID 走兼容全量重写）。`admin_users(username)` 索引已补。
- 令牌签发限流键改为按 IP 的固定键，不再拼接调用方可控的 APIKey（避免换键绕过和污染共享限流表）。
- 新增测试：无 setup token 时远程/经代理请求被拒、直连回环成功；知识库导入路径策略（本地允许、DataRoot 拒绝、远程需配置 roots）。同步修正一个使用空 setup token 且非回环 RemoteAddr 的旧测试。

### 6.5 验证（本轮）
- `go build ./hub/internal/httpapi/ ./hubcenter/... ./desktopd/... ./MaClawSrv/` 通过。
- `go test ./hub/internal/httpapi/ -run 'PlatformProviderRegister|RecordPlatformRequestNonce|CardStore' -count=1` 通过。
- `go test ./hubcenter/internal/auth/ ./hubcenter/internal/hubs/ ./hubcenter/internal/store/sqlite/ -count=1` 通过；`hubcenter/internal/httpapi` 相关限流/可信代理/账户路由测试通过。
- `go test ./desktopd/ -run 'Admin|Loopback|ClientIP|Setup|Token|Nginx' -count=1` 通过（desktopd 全包有一个既有 Windows 路径用例失败，见 worker 记录，与本次无关）。
- `go test ./MaClawSrv/ -run 'AdminBootstrap|AdminSessionActor|AdminChangePassword|AdminOwner|AdminState|KnowledgeImportDirectoryPath|IssueToken' -count=1` 通过。
- 仍未处理：HUB-2 桌面服务 token 粒度、HC-2 公开账户接口会话化、HC-6 第三方扫码中继限流与凭据绑定、DD-3 出网代理/隔离/H.264 撤销复核、MS-4 第三方网关无效 token 扫描、MS-6 operator 敏感接口收敛、MS-7 配对码/沙箱命令等；未运行四服务全量测试。

## 7. JSON 文档载体迁移到 SQLite 表（2026-12-16 续）

按第 3 节数据库优化建议，hub 不再把下列运行数据以整份 JSON 文档存入 `system_settings`：

1. **卡密订单 `card_store_orders` → `card_store_orders` 表**
   - 新增 `store.CardStoreOrder` 与 `CardStoreOrderRepository`；SQLite 实现按 `(tenant_id, order_no)` 唯一约束建表，含 `(tenant_id, created_at DESC, seq ASC)` 查询索引；写入在 `BEGIN IMMEDIATE` 事务内 upsert，并在同一事务内裁剪到每租户最新 500 条。
   - 订单读写改为单行查询/更新（下单、支付通知、审核、拒绝、删除、查询），不再整表反序列化/重写；兼容旧内存 settings 替身走原 JSON 回退路径。
   - 旧 `card_store_orders` / `tenant:<id>:card_store_orders` 文档在启动迁移及首次访问时合并入表（仅当旧文档的 `updated_at` 更新时覆盖已有行），并在同一事务内删除旧 settings 行；解析失败不会阻塞新订单写入。
2. **平台 provider 注册表 `ve_platform_provider_registry` → `platform_providers` + 子表**
   - 拆为 `platform_providers`、`platform_provider_features`、`platform_provider_tenant_domains`（保持 features/domains 原顺序）；`platform_id` 使用 NOCASE 主键，更新时保留已有大小写拼写并替换子表。
   - 旧 JSON 文档导入表后删除旧 settings 行。
3. **平台签名 nonce 注册表 `ve_platform_request_nonce_registry` → `platform_request_nonces` 表**
   - 以 `(platform_id, nonce)` 为主键，事务内先清理过期 nonce 再 `INSERT OR IGNORE`，通过 `RowsAffected` 原子判定重放；不再依赖进程内互斥才能防并发重放。
   - 旧 JSON 中的未过期 nonce 导入表后删除旧 settings 行。
4. **MaClawSrv runtime 注册表 `maclawsrv_runtime_registry` → `maclawsrv_runtimes` + `maclawsrv_runtime_tenants` 表**
   - 与 provider 同样按行读写并迁移旧文档。
5. **接入方式**
   - `sqlite.systemRepo` 暴露 `CardStoreOrderRepository()` / `PlatformRegistryRepository()`；`userReferralMetricSystemSettings`、`tenantScopedSystemSettings`、`defaultTenantAwareSystemSettings` 转发访问器；启动时 `hub/internal/app/bootstrap.go` 注册仓储并调用 `httpapi.MigrateHubJSONRegistriesToTables`。
   - 没有 SQLite 仓储的测试替身继续使用旧 JSON 逻辑，现有测试无需改动。

验证：
- `go build ./hub/...` 通过。
- `go test ./hub/internal/store/sqlite/ -run 'TestCardStoreOrder|TestPlatformRegistryRepository' -count=1` 通过（含 500 条裁剪、旧文档合并、大小写 provider 更新、nonce 重放与过期、旧 settings 行删除）。
- `go test ./hub/internal/httpapi/ -run 'TestHubJSONRegistriesMigrateToTablesAndServeRequests' -count=1` 通过（启动迁移默认/租户订单、订单增删改查、provider/runtime 更新、nonce 防重放均落表且不重建 JSON）。
- `go test ./hub/internal/httpapi/ -run 'CardStore|PlatformProvider|PlatformTenant|PlatformEmployee|MacLawSrv|RecordPlatformRequestNonce|TestHubJSONRegistries' -count=1` 通过。
- `go test ./hub/internal/app/ -run TestNonExistentCompileOnly -count=0` 测试编译通过。

### 7.1 表化改动的本轮审查与优化（review/fix/optimize）

1. **支付码查重改走 SQL**：`CardStoreOrderRepository` 新增 `CardStorePayCodeExists`，按 `tenant_id` + `TRIM(pay_code) COLLATE NOCASE` 查询未处于 `paid` / `issue_failed` / `personal_rejected` 的订单；新增索引 `idx_card_store_orders_tenant_pay_code`。`cardStorePayCodeExists` 有仓储时不再加载整租户订单；查询失败按“已存在”处理，避免生成重复支付码。
2. **平台注册表读取快照一致**：`LoadPlatformProviders`、`LoadMacLawSrvRuntimes` 将主表与子表查询放入同一读事务，避免并发更新时空表拼接出新旧混合结果。
3. **平台注册表单行写入**：新增 `UpsertPlatformProvider` / `UpsertMacLawSrvRuntime`；provider 注册、租户域更新、runtime 租户绑定改为只 upsert 当前条目（含子表同事务替换），不再全删全插整个注册表，避免并发覆盖其他 provider/runtime。`SavePlatformProviders` / `SaveMacLawSrvRuntimes` 仍保留用于批量导入/回滚/测试。
4. **订单查询 O(1)**：`GetCardStoreOrderHandler` 改用 `findCardStoreOrder` 按 `(tenant_id, order_no)` 单行查询，邮箱不匹配返回 404，不再加载整租户订单列表。
5. **同一订单读改写加锁**：新增 64 分片进程内互斥锁（键为租户 + 订单号），覆盖支付开始/失败、支付消息更新、打开支付页、确认支付、审核通过/拒绝、删除订单；`markCardStoreOrderPaid` 拆出 `markCardStoreOrderPaidLocked`，审核流程共用同一把锁避免嵌套死锁。
6. **新增测试**：
   - `TestCardStoreOrderRepositoryPayCodeExists`：大小写/前后空白、排除状态、租户隔离。
   - `TestPlatformRegistryRepositoryUpsertSingleEntries`：单 provider/runtime upsert 不影响其他条目、NOCASE 大小写保留与子表替换。
   - `TestCardStoreOrderTableLookupAndPayCodeExists`：表路径查重、租户隔离、订单查询处理器 200/404。
   - `TestPlatformRegistrySingleEntryHelpersUseTableRows`：表路径单条 provider/runtime 写入不重建旧 JSON。

本轮验证：
- `go build ./hub/...` 通过；`go test ./hub/... -run '^$' -count=1` 全部测试包编译通过。
- `go test ./hub/internal/store/sqlite/ -run 'TestCardStoreOrder|TestPlatformRegistryRepository|TestSystemRepo|TestLLMEndpointAccessLog' -count=1` 通过。
- `go test ./hub/internal/httpapi/ -run 'CardStore|PlatformProvider|PlatformTenant|PlatformEmployee|MacLawSrv|RecordPlatformRequestNonce|TestHubJSONRegistries|TestPlatformRegistrySingleEntry' -count=1` 通过。

### 7.2 第二轮审查与优化（review/fix/optimize 续）

1. **平台鉴权单 provider 查询**：`PlatformRegistryRepository` 新增 `GetPlatformProvider`（按主键 NOCASE 单行 + 子表同读事务），`loadPlatformProviderEntry` 在有仓储时不再加载全量 provider 注册表。`authenticatePlatformRequest` 每次平台签名请求、provider 注册查重、租户域更新和平台员工回调均改用单 provider 查询；注册查询失败返回 500。
2. **租户域定向更新**：新增 `UpdatePlatformProviderTenantDomains`，只更新 `updated_at` 与 `platform_provider_tenant_domains` 子表，不再整行覆盖 provider，避免并发注册/密钥轮换与租户域更新互相覆盖。`PlatformTenantDomainsHandler` 改用该定向更新。
3. **runtime 租户绑定并发保护**：`upsertMacLawSrvRuntimeRegistry` / `saveMacLawSrvRuntimeEntry` / `saveMacLawSrvRuntimeRegistry` 增加进程内互斥锁（内部使用 locked 变体避免嵌套死锁），修复多个租户并发绑定同一 runtime 时后写覆盖前写、丢失租户 ID 的问题。
4. **新增测试**：
   - `TestPlatformRegistryRepositoryUpsertSingleEntries` 补充单 provider 查询（NOCASE、features/domains、缺失返回 false）与租户域定向更新（保留其它字段）。
   - `TestPlatformProviderTableRegistrationAuthAndDomains`：表路径注册、大小写不敏感签名鉴权、租户域更新且不重建旧 JSON。
   - `TestUpsertMacLawSrvRuntimeRegistrySerializesConcurrentTenants`：8 个租户并发绑定同一 runtime，全部绑定保留。

本轮验证：
- `go build ./hub/...` 通过；`go test ./hub/... -run '^$' -count=1` 全部测试包编译通过。
- `go test ./hub/internal/store/sqlite/ -run 'TestCardStoreOrder|TestPlatformRegistryRepository' -count=1` 通过。
- `go test ./hub/internal/httpapi/ -run 'TestHubJSONRegistries|TestCardStoreOrderTableLookup|TestPlatformRegistrySingleEntry|TestPlatformProviderTableRegistration|TestUpsertMacLawSrvRuntimeRegistry|TestPlatform|MacLawSrv' -count=1` 通过。

### 7.3 第三轮审查与优化（nonce 写入/清理优化）

1. **nonce 防重放改为单条原子条件 upsert**：`RecordPlatformRequestNonce` 不再每次请求都执行 `BEGIN IMMEDIATE` + 全表过期清理 + `INSERT OR IGNORE`，改为单条 `INSERT ... ON CONFLICT(platform_id, nonce) DO UPDATE SET created_at_ns = excluded.created_at_ns WHERE created_at_ns < cutoff`；新 nonce、窗口内重放、过期 nonce 复用分别通过 `RowsAffected` 1/0/1 原子判定，消除每次签名请求的额外写锁与清理开销。
2. **周期清理过期行**：过期行的跨 key 清理改为约每 5 分钟最多执行一次（`lastPlatformNonceCleanupNS` 原子时间比较 + CAS），同 key 过期由条件 upsert 直接处理，不影响防重放正确性。
3. **busy 重试**：单语句写入/清理使用 `execSQLiteWithBusyRetry`，沿用 `beginImmediate` 相同的短暂 SQLite busy 重试，避免 `busy_timeout` 较低时并发写入直接失败。
4. **新增测试**：
   - `TestPlatformRegistryRepositoryNonceConcurrentReplay`：8 个并发请求使用同一 nonce，仅 1 次 accepted。
   - `TestPlatformRegistryRepositoryNonceCleanupSweepsExpiredRows`：周期清理删除其他 key 的过期行。
   - 现有 `TestPlatformRegistryRepositoryNonces` 继续验证窗口内重放拒绝、跨平台隔离与过期 nonce 复用。

### 7.4 第四轮审查与优化（provider 并发首次注册）

1. **新 provider 原子首次创建**：`PlatformRegistryRepository` 新增 `CreatePlatformProviderIfAbsent`，在 `BEGIN IMMEDIATE` 事务内 `INSERT ... ON CONFLICT(platform_id) DO NOTHING`，冲突时返回 false 且不触碰已有 provider 与子表行；子表写入抽为 `replacePlatformProviderChildrenTx` 与 upsert 共用。
2. **修复并发自签注册覆盖公钥竞态**：`PlatformProviderRegisterHandler` 在确认已存在 provider 后仍按原规则校验旧密钥/注册密钥并 upsert；原判断为不存在时改用 `createPlatformProviderEntry` 原子创建，若并发请求已先创建则返回 409 `PLATFORM_ALREADY_REGISTERED`，避免后写者用新公钥覆盖先注册者。
3. **新增测试**：
   - `TestPlatformRegistryRepositoryCreateProviderIfAbsent`：首个创建成功，大小写变体的冲突创建失败且原 provider/features/domains 保持不变，不同 id 可正常创建。
   - `TestPlatformProviderTableRegistrationAuthAndDomains` 增加表路径劫持注册断言：已存在 provider 的请求使用新密钥自签被 403 拒绝，存储公钥保持不变。

### 7.5 第五轮审查与优化（旧文档导入不覆盖实时数据）

1. **平台 provider / runtime 旧文档导入改为仅插入缺失行**：`ImportPlatformProviders` 与 `ImportMacLawSrvRuntimes` 不再无条件 upsert，改为调用 `insertPlatformProviderIfAbsentTx` / `insertMacLawSrvRuntimeIfAbsentTx`（`ON CONFLICT ... DO NOTHING`）。表内已存在的行来自实时写入，视为比旧 JSON 更新；导入只补充缺失的 provider/runtime 并照常在事务内删除旧 settings key，避免迁移与实时请求并发时旧文档覆盖新数据。
2. **事务内复用**：`CreatePlatformProviderIfAbsent` 与导入共用同一 Tx helper，保证 provider 与子表写入逻辑一致。
3. **新增测试**：`TestPlatformRegistryRepositoryImportKeepsLiveRows` 验证旧文档中与实时行冲突的 provider/runtime 不会被覆盖（名称、公钥、features、tenant domains、base_url、admin secret、租户绑定均保持），同批新增条目正常导入。

### 7.6 第六轮审查与优化（runtime 注册回滚并发保护）

1. **员工注册 runtime 失败回滚持锁**：`PlatformEmployeeRegisterHandler` 在 `runtimeBaseURL` 非空时，从加载 runtime 注册表快照、`upsertMacLawSrvRuntimeRegistryLocked` 更新、权益校验到失败时 `saveMacLawSrvRuntimeRegistryLocked` 回滚，全程持有 `macLawSrvRuntimeRegistryUpdateMu`。此前回滚保存的是整份旧快照，若另一租户在权益校验期间并发更新了 runtime，回滚会覆盖该并发更新；持锁后同一进程内的 runtime 注册操作串行化，回滚只可能撤销本次变更。
2. **验证**：`TestPlatformEmployeeRegister*` 系列（含无效 LLM 分组不创建 runtime、权益保存失败回滚 runtime 与用户）全部通过。

### 7.7 第七轮审查与优化（runtime 大小写一致性与 pay_code 表达式索引）

1. **runtime 注册表大小写统一**：旧 JSON 路径按 `strings.EqualFold` 查找/更新 runtime，但 `maclawsrv_runtimes` 主键为大小写敏感的 BINARY，同一 runtime 以不同大小写写入会生成重复行；`LoadMacLawSrvRuntimes` 又按小写归并子表，导致不同大小写行的租户绑定互相串行。本轮：
   - `insertMacLawSrvRuntimeIfAbsentTx` 先以 `runtime_id COLLATE NOCASE` 判断已存在，避免旧文档导入产生大小写重复；
   - `upsertMacLawSrvRuntimeTx` 保留已有行的大小写拼写（与 provider 一致），更新同一行及租户子表；
   - `LoadMacLawSrvRuntimes` 按存储的精确 `runtime_id` 聚合租户子表。
2. **支付码索引改为表达式索引**：`CardStorePayCodeExists` 查询条件为 `TRIM(pay_code) COLLATE NOCASE`，原先的 `(tenant_id, pay_code COLLATE NOCASE)` 普通索引无法被命中。新增 `idx_card_store_orders_tenant_pay_code_trim ON card_store_orders(tenant_id, TRIM(pay_code) COLLATE NOCASE)`，并在迁移中删除旧索引；`EXPLAIN QUERY PLAN` 验证查询走新索引且不再全表扫描。
3. **订单删除加 busy 重试**：`DeleteCardStoreOrder` 改用 `execSQLiteWithBusyRetry`，与 nonce 写入一致，避免低 `busy_timeout` 下并发单条删除直接失败。
4. **新增测试**：
   - `TestCardStoreOrderPayCodeLookupUsesTrimExpressionIndex`：查询计划使用表达式索引，旧索引已删除。
   - `TestPlatformRegistryRepositoryRuntimeIDCaseInsensitive`：大小写变体 upsert 合并为一行、导入不覆盖实时行。
   - `TestPlatformRegistryRepositoryLoadsCaseVariantRuntimeRowsSeparately`：历史大小写重复行读取时各自保留租户绑定。
   - `TestMacLawSrvRuntimeTableWriteNormalizesRuntimeIDCase`：HTTP 层 runtime 单条写入不产生大小写重复行。

本轮验证：
- `go build ./hub/...` 通过。
- `go test ./hub/internal/store/sqlite/ -run 'TestCardStoreOrder|TestPlatformRegistryRepository' -count=1` 通过。
- `go test ./hub/internal/httpapi/ -run 'TestHubJSONRegistries|TestCardStoreOrderTableLookup|TestPlatformRegistrySingleEntry|TestPlatformProviderTableRegistration|TestUpsertMacLawSrvRuntimeRegistry|TestMacLawSrvRuntimeTableWrite|TestPlatformEmployeeRegister|TestPlatform' -count=1` 通过。

### 7.8 第八轮审查与优化（nonce 重放键大小写绕过）

1. **修复 platform_id 大小写绕过 nonce 重放检测**：平台 provider 查找按 NOCASE 匹配，但签名载荷（方法、URI、时间戳、nonce、body 摘要）不包含 `X-VE-Platform-ID`，而 `platform_request_nonces` 及旧 JSON map 都按原始 header 拼写记录 platform_id。捕获一份合法签名请求后，仅把 `X-VE-Platform-ID` 改为其他大小写即可在重放窗口内再次通过认证。本轮在仓储层统一将 platform_id `TrimSpace + ToLower` 后存储：
   - `RecordPlatformRequestNonce` 与 `ImportPlatformRequestNonces` 均使用归一化后的 platform_id；
   - 启动迁移对历史 nonce 行先去重（按 `lower(trim(platform_id)), nonce` 保留一行），再统一折叠为小写，避免旧行与归一化后的新键并存导致重放漏检。
2. **启动迁移租户去重**：`MigrateHubJSONRegistriesToTables` 遍历租户时跳过与基础作用域相同或重复的 tenant_id（基础作用域已覆盖其自身租户），避免重复读取同一旧文档。
3. **新增测试**：
   - `TestPlatformRegistryRepositoryNoncePlatformIDCaseInsensitive`：`platform-1` 记录后，`PLATFORM-1` / 带空白的 ` Platform-1 ` 复用同一 nonce 均被拒绝，表中 platform_id 为小写。
   - `TestPlatformRequestNonceMigrationNormalizesPlatformIDCase`：迁移重复运行会折叠历史大小写重复行，且旧大写行在迁移后仍阻止重放。

本轮验证：
- `go build ./hub/...` 通过。
- `go test ./hub/internal/store/sqlite/ -run 'TestCardStoreOrder|TestPlatformRegistryRepository|TestPlatformRequestNonce' -count=1` 通过。
- `go test ./hub/internal/httpapi/ -run 'TestHubJSONRegistries|TestCardStoreOrderTableLookup|TestPlatformRegistrySingleEntry|TestPlatformProviderTableRegistration|TestUpsertMacLawSrvRuntimeRegistry|TestMacLawSrvRuntimeTableWrite|TestPlatformEmployeeRegister|TestPlatform' -count=1` 通过。

