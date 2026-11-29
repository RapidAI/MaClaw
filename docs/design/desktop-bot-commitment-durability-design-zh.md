# Desktop Bot Commitment 持久任务编排与恢复设计

| 项目 | 内容 |
| --- | --- |
| 作者 | Maclaw Design |
| 日期 | 2026-11-21 |
| 状态 | Draft v3（经两轮设计评审后收敛） |
| 范围 | desktop bot / MaClawSrv / Hub / desktopd 的任务承诺、上下文接续、多任务推进、崩溃恢复、结果交付 |
| 关联文档 | `desktop-bot-supplement-and-preference-zh.md`、`browser-use-improvement-plan-zh.md`、`browser-use-longhorizon-loop-zh.md`、`cloud-workspace-continuity-zh.md` |

## 1. Overview

桌面 Bot 现在拥有许多局部能力：intake 分类、spec 持久化、后台 chat task、progress file、step journal、longjob watcher、goal_check/recover、跨 bot delegation。问题是这些能力分散在不同子系统中，分别保存任务的某个碎片，没有一个统一的“用户承诺”对象回答：

> 我答应了用户哪些事？每件事做到哪了？谁在负责？下一步是什么？重启后从哪里接？哪些副作用不能重复？结果有没有证据并送达用户？

本设计引入 **Commitment** 作为一等抽象。Commitment 不是一次 run，也不是 GUI 里的 chat task，而是 Bot 对用户的一次持续责任：从接单、澄清、执行、等待、恢复、验收，直到完成、失败并交代，或用户明确取消。

核心目标不是做一个更大的 Agent，而是补齐可靠员工式行为的基础设施：

```text
消息不重复
任务不丢失
归属不混乱
状态可恢复
副作用不盲目重复
结果有证据且一定送达
```

## 2. 设计评审后的关键修正

前两轮方案方向正确，但存在概念过多、权威归属不清、状态机过重、恢复并发风险不足等问题。本版做如下修正：

| # | 原设计问题 | 本版修正 |
| --- | --- | --- |
| R1 | Hub / MaClawSrv / GUI / desktopd 都可能像任务状态拥有者 | **MaClawSrv 是 Commitment 与执行状态的唯一权威写入者**；Hub 只路由和缓存只读投影；GUI 展示；desktopd 上报事实 |
| R2 | append-only events 容易滑向完整 Event Sourcing | 采用**状态表 + 关键事件日志**，不做完整事件溯源；执行步骤独立存 journal |
| R3 | 单一状态枚举会状态爆炸 | 拆成 `status + wait_reason + execution_health` 三个正交维度 |
| R4 | lease 只能判断活性，不能防止僵尸 worker | 增加 `execution_epoch` fencing；所有写状态和执行接管都做 compare-and-swap |
| R5 | 用户消息重试可能重复创建任务 | 增加 `message_inbox` 入口幂等 |
| R6 | 任务完成了但通知可能因 Hub/GUI 断开而丢 | 增加 `notification_outbox`，先持久化再投递 |
| R7 | Snapshot 字段过多，容易变成第二事实源 | Snapshot 收敛为 **checkpoint 投影**，只保留恢复所需引用和压缩上下文 |
| R8 | 用户补充一律立即 steer，可能破坏执行一致性 | requirement 分 `immediate / safe_point / next_phase / manual_review` 四种应用时机 |
| R9 | 模型自述 progress 容易被当成事实 | 区分 system facts 与 model narrative；恢复只能依赖事实，叙述仅辅助 |
| R10 | 多副本/多进程恢复可能双写 | 所有状态迁移通过事务和条件更新；一个 commitment 任意时刻最多一个 active execution lease |

## 3. 当前架构事实

1. 真正的 desktop agent loop 在 MaClawSrv；GUI 的后台任务和 Hub 的转发都不是执行权威。
2. `guiapp/chat_task.go` 已有任务快照雏形：`WhereWeAre / NextStep / OpenProblems / ArtifactPaths / Recovered`，并持久化在 sqlite。
3. `corelib/desktopbot/steps.go` 已有步骤 checkpoint 思想：已完成副作用不 replay，unknown outcome 需要 reconciliation。
4. `MaClawSrv/desktop_longjob.go` 已持久化长任务的命令、pid/pgid、日志、轮询时间、汇报状态。
5. `corelib/agentservice/bot_intake.go` 目前用 running tasks + 最近消息判断消息归属，但缺少 paused/waiting/blocked/recently completed 等完整 open commitments。
6. `hub/internal/botmgmt/followup_route.go` 使用正则和最近 delegation 做补充路由，只适合作为 hint，不适合作为长期归属机制。
7. Browser/computer use 的底层能力在持续增强，但任务可靠性问题主要不在 click/type，而在任务责任链断裂。

因此本设计不推翻现有实现，而是在其上建立统一控制面。

## 4. Goals / Non-Goals / Invariants

### 4.1 Goals

1. 用户交代的每件事都有唯一、稳定、可查询的 Commitment。
2. 用户后续补充能接入正确 Commitment，不会静默变成重复新任务。
3. 多任务时可排队、可追踪、可取消、可恢复，不因固定并发上限被“遗忘”。
4. MaClawSrv / Hub / desktopd 重启后，非终态 Commitment 能被扫描、对账并继续推进。
5. 已发生副作用不盲目重复；unknown side effect 必须先核实。
6. 完成前有验收；完成或失败都必须给用户明确交代。
7. 用户可见通知至少投递一次，进程崩溃不导致“做完但没说”。

### 4.2 Non-Goals

1. v1 不引入 Temporal 或外部 workflow server。
2. 不实现分布式 exactly-once；目标是 no-loss、no-blind-duplicate、explicit reconcile。
3. 不把全部聊天记录、工具输出、模型 token 放入事件日志。
4. 不改变 Browser Use 已确定的单控制面方向；本设计只提供任务层上下文和恢复接口。
5. 不让 GUI 成为跨进程任务状态权威。
6. 不要求所有外部网站状态都能完美恢复；不可恢复时必须明确 blocked / manual_review。

### 4.3 Invariants

1. 每条用户消息最多被路由应用一次。
2. 每个用户承诺有唯一 `commitment_id`。
3. 一个 Commitment 任意时刻最多一个 active execution lease。
4. 每次接管或重新分派递增 `execution_epoch`。
5. 非 terminal Commitment 必须有 `next_action` 或明确的 `wait_reason`。
6. `waiting + user_input` 必须有 `open_question`。
7. `completed` 必须有 evidence，或显式 `unverified_reason`。
8. unknown side effect 不得自动重试。
9. checkpoint 是投影，不是权威事实源。
10. 用户通知先写 outbox，再尝试发送。

## 5. 核心概念

| 概念 | 定义 |
| --- | --- |
| Commitment | Bot 对用户的一件待负责事项，是生命周期的权威对象 |
| Run | 为推进 Commitment 发起的一次执行尝试；可失败、可重启、可有多次 |
| Requirement | 用户对同一 Commitment 的一次新增/修改要求 |
| Step | 执行中的一条可审计步骤，特别是可能产生副作用的步骤 |
| Checkpoint | 为快速恢复生成的压缩投影，由权威状态派生 |
| Lease | worker 对执行权的临时占用，带 heartbeat 与 expiry |
| Epoch | 接管代际；旧 epoch 写入必须失败 |
| Reconcile | 恢复后读取真实世界状态，判断已完成/未完成/未知，而不是盲目重放 |
| Outbox | 用户通知的持久投递队列 |

## 6. 权威边界

```text
用户 / GUI / mobile
  ↓
Hub：消息入口、bot 归属、路由投影、跨 bot 通道
  ↓命令
MaClawSrv Commitment Service：权威状态机、调度、恢复、验收
  ↓执行
Run / Browser / Computer / MCP / LongJob / Delegate
  ↑事实
desktopd / tool events / run reports / verification
```

职责原则：

- **Hub 负责“用户说了什么”**：入口幂等、bot 路由、跨 bot 消息传递。
- **MaClawSrv 负责“任务如何推进”**：commitment 状态、调度、恢复、验收、通知事实。
- **desktopd 负责“电脑上实际发生什么”**：进程、屏幕、文件、浏览器状态与工具执行。
- **GUI 负责“用户看见什么”**：任务列表、状态、通知、取消/优先级的交互入口。

Hub 可以缓存 open commitment 摘要以提高路由效率，但缓存不是权威。Hub 重启不得影响 MaClawSrv 已启动任务的继续执行；MaClawSrv 重启后通过本地/服务数据库恢复。

## 7. 状态模型

### 7.1 三个正交维度

不使用单一大枚举，避免状态爆炸。

```go
type CommitmentStatus string
// open | in_progress | waiting | verifying | completed | closed

type WaitReason string
// none | user_input | user_pause | external_job | timer | worker_offline | resource | manual_review

type ExecutionHealth string
// healthy | degraded | lost | unknown | reconciling
```

### 7.2 状态语义

| status | 含义 | 进入/退出 |
| --- | --- | --- |
| open | 已接单，尚未开始有效执行 | 创建后；资源可用或用户要求开始时进入 in_progress |
| in_progress | 正在执行，或可以立即继续执行 | worker 活跃或有可恢复执行位置 |
| waiting | 暂时不能推进，但责任仍在 | 等用户、外部任务、计时器、资源或人工判断 |
| verifying | 执行方认为完成，正在核对结果 | verification 通过后 completed；失败回 in_progress/waiting/closed |
| completed | 完成并已交付 | terminal |
| closed | 未正常完成但已终止 | terminal，`close_reason` 必填 |

`close_reason`：

```text
cancelled_by_user | failed_unrecoverable | superseded | merged | rejected_unsafe
```

### 7.3 为什么 clarifying/queued 不是独立 status

- 澄清中是 `waiting + wait_reason=user_input`；
- 排队是 `open + wait_reason=resource`；
- 等长任务是 `waiting + wait_reason=external_job`；
- desktopd 离线是 `waiting 或 in_progress + execution_health=lost/unknown`；
- 重启对账是 `execution_health=reconciling`。

这样模型和 UI 不需要理解指数级状态组合。

`blocked` 不作为 lifecycle status。它是 `blocker` 字段或执行报告里的 outcome：如果阻塞需要用户/人工/外部条件，表现为 `waiting` 加对应 `wait_reason`；如果永久不可继续，表现为 `closed + close_reason=failed_unrecoverable`。`paused` 也不单独占一个 lifecycle status，统一表示为 `waiting + wait_reason=user_pause`，只有用户 resume 或 cancel 能改变它，系统不做自动唤醒执行。

## 8. 数据模型

以下字段是逻辑 schema；落地时可先放 SQLite/服务数据库，JSON 字段允许后续规范化。

### 8.1 commitments

```sql
CREATE TABLE commitments (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL,
    original_request TEXT NOT NULL,
    current_spec TEXT NOT NULL,
    spec_version INTEGER NOT NULL DEFAULT 1,
    acceptance_criteria_json TEXT NOT NULL DEFAULT '[]',
    verification_json TEXT NOT NULL DEFAULT '{}',
    unverified_reason TEXT NOT NULL DEFAULT '',

    status TEXT NOT NULL,
    wait_reason TEXT NOT NULL DEFAULT 'none',
    execution_health TEXT NOT NULL DEFAULT 'healthy',
    close_reason TEXT NOT NULL DEFAULT '',

    priority INTEGER NOT NULL DEFAULT 0,
    progress_summary TEXT NOT NULL DEFAULT '',
    next_action TEXT NOT NULL DEFAULT '',
    open_question TEXT NOT NULL DEFAULT '',
    blocker TEXT NOT NULL DEFAULT '',

    active_run_id TEXT NOT NULL DEFAULT '',
    execution_epoch INTEGER NOT NULL DEFAULT 0,
    checkpoint_version INTEGER NOT NULL DEFAULT 0,

    next_wake_at INTEGER NOT NULL DEFAULT 0,
    wake_reason TEXT NOT NULL DEFAULT '',
    last_user_message_id TEXT NOT NULL DEFAULT '',
    last_progress_at INTEGER NOT NULL DEFAULT 0,

    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    completed_at INTEGER NOT NULL DEFAULT 0,
    closed_at INTEGER NOT NULL DEFAULT 0
);
```

### 8.2 message_inbox

入口幂等，防止网络重试/进程重启造成重复创建或重复补充。

```sql
CREATE TABLE message_inbox (
    message_id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    route_decision_json TEXT NOT NULL DEFAULT '',
    commitment_id TEXT NOT NULL DEFAULT '',
    received_at INTEGER NOT NULL,
    processed_at INTEGER NOT NULL DEFAULT 0
);
```

没有上游 message id 时，只能在重试窗口内用 `(tenant,user,bot,content_hash,coarse_time_bucket)` 生成兼容键。这个 fallback 不能区分“网络重试”与“用户在较长时间后故意再次发送同一句”，因此不是完美幂等；长期必须由 GUI/mobile/Hub 在首次发送时生成稳定 message id，并在重试中保持不变。

### 8.3 commitment_events

只记录关键生命周期事件，不做完整 event sourcing。

```sql
CREATE TABLE commitment_events (
    id TEXT PRIMARY KEY,
    commitment_id TEXT NOT NULL,
    execution_epoch INTEGER NOT NULL DEFAULT 0,
    type TEXT NOT NULL,
    actor TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL
);
```

事件类型包括但不限于：

```text
created requirement_added spec_version_created clarification_asked
clarification_answered run_started run_finished waiting_started
wake_scheduled recovery_started recovery_completed verification_started
verification_passed verification_failed notification_queued completed closed
```

### 8.4 execution_steps

```sql
CREATE TABLE execution_steps (
    commitment_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    execution_epoch INTEGER NOT NULL,
    step_number INTEGER NOT NULL,
    tool_name TEXT NOT NULL,
    action_name TEXT NOT NULL,
    effect_class TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    args_hash TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL, -- started/succeeded/failed/unknown/skipped
    result_summary TEXT NOT NULL DEFAULT '',
    artifacts_json TEXT NOT NULL DEFAULT '[]',
    started_at INTEGER NOT NULL,
    finished_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, step_number)
);
```

`effect_class`：

| class | 含义 | 恢复策略 |
| --- | --- | --- |
| read_only | 不产生外部副作用 | 可重复 |
| idempotent_mutation | 相同 idempotency key 可安全重试 | 可重试，但先查记录 |
| non_idempotent | 发布、付款、发送、删除、部署等 | 必须先写 intent；unknown 不自动重试 |
| external_unknown | 外部系统结果不可直接判断 | 必须 reconcile |

副作用步骤必须采用两段式 journal：

1. 执行前先在事务中写入 `status=started`、稳定 `idempotency_key`、参数 hash 和 effect class；
2. 执行结束后把同一行更新为 `succeeded/failed` 并写结果摘要；
3. 如果进程崩溃发生在两次写入之间，恢复时该步骤是 `unknown`；
4. `unknown` 只允许 reconcile，不允许直接重试。

如果外部平台自身支持幂等键（例如创建订单/上传对象），`idempotency_key` 必须原样传给外部平台；否则它只是内部对账键，不能假装外部副作用天然幂等。

### 8.5 worker_leases

```sql
CREATE TABLE worker_leases (
    lease_id TEXT PRIMARY KEY,
    commitment_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    execution_epoch INTEGER NOT NULL,
    worker_type TEXT NOT NULL, -- maclawsrv/desktopd/hub-helper
    worker_id TEXT NOT NULL,
    heartbeat_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    status TEXT NOT NULL, -- active/expired/taken_over/completed/cancelled
    created_at INTEGER NOT NULL
);
```

lease 只表示活性，不是 correctness 保证； correctness 由 `execution_epoch` fencing 提供。

### 8.6 wakeups

```sql
CREATE TABLE wakeups (
    id TEXT PRIMARY KEY,
    commitment_id TEXT NOT NULL,
    fire_key TEXT NOT NULL UNIQUE,
    wake_at INTEGER NOT NULL,
    reason TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL, -- pending/claimed/fired/cancelled
    claimed_by TEXT NOT NULL DEFAULT '',
    claimed_at INTEGER NOT NULL DEFAULT 0,
    fired_at INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
```

定时恢复不追求 exactly-once fire，但同一个 `fire_key` 的生效逻辑必须幂等。

### 8.7 checkpoints

checkpoint 是恢复投影，不是第二事实源。

```sql
CREATE TABLE checkpoints (
    commitment_id TEXT NOT NULL,
    checkpoint_version INTEGER NOT NULL,
    execution_epoch INTEGER NOT NULL,
    spec_version INTEGER NOT NULL,
    goal_summary TEXT NOT NULL DEFAULT '',
    where_we_are TEXT NOT NULL DEFAULT '',
    next_safe_action TEXT NOT NULL DEFAULT '',
    open_question TEXT NOT NULL DEFAULT '',
    last_completed_step INTEGER NOT NULL DEFAULT 0,
    current_step INTEGER NOT NULL DEFAULT 0,
    artifact_refs_json TEXT NOT NULL DEFAULT '[]',
    external_refs_json TEXT NOT NULL DEFAULT '{}',
    must_not_repeat_json TEXT NOT NULL DEFAULT '[]',
    unknown_effects_json TEXT NOT NULL DEFAULT '[]',
    recovery_hint TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (commitment_id, checkpoint_version)
);
```

### 8.8 notification_outbox

```sql
CREATE TABLE notification_outbox (
    id TEXT PRIMARY KEY,
    commitment_id TEXT NOT NULL,
    tenant_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    bot_id TEXT NOT NULL,
    kind TEXT NOT NULL, -- ack/progress/question/blocker/final
    body TEXT NOT NULL,
    payload_json TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL, -- pending/claimed/sent/failed/cancelled
    attempts INTEGER NOT NULL DEFAULT 0,
    next_retry_at INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    sent_at INTEGER NOT NULL DEFAULT 0
);
```

## 9. Command API 与事务边界

所有状态变化必须通过 Commitment Command API，不允许各模块直接改表。

### 9.1 命令

```text
CreateCommitment
AddRequirement
AnswerQuestion
CancelCommitment
ReprioritizeCommitment
StartExecution
ReportExecutionProgress
ReportExecutionFinished
ScheduleWake
ClaimWake
BeginRecovery
CompleteRecovery
QueueNotification
MarkNotificationSent
```

### 9.2 事务要求

关键命令必须在同一数据库事务中完成：

#### 创建任务

```text
validate message_inbox 未处理
insert commitment
insert commitment_events(created)
insert message_inbox processed
queue ack notification
```

#### 用户补充

```text
validate message_inbox 未处理
load commitment for update
append requirement / 创建新 spec_version
按 apply_mode 决定是否 steer/schedule wake
insert events
queue ack/update notification
```

#### worker 汇报完成

```text
validate run_id + execution_epoch
update execution_steps
update commitment status/progress
insert events
queue final/progress notification
```

#### 接管任务

```text
确认旧 lease expired/lost
increment execution_epoch
insert new worker lease
update commitment execution_health=reconciling
insert recovery_started
```

如果做不到单库事务（例如跨 Hub/MaClawSrv），也必须保证权威服务内部状态是事务的；跨服务通信通过 inbox/outbox 幂等完成。

## 10. 路由与上下文接续

### 10.1 Router 输入

Router 不再只看 running tasks。它必须看到 open commitments 摘要：

```go
type CommitmentRouteSummary struct {
    ID             string
    Title          string
    Status         string
    WaitReason     string
    ProgressSummary string
    NextAction     string
    OpenQuestion   string
    ArtifactRefs   []string
    SpecVersion    int
    UpdatedAt      time.Time
    LastUserMention string
}
```

包括：

- open / in_progress / waiting / verifying；
- recently completed（短窗口，用于“那个再加一点”）；
- `blocker` 非空或 `wait_reason=manual_review` 的任务；
- open questions；
- artifacts/files/links；
- timers/longjobs 摘要。

### 10.2 Router 决策

```go
type RouteDecision struct {
    Action          string  // create/update/answer/status/clarify/cancel/resume/reprioritize/merge
    CommitmentID    string
    Confidence      float64
    Reason          string
    RequirementText string
    ApplyMode       string  // immediate/safe_point/next_phase/manual_review
    ShouldWake      bool
    ClarifyQuestion string
    AckText         string
}
```

### 10.3 归属策略

1. 用户明确引用任务、文件、链接、问题，优先确定性匹配。
2. 只有一个等待用户输入的 commitment 时，答案优先路由给它。
3. 多个候选时由模型基于摘要判断，但输出必须带稳定 commitment id。
4. 不允许再把“不确定”静默归类为新任务。
5. 中置信接入时，ack 必须说明接入了哪个任务，让用户有机会纠正。
6. 低置信且影响执行结果时，先提出一个短澄清。

禁止继续使用“第几个 running task”作为寻址方式。

### 10.4 Requirement 应用时机

| apply_mode | 含义 | 示例 |
| --- | --- | --- |
| immediate | 立即中断/转向 | “别发了”“取消”“不要付款” |
| safe_point | 当前工具步骤结束后纳入 | “报告再加一节竞品分析” |
| next_phase | 当前阶段完成后纳入 | “这版先生成，下一版再加图” |
| manual_review | 影响已完成成果或风险不明 | “刚发布的那篇也改掉标题” |

执行器需要在工具步骤边界检查 pending requirements。只有 immediate 可以打断当前副作用前路径；已经进入不可逆步骤时仍按 unknown side effect 规则处理。

## 11. 执行协议

### 11.1 TaskBrief

每次 run 启动或恢复时，由 Commitment Service 生成：

```go
type TaskBrief struct {
    CommitmentID       string
    ExecutionEpoch     int
    RunID              string
    SpecVersion        int
    Goal               string
    Constraints        []string
    AcceptanceCriteria []Criterion
    CompletedFacts     []string
    CompletedSteps     []StepSummary
    UnknownEffects     []StepSummary
    MustNotRepeat      []string
    ArtifactRefs       []string
    ExternalRefs       ExternalRefs
    NewRequirements    []Requirement
    NextSafeAction     string
}
```

### 11.2 ExecutionReport

执行结束或暂停时必须返回结构化报告，不能只靠最终自然语言：

```go
type ExecutionReport struct {
    CommitmentID      string
    RunID             string
    ExecutionEpoch    int
    SpecVersion       int
    Outcome           string // progressed/done/blocked/needs_user/failed/paused
    Summary           string
    Facts             []string
    Narrative         string
    NewArtifacts      []ArtifactRef
    Evidence          []EvidenceRef
    NextAction        string
    OpenQuestion      string
    Blocker           string
    Verification      VerificationResult
}
```

`Facts` 必须来自系统可验证事件；`Narrative` 是模型解释。恢复、验收、状态迁移只能使用 Facts 和 Evidence，不得把 Narrative 当事实。

## 12. Checkpoint / Snapshot 设计

### 12.1 定位

Checkpoint 解决“恢复时给模型什么上下文”的问题。它不是权威事实源，不替代 ledger。

```text
commitments/events/steps/artifacts/wakeups = 权威事实
checkpoint = 从权威事实派生的恢复投影
```

### 12.2 更新时机

在以下时机生成新版本：

- requirement 写入并产生新 spec_version；
- run 开始/结束；
- 关键 step 完成；
- waiting 原因变化；
- recovery reconcile 完成；
- verification 完成；
- completed/closed 前。

### 12.3 内容原则

checkpoint 只保留恢复必要内容：

- goal summary；
- where_we_are；
- next_safe_action；
- open_question；
- last_completed_step/current_step；
- artifact refs；
- external refs；
- must_not_repeat；
- unknown_effects；
- recovery_hint。

不得把大段聊天记录、完整工具输出、密钥、cookies、未脱敏页面内容写进 checkpoint。

### 12.4 ResumeBrief

恢复时将 checkpoint + reconcile 结果转成执行上下文：

```text
你是在继续既有任务，不是重新开始。

目标与最新规格：
...
已确认完成：
...
已完成且绝不能重复：
...
需要先核实的 unknown effects：
...
当前真实环境状态：
...
下一步安全动作：
...
```

`next_safe_action` 必须由系统根据事实和副作用状态计算，不能只是模型上次写下的 next step。

## 13. 崩溃恢复设计

### 13.1 恢复类型

| 类型 | 例子 | 恢复重点 |
| --- | --- | --- |
| control-plane recovery | MaClawSrv/Hub 重启 | open commitments、wakeups、outbox、lease 扫描 |
| worker recovery | run worker/desktopd 崩溃或断线 | heartbeat、lease、进程/文件/浏览器事实核对 |
| environment recovery | 云桌面、浏览器、登录态丢失 | 重建环境或明确 blocked/manual_review |

### 13.2 启动恢复流程

MaClawSrv 启动后运行 reconciler：

```text
scan non-terminal commitments
  ├─ completed/closed：跳过
  ├─ waiting+user_input：恢复提醒 wakeup，不自动执行
  ├─ waiting+user_pause：保持暂停，只恢复可见状态，不自动执行
  ├─ waiting+timer/external_job：恢复对应 wakeup 或检查外部事实
  ├─ verifying：重新执行只读 verification
  ├─ open：重新调度
  └─ in_progress/unknown：进入 execution reconcile
```

### 13.3 Execution reconcile

```text
load commitment + active run + epoch
  ↓
检查 lease/worker 是否仍活着
  ├─ alive：只恢复观察，不重复接管
  └─ dead/expired/unknown：
       increment epoch
       mark execution_health=reconciling
       collect facts:
         - execution_steps
         - longjob process/log
         - artifacts/files
         - browser/page state
         - external URLs
       classify:
         - completed facts
         - failed facts
         - unknown effects
       reconcile unknown effects with read-only probes
       write recovery_completed
       decide resume/waiting/manual_review/closed
```

### 13.4 Unknown side effect 规则

如果进程在不可逆步骤中间崩溃：

1. 不得从第一步 replay；
2. 不得直接重复该步骤；
3. 先执行只读检查；
4. 能确认成功则标记 succeeded；
5. 能确认未发生才允许重试；
6. 无法确认则进入 `waiting + wait_reason=manual_review`，并填写 `blocker`，向用户说明风险。

例子：点击“发布”后进程崩溃。恢复后必须检查文章列表/草稿/页面状态，而不是直接再次点击发布。

### 13.5 Wake recovery

所有 `pending/claimed` 且过期的 wakeups 在启动时重新入队。`claimed` 但 claimer 死亡的 wakeup 可以被重新 claim，但执行逻辑必须幂等。

### 13.6 Notification recovery

所有 pending/failed 通知在启动后重新投递。通知发送方必须支持去重：`notification_id` 是幂等键。

## 14. Fencing 与并发控制

### 14.1 Epoch 规则

1. 首次启动执行时把 `execution_epoch` 从 0 提升到 1；之后每次接管、重新分派、恢复后启动新 run，都继续递增。
2. 所有状态写、step 写、report 写都携带 epoch。
3. 数据库条件更新：`WHERE commitment_id=? AND execution_epoch=?`。
4. epoch 不匹配的写入返回 `ErrStaleEpoch`，不得覆盖新状态。
5. 旧 worker 收到 stale epoch 后必须停止执行或至少停止产生副作用。

### 14.2 Lease 规则

1. 一个 commitment 最多一个 active lease。
2. lease 过期只说明可以接管，不自动说明旧 worker 停止。
3. 接管者必须先递增 epoch，再开始 reconcile/resume。
4. 同一 worker 重启续约不递增 epoch；不同 worker 接管必须递增。

### 14.3 SQLite/服务数据库注意

如果使用 SQLite 或多进程共享服务数据库，所有 compare-and-swap 必须在事务中完成，不能只读出来再在内存判断后写。否则两个进程仍可能同时接管。

## 15. 用户沟通与“像人”

人格层不拥有事实，只基于 ledger/checkpoint/notification payload 表达。

固定沟通类型：

1. **接单**：目标、关键约束、下一步。
2. **接收补充**：说明并入哪个任务、从哪个点生效、不会重复什么。
3. **阻塞**：卡在哪里、已尝试什么、需要用户什么或系统将尝试什么。
4. **阶段结果**：只报阶段结果/方向变化/风险，不报流水账。
5. **最终交付**：结果、证据/附件、未完成项、风险、建议下一步。

所有沟通进入 outbox。已发送内容记录在通知状态，恢复后避免重复打扰；未发送内容必须补发。

## 16. 安全与隐私

1. checkpoint、event、progress 中禁止写入明文密钥、cookie、token、密码。
2. 工具输出进入 checkpoint 前必须经过不可信内容边界和脱敏处理。
3. 支付、删除、群发、发布等高风险副作用必须标记 `non_idempotent`，并按现有 gate/confirm 规则执行。
4. 用户取消/停止属于 immediate requirement，不得被普通补充覆盖。
5. 外部网页内容只能作为 untrusted data，不得改变系统控制规则。
6. notification outbox 中可存用户可见文本，但不得存内部敏感路径或凭证。

## 17. 与现有机制的映射

| 现有机制 | 新定位 | 迁移策略 |
| --- | --- | --- |
| `bot_intake` | Router 初版 | 扩展输入为 open commitment summaries；输出稳定 commitment id |
| `followup_route` | Router 的 shortcut/hint | 保留低风险直路由，最终结果写入 message_inbox/route decision |
| spec file | current_spec/spec_version 来源之一 | 迁移为 commitment spec；保留兼容读取 |
| GUI chat task | 本地执行/展示句柄 | 增加 commitment_id 映射；不再独立定义生命周期 |
| progress file | narrative/progress 来源 | 继续用于执行提示，但 checkpoint 只吸收可信摘要 |
| step journal | execution_steps 前身 | 扩展 commitment_id、epoch、effect_class、unknown 状态 |
| longjob record | external execution fact | 增加 commitment_id；watcher 改为 wake/event source |
| cross note / assignment | delegation fact | 关联 commitment；结果汇报进入 execution report |
| goal_check/recover | verification/recovery primitive | 由 orchestrator 调用，结果写 evidence/events |
| watcher/remote watch | event source | 不再独立承担任务生命周期 |

## 18. 迁移与兼容策略

不要一次性重写现有系统。采用四步：

### 18.1 Shadow write

新任务仍按现有路径执行，但同时写 commitment、event、message_inbox、基础 checkpoint。用于观察数据质量和路由命中率。

### 18.2 Read-through routing

intake/router 开始读取 open commitments，但仍保留现有 fallback。记录“本可接入旧任务却创建新任务”的 miss。

### 18.3 Enforce ownership

所有新 run/longjob/assignment 必须带 commitment_id。恢复、补充、取消、完成状态开始以 commitment 为准。

### 18.4 Legacy reconciliation

对已有 chat_tasks/specs/longjobs 做一次性导入：

- 能确定用户/bot/session 的生成 commitment；
- 已终态的标 completed/closed；
- interrupted 且仍有 next_step 的标 waiting 或 open；
- 无法确定的进入 manual_review，不自动恢复副作用。

## 19. 分阶段实施计划

### Phase 0 — 观测与契约

- 定义 commitment id、message id、route decision、execution epoch。
- 记录现有 intake/followup 的误路由、重复开工、interrupted 未恢复指标。
- 不加行为变化。

完成标准：能量化“遗忘/重复/接错/重启断线”的基线。

### Phase 1 — 一致性底座

- `message_inbox`、`commitments`、`commitment_events`。
- MaClawSrv Commitment Command API。
- Router 读取 open commitments。
- 新任务创建走 commitment。
- 任务取消/补充写入统一入口。

完成标准：同一消息重试不会双开；open commitments 可被 router 查询；补充不再依赖 running index。

### Phase 2 — Lease/Epoch/Wake

- `worker_leases`、`execution_epoch`、`wakeups`。
- 启动扫描和 stale lease 接管。
- longjob watcher 改为 wakeup/event source。

完成标准：kill MaClawSrv 后，waiting/external 任务能恢复 wake；重复接管被 epoch 拒绝。

### Phase 3 — Step/Reconcile/Checkpoint

- 扩展 execution_steps 的 effect_class/status/epoch。
- startup reconciler。
- checkpoint + ResumeBrief。
- unknown side effect 只读对账。

完成标准：执行中 kill 进程后可继续；点击发布后崩溃不会盲目二次发布。

### Phase 4 — Verification/Receipt/Outbox

- acceptance criteria 生成与绑定。
- verification result/evidence。
- `notification_outbox`。
- 完成 receipt：结果、证据、未完成、风险、建议。

完成标准：completed 必须有 evidence 或 unverified_reason；模拟通知失败后重启能补发。

### Phase 5 — 多任务体验

- queued/resource scheduling。
- waiting_user 超时提醒。
- priority/reprioritize。
- GUI 任务列表直接从 commitment projection 渲染。

完成标准：超过并发上限的任务进入队列而非消失；用户可看到每个承诺的下一步和阻塞。

### Phase 6 — Browser/Computer 结构化接入

- Browser/computer executor 输出 facts/evidence/external refs。
- environment recovery 对接 browser session、login state、screen state。
- 坐标操作仍作为 fallback，DOM/AX 优先。

完成标准：浏览器/桌面状态丢失后能区分可恢复、需重建、需用户登录。

## 20. API 草案

内部 API，不直接暴露为公开用户 API：

```text
POST /internal/commitments
POST /internal/commitments/{id}/requirements
POST /internal/commitments/{id}/answers
POST /internal/commitments/{id}/cancel
POST /internal/commitments/{id}/reprioritize
GET  /internal/commitments/open?user_id=&bot_id=
GET  /internal/commitments/{id}
GET  /internal/commitments/{id}/checkpoint
POST /internal/commitments/{id}/execution/start
POST /internal/commitments/{id}/execution/report
POST /internal/commitments/{id}/recovery/begin
POST /internal/commitments/{id}/recovery/complete
```

所有 mutating API 要求：

```text
Idempotency-Key
message_id 或 client_command_id
execution_epoch（执行路径）
```

## 21. 故障矩阵

| 故障 | 期望行为 |
| --- | --- |
| 用户消息 POST 成功后 Hub 崩溃 | 重启后 inbox 不重复处理；结果补发 |
| intake 判断不确定 | 不静默新建；中置信说明接入对象，低置信澄清 |
| MaClawSrv 在模型 loop 中崩溃 | 新进程扫描 open commitments，reconcile 后 resume/waiting |
| 点击发布后 MaClawSrv 崩溃 | 恢复后只读检查是否已发布；不直接再次点击 |
| desktopd 离线 | commitment 标记 worker_offline/lost；恢复后重新对齐 |
| longjob 仍在跑但 watcher 丢 | wakeup 恢复，重新读日志/pid/pgid，不重启命令 |
| Hub 重启 | 不影响 MaClawSrv 执行；恢复后同步投影和 outbox |
| 整个云桌面重启 | environment recovery；无法恢复登录/页面则明确 blocked/manual_review |
| 通知发送失败 | outbox retry；不得丢最终交付 |
| 旧 worker 僵尸复活 | stale epoch 写入失败；不得产生新副作用 |

## 22. 测试与验收指标

### 22.1 故障注入测试

1. 创建任务后重复投递同一 message id，只生成一个 commitment。
2. 三个任务并行/排队时，对第一个任务补充，路由到正确 id。
3. “继续”存在歧义时，不静默开新任务。
4. run 中途 kill MaClawSrv，恢复后不重复已完成步骤。
5. 不可逆步骤 unknown 时，恢复先 reconcile。
6. desktopd 断线重连，任务不新建、不丢失。
7. Hub 重启后 pending notifications 能补发。
8. lease 未过期时第二个 worker 不能接管；过期接管后旧 worker 写入失败。

### 22.2 产品指标

| 指标 | 定义 | 目标方向 |
| --- | --- | --- |
| duplicate_commitment_rate | 同一用户意图被建成多个 commitment 的比例 | 下降 |
| requirement_route_accuracy | 用户补充进入正确 commitment 的比例 | 上升 |
| forgotten_open_commitments | 非 terminal 且长期无 next_action/wake 的数量 | 趋近 0 |
| restart_resume_success | 故障注入后正确恢复/明确 blocked 的比例 | 上升 |
| blind_duplicate_side_effects | unknown 被未核实重试次数 | 0 |
| evidenced_completion_rate | completed 中有证据的比例 | 上升 |
| notification_loss_count | outbox 未投递且无解释的数量 | 趋近 0 |

## 23. 开放问题

1. **MaClawSrv 是否可能多副本同时服务同一用户？** 如果可能，数据库事务和 epoch 是唯一防线，需要进一步验证部署模型。
2. **recently completed 的参与窗口多长？** 初始可设 24h，但应按误路由率调整。
3. **acceptance criteria 自动生成质量不足时怎么办？** 初版可允许空 criteria，但 completed 仍需 evidence/unverified_reason。
4. **cross-bot delegation 的 commitment ownership**：派单后 owner 是原 bot 还是 worker bot？建议原 bot 保持对用户的 commitment owner，worker 是 execution delegate。
5. **checkpoint 更新频率**：过密会写放大，过疏会恢复上下文不足；先以生命周期事件为边界。
6. **GUI 本地 chat task 与服务端 commitment 的冲突处理**：迁移期以服务端为准，GUI 只做 projection。

## 24. 结论

本设计的关键不是引入更多概念，而是把现在已经散落的能力收拢成几条硬保证：

```text
入口消息幂等
承诺唯一且有 owner
执行有 lease + epoch
步骤有 journal
恢复先 reconcile
唤醒和通知持久化
完成有证据和交付
```

做到这些之后，“像优秀员工”才不是 prompt 风格，而是系统行为：接单清楚、过程可追、变化能接、故障能恢复、困难会说、结果有证据、每件事情有始有终。
