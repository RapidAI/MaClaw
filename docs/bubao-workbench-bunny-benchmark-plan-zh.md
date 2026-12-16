# 布宝工作台对标 Bunny 的 Review 与借鉴改进计划

> 评估基线：MaClaw 仓库 `main` 分支，commit `4645904e`（2026-12-16），并包含当日工作树里尚未提交的改动
> （运维执行循环 `guiapp/bubao_ops.go`、配置 Schema 化 `guiapp/config_schema_patch.go`、
> 异常台账 `guiapp/bubao_incident.go`、数据面扩展 `guiapp/bubao_data_manage_ext.go`，
> 以及 P0-3 第一阶段落地代码：`guiapp/bubao_permission.go`、前端 `BubaoPermissionModeMenu.tsx` / `bubaoPermission.ts`）。
> 文中指向这些文件的引用是工作树新增代码，不是已提交基线。
> 参照对象：MiniMax Code 官方文档中的 Bunny 助手（中国区文档，2026-12-16 查阅）：
> [认识 Bunny](https://agent.minimaxi.com/docs/bunny/overview.md)、
> [快速开始](https://agent.minimaxi.com/docs/bunny/quick-start.md)、
> [多事项推进与长对话](https://agent.minimaxi.com/docs/bunny/multi-item-and-long-chats.md)、
> [定时任务与远程协作](https://agent.minimaxi.com/docs/bunny/schedules-and-remote.md)、
> [模型搭配与额度](https://agent.minimaxi.com/docs/bunny/models-and-quota.md)、
> [安全确认与常见问题](https://agent.minimaxi.com/docs/bunny/security-and-faq.md)。
>
> 口径：只采信 Bunny 文档里的**行为描述**，不引用任何宣传数字；布宝侧的每条判断都有代码位置。
> 本文是代码勘查结论，不含运行期实测；涉及 UI 的改动验收时需走 `bubao-workbench-preview.html` 或实际启动验证。
> 相关既有文档：[Loomy 对标计划](./bubao-workbench-wow-assistant-improvement-plan-zh.md)、
> [跨任务调度设计](./bubao-cross-task-dispatch-zh.md)、[画像计划](./bubao-profile-improvement-plan-zh.md)。
>
> 修订：v2（2026-12-16）——按评审意见补公共设计约定、四档授权映射与派发快照、待处理宿主聚合接口、
> 巡检独立调度类型、画像模板场景注册表与开放默认值。
> 修订：v3（2026-12-16）——按含未提交改动的最新代码核对：补运维执行循环（`BubaoOpsTurn` / `BubaoOpsConfirm`）、
> 配置 Schema 化（`config.schema` / `applySchemaConfigField`）、异常台账（`bubao_incident.go`）与数据面新动作；
> 更新 `BubaoWorkbench.tsx` 行号；P0-1 纳入运维待确认提案、P0-3 划清两层确认门、P0-4 接入 `task.progress` 读动作与异常台账、
> P1-1 / P1-4 / P2-1 配置落点改为 Schema 规则，§5 补两条开放默认。
> 修订：v4（2026-12-16）——对照 P0-3 第一阶段落地后的最新代码复核：更新授权选择框已实现范围与过渡实现
> （独立四档组件只复用风险确认框、模块内存选择、`permission_mode` 透传、任务 owner 黏性钉定与 `pinnedTaskFullAccess`），
> 补「3B 待做」与设计收敛方向（全派发路径快照、必确认分类硬拦截、任务侧快照存储、可见性与审计）；
> 刷新 `BubaoWorkbench.tsx` / `bubao_ops.go` 等行号；§5 增加 3 条开放默认。
> 修订：v5（2026-12-16）——第二轮对照代码补实现约束：P0-1 复用既有脱敏与 `PendingActions` 形状；
> P0-2 落点对齐 `bubao_chat_state_sqlite.go` 的 `bubao_chat_meta` / `bubao_chat_messages` 表与原子快照时机；
> P0-4 补 MCP 状态词映射缺口、步骤/检查字段（`retryable` / `block_reason` / `stale` / `Stop`）与目录/测试接线；
> P1-4 不重载 `TaskType`（只接受 reminder/process）改用独立 `Kind`；P1-5 不并行引入 `scene`，统一扩展现有 `class`。
> 修订：v6（2026-12-16）——第三轮对照代码修正设计落点与行号：P0-1 直接复用 `bubaoPlanApproveOffer` / `bubaoPlanKindStaysWithPerson`
> 判「哪些确认要人等」并补 `waiting_review` 项；P0-3 必确认硬拦截改在 `security_firewall.go` 的 `PolicyAsk→PolicyAudit`
> 与 unattended 重写之前（同时绕开会话批准缓存与无确认通道自动放行），补全 `confirmation_kind` 实际枚举；
> P0-4 按代码纠正 `blocked_unknown`（未知状态词）与 `waiting_review`（待审阅）语义并把 `Stop` 扩为真实字段；
> P1-3 摘要表落 `bubao_chat_state.db`、与 P0-2 同锁原子快照；P2-1 补队列与 watcher 槽位/配置归一/重启恢复约束；
> 刷新 `BubaoWorkbench.tsx:3698`、`:410` 与 `bubao_tasks.go:193` 等行号。
> 修订：v7（2026-12-16）——第四轮对照代码修正设计前提：P0-3 3B-1 区分「本机执行」与「远端执行」——
> 云工作区（agent 留在本机）与远程编程（本机任务记录）可钉定，云端 agent / 远程设备由对方执行、本机
> `stampFullControl` 不参与，不能伪造本地快照，须在视图标明「由远端决定」；必确认硬拦截改在 `Check` 最前独立成支
> （不能只钉 `PolicyAsk`：relaxed/developer 模式与 `analyzer == nil` 会直接放行）；P0-1 补观察名单快照来源与事件/绑定行号；
> P0-4 补 `BubaoOpsStep` 与运维提示词也要加 `detail`；P1-1 去掉链路上不存在的 `effort` 字段；
> P1-5 明确 `bubaoProfileKey` 不能把 class 编进 key，改按 `(key, class)` 缓存并新增切换绑定。

---

## 0. 结论摘要

布宝的执行层已经很强：一个主对话做意图判读 → 派独立 MCP 任务 → 后台 watcher 盯 → 结果不达标自改进
→ 主动汇报；还具备拆解、运行中插需求、按任务选模型、跨任务调度、连接器可见、每日汇总、开机画像、
手机只读进度。**Bunny 文档里的大部分「执行能力」，布宝已具备，不需要重做。**
工作树里又落地了三块底座：宿主运维执行循环（`BubaoOpsTurn` / `BubaoOpsConfirm`）、配置 Schema 化与异常台账，
本计划的改进项直接建在它们上面；同时 P0-3 第一阶段（工作台四档授权选择框 + 本地任务钉定）已开始落地。

真正的差距集中在**协调者层的连续性与收口**上：

| # | Bunny 的做法 | 布宝现状（证据） | 判定 |
| --- | --- | --- | --- |
| 1 | 同一个主对话长期延续；长对话自动整理较早记录；`/new-bunny` 只清历史 | 每次启动**清史**：只继承汇报去重名册与序号，旧对话不装回（`guiapp/frontend/src/components/layout/bubaoChat.ts:187`，AGENTS.md「布宝工作台启动清史」）；对话存档只在单次会话内积累 | **缺口（P0-2 + P1-3）** |
| 2 | 输入框上方「任务状态条」集中提醒等你批准 / 等你回答 / 中断 | 输入区有补充目标、草稿、文件、语音、授权选择框、模型 chip、发送（动作条 `BubaoWorkbench.tsx:3650`，授权选择框 `:3695`）；待处理只能到右侧板面「待处理」段或聊天汇报气泡里找（`BubaoBoardPanel.tsx:1106-1112`） | **缺口（P0）** |
| 3 | 模型搭配：助手模型 × 任务模型，四档预设（快速/均衡/极致/自定义），改设置只影响新任务 | 有布宝助手模型 pin（`guiapp/bubao_model.go:95`，设置面板 `BubaoModelAssignment.tsx:47`）；任务模型只有输入区「下一件活」临时选择（`BubaoWorkbench.tsx:410`、`:3724`），无持久预设、无全局默认任务模型，未选时回落到当前服务商默认（`guiapp/bubao_tasks.go:193`） | **部分缺口（P1）** |
| 4 | 事项：有名称、目标、关联项目、`context.md` 简报与持久资料，跨任务存活；自动聚合，手动设置优先 | 产品已退役「事项」一词（`guiapp/bubao_reply.go:684`，`guiapp/bubao_report.go:494` 会替换）；板面行是内存态，启动即空（AGENTS.md 启动清史）；任务记录段每次从真实任务清单现读（`BubaoBoardPanel.tsx:1188`） | **缺口，但形态需改造（P1）** |
| 5 | 最多 20 项独立任务同时运行，超了排队并提示「排队中」 | watcher 同时观察上限 64、单轮检查并发 8（`guiapp/bubao_watch.go:57`）；工作台层未见执行并发上限与明确排队态 | **待核实（P2）** |
| 6 | 四档授权模式（含「始终授权」）统一作用于主对话与派发任务；常规工具可免确认；三类必确认；账号敏感本人操作 | 第一阶段已落地：工作台输入区四档选择框（`BubaoPermissionModeMenu.tsx`、`BubaoWorkbench.tsx:3698`，只复用 `AssistantPermissionModeMenu.tsx` 的 `FullControlConfirmDialog`）+ 风险确认、会话级选择（重启复位）、`permission_mode` 经 `BubaoCreateRoutedTask` 透传（`BubaoCreateTaskOptions.PermissionMode` / `mcpCreateArgs.PermissionMode`）并在本地任务创建时钉到任务 owner（`guiapp/bubao_permission.go`、`mcp_tasks.go:547`、`coding_env_session.go:1125`）、`stampFullControl` 按钉定档位裁决（`security_firewall.go:200`）；仍缺其余本地派发路径与自动流程快照、远端执行边界（云代理/远程设备本机无法强制）、必确认两类硬拦截、板面档位标签与审计（P0-3 3B） | **第一阶段已落地，红线未闭环（P0-3）** |
| 7 | 先检查结果再汇报、整理产物、关键操作等人 | 已有 watcher + 自我改进循环（`guiapp/bubao_improve.go:211`，上限 2 轮）+ 富汇报；计划确认门由布宝自动批 | **已有，不重做** |
| 8 | 主对话交代即拆解、运行中补充、IM 远程回传、定时任务、电脑操控 | 已有：拆解门（`bubao_breakdown.go:160`）、插需求（`bubao_steer.go:48`）、跨任务调度（`bubao_dispatch.go:268/319`）、连接器、每日汇总、手机只读、远程 | **已有，不重做** |
| 9 | 长对话逐轮总结：每轮整理较早聊天记录，不丢进展、习惯与文件 | 无滚动摘要；协调者只取最近几条聊天文本（`BubaoWorkbench.tsx:2394`）；活窗口 40 条、归档 200 条且启动清史 | **借鉴（P1-3）** |
| 10 | 主动定时巡场：到点查看项目/任务进展并给出下一步安排 | 有用户配置的定时任务与每日汇总；跨任务调度目前只在用户开口时触发（`docs/bubao-cross-task-dispatch-zh.md`） | **借鉴（P1-4）** |
| 11 | 开场模板卡片（内容创作、新闻简报等）按场景引导 | 无独立模板卡；已有开机画像卡（画像 + 可点选建议），建议必须点名画像里的项目（`guiapp/bubao_profile.go:136/157`） | **合并为画像驱动的模板（P1-5）** |
| 12 | 能随时查指定任务「做到哪一步、进展如何、当前在做什么」 | `BubaoTaskStatus(projectPath)`（`guiapp/bubao_status.go:53`）只返回状态、最后一段输出、轮次与起止时间；数据面 `task.read`（`guiapp/bubao_data_manage.go:436`）只回基础字段；任务视图已有的 `steps` / `checks` / `children` / 确认信息没被取用；前端仅在状态问句里单次调用（`BubaoWorkbench.tsx:2437`），运维循环目前只接 `config` 意图（`:2868`）；无统一进度视图与宿主推导的「当前在做啥」 | **缺口（P0-4）** |

**建议顺序**：

1. **P0-1 待处理状态条**：改动小、风险低，直接对应 Bunny 最值得借鉴的「关键操作等你拍板」入口。
2. **P0-2 上一场可找回 + 显式「新开一场」**：保留既有「启动即新会话」的清爽，同时补回「长期延续」。
3. **P0-3 工作台授权模式（含「始终授权」）**：第一阶段（四档选择框、风险确认、`permission_mode` 透传、本地任务钉定与裁决）已在工作树落地；剩余 3B（全派发路径快照、必确认两类硬拦截、板面标签与审计、任务侧快照存储）完成后才能声称安全红线闭环。
4. **P0-4 任务进度查询**：给布宝一个宿主进度快照接口与可调用能力，能回答指定任务「做到哪一步、进展如何、当前在做什么、停在哪」，所有结论来自任务视图与异常台账事实而非猜测，并登记为数据目录读动作 `task.progress` 供运维循环/巡场复用。
5. **P1-1 模型搭配预设 + 全局默认任务模型**：把现有「下一件活选模型」升级成可保存的搭配。
6. **P1-2 持续工作线（事项的兼容形态）**：价值最大也最重，需先拍板命名与范围。
7. **P1-3 逐轮长对话摘要**：每轮完成后滚动更新对话摘要，补齐「长对话自动整理较早记录」，与 P0-2 的「上一场/接着聊」衔接。
8. **P1-4 主动定时巡场**：按用户设定的频率唤醒，宿主采集任务与项目事实，模型给出观察与安排建议；派活仍过确认门。
9. **P1-5 开机推荐统一（画像驱动的模板卡片）**：把 Bunny 式开场模板卡片并入画像卡 —— 模板只做场景，画像提供项目、时机与理由；画像不足时才退回通用模板兜底。
10. **P2-1 并发上限与排队态**：先核实 MCP 任务层是否已有并发/队列控制，再决定是否加工作台层上限。

---

## 1. 布宝工作台现状盘点（Review）

### 1.1 已经做对、不要动的部分

- **协调者/执行者分层**：主对话在 `BubaoWorkbench.tsx` + `bubaoSteward.ts` 做意图判读与派发，
  任务在独立目录/独立会话里执行，watcher 在后端不随界面卸载（AGENTS.md「布宝任务 watcher」）。
  这与 Bunny「主对话 + 独立任务会话」同构。
- **主动汇报与自我改进**：watcher 10s 轮询、去重、安静期 60s；结果对照用户原话判断，不达标自动改进最多 2 轮并每轮说明。
- **安全优先的回话与确认**：宿主句点名任务、禁止模板/许诺句；拆解与跨任务调度都过确认门；
  现有确认门与「删除/密钥/部署/花钱」四道门（授权档位的改写与归类见 P0-3）。
- **任务侧功能完整**：补充需求、暂停/取消、按任务选模型及显式回落标记、连接器可见、资料按类型筛选。
- **工作台授权选择框（工作树新增，P0-3 第一阶段）**：输入区动作条左侧四档选择（`BubaoPermissionModeMenu.tsx`），
  选择存模块内存、重启回「跟随全局」；显式档位经 `BubaoCreateRoutedTask` 传 `permission_mode`，本地任务创建时
  钉到任务 owner 的黏性记录（`TaskPermissionPinned`），`stampFullControl` 按钉定档位裁决且不写全局开关；
  云端/远程与自动流程快照、必确认两类硬拦截、板面标签与审计仍待 P0-3 3B 补齐。
- **宿主运维执行循环（工作树新增，勿重做）**：`BubaoOpsTurn`（`guiapp/bubao_ops.go:174`）是有界 ReAct 回合——
  最多 5 轮、每轮 6 个动作、全程 12 个动作，单次模型 25s、整回合 100s；模型输出严格 JSON `{handled, reply, actions}`，
  动作只认 `BubaoDataCatalog()` 登记过的；读动作宿主直读回填，写动作宿主执行（配置写后快照→读回核对→不符回滚）；
  模型自己写的 `confirm` 一律被清掉（`guiapp/bubao_ops.go:233`），碰到 `RequiresConfirm` 或 `config.patch` 涉及密钥键就停在
  `needs_confirm`，生成进程内 `pending_token`（TTL 10 分钟、单次使用），只有 `BubaoOpsConfirm`（`:291`）在用户点头后执行；
  第一轮模型不可用 / 不接手 / 无动作一律返回 `not_handled`，前端回退原派活路径（`BubaoWorkbench.tsx:2868`）。
- **配置 Schema 化（工作树新增，勿重做）**：`AppConfig` 的反射 Schema（`corelib/config` 的 `AppConfigFieldMap`）成为配置可写性的
  单一来源；`PatchConfigFields` 的默认分支落到 `applySchemaConfigField`（`guiapp/app.go:11001`、`guiapp/config_schema_patch.go:136`），
  保护名单 `schemaConfigFieldPatchDenied` 与结构化白名单 `schemaConfigStructuredSwitchKeys`（`:67`）决定拒绝或放行；
  密钥判定用 `bubaoConfigSecretKey`（`:111`，含 schema `Secret`、`acp_agent_env` / `authorization` / `cookie` 等）。数据面新增
  `config.schema`（列出 key / type / title / description / secret / scope / mutable / patchable / restart_required / tab 与 schema 版本）、
  `config.read` 支持 `query` 过滤并递归脱敏（含 `headers` / `env` / `auth_params` 容器与 URL 内嵌凭据）。
- **异常台账（工作树新增，勿重做）**：`<data_dir>/bubao_incidents.json`（`guiapp/bubao_incident.go`），同 `kind|target` 未处理只累加
  `attempts`、字段有 rune 上限；watcher 在唯一汇报出口 `emitBubaoTaskStatus`（`guiapp/bubao_watch.go:1177`，调用点 `:1186`）
  记 `task_failed` / `task_stalled` / `task_takeover` / `task_unimprovable`，完成 / 改进成功结案；配置写失败记 `config_patch_failed`，
  运维动作失败记 `ops_action_failed` / `ops_turn_failed`。数据面新增 `incident.list`（可按 open / resolved 过滤）、
  `incident.read`、`incident.resolve`；运维循环提示词已教模型读台账、处理完标掉。
- **数据面读/写动作（工作树新增）**：目录见 `guiapp/bubao_data_manage.go:69`；写动作新增 `task.retry`、`task.improve`；
  读动作集合由 `bubaoDataActionIsRead`（`guiapp/bubao_data_manage_ext.go:47`）统一判定（任务 / 排期 / 配置 / Skill / MCP / 会话 /
  记忆 / 知识库 / 异常），运维循环靠它而不是信模型声明的 `mode`。

### 1.2 与 Bunny 的差距细节

#### A. 主对话没有跨启动的连续性

- 水合函数 `hydrateBubaoChatFromBackend`（`bubaoChat.ts:187`）明确是「启动清屏」：旧对话、旧画像卡、
  旧汇报气泡都不装回，只恢复 `spokenKeys` 与序号；首次有新内容落盘时整表覆盖旧存档。
- 活窗口 40 条、归档上限 200 条（`bubaoChat.ts:95`、`:97`），「查看历史消息」只在单次会话内有意义。
- 结果是：隔天回来，用户看不到昨天布宝说过什么、答应过什么；只能靠任务记录与文件自己回忆。
  Bunny 的「隔几天回来直接提事项名称就能接着聊」「`/new-bunny` 只清历史」正是补这个。
- 注意：启动清史是**有意设计**（避免每次启动顶着一屏旧对话），不是 bug。改进不应直接回退它。

#### B. 需要用户处理的事没有统一入口

- 输入区上方没有聚合条。任务停在确认/提问时，只能靠：watcher 的 attention 汇报气泡、右侧板面「待处理」段、
  或用户自己点进任务。
- 计划确认门已被布宝自动批准，不需要打扰用户；但其他确认（scope / critical / 询问 / 提交确认等）
  确实需要人，目前没有「一眼看到几件在等我、分别是什么」的固定位置。
- 板面行是内存态，启动即空；待处理的真实状态需要从任务视图/汇报重建，不能只读板面数组。

#### C. 模型搭配是「点状的」，不是「档位化的」

- 助手模型：全局 pin（`ResolveBubaoAssistantModel`），设置入口在 LLM 配置面板的 `BubaoModelAssignment`。
- 任务模型：只有输入区一次性选择（`modelPick`，`BubaoWorkbench.tsx:410`），随 `BubaoCreateTaskOptions.Provider/Model`
  传给新建任务；未选时任务走「当前服务商 + 默认模型」（`bubaoDefaultTaskModelFrom`，`bubao_tasks.go:193`）。
- 缺的是：一个保存下来的任务模型默认值，以及「助手模型 × 任务模型」成组的档位；用户每次都要重新挑，
  也无法把「日常用便宜快模型、复杂活用强模型」变成一次设置。

#### D. 没有持久的工作线/主题对象

- 现有持久事实只有：任务目录与产品文件（磁盘）、任务实时清单（`ListTasks`）、每日画像卡（`bubao_profile_briefing.json`）、
  聊天存档（启动即清）。
- 「一件事跨好几天、由很多个任务推进」这件事没有对象承接：目标、约束、关联项目、简报都要每次重说；
  用户手动写过的口径（如输出格式、口径、不要动某个目录）无法自动沿用到后续任务。
- 产品已退役「事项」一词，因此不能直接复刻 Bunny 的「事项」命名；需要换一个与现有任务语境不冲突的名字。

#### E. 并发与排队

- `bubaoWatchMaxTasks = 64` 只是观察上限，不是执行并发上限；单轮检查并发 8 只是为了不互相拖慢。
- Bunny 的「20 项上限 + 排队中提示」对应到布宝，需要先确认 MCP 任务层有没有并发控制与队列；
  若没有，直接放开派发可能出现「都显示进行中、其实都在等模型」的假象。此项先核实再立项。

#### F. 授权档位已接上选择框，但红线与全链路尚未闭环

- MaClaw 已有成熟的权限模式：AI 助手输入区可选择 `request`（逐次请求）/ `workspace`（工作区内信任）/
  `full`（完全访问）（`frontend/src/components/ai/AssistantInputComposerTypes.ts:9`），切到 full 前有
  风险告知确认框（`AssistantPermissionModeMenu.tsx` 的 `FullControlConfirmDialog`，已导出并新增
  `persistenceNote` 供工作台覆盖持久化说明）；后端由 `codingWorkbenchPermissionMode`
  （`guiapp/coding_env_session.go:1331`）与全局 `SubAgentFullAccess`
  （`guiapp/coding_subagent_scope_approval.go:1025` 的 `isSubAgentFullAccessGranted`）裁决。
- P0-3 第一阶段已落地：工作台输入区左侧新增四档选择框（`BubaoPermissionModeMenu.tsx`，位置在
  `BubaoWorkbench.tsx:3698`），选择存模块内存（`bubaoPermission.ts`），重启回「跟随全局」；显式档位经
  `BubaoCreateRoutedTask` 的 `permission_mode` 透传（`guiapp/mcp_protocol.go:44` 的 `mcpCreateArgs` 已加字段），
  在本地任务创建时钉进任务 owner 的黏性记录（`TaskPermissionPinned`），`stampFullControl`
  （`guiapp/security_firewall.go:200`）按钉定档位裁决，不写全局开关。
- 仍未闭环：`mcpCreateTaskBody`（`mcp_tasks.go:478`）里有四条提前返回的创建分支（云工作区 / 远程编程 /
  远程设备 / 云端 agent），都没钉档位——其中云工作区与远程编程的执行仍在本机、`stampFullControl` 会生效，钉定可落地；
  云端 agent（`mcpCreateCloudAgentTask`，`mcp_tasks.go:899`）与远程设备（`mcpCreateRemoteDeviceTask`，`:715`）
  由对方机器/云端跑回合（本地记录标记为委派），本机 `stampFullControl` 根本不参与，不能假装钉定生效；
  自动流程（改进、重试、拆解、调度、定时、巡场、IM/远控）尚未统一取派发快照；必确认两类仍只有
  既有 PolicyEngine 的硬拒绝兜底，没有按「合并/推送/对外发送/公开部署/删除/项目外改动」逐项映射成任何档位都
  必确认的强制拦截；板面任务行没有档位标签，钉定也没有审计；任务快照暂借纯编程页签的黏性记录存储
  （30 天过期、与纯编程输入框共用 owner 记录），存在耦合。详见 P0-3「3B 待做」。
- 因此 P0-3 不是新造权限引擎，而是把现有档位接到布宝，并把安全边界写清楚；当前只是第一段接线，
  红线闭环仍要按 3B 补齐。

#### G. 长对话没有摘要层

- 现在没有滚动摘要：协调者每次只拿最近几条聊天文本（`bubaoRecentChatTexts`，`BubaoWorkbench.tsx:2394`），
  活窗口 40 条 + 归档 200 条（`bubaoChat.ts:95/97`），启动即清史。
- 这意味着对话一旦变长或跨天续聊，要么丢掉早先的口径与决定，要么把整段历史塞给模型。Bunny 的做法是
  **逐轮整理较早记录**，保留进展、习惯与文件线索。布宝需要补一层由宿主维护、逐轮增量更新的滚动摘要。

#### H. 没有定时巡场入口

- 已有定时任务通道（到点执行用户预定的动作）与「每日汇总」（M7），但没有任何「到点主动看一遍项目和任务，
  指出下一步该做什么」的巡检层；跨任务调度（`bubao_dispatch.go`）只在用户开口时触发。
- Bunny 在定时任务唤醒后会查看相关事项与上下文并给出安排。布宝复用它已有的三段能力即可：
  宿主采集事实（调度调查 + 项目画像）、模型判断、确认门派活 —— 缺的只是「定时触发」和「把结论摆回主对话/建议卡」。

---

## 2. 借鉴改进计划

### 2.0 设计基线与公共约定（所有改进项共用）

| 约定 | 内容 |
| --- | --- |
| 权威分工 | 宿主给事实并做写入，模型只做判断与措辞；模型说的任务、项目、文件都要过宿主的接地/白名单校验，接不上就丢，不修 |
| 单一事实源 | 同一状态只从一个权威处读：任务状态走 MCP 任务视图，待处理走宿主聚合接口，异常走异常台账（`bubao_incidents.json`），配置可写性走 `config.schema`，工作线与对话摘要各有一个 store；前端不自己拼事实，不从聊天气泡反推状态 |
| 动作准入 | 布宝经数据面/运维循环能做的每个动作都必须在 `BubaoDataCatalog()` 登记；读动作同步进 `bubaoDataActionIsRead`，写动作落到 `bubaoDataApply` 的既有后端能力上；未登记一律拒绝，模型声明的 `mode` 与 `confirm` 不作数 |
| 两层确认门分开 | 任务内确认门（派发出去的任务执行时的确认节奏，由 P0-3 授权档位裁决）与宿主动作确认门（布宝自己改配置 / 删数据 / 动密钥，`RequiresConfirm` 或密钥字段触发 `pending_token`）分开；后者属必确认 / 本人操作，任何授权档位都不能跳过 |
| 一个状态词表 | 板面、待处理条、巡场、汇报、watcher 共用同一套（进行中 / 待处理 / 需要处理 / 已结束 / 排队中）；「需要处理」以任务视图的 confirmation 现状为准 |
| 档位快照 | 授权档位（P0-3）在**派发那一刻**解析并钉在任务上；改档位只影响之后派发的任务；用户手势新派发取工作台当前档位，自动续跑（改进/重试/巡场/定时/拆解/调度）沿用任务快照、不得升档；过渡实现存任务 owner 黏性记录 + `TaskPermissionPinned`，目标态收敛到任务元数据单字段 |
| 可追溯与兼容 | 新持久对象带 schema/文案版本号与幂等迁移；旧库缺列走幂等补列（库表，先例 `bubao_chat_state_sqlite.go:88`）或缺失即默认（配置），旧存档必须仍能打开；同库新表复用既有互斥锁（如 `bubaoChatStateMu`），锁内 helper 用 `...Locked` 后缀避免重复加锁死锁 |
| 后台判断的形状 | 新增的摘要、巡场、场景推荐都不阻塞用户当前轮：有超时、失败保留上一版、按版本号丢弃过期结果、有每日/每次调用上限 |
| 事件双侧同步 | 任何新事件必须同时在 `guiapp/events.go` 与 `frontend/src/constants/events.ts` 登记；后端可拉取兜底（像画像卡的 catch-up），不只靠推送 |
| 每项的最小闭环 | 先做「创建/读取/写入 + 一条可验证用例」，批量、自动扩权、跨端交互后置 |

---

### P0-1 输入区上方「待处理状态条」（对标 Bunny 任务状态条）

**目标**：只要有任何任务停下來等人（批准 / 回答 / 中断 / 重试用完待接管），输入框上方固定出现一条紧凑状态条，
点击直达处理位置，不再要求用户去右侧板面翻。

**做法**

1. **数据源是宿主聚合接口，不读聊天气泡**：新增只读绑定 `BubaoPendingActions()`，由后端汇总两类来源：
   - 任务类：遍历观察名单与相关任务视图（`mcpGetTask`），筛出「停在等人确认/回答/审阅」的任务，返回
     `{ kind: "task", path, runId, name, confirmationKind, confirmationId, version, reasonText, canSteer, updatedAt }`。
     **「要不要人等」不另写一份判断**：直接复用 watcher 已有的 `bubaoPlanApproveOffer`（`guiapp/bubao_watch.go:665`）与
     `bubaoPlanKindStaysWithPerson`（`:692`）——`bubaoPlanApproveOffer` 认得出的计划卡（本地 `plan`，以及云端
     命令含「按计划开始」或确认编号带 `plan-approval;` 前缀的 `ask`）已被布宝自动批，不进状态条；
     `plan_review` / `plan_dialogue` / `commit` / `confirm` / `recovery` / `scope` / `critical` / `desktop` /
     `unfinished` / `session` 都留在人这边，要进。`status = waiting_review`（子任务结果待审阅，没有确认卡）单独作为
     「待你审阅」项，`confirmationKind = ""`、原因取视图 text 摘要、动作是打开任务看结果；
     `blocked_unknown` 不算「等人」（它只是后端状态词不认识，见 P0-4），不放进状态条。
     **任务来源不要去猜**：watcher 的 `bubaoWatchEntry`（`guiapp/bubao_watch.go:93`）已经缓存每件被观察任务的
     `lastView`（`mcpTaskView`，`:144-145`），并已有 `bubaoWatchPaths()`（`:170`）；宿主聚合接口在
     `bubaoWatch.Lock` 下取一份 `lastView` 快照（新增只读 helper，不改 watcher 状态），再和 `a.ListTasks`
     （`guiapp/app_project_search.go:516`）里不在观察名单的待确认/待审阅任务合并去重；只有当 `lastView` 过期
     （例如 `seenAt` 超过一个轮询周期）或点击「去处理」前校验 `version` 时才逐件 `mcpGetTask`，
     不要每次刷新对 64 件观察任务各发一次 MCP 查询。
   - 运维类：枚举 `bubaoOpsPendingStore`（`guiapp/bubao_ops.go:146`）里未过期的 `needs_confirm` 提案（原始结构只有
     `token / actions / reply / createdAt`，`:138-143`，`actions` 可能含未脱敏密钥字段），返回
     `{ kind: "ops", token, title, actions, reply, expiresAt, createdAt }`；其中 `actions` 必须复用
     `bubaoOpsRedactSteps`（`:507`，`BubaoOpsTurnResult.PendingActions` 在 `:258` 就是用它生成）产出与
     `PendingActions` 同形状的脱敏 `BubaoOpsStep[]`，绝不把原始 `Fields` / `Entry` 发给前端。现在只有存入与取出
     （`guiapp/bubao_ops.go:621-640`），需补一个非消费的只读列举函数 `bubaoOpsListPending()`：返回脱敏副本、清掉过期项，
     不删有效提案、不改变单次使用语义（仍只有 `BubaoOpsConfirm` 经 `bubaoOpsTakePending` 消费）。TTL 沿用 10 分钟
     （`guiapp/bubao_ops.go:46-47`），过期项在列举时顺手清掉；进程重启后提案消失（见 §5 #10）。
   前端不从 `bubao:task-status` 汇报气泡或内存板面行拼待处理。两类项合计最多显示 3 项，其余折叠。
2. **刷新与过期校验**：挂载时拉一次；收到 `bubao:task-status`（`guiapp/events.go:137`，前端
   `guiapp/frontend/src/constants/events.ts:213`）时重拉（节流 1–2s）；窗口获得焦点时重拉；
   运维回合返回 `needs_confirm`（`BubaoOpsTurnResult.PendingToken` 已有值，前端落在 `StewardPlan.opsToken`）、
   或用户在聊天确认卡点了确认（`BubaoWorkbench.tsx:3014` 调 `bubaoOpsConfirm`）之后也重拉。
   点击「去处理」前带 `version` 再校验一次，任务已继续/结束就不打开过期确认，直接从列表移除；
   运维项以 `expiresAt` 为准，过点自动消失，不显示已失效令牌。
3. **状态条形态**：输入区上方固定一行，最多显示 3 项，其余折叠成「还有 N 件待处理」可展开；
   每项 = 任务名 + 一句原因（如「等你确认是否删除 3 个文件」）+ 动作：
   - 「去处理」：任务项打开该任务并定位到确认位置（沿用现有打开任务/归家契约）；
     运维项把焦点带到聊天里那张确认卡（由 `StewardPlan.opsToken` 驱动、点确认才调 `bubaoOpsConfirm`），状态条本身不替用户点确认；
   - `canSteer` 的运行中任务给「补充需求」（复用既有绑定 `BubaoSteerTask`，`guiapp/frontend/wailsjs/go/main/App.d.ts:3079-3080`，Go 侧 `guiapp/bubao_steer.go`）。
4. 与现有通道分工：板面「待处理」段保留；盖子关闭时的未读角标与 toast 保留；状态条不新增推送。
5. 重启后经聚合接口重建，不依赖内存板面行；空列表不渲染占位条。

**边界与红线**

- 不把布宝自动能做的事（编程计划确认）列进来制造噪音。
- 不自动替用户点确认；状态条只是入口。
- 不修改任务内确认门与四道安全门（授权档位改写属于 P0-3，不在本项）。
- 文案遵守「布宝的回话：不能是模板」：点名任务，不写「有一项任务需要您处理」这类空壳。

**验收**

- 某任务停在非计划类确认上：输入框上方出现该项，显示任务名与原因；点「去处理」进入该任务对应确认位置。
- 布宝自动批准的计划确认不会出现在状态条。
- 任务处理完或取消后状态条项自动消失；重启应用后仍在等的任务能重新出现。
- 无待处理事项时状态条不占位、不渲染空白条。
- 布宝经运维循环要改密钥配置或删任务而停在确认门：状态条出现对应项（点名动作与目标，不显示密钥值），10 分钟内有效；
  用户在确认卡点头执行后该条消失，过期或重启应用后不残留失效项。

**测试落点**：新增 `BubaoPendingBar` 组件测试（数据聚合、排除计划门、ops 项过期隐藏、点击跳转、空态不渲染）；
`bubaoWorkbench.test.tsx` 增加「停在确认上的任务出现在输入区上方」「ops 确认卡出现后状态条同步」；
Go 侧沿用 `bubao_watch_test.go` / `bubao_status_test.go` 的视图用例，只补一条「待处理从任务视图重建」；
`bubao_ops_test.go` 补运维待确认提案列举（只列未过期、脱敏、不泄露原值、确认后消失）。

---

### P0-2 上一场可找回 + 显式「新开一场」（对标 Bunny 长期主对话 / `/new-bunny`）

**目标**：保留「启动即新会话」的默认清爽，同时让用户能找回上一场对话、把「同一件事」接着说下去；
「新开一场」与「清空屏幕」语义分开。

**做法**

1. **场次与快照时机**：一次「场次」= 启动清史后到下一次启动或手动「新开一场」之间的对话。
   现有 `bubao_chat_state.db` 已是 sqlite 行表（`bubao_chat_meta` + `bubao_chat_messages`，location 0 热窗口 / 1 归档，
   `guiapp/bubao_chat_state_sqlite.go:27-43`；老库补列先例见 `:88` 的 `task_key` 迁移），同库新增历史表 `bubao_chat_sessions` 与 `bubao_chat_session_messages`
   （`CREATE TABLE IF NOT EXISTS` 幂等迁移，随数据目录迁移），不要另开第二个数据库；当前活跃存档仍由前端唯一写入。
   快照在**后端同一把 `bubaoChatStateMu` 锁内原子完成**：新增绑定 `BubaoChatRotateSession({ reason: "startup" | "new" })`
   或 `BubaoChatSnapshotSession`，在启动清史（`hydrateBubaoChatFromBackend` 清当前场之前）与手动「新开一场」前调用；
   由后端读取当前 `BubaoChatState`，若当前场有真实消息（过滤 `briefing` 卡 / 空系统气泡）且该 `session_id` 尚未归档，
   则写入历史表并返回 `session_id`，避免前端先清后写或崩溃窗口丢档；超过保留上限时同事务按 `ended_at` 淘汰最旧。
   快照字段：session id、开始/结束时间、消息（含归档与 `task_key`）、消息数、可选摘要（P1-3）；按 session id 幂等写入，
   同一场不重复；`LastSeq` / `SpokenKeys` / `Cleared` 的现状语义保持不变（快照不改写当前 meta）；
   重复启动或反复点「新开一场」不得把同一场拆成多条或重复计入。
2. **只读拷贝，不改现有写路径**：快照不改变 `bubao_chat_state.db` 的读写规则，
   也不动「首次落盘前旧存档仍是后端读画像卡已接下/跳过状态的来源」这一现有约束。
3. **入口与「接着聊」= 派生新场次，不原地改旧场**：聊天列头部（「查看历史消息」旁）加「上一场」入口，只读浏览；
   「接着这场聊」把该场消息复制为当前场次（id 从当前 lastSeq 继续递增重编号；导入该场汇报去重键到 spoken 名册；
   不复制旧画像卡，避免同一张卡再次被消费），之后照常追加并落新存档。旧快照保持不可变。
4. **显式「新开一场」**：现有清屏按钮（`data-testid="bubao-clear"`）更名并明确语义：当前场有内容先快照，再清当前对话；
   任务、任务记录、资料、磁盘文件不动。启动仍是默认的「新会话」，不自动恢复上一场。
5. **长对话整理**：沿用 40 条活窗口 + 200 条归档（`bubaoChat.ts:95/97`）；逐轮滚动摘要见 P1-3，
   「接着上一场聊」带入该场摘要与未完成任务清单，不把整场历史灌给模型。
6. **保留与删除**：默认保留最近 10 场（见 §5）；在数据管理（`bubao_data_manage.go`）可查看/删除历史场次，随数据目录整体迁移。

**边界与红线**

- 不能破坏「档案是后端读画像卡已接下/跳过状态的来源」这一现有规则（旧存档在首次落盘前仍是后端读取源）。
- 不恢复已退役的旧画像卡/已播报气泡到当前会话，避免重复播报。
- 历史查看是只读的；「接着聊」不能把已清屏的旧汇报重新计为未读或再次朗读。
- 贴底逻辑沿用粘滞位，不退回「渲染后重算 atBottom」（既有事故根因）。

**验收**

- 启动后界面仍是清空的新会话；点「上一场」能看到上次对话记录；点「接着聊」后新消息接在其后。
- 点「新开一场」后当前对话清空，任务记录与板面任务、磁盘文件不变。
- 同一场多次启动不会产生重复历史条目；超过 N 场时淘汰最旧一场。
- 旧存档数据库升级后仍能打开，无迁移报错。

**测试落点**：`bubaoChat.test.ts` 扩展「上一场快照/接续/新开一场不碰任务」；`guiapp/bubao_chat_state_test.go`
补历史表读写与老库迁移；`bubaoWorkbench.test.tsx` 补入口与只读查看。需实际启动做主流程验证。

**推荐默认（见 §5）**：保留最近 10 场；「接着聊」= 派生新场次（旧场不可变）；不覆盖启动清史的默认新会话行为。

---

### P0-3 工作台授权模式（对标 Bunny 四档授权，含「始终授权」，改写安全红线）

**目标**：在布宝工作台输入框左下角提供授权模式选择（跟随全局 / 主动询问 / 智能授权 / 始终授权），
统一作用于主对话与布宝派发的任务。切到「始终授权」后，**常规工具调用**（读写文件、执行终端命令、
访问网络等）跳过确认弹窗；**高影响操作仍然必须确认，账号与敏感信息永远本人操作**。

> **落地进度（v4）**：第一阶段「选择框 + 风险确认 + 本地任务透传/钉定 + 基本裁决」已实现并通过定向测试；
> 下方以「3A 已落地」「3B 待做」区分，安全红线中「必确认两类」的硬拦截与全链路快照仍属 3B。
>
> - 前端：`BubaoPermissionModeMenu.tsx`（独立四档组件，只复用 `FullControlConfirmDialog` 与 `apmm-*` 样式）、
>   `bubaoPermission.ts`（模块内存 store，`bubaoEffectivePermission(choice, globalFullAccess)`）、
>   `BubaoWorkbench.tsx:412-416` / `:1085` / `:1538-1555` / `:3695`。
> - 后端：`BubaoCreateTaskOptions.PermissionMode`（`bubao_tasks.go:102`）、`mcpCreateArgs.PermissionMode`、
>   `mcpCreateTaskBody` 本地创建后经 `bubaoPinTaskPermissionFn` 钉定（`mcp_tasks.go:547`）、
>   `guiapp/bubao_permission.go`（归一 / 钉定）、`coding_env_session.go:80`（`TaskPermissionPinned`）与
>   `:1125`（`pinTaskPermissionMode`）、`pinnedTaskFullAccess`（`:1362`）、`security_firewall.go:200`（`stampFullControl`）。
> - 测试：`guiapp/bubao_permission_test.go`、`bubaoWorkbench.test.tsx` 新增用例；定向 Go 测试与前端
>   `bubaoWorkbench.test.tsx`（186 个用例）通过。

**做法**

1. **四档定义与映射（复用现有机制，不新造引擎）**：

   | 工作台档位 | 对应现有模式 | 语义 |
   | --- | --- | --- |
   | 跟随全局 | 读全局 `subagent_full_access`（开 = `full` / 关 = `request`，与 agent 非编程页签同口径） | 与今天完全一致 |
   | 主动询问 | `request` | 常规工具调用逐次确认 |
   | 智能授权 | `workspace` | 当前工作目录内的常规工具调用免确认，目录外仍逐次询问；无工作目录（chat 模式）等价于主动询问 |
   | 始终授权 | `full` | 常规工具调用一律免确认，仍受下方安全红线约束 |

   **1A 已落地的前端与裁决细节**：
   - 前端入口是**独立四档组件** `BubaoPermissionModeMenu.tsx`，不复用 `AssistantPermissionModeMenu.tsx` 的三档主体
     （避免把「完全控制全局持久」语义带进布宝）；只复用其导出的 `FullControlConfirmDialog`、图标与 `apmm-*` 样式，
     确认框新增可选 `persistenceNote` 把持久化说明改为「仅工作台会话级、重启复位、删除/发布/密钥仍确认、登录/付款本人操作」。
   - 选择存 `bubaoPermission.ts` 模块内存（`useSyncExternalStore`），**重启回「跟随全局」**，不落盘、不写
     `cfg.SubAgentFullAccess`；选择框放在动作条左侧语音键之后（`BubaoWorkbench.tsx:3698`），菜单/确认框 Esc 与关闭
     经 `permissionMenuOpenRef` 让位，不误收工作台盖子。
   - 「跟随全局」在前端读 `subagent_full_access`：开 = `full`，关 = `request`（与 agent 非编程页签同一口径）；
     显式选 `request` / `workspace` / `full` 不走全局换算。未选档位（`global`）且未挑模型/路由时保持
     `BubaoCreateTask(name, prompt, mode, workingDir, location)` 旧 5 参调用形状；显式档位走 `BubaoCreateRoutedTask` 并带
     `permission_mode`。
   - 后端**不是打开全局完全访问**：`bubaoPinTaskPermission` 只写任务 owner 的黏性权限记录并置 `TaskPermissionPinned`，
     不触碰全局开关；`stampFullControl` 对纯编程页签沿用 `stickyCodingEffectiveFullAccess`，对钉定任务走
     `pinnedTaskFullAccess`（`full` 跳过常规确认；显式 `request` / `workspace` 即使全局完全访问开着也收窄为不跳过；
     空/未知回落全局）；普通聊天无钉定时仍只看全局开关。
   - 钉定是**过渡实现**：借用 `stickyCodingWorkbenchMemory`（`.coding_workbench.json`，30 天过期，与纯编程输入框
     共用 owner 记录），每次钉定写两次盘。目标态需收敛为任务元数据单字段（见 3B-2）。
2. **透传与派发快照**：
   - **2A 已落地**：`BubaoCreateTaskOptions.PermissionMode`（`json:"permission_mode,omitempty"`）与
     `mcpCreateArgs.PermissionMode`（非 MCP schema，仅布宝 routed create 设置）已加；本地 routed create 的普通路径与
     附件路径都透传；`mcpCreateTaskBody` 的本地任务在 `CreateTaskWithMode` 之后、`recordMCPAccess` 之前经 seam
     `bubaoPinTaskPermissionFn(a, created.ProjectPath, args.PermissionMode)` 钉定（空/未知/`global` 归一为空，静默不钉）。
   - **2B 待做（全路径 + 不可升档）**：`mcpCreateTaskBody` 的四条提前返回分支要按执行位置分开处理：
     - **本机执行，可钉定**：云工作区 `mcpCreateCloudDirectoryTask`（`mcp_tasks.go:649`，注释写明 agent 留在这台电脑）、
       远程编程 `mcpCreateRemoteTask`（`:576`，用 `CreateTaskUnified` 建本机任务记录，走本地 `mcpStartPrompt`）——
       在拿到 `created.ProjectPath` 后、`mcpStartPrompt` / `mcpRecordAccess` 附近补 `bubaoPinTaskPermissionFn(a, created.ProjectPath, args.PermissionMode)`，
       与本地任务同一落点（owner 用 `projectSessionOwnerID(projectPath)`，`guiapp/app_project_search.go:196`）；
     - **远端执行，本机无法强制**：云端 agent `mcpCreateCloudAgentTask`（`mcp_tasks.go:899`，payload 只有 `title/text`，
       任务在云端 agent 上跑）与远程设备 `mcpCreateRemoteDeviceTask`（`:715`，`RemoteControlOp` 发 `create_task`/`send_message`，
       本地记录 `mcpStoreDelegated`，对方设备跑回合）——本机 `stampFullControl`（`security_firewall.go:195` 起）只在
       本机工具执行时调用，钉在本地 owner 黏性记录上对远端无任何作用。3B 对这两条的做法是：任务快照里标
       `enforced: false / source: "remote"`，板面与进度视图显示「由远端决定」，**不把本地 full 档当作远端免确认承诺**；
       若未来远端协议增加权限字段，再单独评审接入（现有云端/远控 payload 都没有权限字段）。
     拆解、跨任务调度、定时、巡场、IM/远控、改进/重试/插需求尚未统一取快照。需加单一入口
     `bubaoPermissionSnapshotForDispatch(origin, task)`：
     - **用户手势新派发**（主对话、拆解确认后、调度确认后、巡场建议确认后、确认后的定时项）：取工作台当前档位；
     - **自动续跑**（watcher 改进/重试、已有任务插需求、同一任务的后续命令）：沿用该任务已钉快照，不重新取工作台档位，
       更不得升档；任务无快照时按「跟随全局」或 `request` 安全回落；
     - 快照随任务持久，任务视图/板面/审计/确认门读同一字段。
3. **确认分类表（3B 待做，实现契约，Go 侧一份、前后端共用）**：当前 `full` 档的绕过发生在
   `SecurityFirewall` 判定里：`PolicyAsk` 在 `security_firewall.go:80` 被 `securityCallHasFullControl(ctx)` 改写成
   `PolicyAudit`（记 `full_control_auto_allow`），`:84` 的 unattended 确认也会把 `PolicyAsk` 改写成 `PolicyAudit`
   （`unattended_auto_confirm`）；硬拒绝 `PolicyDeny` 与宿主动作确认门保留。尚未把「必确认两类」逐项映射成
   任何档位都必确认的强制拦截。现有 `confirmation_kind` 实际枚举（`mcp_tasks.go:33-35` 与 `bubao_watch.go:692-696`）是
   `plan / plan_review / plan_dialogue / ask / commit / confirm / recovery / scope / critical / desktop / unfinished / session`
   加上流式覆盖的 `plan_review`，需与 `PolicyEngine` 工具分类逐项归到三类；**归不进任何一类的按必确认处理**；分类表先评审再改代码：
   - 可跳过（始终授权跳过；智能授权在工作目录内跳过）：文件读写、终端命令、联网访问、已启用连接器的常规调用；
   - 必确认（任何档位都弹）：代码合并、推送分支、对外发消息/邮件/IM、公开部署、删除文件/数据、改动当前项目目录以外的内容；
   - 本人操作（任何档位都不由 AI 执行）：登录账号、验证码、密码、密钥、付款。
   实现位置不是 `stampFullControl`（它只把档位写进 ctx 标志），而是 `SecurityFirewall.Check` 的最前面：
   **只在判定路径里把 `PolicyAsk` 钉死是不够的**，因为 `Check` 有多个直接放行的出口：
   ① `f.analyzer == nil`（`security_firewall.go:50`）直接返回允许；
   ② `mode == "developer"`（`:60-63`）在策略评估前就直接审计放行；
   ③ 策略模式里的 `relaxed`（也是 `NewPolicyEngine()` 的默认模式）与 `developer` 会在 `PolicyDeny`/`PolicyAsk`
   分支（`:101`、`:116`）直接允许，就算把动作改成 `PolicyAsk` 也不会弹确认；
   ④ 会话批准捷径（`:73`）、全权跳过（`:80`）、unattended 自动确认（`:84`）；
   ⑤ `confirmOrAllowWithoutChannel` 在 `onAsk == nil`（无人在场/无确认通道）时直接返回允许，批准后还会写
   `approveForSession`（`:149`）缓存该工具。
   所以要做成 `Check` 顶部的**独立强制支**：在 denial-ledger 检查之后、`analyzer == nil` 与任何模式/策略判断之前，
   调用 `securityCallRequiresMandatoryConfirm(toolName, args, ctx)`（Go 侧一份分类：按工具名 + 参数 + 工作目录归属），
   命中时：先保留 `PolicyDeny` 的硬拒绝，其余一律跳过 `Evaluate`、developer/relaxed 分支、会话缓存、全权与
   unattended 重写，直接走本人确认路径（`onAsk == nil` 时拒绝/挂起，不自动放行）、不写 `approveForSession`，
   审计结果记 `mandatory_confirm_required`。为删除/推送/部署/对外发送/项目外改动各补一条 `full` 档回归用例，
   并补「relaxed/developer 模式下仍弹」「同一会话第二次仍要确认」「无确认通道不放行」「analyzer 为 nil 时仍拦截」四条。
4. **切到「始终授权」前必须过确认框（已落地）**：复用 `FullControlConfirmDialog`，展示风险项（文件操作、终端命令、
   访问互联网），默认焦点在取消、未勾选「已了解风险」前允许按钮禁用；文案写明只在布宝工作台生效、重启复位。
5. **可见性与审计（3B 待做）**：输入区已显示当前选择（胶囊 + `data-permission-mode`）；板面任务行与进度视图还要显示
   该任务实际生效的档位小标（如「始终授权」），防止以为开了没开；档位、派发快照与每次全权跳过写审计
   （沿用 `recordSubAgentPermissionModeAudit`（`coding_subagent_scope_approval.go:825`）与安全防火墙已有
   `full_control_auto_allow` 记录）；`BubaoTaskProgressView` / `BubaoTaskStatusView` 带出任务档位快照。
6. **3B 待做汇总与顺序**：
   - 3B-1 全派发路径快照（2B）：云工作区 / 远程编程补钉定；云端 agent / 远程设备标 `enforced: false` 并显示「由远端决定」
     （不伪造本机生效）；自动流程继承任务快照、禁止升档；
   - 3B-2 任务侧存储收敛：把 `{mode, source, dispatchAt, enforced}` 存进任务元数据 / run record 单一字段，确认门、进度视图、
     板面与审计共读；迁移时旧记录缺字段回落全局，解除与纯编程黏性记录 / 30 天过期的耦合；
   - 3B-3 必确认两类硬拦截（3）：分类表评审后在 `SecurityFirewall.Check` 顶部独立成支（早于 `analyzer == nil`、
     developer/relaxed 放行分支、会话缓存、全权启动与 unattended 重写，`onAsk == nil` 时不得自动放行）；
   - 3B-4 可见性与审计（5）：板面行 / 进度视图档位、钉定与跳过审计；
   - 3B-5 智能授权对聊天任务：纯编程子代理已有路径/高危信任叠加（`applyStickyCodingPermissions`），
     聊天任务钉 `workspace` 当前实际按逐次确认（安全降级，符合「无工作目录等价主动询问」）；
     若以后要给聊天任务项目内路径信任，必须先在工具层接路径白名单并单独评审，不能只靠粘性标志放开。

**安全红线（改写，替代原「四道门一律不可跳过」的写法）**

- **可被「始终授权」跳过**：常规工具调用确认 —— 读取/创建/修改/上传文件、终端命令执行与安装、
  联网访问与已启用连接器的常规调用。
- **任何档位都必须先征求确认（两类）**：
  1. 代码与对外发布：合并代码、推送分支、对外发消息/邮件/IM、公开部署；
  2. 删除与项目外改动：删除文件或数据、改动当前项目目录以外的内容。
- **任何档位都不可交由 AI 代做（第三类）**：登录账号、输入验证码、密码、密钥、付款 —— 必须用户本人操作。
- 既有「删除 / 密钥 / 部署 / 花钱」四道门按上述三类重新归类：删除、部署仍为必确认，密钥、花钱改为本人操作；
  新增补齐「合并/推送/对外发送」与「项目外改动」的必确认约束。
- 布宝回话、确认框与汇报继续遵守「不能是模板」：点名任务与要确认的动作，不写空壳句。

**边界与红线**

- 「始终授权」只改确认节奏，不放宽模型与工作目录范围，不改变任务目标与安全分类；不改全局完全访问设置。
- 不越过宿主动作确认门：数据目录里标了 `RequiresConfirm` 的动作（`task.delete` / `schedule.delete` / `skill.delete` /
  `mcp.unregister` / `session.delete` / `memory.delete` / `knowledge.delete`）与 `config.patch` 碰密钥键，仍由
  `bubaoOpsStepRequiresConfirm`（`guiapp/bubao_ops.go:398`）触发 `pending_token` 确认门，任何授权档位都不跳过；
  授权档位也不改变 `BubaoDataCatalog()` 的准入白名单。
- 布宝不得代用户勾选确认框，不得把用户一次授权持久化成全局设置而静默扩大范围；重启复位到「跟随全局」。
- 钉定记录是**任务快照**而非全局设置：工作台改档只影响之后新派发的任务，已派发任务沿用快照；自动续跑不得升档。
- `TaskPermissionPinned` 只对钉定任务生效，不改变普通聊天「只看全局开关」的既有规则；无钉定的聊天任务不因存在残留记录而跳过确认。
- 插需求、改进、重试命令都不能叠加升级授权档位（3B 落统一入口前，调用方不得自行取工作台档位）。
- 当前 `workspace` 只对纯编程子代理兑现路径信任；聊天任务按逐次确认降级，不得口头承诺「目录内免确认」。

**验收**

【3A 已落地】
- 选「始终授权」前弹风险确认框，默认焦点在取消、未勾选「已了解风险」不能确认；确认后输入区与后续派发都按 `full`。
- 选显式档位（主动询问 / 智能授权 / 始终授权）派发走 `BubaoCreateRoutedTask` 并带 `permission_mode`；
  默认「跟随全局」且未挑模型/未路由时仍走旧 5 参 `BubaoCreateTask`，调用形状不变。
- 钉定 `full` 的任务在全局开关关闭时跳过常规确认；钉定 `request` / `workspace` 收窄全局完全访问（不跳过）；
  普通聊天无钉定时仍只看全局开关。
- 重启应用后输入区档位回到「跟随全局」，全局 `subagent_full_access` 未被改写；已派发任务保留各自钉定快照。
- 「智能授权」在纯编程任务沿用工作区信任；在聊天任务按逐次确认降级；无工作目录 chat 任务等同主动询问。
- 在「始终授权」下让布宝经运维循环删任务或改密钥类配置：仍停在宿主动作确认门等用户点头，不能由模型自带 confirm 绕过。

【3B 待验收】
- 云工作区（本机执行）与远程编程（本机任务记录）任务也携带并尊重派发快照；改工作台档位不影响已派发任务。
- 云端 agent / 远程设备任务：视图与板面明确标「由远端决定」（`enforced: false`），不显示一个本机根本无法生效的档位，
  也不把本地「始终授权」当成远端免确认；未来远端协议支持权限字段再单独接入。
- IM/定时/拆解/巡场/改进/重试按各自派发时刻取快照且不升档；自动流程默认沿用任务快照。
- 同一任务里在 `full` 档触发删除文件、改项目外目录、合并/推送、公开部署、对外发送：仍然停下来要求确认。
- 涉及登录、验证码、密码、密钥、付款：任何档位都不会由 AI 执行。
- 板面任务行与进度视图显示该任务实际生效的档位；钉定与全权跳过审计可查。
- 任务档位快照收敛到任务元数据单字段后，旧任务/旧数据缺字段回落全局且不报错。

**测试落点**：
- **已落地**：`guiapp/bubao_permission_test.go`（档位归一、routed create 普通与附件路径透传、任务钉定与
  `pinnedTaskFullAccess` 收窄、空/未知档位无副作用、无 App 目标 no-op；定向测试通过）；
  `bubaoWorkbench.test.tsx`（四档菜单与派发 `permission_mode`、始终授权确认框取消/勾选生效、
  Esc 只收授权菜单不收盖）；`TestStampFullControlFollowsStickySessionTier`、
  `TestSetStickyCodingSessionPermissionMode` 回归通过。
- **待补（3B）**：云工作区 / 远程编程钉定；云端 agent / 远程设备 `enforced: false` 与显示；自动流程（改进/重试/插需求/调度/定时/巡场/IM）不升档；
  `full` 档下删除/推送/部署/对外发送/项目外改动强制确认（含 relaxed/developer 模式仍弹、同一会话二次仍确认、无确认通道不放行、analyzer 为 nil 仍拦截）；
  任务快照存储迁移；板面/进度视图档位与审计；
  `bubao_watch_test.go` 自动改进命令不升档回归。

---

### P0-4 任务进度查询：指定任务的状态、进展与「当前在做什么」

**目标**：让布宝在主对话、跨任务调度、巡场、汇报前自检等任何需要的时候，都能查询**指定任务**的
结构化进度：做到哪一步、每步状态、当前在做什么、停在哪、多久没有新活动。所有结论来自宿主事实，
模型只负责措辞，不允许猜。

**现状与缺口**

- `BubaoTaskStatus(projectPath)`（`guiapp/bubao_status.go:53`）已经走 `mcpGetTask`，但 `BubaoTaskStatusView`
  只取 `status / text / error / round / location / started_at / finished_at`；
- `mcpTaskView`（`guiapp/mcp_tasks.go:88`）与 `mcpStepView`（`guiapp/mcp_steps.go:43`）里已经有
  `steps`（含标题、状态、错误、`retryable`、`blocked_by`、`block_reason`、`child_task_id`、`children`、`files`、`checks`）、
  `checks`（含 `action` / `step_id` / `at` / `ok` / `detail` / `files` / `screenshot_sha256` / `stale`）、`children`、
  `confirmation_kind / confirmation_id / commands`、`stop`（手动停止信息）、`status_raw`、`outcome`、`resume_ok`、
  `conflicts`、`dirty_note`、`run_id / status_version` 等事实，进度查询目前一个都没用上；
- 状态词映射有缺口：`bubaoTaskStateWord`（`guiapp/bubao_status.go:87`）只映射 running / completed / failed / cancelled /
  needs_confirmation→waiting / idle 六种，`waiting_review`（`guiapp/mcp_trace.go:16`）与 `blocked_unknown`
  （`guiapp/mcp_contract.go:17`）会落到 default 直接把后端英文原词透传给前端。两者语义要用准：
  `waiting_review` 是**子任务结果待审阅**、没有确认卡（`mcpCommandOutcome` 在 `mcp_contract.go:240` 吐「子任务结果待审阅」与继续提示；
  前端 `assistantTaskExecutionChrome.ts:167` 已把它归「待处理」），进度视图映射到布宝词表 `waiting`，`statusRaw` 保留原词以便细说「待审阅」；
  `blocked_unknown` 是 `mcpGuardCompletion`（`mcp_contract.go:553-558`）对**不认识的原始 status** 的兜底（原词存进 `statusRaw`），
  它表示「状态不明」而**不是**「阻塞/卡住」；布宝词表新增 `unknown` 并同步前端本地化，回话时说出 `statusRaw` 原词，不猜「卡在哪」。
- 前端只有 `refreshStatusReply` 在识别到状态问句时查一次（`BubaoWorkbench.tsx:2437`），没有统一的问题：
  「进展如何 / 现在在干嘛 / 卡在哪 / 跑了多久」都拿不到结构化答案，「当前在做什么」只能靠最后一段输出猜。
- 数据面 `task.read`（`guiapp/bubao_data_manage.go:436`）只回基础字段，不含 steps / checks 与推导后的当前步骤；
  运维循环目前只接 `plan.kind === "config"` 意图（`BubaoWorkbench.tsx:2868`）；
- 异常台账（`bubao_incident.go`）已记录任务的失败 / 停滞 / 接管 / 改进不动，但进度视图与状态问句都没读它。

**做法**

1. **宿主进度快照 API（只读绑定）**：新增 `BubaoTaskProgress(req)`，保留 `BubaoTaskStatus` 兼容（返回形状不变）。
   `req = { projectPath?, taskId?, name?, detail?: "summary" | "detail" }`；返回 `BubaoTaskProgressView`：

   | 分组 | 字段 |
   | --- | --- |
   | 身份 | `projectPath / taskId / runId / name / mode / location / providerEffective / modelEffective / permission`（P0-3 任务档位快照，3B 提供；缺省留空） |
   | 状态 | `status`（布宝词表，补齐 waiting_review / blocked_unknown 映射）、`statusRaw`、`outcome`、`waiting: { confirmationKind, confirmationId, commandsSummary }`、`error / endReason / endDetail`、`stop?: { class, source, reason, at, stepId?, deadline? }`（取自 `mcpTaskView.Stop` / `mcpStopView`，`mcp_trace.go:48-55`；说清谁停的、为什么停、停在哪步，没有就留空） |
   | 时间 | `startedAt / finishedAt / elapsedSeconds`、`lastActivityAt / lastActivityAgeSeconds`（有可信来源才填，否则留空） |
   | 进度 | `steps[]: { id, title, status, error?, retryable?, blockedBy?, blockReason?, childTaskId?, children?, files?, checks? }`（字段与 `mcpStepView` 一一对应）与计数 `{ total, done, running, failed, pending, blocked }`；`checks[]` 汇总 `{ total, ok, failed, stale }` 并标记 `stale` 检查不能当作当前产物的有效证据；`children[]` 只给名称 + 状态 + 一行进展 |
   | 当前 | `current: { kind, text }` —— 宿主按下面优先级表推导出来的一句「现在在做什么」 |
   | 输出 | `text`（最后一段输出，按 `detail` 截断；summary ≤ 400 字） |

   - **异常事实**：`incidents?: [{ kind, title, attempts, lastAt }]` —— 取自异常台账里 `status = open` 且 target 匹配该任务目录的条目
     （`bubaoIncidentList("open")`），用来如实回答「为什么停在这 / 是不是反复失败」；查不到就留空，不造。
   - **一份映射、两种入口**：底层新增 `bubaoTaskProgressView(mcpTaskView)`，`BubaoTaskProgress` 绑定与数据目录读动作
     `task.progress` 共用它；既有 `BubaoTaskStatus` 保持返回形状不变，但字段从同一映射截取（`bubaoTaskStateWord` 补映射后两处自动一致），
     避免两套口径。这样运维循环（`BubaoOpsTurn` 里模型选 `task.progress`）、巡场、调度调查都能读同一份事实。
     `task.progress` 接线必须一次改齐四处，漏一处会有测试或运行期缺口：
     ① 目录 `BubaoDataCatalog()` 的 task 域（`guiapp/bubao_data_manage.go:69`，写 `domain: "task"`、不标 `RequiresConfirm`）；
     ② 读动作判定 `bubaoDataActionIsRead`（`guiapp/bubao_data_manage_ext.go:47`）；
     ③ `BubaoDataRead` 的 `switch action.ID`（`guiapp/bubao_data_manage.go:266`，紧邻 `task.read` 的 `:274`）；
     ④ `TestBubaoDataCatalogActionsAreAllReachable` 里显式读动作清单（`guiapp/bubao_data_manage_test.go:158`，清单在 `:162`），
     否则该守卫测试直接失败。`BubaoDataReadRequest`（`guiapp/bubao_data_manage.go:199`）目前只有 `Action/ID/Query/Category/Limit`，
     需要新增 `Detail` 字段（JSON 名 `detail`，取值同 `BubaoTaskProgress` 的 `detail`；不要拿 `Query` 这个搜索字段来传），
     同时 `BubaoTaskProgress` / 新请求结构要手工同步到 `guiapp/frontend/wailsjs/go/main/App.d.ts` 并跑
     `go run scripts/check_wails_bindings.go` 校验。
     `detail` 还要贯通运维循环：`BubaoOpsStep`（`guiapp/bubao_ops.go:73-95`）加 `Detail string`，`bubaoOpsStepToReadRequest`
     （`:473-478`，现在只复制 Action/ID/Query）透传，运维系统提示词的动作字段清单（`:350`）补上 `detail`；
     否则模型经 `task.progress` 永远只能拿 summary，看不到步骤里的 check 与子任务。
   - **不造百分比**：有 steps 就给「第 k/N 步」，没有 steps 就不给进度比例；`elapsedSeconds` 没有 startedAt 就留空。
2. **「当前在做什么」的推导规则（宿主，固定优先级，不让模型猜）**：
   1. 等待确认/提问（`needs_confirmation`，各种确认门）→ 「停在确认：{kind 或命令摘要}，需要你{点确认/回答}」；
   2. `waiting_review`（没有确认卡）→ 「待你审阅：{text 摘要}」，动作是看结果/继续，不说「卡在确认」；
   3. `blocked_unknown` → 「状态不明：后端报的是 {statusRaw}」，不推断卡在哪一步；
   4. `stop` 有值且已停止 → 「已停止：{stop.reason}（{stop.source}）」，有 `stepId` 时报到步骤，有 `deadline` 时说明是否超时；
   5. 运行中且 `steps` 里有 running/进行中的步骤 → 「第 k/N 步：{title}」（detail 模式再带该步最近 check / 子任务）；
   6. 运行中 `steps` 无 running 但有 blocked 步骤 → 「卡在第 k/N 步：{title}（{blockReason}）」，有未结异常时补异常标题与次数；
   7. 运行中暂无 running 步骤但存在子任务 → 「子系统：{子任务名} {状态}」，多子任务取最近活动的那个（`mcpChildView` 带 `progress` / `review_pending` 时一并带上）；
   8. 运行中但最近活动超过阈值（建议 10 分钟）无变化 → 「约 X 分钟没有新活动」，**不说「正在做」**。这一条必须排在「最近动作 / 最后输出」之前，
      否则有输出文本的任务永远命中「最后输出」，永远说不出「没有新活动」；
   9. 运行中有最近一条进度日志/产物变化（来自任务记录里已有的 progress 日志或最近文件指纹）→ 「最近动作：{摘要}」；
   10. 运行中只有输出文本 → 「最后一段输出：{截断文本}」+ 已运行时长（标明它只是最后输出，不等于当前步骤）；
   11. 已结束/失败/取消 → 结论摘要 / `error` / `endReason`，有未结异常时补一句异常标题与出现次数；
   12. 读不到对应字段 → `current.kind = "unknown"`，回话如实说「读不到当前步骤」，不编造。
3. **指定目标解析（不猜）**：
   - 优先用 `projectPath/taskId` 精确查；用户给名称或指代时，宿主在观察名单 + 任务记录 + 板面现行里查；
   - 唯一命中才查；**同名多件就把候选列出来让布宝追问**；任务已被删除/目录不存在就返回「读不到」并说明；
   - 云端/远控任务走同一 `mcpGetTask` 视图，返回同一结构；拿不到的字段留空。
4. **让布宝用上它**：
   - 问句路由：状态问句覆盖「进展 / 到哪了 / 现在在干嘛 / 卡在哪 / 跑了多久 / 还要多久（不估算，见边界）」；
     前端状态问句分支（现在在 `BubaoWorkbench.tsx:2437` 调 `BubaoTaskStatus`）切到 `BubaoTaskProgress`——进度查询只读，
     不进运维回合（运维循环仍只接 `config` 意图，不必为只读问句放开写风险）；
   - 把 progress 事实并入 `BubaoComposeReply` 的事实清单，回答必须引用其中字段（点名任务名）；
   - **机制化能力**：把同一能力登记进数据目录 `task.progress`（读动作，入参同 `BubaoTaskProgress`、返回同一视图），
     布宝的运维循环、调度调查、巡场、汇报自检、长对话都可以经既有 `BubaoDataCatalog` 调用路径按需查询；
     一次可以查多件（上限 8 件，超出折叠），多件并发取、单项超时 6s（沿用 `bubaoStatusTimeout`）。
   - **一份视图多处共用**：P0-1 待处理条的原因文案、P1-4 巡场的事实采集（含异常台账）、跨任务调度（`bubao_dispatch.go`）的调查、
     现有状态问句全部改读同一视图/同一映射，不再各拼一套状态。
5. **边界与只读性**：查询只读 —— 不修改任务、不触发停止/重跑/继续、不绕过确认门；不读取模型隐藏思考，
   只读宿主已记录的步骤、检查、输出与确认信息；摘要不泄露密钥、环境变量或与本任务无关的内容；短缓存（≤ 2s）防连点。

**边界与红线**

- 「进度 / 当前在做什么」只能来自宿主事实，模型不许估算预计完成时间（ETA），不许把「最后输出」说成「当前步骤」，
  信息不足就说读不到。
- 同名不猜、已删除不编；云端/远控缺的字段留空而不是填默认值。
- 查询不能顺手改任务状态；想改必须走用户手势与既有命令/插需求路径。
- 回话仍守「不能是模板」：点名任务与进度事实，不写「任务正在顺利推进中」这类空壳。

**验收**

- 任务跑到第 2/4 步且当前步骤为「生成图表」：问「XX 做到哪了 / 现在在做什么」→ 回答给出「第 2/4 步 · 生成图表」、最近活动时间、已运行多久。
- 任务停在确认：回答说明停在什么确认、需要用户做什么；点去处理后视图变为继续运行。
- 任务 15 分钟无新活动：回答明确说「约 15 分钟没有新活动」，不说「正在做」。
- 没有 steps 的任务：回答只说已运行时长与最后一段输出，并标明不是当前步骤；不出现编造的步骤或百分比。
- 同名两件任务：先列候选让用户选；已删除任务如实说读不到。
- 问「还要多久」：不给 ETA，只报已用时与步骤进度并说明无法估算。
- 调度调查/巡场/待处理条与状态问句读到同一份状态（同一映射测试断言）；任务有未结异常时答案带异常标题与次数。
- 数据目录 `task.progress` 可读且被 `bubaoDataActionIsRead` 判为读动作；`BubaoDataRead` 不因它产生任何写入。

**测试落点**：新增 `guiapp/bubao_progress_test.go`（状态词映射含 waiting_review / blocked_unknown、`current` 优先级映射、steps/checks/children 计数与 stale 检查、未结异常挂载、
`task.progress` 目录登记与读集合、同名与不存在解析、只读、不知道不编）；扩展 `guiapp/bubao_status_test.go`；
前端 `bubaoStatusQuery.test.ts` 与 `bubaoWorkbench.test.tsx` 增加「进展 / 现在在做什么 / 还要多久」用例；
调度调查与巡场的既有用例改为断言共用同一视图。

---

### P1-1 模型搭配预设 + 全局默认任务模型（对标 Bunny 模型搭配）

**目标**：一次设好「助手模型 × 任务模型」，后续新派发的任务自动沿用；输入区的模型选择器变成
「这一件的临时覆盖」，不再每次重挑。

**做法**

1. **配置形状（新增字段，缺失 = 保持今天的行为）**：
   - `bubao_model_pairing`：`{ preset: quick | balanced | max | custom, assistant: { provider, model }, task: { provider, model } }`；
   - **暂不含推理强度（effort）**：现有模型链路没有这个字段——助手侧 `BubaoModelChoice`（`guiapp/bubao_model.go:13-19`）只有
     provider/model/official/fellBack，任务侧 `BubaoCreateTaskOptions`（`guiapp/bubao_tasks.go:82-102`）只有
     Provider/Model/PermissionMode，`mcpCreateArgs` 也没有 effort；先只存下游认得的 `{provider, model}`，
     不做「存了但没人读」的字段。以后若要按任务配置推理强度，先在模型调用与任务创建链路补齐并单独评审；
   - 三档是**用户选定的组合**而不是按名字猜型号：保存时从已配置且可用的服务商/模型里选，档位卡上直接显示解析到的实际组合；
   - 新配置字段按最新 Schema 规则落：字段加在 `corelib.Config`（`AppConfig`）并在反射 Schema（`AppConfigFieldMap`）里带齐
     类型 / 标题 / 说明 / mutable / secret / restart_required / 面板归属；标量字段即自动可被 `PatchConfigFields` 默认分支
     `applySchemaConfigField`（`guiapp/app.go:11001`）写入并出现在 `config.schema` 里。`bubao_model_pairing` 是对象结构，
     通用分支默认 fail closed：必须**同时**做两件事 —— 写显式 `case` 做枚举 / 校验，并登记进
     `schemaConfigStructuredSwitchKeys`（`guiapp/config_schema_patch.go:67`）。这两件事不能只做一半：
     只登记、不写显式 `case`，`bubaoConfigFieldPatchable`（`guiapp/config_schema_patch.go:92-104`）会把该键判成可 patch，
     请求落进通用 `applySchemaConfigField`（`:136`）整块 JSON 反序列化覆盖，跳过枚举校验与副作用；只写 `case` 不登记，
     `config.schema` 的 `patchable` 会误报 false。同时 `scripts/check-main-ui-guards.mjs` 仍从显式 `case` 推导白名单，
     前端设置面板若以字面量键调 `PatchConfigFields({ bubao_model_pairing: ... })` 也得有这条 `case` 才过守卫。
2. **解析优先级（每次主对话调用 / 建任务时）**：
   - 助手模型：`pairing.assistant`（若有）→ 现有 `cfg.MaclawLLMProfiles.Bubao` pin → 官方 auto（沿用 `ResolveBubaoAssistantModel` 与回落标记）；
   - 任务模型：输入区临时选择（只对下一件活）→ `pairing.task`（若有）→ 应用当前服务商默认（`bubaoDefaultTaskModelFrom`）；
   - 解析出的实际 pair 在派发时钉在任务上；继续显式区分 `*_requested` 与 `*_effective`，不可用时回落并标 `model_fell_back`，不静默。
3. **设置面板**：在 `BubaoModelAssignment` 所在处加「模型搭配」区：三档预设卡 + 自定义，每张卡显示实际解析到的
   provider / model；选择预设时同时保存助手与任务两半（一次保存、原子生效）。说明文字讲清消耗主要在任务模型。
4. **生效边界**：改 preset 只影响之后新派发的任务与之后的主对话调用；运行中/已排队任务沿用派发时钉住的 pair；
   插需求不改模型；只作用于布宝，不改全局默认模型。不照抄 Bunny 的具体模型名。

**边界与红线**

- 回落永远显式，不许静默换成别的模型。
- 插需求不改模型（既有约束不变）。
- 默认任务模型只作用于布宝派发的任务，不改全局默认模型。

**验收**

- 在设置里选「均衡」档并保存：输入区模型 chip 默认显示该搭配；新任务板面行显示实际生效模型。
- 把该服务商置为不可用：设置卡显示该档失效；新任务回落并标「已回落」，不静默。
- 输入区临时改模型只影响下一件活，不动全局默认与预设。

**测试落点**：`guiapp/bubao_model_task_test.go`、新增配置读写用例（含 `config.schema` 的 `patchable` 断言、
`PatchConfigFields` 守卫预检、以及「非法枚举值走显式分支被拒、而不是被通用分支整块覆盖」的回归用例；
同时断言 `bubaoConfigFieldPatchable("bubao_model_pairing")` 与 `PatchConfigFields` 显式 `case` 两处成对存在）、
前端设置组件测试与 `bubaoWorkbench.test.tsx`。

---

### P1-2 持续「工作线」（Bunny 事项的兼容形态）

**目标**：给「一件跨多个任务、跨多天推进的事」一个持久对象，承接名称、目标、关联项目、口径简报、
资料索引；自动归入、手动优先，重启后仍在。

> 命名决定：产品已退役「事项」（`bubao_reply.go:684`、`bubao_report.go:494`，多处测试断言界面不出现该词），
> 因此**不复用该词**。建议对用户叫「工作线」（英文 Work line / Thread），后端类型可叫 `BubaoLine`。若你更倾向其他叫法，
> 在开工前确定即可，不影响结构。

**做法**

1. **数据对象（持久在数据目录，独立 sqlite 表；缺失即空）**：`BubaoLine`
   `{ id, name, goal, projects[], brief, brief_rev, status: active|archived, created_at, updated_at }`；
   - `projects` 存规范化后的本地目录；一个任务至多归属一条主工作线，可手动改挂；不支持嵌套工作线；
   - 资料不复制文件：只存 `{ taskPath, fileName, path }` 索引，打开时校验存在性，文件被删时标「已失效」而不是让整条索引崩。
2. **自动归入（不阻塞派发）**：派发新任务前，宿主按工作目录与项目名给出候选工作线；模型只从候选里选一条或提出「新建」
   （名称过宿主校验、去重）；模型失败/超时/没有候选都不阻断派发——任务标「未归类」，用户之后可手动挂上。
3. **手动优先与并发**：用户可改名称、目标、关联项目、简报；手动改过的字段打 `manual` 标记，自动归类与自动补写不得覆盖它。
   简报写入用 `brief_rev` 乐观并发（`context.md` 式）：旧版本写入被拒并返回最新内容，由调用方合并重试。
4. **简报注入**：作为任务交待里单独一段「工作线简报」，有长度上限（建议 ≤ 800 字）；只做补充上下文，
   **不覆盖用户原话与项目 AGENTS.md 规则**；用户当前这句话永远优先。
5. **板面呈现**：按工作线分层（现有按交待分组的 `groupName` 可复用为工作线下的分组），每条工作线带资料入口；
   「任务记录」段与真实任务清单的只读口径不变。跨重启时工作线与索引持久，内存板面行仍从任务清单重建。
6. **范围控制**：先做「创建/编辑/自动归入/简报注入/资料索引」五项，不做工作线级批量执行；工作线可作为 P1-4 巡场的范围单位。

**边界与红线**

- 用户可见文案不出现「事项」；补测试断言新组件文案。
- 不移动、不复制用户文件；资料只是索引。
- 简报注入不能覆盖用户原话与项目 AGENTS.md 规则，只在任务交待里作为补充上下文。
- 安全门、确认门照旧；不因「属于同一工作线」跳过。
- 不把工作线做成启动就自动跑批的调度器；定时巡检统一走 P1-4 的用户配置入口，不在开机时自动执行。

**验收**

- 用户说「接口重构这件事下周继续」并关联两个项目：板面出现该工作线；后续派发的任务自动归入并在板面分组。
- 手动改简报与关联项目后，下一个任务交待里带上新简报，布宝的自动归类不覆盖手动设置；并发写简报时旧版本被拒。
- 完成任务的产物出现在该工作线资料索引；重启后工作线与索引仍可见。
- 用户文案、回复、汇报中不出现「事项」。

**测试落点**：新增 `guiapp/bubao_line_test.go`（归属、手动优先、简报注入、资料索引、持久化）、
前端 `bubaoLine.test.ts` 与板面组件测试；回归 `bubaoWorkbench.test.tsx` 的启动清史与任务记录用例。

---

### P1-3 逐轮长对话摘要（对标 Bunny 自动整理较早聊天记录）

**目标**：每完成一轮对话，就把「用户要什么、已经定了什么、约束与偏好、提到了哪些文件、还有哪些没结论」
增量整理成一份滚动摘要（digest）；对话变长、归档滚出活窗口、或隔天接着聊时，较早的记录不再丢失。
摘要只承担**会话记忆**，任务状态等事实仍由宿主现查。

**做法**

1. **数据模型与单一写者**：新增 `BubaoChatDigest`（按会话存，覆盖完整主对话流；线程过滤只是显示层）：
   `{ session_id, from_id, to_id, rev, sections: { decisions[], preferences[], open_questions[], files[], task_names[] }, prompt_version, updated_at }`；
   - **落库位置**：建在既有 `bubao_chat_state.db` 里（新增表 `bubao_chat_digest`，`session_id` 主键 + `payload_json`），
     在 `bubao_chat_state_sqlite.go:27-43` 的 schema 与 `:88` 同款幂等补列/建表迁移里一起处理，不另开数据库；
     与既有 `SaveBubaoChatState` / `LoadBubaoChatState`（`bubao_chat_state.go:108-126`）共用 `bubaoChatStateMu`（`:9`），
     锁内 helper 沿用 `...Locked` 命名（如 `saveBubaoChatStateLocked`、`closeBubaoChatStateDBLocked`），
     避免在已持锁调用链上重复 Lock 造成自死锁。`bubao_chat_meta` / `bubao_chat_messages` 仍由前端唯一写，
     摘要表只由后端写，两边只在同一把锁上串行、不互相覆盖。
   - **宿主是唯一写者**：新增绑定 `BubaoChatDigestUpdate({ sessionId, expectedRev, messages })` 与只读绑定
     `BubaoChatDigestGet(sessionId)`，后端在 `bubaoChatStateMu` 内按 session 串行更新、递增 `rev` 并落盘；
     前端只传新增对话片段、不直接写摘要，避免并发覆盖。
2. **逐轮触发与并发**：
   - 每轮回复收口（用户消息 + 助手答复/汇报气泡定稿）后触发；同一轮连续气泡防抖合并；`thinking` 空气泡、纯系统事件不触发；
   - 同一会话同时只有一次摘要调用在飞；期间又完成新一轮就标 dirty，等本次返回后再用「最新 rev」合并跑一次；
     返回的 `to_id` 落后于已处理范围或 `rev` 过期就丢弃，不覆盖新摘要；
   - 调用走布宝模型配置与现有退避（同 `bubaoReplyLLMConfig`），超时 20s，不阻塞当前轮回复；失败保留上一版，下一轮从上一版 `to_id` 重试。
3. **接地与脱敏（宿主侧）**：
   - 发模型前对片段做一次已知敏感模式剔除（API Key、口令/密码行、验证码、银行卡号等），摘要输出再查一次，命中即丢弃重写；
   - 结构化字段要过接地校验：`files[]`、`task_names[]` 必须来自本段消息/附件或任务清单里出现过、且
     `files` 不包含路径样式的编造文件名；未通过则只保留通过项或整条丢弃；
   - 提示词硬性规定：只整理会话里说过的内容，不推断任务状态；冲突以当前话为准。
4. **注入方式与边界**：
   - 只注入协调者提示词：上下文 = 「摘要（较早记录）」+ 现有最近几条原文（`bubaoRecentChatTexts`，保留指代问句原文精度）；
   - 摘要只承担**会话记忆**，任务进度/清单/件数仍由任务视图现查，禁止用摘要代替现查；不注入任务执行提示词；
   - 用户当前这句话永远优先于摘要。
5. **与现有机制衔接**：
   - 活窗口 40 条、归档 200 条保持现状；「查看历史消息」顶部只读展示当前摘要；
   - P0-2 的快照带上该场摘要；且摘要的复制/清空必须在后端 `bubaoChatStateMu` 的同一临界区里完成（不能前端读摘要再写）：
     `BubaoChatRotateSession` / 快照函数在锁内把当前场摘要一并归档进历史场次；「接着聊」由后端绑定把旧场摘要复制为新场次的初始摘要；
     「新开一场」由后端清掉新场次的摘要（旧场摘要随快照保留）。加一条「快照与摘要一致」的往返测试（含旧库无摘要表迁移）。
6. **成本与长度控制**：正文 ≤ 400 字；输入只取「上一版摘要 + 新增片段」，不重扫全部历史；每轮至多一次调用。

**边界与红线**

- 摘要不是事实源：任务状态/产物/文件清单必须现查；摘要里写错的事实不能覆盖宿主结果。
- 摘要不得写进密钥、密码、验证码、付款信息等敏感内容（宿主侧剔除 + 输出复核）。
- 摘要不当作回复上屏：只在「查看历史消息」与后续对话的上下文里使用，展示时标注为摘要。
- 启动清史仍然清空当前场显示，但摘要按 P0-2 的会话记录保留，不再让早先决定蒸发。
- 摘要里每个文件名 / 任务名必须来自已有消息或任务清单，宿主按接地校验丢弃编造项。

**验收**

- 连续多轮后摘要逐轮变化，且包含早先确认的口径与未决问题；重启或「接着聊」后摘要仍在。
- 一条消息滚出活窗口后，问「刚才说过的要求是什么」仍能依据摘要正确回答；任务进度仍以任务视图为准。
- 摘要调用失败/超时：本轮答复不受影响，上一版摘要保留。
- 同一轮多个气泡只触发一次摘要更新；空气泡不触发。
- 摘要中不出现用户未提过的文件名或编造任务。

**测试落点**：新增 `guiapp/bubao_chat_digest_test.go`（增量合并、接地守门、长度上限、失败保留）；
前端 `bubaoChatDigest.test.ts`（逐轮触发合并、注入拼装、历史展示）；回归 `bubaoWorkbench.test.tsx`
（摘要不影响任务状态查询与指代问句原文精度）。

---

### P1-4 主动定时巡场（对标 Bunny 定时唤醒与主动安排）

**目标**：在用户设定的时间（例如工作日上午或每隔 N 小时），布宝自动醒来巡场一次：
由宿主读取任务板、运行中/待处理/已结束任务与相关项目近况，交给模型判断「有什么值得说、有什么该调整或补做」，
把结论与建议摆回主对话/板面；**巡场能主动发现和提议，但派活仍走确认门**（用户点头才新开/调整任务）。

**做法**

1. **巡场是带独立 `Kind` 的定时项，不是往主对话塞一条提示词**：在布宝设置或主对话中配置
   `bubao_patrol_config`：`{ enabled, mode: observe | suggest | confirm_dispatch, cadence: daily@HH:mm 或 every N 小时, scope: all | projects[] | lines[], lastRunAt, lastFactKey }`；
   默认不开启。**不要重载 `ScheduledTask.TaskType`**：`corelib/scheduler/task.go:20-21` 只有 `reminder` / `process`，
   它决定错过时段要不要补跑（`:1328`），校验点 `corelib/scheduler/task.go:667`、`:985` 与
   `guiapp/app_maclaw_app_automation.go:119-123` 都会拒绝其他值；往里塞 `bubao_patrol` 要么过不了校验，要么会把「补跑策略」和
   「任务种类」搅成同一字段。改为在 `ScheduledTask`（`corelib/scheduler/task.go:37`）新增独立 `Kind string`（JSON `kind`，
   空 = 普通定时任务，巡场写 `"bubao_patrol"`）：
   - 持久化：`scheduled_tasks` 表（`corelib/scheduler/task_rows.go:13`）加 `kind` 列、读写列清单（`:285`、`:487`）与
     `EnsureScheduledTaskSchema` 对旧库补 `ALTER TABLE` 迁移；
   - 路由：本地执行器 `buildLocalScheduledTaskExecutor`（`guiapp/app_scheduled_task_executor.go:85`）与 Hub 执行器
     （`:164`）在 `delegate_task` / 普通动作之前先按 `task.Kind` 分流，巡场直接走宿主 `bubaoRunPatrol` 流水线，
     不拼 `[自动执行定时任务]` 提示词、不走意图分类，也就不会因为巡场文本被开成垃圾任务；
   - `TaskType` 留给补跑策略：巡场默认 `reminder`（错过不补跑，与下文一致），打开「启动补跑一次」时设为 `process`，
     执行器仍按 `Kind` 路由；
   - 创建/更新由 `bubao_patrol_config` 保存路径在宿主侧维护这条定时项（建/暂停/删），不改通用
     `CreateScheduledTask` 的 10 参绑定签名（`guiapp/app_wails_bindings.go:2168`）；定时任务列表照旧可查看/暂停/删除。
   触发前提同 Bunny：电脑保持唤醒且客户端运行。`bubao_patrol_config` 是结构化对象：走显式 `case` 校验并登记
   `schemaConfigStructuredSwitchKeys`（与 P1-1 同一规则），通用 Schema 分支不放行。
2. **时间与错过策略**：按本机时区解释时刻；到点时若上一次巡场还在跑就跳过本次（单飞锁）；
   应用没开而错过的时段默认**不补跑**，只记录下次时间（可配置为下次启动补跑一次，默认关）。
3. **执行流水线（宿主驱动，单次超时预算）**：
   - **采集（宿主，≤ 15s）**：以 `lastRunAt` 为截止，读此后有变化的运行中/待处理/已结束任务 —— 走 P0-4 的同一进度视图
     （含 `steps` 与宿主推导的 `current`，不只最后输出），用户当初的交待从观察名单/任务记录读回，项目近况复用
     `bubao_profile.go` 的项目事实；再读异常台账 `incident.list`（open，及 `last_at` 落在 `lastRunAt` 之后的条目），
     把反复失败的 `attempts`、配置没改成、运维动作报错纳入事实；范围按 `scope` 过滤；每件读不到就写「读不到」，不当成没事发生。
   - **去重**：事实指纹 = 任务 id + 状态 + 进度视图摘要 + 项目事实摘要 + 未结异常（id|attempts|lastAt）；与 `lastFactKey` 相同则本轮不调模型
     （`observe` 模式静默，`suggest` 及以上也不重复报告）。
   - **判断（模型，≤ 45s）**：输入只是采集事实 + 上次结论；输出严格 JSON：
     `{ observations: [{ text, taskId? | projectName? }], suggestions: [{ kind: new_task | adjust_task, name, goal, projectName, taskId?, command? }] }`；
     宿主校验：`projectName` 必须出现在本次调查里、`taskId` 必须是本次读过的行标识、条数沿用调度上限（新开 ≤ 5 / 调整 ≤ 8）；
     模型没接上或超时的丢弃该条，不修不改。
   - **收口（宿主）**：报告落主对话气泡（同 `bubao:task-status` 样式，带 fixture id）并更新 `lastRunAt / lastFactKey`；
     有建议时摆建议卡，可逐条确认；确认后才派活（新任务走既有路由与创建，调整旧任务走命令/插需求）。
4. **与已有汇报分工**：watcher 已经逐件报任务完成/失败/待确认；巡场只报**范围级变化与建议**，不重复逐件汇报；
   同一时段（时/日）至多一次报告；与「每日汇总」同一套报告通道，不新增推送，未读角标照现有规则计。
5. **确认后派活的档位**：确认门是用户手势；用户确认后新建的任务取工作台当前档位（P0-3 快照规则），巡场自身的采集/判断不取档、不升档；后续自动改进/重试沿用任务快照（见 P0-3 2B）。

**边界与红线**

- 巡场不自动建任务、不自动改任务：所有写操作都过确认门；目标仍只来自用户的话（建议文案由模型生成，
  确认后才是用户接受的交待）。
- 无用户原话时不得替用户随意挑云端 Agent/远控设备/MBot，不做「随便挑一个现成的」兜底。
- 巡场沿用 P0-3 的授权档位与必确认两类；涉及删除/密钥/部署/花钱照旧拦截。
- 不超过每日模型调用上限（默认与配置时段数一致，同一时段只跑一次）；不因为巡场结果去重失败而重复调模型。
- 报告文案遵守「不能是模板 / 许诺句式」守门：点名任务或项目，不写空话。
- 不做工作线/任务级批量执行、不做后台静默重启任务；不改动已有任务状态。
- 不自动把异常台账条目标 `resolved`：只能建议，用户确认后走 `incident.resolve`。

**验收**

- 用户开启「每天 09:00 巡场，范围：全部任务，模式：摘要 + 建议卡」：到点主对话出现巡场报告气泡，
  列出当前进行中/待处理/已结束变化与 1–3 条点名任务/项目的建议。
- 点某条建议 → 进入确认卡，确认后才建任务或给旧任务发命令；不点则不产生任何新任务。
- 连续两次巡场事实无变化时，第二次不调用模型、不重复报告。
- 关闭/删除该定时项后不再唤醒；跨重启保留配置与上次巡场去重键；错过时段不补跑。
- 巡场不以普通定时提示词进入意图分类，不会产生「巡场」相关的垃圾任务行。
- 巡场报告与建议不出现模板句、不出现未调查过的项目名。
- 某任务反复失败已进异常台账：巡场报告点名该任务与出现次数，并给出「重试 / 改配置 / 接管」建议卡，不自动静默重跑或替用户结案。

**测试落点**：新增 `guiapp/bubao_patrol_test.go`（事实采集含进度视图与未结异常、去重键、白名单、无变化不调模型、确认前不写、结构化配置登记、
`Kind = "bubao_patrol"` 经执行器路由到巡场而不进入 `delegate_task`）、
`corelib/scheduler` 的 `Kind` 列持久化与旧库迁移往返用例、定时项与配置读写用例；
前端设置面板与建议卡组件测试、`bubaoWorkbench.test.tsx` 回归报告通道；
真实模型路径可沿用 `bubao_board_intent_http_test.go` 的 httptest 形状。

---

### P1-5 开机推荐统一：画像驱动的模板卡片（合并 Bunny 开场卡与现有画像卡）

**目标**：工作台开机只保留一个推荐面 —— 以现有画像卡为主体；Bunny 式「开场模板卡片」不再作为独立的静态入口，
而是作为画像推荐的**场景/类别**（定时、收尾、看产出、内容创作、新闻简报等），由画像事实填充项目、时机与理由；
只有当画像不足（新用户、无项目、画像生成失败）时，才退回通用模板兜底。

**现状**：
- 已有 `BubaoProfileBriefing` + `BubaoProfileSuggestion`（title / why / prompt / project_path / project_name / mode / class），
  五类建议 class（schedule / finish / closeout / visible-result / recent-visible），必须点名画像里的项目并带「为什么是现在」，
  「一天一张卡」、已接下/跳过状态都已有（`guiapp/bubao_profile.go:136/157`、`bubaoProfile.ts:31/69`、`BubaoProfileCard.tsx`）。
  现在一张卡只允许一类：`bubaoProfileClassOf`（`bubao_profile.go:749/1075/1165`）选出唯一类，提示词要求
  `class` 必须等于该类，门禁测试 `bubao_profile_gating_test.go:19-85` 断言 class 相等、别的类会被丢弃、
  该类没有合格项目时不回退到别类。
- 还没有 Bunny 式开场模板卡；空聊天只有欢迎气泡（`bubaoChat.ts`）。
- 结论：现有建议 class 本质上就是「模板」的雏形。统一方式不是再加一组静态卡片，而是把模板做成**画像驱动的场景**。

**做法**：

1. **一个推荐面、一个类别字段 `class`，两层来源（不新增 `scene`）**：
   - 现有 `BubaoProfileSuggestion.Class`（`guiapp/bubao_profile.go:136-152`，注释已写明「这一类建议」）和前端
     `bubaoProfile.ts:31/69`、`BubaoProfileCard.tsx` 都已在用 `class`；**不要再并行加一个语义重叠的 `scene`**，
     两个枚举只会各自漂移。把 `class` 直接扩成场景注册表的 id（现有五类
     schedule / finish / closeout / visible-result / recent-visible 保留，新增 content-piece / news-brief）；
   - `BubaoProfileBriefing.Source` 已表示 model/rules，**不要**在同一结构里再放同名 `source`；建议项只新增
     `origin: "profile" | "fallback"`（兜底模板卡在 briefing 上标 `fallback: true`）区分来源；
   - 画像建议（主）：现有画像卡照旧产出建议，每条带 `class` 场景与 `origin: "profile"`；
   - 通用模板兜底（次）：仅当画像项目数为 0、画像失败、或全部建议都不接地时显示 2–4 条通用开场模板
     （内容创作、新闻简报、每日汇总等，`origin: "fallback"`），点选只把话填入草稿等待用户补充，**不伪造项目、不伪造 why**。
2. **场景注册表（Go 侧一份，id 即 `class`）**：每个场景定义
   `{ id, title, requiredSlots, promptSkeleton, defaultMode, suggestSchedule, grounding }` 并带版本号；
   类别枚举与提示词里的 class 白名单（`bubaoProfileSystemPrompt` / `bubaoProfilePoolSystemPrompt`）都从注册表生成，
   不在多处硬编码。`bubaoProfileTextVersion` 当前是 `"v7"`（`guiapp/bubao_profile.go:69`），新增类与切换语义必须升版
   触发旧卡重做；`bubao_profile_gating_test.go` 的 `class = schedule` 等断言同步更新。
   宿主先按画像事实预筛适用场景（已排期覆盖的项目不再提排期，沿用 `bubao_profile_schedule.go`），
   用户切换场景时把目标 class 作为「首选类」传给 `bubaoProfileClassOf` 选类/候选池；
   模型只在指定类内写文案并补全 prompt，不能自创场景或槽位；**首选类没有合格项目时按现有规则给空数组/提示
   「这一类眼下没有合格项目」，不静默落到别的 class**（`bubao_profile_gating_test.go:72-85` 已钉住不回退语义）。
3. **画像 × 模板联动示例**：
   - 模板「定期汇总」+ 画像里反复手动做周报的项目 → 「把『XX』的周报排成每周五 17:00 的定时任务」（预填项目与频次）；
   - 模板「内容创作」+ 项目产出/主题 → 「用『XX』项目的素材出一版对外发布稿」；
   - 模板「新闻简报」+ 画像主题 → 带主题与来源范围的简报任务；无本地项目时落 chat 模式，不强行绑目录，
     此时接地锚点只能是画像的 `threads` / `facts`，没有锚点就丢弃该条。
4. **交互与缓存（不能把 class 编进 key）**：同一张画像卡内提供场景切换（如「换个方向：定时 · 收尾 · 看产出 · 内容创作」），
   不新增第二张卡或第二个入口。现有 `bubaoProfileKey`（`guiapp/bubao_profile.go:910`）只按「日期 + 项目清单」算 key，
   `Picked` / `PickedPaths` / `Skipped`（`:183-193`）都挂在同一张卡上；**不要把 class 拼进 `bubaoProfileKey`**，否则每切一次场景
   就换 key、重置已接下/跳过状态、还可能再弹一张卡。改为在 briefing 文件与 `bubaoProfileState` 里按 `(key, class)` 缓存候选：
   新增 `alternatives: map[class][]BubaoProfileSuggestion`（及当前选中的 `active_class`），切场景只换 `suggestions`，
   `Key / Day / Picked / PickedPaths / Skipped` 原样保留。现有 `BubaoProfileBriefing()`（`:1842`）只读模块缓存并靠异步
   `startBubaoProfileBriefing` 生成一次，需新增绑定 `BubaoProfileSwitchClass(class)`（同步 `App.d.ts` 并跑
   `check_wails_bindings.go`）：在 `bubaoProfileState` 锁内先取 `alternatives[class]`，没有才用 `bubaoProfilePoolSystemPrompt`
   生成一条并用现有的 in-flight/recheck 方式防重入；前端 `normalizeBubaoProfileBriefing`（`bubaoProfile.ts:190-201`）
   要补解析新字段。已接下的建议跨 class 也按标题/提示词去重，不会换个模板名再次出现。
5. **兜底模板点选语义**：只把模板文本填进输入草稿（用户可改再发送），不直接建任务；
   兜底卡同样记账，避免同一天反复自动弹出同一模板。

**边界与红线**

- 不破坏现有画像守门：建议必须点名画像里的项目、why 必须接地、不出现机器词、文案版本号触发重做、
  一天一张卡、点选即交待（强制本机 + 指定工作目录）。
- 模板生成的建议同样受接地守门约束：模板不得编造项目、文件或事实，未接地的整条丢弃而不是修。
- 模板卡不绕过确认门自动建任务；兜底模板不假装了解用户。
- 回话与卡片文案遵守「不能是模板」守门（与「布宝的回话」同一原则）。

**验收**

- 新用户（无项目）开机看到通用模板卡，点选只填入草稿、不直接建任务、不出现编造的项目。
- 有项目后开机显示画像建议（可标注场景来源）；点选即交待沿用现行为并锁定建议点名的项目。
- 在画像卡里切换场景只重新排版同一天的卡，不产生第二张卡；已接下的建议不会以其他模板名重复出现。
- 模板生成的建议全部点名画像中的项目/主题，不出现未调查项目或机器词。

**测试落点**：扩展 `guiapp/bubao_profile_test.go`（场景预筛、模板来源、接地守门、空态兜底）、
前端 `bubaoProfile.test.ts` / `bubaoProfileCard.test.tsx`（场景切换、一天一卡、兜底卡点选只填草稿）；
视觉自检走 `bubao-workbench-preview.html?profile=1`。

---

### P2-1 并发上限与排队态（先核实后动）

**目标**：明确布宝同时执行的任务上限，超出时显示真实「排队中」，不把排队伪装成进行中。

**做法**

1. **现状核实结论（v4，2026-12-16）**：
   - MCP 任务状态词集合（`guiapp/mcp_contract.go:192`）为 `running / cancelled / failed / completed /
     needs_confirmation / waiting_review / idle / blocked_unknown`，**没有 `queued`**，`mcpGetTask` 也不返回排队状态；
   - `mcpCreateTaskBody` / `mcpStartPrompt` 没有全局并发上限或队列；同一任务用 `mcpAcquireTurn`
     （`guiapp/mcp_tasks.go:2466`）串行化，不同任务之间并发不受限；
   - 全局配置已有 `SubAgentConcurrency`（`app_maclaw_llm.go:5409` 读写、归一），但当前只用于编程子代理编排器
     `Orchestrator.configuredSubAgentConcurrency`（`guiapp/orchestrator.go:180`），不约束 MCP 创建的任务；
   - 另一套 `chat_task.go` 已有独立的 `queued` 状态与 LLM 并发调度器，与 MCP 任务层不互通，不能直接当布宝任务队列用；
   - 结论：P2-1 如要立项，需要在布宝派发层新增队列与 `queued` 状态映射（前端/板面/待处理/巡场共用词表），
     不能把观察上限 64 或 `SubAgentConcurrency` 当作既有执行队列；默认值按实际模型配额压测后再定。
2. **若需新增，队列放在布宝派发层（单一 dispatcher，加锁）**：
   - 状态词 `queued`（界面「排队中」）与既有状态并列，不改已有状态名；
   - 默认 FIFO，不插队；确认/插需求作用在已运行任务上，不进入队列；
   - 上限为可配置标量项：加进 `AppConfig` 与反射 Schema 即自动可 patch（走 `applySchemaConfigField` 默认分支），
     但**不是加字段就完**：要像 `SubAgentConcurrency` 一样在加载 / 保存 / 补丁时归一与夹紧
     （`corelib.NormalizeSubAgentConcurrency`，调用点 `guiapp/app.go:7906`、`:10791`，现有读写绑定在
     `guiapp/app_maclaw_llm.go:5409` / `:5417`）；若需要枚举/复杂校验则改走 `PatchConfigFields` 显式 `case` 并登记
     `schemaConfigStructuredSwitchKeys`（同 P1-1 规则）。前端面板若以字面量键调 `PatchConfigFields`，仍按守卫要求补显式 `case`；
     默认值待实测模型配额后定，**不照抄 20**；
   - 取消排队任务直接移除，不产生产物；重启后未开始的排队任务按配置决定恢复或显式取消，不静默丢；
   - watcher 不把排队中当进行中，不在安静期/汇报里说「在等你」，只展示排队中；轮到后自动转进行中并登记观察。
     排队项**不占观察名单槽位**：`bubaoWatchMaxTasks = 64`（`guiapp/bubao_watch.go:57`，满了在 `:343` 拒绝登记）是观察上限，
     队列只在真正开始执行时登记观察；若 64 满则继续留在队列里并如实回报「排队中」；
   - 重启恢复要显式定策略：要么把队列落成小持久文件（未开始项恢复），要么重启即取消未开始项并在 UI 写明「重启后未开始的排队任务不保留」，
     不能静默丢；验收用例两种策略都覆盖。
3. 状态词在板面、待处理条、巡场、汇报共用同一份（见 §2.0）。

**边界**：不把观察名单上限 64 当成执行并发；不改变已有任务内部行为；排队不等于失败，不触发重试/改进循环。

**验收**：派发超过上限的任务时，超出的显示排队中且不弹确认；前面任务结束后自动开始，watcher 汇报不重复不丢；
取消排队任务不留下空目录或汇报。

---

## 3. 暂不做 / 不照搬的部分

> 注：四档授权模式（含「始终授权」）、逐轮长对话摘要、主动定时巡场、开场模板卡片与画像统一已按你的要求移入 §2（P0-3、P1-3、P1-4、P1-5），不在此列。

| Bunny 的能力 | 决定 | 理由 |
| --- | --- | --- |
| 「事项」命名与产品话术 | 不照搬 | 布宝已退役该词，沿用会与既有文案守门测试冲突；改用 P1-2 的「工作线」 |
| 20 项并发上限 | 不照抄数字 | 需先核实 MCP 任务层能力与模型配额，见 P2-1 |
| 与 Bunny 相同的模型型号与档位命名 | 不照搬 | 预设只表达「快/均衡/强」三种取向，具体型号来自用户自己的服务商配置；照抄型号名会把档位绑死到某一时期的市场供应与计费 |
| 右上角统一的「设置」齿轮（定时任务 / 模型 / 布局 / 远程 / 插件） | 不照搬 | MaClaw 的设置、模型、插件、远程各有既有归属，再建一个总齿轮就是维护第二套窗口与状态源。计划是把「模型搭配」放进现有设置（P1-1）、巡场放进现有定时任务管理（P1-4），不新增总入口 |
| `/new-bunny` 斜杠命令 | 用按钮替代 | P0-2 的「新开一场」按钮语义相同（只清当前对话，任务与文件保留）；斜杠命令要多一套解析与可发现性，按钮已够用 |
| 「换任务接手」时自动关闭原任务 | 不自动做 | 布宝已有跨任务调度给旧任务发命令 + 插需求；「关闭原任务」属于用户的显式手势（取消/停止），不能由布宝替他关。上下文延续交给 P1-2 的工作线承接 |
| 飞书机器人「长任务超过 3 分钟额外提醒」 | 不纳入本轮 | 布宝已有 watcher 的进度/待确认汇报与未读角标；IM 侧再加定时提醒属于新增推送频率，会与既有去重/安静规则冲突，且是远程连接细节，不是工作台原理 |
| 输入框 `@` 唤起「电脑操控」 | 不单列 | 电脑操控已通过插件/能力市场接入 MaClaw；`@` 显隐只是输入组件的能力发现层，不改变布宝「协调者 + 独立任务」的分工，可在后续插件选择器统一做 |

---

## 4. 实施顺序与预估

| 顺序 | 项目 | 改动面 | 风险 | 依赖 |
| --- | --- | --- | --- | --- |
| 1 | P0-1 待处理状态条 | 前端组件 + 现有任务视图读取 + 运维待确认枚举（只读、脱敏） | 低 | 无；ops 部分建在 `bubaoOpsPendingStore` 上 |
| 2 | P0-2 上一场可找回 + 新开一场 | `bubaoChat.ts` + 存档 Go 侧 + 少量 UI | 中（涉及存档模型与迁移） | 无 |
| 3 | P0-3 工作台授权模式（含始终授权） | **3A 已落地**：四档选择框 + 风险确认 + `permission_mode` 透传 + 本地任务 owner 钉定与 `stampFullControl` 裁决；**3B 待做**：本地其余派发路径（云工作区/远程编程）快照、远端执行边界（云代理/远程设备标 `enforced:false`）、必确认分类硬拦截（`SecurityFirewall.Check` 顶部独立支）、任务侧快照存储、可见性与审计（不碰数据面/运维确认门） | 高（安全边界 3B 完成前未闭环） | 3B 先评审必确认分类并补 `full` 档拦截回归；同步更新 AGENTS.md 安全门段落；与 `bubaoOpsStepRequiresConfirm` 按「两层确认门」隔离；先落 3B-1/3B-3 再宣称红线闭环 |
| 4 | P0-4 任务进度查询 | 新增只读进度绑定 + 数据目录读动作 `task.progress`（目录/读判定/`BubaoDataRead`/守卫测试四处接线）+ 视图结构（含未结异常、`retryable`/`block_reason`/`stale`/`Stop`）+ 「当前在做啥」宿主推导 + 目标解析 + 四处共用 | 中（改多处读同一视图，需防状态词分叉） | 依赖 `mcpGetTask` 已有 steps/checks/children 与 `bubao_incident.go` 台账；`BubaoTaskStatus` 返回形状不改；先补 `waiting_review` / `blocked_unknown` 状态词映射与未知态文案；`App.d.ts` 手工同步 |
| 5 | P1-1 模型搭配预设 | config 字段（Schema 元数据 + 结构化显式 case 与 `schemaConfigStructuredSwitchKeys` 成对登记，只含 provider/model）+ 设置面板 + 建任务默认值 | 低-中 | `config.schema` 显示 patchable；显式 case 与登记必须同时存在（只登记会被通用分支整块覆盖）；前端字面量键过 `check-main-ui-guards.mjs` |
| 6 | P1-2 持续工作线 | 新持久对象 + 板面分层 + 派发注入 | 高（涉及面广） | 命名拍板；建议 P0 稳定后再做 |
| 7 | P1-3 逐轮长对话摘要 | 摘要存储（`bubao_chat_state.db` 新表、`bubaoChatStateMu` 内写）+ 逐轮更新调用 + 上下文注入 + 历史展示 | 中（涉及模型调用与存档） | 与 P0-2 同一会话记录生命周期与同一临界区快照；先定接地守门与长度上限 |
| 8 | P1-4 主动定时巡场 | 定时配置（结构化显式 case 登记）+ `ScheduledTask.Kind` 独立路由（含表列迁移与两个执行器分流）+ 事实采集（含未结异常）+ 模型判断 + 建议/确认卡 | 中-高（主动触发，需守确认门与去重） | 依赖定时任务通道（不重载 `TaskType`）；复用 P0-4 进度视图、异常台账与画像事实；确认门与 P0-3 授权联动；不自动 `incident.resolve` |
| 9 | P1-5 开机推荐统一（画像驱动模板） | 画像建议结构（扩展现有 `class` + `origin`，不新增 `scene`）+ 场景注册表 + 空态兜底卡 + 卡片交互 + 按 `(key,class)` 缓存与 `BubaoProfileSwitchClass` 绑定 + 升版 `bubaoProfileTextVersion` | 中（涉及现有画像守门与每日一卡状态机） | 基于现有画像卡；场景 id 即 `class`，key 不变，提示词白名单由注册表生成；门禁测试与 v7 文本版本同步 |
| 10 | P2-1 并发上限与排队态 | 已核实 MCP 任务层无队列 / 无 `queued` 状态；如立项在布宝派发层加 `queued` 队列（不占 watcher 64 槽），上限走配置 Schema 标量并归一夹紧 | 中（涉及调度语义） | 无；先按实际模型配额压测再定默认值；重启恢复策略需显式拍板 |

每一步落地时都按仓库惯例：先写/补测试，再跑对应 Go 包与 `guiapp/frontend` vitest；
视觉改动走 `bubao-workbench-preview.html` 自检；涉及回话文案的遵守 AGENTS.md「布宝的回话：不能是模板」。

---

## 5. 开放问题与推荐默认

| # | 问题 | 推荐默认 | 影响项 |
| --- | --- | --- | --- |
| 1 | 工作线叫法 | 「工作线」（后端 `BubaoLine`） | P1-2 |
| 2 | 上一场保留几场 | 最近 10 场 | P0-2 |
| 3 | 授权档位是否跨重启记住 | 工作台选择会话级，重启回「跟随全局」；已派发任务的钉定快照随任务保留（缺记录/过期回落全局，不升级） | P0-3 |
| 4 | 巡场错过时段是否补跑 | 不补跑，只记下次时间 | P1-4 |
| 5 | 巡场默认模式 | 关闭；开启后默认「观察 + 建议卡」，不自动派活 | P1-4 |
| 6 | 对话摘要长度与频率 | ≤ 400 字，每轮至多一次调用 | P1-3 |
| 7 | 并发上限默认值 | 已核实 MCP 任务层无队列/无 `queued` 状态；如立项需在布宝派发层新增队列并压测定默认值（不照抄 20），`SubAgentConcurrency` 只管编程子代理编排 | P2-1 |
| 8 | 进度问句能否给预计完成时间 | 不估算 ETA；只报已用时、步骤进度与最近活动时间，并说明无估算依据 | P0-4 |
| 9 | 「无新活动」阈值 | 10 分钟无新活动即标停滞迹象，说「约 X 分钟没有新活动」 | P0-4 |
| 10 | 运维待确认提案是否跨重启保留 | 不保留：维持进程内单次使用与 10 分钟 TTL；重启后不显示已失效提案，用户重说一次即可 | P0-1 / P0-3 |
| 11 | 结构化配置（模型搭配、巡场配置）怎么改 | 显式 `case` 校验 + 登记 `schemaConfigStructuredSwitchKeys` 必须成对存在：只登记不写 `case` 会让通用分支整块 JSON 反序列化覆盖、跳过校验；两者齐备后设置面板、`config.schema` 与布宝 `config.patch` 共用同一条写路径；仅在需要独立保存接口时另开 | P1-1 / P1-4 |
| 12 | 任务授权快照存在哪里 | 过渡期沿用任务 owner 黏性记录 + `TaskPermissionPinned`；目标态收敛为任务元数据单字段，解除与纯编程页签共享记录 / 30 天过期的耦合 | P0-3 3B |
| 13 | 自动流程（改进/重试/插需求/定时/巡场/IM）取什么档位 | 沿用该任务已钉快照，不重新取工作台档位、不升档；只有用户手势新派发才取工作台当前档位 | P0-3 3B |
| 14 | 聊天任务选「智能授权」怎么办 | 当前安全降级为逐次确认（不承诺目录内免确认）；是否给聊天任务接项目内路径信任需工具层白名单单独评审 | P0-3 3B |
| 15 | 云端 agent / 远程设备任务的授权档位怎么显示 | 本机不参与其工具执行，快照标 `enforced: false`，展示「由远端决定」，不把本地档位当成远端承诺；待远端协议支持权限字段再单独接入 | P0-3 3B |
