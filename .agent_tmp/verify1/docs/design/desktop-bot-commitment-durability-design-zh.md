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

#### 2026-11-29 step-key 升级：语义指纹优先，tool_call_id 只做兼容别名

桌面机副作用的主幂等键不再依赖模型当次生成的 `tool_call_id`。主机侧把 canonical tool args 做哈希，生成
`desktop-step:v1:<run_id>:<effect_name>:<sha256(canonical_args)>`；恢复轮即使给出新的 `call_0/call_1`，只要效果名与参数语义相同，仍会命中同一条 journal 并回放已提交结果。参数只进入哈希，不把 secret 明文写入 key。

升级前已经写入的 `run_id:tool_call_id`（以及更早的裸 `tool_call_id`）是新主键的 compatibility alias：执行前必须先读别名；别名是 committed 就直接回放，别名是 prepared/unknown 就必须按 unknown 阻塞，不允许用新主键绕过。新行只写语义主键，不回写别名。

边界：同一个 run 内参数完全相同的副作用被视为同一逻辑操作的 retry。用户明确要求的第二次相同操作必须用不同参数、不同 run/occurrence，或调用方提供的业务幂等键区分；recurring timer 的每次 occurrence 是独立 run，因此不会被这个规则合并。mailbox draft id、schedule delivery key、外部平台幂等键等业务键继续优先，不被语义键替换。覆盖范围包括既有 journal 效果（install、git push、compose up、cap_mcp、mailbox/delivery 等），并已在 2026-11-29 加入保守分类：click/type/press、script/task_run/skill_run/batch/rich_fill、navigate/upload/publish/deliver、app_open/app_run/computer/window、file_write/file_edit/clipboard_set 一律视为效果；bash 只有窄只读白名单（如 ls/cat/grep/git status/docker ps 等单命令观察）可不 journal，凡含管道、重定向、命令拼接/替换或未知可执行文件的一律按效果 journal。这个分类宁可把只读命令误标为效果，也不允许 mutation 伪装成只读。（2026-11-29 review 加固：`git branch` 移出只读白名单——裸列与 `-l` 之外的形式会建/删/改 ref；find/fd 的 mutation 旗标补齐 `-fls`/`-fprintf` 与 fd 的 `-x`/`-X`/`--exec`/`--exec-batch`，此前 `fd . -x rm` 一类会被误判为只读；随后再补两处：find/fd 旗标改为前缀匹配——clap 短旗标值可连写（`fd . -xrm` 即 `-x rm`）、长旗标可带等号（`--exec=rm`），精确匹配会漏掉两种连写形式，`-xdev` 作为 GNU find 只读挂载边界旗标例外保留；`git diff --output=<path>` 会把 diff 写入任意文件，白名单子命令遇 `--output` 前缀一律按效果 journal。）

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

#### Requirement 应用证据

应用过程必须区分三类事实，不得混写成“已成功”：

1. `requirement_added`：用户补充/变更已经被 durable 写进 `current_spec`，并产生新的 `spec_version`。intake 与 live-run supplement 使用由补充内容推导出的稳定 requirement id 幂等去重；同一句话先经 intake 持久化、再经 live run 镜像时只是同一个 requirement。
2. `requirement_applied` / `requirements_presented`：前者表示 live run 在某个 loop safe point 把补充注入模型会话；后者表示恢复/continuation run 的输入中携带了当前 `spec_version` 和 spec hash。它们证明“执行输入已经看到要求”，不夸大证明用户想象中的每个副作用都已经完成。
3. `requirement_missed`：run 在下一个 safe point 前结束，补充没有进入该 run 的模型会话。若这个 run 本来会把 commitment 投影为 completed，完成投影必须在同一 epoch-fenced 事务中改回 `open`，并 durable 创建 `open_recovery` wakeup；continuation 使用最新 `current_spec` 继续，而不是把旧 run 的完成当成最终完成。

continuation/recovery 的用户可见消息可以保持一句引擎提示（例如“服务刚重启，这项任务接着做。”），但执行输入必须额外携带 durable current spec，并要求最终报告逐条说明新增要求如何被应用、或为什么无法应用。应用/错过/presented 证据事件的 payload 只记录 requirement id、run id、spec version/hash 等证据，不重复复制整段补充文本。`requirement_added` 是 requirement 的审计源；在还没有独立 requirements 表之前，它仍保留原文，防止 current_spec 因长度裁剪后丢失历史补充正文。

#### Host verification evidence 分层

completion evidence 必须分级，不允许把模型叙述伪装成宿主事实：

1. `host_observed`：宿主直接测量或平台确认的事实，例如已发布 URL、支付/订单事实、longjob 指标、明确 `verified by measurement` 的 outcome evidence。
2. `host_inferred`：宿主观察到执行步骤成功结束，但没有直接测量目标状态；它可以作为弱宿主证据，receipt 必须明确“尚未逐项直接核验”。
3. `response_delivery`：纯回答/解释类 commitment 的 durable assistant response。它只证明答复已交付，不证明任何外部副作用。
4. `unscoped_host_evidence` / model narrative：不透明 receipt 字符串、`outcome_record` 路径、模型 finish 文本或最终回复自述。它们可以保存在报告中帮助人理解，但不能使 `verification_passed` 成立。

外部效果 completion 在 receipt 原子提交前执行该边界：若没有前三类宿主证据，显式 `done` 必须降级为 `unverified` 并进入 waiting/user decision，而不是让 commitment completed。边界只改写显式 done 声明：没有 outcome 测量设施的宿主（当前交互式 coding 面）从不会产生 outcome，把它们的缺失 outcome 当作虚假声明会把每个普通 run 都误降级；这些 run 仍走 legacy completion，但 finish 路径会把诚实的 unverified reason 记入 verification。若只有 `host_inferred`，completion 可以继续，但 verification 必须保留 `evidence_class=host_inferred` 并在用户 receipt 中说明这是间接证据。acceptance scope 现在按逐项覆盖判定：`criterion_direct`（每条外部验收点都有直接测量）、`criterion_inferred`（外部点只有间接步骤证据）、`criterion_uncovered`（无证据）、`not_criterion_specific`（无法生成逐条映射时）。strict 验收点——发布/支付类不可逆效果——只接受同 kind 直接测量（publish_confirmed/payment_confirmed），inference 级步骤证据不能替代；strict 缺口会把整个评估降回 none，走与零证据相同的降级路径。非 strict 的外部验收点（下载/安装/部署等）因关键词无法做 kind 级匹配，inference 覆盖即可通过但 scope 诚实标为 criterion_inferred。非外部验收点（写作/回答类）由 response delivery 满足。强测量 outcome 文本（如 verified post）会投影为对应 kind 的合成事实参与覆盖判定。

inference 证据有两个生产者：桌面宿主的 `desktop_steps_succeeded`（能区分步骤失败）和通用的 `tool_steps_executed`（agentservice 在 run event 落地路径统计本进程内完成的效果类 tool.result；legacy OnToolResult 回调面不带错误标志，因此它诚实表述为“步骤执行完成，不代表每步都成功”）。后者让没有测量 hook 的 runtime 也能把“真的动了手”与“纯叙述声称完成”区分开；`error=true` 的结果不计入，只读工具（read_file、web_search、knowledge 查询等）也不计入——只做调研然后谎称已发布不能洗成 inference 证据；未知工具按效果类计入，因为多数执行面（bash、desktop、write_file）都能改变状态，而 inference 本来就诚实标注为间接。inference 只证明宿主观察到工作发生，不证明目标达成——这是它有意的语义，criterion 级验收仍待后续结构化 verifier。

外部效果分类是保守的启发式：`发给我`类普通答复交付不算外部发送；否定约束（“不要发布”）不产生发布证据要求；ASCII token 要求词边界（`payload` 里的 `pay`、`reorder` 里的 `order` 不算）；文档主题后缀（“写一篇安装指南”）不算安装行为。误分类方向有意偏向少误报：漏掉的 External 任务至多回到 unverified 诚实标注，不会错误中断正常任务。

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


### 19.1 当前实现状态与剩余边界（2026-11-29）

已落地的核心闭环：

- Phase 1–4 的服务端底座已经实现：幂等入口、commitment ledger、关键事件、lease/epoch、wakeups、execution steps、startup recovery、checkpoint/ResumeBrief、验收标准、verification/unverified reason、notification outbox。
- 用户/Admin 控制 API 已实现：查询、事件、取消、重排优先级、回答问题；用户接口按 tenant/user 隔离，Admin 变更限 owner。
- Phase 5 的服务端调度切片已经实现：waiting_user 定时提醒、priority/reprioritize、屏幕资源队列按 commitment priority 选择等待者、屏幕/内存等待投影为 `wait_reason=resource`。这里调度的是执行层的稀缺资源；当前服务本身没有对 run 总数设置固定全局并发上限，因此不存在另一个需要排入 durable queue 的全局 worker pool。
- Phase 6 的结构化恢复切片已经实现：checkpoint external refs 记录封闭类别事实（desktop activity、browser site、login-page bool、longjob id/status/next-check），ResumeBrief 明确区分 `recoverable`、`rebuild_needed`、`user_login_needed`。未知环境必须保守归入 rebuild/对账，不得视为可恢复。

- 自然语言 intake/control 已接入无 active run 的 commitment：路由层不再因为 `run_id` 为空而把明确指向 commitment 的 `pause/stop/continue/supplement/change` 改写成新任务；commitment 的最新 terminal run 只作为恢复提示，不会被误认为仍可 steering 的 live run，也不会借用唯一活跃但无关的 run。Hub 对 `pause/stop` 直接转发 commitment 控制；`continue` 先读取 projection，用户暂停时恢复 commitment，等待用户输入时把原话作为 answer 触发 continuation，已经在 timer/external/resource 等待时只确认而不另起任务。`supplement/change` 在 intake 边界先持久写入 commitment spec；写入失败时返回可重试的失败 reply，不确认、不 live-steer、不新建。timer occurrence 和 external-job continuation 使用该 current spec，因此无运行期间到达的补充不会只停留在账本里；schedule projection 的被动 reconcile 也不得擦掉这些补充，只有 scheduler row 的基础任务文本被明确编辑时才重置 base spec。显式 commitment 控制失败会返回错误，不会降级成“把控制命令当新任务执行”。
- requirement 应用证据闭环已接入第一层：intake 与 live-run supplement 使用同一个内容推导 requirement id 幂等去重；pre-upgrade 或 lease 写入缺失的 active run 会先补建/接回 commitment，再确认 supplement；live safe-point 注入写 `requirement_applied`，continuation/recovery 输入携带 current spec 时写 `requirements_presented`（含 spec version/hash，不复制正文），run 结束前未消费的补充写 `requirement_missed`。若 missed supplement 与完成投影竞争，完成事务会把 commitment 重新打开并创建 durable `open_recovery` wakeup，后续 continuation 执行最新 spec。恢复/continuation 的用户可见消息仍是简短引擎句，但模型输入明确包含 current spec，并要求最终报告说明新增要求的应用情况。剩余语义边界是：这些事件证明“要求进入执行输入/错过输入”，不是逐项外部效果验收证明。
- host verification evidence 已接入第一层硬边界：桌面宿主把平台确认的发布、支付/订单事实、longjob 指标写成结构化 `verification_facts`；没有直接测量但确有成功桌面步骤时，只标记为 `host_inferred` 间接证据。`outcome_record` 路径、`outcome_results` 中混入的模型 finish 文本、以及最终回复自述不再单独构成验收证据。对声明了外部效果（发布/发送/下载/安装/部署/支付/提交等）的 completion，如果没有任何宿主事实，服务会在 receipt 原子写入前把 `done` 降级为 `unverified` 并等待用户/后续核验；纯回答类任务可以用 durable assistant response 作为 `response_delivery` 范围的证据。`verification_json` 和 commitment projection 现在保留 `evidence_class`、`acceptance_scope`、`facts`，其中 `not_criterion_specific` 明确表示证据尚未逐条映射到 acceptance criteria。跨 run 事实聚合已实现：同一 commitment 的 lease 链上，早先 run 测得的直接事实（含 strong outcome 投影的 verified post/measurement 合成事实）会并入后续收尾 run 的覆盖判定——收尾 run 即使没有自行执行工具，直接测量也使评估升级为 host_observed；事实严格按 lease 链归属，绝不跨 commitment 借用。聚合对 spec 变更觉醒：验收要求被补充/修改（requirement_added 事件）后，只有 lease 起步时间晚于最后变更的 run 才贡献事实——变更前测得的测量不能验证当时还不存在的验收点（例如在平台 A 的旧发布会错误满足"再发布到平台 B"的新 strict 验收）；这是对"起步早但 live 应用了补充"的 run 的保守取舍，此类 run 正常finish时事实在自己的 metadata 里，代价只落在 crash-before-finish 的窄窗口，而诚实方向就是重验。criterion 覆盖已升级为效果级 kind 对账：验收点先被解析为效果清单（发布/支付为 strict，下载/安装/部署/删除/提交/上传/发送为非 strict 但可按 kind 对账）。strict 效果只接受同 kind 直接测量；非 strict 效果接受同 kind 直接事实或通用 outcome 测量（measurement/artifact_verified/command_verified/host_observed/longjob_metric），但异 kind 的具体直接事实不再覆盖——publish_confirmed 不能把"下载报告"洗成 direct。一条验收点含多个 strict 效果（"发布并付款"）时，每个 kind 都必须有同 kind 测量，缺失 kind 逐条记录在 verification_json.criteria[].missing_kinds。下载类外部效果有真实测量来源：下载工具把文件落盘并测得字节数后产出宿主文本，event sink 识别为 download_verified 直接事实，并在 finish 前持久化进 run metadata，使跨 run 聚合对下载同样有效。强 outcome 文本投影也按内容细化 kind（verified post/payment/download/install/deploy/upload）。剩余边界：effect 识别仍是 token 级启发式；安装/部署/删除等 kind 尚待宿主产出真实测量，目前仅经投影或对账表生效。negative evidence 维度已建立：fact kind 以 _failed 结尾的探测测量（probe 测得效果未发生）比 missing evidence 更强——它在覆盖判定中把对应效果的验收点标为 contradicted，无论 strict 与否、即使有 inference 或通用测量都主动阻止 completion，completion 降回 none 级走 unverified 降级路径。kind 映射同时认 _confirmed/_verified 两种 positive 后缀。这是 verify-probe 模式的下游地基：probe 命令由模型提议、宿主执行阅卷（exit code 不可伪造），失败时产出 *_failed 事实即接入此路径。

写入产物测量已实现：write_file 工具落盘自测后产出宿主文本（已写入 path（N 字节）），event sink 识别为 artifact_verified 直接事实并在 finish 前持久化。artifact_verified/command_verified 不是通用 outcome 覆盖——写入产物按路径只覆盖点名的写作/交付类验收点（"把报告写入 summary.md" 由同路径写入测量覆盖），不覆盖下载/安装等无关效果；命令 exit 0 仅为 inference 级证据，不产生 direct 事实。

投影严格只认显式 verified-X 措辞——bare 主题子串不投影具体 kind，避免 longjob 指标行（"已测得 订单处理准确率"）把 strict 验收洗假；下载事实的进程内收集经互斥锁保护，finish 前持久化进 run metadata；`host_inferred` 只能证明宿主观察到工作发生；没有 outcome 测量设施的宿主不走硬降级，只靠 unverified 诚实标注。

剩余明确边界：

1. **GUI projection 已接入第一层，但 GUI 仍不是权威**：Hub 的 active-runs 投影会读取 MaClawSrv `GET /api/v1/commitments?open=1`，把 commitment 状态、等待原因、下一步、阻塞和优先级叠加到运行中任务，并把没有 active run 的 waiting commitment 也放入任务列表；GUI 任务页只渲染该只读投影。GUI chat task/progress 仍保留为本地交互句柄，不定义任务生命周期。
2. **GUI 控制命令已覆盖第一层，pause 已具备 durable 语义**：任务页可以取消 run 或无 active run 的 commitment，也可以通过 Hub 转发 pause/resume、回答 open question、手动调整 priority。Commitment pause 现在默认是显式用户暂停：进程存活时在同一个 run 的安全步骤边界无限期持有；`user_pause` 投影持久化。MaClawSrv 重启后 startup recovery 不再自动恢复这类 interrupted run，而是保持 paused；用户点击恢复时通过条件更新原子认领 resume transition，再从 restart checkpoint/ResumeBrief 继续。对已经没有 active run、只在等 external job 的 commitment，pause/resume 也已是控制面 durable 操作：pause 会保留原等待原因、推迟 wakeup 消费，longjob watcher 可以继续只读核对事实但不能发用户通知或启动 continuation；resume 会恢复原先的 `external_job` 等待并把 pending wakeup 拉回立即执行。纯 timer 也已接入第一层生命周期：desktop bot 的 recurring schedule 会投影成一个稳定的 schedule-series commitment，平时呈现 `waiting+timer`；每次到点执行复用同一个 commitment，成功 occurrence 完成后重新回到 `waiting+timer`，而不是把整个周期任务误标为 completed。对无 active run 的 timer commitment 执行 pause 会同时 pause scheduler row，resume 会恢复 scheduler row 并重新计算下一次触发，cancel 会关闭 commitment 并删除 scheduler row；若控制镜像失败，启动/触发后的 reconcile 以 commitment close/pause 为权威继续修正 scheduler。**timer 业务时钟已迁入 commitment wakeups（2026-11-29）**：desktop bot 的 recurring timer 不再由 scheduler Manager 的内存 firing loop 触发，而是每个 occurrence 一条 durable `schedule_timer` wakeup（fire_key 含 due 时间戳，`INSERT OR IGNORE` 绝不复活已 fired 行）；wakeup handler 校验 commitment 未关闭/未暂停、series 无重叠 run、due 仍是当前 spec 的合法槽位（编辑后的旧槽位自动作废）、不落后于 LastRunAt、未超过 5 分钟 lateness（reminder 语义：错过不补），然后用确定性 ClientMessageID（`sched-{taskID}-{dueUnix}`）异步准入 occurrence——崩溃后 reclaim 重放到同一个 run 而非双开。簿记（LastRunAt/RunCount/NextRunAt）经 `Manager.RecordFired` 写回 scheduler row，row 保留为 definition/read model；下一槽位在 fire 时续链，且 arm/edit/resume/startup/fire 全部经 `syncDesktopScheduleCommitmentTask` 幂等重规划，系列不会停摆。扫描精度从 1 分钟提升到 15 秒；`WakePendingCommitmentWakeups` 不再把 calendar timer 拉到现在（避免提前触发）；pause 期间的 timer wakeup 由 host 直接消费不 retry（resume 重规划未来槽位）。回退开关 `MACLAW_SCHED_WAKEUP_CLOCK=false`：wakeup 自消费、Manager 恢复 firing，双向兼容。一致性修补（2026-11-29 同轮）：schedule 列表/API 删除 timer 现在先关闭 series commitment 再删 row（关闭失败则删除失败可重试，不会有 orphan waiting+timer 投影）；`CommitmentProjection` 暴露 `next_wake_at`/`wake_reason`；Hub 已把它们作为 `commitment_next_wake_at`/`commitment_wake_reason` 透传到 active-runs 投影，GUI 任务列表对非空下一次唤醒显示“下次唤醒 MM-DD HH:mm”（固定按 Asia/Shanghai 展示，和任务开始时间一致）。skip 语义修补（2026-11-29 review）：overlap skip 与超过 lateness 的 missed-slot skip 在消费该 occurrence 的 wakeup 时必须同时向前链式规划下一个未来槽位——这两条 durable edge 是系列当时唯一已规划的 occurrence，只消费不规划会让 timetable 静默停摆到下一次重启或编辑；关闭/暂停/规格陈旧/落后于 LastRunAt 的 edge 不需要链接，因为 resume/edit/replan 路径已经负责重排。剩余边界：occurrence 异步准入后 scheduler row 的 LastResult 不再逐轮更新（结果在 run/commitment 账本）；longjob watch rows 仍在 Manager 时钟（其 commitment 侧已有 external_job wakeup 镜像）；底层低层 run pause API 的有界超时语义仍保留给登录/验证码等执行便利暂停。
3. **资源调度范围有限**：priority 当前影响屏幕资源等待队列和 commitment 展示排序；它不会抢占正在执行的 run，也不会跨机器迁移任务。
4. **browser/computer facts 是封闭恢复事实，不是完整环境快照**：它们故意不保存 URL 细节、页面内容、窗口标题、cookie/token 或用户输入。没有足够事实时恢复必须标记为 unknown/rebuild-needed，而不是假装环境可恢复。
5. **DOM/AX 优先策略属于 executor 内部实现**：commitment 层只消费其 facts/evidence/external refs，不把具体 DOM 结构纳入控制面。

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

#### 覆盖状态审计（2026-11-29）

| # | 状态 | 现有覆盖 | 缺口 |
| --- | --- | --- | --- |
| 1 | ✅ 已覆盖 | `TestCommitmentCreateIsIdempotentAndDurable`（store 幂等）+ `TestPostMessageIdempotentReplayDoesNotConsumeRateLimitToken`（intake 幂等边界）+ `TestCommitmentRequirementSameContentIsIdempotentAcrossIntakeAndLiveMirror` | — |
| 2 | ✅ 已覆盖（2026-11-29 补） | `TestRouteBotMessageParallelTasksSupplementLandsInCorrectCommitmentLineage`：三并行任务下补充路由到第一个任务且 commitment 落入正确 session lineage、exactly-1 不多建；另有 `TestRouteBotMessageByContent`/`UnsureAndTimeoutGoToMain`、`TestDesktopLongJobPromptCarriesCommitmentSupplement` | — |
| 3 | ✅ 已覆盖（2026-11-29 澄清流） | `TestRouteBotMessageAmbiguousReturnsClarificationCandidates`、`TestRouteBotMessageBareContinueFallsBackToClarification`（歧义/裸继续 → main+clarify+候选，不选任务）+ `TestRouteClarificationCandidatesEnterExecutionInputOnly`、`TestRouteClarificationCandidatesSurviveIntoPendingAnswer`（候选进入执行输入且随 pending-ask 保留）+ `TestHubRouteClarifyPostsToMainWithCandidatesMetadata`（hub 透传不改路由） | 第一阶段的既定边界是不做跨 session/commitment 机械迁移；见 §21.6 |
| 4 | ✅ 编排级覆盖（step-key 已升级） | `TestKill9DesktopStepRecoveryEndToEnd`（真实派生 service 进程）+ MaClawSrv `TestDesktopRuntimeKill9RecoveryEndToEnd`（真实 desktop runtime/operateDesktop 进程级强制 kill；重开 SQLite 后 prepared→unknown、不得重试/重复效果/多建 commitment）+ MaClawSrv `TestDesktopDockerKill9RecoveryEndToEnd`（Linux/docker 编排：真实派生 MaClawSrv helper、真实 desktopd `Service` helper、真实 `maclaw-gui` 容器与 supervisor；副作用写入容器后 kill service 进程，重开 SQLite 后 prepared→unknown、阻塞恢复、容器内效果计数仍为 1、不多建 commitment/run）+ `TestResumeInterruptedRunOnce`（恢复恰好一次 + 用户通告）+ `TestResumeInterruptedRunBlocksOnUnknownDesktopSideEffect` + trajectory checkpoint 回灌 + `TestDesktopBotDurableCases/semantic_primary_reads_legacy_committed_key`、`unknown_compat_key_blocks_new_attempt`（store 兼容别名）+ MaClawSrv `semantic_key_replays_despite_new_call_id`（恢复轮 call id 改变仍回放） | 编排覆盖使用测试 helper 的 loopback desktopd HTTP 端点，不替换生产 systemd/desktopd 二进制；click/type/press、script/发布/文件写入/应用窗口操作等桌面 mutation 已按效果 journal，普通 shell 已按窄只读白名单反向分类（其余全部 journal），但跨 run/question-continuation 的相同参数操作默认不合并（其防重复依赖 checkpoint 的 must_not_repeat） |
| 5 | ✅ 已覆盖 | `TestResumeInterruptedRunBlocksOnUnknownDesktopSideEffect`（unknown 副作用阻塞恢复）+ `TestReviewedHostRepoMutatePushIsUnknownWhenTheRemoteCannotBeRead` 等 unknown 语义测试 | — |
| 6 | ✅ 直接注入覆盖（2026-11-29 补） | `TestSQLiteDesktopdReconnectResumeKeepsOneCommitment`：desktopd 断线导致的 interrupted run 在 lease 过期/重连恢复后仍映射原 commitment，重复恢复不多建、不丢失；Hub 侧 `TestEdgeLinkRestoresAMissingDesktopRecord` 验证重连可恢复同一 node 的 desktop pool 记录；另有 `TestCallerDisconnectLeavesTheLoggedInDesktopUp`、`TestDisconnectDuringContinuationKeepsTheHandoff` | 真实云桌面网络抖动的跨进程 end-to-end 仍未做；当前是直接注入 service commitment 映射与 hub pool 恢复两个关键控制面 |
| 7 | ✅ 已覆盖（store 层） | `TestCommitmentNotificationSurvivesStoreReopen`、`TestFileStoreRunLifecycleTransactionPersistsOutboxAcrossRestart`、`TestCommitmentNotificationOutboxCreatesMissingReceiptOnce` | Hub 侧重启补发属 hub 投递管线，outbox 持久化本身已验证 |
| 8 | ✅ 已覆盖 | `TestCommitmentExecutionLeaseEpochAndTakeover`（lease/epoch/takeover）+ `TestCommitmentRecoveredFailureProjectionIsEpochFenced`、`TestDesktopStepWritesEpochFencedCheckpoint`（旧 epoch 写入失败）+ `TestMissedRequirementFromOldEpochDoesNotReopenRecoveredCompletion` | — |

结论：8 项均已覆盖或直接注入/编排覆盖。第 4 项已补齐真实 desktopd/docker 容器编排级 kill -9；如需进一步增强，剩余只是生产 systemd/desktopd 二进制级故障演练，以及第 6 项真实云桌面网络抖动的跨进程 end-to-end。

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

## 21. verify-probe 施工方案（2026-11-29 定稿）

### 21.1 根本设计难题：probe 不是普通验证

verify-probe 模式（模型出题、宿主阅卷）有三个在实现前必须回答的问题：

1. **只读约束无法对任意 shell 强制执行**。模型提议的 probe 是 bash 命令，没有任何静态分析能可靠地区分 `test -f x` 和 `./deploy.sh && echo ok`——后者**probe 本身执行了效果**，测量变成循环论证（probe 通过因为它自己制造了效果）。这是该模式最大的诚实性威胁。
2. **probe 与效果的关联是语义问题**。`command -v nginx` 只有在对"安装 nginx"验收点时才有意义；host 无法通用推断模型想验证什么。
3. **循环论证的变体**：模型可能提议一个永远通过的 probe（`echo ok`），必须有结构性约束防止。

### 21.2 定稿设计：声明式 probe + 执行侧约束

**probe 规格由模型以结构化形式声明**（不是裸 bash）：

```
verify:
  - effect: install          # 对应 criterionEffectGroups 的 kind 族
    target: nginx            # 效果对象
    probe: "command -v nginx" # 只读验证命令
```

执行侧三层约束：

1. **probe 命令白名单形态**：只允许单命令无 shell 元字符（无 `&&`/`;`/`|`/`>`/重定向/反引号/`$()`）——这一约束消灭"probe 即效果"的绝大部分攻击面，因为真正的观察型 probe（command -v/test -f/ls/cat/curl -I/pip show）都不需要 shell 组合。含元字符的 probe 拒绝执行并记 invalid，不记 negative。
2. **effect/target 与验收点对账**：probe 的 effect 必须命中验收点的效果 kind，target 必须出现在验收点文本中——防止"验证了一个无关的东西"。对账失败的 probe 不产出任何事实。
3. **exit code 阅卷**：0 → `<effect>_verified` direct fact；非 0 → `<effect>_failed` negative fact（接入已有 contradicted 路径）；超时/执行错误 → 无事实（不确定不是证伪）。

### 21.3 注入点与分层

- **验证轮触发**：run finish 前，若 commitment `externalRequired` 且 strict/非 strict 效果缺少 direct 覆盖，loop 追加一轮验证请求（带当前验收点清单与 probe 格式说明）。模型最多一轮响应机会——probe 是为了确认而非无限重试。
- **loop 集成**：`corelib/agent/loop.go` 增加 opt-in 选项（guiapp/tui 默认关闭不受影响）；server 侧由 agentservice 在 ExecuteRequest 中开启。probe 执行复用 bash 工具但加白名单预检，结果以 `verification_probe` 命名的 tool.result 事件落地——**自动接入已有 measured-pool 管线**（sink 按事件名识别，不走文本解析）。
- **反滥用**：同一 run 最多 3 个 probe；probe 输出截断进 fact summary 前剥离路径外内容；probe 不计入 tool_steps inference（它不是工作，是测量）。

### 21.4 delete 升级 strict 的决策

delete 不可逆但可恢复性因场景而异（回收站/git/备份）。定稿：**delete 保持非 strict**，因为大多数用户语境下的删除目标是可再生文件；真正不可逆的删除场景由用户在验收点中强调时，probe 失败或 missing 仍会降级 unverified——保守方向已被现有机制覆盖。

### 21.5 实施顺序

1. probe 白名单预检 + 结构化声明解析（纯逻辑，先行测试）
2. loop 验证轮注入（opt-in）
3. measured-pool 接入 `verification_probe` 事件名
4. MaClawSrv 开启 + 端到端测试
5. 生产灰度观察首轮真实 probe 的拒绝率（白名单是否过紧）

实施状态（2026-11-29）：1–4 已完成并部署（`20261129-verify-probe`）。loop 注入为 host opt-in（guiapp/tui 不实现接口不受影响）；probe 执行绕过模型侧 bot-container 策略直接走宿主 bash（白名单形态 + 对账 + exit code 阅卷三重约束不变），与模型侧 local-bash 开关解耦；`MACLAW_ENABLE_VERIFICATION_PROBES` 默认开。第 5 步待真实流量：截至部署时生产 commitments 表仍为零，需真实 desktop bot 使用后复查 service.db 的 probe 事件与 *_verified/_failed 事实落库。


### 21.6 歧义“继续”的澄清流设计（2026-11-29）

§22.1 第 3 项的产品语义不是“路由失败时开一个更聪明的新任务”，而是：**当一条 continuation 类消息可能指向多个近期任务时，系统必须先让用户消除歧义；在用户回答之前不得执行任何外部效果，也不得静默选定一个任务。**

分层定稿：

1. **MaClawSrv 负责判定歧义与候选集**。`RouteBotMessage` 的分类协议升级为向后兼容 JSON：模型可返回 `status:"continue" | "new" | "ambiguous"` 与 `candidates:[任务编号...]`；旧格式 `{"task":N}` 仍按原语义解析。`ambiguous` 不路由到任何候选，而是返回 main 路由、`via="clarify"`、最多 3 个候选（session/title/goal）。裸 continuation 话术（如“继续”“接着做”）在分类器未能高置信选择且存在多个候选时， deterministic fallback 也按歧义处理，避免模型输出波动绕过澄清。
2. **Hub 只做透传，不做产品判断**。Hub 收到 `via="clarify"` 后仍把消息放入 main（或 main busy 时的派生 thread，按现有 claim 规则），但把候选集写入 message metadata。Hub 不改写用户文本、不替用户选择、不把候选 session 当成 continue_session。显式 continue_session、sticky ask 与 replay 的优先级不变。
3. **MaClawSrv 执行入口把候选注入模型输入**。`PostMessage` 看到受控 metadata 后，只在 `effectiveContent` 前注入一段机器指令：列出候选任务，要求模型在任何其他工具/最终答复前使用 `ask_user`  exactly once，具体追问“你是指『XX』还是『YY』？”并提供候选标题及“都不是，是新的事情”选项。用户可见 transcript 仍保存原始消息，不保存控制面注入文本。
4. **回答后的第一轮语义**。现有 pending-ask 机制会把用户回答格式化回同一会话上下文；模型依据回答继续。若用户选择某一候选，后续工作必须围绕该候选任务；若选择“都不是”，才按新任务处理。第一阶段不做跨 session/commitment 的机械迁移：这是候选上下文注入，不是事后重写路由；其验收目标是“未静默执行错误任务”。机械迁移/合并 commitment 是后续设计，不在本切片内。
5. **安全与隐私边界**。候选只含 title/goal/session 的短摘要，不含 result 正文、附件、secret、cookie 或页面内容；最多 3 个候选且每项截断。metadata 只能由服务端路由结果生成，客户端直接提交的同名 metadata 不构成授权来源（当前内部边界内仍按普通 metadata 传输，后续如需防客户端伪造应改由 srv 在 admission 内重新计算）。
6. **幂等与故障语义**。澄清 turn 使用同一个 client_message_id/turn key，replay 不多建 run/commitment。澄清本身可以形成 shadow commitment，因为它代表用户尚未消解的原始意图；但在用户回答前不得产生外部效果。若 ask_user 未被模型正确使用，最终回复也必须只是澄清问题；不得边问边做。

验收测试：

- 分类器返回 `status:"ambiguous"` 时，route 不选择候选，返回 main+`clarify`+候选。
- “继续”在多个近期任务下，即使分类器低置信/无效，也走 `clarify` 而不是静默 content/main 新任务。
- Hub 透传后 `/messages` body 的 session 仍是 main 派生结果，metadata 带候选 JSON，不设置 continue_session 到任一候选。
- service 执行输入含候选标题与“先问、不得执行”的机器指令，而持久化 user message 仍是原文。

实施状态（2026-11-29）：上述第一切片已实现。`RouteBotMessage` 支持 `status=ambiguous` 与候选编号并保留旧 `task` JSON 兼容；裸 continuation 在多候选下有 deterministic clarify fallback。Hub 透传 `via=clarify` 候选到 message metadata；MaClawSrv 将候选作为 execution-only 指令注入，且当澄清以 `ask_user` 暂停时把候选随 pending-ask session metadata 保留到用户回答后的下一轮。当前仍不做回答后的跨 session/commitment 机械迁移。
