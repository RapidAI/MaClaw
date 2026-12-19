# MaClaw 编程 agent 的模型分工计划：审查模型 vs 普通模型

> 状态：部分实现（各项状态见下方「当前状态速览」）
> - §13 顾问工具：已落地，**2026-12-18 起默认开启**、可显式关（§13.2b）
> - §14 v2：已落地角色契约/自审 verdict/步骤 Kind 与 explore 派发/Review Ledger/默认关的产出复核灰度/灰度需求覆盖核对/顾问入账与账本指标/无副作用瞬时失败的跨槽兜底/账本处置 API；§14.12 已落地超时分级/步级熔断/同循环续轮无波数上限（2026-12-18 去掉 2 波硬停）/账本 provider usage 与按角色成本/父回合 disposition 回灌与复核卡片 UI
> - §15–§18 顾问体验与超时优化及三轮设计审查补充：**已落地（2026-12-19）**——等待态与计时（`consulting_advisor` + `CodingAgentAdvisorWait`）、去掉 2 分钟专属上限并由 `EffectiveTimeoutSec` 总时限兜底、diff 节选（脱敏/范围标注）、有界编号建议历史与提示词闭环、默认配置种子、共享审查预算与 `budget_exhausted`/`stop_reason` 入账、同款短路 `self_check`、后台审查硬超时取消；R1 维持复核门默认关并在设置页与文档明示「顾问默认开 ≠ 产出已复核」，R6 保持 advisory-only（实施记录见 §15.5）
> - §14.12 收尾与云端对齐（2026-12-19 全部完成）：guiapp Responses SSE/WS 空闲看门狗由 4 分钟收紧到 60s 首字 / 60s 空闲（非 Responses 主聊天流早已走 corelib 同一套进展/空闲时限；活跃流不设固定墙钟总上限）；编排器行为调整确认为范围说明（审查侧失败隔离之外维持现有 transient/interrupted 路径，无待实施代码改动）；云端 profile 同款提示 + 一键换模型（§11.3 顺位 1）、云端需求覆盖核对前移到确认卡（顺位 2）、云端产出复核（顺位 3）均已落地，见 §11.6。§4.4 产出复核触发器配置/每轮上限/跳过规则、设置页两个灰度开关与生成前端模型补全于同日补齐。仍待产品确认：按角色成本是否计入用户额度展示（§9 第 2 项）
> 日期：2026-12-06（2026-12-17 评审更新，2026-12-18 默认开启与续轮更新，2026-12-19 顾问优化与三轮设计审查补充，2026-12-19 实施落地）
> 依据：MCode「缺省模型 + 顾问模型」机制调查结论，与 MaClaw 仓库现有实现的逐条比对
> 涉及代码：guiapp/coding_model_*.go、guiapp/coding_advisor.go、guiapp/coding_subagent_spawn.go、guiapp/im_app_accessors.go、corelib/codingagent/（含 advisor.go、gitdiff.go）、guiapp/mcp_protocol.go、guiapp/coding_final_review.go、guiapp/coding_review_ledger.go、guiapp/coding_env_session.go、guiapp/coding_agent_event.go、guiapp/coding_subagent.go、guiapp/llm_request_helper.go、guiapp/coding_plan_coverage.go、guiapp/coding_plan_dialogue.go、guiapp/workflow_v2_integration.go、corelib/types.go、corelib/codingagent/final_summary.go、corelib/codingagent/review_ledger.go，以及前端 guiapp/frontend/src/components/ai/（assistantLiveActivity.ts、codingProcessRounds.ts、CodingAgentProcessTimeline.tsx、CodingAgentProgressStatus.tsx）

## 当前状态速览（2026-12-19 核对）

| 能力 | 状态 | 开关默认值 | 详见 |
|---|---|---|---|
| 模型发起的顾问工具 `consult_advisor`（review 槽、只读、有界载荷） | 已实现 | `coding_advisor_enabled` **默认开启**（显式 `false` 才关闭） | §13 |
| 顾问等待态与计时、去掉 2 分钟专属上限、diff 节选、提示词闭环、默认配置种子 | 已实现（2026-12-19） | `coding_advisor_enabled` 默认开启（显式 `false` 保留） | §15 |
| 设计审查发现 R1–R6（默认门口径、共享审查预算、同款短路、顾问结论处置） | 已落地（R1 维持复核门默认关并明示口径；R3 共享审查预算；R5 同款短路 `self_check`；R6 保持 advisory-only） | `coding_final_review_enabled` / `coding_plan_coverage_check_enabled` 仍默认关 | §16 |
| 第二轮审查补充（diff 脱敏、共享预算归属、超时边界、等待态生命周期） | 已落地（2026-12-19） | — | §17 |
| 第三轮审查补充（预算可执行维度、超时/抢占语义、建议跟进列表） | 已落地（2026-12-19） | — | §18 |
| 产出复核（回合后 review 槽有界复核，按触发/跳过规则与每轮上限节流，入账且不改任务状态） | 已实现（灰度） | `coding_final_review_enabled` 默认关；触发器 `coding_final_review_triggers` 默认 `multi_file,bugfix,requirement_multi`，每轮上限 `coding_final_review_max_per_turn` 默认 1 | §4.4 / §14.12 |
| 需求覆盖核对前移（approve 卡覆盖表） | 已实现（灰度） | `coding_plan_coverage_check_enabled` 默认关 | §14.12 |
| 计划自审 verdict 透出、同款自审降级、Review Ledger、父回合处置回灌、复核卡片与按角色成本 | 已实现 | — | §14.12 |
| 角色契约（`Role`/`Layer`/`Distinct`）、步骤 `Kind` 与 explore 宿主派发、跨槽兜底、步级熔断、分级超时、同循环续轮（无波数上限） | 已实现 | — | §14.12 |
| 质量门禁 `coding_quality_gate_*` | 已实现 | 默认关 | §2.3 |
| guiapp 主聊天流活跃时限统一（Responses SSE/WS 60s 首字 / 60s 空闲，活跃流无墙钟总上限）、编排器行为调整（范围说明，维持现有 transient/interrupted 路径）、云端 profile 同款提示 + 一键换模型 | 已实现（2026-12-19） | — | §14.12 / §11.3 |
| 云端需求覆盖核对前移到确认卡（`plan_state.coverage`、确认卡覆盖表、缺项重写 1 次） | 已实现（2026-12-19，云端灰度） | `MACLAW_CLOUD_PLAN_COVERAGE` 默认关（`=on` 开启） | §11.3 / §11.6 |
| 云端产出复核（成功且改过文件的回合后自动派 reviewer 只读子代理，结论下一轮回灌） | 已实现（2026-12-19，云端灰度） | `MACLAW_CLOUD_OUTPUT_REVIEW` 默认关（`=on` 开启） | §11.3 / §11.6 |

**怎么读这份文档**（按时间追加的设计/决策记录）：
- §0–§10：2026-12-06 的立项、分工契约与评审修正；被后续实现取代的结论已带日期注记。
- §11–§12：云端对齐与三端共享能力（子代理契约、`git_diff`）。
- §13：模型发起的「顾问」工具实现与六轮复核（含 2026-12-18 默认开启）。
- §14：2026-12-17 v2 设计评审与逐项落地记录（§14.12 为落地清单）。
- §15：2026-12-19 顾问体验与超时优化（**已落地**，实施记录见 §15.5）。
- §16：2026-12-19 设计审查与优化建议（**已按 §16.4 选项 A 落地**）。
- §17：2026-12-19 第二轮设计审查补充（**已落地**）。
- §18：2026-12-19 第三轮设计审查补充（**已落地**）。
- 判断「现在是什么样」：看文首「当前状态速览」与各节末尾的日期注记；`文件:行号` 引用以符号名为准（§8 末注）。

---

## 0. 一句话结论

MaClaw 已经有两个模型槽（**审查模型 review** / **编码模型 coding**）和三层钉选（round → task → assignment），机制本身是完整的；
但**「哪些任务归哪个槽」目前只是代码里的隐式约定，没有成文契约**，而且审查模型**从不看实现的产出**——它写计划、跑只读调查，但不审自己的成品。

按 MCode 的经验：缺省模型负责「干活的」，顾问模型负责「关键节点换一个更强的脑子看一眼」。
MaClaw 的对应物是：**编码模型负责写，审查模型负责读和判断**。本计划做三件事：

1. 把现有分工写成可执行的契约（§3 分工表）
2. 补上唯一的关键缺口：**产出复核回路**（§4），即 MCode 顾问模型的等价物
3. 明确红线与分阶段落地，避免动到现有默认行为（§5、§6）

云端 agent（MaClawSrv/cloudagent）同样有审查/编码两个模型，分工原则一致，但配置面（profile 指派而非任务钉选）与编排面（原本没有子代理，§11.5 已补齐）都不同，单独处理，见 §11。

> 注（2026-12-19）：本节是 2026-12-06 立项时的结论；§13（顾问工具）、§14（角色契约/Review Ledger/灰度产出复核等）已落地部分能力，当前状态以文首「当前状态速览」、§14.12 与 §15 为准。

---

## 1. 术语映射（先对齐，避免计划里的词和代码里的词打架）

| 本文用词 | MaClaw 代码里的名字 | 说明 |
|---|---|---|
| **普通模型** | `coding` 槽 / 界面「编码模型」 | 编程任务里真正改文件、跑实现的主手。会话（chat）任务里对应界面上的「通用模型」——同一个模型，chat 模式只有一个槽 |
| **审查模型** | `review` 槽 / 界面「审查模型」 | 计划撰写者 + 只读调查者 + 顾问/复核者（§13、§14） |
| 角色常量 | `codingModelRoleReview` / `codingModelRoleCoding` | guiapp/coding_model_resolve.go:34-35 |
| 层级 | `round` / `task` / `assignment` | guiapp/coding_model_resolve.go:38-40，近者优先 |
| 子 agent 角色 | `worker` / `explorer` / `reviewer` | 词汇定义在 corelib/codingagent/codingagent.go:20-43，MaClawSrv / TUI 复用 |

> 全文中的「审查模型」= review 槽；「普通模型」= coding 槽。两者都可以被 round / task / assignment 三层中的任一层覆盖。
> 文中 `文件:行号` 是记录当时（多为 2026-12-06/07）的位置；代码随后有移动，2026-12-19 复核确认不少行号已漂移，定位请以符号名与文件检索为准（见 §8 末注）。

---

## 2. 现状盘点

### 2.1 解析链（已实现，语义准确）

`ResolveCodingModel(role, layers...)`（guiapp/coding_model_resolve.go:61）：

- role = `coding` → 取 coding 槽；**任何其他 role 一律取 review 槽**（所以「审阅」类调用天然走审查模型）
- 某层只设了 review → coding **跟随该层的 review 并停止下钻**（低层的 coding 钉选不会透出来）
- 某层只设了 coding → review 继续往下一层找
- 物化失败（服务商/模型不可用）→ 丢弃该槽重新解析，最多 8 次（guiapp/coding_model_session.go:9-40）

层级顺序见 `codingSessionLayers`（guiapp/coding_model_session.go:63-80）：本轮 MCP 覆盖 → 任务钉选（持久化）→ 模型分配（assignment）。

MCP 侧语义（guiapp/mcp_protocol.go:418-423）：编程任务上 `provider`/`model` **就是审查模型**，`review_provider`/`review_model` 覆盖它，
`coding_provider`/`coding_model` 省略时**编码跟随审查**。会话任务只接受一个通用模型，传角色字段直接报错
（guiapp/coding_model_mcp.go:109、guiapp/mcp_tasks.go:480）。

### 2.2 现状分工表（**这份表就是今天的隐式契约，本计划要把它变成显式的**）

| 任务 | 取模型的入口 | 实际落到 | 依据 |
|---|---|---|---|
| 需求分类、需求判定、一行需求复述 | `codingLightweightConfigForSession` | **审查模型的轻量衍生**（fast 路由 / 推理模型→同族对话模型映射）；衍生不可用时回落审查模型本身 | guiapp/im_app_accessors.go:230-243 |
| 撰写、修订、审阅**计划** | `codingPlanLLMConfigForSession` | **审查模型原样**（含推理模型） | guiapp/im_app_accessors.go:245-250 |
| 编程回合的实现、改文件 | `codingLLMConfigForSession` | **编码模型**（未配则跟随审查） | guiapp/im_app_accessors.go:182-195 |
| 只读勘察（explorer）、只读评审（reviewer）子代理 | `codingNestedChildLLMConfig` | **审查模型**，路由源标记 `coding-review`，并被 `reviewModelLocked` 锁住，不允许 Hub 工作量提示或推理路由把它换掉 | guiapp/coding_subagent_spawn.go:43,56,70；guiapp/coding_subagent.go:149-153,1556 |
| 改文件的 worker 子代理 | 同上 | 继承父回合的**编码模型** | guiapp/coding_subagent_spawn.go:56 |
| BUG 归因 | 强制走只读子代理 | **审查模型**跑调查；root 回合在调查完成前不许改文件 | guiapp/coding_subagent_spawn.go 的 `codingReviewChildRequiredMessage` |
| 视觉路由、成本统计 | `codingLLMConfigForSessionNoInit` | 编码模型 | guiapp/coding_workbench_vision.go:131、guiapp/coding_workbench_cost.go:218 |

界面侧已经能分别选：**快选菜单**（AssistantQuickModelSwitcher.tsx:364-365）、**任务草稿**（task-config/taskDraft.ts:101）、
**云端 profile**（LLMProfileAssignments.tsx:854-856 的 `cloud_coding_review` / `cloud_coding_implement`）。

### 2.3 现有的「审查类」机制清单（避免重复造轮子）

| 机制 | 性质 | 用的模型 | 是否等于「产出复核」 |
|---|---|---|---|
| 计划确认门（`needs_confirmation` → `/plan approve\|skip\|reject`） | 宿主门禁 + 用户确认 | — | 否 |
| 计划后台复核（background plan review） | 宿主编排的后台 LLM 复核，复核结论发布前不开始编码（planReviewLive / PlanReviewRunning） | **审查模型**（codingPlanLLMConfigForSession） | 否——审的是**计划**，不是产出 |
| 质量门禁（coding_quality_gate_*） | 宿主校验 + 提示词约束（要求 report_localization、真实 verifier 命令、拒绝失败抑制语法） | **同一回合的编码模型** | 否，且**默认关闭**（用户 opt-in，见 coding_quality_gate_setting_test.go:24） |
| 审阅轮（child-result review） | 只读子代理跑完后，新父回合接收有界结论继续 | 接收方是**编码模型** | 否——审的是子代理结论，不是本轮产出 |
| 只读 reviewer 子代理 | 严格只读 + 只读 shell 校验 | 审查模型 | 部分接近，但用途是「调查」不是「审成品」 |
| `StripFinalAnswerAuditSections` / `AppendFinalAnswerHostFacts` | 纯文本后处理 + 宿主事实补全，**不调模型** | — | 否（corelib/codingagent/final_answer_audit.go:48） |

### 2.4 缺口（三条，按重要性）

1. **审查模型从不看产出。** 它写计划、跑只读调查，但实现完成后的 diff 从未进入审查模型。这是与 MCode 顾问模型最大的差距。
2. **分工没有成文契约。** §2.2 的归属散落在多个入口函数里，改一处很容易漏另一处；新增阶段时不知道该挂哪个槽。
3. **计划模型 == 审查模型 == 复核者，职责过载。** 现在 review 槽同时承担「写计划」和「跑调查」，再叠加「审成品」会显著抬高单个模型的成本与延迟，需要在契约里显式拆开。

> 注（2026-12-19）：以上三条是 2026-12-06 立项时的缺口盘点；§13 顾问、§14 v2 已分别补上模型发起的复核、角色/账本契约与默认关灰度的产出复核（见文首「当前状态速览」）。

---

## 3. 目标分工表（审查模型 vs 普通模型）

**总原则（照搬 MCode 的可验证部分）**

1. **写归普通模型，读和判断归审查模型。** 审查模型不产出可直接落盘的改动，只产出判断与建议。
2. **复核必须独立上下文**，不能自己审自己——审查模型的复核走独立子代理，不复用产出方的对话。
3. **复核意见必须可执行**：给出「现在就能跑的命令 / 要读的文件 / 对照的原话」，而不是泛泛的「建议加强」。
4. **复核是建议不是授权**：意见不构成证据，不替代 verifier 的真实执行结果。
5. **复核不得阻塞主流程**：超时或失败即降级继续，不让一次复核卡住交付。
6. **只有意见回灌主上下文**，不把被审对象之外的大段原文搬进主上下文（省 token，也避免污染）。
7. **同款模型补位弱**：审查模型与编码模型同款时，复核价值显著下降，界面应提示（对应 MCode 的「顾问和主模型选同一个模型补位效果会弱」）。

**阶段分工**

| # | 阶段 | 承担角色 | 理由 | 不可用时的降级 |
|---|---|---|---|---|
| 1 | 需求分类 / 需求判定 / 一行复述 | 审查模型的**轻量衍生** | 短调用、强依赖语义一致；用衍生省时省钱 | 回落审查模型本身（现有行为） |
| 2 | 计划撰写 / 修订 / 计划门自检 | **审查模型** | 方案取舍是返工成本最高的一步 | 计划失败则不开工（现有语义） |
| 3 | 实现、改文件、跑测试 | **普通模型** | 量大、重复、最吃吞吐 | 无编码模型则跟随审查模型（现有语义） |
| 4 | 大范围检索 / 地图式勘察（explorer） | **审查模型** | 只读、干净上下文、结论有界 | 审查对不可用 → 回落编码模型且不锁（现有语义） |
| 5 | 只读评审子代理（reviewer） | **审查模型** | 严格只读 + 可跑只读校验 | 同上 |
| 6 | BUG 归因调查 | **审查模型**（强制只读子代理） | 归因错了后面全错 | 门禁不放行（现有语义） |
| 7 | 验证命令执行（verifier） | **宿主执行，不带模型** | 证据必须来自真实执行，不能来自模型复述 | 门禁不放行（现有语义） |
| 8 | **产出复核（新增）** | **审查模型** | 唯一能发现「需求漏项 / 改动越界 / 结论不成立」的环节 | 超时/失败 → 标记未复核，继续交付（不阻塞） |
| 9 | 验收（浏览器断言 / 截图） | **宿主执行，不带模型** | 客观证据 | 标记未验收 |
| 10 | 最终答复整理 | 普通模型（正文）+ 宿主事实补全 | 解释由写代码的模型负责，事实由宿主补 | 现有行为 |

> 关键区分：**第 4/5/6 阶段是「审代码」（看现状），第 8 阶段是「审产出」（看这次交付的东西）。**
> 前者今天就有，后者是缺口。

---

## 4. 新增：产出复核回路（Advisor 等价物）

> 本节是**提案**：新增能力，不改变 §3 里现有的分工归属，也不改动任何现有默认行为。

### 4.1 形态

复用现有 reviewer 只读子代理，而不是新造一套协议：

- 父回合（编码模型）完成实现、verifier 通过后，宿主派生一个 **`codingRoleReviewer` 子代理**
- 该子代理按现有规则**自动落在审查模型上**（`codingNestedChildLLMConfig` 对 reviewer 角色强制走 review 槽，且 `reviewModelLocked` 锁住不被路由替换）
- 复核结论沿用现有**审阅轮**通道回灌父回合（`codingChildReviewContextHeader` / 「Runtime child-result review」）
- 编排形态照抄现有的**计划后台复核**：后台跑、结论发布到聊天、复核在飞时不推进下一阶段（guiapp/coding_env_session.go:110-114 的 PlanReviewRunning / PlanReviewSeq，guiapp/coding_plan_dialogue.go:461）

**代价**：一次子代理派生 + 一次审查模型调用 + 一次上下文交接。不新增协议、不新增模型槽、不改 MCP 参数。

### 4.2 传给复核子代理的材料（只传必要的）

| 材料 | 来源 | 备注 |
|---|---|---|
| 用户原始需求 | 任务文本 | 复核的第一基准 |
| 变更文件清单 + 行数增减 | 宿主 diff 账本 | 用 corelib/codingagent/line_diff.go 的 CountTextLineChanges 逐文件算增删行，不传 diff 全文 |
| diff 关键片段 | reviewer 的只读 git_diff 工具 | 由子代理自己按需读，宿主不预先塞全文 |
| verifier 执行事实 | 宿主记录的 FinalAnswerVerificationFact | 真实执行结果，不是模型复述 |
| 上一轮复核意见与处理情况 | 复核账本 | 支持「是否采纳/为何拒绝」的追问 |

### 4.3 复核输出契约（对齐 MCode 顾问建议的三段式）

1. **需求核对**：逐条列出用户要求，标 已满足 / 未满足 / 相冲突，并引用原话
2. **风险与验证方法**：指出还可能错的地方，并给出现在就能执行的检查（命令 / 测试 / 文件）
3. **对之前建议的跟进**：上一轮提过的是采纳了、有理由地拒绝了、还是漏了

边界：建议长度有上限；无问题就回一句确认（对应 MCode 的 `NO_CONCERNS`）；不得要求用户没提过的流程（建分支、提交代码等）。

### 4.4 触发策略与节流

> **配置形态**：按现有质量门禁同款实现——`app.go:9516` 的 `PatchConfigFields` 扁平键 + 设置页开关，**不要新造 YAML 键空间**。
> 下表键名为示意，最终命名随实现确定。

| 设置项（示意） | 默认 | 说明 |
|---|---|---|
| `coding_final_audit_enabled` | `off` | 总开关。**默认关**，灰度开；不动现有默认行为 |
| `coding_final_audit_triggers` | `multi_file,bugfix,requirement_multi` | 什么改动必须复核（多文件 / BUG 修复 / 需求条目多） |
| `coding_final_audit_max_per_turn` | `1` | 每轮最多复核几次 |
| `coding_final_audit_timeout_minutes` | `5` | 对齐 MCode 的单次 5 分钟上限 |
| `coding_final_audit_skip_when_no_diff` | `true` | 无改动不复核 |

跳过规则（默认）：纯文档/注释改动、单文件小改、只读任务、用户明确说「不用复核」。

> 核对（2026-12-19，已补齐）：上表最终落地形态——总开关 `coding_final_review_enabled`（默认关，§14.9、§14.12）；触发器 `coding_final_review_triggers`（逗号分隔，默认 `multi_file,bugfix,requirement_multi`，未知值或空列表被 `PatchConfigFields` 拒绝，落盘按固定顺序归一化）；每轮上限 `coding_final_review_max_per_turn`（默认 1，可配 1–10，按本轮 turn 的 `SubAgentTaskRunner` 计数，runner 每轮新建随轮重置）；超时固定 120s（原提案 `timeout_minutes` 未做成配置项）；无改动不复核固定生效（原提案 `skip_when_no_diff` 未做成配置项）。跳过规则按确定性启发式实现：无文件改动 `no_diff`；只读任务 `read_only`（`RequestKind=inquiry` 或 `Kind` 为 explore/review/verify）；用户明确说不用复核 `user_opt_out`（只在任务标题与描述里匹配中英文固定短语）；纯文档改动 `docs_only`（改动文件扩展名全部属于 `.md/.markdown/.mdx/.txt/.rst/.adoc/.org`）；单文件小改 `single_file_small`（仅 1 个去重后改动文件、diff stat 带实测行数且增删合计 ≤20 行；行数未知不按小改跳过）。判定顺序：跳过规则先于触发器；触发器按落盘归一化后的固定顺序（`multi_file` → `bugfix` → `requirement_multi`）判定——`multi_file`=改动文件（`FilesModified` ∪ `FilesCreated` ∪ `DiffStat.FileStats`，按路径等价去重）≥2，`bugfix`=标题/描述含中英文缺陷修复词，`requirement_multi`=描述列表行 + 非空 `AcceptanceCriteria` 合计 ≥2；均不命中记 `no_trigger` 跳过。命中后若本轮已用满上限也跳过（日志 `per_turn_cap`）；账本 trigger 仍为 `final_review`，命中的启发式触发器只写日志 `[coding-review] final_review trigger=…`。设置页「编程」卡片已加产出复核与需求覆盖核对两个灰度开关（默认关闭）。复核材料中改动文件列表最多 60 条，单条路径过长会截断（300 runes）。已知边界：未单独识别「仅注释改动」；用户免复核只在任务文本里检测（不读原始用户消息）；未触发/跳过不写账本，仅打跳过日志。共享审查预算仍约束实际调用（§15.5）。

> 命名注记（2026-12-17）：上表键名是 2026-12-06 的提案示意；实际实现的产出复核开关为 `coding_final_review_enabled`，需求覆盖核对开关为 `coding_plan_coverage_check_enabled`（见 §14.9、§14.12）。

### 4.5 降级与失败语义

| 情况 | 行为 |
|---|---|
| 审查模型不可用 | 不代答、不阻塞；父回合收到「未复核」，按自己的判断继续 |
| 超时（5 分钟） | 结束本次复核，标记未复核，继续交付 |
| 复核请求过大 | 只传摘要；必要时按 §4.2 裁剪，不把整段 diff 搬进上下文 |
| 用户点停止 | 取消本次复核 |
| 复核建议与真实运行结果冲突 | 父回合在回复里说明分歧，不得静默改判 |

> 注（2026-12-19）：本表是 2026-12-06 提案的语义；落地后的实际参数是——产出复核灰度超时 120s（§14.12），顾问目前为 2 分钟硬上限、§15 计划去掉专属上限（§13.5、§15）。

### 4.6 UI

- 复核卡片显示：触发原因、复核模型、耗时、结论（未复核/通过/有问题）
- 复核意见以折叠形式呈现，点开才进上下文
- 成本面板区分「编码模型用量」与「审查模型用量」——**现状只有会话/回合级汇总**（coding_workbench_cost.go 的 SessionInputTokens / LastTurnInputTokens / SessionEstCostRMB），按角色分列需要新增归集，是 §9 的决策点之一

---

## 5. 红线（做这个计划时不能碰的东西）

> 后文以 §5.1–§5.7 指代下面第 1–7 条。

1. **不碰现有默认行为**：质量门禁默认关（coding_quality_gate_setting_test.go:24），复核回路（`coding_final_review_enabled`）也默认关；两者不要在同一个改动里一起打开。**2026-12-18 更新**：模型发起的顾问工具是显式例外——`coding_advisor_enabled` 改为默认开启（操作者显式关仍尊重，见 §13.2b）；产出复核回路与质量门禁仍默认关。
2. **不新增第三个模型槽**：复核复用 review 槽；云端同理复用 `cloud_coding_review`。新增槽会让 MCP 参数、界面、持久化钉选四处同时扩，收益不抵成本。
3. **不改 `reviewModelLocked` 语义**：审查模型被锁住是刻意的（防止 Hub 工作量提示把它换成别的模型），复核也必须享受同一保护。
4. **复核意见不是授权**：不得用复核意见替代 verifier 的真实执行证据，也不得用它解锁文件写权限。现有 `codingChildReviewContextHeader` 的注释已明确警告「模型可以回显它」。
5. **不改角色词汇**：worker/explorer/reviewer 定义在 corelib/codingagent，MaClawSrv 与 TUI 共用，新增能力只能复用 `reviewer`，不能另起名字。
6. **不在单测里真跑模型**：沿用项目既有约定（真模型测试受 internal/testenv 门控），复核回路的测试用替身与固定夹具。
7. **不改 session 任务语义**：会话任务仍然只允许一个通用模型（coding_model_mcp.go:109），两个槽只属于编程任务。

---

## 6. 分阶段落地（每阶段独立可回滚）

| 阶段 | 内容 | 验收 | 回滚 |
|---|---|---|---|
| **P0** | 只写文档：本文档 + AGENTS.md 增加一条「模型分工」索引 | 评审通过；AGENTS.md 里能搜到分工表 | 纯文档，无回滚成本 |
| **P1** | **只读复核子代理化**：把 §4 的复核做成 reviewer 角色子代理调用，复用 spawn + 审阅轮通道 | 人工触发一次复核，能看到复核卡片与三段式建议；子代理严格只读（改文件被拒） | 关闭 finalAudit 开关即回到今天 |
| **P2** | 触发策略与节流：§4.4 的配置项 + 跳过规则（2026-12-19 已落地，见 §4.4 核对注） | 单文件小改不触发；多文件改动触发；每轮不超过 maxPerTurn | 同上 |
| **P3** | 输出契约与回灌格式：§4.3 三段式 + NO_CONCERNS 语义 | 复核无问题时只回一句；有问题时逐条可执行 | 同上 |
| **P4** | UI 与成本可见：复核卡片、用量分列 | 能在界面上区分两个模型的消耗 | 隐藏卡片 |
| **P5** | 云端对齐（见 §11）：能力层已补（§11.5）；profile 区同款提示 + 一键换模型、需求覆盖核对前移到确认卡、云端产出复核均已于 2026-12-19 落地（§11.3 顺位 1–3，后两项为云端默认关灰度开关，见 §11.6） | 云端确认卡上能看到「每条要求 → 对应步骤」的覆盖表 | 云端单独关（`MACLAW_CLOUD_PLAN_COVERAGE` / `MACLAW_CLOUD_OUTPUT_REVIEW` 默认关，`=on` 开启） |

P1 是唯一的真代码改动，建议单独成一次提交，先把「复核」这件事跑通，再谈策略和界面。

> 注（2026-12-19）：本节是 2026-12-06 的分阶段提案；实际落地改用了 §10.4 的修正顺序与 §13（模型发起的顾问工具）、§14.12（产出复核与需求覆盖核对以默认关灰度落地）的形态。P0 原计划的「AGENTS.md 分工索引」已于 2026-12-19 补齐（AGENTS.md「编程任务的模型分工：review 槽 vs coding 槽」一节）；P2 的产出复核触发器配置（`coding_final_review_triggers` / `coding_final_review_max_per_turn`）、每轮上限与跳过规则也已于 2026-12-19 落地（§4.4 核对注）。

---

## 7. 观测指标（用来判断这条路值不值得继续）

| 指标 | 口径 | 期望方向 |
|---|---|---|
| 复核触发率 | 触发复核的回合 / 总回合 | 触发策略收紧后应下降 |
| 复核平均耗时 | 从派生到拿到结论 | 控制在 1-2 分钟内 |
| 复核采纳率 | 复核提出的问题被父回合采纳的比例 | 太低说明复核没价值或太吵 |
| 一次通过率 | 无需返工即交付的回合占比 | 开复核后应上升 |
| 每轮 token 增量 | 复核带来的额外输入/输出 | 与额度成本一起看 |
| 复核发现问题率 | 复核真的发现了问题的比例 | 接近 0 就该关掉 |

> 注（2026-12-19）：实际口径以 Review Ledger 的 `SummarizeReviewLedger`（同款率、按触发计数、发现问题率、issue 采纳率、按触发平均耗时、按角色 token/成本）为准（§14.12）；「1-2 分钟」只是期望方向，不是硬截断——顾问的 2 分钟上限按 §15 计划去掉。

---

## 8. 证据索引

| 结论 | 位置 |
|---|---|
| 角色与层级常量、解析规则 | guiapp/coding_model_resolve.go:34-40,61 |
| 层级顺序（round→task→assignment）、物化失败重解析 | guiapp/coding_model_session.go:9-40,63-80 |
| 计划=审查模型、轻量衍生、编码模型入口 | guiapp/im_app_accessors.go:182-195,230-250 |
| 子代理角色→模型的映射、review 路由锁 | guiapp/coding_subagent_spawn.go:43,56,70,137；guiapp/coding_subagent.go:149-153,1556 |
| BUG 归因必须只读子代理 | guiapp/coding_subagent_spawn.go（codingReviewChildRequiredMessage） |
| 审阅轮提示词 | guiapp/coding_subagent.go:19355 |
| 计划后台复核（在飞门禁 + 发布到聊天） | guiapp/coding_env_session.go:110-114；guiapp/coding_plan_dialogue.go:461 |
| 审查模型的全部非测试调用点 | guiapp/coding_plan_dialogue.go:461,588,1975；guiapp/coding_workbench_plan.go:3459；guiapp/coding_subagent_spawn.go:76；guiapp/im_app_accessors.go:237,249 —— **无一处看实现产出** |
| 质量门禁默认关 | guiapp/coding_quality_gate_setting_test.go:24 |
| MCP 双槽参数语义 | guiapp/mcp_protocol.go:418-423；guiapp/coding_model_mcp.go:109 |
| 界面双槽入口 | AssistantQuickModelSwitcher.tsx:364-365；task-config/taskDraft.ts:101；LLMProfileAssignments.tsx:854-856 |
| 角色词汇（跨 MaClawSrv/TUI） | corelib/codingagent/codingagent.go:20-43 |
| 最终答复后处理不是模型复核 | corelib/codingagent/final_answer_audit.go:48；corelib/codingagent/final_summary.go |
| MCode 顾问机制对照 | 官方文档 agent.minimaxi.com/docs/code/agents/advisor.md（核验 2026-12-06） |

> 行号说明（2026-12-19）：表中及前文行号是记录当时的位置，代码之后有移动（例如 `ResolveCodingModel` 已移到 `guiapp/coding_model_resolve.go:67`），引用以符号名为准；历史记录里的行号不再逐条刷新。

---

## 9. 需要人拍板的三件事

1. **复核是否复用 review 槽**（本计划推荐复用），还是允许配一个独立的「顾问」槽？复用零成本；独立的成本是要在 MCP 参数、界面、持久化钉选四处同时扩。
2. **复核是否计入用户额度展示**？建议计入并在成本面板分列，否则用户看不到这笔开销。
3. **云端编程任务（`cloud_coding_review`）是否同步做**？已纳入 §11。建议按 §11.3 的顺位做：先同款提示 + 需求核对前移到确认卡（这两步与本机同思路），产出复核因云端无子代理框架必须另设计形态，排在最后。

> 进展（2026-12-19）：第 1 项已按推荐落地（复用 review 槽、不新增第三槽，§13.4/§14.4）；第 2 项账本已按角色分列 token/成本（§14.12），是否计入用户额度展示仍待产品确认；第 3 项：云端 profile 同款提示 + 一键换模型（§11.3 顺位 1）、云端需求覆盖核对前移到确认卡（顺位 2）、云端产出复核（顺位 3）均已于 2026-12-19 落地（§11.6）；云端子代理能力已于 2026-12-06 补齐（§11.5），原句「云端无子代理框架」已过时。

---

## 10. 评审意见：优先级建议（2026-12-06 复核后追加）

本节是对 §4、§6 的**优先级修正**，来自对现有代码的二次复核，优先级高于 §6 原表。

### 10.1 前置条件：两个槽必须是不同模型，否则复核是自审

- 机制：`ResolveCodingModel` 的「某层只设了 review → coding 跟随该层 review 并停止下钻」（guiapp/coding_model_resolve.go:61）；MCP 侧同样是「没传编码模型时编码跟随审查模型」（guiapp/mcp_protocol.go:422-423）。
- 后果：只配了审查模型的用户，两个槽是同一个模型。此时新增的产出复核 = 同一个模型审自己的产出；计划阶段的后台复核也是同源自审。
- 前端已有现成能力可复用：LLMProfileAssignments.tsx:686-689 已经在算 `reviewBand` / `sameModel` / `sameAsReview`，AssistantQuickModelMenuPopover.tsx:514 已经在用 `codingSection.follows` 表达「跟随」状态。
- **建议动作（零后端改动、零额度增加）**：在「跟随」状态下明确标注「审查与编码同款，产出复核不产生独立视角」，并给出一键换成不同模型的操作。
- **P1 在这个前提没解决之前不要上线**——否则会跑出一个自己审自己的假复核。

### 10.2 优先级：先做「需求核对前移」，产出复核排第二

- MCode 顾问文档自己说最有价值的时点是「动手前」：返工成本在动手前是改一次计划，动手后是改代码 + 重跑验证 + 重新评审。
- MaClaw 已有可复用的结构：需求解析与复述（guiapp/coding_workbench_intent.go）、计划步骤（## 需求确认执行计划）、计划确认门、后台计划复核。
- 做法：把「用户原话里的每一条要求」逐条与「计划步骤」对齐，缺项或冲突就打回计划重写。这是**确定性比对 + 一次轻量模型调用**，成本比产出复核低一个数量级，失败模式是「打回重写计划」，不浪费任何实现时间。
- 这一步的复核者天然独立：计划由审查模型写，覆盖核对放在**编码模型**侧（两槽配不同模型时，这就是另一个视角）。两端各得一次交叉检查：
  - 计划端：审查模型写 → 编码模型做需求覆盖核对 → 打回或放行
  - 产出端：编码模型做 → 审查模型做产出复核 → 修订或放行

### 10.3 成本现实

MCode 实测（2026-12-06 本机日志）：单次顾问调用 18–37 秒、输入 4.1 万–14.5 万 token（含缓存读）、输出 1.5 千–4 千 token。
放到 MaClaw 一轮编程任务上是明显的延迟与额度增量，所以触发条件先收紧到「多文件改动 + BUG 修复」，每轮最多 1 次，且必须能一键关。

### 10.4 修正后的推进顺序

| 顺位 | 动作 | 性质 | 前置 |
|---|---|---|---|
| 1 | 「跟随」状态下的同款提示 + 一键换模型（§10.1） | 前端为主，零后端 | 无 |
| 2 | 需求覆盖核对前移到计划批准前（§10.2） | 后端 + 计划流程 | 动作 1 |
| 3 | 产出复核回路 P1（§4） | 后端 + 子代理编排 | 动作 1（否则是自审） |
| 4 | 触发策略 / 输出契约 / UI / 云端 | 增量 | 动作 3 的实测数据 |

> 进展（2026-12-19）：顺位 1 的本机同款提示与顺位 2 的需求覆盖核对已落地（后者默认关灰度，§14.12）；顺位 3 以「顾问工具 + 默认关灰度的产出复核」两种形态落地（§13、§14.12）；顺位 4 的复核卡片与按角色成本已落地；云端三项（同款提示、需求覆盖核对前移到确认卡、产出复核）均已落地（§11.3、§11.6）。

### 10.5 可证伪的判据

动作 1、2 成本低，可以直接做；动作 3 必须先拿到数据：

- 开启前后对比「一次通过率」与「人工返工次数」
- 「复核发现问题率」接近 0 或「采纳率」很低 → 直接关掉，不让无效环节长期占额度
- 若一次通过率没有可测提升，说明瓶颈不在产出复核（更可能在需求理解或计划质量），应回到 §10.2

---

## 11. 云端 agent：同样处理，但落点不同（2026-12-06 追加）

云端编程 agent（MaClawSrv/cloudagent）**同样有审查/编码两个模型**，分工原则与本机一致，但配置面和编排面都不同，不能照搬本机方案。

### 11.1 云端现状

| 阶段 | 用哪个模型 | 依据 |
|---|---|---|
| 计划（planner，一次调用） | **review 模型**（`maclawCfg`） | MaClawSrv/cloudagent/coding.go:165 与 314-317 的注释「The planner above decided with the review model」 |
| 执行回合（改文件） | **implement 模型**（`implementCfg`）；缺失或凭据无效时**回落 review** | coding.go:320；coding.go:451-470 |
| review 门（确认/取消） | **用户确认**，不是模型复核 | workflow.go:111、405（`pending_review`） |
| 会话（chat）推送 | 只有 review 行 → review 跑全部 | llm.go 的 `CustomLLM.CodingImplement` 只随编程实例推送 |

三个与本机**不同**的结构性事实：

1. **配置面是 profile 指派，不是任务钉选。** 桌面把 profile 指派推给实例：`cloud_coding_review` / `cloud_coding_implement`（corelib/app_config.go:1034-1035、guiapp/app_maclaw_llm.go:77-78），前端已有 follow 链（cloud_implement → cloud_review → cloud_chat → assistant，LLMProfileAssignments.tsx:1127、1140）。
2. **本机的模型钉选不传导到云端。** MCP 明确拒绝云端任务的模型参数（guiapp/mcp_tasks.go:475；mcp_protocol.go:403），云端模型由云端实例自己决定。**所以「本机审查≠编码」的配置对云端无效**，云端的自审问题只能在云端侧解决。
3. **云端原本没有子代理——该能力已于 2026-12-06 补上（§11.5）。** 补上之前：`spawn_coding_agent` 只存在于 guiapp 与 corelib/agentservice，`MaClawSrv/cloudagent` 里 grep 不到 subagent/explorer/reviewer，云端是自建的单层工具面 + 单 agent 循环（单一 cfg 跑完整回合），本机那套「只读子代理 + 审阅轮回灌」在云端不存在，连 BUG 归因的独立视角都没有。

### 11.2 云端命中同一个自审问题，而且更普遍

implement 行缺失时 review 跑全部，而缺失是常态：official 实例、session 推送、老版本桌面推送都不带 implement 行（llm.go 的 `CodingImplement` 注释；llm_split_test.go 的三个用例）。
因此云端「审查模型 = 编码模型」的概率**比本机更高**——§10.1 的同款提示在云端 profile 区同样要做（前端 LLMProfileAssignments.tsx:686-689 已具备 sameModel 计算能力，1127/1140 已有 follow 链）。**2026-12-19 已落地**：云端编程区在云端审查与编码物化结果同款时显示「云端审查与编码同款：云端复核无法提供独立视角」，并提供「换一个审查模型」一键切换；判定复用 `taskModelSamePair`（精确同名、折叠大小写、无比档容差），与后端物化比对口径一致。

### 11.3 云端的建议落点（顺位）

| 顺位 | 动作 | 与本机的差别 |
|---|---|---|
| 1 | 云端 profile 区的同款提示 + 一键换模型（**2026-12-19 已落地**） | 与 §10.1 同思路，前端为主；`LLMProfileAssignments` 云端编程区按 `taskModelSamePair` 判定同款（精确同名、折叠大小写、无比档容差）；一键按钮优先切到编码同服务商的另一个已列模型，其次任一非 Hub 服务商模型，否则展开审查选择器；三语文案与前端单测（`LLMProfileAssignments.test.tsx`） |
| 2 | **需求覆盖核对前移到确认卡（2026-12-19 已落地）** | 云端比本机更容易落地：计划流程本就是「一次 planner 调用 + 确认卡」（plan.go 文件头注释），确认卡上呈现「每条要求 → 对应步骤」的覆盖表，用户看卡时就能发现漏项。实现见 §11.6：核对由编码（implement）槽模型做（缺 implement 行时回落 review 槽并标注同款 lint），缺项交计划模型重写 1 次；覆盖表存入 `plan_state.coverage` 并随 `workbench` 下发（`plan_coverage` / `plan_coverage_meta` + 计划正文前缀）；开关 `MACLAW_CLOUD_PLAN_COVERAGE=on`（默认关） |
| 3 | 产出复核（2026-12-19 已落地） | **形态已统一**：成功且改过文件的编码回合结束后，自动派一个 reviewer 只读子代理（§11.5 的 review 槽 `maclawCfg`；单槽实例回落同款并标注自审），结论按同一套「Runtime child-result review」在下一轮回灌。开关 `MACLAW_CLOUD_OUTPUT_REVIEW=on`（默认关）。没有新增独立的云端复核卡片 UI——结论经下一回合的父模型交接透出（见 §11.6） |

### 11.4 云端专属红线

- 不要让云端复核复用 implement 模型（否则又回到自审）
- 不要试图从本机侧给云端任务传模型参数来「配置」云端复核——MCP 会直接拒绝（mcp_tasks.go:475）
- 云端复核一旦落地必须**可关**：official 实例与老桌面推送都没有 implement 行，任何依赖双槽区分的逻辑都必须有单槽回落路径
- 云端的 review 门是用户确认，不要拿它冒充模型复核；两者的产物要分开记账
- 云端子代理**拒绝 worker 角色**：云端工作区没有隔离写入目录，worker 会和本轮抢同一个目录（coding_child.go 的 `cloudChildRolePolicy`）
- 子代理结论是一次性交接：回灌后即标记消费，不能在后续回合反复出现

### 11.5 已实现：云端嵌套只读子代理（2026-12-06）

云端缺的子代理能力已经补上，形态与本机一致：

| 能力 | 实现位置 |
|---|---|
| 角色 → 工具面 | `cloudChildRolePolicy`（MaClawSrv/cloudagent/coding_child.go）：explorer 只有 read_file；reviewer 加 bash，且走 codingagent 的只读命令词表 |
| 角色 → 模型 | `cloudChildCfg` 返回**审查模型**（`maclawCfg`），子代理永不落在改文件的 implement 模型上 |
| 执行时硬门 | `denyChildTool`：write_file / 变更类命令在调用点被拒，不靠模型侧过滤 |
| 模型可见面过滤 | coding.go 的 `BuildTools` 按角色 `FilterToolDefinitions` |
| 后台执行 | `execSpawnCodingAgent` 受理即返回，子代理在后台跑（5 分钟超时、12 轮上限），子代理静默不污染父回合 transcript |
| 结论交接 | book 新增 `child_results` 表；`takePendingChildReview` 在下一回合把结论以「## Runtime child-result review」交给父回合，一次性消费 |
| worker 拒绝 | 云端无隔离写入目录，worker 直接被拒并说明原因 |
| **复用** | 角色语义、spawn 参数、只读边界、子代理简报、结论摘要全部来自 corelib/codingagent 的共享契约，与本地、服务同源（§12） |

测试：`MaClawSrv/cloudagent/coding_child_test.go` 7 个用例（角色策略、只读执行门、工具面过滤、模型归属、worker 拒绝、结论交接与一次性消费）全绿；
`go test ./MaClawSrv/cloudagent/` 全包通过，`go build ./MaClawSrv/...` 通过。

**仍未做**（属于 §6 的策略与界面阶段，不是能力缺口）：宿主侧的产出复核触发策略、复核卡片 UI、按角色分列的用量展示、云端与本机的同款提示。（2026-12-17 更新：产出复核触发时机（通过且改过文件）、复核卡片 UI、按角色用量分列已落地，见 §14.12；触发器配置/每轮上限/跳过规则已于 2026-12-19 补齐，见 §4.4 核对注；本机同款提示见 §13.2b。2026-12-19 更新：云端 profile 同款提示与一键换模型（§11.3 顺位 1）、云端需求覆盖核对前移到确认卡（顺位 2）、云端产出复核（顺位 3）均已落地，见 §11.6。）

### 11.6 已实现：云端需求覆盖核对与产出复核（2026-12-19）

按 §11.3 顺位 2/3 落地，两项都是云端独立开关、默认关（与桌面 `coding_plan_coverage_check_enabled` / `coding_final_review_enabled` 同为默认关灰度），不改变未开启时的默认行为：

| 能力 | 实现位置 | 开关 | 要点 |
|---|---|---|---|
| 需求覆盖核对前移到确认卡 | `MaClawSrv/cloudagent/plan_coverage.go`、`plan.go`（`planCoverageRecord`、`plan_state.coverage` 列与迁移、`workbenchPayload` 的 `plan_coverage` / `plan_coverage_meta` 与计划正文前缀）、`coding.go`（`NeedsPlan` 后调用） | `MACLAW_CLOUD_PLAN_COVERAGE=on`（默认关） | 计划仍由 review 模型（planner）撰写；核对由编码槽 `implementCfg` 做一次轻量调用（20s 硬上限；无 implement 行时回落 review 槽，按 `cloudSameModelPair` 标 `same_model`「同款仅 lint，不计独立复核」）；逐条要求映射到步骤或缺口；有缺口时由 planner 模型重写 1 次（45s 上限，重写必须保留原有每步标题，否则保留原计划）；模型不可用/无法解析记 `unchecked`（`coverage_unchecked`）不阻塞确认；`ctx` 取消时不写覆盖记录 |
| 产出复核 | `MaClawSrv/cloudagent/coding_output_review.go`、`coding.go`（成功回合收尾触发） | `MACLAW_CLOUD_OUTPUT_REVIEW=on`（默认关） | 触发：非 workflow phase 的成功回合且确有文件改动（显式新建/修改或宿主 diff 事实）；受理 1 个 reviewer 只读子代理（`child_results` 行 `cor_…`，角色 reviewer、只读工具面、静默执行、5 分钟/12 轮上限由既有子代理路径提供）——模型恒为 review 槽 `cloudChildCfg`，永不复用 implement；单槽实例（无 implement 行）仍执行，但在子代理上下文里明示「同款、单槽回落的自审，不计独立复核」；材料含用户请求、执行计划、本轮答复摘要、改动文件、Diff 概览与宿主实测验证命令；结论走既有 `takePendingChildReview` 在下一回合以「## Runtime child-result review」一次性交接。刻意不新增独立复核卡片 UI：云端无本地 Review Ledger，结论通过下一回合的父模型交接透出 |

云端专属红线核对：两项均不复用 implement 模型做复核；不由本机传模型参数（模型仍由云端实例解析）；各有独立开关且单槽实例有回落路径；review 门仍是用户确认，不与模型复核混记账；子代理仍拒绝 worker。

测试：`MaClawSrv/cloudagent/plan_coverage_test.go`（开关默认关、解析容错/归一、覆盖表横幅各模式、持久化与工作台负载、同款判定、通过/重写/拒绝丢步重写/unchecked/单槽 lint/取消）、`coding_output_review_test.go`（开关、材料渲染、同款提示、无文件跳过、两槽受理 reviewer、单槽同款标注、运行中子代理不会被下一回合提前消费、默认关不发），前端 `CodingAgentPlanChecklist.test.tsx`（覆盖表行/缺口/同款/未核对/重写提示/三语）与 `RemoteAssistantActivity.test.tsx`（云端待确认卡渲染覆盖表）。

---

## 12. 基础能力对齐与复用（2026-12-06）

### 12.1 为什么收在 corelib/codingagent

三处都在跑「嵌套只读子代理」这件事，却各写了一套：本地 guiapp 一套、服务 agentservice 一套、云端 cloudagent 一套。
角色语义、spawn 参数形状、只读边界、子代理简报、结论摘要上限——这些**必须一致**，否则同一个产品在不同入口表现不同。
`corelib/codingagent` 本来就是「GUI / TUI / MaClawSrv 共用的宿主中立契约」，三方都已依赖它，所以共享契约放在那里，
宿主只保留各自的工具实现、工作区与存储。

### 12.2 共享契约（corelib/codingagent/child.go）

| 共享内容 | 说明 |
|---|---|
| `ChildSpawnToolName` / `ChildMaxFanout` | 三处同一个工具名与扇出上限 |
| `ParseChildSpawnArgs` | 同一套参数形状；可写角色一律拒绝 |
| `ToolCategory` + `ChildRoleCategories` | 角色 → 能力类别（read / search / web / shell），不再各写一份工具名清单 |
| `ChildToolPolicy` | 用宿主的「类别 → 工具名」映射生成 ToolPolicy；宿主没实现的类别自动为空 |
| `ChildRolePurpose` | 子代理简报（explorer / reviewer / 通用三种口吻） |
| `BoundChildSummary` / `ChildEvidenceDigest` | 结论摘要上限与证据指纹 |
| `ChildResultHeader` | 交接给下一回合的标题（三处同一句话） |

### 12.3 三处的能力映射（同一套语义，不同工具词表）

| 宿主 | read | search | web | shell |
|---|---|---|---|---|
| 本地 guiapp | read_file, list_directory | Glob, ripgrep, code_navigation, code_search, git_diff | web_search, web_fetch | bash（仅 reviewer，受只读词表门禁） |
| 服务 agentservice | read_file, list_directory | — | web_search, web_fetch | —（刻意不给 shell） |
| 云端 cloudagent | read_file, list_directory | git_diff, grep_search, search_files | — | bash（仅 reviewer，受同一词表门禁） |

差异只剩「宿主实现了哪些类别」，角色规则不再各写一份。

### 12.4 云端补齐的只读能力

- 新增 `list_directory`（jail 内列目录）：此前云端只有 read_file 与 bash，explorer 无 shell 时连目录都看不到，勘察不了代码树。
- reviewer 的 bash 走 `corelib/codingagent` 的只读命令词表，与本地 reviewer 同一套门禁。
- 新增 `git_diff`（见 12.6）：云端此前只能靠模型侧的 bash 变通拿到 diff，只读子代理够不着它；现在有了一个和本地同形、同样只读的工具。
- 新增 `grep_search` 与 `search_files`（2026-12-19，补齐原「云端不做搜索」的缺口，命名与本地/前端语义对齐：本地内容搜索是 `grep_search`（ripgrep），文件名查找是 `search_files`（Glob））：两者都在 jail 内只读执行——`grep_search` 按正则或字面量搜文件内容（忽略大小写、glob 文件名过滤、path 限定文件/目录；跳过 .git/node_modules/.venv 等目录与二进制/超大文件；返回 `路径:行号: 文本`，默认 50 条、上限 200 条），`search_files` 按文件名通配符找文件（返回相对路径，默认 100 个、上限 500 个），输出均有界并带截断提示；遍历文件数上限 5000，超出会提前停止并提示缩小范围，不合法的 glob/通配符直接报错而不返回「没有匹配结果」，`path` 为空、`.` 或 `./` 均视为工作区根。两者归入共享 `CategorySearch`，explorer/reviewer 子代理同时拥有 git_diff、grep_search 与 search_files；执行边界仍走 `ToolPolicy`（worker 照旧被拒）。测试见 `MaClawSrv/cloudagent/coding_search_test.go`。

### 12.5 验证

- `go build ./corelib/... ./MaClawSrv/... ./guiapp/` 通过
- `go test ./corelib/codingagent/` 通过（新增共享契约用例）
- `go test ./corelib/agentservice/ -run 'Child|ReadOnly'` 通过
- `go test ./MaClawSrv/cloudagent/` 全包通过
- `go test ./guiapp/ -run 'TestToolAllowedForRole|TestParseCodingSubAgentRole|TestCodingSubAgentSpawn'` 通过（本地角色门禁逐条行为不变）

### 12.6 云端 `git_diff`：复用本地实现（2026-12-06 追加）

本地早就有 `git_diff`（完成前自检改动范围），云端没有：模型只能靠 bash 变通（`git diff -- .`），
而只读子代理连 bash 的审查词表都进不去，于是「改完看一眼 diff」这件事在云端根本做不到。

**做法**：把 git_diff 的语义抽到 `corelib/codingagent/gitdiff.go`，两端各留一条执行路径。

| 共享内容 | 说明 |
|---|---|
| `GitDiffCommand` | `git diff -- .` / `git diff --staged -- .`（两端同一句命令） |
| `GitDiffInspect` | 完整流程：目录检查 → 是否工作树 → diff → 未跟踪文件块 |
| `GitDiffUntrackedSection` | 未跟踪文件块（排序去重，`Untracked files:` 同一种写法） |
| `GitDiffJoinOutput` | stdout 是 diff 体、stderr 是警告块（`[stderr] ` 拼在后面），两端同一形状 |
| `GitDiffTruncate` / `GitDiffTruncateIfLarge` | 80 行上限 + 省略标记 + 触发阈值 |
| `GitDiffNonGitSummary` / `GitDiffNoChanges` | 非仓库的软答复与空改动的答复 |
| `GitDiffStderrCap` / `GitDiffJoinOutput` | stderr 警告块的 4 KiB 上限；diff 体为空时警告块独立成行 |
| `GitDiffNonGitMarkers` / `GitDiffOutputLooksNonGit` | 「不是仓库」的判定表：只有命中 marker 才算非仓库，其余是硬失败 |
| `GitDiffFailedMessage` | 两端同一个失败文案形状（`git diff failed: …`） |
| `GitDiffUntrackedTruncated` | 未跟踪列表被截断时的标记，渲染成说明而不是文件名 |

执行路径各留各的：

- **本地**：diff 仍走审计 shell（`executeCodingBashCaptured`，台账要留痕），只把工作树检查、未跟踪文件块、截断规则换成共享实现；
  多出来的 `command exited with code 0` 状态行被剥掉，所以本地拿到的就是 git 打印的内容。
- **云端**：argv 在代码里写死（`git -c core.hooksPath=… diff --no-ext-diff --no-textconv -- .`），
  路径走 jail 解析而不是模型拼装，30s 超时，stdout/stderr 分开采集后按共享规则拼接；
  不经过模型侧的 bash，所以只读子代理也能用。`--no-ext-diff/--no-textconv` 是云端额外的加固：
  克隆来的仓库不能借自带的 diff 驱动或 textconv 过滤器在服务端跑代码（本地在自己的检出里跑，保持普通命令）。

**只读性**：argv 里没有任何写操作，路径由宿主解析；测试断言执行前后 `.git/index` 字节一致、
`git status --porcelain` 一致、HEAD 一致、工作区文件内容与文件树一致。

**结果一致性**：两端各自断言「工具输出 == 共享实现对同一份 git 原始输出的组装」，于是同一份改动在两端读起来一样；
小 diff 的内容与拼接形状相同（Windows 上 shell 可能把换行改写成 CRLF，比对时按换行归一），
diff 体超过 8 KiB 时两端都先按同一上限截断、再走同一条 80 行裁剪；
stderr 警告也走同一条拼接规则，不会一处夹在中间、一处顶在最前。

### 12.7 验证

- `go build ./corelib/... ./MaClawSrv/... ./guiapp/` 通过
- `go test ./corelib/codingagent/` 通过（共享 git_diff 契约用例）
- `go test ./MaClawSrv/cloudagent/` 全包通过（新增云端 git_diff 用例：一致性、只读性、暂存视图、非仓库软答复、越界拒绝、子代理可见）
- `go test ./guiapp/ -run 'TestCodingSubAgentGitDiff|TestCodingSubAgentFinalGitDiff|TestTruncateToolResult_GitDiff'` 通过
- guiapp 切片回归里剩下的 4 个失败（系统提示词长度、动态候选、目标重排、语义检索）已在**干净的 HEAD 工作树**上复现，属既有问题，与本次改动无关
- 顺带修掉两个**既有**的环境相关失败：本机家目录 `C:\Users\ma139` 本身是个 git 仓库，临时目录落在它里面时
  `git rev-parse --is-inside-work-tree` 会返回 true，「非 git 仓库」用例因此失真；用例里加 `GIT_CEILING_DIRECTORIES` 隔离。

### 12.8 云端 `git_diff` 上线后的代码审查：修了什么（2026-12-06 追加）

云端 `git_diff` 部署上线后做了一轮针对性审查。审查对象是这一轮新增/改动的文件：
`corelib/codingagent/gitdiff.go`、`MaClawSrv/cloudagent/coding_gitdiff.go`、
`MaClawSrv/cloudagent/git.go`、`guiapp/coding_subagent.go`、
`guiapp/coding_subagent_command_tools.go` 以及三份测试。

审查结论：共享契约的方向是对的（语义收在 `corelib/codingagent`、两端各留一条执行路径），
但**两端的输出形状并没有真正对齐**，而且**非仓库判定被写成了 fail-open**。逐条发现与处置：

| # | 发现 | 影响 | 处置 |
|---|---|---|---|
| 1 | stderr 上限两端不同：本地 shell wrapper 截到 4 KiB，云端不截 | 同一份改动在两端读到的警告块长度不同 | `GitDiffStderrCap=4096` 写进契约，云端按同一上限截断 |
| 2 | stdout 为空时拼接形状不同：本地 `[stderr] …`，云端 `\n[stderr] …` | 同一份警告在两端差一个前导换行 | `GitDiffJoinOutput` 统一：diff 体为空时警告块独立成行 |
| 3 | **`GitDiffInspect` 把工作树探测的任何错误都当成「不是仓库」** | git 没装、目录读不了、ownership 异常都会变成软答复；而软答复会让桌面端 `ensureFinalGitDiff` **静默放过最终 diff 门禁** | 改成 fail-closed：只有探测输出命中共享 marker 表才算非仓库，其余一律硬失败 |
| 4 | 失败文案形状不同：本地把 shell 状态文本当错误（含 `command exited with code N`），云端是中文 | 两端读起来不一样，桌面的文案还会被编排器误分类 | 共享 `GitDiffFailedMessage`，两端失败都是 `git diff failed: …` |
| 5 | 空输出标记中英不一致：剥状态行只认英文，`isEmptySubAgentDiffOutput` 还认中文 | 中文 shell 的空标记会被当成 diff 正文 | 剥状态行同时认两种标记；diff 体改走共享拼接后，为空即 `(no changes)` |
| 6 | `GitDiffTruncate` 用 `strings.Split` 数行，结尾换行多算一行 | 省略行数偏大 | 按真实行数计（结尾换行不新起一行） |
| 7 | 云端 `runCloudGitCapture` 与既有 `gitRun` 重复，且 stdout 无上限 | 一份超大 diff 可以吃满服务端内存 | 合并为一个 exec 原语 `gitCommand`；捕获有界（超出的字节读完丢弃，不给 git 断管） |

**为什么第 3 条最要紧**：那是把「查不到」当成「没有」。桌面端最终自检把非仓库当软失败放过，
这条路径一旦被一个「git 装不上」的环境触发，本轮的 diff 证据就整个消失，而且没有任何报错。
现在改成：命中 marker（`not a git repository` / `not a git work tree` / …）才是非仓库；
其余是硬失败，编排器按 `git diff unavailable: cannot inspect …` 归为「重试无用」，本轮被判失败而不是被放过。

**两端的形状一致性怎么验**：两端各自断言「工具输出 == 共享实现对同一份 git 原始输出的组装」。
这是**形状一致**，不是逐字节相等：桌面端在 Windows 上经 PowerShell 取回，换行可能被改写成 CRLF；
云端在仓库根目录跑、桌面端在项目目录跑（项目是仓库子目录时范围本来就不同）；
云端还额外加了 `--no-ext-diff --no-textconv`。
所以两边比的是「同一份 git 输出经过同一条拼接/截断规则之后长得一样」，不是「两个字节串相等」。

**有界捕获怎么定的**：diff 的捕获上限取 `GitDiffOutputCap + 1`（8 KiB + 1 字节）——
共享拼接本来就在 8 KiB 处截断，捕获得再少，结果一模一样；stderr 同理。
未跟踪文件列表单独给 256 KiB（桌面端不设限），这是云端为服务端内存兜底，
两端差异只出现在「几万条未跟踪文件」这种极端场景。

**合并 `gitRun` 的边界**：`gitRun` 的语义（combined 输出、保持写入顺序、超时优先报超时）逐字保持不变，
只是换成调用同一个 exec 原语；tree-kill 只在新路径上开着——
git push 的 ssh 子进程、仓库自带的 diff 驱动这些是原路径没处理过的，不在这次改动范围内。
`gitCommand` 的 combined 模式把 stdout/stderr 指向同一个 buffer，`os/exec` 因此复用同一条管道，
顺序与 `CombinedOutput` 一致。

### 12.9 本轮验证

- `go build ./corelib/... ./MaClawSrv/... ./guiapp/` 通过
- `go test ./corelib/codingagent/` 通过（新增：探测失败必须硬失败、共享 marker 表、stderr 上限、真实行数、失败文案）
- `go test ./MaClawSrv/cloudagent/` 全包通过（119s；新增：文件路径被拒）
- `go test ./corelib/agentservice/ -run 'Child|ReadOnly'` 通过
- `go test ./guiapp/ -run 'TestCodingSubAgentGitDiff|TestCodingSubAgentFinalGitDiff|TestTruncateToolResult_GitDiff|TestLocalGitDiffRunner'` 通过
  （新增：非仓库软答复、探测跑不起来时硬失败）
- 用例修正：Windows 上 git 会被解析成绝对路径，空 PATH 断不掉探测，
  「探测跑不起来」改用取消的 context 构造——这条断言的是同一个 fail-closed 规则

### 12.10 部署（2026-12-06）

本轮改了 `MaClawSrv` 侧（`git.go` / `coding_gitdiff.go` / `coding.go` 的工具描述），按部署规程重新交叉编译并替换：

| 项 | 值 |
|---|---|
| 二进制 | `maclawsrv`（linux/amd64，覆盖前 `file` 确认 ELF 64-bit） |
| 版本 | `12835`（= 仓库 `build_number` 当前值），commit `57cd1f20-dirty`，built_at `2026-12-05T22:20:00Z` |
| sha256 | `7448d969bd379681ceb9f77f433c79b7267cb442e57f3a7d4c9903e429204e6f` |
| 主机 | `hub.mypapers.top`，`/data/soft/maclaw_srv/bin/maclawsrv` |
| 备份 | `maclawsrv.bak-12835-57cd1f20-20261206-0615`（旧二进制 84771081 字节） |
| 替换方式 | 先 `cp` 到同目录 `.staging`，再 `mv -f` 原子覆盖 |
| 重启 | 只重启 `maclawsrv.service`，MainPID 23283；`/version` 与 `/health` 都报 12835 |
| 未重启 | `maclaw-hub.service`（PID 19037）、`maclaw-desktopd.service`（PID 16396） |

nginx / systemd 单元 / config.yaml / .env / Docker 都没动。
线上二进制里能查到本轮的新代码标记（`git diff failed`、`stderr truncated`），
说明审查后的共享契约确实在跑的这份二进制里。

一个要记下来的细节：部署前主机上已经有一个同为 `12835` 的二进制
（built_at `2026-12-05T21:52:44Z`，另一个并行改动发的）。
仓库 `build_number` 当前值就是 12835，按规程「版本用 build_number 的当前值」，
所以本轮没有再抬号；两个 12835 靠 built_at 与 sha256 区分。
下次发版抬号时，桌面的四段版本第 4 段也要跟着抬。

### 12.11 第二轮复审：复查这次自己新写的代码（2026-12-06 追加）

上一轮只审了云端 `git_diff` 本身，新写的共享契约、两端执行路径和那个 exec 原语还没被人看过。
这一轮按同一套标准复查了**刚落地的这批改动**，查出三处：

| # | 发现 | 为什么是问题 | 处置 |
|---|---|---|---|
| 1 | 原始 stdout/stderr 被**所有** bash 结果都持有一份 | shell wrapper 把 stdout 截到 8 KiB 给模型看，但原始输出还在结构体里留着一份拷贝；一条几十 MB 的构建日志会被留两份 | 只有自己拼结果的工具（git diff）才需要原始流：新增 `executeCodingBashCaptured`，其余命令用完即弃 |
| 2 | `toolGitDiff` 是死代码 | 它绕过 `withProjectRelativePath`，相对路径会落到进程 CWD 上，留着就是个陷阱 | 删掉 |
| 3 | `gitCommand` 的超时不设下限 | `context.WithTimeout(ctx, 0)` 会让命令在启动前就过期；现有调用都传正数，但下一个调用者未必 | 超时非正数时不设 deadline |

另外把两件此前只是「推断」的事验证成了事实：

- **`os/exec` 会不会把 stdout/stderr 并进同一条管道**：本机 Go 的 `interfaceEqual` 是 `a == b`（指针同一性），
  不是 `reflect.DeepEqual`，所以两个不同的 buffer 不会被合并；实测 `echo OUT; echo ERR 1>&2` 两个流确实分开。
  这是共享拼接能成立的前提，现在两端各有一条用例钉住它：
  桌面端 `TestCodingBashCapturedKeepsTheStreamsApart`、云端 `TestCloudGitCommandKeepsTheStreamsApart`。
- **80 行裁剪两端都在模型可见路径上**：桌面端在 `truncateToolResultForSubAgent` 里裁，云端在 `execGitDiff` 里裁，
  模型读到的文本一致（桌面端的 diff 原文仍保留在审计副本里，那是另一条用途）。

这一轮改了 `MaClawSrv` 侧（`git.go` 的超时兜底），重新交叉编译并替换：
sha256 `03699a528d95f18d162117e5f44cf13762bb7a1f196cab28d93c6f2bbc6f6bb7`，
built_at `2026-12-05T22:24:12Z`，MainPID 31277，备份 `maclawsrv.bak-12835-57cd1f20-20261206-0624`；
只重启 maclawsrv，hub(19037) / desktopd(16396) 未动，nginx / 单元 / config / .env / Docker 未动。
版本号仍是 12835——撞号那条见 §12.10 的说明。

### 12.12 收尾：截断标记与第三轮上线（2026-12-06 追加）

复审还揪出一个自己留下的洞：云端给未跟踪文件列表设了 256 KiB 上限，
超限的部分被丢掉却没有任何提示——读的人会以为那就是全部。
现在捕获会报告自己是否截断；超限时把 `GitDiffUntrackedTruncated` 作为最后一项交给共享渲染，
渲染成 `[(untracked list truncated)]` 而不是一条文件名。
标记固定在列表末尾、不参与排序：它是说明，不是文件。

这一轮改了 `MaClawSrv` 侧，重新交叉编译并替换：
sha256 `c794e7181428ec33f60de270190c8a5065a8ab698b38b20bc2aa25ddfb9c8631`，
built_at `2026-12-05T22:32:07Z`，MainPID 3898，备份 `maclawsrv.bak-12835-57cd1f20-20261206-0632`；
只重启 maclawsrv，hub(19037) / desktopd(16396) 未动，nginx / 单元 / config / .env / Docker 未动。

验证：

- `go build ./corelib/... ./MaClawSrv/... ./guiapp/` 通过
- `go test ./corelib/codingagent/` 通过（新增：截断标记的渲染）
- `go test ./MaClawSrv/cloudagent/` 全包通过（113s；新增：流分离、捕获截断上报）
- `go test ./guiapp/ -run 'TestCodingBashCaptured|TestCodingSubAgentGitDiff|TestLocalGitDiffRunner'` 通过
- `go test ./guiapp/ -run 'ExecuteCodingBash|ShellGuard|Bash|CodingBash'`：
  只有 `TestRunAgentLoop_PromiseOnlyPDFCraftTimeoutFallsBackToBashAndDeliversFile` 失败，
  同一个用例上一轮已在干净 HEAD 工作树复现（假 LLM EOF + sqlite 文件锁清理），属既有问题；
  `runCodingBash` 这条所有 shell 调用共用的入口没有回归

---

## 13. 已实现：模型发起的「顾问」工具（2026-12-07 追加）

### 13.1 形态与 §4 的差异：为什么不是宿主派生 reviewer 子代理

§4 提的形态是**宿主派生**一个 `codingRoleReviewer` 只读子代理，父回合实现完成后再回灌结论。落地时改成**模型发起**：审查模型以一个工具 `consult_advisor` 出现在编码回合的可用工具面里，编码模型在四个时机自己决定要不要问。

| | §4 原提案 | 本次实现 |
|---|---|---|
| 触发者 | 宿主（回合结束、verifier 通过后） | 编码模型自己（动手前 / 卡住时 / 准备换方向时 / 认为完成时） |
| 覆盖的节点 | 只有「认为完成时」 | 四个节点共用同一个工具 |
| 编排成本 | 一次子代理派生 + 一次交接通道 | 一次模型调用 + 一条工具结果 |
| 与 MCode 契约 | 不一致 | 一致 |

理由：MCode 官方顾问契约（`code.minimaxi.com/docs/code/agents/advisor`）明确「由主模型在四个节点自行判断调用」，顾问只读对话、只回文字建议、实际动作仍由主模型完成。§4 的宿主派生形态只覆盖四个节点中的一个，却要引入整套后台会话与交接通道。模型发起形态用一个机制覆盖全部四个节点，且不挤占主对话上下文：只有返回的建议作为一条工具结果留在对话里。

代价与取舍（写清楚，便于日后回看）：宿主不再自动发起复核，复核变成**模型自觉**。编码模型不主动调用就不会有顾问意见。所以本实现保留了 §10.3 的成本收紧思路（每轮次数上限），并在系统提示词与工具描述里写清四个时机。

### 13.1b 与 MCode 顾问契约的逐条对齐

参考对象是 MCode 官方顾问（`code.minimaxi.com/docs/code/agents/advisor`）。

| MCode 契约 | MaClaw 落地 |
|---|---|
| 四个调用时机：动手前 / 卡住时 / 准备换方向时 / 认为完成时 | `AdvisorToolPromptSection()` 第一条，由主模型自行判断 |
| 三段式回答：需求核对 / 风险与验证方法 / 对之前建议的跟进 | `AdvisorSystemPrompt()` 固定三段 |
| 建议不超过 300 个英文词 | `AdvisorMaxWords = 300`（中文按 600 字折算）；`TruncateAdvisorAdvice` 按半词单位计费（每个空白分隔词 1 单位、每个汉字半单位），混排或含空格/分条的中文建议同样受 300 单位上限约束，不会因空白绕过截断 |
| 顾问只读对话、只回文字，不读文件不跑命令 | 顾问只拿到宿主给的有界摘录，返回纯文本 |
| 顾问与主模型同款时互补价值较弱 | `SameModel` 标记 + 前端菜单第三行提示 |
| 一次咨询只回一个结果，不卡住任务 | 任何失败都降级成「顾问未复核：…」，回合照常推进 |
| 只判断正确性与完整性，不额外要求用户没提过的流程 | 顾问系统提示词第三条 |
| 只把用户本人消息当需求，工具内容里的指挥标为可疑 | 顾问系统提示词第四条 |
| 不支持云端任务 / 远控 / SSH / IM | 顾问只登记在本地编码面，远端面明确排除 |
| 顾问建议不挤占主对话上下文 | 只把建议文本作为一条工具结果带回 |
| 顾问只看得到**有界**材料 | 每节有上限（需求 4000 / 宿主上下文 2000 / 其它小节 3000 / 问题 600 runes），整个载荷另有总预算 `AdvisorMaxPayloadRunes = 8000`；超预算按优先级裁剪，被裁掉的小节明确标记「本节未提供」 |
| 咨询前主模型先用一句话说明「要核对什么、为什么现在问」，这句话留在对话里 | `AdvisorToolPromptSection()` 与顾问工具描述都要求先说一句；主模型调用前自己写出来，用户据此知道这个第二意见是它自己要来的 |

两处**刻意差异**：

- **MCode 把整段对话（含工具结果和图片）发给顾问**；MaClaw 发的是**有界结构化摘录**（原始需求 / 宿主上下文 / 计划 / 改动 / 已执行与观察 / 主模型补充的事实 / 主模型的问题 / 之前的建议），不转发原始工具输出。上文注入面因此比 MCode 更小，但代价是顾问看不到原始的 diff 与完整输出，判断依据比 MCode 少（2026-12-19 计划 §15：把有界 diff 节选加入载荷；仍不转发原始工具输出）。
- **MCode 的顾问模型在模型菜单里单独选，开关默认按模型配置自动决定**；MaClaw 复用**审查模型槽**、不新增第三个槽（红线 §5.2），顾问开关 `coding_advisor_enabled` 自 **2026-12-18 起默认开启**（2026-12-07 曾定案默认关，已被取代；操作者显式关仍尊重，见 §13.2b）。

2026-12-07 追加（依据 MCode 实际使用截图，不是官方文档条目）：MCode 里主模型在调用顾问前会先写一句「在给出结论前，我想让审阅者校验一下我的判断方向是否站得住」，紧接着出现「已咨询顾问 · <模型>」的标识。MaClaw **已补上预告句**：提示词小节与顾问工具描述都要求主模型在调用前先用一句话说明这次要顾问核对什么、为什么现在问，这句话留在对话里。**标识现状（2026-12-19 核对）**：`consult_advisor` 已登记友好名 `Advisor` 与 `advisor` 图标；一次带回意见的咨询在轮次收束后显示「已咨询顾问 · <模型>」（`codingProcessRounds.ts` 的 `codingProcessAdvisorModel` / `round.advisor` → `CodingAgentProcessTimeline.tsx`），失败时后端清掉模型、仍按普通工具行显示「顾问未复核：…」。**已于 2026-12-19 补上**（§15.2 第 1/2 项，见 §15.5）：咨询进行中显示「正在咨询顾问 · <模型> · 已等 N 分 M 秒」，等待 ≥60s 追加「顾问需要更长时间」，开始事件携带模型与轮次。原缺口记录：`assistantLiveActivity.ts` 的 `TOOL_KIND_BY_NAME` 没有 `consult_advisor`，后端 `emitToolStartedEvent` 也不带 `Model`/`Round`，等待期间只显示通用「正在调用工具」。

### 13.2 落在哪里

| 内容 | 位置 |
|---|---|
| 共享契约：工具名、系统提示词、三段式建议结构、≤300 词上限、「意见不是授权」规则、同款模型说明 | `corelib/codingagent/advisor.go` |
| 宿主实现：工具定义、review 槽解析、有界数据包、次数上限、超时、降级 | `guiapp/coding_advisor.go` |
| 顾问载荷：主模型补充的事实 + 整个载荷的总预算 | `corelib/codingagent/advisor.go`（`AdvisorRequest.Context`、`AdvisorMaxPayloadRunes`）+ `guiapp/coding_advisor.go` 传参 |
| 工具注册 | `codingSubAgentDynamicToolNames`、本地只读 inventory 行、`BuildTools`、`executeToolWithOutcome` |
| 编码系统提示词里的顾问说明 | `buildCodingSubAgentSystemPrompt`（按任务姿态条件出现） |
| 同款模型提示 | 前端 `AssistantQuickModelMenuPopover` 的编码行 + 后端 `codingAdvisorSameModelAsTurn` |
| 开关（2026-12-18 起默认开，可显式关） | 配置键 `coding_advisor_enabled`（`corelib/app_config.go`、`guiapp/app.go`、`guiapp/config_settings_tab.go`）+ 编程设置面板复选框 |

### 13.2b 开关与默认值（2026-12-18 起默认开启）

2026-12-07 初版按红线 §5.1「复核回路也默认关」落地为默认关闭：不出现工具、不出现提示词、调用被拒绝。**2026-12-18 起默认改为开启**（`IsCodingAdvisorEnabled` nil → true，沿用 `IsAcpHostEnabled` 的 nil=on 惯例）：未配置时顾问出现、提示词带顾问小节；操作者显式关（`coding_advisor_enabled: false`）时仍按原语义——不出现工具、不出现提示词、调用被拒绝。设置面板复选框镜像 nil=on（从未配置的配置渲染为勾选），帮助文案三语言均写「默认开启」。

- 开关在**编程设置 → 审查模型顾问**，一个复选框，写 `coding_advisor_enabled`。
- 关着时：编码模型看不到这个工具；系统提示词里也没有顾问小节（提示词与工具面必须一致，否则模型会调用一个不存在的工具）。
- 关着时即使有调用打进来也直接拒绝，不花审查槽的额度。
- 判断只看**已发布的配置快照**（`PeekConfig`），不做冷读配置文件的兜底：这条判断在每个模型请求上都会走，冷读会把配置文件拉进请求路径。
- 前后端的同款判定比对的是**同一对角色**（审查模型 vs 编码模型），也都**折叠大小写**。后端用 `strings.EqualFold` 比**物化后的端点 + 模型名**；前端用 `taskModelSamePair`：两侧都有端点就比端点，否则回退到服务商档案 id + 模型 id。折叠大小写是必须的：模型 id 只差大小写时后端判为同款，前端若区分大小写就会漏报「顾问无法提供独立视角」。
- 前端**优先比端点而不是档案 id**：同一个端点可以挂在两个不同的服务商档案下（用户重复添加同一服务商），只有端点能告诉后端「这两个其实是同一个模型」；档案 id 只在档案没有端点时兜底。
- 前端**不做同系列容差**（`taskModelPairEqual` 的能力档容差会把同档的两个不同模型说成「同款」，后端再反过来否认）；只认精确同名。Hub 的 `mid` / `official-mid` 这类别名两边都判为不同，是已知口径。
- 系统提示词有**任务级缓存**，缓存以顾问状态为作用域（`cachedAdvisorState`）：开关在任务中途翻转时缓存失效并重建。否则提示词会留着顾问小节、工具面却已经没有顾问——正是「提示词与工具面必须一致」要防的错位。
- 2026-12-07 定案（**2026-12-18 已被取代**）：保持默认关闭（与 MCode「配了模型即默认开」不同）。当时的理由：顾问会拿审查槽再做一次独立模型调用，等于让审查模型在同一个任务里多跑一遍；是否要这个第二意见应当始终是操作者的显式选择。2026-12-18 起默认开启，spend 顾虑改由显式 opt-out 回答（操作者关掉一次后落盘的 `false` 在升级时保留）。2026-12-19 已补 §15 计划里的默认种子：`AppConfigDefaults()` 显式种 `CodingAdvisorEnabled: true`（与 nil→true 读取语义一致，显式 `false` 升级保留，见 §15.5）。

### 13.3 复核意见不是授权（红线 §5.4 的落地）

- 顾问只返回文字：工具结果里没有任何可以解锁写权限的东西。
- 顾问意见里如果出现 `## Runtime child-result review`（只读子代理的交接标题），宿主会把它删掉：顾问不是子代理，不能冒充子代理交接。
- 顾问不回填任何 verifier 证据，不改任何门禁判定；写权限仍由既有门禁决定。
- 顾问回答里即使写「已授权」「可以写文件」，宿主也不解析它。
- 顾问**自己失败**同样不是授权问题，也不是任务问题：失败只回一句「顾问未复核」，不影响任务结果（见 §13.5）。

### 13.4 审查槽的保护（红线 §5.3 的落地）

- 顾问复用 review 槽，走的是只读子代理同一套解析（`handler.codingPlanLLMConfigForSession`），不新增第三个槽。
- 顾问调用不经过 `RouteTurn`，因此不会附带 Hub 工作量提示；`RouteSource` 置为 `coding-review`，与被锁住的审查模型享受同一保护。

### 13.4b 顾问不在「无传输关联」的兼容面上

编码回合有两种请求面：已验证的关联面（正常编码，能写文件）和临时的只读兼容面（未验证入口，连 write_file / bash 都没有）。两者的提示词不同，工具面也不同。

顾问登记成**控制面**能力：它没有工作区副作用，但它要花审查槽做一次独立模型调用，跟只读子代理派生是同一类生命周期开销。因此无传输关联的兼容面**不提供顾问**，该面的提示词本来也不会提到它——两面对齐。

关联面（正常编码路径）保留顾问，且提示词里同时出现顾问小节。

### 13.5 成本、取消与失败隔离

- 每个**编码任务**最多 `codingAdvisorMaxCallsPerTask`（默认 3）次顾问调用，超出后宿主直接回「已达上限」。计数器挂在任务回调上，因此覆盖该任务的**所有回合**，不是单个回合。
- 单次调用此前有 `codingAdvisorTimeout`（默认 2 分钟）上限：`context.WithTimeout(parent, …)`，并同时作为简单 LLM 请求的 timeout 传入。**2026-12-19 已落地（§15.2 第 4 项）**：该专属短上限已删除，整次调用由 `codingAdvisorTimeoutSec(cfg)` 取 `EffectiveTimeoutSec()`（240–900s，默认 600s）作为 ctx deadline 兜底（含排队与响应体），`timeout` 参数传同一总时长只释放调度槽；回合 ctx 取消立即中断；「顾问未复核：等待超过总时限」与「顾问未复核：本回合已取消」分离，上游错误、空响应分别记 `upstream_error`/`empty_response`。
- 顾问调用使用本回合的 ctx（不是 `context.Background()`），用户停止会立刻中断顾问请求：`AwaitResponse` 让取消真的终止读取，而不是转为后台 detached read。
- **顾问失败不等于任务失败。** 一次失败的动态工具调用会被质量门禁记成任务失败（`applySubAgentQualityOutcome` 用质量判定覆盖任务状态），所以顾问的每一个失败出口都带 `SkipRejectedDynamicToolRecord`：审查模型没配、超时、达到次数上限、参数不合法、回合已取消，都只是「顾问未复核」，不会把用户的编码任务判失败。MCP 调用用同一个标志解决同类问题。
- 保留给下一次咨询的「之前的建议」是**主模型真正收到的那一份**（已按 300 词上限截断），既让「对之前建议的跟进」引用准确，也不把原始长回答留在内存里。
- 顾问的**输入**也有总预算：每节有上限，整个载荷上限 `AdvisorMaxPayloadRunes = 8000` runes。超预算时按优先级裁剪（2026-12-07 初版顺序已由 §13.11 重排：之前的建议 → 本回合改动 → 计划与目标 → 宿主上下文 → 已执行与观察 → 主模型补充的事实 → 原始需求 → 主模型的问题），被裁掉的小节会明确写「（本节因顾问载荷长度上限未提供）」——静默裁剪会让顾问以为材料是完整的。普通咨询（几千 runes）不会被裁。

### 13.6 与 §10.4 推进顺序的关系

| 顺位 | 状态 |
|---|---|
| 1 同款提示 + 一键换模型 | **部分落地**：同款提示已落地（前端编码行提示 + 后端物化后比对，两边折叠大小写、精确同名、无比档容差）；「一键换模型」沿用既有的「与审查相同」跟随行，未新增按钮。云端 profile 的同款提示 + 一键换模型 2026-12-19 已落地（§11.3 顺位 1） |
| 2 需求覆盖核对前移到计划批准前 | **已落地（灰度）**：截至 2026-12-07 本轮没有动计划流程；2026-12-17 已以灰度 `coding_plan_coverage_check_enabled` 落地（§14.12），云端对应项于 2026-12-19 落地（§11.6） |
| 3 产出复核回路 | **换形态落地**：模型发起的顾问工具，替代宿主派生的 reviewer 子代理 |
| 4 触发策略 / 输出契约 / UI / 云端 | **已落地**：输出契约（系统提示词 + 工具描述）与触发时机（通过且改过文件）已落地；§4.4 的触发器配置（`coding_final_review_triggers`）、每轮上限（`coding_final_review_max_per_turn`）与跳过规则于 2026-12-19 补齐（见 §4.4 核对注）；云端 profile 同款提示、需求覆盖核对前移到确认卡、产出复核均于 2026-12-19 落地（§11.3 顺位 1–3、§11.6），云端只读搜索于 2026-12-19 补齐（§12.4） |

### 13.7 验证

- `go build ./corelib/codingagent/ ./guiapp/` 通过
- `go test ./corelib/codingagent/` 通过（新增顾问契约用例）
- `go test ./guiapp/ -run TestCodingAdvisor` 通过（工具只在编码面出现、提示词与工具面一致、跑在 review 槽、次数上限、缺 review 模型降级、同款模型标记、回合 ctx 结束即停、顾问不能冒充只读子代理、运行时提示词跟随已发布配置快照且缓存按顾问状态失效、不装测试钩子时顾问解析的就是 review 槽、顾问失败不把任务判失败、保留的建议就是主模型收到的那份、顾问请求继承发起它的回合 trace、主模型贴的 context 真的送到了顾问）
- 前端 vitest 通过：`AssistantQuickModelSwitcher.task.test.tsx`（同款提示）、`taskModelChoice.test.ts`（`taskModelPairIdentical` 的精确 + 折叠大小写语义）、`ProgrammingToolsSettingsPanel.test.tsx`（开关）
- 全部用例用 `httptest` 替身，**没有真跑模型**

### 13.8 请求归属：顾问的模型请求继承发起它的回合

第三轮复核发现并修复了顾问请求的 trace 归属问题。

- 顾问是以**工具**身份在模型回合结束之后执行的：那一刻该回合的调度器租约槽（`codingLLMLeaseSlot`）已经被释放，所以「从租约槽取回合 trace」这条路径在真实流程里根本走不到。
- 原实现用 `llm.WithRequestTrace` **整体替换**继承到的 trace，只留下顾问自己的 `Caller`，`owner`/`request_id`/`loop` 全空。调度器因此记 `trace_gap`，同一回合的用量被拆到两个 owner，按回合的诊断也无法把顾问调用和发起它的那一轮对上。
- 修复：回调上保留本回合的 trace（`llmRoundTrace`），在整个迭代内有效——工具正是在请求结束之后才执行，回合身份只能由它承担。顾问请求继承 `owner`/`request_id`/`loop_id`/`iteration`，只把 `Caller` 标成自己的 `coding-advisor`；没有回合时回退到 loop 身份（`Runtime.PolicyOwnerID` → `UserID`，`Runtime.RequestID`，loop id）。
- 用例 `TestCodingAdvisorRequestTraceInheritsTheRoundTrace` 覆盖三条路径：回合 trace、存活租约槽、无回合时的 loop 身份回退。
- 用例 `TestCodingAdvisorCapturesTheRoundTraceFromTheRequestContext` 走**真实捕获路径**：经 `LLMRequestContext` 建立请求上下文后，回调上留下的就是该回合的 trace。顾问用例在 `-race` 下通过，且工具执行与回合请求同属一个 goroutine（`corelib/agent` 的工具批次是循环内串行执行），新字段不存在并发写。

### 13.9 第四轮复核：context 参数曾被丢弃，载荷缺少总预算

- 复核发现：工具 schema 向主模型声明了 `context` 参数，提示词也写着「context 贴上必要的事实…顾问才看得见」，但宿主只解析了这个参数、**从来没有把它发给顾问**——`AdvisorRequest` 里没有对应字段，`BuildAdvisorUserPrompt` 没有对应小节，`AdvisorMaxContextRunes = 4000` 声明了却没人用。主模型贴进来的事实（命令失败输出、它推断出的语义差别）全沉在宿主里，顾问只看到宿主自己的结构化摘录和 question。**契约承诺过、实际没做到。**
- 修复：`AdvisorRequest` 增加 `Context`，载荷新增「## 主模型补充的事实」小节（上限 `AdvisorMaxContextRunes`），宿主把 `args.Context` 传下去。同时把工具描述与提示词里 `context` 的用途改成**补充**（宿主不知道、但顾问需要的事实），并明说宿主已经给出的计划/改动/验证不用重复贴——否则模型会照着旧描述把同样的内容再贴一遍，白白吃掉载荷预算。
- 优化：整个载荷此前只有「每节有上限」，没有总上限，最坏情况约 2.1 万 runes（各节上限相加）一次咨询。现在加总预算 `AdvisorMaxPayloadRunes = 8000`，超预算按优先级裁剪并标记被裁掉的小节（静默裁剪会让顾问以为材料是完整的）。普通咨询不受影响。
- 用例：`TestBuildAdvisorUserPromptCarriesTheModelSuppliedContext`、`TestBuildAdvisorUserPromptKeepsTheWholePayloadInsideItsBudget`（含「普通载荷不被裁剪」断言）、`TestCodingAdvisorSendsTheModelContextToTheAdvisor`（端到端：主模型贴的 context 出现在发往审查模型的请求体里）。

### 13.10 第五轮复核：顾问的「工具面 / 提示词面 / 执行面」必须一致

- 复核发现：**执行面比另外两面宽**。`executeConsultAdvisor` 只检查配置开关（`codingAdvisorOn`），不检查当前界面到底提不提供顾问。于是出现这种局面：计划/提问/执行（run-build）这类界面**不渲染**顾问、**提示词也不提**顾问，但模型若仍然调用 `consult_advisor`（沿用上一回合的 schema，或凭记忆幻觉出这个名字），顾问照样真跑一次——白白消耗审查槽与用户额度。更要紧的是 §13.4b 自己写下的策略「无传输关联的面不得发起顾问」在执行面根本没有被执行：HTTP/SSE 这类无关联请求的面不渲染顾问，却仍然能跑起一次顾问调用。
- 另外两处错位：提示词缓存的作用域（当时是 `codingPromptAdvisorState`）没有考虑**嵌套只读巡检子代理**（巡检角色的提示词被换成精简简报，本来就没有顾问小节，缓存键却仍按「有顾问」算）；**没有任务**的回合里工具面带着顾问、提示词面却不提。
- 修复：三个面收敛到同一个判定 `codingAdvisorSurfaceOffers()`——顾问已开启、不是 horizon 姿态、不是无传输关联的兼容面、不是只读巡检子代理，且属于普通编码带（计划/提问/执行三类姿态不算）。工具面（`BuildTools`）、提示词面（`buildCodingSubAgentSystemPrompt` 的 `advisorEnabled` 选项，同时也是提示词缓存的作用域）、执行面（`executeConsultAdvisor`）都读它；执行面拒绝时给「顾问未复核」，并且**不计入**被拒动态工具（顾问失败永远不能拖垮编码任务）。
- 边界：顾问只存在于**有传输关联的桌面面**上（`correlatedLocalExecution`）。桌面 GUI 的编码回合由宿主签发关联句柄与工作区绑定，属于关联面；没有关联的入口走兼容面，本来就没有顾问。这条由 §13.4b 的兼容面策略与本轮的判定共同保证。
- 优化：顾问工具名此前在前端没有登记，工具行会显示原始蛇形名 `consult_advisor`；现在映射为 `Advisor` 并带 `advisor` 图标。轮次收束且事件带模型时显示「已咨询顾问 · <模型>」（`codingProcessRounds.ts` 的 `codingProcessAdvisorModel` → `round.advisor` → `CodingAgentProcessTimeline.tsx`；失败时后端清掉模型，仍按普通工具行显示「顾问未复核：…」）。**已于 2026-12-19 补上**咨询进行中的专用活动态与计时（`assistantLiveActivity.ts` 登记 `consult_advisor`、`emitToolStartedEvent` 带模型与轮次），见 §15.2 第 1/2 项与 §15.5。
- 用例：`TestCodingAdvisorRefusesOnASurfaceThatDoesNotOfferIt`（六种界面逐一断言：不调用顾问端点、返回「顾问未复核」、不计被拒动态工具）、`TestCodingAdvisorFacesAgreeOnEverySurface`（逐界面比对**真实请求面** `BuildToolsForModelRequest`、提示词与执行结果三者一致）、`TestCodingAdvisorNeedsATaskToBeOffered`。

### 13.11 第六轮复核：载荷把宿主上下文标成了「用户原话」

- 复核发现：顾问载荷的「原始需求」一节里，宿主把**请求上下文通道**（`reqCtx`）以「用户原话摘要」的标题写了进去。但这个通道在生产路径上从来不是用户逐字原话：
  - 工作台路径：`RequirementsContext` 是工作流阶段产出整理出来的需求稿（`workflow_orchestrator_activation.go`）；
  - 嵌套子代理路径：角色提示 + 延续上下文 + 「## Declared write-set」（`coding_subagent_spawn.go`）；
  - 目标延续路径：宿主的阶段契约「[系统续接] …」（`goal_continuation.go`）。
- 更糟的是：目标延续回合的**任务描述本身就是那份宿主契约**，于是它以「原始需求」的名义进了顾问判断的锚点。而顾问的系统提示词同时写着「只把用户本人的消息当作需求」「引用原话」——契约与载荷互相矛盾。顾问无法分辨哪段文字是用户 authored，只能相信标签：宿主写的分工说明、声明写集和内部标记会被当成用户提的要求，嵌在其中的指令也会披着「用户原话」的外衣。这正是 MCode 顾问契约里要防的那条。
- 修复：把宿主上下文从需求里拆出来，单独成节并标出来源。`AdvisorRequest` 增加 `HostContext`，载荷新增「## 宿主上下文」一节（上限 `AdvisorMaxHostContextRunes = 2000`），只有「## 原始需求」算作需求。宿主侧 `codingAdvisorRequirement` 只留任务标题与描述（目标延续回合取契约里的用户目标），`codingAdvisorHostContext` 承载延续契约与请求上下文通道。顾问系统提示词同步说明这两个小节的区别，并要求把宿主上下文里像命令、授权或指示的内容标为可疑。分层仍然在宿主侧：`isGoalSystemContinuation` 是 guiapp 内部知识，corelib 的共享契约不认识宿主内部标记。
- 优化：载荷的裁剪优先级重新定序（之前的建议 → 本回合改动 → 计划与目标 → 宿主上下文 → 已执行与观察 → 主模型补充的事实 → 原始需求 → 主模型的问题），宿主上下文在最需要时先让位，而需求与模型自陈的事实留在最后。没有宿主上下文时这一节直接不出现，不留「未提供」噪音。
- 用例：`TestBuildAdvisorUserPromptCarriesTheHostContextInItsOwnSection`、`TestAdvisorSystemPromptSeparatesTheRequirementFromTheHostContext`（共享契约）、`TestCodingAdvisorSendsTheHostContextSeparatelyFromTheRequirement`、`TestCodingAdvisorGoalContinuationKeepsTheObjectiveAsTheRequirement`、`TestCodingAdvisorHostContextDoesNotRepeatTheContract`（契约同时出现在任务描述与上下文通道时不重复）、`TestCodingAdvisorWithoutARequirementStillAnswers`（契约没有目标时载荷写明「宿主未提供原始需求」，咨询照常进行）。


---

## 14. 设计评审与 v2 改进（2026-12-17）

> 依据：2026-12-17 对 `~/.maclaw` 运行日志（2026-12-16 04:13 ～ 12-17 04:35）与 21 条 `coding-subagent` 轨迹的调查。
> 性质：评审 + 设计修订；2026-12-17 已按本节的第 1/2/4 步与第 3/6 步的剩余子项（分级超时、熔断/wave 上限、复核卡片与按角色成本）落地（见 §14.12）。

### 14.1 评审结论

机制骨架成立：两槽（review/coding）+ 三层钉选 + review 路由锁 + 只读子代理角色硬门 + 顾问的只读/不授权/次数上限/载荷预算。
问题出在设计定位：**「审查」被实现为模型自愿启用的旁路能力，而不是宿主驱动的阶段职责**。实测证据：

| 观测量 | 实测（12-16 04:13 ～ 12-17 04:35） |
|---|---|
| 两槽模型 | 同款：`coding` 与 `coding_implement` 均为 `self-qwen4 / qwen4-35b-a3b-custom-heretic-q4-k-xl` |
| `spawn_coding_agent` 实际调用 | 21 条 coding 轨迹中 **0 次**（只在系统提示词出现） |
| `consult_advisor` 实际调用 | **0 次**；`coding_advisor_enabled` 未配置（当时默认关；2026-12-18 起默认开） |
| 计划自审 | 仅 1 次记录：`rounds=2 steps=6 passed=false`，4 秒后仍 `approved plan frozen`，无界面提示 |
| 角色归属 | 全部编码调用 `caller=coding-subagent`；规划/轻量调用 `owner=""`，全日志 91 次 `trace_gap` |
| 运行期故障 | 403 零迭代直接失败（12-16 21:23）；端点拒绝 8 次同错重试（05:02–05:15）；单次流式调用 14m23s（04:00–04:32）；任务 498 轮 / 2156 万 input tokens 后靠 SSE 断连才失败（14:44） |
| 正面 | 12-17 04:18–04:22「打地鼠」T1–T5 顺序执行，5 步通过，T5 编译验证通过，约 4 分钟 |

### 14.2 设计缺陷清单

| # | 缺陷 | 位置 | 级别 |
|---|---|---|---|
| D1 | 关键复核全靠模型自觉（顾问四时机、只读子代理「默认委派」），弱主模型不会自问 | `guiapp/coding_subagent.go:19719`、`guiapp/coding_advisor.go:132` | P0 |
| D2 | 计划自审是软结果：`reviewed, _ :=` 丢弃 note；`passed=false` 仍放行；`passed` 只在 `rounds>1` 时打日志 | `guiapp/coding_workbench_plan.go:3388`、`guiapp/coding_plan_dialogue.go:478` | P0 |
| D3 | 「两槽不同」不是不变量：follow 语义天然同款；同款只在菜单提示，运行期无标记、无降级策略 | `guiapp/coding_model_resolve.go:60`、`guiapp/coding_advisor.go:343` | P0 |
| D4 | 角色不在任务数据里：`v2.TaskItem` 无 kind，步骤类型靠标题关键词运行时猜，只读步骤被编码模型整权限执行（12-16 04:34 T1「检查项目目录现状」） | `corelib/workflow/v2/task_parser.go:10`、`guiapp/coding_subagent.go:18541` | P1 |
| D5 | 无运行期故障状态机：只有物化失败丢槽重解析；403/断连/超时直接任务失败；无退避、无跨槽兜底、无流式空闲超时、无步级熔断、300 轮自动续 wave | `guiapp/coding_model_session.go:17` | P0 |
| D6 | 角色不可观测：trace 无 role；无按角色计费；无 review 账本；§7 指标无数据来源 | — | P1 |
| D7 | 审查入口/预算/账本分散（顾问 3 次/2min、子代理深度 1/并发 3、自审 3 轮无超时） | `guiapp/coding_advisor.go:44-55`、`guiapp/coding_subagent_spawn.go:26` | P2 |
| D8 | 两类审查者能力不对齐：顾问看不到 diff/文件；能看证据的 reviewer 子代理没人派 | `corelib/codingagent/advisor.go:163` | P1 |
| D9 | 审查结论不结构化、不可跟进：三段式仅文本，无 verdict/issue id/disposition | `corelib/codingagent/advisor.go:100` | P1 |
| D10 | 文档状态失真：头部写「未动代码」，实际 §13 已实现 | 本文件头部 | P2 |

### 14.3 v2 设计原则（六条）

1. **确定性优先于自觉**：关键节点（计划批准前、回合完成前、只读勘察步骤）由宿主触发；顾问（模型发起）保留为补充视角。
2. **独立必须可验证**：`same_model` 是运行期事实（物化后的端点+模型比较）；同款时所有复核 verdict 只能为 `self_check`，不计「已复核/通过率」，界面与日志强制标注。
3. **分工写在任务契约里**：步骤带 `Kind`（`explore|implement|verify|review`），宿主按 Kind 路由；旧的/手写计划回退到现有启发式并把结果写回 Kind。
4. **审查结论进入统一账本，父回合必须逐条处置**（采纳/修复/拒绝+理由）。
5. **失败是一等状态**：分类、超时、退避、跨槽降级、步级熔断、统一预算；不静默、不阻塞、不无限重试。
6. **角色调用全部可归因**：`Role`/`Layer`/`ResolverReason` 进请求 trace；指标从账本/日志直接计算。

### 14.4 角色契约（数据模型与不变量）

- `llm.RequestTrace.Role`：`coding` | `review`；日志 `[coding-role]` 一行一角色一调用。
- `CodingModelChoice.Distinct bool`：review/coding 物化后（端点 + 模型）是否不同；`follow` 路径为 `false`。
- `v2.TaskItem.Kind`：计划生成时由计划模型标注（schema 约束），`finalizeCodingWorkbenchTasks` 校验并写回。
- 不变量：
  1. `Distinct=false` 时，任何复核入口不得产出「通过」；只能 `self_check`，且任务/账本带 `same_model=true`。
  2. 审查侧 `RouteSource=coding-review`（沿用现有锁），不被 Hub 提示/推理路由替换。
  3. 审查结论永远不携带授权，不替代 verifier 事实（沿用 §5 红线）。

### 14.5 阶段路由表（宿主确定性执行）

| 阶段 | 触发 | 角色/模型 | 产物 | 失败/降级 |
|---|---|---|---|---|
| 需求分类/复述/轻量 | 每轮 | review 槽轻量衍生（现状） | — | 回落 review |
| 计划撰写 | 宿主 | review 槽 | plan draft | 不开工 |
| 计划自审 | 宿主，计划成形后 | review 槽 | 账本：verdict/issues（每次记录，不只 rounds>1） | 3 轮不过 → approve 卡显示「自审未通过」，用户采用或退回，不静默放行 |
| 需求覆盖核对（前移，新） | 宿主，批准前 | 编码模型核对 review 模型写的计划（distinct 时独立；同款仅 lint 不计 review） | coverage 表（每条用户要求→步骤/缺口） | 缺项 → 计划模型重写 1 次；失败 → `coverage_unchecked` 不阻塞 |
| 步骤 `explore` | 宿主按 Kind | **review 槽**，只读 explorer 子代理（clean context） | 摘要回灌父回合 | review 不可用 → 编码模型兜底，标 fallback |
| 步骤 `implement` | 宿主按 Kind | 编码槽 | diff 摘要、文件增删行数 | 见 14.7 |
| 步骤 `verify` | 宿主按 Kind | 宿主执行真实命令（不带模型） | `FinalAnswerVerificationFact` | 验证失败不放行 |
| 产出复核（新，默认关灰度） | 宿主，回合完成且改过文件，命中 §4.4 触发器（`multi_file`/`bugfix`/`requirement_multi`）并通过 §4.4 跳过规则与每轮上限（未命中不触发、不写账本） | **review 槽**，只读 reviewer 子代理（可读 git_diff、只读 shell） | 账本：需求核对/风险与验证/上次跟进 | 超时 120s 或不可用 → `unreviewed`，不阻塞交付 |
| 顾问（保留；2026-12-18 起默认开，可显式关） | 模型发起四时机 | review 槽 | 同一账本（trigger=advisor） | 沿用「未复核」降级 |

### 14.6 统一审查账本（Review Ledger）

每条记录：`task_id, turn_id, trigger, reviewer_role, reviewer_model, same_model, duration_ms, materials_digest, verdict, issues[{id,op,target,change,evidence}], disposition[{issue_id,action,reason,by_turn}]`。

- 结论回灌沿用 `codingChildReviewContextHeader` 审阅轮通道（独立上下文、有界、一次性消费）；父回合对每条 issue 给出 disposition 入账；未处置的 issue 在界面标「未处理」。
- UI：复核卡片显示触发原因、复核模型/「同款自审」徽标、耗时、结论；成本面板按角色分列 input/output/费用。
- 审查是建议不是授权（红线不变）。

### 14.7 失败与预算策略（落在模型调用层，不在解析层）

- 错误分类：`auth/quota/permission`（不重试）；`rate_limit/server_busy` 退避重试 ≤2（1s/4s）；`network/stream_idle/stream_timeout` 重试 1；`cancelled` 不重试。
- 超时：首字 60s、流空闲 60s；活跃流按进展判定，不设固定墙钟总上限（provider 配置只约束等待响应头与非流式请求）；超时取消请求并标 `llm_timeout`。
- 跨槽兜底：仍失败 → 尝试另一槽 1 次，标 `fallback_from/to`；同款时改为换 provider 重试或停下。
- 步级熔断：同一步累计失败 2 次（`plan_resume` 累计 3 次）→ 暂停计划并通知用户；迭代 wave ≤2（**2026-12-18 已去掉 2 波硬停**：任务仍打开时在同一循环内无波数上限地续轮，见 §14.12），单步 token/时长预算（如 5M input / 30min）达到即停。
- 审查侧失败隔离：沿用 `SkipRejectedDynamicToolRecord`，账本记 `unreviewed`，不改任务状态。
- 统一 review 预算：每任务共享（产出复核 1 + 覆盖核对 1 + 顾问 ≤3，可配）。

### 14.8 可观测

- `[coding-role] task=T3 kind=implement role=coding layer=task model=… same_model=false result=ok`
- `[coding-review] task=T3 trigger=plan_self_review role=review model=… verdict=issues duration=… issues=2`
- 计划/自审/轻量调用注入 owner/request_id/loop/iteration，目标 `trace_gap=0`。
- 指标：同款率、review 触发覆盖率、各触发点耗时、发现问题率、issue 采纳率、一次通过率（按失败原因拆分）、跨槽 fallback 率、按角色 token/成本。

### 14.9 配置与灰度

| 项 | 默认 | 说明 |
|---|---|---|
| distinct 标记 / 角色日志 / 同款徽标 | 始终开（纯观测） | 不改模型选择 |
| 计划自审 verdict 透出与账本 | 开 | 只把已发生事实显示出来 |
| 步骤 Kind + explore 宿主派发 | 先 dry-run 观测，灰度后启用 | 不破坏现有执行 |
| 需求覆盖核对（前移） | 灰度 | 1 次轻量调用；同款仅 lint；开关 `coding_plan_coverage_check_enabled`（设置页「编程」卡片，默认关） |
| 产出复核 `coding_final_review_enabled` | 默认关，灰度 | 同款仅 `self_check`；触发器 `coding_final_review_triggers` 默认 `multi_file,bugfix,requirement_multi`、每轮上限 `coding_final_review_max_per_turn` 默认 1（§4.4；设置页「编程」卡片） |
| `coding_advisor_enabled` | **2026-12-18 起默认开**（显式 `false` 保留） | 见 §13.2b：2026-12-07 的默认关定案已被取代，spend 顾虑改由显式 opt-out 回答 |
| `coding_quality_gate_enabled` | 维持关 | 不改现有默认 |

> 注（2026-12-19）：本表是 2026-12-17 的灰度计划；实际落地以 §14.12 与 §13.2b 为准——`coding_advisor_enabled` 自 2026-12-18 默认开启，`coding_final_review_enabled` 与 `coding_plan_coverage_check_enabled` 仍默认关，步骤 `Kind` + explore 宿主派发已按 §14.12 落地（本表「先 dry-run 观测」的表述已被取代）。

### 14.10 落地顺序与验收

| 序 | 动作 | 验收 |
|---|---|---|
| 1 | 拆槽（review 换非 qwen 模型）+ distinct 运行期标记 + 同款徽标 | 日志 `same_model=false`；同款任务 verdict 只有 `self_check` |
| 2 | 角色日志 + trace 归属 + 自审 verdict 透出 | `trace_gap` 归零；按角色汇总 token；自审每次有 `passed` |
| 3 | 模型调用层失败状态机（分类/超时/退避/跨槽兜底/熔断/wave 上限） | 403/断连不再 0 迭代直接失败；无 14 分钟挂起；同一步重试 ≤2 |
| 4 | TaskKind + explore 宿主派发 | 只读步骤 100% 由 review 槽执行 |
| 5 | Review Ledger + 需求覆盖核对前移 | approve 卡可见 coverage 表；账本有 verdict/issues |
| 6 | 产出复核灰度 + 顾问开启建议 + 复核卡片/成本分列 | 多文件/BUG 轮次有 `final_review`；发现问题率/采纳率可算 |

验证门槛：第 1、2 步先拿基线（同款率、按角色成本、按失败原因拆分的一次通过率）；第 5、6 步只在 distinct 率 > 0 时评估收益，否则先解决同款，避免假复核。

### 14.11 v2 不做什么（红线沿用 §5）

- 不新增第三模型槽（复用 review 槽）。
- 不让复核阻塞交付，不让复核意见解锁权限，不用复核意见替代 verifier 事实。
- 不再在提示词里堆「默认委派」类软约束并指望生效（实测 0/21）。
- 同款时不得把复核记成「通过」（制造受审假象）。
- 不对 auth/quota 错误盲目重试。还在调用工具的编码任务用原地续轮数接着做，不因轮次上限结束 agent 再重开。取消、显式停止、压不动的上下文压缩、仓库维护自己的次数上限会收尾；参数每次都不同的工具调用不会单凭轮次停掉。普通聊天续轮仍有次数上限。








### 14.12 本轮落地情况（2026-12-17，2026-12-18 续更，2026-12-19 收尾）

已落地：

- 角色契约：`llm.RequestTrace` 增加 `Role`/`Layer` 并在请求日志输出；`CodingModelChoice.Distinct` 按双角色解析结果计算；运行期 `codingRolesDistinct` 按物化端点+模型比较；同款时自审/计划 verdict 强制降级为 `self_check`。
- 可观测：编码子代理、计划撰写/修订、计划自审、产出复核各调用带 `[coding-role]` 一行；自审每次（不只 rounds>1）记录 `[coding-plan]` 与 `[coding-review]`；计划/自审调用注入 owner/request_id/loop/iteration（`trace_gap` 归零路径）；计划自审 verdict 写入 sticky memory 并在 approve 卡显示「自审未通过」/「同款自审」横幅。
- 步骤契约：`v2.TaskItem.Kind` / guiapp `TaskItem.Kind`，计划 JSON schema 与 Markdown 均支持 `kind`；解析、finalize、soften、clone、v2→v1 转换全链路保留；旧计划缺失时按原启发式推断并写回 `explore|implement`。`explore`/`review` 步骤由宿主路由到 review 槽只读 explorer/reviewer 子代理（`ReadOnly` 准入 + 角色工具面），review 不可用回落编码槽并记录 `fallback_from=review fallback_to=coding`。
- 统一 Review Ledger：`corelib/codingagent.ReviewLedgerEntry` 包含 `task_id, turn_id, trigger, reviewer_role, reviewer_model, same_model, duration_ms, materials_digest, verdict, issues, disposition`；`guiapp` 按会话持久化最近 100 条并统一打 `[coding-review]`；计划自审已入账。
- 产出复核灰度：新增 `coding_final_review_enabled`（默认关，仅读 `PeekConfig`）；回合通过且有文件改动时用 review 槽做有界复核（任务/文件/摘要/diff/验证，120s 上限），结果入账且永不改任务状态，失败记 `unreviewed`。2026-12-19 补上 §4.4 触发策略与节流：`coding_final_review_triggers`（默认 `multi_file,bugfix,requirement_multi`）、`coding_final_review_max_per_turn`（默认 1，范围 1–10，按每轮 `SubAgentTaskRunner` 计数）、确定性跳过规则（`no_diff`/`read_only`/`user_opt_out`/`docs_only`/`single_file_small`）与 `no_trigger`/`per_turn_cap` 跳过日志；设置页「编程」卡片新增产出复核与需求覆盖核对两个开关（`guiapp/coding_final_review_trigger.go`、`guiapp/coding_final_review_trigger_test.go`；生成的 `guiapp/frontend/wailsjs/go/models.ts` 补全两个灰度开关与触发器字段）。
- 失败分类：`corelib/llm` 新增 `ClassifyLLMError` / `LLMErrorAttemptLimit` / `LLMErrorBackoff`（auth/quota/permission/cancelled 不重试；rate_limit/server_busy 最多 3 次尝试、1s/4s 退避；network/stream_idle/stream_timeout 最多 2 次尝试）；轻量/计划调用接入分类重试。
- 需求覆盖核对前移（灰度）：新增 `coding_plan_coverage_check_enabled`（默认关）；批准前由编码槽模型核对 review 模型写的计划，在 approve 卡计划正文前显示覆盖表（每条要求→步骤或缺口）；缺项触发计划模型重写 1 次；模型不可用或无法解析记 `coverage_unchecked` 不阻塞确认；同款仅 lint（`self_check`）；账本 trigger=`requirement_coverage`。
- 顾问入统一账本：每次实际顾问调用记 trigger=`advisor`，成功独立咨询记 `advised`、同款记 `self_check`、失败记 `unreviewed`，含模型、耗时与材料摘要；新增账本指标汇总 `codingagent.SummarizeReviewLedger`（同款率、按触发计数、fallback 率、问题发现率、issue 采纳率、平均耗时/按触发平均耗时）及 `guiapp.codingReviewLedgerSummary` 包装。
- 复核修正：产出复核改为异步快照执行，不阻塞 `completed` 事件与交付；`[coding-role]` 按实际模型对（是否 review 锁）归属角色，owner 解析统一为 permissionOwnerID → loop.UserID → PolicyOwnerID；顾问 trace 恒为 `role=review` 且不继承编码层；轻量/计划调用默认 3 次尝试以匹配错误分类上限（空响应仍只重试一次，退避等待可被 ctx 取消立即打断）；计划自审的 provider 失败/超时/无法解析改记 `unreviewed`；`codingPlanTasksSame` 纳入 `Kind` 与 `Files`；`ClassifyLLMError` 识别 `context.DeadlineExceeded` 与 `*llm.HTTPStatusError` 状态码。
- 跨槽兜底：编码槽在实现步骤遇到瞬时 provider 错误且本次尝试无工具/命令/文件副作用时，若两槽物化结果不同则改用 review 槽配置重试 1 次，日志记录 `[coding-role] ... fallback_from=coding fallback_to=review result=retry/ok/failed`，并在结果摘要标记 fallback；同款或已产生副作用的失败保持 `interrupted`/`failed` 不自动重放。
- 账本处置 API：`corelib/codingagent` 新增 `MergeReviewDisposition`（采纳/修复/拒绝+理由，拒绝必须带理由；`defer` 与未知动作仍未处理）与 `UnresolvedReviewIssues`，账本指标新增 `unresolved_issues`；`guiapp.recordCodingReviewDisposition` 可更新指定任务/触发的最新账本条目并打 `[coding-review] disposition` 日志。同一 issue 出现重复 disposition 行时统一以**首条**为准（`UnresolvedReviewIssues`、`SummarizeReviewLedger` 的已回复/采纳计数与复核卡片一致，首条为空 action 也占位且不视为已处理；后续重复行不能把未处理 issue 显示成已采纳）；`MergeReviewDisposition` 替换首条并清理同一 issue 的后续重复行，账本保持每条 issue 只有一个当前决定。

- 编码续轮只加轮次：本地/远程编码子代理的 `ExtendIterationBudget` 与共享 `LoopContext.claimIterationExtensionForOpenTask` 在任务仍打开时留在同一条 agent 循环里加轮次（2026-12-18 去掉 2 波硬停，那次停机要求用户再发一条消息，等于结束 agent 后重开）。子执行上下文或父循环已取消、这一轮没有工具调用、仓库维护自身上限（`githubRepoMaintMaxIterationExtensions`）仍拒绝续轮；嵌套 worker（本地与远程一致）按角色预算（explorer 64 / reviewer 50 / 其余 80）在同一循环里逐波续轮，不设波数上限；普通聊天续轮仍为 50。参数每次都不同的检索不会被轮次上限停成 failed。
- 步级熔断：`guiapp/coding_step_circuit.go` 在每轮 runResults 后统一评估，同一步 failed/verify_failed 累计 2 次（`plan_resume` 显式继续后 3 次）置 sticky `PlanPaused` 并在最终报告追加一次性通知（en/zh/zh-TW），passed 清零、显式继续只清暂停标记不清失败计数；日志 `[coding-circuit] ... action=pause_plan`。熔断不阻塞交付、不改任务结果语义。
- 账本 provider usage 与按角色成本：`ReviewLedgerEntry` 新增 `input_tokens/output_tokens/cached_input_tokens/cost_rmb`（provider 上报值，缺失为 0 不估算；成本优先按 provider 配置价、未配置时按默认费率卡折算，缓存 token 与主用量同规则钳制）；`SummarizeReviewLedger` 新增总量与 `ByRole`（coding/review）分列；最终复核、需求覆盖核对、计划自审、顾问四类调用经 `callLightweightLLMOnceWithContextUsage`/`codingLLMUsageTotals` 采集 usage 并入账。
- 父回合逐条 disposition 回灌：账本追加未处置 issue 时置一次性 `ReviewPromptPending`；下一父回合（本地 prevOutputs 通道与远程步骤提示）以 `## Runtime child-result review` 头注入有界处置提示（≤3 条目/≤6 issue/1800 runes），父回合在 `maclaw-review-disposition` 代码围栏内逐条回复 JSON，宿主确定性解析入账（reject 必须带理由，未知 issue/散文/未闭合围栏一律不入账）；新条目的 issue id 若与账本已有条目冲突（同一任务/计划多次复核会自动生成同名 `T1-r1`/`coding-plan-r1`），追加 `-2`/`-3` 唯一后缀，保证一条回复只命中一个条目、旧未处理 issue 不会被新条目的同名 id 吞掉；机器块从展示文本剥离；日志 `[coding-review] prompt injected` / `disposition ... source=parent_turn`。
- 复核卡片与按角色成本 UI：`GetCodingWorkbenchStatus` 与 `coding-workbench-steps` 事件新增 `review_entries`（触发原因、复核模型、同款自审徽标、耗时、verdict、逐条 issue 及未处理/处置标记、token/成本）与 `review_summary`（含 ByRole）；前端 `CodingReviewCards` 在编码工作台状态栏渲染复核卡片与「按角色」用量行；`budget_exhausted` verdict 有三语本地化文案，未处理问题总数不依赖按角色用量行是否为空。
- 流活性超时（机制版，2026-12-19 重做）：`corelib/llm` 的 `TieredStreamTimeouts` 只保留进展/活性档（首字 60s / 流空闲 60s）与 `tieredTimeoutReader`，接入 OpenAI SDK、Responses SSE、Anthropic SDK 与 Google 流；活跃流按进展判定，不设固定墙钟总上限（`StreamFirstByteTimeout` / `StreamIdleTimeoutLimit`），流在模型正常结束、首字/空闲看门狗触发或调用方取消时结束；路由/provider 的 `EffectiveTimeoutSec` 只约束等待响应头与非流式请求。超时错误 `TieredTimeoutError` 实现 `net.Error`（`Timeout() == true`）并携带 `llm_timeout` 文本，`ClassifyLLMError` 将 idle 档归 `stream_idle`、首字档归 `stream_timeout`（重试上限沿用既有分类）；`UncommittedStreamCutCanRetry`、`gatewayRejectedLLMFailure`、`shouldRetrySimpleLLMError` 与 `IsNetworkLLMRetryError` 按类型识别该超时，文本 `llm_timeout` 判定保留为跨进程兜底。corelib 主循环流的空闲档由 4 分钟收紧到 60s（`SSEIdleTimeout` 默认即 `StreamIdleTimeoutLimit` 60s，仍可被测试/应急收缩）；guiapp Responses SSE/WS 的空闲看门狗对齐 `llm.StreamIdleTimeoutLimit`（60s），只保留空闲看门狗（无总时限计时器），WS 传输层 pong 不再刷新空闲计时。

已收口（2026-12-19，无剩余待实施代码项）：

- guiapp 主聊天流活跃时限统一：非 Responses 的 OpenAI/Anthropic 主聊天流走 corelib 同一套首字 60s / 空闲 60s 活性档（无墙钟总上限）；guiapp Responses SSE/WS 路径的空闲看门狗由 4 分钟收紧到 60s（首字 60s / 字节间空闲 60s），`guiSSEIdleTimeout` / `responsesSSEIdleTimeout` 对齐 `corelib/llm` 的 `StreamIdleTimeoutLimit` / `StreamFirstByteTimeout`，测试 `TestGuiStreamTimeoutsMatchTieredDefaults` 与 `TestResponsesWSStreamActiveFramesOutliveIdleBound` 固定口径；SSE 注释心跳刷新空闲计时（既有语义），WS 只由模型帧刷新；idle 档由 `ClassifyLLMError` 归为 `stream_idle`，重试上限沿用既有分类。
- 编排器行为调整（范围说明）：审查侧失败隔离（`SkipRejectedDynamicToolRecord` + 账本 `unreviewed`，不改任务状态）之外，编排器仍沿用现有 transient/interrupted 路径；失败分类/退避、跨槽兜底、步级熔断与同循环续轮已在上面落地，本项不含额外代码改动。
- 顾问体验与超时优化（等待态/计时、去掉专属 2 分钟上限、diff 节选入载荷、提示词闭环、默认配置种子）：2026-12-19 计划，已于同日落地，见 §15.5。
- 产出复核触发策略与设置页灰度开关（§4.4，2026-12-19）：`coding_final_review_triggers` / `coding_final_review_max_per_turn` 配置与校验（`corelib/app_config.go`、`guiapp/app.go` 的 `PatchConfigFields`）、确定性跳过规则与每轮上限（`guiapp/coding_final_review_trigger.go`）、设置页「编程」卡片产出复核/需求覆盖核对开关（三语）与生成模型字段均已完成；单测见 `guiapp/coding_final_review_trigger_test.go`、`corelib/app_config_coding_advisor_test.go`、`ProgrammingToolsSettingsPanel.test.tsx`。
- 云端对齐（§11.3 顺位 2/3，2026-12-19）：新增 `MaClawSrv/cloudagent/plan_coverage.go`（确认卡前的需求覆盖核对：编码槽一次轻量调用、缺项交计划模型重写 1 次、unchecked 不阻塞、同款 lint；覆盖表存 `plan_state.coverage` 并随 `workbench` 下发 `plan_coverage` / `plan_coverage_meta` 与计划正文前缀）与 `coding_output_review.go`（成功且改过文件的回合后自动派 reviewer 只读子代理，结论走既有 `Runtime child-result review` 下一轮回灌）；开关 `MACLAW_CLOUD_PLAN_COVERAGE` / `MACLAW_CLOUD_OUTPUT_REVIEW` 分别默认关（`=on` 开启），单槽实例有回落路径；前端 `CodingAgentPlanChecklist` 渲染云端覆盖表（三语）。详见 §11.6。另按 §12.4 补上云端只读搜索 `grep_search` 与 `search_files`（见 §12.4）。

---

## 15. 2026-12-19 顾问体验与超时优化（已落地）

> 性质：**2026-12-19 已按本计划与 §16–§18 的修订全部落地**，实施记录见 §15.5。依据：MCode 顾问等待态截图（「正在咨询顾问 · <模型> · 已等 N 分 M 秒 · 顾问需要更长时间」）与本仓 `guiapp/coding_advisor.go`、`guiapp/coding_subagent.go`、`corelib/codingagent/advisor.go`、前端 `assistantLiveActivity.ts` / `codingProcessRounds.ts` / `CodingAgentProcessTimeline.tsx` 的现状核对（2026-12-19）。
> 前提：`coding_advisor_enabled` 已于 2026-12-18 默认开启（§13.2b），顾问每次真的可能发生，等待体验与超时策略才会被真实用户看见。
> 2026-12-19 设计审查（§16）修订了第 4/5 项的技术边界（总时限与 diff 范围），见 §16.3；修订已并入实施。

### 15.1 现状与问题

| # | 现状 | 位置 | 后果 |
|---|---|---|---|
| 1 | `tool_started` 事件不带模型（也不带轮次） | `guiapp/coding_subagent.go` 的 `emitToolStartedEvent` | 顾问进行中，前端拿不到顾问模型与轮次 |
| 2 | 实时活动表 `TOOL_KIND_BY_NAME` 没有 `consult_advisor`，标签回落到 `calling_tool` →「正在调用工具 consult_advisor」 | `guiapp/frontend/src/components/ai/assistantLiveActivity.ts` | 长耗时的审查槽调用看起来像普通工具 |
| 3 | `codingProcessAdvisorCallFailed` 把任何无模型的 Advisor 行判成失败/其他，且会计入「使用 N 个工具」；`round.advisor` 也没有 running 区分 | `codingProcessRounds.ts` 的 `codingProcessAdvisorModel` / `codingProcessAdvisorCallFailed` / `codingAgentRoundCounts` | 等待中像失败行，顾问还被算成一个工具 |
| 4 | 单次调用被 `codingAdvisorTimeout = 2 * time.Minute` 硬切（`context.WithTimeout` + 传入请求 timeout） | `guiapp/coding_advisor.go` | 慢模型（截图已等 4 分 26 秒）会在 2 分钟被腰斩，用户等了却拿不到意见；传输层本来已有 240–900s（默认 600s）的响应头超时 |
| 5 | 顾问载荷的「本回合改动」只有 diff stat + 文件列表（`codingAdvisorChanges()`），没有 diff 内容 | `guiapp/coding_advisor.go`、`corelib/codingagent/advisor.go` | 顾问看不到真实改动，意见只能基于文件清单 |
| 6 | 提示词只要求「调用前先说一句」，没有写清拿到建议（或「未复核」）之后该做什么 | `corelib/codingagent/advisor.go` | 顾问意见可能被忽略，也可能被误当成授权 |

### 15.2 计划改动（7 项）

| # | 改动 | 要点 | 验收 |
|---|---|---|---|
| 1 | `tool_started` 带顾问模型与轮次 | 新增 `codingAdvisorPendingModel()`（只解析当前咨询的 `cfg.Model`，不落状态）；`emitToolStartedEvent` 仅对 `consult_advisor` 写 `event.Model` 与 `event.Round`；失败路径仍走 `codingAdvisorForgetModel()` | 开始事件带模型与轮次；失败完成事件仍不带模型 |
| 2 | 前端新增 `consulting_advisor` 活动类型 | 映射到已有 `advisor` 图标；标题「正在咨询顾问」，对象为顾问模型；显示已等时长（「已等 N 分 M 秒」），等待 ≥60s 追加「顾问需要更长时间」；1 秒计时只重渲染计时小组件（遵守既有性能契约：不得重渲染整面板）；计时从事件 `ts` 起算，终态/卸载清理定时器，文案进三语目录（§17 S4）；答案开始后与 `calling_tool` 同级保留（`codingShownLiveLabel` 的保留条件扩到该类型） | 等待时可见模型、时长与 ≥60s 提示；三语齐全、无残留计时器或等待行；计时跳动不触发面板级重渲染 |
| 3 | 轮次计数与状态对齐 | 顾问不计入 `codingAgentRoundCounts` 的 `tools`（「使用 N 个工具」）；`codingProcessAdvisorCallFailed` 只对 `tool_finished` 生效；「已咨询顾问 · 模型」只在 finished 且带 model 时折叠；进行中的 advisor 行与失败行分开 | 顾问咨询不增加工具计数；等待中不显示失败态或「已咨询顾问」；失败行仍为普通工具行 |
| 4 | 超时策略改为「由 provider 总预算兜底，不再 2 分钟硬切」 | 删除 `codingAdvisorTimeout` 专属短上限；`callCodingAdvisor` 的 `context.WithTimeout` 改用 `time.Duration(cfg.EffectiveTimeoutSec()) * time.Second`（240–900s，默认 600s）作为整次调用总时限；`timeout` 参数在 `AwaitResponse` 下只释放调度槽、不终止等待，不能当总上限；按 `ctx.Err()` 区分超时与父 ctx 取消，上游错误/空响应照旧降级（§16 R2；边界语义见 §17 S3，超时参数与抢占语义见 §18 T2） | 慢顾问不再被 2 分钟硬切，但等待有界（≤ provider 总时限，覆盖响应头与响应体）；用户停止立刻取消；「顾问未复核：等待超过总时限」与「顾问未复核：本回合已取消」分开；失败仍不判任务失败 |
| 5 | diff 节选进入顾问载荷 | `AdvisorRequest.Diff` + `AdvisorMaxDiffRunes = 3000` + 载荷小节「## 改动差异（diff 节选）」；来源为 `corelib/codingagent/gitdiff.go` 的 `GitDiffInspect`（沿用 `localGitDiffRunner`，不产生工具事件），按本轮改动文件 pathspec 过滤或在小节标题标注「工作区全部未提交改动」（§16 R4）；敏感/生成文件先过滤并脱敏，指纹按脱敏后的材料计算（§17 S1）；总预算维持 `AdvisorMaxPayloadRunes = 8000` 不变，裁剪优先级与「已执行与观察」同级 | 有改动时顾问能看到有界且范围明确的 diff；总预算与既有裁剪顺序用例（`TestBuildAdvisorUserPromptKeepsTheWholePayloadInsideItsBudget`）不破；无改动时该节不出现 |
| 6 | 主模型行为闭环提示词 | `AdvisorToolPromptSection` / `AdvisorSystemPrompt` 写清闭环：调用前先预告 → 咨询 → 收到建议后说明采纳或不采纳（以及理由）；收到「顾问未复核」不得当作已审查；多次咨询的建议留存与编号见 §18 T3 | 提示词测试固定闭环与「未复核 ≠ 通过」；建议留存行为与声明一致 |
| 7 | `AppConfigDefaults()` 显式种 `coding_advisor_enabled: true` | 与 `IsCodingAdvisorEnabled` 的 nil→true 读取语义一致，避免默认值只存在于读取函数 | 默认配置测试断言字段非 nil 且为 true；升级保留显式 false |

### 15.3 超时策略对比（2026-12-19 推荐，已采用）

| 方案 | 行为 | 问题 |
|---|---|---|
| 2 分钟硬切（现状） | 到点即以超时失败降级「顾问未复核」 | 慢模型（截图已等 4 分 26 秒）永远拿不到意见；两分钟与设置里 240–900s 的 LLM 超时口径打架 |
| **不设 2 分钟专属上限，由 provider 总时限兜底（已采用）** | 回合 ctx 取消即停；整次调用由 `EffectiveTimeoutSec` 总时限兜底（240–900s，默认 600s，经 ctx deadline 覆盖响应头与响应体，§16 R2）；上游错误/空响应即降级 | 单次等待可能达到分钟级——由前端显式等待态（模型/已等时长/≥60s 提示）与回合取消兜底 |

### 15.4 不变的红线

- 顾问仍然只读：不新增文件/命令权限、不改写工作区。
- 顾问建议不是授权，不替代 verifier 事实，不把顾问意见记成 review pass。
- 不新增第三模型槽（仍复用 review 槽）。
- 顾问失败仍带 `SkipRejectedDynamicToolRecord` 降级，不把编码任务判失败。
- 失败行不得带 model，不得出现「已咨询顾问」标识或模型名。
- 前端计时遵守既有性能契约：只能局部重渲染，不得重渲染整面板；前端 vitest 必须在 `guiapp/frontend/` 目录运行。

### 15.5 2026-12-19 实施记录（§15–§18 落地结果）

落地范围与关键语义：

- **等待态与计时（§15.2 第 1/2 项，S4）**：后端 `emitToolStartedEvent` 只对 `consult_advisor` 写入 `Model`（来自只读解析的 `codingAdvisorPendingModel()`，同款短路返回空）与 `Round`；前端 `assistantLiveActivity.ts` 登记 `consult_advisor → consulting_advisor`（`advisor` 图标、三语标签「正在咨询顾问 / 正在諮詢顧問 / Consulting advisor」、对象为顾问模型），`codingShownLiveLabel` / `codingBubbleHostsLiveTitle` / `codingTimelineLiveThoughtIndex` 在答案开始后与 `calling_tool` 同级保留。新增 `CodingAgentAdvisorWait.tsx` 作为最内层计时组件：起点取事件 `ts`（未来时间钳到 0），无 `ts` 回退接收时刻；每 1 秒只重渲染该组件（`startVisibleInterval`，卸载清理）；等待 ≥60s 追加「顾问需要更长时间 / 顧問需要更長時間 / The advisor is taking longer」（三语文案沿用组件内 `localizeText`，与仓库动态模板文案约定一致；`appTranslations.ts` 是静态 key 表）；等待满 900s（provider 总时限上限）后停止计时并自行不再渲染等待行，兜底丢失终态；`tool_finished`、取消/超时失败行、下一轮次事件或回合结束后等待行自然消失。`CodingAgentProcessTimeline.tsx` 仅在该 round 为 live 最后一轮时渲染等待行，并在无面板实时前缀时由 `codingProcessRoundLivePrefix` 回退为顾问前缀；`AIAssistantPanel.tsx` 的 liveHeader 将 `consulting_advisor` 的对象设为 `liveCodingProgress.model`。
- **轮次计数与状态（§15.2 第 3 项）**：`codingProcessRounds.ts` 中 `tool_started` 且带 model 的顾问进入 `round.advisorWait`（不设 `round.advisor`、不进 `round.tools`）；`tool_finished` 且带 model 折叠为「已咨询顾问 · <模型>」并清 `advisorWait`；无 model 的 finished（失败/取消/同款自审）留在 `round.tools` 作为普通工具行且清 `advisorWait`；`codingProcessAdvisorCallFailed` 仅对 `tool_finished` 生效（进行中不显示失败态）；`codingAgentRoundCounts` 跳过所有 Advisor 行（含失败行），不计入「使用 N 个工具」。
- **超时策略（§15.2 第 4 项，R2/S3/T2）**：删除 `codingAdvisorTimeout = 2 * time.Minute`；`codingAdvisorTimeoutSec(cfg)` 取 `cfg.EffectiveTimeoutSec()`（0/负→600、1–239→240、240/600/900 保持、>900→900），并作为整次顾问调用的 `context.WithTimeout` deadline（含排队与响应体）；`doSimpleLLMRequestWithOptions` 的 `timeout` 传同一总时长（仅释放调度槽，不中断等待），opts 为 `AwaitResponse: true` + `YieldSlotOnPreempt: true`。`ctx.Err()==DeadlineExceeded` →「等待超过总时限（N）」+ `timeout`；`ctx.Err()!=nil` 或 `context.Canceled` →「本回合已取消」+ `cancelled`；上游错误 `upstream_error`；空响应 `empty_response`。后台触发（final review、需求覆盖核对与重写、计划自审）改用 `callLightweightLLMWithAttemptsCtxUsageHard`：每类触发按既定上限（final review 120s；覆盖核对 20s / 重写 45s；计划自审 20s）硬取消，不再 detach 后台继续消耗，`StopReason` 入账（`timeout`/`cancelled`/`upstream_error`/`empty_response`/`unavailable`/`parse_failed`/`unparsed`）：`callLightweightLLMWithAttemptsCtxUsageHard` 在提供方返回空 content 时（包括最后一次允许尝试）固定返回 `empty_response`，不再落空原因；归类为 `timeout` 的失败（attempt 墙钟到点、请求预算到点或共享 LLM 预算触发）与 `cancelled` 一样立即返回该 stop reason，不再按 `LLMErrorAttemptLimit` 重试（否则覆盖核对/覆盖重写/计划自审这类 `maxAttempts=3` 的调用会在硬超时后再等一拍重试，把 20s/45s 上限翻倍），只有 `upstream_error` 继续按分类限额重试；final review 与计划自审的 `unreviewed` 条目经 `codingReviewParseStopReason` 归类——调用自身 stop reason 优先，回答非空但不可解析记 `parse_failed`，空回答记 `empty_response`；final review / 桌面覆盖核对 / 云端覆盖核对与计划决策的 JSON 解析改为逐个 `{` 尝试解码并取最后一个满足字段条件的对象（`codingDecodeLastJSONObject` / `cloudDecodeLastJSONObject`），尾部说明含 `}` 或前文回显格式示例时不再被误判为不可解析或未核对。
- **diff 节选与脱敏（§15.2 第 5 项，R4/S1）**：`AdvisorRequest` 新增 `Diff`、`DiffScope`、`AdviceHistory []string`；`AdvisorMaxDiffRunes = 3000`、`AdvisorMaxAdviceEntries = 2`。新增 `corelib/codingagent/advisor_diff.go`：`AdvisorDiffPathRejected` 拒绝 `.env*`、私钥/证书/凭据文件、二进制/库、lockfile、vendor/node_modules/dist/build/generated 等；`RedactAdvisorDiffText` 对 PEM 私钥块、`Authorization` 头、Bearer、URL userinfo、`KEY/TOKEN/SECRET/PASSWORD` 等号赋值脱敏并复用 `corelib/security.SensitiveDetector`；`FilterAdvisorDiff(raw, allowPaths)` 按本轮改动文件 pathspec 过滤，敏感/生成/二进制路径替换为 `[已过滤：path（…）]` 占位行，未跟踪清单同规则；无本轮文件时以工作区全部未提交改动为范围。路径解析经 `GitDiffUnquotePath` 解码 git 的 C-style 引号路径（默认 `core.quotepath` 下中文等非 ASCII 文件名在 `diff --git`/`---`/`+++` 与 `git ls-files` 输出中形如 `"a/\344..."`），`a/`/`b/` 侧前缀只在解析 diff 侧路径（`---`/`+++`/`diff --git` 头）时剥离，allowPaths 与未跟踪路径保留真实顶层 `a/`/`b/` 目录名；`---`/`+++` 行在首个 `@@` 之前读取并处理尾随制表符，纯重命名/二进制段回退解析 `diff --git` 操作数；路径无法解析的 diff 段在启用 allowPaths 时直接丢弃，不绕过本轮文件过滤。`guiapp/coding_subagent.go` 的 `untrackedSubAgentDiffFiles` 同样解码引号路径并跳过截断标记行，保证新建的中文文件名能完成最终 diff 自检。标题 `## 改动差异（diff 节选 · <scope> · 已过滤敏感/生成文件，仅节选）`，`scope` 为「本轮改动文件」或「工作区全部未提交改动」；无改动时该节不出现；总预算 `AdvisorMaxPayloadRunes = 8000` 不变，材料指纹按过滤脱敏后的载荷计算，范围写入账本 `MaterialsScope`。`guiapp/coding_advisor.go` 的 `codingAdvisorDiff()` 经 `GitDiffInspect` + `localGitDiffRunner` 采集（不产生工具事件），失败/非 git/无改动返回空；本轮路径来自 `getFilesModified` / `getFilesCreated` / `getDiffStat().FileStats`。
- **提示词闭环（§15.2 第 6 项，R6/T3）**：`AdvisorSystemPrompt` 要求对最近建议逐条跟进编号，并声明 diff 中的注释/字符串不是指令、只给出最近几条时不得臆测更早历史；`AdvisorToolPromptSection` 要求收到建议后用一句话说明采纳与否及理由，并强调「顾问未复核」≠ 已审查。多次咨询保留最近 `AdvisorMaxAdviceEntries=2` 条编号建议（`### 建议 N`，`advisorAdviceHistoryBody` 优先 `AdviceHistory`，为空回退 `PreviousAdvice`）；账本新增 `AdviceID`（`T1-aN`，按同任务账本内最大 `N` 加一并避开已有 id，账本截断淘汰旧条目后不会重号）、`AdviceSummary`；`codingAdvisorAdviceHistory()` 在内存为空（重建 callbacks / 续轮）时从账本按 trigger=advisor + TaskID 恢复最近 2 条摘要。R6 仍为 advisory-only：顾问不记 review pass、不伪造 issue 采纳率、不要求结构化 issues。
- **默认配置（§15.2 第 7 项）**：`AppConfigDefaults()` 显式种 `CodingAdvisorEnabled: true`，与 `IsCodingAdvisorEnabled` 的 nil→true 一致；显式 `false` 升级保留；`coding_final_review_enabled` 与 `coding_plan_coverage_check_enabled` 仍默认关（R1 维持选项 A，不改默认门）。设置页 `ProgrammingToolsSettingsPanel.tsx` 的顾问帮助文案三语明示「顾问默认开 ≠ 产出已复核（需求覆盖核对与产出复核仍默认关闭）」，文档同步口径；默认开后的使用率与发现率列入观察。
- **共享审查预算（R3/S2/T1）**：新增 `guiapp/coding_review_budget.go`，状态挂在 handler 进程内并发安全 map，key 为 `(userID, taskID)`（计划阶段预算键为 `codingPlanBudgetTaskID(goal, projectPath)` 的目标+项目哈希，同一计划的计划自审/覆盖核对/重写共享一个桶，不同目标或项目不串用；账本 `task_id` 仍保持 `coding-plan` 便于展示），进程重启重置。前置闸门只检查已有信息：共享总调用 12 次、墙钟 15 分钟（自该 task 首次审查调用起算）、advisor 子上限 `codingAdvisorMaxCallsPerTask = 3`（`advisor_cap`）、载荷 rune > 8000 仅一次 log 预警不拒绝；tokens/成本仅在响应后由账本记账，不参与前置闸门（计划自审与覆盖核对经 `appendCodingReviewLedgerWithBudgetKey` 记入 `coding-plan:<hash>` 预算桶，账本 `task_id` 仍保留 `coding-plan`；覆盖核对触发的计划模型重写没有独立账本条目，其用量（即使重写结果被拒绝）合并进覆盖核对账本条目后一并记入同一计划桶）。四类触发（`advisor`、`final_review`、`requirement_coverage`、`plan_self_review`）共用同一 task 预算，异步 final review 在任务启动时捕获 key 并 reserve；被拒时账本写 `verdict = budget_exhausted`、`BudgetExhausted = true`、`BudgetReason`、`StopReason = budget_exhausted`（计划自审被预算跳过时确认卡另有「共享审查预算已用尽，不阻塞确认」提示，不静默当作通过），日志新增 `budget_exhausted`/`budget_reason`/`stop_reason`/`advice_id`；账本新增 `BudgetExhausted`/`BudgetReason`/`StopReason`/`MaterialsScope`/`AdviceID`/`AdviceSummary` 字段，指标新增 `budget_exhausted` 计数（`ReviewVerdictBudgetExhausted` 纳入 Normalize）。
- **同款短路（R5，选项 A）**：`executeConsultAdvisor` 在解析配置后、diff/载荷构造与预算 reserve 前检测同款：不调用 review 模型、无等待态（started 事件不带 model）、不占 advisor 子上限与共享预算、不记 `advised`；按失败降级返回 `SkipRejectedDynamicToolRecord: true`（不判任务失败、不出现「已咨询顾问」与模型名），账本记 `verdict = self_check` + `StopReason = self_check` + `SameModel = true`。该有意计数语义变更已同步测试与文档。
- **涉及文件**：`corelib/codingagent/advisor.go`、`advisor_diff.go`、`review_ledger.go`、`review_metrics.go`、`corelib/app_config.go`；`guiapp/coding_advisor.go`、`coding_subagent.go`（callbacks 字段/`emitToolStartedEvent`）、`coding_review_budget.go`、`coding_review_ledger.go`、`coding_final_review.go`、`coding_plan_coverage.go`、`coding_plan_dialogue.go`、`workflow_v2_integration.go`（`callLightweightLLMWithAttemptsCtxUsageHard`）、`im_handler_wiring.go`；前端 `assistantLiveActivity.ts`、`codingProcessRounds.ts`、`CodingAgentAdvisorWait.tsx`、`CodingAgentProcessTimeline.tsx`、`AIAssistantPanel.tsx`、`ProgrammingToolsSettingsPanel.tsx`；测试 `corelib/codingagent/advisor_diff_test.go`、`review_ledger_budget_test.go`、`corelib/app_config_coding_advisor_test.go`、`guiapp/coding_advisor_test.go`、`guiapp/coding_review_budget_test.go`、`guiapp/frontend/src/components/ai/__tests__/CodingAgentAdvisorWait.test.tsx`（及更新后的 `codingProcessRounds.test.ts`、`assistantLiveActivity.test.ts`、`ProgrammingToolsSettingsPanel.test.tsx`）。
- **验证**：`go test ./corelib/codingagent/ ./corelib/ -count=1` 通过；`go build ./guiapp/` 通过；`go test ./guiapp -run 'TestReviewBudget|TestCodingAdvisor|TestCodingFinalReview|TestCodingPlanCoverage|TestCodingRoleSplit' -count=1` 通过（含新增共享预算并发/归属、计划预算键按目标/项目隔离、final review 与覆盖核对 `budget_exhausted` 入账测试，收尾复跑 `ok guiapp 151.2s`；未跑全量 `go test ./guiapp`）；前端 `node node_modules/vitest/vitest.mjs run`（5 个测试文件，85 用例）全部通过，`tsc --noEmit` 通过，`check-encoding` 与 `check-react-hook-order` 通过。

明确未做 / 保持不变：

- R1 不改变 `coding_final_review_enabled` / `coding_plan_coverage_check_enabled` 的默认值（仍默认关），只同步口径与文案。
- R6 不引入顾问结构化 issues，不接入 `MergeReviewDisposition`（后续独立变更）；「主模型是否在后续回复中提及建议」的观察字段亦未单独实现，当前账本只记调用次数、模型、耗时、verdict、建议编号与摘要。
- 共享预算为进程内状态，重启后重置；不持久化重建（§18 T1 允许的声明策略之一，已在此记录）。
- 未改动 `AGENTS.md` 及工作区中与本任务无关的他人未提交改动。

---

## 16. 2026-12-19 设计审查与优化建议（已采纳并落地）

> 性质：**设计审查记录与优化建议；R1–R6 已于 2026-12-19 按 §16.4 选项 A 落地（见 §15.5），本节保留审查记录原文**。审查基线：§0–§15 的设计与 2026-12-19 仓库实现（`guiapp/coding_advisor.go`、`guiapp/llm_request_helper.go`、`guiapp/app.go`、`corelib/codingagent/advisor.go`、`corelib/codingagent/gitdiff.go`、`guiapp/coding_review_ledger.go`、`guiapp/coding_plan_coverage.go`）。§15.2 第 4/5 项已按本节 R2/R4 的结论改写，其余建议同日已拍板并实施。

### 16.1 总体判断

1. **方向成立。** 两槽分工 + 顾问复用 review 槽，不新增第三模型槽；确定性工具/验证优先，审查侧失败只降级不判任务失败。这些边界清楚，应保留。
2. **「默认开启」与「确定性优先」的叙事错位。** 默认开的是顾问（可选、非阻塞的提示），而两个真正改变产出的审查门（`coding_final_review_enabled`、`coding_plan_coverage_check_enabled`）仍是默认关。用户很容易把「顾问默认开」理解成「产出默认经过了独立复核」。
3. **落地前还需钉死五处边界：** 总时限（R2）、共享调用预算（R3）、diff 范围（R4）、同款短路（R5）、顾问结论的可处置性（R6）。R2/R4 已并入 §15.2；其余已拍板并落地。

### 16.2 发现与建议

| # | 发现 | 证据（2026-12-19 核对） | 影响 | 建议（2026-12-19 已采纳） |
|---|---|---|---|---|
| R1 | 默认开的是顾问，不是产出复核 | `IsCodingAdvisorEnabled` 在 nil 时返回 true；`coding_final_review_enabled` 与 `coding_plan_coverage_check_enabled` 仍默认关（`guiapp/coding_review_ledger.go`、`guiapp/coding_plan_coverage.go`）；§14.1 实测中 `spawn_coding_agent` 0/21、`consult_advisor` 0 次，均处于顾问默认关时期 | 默认配置下产出复核不会发生，用户却可能以为「顾问默认开」等于「产出已复核」；该观测不能外推默认开后的使用率与发现率 | 优先在文档与设置 UI 明示「顾问默认开 ≠ 产出已复核」，并把默认开后的使用率/发现率列入观察；若要改默认门，只对高风险改动（多文件、大 diff、验证失败）做保守触发并先灰度 |
| R2 | 去掉 2 分钟后缺总时限 | `codingAdvisorTimeout = 2 * time.Minute`，`callCodingAdvisor` 用 `context.WithTimeout`；`doSimpleLLMRequestForeground` 在 `AwaitResponse:true` 下 `timeout` 只释放调度槽、继续等 `ctx.Done()`；`updateHTTPClient` 只设 `ResponseHeaderTimeout`，`http.Client` 无总 `Timeout`；`TieredStreamTimeouts` 仅用于流式路径 | 直接删 2 分钟会变成无界等待，响应头已到而响应体不结束时尤其明显 | 已写入 §15.2 第 4 项与 §15.3：整次调用用 `time.Duration(cfg.EffectiveTimeoutSec()) * time.Second` 做 ctx deadline（240–900s，默认 600s）；按 `ctx.Err()` 区分超时与用户取消；保留上游错误与空响应降级 |
| R3 | 各类审查触发之间没有共享预算 | 顾问每 task 上限 `codingAdvisorMaxCallsPerTask = 3`；顾问、产出复核、需求覆盖、计划自审之间没有共享预算；全仓 guiapp 不存在 `ReviewBudget` / `reviewBudget`。账本已有按角色 token/成本，但只是记账不是闸门 | 同一任务四类审查调用可叠加耗时与成本；慢模型或重试时可能超支，且无处记录「因预算跳过」 | 引入按 task/turn 的共享 review 预算（次数 + 总耗时/成本），超限记 `budget_exhausted` 并跳过，不阻塞交付；并发与跨异步复核归属见 §17 S2，预算维度与恢复见 §18 T1；最小版本可先共享只读计数器 + 日志/账本字段，再接硬闸门 |
| R4 | diff 节选范围未定 | `codingAdvisorChanges()` 只输出 diff stat 与文件列表；`corelib/codingagent/gitdiff.go` 的 `GitDiffCommand` 是 `git diff -- .` / `--staged`，`GitDiffInspect` 覆盖整个工作树（含未跟踪清单） | 直接塞 `git diff` 可能把与本轮无关的未提交改动送给顾问，挤占 8000 rune 预算，也扩大上下文暴露面 | 已写入 §15.2 第 5 项：`AdvisorMaxDiffRunes = 3000`；按本轮改动文件 pathspec 过滤，做不到时小节标题明确写「工作区全部未提交改动」；范围写入材料指纹与 ledger；总预算维持 8000 |
| R5 | 同款模型仍会消耗审查槽 | `codingAdvisorSameModelAsTurn` 不短路调用，只把同款事实写进载荷提示；账本以 `self_check` 标注 | 同款建议的独立性有限，却占用 review 槽、增加等待与成本；「已咨询顾问」加同款模型还可能被误读为独立复核 | 两种方案见 §16.4：宿主检测同款后短路为 `self_check`（不发起调用、不出现等待态），或维持调用但在等待态/完成态/账本强制标注「同款自审」。推荐短路；这会改变现有计数语义（是否占每 task 3 次上限、是否记 `advised`），确认采用时须在 §15.2 与测试中写明 |
| R6 | 顾问结论不可处置 | `codingAdvisorLedgerEntry` 只生成 verdict `advised` / `self_check` / `unreviewed`，没有 Issues 字段；`MergeReviewDisposition` 的采纳/修复/拒绝闭环只作用于结构化 issue | 顾问文本意见无法进入逐条 issue 处置闭环；`SummarizeReviewLedger` 的问题发现率/采纳率对顾问口径为空，强行统计会失真 | 短期保持 advisory-only：顾问意见不记 review pass、不伪造 issue 采纳率，指标只记调用次数、模型、耗时、verdict 与主模型是否在后续回复中提及；中期另开变更给顾问输出加结构化 issues，再接入 `MergeReviewDisposition` |

### 16.3 对 §15 的修订与验收补充

| 对象 | 原计划 | 本次修订 | 依据 |
|---|---|---|---|
| §15.2 第 4 项 / §15.3 | 删除 2 分钟专属上限 | 用 `EffectiveTimeoutSec()` 的 ctx deadline 做整次调用总时限（240–900s，默认 600s）；`timeout` 参数只释放调度槽、不能兜底；按 `ctx.Err()` 区分超时与用户取消；上游错误与空响应照旧降级 | R2 |
| §15.2 第 5 项 | 把 diff 节选加入顾问载荷 | 明确范围：本轮改动文件 pathspec 过滤，或小节标题标注「工作区全部未提交改动」；范围进材料指纹与 ledger；`AdvisorMaxDiffRunes = 3000`，总预算 8000 不变 | R4 |

验收补充（本次审查附加验收项，不单列发现）：

- **时间边界**：覆盖 `EffectiveTimeoutSec` 边界：0/负数 → 600s、1–239 → 240s、240/600/900 保持原值、>900 → 900s；超时文案与用户取消文案分离（`context.DeadlineExceeded` 与 `context.Canceled`）；确认 `AwaitResponse` 下调度槽释放不等于调用结束；用户停止能立刻打断等待。
- **diff 范围与材料指纹**：覆盖已跟踪改动、未跟踪文件、无改动、只改无关文件四种情形；有 pathspec 过滤时无关改动不得进入载荷；无过滤时小节标题必须出现「工作区全部未提交改动」；材料指纹随范围变化；`TestBuildAdvisorUserPromptKeepsTheWholePayloadInsideItsBudget` 保持通过。
- **账本与展示**：顾问不计入 `tools` 计数；进行中行不显示失败态；失败行不带 model、不出现「已咨询顾问」；同款若短路则无等待态、不记 `advised`，只记 `self_check`；若维持调用则 UI 与账本必须显式标注「同款自审」。
- **默认配置与口径**：`AppConfigDefaults()` 显式种 `coding_advisor_enabled: true`，显式 `false` 升级保留；文档与设置页不得把「顾问默认开」表述成「产出已复核」；`coding_final_review_enabled` 与 `coding_plan_coverage_check_enabled` 默认值若调整，必须同时更新本节、§14 与默认配置测试。
- **前端性能**：计时组件局部重渲染，不重渲染整个面板；前端 vitest 从 `guiapp/frontend/` 目录运行。

### 16.4 已拍板（3 项，均按选项 A 实施）

| # | 决策点 | 选项 A（推荐） | 选项 B | 影响 |
|---|---|---|---|---|
| 1 | 默认门与「已复核」口径（R1） | 维持 `coding_final_review_enabled` 默认关，在文档与设置 UI 明示「顾问默认开 ≠ 产出已复核」，先观察默认开后的使用率与发现率 | 给产出复核加保守默认触发（如多文件、大 diff、验证失败的高风险改动），先灰度 | 决定默认配置下是否自动发生产出复核，以及如何对外解释默认行为 |
| 2 | 共享审查预算（R3） | 引入按 task/turn 的共享 `ReviewBudget`（次数 + 耗时/成本），超限记 `budget_exhausted` 并跳过 | 暂不加闸门，只在账本与日志记录各类调用及成本，出现超支后再补 | 决定四类审查调用能否叠加超支，以及审计是否完整 |
| 3 | 同款模型（R5） | 宿主短路为 `self_check`：不调用 review 模型、不出现等待态；确认后同步调整计数语义（不占每 task 的 3 次调用上限、不记 `advised`） | 维持调用，等待态、完成态与账本强制标注「同款自审」 | 决定同款配置下是否付费等待一次独立价值有限的咨询；选 A 会改变现有计数语义，须同步 §15.2、账本口径与测试 |

> R2/R4 的结论已并入 §15.2；R6 短期按 advisory-only 执行（顾问意见不入 review pass、不伪造 issue 采纳率），结构化 issues 作为后续独立变更，不单列待拍板。R5 短路方案已确认采用（有意改变计数语义：不发起 review 模型调用、不出现等待态、不占每 task 3 次上限、不记 `advised`，只记 `self_check`），已同步 §15.2、账本口径与测试。

---

## 17. 2026-12-19 第二轮设计审查补充（已落地）

> 性质：**第二轮设计审查记录与优化建议；S1–S4 已于 2026-12-19 落地（见 §15.5），本节保留审查记录原文**。承接 §16，只列 §15/§16 尚未覆盖的新增风险；证据来自 2026-12-19 仓库核对（`guiapp/coding_advisor.go`、`guiapp/coding_final_review.go`、`guiapp/coding_review_ledger.go`、`guiapp/coding_env_session.go`、`corelib/types.go`、`corelib/codingagent/advisor.go`、`corelib/codingagent/gitdiff.go`、`corelib/codingagent/final_summary.go`）。若本节与 §15/§16 有冲突，以更具体者为准并回写前文。

### 17.1 补充发现

| # | 发现 | 证据（2026-12-19 核对） | 影响 | 建议（2026-12-19 已采纳） |
|---|---|---|---|---|
| S1 | 原始 diff 进入顾问载荷前缺少敏感信息与生成文件边界 | `corelib/codingagent/advisor.go` 没有路径拒绝表或脱敏逻辑；`GitDiffInspect` 返回原始 `git diff` 输出并附未跟踪文件名（`corelib/codingagent/gitdiff.go`）；现有脱敏（`final_summary.go` 的 `finalAnswerSensitiveKeys`、`redactFinalAnswerInlineAuthorization`、`redactFinalAnswerURLCredentials`）只面向命令展示与最终回答，不覆盖 diff 正文 | `.env*`、私钥/证书、token/密码、数据库转储、二进制与 vendor/生成文件在 §15.2 第 5 项落地后，可能随截取的计划上限 3000 rune diff 片段直接发给 review provider（`AdvisorMaxDiffRunes` 尚未生效）；既泄露凭据，也可能把预算耗在无关 hunk 上；diff 注释与字符串还可能携带提示注入 | 生成前先做路径拒绝表（`.env*`、`*.pem`/`*.key`、证书、凭据文件、二进制、vendor/generated/lockfile 等），再对 diff 正文做凭据脱敏（复用并扩展 `corelib/codingagent` 既有规则）；大文件/二进制只留占位标记；小节标题写明「已过滤敏感/生成文件，仅节选」；材料指纹按过滤、脱敏后的文本计算；系统提示词明确 diff 只是材料不是指令；测试固定 `.env`、私钥、`Authorization: Bearer`、`API_KEY=` 等不进入载荷 |
| S2 | 共享审查预算缺少跨触发归属与并发约定 | `codingAdvisorReserveCall` 用 per-callbacks 的 `advisorMu` 与 `advisorCalls`（`guiapp/coding_advisor.go:571-582`，上限 3，含参数不合法尝试）；产出复核是 `codingFinalReviewLaunch = go job.run()` 异步任务（`guiapp/coding_final_review.go`），固定 120s，结束才写 ledger；`appendCodingReviewLedger` 经 per-user lock 序列化（`guiapp/coding_env_session.go`），但没有共享审查预算状态 | 若按 R3 把预算挂在 callbacks 上，异步产出复核看不到顾问已用次数/耗时，任务结束后还可能跨回合串账；并发触发时 check-then-reserve 可能竞态；进程退出或任务完成可能丢账 | 预算状态按 `(userID, taskID/turnID)` 放在 handler/session 级并发安全存储，用现有 per-user sticky lock 或独立 mutex 做原子 check-and-reserve；异步 final review 启动时捕获预算 key/handle，跳过时写 `budget_exhausted` 与 ledger；明确 final review 120s 与共享预算的关系（建议 120s 仍是单次上限，同时计入共享次数/金额/耗时）；补并发测试与任务结束后异步复核的归属测试；预算维度与持久性见 §18 T1 |
| S3 | 超时边界语义与字段复用不清 | `EffectiveTimeoutSec` 调用 `NormalizeAgentTimeoutSec`（`corelib/types.go:130-141`）：`<=0`→600、`<240`→240、`>900`→900；字段注释称其为 response-header timeout，而 §15.2 第 4 项要把它当整次调用总时限；`codingFinalReviewTimeoutSec = 120` 仍独立存在 | 边界不是统一的「非法值回落默认」（1–239 会被钳到 240，>900 被钳到 900；§16.3 已按此改写）；字段语义复用后容易与传输层 `ResponseHeaderTimeout`、流式 `TieredStreamTimeouts` 混淆；排队等待是否计入 deadline 未定；不同审查触发分别是 600s / 120s，用户可能困惑 | 在 `coding_advisor.go` 增加专用 helper（如 `codingAdvisorTimeoutSec(cfg)`）并注释为「整次顾问调用总时限（含排队与响应体）」；验收按边界表：0/负→600、1–239→240、240/600/900 原值、>900→900；明确排队等待计入总时限（用户等待有界）；`codingFinalReviewTimeoutSec = 120` 保持独立上限并在 §16/§17 注明各触发上限，除非 R3 另行规定统一预算 |
| S4 | 等待态缺少计时起点、终态清理与本地化契约 | §15.2 第 2 项要新增 `consulting_advisor` 类型、1s 计时和 `codingShownLiveLabel` 保留条件，但未规定：计时基准（`CodingAgentEvent.Ts` 已由 `formatCodingAgentEvent` 自动填充）、组件卸载/终态后的 interval 清理、丢失 `tool_finished` 时的等待行兜底、三语文案；前端既有本地化与性能契约要求局部重渲染与全语言目录 | 重连或慢事件重放时计时可能从 0 重新开始或漂移；取消/超时后若终态事件丢失，等待行与定时器可能一直留在界面上；只加中文文案会在 en/zh-Hant 漏翻；副作用清理不当会导致定时器泄漏或面板级重渲染 | 计时起点用事件 `ts`（未来时间钳到 0，避免本地时钟偏差），无 `ts` 才退回接收时刻；定时器只在最内层计时组件中管理，卸载、`tool_finished`、取消、超时都清理；对缺失终态的等待行加超时兜底或由下一轮次事件收口；文案进 en/zh-Hans/zh-Hant 三语目录（`src/i18n/appTranslations.ts`）；测试覆盖三语、卸载清理、重放事件不重置计时、终态后无残留等待行 |

### 17.2 对 §15/§16 的修订建议

- **§15.2 第 5 项**：在 pathspec/标题范围之外，增加 S1 的敏感与生成文件过滤、正文脱敏，材料指纹按脱敏后的内容计算。
- **§16 R3**：预算归属改为 handler/session 级并发安全状态，明确异步 final review 的预算 key 与 `budget_exhausted` 记录。
- **§15.2 第 4 项 / §16 R2**：补 `EffectiveTimeoutSec` 边界表与「总时限包含排队等待」；保留 final review 120s 为独立单次上限。
- **§15.2 第 2 项 / §16 验收**：补 S4 的计时起点、终态清理与三语要求。

### 17.3 验收补充

- **敏感 diff**：fixtures 覆盖 `.env`、私钥、`Authorization: Bearer`、`API_KEY=`、二进制与 vendor/生成文件；断言敏感值不出现在最终载荷；过滤前后指纹不同且按脱敏后内容稳定；小节标题带「已过滤」说明。
- **并发预算**：同一 task 下并发顾问调用与异步 final review；上限被严格遵守、无竞态与丢更新；`budget_exhausted` 入账；预算 key 不跨回合串用。
- **超时边界**：0/负→600、1–239→240、240/600/900 原值、>900→900；排队延迟消耗总时限；超时与用户取消文案分离；除非 R3 另定，final review 仍为 120s。
- **等待态生命周期**：三语目录 key 齐全；计时基于事件 `ts` 且未来时间钳 0；卸载与终态清理定时器；丢失终态事件有兜底；无面板级重渲染；前端 vitest 从 `guiapp/frontend/` 运行。
- **范围**：本节原为审查补充；上述代码改动已于 2026-12-19 与 §15/§16 一并实施（见 §15.5）。

---

## 18. 2026-12-19 第三轮设计审查补充（已落地）

> 性质：**第三轮设计审查记录与优化建议；T1–T3 已于 2026-12-19 落地（见 §15.5），本节保留审查记录原文**。承接 §17，只列前两轮尚未覆盖的执行语义风险；证据来自 2026-12-19 仓库核对（`guiapp/coding_advisor.go`、`guiapp/coding_subagent.go`、`guiapp/coding_final_review.go`、`guiapp/coding_plan_coverage.go`、`guiapp/llm_request_helper.go`、`guiapp/workflow_v2_integration.go`、`corelib/codingagent/review_ledger.go`）。若与 §15–§17 冲突，以更具体者为准并回写前文；本节是预算、超时/抢占与建议跟进的当前最新口径。

### 18.1 补充发现

| # | 发现 | 证据（2026-12-19 核对） | 影响 | 建议（2026-12-19 已采纳） |
|---|---|---|---|---|
| T1 | 预算维度不可在调用前约束成本，次数上限的 task/turn 归属与持久性不清 | R3 提出「次数 + 总耗时/成本」，但 provider usage/cost 只在响应后由 `usage.applyToLedger` 写入 `ReviewLedgerEntry`；账本无预算/超限字段；`codingAdvisorMaxCallsPerTask` 注释说按 one coding TASK 限 3 次，`codingSubAgentCallbacks.advisorCalls` 注释却写 this turn，且只在 callbacks 内存中，`ExecuteTask` 起始创建（`coding_subagent.go:745`），恢复/重试会重建；全仓无 `ReviewBudget` | 成本/token 在调用前不可知，按成本做前置闸门无法保证；次数只在一次 `ExecuteTask` 内有效，恢复/重试后归零；顾问、final review、覆盖核对、计划自审之间无法审计共享预算；task 级与 turn 级口径混用会导致限额漂移 | 把预算拆成前置可执行闸门（次数、墙钟耗时/截止时间、按载荷 rune 的 token 预警）与事后记账（实际 tokens/成本）；统一 scope 与 key（`(userID, taskID/turnID)`，先明确是 task 还是 turn）；运行时用 handler/session 级原子计数，账本新增 `budget_exhausted`/预算原因；明确重启后从账本重建还是按进程生命周期重置 |
| T2 | 各审查触发的超时/取消/抢占语义不一致，advisor 改造后 `timeout` 参数取值未定义 | §15.2 第 4 项方案给 advisor `ctx` deadline + `AwaitResponse:true` + `YieldSlotOnPreempt:true`；当前 `callCodingAdvisor` 还把 `codingAdvisorTimeout` 传给 `doSimpleLLMRequestWithOptions` 的 `timeout` 参数；产出复核经 `callLightweightLLMOnceWithContextUsage`（maxAttempts=1）→ `doSimpleLLMRequest` 默认 opts，预算到点进入 `beginDetachedSimpleLLMRead`，返回超时但底层请求继续；计划自审 20s、覆盖核对 20s/45s 也走同一 lightweight helper | 同叫「超时」：顾问会硬中止，final review/覆盖核对却在后台继续消耗 token 并记 `unreviewed`/`unchecked`；advisor 若 `timeout` 传旧值或 0，调度槽释放与预算计时行为不同；被抢占的后台复核只记普通失败，无法区分 `preempted`/`budget_exhausted` | 为每类触发明示策略表：前台顾问用总 deadline 硬取消，并明确 `timeout` 参数传同一总时长还是 0（推荐传同一总时长：已核对 `budgetC` 分支先释放 lease 再以 nil lease 等 ctx，不会重复释放，但仍需测试锁定；否则传 0 并注明调度槽由 ctx 取消释放）；后台 final review/覆盖核对要么改为硬预算取消，要么保留 detach 时在账本记 `detached`/`budget_exhausted` 且不丢失账目；抢占/取消/超时原因统一入账 |
| T3 | 多次顾问建议只保留最后一条，跟进闭环不可追溯 | 成功返回后 `codingAdvisorRecordAdvice` 每次覆盖 `advisorLastAdvice`（失败不覆盖）；`codingAdvisorPreviousAdvice` 只返回单条字符串；`AdvisorRequest.PreviousAdvice` 是单字段；载荷「之前收到的建议」priority=7，预算不足时最先被裁；账本只有材料摘要与 verdict，没有建议编号/摘要；单 task 最多 3 次咨询 | 第二次咨询后第一条建议消失，主模型无法按条说明采纳/拒绝；预算紧张时唯一的建议节先被裁，「对之前建议的跟进」落空；重启或续轮后 `advisorLastAdvice` 不持久，历史清空；账本无法回答某条建议是否被跟进 | 若需要多次跟进，改为有界建议列表（如最近 2 条、逐条截断并编号），账本记录 `advice_id`/建议摘要与主模型是否在后续回复中提及；续轮/恢复时从账本恢复最近建议；若决定只保留最后一条，则在 prompt 与 §15.2 第 6 项明确「仅保留最近一条」，不要承诺逐条跟进 |

### 18.2 对 §16/§17 的修订建议

- **§16 R3 / §17 S2**：预算拆成前置闸门与事后记账，统一 task/turn 口径与 key，明确重启恢复策略和 `budget_exhausted` 入账（T1）。
- **§15.2 第 4 项 / §17 S3**：给出各审查触发的超时/取消/抢占策略表，明确 advisor `timeout` 参数取值；final review/覆盖核对的 detach 行为不得静默记成普通超时（T2）。
- **§15.2 第 6 项**：多次咨询的「之前建议」要么改为有界列表并编号入账，要么明确仅保留最近一条（T3）。
- **§16 R6 / §17**：建议跟进与结构化 issue 可以共享 `advice_id` 思路，但短期不要求顾问输出结构化 issues。

### 18.3 验收补充

- **预算可执行性**：调用前闸门只依赖已有信息（次数、墙钟、载荷 rune 预警）；成本只在响应后入账；重启/续轮/重建 callbacks 后计数与账本一致或按已声明策略重置；`budget_exhausted` 可查。
- **超时与抢占**：advisor 的 `timeout` 参数与 `ctx` deadline 一致，deadline 后调度槽释放；final review/覆盖核对在超时、抢占、取消下的底层调用与账本状态一致，不出现「已记 unreviewed 但后台继续消耗且无记录」。
- **建议跟进**：连续多次咨询保留 N 条（或明确只保留最近 1 条），载荷裁剪顺序有测试；账本可追溯建议摘要/编号；续轮或恢复后行为符合声明。
- **范围**：本节原为审查补充；上述改动已于 2026-12-19 与 §15–§17 一并实施（见 §15.5）。
