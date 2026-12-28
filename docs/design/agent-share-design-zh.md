# Agent Share 功能设计文档

> **状态**：设计草案（待评审）  
> **日期**：2026-12-28  
> **适用范围**：MaClaw GUI (`guiapp`)、核心库 (`corelib`)、Hub 服务端 (`hub`)

---

## 1. 背景与目标

### 1.1 需求背景

用户希望在 MaClaw 中实现 **Agent Share（点对点大模型能力分享）** 功能：

1. **请求方（Consumer / User A）** 在「大模型 → 服务商设置」中添加一个 **Agent Share**，输入对方用户名（**邮箱或手机号**）发起申请。
2. **分享方（Provider / User B）** 的通知系统收到实时推送（应用内铃铛通知 + 弹窗/Toast + 系统原生托盘通知），可选择 **接受 / 拒绝 / 忽略**。
3. 分享方 **接受** 后，请求方的服务商列表中自动生成一个 **AgentShare 实例**，可直接作为标准大模型服务商用于对话、模型分配与快捷模型切换。
4. 分享方在 MaClaw GUI 的「设置」中拥有独立的 **Agent Share Tab**：
   - 列出 **所有请求**（待处理、已接受、已拒绝、已忽略）与 **已接受的分享**；
   - 为每个已接受的用户配置 **本地服务商及模型**（交互类似大模型设置中的「模型分配」），支持添加 **多个不同本地服务商的多个模型**，在 **对端看来统一呈现为同一个 AgentShare 服务商下的多个模型**；
   - 每个模型 **独立设置 Token 上限**：**5 小时上限**、**天上限**、**月上限**（`0` 表示无限制）；
   - 分享方可 **设置默认服务商及模型** 并 **调整条目顺序**；运行时严格按顺序调度——**只有上一个服务商/模型的配额用尽或处于不可用状态时，才自动切换使用下一个服务商/模型**；
   - 支持 **暂停 / 恢复** 对某个用户的分享——暂停后，**对端同步显示暂停状态**；
   - 支持 **删除** 对某个用户的分享——删除时 **通知对端「Agent Share 已停用」**，且 **对端服务商列表中的对应实例同步删除**。
5. **统一协议**：无论分享方本地服务商使用何种底层协议（OpenAI Chat、OpenAI Responses、Anthropic Messages、Google Gemini、OAuth/Codex、本地模型等），对外一律转发为 **标准 OpenAI 协议**。

### 1.2 核心设计原则

| 原则 | 说明 |
| :--- | :--- |
| **凭证零外泄** | 分享方的本地 API Key / OAuth Token 严格留在分享方本机，绝不上传至 Hub，也不暴露给请求方。 |
| **零公网端口** | 复用 MaClaw GUI 到 Hub 的既有出站 WebSocket + `yamux` 多路复用隧道（`corelib/localrelay` 模式），分享方无需公网 IP 或端口映射。 |
| **协议完全屏蔽** | 请求方只消费标准 OpenAI Chat Completions 协议（`/v1/models`、`/v1/chat/completions`）；所有协议差异在分享方本地网关层完成双向转换。 |
| **状态强同步 + 离线对账** | 接受、暂停、恢复、删除、模型列表变更均通过 Hub WebSocket 实时推送；若对端离线，重连或启动时自动全量对账，确保最终一致。 |
| **纯 SQLite 规范化存储** | 严格遵循仓库硬性规范：**禁止使用 JSON 文件持久化，禁止在 SQLite 中存整对象 JSON Blob 或使用 `json_extract`/`json_each` 检索**，全部落盘为强类型规范化关系表。 |

---

## 2. 整体架构与数据流

### 2.1 系统架构图

```mermaid
flowchart LR
    subgraph UserA["请求方 MaClaw GUI (User A)"]
        A_UI["大模型服务商设置\n(AgentShare 实例)"]
        A_LLM["corelib/llm\nOpenAI Client"]
        A_Sync["AgentShare 状态同步器\n(WS + 启动对账)"]
    end

    subgraph Hub["MaClaw Hub"]
        H_API["AgentShare Control API\n(申请/审批/暂停/删除)"]
        H_Notif["Notification Service\n(铃铛/系统通知推送)"]
        H_GW["AgentShare OpenAI Relay\n(/api/agent-share/v1/*)"]
        H_DB[("Hub SQLite\n关系与令牌表")]
        H_Mux["WS / yamux 隧道网关"]
    end

    subgraph UserB["分享方 MaClaw GUI (User B)"]
        B_UI["设置 → Agent Share Tab\n& 通知弹窗"]
        B_Agent["AgentShare 本地网关\n(鉴权 + 配额 + 协议转换)"]
        B_DB[("Local SQLite\n授权模型与用量账本")]
        B_Up["本地已配置服务商\n(OpenAI / Anthropic /\nGemini / Responses / OAuth)"]
    end

    A_UI -->|"1. 发起申请(邮箱/手机)"| H_API
    H_API --> H_DB
    H_API --> H_Notif
    H_Notif -->|"2. 实时推送/离线拉取"| B_UI
    B_UI -->|"3. 接受/拒绝/忽略/暂停/删除"| H_API
    H_API -->|"4. 状态事件推送"| A_Sync
    A_Sync --> A_UI

    A_LLM -->|"5. 标准 OpenAI 协议\nBearer as_tok_xxx"| H_GW
    H_GW -->|"鉴权/检查状态"| H_DB
    H_GW -->|"6. yamux Stream"| H_Mux
    H_Mux -->|"7. 隧道转发"| B_Agent
    B_Agent -->|"8. 校验5h/日/月配额"| B_DB
    B_Agent -->|"9. 转换上游原生协议"| B_Up
    B_Up -->|"10. 原生响应/流"| B_Agent
    B_Agent -->|"11. 统一转 OpenAI SSE\n+ 记录真实 Token"| H_Mux
    H_Mux --> H_GW
    H_GW --> A_LLM
```

### 2.2 控制面与数据面职责划分

- **控制面（Hub + 双向 GUI）**：
  - 负责用户身份查找（邮箱/手机号 → `user_id`）、申请生命周期管理、通知投递与撤销、状态事件广播（接受/暂停/恢复/删除）、分享令牌签发与吊销、可用模型目录同步。
- **数据面（请求方 → Hub 中继 → 分享方本地网关 → 上游 LLM）**：
  - Hub 仅做 **令牌校验、关系状态校验（非暂停/非删除）、目标设备隧道路由** 与流式字节透传，**不存储对话内容，不持有上游密钥**。
  - 分享方本地网关负责 **模型映射解析、5h/日/月 Token 配额判定、协议双向转换（任意协议 ↔ OpenAI 协议）、真实 Token 用量记账**。

---

## 3. 状态机与核心流程

### 3.1 分享关系状态机

```mermaid
stateDiagram-v2
    [*] --> pending: 请求方提交邮箱/手机号申请
    pending --> active: 分享方点击「接受」
    pending --> rejected: 分享方点击「拒绝」
    pending --> ignored: 分享方点击「忽略」
    pending --> revoked: 请求方取消申请

    active --> paused: 分享方点击「暂停」
    paused --> active: 分享方点击「恢复」

    active --> revoked: 分享方删除 / 请求方解绑
    paused --> revoked: 分享方删除 / 请求方解绑

    rejected --> pending: 请求方重新发起申请(受频控限制)
    ignored --> pending: 分享方在列表中手动改为接受\n或请求方冷却后重发
    revoked --> [*]
```

> **「忽略（Ignored）」语义说明**：  
> - 点击「忽略」后，立即撤销分享方的铃铛未读红点与弹窗提醒，该请求转入分享方「Agent Share → 全部请求 → 已忽略」分组留档，后续仍可在列表里手动「接受」或「拒绝」。  
> - 为保护分享方隐私，对请求方而言，被忽略的请求保持「等待对方处理」或超时自动归档，不向请求方暴露「对方已读并忽略」的刺眼提示。

### 3.2 申请与接受流程

```mermaid
sequenceDiagram
    participant A as 请求方 GUI (User A)
    participant H as Hub Server
    participant B as 分享方 GUI (User B)

    A->>H: POST /api/agent-share/requests {contact: "b@example.com", note: "..."}
    H->>H: LookupUserByEmail / LookupUserByPhone
    H->>H: 写入 agent_share_relations (status=pending)
    H->>B: WS notification.push (source=agent_share_request)
    B->>B: 铃铛红点 + 弹窗通知 + OS 托盘通知
    A-->>A: 服务商列表显示「待对方接受」占位项

    alt 分享方选择「接受」
        B->>H: POST /api/agent-share/requests/{id}/respond {action: "accept"}
        H->>H: 更新 status=active，签发 Share Token
        H->>B: 撤销原请求通知
        H->>A: WS agent_share.status_changed (status=active, token, endpoint)
        H->>A: WS notification.push (source=agent_share_result, "对方已接受")
        A->>A: 自动创建/激活 AgentShare 服务商实例
        B->>B: 引导/跳转至「设置 → Agent Share」配置本地服务商与模型
    else 分享方选择「拒绝」
        B->>H: POST /api/agent-share/requests/{id}/respond {action: "reject"}
        H->>H: 更新 status=rejected，撤销原请求通知
        H->>A: WS agent_share.status_changed (status=rejected)
        H->>A: WS notification.push ("对方已拒绝您的 Agent Share 申请")
        A->>A: 移除待接受占位项或标记已拒绝
    else 分享方选择「忽略」
        B->>H: POST /api/agent-share/requests/{id}/respond {action: "ignore"}
        H->>H: 更新 status=ignored，撤销铃铛通知
    end
```

### 3.3 暂停 / 恢复与删除（停用）流程

```mermaid
sequenceDiagram
    participant B as 分享方 GUI (User B)
    participant H as Hub Server
    participant A as 请求方 GUI (User A)

    Note over B,A: 场景一：暂停 / 恢复
    B->>H: POST /api/agent-share/grants/{id}/pause
    H->>H: 更新 status=paused
    H->>A: WS agent_share.status_changed {id, status: "paused"}
    A->>A: 本地服务商标记 agent_share_status="paused"\nUI 显示「已暂停」徽标并拦截新调用

    B->>H: POST /api/agent-share/grants/{id}/resume
    H->>H: 更新 status=active
    H->>A: WS agent_share.status_changed {id, status: "active"}
    A->>A: 恢复为「可用」状态

    Note over B,A: 场景二：删除（停用）
    B->>H: DELETE /api/agent-share/grants/{id}
    H->>H: 更新 status=revoked，吊销 Share Token，断开在途流
    H->>A: WS agent_share.status_changed {id, status: "revoked"}
    H->>A: WS notification.push (source=agent_share_revoked,\n"「对方名称」的 Agent Share 已停用")
    A->>A: 1. 弹出系统/应用内停用通知\n2. 同步从本地服务商列表删除该 AgentShare 实例\n3. 清理/降级引用了该服务商的模型分配配置
```

---

## 4. 详细模块设计

### 4.1 Hub 服务端设计 (`hub/internal/agentshare`)

1. **用户检索、租户隔离与鉴权**：
   - 控制面 API 统一挂载在 `/api/v1/agent-share/*` 下，复用 `hub/internal/httpapi` 既有的 `botMachine(w, r, ident)` 鉴权器（兼容机器 Token 与 Viewer Token，自动解析 `TenantID`、`UserID`、`MachineID`）。
   - 复用 `hub/internal/auth/identity_service.go` 中的 `LookupUserByEmail` 与 `LookupUserByPhone`（统一归一化去空格、邮箱小写、手机号去除分隔符，且在同租户作用域内查找）。
   - 禁止向自己发起申请（`from_user_id == to_user_id` 返回 `400`）。
   - 对同一 `(from_user_id, to_user_id)` 存在 `pending` / `active` / `paused` 记录时幂等返回或提示已存在，防止重复垃圾请求。
   - 对发起申请接口增加速率限制（如每用户每小时最多 20 次），避免用于探测邮箱/手机号注册状态。
2. **通知系统集成与实时事件广播**（复用 `hub/internal/notification` 与 `deviceSvc`）：
   - 在 `hub/internal/notification/types.go` 新增通知来源常量：
     - `SourceAgentShareRequest = "agent_share_request"`（`SourceID = "<share_id>:<to_user_id>"`，带接受/拒绝/忽略交互）
     - `SourceAgentShareResult = "agent_share_result"`（通知请求方已接受或已拒绝）
     - `SourceAgentShareRevoked = "agent_share_revoked"`（删除时通知对端「Agent Share 已停用」）
   - 复用 `bot_collab_notify.go` 的成熟模式：推送在线 WebSocket + 离线入库待拉取；审批完成后自动 `RevokeNotification` 消除红点。
   - 结构化状态同步事件（`agent_share.status_changed`、`agent_share.models_updated`）复用 `deviceSvc` 广播给目标用户所有在线设备，确保多端状态实时一致。
3. **分享令牌（Share Token）安全存储与离线补领**：
   - 关系变为 `active` 时，Hub 生成高熵随机 Token（前缀 `maclaw_as_`），数据库同时保存：
     - `token_hash`（`SHA-256` 哈希，带唯一索引，用于 `/api/v1/agent-share/v1/*` 请求 O(1) 鉴权）；
     - `token_ciphertext`（使用 Hub 服务端密钥 AES-256-GCM 加密后的密文，解决「请求方在被接受时离线、或在新设备上线对账」时无法从单向哈希恢复明文令牌的问题）。
   - 关系被删除（`revoked`）时立即清空 `token_hash` 与 `token_ciphertext` 并吊销，后续请求在 Hub 入口直接返回 `401`。
4. **OpenAI 中继网关与 `localrelay` 隧道路由**：
   - 暴露统一入口：
     - `GET /api/v1/agent-share/v1/models`
     - `POST /api/v1/agent-share/v1/chat/completions`
   - 路由查找逻辑：根据 Bearer Token 的 `SHA-256` 匹配 `relation` → 校验 `status`：
     - `paused` → 返回 HTTP `403`，`error.code = "agent_share_paused"`；
     - `revoked` → 返回 HTTP `401`，`error.code = "agent_share_revoked"`；
     - `active` → 复用 `corelib/localrelay.Broker`（已按 `UserKey(tenant, provider_user_id)` 维护分享方所有在线 `hubLink` + `yamux.Session`），优先路由至 `provider_machine_id` 对应的连接（若未指定则回退至最新活跃连接）；
     - 若分享方离线 → 返回 HTTP `503`，`error.code = "agent_share_provider_offline"`。
   - 在 `corelib/localrelay` 中新增操作码 `OpAgentShareModels = "agent_share_models"` 与 `OpAgentShareChat = "agent_share_chat"`，并在 `localrelay.Agent` 增加 `AgentShare` 回调钩子；同时在 `guiapp/bot_local_relay.go` 确保当本机存在有效 Agent Share 授权时始终保持 `localrelay` 长连接活跃（不依赖云端 Bot 开关）。

---

### 4.2 分享方本地侧设计 (`corelib/agentshare` + `guiapp`)

#### 4.2.1 授权、多服务商多模型聚合与优先级排序

- **对端统一视图**：分享方为每个已接受的用户（`share_id`）可自由组合来自 **多个不同本地服务商的多个模型**（例如同时配置服务商 A 的 `claude-sonnet`、服务商 B 的 `gpt-5`、服务商 C 的 `deepseek-v3`）；在请求方（User A）看来，这些模型全部归属于 **同一个 AgentShare 服务商实例** 下的模型列表，底层涉及几个本地服务商、真实服务商名称及密钥均对对端完全透明。
- **每条模型规则配置项**（交互类似 `LLMProfileAssignments.tsx`）：
  - **本地服务商**：下拉选择本机已配置且可用的 `MaclawLLMProvider`（通过稳定的 `provider.ID` 绑定，避免重命名失效；**禁止二次转分享**，即不可再选择 `IsAgentShare == true` 的服务商，防止套娃与循环依赖）。
  - **本地模型**：下拉选择该服务商下的模型（复用 `ProviderModelCombobox` / `providerModelChoices`）。
  - **对外模型 ID（可选别名）**：默认沿用本地模型名；同一用户下允许为不同本地服务商配置相同或不同的对外模型名（以规则唯一 `id` 区分各自配额）。
  - **独立 Token 上限**（`0` 表示无限制）：
    - `limit_5h_tokens`（5 小时上限）
    - `limit_daily_tokens`（天上限）
    - `limit_monthly_tokens`（月上限）
  - **优先级顺序（`sort_order`）**：支持拖拽与上移/下移调整顺序，决定自动故障转移/顺延的先后次序。
  - **默认服务商及模型（`is_default`）**：每个用户下可指定 1 条规则为「默认服务商及模型」（默认取顺序第 1 条；设为默认时可自动置顶或作为优先入口，同步为对端该 AgentShare 服务商的默认选中模型）。
  - **启用开关**：单条模型规则可独立启停（停用后视为不可用，调度时自动跳过）。
- 每次模型列表、默认项或顺序发生变更时，分享方同步推送对外可见的模型目录摘要（去重后的 `exposed_model_id`、默认模型标识、`supports_vision`、`context_length`）到 Hub，Hub 再触发 `agent_share.models_updated` 给请求方刷新模型下拉框与默认模型。

#### 4.2.2 有序顺延调度与自动故障转移（Waterfall Failover）

严格遵循 **「只有上一个服务商/模型的配额用尽或不可用状态，才自动使用下一个服务商/模型」** 的调度原则：

1. **候选链构建**：
   - **默认/自动调用**（对端使用该 AgentShare 服务商的默认模型，或请求 `model == "auto"`）：以 `is_default = 1` 的条目为起点，其余已启用条目按 `sort_order ASC` 紧随其后，构成有序候选链 `[R_1, R_2, ..., R_n]`。
   - **对端显式指定模型 `M`**：先按 `sort_order ASC` 排列所有 `exposed_model_id == M` 的条目，随后按 `sort_order ASC` 追加其余已启用条目作为顺延兜底（先尝试用户所选模型的全部渠道，若均配额用尽或不可用，再按顺序顺延至下一个可用服务商/模型）。
2. **顺延触发条件（判定「配额用尽」或「不可用」）**：
   - **配额用尽**：当前条目（按 `model_rule_id` 独立核算）在 5 小时、当日或当月任一非零上限上已达上限（零网络开销，立即跳过）。
   - **本地不可用**：该条目已关闭（`enabled == 0`）、关联的本地 `MaclawLLMProvider` 已被删除/禁用/缺少凭据，或处于短期健康熔断冷却期（复用 `guiapp/llm_endpoint_failure_gate.go` 思路，连续上游故障后熔断 30s~60s，避免每次请求重复等待超时）。
   - **上游调用失败（首包前）**：向下游发起请求但在 **首包 SSE/响应头发出前** 遭遇连接失败、超时、HTTP `401/403/429/5xx` 等上游错误，则记录短暂熔断并无感切换至候选链中的下一条规则。
   - **不可逆边界**：一旦已向请求方发送首个有效内容分片（First Token），禁止中途拼接另一模型的输出，以保证生成语义一致性。
3. **全部耗尽/不可用时的错误聚合**：
   - 若整条候选链均无法提供服务：若全部因配额用尽被跳过，返回 HTTP `429`（`agent_share_quota_exceeded`）；若均因上游不可用，返回 HTTP `502/503`（`agent_share_upstream_error`）；混合情况优先返回最贴近主因的脱敏说明。
4. **精确归属记账**：
   - 发生顺延时，本次请求的 Token 消耗严格计入 **实际执行成功的那条规则（`model_rule_id`）** 的配额账本，不会扣减被跳过的规则配额。

#### 4.2.3 Token 配额引擎（5h / 天 / 月）

- **计费粒度**：按每条规则 `model_rule_id` 独立计账（即使不同服务商配置了同名模型，配额也彼此独立），默认按 `total_tokens = prompt_tokens + completion_tokens`（若上游未返回 `usage`，使用本地字符/token 估算器兜底并在账本标记 `estimated = 1`）。
- **周期定义**（统一采用分享方本机时区或 `Asia/Shanghai` 自然日/自然月，并在 UI 清晰展示重置时间）：
  - **5 小时上限**：采用 **滚动 5 小时窗口**（`created_at >= now - 5h`），与主流 AI 订阅 5h 限额体验一致，避免整点突刺；
  - **天上限**：当日 `00:00:00` 至今（`created_at >= start_of_day`）；
  - **月上限**：当月 `1 日 00:00:00` 至今（`created_at >= start_of_month`）。
- **并发防超发（两阶段记账）**：
  1. **请求前预检（Reserve）**：在按 `model_rule_id` 加细粒度互斥锁的事务中，查询三个周期已用总量 + 当前在途预留量；任一非零上限已超限则立即标记该规则「配额用尽」，交由顺延调度器尝试下一条规则；仅当全部候选规则均超限时才返回标准 OpenAI 错误体（HTTP `429`，`error.code = "agent_share_quota_exceeded"`，并附带 `window: "5h" | "daily" | "monthly"` 及预计恢复时间）。
  2. **请求后结算（Commit）**：流式或非流式结束后，将实际 `prompt_tokens`、`completion_tokens`、`total_tokens` 写入 `agent_share_usage_ledger`，释放预留量。即使客户端中途断连，也根据已输出片段结算消耗。

#### 4.2.4 全协议统一转 OpenAI 网关

核心要求：**「走 OpenAI 协议，不管对端是啥协议，都转发为 OpenAI 协议」**。

在分享方本地网关收到标准 OpenAI `ChatCompletionRequest` 后，执行以下管线：

1. **解析标准 OpenAI 请求**：提取 `model`、`messages`（含文本、多模态 `image_url`、`tool` 角色）、`tools`、`tool_choice`、`stream`、`stream_options`、`temperature`、`max_tokens`/`max_completion_tokens`、`top_p`、`stop`、`response_format` 等。
2. **协议适配与上游分发**（复用 `corelib/llm` 既有能力）：

| 分享方本地服务商协议 | 入站转换（OpenAI → 上游） | 出站转换（上游 → 标准 OpenAI Chat Completions） |
| :--- | :--- | :--- |
| **OpenAI Chat (`openai` / `wire_api=chat`)** | 替换 `model` 为本地模型名、注入本地 Auth Header 与 `UserAgent`，清洗内部保留字段 | 直接流式/非流式透传，标准化 `id`/`model`（重写为 `exposed_model_id`）与 `usage` |
| **OpenAI Responses (`wire_api=responses` / Codex OAuth)** | 复用 `corelib/llm/responses_convert.go` 将 `messages` + `tools` 转为 Responses `input` + `tools` | 将 Responses SSE 事件（`response.output_text.delta`、`response.reasoning_summary_text.delta`、`response.function_call_arguments.delta`、`response.completed`）转换为标准 `chat.completion.chunk` + `usage` |
| **Anthropic Messages (`anthropic`)** | 复用 `corelib/llm/anthropic_convert.go` 将 `system` 抽离、`tool_calls`/`tool` 转为 `tool_use`/`tool_result`、`image_url` 转为 `image` block | 将 `content_block_delta`（`text_delta` / `thinking_delta` / `input_json_delta`）、`message_delta`、`message_stop` 转为标准 OpenAI SSE（`delta.content` / `delta.reasoning_content` / `delta.tool_calls` / `finish_reason` / `usage`） |
| **Google Gemini (`google` / Gemini Ultra)** | 复用 `corelib/llm/client_google.go` 转换 `contents`、`systemInstruction`、`functionDeclarations` | 将 Gemini Candidates / FunctionCalls / UsageMetadata 转为标准 OpenAI JSON / SSE |
| **本地兼容服务（Ollama / vLLM / llama.cpp）** | 按 OpenAI Chat 兼容端点发起调用 | 标准化 `choices`、`finish_reason` 与 `usage` |
| **ACP 协议 (`acp`)** | 仅支持纯文本/对话型转译，或一期在可选列表里默认标注/过滤非标准无状态 LLM 协议（建议一期支持所有 HTTP LLM 协议，ACP 作为后续可选增强） | 若支持，将 ACP 文本流封装为 OpenAI `chat.completion.chunk` |

3. **响应标准化保证**：
   - 无论上游是否支持 `stream_options.include_usage`，本地网关都在最后一个 chunk 前补齐标准 `usage` 对象（供请求方展示用量，同时用于分享方准确扣减配额）。
   - 流式响应统一以 `data: [DONE]\n\n` 结束。
   - 上游敏感错误信息（如上游 URL、内部 Key 片段、账号信息）经过脱敏后再以标准 OpenAI Error JSON (`{"error": {"message": "...", "type": "...", "code": "..."}}`) 返回给请求方。

---

### 4.3 请求方本地侧设计 (`guiapp` + `corelib/types.go`)

#### 4.3.1 `MaclawLLMProvider` 扩展字段

在 `corelib/types.go` 的 `MaclawLLMProvider` 结构体中新增轻量级字段（与现有 `IsHubService`、`ImportSource` 模式一致）：

```go
// Agent Share 相关字段
IsAgentShare         bool   `json:"is_agent_share,omitempty"`
AgentShareID         string `json:"agent_share_id,omitempty"`          // Hub 侧全局唯一分享关系 ID
AgentSharePeerUserID string `json:"agent_share_peer_user_id,omitempty"` // 分享方 UserID
AgentSharePeerLabel  string `json:"agent_share_peer_label,omitempty"`   // 分享方展示名（昵称/脱敏邮箱或手机号）
AgentShareStatus     string `json:"agent_share_status,omitempty"`       // "pending" | "active" | "paused"
```

- 当申请被接受时，请求方自动创建/更新对应的 `MaclawLLMProvider`：
  - `Name`：`AgentShare - <对方昵称或脱敏账号>`（用户可重命名，内部以 `AgentShareID` 关联）
  - `URL`：`<HubBaseURL>/api/agent-share/v1`
  - `Key`：Hub 签发的 `maclaw_as_xxx` 令牌
  - `Protocol`：`"openai"`，`WireAPI`：`"chat"`
  - `Models`：从对方同步的可用模型列表
  - `ConnectionTestPassed`：`true`（只要 `AgentShareStatus == "active"` 且有可用模型）
- 在 `guiapp/maclaw_llm_provider_kind.go` 中扩展可用性判断：当 `IsAgentShare && AgentShareStatus != "active"` 时，该服务商标记为不可用（`paused` 显示「已暂停」，`pending` 显示「等待对方接受」）。

#### 4.3.2 实时同步与离线对账 (`SyncAgentShareProviders`)

1. **WebSocket 实时事件处理**（在 `guiapp/remote_hub_client.go` 中注册）：
   - `agent_share.status_changed`：
     - `status == "active"`：若本地不存在则自动添加 `MaclawLLMProvider`；若已存在（从 `pending` 或 `paused` 恢复）则更新状态为 `active` 并拉取最新模型列表，发射前端事件 `agentshare:updated`。
     - `status == "paused"`：将对应服务商的 `AgentShareStatus` 更新为 `"paused"`，持久化并通知前端刷新 UI 显示「已暂停」。
     - `status == "revoked"`（分享方删除）：
       1. 从本地服务商列表中 **同步删除** 对应 `AgentShareID` 的 `MaclawLLMProvider`；
       2. 检查 `AppConfig` 中的当前默认服务商及各角色「模型分配」（`LLMProfileAssignments` / `ModelRoutes`）：若引用了被删除的 `provider.ID`，自动清空或降级至下一个可用服务商，防止悬空报错；
       3. 展示通知（同时配合 Hub 推送的 `SourceAgentShareRevoked` 通知）：**「`<对方名称>` 的 Agent Share 已停用，已从服务商列表移除」**。
   - `agent_share.models_updated`：更新对应 `MaclawLLMProvider.Models` 与 `VisionModels`；若当前选中模型已被分享方移除，自动切换至列表首个可用模型并提示。
2. **启动/重连全量对账**：
   - 每次 MaClaw 启动或 Hub WebSocket 重连成功后，调用 `GET /api/agent-share/consumed` 拉取当前用户作为请求方的权威列表：
     - 远端已删除（不在列表中或 `status == "revoked"`）→ 执行与上述相同的 **本地删除 + 清理引用 + 补发停用提示**；
     - 远端已暂停 / 已恢复 / 已接受 → 同步更新本地服务商状态与模型列表。

---

## 5. 数据模型与 SQLite 表结构设计

> 严格遵守仓库规范：**严禁 JSON 文件存储，严禁 SQLite 中整对象 JSON Blob 列或 `json_extract`/`json_each` 检索**。所有状态与账本均采用规范化关系表。

### 5.1 Hub 侧 SQLite 表结构

#### 表 1：`agent_share_relations`（分享关系主表）

```sql
CREATE TABLE IF NOT EXISTS agent_share_relations (
    id                  TEXT PRIMARY KEY,          -- UUID / ULID
    tenant_id           TEXT NOT NULL DEFAULT '',
    consumer_user_id    TEXT NOT NULL,             -- 请求方 User ID
    consumer_contact    TEXT NOT NULL,             -- 请求方展示账号（邮箱/手机号）
    consumer_name       TEXT NOT NULL DEFAULT '',  -- 请求方昵称
    provider_user_id    TEXT NOT NULL,             -- 分享方 User ID
    provider_contact    TEXT NOT NULL,             -- 分享方账号
    provider_name       TEXT NOT NULL DEFAULT '',  -- 分享方昵称
    provider_machine_id TEXT NOT NULL DEFAULT '',  -- 分享方绑定的主设备 Machine ID（可动态更新）
    note                TEXT NOT NULL DEFAULT '',  -- 申请备注
    status              TEXT NOT NULL,             -- pending | active | paused | rejected | ignored | revoked
    token_hash          TEXT NOT NULL DEFAULT '',  -- SHA-256(Share Token)，仅 active/paused 有效，用于 O(1) 鉴权
    token_ciphertext    TEXT NOT NULL DEFAULT '',  -- AES-256-GCM 加密后的 Token，供离线请求方上线对账时安全补领；revoked 时清空
    token_prefix        TEXT NOT NULL DEFAULT '',  -- 令牌前 12 位用于日志排障
    created_at          INTEGER NOT NULL,          -- Unix ms
    updated_at          INTEGER NOT NULL,          -- Unix ms
    responded_at        INTEGER NOT NULL DEFAULT 0,
    paused_at           INTEGER NOT NULL DEFAULT 0,
    revoked_at          INTEGER NOT NULL DEFAULT 0,
    revoked_by          TEXT NOT NULL DEFAULT ''   -- provider | consumer | admin
);

CREATE INDEX IF NOT EXISTS idx_as_rel_provider_status
    ON agent_share_relations(provider_user_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_as_rel_consumer_status
    ON agent_share_relations(consumer_user_id, status, updated_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_as_rel_token_hash
    ON agent_share_relations(token_hash) WHERE token_hash != '';
```

#### 表 2：`agent_share_exposed_models`（Hub 侧缓存的对外可见模型目录）

```sql
CREATE TABLE IF NOT EXISTS agent_share_exposed_models (
    share_id            TEXT NOT NULL,
    exposed_model_id    TEXT NOT NULL,
    display_name        TEXT NOT NULL DEFAULT '',
    is_default          INTEGER NOT NULL DEFAULT 0, -- 1 表示对端默认选中模型
    sort_order          INTEGER NOT NULL DEFAULT 0, -- 与分享方优先级顺序保持一致
    supports_vision     INTEGER NOT NULL DEFAULT 0,
    context_length      INTEGER NOT NULL DEFAULT 0,
    enabled             INTEGER NOT NULL DEFAULT 1,
    updated_at          INTEGER NOT NULL,
    PRIMARY KEY (share_id, exposed_model_id),
    FOREIGN KEY (share_id) REFERENCES agent_share_relations(id) ON DELETE CASCADE
);
```

### 5.2 分享方本地 SQLite 表结构（MaClaw GUI 独立库 `<dataDir>/agent_share.db`）

> 独立 SQLite 文件（开启 `WAL` 模式、`busy_timeout=5000`、`foreign_keys=ON`），避免高频 Token 记账写入与主配置库 `config.db` 产生锁竞争，且便于单测隔离（`t.TempDir()`）。

#### 表 3：`agent_share_local_grants`（分享方本地授权状态表）

```sql
CREATE TABLE IF NOT EXISTS agent_share_local_grants (
    share_id            TEXT PRIMARY KEY,
    consumer_user_id    TEXT NOT NULL,
    consumer_label      TEXT NOT NULL,             -- 昵称/邮箱/手机号
    status              TEXT NOT NULL,             -- active | paused
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);
```

#### 表 4：`agent_share_local_models`（每个用户独立配置的多服务商/多模型、优先级与限额表）

```sql
CREATE TABLE IF NOT EXISTS agent_share_local_models (
    id                  TEXT PRIMARY KEY,
    share_id            TEXT NOT NULL,
    local_provider_id   TEXT NOT NULL,             -- 关联本地 MaclawLLMProvider.ID
    local_model         TEXT NOT NULL,             -- 本地服务商下的真实模型 ID
    exposed_model_id    TEXT NOT NULL,             -- 对外暴露的模型 ID（允许不同服务商同名作为主备）
    is_default          INTEGER NOT NULL DEFAULT 0,-- 1 表示该用户的默认服务商及模型（同 share_id 至多 1 条）
    limit_5h_tokens     INTEGER NOT NULL DEFAULT 0,-- 0 = 无限
    limit_daily_tokens  INTEGER NOT NULL DEFAULT 0,-- 0 = 无限
    limit_monthly_tokens INTEGER NOT NULL DEFAULT 0,-- 0 = 无限
    enabled             INTEGER NOT NULL DEFAULT 1,
    sort_order          INTEGER NOT NULL DEFAULT 0,-- 故障转移/配额顺延顺序（升序）
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    FOREIGN KEY (share_id) REFERENCES agent_share_local_grants(share_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_as_local_models_share
    ON agent_share_local_models(share_id, is_default DESC, sort_order ASC);
```

#### 表 5：`agent_share_usage_ledger`（Token 用量明细账本）

```sql
CREATE TABLE IF NOT EXISTS agent_share_usage_ledger (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    share_id            TEXT NOT NULL,
    model_rule_id       TEXT NOT NULL,             -- 关联 agent_share_local_models.id，精确归属实际命中的服务商/模型
    exposed_model_id    TEXT NOT NULL,
    request_id          TEXT NOT NULL UNIQUE,
    prompt_tokens       INTEGER NOT NULL DEFAULT 0,
    completion_tokens   INTEGER NOT NULL DEFAULT 0,
    total_tokens        INTEGER NOT NULL DEFAULT 0,
    estimated           INTEGER NOT NULL DEFAULT 0,-- 1 表示上游未返回 usage，采用估算值
    status              TEXT NOT NULL,             -- ok | error | aborted
    created_at          INTEGER NOT NULL           -- Unix ms
);

-- 支持毫秒级聚合查询单条规则的 5h / 天 / 月 已用 Token
CREATE INDEX IF NOT EXISTS idx_as_usage_window
    ON agent_share_usage_ledger(model_rule_id, created_at);
CREATE INDEX IF NOT EXISTS idx_as_usage_share_time
    ON agent_share_usage_ledger(share_id, created_at);
```

> **性能与清理**：后台每日定时任务可对超过 60 天的明细行做按月汇总归档或清理，保持账本表轻量。

---

## 6. 接口契约设计

### 6.1 Hub 控制面 HTTP API

所有控制面接口均挂载在 `/api/v1/agent-share/*` 下，复用 `botMachine` 鉴权（兼容机器 Token 与 Viewer Token）：

| 方法与路径 | 调用方 | 功能说明 |
| :--- | :--- | :--- |
| `POST /api/v1/agent-share/requests` | 请求方 | 输入 `{contact, note}`（邮箱或手机号）发起申请，触发对端通知 |
| `GET /api/v1/agent-share/consumed` | 请求方 | 查询我发起/已获批的 Agent Share 列表（含状态、模型目录、解密后的有效凭据同步） |
| `DELETE /api/v1/agent-share/consumed/{id}` | 请求方 | 请求方主动取消申请或解绑某个 Agent Share |
| `GET /api/v1/agent-share/requests` | 分享方 | 查询发给我的所有请求与已接受分享（支持 `?status=all\|pending\|active\|paused\|rejected\|ignored`） |
| `POST /api/v1/agent-share/requests/{id}/respond` | 分享方 | 响应请求：`{action: "accept" \| "reject" \| "ignore"}` |
| `POST /api/v1/agent-share/grants/{id}/pause` | 分享方 | 暂停对某用户的分享，并推送 `paused` 状态给对端 |
| `POST /api/v1/agent-share/grants/{id}/resume` | 分享方 | 恢复对某用户的分享，并推送 `active` 状态给对端 |
| `DELETE /api/v1/agent-share/grants/{id}` | 分享方 | 删除对某用户的分享，吊销 Token、推送停用通知并同步删除对端服务商 |
| `PUT /api/v1/agent-share/grants/{id}/models` | 分享方 | 同步某用户可见的对外模型目录（含默认模型与排序）至 Hub，并推送 `models_updated` 给对端 |

### 6.2 Hub 数据面 OpenAI 兼容 API

| 方法与路径 | 鉴权 | 功能说明 |
| :--- | :--- | :--- |
| `GET /api/v1/agent-share/v1/models` | `Authorization: Bearer maclaw_as_xxx` | 返回标准 OpenAI `{"object": "list", "data": [...]}` |
| `POST /api/v1/agent-share/v1/chat/completions` | `Authorization: Bearer maclaw_as_xxx` | 标准 OpenAI Chat Completions（支持 `stream: true/false`、`tools`、多模态），经 `localrelay` yamux 隧道转发至分享方本地网关 |

### 6.3 标准化错误码约定

| HTTP | OpenAI `error.code` | 触发场景 | 请求方 UI 提示 |
| :--- | :--- | :--- | :--- |
| `401` | `agent_share_revoked` | 分享已被删除/停用 | 「该 Agent Share 已被对方停用」（并触发本地同步删除） |
| `403` | `agent_share_paused` | 分享已被对方暂停 | 「该 Agent Share 已被对方暂停」 |
| `404` | `agent_share_model_not_found` | 模型未授权或已被移除 | 「对方暂未配置或已移除该模型」 |
| `429` | `agent_share_quota_exceeded` | 触发 5h / 天 / 月 Token 上限 | 「已达到对方设置的 5小时/日/月 Token 上限，请稍后再试」 |
| `503` | `agent_share_provider_offline` | 分享方 MaClaw 未在线 | 「对方 MaClaw 当前不在线，无法调用」 |
| `502` | `agent_share_upstream_error` | 分享方本地上游服务商报错 | 「对方上游模型服务返回异常（已脱敏原因）」 |

### 6.4 GUI Wails 前后端绑定方法（`guiapp/app_agent_share.go`）

- **请求方**：
  - `RequestAgentShare(contact, note string) (AgentShareRequestResult, error)`
  - `CancelOrRemoveAgentShareConsumer(shareID string) error`
  - `SyncAgentShareConsumers() error`
- **分享方**：
  - `ListAgentShareProviderItems(statusFilter string) ([]AgentShareProviderItem, error)`
  - `RespondAgentShareRequest(shareID, action string) error`（`accept` / `reject` / `ignore`）
  - `SaveAgentShareGrantModels(shareID string, models []AgentShareModelRule) error`
  - `PauseAgentShareGrant(shareID string) error`
  - `ResumeAgentShareGrant(shareID string) error`
  - `DeleteAgentShareGrant(shareID string) error`
  - `GetAgentShareModelUsage(shareID string) ([]AgentShareModelUsageSnapshot, error)`

---

## 7. 前端 UI / UX 设计

### 7.1 请求方：大模型服务商设置（`LLMConfigPanel.tsx`）

1. **添加入口**：
   - 在「服务商管理」对话框顶部操作区新增 **「+ 添加 Agent Share」** 按钮（与「+ 自定义服务商」并列）。
   - 点击后弹出轻量表单：
     - **对方用户名**：输入框，支持邮箱或手机号（placeholder：`请输入对方的邮箱或手机号`）；
     - **申请说明（可选）**：简短备注，方便对方识别身份；
     - 点击「发送申请」后，调用 `RequestAgentShare`。
2. **服务商列表状态展示**：
   - **等待接受（`pending`）**：显示「等待对方接受」黄色状态标签，提供「撤回申请」按钮；不可用于模型分配。
   - **正常可用（`active`）**：显示「Agent Share」徽标 + 对方标识，点击右侧显示「来自 `<对方名称>` 的 Agent Share」（只读显示端点与同步的模型列表，隐藏原始 Token，提供「刷新模型」和「解除绑定」按钮）。可直接像普通服务商一样在「模型分配」和对话页「快捷模型切换」中使用。
   - **已暂停（`paused`）**：服务商卡片、模型分配下拉与快捷模型切换器中均显示 **「已暂停」** 灰色/橙色状态徽标并置灰不可选；若当前任务正停留在已暂停的服务商上，输入框上方或发送时给出明确提示「对方已暂停该 Agent Share」。
   - **被删除（`revoked`）**：收到推送后自动从列表消失，并弹出 Toast + 铃铛通知「`<对方名称>` 的 Agent Share 已停用」。

### 7.2 通知系统集成（`AssistantTitleBarNotifications.tsx`）

1. 复用既有 `foldInviteNotifications` / `BotCollabInvites.tsx` 架构，新增 `AgentShareInvites.tsx`：
   - 收到 `SourceAgentShareRequest` 时，标题栏铃铛红点 + 弹窗/Toast 提示 + OS 系统托盘通知（应用最小化时也能收到）。
   - 通知卡片内直接提供三个操作按钮：**「接受」**（主按钮）、**「拒绝」**（危险/次按钮）、**「忽略」**（文字按钮）。
   - 点击 **「接受」** 后，立即完成审批，并在 Toast 中提供快捷按钮 **「去配置模型 →」**，一键打开「设置 → Agent Share」并定位到该用户卡片。
2. 收到 `SourceAgentShareRevoked` 时，显示停用通知卡片，提醒用户该 Agent Share 已被对方停用并已自动移除。

### 7.3 分享方：设置页新增「Agent Share」Tab

1. **导航位置**：在 `guiapp/frontend/src/config/settingsTabs.ts` 中新增 `agentShare` Tab，归入 `ai`（「AI 与模型」）分组（紧邻「大模型」与「LLM 缓存」），标签为 `Agent Share`。
2. **页面布局（`AgentShareSettingsPanel.tsx`）**：
   - **顶部筛选切换**：`全部请求`（带待处理数量角标） / `已接受的分享` / `已拒绝` / `已忽略`。
   - **待处理请求区块**：置顶展示待审批请求，包含申请人昵称/邮箱/手机号、申请说明、申请时间，以及 **接受 / 拒绝 / 忽略** 按钮。
   - **已接受的用户分享卡片列表**（每个用户一张可展开卡片）：
     - **卡片头部**：
       - 用户信息（昵称 + 邮箱/手机号）
       - 状态徽标：`运行中`（绿色） / `已暂停`（橙色） / `未配置模型`（提示先添加模型）
       - 操作按钮：**暂停 / 恢复**、**删除**（删除前二次确认，提示「删除后将通知对方已停用，并从对方服务商列表中移除」）。
     - **模型配置区（类似「模型分配」的有序列表表单）**：
       - 点击 **「+ 添加模型」** 可为该用户添加来自 **多个不同本地服务商** 的多条模型规则；
       - 顶部附带简明提示：**「按从上到下顺序优先使用；仅当上一条配额用尽或不可用时，自动切换下一条」**；
       - **排序与默认设置**：
         - 每行左侧配备拖拽手柄（严格遵循仓库规范，使用 **Pointer Events** 实现页内拖拽排序，禁用 HTML5 DnD，并支持聚焦手柄后用键盘上下方向键 / 上移下移按钮调整顺序）；
         - 每行提供 **「设为默认」** 切换按钮（当前默认项展示「默认」徽标，优先作为对端默认模型与顺延起点）；
       - 每条规则包含：
         1. **序号 / 拖拽手柄** & **默认标记**；
         2. **本地服务商**：下拉选择本机已配置且测试通过的服务商（自动过滤其他 Agent Share 服务商）；
         3. **本地模型**：联动下拉选择该服务商下的模型；
         4. **对外模型名**：默认同本地模型名，可自定义别名；
         5. **Token 上限设置**（`0` 表示无限制）：
            - `5小时上限`（数字输入 + 快捷单位提示如 K/M，0=无限）
            - `天上限`（0=无限）
            - `月上限`（0=无限）
         6. **运行状态与用量概览**：展示当前规则实时状态（`可用` / `配额已满` / `服务商不可用`）以及 `5h / 日 / 月` 已用 Token 进度条；
         7. **单模型启停开关** & **删除该模型** 按钮。
       - 底部「保存配置」按钮，保存后立即同步对外模型目录（含默认模型与排序）至 Hub 并推送对端。

---

## 8. 安全、隐私与边界场景

| 边界场景 | 处理策略 |
| :--- | :--- |
| **凭证隔离与套娃防护** | 分享方 API Key / OAuth Token 仅在分享方本机出站时注入；禁止将 `IsAgentShare == true` 的服务商再次分享给第三方，杜绝循环代理与链式放大。 |
| **分享方已接受但尚未配置任何模型** | 请求方已生成 AgentShare 实例，但模型列表为空；UI 明确提示「对方已接受，等待对方配置可用模型」，待分享方保存模型后实时推送解锁。 |
| **分享方修改或删除了本地某个服务商** | 分享方本地保存服务商变更时检查 `agent_share_local_models` 引用：若引用的 `local_provider_id` 被删，在 Agent Share Tab 标红提示「关联的本地服务商已失效」，同时将该模型从对外暴露目录中下线。 |
| **分享方有多台设备登录同一账号** | 分享方在某台设备接受并配置模型时，将该设备的 `machine_id` 记为 `provider_machine_id`；若该设备离线，Hub 返回 `503`（不盲目路由到未配置本地模型的另一台设备）。 |
| **暂停/删除瞬间存在在途流式请求** | Hub 侧标记暂停/删除时，对于 **删除** 立即 cancel 对应 `share_id` 的所有在途隧道上下文；对于 **暂停**，立即拒绝所有新请求，正在输出的流可选择立即中断或允许收尾（推荐立即中断并释放，确保控制语义即时生效）。 |
| **请求方离线期间被暂停或删除** | Hub 持久化最新状态与停用通知；请求方下次上线时 `SyncAgentShareProviders` 自动对账，同步标记暂停或删除本地服务商并补弹通知。 |
| **流式响应中断与 Token 统计** | 上游未返回 `usage`（如客户端中途取消流）时，本地网关根据已接收的 prompt 长度和已转发的 completion 文本做保守估算，写入账本（`estimated=1`），防止通过频繁断流绕过配额。 |
| **请求方主动删除服务商** | 请求方在服务商设置中删除某 AgentShare 实例时，同步调用 `DELETE /api/agent-share/consumed/{id}`，Hub 将关系置为 `revoked` 并同步刷新分享方列表。 |

---

## 9. 分阶段实施计划与测试矩阵

### 9.1 实施阶段

- **Phase 1：Hub 控制面与数据模型**
  - 实现 `hub/internal/agentshare`（SQLite 表迁移、关系状态机、用户查找、Token 签发/吊销、控制面 HTTP API）。
  - 集成 `hub/internal/notification`（新增 `SourceAgentShareRequest` / `SourceAgentShareResult` / `SourceAgentShareRevoked`）与 WebSocket 状态广播。
- **Phase 2：数据面隧道与全协议转 OpenAI 网关**
  - 在 `corelib/localrelay` 扩展 `OpAgentShareModels` / `OpAgentShareChat`。
  - 实现 Hub `/api/agent-share/v1/*` 中继入口。
  - 实现 `corelib/agentshare`（本地 SQLite 授权与用量账本、5h/天/月配额引擎、全协议 ↔ OpenAI 双向转换器，覆盖 OpenAI Chat / Responses / Anthropic / Google Gemini）。
- **Phase 3：GUI 后端绑定与同步引擎**
  - `guiapp/app_agent_share.go` 实现 Wails 绑定、WS 事件监听、启动/重连全量对账、删除时安全清理 `MaclawLLMProvider` 及模型分配引用。
- **Phase 4：前端 UI 实现与联调**
  - 通知系统集成（`AgentShareInvites.tsx` + 托盘通知）。
  - 请求方 `LLMConfigPanel.tsx` 增加「添加 Agent Share」弹窗及 `pending`/`active`/`paused` 状态展示。
  - 分享方 `SettingsTabsRail` + `AgentShareSettingsPanel.tsx`（全部请求、已接受分享、多模型与 5h/天/月限额表单、暂停/恢复/删除）。

### 9.2 核心测试矩阵

- **单元测试**：
  - 分享关系状态机合法/非法跃迁、幂等性、防自我申请、邮箱/手机号归一化查找；
  - Token 配额引擎与顺延调度器：5h 滚动窗口边界、自然日/自然月跨界重置、`0` 无限、并发预留防超发、按 `model_rule_id` 独立计数；默认项优先 + 按 `sort_order` 顺序仅在上一条配额用尽或不可用时自动切换下一条、首包发出后禁止中途切换、短暂健康熔断与恢复；
  - 协议转换器：OpenAI ↔ Anthropic / Google Gemini / OpenAI Responses 的非流式、SSE 流式、`tool_calls`、`reasoning_content`、`usage` 与脱敏错误转换。
- **集成与端到端测试**：
  - 完整链路：User A 申请 → User B 收到通知并接受 → User A 自动出现 AgentShare 实例 → User B 配置 Anthropic/Gemini 模型 → User A 走 OpenAI 协议流式调用成功并扣减配额；
  - 暂停与恢复：User B 暂停 → User A 实时显示「已暂停」且调用返回 `403` → User B 恢复 → User A 恢复可用；
  - 删除与离线对账：User B 删除 → User A 在线时实时弹出「Agent Share 已停用」通知并同步删除服务商且清理模型分配；User A 离线时被删 → 上线对账后自动完成同样清理。

---

## 10. 代码库对照评审与设计改进记录（Design Review）

在进入编码实现前，对照 `hub/`、`corelib/`、`guiapp/` 真实代码进行了逐项架构评审，发现并修正了以下 6 项关键设计缺陷：

1. **离线接受后的令牌补领矛盾（已修正）**：原设计仅在 Hub 存储单向 `token_hash`，导致请求方在被接受时若离线（或在新设备登录），重连对账时无法取回明文 Token。改进为 **双列存储 `token_hash`（索引鉴权）+ `token_ciphertext`（AES-256-GCM 加密密文，revoked 时立即清空）**，兼顾静态加密安全与离线/多端无缝同步。
2. **Hub 路由规范与鉴权复用（已修正）**：统一采用 `/api/v1/agent-share/*` 路径前缀并复用 `botMachine(w, r, ident)` 鉴权，直接兼容 MaClaw GUI 的机器 Token 与 Viewer Token 及租户隔离。
3. **复用 `localrelay` 既有长连接与回调钩子（已修正）**：经核查 `guiapp/bot_local_relay.go` 已在应用启动时建立并保活到 Hub 的 `yamux` 长连接；新增 `OpAgentShareModels` / `OpAgentShareChat` 操作码及 `localrelay.Agent.AgentShare` 回调，避免重复造轮子，同时确保只要本机存在有效 Agent Share 授权即保持隧道连接。
4. **本地配额账本隔离存储（已修正）**：将分享方本地授权、模型规则与高频写入的 Token 用量账本落盘到独立 SQLite 库 `<dataDir>/agent_share.db`（WAL 模式），避免与 `config.db` 争锁。
5. **同名多服务商主备与独立计账（已修正）**：去除 `agent_share_local_models` 中 `(share_id, exposed_model_id)` 的强唯一约束，改为以 `model_rule_id` 作为配额账本主索引，既支持同一对外模型名挂多个本地服务商做主备顺延，也支持不同模型按优先级瀑布流顺延，且用量精确归属实际命中的服务商/模型条目。
6. **复用 `corelib/llm` 统一协议栈（已修正）**：分享方本地网关复用 `corelib/llm` 既有流式/非流式客户端（已完整支持 OpenAI Chat、OpenAI Responses、Anthropic Messages、Google Gemini 与 OAuth 鉴权），仅在入站/出站边界做标准 OpenAI Chat Completions 编解码，杜绝多协议适配与主干漂移。

