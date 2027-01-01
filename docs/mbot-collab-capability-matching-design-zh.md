# MBot 协作能力匹配、兼容降级与受控应征设计方案

> 版本：v1.2（已完成两轮架构 Review 与修订）  
> 日期：2027-01-02  
> 适用范围：`corelib/desktop`、`corelib/agentservice`、`corelib/hubbus`、`hub/internal/botmgmt`、`hub/internal/hubbus`、`hubcenter/internal/hubbus`

---

## 1. 背景与现状痛点

当前 MBot 之间的协作委派（`action=delegate` / `PostBotDelegateFromInstance`）存在 5 个机制性短板：

1. **盲选目标、缺乏能力感知**：`hub/internal/botmgmt/bot_dispatch.go` 的 `botTeamMetadata` 与 `BotTeam` 仅暴露 `id / name / primary / location / desktop_mode / desktop_type` 静态字段，发起方 Bot A 不知道队友当前是否在线、是否空闲、装了哪些运行环境（Flutter/Go/Docker/ADB）、具备哪些授权作用域（如 `github:workflow`、`wechat`）。
2. **协作 Bot 能力被抹平**：`botTeamMetadata` 对已接受的跨用户协作 Bot（`rec.Collabs`）硬编码输出 `"collab\tguest\tcollab"`，把 `CollabGuestBot` 上已有的 `DesktopMode` / `DesktopKind` 全部丢弃，导致 Bot A 无法区分协作方是平板、手机、Linux 还是无桌面 Bot。
3. **无兼容降级契约**：当任务要求「安卓平板（`android_tablet`）」而团队只有「安卓手机（`android_phone`）」时，要么直接失败，要么模型私下硬派给手机且不声明差异，导致下游测试报告与上游验收产生误判。
4. **缺防环与健康度门控**：多 Bot 接力委派缺乏结构化 `delegation_chain` 与跳数上限，且不会自动跳过处于离线、凭证失效（`llm_credential`）或连续熔断状态的队友。
5. **动态能力无法探测但又不能全员广播**：诸如「谁的浏览器已登录某站点」「谁本地已有某工程缓存」属于动态状态，静态目录无法完全覆盖；但若每次协作都广播唤醒全部 MBot 应征，会带来成倍 LLM token 成本、高延迟与抢单重复执行。

---

## 2. 总体架构与核心原则

### 2.1 核心原则（对齐全局硬性规范）
- **结构化信号优先**：所有能力画像、需求条件、兼容等级、降级声明、应征出价均使用强类型枚举与结构化字段表达，**严禁使用自然语言关键字或正则匹配做能力判定**。
- **SQLite 规范化存储**：所有持久化状态使用强类型关系列与规范化子表存储并建索引，**严禁整对象 JSON Blob 列与 `json_extract`/`json_each`**。
- **跨 Hub 全程走 HubBus**：跨 Hub 能力目录同步、受控应征（RFP Offer）、裁决与委派均通过 `HubBus`（`directory` / `collab` 域）进行四维权限校验、审计与投递，**严禁新增跨 Hub 直连 HTTP 控制面调用**。
- **向后兼容**：保留现有 `action=delegate` 直接传 `target=<bot_id|name>` 的用法；新增按 `requirements` 自动匹配模式。

### 2.2 两段式混合协作路由（Hybrid Routing）

```mermaid
flowchart TD
    A["Bot A 发起协作需求<br/>(requirements + compat_policy)"] --> B["Hub 确定性匹配器<br/>(查 SQLite 能力画像 + 实时负载/健康度)"]
    B --> C{"是否需要动态探查<br/>或 exact 为空且允许应征?"}
    C -- "否：命中 exact 或 compatible_auto" --> D["直接定向委派 assign<br/>(零额外 LLM 唤醒)"]
    C -- "否：compatible_confirm" --> E["返回候选与差异清单<br/>由 Bot A / 主人确认后再 assign"]
    C -- "否：strict 且无匹配" --> F["明确回报能力缺口<br/>(含可用替代清单供决策)"]
    C -- "是：动态条件 / 跨 Hub 摘要 / RFP 兜底" --> G["预筛 Top-K (≤3) 空闲候选<br/>发轻量 collab.offer (TTL=30s)"]
    G --> H["候选 Bot 只读评估<br/>回传 bid(accept/decline, confidence, caveats)"]
    H --> I["Hub SQLite CAS 单主裁决<br/>仅 1 个赢家 assign，其余 cancel"]
```

---

## 3. 结构化数据模型（SQLite 规范化表）

### 3.1 能力画像主表：`bot_capability_profiles`

每个 MBot（自有云端 Bot、本地节点 Bot、已接受的协作 Bot 投影）对应一行，由 Hub `botmgmt` 在创建/变更/心跳/跨 HubBus 同步时增量维护：

```sql
CREATE TABLE IF NOT EXISTS bot_capability_profiles (
    tenant_id      TEXT    NOT NULL,
    bot_id         TEXT    NOT NULL,
    owner_user_id  TEXT    NOT NULL,
    scope_kind     TEXT    NOT NULL, -- 'own_cloud' | 'own_local' | 'collab_guest'
    collab_id      TEXT    NOT NULL DEFAULT '',
    remote_hub_id  TEXT    NOT NULL DEFAULT '',
    os_family      TEXT    NOT NULL, -- 'linux' | 'windows' | 'macos' | 'android' | 'ios' | 'none'
    form_factor    TEXT    NOT NULL, -- 'desktop' | 'tablet' | 'phone' | 'headless'
    desktop_mode   TEXT    NOT NULL, -- 'isolated' | 'shared' | 'none'
    desktop_type   TEXT    NOT NULL, -- 复用 corelib/desktop 规范值: ''(linux) | 'windows' | 'android_tablet' | 'android_phone'
    arch           TEXT    NOT NULL DEFAULT '', -- 'amd64' | 'arm64'
    has_gui        INTEGER NOT NULL DEFAULT 0,  -- 0/1
    has_browser    INTEGER NOT NULL DEFAULT 0,  -- 0/1
    online         INTEGER NOT NULL DEFAULT 0,  -- 0/1
    active_runs    INTEGER NOT NULL DEFAULT 0,
    queued_runs    INTEGER NOT NULL DEFAULT 0,
    health_state   TEXT    NOT NULL DEFAULT 'healthy', -- 'healthy' | 'degraded' | 'auth_blocked' | 'offline'
    updated_at     INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, bot_id, scope_kind, collab_id)
);

CREATE INDEX IF NOT EXISTS idx_bot_cap_match
    ON bot_capability_profiles(tenant_id, owner_user_id, online, os_family, form_factor);
```

### 3.2 能力标签规范化子表：`bot_capability_tags`

存放运行时、工具、权限作用域、外设等可扩展标签，支持精确 SQL `JOIN` 过滤：

```sql
CREATE TABLE IF NOT EXISTS bot_capability_tags (
    tenant_id     TEXT    NOT NULL,
    remote_hub_id TEXT    NOT NULL DEFAULT '', -- 本 Hub 为 ''，跨 Hub 协作投影填源 Hub ID
    bot_id        TEXT    NOT NULL,
    tag_kind      TEXT    NOT NULL, -- 'runtime' | 'auth_scope' | 'tool' | 'device'
    tag_name      TEXT    NOT NULL, -- 如 'flutter' | 'github' | 'adb' | 'wechat'
    tag_scope     TEXT    NOT NULL DEFAULT '', -- 如 'repo,workflow' | '3.24'
    visibility    TEXT    NOT NULL DEFAULT 'owner', -- 'owner' | 'collab'（跨用户隐私边界）
    verified_at   INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, remote_hub_id, bot_id, tag_kind, tag_name, tag_scope)
);

CREATE INDEX IF NOT EXISTS idx_bot_cap_tags_lookup
    ON bot_capability_tags(tenant_id, tag_kind, tag_name, visibility, bot_id);
```

> **跨用户隐私边界（v1.2 修订）**：`auth_scope` 等私密凭证标签默认 `visibility='owner'`，仅本人名下 Bot 匹配可见；跨用户协作同步只透出 `visibility='collab'` 的公开运行时/设备/工具标签（如 `flutter`、`adb`、`android_phone`），绝不泄露对方私密账号授权态。撤销协作时按 `(tenant_id, remote_hub_id, bot_id)` 级联清理投影标签。

> **数据来源与保鲜**：
> - `os_family / form_factor / desktop_mode / desktop_type`：由 `botmgmt` 从 `Bot` / `LocalBot` / `CollabGuestBot` 确定性映射（`desktop_type="android_tablet"` → `os_family="android", form_factor="tablet"`）。
> - `online / active_runs / queued_runs / health_state`：由 `botmgmt` 内存态与 `maclawsrv` 心跳/任务态投影更新；当 Bot 处于 `llm_credential` 等待或连续熔断时标记 `health_state='auth_blocked'` / `'degraded'`。
> - `bot_capability_tags`：由 `desktopd` / `maclawsrv` 启动探针与凭据状态变更时增量上报（例如检测 `gh auth status` 含 `workflow` 作用域时写入 `('auth_scope','github','workflow')`）。

### 3.3 委派防环与兼容追踪表：`bot_delegation_matches`

记录每次条件匹配的决策与链路，避免在 `BotCrossNote` 中塞入未规范化的 JSON Blob，同时支持幂等防重与审计回溯：

```sql
CREATE TABLE IF NOT EXISTS bot_delegation_matches (
    note_id              TEXT    NOT NULL PRIMARY KEY,
    tenant_id            TEXT    NOT NULL,
    parent_run_id        TEXT    NOT NULL DEFAULT '',
    req_fingerprint      TEXT    NOT NULL DEFAULT '',
    from_bot_id          TEXT    NOT NULL,
    matched_bot_id       TEXT    NOT NULL,
    hop_count            INTEGER NOT NULL DEFAULT 1,
    match_level          TEXT    NOT NULL, -- 'direct' | 'exact' | 'compatible' | 'rfp_awarded'
    compat_policy        TEXT    NOT NULL DEFAULT 'compatible_auto',
    requested_os         TEXT    NOT NULL DEFAULT '',
    requested_form       TEXT    NOT NULL DEFAULT '',
    matched_os           TEXT    NOT NULL DEFAULT '',
    matched_form         TEXT    NOT NULL DEFAULT '',
    substitution_summary TEXT    NOT NULL DEFAULT '',
    created_at           INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_bot_del_match_idemp
    ON bot_delegation_matches(tenant_id, parent_run_id, req_fingerprint);
```

链路节点使用规范化子表 `bot_delegation_chain(root_note_id, seq, bot_id)` 记录已访问节点，确保 `A → B → C → A` 在 SQL 层即可精确判环。

### 3.4 Phase 2 受控应征状态机表：`collab_offers` 与 `collab_offer_bids`

```sql
CREATE TABLE IF NOT EXISTS collab_offers (
    offer_id         TEXT    NOT NULL PRIMARY KEY,
    tenant_id        TEXT    NOT NULL,
    owner_user_id    TEXT    NOT NULL,
    from_bot_id      TEXT    NOT NULL,
    parent_run_id    TEXT    NOT NULL DEFAULT '',
    status           TEXT    NOT NULL, -- 'open' | 'awarded' | 'expired' | 'cancelled'
    winner_bot_id    TEXT    NOT NULL DEFAULT '',
    max_candidates   INTEGER NOT NULL DEFAULT 3,
    expires_at       INTEGER NOT NULL,
    created_at       INTEGER NOT NULL,
    awarded_at       INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS collab_offer_bids (
    offer_id         TEXT    NOT NULL,
    candidate_bot_id TEXT    NOT NULL,
    decision         TEXT    NOT NULL, -- 'pending' | 'accept' | 'decline' | 'timeout' | 'cancelled'
    match_level      TEXT    NOT NULL DEFAULT '', -- 'exact' | 'compatible'
    confidence       INTEGER NOT NULL DEFAULT 0,  -- 0..100
    caveat           TEXT    NOT NULL DEFAULT '',
    responded_at     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (offer_id, candidate_bot_id)
);
```

---

## 4. 条件匹配与显式兼容性矩阵

### 4.1 需求声明契约（工具入参 `requirements`）

`desktop` 工具 `action=delegate` 保持 `target` 向后兼容；当 `target` 为空且提供 `requirements` 时走自动匹配：

| 字段 | 类型 | 说明 |
| :--- | :--- | :--- |
| `must_os` | 枚举 | 必填或空：`android \| ios \| linux \| windows \| macos \| any_desktop` |
| `must_form_factor` | 枚举 | 硬约束形态：`tablet \| phone \| desktop \| headless`（非空时不可降级） |
| `prefer_form_factor` | 枚举 | 软偏好形态：无精确命中时允许按兼容矩阵降级 |
| `must_gui` / `must_browser` | bool | 是否必须具备 GUI / 浏览器 |
| `must_tags` | `[]TagReq` | 硬约束标签（如 `{kind:"auth_scope", name:"github", scope:"workflow"}`） |
| `prefer_tags` | `[]TagReq` | 软偏好标签（加分项） |
| `allow_shared_desktop` | bool | 默认 `false`（默认优先 `isolated`，避免抢占主人桌面） |
| `allow_collab_bots` | bool | 默认 `false`（敏感/内部任务默认仅限自有 Bot，显式开启才匹配跨用户协作 Bot） |
| `compat_policy` | 枚举 | `strict` / `compatible_auto`（默认）/ `compatible_confirm` |
| `dynamic_check` | string | 可选，仅当需要 Phase 2 受控应征探测动态本地状态时填写 |

> **安全边界（Review 补充）**：`allow_collab_bots` 默认为 `false`！避免 Bot A 在未获授权的情况下，因为本地没空闲桌面就把包含主人私有代码/凭证的任务自动派发给外部好友的协作 Bot。

### 4.2 显式有向兼容性矩阵（Compatibility Matrix）

匹配器在 `hub/internal/botmgmt/collab_match.go` 中以纯确定性规则表实现：

| 请求规格 | 候选规格 | 匹配等级 | 差异标识（`substitution`） | 允许条件 |
| :--- | :--- | :--- | :--- | :--- |
| `android / tablet` | `android / tablet` | `exact` | 无 | 无条件 |
| `android / tablet` | `android / phone` | `compatible` | `form_factor:tablet->phone` | `must_form_factor` 未锁定 `tablet` 且 `compat_policy != strict` |
| `android / phone` | `android / tablet` | `compatible` | `form_factor:phone->tablet` | `must_form_factor` 未锁定 `phone` 且 `compat_policy != strict` |
| `linux / desktop` | `linux / headless` | `compatible` | `form_factor:desktop->headless` | `must_gui == false && must_browser == false` |
| `any_desktop` | `linux` / `windows` / `macos` | `exact` | 无 | 满足 `has_gui`/`has_browser` |
| `android/*` | `ios/*` 或 `linux/*` | `incompatible` | — | 永不自动兼容 |
| `linux` | `windows`（反之亦然） | `incompatible` | — | 仅 `must_os=any_desktop` 时可互替 |
| `isolated` | `shared` | `compatible` | `desktop_mode:isolated->shared` | 仅当 `allow_shared_desktop == true` |
| `must_tags`（含 `auth_scope`） | 缺失任意一项 | `incompatible` | — | **权限与硬依赖绝不降级** |

### 4.3 排序与裁决公式（确定性打分）

通过硬约束、健康度（`online=1 && health_state != 'auth_blocked' && health_state != 'offline'`）与防环过滤（排除 `from_bot_id` 及 `bot_delegation_chain` 中已访问节点）后，按以下优先级严格排序：

1. **匹配等级**：`exact` (300) > `compatible` (150)
2. **健康度**：`healthy` (100) > `degraded` (20)
3. **运行态负载**：空闲（`active_runs==0 && queued_runs==0`）(+80) > 轻载（每 1 个 `active_runs` -25，每 1 个 `queued_runs` -15）
4. **桌面隔离度**：`isolated` (+30) > `shared` (0)
5. **归属亲和度**：`own_cloud` / `own_local` (+20) > `collab_guest` (0)
6. **软偏好标签命中数**：每命中 1 个 `prefer_tags` (+10)
7. **确定性破平**：按 `bot_id` 字典序稳定排序，保证测试与线上行为可复现。
8. **顺延容错（v1.2 修订）**：`MatchCollaborator` 返回排序后的候选列表（Top 3）而非单一目标；当第 1 候选在 `admit` 阶段突发离线/不可达（如 `ErrBotComputerUnavailable`）时，派发器在同一幂等键下自动顺延至第 2 候选，并在 `bot_delegation_matches` 中记录最终实际中标者。

### 4.4 降级差异强制透传契约

当命中 `match_level == "compatible"` 且按 `compatible_auto` 自动派发时：
- Hub 在委派给目标 Bot B 的结构化 metadata 中写入 `collab_match_level=compatible`、`collab_substitution=form_factor:tablet->phone`；
- 目标 Bot B 的系统提示词收到显式提示：**「本任务为兼容降级委派（原要求 Android 平板，实际在 Android 手机执行），汇报结果时须明确注明实际设备与未覆盖的差异项」**；
- Bot B 回报给 Bot A 时，Hub 自动在回报摘要携带 `executed_on=android_phone` 与 `substitution`，避免 Bot A 误判“平板大屏已实机通过”。

---

## 5. Phase 2：受控应征（Top-K RFP Offer）机制

### 5.1 严格触发条件
仅在以下 3 种情况之一触发，常态绝不广播：
1. `dynamic_check != ""`（需要探测动态本地状态，如已登录网站/本地缓存文件）；
2. `exact` 候选为空且 `compat_policy == "compatible_confirm"` 且存在 2 个以上潜在候选；
3. 跨 Hub 协作且远端仅暴露摘要能力。

### 5.2 生命周期与防竞态状态机
1. **预筛（Top-K ≤ 3）**：先用 `must_os / online / health_state / delegation_chain` 筛出最多 3 个空闲候选，写入 `collab_offers(status='open', expires_at=now+30s)` 与 `collab_offer_bids(decision='pending')`。
2. **只读应征唤醒**：通过 `HubBus`（本 Hub 走本地总线、跨 Hub 走 HubCenter HubBus）向候选发送 `collab.offer`；候选在**只读评估模式**下运行（工具策略仅允许只读检查，禁止写文件/发外联/执行变更），返回 `accept(confidence, caveat)` 或 `decline(reason)`。
3. **CAS 单主裁决**：
   - 当首个 `exact + confidence >= 80` 的 `accept` 到达（早停），或所有候选均已响应，或 `30s` TTL 到期时，Hub 选出最高分 `accept` 候选；
   - 执行原子 SQL：`UPDATE collab_offers SET status='awarded', winner_bot_id=?, awarded_at=? WHERE offer_id=? AND status='open'`；
   - 仅当 `RowsAffected == 1` 时，向赢家下发正式 `delegate/assign`，并向其余候选发送 `collab.offer.cancel`；
   - 若全部 `decline` 或超时无应答，将 `status` 置为 `expired`，并把各候选拒绝原因结构化回报给 Bot A。

---

## 6. 分阶段实施与验证计划

### Phase 1（优先落地：能力画像 + 目录直匹 + 兼容降级 + 防环）
1. **Schema 与投影**（`hub/internal/botmgmt`）：
   - 新增 `bot_capability_profiles`、`bot_capability_tags`、`bot_delegation_matches`、`bot_delegation_chain` 表迁移；
   - 修复 `botTeamMetadata` 与 `BotTeam`：透出协作 Bot 的真实 `desktop_mode` / `desktop_type` 以及全部 Bot 的 `online` / `active_runs` / `health_state`。
2. **确定性匹配器**（`hub/internal/botmgmt/collab_match.go`）：
   - 实现 `MatchCollaborator`（硬约束过滤、显式兼容矩阵、负载与健康度排序、`delegation_chain` 防环、`max_hops=3`、`allow_collab_bots=false` 安全默认）。
3. **委派入口与回传透传**（`hub/internal/botmgmt/bot_dispatch.go` + `corelib/agentservice`）：
   - 扩展 `action=delegate` 支持 `requirements`；
   - 透传 `match_level` 与 `substitution` 至被委派 Bot 上下文与回传摘要；
   - `compatible_confirm` / `strict` 无匹配时返回结构化候选与缺口列表。
4. **测试验收（`-race` + `go vet`）**：
   - 精确命中（有平板选空闲平板）；
   - 兼容降级（无平板自动选安卓手机并附 `form_factor:tablet->phone` 声明）；
   - `strict` 拒绝降级并返回缺口；
   - 权限硬约束（缺 `github:workflow` 不降级）；
   - 循环委派拦截（`A→B→A` 被阻断）；
   - 默认不外泄给协作 Bot（`allow_collab_bots=false`）；
   - 离线 / `auth_blocked` / 过载 Bot 自动跳过。

### Phase 2（受控应征 RFP + 跨 HubBus 联邦能力同步）
1. 在 `corelib/hubbus` + `hub/internal/hubbus` + `hubcenter/internal/hubbus` 注册 `directory.capability_sync` 与 `collab.offer / bid / award / cancel` 协议消息；
2. 实现 `collab_offers` / `collab_offer_bids` SQLite 状态机、只读评估工具门控与 `30s` 超时回收；
3. 端到端测试：3 候选并发应征仅 1 赢家、超时回退、跨 HubBus 权限边界与审计日志。

---

## 7. 首轮 Review 修订记录

| 编号 | Review 发现的问题 | 本版修订措施 |
| :--- | :--- | :--- |
| R1 | 协作 Bot 在 `botTeamMetadata` 中丢失设备形态信息 | Phase 1 同步透出 `CollabGuestBot.DesktopMode/DesktopKind` 到画像表与目录 |
| R2 | 隐私/安全风险：自动匹配可能把私有任务意外派给好友协作 Bot | 增加 `allow_collab_bots` 字段且默认 `false`，必须显式开启才纳入协作 Bot |
| R3 | 存储规范风险：避免用 JSON Blob 存能力集合与委派链 | 全量拆为规范化关系表（`bot_capability_profiles`、`bot_capability_tags`、`bot_delegation_matches`、`bot_delegation_chain`） |
| R4 | 并发/环路风险：缺 `delegation_chain` 防环、缺幂等键、缺 `auth_blocked` 跳过 | 引入 `bot_delegation_chain` + `max_hops=3` + `(parent_run_id, req_fingerprint)` 幂等索引 + `health_state` 门控 |
| R5 | 应征成本与竞态风险：无早停与只读限制可能造成重复副作用 | 限制 `Top-K ≤ 3`、`TTL=30s`、只读评估沙箱、早停策略与 SQLite CAS 单主裁决 |
| R6 | 跨用户标签隐私泄露与跨 Hub 撤销清理 | `bot_capability_tags` 增加 `visibility ('owner'|'collab')` 与 `remote_hub_id`，`auth_scope` 默认不对外暴露，撤销协作按源 Hub 级联清理 |
| R7 | 选中第 1 候选在派发瞬间掉线导致整次委派失败 | `MatchCollaborator` 返回有序 Top-3 候选列表，`admit` 遇离线错误时自动顺延至下一候选 |
