# MBot 机制级改进计划（2026-12-31）

> **来源**：基于 2026-12-31 对 `hub1`（`hub.mypapers.top`）、`hub3`（`hub3.maclaw.top`）及 Windows 宿主机桌面环境节点（`192.168.1.177`）的连续线上巡检、日志分析与 `service.db` 状态审计整理。  
> **核心原则**：所有改进必须从**状态机、协议契约、能力声明、结构化信号**层面根治，严禁使用自然语言关键字/正则补丁、临时特判或 workaround；严禁新增 JSON 文件持久化或在 SQLite 中做 JSON Blob 检索；跨 Hub 控制面严格走 HubBus。

---

## 一、线上实测问题清单与根因分析

### 1. 宿主硬拼 `做成了。` 前缀 + `supplement` 追问后允许“假完成”（P0-1）

- **线上实锤**（`hub1` `2026-12-31 13:07:53`，`Bot 2` / `sess_747202c9` / `run_971164ba`）：
  - 用户在 `13:05` 发「打开记事本」，`13:07:44` 追加指令「在记事本中输入 码卡龙简历」（日志出现 `stage=srv.supplement_applied iteration=12`）。
  - 模型在 `supplement` 注入后**未执行任何新的桌面操作工具**，直接调用 `desktop(action=finish, outcome=done)`。
  - `watchdog` 记录 `reconcile outcome="done"->"done" why="text answer"`，`notification_outbox` 向用户发出自相矛盾的正文：
    > `做成了。`  
    > `记事本已经打开了（窗口标题「无标题 - 记事本」），但桌面的输入通道被另一个会话占着，暂时没法把它切到前台、也没法往里打字。等那边松开我就接着做，把「码卡龙简历」输进去并让窗口留在最前面。`
- **机制根因**：
  1. 定时任务路径已移除宿主外壳，但**普通对话/一次性 commitment 完成投递路径**仍在 `outcome=done` 时往聊天正文前机械拼接 `"做成了。\n"`。宿主拼接的固定前缀永远可能与模型正文语义矛盾，且无法跨语言自洽。
  2. `ReviewDesktopOutcome` 与 `watchdog` 未记录 `supplement_applied` 后的工具执行水位线：只要本轮早期有过一次成功步骤（如 `app_open`）且最后调用了 `finish(outcome=done)`，就会把 `desktop_steps_succeeded` 当成整轮完成证据，忽略了追加指令根本未执行。

### 2. 宿主机桌面（`desktop_type="host"`）缺少能力契约，导致 404 风暴、90s 截图卡死与占锁缺陷（P0-2）

- **线上实锤**（`hub1` `2026-12-31 13:05–13:07`，`Bot 2` 操作 `192.168.1.177`）：
  1. **`screenshot` 90s 硬超时 + `screen-scan` 反复 15s 超时**：
     - `[desktop-step] action=screenshot timed out after 1m30s (hard step timeout)`
     - `[screen-scan] shot failed ... display=:gui err=desktop service returned invalid status`（反复超时并退避 1 分钟）
  2. **容器专属路由向宿主机盲发导致全链路 404**：
     - `action=bash` 返回 `HTTP 404 page not found`（浪费模型轮次）。
     - `desktop-trajectory`（第 1–11 步全部 404）与 `desktop-tidy`（全部 404），每轮产生十余次无效 HTTP 往返与错误日志。
  3. **宿主机桌面端 `scopedBotID` 占锁与接管缺陷**（**已在本地 `guiapp` 完成修复并补齐 `[desktop-env]` 诊断日志，待部署到 `192.168.1.177`**）：
     - `desktopEnvInputOccupantBlocksBot` 漏用 `scopedBotID`，导致已注册节点上的 Bot 被自己占锁拦死（`the screen is in use by bot hub:...::bot_b49b1d710e01cba2`）。
     - `handleStop` 未按 `scopedBotID` 释放，`handleBotPrune` 未做 `holdBelongsToDevice` 跨 Hub 隔离且误删 scoped 活跃 bot。
     - `takeover_begin` 未立即清掉 10 秒 `botActivelyDriving` 保护窗，导致人类点击「人类接管」后短时间内输入被 `bot_active` 拦截。
- **机制根因**：服务端默认按「Linux 容器桌面」假设驱动所有桌面类型，未基于 `desktop_type` / 结构化能力位（Capabilities）裁剪工具与后台副作用；且 `hub` 隧道代理 `/v1/desktops/screenshot` 到 `guiapp` 宿主机 `handleScreenshot` 的响应状态码/超时链路存在异常。

### 3. 定时任务（`commitment_schedule_*`）卡在 `waiting/user_input` 并反复发无意义追问（P1-1）

- **线上实锤**（`hub1` `service.db` `commitments` 表）：
  - `daily-paper-publish`（49.9h）、`diamond-dream-v1.0.1-release`（31.7h）、`发布 angrybird v1.0.4 Release`（25.8h）三条定时任务长期处于 `status='waiting', wait_reason='user_input'`，存储的 `open_question` 为泛化句「这项任务的结果还没完全核实，需要我再检查一遍，还是这样就可以了？」。
  - 虽然近期补丁已将提醒文本补上任务名，但本质上定时任务下一次周期触发本身就会重新执行，不应因为单轮结果 `partial` / `unverified` 就把定时任务锁进 `user_input` 反复打扰用户。
- **机制根因**：定时任务 commitment 与一次性任务 commitment 共用同一套「未核实 → 进入 `waiting/user_input` 追问用户」状态转移，未按 `commitment` 类型（`schedule` vs `once`）区分状态机策略。

### 4. 控制指令字面量污染 Commitment 标题（P1-2）

- **线上实锤**（`hub1` `service.db` `commitments` 表）：
  - `commitment_6f1ced65-0493-4b7c-b771-d0343bc04dbc`（存活 71.2h）与 `commitment_69ed86ad-7067-41c5-822b-0c263918c7ff`（存活 55.4h）的 `title` 直接是 **`自动继续上一步`**。
- **机制根因**：`MaClawSrv/desktop_longjob_outcome.go` 中 `desktopControlTaskLabel("continue", reference)` 读取了原业务任务文本 `reference` 却只用来判断语言，随后丢弃 `reference` 直接返回 `"自动继续上一步"` 写入 `bot_task`，`service_commitments.go` 又直接将 `bot_task` 存成了 commitment 的业务 `title`。

### 5. `app_run` 控件参数契约不清晰导致无效轮次（P2-1）

- **线上实锤**（`hub1` `13:07:27` `Bot 2`）：
  - 模型未先 `app_probe` 就把字符串当 `id` 传给 `desktop(action=app_run)`，报错 `step 1: id must be an element number from app_probe`，白耗一整轮 LLM 调用。

---

## 二、分阶段机制改造方案

### P0-1：彻底移除宿主 `做成了。` 外壳（含正则补丁）+ `supplement` 纳入语义核验目标

- **目标模块**：`MaClawSrv/desktop_run_finish.go`、`corelib/agentservice/run_supplement_hook.go`、`corelib/agentservice/desktop_deliverables.go`、`corelib/agentservice/desktop_outcome.go`
- **代码审计发现（Review 修正）**：
  - `MaClawSrv/desktop_run_finish.go:857-873` 中 `desktopRunFinishSentence` 原本通过自然语言正则 `desktopOutcomeSaysNotDone` 试图在「正文说没做成」时去掉 `"做成了。\n"`——这不仅违反全局规范（禁止自然语言正则做语义判断），且在 `Bot 2` 的真实回复（「但桌面的输入通道被另一个会话占着，暂时没法把它切到前台、也没法往里打字」）上立即失效。
  - `corelib/agentservice/desktop_deliverables.go:100`（`desktopOutcomeAsk`）只读取原始 `userText`，未合并 `supplementHook` 已消费的 `h.merged`，导致 `JudgeDesktopOutcomeWithChecklist` 验收时完全看不到用户追加的新要求。
- **改造内容**：
  1. **移除宿主完成前缀拼接与自然语言正则**：
     - 在 `desktopRunFinishSentence` 中，当 `f.Status == "success"` 且 `len(f.Results) > 0` 时，直接返回 `strings.Join(f.Results, "\n")`（仅支付成功特殊结构化结果保留明确业务表述），不再机械拼接 `"做成了。\n"`，同时移除 `desktopOutcomeSaysNotDone` 自然语言正则兜底；当 `len(f.Results) == 0` 时也不再输出孤立的裸 `"做成了。"` 气泡（仅输出 `f.Next` 说明或交由模型原文兜底）。
     - 同步更新强绑定旧外壳的单测（`desktop_run_finish_test.go`、`desktop_human_style_fix_test.go`、`desktop_d95_test.go`）。
  2. **将已注入的 `supplement` 纳入结果核验器目标（语义级防“假完成”，避免误拦口头豁免类追问）**：
     - **对抗 Review 修正**：若仅凭布尔位 `pendingSupplementWork` 强制要求「`supplement` 后必须再调一次工具」，当用户追问属于口头豁免或总结类（例如「不用写了，就这样吧」）时会被误判强行续跑。
     - 实查 `corelib/agentservice/desktop_deliverables.go:100`（`desktopOutcomeAsk`）发现，真正的根因是 `desktopOutcomeAsk` 只读取原始 `userText`，**完全没有把 `supplementHook` 已消费的 `h.merged` 合并进核验目标**——导致 `JudgeDesktopOutcomeWithChecklist` 根本看不到用户追加的「在记事本中输入 码卡龙简历」，只验收了最初的「打开记事本」就放行了 `done`。
     - **机制修复**：将 `supplementHook` 已注入的 `appliedSupplements` 暴露给 `coreAgentCallbacks`，在 `desktopOutcomeAsk(c, userText)` 中将最新追加要求一并拼入核验目标（同时在 `supplement` 注入后若已有交付物清单则标记待重评）。由此：
       - 追加新操作（如「输入 码卡龙简历」）且未执行 → 大模型核验器直接识破缺口并触发 `Continue: true` 或降级；
       - 口头豁免/澄清（如「不用输了，就这样」）→ 大模型核验器跨语言语义理解并直接放行，零误拦、零关键字。
- **单测与验收**：
  - 新增/更新单测覆盖：① `desktopRunFinishSentence` 有正文时不拼 `"做成了。\n"`、空结果不发孤立 `"做成了。"`、零自然语言正则；② `desktopOutcomeAsk` 正确拼入已注入的 `appliedSupplements`，使核验器既能拦截未执行的追加操作，也能放行口头豁免类追问。

---

### P0-2：宿主机桌面能力位（Capabilities）单一真相源 + 截屏 90s 超时根因修复 + 节点更新

- **目标模块**：`guiapp/desktop_env_*.go`、`hub/internal/desktoppool/`、`corelib/desktop/`、`MaClawSrv/desktop_tidy.go`、`MaClawSrv/desktop_trajectory.go`、`MaClawSrv/desktop_screen_scan.go`、`MaClawSrv/desktop_computer.go`
- **代码审计发现（Review 修正）**：
  - `guiapp/desktop_env_runtime.go:759` 已在 `/v1/desktops/session` 返回 `"desktop_type": "host"` 与 `"display": ":gui"`；`MaClawSrv/desktop_tidy.go` 与 `desktop_trajectory.go` 之所以全量 404，是因为它们直接调 `desktopContainerBash` / `desktopContainerFile`，从未检查当前桌面类型是否具备容器能力。
- **改造内容**：
  1. **统一会话能力位单一真相源（`desktop.SessionCapabilities`，向后兼容旧节点）**：
     - 在 `corelib/desktop/` 新增 `SessionCapabilities`（避开已有宿主机硬件快照结构 `desktop.Capabilities`），包含 `SupportsBash`、`SupportsContainerFile`、`SupportsTrajectory`、`SupportsTidy`，按 `desktop_type` 提供默认映射（`linux` 全开，`host` / `android_*` 关闭容器专属能力），并支持 `/v1/desktops/session` 返回显式 `session_capabilities` 覆盖；**旧版 `guiapp`/`desktopd` 未返回 `session_capabilities` 时自动按 `desktop_type` 推导，保证 100% 向后兼容**。
     - `MaClawSrv` 在会话绑定时缓存能力位，并在 `desktop_tidy.go`、`desktop_trajectory.go` 及 `desktop(action=bash)` 入口统一按能力位门控，彻底消除 `host` 与 Android 桌面的无效 404 请求。
  2. **根治宿主机截屏 `invalid status` 与 90s 挂死（含前后台截屏并发隔离）**：
     - 实查 `MaClawSrv/desktop_remote.go:473,748`（`postDirect` / `desktopInvalidBodyError`），`desktop service returned invalid status` 在 HTTP 2xx 且响应体非预期 JSON 时触发（如宿主机 `handleScreenshot` 直接返回原始 PNG/JPEG 字节或隧道代理异常体）。需核对 `screenshotWith` → `hub` 代理 → `guiapp` `handleScreenshot` 的编解码与超时链路，并在错误中保留真实 HTTP 状态码与 `Content-Type`；
     - 为宿主机 `desktopEnvCaptureShot` 增加显式短超时与快速降级，防止截屏挂死到 90s 硬超时；
     - 对同一宿主机桌面增加前后台截屏互斥/避让：`screen-scan` 后台巡检不得与前台 `action=screenshot` 争抢同一隧道连接，避免后台超时拖垮前台工具调用。
  3. **部署本地已完成的 `guiapp` 修复到 `192.168.1.177`**：
     - 包含 `scopedBotID` 自锁修复、`handleStop` 占锁释放、`handleBotPrune` 跨 Hub 隔离与保留、`takeover_begin` 清除 `bot_active` 窗口，以及全链路 `[desktop-env]` 脱敏诊断日志。
     - 现场复测 Bot 2 操作记事本 + 人类接管点击/输入；若 Windows 层仍有注入失败，直接从 `[desktop-env]` 日志提取精确 OS 错误（如 `ErrElevatedTarget` UIPI / `ErrInputDenied`）并针对性解决。
- **单测与验收**：
  - 新增能力位门控单测：`desktop_type="host"` 整轮执行期间 `trajectory`/`tidy`/`bash` 零 404 请求。
  - 线上验证：`Bot 2` 操作 `192.168.1.177` 截屏耗时 < 2s、零 `404 page not found`、记事本聚焦与打字成功、人类接管立即可用。

---

### P1-1：定时任务（`commitment_schedule_*`）与一次性任务状态机解耦

- **目标模块**：`corelib/agentservice/commitment_store.go:843`、`corelib/agentservice/service_commitments.go:318-340`
- **代码审计发现（Review 修正）**：
  - 实查 `corelib/agentservice/service_commitments.go:318-340` 与 `commitment_store.go:843` 发现，执行顺序为 `FinishExecutionLeaseWithVerificationInput` → `syncCommitmentOpenQuestion` → `ReopenScheduleCommitmentAfterRun`；其中 `ReopenScheduleCommitmentAfterRun` 仅处理 `done → waiting/timer`，而 `FinishExecutionLeaseWithVerificationInput` 会把定时任务的 `partial`/`unverified` 直接写入 `waiting/user_input`，随后 `syncCommitmentOpenQuestion`（`L1137`）写入泛化追问。
- **改造内容**：
  1. 直接在 `FinishExecutionLeaseWithVerificationInput`（`commitment_store.go:843`）的状态转移源头识别定时任务（`ScheduleTaskIDFromCommitmentID(commitmentID) != ""`）：
     - **无显式提问/授权信号**（非 `TaskOutcomeAwaitingUser`、无 `ask_user` / `connectorAsk` / 危险操作确认）时，单轮结果为 `partial` / `unverified` / 瞬时 `blocked` 直接落入 `wait_reason='timer'` 等待下次周期触发，从源头避免写入 `waiting/user_input` 与泛化核实追问。
     - **仅当存在显式结构化信号**（`ask_user`、`connectorAsk`、危险操作审批、或连续多次同类硬阻断需人工介入）时，才转入 `waiting/user_input` 并携带明确选项。
  2. 存量自愈（发布即生效，无需等 24h，严格走结构化判定）：在 `syncDesktopScheduleCommitments` 巡检/启动对账时，仅依据**结构化信号**（无待回答的 `ask_user_options` / 无 `approval` 待审批项，且 `open_question` 为空或精确等于宿主常量句）将历史卡在 `waiting/user_input` 的定时任务自动归位回 `waiting/timer` 并清空泛化 `open_question`，绝不使用自然语言关键字或正则匹配。
- **单测与验收**：
  - 新增单测：定时任务返回 `partial` / `unverified` 且无 `ask_user` 时，保持 `timer` 等待下次调度，不生成「需要我再检查一遍，还是这样就可以了？」提醒。

---

### P1-2：分离 `control_label` 与 `commitment_title`（杜绝 `自动继续上一步` 污染任务标题）

- **目标模块**：`MaClawSrv/desktop_longjob_outcome.go`、`corelib/agentservice/service_commitments.go`
- **代码审计发现（Review 修正）**：
  - 实查 `MaClawSrv/desktop_longjob_outcome.go:33-57` 发现，`"自动继续上一步"` 并非用户手打，而是 `desktopControlTaskLabel("continue", reference)` 主动生成的控制标签——它读取了原任务文本 `reference` 却只用来判断中英文，随后丢弃 `reference` 直接返回 `"自动继续上一步"` 写入 `bot_task`，导致 `service_commitments.go` 把控制标签存成了 commitment 的业务 `title`。
- **改造内容**：
  1. 保留 `desktopControlTaskLabel` 作为机器续接回合的 UI 徽章/控制标签（不破坏现有 `desktop_longjob_outcome_test.go` 契约），同时在注入续接回合时将真实业务标题写入独立结构化字段 `commitment_title`（来自 `desktopControlSourceTask` 或父 commitment 的 `Title`）。
  2. `corelib/agentservice/service_commitments.go` 创建或更新 commitment 时，标题优先级为：`metadata["commitment_title"]` > 关联父 commitment `Title` > 会话最近一条非控制 commitment `Title` > 非控制回合 `bot_task`，仅当会话全无历史业务任务时才退回控制标签，彻底禁止覆盖真实 `commitment.Title`。
- **单测与验收**：
  - 新增单测：机器续接回合（`control_input=1`、`bot_task="自动继续上一步"`、`commitment_title="真实业务任务"`）生成的 commitment 与提醒均显示真实业务标题。

---

### P2-1：`app_run` 前置约束引导与参数校验优化

- **目标模块**：`corelib/desktop/computeruse/computeruse.go:377`、`corelib/agent/`
- **改造内容**：
  1. 在 `desktop` 工具定义与 `computeruse.go:377` 的 `app_run` 校验错误中明确区分 `window_id`（窗口句柄）与 `app_probe` 返回的整数 `element_id`。
  2. 当本轮尚未在目标窗口执行 `app_probe` 即调用 `app_run` 时，返回结构化引导提示先执行 `app_probe`，减少模型盲猜参数。

---

## 三、实施顺序与交付检查表

| 阶段 | 范围 | 依赖 | 状态 |
| :--- | :--- | :--- | :--- |
| **前置已完成** | `guiapp` `scopedBotID` 自锁、`handleStop`、`handleBotPrune`、`takeover_begin` 修复 + `[desktop-env]` 脱敏日志 | 无 | 已完成并验证通过，待打包更新至 `192.168.1.177` |
| **Stage 1（P0-1）** | 移除宿主 `做成了。` 前缀（含正则）+ `supplement` 纳入 `desktopOutcomeAsk` 语义核验 | 无 | 已完成、单测通过并部署至 `hub1` / `hub3` |
| **Stage 2（P0-2）** | `desktop.SessionCapabilities` 能力位门控 + 前后台截屏避让 + `guiapp` 10s 截屏超时保护 | Stage 1 可并行 | 服务端已部署至 `hub1` / `hub3`；桌面端 `guiapp` 已完成待更新 `192.168.1.177` |
| **Stage 3（P1-1 + P1-2）** | 定时任务状态机解耦 + 存量自愈 + Commitment 标题继承 | Stage 1 | 已完成、单测通过并部署至 `hub1` / `hub3`（`hub1` 3 条存量定时任务已现场自愈） |
| **Stage 4（P2-1）** | `app_run` 契约引导优化 | Stage 2 | 已完成、单测通过并部署至 `hub1` / `hub3` |
| **持续验证** | 双 Hub（`hub1` + `hub3`）每 10 分钟巡检验证，无活跃 run 时滚动发布并确认 `memory_gate: ok` | 贯穿全程 | 进行中 |
