# 跨 Hub 统一通讯总线设计（HubCenter 协调 · 执行体挂载 · 授权驱动）

> 状态：草案 v13（代码实测对齐：复用 `hub_user_links` / `Authorization: Bearer` / `center.Service` 多地址容灾、对齐 `clusterbridge` CDC 策略与 `store` 事务适配）  
> 日期：2026-12-30  
> 适用范围：`corelib/hubbus`、`hubcenter/internal/hubbus`、`hub/internal/hubbus`、`hub/internal/botmgmt`、`hub/internal/httpapi`、`hub/internal/agentshare`、`hub/internal/remotecontrol`

---

## 1. 现状盘点：代码库中已有的跨 Hub 操作与痛点

通过全面审查 `hub/` 与 `hubcenter/` 代码，目前仓库里已经存在 **6 大类跨 Hub / 准跨 Hub 能力**，但各自为战：

### 1.1 已有跨 Hub 能力全景表

| 能力域 | 现有代码位置 | 现有端点 / 机制 | 当前实现方式与痛点 |
|---|---|---|---|
| **1. 资料库/文档群组联邦**<br>（Document Group Federation） | `hub/internal/httpapi/mobile_document_group_remote.go`、`mobile_document_share*.go` | `POST /api/mobile/documents/groups/remote-invites`<br>`.../remote-invites/revoke`<br>`.../remote-share-notices`<br>`GET .../invite-proof`<br>`POST .../remote-decision`<br>`POST .../remote-share`<br>`GET/POST .../remote-shares` | 点对点 HTTPS 直连；依赖 `companionDiscoverHomeHub` + `HubOriginTrustedHandler` 逐次验源；自建 4s 内存快照缓存；**无持久化 Outbox，对端离线即丢通知**。 |
| **2. 远程控制联邦**<br>（Remote Control Federation） | `hub/internal/httpapi/remote_control_federation.go`、`remote_control.go` | `POST /api/remote-control/federation/invites`<br>`.../proof`<br>`.../grants/{id}/decision`<br>`.../grants/{id}/op`<br>`.../grants/{id}/stream`（限流槽 16）<br>`.../grants/{id}/status` | 复用 `companionFederationEndpoint` 点对点直连；内网 Hub 直接报错「本 Hub 尚未配置公网地址，无法跨 Hub 远控」；自维护 `FederationSecret`；邀请失败只能回滚撤销。 |
| **3. Agent Share 联邦**<br>（模型/代理共享） | `hub/internal/httpapi/agent_share_federation.go`、`agent_share_handler.go`、`hub/internal/agentshare/` | `POST /api/v1/agent-share/federation/requests`<br>`POST /api/v1/agent-share/federation/events`（Token 发放/撤销、模型列表更新） | 后台 goroutine 硬编码 3 次内存重试（`0s/1s/3s`，总计 4s），**重启或离线超 4 秒即永久丢撤销/更新事件**；同样要求公网直连。 |
| **4. HubCenter → Hub 控制面回调** | `hub/internal/httpapi/center_migration_handlers.go`、`center_user_exists_handler.go`、`center_skillmarket_auth_handler.go` | `POST /api/center/user-migration/{export,import,delete}`<br>`POST /api/center/user-exists`<br>`POST /api/center/skillmarket-authenticate` | HubCenter 主动 HTTP 反连 Hub（头 `X-HubCenter-Verify: hub_secret_hash`）；**内网 Hub 无公网入站时全部不可达**。 |
| **5. Bot 协作与群聊房间**<br>（待跨 Hub） | `hub/internal/botmgmt/collab.go`、`rooms.go`、`bot_dispatch.go`、`hub/internal/httpapi/bot_collab_handler.go` | `/api/v1/bot-collab/*`、群聊房间 `say` | 强假设双方同 Hub 同租户，直接读写 `rec.Bots` / `rec.CrossNotes` / `rec.Collabs` 与本地 `mailFileDir`，尚不支持跨 Hub。 |
| **6. 知识库 / 云工作区 / 数字资产分享**<br>（待跨 Hub） | `hub/internal/httpapi/knowledge_share_user_handler.go`、`cloud_workspace_share_handler.go`、`digital_asset_handlers.go` | `/api/v1/knowledge-shares/*`、`/api/v1/cloud-workspaces/*` | 仅单 Hub 内部用户定向授权与导入，缺少跨 Hub 定向分享、权限变更同步与撤销通知。 |

### 1.2 核心共性痛点

1. **三套重复联邦栈**：资料库群组、远控、Agent Share 各自复制了 `http.Client`、`OriginHub + Secret` 校验、超时与重试逻辑。
2. **内网 Hub 二等公民**：直连联邦与 HubCenter 反向回调均要求 Hub 有公网 HTTPS 入口，内网部署的 Hub 无法参与跨 Hub 协作、远控、迁移和存在性核验。
3. **无持久化投递保障**：内存 goroutine 重试在 Hub 重启或网络抖动超过数秒后直接丢事件（尤其是权限撤销、Token 吊销、成员移除等安全敏感事件）。
4. **缺少集中治理与权限面**：无法在 HubCenter 统一配置“哪两个 Hub 允许互通哪些功能（如允许 Bot 协作、禁止远控）”、统一限流与统一审计。

---

## 2. 核心理念：总线前置权限检查 + 挂载执行体 + 收到即执行

### 2.1 一句话架构观
- **通讯端构成总线**：`hubcenter/internal/hubbus` 与各 Hub 的 `hub/internal/hubbus` 共同组成一张逻辑统一的**通讯总线（HubBus）**，屏蔽本地投递与跨 Hub 转发差异。
- **总线在投递前做完整权限检查**：每一条待发送的消息进入总线后，总线根据 **业务类型（`Topic/Kind`）× 发送方（`From`）× 接收方（`To`）× 消息本身内容（`ScopeID` / 资源 / 动作）** 执行前置权限检查：
  - **无权限 → 直接在总线层拦截并拒绝**（不入接收方队列、不投递、不唤醒）；
  - **有权限 → 仅投递给有权限的接收方**。
- **功能模块是执行体，收到即执行**：Hub 里的每一项功能（Bot 协作、资料库群组、远程控制、Agent Share、知识库/资产分享、Center 管控回调等）都是挂载在总线上的 **执行体（Executor）**。执行体**不区分 Hub 内 / Hub 外**，收到总线投递的已授权事件后直接执行业务逻辑，结果同样作为事件写回总线。

### 2.2 总线权限检查矩阵（按业务类型 × 发送方 × 接收方 × 消息内容）

总线内置统一的 **权限决策引擎（`PolicyEngine`）**，针对每条要发送的消息做四维联合判定：

| 判定维度 | 检查内容 | 典型规则示例 |
|---|---|---|
| **1. 业务类型** (`Topic` + `Kind`) | 该业务类型是否启用、允许哪些主体角色发起与接收 | `center_control.*` 仅允许 `From.HubID == "hubcenter"`；`collab.*` 需双方启用 `collab` 能力 |
| **2. 发送方 × 接收方关系** (`From` × `To`) | 根据双方身份与位置自动适用对应规则：<br>• 同 Hub 同用户 / 同 Hub 跨用户<br>• 跨 Hub 跨用户<br>• HubCenter → Hub / Hub → HubCenter | 同 Hub 跨用户校验本地授权关系；跨 Hub 额外校验 `src_hub_id → dst_hub_id` 策略开关、双向互信与限流；HubCenter 强制覆写 `From.HubID` 防冒充 |
| **3. 作用域与接收方资格** (`ScopeID` × `To`) | `To` 是否是该 `ScopeID` 下当前有效、有权限的接收方 | `collab.message` 检查 `To.BotID` 仍在 `collab_id` 的 `shared_bot_ids` 中且状态为 `accepted`；`doc_group` 检查 `To.UserID` 仍是群成员；`agent_share` 检查 `share_id` 未吊销 |
| **4. 消息内容级检查** (`Payload` 校验) | 检查待发送消息携带的动作、字段、资源引用是否越权 | • `remote_control`：`permission=view` 禁止发送写控制消息<br>• `collab`：共享 Bot 禁止把 A 协作消息转发给非本协作的 `To`<br>• `file` / `asset_share`：校验 `From` 拥有该附件/资产且未超出大小与可见范围<br>• `agent_share`：校验模型列表仅包含已开放的模型 |

> **收口原则（Fail-Closed + 授权账本驱动 + 防在途撤销竞态）**：
> 1. **总线持有轻量授权账本（`hub_bus_scopes` + `hub_bus_scope_members`）**：邀请接受、成员变更、授权授予/撤销等生命周期事件经总线确认后，自动更新总线授权账本；因此 **HubCenter 与本地总线都能在投递前独立完成全部四维权限检查**，无需等消息送达对端再拒收。
> 2. **发前拦截为主**：发送端总线 + HubCenter 协调端在投递前即完成权限检查，无权限的消息绝不会进入接收方队列、绝不唤醒接收方。
> 3. **收前轻量复核**：接收端总线在将事件交给执行体前，对“在途期间可能刚被撤销的本地状态”（如刚取消共享 Bot、刚移除群成员、刚吊销 Grant）做一次 O(1) 状态复核；通过即驱动执行体执行，撤销则拒收并回传 `BUS_SCOPE_REVOKED`。
> 4. **多接收方按权限自动展开（Scope Fan-Out）**：群聊发言、文档群组通知等 1-to-N 场景，业务层只需调用 `bus.EmitToScope(ctx, scopeID, env)`，总线自动从 `hub_bus_scope_members` 筛选当前有权限的成员并逐一投递（自动拆分本地直投与跨 Hub 转发），无权限或已退出的成员天然收不到。

### 2.3 设计原则
1. **位置透明（Location Transparency）**：执行体只声明“我处理什么事件（`Topic/Kind`）+ 权限规则（`AuthzSpec`）”，结果与下游动作也以事件发回总线；同 Hub 与跨 Hub 走 100% 相同的执行代码路径。
2. **有权限才送达，收到即执行**：权限检查下沉到总线层统一完成，取消各模块分散的 `OriginHub + Secret`、`invite-proof`、`X-HubCenter-Verify` 与 `if isRemoteHub` 特判；执行体拿到总线注入的 `AuthzContext` 后直接执行。
3. **控制面与数据面分离（关键边界）**：
   - **控制面 / 异步事件 / 同步短 RPC**（邀请、审批、Bot 协作消息与委派、权限/Token 同步、群组元数据、目录查询、Center 回调）→ **统一走 HubBus 权限检查与事件驱动**。
   - **高频低延迟流 / 大二进制文件**（远控屏幕流 `/stream`、键鼠操作 `/op`、8MB+ 附件/知识包下载）→ **经 HubBus 权限检查并签发一次性短期票据（Grant/Session Ticket）后走专用流式通道**（直连优先，内网降级经 HubCenter 流式代理），绝不塞进 SQLite 事件队列。
4. **复用现有协调底座**：复用 HubCenter 现有逻辑 `hub_id`、`hubs.Service.VerifyHubSecret` 鉴权、`hubcluster` 端点绑定与 `entry.Service` 路由。
5. **关系型持久化（禁止 JSON 整包落盘与检索）**：所有总线队列、策略、去重、目录与远端影子记录均使用 **SQLite 强类型关系表**；JSON 仅作 HTTP/WebSocket 网络传输临时序列化，落盘即拆解为强类型列。
6. **结构化信号驱动**：路由、权限、状态机、错误分类与重试全部依赖固定枚举字段和协议状态码，不使用自然语言关键字/正则做语义判断。
7. **至少一次投递 + 消费端幂等**：本地 Outbox + HubCenter 租约队列 + 消费端 `envelope_id` 去重表。
8. **内网 Hub 友好**：内网 Hub 仅需主动出站连接 HubCenter（Long-Poll Pull/Ack 或常驻双向通道），无需公网端口。

### 2.4 非目标（Non-Goals）
- **不替代 `clusterbridge` / `ha`**：它们负责 HubCenter 集群内部多节点 SQLite CDC 复制；HubBus 负责不同逻辑 Hub 之间的业务通讯（但 HubCenter 的 `hub_bus_*` 表会纳入 `clusterbridge` 策略覆盖）。
- **不引入外部消息中间件**：不依赖 Kafka / RabbitMQ / Redis，保持单机 SQLite 零外部依赖部署特性。

---

## 3. 总体架构（权限前置拦截 + 总线路由 + 收到即执行）

```mermaid
flowchart TB
    subgraph Entry["触发源 (构造待发送消息 BusEnvelope)"]
        UI["GUI / Web / Mobile HTTP API"]
        BotTool["Bot 工具 (notify_main / delegate / say)"]
        Cron["后台任务 / HubCenter 管理台"]
    end

    subgraph BusFabric["统一通讯总线 (hub/internal/hubbus <-> hubcenter/internal/hubbus)"]
        direction LR
        SendCheck["1. 发送前置权限检查\n(Topic/Kind × From × To × 消息内容)"]
        Route["2. 总线路由\n同Hub直达 / 跨Hub经 HubCenter\n(HubCenter 校验策略/互信/限流 + 租约队列)"]
        RecvCheck["3. 接收端幂等 + 撤销态复核\n(InboxDedup + Scope 有效性)"]
        SendCheck -- "无权限: 直接拦截\n返回 BUS_AUTHZ_DENIED" --> Reject(["拒绝投递"])
        SendCheck -- "有权限" --> Route
        Route -- "仅送达有权限的接收方" --> RecvCheck
    end

    subgraph Executors["挂载于总线的 Hub 执行体 (收到即执行 · 不区分 Hub 内外)"]
        E1["CollabExecutor\n(Bot协作 / 群聊)"]
        E2["DocGroupExecutor\n(资料库群组)"]
        E3["RemoteControlExecutor\n(远控控制面)"]
        E4["AgentShareExecutor\n(Agent共享)"]
        E5["AssetShareExecutor\n(知识库/工作区/资产)"]
        E6["CenterControlExecutor\n(迁移/核验/市场鉴权)"]
    end

    UI --> SendCheck
    BotTool --> SendCheck
    Cron --> Route
    RecvCheck --> E1
    RecvCheck --> E2
    RecvCheck --> E3
    RecvCheck --> E4
    RecvCheck --> E5
    RecvCheck --> E6
    E1 -. "产出新事件写回总线" .-> SendCheck
    E2 -. "产出新事件写回总线" .-> SendCheck
    E3 -. "产出新事件写回总线" .-> SendCheck
    E4 -. "产出新事件写回总线" .-> SendCheck
```

### 组件职责边界

| 层次 / 组件 | 职责 |
|---|---|
| `corelib/hubbus` | 统一通讯协议、权限检查与执行体挂载契约：`BusAddress`、`BusEnvelope`、`Executor`、`OutboundMessageValidator`、`AuthzSpec`、`AuthzContext`、`Topic/Kind` 枚举、`ErrorCode`。 |
| `hubcenter/internal/hubbus` | 通讯总线协调端：Hub 身份鉴权（`VerifyHubSecret`）、跨 Hub `(src_hub, dst_hub, topic/kind)` 策略/互信/Scope/限流校验、持久化存储转发队列、短超时同步 Request 桥接、目录寻址、数据面降级流式转发、死信回执与审计。 |
| `hub/internal/hubbus` | 通讯总线本地端：维护执行体注册表（`Mount`）与前置权限引擎（`PolicyEngine`）；消息发出前按 `(Topic/Kind, From, To, Message)` 执行权限检查，通过后再按 `To.HubID` 分流（同 Hub 直投，跨 Hub 入 `hub_bus_outbox`）；入站消息经去重与撤销态复核后直接驱动本地执行体。 |
| 各 Hub 功能执行体（`Executor`） | 挂载于总线，**完全不感知 Hub 内/外**；除声明本业务的 `AuthzSpec`（及可选 `ValidateOutbound`）供总线前置调用外，执行阶段**收到即执行**，结果事件交回总线路由。 |

---

## 4. 核心数据模型、接口与全量 Topic 注册表

### 4.1 统一地址（`BusAddress`）

```go
type BusAddress struct {
    HubID     string // 逻辑 hub_id（空或等于本 Hub 逻辑 ID 表示本地；"hubcenter" 表示发往 HubCenter）
    TenantID  string // 租户 ID
    UserID    string // 用户 ID（系统级回调可为空）
    BotID     string // 可选：Bot 协作/委派时填
    MachineID string // 可选：远控/设备级操作时填
}
```

### 4.2 统一信封（`BusEnvelope`）与接口（`Bus`）

```go
type Topic string

const (
    TopicCollab        Topic = "collab"         // Bot 协作与群聊房间
    TopicDocGroup      Topic = "doc_group"      // 资料库/移动端文档群组联邦
    TopicRemoteControl Topic = "remote_control" // 远程控制控制面（邀请/审批/状态/流票据）
    TopicAgentShare    Topic = "agent_share"    // Agent Share 授权与模型/Token 事件
    TopicAssetShare    Topic = "asset_share"    // 知识库 / 云工作区 / 数字资产跨 Hub 分享
    TopicCenterControl Topic = "center_control" // HubCenter -> Hub 控制面回调（迁移/核验/市场鉴权）
    TopicAuthz         Topic = "authz"          // 通用跨 Hub 权限授予/撤销/校验
    TopicFeature       Topic = "feature"        // 跨 Hub 功能开关与能力协商
    TopicNotify        Topic = "notify"         // 通知中心跨 Hub 聚合与已读回写
    TopicFile          Topic = "file"           // 附件/资产包短期拉取票据
    TopicDirectory     Topic = "directory"      // 联系人 -> BusAddress 寻址
    TopicBusSystem     Topic = "bus"            // 总线系统回执（死信/过期/拒收通知）
)

type BusEnvelope struct {
    EnvelopeID    string     // 全局唯一 ID（env_<rand>），全链路幂等键
    CorrelationID string     // 链路追踪 ID（同一次业务请求或 Fan-Out 共享）
    Topic         Topic      // 业务域
    Kind          string     // 固定动作枚举，见 4.3
    ScopeID       string     // 隔离边界 ID（collab_id / group_id / grant_id / share_id / policy_id）
    OrderingKey   string     // 保序键（默认等于 ScopeID；为空表示可并发；同一 (dst_hub_id, ordering_key) 严格串行投递）
    From          BusAddress // 源地址（HubCenter 强制覆写 From.HubID == 已鉴权调用方 hub_id）
    To            BusAddress // 目标地址（EmitToScope 时由总线按有权限成员自动展开填充）
    ReplyTo       string     // 上游 envelope_id（请求-响应 / 对话线程 / 防乒乓）
    Seq           int64      // 同一 (scope_id, thread) 内递增序号（可选）
    TTLSec        int        // 生存时间（秒）；超时转 expired
    Priority      int        // 0=普通，1=交互高优（聊天/邀请），2=系统控制（撤销/吊销/Center回调）
    CreatedAt     time.Time  // UTC 时间戳
    SchemaVersion int        // 载荷结构版本（默认 1）
    Payload       Payload    // 强类型载荷接口；HTTP 传输时按 topic+kind 编解码，落盘即拆解为对应子表列
}

type Executor interface {
    // 声明本执行体承接的 Topic
    Topic() Topic
    // 声明每个 Kind 的结构化授权规则（供总线 PolicyEngine 统一执行，无需手写鉴权分支）
    AuthzSpec(kind string) AuthzSpec
    // 纯事件执行入口：位置透明，不区分 Hub 内/外；能到达此处即已通过总线权限检查，收到即执行
    Execute(ctx context.Context, authz AuthzContext, env BusEnvelope) (BusResponse, error)
}

// OutboundMessageValidator 是可选的业务侧发前内容校验接口（仅当需校验本地资源归属或载荷细粒度权限时实现）
// 例如：校验发送方确实拥有附件/资产，或校验远控 permission=view 不能发写操作。
type OutboundMessageValidator interface {
    ValidateOutbound(ctx context.Context, authz AuthzContext, env BusEnvelope) error
}

type ScopeRequirement string

const (
    ScopeNone           ScopeRequirement = "none"            // 无 Scope 约束（目录查询、功能探测、Center 回调）
    ScopeCreate         ScopeRequirement = "create"          // 创建新 Scope（*.invite / *.request，置为 pending，受防骚扰限流）
    ScopePendingInvitee ScopeRequirement = "pending_invitee" // 仅限 pending 状态的被邀请方响应（*.invite_respond / *.decision）
    ScopeAcceptedMember ScopeRequirement = "accepted_member" // 要求 Scope 为 accepted 且 From/To 均为 active 成员
    ScopeRevoke         ScopeRequirement = "revoke"          // pending 或 accepted 状态下由成员/所有者撤销（即时置 revoked）
)

// AuthzSpec 声明某业务类型进入总线投递前必须满足的结构化权限条件
type AuthzSpec struct {
    ScopeReq           ScopeRequirement // Scope 生命周期准入模式（解决首次邀请/待接受/已接受/撤销四态校验）
    RequireHubPolicy   bool             // 跨 Hub 时是否要求 HubCenter 策略放行（默认 true）
    AllowedFromRoles   []string         // 允许的发送方角色：user / bot / hubcenter / scope_member
    AllowedToRoles     []string         // 允许的接收方角色：user / bot / hub / machine
    RequiredPermission string           // 要求发送方在 Scope 中具备的权限键（如 collab.send / rc.control / doc.publish）
    UpdatesScope       bool             // true 表示该 Kind 完成后触发总线原子更新 hub_bus_scopes（如 invite / invite_respond / revoke）
}

// AuthzContext 由总线 PolicyEngine 校验通过后签发并注入执行体，执行体收到即可执行
type AuthzContext struct {
    VerifiedActor BusAddress // 经验证的真实发送方（HubCenter/本地身份层背书，不可伪造）
    Target        BusAddress // 经验证有权限接收该消息的接收方
    ScopeID       string     // 已校验通过的作用域 ID
    GrantRole     string     // 在该作用域内的授权角色（inviter / invitee / controller / member / center）
    Permissions   []string   // 本次消息已获授权的操作集合
}

type TxEmitter interface {
    // 跨 Hub 事件在当前 tx 内原子写入 hub_bus_outbox；同 Hub 事件暂存，待 tx.Commit() 成功后立即走内存快路径派发
    Emit(ctx context.Context, env BusEnvelope) (DeliveryAck, error)
}

type Bus interface {
    // 挂载执行体到通讯总线（启动期注册；若同时实现 OutboundMessageValidator 会自动挂载发前内容检查）
    Mount(exec Executor) error
    // 点对点异步事件：先经 PolicyEngine + OutboundMessageValidator 检查，通过后投递给有权限的 To
    Emit(ctx context.Context, env BusEnvelope) (DeliveryAck, error)
    // 托管事务型发送：统一管理 tx.Commit/Rollback，杜绝双写不一致，同时规避 Go *sql.Tx 无 Post-Commit 钩子导致的嵌套写锁死锁
    WithTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx, emit TxEmitter) error) error
    // 作用域广播（1-to-N）：总线按 hub_bus_scope_members 自动筛选有权限成员并展开投递（本地直投 + 跨Hub转发）
    EmitToScope(ctx context.Context, scopeID string, env BusEnvelope) ([]DeliveryAck, error)
    // 发起同步短 RPC 事件：先过总线权限检查，通过后驱动目标执行体并返回响应
    Request(ctx context.Context, env BusEnvelope, timeout time.Duration) (BusResponse, error)
}
```

### 4.3 全量跨 Hub 操作映射表（Topic / Kind 注册表）

| Topic | Kind（固定枚举） | 模式 | 优先级 | 默认 TTL | 替代/承接的现有操作 |
|---|---|---|---:|---:|---|
| `collab` | `collab.invite` / `collab.invite_respond` / `collab.revoke` | Send | 1 / 2 | 7d | `botmgmt/collab.go` 跨 Hub 邀请生命周期 |
| `collab` | `collab.message` / `collab.delegate` / `collab.report` | Send | 1 | 24h | `botmgmt/collab.go` 消息、多轮回复与任务委派 |
| `collab` | `collab.room_say` / `collab.bot_updated` | Send | 1 / 0 | 24h | `botmgmt/rooms.go` 跨 Hub 群聊发言与远端 Bot 元数据同步 |
| `doc_group` | `doc_group.invite` / `doc_group.decision` / `doc_group.revoke` | Send | 1 / 2 | 7d | 替代 `mobile_document_group_remote.go` `remote-invites` / `remote-decision` / `revoke` |
| `doc_group` | `doc_group.share_publish` / `doc_group.share_notice` | Send | 1 | 24h | 替代 `remote-share` / `remote-share-notices` |
| `doc_group` | `doc_group.list_shares` | Request | 1 | 10s | 替代 `GET/POST .../remote-shares`（不再需要 `invite-proof` 单独验源） |
| `remote_control` | `rc.invite` / `rc.decision` / `rc.revoke` | Send | 2 | 24h | 替代 `remote_control_federation.go` `invites` / `decision`（不再需要 `proof`） |
| `remote_control` | `rc.status` / `rc.stream_ticket` | Request | 2 | 10s | 替代 `grants/{id}/status`；签发短期流票据用于 `/stream` 与 `/op` 数据面直连或代理 |
| `agent_share` | `agent_share.request` / `agent_share.decision` | Send | 1 | 7d | 替代 `POST /api/v1/agent-share/federation/requests` |
| `agent_share` | `agent_share.token_issue` / `agent_share.token_revoke` / `agent_share.models_sync` | Send | 2 / 1 | 7d | 替代 `POST /api/v1/agent-share/federation/events`（彻底解决 4 秒内存重试丢撤销问题） |
| `asset_share` | `asset.share_grant` / `asset.share_revoke` / `asset.share_updated` | Send | 1 / 2 | 7d | 新增：知识库 / 云工作区 / 数字资产跨 Hub 定向分享与撤销 |
| `center_control` | `center.user_exists` / `center.skillmarket_auth` | Request | 2 | 10s | 替代 `POST /api/center/user-exists` 与 `/api/center/skillmarket-authenticate`（内网 Hub 可达） |
| `center_control` | `center.user_export` / `center.user_import` / `center.user_delete` | Request | 2 | 60s | 替代 `POST /api/center/user-migration/{export,import,delete}` |
| `authz` | `authz.grant` / `authz.revoke` / `authz.check` | Send / Request | 2 | 24h / 5s | 通用跨 Hub 权限授予、吊销与实时核验 |
| `feature` | `feature.policy_sync` / `feature.probe` | Send / Request | 1 | 24h / 5s | 跨 Hub 功能开关下发与能力版本协商 |
| `notify` | `notify.push` / `notify.read` | Send | 1 | 7d | 统一替代 `bot_collab_notify.go` 与 `mobile_document_share_notify.go` 的跨 Hub 提醒 |
| `file` | `file.grant_create` / `file.grant_revoke` | Request / Send | 1 | 1h | 跨 Hub 附件 / 知识包 / 文档内容短期流式拉取票据 |
| `directory` | `directory.resolve` | Request | 1 | 5s | 替代各处散落的 `companionDiscoverHomeHub` / `ResolveEntryHubs` |
| `bus` | `bus.delivery_failed` | Send | 2 | 24h | 死信/过期/拒收时由 HubCenter 自动回传源 Hub，避免发起方永久等待 |

---

## 5. SQLite 关系表设计与投递状态机

严格遵循仓库持久化规范：**禁止整包 JSON Blob 列，禁止 `json_extract` / `json_each` 检索**。

### 5.1 HubCenter 表结构

1. **`hub_bus_policies`** — 跨 Hub 策略、功能开关与互信表
   - `id TEXT PRIMARY KEY`
   - `src_hub_id TEXT NOT NULL`（支持 `*` 表示默认规则）
   - `dst_hub_id TEXT NOT NULL`（支持 `*` 表示默认规则）
   - `topic TEXT NOT NULL`（支持 `*` 或具体 `Topic`）
   - `enabled INTEGER NOT NULL DEFAULT 1`
   - `require_mutual_trust INTEGER NOT NULL DEFAULT 1`
   - `rate_limit_per_min INTEGER NOT NULL DEFAULT 120`
   - `max_ttl_sec INTEGER NOT NULL DEFAULT 86400`
   - `updated_at TEXT NOT NULL`
   - 唯一索引：`(src_hub_id, dst_hub_id, topic)`
   - **匹配优先级**：精确 `(src, dst, topic)` > `(src, dst, *)` > `(*, *, topic)` > `(*, *, *)`；无匹配时默认拒绝（Fail-Closed）。

2. **`hub_bus_scopes` 与 `hub_bus_scope_members`** — 总线轻量授权账本（支撑 HubCenter 与本地总线的前置 Scope/接收方权限校验与 Fan-Out）
   - `hub_bus_scopes`：`scope_id` PK, `topic`, `owner_hub_id`, `owner_user_id`, `status`（`pending` / `accepted` / `revoked` / `expired`）, `expires_at`, `updated_at`
   - `hub_bus_scope_members`：`(scope_id, hub_id, user_id, bot_id)` PK, `role`（`inviter` / `invitee` / `member` / `controller` / `provider` / `consumer`）, `permissions`（固定逗号枚举码，如 `send,delegate` 或 `view,control`）, `status`（`active` / `revoked`）, `updated_at`
   - **更新机制**：仅由 `AuthzSpec.UpdatesScope == true` 的授权生命周期事件（如 `collab.invite_respond`、`collab.revoke`、`doc_group.decision`、`rc.decision`、`authz.grant/revoke`）在消费确认后原子更新，确保授权账本与业务事实一致。

3. **`hub_bus_queue`** — 跨 Hub 存储转发队列
   - `envelope_id TEXT PRIMARY KEY`
   - `correlation_id TEXT NOT NULL`
   - `topic TEXT NOT NULL`
   - `kind TEXT NOT NULL`
   - `scope_id TEXT NOT NULL`
   - `ordering_key TEXT NOT NULL DEFAULT ''`（非空时保证同一 `(dst_hub_id, ordering_key)` 最多 1 条 `inflight`，防止 `invite_respond` 与 `message`、`token_issue` 与 `token_revoke` 乱序）
   - `src_hub_id TEXT NOT NULL`, `src_tenant_id TEXT NOT NULL`, `src_user_id TEXT NOT NULL`, `src_bot_id TEXT NOT NULL DEFAULT ''`, `src_machine_id TEXT NOT NULL DEFAULT ''`
   - `dst_hub_id TEXT NOT NULL`, `dst_tenant_id TEXT NOT NULL`, `dst_user_id TEXT NOT NULL`, `dst_bot_id TEXT NOT NULL DEFAULT ''`, `dst_machine_id TEXT NOT NULL DEFAULT ''`
   - `reply_to TEXT NOT NULL DEFAULT ''`, `seq INTEGER NOT NULL DEFAULT 0`, `priority INTEGER NOT NULL DEFAULT 0`
   - `state TEXT NOT NULL`（`pending` / `inflight` / `delivered` / `failed` / `expired` / `dead_letter`）
   - `attempts INTEGER NOT NULL DEFAULT 0`, `next_retry_at TEXT NOT NULL`
   - `lease_owner TEXT NOT NULL DEFAULT ''`, `lease_until TEXT NOT NULL DEFAULT ''`
   - `expires_at TEXT NOT NULL`
   - `last_error_code TEXT NOT NULL DEFAULT ''`, `last_error_msg TEXT NOT NULL DEFAULT ''`
   - `created_at TEXT NOT NULL`, `updated_at TEXT NOT NULL`
   - 索引：`(dst_hub_id, state, next_retry_at, priority DESC)`、`(dst_hub_id, ordering_key, state)`、`(scope_id, seq)`、`(expires_at)`、`(state, updated_at)`

4. **按 Topic 拆分的强类型载荷子表**（HubCenter 队列与 Hub 本地 Outbox 共享同一套 `corelib/hubbus/schema` 建表定义）
   - `hub_bus_collab_msgs`：`envelope_id` PK, `collab_action`, `text`, `order_text`, `state`, `parent_id`, `root_id`, `from_label`
   - `hub_bus_doc_group_events`：`envelope_id` PK, `group_id`, `group_name`, `doc_token`, `action`, `actor_contact`, `muted`
   - `hub_bus_rc_events`：`envelope_id` PK, `grant_id`, `permission`, `action`, `target_machine_name`, `expires_at`
   - `hub_bus_agent_share_events`：`envelope_id` PK, `share_id`, `event_type`, `provider_name`, `token_ref`, `note`（模型清单放规范化子表 `hub_bus_agent_share_models(envelope_id, model_id, display_name)`）
   - `hub_bus_asset_share_events`：`envelope_id` PK, `asset_kind`, `asset_id`, `title`, `visibility_scope`, `grant_id`, `expires_at`
   - `hub_bus_authz_events`：`envelope_id` PK, `permission_key`, `subject_type`, `subject_id`, `effect`, `expires_at`
   - `hub_bus_feature_events`：`envelope_id` PK, `feature_key`, `enabled`, `version`
   - `hub_bus_notify_events`：`envelope_id` PK, `category`, `title`, `body`, `target_ref`
   - `hub_bus_file_grants`：`grant_id` PK, `envelope_id`, `scope_id`, `src_hub_id`, `dst_hub_id`, `file_id`, `name`, `mime`, `sha256`, `size_bytes`, `expires_at`, `consumed_at`

5. **寻址目录复用现有 `hub_user_links` + `entry.Service`（零重复账本）**
   - 审查 `hubcenter/internal/store/store.go` 可知，HubCenter 已有 `hub_user_links`（`id`, `hub_id`, `tenant_id`, `email`, `is_default`）及 `hub_domain_routes`、`entry.Service` 路由解析。
   - 因此 **不再新建重复的 `hub_user_directory` 表**；`directory.resolve` 直接复用 `hub_user_links` 与 `entry.Service`（必要时仅在 `hub_user_links` 增补 `discoverable INTEGER NOT NULL DEFAULT 1` 列），既消除双份用户路由同步成本，又保持多 Hub 候选列表语义（同一联系方式匹配多个 Hub 时返回完整候选列表，由调用方或用户显式选择）。

6. **`hub_bus_audit_log`** — 总线权限拦截与高危事件审计表
   - `id TEXT PRIMARY KEY`（全局唯一 `audit_<rand>`，避免 `AUTOINCREMENT` 在 `clusterbridge` 中额外维护 `sync_uid`）
   - `envelope_id TEXT NOT NULL`, `topic TEXT NOT NULL`, `kind TEXT NOT NULL`, `scope_id TEXT NOT NULL`
   - `src_hub_id TEXT NOT NULL`, `src_user_id TEXT NOT NULL`, `dst_hub_id TEXT NOT NULL`, `dst_user_id TEXT NOT NULL`
   - `decision TEXT NOT NULL`（`allowed` / `denied` / `revoked` / `dead_letter`）
   - `error_code TEXT NOT NULL DEFAULT ''`, `created_at TEXT NOT NULL`
   - 索引：`(created_at)`、`(decision, topic, created_at)`、`(src_hub_id, dst_hub_id, created_at)`

### 5.2 Hub 本地 SQLite 表结构（与 Hub 主库同库，复用 `hub/internal/store` 事务）
1. **`hub_bus_outbox` + 同构载荷子表**：与 Hub 主 SQLite 共用同一连接，复用 `corelib/hubbus/schema` 强类型载荷子表；针对 `botmgmt` 等通过 `store.BotManagementRepository`（CAS 乐观锁）而非裸 `*sql.DB` 访问数据库的模块，由 `store` 层提供统一的 `TxRunner` / `OutboxWriter` 适配，确保业务写入与 Outbox 入队同事务原子提交。
2. **`hub_bus_scopes` / `hub_bus_scope_members`（本地副本）**：同 Hub 与本地发前前置权限检查直接查本地表，零网络开销。
3. **`hub_bus_inbox_dedup`**：入站消费幂等去重表（`envelope_id` PK, `topic`, `processed_at`, `result_code`, `expires_at`）。
4. **`collab_remote_bots`**：远端共享 Bot 只读影子表（`collab_id`, `hub_id`, `bot_id`, `name`, `alias`, `color`, `shape`, `owner_user_id`, `owner_contact`, `status`, `updated_at`）。

### 5.3 队列投递状态机、租约与 HA 兼容

```mermaid
stateDiagram-v2
    [*] --> pending : send 落库
    pending --> inflight : pull 原子租约 (lease=30s)
    inflight --> delivered : ack(delivered)
    inflight --> pending : 租约超时回收 / ack(retryable) + 指数退避
    inflight --> failed : ack(rejected)
    pending --> expired : now > expires_at
    inflight --> dead_letter : attempts >= max_attempts (10)
    expired --> [*] : 投递 bus.delivery_failed
    dead_letter --> [*] : 投递 bus.delivery_failed
    failed --> [*] : 投递 bus.delivery_failed
```

- **原子租约与严格单 Key 保序（支持 HubCenter HA 多节点）**：
  - `pull` 按 `(dst_hub_id, ordering_key)` 保证**同 `ordering_key` 严格队头串行**（前序消息未达到 `delivered` 或终态前，同 key 后续消息不提前出队，避免 `invite_respond` 与 `message`、`token_issue` 与 `token_revoke` 乱序）；不同 `ordering_key` 完全并发，互不阻塞。
  - 抢占租约使用单条条件 SQL：`UPDATE hub_bus_queue SET state='inflight', lease_owner=?, lease_until=?, attempts=attempts+1 WHERE envelope_id IN (...) AND (state='pending' OR (state='inflight' AND lease_until < ?))`。
- **退避策略**：`5s → 15s → 45s → 2m → 5m → 15m → 30m`（上限 30m，默认 `max_attempts = 10`）；进入 `dead_letter` / `expired` / `failed` 时自动向源 Hub 发送 `bus.delivery_failed` 回执。
- **防漂移增量对账（Anti-Entropy）**：`pull` 响应头顺带返回 HubCenter 当前的 `X-Bus-Policy-Version` 与 `X-Bus-Scope-Version`（未变化时零额外请求）；若某 Hub 长时间离线错过撤销或策略更新，发现版本号落后即调 `GET /api/v1/hub-bus/sync-state?since_version=...` 拉取增量，保证本地 `hub_bus_scopes` 与 `hub_bus_policies` 最终一致。
- **数据清理**：`delivered` 保留 7 天，终态失败记录保留 30 天，按 `(state, updated_at)` 索引分批清理。
- **CDC 覆盖（对齐 `hubcenter/internal/clusterbridge/policies.go`）**：
  - `hub_bus_policies`、`hub_bus_scopes`、`hub_bus_scope_members`、各载荷子表：`Mode: cdc.SyncLWW`。
  - `hub_bus_audit_log`：`Mode: cdc.SyncAppendOnly`（主键 `id` 为全局唯一 `TEXT`，无需 `sync_uid` 补丁）。
  - `hub_bus_queue`：在 HubCenter 多节点 HA 模式下，`/pull` 租约抢占统一路由至 HA Leader（或配 `Durability: cdc.DurabilityQuorumSync`），避免多节点基于 LWW 并发抢占同一 `envelope_id` 租约。

---

## 6. 数据面传输设计（下载类与高频流：控制/数据分离 + 强权限检查 + 直连优先）

**核心目标：最小化 HubCenter 通讯带宽压力**，让 HubCenter 保持为轻量的控制面协调中枢，避免大文件下载和高频媒体流成为 HubCenter 带宽瓶颈。对于 **知识库分享包、Bot 协作附件、文档群组文件、云工作区/数字资产包**（以及远控屏幕流 `/stream`），采用 **“控制面走 HubBus 拿授权票据，数据面直连优先、不通才经 HubCenter 转发”** 的双通道模型。

### 6.1 控制面与数据面协作时序

```mermaid
sequenceDiagram
    participant DstHub as 接收方 Hub (请求下载)
    participant HC as HubCenter (HubBus 协调端)
    participant SrcHub as 源 Hub (资源持有方)

    Note over DstHub,SrcHub: 阶段一：控制面授权（走 HubBus，严格权限检查）
    DstHub->>HC: Request(topic=file, kind=file.grant_create, scope_id, asset_id)
    HC->>HC: PolicyEngine 检查 Hub策略 + Scope 成员与读权限
    HC->>SrcHub: 转发授权请求（附已验证的 VerifiedActor）
    SrcHub->>SrcHub: 校验资产存在/可见范围/未过期，签发短期 DataGrantTicket
    SrcHub-->>HC: 返回 {grant_id, ticket_token, sha256, size, expires_at, direct_urls, relay_url}
    HC-->>DstHub: 返回 DataGrantTicket

    Note over DstHub,SrcHub: 阶段二：数据面传输（直连优先，不通自动降级经 HubCenter 转发）
    alt direct_urls 非空 且 直连未熔断
        DstHub->>SrcHub: HTTPS GET direct_url (X-Hub-ID + X-Data-Ticket + Range)
        SrcHub->>SrcHub: 二次校验 ticket_token + grant 未吊销/未过期
        SrcHub-->>DstHub: 直接流式传输文件字节（零 HubCenter 带宽开销）
    else 无公网直连地址 或 直连建连超时(3s)/失败
        DstHub->>HC: HTTPS GET /api/v1/hub-bus/data/{grant_id} (X-Hub-ID + X-Data-Ticket + Range)
        HC->>HC: 校验 dst_hub_id + ticket 有效 + 限速
        HC->>SrcHub: 通过 Pull 信道下发高优指令 data.stream_open(grant_id, Range, upload_token)
        SrcHub->>HC: 主动出站 HTTPS POST /api/v1/hub-bus/data/{grant_id}/upload 流式推送字节
        HC-->>DstHub: 内存零落盘流式拼接（io.Pipe）直转给接收方
    end

    DstHub->>DstHub: 流式落盘并强制校验 sha256 + size_bytes
```

### 6.2 强绑定短期票据（`DataGrantTicket`）
票据由**源 Hub 签发**（HubCenter 记录 `grant_id` 与元数据索引 `hub_bus_file_grants`），绝不复用长期用户 Token 或共享密钥：
- **绑定要素**：`grant_id`、`src_hub_id`、`dst_hub_id`、`dst_user_id`、`scope_id`、`asset_kind`（`knowledge` / `collab_file` / `doc_group_file` / `digital_asset` / `rc_stream`）、`asset_id`、`sha256`、`size_bytes`、`expires_at`（默认 5 分钟，支持 `Range` 续传内有效）。
- **权限双重保障**：
  1. **签发前（控制面）**：总线 `PolicyEngine` + 源 Hub 业务规则联合校验 `From` 对该知识库/附件/资产的 `read/download` 权限（含 `visibility_scope`、`visibility_users`、`expires_at`、协作 `accepted` 状态）；无权限直接返回 `BUS_AUTHZ_DENIED`，不签发任何票据。
  2. **下载时（数据面）**：无论走直连还是 HubCenter 转发，源 Hub（以及转发时的 HubCenter）均强制校验 `ticket_token`、调用方 `dst_hub_id` 与 `grant_id` 未被吊销；若资产刚刚取消分享或成员刚被移出，立即返回 `403 BUS_SCOPE_REVOKED`。
- **端到端完整性**：接收方下载完成后强制校验 `sha256` 与 `size_bytes`，即使经由中转节点转发，也能确保数据未被篡改或截断。

### 6.3 直连优先与自动降级策略
| 场景 | 传输路径 | 说明 |
|---|---|---|
| 源 Hub 有公网 HTTPS 地址且可达 | **Hub ↔ Hub 直连** | 零 HubCenter 带宽开销，支持 HTTP `Range` 断点续传与并发分片 |
| 源 Hub 位于内网/NAT 后（`direct_urls` 为空） | **直接走 HubCenter 流式转发** | 不浪费直连探测时间，由源 Hub 主动出站隧道向 HubCenter 推送字节流 |
| 直连建连超时（默认 3s）、DNS/TLS/防火墙失败或 5xx | **自动降级 HubCenter 转发** | 同一张 `ticket_token` 无缝重试转发端点；并将 `src_hub_id` 记入本地直连冷却缓存（60s），避免短时间内反复等待 3s 超时 |
| 远控高频流（`/stream`、`/op`） | **同款直连优先 + 降级隧道** | 凭 `rc.stream_ticket` 优先直连，内网不通时经 HubCenter 双向流隧道转发（不落盘、不进 SQLite 队列） |

### 6.4 HubCenter 带宽减负与护栏机制
1. **直连优先分流**：只要源 Hub 公网可达，数据流 100% 走 Hub ↔ Hub 直连，HubCenter 仅承担 KB 级控制信封与票据签发。
2. **目标 Hub 按 `sha256` 去重缓存**：同一知识库包或群组文档被目标 Hub 上多名用户下载时，优先命中目标 Hub 本地内容寻址缓存，避免重复跨 Hub 拉取。
3. **断点续传与压缩**：数据面强制支持 `Range` 续传与 `gzip/zstd` 压缩，避免网络抖动触发整包重传。
4. **中转兜底限速与隔离**：HubCenter 降级转发通道独立配置**总并发上限、单 Hub/单任务带宽限速**，与控制面 `/send`、`/pull`、`/request` 资源池隔离，防止大流量中转拖慢控制面；并在监控中暴露「直连命中率 / HubCenter 中转带宽占比」。
5. **出站上传安全与断流联动**：`data.stream_open` 下发的 `upload_token` 为单次使用（30s TTL），强绑定 `(grant_id, src_hub_id, expected_range, stream_session_id)`；若接收方 Hub 中途断开连接，HubCenter 立即关闭 `io.Pipe` 写端并终止源 Hub 上传，避免孤儿协程与无效带宽浪费。

---

## 7. 高吞吐与低开销性能设计

总线作为 Hub 内部与跨 Hub 的统一底座，必须满足**高吞吐、低延迟、低 CPU / 内存 / SQLite I/O 开销**：

1. **同 Hub 零拷贝快路径与 `WithTx` 防死锁（Intra-Hub Fast Path）**
   - 当 `To.HubID == "" || To.HubID == selfHubID` 时，**完全跳过编解码、Outbox 落盘与网络栈**：直接以 Go 结构体在内存穿过 `PolicyEngine` 并驱动目标 `Executor.Execute`，单跳开销 < 100µs、近零堆分配。
   - **SQLite 单写者防死锁规则**：因为 Go 标准库 `*sql.Tx` 没有内置 Post-Commit 回调，总线提供托管事务入口 `bus.WithTx(ctx, db, fn)`：跨 Hub 事件在 `tx` 内原子写入 `hub_bus_outbox`；同 Hub 事件暂存在事务作用域内，仅当 `tx.Commit() == nil` 时立即走内存快路径派发，回滚则自动丢弃，彻底规避 SQLite 嵌套写事务死锁。
2. **权限热路径全内存命中（Zero-DB-Hit `PolicyEngine`）**
   - `hub_bus_policies`、`hub_bus_scopes`、`hub_bus_scope_members` 在 Hub 与 HubCenter 均维护 **只读原子快照（`atomic.Pointer` / RCU）**，仅在策略变更或 `UpdatesScope=true` 写操作时增量刷新；常规消息的四维权限检查**零 SQLite 查询**，纯内存纳秒级判定。
   - `hub_bus_inbox_dedup` 采用内存有界 LRU 前置 + SQLite 持久化兜底，热路径去重不阻塞主流程。
3. **微批合并（Micro-Batching）与高优即时冲刷**
   - `POST /api/v1/hub-bus/send`、`/pull`、`/ack` 均原生支持**批量信封数组**（默认单批上限 64–128 条）。
   - Outbox 发送与 HubCenter 入队采用微批汇聚窗口（10ms 或攒够 64 条即刷），在 SQLite WAL 模式（`synchronous=NORMAL`）+ 复用 Prepared Statement 下合并为**单事务批量写入**，将磁盘 fsync 次数降低 1–2 个数量级。
   - **高优绕过等待**：`Priority=2` 控制事件（撤销、吊销、`data.stream_open`）与同步 `Request` 到达时**立即触发冲刷**，不等待 10ms 汇聚窗口。
4. **精确事件唤醒，消灭空轮询与连接重建**
   - HubCenter 按 `dst_hub_id` 维护轻量内存唤醒信号（`chan struct{}`）：有新消息入队立即唤醒正在 `pull` 的目标 Hub（毫秒级送达），无消息时空闲零 CPU、零定时扫表。
   - Hub ↔ HubCenter 复用 HTTP/2 长连接池（后续平滑升级双向流），批量报文启用 `zstd` 压缩与 `sync.Pool` 缓冲区复用，显著降低 TLS 握手与 GC 开销。
5. **优先级隔离、有界协程池与背压**
   - 按 `Priority` 划分独立有界工作池：高优控制面（`Priority=2`：撤销、吊销、Center 回调）与普通异步消息（`Priority=0`：通知、同步）隔离执行，避免突发群发阻塞关键控制事件。
   - 队列长度与并发槽设硬上限，超限时直接返回 `429 BUS_RATE_LIMITED` 实施背压，严禁无界起 goroutine 或无限堆积内存。
6. **载荷体积硬上限与低抖动后台维护**
   - **控制面体积硬上限**：单条 `BusEnvelope` 载荷上限 **64 KiB**、单批 `/send` 请求体上限 **2 MiB**，超过一律返回 `413 BUS_PAYLOAD_TOO_LARGE`，强制大内容走第 6 节 `DataGrantTicket` 数据面，保护 SQLite WAL 与内存占用。
   - 终态队列行与过期去重行采用小批次异步清理（单批 ≤ 500 行、间隔让出写锁），避免大 `DELETE` 锁表影响在线吞吐。

---

## 8. HubCenter 传输与控制协议

所有 Hub ↔ HubCenter 接口严格对齐仓库既有鉴权与容灾约定：
- **鉴权头**：复用 `X-Hub-ID` + `Authorization: Bearer <hub_secret>`（与 `hubcenter/internal/httpapi/llm_routes.go`、`hub/internal/llmservice/maclaw_builtin.go` 保持一致），后端调 `hubs.Service.VerifyHubSecret` 校验。
- **节点标识**：请求头 `X-Hub-Node-ID` 直接复用 `hub/internal/center/service.go` 已持久化的 `hub_installation_id`（`systemKeyInstallationID`），构成 `lease_owner = hub_id + "#" + node_id`，区分多节点逻辑 Hub 集群中的具体实例。
- **多 HubCenter 容灾与 HTTP 客户端**：Hub 侧总线客户端直接复用 `center.Service` 维护的 `BaseURLs` / `ActiveBaseURL` 及 `corelib/remote`（`NewHubHTTPClient`、`hubcenter_candidates`、`hubcenter_probe`）的探测与容灾能力，自动跟随 HubCenter 主备切换，不另设地址配置或重复造 HTTP 探测轮子。

| 方法与路径 | 用途 | 关键语义 |
|---|---|---|
| `POST /api/v1/hub-bus/send` | 批量提交出站信封（1–128 条） | 验签 → 强制覆写 `from.hub_id` → 内存 `PolicyEngine` 逐条四维检查 → 单事务批量幂等入队并精确唤醒目标 Hub；**返回逐条结果数组 `[]EnvelopeResult`（单条越权/拒绝不影响同批其余合法信封）** |
| `POST /api/v1/hub-bus/pull` | 批量拉取入站信封（支持 20s Long-Poll） | 事件唤醒 + 按 `priority DESC, created_at ASC` 与 `ordering_key` 互斥原子租约批量出队，同时携带短超时 `Request` 请求 |
| `POST /api/v1/hub-bus/ack` | 批量回报异步队列消费结果 | 纯异步批量确认：`delivered` / `retryable` / `rejected`（含 `BUS_SCOPE_REVOKED`） |
| `POST /api/v1/hub-bus/request` | 同步短 RPC（5–60s） | 适用于目录查询、实时权限校验、文档列表查询、Center 回调内网 Hub；HA 场景经 SQLite 短表或节点路由唤醒等待方 |
| `POST /api/v1/hub-bus/reply` | 返回同步 `Request` 的响应 | 与异步 `/ack` 解耦，专用于携带同步 RPC 响应载荷与状态码并唤醒调用方 |
| `GET /api/v1/hub-bus/data/{grant_id}` | 数据面降级流式下载 | 仅在直连不可用/失败时触发；校验 `dst_hub_id` 与票据，唤醒源 Hub 出站上传并以 `io.Pipe` 零落盘流式透传（支持 `Range`） |
| `POST /api/v1/hub-bus/data/{grant_id}/upload` | 内网源 Hub 出站流式供数 | 源 Hub 收到 `data.stream_open` 后主动出站推送对应 `Range` 字节流，纯 HTTPS 穿墙、无需独立隧道进程 |
| `GET /api/v1/hub-bus/sync-state` | 策略与 Scope 账本增量对账 | 仅在 `pull` 响应头版本号落后时触发，拉取 `hub_bus_policies` 与 `hub_bus_scopes` 增量，防止长期离线状态漂移 |

> **长连接演进与滚动升级兼容**：
> - **传输演进**：Phase 2 先以 **HTTPS Long-Poll（`pull` 20s）** 落地（穿墙最稳、零连接状态管理成本）；Phase 3+ 可在相同信封协议下无感升级为 Hub 主动发起的 WebSocket / HTTP2 双向流，将投递延迟压至毫秒级。
> - **滚动升级兼容**：Hub、HubCenter 无需同时停机升级；`SchemaVersion` 遵循向前兼容原则（新增可选字段取默认值，旧端忽略未知非必需字段；破坏性变更升版本号并经 `feature.probe` / `pull` 能力头协商）；存量联邦迁移期保留旧端点双跑与特性开关回滚。

### 统一结构化错误码
- `HUB_UNAUTHORIZED`（401）：`hub_id` / `hub_secret` 无效
- `BUS_AUTHZ_DENIED`（403）：发送方或消息内容未通过权限检查（消息被总线直接拦截，不投递）
- `BUS_POLICY_DENIED`（403）：未启用该 `topic` 或未建立互信
- `BUS_SCOPE_DENIED`（403）：`scope_id` 无效、越界或接收方不在授权范围内
- `BUS_SCOPE_REVOKED`（403）：消息在途期间授权已被撤销，接收端复核拒收
- `BUS_RATE_LIMITED`（429）：超出 `rate_limit_per_min`
- `BUS_TARGET_UNKNOWN`（404）：目标 `hub_id` 不存在或已停用
- `BUS_TARGET_OFFLINE`（503）：同步 `Request` 超时且目标 Hub 当前不在线
- `BUS_TTL_EXPIRED`（410）：信封或文件票据已过期

---

## 9. 安全、权限与隔离

1. **零伪造源身份**：HubCenter 接收任何信封时强制覆写 `env.From.HubID = authenticatedHubID`，杜绝 A Hub 冒充 C Hub 发信；同时废除各业务自行维护的 `OriginHub + Secret` 与 `invite-proof` 回调校验。
2. **默认拒绝（Fail-Closed）与双向互信**：默认策略不允许跨 Hub 通信；开启 `require_mutual_trust=1` 时，必须双方 Hub 均在策略中允许该 `topic` 才放行，单边关闭即刻阻断。
3. **作用域强隔离**：
   - `topic=collab` 每一跳校验 `scope_id == collab_id` 且处于 `accepted` 状态，延续现有 `ErrCollabIsolation`（禁止把 A 协作消息转发给 B 协作或未邀请的 Bot）。
   - `topic=agent_share` / `remote_control` / `doc_group` 同样以各自的 `share_id` / `grant_id` / `group_id` 作为 `scope_id` 做强边界校验。
4. **敏感凭据保护**：`agent_share.token_issue` 等携带明文密钥/Token 的信封，在 HubCenter 队列落盘时使用 HubCenter 密钥加密或仅存短期密文并在 `delivered` 后立即擦除。
5. **隐私最小化**：
   - `directory.resolve` 复用 `hub_user_links`，对外仅返回命中结果与脱敏展示名，禁止遍历枚举全量用户；支持 `discoverable=0` 隐藏。
   - 跨 Hub `xcollab-` 唤醒回合不注入 Bot 主人私有 1:1 聊天历史（已在 `corelib/agentservice/parent_history.go` 的 `hubCollabSessionKey` 落地）。
6. **未建交邀请防骚扰（`ScopeCreate` 保护）**：针对尚无 `accepted` 关系的 `ScopeCreate` 类请求（`collab.invite` / `doc_group.invite` / `rc.invite` / `agent_share.request`），单独施加更严格限流（按发送方用户每小时上限、单对 Hub 未决 `pending` 邀请数上限），并支持用户 `discoverable=0` 与接收方 Hub 拒绝陌生 Hub 邀请策略。
7. **可观测性、审计与紧急熔断（Kill-Switch）**：
   - **审计**：所有被拦截请求（`BUS_AUTHZ_DENIED` / `BUS_POLICY_DENIED` / `BUS_SCOPE_DENIED`）与高危操作（撤销、迁移、远控邀请）写入 `hub_bus_audit_log`。
   - **实时熔断**：HubCenter 管理台可按全局 / 单 Hub / 单 Topic 一键下发熔断（`enabled=0`），`PolicyEngine` 即刻拦截，无需重启任何 Hub。
   - **核心指标**：按 `dst_hub_id` 与 `topic` 暴露队列深度、P95 投递延迟、权限拒绝率、死信数与租约超时回收数。

---

## 10. 渐进迁移与落地计划

| 阶段 | 目标与接入业务 | 交付物 | 验收标准（Exit Criteria） |
|---|---|---|---|
| **Phase 1：通讯总线契约 + 执行体挂载（本地模式）** | 抽出 `Bus` / `Executor` / `PolicyEngine` 契约，将 `collab.go` 拆为 `CollabExecutor` 挂载到总线 | `corelib/hubbus`、`hub/internal/hubbus`（LocalRouter + PolicyEngine + 本地 Scope 账本）、`CollabExecutor` 接入 `bus.Mount` / `bus.Emit` | 现有 `TestCollab*` 全绿；`CollabExecutor` 内无任何 Hub 内/外分支；单 Hub 零回归 |
| **Phase 2：HubCenter 协调端 + 跨 Hub Bot 协作** | 建好 HubCenter 通讯端，打通跨 Hub Bot 邀请/消息/回复/委派 | `hubcenter/internal/hubbus`（SQLite 队列/策略/Scope 账本/目录/审计/`clusterbridge` 覆盖）、`/api/v1/hub-bus/*`、Hub `OutboxWorker` + `PullWorker`、`collab_remote_bots` | 双 Hub 集成测试通过：离线蓄水补投、同 Scope 保序、重复投递幂等、伪造源 Hub 拒收、未授权事件在 `PolicyEngine` 拦截、死信回传 `bus.delivery_failed` |
| **Phase 3：收编高痛点存量联邦 + 直连优先数据面** | 1) `AgentShareExecutor` 挂载（消灭 4s 丢撤销缺陷）<br>2) `CenterControlExecutor` 挂载（打通内网 Hub 用户核验/迁移/市场鉴权）<br>3) `file` 票据 + 直连优先/降级转发数据面 | `hub_bus_file_grants`、`hub_bus_agent_share_events`、直连/降级下载客户端、兼容旧端点双跑开关 | Agent Share 离线重启不丢 Token 撤销；内网 Hub 可完成 `user_exists` 与 `skillmarket_auth`；8MB 下载直连优先（零 HubCenter 带宽）、直连超时自动降级转发、吊销即时返回 403 |
| **Phase 4：收编其余执行体 + 扩展新能力** | 1) `DocGroupExecutor` 资料库群组挂载<br>2) `RemoteControlExecutor` 控制面挂载（数据面走 `rc.stream_ticket` 直连优先）<br>3) `AssetShareExecutor`（知识库/云工作区/数字资产）与 `authz`/`feature`/`notify` 挂载 | 清理旧 `companionFederation` / `remoteControlFederation` 重复代码，保留过渡期兼容适配器 | 新增跨 Hub 能力只需实现 `Executor` 并 `bus.Mount`，声明 `AuthzSpec` 即可同时具备 Hub 内与跨 Hub 能力 |

---

## 11. 实现状态（2026-12-30）

已完成总线底座、协调端、运行时、后台 Worker、数据面与业务桥接层的完整代码实现并通过测试：

- **`corelib/hubbus/`**：`types.go`、`payload.go`、`policy.go`（RCU `atomic.Pointer` 四维权限引擎）、`schema.go`（纯关系型 SQLite DDL 与载荷拆解/还原）、`compress.go`（`zstd` 阈值 1 KiB 压缩与有界防炸弹解压）、`hubbus_test.go`。
- **`hubcenter/internal/hubbus/`**：`store.go`（队列/租约/保序/退避/死信/`hub_user_links` 寻址）、`service.go`（批量逐条判定、防冒充、精确唤醒、`io.Pipe` 单次 `upload_token` 中转、`relaySem` 并发上限 32、`ScopeCreate` 30 次/小时防刷、原子指标统计）、`handlers.go`（含 `Content-Encoding: zstd` 解压与错误码 HTTP 映射）、`admin_handlers.go`（含 `GET /api/admin/hub-bus/metrics`）、`hubbus_test.go`、`hardening_test.go`。
- **HubCenter 接入**：`hubcenter/internal/app/bootstrap.go`（自动建表、加载快照、挂载 `/api/v1/hub-bus/*` 与 `/api/admin/hub-bus/*`）、`hubcenter/internal/clusterbridge/policies.go`（纳入 `hub_bus_*` CDC 同步策略）。
- **`hub/internal/hubbus/`**：`store.go`（Outbox/LRU+SQLite 去重/本地 Scope 副本/`collab_remote_bots`/小批清理）、`bus.go`（零拷贝快路径、`WithTx`、`EmitToScope`、撤销态复核）、`client.go`（发送侧 `zstd` 压缩）、`data_client.go`（直连优先 3s 建连/TLS/响应头超时 + 60s 冷却 + 降级转发 + `sha256` 校验）、`data_server.go`（源 Hub 数据票据签发/吊销、直连 `Range` 路由与 NAT `data.stream_open` 反向上传）、`workers.go`（`RunWorkers` + `NewCenterControlExecutorAll` 覆盖全部 5 个回调）、`executors.go`、`agentshare_bridge.go`、`collab_bridge.go`、`domain_bridges.go` 及全部测试（含 `data_server_test.go`）。
- **Hub 接入**：`hub/internal/app/app.go` 与 `hub/internal/app/bootstrap.go`（挂载 `HubBus` / `HubBusTransport` / `HubBusData`、`CenterControlExecutorAll`、`NewFileGrantExecutor`、`MountStandardExecutors`、直连路由 `/api/v1/hub-bus/direct-data/`、`RunWorkers` 随 `App.Close()` 优雅退出，并调用 `httpapi.ConfigureHubBus(localBus)`）。
- **Phase 3 双跑接线（已完成）**：`hub/internal/httpapi/hubbus_hook.go`（含 `resolveLogicalHubID` 逻辑 `hub_id` 解析）已将 `agent_share_federation.go`（`revoke`/`pause`/`models_updated`）、`bot_collab_handler.go`（跨 Hub `directory.resolve` + 唯一命中入队 + 多 Hub 冲突返候选项）、`remote_control_federation.go`（`rc.invite`）及 `mobile_document_group_remote.go`（`doc_group.invite`/`revoke`）接入 HubBus 双跑。
- **后续收尾**：待线上双跑验证且存量关系补齐逻辑 `hub_id` 后，可逐步下线旧直连 HTTP 重试代码并切换到纯 HubBus 驱动。
