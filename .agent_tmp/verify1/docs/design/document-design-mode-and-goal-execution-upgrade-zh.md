# 文档设计模式 与 /goal 执行模式升级 —— 实施计划

> 状态：待评审
> 证据基线：`xai-org/grok-build` @ `2bdd1d6a6369de0e8c68132ea4539e9abd9e14a8`（main，2026-12-05 抓取）
> 落地位置：会话私有目录为真相，可选导出副本到项目（已确认）
> 适用范围：**会话 / 编程 agent（本地 + 远程）/ 云端 agent**（已确认；三者共用同一套内核）

---

## 0. 一句话结论

要落的是**两个模式、一套内核、三种宿主**：

1. **文档设计模式**（新增，`/doc`）：Agent 探索 → 写出一份结构化设计文档 → **自动自审 → 自动按 findings 修改 → 循环直到通过** → 交给你确认 → 可选导出到项目、可选转成 `/goal` 执行。
2. **`/goal` 执行模式升级**（改造）：把「模型自称完成」换成「模型声明完成 → 独立审核角色对抗性核验 → 通过才算完成」；把计划从数据库行升级为**磁盘上的契约文档**（可挖掘下一步、可检测篡改、压缩后不丢）。

两者共享三层内核：**文档制品层 → 审核契约层 → 宿主编排层**。
因为「本地/云端 agent 内核是同一套体系」，**编排与契约必须落在 `corelib/`**，宿主（GUI / MaClawSrv）只做调度与 UI。

P0 只做内核，P1 落 `/doc`，P2 升级 `/goal`（含 P2-C：云端 goal 续接循环），P3 打通三宿主。

---

## 1. 背景与目标

### 1.1 用户目标（原始需求拆解）

| 需求 | 落地项 |
|---|---|
| 借鉴 grok build 的**文档设计（规划项目）** | P1：`/doc` 模式，产出真·设计文档（非步骤清单） |
| 借鉴 grok build 的 **goal 命令模式** | P2：`/goal` 续接引擎升级（契约文档 + 审核 + 下一步挖掘 + 策略师） |
| 结合 maclaw GUI 现有 `/goal` | 复用 `corelib/goal` store、续接引擎、目标条、清单卡片 |
| **添加文档设计模式** | P1 |
| 注意里面有**自审核文档**，读它的代码 | 已读：`goal_verifier_prompt.md` / `goal_classifier.rs` / `goal_classifier/evidence.rs` / `goal_strategist.rs`（详见 §3.3） |
| **改进 goal 命令执行模式** | P2 |
| 先做计划 | 本文件 |

### 1.2 关键澄清（已与用户确认）

- **文档设计模式 = 「会先生成文档的那种模式，它会生成后自己动手审查修改」**。即：自审-自改是**自动循环**，不是只审一次就交给你。
- **文档落地**：会话私有目录为真相，导出副本到项目必须是用户显式动作。
- **两种模式都要能工作在会话或编程 agent 中**，并且**云端 agent 同样适用**。本地/云端 agent 内核是同一套体系 ⇒ 实现必须沉到 `corelib/`，而不是各写一份。

### 1.3 目标（DoD）

- `/doc <需求>` 能在不写任何业务代码的前提下产出一份可评审的设计文档，并且**至少跑完一轮「自审 → 自改 → 复审」**。
- `/goal` 在模型声明完成时，**必须经过独立审核角色核验**才进入终态；审核不通过时 findings 会被回注到下一轮续接提示。
- 压缩（compaction）、进程重启、远程 SSH 会话下，计划的验收标准与下一步都不丢失。
- 旧的 `/goal` 行（无文档、无审核）继续可用，不强制迁移。
- 目标：同一套内核在**会话 / 编程 agent（本地、远程）/ 云端 agent** 上跑出**同一套行为**。**注意：云端 agent 目前只有目标存储与 create/get/update，没有续接循环**（§4.1），所以「云端也能跑目标」由 P2-C 这一项单独兜住；在此之前云端只能创建目标，不能执行目标。

### 1.4 非目标（Non-goals）

- 不实现 grok 的 `search_tool`/`use_tool` 元工具路由（与本任务无关）。
- 不实现 grok 的 permission 层、worktree、sandbox、subagent 路由。
- 不替换 maclaw 现有的 **coding workbench** 计划门（`/plan approve|skip|reject` + 60s 自动批准倒计时）——设计模式是通用项目规划，coding workbench 是编程专用，两者并存、UI 复用而非合并。
- 不改动 `corelib/workflow` v2 旧工作流的阶段文档机制（`01-requirements.md` / `02-technical-design.md` / `03-task-breakdown.md`），仅在导出时提供兼容命名。
- 不改 `dynamic_host_goal.go` 现有的**窄能力面**（只 create/get/update）——审核是宿主行为，不需要暴露给模型（见 §5.5）。

---

## 2. 证据基线

### 2.1 grok-build 抓取清单

已下载 38 个文件到 `tmp/grok-ref/`（gitignored，评审后可删），另加 1 个校验用文件：

| 组 | 文件 |
|---|---|
| plan (9) | `session/plan_mode.rs`、`tools/.../enter_plan_mode/mod.rs`、`exit_plan_mode/mod.rs`、`exit_plan_mode/types.rs`、`workspace-types/src/types/plan_mode.rs`、`pager/src/views/plan_approval_view.rs`、`pager/src/slash/commands/plan.rs`、`pager/src/app/agent_view/kept_plan.rs`、`pager/docs/user-guide/19-plan-mode.md` |
| goal (15) | `session/goal_{orchestrator,planner,role_tools,classifier,next_step,evaluator,strategist,summarizer,tracker,stop_detector}.rs`、`goal_classifier/evidence.rs`、`acp_session_impl/goal{,_support}.rs`、`pager/src/views/goal_detail.rs`、`tools/.../update_goal/mod.rs` |
| tpl (12) | `goal_{planner_prompt,rules,continuation_directive,plan_block,verifier_prompt,verifier_resume_prompt,task_discipline,strategist_prompt,summarizer_prompt,verifier_kind_lens_analysis,verifier_kind_lens_code_change,verifier_kind_lens_research}.md` |
| rev (2) | `shell/src/extensions/review.rs`、`session-search/src/doc.rs` |
| 校验用（额外抓取） | `acp_session_impl/tool_calls.rs` —— 编辑闸门、批准分派、修订回退的实现点（§3.1 引用） |

### 2.2 版本漂移声明

本仓已有 `docs/design/grok-build-tool-routing-survey-zh.md`，基线是 **`a28ee2b`（2026-09-17）**。本次抓的是 **`2bdd1d6`（2026-12-05 的 main）**，上游已漂移。本文所有行号引用以 `2bdd1d6` 为准；引用既有调查文档的结论处，均已回源码复核。**上游继续漂移时需重新核对行号。**

### 2.3 maclaw 侧关键锚点

| 关注点 | 位置 |
|---|---|
| 斜杠命令分类 | `guiapp/im_command_kind.go:23`（`imCommandGoal`）、`:75`（`/goal` 判定，大小写不敏感） |
| 斜杠命令分派 | `guiapp/im_command_handlers.go:129` |
| `/goal` 动词解析 | `guiapp/im_command_goal.go` `splitGoalCommand` / `handleGoalCommand` / `handleGoalCreate` |
| goal 工具（GUI 侧） | `guiapp/im_tool_goal.go` `toolGoalForUser` / `goalCreateForUser` / `goalPlanForUser` / `goalStepForUser` / `goalCompleteForUser` / `goalFailForUser` |
| goal 工具（TUI/pipe 侧） | `corelib/agent/tool_goal.go` |
| **模型可见的 goal 工具 schema** | `corelib/agent/tool_register_core.go:480-513` |
| 编程子代理里的 goal schema | `guiapp/coding_subagent.go:20254`（`"name": "goal"`）、`:3242`（`case "goal":`） |
| 续接引擎 | `guiapp/goal_continuation.go`（2640 行）：`:361` `MaybeScheduleContinuation`、`:1562` `dispatchContinuation`、`:1780` `buildContinuationPrompt`、`:1820` `buildGoalPlanPrompt`、`:1854` `buildGoalExecutePrompt` |
| 目标数据结构 | `corelib/goal/types.go`（`Goal`、`Phase`、`Status`、`Step`、`StepStatus`、`ShouldContinue`） |
| 完成判定 | `corelib/goal/plan.go` `CompletionRefusal` / `MissingCriteria`（**子串匹配**） |
| goal store API | `corelib/goal/store.go`：`Set` `:72`、`UpdateStatus` `:196`、`AccountUsage` `:219`、`RecordNoToolTurn` `:250`、`SavePlan` `:376`、`UpdateStep` `:412`、`AppendStepNote` `:460`、`Clear` `:554`（另有 legacy JSON 文件路径 `:571` / `:679`） |
| **云端 goal 能力（现状）** | `corelib/agentservice/dynamic_host_goal.go` 只暴露 create/get/update；`MaClawSrv/` 与 `corelib/agentservice/` **没有 goal 续接循环**（grep `goalContinuation\|scheduleDelayed\|MaybeScheduleContinuation` 0 命中）；`MaClawSrv/desktop_run_goal.go` 只是 `RunGoalReached` 早停钩子 |
| SQLite schema + 迁移风格 | `corelib/goal/store_sqlite.go:90` `goalSQLiteSchema`、`:63-64`（`ALTER TABLE ... ADD COLUMN` 幂等迁移） |
| 目标条快照 | `guiapp/goal_bar.go:615` `goalBarSnapshotIn`（已含 `phase` 字段） |
| 目标条前端模型 | `guiapp/frontend/src/components/ai/goalQuickBarModel.ts`（`GoalBarLabel`） |
| 清单卡片 | `guiapp/frontend/src/components/ai/GoalChecklistCard.tsx` `goalChecklistBodyFromText` |
| **已有的计划门 UI** | `guiapp/coding_workbench_align.go:2015` `formatPendingPlanApprovalText`；`guiapp/frontend/src/components/ai/AIAssistantPanel.tsx:1847` `handleCodingPlanGate`、`:5214` `codingPlanGateOpen`、`:5349-5386` 60s 自动批准倒计时 |
| **已有的 plan 阶段只读闸门** | `guiapp/coding_workbench_plan.go:448` `isGoalPlanPhaseTool`、`:461` `filterGoalPlanPhaseTools`；远程版 `:2067` `filterRemoteCodingInquiryTools` |
| 旧工作流阶段文档命名 | `corelib/agent/workflow_doc_file_name.go` |
| **共享内核：目标** | `corelib/goal/`（store / types / plan） |
| **共享内核：动态宿主目标 provider** | `corelib/agentservice/dynamic_host_goal.go` |
| **共享内核：工具结果分类** | `corelib/agentruntime/goal_tool_outcome.go` |
| **共享内核：工具 schema 注册** | `corelib/agent/tool_register_core.go` |
| 云端目标收尾钩子 | `MaClawSrv/desktop_run_goal.go`（仅 `RunGoalReached` 早停钩子，**无独立 goal 循环**） |

---

## 3. grok-build 机制拆解（带行号证据）

### 3.1 Plan Mode —— 文档设计模式

**状态机**（`session/plan_mode.rs:11-25` `PlanModeState`）：

| 状态 | 行 | 语义（原文注释） |
|---|---|---|
| `Inactive` | `:13` | Normal operating mode. No plan mode constraints. |
| `Pending` | `:17` | Client toggled plan mode ON, but no prompt has been sent yet. |
| `Active` | `:21` | The model has received plan mode instructions… Write tools are blocked except for the plan file. |
| `ExitPending` | `:25` | Client toggled plan mode OFF while Active and a model turn is in-flight. |

关键点：**「计划审批」不是第五个状态**，而是 tracker 上的独立标志 `awaiting_plan_approval: bool`（`:38-39`），随快照持久化（`:57-66`）。快照落 `plan_mode.json`；重载时把瞬态折叠回 `Inactive`（`from_snapshot()` `:84-105`）。

**工具契约**：

- `enter_plan_mode`：输入是**空结构体** `EnterPlanModeInput {}`（`enter_plan_mode/mod.rs:34`）。注释：*"The decision to enter plan mode is a binary gate. All configuration … comes from feature flags and environment variables, not from the tool call."* 种子化时**只在缺失时建空文件**，绝不截断已有文件（`:178-212`），非 NotFound 的读错误**不写盘**（fail-closed，`:196-210`）。
- `exit_plan_mode`：输入同样是**空结构体**（`exit_plan_mode/mod.rs:36`）。整套设计里最关键的一句：

  > *"the plan is read from the plan file on disk, **NOT** passed as a parameter. This ensures the user sees exactly what was written to disk, preventing divergence between the model's in-context plan and the actual file content."*（`:31-35`）

- 退出结果三态（`exit_plan_mode/types.rs:19-25`）：`"approved" | "cancelled" | "abandoned"` + 可选 `feedback`。**未知/无法识别的结果按 `cancelled` 处理**，注释：*"so the session fails CLOSED (stays in plan mode) rather than auto-approving"*。

**计划制品**：`plan.md` 在会话目录下（`~/.grok/sessions/<cwd>/<session-id>/plan.md`，`plan_mode.rs:43-45`、`:78`）。**没有程序化 schema**，只有用户指南里的建议性结构：Context / 推荐方案 / 要改的关键文件路径 / 可复用的既有函数（带路径）/ 端到端验证方式（`19-plan-mode.md:53-60`）。唯一机器级要求是「trim 后非空」（`exit_plan_mode/mod.rs:123`，纯空白视为空，`:134`）。

**编辑闸门**（上游 `acp_session_impl/tool_calls.rs`，**已在固定 SHA `2bdd1d6` 逐行核对**）：`PlanEditGate` 枚举 `:158-176`、`plan_mode_edit_gate` `:178-198`、闸门调用点 `:1714`、权限绕过 `:1744`、`PLAN_APPROVED_IMPLEMENT_MESSAGE` `:264`、`revise_plan_message` `:267`、测试模块 `:3554-3690`。

```rust
pub(super) fn plan_mode_edit_gate(
    tracker: &PlanModeTracker, tool_input: &ToolInput, access_kind: &AccessKind,
) -> PlanEditGate {
    if !tracker.is_active() { return PlanEditGate::Allow; }
    if matches!(tool_input, ToolInput::Task(_)) { return PlanEditGate::Allow; }
    if matches!(tool_input, ToolInput::ApplyPatch(_)) { return PlanEditGate::RejectNonPlanFile; }
    match access_kind {
        AccessKind::Edit(path) if !tracker.should_auto_approve_edit(Path::new(path)) => PlanEditGate::RejectNonPlanFile,
        _ => PlanEditGate::Allow,
    }
}
```

要点：

1. 闸门在**权限解析之前**跑，拒绝时工具**根本不执行**，模型收到一条指明唯一可写路径的短消息（`plan_mode.rs:331-334`）。
2. 闸门**独立于权限模式**：always-approve(yolo) 在 plan mode 下仍对非编辑类工具生效，编辑类一律被拒（`19-plan-mode.md:131-137`）。
3. `apply_patch` 一律拒绝（文件藏在补丁正文里，无法按路径判定）。
4. bash 不检查写行为 —— plan mode 拦的是**编辑工具**，不是 shell 重定向。已知缺口。

**审批面**（`plan_approval_view.rs` + `19-plan-mode.md:71-95`）：

| 键 | 动作 | 线上结果 | 效果 |
|---|---|---|---|
| `a` | 批准并开工 | `"approved"` | 退出 plan mode，同会话进入实现 |
| `s` | 要求修改 | `"cancelled"` + feedback | **plan mode 保持激活**，模型改 `plan.md` 后再次 `exit_plan_mode` |
| `c` | 对选中行/行范围评论 | 并入 cancelled feedback | 行级引用 + 评论 |
| `y` | 复制全文 | — | 剪贴板 |
| `q` | 放弃 | `"abandoned"` | 计划作废，plan mode 关闭 |

> *"A revision request is not an outcome: the review reopens and plan mode stays on."*（`plan_approval_view.rs:47`）

**交接执行**：同会话、同 Agent，**没有专门的「执行计划」工具**。批准后下一轮由模型读 `plan.md` 自己干；重启场景注入一条合成用户轮：`"The user approved the plan. Implement the plan in plan.md."`（上游 `tool_calls.rs:262-264`）。压缩会保留 plan mode（`reset_after_compaction` `plan_mode.rs:281-286`）。

### 3.2 Goal Engine —— 目标执行

**九个角色**（`goal/` 目录）：

| 角色 | 模块 | 是独立 LLM 调用吗 | 职责 |
|---|---|---|---|
| Planner | `goal_planner.rs` | **是**（subagent） | goal 创建时**只跑一次**（`GOAL_PLANNER_MAX_RUNS=1`，`:133`），写出冻结的计划 |
| Evaluator | `goal_evaluator.rs` | **是**（无工具、JSON-schema 约束） | 每轮判定 `continue / candidate_complete / blocked` |
| Verifier（怀疑者面板） | `goal_classifier.rs` | **是**（N 个并行 subagent） | 对抗性**驳回**完成声明 |
| Strategist | `goal_strategist.rs` | **是**（subagent） | 连环驳回后诊断「卡在哪」，给**一个结构性建议** |
| Summarizer | `goal_summarizer.rs` | **是**（subagent） | 收尾时写给人看的总结（失败则 fail-open） |
| Next-step miner | `goal_next_step.rs` | 否 | 从计划文件挖下一个未勾选的 `- [ ]` |
| Stop detector | `goal_stop_detector.rs` | 否 | 正则识别「提前收工」措辞 |
| Tracker | `goal_tracker.rs` | 否 | 纯状态机，**唯一持久化真相** |
| Orchestrator | `goal_orchestrator.rs` | 否 | 状态→线上协议、通知、落盘 |

> `goal_classifier.rs` **不是**「这个目标值不值得跑」的准入分类器，而是**成就审核者**；`Classifier` 前缀是线上兼容遗留（`goal_tracker.rs:145-148`）。已 grep 确认 `goal/` 下无 `suitab|eligib|admit|qualif` 相关准入逻辑。

**计划即契约**（`tpl/goal_plan_block.md` 原文）：

> A structured plan for this goal is on disk — **the source of truth for "done"**. Read it first and keep it open.
>
> Plan: {PLAN_PATH}
>
> - Seed todos from the plan's acceptance criteria via {TODO_TOOL} before executing.
> - If the plan has a `## Task checklist`, work it in order and **flip each `- [ ]` to `- [x]` in the plan file** as you complete it — **the harness mines the first unchecked box as your next-step nudge**, so a stale checklist produces stale nudges.
> - Execute item by item; when you deviate, append a bullet to the plan's single `## Deviations` section — add to that one section; don't start a new one, and don't edit the plan's existing items. Keep it TERSE: ONE bullet per deviation.
> - Before claiming completion, **run the plan's `## Verification plan` yourself** and confirm its observations hold. SAVE durable proof…

**续接指令模板**（`tpl/goal_continuation_directive.md` 原文）：

```text
<system-reminder>
<goal-state>
Objective: {objective}
Status: Active
Tokens: {tokens} | Elapsed: {elapsed}
</goal-state>

{bail_preface}{plan_pointer}{verifier_gaps}{strategist_note}{reverify_block}Goal NOT complete — continue working. Next step:
{next_step}
…
</system-reminder>
```

**下一步挖掘**（`goal_next_step.rs`）：

- `first_unchecked_plan_item(path)`（`:33`）
- 严格只认字面 `[ ]`（`:113` `parse_checkbox_item` 注释：*"STRICTLY requires the literal `[ ]` glyph after the bullet marker"*）
- 跳过 `non-goals` / `deviations` 小节（`:78` `EXCLUDED_SECTIONS`）
- 上限 8 KiB 读取、400 字符单行（`:10`、`goal_support.rs:602`）

**三种「停止」判定，分属不同主体**（grok 设计里最值得抄的结构）：

| 判定 | 主体 | 决策 | 失败语义 |
|---|---|---|---|
| 「这轮干完了吗？」 | **Evaluator**（LLM） | `continue / candidate_complete / blocked` | 评估器出错 ⇒ **fail-closed**：`auto_pause(Infra)`，不标记完成 |
| 「真的做完了吗？」 | **Verifier 面板**（N 个怀疑者） | `Achieved / NotAchieved / Blocked` | 面板基础设施失败 ⇒ **fail-open 但不标记完成**：按 `Infra` 暂停并**回滚本次尝试** |
| 「模型是不是想甩手？」 | **Stop detector**（正则） | 模式标签 | **从不终止循环**，只换一句续接话术 |

Stop detector 只在「仍有未完成 todo」时才触发（`goal.rs:1234-1240`），并刻意不设宽泛的「暂缓」模式（`goal_stop_detector.rs:20-23`：*"Stand-alone it fires on routine work narration … and that false-positive rate dwarfs the bail signal."*）。

**面板法定人数**（`goal_classifier.rs:827`）：

- `total <= 1` ⇒ `needed = 1`。
- `total > 1` ⇒ **skeptic 0 不计入「通过票」**；`needed = cold_count/2 + 1`（冷启动面板的严格多数）。理由（`:821-826`）：skeptic 0 是「续跑的门卫」，它的通过票不能把边缘面板推过线。
- skeptic 0 先跑；**高置信度、非 blocking 的驳回是决定性的**，短路其余面板（`:1745-1752`）。
- `achieved = quorum_achieved && !decisive_refute`（`:1790`）。
- **全部驳回者都是 blocking** ⇒ `Blocked`（需用户决策），注释解释了不对称性（`:1817-1823`）：*"Over-pausing is cheaply undone by a resume, whereas nudging a model against an unfixable blocker is not."*

**预算 / 停滞 / 退避**：

| 机制 | 值 | 位置 |
|---|---|---|
| 审核轮数上限 | 默认 10 | `goal_classifier.rs:34` |
| 停滞阈值 | 同一 gap 指纹连续 2 次 ⇒ `NoProgressPaused` | `goal_tracker.rs:13` |
| 策略师加成 | 上限 +3，停滞阈值放宽到 5 | `goal_tracker.rs:16,20-21` |
| 续接退避 | 连续 3 轮无进展 ⇒ `BackOffPaused` | `goal_support.rs:7` |
| 复审升级 | 距上次审核 ≥8 轮 ⇒ 注入加固块，超过 3 倍阈值标题变 `"STOP DRIFTING — VERIFY THE REMAINING GAP NOW."` | `goal_support.rs:219,476` |
| Token 记账 | **单调高水位**，不用 `current - baseline`（压缩会让总量缩小） | `goal_tracker.rs:377-386` |

**提示注入加固**（`goal_support.rs:343-374`）—— 值得单独抄的一条：

- `neutralize_directive_braces`：在每个 `{`/`}` 里插入零宽字符，模型自产文本**无法伪造占位符**。
- `neutralize_directive_slot`：额外跑 `neutralize_reminder_tags`，模型自产文本**无法闭合 `</system-reminder>`**。
- 应用于 `bail_preface`、`verifier_gaps`、`strategist_note`、`next_step`（`:396-399`）。
- strategist 备注额外用**每次渲染不可猜的 nonce** 围栏（`:524-560`）。

### 3.3 自审核：对抗性怀疑者面板（「自审核文档」的真实来源）

**先纠正一个命名预期**：grok-build **没有**「写一份设计文档再自审文档」的现成流程。已 grep 确认**已下载的 38 个文件子集中** 0 命中（上游全库未逐文件核对）：`design_doc` / `design doc` / `proposal` / `rfc` / `spec.md` / `self-review` / `self_review` / `red team` / `second opinion`。`extensions/review.rs` 更是**只记录人类在 IDE 里的行内评论**（落 GCS，评论正文都被丢成 null，且**从不回流给模型**）。

**真正可借鉴的「自审核」是怀疑者面板**（`goal_classifier.rs` + `tpl/goal_verifier_prompt.md`）。它审的是**交付物**，不是计划本身。计划层面只有一种审计：**防篡改** —— `PLAN_CHANGES` 是当前计划相对 `plan.baseline.md` 的 diff，注释：*"A weakened, deleted, or self-serving criterion is itself grounds to refute."*（`evidence.rs:23`）

**审核者 prompt 的骨架**（`goal_verifier_prompt.md`，原文要点）：

1. **角色**：*"You are an **adversarial verifier** … You are NOT the agent that produced the work below. Your job is to **refute** that the objective has been met."*
2. **默认驳回**：*"**Default to `refuted: true` if uncertain** — a false-positive (passing broken work) ends the loop wrongly and is far worse than one more iteration."*
3. **审计而非代劳**：*"AUDIT the evidence the implementer already produced — do NOT build your own."*；证据不足时 **refute 并要求实施方补**，自己不许补（`:21,36`）。
4. **反棘轮（Anti-ratchet）**：*"On a re-verification round (PRIOR_GAPS non-empty), your PRIMARY job is to check that each prior gap is genuinely fixed. The bar does NOT rise between rounds: a NEW objection that earlier rounds did not raise is grounds to refute ONLY when it is a demonstrable defect … never a stylistic or test-construction preference the prior round implicitly accepted. Raising a fresh nitpick each round while the criteria hold is the failure mode that makes goals unfinishable."*
5. **契约不可变**：*"OBJECTIVE and any artifacts it explicitly names are the immutable contract … PLAN_FILE is a derived checklist: its numbered criteria may clarify but never narrow or override OBJECTIVE."*
6. **诚实性检查**：*"a FINAL_RESPONSE claim of work on a file absent from CHANGED_FILES is fabricated — refute."*；散文不算证据。
7. **blocking 分类**：`none`（模型可修）/ `contradiction`（自相矛盾）/ `unverifiable`（本环境无法取证）—— 后两者**不是重试信号，是找用户**。
8. **结构化输出**：严格 JSON + 终结 token。

```json
{
  "refuted": true,
  "findings": [{"kind": "bug|gap|todo", "location": "path:line or where", "detail": "one line"}],
  "evidence": "string — one-line summary citation",
  "confidence": "high",
  "blocking": "none",
  "details_md": "Markdown summary of your findings"
}
```

终结 token 必须**恰好**是 `Refuted` 或 `Not Refuted`（JSON 权威，token 是快路径）。

**证据包**（`goal_classifier/evidence.rs:134` `build_classifier_evidence_packet`）：

```text
OBJECTIVE:
{objective}

CHANGES_FILE: {abs path | (unavailable)}

CHANGED_FILES:
- path
(… and N more)          # 上限 300

PLAN_FILE: {abs path | (unavailable)}

PLAN_CHANGES:
{diff | (none)}

FINAL_RESPONSE:
{text}
```

哨兵值**刻意区分**（`evidence.rs:67-76`）：`(unavailable)` = 根本没有计划/变更；`(none)` = 有计划但没变过。

**信任模型**：`OBJECTIVE` 是用户原话、**逐字嵌入**；其余模型/工作区派生字符串都要消毒（路径去控制字符 `sanitize_path_control_chars` `evidence.rs:210`、`FINAL_RESPONSE` 去控制 token `sanitize_final_response` `:959`）。

**Kind lens（文档审核视角）** —— 由计划里的 `## Goal kind` 标签选择（`goal_classifier.rs:1124-1134`）：

| kind | lens 文件 | 猎杀目标 |
|---|---|---|
| `code-change` | `goal_verifier_kind_lens_code_change.md` | 端到端真实性、诚实测试 |
| `analysis` | `goal_verifier_kind_lens_analysis.md` | *"a fluent, confident analysis that is actually wrong. Verify the reasoning, do not grade the prose."* |
| `research` | `goal_verifier_kind_lens_research.md` | *"Source-back every claim — for each material factual assertion, OPEN the cited source and confirm that source actually states it."* |

### 3.4 可借鉴 / 不可借鉴

**直接抄（高性价比）**

| # | 借鉴点 | 来源 | maclaw 落点 |
|---|---|---|---|
| B1 | 计划是**磁盘上的文件**，不是数据库行；模型拥有它，harness 只读 | `goal_plan_block.md`、`goal_tracker.rs:490` | §6.1 |
| B2 | `## Task checklist` 的 `- [ ]` 由 harness **挖掘下一步** | `goal_next_step.rs:33` | §6.1 / §6.4 |
| B3 | `## Verification plan` + `## Deviations`（唯一可追加小节） | `goal_plan_block.md` | §6.1 |
| B4 | `## Goal kind` 标签 → 审核 lens | `goal_classifier.rs:1124` | §6.2 |
| B5 | **默认驳回** + 解析失败 fail-closed | `goal_verifier_prompt.md:1`、`goal_classifier.rs:777` | §6.2 |
| B6 | **反棘轮**：第 2 轮起只复核上轮 findings | `goal_verifier_prompt.md` Anti-ratchet | §6.2 / §6.3 |
| B7 | 严格 JSON + 终结 token 双通道 | `goal_verifier_prompt.md` Output contract | §6.2 |
| B8 | `blocking` 三分类，区分「再试」与「找用户」 | `goal_verifier_prompt.md` rule 8 | §6.2 |
| B9 | 计划基线 diff 检测**削弱验收标准** | `goal_classifier/evidence.rs:23` | §6.4 |
| B10 | 三种停止判定分属不同主体 | `goal.rs:1400` 流程图 | §6.4 |
| B11 | 计划文件是跨压缩的载体（压缩后重新挖下一步） | `goal_tracker.rs:490`、`goal.rs:1153` | §6.4 |
| B12 | 提示注入消毒（braces + reminder tags + nonce 围栏） | `goal_support.rs:343-374,524-560` | §6.4（安全） |
| B13 | 停滞指纹检测（同一 gap 两次 ⇒ 停） | `goal_tracker.rs:13,1049` | §6.4 |
| B14 | 策略师：改**怎么做**，不改**做什么**；不得编辑计划文件 | `goal_strategist_prompt.md:27`、`goal_strategist.rs:259` | §6.4 |
| B15 | 未知状态重载为「可恢复的暂停」，绝不重载为「自动续跑的活跃」 | `goal_tracker.rs:73-87` | §6.4 |
| B16 | 审批结果未知 ⇒ fail-closed（留在模式里） | `exit_plan_mode/mod.rs` | §6.3 |
| B17 | 只在缺失时建文件、绝不截断；读失败不写盘 | `enter_plan_mode/mod.rs:178-212` | §6.1 |
| B18 | 行级评论 + 「要求修改不是终态」 | `plan_approval_view.rs:47` | §6.3 |

**需要改造后借鉴**

| # | grok 做法 | maclaw 的现实约束 | 改造 |
|---|---|---|---|
| M1 | 计划文件放会话目录 `~/.grok/sessions/<cwd>/<sid>/plan.md` | maclaw 有**远程 SSH** 与**云端 agent**：远端没有宿主本地 FS | 计划文件永远落**发起方**会话目录；远端/云端 Agent 通过上下文拿内容，不在远端建文件 |
| M2 | 路径闸门（只放行 plan.md） | maclaw 已有更强的**工具白名单** `filterGoalPlanPhaseTools`（连 bash 都拿掉），但远程另有 `filterRemoteCodingInquiryTools` | 用**工具白名单 + 受限写文档工具**双保险；白名单需按宿主（本地/远程/云端）各有一份 |
| M3 | 审核面板默认 3 个怀疑者 | 单机 GUI + 云端都敏感成本 | 默认 **1**（单判定者），配置项可升到 3；N>1 时实现多数法定人数 |
| M4 | 计划 = 唯一真相 | `corelib/goal` 有 FTS、`state_rev/text_rev` 修订号、事务写入 | **双写**：DB 行持有生命周期真相（状态/预算/尝试数），计划文件持有**内容契约**真相；由 plan/step 动作同步，DB 存 `plan_rev` 做一致性校验 |
| M5 | 审核直接读工作区 diff | 远程/云端的工作区不在宿主本地 | 证据包按宿主类型组装；**拿不到证据 ⇒ `blocking: unverifiable`**，不猜 |
| M6 | 用户审批是 TUI 交互式界面 | maclaw 是 GUI + 云端通道 | GUI 复用**已有的 coding plan gate UI**（`AIAssistantPanel.tsx:5214`）；云端走**审批回执**（通道内确认），语义一致、载体不同 |

**明确不借鉴**

| # | 不借鉴 | 理由 |
|---|---|---|
| N1 | 全量工具进上下文 / `search_tool`+`use_tool` 元工具路由 | 与本任务无关；maclaw 有语义规划器，这是优势 |
| N2 | `server__tool` 明文命名 | 既有 `tool-routing-improvement-plan-zh.md` R1 已否决（第三方 MCP 工具名是服务端控制的不可信字符串） |
| N3 | 权限层重构 / worktree / sandbox / 子代理路由 | 与本任务无关 |
| N4 | `PlanModeDecision{Approve,Reject,Defer}` 那套 workspace 协议 | 上游已废弃不用（活路径是 ACP 反向请求），照抄会引入死协议 |
| N5 | `extensions/review.rs` | 只是人类评论的云端落库，且丢弃评论正文、不回流模型 |

---

## 4. maclaw 现状盘点

### 4.1 现有 `/goal` 全链路

```text
/goal <目标描述>
  → im_command_kind.go:75  classifyImmediateIMCommand → imCommandGoal
  → im_command_handlers.go:129 → handleGoalCommand
  → im_command_goal.go splitGoalCommand → goalSlashCreate
  → handleGoalCreate:
       - 拒绝已有活跃目标
       - store.Set(userID, objective)  → corelib/goal/store.go (sqlite)
       - syncCodingWorkbenchSessionPlanFromGoal
       - ensurePureCodingArmedForGoalContinuation   ← 已支持编程 agent 重入
       - scheduleGoalContinuationUnlessLive → goalContinuation.scheduleDelayed
  ── 冷却 2s ──
  → goal_continuation.go dispatchContinuation → runForegroundContinuation
       轮 1  buildContinuationPrompt → buildGoalPlanPrompt
             「[系统续接][plan] 先理解并分解目标，不要实现。」
             → 模型调 goal(action="plan", understanding, steps[], acceptance_criteria[])
             → store.SavePlan → phase = execute
       轮 2+ buildGoalExecutePrompt
             「[系统续接][execute] 按步骤执行目标…本轮只能提交步骤 N」
             → 模型调 goal(action="step", index=N, status=progress|done, result)
             → store.UpdateStep
       末轮  模型调 goal(action="complete", summary)
             → goal.CompletionRefusal 检查：全部 step=done + summary 逐条包含每条验收标准（子串匹配）
             → 通过才 StatusComplete
```

**宿主覆盖现状（必须分清）**：

- **会话** ✓ 完整：本地 IM 链 + `guiapp/goal_continuation.go`。
- **编程 agent（本地/远程）** ✓ 完整：`handleGoalCreate` 里已有 `ensurePureCodingArmedForGoalContinuation`，续接轮会重入 CodingSubAgent / RemoteCodingSubAgent。
- **云端 agent** ✗ **只有一半**：`corelib/agentservice` 有 goal store（`core_agent_executor.go:1309` `goalStoreForDataDir`）与 dynamic host provider（create/get/update），但 **没有 plan/step/complete 动作，也没有续接循环**（grep `goalContinuation|scheduleDelayed|MaybeScheduleContinuation` 在 `MaClawSrv/` 与 `corelib/agentservice/` 均 0 命中）。

⇒ **本次改动必须把「审核」与「计划文件」做成内核能力**（沉 `corelib/`），并为云端补一条续接循环入口，否则云端拿不到审核语义，三宿主行为必然分叉（见 §7 P2-C 与 §10 R13）。

### 4.2 现有数据结构（`corelib/goal/types.go`）

```go
type Goal struct {
    GoalID, UserID, Objective string
    Status  Status   // active|paused|budget_limited|complete|failed
    Phase   Phase    // plan|execute
    TokenBudget, TokenWindow, MaxTurns int
    TokensUsed, TimeUsedSeconds, TurnsUsed int
    AcceptanceCriteria []string
    ProjectPath string
    Understanding string
    Steps []Step    // Index/Title/Detail/Status/Result
    ConsecutiveNoToolTurns int
    Summary string
    StateRev, TextRev int64
}
```

SQLite：`corelib/goal/store_sqlite.go:90` `goalSQLiteSchema`（`goals` 表 + `goals_fts` FTS5 + `goal_meta`）；迁移是**幂等 `ALTER TABLE ... ADD COLUMN`**（`:63-64`）。

### 4.3 共享内核地图（本次最关键的架构约束）

「本地/云端 agent 内核是同一套体系」在本仓的具体落点：

| 内核件 | 位置 | 职责 | 本地 GUI | 编程 agent | 云端 agent |
|---|---|---|---|---|---|
| 目标存储 | `corelib/goal/` | 目标行、生命周期、修订号 | ✓ | ✓ | ✓ |
| 目标工具结果分类 | `corelib/agentruntime/goal_tool_outcome.go` | 把 goal 工具结果判成成功/失败 | ✓ | ✓ | ✓ |
| 工具 schema 注册 | `corelib/agent/tool_register_core.go` | 模型可见的工具定义 | ✓ | ✓ | ✓ |
| 动态宿主目标 provider | `corelib/agentservice/dynamic_host_goal.go` | host-owned 目标能力（create/get/update，**窄面**） | — | ✓ | ✓（窄面） |
| 目标状态词表 | `corelib/goal.StatusCanonical/StatusOptions/StatusHint` | 状态词与提示的**唯一来源** | ✓ | ✓ | ✓ |
| 续接调度 | `guiapp/goal_continuation.go` | 冷却、owner 窗口、世代号、admit 票据 | ✓ | ✓（重入） | ✗ **缺失**（需在 P2-C 补） |
| UI（目标条/清单/门） | `guiapp/frontend/src/components/ai/` | 可视化 | ✓ | ✓ | ✗（云端走通道回执，P3-8 补协议） |

**结论**：**文档制品层与审核契约层必须落在 `corelib/`，编排的「决策」也要落在内核，「调度」和「UI」留宿主。** 这样三种宿主的行为一致，改一处生效三处。

**`dynamic_host_goal.go` 的窄面不是障碍**：它的 schema 只允许 objective/status/note（`reviewedHostGoalInvocationSchema`），并明确 *"Field presence decides create/get/complete/fail. token_budget, max_turns, pause, resume, action, and project_path are rejected."*，还说 *"This is not task.track.local or agent.delegate.subtask."*

——因为**审核是宿主行为，不是模型行为**：模型不需要新的工具动词，宿主运行时自己决定「声明完成 ⇒ 进入审核」。所以**不需要扩展 provider schema**，云端天然受益。

### 4.4 已有可复用件（重要，不要重造）

| 件 | 位置 | 复用方式 |
|---|---|---|
| **计划门 UI**（批准/跳过/拒绝 + 60s 自动批准倒计时） | `AIAssistantPanel.tsx:1847,:5214,:5349-5386`；`coding_workbench_align.go:2015` | 设计模式的**人工确认门**复用同一套组件与事件流 |
| **plan 阶段只读工具闸门** | `coding_workbench_plan.go:448,:461`（本地）、`:2067`（远程） | 设计阶段工具集 = 只读集 + 受限写设计文档 |
| **目标条**（含 `phase` 字段、planning/executing/waiting/paused/budget/failed 标签） | `goal_bar.go:615`；`goalQuickBarModel.ts` | 新增 `designing` / `reviewing` 标签 + 审核轮次展示 |
| **清单卡片**（`目标清单 / ✓ 1. … / → 2. … / 进度：第 x/y 轮` 文本 → 结构化） | `GoalChecklistCard.tsx` | 设计模式复用同一渲染管线 |
| **续接引擎**（冷却、owner turn 窗口、停机围栏、世代号、admit 票据） | `goal_continuation.go` 全文 | 自审轮次复用同一调度/围栏机制，不另造并发控制 |
| **模型可见工具 schema** | `corelib/agent/tool_register_core.go:480`；`guiapp/coding_subagent.go:20254` | 新工具/新动作必须同步这两处 |
| **状态词表唯一来源** | `corelib/goal/types.go` `StatusCanonical/StatusOptions/StatusHint` | 新增审核状态词时**必须**在这里加，别处不许自造词表 |

### 4.5 缺口清单（对照 grok）

| # | 缺口 | maclaw 现状 | grok 做法 | 风险 |
|---|---|---|---|---|
| G1 | **无独立审核** | 模型调 `complete` 即完成，`CompletionRefusal` 只做子串匹配 | 怀疑者面板，默认驳回 | 自证完成；中文长句的子串匹配本来就脆 |
| G2 | **计划是 DB 行，不是文件** | 压缩/重启后靠 DB 复原；计划不可 diff、不可被模型直接读 | 计划文件即契约，跨压缩载体 | 计划内容无法防篡改；模型自产的 understanding/steps 没有「原文」可查 |
| G3 | **`/goal` 无人工确认门** | 创建即开跑 | goal 模式计划用户看不见；plan 模式有门 | 方向错了要跑几小时才发现 |
| G4 | **无「卡住了」诊断** | 只在 2 轮无工具时暂停 | 策略师给一个结构性建议 | whack-a-mole：每轮修一点，永远不收敛 |
| G5 | **无停滞检测** | 无 | 同一 gap 指纹连续 2 次 ⇒ 停 | 无限循环烧 token |
| G6 | **无提前收工检测** | 仅 `ConsecutiveNoToolTurns>=2` | 9 种弃场措辞正则 + 仍有待办才触发 | 模型说「已完成」就真停 |
| G7 | **验收判定脆** | `MissingCriteria` 子串匹配 | 审核者逐条判 MET/UNMET + 引用证据 | 中文/改写过的标准必然漏判 |
| G8 | **无 kind lens** | 无 | `## Goal kind` → 分析/研究/改码三种 lens | 「分析类」交付物被按「改码类」标准审 |
| G9 | **提示注入面** | 续接提示裸拼模型自产文本（`buildGoalExecutePrompt`） | braces + reminder tags + nonce 消毒 | 模型自产内容可伪造占位符/闭合标签 |
| G10 | **下一步靠 DB 状态** | `CurrentStep()` 取首个 pending/progress | 挖掘计划文件首个未勾选框 | 计划与执行状态可能漂移 |
| G11 | **审核能力在云端缺失** | 审核若只做在 `guiapp/`，云端 agent 就没有 | 内核编排 ⇒ 三宿主一致 | 本地严、云端松 ⇒ 行为分叉 |

---

## 5. 目标架构

### 5.1 三层分解

```text
┌────────────────────────────────────────────────────────────────────┐
│ 宿主层                                                             │
│  GUI 会话 │ GUI 编程 agent（本地/远程） │ MaClawSrv 云端 agent      │
│  ├ 调度：冷却 / owner 窗口 / 世代号 / admit 票据                   │
│  └ UI：目标条 / 清单卡片 / 确认门 / 审批回执                        │
│           │  实现注入（Reviewer / Scheduler / Notifier）            │
│     ┌─────▼─────────────────────────────────────────────────┐      │
│     │  宿主编排层  corelib/agentruntime（新增 goal_verify.go）  │      │
│     │  证据包构建 → 调审核者 → 法定人数 → 判定 → 回注/暂停      │      │
│     │  纯决策，不碰 UI、不碰调度                                │      │
│     └─────┬─────────────────────────────────┬──────┘           │
│           │                                 │                   │
│     ┌─────▼─────────────┐         ┌─────────▼──────────────────┐ │
│     │ 审核契约层          │         │ 文档制品层                 │ │
│     │ corelib/verify（新）│         │ corelib/designdoc（新）    │ │
│     │ Verdict/Findings   │         │ design.md 解析/挖掘/指纹   │ │
│     │ Quorum/AntiRatchet │         │ corelib/goal/planfile.go  │ │
│     │ + lens 模板         │         │ plan.md + plan.baseline.md│ │
│     └───────────────────┘         └────────────────────────────┘ │
│           │                                 │                   │
│     ┌─────▼─────────────────────────────────▼─────┐             │
│     │ 共享底层：会话目录文件系统 + 消毒 + 围栏        │             │
│     └─────────────────────────────────────────────┘             │
└────────────────────────────────────────────────────────────────────┘
```

### 5.2 数据流：`/doc` 自审-自改循环

```text
/doc <需求描述>
  │
  ├─► 新建 design.md（仅当缺失；绝不截断）   [state=drafting]
  │     工具集：只读集 + 受限写 design.md（本地/远程/云端各一份只读集）
  │
  ├─► Agent 探索（只读）→ 写 design.md 草稿
  │     必须含：## 目标 ## 背景与约束 ## 现状调研 ## 方案
  │             ## 关键改动点 ## 验收标准 ## 验证计划 ## 任务清单
  │
  ├─► Agent 调 design_doc(action="submit")
  │     └─► [state=reviewing]
  │           构建证据包：REQUIREMENT + ARTIFACT_PATH + PRIOR_FINDINGS
  │           审核者（默认 1 个怀疑者，独立角色，独立上下文，宿主侧运行）
  │             ├─ 输出缺失/解析失败 ⇒ fail-closed：approved=false
  │             └─ 输出 JSON {approved, findings[], blocking, ...}
  │
  ├─► approved=false？
  │     ├─ blocking ∈ {contradiction, unverifiable} ⇒ 停下，交给用户（不无限自改）
  │     ├─ 轮次 < 上限（默认 3）⇒ [state=revising]
  │     │     findings 注入下一轮续接提示（带消毒）
  │     │     Agent 修改 design.md（不得削弱 ## 验收标准 的语义）
  │     │     ⇒ 回到 submit
  │     ├─ findings 指纹与上一轮相同 ⇒ 停滞 ⇒ [state=awaiting_user]，标注「自审已停滞」
  │     └─ 轮次用尽 ⇒ [state=awaiting_user]，附最后一次 findings
  │
  ├─► approved=true ⇒ [state=awaiting_user]
  │     展示文档 + 审核结论 + 「采纳 / 要求修改 / 放弃」
  │     ├─ 采纳      ⇒ [state=approved] → 可选：/goal <目标> 或 /doc export
  │     ├─ 要求修改   ⇒ findings/feedback 注入下一轮 ⇒ [state=revising]
  │     └─ 放弃      ⇒ [state=abandoned]
  └─► 压缩 / 重启：状态 + design.md 均持久化，压缩后继续同一轮
```

### 5.3 状态机：设计模式

持久化于 `design_docs` 表 + 会话目录快照。

| 状态 | 含义 | 允许的工具 | 允许写设计文档 |
|---|---|---|---|
| `inactive` | 未进入 | 全部 | 否 |
| `drafting` | 起草中 | 只读集 + `design_doc` | 是 |
| `reviewing` | 审核中 | 只读集 | 是（审核者只读，不许改） |
| `revising` | 按 findings 修改中 | 只读集 + `design_doc` | 是 |
| `awaiting_user` | 等人工确认 | 全部 | 是（用户改文档后可直接采纳） |
| `approved` | 已确认 | 全部 | 是（导出需显式动作） |
| `abandoned` | 已放弃 | 全部 | 否 |

**瞬态折叠**（照抄 grok `from_snapshot()`）：重载时 `reviewing` / `revising` 折叠回 `drafting` 并保留 `review_round` 与 `findings`，避免重启后卡在中间态。

### 5.4 状态机：`/goal`（升级后）

```text
plan ──► execute ──► verifying ──► complete
  │          │            │
  │          │            ├─ rejected ⇒ execute（findings 回注）
  │          │            ├─ stalled  ⇒ paused(no_progress)
  │          │            └─ blocked  ⇒ paused(needs_user)
  │          └─ tool-free no-op ×2 ⇒ paused(no_tool)
  └─ plan 文件写入失败 ⇒ failed
```

新增 `goal.PhaseVerify = "verify"`（`corelib/goal/types.go`）；目标条 `phase` 字段已存在（`goal_bar.go:637`），只需前端加 `reviewing` 标签。

### 5.5 三宿主能力矩阵（用户明确要求：会话 / 编程 agent / 云端 agent）

| 能力 | 会话 | 编程 agent（本地） | 编程 agent（远程 SSH） | 云端 agent |
|---|---|---|---|---|
| `/doc` 设计模式 | ✓ | ✓ | ✓ | △ 需接 design 续接循环（P2-C） |
| `/doc` 自审-自改循环 | ✓ | ✓ | ✓ | △ |
| `/goal` 计划文件（契约） | ✓ | ✓ | ✓ | △ 需先有 goal 续接循环（P2-C） |
| `/goal` 完成审核 | ✓ | ✓ | ✓ | △ 需先有 goal 续接循环（P2-C） |
| 下一步挖掘（`- [ ]`） | ✓ | ✓ | ✓ | △ |
| 停滞检测 / 策略师 | ✓ | ✓ | ✓ | △ |
| 提示注入消毒 | ✓ | ✓ | ✓ | ✓（内核即生效） |
| 人工确认门 | GUI 面板 | GUI 面板（coding workbench tab） | GUI 面板 | 通道内审批回执 |
| 计划文件位置 | 发起方会话目录 | 同左 | 发起方会话目录（**远端不建文件**） | 服务端会话目录 |
| 审核者运行位置 | 发起方 | 发起方 | **发起方**（不跑在远端） | 服务端 |
| 只读工具集 | `filterGoalPlanPhaseTools` | 同左 | `filterRemoteCodingInquiryTools` | dynamic host 只读集 |

**图例**：✓ 今天就有；△ 本次补齐（内核件就绪，缺宿主接线或续接循环）。

**四条硬约束**（写进验收）：

1. **审核者永远跑在发起方**。远端/云端模型的「自证」不算审核；审核必须由发起方的独立角色执行。
2. **计划文件永远在发起方**。远端/云端 Agent 拿内容，不建文件；这样「唯一真相」在唯一位置，压缩/重启/迁移都不丢。
3. **审核是宿主行为，不是模型行为**。模型工具面**不新增**审核动词（`dynamic_host_goal.go` 的窄面保持不变）；宿主运行时在「声明完成」后自己进审核阶段。
4. **云端 agent 必须先有 goal 续接循环**。云端目前只有目标存储与 create/get/update，没有 plan/step/complete，也没有调度；审核的触发点是「声明完成」，没有续接循环就没有触发点。因此 **P2 必须包含一条云端续接循环入口（P2-C）**，否则云端只是「能创建目标」，不是「能跑目标」。

---

## 6. 详细设计

### 6.1 文档制品层

#### 6.1.1 设计文档格式（`design.md`）

```markdown
# 设计：<一句话标题>

## 目标
<交付什么，一句话>

## 背景与约束
<已知事实、硬约束、范围边界>

## 现状调研
- <文件路径> — <现有实现是什么>
- <函数/类型> — <可复用什么>

## 方案
<推荐方案，不是方案罗列>

## 关键改动点
| 文件 / 位置 | 改什么 | 影响 |
|---|---|---|

## 验收标准
1. <可核对的结果型条件>

## 验证计划
1. [gating] <动作> — <必须观察到的结果>

## 任务清单
- [ ] <可独立执行的一步>
- [ ] <下一步>

## 偏离记录
<!-- 唯一允许追加的小节；每条一行：改了什么 + 为什么 -->
```

**格式契约**（与 grok 的「建议性结构 + 一个机器级要求」同构）：

- **必须**：`## 验收标准`、`## 验证计划`、`## 任务清单` 三节**必须存在且非空**（解析器可校验）。
- **建议**：其余小节缺失时只给提示，不阻断。
- `## 任务清单` 用**字面** `- [ ]` / `- [x]`（照抄 grok `goal_next_step.rs:113` 的严格性）。
- `## 偏离记录` 是**唯一可追加**的小节；其它小节被改动时不物理拦截，而是由**基线 diff + 审核驳回**处理（见 §6.4.2）。

#### 6.1.2 新包 `corelib/designdoc/`（内核，宿主无关）

```go
// corelib/designdoc/model.go
package designdoc

type Section string
const (
    SectionGoal, SectionContext, SectionFindings, SectionApproach,
    SectionChanges, SectionAcceptance, SectionVerification, SectionTasks, SectionDeviations Section = "..."
)

type Document struct {
    Title      string
    Sections   map[Section]string
    Acceptance []Criterion
    Verify     []Criterion
    Tasks      []Task
    Raw        string
}

type Criterion struct { Index int; Text string; Gating bool }
type Task     struct { Index int; Text string; Done bool }

// 解析：容忍缺失小节（给提示），但三节必需小节缺失 → 返回错误
func Parse(raw string) (*Document, error)

// 挖掘下一个未完成任务（跳过 ## 偏离记录 / ## 非目标）
func (d *Document) NextTask() (Task, bool)

// 渲染：把任务勾选状态写回 Markdown（只改勾选标记）
func (d *Document) WithTaskDone(index int) string

// 指纹：用于停滞检测
func (d *Document) Fingerprint() string
```

```go
// corelib/designdoc/store.go
type Store struct{ /* sqlite：design_docs 表 */ }
func (s *Store) Get(sessionKey string) (*Record, error)
func (s *Store) Save(r *Record) error
func (s *Store) Clear(sessionKey string) error
```

#### 6.1.3 文件位置与写入纪律

- 真相位置：`<dataDir>/sessions/<sessionKeyHash>/design.md`
  （sessionKeyHash = 对 `desktop-user:<projectPath>` 这类 session key 做稳定哈希，避免路径注入）
- **只在缺失时创建**，绝不截断已有文件（照抄 `enter_plan_mode/mod.rs:183`）。
- 读失败（非 NotFound）⇒ **不写盘**（fail-closed，`:196-210`）。
- 写入走**原子替换**（临时文件 + rename），避免半截文档。

#### 6.1.4 导出到项目（用户显式动作）

- `/doc export [路径]`：写到项目内 `docs/design/<slug>.md`。
- 导出**不是**自动的；每次导出都在 UI 上明确提示目标路径。
- 导出内容 = 当前 design.md 原文 + 末尾追加审核记录小节（`## 审核记录`，含轮次、结论、findings）。
- 导出动作需要越过设计模式的写闸门 ⇒ 必须走一条**显式的、用户触发**的路径，而不是模型自选的工具调用。

### 6.2 审核契约层（新包 `corelib/verify/`，内核，宿主无关）

#### 6.2.1 数据结构

```go
// corelib/verify/verdict.go
package verify

type Finding struct {
    Kind     string `json:"kind"`     // bug | gap | todo | risk | contradiction
    Location string `json:"location"` // path:line 或 "## 小节 / 第 N 条"
    Detail   string `json:"detail"`   // 一行
}

type Verdict struct {
    Approved   bool      `json:"approved"`
    Findings   []Finding `json:"findings"`
    Evidence   string    `json:"evidence"`
    Confidence string    `json:"confidence"` // high | medium | low
    Blocking   string    `json:"blocking"`   // none | contradiction | unverifiable
    Summary    string    `json:"summary"`
}

type Result struct {
    Verdict Verdict
    Raw     string
    Detail  string
}
```

#### 6.2.2 解析规则（fail-closed）

1. 优先从 JSON 块解析（容忍 Markdown 代码围栏）。
2. 解析失败 / 缺 `approved` 字段 / 超时 / 审核者报错 ⇒ **`Approved=false`**，并置 `Blocking="unverifiable"`，`Summary="审核未产出可解析的判定，按未通过处理"`。
3. 终结 token（若模型额外输出 `Refuted` / `Not Refuted`）与 JSON 冲突时，**JSON 权威**（照抄 grok）。
4. `Approved=true` 但 `Findings` 非空且非 `info` 级 ⇒ 视为不一致，按 `Approved=false` 处理（保守）。

#### 6.2.3 法定人数（照抄 grok `goal_classifier.rs:827`）

```go
// Aggregate 返回 (驳回数, 总数, 是否通过)。规则照抄 grok goal_classifier.rs:827。
func Aggregate(results []Result) (refuted int, total int, passed bool) {
    total = len(results)
    if total == 0 {
        return 0, 0, false // 空面板 ⇒ 驳回（fail-closed）
    }
    // 判定者 0 是 reject-gatekeeper：它的「通过票」不计入多数；
    // 但它的高置信度、非 blocking 驳回是决定性的（短路整个面板）。
    if !results[0].Verdict.Approved &&
        results[0].Verdict.Confidence == "high" &&
        results[0].Verdict.Blocking == "none" {
        for _, r := range results {
            if !r.Verdict.Approved {
                refuted++
            }
        }
        return refuted, total, false
    }
    if total == 1 {
        if results[0].Verdict.Approved {
            return 0, 1, true
        }
        return 1, 1, false
    }
    // 冷面板（判定者 1..N-1）的严格多数
    needed := (total-1)/2 + 1
    notRefuted := 0
    for i, r := range results {
        if !r.Verdict.Approved {
            refuted++
            continue
        }
        if i == 0 {
            continue // gatekeeper 的通过票不计数
        }
        notRefuted++
    }
    return refuted, total, notRefuted >= needed
}
```

默认 N=1（成本）。配置 `goal_verify_panel_size`（1..3）可调。

**法定人数算例**：N=3 ⇒ 冷面板 2 个，`needed = 2/2+1 = 2`（两个冷判定者都要 not-refuted）；N=2 ⇒ 冷面板 1 个，`needed = 1`；N=1 ⇒ 单判定者，not-refuted 即通过。判定者 0 的**通过票永远不计数**，但它的高置信度非 blocking 驳回**直接否决整个面板**。

#### 6.2.4 反棘轮（Anti-ratchet）

第 2 轮及以后，审核提示词切换为「复核模式」：

- 优先逐条核对 `PRIOR_FINDINGS` 是否已真正修复。
- **新问题只有在能引用需求原文/验收标准条款时**才允许作为驳回理由；风格偏好、措辞偏好一律不驳回。
- 连续两轮 findings **指纹相同** ⇒ 判定停滞，停止自审，交给用户。

#### 6.2.5 Lens（按文档类型选择）

| lens | 适用 | 猎杀目标 |
|---|---|---|
| `design` | 设计文档 | 需求覆盖缺口、前提假设未验证、方案不可落地、验收标准不可核对、缺少验证方法 |
| `code-change` | 代码交付 | 诚实测试、端到端真实性 |
| `analysis` | 分析报告 | *"fluent, confident analysis that is actually wrong"* |
| `research` | 调研报告 | 逐条溯源 |

设计文档用 `design` lens（**这是 maclaw 的新增，grok 没有**），写成模板 `corelib/verify/lenses/design.md`。

#### 6.2.6 证据包

```text
REQUIREMENT:      <用户原话，逐字，不消毒（可信）>
ARTIFACT_PATH:    <design.md / plan.md 的绝对路径>
ARTIFACT_DIGEST:  <文件 sha256 + 字节数 + mtime>
PRIOR_FINDINGS:   <none | 上一轮 findings 的紧凑列表>
```

所有模型/工作区派生字符串走**消毒**（§6.4 的 D1/D2）。

#### 6.2.7 审核者角色隔离

- 独立上下文（不继承实施方对话历史，避免「自我确认」）。
- 独立工具集（只读）。
- 默认与实施方**同模型不同角色**（grok 就是同模型不同角色）；可配置换模型。

#### 6.2.8 注入点（内核与宿主的接缝）

内核**不自己调 LLM**，而是暴露接口由宿主注入：

```go
// corelib/verify/reviewer.go
package verify

// Reviewer 执行一次审核。宿主注入自己的 LLM 调用实现。
type Reviewer interface {
    Review(ctx context.Context, req Request) (Result, error)
}
```

- GUI 宿主：注入发起方会话模型（本地/远程都用**发起方**模型，远端模型的「自证」不算审核）。
- 云端宿主（`MaClawSrv`）：注入服务端模型。
- 这样审核逻辑、判定规则、fail-closed 行为**只有一份**，三宿主行为一致。

### 6.3 文档设计模式（`/doc`）

#### 6.3.1 命令面

```text
/doc <需求描述>        进入设计模式并开始起草
/doc status            查看设计状态、轮次、最近 findings
/doc review            手动触发一次自审
/doc submit            提交当前文档进入自审（模型也会自动调）
/doc revise <说明>     带说明进入修改轮
/doc adopt             采纳（进入 approved）
/doc export [路径]     导出副本到项目
/doc abort             放弃
/doc                   帮助
```

命令归类：`guiapp/im_command_kind.go` 新增 `imCommandDoc`；分派在 `im_command_handlers.go` 新增 case；帮助文本加入 `localizedIMSlashHelpText`。

#### 6.3.2 模型可见工具

新增工具 `design_doc`（schema 同步到 `corelib/agent/tool_register_core.go` 与 `guiapp/coding_subagent.go`）：

```json
{
  "name": "design_doc",
  "description": "管理当前设计文档。动作：write（写设计文档）/ submit（提交自审）/ status（查看状态）。设计模式外调用会被拒绝。",
  "properties": {
    "action": {"type": "string", "enum": ["write", "submit", "status"]},
    "content": {"type": "string", "description": "完整的设计文档 Markdown（write 动作）。必须是整份文档，不是片段。"},
    "note": {"type": "string", "description": "本轮修改的简短说明（write 动作，可选）"}
  },
  "required": ["action"]
}
```

**与 grok 的关键差异**：grok 让模型用**普通编辑工具**写 `plan.md`；maclaw 用**专用工具**写，因为 maclaw 的写工具路径多、远程/本地不一致，且专用工具能强制「整份文档」语义（避免片段覆盖）。

#### 6.3.3 写闸门（按宿主分派）

设计模式激活时，工具集 = **对应宿主的只读集** + `design_doc`：

| 宿主 | 只读集来源 |
|---|---|
| 会话 / 本地编程 agent | `guiapp/coding_workbench_plan.go:461` `filterGoalPlanPhaseTools` |
| 远程编程 agent | `guiapp/coding_workbench_plan.go:2067` `filterRemoteCodingInquiryTools` |
| 云端 agent | dynamic host 的只读能力集 |

**不**把 `write_file` / `bash` / 任何写工具放进工具集。

grok 的路径闸门作为**第二道防线**保留给「用户显式放行写文件」的场景（P3，默认关闭）。

maclaw 的白名单比 grok 的路径闸门**更严**（grok 允许 bash，只拦编辑工具）。这意味着设计文档**只能**通过 `design_doc` 写 —— 单一写入口，天然消除「改了别处、文档没同步」。

#### 6.3.4 自审-自改循环的调度

复用 `goal_continuation.go` 的调度骨架（冷却、owner turn 窗口、世代号、admit 票据、停机围栏），新增 `design_continuation.go`：

- P1 走**同步**自审（审核在当前轮内完成，findings 作为下一轮续接提示）。这样 P1 不需要新的并发机制。
- P2 再评估**异步**（审核后台跑，UI 显示「审核中」）——需要新的后台轮次机制，单独排期。
- 续接提示模板（自审未通过时）：

```text
[设计自审][revise] 上一轮自审未通过。请按下列 findings 修改设计文档，然后再次调用 design_doc(action="submit")。

<findings 列表（已消毒）>

约束：
- 只能通过 design_doc(action="write") 修改设计文档，且必须整份提交。
- 不得改变 ## 验收标准 的语义（削弱验收标准本身就是驳回理由）。
- 偏离与新增约束追加到 ## 偏离记录，一行一条。
- 不要写业务代码；本模式只产出设计文档。
```

#### 6.3.5 人工确认门

复用 `AIAssistantPanel.tsx` 的 plan gate 组件形态，新增 `designGate`：

- 三按钮：**采纳 / 要求修改 / 放弃**。
- 展示：文档预览（Markdown 渲染）+ 审核结论（通过/未通过、轮次、findings 列表）。
- 复用 `formatPendingPlanApprovalText` 的文案范式，新增 `formatDesignApprovalText`。
- **不加自动批准倒计时**：设计文档是要人看的东西，自动批准会毁掉它的意义。（coding plan gate 的 60s 倒计时是给编程计划用的，保留原样。）

#### 6.3.6 与 `/goal` 的交接

- `/doc adopt` 后，UI 提示下一步命令：`/goal <目标>`（用设计的 `## 目标` 作默认 objective）。
- P2 起，`/goal` 的 plan 阶段**可以**直接复用 design.md 作为计划（若该会话存在已采纳的 design.md 且 objective 匹配），减少重复劳动。
  - 匹配规则：`design.## 目标` 与 goal objective 归一化后包含关系 ⇒ 直接复用，并记录 `plan_source=design_doc`。

### 6.4 `/goal` 执行模式升级

#### 6.4.1 计划文件即契约

- `goal(action="plan")` 在写 DB 的同时，写一份 `plan.md` 到 `<dataDir>/sessions/<sessionKeyHash>/goal/plan.md`。
- `plan.md` 结构（对齐 grok）：

```markdown
# 计划：<目标一句话>

## Goal kind
code-change | analysis | research

## 验收标准
1. ...

## 验证计划
1. [gating] ...

## 任务清单
- [ ] ...

## 偏离记录
```

- **`## Goal kind` 的来源必须显式**（否则这一节没人写，lens 选择就落空）：
  - `corelib/goal/types.go` 新增 `type GoalKind string` + `GoalKindOptions() = {code-change, analysis, research}` + `GoalKindCanonical(raw)`（**唯一词表来源**，与 `StatusCanonical` 同处，理由见 §4.3）。
  - `goal` 工具 schema 增加 `kind` 属性（§7 P2 同步 `tool_register_core.go` 与 `coding_subagent.go`）。
  - `goal(action="plan", ..., kind="code-change")` 在 `SavePlan` 时写入 `Goal.GoalKind`，并落进 `goal_kind` 列。
  - **回落规则**：模型没给 `kind` 时由宿主按会话类型推断（编程工作台 ⇒ `code-change`；其它 ⇒ `analysis`），推断值写回；**不允许留空**，因为 lens 选择依赖它。
- DB 侧新增 `plan_path` / `plan_rev` / `goal_kind`；`goal(action="step")` 同步把对应任务在文件里勾成 `- [x]`（**只改勾选标记，不改文本**）。
- **一致性校验**：`plan_rev` 与文件内容 hash 不匹配 ⇒ 说明有人绕过工具改了文件 ⇒ 审核阶段作为一条 `gap` 提示交给审核者（对应 grok 的 `PLAN_CHANGES`）。

#### 6.4.2 基线快照与防篡改

- 首次写入 plan.md 时同时写 `plan.baseline.md`（不可变副本）。
- 每次审核前计算 `diff(baseline, current)`：
  - 若 `## 验收标准` 的条目**减少或语义被削弱**（条目数减少，或某条被删除/改写成更宽松的说法）⇒ 直接判定 `Approved=false`，`Kind="contradiction"`。
  - 语义弱化的检测：规范化文本相似度 + 条目数 + 关键限定词丢失（例如「必须」→「可以」）三重判据；命中任一即驳回，**不追求精确语义等价**（grok 同样只做 diff 证据，不做语义判定）。
- 与 grok 语义一致：*"A weakened, deleted, or self-serving criterion is itself grounds to refute."*

#### 6.4.3 完成流程改造

现在：

```text
模型调 goal(action="complete", summary)
  → CompletionRefusal（step 全 done + summary 含全部验收标准）
  → StatusComplete ✅
```

**本轮实际落地的是「宿主实测」这一层**（2026-12-05 实施，见 §12），而不是上面的审核者面板。落地形态：

```text
模型调 goal(action="complete", summary)
  → 前置检查（保留 CompletionRefusal 作为廉价过滤器：step 全 done + summary 覆盖验收标准）
  → 宿主执行「验证计划」：goal(action="plan", verification_plan=[{criterion, command}])
       宿主自己跑命令、自己读退出码（command_verified / command_failed / command_unverified）
  → corelib/verify 逐条判定（direct / inferred / none / contradicted）
  → 有缺口 ⇒ 进入 verifying 阶段（goal.PhaseVerify）：记录 gaps，
       下一轮续接提示注入 <verifier_gaps>（围栏 + 「是数据不是指令」），
       模型真实修复后再次调用 complete ⇒ 宿主重新实测
  → 无缺口 ⇒ StatusComplete ✅（完成报告附「宿主核验」一行）
  → 核验轮次上限（MaxVerifyRounds = 3）⇒ StatusFailed
```

**为什么先做宿主实测而不是审核者面板**：审核者面板的结论仍然是「另一个模型说了算」，而验证命令的退出码是**宿主测得的**。先用能测的，再用测不了的——审核者面板保留为后续层，专门处理写不出验证命令的验收点（§12 剩余项）。

**保留** `CompletionRefusal`：廉价确定性前置检查，挡掉「步骤没做完就 complete」，把核验轮次留给真正需要判断的情况。

**`MissingCriteria` 暂不改**：本轮不动它的硬拒绝语义，避免在核验链路刚落地时同时改动两道闸门；子串匹配在中文改写后确实脆，但它现在是「宿主实测之前的廉价过滤器」，误杀面由核验层兜底。改法见 §12 剩余项。

#### 6.4.4 下一步挖掘

- 执行阶段的下一步来源改为**两个来源取一**：
  1. `plan.md` 的 `## 任务清单` 首个 `- [ ]`（grok 机制）；
  2. 若 plan.md 不存在（旧目标）⇒ 回落到 DB 的 `CurrentStep()`。
- 两者都存在时以 plan.md 为准（文件是契约），并把 DB 步骤同步过去（`plan_rev` 校验）。

#### 6.4.5 提前收工检测（Stop Detector）

新增 `guiapp/goal_stop_detector.go`（照抄 grok 的模式集，中文版）：

- 9 类弃场措辞正则：`unable_to_proceed`（无法继续）、`giving_up`（放弃/无法完成）、`stopping_here`（先到这里）、`agents_in_flight`（后台任务还在跑）、`check_back_later`（稍后再看）、`verdict_line`（VERDICT: PASS/FAIL）、`commit_push_pr`（已提交/已推送，等你合并）、`ready_for_review`（可以审阅了）、`please_deflection`（请提供更多信息）。
- **只在仍有未完成任务时触发**。
- **从不终止循环**，只把续接提示的开头换成「bail 前奏」。
- 刻意**不**加宽泛的「暂缓/稍后」模式（grok 的理由：误报率远大于信号）。

#### 6.4.6 停滞检测与策略师

- **停滞**：连续两轮审核 findings **指纹相同** ⇒ `paused(no_progress)`。
- **策略师**：连续 N（默认 3）轮审核未通过 ⇒ 调一次 LLM「策略师」：
  - 输入：目标、计划、历轮 findings、历史摘要。
  - 输出：**一个**结构性建议（改怎么做，不改做什么）。
  - 约束：不许改 `## 验收标准` 的语义；**不给策略师写工具**（maclaw 用「只输出文本、宿主只记录」实现，不引入 grok 的 RAII PlanGuard）。
  - 建议文本注入下一轮续接提示（加 nonce 围栏 + 消毒）。
  - 触发策略师时，审核轮数上限 +3、停滞阈值放宽到 5（照抄 grok）。

#### 6.4.7 续接提示模板（升级后）

```text
[系统续接][execute] 按步骤执行目标：<objective>

<当前步骤 / 下一个未勾选任务>
<已完成任务列表>
<验收标准（截断）>
<验证计划（要求执行）>

<verifier_gaps>          ← 审核未通过时插入
<strategist_note>        ← 策略师建议时插入（nonce 围栏）
<bail_preface>           ← 停止检测命中时插入
<reverify_block>         ← 距上次审核 ≥8 轮时插入
<next_step>

<消毒后的既有段落>
```

占位符渲染前，**所有模型自产文本**都要过：

- **D1 `neutralizeBraces`**：每个 `{`/`}` 内插零宽字符 ⇒ 模型文本无法伪造占位符。
- **D2 `neutralizeTags`**：转义/中和 `</system-reminder>` 一类闭合标签 ⇒ 无法闭合框架。
- **D3 `nonceFence`**：策略师备注用每次渲染不可猜的 nonce 围栏，围栏标记样式的行丢弃。

> ⚠️ 这是 maclaw 当前**没有**的一层。现状：`buildGoalExecutePrompt`（`goal_continuation.go:1854`）把 `g.Understanding`、`step.Title`、`step.Detail`、验收标准**裸拼**进提示。这些字段是模型自产的，虽以「自己骗自己」为主，但引入子代理/远程/云端执行后，就是真实的跨信任边界注入面。

#### 6.4.8 状态持久化与恢复

- 沿用 grok 的兼容策略：未知状态重载为**可恢复的暂停**，绝不重载为自动续跑的活跃（`goal_tracker.rs:73-87`）。
- 新增列持久化审核状态：

```sql
ALTER TABLE goals ADD COLUMN plan_path TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN plan_rev INTEGER NOT NULL DEFAULT 0;
ALTER TABLE goals ADD COLUMN goal_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN verify_state TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN verify_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE goals ADD COLUMN verify_findings_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE goals ADD COLUMN verify_gap_fingerprint TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN verify_verdict_json TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN last_strategy_note TEXT NOT NULL DEFAULT '';
ALTER TABLE goals ADD COLUMN consecutive_rejected INTEGER NOT NULL DEFAULT 0;
```

（迁移沿用 `store_sqlite.go:63-64` 的幂等 `ALTER` 风格：先 `PRAGMA table_info` 判存在再执行。全部零值默认，**不需要**回填。）

- `consecutive_no_tool_turns` 已有；新增 `consecutive_rejected` 供策略师触发。
- **状态词表唯一来源**：新增的审核状态词（`pending/reviewing/passed/rejected/stalled`）必须加到 `corelib/goal/types.go` 的 `StatusOptions()` 邻位，**别处不许自造词表**（`dynamic_host_goal.go` 的注释已明确这个约定：*"The vocabulary, its aliases, and its hint all live with the type itself in the goal package: this host and the GUI surface both serve goal.manage, and two copies of this answer would drift."*）

### 6.5 提示注入与信任边界（横切要求）

| 数据 | 信任级别 | 处理 |
|---|---|---|
| 用户原话（objective / 需求描述） | **可信** | 逐字嵌入，不消毒 |
| `plan.md` / `design.md` 正文 | 模型自产 | 注入任何提示前过 D1/D2；进审核证据包时按路径传递而非内联 |
| 审核者 findings | 模型自产 | 过 D1/D2 + 长度上限（单条 400 字符、总数 12 条，照抄 grok 上限） |
| 策略师备注 | 模型自产 | D1/D2 + D3 nonce 围栏 + 长度上限 4096 |
| 文件路径 | 工作区派生 | 去控制字符（`sanitizePathControlChars`），不内联进 prompt，只给路径 |
| 变更文件清单 | 工作区派生 | 上限 300 条（照抄 grok） |

---

## 7. 分阶段实施

### P0 — 共享内核（无新用户可见功能）

**目标**：把文档制品层与审核契约层建起来，可单测。

| 文件 | 动作 |
|---|---|
| `corelib/verify/verdict.go`（新） | `Finding`/`Verdict`/`Result` 类型 |
| `corelib/verify/parse.go`（新） | fail-closed 解析器（容忍代码围栏；终结 token 冲突时 JSON 权威） |
| `corelib/verify/aggregate.go`（新） | 法定人数（判定者 0 通过票不计入多数） |
| `corelib/verify/fingerprint.go`（新） | findings 指纹（停滞检测用） |
| `corelib/verify/prompt.go`（新） | 审核提示词渲染 + lens 注入 + PRIOR_FINDINGS 复核模式 |
| `corelib/verify/reviewer.go`（新） | `Reviewer` 接口（宿主注入 LLM 调用） |
| `corelib/verify/sanitize.go`（新） | D1 `neutralizeBraces`、D2 `neutralizeTags`、路径消毒 |
| `corelib/verify/lenses/design.md`（新） | 设计文档审核 lens |
| `corelib/verify/lenses/code_change.md` / `analysis.md` / `research.md`（新） | 移植 grok 三种 lens |
| `corelib/designdoc/model.go`（新） | 文档解析 / 任务挖掘 / 勾选写回 / 指纹 |
| `corelib/designdoc/store.go`（新） | `design_docs` 表 + 幂等迁移 |
| `corelib/designdoc/paths.go`（新） | 会话目录路径解析（sessionKey 哈希，防路径注入） |

**测试**：

- `corelib/verify/parse_test.go`：坏 JSON / 缺字段 / 围栏 / token 冲突 ⇒ 一律 fail-closed。
- `corelib/verify/aggregate_test.go`：N=1 / N=3 / 判定者 0 通过票不计入 / 空面板。
- `corelib/verify/sanitize_test.go`：`{next_step}`、`</system-reminder>` 无法生效。
- `corelib/designdoc/model_test.go`：缺小节 ⇒ 提示不阻断；缺三节必需小节 ⇒ 错误；`- [ ]` 严格解析；跳过 `## 偏离记录`。
- `corelib/designdoc/paths_test.go`：sessionKey 含 `../`、`:`、中文时不逃逸目录。

**验收**：`go test ./corelib/verify/... ./corelib/designdoc/...` 全绿。

---

### P1 — 文档设计模式（`/doc`，三宿主）

**目标**：`/doc <需求>` 能走完「起草 → 自审 → 自改 → 复审 → 人工确认」，且在会话 / 编程 agent / 云端 agent 上都能进。

| 文件 | 动作 |
|---|---|
| `guiapp/im_command_kind.go` | 新增 `imCommandDoc` + 分类（全角斜杠、大小写不敏感） |
| `guiapp/im_command_handlers.go` | 新增 case 分派 |
| `guiapp/im_command_doc.go`（新） | `handleDocCommand` + 动词解析 |
| `guiapp/design_continuation.go`（新） | 设计模式状态机 + 续接调度（复用 `goal_continuation` 的围栏/世代号） |
| `guiapp/im_tool_design.go`（新） | `design_doc` 工具处理（write/submit/status） |
| `guiapp/coding_workbench_plan.go` | 新增 `filterDesignPhaseTools`（本地）/ `filterRemoteDesignPhaseTools`（远程），= 对应只读集 + `design_doc` |
| `corelib/agent/tool_register_core.go` | 注册 `design_doc` schema |
| `guiapp/coding_subagent.go:20254` 附近 | 同步 `design_doc` schema（编程子代理） |
| `corelib/agentservice/dynamic_host_design.go`（新） | 云端 dynamic host 的设计能力（只读集 + `design_doc`） |
| `guiapp/frontend/src/components/ai/designGate`（新） | 人工确认门组件（复用 plan gate 形态） |
| `guiapp/frontend/src/components/ai/AIAssistantPanel.tsx` | 挂载 designGate + 文档预览 |

**同步（非同步）**：P1 走**同步**自审。P2 再评估异步。

**测试**：

- `guiapp/im_command_doc_test.go`：命令分类（全角斜杠、大小写、中文参数）、动词解析。
- `guiapp/design_continuation_test.go`：状态机全部迁移；重载时瞬态折叠；写闸门（写工具被拒、`design_doc` write 放行）。
- `guiapp/im_tool_design_test.go`：write 必须整份；submit 前必须有草稿；审核未产出判定 ⇒ 不通过。
- `guiapp/coding_workbench_plan_test.go`：本地/远程设计工具集都**不含** `write_file`/`bash`。
- `corelib/agentservice/dynamic_host_design_test.go`：云端工具集同样只读 + `design_doc`。
- 前端：`__tests__/designGate.test.tsx`：三按钮、findings 展示。

**验收（端到端）**：

1. `/doc 实现一个用户登录模块` ⇒ Agent 产出 `design.md`，含三节必需小节。
2. 自审**至少一轮**：审核者产出 `approved=false` + ≥1 条 finding。
3. Agent 按 findings 修改后重新 submit，审核 `approved=true`。
4. UI 出现人工确认门；「采纳」后状态 = `approved`。
5. `/doc export docs/design/login.md` 产出副本，含审核记录小节。
6. 同一模式在**会话 / 编程 agent** 两处均可进入且行为一致；**云端**在 P2-C 完成后同样可进入。

---

### P2 — `/goal` 执行模式升级（三宿主）

**目标**：完成声明必须过审核；计划成为磁盘契约。

| 文件 | 动作 |
|---|---|
| `corelib/goal/types.go` | 新增 `PhaseVerify`、`GoalKind` 类型与 `GoalKindOptions()/GoalKindCanonical()`、审核状态词（唯一词表来源）；`Goal` 新增审核状态字段与 `GoalKind` |
| `corelib/goal/plan.go` | `MissingCriteria` 降级为软信号 |
| `corelib/goal/store_sqlite.go` | 幂等迁移新增 9 列 |
| `corelib/goal/planfile.go`（新） | plan.md 写入/解析/任务勾选写回/基线 diff/验收弱化检测 |
| `corelib/agentruntime/goal_verify.go`（新） | **内核编排**：证据包构建 → 调 `verify.Reviewer` → 法定人数 → 判定 → 回注/暂停决策（宿主无关） |
| `guiapp/goal_continuation.go` | `buildGoalExecutePrompt` 升级模板；接 D1/D2/D3；接审核回注与策略师备注 |
| `guiapp/goal_verify.go`（新） | GUI 侧接线：注入 `verify.Reviewer`（发起方模型）、接内核编排结果到续接引擎 |
| `guiapp/goal_stop_detector.go`（新） | 弃场措辞正则（中文） |
| `guiapp/goal_strategy.go`（新） | 策略师（连续驳回后一次结构性建议） |
| `corelib/agentservice/goal_verify.go`（新） | 云端侧接线：注入服务端模型 Reviewer，接同一个内核编排 |
| **P2-C** `corelib/agentservice/goal_continuation.go`（新） | **云端 goal 续接循环**：云端目前只有 create/get/update，没有 plan/step/complete 与调度。本项补一条内核续接循环（plan→execute→verify），让云端目标真正跑得起来并触发审核 |
| `guiapp/im_tool_goal.go` | `goal(action="verify")`（模型手动请求进入审核；默认路径仍是宿主自动触发） |
| `corelib/agent/tool_register_core.go` | `goal` 工具 action 枚举加 `verify` |
| `guiapp/frontend/src/components/ai/goalQuickBarModel.ts` | 新增 `reviewing` 标签 |
| `guiapp/frontend/src/components/ai/GoalChecklistCard.tsx` | 展示审核轮次与 findings |

**P2-C 的边界**：只补「内核续接循环 + 审核接线」，**不改** `dynamic_host_goal.go` 的窄能力面（模型侧仍只有 create/get/update）；云端的 plan/step/complete 由**宿主循环**驱动，不暴露成模型工具动词。

**兼容性**：旧 goal 行（无 `plan_path`）⇒ 继续用 DB-only 模式；审核阶段可跳过（`plan_path` 为空且无验收标准 ⇒ 只做子串软信号判定，并在 UI 标注「未启用计划契约」）。

**测试**：

- `corelib/goal/planfile_test.go`：plan.md 写入、勾选同步、基线 diff、验收弱化检测（含中文改写）。
- `corelib/agentruntime/goal_verify_test.go`（**内核级，三宿主共用**）：审核不通过 ⇒ findings 回注且 phase 回 execute；blocking=contradiction ⇒ 暂停；连续同指纹 ⇒ 停滞暂停；审核上限 ⇒ 暂停；审核者报错 ⇒ fail-closed。
- `guiapp/goal_verify_test.go`：GUI 接线（注入发起方模型；远端会话的审核者跑在发起方）。
- `guiapp/goal_stop_detector_test.go`：9 类措辞命中/不命中；「还有待办」才触发。
- `guiapp/goal_strategy_test.go`：连续驳回才触发；策略师不得改验收标准；**断言策略师未被授予写工具**。
- `corelib/agentservice/goal_verify_test.go`：云端接线复用同一内核编排。
- 提示消毒回归：`guiapp/goal_continuation_test.go` 增加「模型自产文本无法伪造占位符/闭合标签」用例。

**验收**：

1. `/goal 实现 X` ⇒ 产生 `plan.md`（含 `## Goal kind`、验收标准、验证计划、任务清单）。
2. 执行中 `- [ ]` 逐个勾成 `- [x]`。
3. 模型调 `complete` ⇒ 进入 `verify` 阶段（目标条显示「审核中」），**不立即完成**。
4. 审核驳回 ⇒ findings 出现在下一轮续接提示里；模型按 findings 修完再 complete ⇒ 通过 ⇒ 完成。
5. `blocking=contradiction` ⇒ 暂停待人工，不无限重试。
6. 同一 findings 指纹连续两轮 ⇒ 停滞暂停。
7. 验收标准被削弱（删条目/改宽松）⇒ 审核驳回。
8. 旧 goal 行（无 plan.md）仍能跑完。
9. 压缩一次后，验收标准与下一个任务仍在（从 plan.md 重建）。
10. 目标条新增「审核中」标签且不影响既有标签。
11. **会话 / 编程 agent / 云端 agent 三处的审核行为一致**（同一份 `corelib/agentruntime/goal_verify.go` 决策 + 同一份 `corelib/verify` 契约）。

---

### P3 — 打通与增强

| 项 | 内容 |
|---|---|
| P3-1 | `/goal` 的 plan 阶段直接复用已采纳的 design.md（`plan_source=design_doc`） |
| P3-2 | 审核面板规模可配置 1..3（默认 1） |
| P3-3 | 文档导出的目录选择 UI |
| P3-4 | 审核结论进目标详情面板（对应 grok 的 "Completion review" 区） |
| P3-5 | 复审升级块（距上次审核 ≥8 轮注入加固提示） |
| P3-6 | 遗留 workflow v2 阶段文档与 design.md 的命名互通 |
| P3-7 | 异步自审（审核在后台跑，UI 进度） |
| P3-8 | 云端审批回执的通道协议（人工确认门在云端如何回传） |

---

## 8. 数据模型与迁移

### 8.1 `corelib/goal` 新增列（`goals` 表）

见 §6.4.8。全部 `NOT NULL DEFAULT` 零值，**不需要**回填。

### 8.2 新表 `design_docs`

```sql
CREATE TABLE IF NOT EXISTS design_docs (
    session_key    TEXT PRIMARY KEY,
    design_id      TEXT NOT NULL DEFAULT '',
    state          TEXT NOT NULL DEFAULT '',
    requirement    TEXT NOT NULL DEFAULT '',
    doc_path       TEXT NOT NULL DEFAULT '',
    doc_rev        INTEGER NOT NULL DEFAULT 0,
    review_round   INTEGER NOT NULL DEFAULT 0,
    review_state   TEXT NOT NULL DEFAULT '',
    findings_json  TEXT NOT NULL DEFAULT '[]',
    gap_fingerprint TEXT NOT NULL DEFAULT '',
    last_error     TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL DEFAULT '',
    updated_at     TEXT NOT NULL DEFAULT ''
);
```

### 8.3 文件布局（**发起方**本地）

```text
<dataDir>/sessions/<sessionKeyHash>/
    design.md                 设计文档真相
    design_state.json         设计模式状态快照（DB 为主时可不落）
    goal/
        plan.md               目标计划真相
        plan.baseline.md      不可变基线（防篡改 diff 的基准）
```

远程/云端场景下，该目录在**发起方**；远端 Agent 只拿到内容。

---

## 9. 关键决策与取舍

| # | 决策 | 取舍 | 理由 |
|---|---|---|---|
| K1 | 计划/文档落**磁盘**，DB 存生命周期 | 双写复杂度 vs 可 diff、可挖掘、跨压缩 | grok 的核心结论：文件是「done」唯一真相；DB 适合状态不适合长文本契约 |
| K2 | 设计文档走**专用工具**写 | 牺牲「模型可用任意工具精修文档」的灵活性 | maclaw 写工具路径多且本地/远程/云端不一致；单一写入口消除「改了别处文档没同步」 |
| K3 | 审核面板默认 **N=1** | 审核强度 vs token 成本 | grok 默认 3 是终端 CLI 场景；GUI + 云端都敏感成本，可配置升到 3 |
| K4 | 审核**同步**执行（P1） | UI 阻塞 vs 实现复杂度 | P1 先跑通闭环；P2 再评估后台异步 |
| K5 | `MissingCriteria` 降级为软信号 | 放过「总结没抄标准」 vs 误杀正确工作 | 中文改写后子串匹配必然漏判；硬拒绝比漏判更伤 |
| K6 | 设计模式**不设**自动批准倒计时 | 少一个「自动开始」 | 设计文档的价值就是被人看；coding plan gate 的倒计时保留原样 |
| K7 | 新增独立包而非塞进 `corelib/goal` | 包多 vs 关注点分离 | `corelib/verify` 是跨模式共享内核；`corelib/designdoc` 与 goal 无关 |
| K8 | 保留 `/goal` 现有能力，不做破坏性重构 | 旧目标不迁移 | 老 goal 行没有 plan.md 就走 DB-only 兼容路径 |
| K9 | 审核者**同模型不同角色**（默认） | 一致性 vs 独立性 | grok 也是同模型不同角色；跨模型审核作为配置项留口 |
| K10 | `/doc` 独立命令，`/goal` 通过 `/doc adopt` 交接 | 两个入口 vs 一个 | 用户已确认「文档设计模式」是独立能力；P3 再打通自动复用 |
| K11 | **编排与契约沉到 `corelib/`**，调度与 UI 留宿主 | 内核抽象成本 vs 三宿主一致性 | 用户明确「本地/云端 agent 内核是同一套体系」；沉内核才能一处改三处生效 |
| K12 | **审核是宿主行为，不进模型工具面** | 模型不能主动触发审核 | 保持 `dynamic_host_goal.go` 窄能力面不变；审核由运行时在「声明完成」后自动进入 |
| K13 | 审核者**跑在发起方** | 远端模型自证不算数 | 审核的独立性要求审核者与被审者不同上下文、不同位置 |
| K14 | 计划文件**只存发起方** | 远端无文件 | 唯一真相在唯一位置；压缩/重启/迁移都不丢 |

---

## 10. 风险与回归防护

| # | 风险 | 概率 | 影响 | 防护 |
|---|---|---|---|---|
| R1 | 审核开销拖慢 `/goal` | 高 | 每轮多一次 LLM 调用 | 只在「模型声明完成」时触发；单判定者；配置可关（`goal_verification_enabled`） |
| R2 | 审核永远驳回 ⇒ 目标永不完成 | 中 | 目标卡死 | 反棘轮 + 停滞检测（2 轮同指纹即停）+ 审核上限 + blocking 分类直转人工 |
| R3 | `plan.md` 与 DB 步骤漂移 | 中 | 步骤状态错乱 | `plan_rev` 校验；不一致时以文件为准并同步 DB；漂移作为一条 gap 提示 |
| R4 | 文档写闸门误伤正常操作 | 中 | 用户写不了文件 | 闸门只在设计模式激活期间生效；可随时 `/doc abort` 退出；提示里明确唯一可写路径 |
| R5 | 提示注入经审核 findings 回注 | 低 | 审核被绕过 | D1/D2/D3 消毒 + 长度上限 + 只读工具集 |
| R6 | 远程/云端路径不一致 | 中 | 找不到 plan.md | 计划文件永远落发起方；远端拿内容不建文件；测试覆盖远程与云端路径 |
| R7 | 新列破坏旧 DB | 低 | 老目标读不出来 | 幂等 `ALTER`；全部零值默认；`state_rev/text_rev` 机制不动 |
| R8 | 审核者在 `reviewing` 态崩溃 | 低 | 模式卡住 | 瞬态折叠：重载回 `drafting` 并保留 findings/轮次 |
| R9 | 前端 `GoalBarLabel` 变更影响既有快照 | 低 | 目标条显示异常 | 新增枚举值而非改旧值；未知状态回落 `paused` |
| R10 | `/goal` 行为变更破坏既有用户预期 | 中 | 完成变慢/失败 | 分阶段上线；P2 加配置开关 `goal_verification_enabled`（默认 on，可关回旧行为） |
| R11 | 内核抽象引入跨层依赖 | 中 | 循环依赖 / 难以测试 | `corelib/verify` 与 `corelib/designdoc` **不 import guiapp**；`verify.Reviewer` 用接口注入，测试用假实现 |
| R12 | 三宿主行为漂移 | 中 | 本地严云端松 | 判定逻辑只有一份（`corelib/agentruntime/goal_verify.go`）；契约测试在 `corelib/` 层，三宿主共用 |
| R13 | 云端没有续接循环 ⇒ 审核无触发点 | 高 | 云端 agent 只能创建目标，跑不起来 | P2-C 独立工作项：内核续接循环（`corelib/agentservice/goal_continuation.go`）；未完成前云端明确标注「目标能力受限」，不假装三宿主一致 |

**回归防护**：

- `guiapp` 包测试规模大（~14k 用例），按 AGENTS.md 约定用 `scripts\goheavy.cmd go test -short -timeout 20m ./...`；纯编译检查用 `go vet`。
- 前端 vitest 必须从 `guiapp/frontend/` 目录跑（cwd 依赖）。
- 本仓既有已知不稳定项（`TestKnowledgeSearchToolUsesLocalStore` 时间抖动、Windows 文件锁 TempDir 清理失败等），不作为本次回归判据。

---

## 11. 验收清单

### P0

- [ ] `go test ./corelib/verify/... ./corelib/designdoc/...` 全绿
- [ ] 审核解析 fail-closed：坏 JSON / 缺字段 / 超时 ⇒ `Approved=false`
- [ ] 法定人数：N=1、N=3、判定者 0 通过票不计入多数、空面板 ⇒ 驳回
- [ ] 消毒：模型文本里的 `{next_step}`、`</system-reminder>` 不生效
- [ ] 文档解析：三节必需小节缺失 ⇒ 报错；`- [ ]` 严格；跳过 `## 偏离记录`
- [ ] sessionKey 路径穿越无法逃逸会话目录
- [ ] `corelib/verify` 与 `corelib/designdoc` **不 import guiapp**

### P1

- [ ] `/doc <需求>` 进入设计模式，工具集里**没有** `write_file`/`bash`（本地 / 远程 / 云端三处各验一次）
- [ ] 产出 `design.md`，含 `## 验收标准`/`## 验证计划`/`## 任务清单`
- [ ] **自审至少跑一轮**，且能观察到 `approved=false` + findings
- [ ] Agent 按 findings 修改后自审变为 `approved=true`
- [ ] findings 相同连续两轮 ⇒ 停止自审并交给用户
- [ ] 人工确认门三按钮可用；「采纳」⇒ 状态 `approved`
- [ ] `/doc export` 产出项目副本，含审核记录
- [ ] 压缩/重启后设计状态与文档仍在
- [ ] 会话 / 编程 agent / 云端 agent 三处均可进入 `/doc`，行为一致

### P2

- [ ] `/goal` 产出 `plan.md`（含 `## Goal kind`）
- [ ] 执行中 `- [ ]` 逐个勾成 `- [x]`
- [ ] 模型 `complete` ⇒ 进入 `verify`（目标条显示审核中），**不立即完成**
- [ ] 审核驳回 ⇒ findings 进入下一轮续接提示；修复后再 complete ⇒ 通过 ⇒ 完成
- [ ] `blocking=contradiction` ⇒ 暂停待人工，不无限重试
- [ ] 同一 findings 指纹连续两轮 ⇒ 停滞暂停
- [ ] 验收标准被削弱（删条目/改宽松）⇒ 审核驳回
- [ ] 旧 goal 行（无 plan.md）仍能跑完
- [ ] 压缩一次后，验收标准与下一个任务仍在
- [ ] 目标条新增「审核中」标签且不影响既有标签
- [ ] **会话 / 编程 agent / 云端 agent 三处的审核决策来自同一份 `corelib/agentruntime/goal_verify.go`**
- [ ] 云端 agent 能跑完整目标（plan→execute→verify），不再只有 create/get/update
- [ ] `goal_kind` 有明确生产者（模型参数或宿主回落），不留空（lens 选择依赖它）
- [ ] `dynamic_host_goal.go` 的窄能力面**未被扩展**（模型工具面不新增审核动词）

### P3

- [ ] `/doc adopt` 后 `/goal` 复用 design.md
- [ ] 审核面板规模可配置 1..3
- [ ] 审核结论进目标详情面板
- [ ] 云端审批回执通道协议可用

---

## 附录 A：grok-build 证据索引

| 主题 | 文件:行 |
|---|---|
| plan mode 状态机 | `session/plan_mode.rs:11-25`（枚举）、`:57-66`（快照）、`:84-105`（瞬态折叠）、`:131`（prompt 模式派生） |
| plan mode 迁移 | `plan_mode.rs:158,175,187,211,224,236,261,271` |
| 审批标志 | `plan_mode.rs:38-39`（`awaiting_plan_approval`）、`:142-144`（`should_auto_approve_edit`）、`:331-334`（拒绝文案）、`:342-344`（路径全等） |
| enter/exit 工具 | `tools/.../enter_plan_mode/mod.rs:34,58-70,89-95,178-212`；`exit_plan_mode/mod.rs:36,104-178`；`exit_plan_mode/types.rs:19-25` |
| 编辑闸门 | 上游 `acp_session_impl/tool_calls.rs:178-198`（闸门）、`:1713-1729`（调用点）、`:2075-2077`（批准放行）、`:2054-2074`（要求修改）、`:2033-2052`（放弃）、`:2079-2090`（客户端断开）、`:262-264`（批准后的合成轮） |
| 审批 UI | `pager/src/views/plan_approval_view.rs:13-21,26-32,47,49-53,56-59,68-83,147-186,229-243,266-289` |
| kept plan | `pager/src/app/agent_view/kept_plan.rs:8-12,18-38,53-81` |
| 用户指南 | `pager/docs/user-guide/19-plan-mode.md:11-14,47,53-60,65-95,105-125,131-137` |
| goal 角色 | `goal_planner.rs:133,140,148,200,357`；`goal_evaluator.rs:7,21,29,87,115,159`；`goal_classifier.rs:73,123,633,673,697,718,779,827,1069,1582`；`goal_strategist.rs:36,52,82,214,259`；`goal_summarizer.rs:33,48,214,215` |
| 续接流程 | `acp_session_impl/goal.rs:73,88-94,164,787,1064,1079,1108,1153,1164,1185,1209,1234-1240,1400,1498` |
| 法定人数/阻塞 | `goal_classifier.rs:777,821-827,1273,1582,1745-1752,1788-1790,1817-1823` |
| 预算/停滞 | `goal_tracker.rs:13,16,20-21,25,34,73-87,144-153,358,377-386,419,423,428-432,486,708-722,1049` |
| 停止检测 | `goal_stop_detector.rs:12-15,20-23,25-41,53,71-72,78,118,155,190,238,343,406,547` |
| 下一步挖掘 | `goal_next_step.rs:10,33,78,113` |
| 提示模板 | `templates/goal_plan_block.md`、`goal_rules.md`、`goal_continuation_directive.md`、`goal_task_discipline.md`、`goal_planner_prompt.md`、`goal_strategist_prompt.md`、`goal_summarizer_prompt.md`、`goal_verifier_prompt.md`、`goal_verifier_resume_prompt.md`、`goal_verifier_kind_lens_{analysis,code_change,research}.md` |
| 消毒 | `acp_session_impl/goal_support.rs:184,191,207,229,250,262-274,343-374,377-424,396-399,421-422,524-560` |
| 证据包 | `goal_classifier/evidence.rs:23,67-76,115,134,210,259,328,362,451-631,632-848,895,907,946,959` |
| 工具契约 | `tools/.../update_goal/mod.rs:3-5,18,47,86-88,99,132-158,178,199,258-290,331,359` |
| 目标详情 UI | `pager/src/views/goal_detail.rs:23,26,39,65,209-235,373-390,405,445-495,640-710,827` |
| 「review.rs 实为云端落库」 | `shell/src/extensions/review.rs:1,16-20,26-32,33-42,52-58,62-66,78-81,87,98-105,135-138,148` |
| 「doc.rs 实为会话全文索引」 | `session-search/src/doc.rs:1,3-6,8-13,15-24,26-40,42-60` |

## 附录 B：术语

| 术语 | 含义 |
|---|---|
| 文档制品 | 落盘的设计文档 / 计划文件，内容契约的唯一真相 |
| 生命周期真相 | DB 行的状态、预算、尝试次数、审核轮次等运行时真相 |
| 怀疑者面板 | N 个独立审核角色并行判定，输出结构化 verdict |
| 反棘轮 | 第 2 轮起只复核上轮 findings，禁止用新偏好意见驳回 |
| 停滞 | 连续两轮 findings 指纹相同，判定无法收敛 |
| blocking | `none`（模型可修）/ `contradiction`（自相矛盾）/ `unverifiable`（无法取证）；后两者转人工 |
| bail 前奏 | 命中弃场措辞时替换续接提示开头的一句话，不终止循环 |
| 计划基线 diff | 当前计划 vs 不可变基线的差异，用于检测验收标准被削弱 |
| 发起方 | 发起该会话/agent 运行的宿主（本地 GUI / 服务端），计划文件与审核者都在这一侧 |
---

## 12. 实施状态（2026-12-05）：`/goal` 核验阶段（verifying）已落地

### 12.1 核实结论：此前**没有**核验阶段

用户记忆里的「执行完成后还有 verifying 过程」在本仓库**没有对应实现**。核实证据：

| 核实项 | 结果 |
|---|---|
| `corelib/goal` 引用 `commitment` | 0 处 |
| `PhaseVerify` / `goalVerify` / `verify_state` 在生产代码 | 0 命中（此前 `Phase` 只有 `plan` / `execute`） |
| 前端 `goalQuickBarModel.ts` 的标签 | 无 `reviewing` / `verifying` |
| `/goal` 原有完成判定 | `guiapp/im_tool_goal.go` → `goal.CompletionRefusal`：全部 step=done **且** summary 子串包含每条验收标准（`corelib/goal/plan.go` `MissingCriteria` 用 `strings.Contains` + 转小写）→ 直接 `StatusComplete` |

也就是说：**模型自述就是验收证据**——这正是 `corelib/agentservice/commitment_verification.go` 明令禁止的（原文：「completion claim has no host verification facts; model or executor narrative is not acceptance evidence」）。

用户记忆里的 `verifying` 属于**桌面 bot 的 commitment 生命周期**（`corelib/agentservice/commitment_store.go:18` `CommitmentStatusVerifying = "verifying"`），与 `/goal` 是两套系统；而且那个状态**从未被写入过**（全仓只有 3 处引用，全是读侧 `IN (...)` 列表与一个恒为 0 的计数）。

### 12.2 已实现（宿主实测层）

| 文件 | 内容 |
|---|---|
| `corelib/verify/verify.go`（新） | 宿主无关的判定内核：`Fact` / `Criterion` / `Coverage`；`Assess` 逐条判 `direct` / `inferred` / `none` / `contradicted`；`Scope` / `Gaps` / `Unverified`；负事实（`*_failed`）判定为反证；事实按 criterion 名称归属，负事实必须点名才生效 |
| `corelib/goal/verify.go`（新） | 目标侧契约：`PhaseVerify`、`VerificationCheck`、`Verification` 记录、`CommandRunner` 接口、`CommandFact`（通过 / 失败 / 未测三分）、`DeliveryFacts`、`ParseVerificationPlan`（超过上限或同一条验收标准写两条命令都直接报错——被悄悄丢掉的检查等于模型以为存在、宿主从不执行的检查）、`AssessVerification`、`CommandPolicy` + `ValidateVerificationPlan`（宿主命令策略：plan 阶段就拒绝宿主不会执行的命令——被悄悄丢掉的检查等于模型以为存在、宿主从不执行的检查）、`FormatVerificationReport`（状态读数里的核验区块：哪些没通过、哪些没实测、宿主跑的是哪条命令）、`FormatVerificationSummary`（收工那一行，两个宿主共用） |
| `corelib/goal/verify_host.go`（新） | 宿主共享层：`VerifyWithRunner`（跑验证计划 + 判定）、`EnterVerifyPhase`（记录缺口 + 回核验阶段 + 轮次上限 3；记录写不进去时如实报「目标已变更或结束」，不把目标消失说成验收不通过）、`RecordVerificationPassed` |
| `corelib/goal/verify_budget.go`（新） | 核验**时间预算**下沉到共享内核：`VerificationCommandTimeout`（单条命令 120s）、`VerificationBudgetSlack`（60s）、`VerificationMaxTotalTimeout`（封顶 15min）、`VerificationTotalTimeout(plan)`（预算随计划条数伸缩）。两个宿主跑同一份计划、同一套规则，就必须拿到同一段时间：预算不同会让同一份工作在一边算「已核验」、在另一边算「未实测」，而这个差别看起来像工作本身的差别 |
| `corelib/goal/types.go` | 新增 `PhaseVerify`；`Goal` 新增 `Verification *Verification` |
| `corelib/goal/plan.go` | `FormatCompletionReport` 带上宿主的核验结论：两端收工时都会写明「宿主核验：通过 / 未通过（…）」，不会只靠交付物收尾却什么都不说；另有两句共享的拒绝话术：`VerifyPhaseStepRefusal`（核验阶段不许再报步骤）、`GoalReplacedMessage`（store 拒绝了状态更新时怎么说） |
| `corelib/tool/shell_host_capability_guard.go`（新） | 5 条硬守卫收成一份共享清单（`HostShellCapabilityGuards` / `RejectShellCommandOutsideHostCapability`）：桌面、云端、受信 shell 入口用的是同一份，一条路径还留着的权限就是计划从未授予的权限 |
| `corelib/goal/store.go` | `SavePlanWithVerification`（验证计划与 plan 同事务落盘；新计划会丢掉上一份核验事实与缺口，只保留核验轮次计数——重规划不能凭空多要几轮）、`SaveVerification`、`SetPhase` |
| `corelib/goal/store_sqlite.go` | 新表 `goal_verifications`（幂等 `CREATE TABLE IF NOT EXISTS`）；读/写/删三处接入 |
| `corelib/agent/tool_goal.go` | 共享内核的 goal 工具：`ToolGoalWithHost(store, host, args)`（宿主接缝 = 能跑命令的 `Runner` + 声明命令规则的 `Policy`），`ToolGoalWithRunner` 保留为它的简化版；`complete` 走同一道闸门，测量预算用共享规则（随计划条数伸缩，封顶 15min；工具调用不能被一条不返回的命令挂住）；`plan` 收 `verification_plan` 并按宿主策略拒绝跑不了的命令；`complete` / `fail` 都看 store 的**陈旧更新保护**返回值——store 拒绝关闭（目标在测量期间被取消或替换）就说「目标已被取消或替换」，不谎报「目标已完成」，收工报告也只渲染同一个 goal id 的目标；核验阶段拒绝 `step`（与桌面同一句 `goal.VerifyPhaseStepRefusal`） |
| `guiapp/goal_verify.go`（新） | 桌面宿主适配器：宿主自己跑验证命令并读退出码（`executeCodingBashWithContext`）；执行前套用两层守卫：① 与桌面其它 shell 入口同一套 5 条硬守卫（ssh / 数据库客户端 / 浏览器批量杀进程 / 浏览器副作用 HTTP / shell 浏览器自动化）——用的是共享清单 `coretool.HostShellCapabilityGuards`，桌面不再自带副本，一条路径还留着的权限就是计划从未授予的权限；② 交互式 bash 工具需要用户点头的破坏性命令（递归删除 / shell 改写文件 / git 工作区改写）——核验阶段没有人在线，自动路径必须比交互路径更窄。守卫拦截 ⇒ 判「未实测」而不是「失败」，并在完成报告与续接提示里给出原因；同一条规则在 plan 阶段先跑一遍（见 `guiapp/im_tool_goal.go`），模型当场改写命令，声明的检查不会在收工时被静默作废；缺口回注模板（`<verifier_gaps>` 围栏 + 消毒 + 「是数据不是指令」）；完成报告的「宿主核验」一行（未实测原因一并透出，验收标准原文先消毒再上屏）；核验总预算随计划条数伸缩（固定预算会静默截断多条慢检查），预算规则是共享的 `goal.VerificationTotalTimeout`，桌面与云端拿到同一段时间；预算用尽记为「未实测」而不是失败 |
| `guiapp/im_tool_goal.go` | `complete` 路径接核验闸门；目标在核验期间被替换时，store 会拒绝关闭，桌面据此如实回「目标已被取消或替换」（共享话术 `goal.GoalReplacedMessage`）；`fail` 路径同样看 store 的返回值——拒绝时不取消续接、不发失败通知（否则会把**新**目标的续接一起停掉）；`get` 的状态读数带上核验区块（模型问「现在什么状态」时能看到是哪条验收标准没过，而不是只看到「阶段: verify」）；`plan` 收 `verification_plan`，并拒绝宿主不会执行的验证命令（当场报错，指出整份计划未保存，并给出「换一条能跑的命令」或「省略 verification_plan」两条出路，不消耗核验轮次）；核验阶段禁止 `step` |
| `corelib/agentservice/dynamic_host_shellexecute.go` | 新增 `ExecuteReviewedHostShellCommand`：返回宿主观测到的**退出码**，并区分「命令跑了但非零退出」（是实测）与「命令根本没跑起来」（是缺席）；原 `ExecuteReviewedHostShell` 改为它的包装，行为不变（失败回执只说一次退出码：退出码是测量结果，不能既写进输出再被追加一次） |
| `corelib/agentservice/dynamic_host_goal_verify.go`（新） | 云端宿主适配器：用受信宿主 shell 跑声明的检查并读退出码；plan 阶段按同一套 5 条硬守卫拒绝跑不了的命令；单条命令预算用共享的 `goal.VerificationCommandTimeout`，宿主预算用尽时与桌面同一句措辞（「宿主核验时间预算用尽，本条未实测」，不是「超时」也不是「工作失败」）；宿主能力不可用时整条接缝缺席，目标退回按交付物判定 |
| `corelib/agentservice/shared_tool_surface.go` | 云端 goal 工具接入宿主接缝（`agent.ToolGoalWithHost`）：云端现在与桌面走同一道完成闸门、同一套措辞、同一份收工核验行 |
| `guiapp/goal_continuation.go` | 核验阶段续接提示；`goalContinuationPhase` 认 `[系统续接][verify]`；阶段合同补 verify 分支；核验阶段清单显示「正在核验验收标准」；计划被拒后的补交提示说明可以只交 steps 与 acceptance_criteria |
| `corelib/agent/tool_register_core.go`、`guiapp/coding_subagent.go` | `goal` 工具 schema 增加 `verification_plan`，并写明宿主命令的硬约束（非破坏性、可直接执行、不许 ssh / 数据库客户端 / 浏览器自动化 / 递归删除 / shell 改写文件），模型不必先写错再被拒 |
| `guiapp/frontend/src/components/ai/goalQuickBarModel.ts`、`GoalQuickBar.tsx` | 目标条新增 `verifying` 标签（「核验中」） |

**测试**：`corelib/verify/verify_test.go`（7 例）、`corelib/goal/verify_test.go`（19 例）、`corelib/agent/tool_goal_test.go`（6 例）、`corelib/agentruntime/goal_tool_outcome_test.go`（+1 例：共享的拒绝话术必须读作失败）、`corelib/agentservice/dynamic_host_goal_verify_test.go`（4 例）、`corelib/agentservice/dynamic_host_shellexecute_test.go`（+1 例：失败回执只说一次退出码）、`guiapp/goal_verify_test.go`（19 例）、`guiapp/frontend/.../goalQuickBarModel.test.ts`（+1 例）。

### 12.3 三宿主覆盖情况（诚实说明）

| 宿主 | 核验内核 | 宿主实测（跑命令） | plan 期命令策略 | 时间预算 | 续接循环 |
|---|---|---|---|---|---|
| 桌面会话（`guiapp/im_tool_goal.go`） | ✅ 共享 | ✅ 已接 | ✅ 5 条硬守卫 + 需用户点头的破坏性命令 | ✅ 共享 | ✅ 既有 |
| 编程 agent（`guiapp/coding_subagent.go` 的 goal 工具） | ✅ 共享 | ✅ 同一宿主适配器 | ✅ 同上 | ✅ 共享 | ✅ 既有 |
| 云端 agent（`corelib/agentservice` 的 goal 工具） | ✅ 共享（`agent.ToolGoalWithHost` 走同一闸门） | ✅ 已接（`ExecuteReviewedHostShellCommand` 读退出码） | ✅ 同一套 5 条硬守卫 | ✅ 共享 | ❌ 没有自动调度 |

云端现在与桌面走**同一套判定与措辞**：完成闸门、核验阶段、收工的「宿主核验」一行、状态读数里的核验区块，都来自 `corelib/goal` 与 `corelib/agent`；云端只负责宿主该做的两件事——**跑命令**（用受信宿主 shell 读宿主观测到的退出码）与**声明命令策略**（plan 阶段就拒绝宿主不会执行的命令）。宿主能力不可用时（没有受信工作区、没有本地 bash 授权），整条接缝缺席，目标退回按交付物判定，行为与引入核验阶段之前完全一致。

时间预算也是共享的（`corelib/goal/verify_budget.go`）：单条命令 120s，整轮随计划条数伸缩（60s + 条数×120s，封顶 15min）。预算曾经是桌面私有的、而云端工具层写死 5 分钟——同一份计划在桌面能跑完、在云端会被截断成「未实测」，而两边的措辞还差着一句（「超时」vs「宿主核验时间预算用尽」）。现在两个宿主拿到同一段时间、同一句说法。

拒绝话术也是共享的：`goal.GoalReplacedMessage`（store 拒绝了状态更新——目标在核验期间被取消或替换）和 `goal.VerifyPhaseStepRefusal`（核验阶段不许再报步骤）。两处都是「宿主实测型」核验带来的新岔路：核验要在工具调用里跑命令，跑命令的这段时间里目标完全可能被用户取消或替换；这时必须说「目标已被取消或替换」，而不是谎报「目标已完成」——云端尤其危险，因为它的测量窗口最长（共享预算封顶 15min），窗口内目标被换掉是常事。

范围说明：云端还有**另一个**目标面——`corelib/agentservice/dynamic_host_goal.go` 的动态宿主 provider（`host_goal_manage_longrunning`）。它的 schema 只允许 objective/status/note，没有验收标准、没有步骤，因此**没有**核验阶段可言；它是「宿主记录一个长期目标」的窄能力面，不是 `/goal` 生命周期，按设计不扩（见 §7 的 P2-C 边界）。本节的「一致」指的是 `goal` 工具这一条链路。

覆盖说明：陈旧更新保护的**行为**由共享工具层的用例钉住（测量期间把目标换掉 ⇒ 工具必须说「目标已被取消或替换」，且换后的目标仍是 active）；桌面 `im_tool_goal.go` 的同一道守卫是**防御性**的——它的读与写紧挨着，测试无法把窗口撑开，因此桌面侧只有话术一致性（`goal.GoalReplacedMessage`）被钉住。

云端与桌面剩下的差别是**调度**，不是核验：桌面会自动推下一轮，云端没有 `goal.continuation` 那样的调度器——被驳回的目标要等用户的下一条消息、agent 再次调用 goal 工具才会继续（工具结果在同一轮内就回到模型，所以模型可以在同一轮里改完再提交）。因此云端的核验闸门不会把目标卡死，但也不会自动推进。

### 12.4 剩余项（按优先级）

1. **云端自动续接循环**（`corelib/agentservice/goal_continuation.go`）：核验链路本身云端已经一致（内核、闸门、措辞、收工行、plan 期命令策略、时间预算全部共享）；剩下的是调度——桌面会自动推下一轮，云端要等用户的下一条消息。补上之后两端连节奏也一致。
2. **怀疑者面板**（§6.2）：处理写不出验证命令的验收点；内核契约已就位（`corelib/verify`），缺的是 reviewer 注入与法定人数。
3. **`MissingCriteria` 降级为软信号**（§6.4.3）：等核验链路稳定后再动，避免同时改两道闸门。
4. **`plan.md` 磁盘契约**（§6.4.1）：计划基线、防篡改、验收弱化检测。
5. **提前收工检测 / 策略师 / 下一步挖掘**（§6.4.4–6.4.6）。
6. `goal(action="verify")` 手动入口、目标详情面板的审核结论区（P3）。
