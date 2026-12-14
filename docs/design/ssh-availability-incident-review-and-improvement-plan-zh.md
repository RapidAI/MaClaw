# SSH 可用性事件链复盘与改进计划

日期：2026-09-18
范围：语义工具迁移（semantic managed surface）中的能力可用性设计
状态：事故链已闭合，补偿层全部就位；本计划面向防复发与框架演进。2026-12-14 事故后仍有三项**明确未做**的遗留（代码·安全姿态 P1、代码·框架 P2、运维 P3），已分别立项并写入 §9

## 修订记录

| 版本 | 改动 |
|------|------|
| v2 | 初版：背景/根因/计划 A–D/风险/附录 1 变更集 |
| v3 | A2 增加外来改动排除警示 + 附录 2；B4/D1 合并为单一事件源；C1 验收精确化为五项枚举；B3 三档分级；新增跟踪与责任节 |
| v4 | 附录 3 实测验证命令；语言一致性修复；B3 P1 与 §2 风险评估对齐；预先声明两个已知预先存在测试失败 |
| v5 | C1 增加 C2 依赖声明；B2 增加按家族的场景适用性（N/A）规则；D1 增加分母计数 ssh_turn_total；A1 动态 IP 缓解写入正文 |
| v6 | 事实核查轮：对照仓库实况逐条核对全部可验证声明（测试名、文件清单、债务上限、事件时间线），全部成立；仅附录 2 外来清单补入 `AppSidebarShell.tsx` 并强调"提交前重新核对"（外来集合随时间增删） |
| v7 | 跨文档一致性轮：对照 `semantic-tool-routing-design-zh.md` §11.60 修正两处——① §2 增加"与既有设计文档的关系"，明确 reviewed 表预算依赖已下沉的共用暴露闭包、不存在 Hub 一次性下发 N 授权的风险，并注明早期分析引用的对齐决议已被 §11.60 取代；② B3 增加审计范围声明（暴露闭包 corelib 共用、headless 差异只在准入层，不重写矩阵） |
| v8 | 执行轮：① B1 交付 `docs/design/managed-surface-migration-checklist-zh.md`；② B4/D1 落地——单一事件源 `[ssh-availability]`（turn_total 分母 + rescue 三层分子）、trajectory 机器可读层标记 `[ssh-rescue:<layer>]`；③ B3 审计完成，结果见附录 4（4 项立项 + 2 项注释修复） |
| v9 | 追加批变更入附录 1：观测事件流、报告可见性修复（assistantRoundProse）、凭据防线（write_file 描述 + fs.write cue）、browser/CU 注释修正；文件数 20→25；追加"报告可见性与凭据防线"分组 |
| v10 | 附录 3 补前端 vitest 命令（追加批的报告可见性修复只靠 vitest 覆盖，缺命令则评审者无法验证该部分） |
| v11 | 17:42 事故追加修：① 分类器 collapse 保留 RunnerUp 证据（激活死字段）；② 规划器入口提升 RunnerUp-ssh（修 imSemanticIntentIsManaged 早退第二缺陷）；③ 路由 miss 只读地板（knowledge_search/memory_recall 保底 + 群边界门控）；④ 新增 §7"宁慢勿乱"设计原则 + A4（tree 时限 12s→30s，用户定向） |
| v12 | 附录 1 同步至 35 文件（RunnerUp/地板/时限批次 10 个新文件入册）；标注 `corelib/intent/classifier.go` 为与并行会话的共用文件；附录 2 补 `hub/internal/httpapi/llm_usage_reports.go` |
| v13 | 2026-12-14 事故追加：新增 §8——ssh 从工具面「消失」的机制链（请愿静默拒绝 → 目录 miss → 页面指路 craft_tool），落地修复（会话家族请愿走活的 legacy ssh 工具门 + 拒绝不再计为 catalog miss + 页面禁止脚本绕过），并给出新不变量与两个执行测试 |
| v14 | §8 续修：补上"结果未知"这一支——执行记录未结算时不递活工具（防重复执行），目录行与 `tools_search` 状态行按"结果未知/已用完"分流说真话；§8.3 判定收窄说明与 §8.5 遗留项按查证结果改写（"provider 绑定过期"假设已证伪，触发点是环境侧非 ok 结果） |
| v16 | 新增 §9：为三项**明确未做**的遗留制定落地计划——P1 远程命令结果分类的三方对齐（代码·安全姿态，须安全评审）、P2 退休但存活的选择如何续接（代码·框架，归属 C1/C2）、P3 运维三项分别立项（hub 反代 502 / LLM 上游链 502·504·超时 / ssh 认证失败与凭据明文落盘）。同时按代码事实修正 §8.2 与 §8.5 两处不准确表述：**桌面端的超时是"已结算失败"而不是"未知"**，Hub 侧却丢弃了同一等待实现回传的中断证据 |
| v15 | 自审修正：v14 里"执行记录跨 re-plan 仍是权威"的说法**不成立**——`planExecutionKey` 含 plan id 与 turn id，而 surface 继承发布新 scope 且不带走 retired grants；结果未知又被刻意排除在 re-plan 资格之外。代码注释、§8.3/§8.4/§8.5 全部按事实改写，"未结算"判据统一到仓库自己的 `tool.SelectionExecutionUnsettled`；回归测试改钉生产形状（计划仍持有该选择）并保留"计划答不上来"这一防御用例 |

## 1. 背景

2026-09-18 一天内，桌面用户通过 IM 助手连接驱网服务器（`www.driverdevelop.com`）的过程中连续暴露 7 个独立故障，全部表现为"SSH 工具不可用"或"无法完成服务器工作"。逐层修复、逐层暴露的顺序如下：

| # | 现象 | 根因 | 修复 |
|---|------|------|------|
| 1 | "SSH 工具配额用尽"，一回合只能执行 1 条命令 | `LabelSSH` 规则未声明 `MaxInvocations`（默认 1） | 两张规则表声明 8（与本地 shell 对齐），parity 测试钉住 |
| 2 | 旧参数形状（`session_id`/`action`）连续被拒，浪费迭代 | 语义 ssh 是闭 `{command}` schema，对话历史仍是 legacy 形状 | 准入前参数清洗 `semanticSSHInvocationArgs`（exec 模式剥宿主绑定装饰键） |
| 3 | 无存活会话时整个回合没有任何 connect 路径 | connect 能力只存在于 legacy 工具，而 legacy 只在非降级 LabelSSH 回露面出现 | connect 模式 provider（会话-less 时发布，schema `{host,user,password,port,label,command?}`）+ 规划 gate 放行 + petition 门放行 |
| 4 | 降级回合 petition 扩展死在解析器置信地板 | "降级变更型家族一律 miss"姿态无例外 | 地板豁免 + 保护性投影（只保留 ssh 与只读家族，其余变更型标签丢弃） |
| 5 | 纯 fallback 回合（无托管表面）petition 直接 false | `PetitionToolCall` 第一行守卫要求 `semanticSurface != nil` | `grantLegacySSHPetition`：overlay live legacy ssh 工具，同 effectful 预算与群聊门控 |
| 6 | 授权后重发调用仍被拒（overlay 被重建抹除） | `BuildToolsForModelRequest` 无表面分支从策略面重建 `c.tools` | 重建改道 `setVisibleToolDefinitions`（重放 overlay） |
| 7 | connect 成功后同回合无法执行命令；模型拿到数据却说"无法执行" | catalog 按回合开始时绑定（connect 模式），同回合不切换 | connect schema 增加可选 `command`，dispatch 连接后立即执行 |

另有 1 个非代码问题：服务器端 fail2ban/云防护对该出口 IP 间歇封禁（13:47 失败 → 14:07 成功 → 14:41 失败 → 手动 unban 后恢复），属外部诱因。

## 2. 根因（设计错误）

**把有状态生命周期能力（connect→exec→close + 宿主会话绑定）塞进了为无状态能力设计的每回合授予模型，并在撤除恒可用 legacy 表面时未为"分类器降级"与"宿主状态缺席"提供等价退路。**

后果：ssh 可用性同时耦合五个此前不存在的依赖——UIC 置信/降级标志、provider 发布状态（会话存在性）、兄弟预算、解析器地板、跨请求 overlay 状态。每个依赖按序在生产中变成故障模式。"修完一层暴露下一层"不是运气差，是同一设计假设的连锁投影。

同类风险评估：当前受管家族中仅 ssh 是"跨连接+执行生命周期 + 远程有状态"的能力，因此受害最深。`browser.control.web`/`computer.control.desktop` 是本地桌面绑定（有 bound-runtime 测试守护）；`database` 已有自己的 petition 先例；`shell.execute.local`/`fs.read.local` 等无状态家族风险低。

**与既有设计文档的关系**：reviewed 表上的 ssh 预算（MaxInvocations 8）依赖 `semantic-tool-routing-design-zh.md` §11.60 的框架级修复——暴露闭包已下沉到 `coretool.NextRepeatSelections` 由两个宿主共用，"每族同时只暴露一个"在 GUI 与 Hub/headless 两侧一致执行，因此不存在该文档 §1746 行警告过的"Hub 一次性下发 N 个授权"风险。本计划的分析过程中曾引用 `maclaw-srv-gui-architecture-review.zh-CN.md` 的 2026-09-05 对齐决议作为先例，该决议所述风险已由 §11.60 在框架层消除，以 §11.60 为准。

设计不变量（已写入可执行文档 `guiapp/semantic_ssh_connect_test.go` 的 `TestSSHAvailabilityIndependentOfClassifierAndSession`）：

> ssh 可用性绝不依赖分类器健康度与会话状态。四条独立退路：自信分类规划 / 降级地板豁免 / 无表面 petition 救援 / leftover 保留，任一单层改动破坏整体保证即红灯。

## 3. 改进计划

每个条目带**验收标准**；无验收标准的计划项等于没有计划项。

> 2026-12-14 事故后新立项的三项遗留（代码·安全姿态 P1、代码·框架 P2、运维 P3）不在本节 A–D 之内，各自立项于 §9。

### A. 立即（运维与收尾，本周）

| 项 | 内容 | 验收标准 |
|----|------|---------|
| A1 | 服务器 fail2ban 增加 `ignoreip = 114.249.214.255`（当前观察到的出口 IP，见风险表"动态出口"缓解：优先云安全组白名单，fail2ban ignoreip 为双保险；若出口变化，D1 的 connect 失败率回升会提前暴露） | 连续 3 天不再出现 `no supported methods remain`；`fail2ban-client status sshd` 该 IP 不在封禁列表 |
| A2 | 本次代码改动（变更集见附录 1）走代码评审后提交。**注意：工作区混有并行会话的在途改动（llm 层、分类器、hubcenter、前端 SidebarNavRail 等，见附录 2），提交时必须逐文件显式指定附录 1 清单，禁止 `git add -A` 式提交** | 评审通过且合入；不变量测试在 CI 通过；`git show --stat` 的变更文件集与附录 1 完全一致 |
| A3 | 完整验收：重启 → "连接驱网服务器，查看状态" → 同回合拿到状态报告 | 一次真实回合内完成 connect + ≥1 条命令，模型不再让用户去 SecureCRT |
| A4 | **tree 分类时限 12s→30s**（`app_embedding.go`、`hardware_agent_runtime.go` 的 `FusionTreeDeadline`）。原则（用户原话）：**"用户需要稳定，宁愿慢，也不愿意乱"**——12 秒到点即降级是今天全部"缺工具"事故的 chaos 根源；等到 LLM 超时才降级，用首 token 延迟换正确分类与稳定表面。验收：`[UnifiedIntentClassifier] Layer 3 failed ... timed out` 日志频率显著下降；D1 的 rescue 事件率随之下降（分子分母同源可比） | 慢 hub 时段（如今日）降级回合占比下降；首 token 延迟增加 ≤18s 被用户明确接受 |

### B. 短期（防同类债复发，1–2 周）

| 项 | 内容 | 验收标准 |
|----|------|---------|
| B1 | **迁移评估清单**（交付物 = `docs/design/managed-surface-migration-checklist-zh.md`）：legacy 工具迁往受管表面前必须书面回答四个问题——① 分类器降级（Degraded/亚地板）时该能力从哪条路径可达？② 宿主状态缺席（会话/文档/配置绑定）时 provider 是否仍能发布？③ 跨请求状态（overlay/petition 授予）挂在哪个字段、`BuildToolsForModelRequest` 重建时谁重放？④ 每回合预算是多少、耗尽时模型看到什么？任一问无答案即不准迁移 | 清单文档合入；下一个迁移工具（候选：无）按清单走一遍并留记录 |
| B2 | **不变量测试先行**规范（并入 B1 清单的第 ① 问）：迁移前先写"可用性不变量"四场景矩阵测试（自信规划/降级豁免/无表面救援/回露保留），再动表面。**注意按家族声明场景适用性**：场景 3（无表面救援）依赖该家族存在 legacy 等价物可 overlay——`browser.control.web`/`computer.control.desktop` 等无 legacy 工具的家族，此场景标注 N/A 而非判失败；场景 4（leftover 保留）同理只适用于有 builtin 工具残留的家族 | 规范合入 B1；ssh 的 `TestSSHAvailabilityIndependentOfClassifierAndSession` 作为范式引用；B3 每家族的矩阵结果中明确标注各场景适用/N-A |
| B3 | **受管家族退路审计**（方法 = 把 B2 的四场景矩阵逐家族执行一遍）。按风险分三档：**P0 宿主绑定家族**（`document.write.office` 的 spreadsheet qualifier、`business.data.mis`/`database` 的 profile 绑定、`browser.control.web`/`computer.control.desktop` 的桌面绑定）——与 ssh 同构风险，逐个写全四场景矩阵测试；**P1 有状态但本地家族**（`shell.execute.local`、`fs.write.local`）——§2 评估为低风险，此处为确认性检查：跑矩阵、缺口立项；**P2 无状态家族**（`information.search.web`、`information.fetch.web`、`artifact.acquire.remote`、`fs.read.local`）——只过 B1 检查表的四问，不写矩阵。**审计范围声明**：暴露闭包（预算/兄弟）是 corelib 共用代码（§11.60），GUI 侧不变量测试已覆盖其语义，headless 差异只在宿主各自的准入层——本计划的清洗（wash）仅存在于 GUI 准入路径，reviewed headless 执行器（`corelib/agentservice/dynamic_host_ssh.go`）未改动，B3 对 headless 只核查"准入差异是否引入新缺口"，不重写矩阵 | 每家族一份矩阵/检查结果（headless 差异核查单列一行）；发现的缺口各自立项（不在本计划内静默修） |
| B4 | **petition 救援可观测事件流**（B4 与 D1 是同一事件源的两个消费者，**只埋一次点**）：在 grant/overlay 路径写一个结构化事件（事件名、层、工具名、预算消耗、模式），trajectory 写入与 `maclaw.log` 计数都从该事件派生 | 任一救援后的 trajectory 能机器读出"哪层接住了回合"；D1 的计数有数据源；不存在第二套平行埋点 |

### C. 中期（框架修订，下次语义框架迭代时）

| 项 | 内容 | 验收标准 |
|----|------|---------|
| C1 | **生命周期能力一等公民**：统一 action 化 adapter（一个 always-published 的 ssh 适配器按 action 分发），消灭 connect/exec 模式分裂。**依赖：必须在 C2 之后或与 C2 同批落地**——C1 删除的地板豁免与 overlay 救援由 C2 策略表承接，C2 未就绪时 C1 单独落地会造成可用性回退 | 精确可数：以下补偿机制被删除或降级为配置——① connect 模式分裂（provider 双模式挂接、`semanticSSHSchemaIsConnectMode`）删除；② connect schema 的 `command` 字段删除（action=exec 天然覆盖）；③ 救援消息特判删除（统一 schema 无形状差异）；④ 参数清洗收缩为纯装饰键剥离（`action` 已是声明字段）；⑤ 地板豁免与 legacy overlay 救援不删，改由 C2 策略表驱动。预算（`MaxInvocations`）与跨请求 overlay 重放是任何设计都保留的基础设施，不计入补偿层。不变量测试原样转绿；schema gate 基线中 ssh 的 `host`/`password` 穿越条目经单次统一 schema 评审后合并或删除 |
| C2 | **可用性策略声明式化**：把散落的三个特判收敛为每能力的声明式策略，由框架统一执行。策略形状（草案）：<br>`availability_policy: { degraded: miss \| keep \| petitionable, host_absent: publish_connector \| unpublished, budget: N, legacy_overlay: none \| on_fallback }`<br>注意：降级豁免的**保护性投影**（只保留请愿家族与只读家族、丢弃其余变更型标签）是执行器行为而非每能力配置，策略表不表达它——避免每个变更型家族各自声明"丢弃谁"导致组合爆炸 | 现有三个特判（`leftoverKeepsRemoteHostClassification`、地板豁免、`grantLegacySSHPetition`）各自替换为策略表条目，行为由同一执行器驱动；三个旧特判的定向测试原样转绿 |
| C3 | **降级回合表面语义化**：配合分类器域 fail-fast 窗口工作（并行会话已在 `corelib/intent/classifier.go` 推进），评估降级回合是否可携带"continuation of managed work"信号 | 评估报告一份；若做，降级回合的 petition 触发率下降（D1 计数对比） |

### D. 度量

| 项 | 内容 | 验收标准 |
|----|------|---------|
| D1 | `maclaw.log` 增加结构化事件：`ssh_rescue_layer={plan_exemption\|petition_expand\|legacy_overlay}`、`ssh_mode={connect\|exec}`，**以及分母计数 `ssh_turn_total`（分类为 ssh 家族的回合总数）**——只有分子没有分母时，"救援次数下降"无法区分"补偿层被消灭"与"ssh 回合本身消失（回归）"两种相反结论。随版本统计每层触发率 = 各层计数 / ssh_turn_total | 一个发布周期内能产出"各层触发率分布"报表，作为 C1/C2 收益评估基线；报表必须同时展示分子与分母 |
| D2 | 不变量测试矩阵扩展到 B3 确认有缺口的其他能力 | 同 B3 验收 |

## 4. 风险

| 风险 | 影响 | 缓解 |
|------|------|------|
| B3 审计发现更多缺口 | 工作量膨胀、产生"顺手静默修掉"的诱惑 | 计划明确：缺口各自立项，本计划只做审计与测试 |
| C1/C2 重构期间回归 | 二十余个刚稳定的测试被推翻 | 不变量测试是重构的安全网，先迁测试再迁实现；灰度期新旧执行器并行跑、diff 行为 |
| 降级豁免被后续维护者泛化到其他变更型家族 | 安全姿态腐蚀 | 豁免注释已写明"ssh 专属评审例外"；C2 策略表落地前任何泛化必须走安全评审 |
| fail2ban 白名单 IP 变化（动态出口） | 间歇封禁复发 | A1 验收含"连续 3 天"观察；复发时 D1 计数会显示 connect 层失败率回升 |

## 5. 跟踪与责任

| 项 | 责任 | 检查点 |
|----|------|--------|
| A1–A3 | 运维 + 原开发 | A2 合入后一周内 |
| B1–B4 | 语义框架维护者 | 每完成一项在本文件打勾并附链接；全部完成时开一次 30 分钟回顾，核对"是否有迁移绕过清单"。**进度（2026-09-18）：B1 ✅（检查表已交付）、B4 ✅（事件流落地）、B3 ✅（审计完成，见附录 4；L1–L4 立项）、B2 随 B1 交付** |
| C1–C3 | 语义框架维护者 | 框架修订立项时从本表生成子任务，不另行排期 |
| D1–D2 | 语义框架维护者（分别随 B4、B3 完成） | 第一个发布周期出基线报表 |
| P1–P3（2026-12-14 遗留，见 §9） | 语义框架维护者（P1/P2）+ hub 部署与运维（P3）+ 安全评审人（P1 放行） | 按 §9.4 的检查点表逐项打勾；责任人在首次评审会上指定，本表仍为角色占位 |

责任人在首次计划评审会上指定；本表"语义框架维护者"为角色占位。

## 6. 明确的非目标

- **现在不做 C1 大爆炸重构**：它会重开全部安全门评审、推翻二十余个刚稳定的测试，收益仅是补偿层减薄；框架自身修订时再做。
- **不放宽降级姿态的通用性**：地板豁免是 ssh 专属评审例外，B3 审计若发现其他家族需要同等待遇，须逐个走安全评审，不做泛化默认。

## 7. 设计原则：宁慢勿乱

用户原话（2026-09-18）："用户肯定是需要稳定，宁愿慢，也不愿意乱。"

本计划的所有取舍以此为准绳，已落地与待评审的具体化：

1. **已落地（A4）**：tree 分类时限 12s→30s——慢 hub 时宁可首 token 多等 18 秒，不让回合带着猜错的表面开始。
2. **已落地的稳定层**：四层可用性机制 + 只读地板——即使降级真的发生，表面也是确定性的（有保底的工具集），不是随机的。
3. ** tension 记录（与并行会话协商）**：tree 超时后的 10 秒 fail-fast 窗口（`corelib/intent/classifier.go`，并行会话所有）与宁慢勿乱存在方向张力——窗口内其他回合**立即**降级而非等待 30 秒。窗口的 burst 保护价值真实，建议其权衡时以本原则为输入（例如窗口内改为"等待但不上报失败"，或缩短窗口）。
4. **C1/C2 修订时的验收追加**：统一 adapter 与策略表落地后，rescue 事件率（D1）应趋近于零；非零即"还有乱"的信号。

## 8. 2026-12-14 事故：ssh 从工具面「消失」，模型改写自己的 SSH

### 8.1 现象与证据

用户在桌面任务「更新桌面docker到最新版本」中报告"ssh 工具不可用了？"。诊断包
`problem-reports/d/af29b6c353d5094ed2421a3724bdd9d3b283ee96cd9eef1ad956022f89b7ebcb/diagnostics.zip`
（maclaw.log + 轨迹 + 截图）给出的事件链：

| 时间 | 事件 | 证据 |
|------|------|------|
| 15:00:12 | 回合开始，分类=model discovery，layer=full | `maclaw.log` `[exec-router] … reason="model discovery"` |
| 15:00:14 | ssh 由请愿扩展授予（connect 模式，当时 0 个活会话） | `[ssh-availability] event=rescue layer=petition_expand mode=connect` |
| 15:25–15:26 | ssh 调用连续返回非 ok 结果（超时/掉线一类），模型反复换命令重试 | `[agent-loop] no-progress … (lastTool=ssh)`、`tool ssh tried a different command despite a non-ok outcome` |
| 15:26:24 | 模型请愿 ssh，被**空消息**拒绝 | `[semantic-routing] discovery tools_search did not load "ssh": granted=false message=""` |
| 之后 | 页面把这次拒绝渲染成「目录缺能力」，并指路 search_and_install_skill → craft_tool | 截图：`已调用工具 tools_search` → `craft_tool (用 Python + paramiko 连接 SSH 主机…)` |

### 8.2 机制链

0. **触发点：结果未定的 ssh 调用按安全规则持有波次**。掉线、或中断后 shell 仍未返回（命令可能还在远端运行）会让一次远程命令的结果变成"结果未定"，波次规则因此不自动列下一条（`结果未定：不要再次调用`），ssh 于是离开函数列表。**这一步本身是对的**——把结果未定当成可以立刻重跑，正是 §11.55 修掉的缺陷；问题出在模型被要求"再请愿一次"之后宿主怎么回答。（注：**超时在桌面端不算"结果未定"**：宿主等不到 prompt 时会发 Ctrl+C 中断并收回 prompt，那是已结算失败。桌面端与 Hub 端口径不一致这件事立为 §9.1 的 P1，不在本次修复范围内。）
1. **请愿静默拒绝**（`guiapp/im_agent_loop_shared.go`，`PetitionToolCall` 的 retired 分支）：本回合已经授予过、随后用尽（spent）的名字，再请愿时返回 `(false, "")`。空消息不携带任何事实——模型无法区分"这一回合的这次调用用完了"与"产品里没有这个能力"。
2. **静默拒绝被当成目录 miss**（同文件 `admitDiscoverySearchNeeds`）：请愿失败计入 `failed`，`failed>0 && !admitted && !held` 打开 `noteDiscoveryCatalogMiss()`，页面决策落到 `semanticToolsSearchDiscoveryUnloaded`：
   「这些名字这一步没有加载。先调用 search_and_install_skill，query 用用户的原话；没有可用 Skill 时再调用 craft_tool。」
   ——这句话把**本回合的授权状态**翻译成了**产品级的能力缺失**，并主动指路绕过受管表面。
3. **会话家族被当成一次性家族**：ssh 属于 `tool.IterativeRemoteCommand` 家族，会话在调用用尽后仍绑定在本回合；但目录行把 retired 名字写成"本轮授权已用尽，不要调用"（`semantic_turn_directory.go`），页面又把同一名字判成 miss。仓库自己的注释早已写明这句危害：
   > A repeat family spends an invocation. The session stays. The directory must not call that "本轮授权已用尽": that sentence is what sends the model to a script after the governed tool has left the function list.
4. **模型按指路离开受管表面**：`craft_tool` + paramiko 自己连 SSH。受管表面被整体绕过——会话绑定、每回合预算、凭据处理、审计全部落空。模型以为的"工具不可用"，实际只是"这一回合请愿不通"。

### 8.3 修复（本次落地）

| 层 | 改动 | 文件 |
|----|------|------|
| 请愿 | 会话家族被拒时改走**活的 legacy ssh 工具门**（`overlayLegacySSHTool`，层标记 `legacy_overlay`），不再静默拒绝；只有最后一扇门（live legacy 工具不可用）才落到空拒绝，并写结构化日志 | `guiapp/im_agent_loop_shared.go` |
| 目录/页面 | 会话家族的拒绝是**回合事实**，不是目录事实：不计入 `failed`、不打开 catalog miss；页面给出真实说明（这个能力仍在目录里、本回合暂时没有新的调用），并**明确禁止**装 Skill 或用 craft_tool/脚本绕过 | `guiapp/im_agent_loop_shared.go`、`guiapp/semantic_turn_directory.go` |
| 判定 | `semanticRetiredSessionFamily` 区分"会话家族"与"其他家族"，**判定刻意收窄到远程命令家族（ssh）**：只有会话仍绑定本回合的名字才享受"拒绝不计入 miss + 页面禁止脚本绕过"。本地写入/下载/仓库检查虽可续，但下一次调用是一次新效果——用尽即本回合对这个名字的授权到头，维持原契约；send/deliver/generate_pdf 是一次性家族，扩展路径仍是诚实的下一步。（第一版曾把判定放宽到"所有可续家族"，破坏了既有契约，已收回） | `guiapp/semantic_turn_directory.go` |
| 观测 | 拒绝原因落日志，并区分两种拒绝：未结算时写 `the session family's outcome is unsettled`，波次开不出来时写 `the session family is held`；下次事故可直接定位，不再只有 `granted=false message=""` | `guiapp/im_agent_loop_shared.go` |
| 防重复 | **结果未结算时不递工具**：执行记录是权威，判据取仓库自己的谓词 `tool.SelectionExecutionUnsettled`（awaiting-receipt / unknown / running = 尚未结算）——上一条命令可能还在远端运行，把活工具递出去等于邀请模型重复执行。未结算只给真话（不要再发新命令、不要重复上一条、开新一轮或让用户确认远端状态），**闭家族**才走 legacy 工具门 | `guiapp/im_agent_loop_shared.go`、`guiapp/semantic_turn_directory.go` |
| 目录行 | 目录行与页面说同一件事：执行记录仍是"未结算"时（不论计划还在不在回答这个选择），目录行写"结果未定，不要再次调用"，`tools_search` 状态行写 `[结果未定：不要再次调用]`，不再写"本轮授权已用尽"——那句话是把模型推向脚本的最后一推 | `guiapp/semantic_turn_directory.go` |
| 作用域 | 这次持有**按表面（scope）生效**：执行记录的键含 plan id 与 turn id（`planExecutionKey`），而 surface 继承（失败 re-plan / 请愿扩展）会发布新的 scope 并新建空的 retired grants，父表面的记录在子表面读不到。这不是漏洞——**结果未知被刻意排除在 re-plan 资格之外**（`corelib/tool/semantic_replan.go`："unknown external effects and awaiting receipts are intentionally excluded"），继承不是这条持有的成因；请愿发生在跑过那条命令的同一个表面上，记录读得到 | `guiapp/semantic_turn_directory.go` |

### 8.4 新不变量

> **会话家族的"本回合用尽"永远不会变成"能力不存在"**：只要远程会话仍绑定在本回合，受管 ssh 必须以某种形式继续可达（managed 波次 → legacy 工具门），且任何页面不得把该名字渲染成目录 miss，或指路 craft_tool/脚本绕过。
>
> **"结果未定"与"用尽"必须分开说**：上一条命令结果未结算时，宿主不得递出活工具（命令可能还在远端运行），但页面必须说清"结果未定、不要再重复"，而不是"授权已用尽"或"能力不存在"。判据只有一条：**执行记录**，不是计划——计划只决定这个家族能不能**继续**（下一个兄弟节点），不决定它是不是**安全可再调**。

执行形式（`guiapp/semantic_ssh_connect_test.go`）：
- `TestDiscoverySpentSSHPetitionReopensTheGovernedSurface`——波次仍在时，用尽后再次请愿必须重新拿到受管 ssh（层标记 `[ssh-rescue:petition_repeat]`），且页面不得出现扩展路径。
- `TestDiscoverySpentSSHPetitionFallsBackToTheLiveSSHTool`——计划里已经开不出下一个兄弟节点（波次列不出来）时，请愿改走活的 legacy ssh 工具门（层标记 `[ssh-rescue:legacy_overlay]`），仍不得指路扩展路径。
- `TestDiscoverySpentSSHRefusalIsNotACatalogMiss`——最后一扇门关闭时，拒绝仍不得打开 catalog miss，也不得写"未装载"。
- `TestDiscoveryUnsettledSSHFamilyKeepsTheDoubleRunGuard`——结果未结算时不得递出活工具，页面必须写明"结果未定"，且仍不打开 catalog miss。两种形状都要守住：**计划仍持有该选择**（生产形状：调用过了、grant 已退休、计划还在）与**计划答不上来**（防御：记录的权威不因计划沉默而失效）。

### 8.5 遗留项（不在本次静默修掉的范围内）

- **这次持有按表面（scope）生效，不跨 surface 继承**：执行记录的键含 plan id 与 turn id（`planExecutionKey`），surface 继承会发布新的 scope 并新建空的 retired grants，父表面的记录在子表面读不到。**这不削弱本次修复**：结果未知被刻意排除在 re-plan 资格之外，所以"未结算"不是继承产生的状态；请愿发生在跑过那条命令的同一个表面上，记录读得到。真正需要跨继承延续的是"re-plan 后已不在计划里的 ssh 选择如何续接"，见下条。
- **触发点是环境侧的非 ok 结果，不是绑定过期**。先前怀疑"ssh 发布模式随活会话数在回合中途变化（connect→exec→select）导致 provider 绑定过期"（`dynamic_binding_stale`）——**该假设经查证不成立**：`dynamic_binding_stale` 只作用于 MCP/skill 的动态目录，builtin ssh 走的是计划 + 签发机制，不经过那条路径。真实链条是：一次 ssh 调用返回非 ok 结果（掉线 / 中断后 shell 仍忙）→ 结果判为"结果未定"（命令可能还在远端运行）→ 波次按安全规则持有该家族 → 工具离开函数列表 → 模型请愿 → 宿主静默拒绝 → 页面误判 catalog miss → 模型改用 craft_tool 自己连。
- **"结果未定"的判定在两端不一致，而且桌面端的超时并不是"未知"**——这是本次没做、必须单独评审的安全姿态问题，落地计划见 §9.1 的 P1。事实：桌面端 `trustedSSHWaitResult`（`guiapp/semantic_ssh.go:1634`）读的是等待实现回传的 notice——宿主等不到 prompt 时会发 Ctrl+C 并收回 prompt，这种情况判**已结算失败**（`trusted_ssh_timeout` → `[system rejected]`）；只有"中断后 shell 仍未返回 / 传输不可用 / 掉线"才判**结果未定**（`trusted_ssh_outcome_unobserved` → `[system unknown]`）。Hub 侧相反：`executeReviewedHostBoundSSH`（`corelib/agentservice/dynamic_host_ssh.go:182`）在 `:206` 先判等待期限到期就返回 `host_ssh_timeout`，**把同一个等待实现回传的中断证据整个丢掉**，于是超时被判结果未定；框架设计文档 `semantic-tool-routing-design-zh.md:1347` 写的又是"超时/断连 = unknown"。三条口径、两套物理依据，按错误码名字对齐会引入重复执行风险。收窄这条判据属于安全姿态变更，**必须单独论证、单独评审**，本次不静默做掉。本次只保证：**结果未结算时不递活工具**（不邀请重复执行），且宿主对模型说真话。
- 回合中途被"用尽"的那个 ssh 选择（已经不在当前计划里时）应如何续接，属于 C1/C2 的统一 action 化范畴。本次只保证它不再被说成"能力不存在"，不解决"如何续接"。落地计划见 §9.2 的 P2。
- 诊断包同时暴露了三个**与本次修复无关、必须各自立项**的问题：hub 自 13:11 起持续 502（`MaClawSrv 不可达`，nginx 反代不到后端 MaClawSrv）；LLM 上游链在 11:33–11:50 出现超时 / 502 / 504 / TLS 握手失败；09:35 那轮对 10.58.34.75 的 ssh 失败是**密码不对**（`no supported methods remain`），且口令明文落进了轨迹与日志。三项分别立项，计划见 §9.3。

## 9. 明确未做事项的落地计划（2026-12-14 事故后立项）

### 9.0 本节说明

2026-12-14 事故（§8）落地三轮修复后，还剩三件**明确没有做**的事。它们没被顺手做掉的理由各不相同：P1 改的是安全姿态（收窄"结果未定"的判定范围），按 §7「宁慢勿乱」必须单独论证、单独评审；P2 是框架级问题，终态形态由 C1/C2 决定；P3 需要 hub 部署侧与运维权限，本工作区拿不到。

本节把这三件事写成可执行的计划，规则照旧：**每项带验收标准，无验收标准的计划项等于没有计划项**；每项都写明"不做什么"，避免执行时被顺手扩大范围。

三条约束贯穿本节：

1. **不静默改安全姿态**（§6、§7）：P1 的代码改动必须经安全评审放行；本节先只交付对照表、论证与测试设计。
2. **执行记录是权威，计划不是**（§8.4）：P2 不引入第二套"这个选择能不能续接"的判据。
3. **说真话**（§8.4）：P3 每一项都要落到"用户看到的文案 / 运维看到的告警"，不能只改日志。

### 9.1 P1 远程命令结果分类：设计 / 桌面端 / Hub 三方对齐（代码·安全姿态）

对照表文档：`docs/design/remote-command-outcome-taxonomy-zh.md`。**P1-1（共享分类）与 P1-3（防回归）已落地；P1-2（Hub 侧收窄"结果未定"）仍待安全评审放行**——Hub 端保持今天的保守口径，桌面端分类不变。

#### 9.1.1 现状与证据

两端其实用**同一个等待实现**，但读法不同，于是同一物理事件在两侧得到不同判定：

| 物理事件 | 桌面端（GUI） | Hub（headless） | 框架设计基线 |
|---|---|---|---|
| 命令根本没写出去（无会话 / 前置校验失败） | 可撤回（`semanticEffectNotStarted` → "工具仍可用"） | `host_ssh_session_unavailable` → **结果未定** | — |
| 写入前掉线 | 可撤回（`semanticSSHInPlaceLostBeforeWrite`） | `host_ssh_session_disconnected` → **结果未定** | — |
| 等待期限到期，宿主已发 Ctrl+C 且 prompt 已回收 | **已结算失败**（`trusted_ssh_timeout` → `[system rejected]`） | `host_ssh_timeout` → **结果未定** | "超时/断连 = unknown" |
| 中断后 shell 仍忙 / 传输不可用 | 结果未定（`trusted_ssh_outcome_unobserved` → `[system unknown]`） | `host_ssh_outcome_unobserved` → 结果未定 | 同上 |

证据到行：

- 等待实现只有一处：`corelib/remote/ssh_manager.go:806 WaitForOutputContext`。期限到时它会发 Ctrl+C（`h.Interrupt()`），并在输出尾部附一条 notice——`"[maclaw] 命令执行超时，已发送 Ctrl+C 中断"` / `"…（无输出），已发送 Ctrl+C 中断"` / `SSHWaitTimeoutShellBusyNotice`（`"[maclaw] 命令执行超时，中断后 shell 仍未返回"`，`ssh_manager.go:15`）。
- 桌面端**读** notice：`guiapp/semantic_ssh.go:1634 trustedSSHWaitResult` 把"已发中断"判成 `trusted_ssh_timeout`、"shell 仍忙"判成 `trusted_ssh_outcome_unobserved`；`guiapp/semantic_ssh.go:1751 trustedSSHCommandResult` 再把前者渲染成 `[system rejected]`、后者渲染成 `[system unknown]`；`guiapp/im_agent_loop_shared.go:8980 semanticSelectionOutcomeUnknown` 的判据就是 `[system unknown]` 前缀（底层 `corelib/agentruntime/semantic_outcomes.go:44`）。
- Hub 侧**不读** notice：`corelib/agentservice/dynamic_host_ssh.go:182 executeReviewedHostBoundSSH` 在 `:206` 先判 `runCtx.Err() != nil` 就返回 `host_ssh_timeout`，把 `WaitForOutputContext` 返回的 lines（含 notice）整个丢掉；`corelib/agentservice/dynamic_semantic_execution.go:618 dynamicHostObservedExternalUnknown` 把 `host_ssh_timeout` / `host_ssh_session_disconnected` / `host_ssh_session_unavailable` 一律列为"结果未定"。
- 框架设计基线：`docs/design/semantic-tool-routing-design-zh.md:1347` 写的是"超时/断连 = `unknown`，不自动重连重跑"。

三个可观察后果：

1. 桌面端一次超时后可以开下一个兄弟命令（`guiapp/im_agent_loop_shared.go:3129 openNextRepeatSibling` 的注释写明"宿主停等"属于已结算失败）；Hub 侧同一次超时把授权消费成"结果未定"，模型被告知"没人能证明命令没在跑"——而证据（Ctrl+C 已送达、prompt 已回收）恰恰就在被丢掉的那段输出里。
2. Hub 把"根本没写出去"（无会话 / 写入前掉线）记成"结果未定"：物理上确定没发生，却白烧一次授权，并对模型说了假话。
3. 三条口径（设计 / 桌面端 / Hub）各说各话；未来任何一次"按错误码名字对齐"的改动，都可能把一个**未发出中断**的期限到期判成已结算失败，直接招来重复执行。

#### 9.1.2 目标

- 分类判据从"错误码的名字"换成"物理事实"，两端共用同一张对照表：① 未写出 → 可撤回；② 已发中断且 prompt 回收 → 已结算失败；③ 已发中断但 shell 仍忙 / 传输不可用 → 结果未定；④ 期限到期但未发出中断 → 结果未定。
- 同一物理事件在两端给同一判定（`corelib/agentruntime/semantic_outcomes.go` 的注释已写明这条要求："every host makes the same retry decision"）。
- 堵死"按名字对齐"这条未来的风险路径。

#### 9.1.3 非目标

- 不改桌面端现状分类（"已发中断 + 回收 prompt = 已结算失败"是评审过的取舍，本次不动）。
- 不引入自动重试，不改「宁慢勿乱」，不碰一次性家族（`generate_pdf` 等）契约。
- 不在 Hub 侧新增中断发送（见 P1-4）。

#### 9.1.4 方案

| 子项 | 内容 |
|---|---|
| P1-1 共享分类 | 把 notice 解析从 `guiapp/semantic_ssh.go` 提到 `corelib`（`corelib/remote` 或 `corelib/agentruntime`）的一处共享函数，输出稳定分类码（`not_started` / `interrupted_settled` / `outcome_unobserved`）；桌面端与 Hub 都调用它，删掉两端各自的 notice 解析 |
| P1-2 Hub 侧按物理事实分类 | `executeReviewedHostBoundSSH` 先看 `WaitForOutputContext` 回传的 notice 再决定错误码；`host_ssh_timeout` 拆成 `host_ssh_interrupted`（已结算失败）与 `host_ssh_outcome_unobserved`（结果未定）；`host_ssh_session_unavailable` 与写入前的 `host_ssh_session_disconnected` 改回"未开始"（可撤回），不再计入 `dynamicHostObservedExternalUnknown` |
| P1-3 防回归 | 表驱动测试（4 个物理事件 × 2 个宿主）；一条**负向**断言——"未发出中断的期限到期被判为已结算"必须让测试变红；在 `SelectionOutcomeUnknown` 的注释里写明"`timeout` 一词在两端不指同一件事，按名字对齐会引入重复执行" |
| P1-4（**默认不做**） | 让 Hub 在"期限到期且无法回收 prompt"时也发 Ctrl+C。收益是两侧口径彻底统一；代价是 headless 下会杀掉用户希望它继续跑的长任务。按 §7 只登记不实施 |

#### 9.1.5 验收标准

1. `corelib` 里有一处共享分类函数 + 一份对照表文档 `docs/design/remote-command-outcome-taxonomy-zh.md`；桌面端与 Hub 两端都调用它，代码里不再存在两份 notice 解析。
2. 表驱动测试覆盖 4 个物理事件 × 2 个宿主，全绿；其中包含 P1-3 的负向断言（"未发中断判已结算" → 红）。
3. 现有用例原样转绿：`guiapp/semantic_ssh_unobserved_test.go`、`guiapp/remote_watch_test.go`、`corelib/agentservice/dynamic_host_ssh_test.go`、`corelib/agentservice/dynamic_semantic_replay_test.go`。
4. Hub 侧"未开始"回到可撤回后，`host_ssh_session_unavailable` 不再被 `dynamicHostObservedExternalUnknown` 计入（有定向断言）。
5. 有一份安全评审记录，含红线条款：**"未发出中断的期限到期不得判为已结算"**。
6. 框架设计文档 `semantic-tool-routing-design-zh.md:1347` 那句"超时/断连 = unknown"补上按物理事实分档的说明——否则下一位维护者仍会按名字对齐。

#### 9.1.6 风险 / 依赖 / 交付物 / 责任 / 检查点

- **风险**：P1-2 收窄了 Hub 侧的"结果未定"集合 → headless 下模型可能重发一条其实已结算的命令。缓解：放宽的唯一依据是"宿主自己产生的中断证据"，且只放宽"已发中断且 prompt 回收"这一种；P1-4 明确不做。共享分类函数落到 `corelib` 会同时影响桌面端与 headless 的既有测试；用基线对照法判定"是否新增失败"。
- **依赖**：安全评审拍板（P1-2 属收窄未知集合）；不依赖 C1/C2；P3 的运维事实（Hub 侧超时实际频次）作为评审输入。
- **交付物**：对照表文档 + 共享分类函数 + 表驱动测试 + 安全评审记录 + 框架设计文档修订。
- **责任占位**：语义框架维护者（实现）、安全评审人（放行）、运维（提供 Hub 超时频次）。
- **检查点**：① 对照表与测试设计先评审（不改代码）→ ② 安全评审放行 → ③ 实现 → ④ 随框架迭代窗口合入。

### 9.2 P2 退休但存活的选择如何续接（代码·框架）

#### 9.2.1 现状与证据

受管面的"续接"有两道前置，**都挂在同一个表面 + 同一份计划上**：

1. `guiapp/im_agent_loop_shared.go:3129 openNextRepeatSibling`：先要 `semanticRetiredGrantForName` 找得到退休授权（退休表是表面本地字段，见 `guiapp/semantic_turn_directory.go:898`），再要 `semanticSelectionByID(c.semanticSurface.plan, retired.SelectionID)`（`:3146`）**在当前计划里仍能找到这个选择**，才开得出下一个兄弟节点。
2. `guiapp/semantic_tool_routing.go:5544 publishSemanticChildRevision`：发布子表面时 `childScope.PlanID/TurnID` 被改写，并用**空的** `retiredGrants: make(map[string]tool.InvocationGrant)`（`:5606`）造子表面；父表面的退休事实既没进子表面，也没进子计划。

于是：**一次远程命令用尽后，只要计划被重写（失败 re-plan 或请愿扩展），这个选择就"既不在计划里、也不在退休表里"**——既开不出兄弟节点（`openNextRepeatSibling` 找不到 selection），也识别不出"它已退休但会话还活着"（退休表是空的）。剩下的只有 legacy overlay 兜底（`overlayLegacySSHTool`），而 legacy 面的参数形状与凭据处理路径和受管面不同——正是 C1 要消灭的分裂。

注：结果未定**不会**经由 re-plan 走这条路（`corelib/tool/semantic_replan.go` 的 `ReplanFailureEligible` 只认 `*_binding_stale` / `*_bound_execution_unavailable`）；会让选择从计划里消失的是**普通失败**触发的 re-plan。

#### 9.2.2 目标

- 给"已退休、但会话仍绑定本主体、且仍在同一任务里"的远程命令选择，一条**受管的续接路径**，不依赖 legacy overlay 兜底。
- 续接资格只由执行记录决定（§8.4）：结果未定 → 不递活工具（不变）；已结算失败 → 可续接。

#### 9.2.3 非目标

- 不改一次性家族契约（`send` / `deliver` / `generate_pdf` 用尽后不再有续接；`TestDiscoveryUnloadedNeedsDoesNotKeepPlanCall` 必须保持绿）。
- 不复活 connect/exec 分裂（终态由 C1 统一 action 化）；不在本项里解决 P1 的分类问题（两条独立不变量）。

#### 9.2.4 方案

| 子项 | 内容 |
|---|---|
| P2-1 退休但存活显式化 | 表面新增 `retiredButLive`（selection id → {家族、会话 id、参数形状、最后结算状态}）；退休时写入，**随表面继承**（子表面从父表面复制，而不是空 map） |
| P2-2 续接判据 | 仅当"会话仍绑定 + 结算状态 = 已结算失败"才允许开续接波次；结果未定一律不续接（与 P1 独立） |
| P2-3 计划侧留位 | 计划被重写时，若存在退休但存活的选择，计划器保留一个续接节点（或由表面在计划外挂一个续接选择），使 `openNextRepeatSibling` 的两个前置不再同时落空 |
| P2-4（随 C1/C2 退役） | 统一 action 化 adapter 用 `action=resume` 承接续接，P2-1~P2-3 的临时结构随之退役 |

#### 9.2.5 验收标准

1. 一条端到端回归用例覆盖**生产形状**（调用过了、grant 已退休、计划已重写且不再列出该选择）与**防御形状**（计划答不上来）：续接路径可达，页面不说"能力不存在"、不指路 craft_tool/脚本绕过。
2. `guiapp/semantic_ssh_connect_test.go` 现有四条用例原样转绿：`TestDiscoverySpentSSHPetitionReopensTheGovernedSurface`、`TestDiscoverySpentSSHPetitionFallsBackToTheLiveSSHTool`、`TestDiscoverySpentSSHRefusalIsNotACatalogMiss`、`TestDiscoveryUnsettledSSHFamilyKeepsTheDoubleRunGuard`。
3. 一次性家族契约保持：`generate_pdf` 授权用尽后**仍要**打开 catalog miss；`TestDiscoveryUnloadedNeedsDoesNotKeepPlanCall` 绿。
4. 定向断言：退休但存活的选择在**子表面**上可被读到（退休表随表面继承）。
5. 负向用例：结算状态为"结果未定"的选择**不得**因本项变得可调用（双跑防护不被削弱）。
6. 随本项交付一页设计说明（续接契约的字段与状态机）。

#### 9.2.6 风险 / 依赖 / 交付物 / 责任 / 检查点

- **风险**：把"退休"从"用尽"扩展到"续接"，可能削弱一次性家族的授权边界。缓解：退休但存活**只对会话家族**开放（沿用 `semanticRetiredSessionFamily` 已收窄的判定：仅远程命令家族 ssh），一次性家族不进入该表。子表面继承退休事实可能让"更早的失败"跨计划复活；缓解：继承只带"结算状态 + 会话绑定"，不带"是否已完成"——完成集合仍由 `tool.LoadCompletedSelections` 单独投影。
- **依赖**：终态形态依赖 C1/C2；P2-1/P2-2 可先落地，不等 P1。P2 的"结算状态"取值依赖 P1 的分类口径；P1 未落地时按现有口径实现（桌面端：已结算失败 / 结果未定）。
- **交付物**：表面字段 + 继承逻辑 + 回归测试 + 一页设计说明。
- **责任占位**：语义框架维护者。
- **检查点**：本节评审通过后优先落 P2-1/P2-2（不依赖 C1）；P2-3 随下一次计划器改版；P2-4 随 C1。

### 9.3 P3 运维三项（分别立项，三者互不依赖）

#### 9.3.1 P3-1 hub 反代 → MaClawSrv 的 502（13:11:00–15:26:11）

**现状与证据**（诊断包 `logs/`）：

- `logs/bots/main.log`：`13:11:02` 起 `POST /api/v1/bots/main/inbox hub=hub.maclaw.top status=502`，`err="MaClawSrv 不可达 body=<html>…502 Bad Gateway…nginx/1.24.0"`，最后一条 `15:26:11`。
- 同时段 `/api/v1/bots/conversation` 轮询同样 502（`maclaw.log` 13:11:00、13:19:23、13:41:29…），`[hub-llm-service] probe failed … status query failed: 502 Bad Gateway`（13:19:28、13:41:29），`[capability-market] managed sync … status=502`（13:41:29）。
- `logs/registration.log`：`13:10:59` 起 `RemoteHubClient.Connect failed … websocket: bad handshake`——**WebSocket 同时断了**，起点比第一条 502 早 3 秒。
- 结论：**hub 侧 nginx 反代不到后端 MaClawSrv**（HTTP 与 WS 同时失败），桌面端代码没有问题；窗口约 2 小时 15 分。

**目标**：反代不可用时能被快速发现、快速失败，并说清这是服务端故障而不是用户的问题。

**非目标**：不在桌面端做"绕过 hub"的通道；不改 MaClawSrv 业务逻辑（需 hub 部署侧定位）。

**方案**：① hub 侧对反代上游做探活 + 熔断/退避（上游不可达时快速失败，不把每次请求都打到后端）；② nginx 侧显式化 `proxy_connect_timeout` / `proxy_next_upstream`，502 错误页带上游标识以便归因；③ 桌面端把 502 的呈现从"MaClawSrv 不可达"改为可归因文案（hub 反代不可达 / 上游未响应 / 属服务端故障），并与"工具不可用"区分开——这正是本次事故里最容易误判的一点。

**验收标准**：

1. 上游不可达时反代在 ≤2s 内让请求失败（p95），且错误响应带上游标识。
2. 桌面端文案能把"hub 反代故障"与"工具不可用 / 凭据错误"区分开（定向用例）。
3. 一次演练（临时停 MaClawSrv）能复现 502 并验证恢复；结论进运维手册。
4. 告警：反代 502 连续 ≥5 分钟 → 值班可感知（通道由运维指定）。
5. hub 侧给出 13:11–15:26 这段窗口的**根因结论**（后端崩溃？重启？连接数耗尽？），结论回填本节。

**风险**：探活/熔断参数过紧会把偶发抖动放大成拒绝服务。缓解：熔断只对"连续不可达"触发并带半开探测，参数由运维按真实流量定。

**依赖**：**hub 部署侧与运维权限**（本工作区无法验证 hub 后端状态；`https://hubs.maclaw.top/` 首页 200，但 `/health`、`/api/v1/health`、`/version`、`/api/version` 全部 404——这些路径不存在，不能作为探活依据）。

**交付物**：运维配置变更 + 演练记录 + 桌面端文案改动 + 本节回填的根因结论。

**责任占位**：hub 部署 / 运维 + 桌面端文案负责人。

**检查点**：① 立项确认（运维接单）→ ② 根因结论回填 → ③ 演练验收。

#### 9.3.2 P3-2 LLM 上游链的 502 / 504 / 超时（11:33–11:50，与 P3-1 时间不重叠）

**现状与证据**（`logs/maclaw.log`）：

- `11:33:03` `[bubao] reply compose failed … simple LLM request reached its scheduling budget after 10s and was detached: context deadline exceeded`（走 hub 的 `hub.maclaw.top/api/llm/v1/chat/completions`）。
- `11:34:31` `POST https://codegen.qianxin-inc.cn/api/v1/chat/completions … status=error http_status=502 elapsed=4.166s`（上游网关错误，body 提示 upstream 不可用）。
- `11:41:14` 同一上游 `http_status=504 elapsed=5m0.026s`（主回合，`messages=101 tools=13`，请求体 174KB）。
- `11:42:11` `[enterpriseknowledge] background sync: Get "https://hub.maclaw.top/api/digital-assets/sync/manifest": net/http: TLS handshake timeout`。
- `11:50:43` / `11:50:46` `hub.maclaw.top/api/llm/v1/chat/completions` `http_status=0 context deadline exceeded` 与 `wsarecv: A connection attempt failed`；`11:50:58` `[hub-llm-service] probe failed … context deadline exceeded`。

关键观察：**同一条调用链上并存两套超时预算**——轻量请求 10s（11:33），主回合 5min（11:41）。上游挂起时用户要等 5 分钟才拿到失败。这与 §7「宁慢勿乱」并不冲突：那条原则说的是"为正确性多等"，不是"为故障多等"。

**目标**：上游故障时快速失败并说清是哪一段（连接 / TLS / 网关 / 上游超时）；不同用途的请求有分级预算；后台同步不与前台共担预算。

**非目标**：不换上游、不改模型选路策略（另有并行会话在做）；不把 5 分钟超时改成一个数就了事。

**方案**：① 超时预算按用途分级并显式命名（轻量分类/摘要 ≤10s、主回合 ≤N s、后台同步独立预算），日志带"预算名"，让"等了多久"可归因；② 失败分类：连接失败 / TLS 握手失败 / 502 / 504 / 超时，各自独立错误码与文案，不混成"LLM 失败"；③ 后台同步（enterpriseknowledge 等）不与前台共用调度预算，失败只记日志不打断回合；④ 上游 502/504 的退避与熔断（与 P3-1 的探活机制分开实现，但同一份告警口径）。

**验收标准**：

1. 每个失败类别有独立错误码与面向用户的文案（定向用例覆盖 5 类）。
2. 每条 LLM 请求日志带"预算名 + 实际耗时 + 失败类别"，可按类别聚合。
3. 主回合超时的**上限**由运维/产品拍板并写进配置；验收要求"上游持续挂起时，用户在预算上限内拿到失败"，不再出现 5 分钟静默等待。
4. 后台同步失败不影响前台回合（有定向用例）。
5. 一次模拟 502 的演练产出可归因日志。

**风险**：把主回合预算调短可能让慢但正确的上游被误杀。缓解：分级而不是统一调短；慢上游通过"预算名 + 命中次数"观测后再调整。

**依赖**：与 P3-1 共享 hub 侧告警口径；与并行会话的 LLM 传输改动**不要同时改同一文件**（`corelib/agent/llm_retry_status.go`、`corelib/llm/user_facing_http_error.go` 等在并行会话的在途清单里）。

**交付物**：预算分级配置 + 错误码与文案 + 埋点 + 演练记录。

**责任占位**：LLM 传输负责人 + 桌面端文案负责人。

**检查点**：① 立项确认 → ② 错误码与文案先评审 → ③ 随并行会话的 LLM 改动之后合入（避免同文件冲突）。

#### 9.3.3 P3-3 ssh 认证失败与凭据治理

**现状与证据**：

- 09:35 那轮对 `10.58.34.75` 的连接失败是**认证失败**（`no supported methods remain`），不是工具面问题：受管面在不在都连不上。
- **口令明文落盘**：同一条轨迹 `trajectories/2026-12-14_09-35-48.046_chat_18f0faed364f74f0.json` 的 `hop_run.goal` 里含 `10.58.34.75 mayong SUnion3…`（口令明文，此处掩码）；`logs/maclaw.log` 的 `[AgentLoop] start` 行也带同一段明文。
- 这一条与 fail2ban 封禁（A1）是两回事：封禁表现为连接被拒 / 超时，认证失败表现为"方法不被接受"。

**目标**：认证失败与"工具不可用"在文案上彻底分开；口令不再以明文进入轨迹与日志；凭据轮换有归属。

**非目标**：不在客户端存 SSH 口令（凭据仍由用户提供或托管，不落盘进业务库）；不动 A1 的 fail2ban 白名单。

**方案**：① 错误码与文案：`ssh_auth_failed`（凭据被拒，给出核查指引）与 `ssh_tool_unavailable`（工具面问题）彻底分开，页面上不得混用"不可用"；② 脱敏：轨迹与日志写入前对目标口令 / 密码做掩码（覆盖 goal、user text、tool args 三处入口）；③ 凭据治理：口令不进对话正文（引导用户走凭据托管入口），轮换流程有 owner；④ 诊断包导出沿用同一套脱敏——诊断包会外发，明文口令随包走就是凭据外泄。

**验收标准**：

1. `ssh_auth_failed` 有独立错误码与文案，且不出现"工具不可用"字样（定向用例）。
2. 轨迹与日志中不再出现口令明文（定向用例：构造含口令的 goal，断言落盘内容已掩码）。
3. 诊断包导出同样脱敏（用例 + 一次人工抽检）。
4. 凭据轮换与托管有 owner 与入口（运维 / 产品指定）。

**风险**：脱敏规则可能误伤正常文本（例如用户讨论密码学）。缓解：掩码只针对已知形态（目标主机相邻的凭据串、常见口令字段），并保留可审查的原文引用位置。

**依赖**：需要 hub 部署侧 / 运维配合确认凭据托管入口。

**交付物**：错误码与文案 + 脱敏实现与用例 + 凭据治理说明。

**责任占位**：桌面端（文案与脱敏）+ 运维（凭据托管）。

**检查点**：① 立项确认 → ② 脱敏用例先写后改 → ③ 与 P3-1/P3-2 无先后依赖。

### 9.4 顺序、依赖与检查点总表

| 项 | 类型 | 前置 | 是否需要他人权限 | 检查点 |
|---|---|---|---|---|
| P1 | 代码·安全姿态 | 无（对照表先行） | 是（安全评审） | 对照表评审 → 安全评审放行 → 实现 → 框架窗口合入 |
| P2 | 代码·框架 | P2-1/P2-2 无前置；终态依赖 C1/C2 | 否 | 随本节评审通过即可动 P2-1/P2-2；P2-3 随计划器改版；P2-4 随 C1 |
| P3-1 | 运维 | 无 | 是（hub 部署侧） | 立项 → 根因结论回填 → 演练 |
| P3-2 | 运维/代码 | 与并行 LLM 改动错开 | 部分 | 立项 → 错误码与文案评审 → 合入 |
| P3-3 | 运维/代码 | 无 | 部分（凭据托管） | 立项 → 脱敏用例 → 合入 |

三条防走偏约束：

- P1 的实现**必须**在安全评审之后；本节只交付对照表、论证与测试设计。
- P2 不得顺手动一次性家族契约或 C1 的形状。
- P3 三项**分别立项、分别验收**：不得因为"都是故障"合并成一张工单，也不得用其中一项的结论代替另一项。

### 9.5 实施状态（2026-12-14 落地轮）

| 项 | 状态 | 交付物 |
| P1-1 共享分类 | ✅ 已落地（评审后收紧） | `corelib/remote/ssh_outcome.go`（`ClassifySSHWaitOutcome` + **三类**结果码 unobserved / settled / interrupted；兑现不了的 `not_started` 已撤掉，零值改为保守读法）；桌面端 `trustedSSHWaitResult` 与 Hub 端 `hostSSHWaitOutcomeCode` 都读它，两端不再用 `default` 兜底成成功；notice 从捕获文本的**末行**读，远端命令自己打印 notice 文本不能左右分类 |
| P1-3 防回归 | ✅ 已落地（评审后补强） | `corelib/remote/ssh_outcome_test.go`（逐个物理事件 + 负向红线断言 + "命令自己打印 notice 文本"断言 + 真正测到取消）、`corelib/agentservice/dynamic_host_ssh_outcome_test.go`（Hub 端保守口径 + "认不出来的 outcome 不是成功"）、`guiapp/semantic_ssh_outcome_taxonomy_test.go`（桌面端分类与模型可见文字分开 + "认证失败不得把结果未定收窄"） |
| P1-3 防回归 | ✅ 已落地 | `corelib/remote/ssh_outcome_test.go`（四个物理事件 + 负向红线断言）、`corelib/agentservice/dynamic_host_ssh_outcome_test.go`（Hub 端保守口径钉住）、`guiapp/semantic_ssh_outcome_taxonomy_test.go`（桌面端分类与模型可见文字分开） |
| P1-2 Hub 侧收窄 | ⛔ **未落地（按计划卡在安全评审）** | 改动与论证已写在 `docs/design/remote-command-outcome-taxonomy-zh.md` §4；评审签字后按该节执行，负向断言必须保持红 |
| P2-1/P2-2 跨表面继承 | ✅ 已落地（评审后重做记账） | 退休事实随表面继承（`inheritRetiredFacts`），并且**每一条退休事实带着它写记录时的 scope**（`semanticRetiredFact`）；事实只追加不覆盖：同名能力再次退休时旧事实不会被抹掉——旧事实可能正持有一条"结果未定"的持有。执行记录按事实里的 scope 读，不再硬编码当前表面的 scope；于是"已结算的会话家族"在**子计划仍持有父 selection 的生产形状**下也读作"可继续"，而不是"本轮授权已用尽" |
| P2-3 计划侧留位 | ⏳ 随 C1 | 在当前计划下开受管续接波次需要该选择仍在已发布的计划里，属统一 action 化（`action=resume`）的范畴；本轮不硬改计划结构 |
| P3-1③ 502 文案分离 | ⚠️ 桌面端已可归因，hub 侧未做 | 桌面端现状已经把反代的 502 页面连同上游名写进日志（`err="MaClawSrv 不可达 body=<html>…502 Bad Gateway…nginx/1.24.0"`），聊天文案按既有评审保持"服务端连不上"的口径、与"工具不可用"分开；真正缺的是 **hub 侧的探活与告警**（本工作区拿不到部署权限），以及 13:11–15:26 那段窗口的根因结论 |
| P3-3 凭据与认证失败 | ✅ 桌面端部分已落地（评审后重做脱敏） | `guiapp/credential_redaction.go`：口令按标签（补齐 JSON 键形态、`--password` / `sshpass -p`、中文标签）、**按值**、**目标主机相邻凭据串**三种形状脱敏；轨迹在**会话副本上结构化遮蔽**后再落盘，文件仍是合法 JSON、含 `&` `"` 的口令也遮得住，而内存里的会话副本不遮蔽（skill pipeline 读到的仍是模型原文）；回合日志统一走 `safeTaskForLog`，`[AgentLoop] start` 与 `[AgentLoop] MAX ROUNDS EXHAUSTED` 两行都不再落原文；口令登记提到 ssh 模式派发入口，五条洗参路径都登记。`trusted_ssh_auth_failed` 独立错误码与文案，认证失败不再读作"工具不可用"，且**不得**把结果未定收窄成已结算失败。凭据托管入口与轮换仍待运维侧确认 |
| P3-3 凭据与认证失败 | ✅ 桌面端部分已落地 | `guiapp/credential_redaction.go`：口令按标签与**按值**两种形状脱敏，轨迹写盘前统一脱敏（诊断包会外发），回合日志同样脱敏；`trusted_ssh_auth_failed` 独立错误码与文案，认证失败不再读作"工具不可用"。凭据托管入口与轮换仍待运维侧确认 |

| P1-4 完成判定收紧（单独立项） | ✅ 已落地 | `corelib/remote/ssh_manager.go`：`looksLikeShellPrompt` 改成**结构规则**（前缀须含 `@` / `~`，或是绝对路径且末字符为 `#` / `$`；单字符 `$ # %` 仍算，裸 `>` 仍排除）；旧判据降级为 `looksLikeLooseShellPrompt`，只在本会话**从未展示过结构化 prompt** 时兜底；写过命令之后不再从输出学 prompt 形态（`markCommandWritten` / `learnStructuredPromptLocked`）；`corelib/remote/ssh_prompt_structure_test.go` 钉住结构规则、兜底规则与会话自感知切换 |
新增回归用例：`guiapp/semantic_ssh_outcome_taxonomy_test.go`、`guiapp/semantic_ssh_succession_test.go`、`guiapp/credential_redaction_test.go`、`corelib/remote/ssh_outcome_test.go`、`corelib/agentservice/dynamic_host_ssh_outcome_test.go`、`corelib/remote/ssh_prompt_structure_test.go`。

### 9.6 独立评审轮（2026-12-14）

三路独立评审（只读、逐条给证据）各出一份结论，修复如下。

**P1（远程命令结果分类）**：评审判定 PARTIAL——红线在共享分类里"没有被真正执行"：共享分类把"没有 notice"当成了"已结算"的证据，而等待实现存在一条"期限到期、判定 prompt 成立、于是不发中断也不写 notice"的路径。可安全修的部分已修：

- 撤掉兑现不了的 `SSHOutcomeNotStarted`，零值改为保守读法（`unobserved`）。
- 删掉"期限到期且无输出 → 已中断"这一格：它假设"等待放弃前一定发了中断"，而该假设在等待实现的 prompt 判定路径上不成立。
- notice 改从末行读；两端映射改为显式分支，认不出来的 outcome 不再兜底成成功。
- Hub 端区分"断连"与"可能还在跑"改看会话状态，不再拿"等待有没有失败"当代理量。
- 认证失败分支挪到"结果未定"判定之后：它不得把结果未定收窄成已结算失败。

**P1-4（单独立项，本轮落地）**：评审里"未修"的那一项——等待实现对"命令已经结束"的判定偏松——已按单独立项落地：`looksLikeShellPrompt` 改为结构规则，`build: 50%` / `price: 100$` 这类命令自己的输出不再冒充 prompt；旧判据降级为"本会话从未展示过结构化 prompt"时的兜底，避免非标准 prompt（`sh:/tmp$`）被读成"命令还没结束"；写过命令之后不再从输出里学 prompt 形态。残留：命令若刻意打印与本会话相同的 prompt 形状仍无法区分，以及"从未展示过结构化 prompt 的会话"仍走宽松判据；已如实写进 `docs/design/remote-command-outcome-taxonomy-zh.md` §3。

**P3-3（凭据脱敏）**：评审判定 FAIL——脱敏在 JSON 形态上整体失效，且会把轨迹文件变成非法 JSON；两条日志原文路径没有脱敏；两条 ssh 洗参路径没有登记口令。已修：

- 轨迹脱敏改为**结构化**（在会话副本上遮蔽字段后再序列化）：轨迹文件仍是合法 JSON，含 `&` `"` 的口令也遮得住；内存里的会话副本不遮蔽，skill pipeline 读到的仍是模型原文。
- 标签形态补齐 JSON 键形态、`--password` / `sshpass -p` 形态与中文标签；新增"目标主机相邻的凭据串"这一形态，覆盖**回合第一条日志**（那时宿主还不知道口令值）。
- 回合日志统一走 `safeTaskForLog`：`[AgentLoop] start` 与 `[AgentLoop] MAX ROUNDS EXHAUSTED` 两行都不再落原文。
- 口令登记提到 ssh 模式派发入口，五条洗参路径（select / connect / exec_released / exec_matched / exec）都登记。
- 注册表满了淘汰最旧的一条并打日志，不再静默丢弃新口令。

**P2（跨表面退休事实继承）**：评审判定 FAIL——两条高严重度。① scope 记账陈旧：同名能力二次退休时，新 grant 旁边留着**旧 scope**，未结算的持有被读成"已结算"，活工具会被递出去（评审用探针实测复现）。② 本次改动的首要目标在**生产形状下没有实现**：子计划仍持有父的 selection（need id 不变 ⇒ selection id 不变），于是走 found 分支，而执行记录按当前表面的 scope 读 → 查不到 → 同一事实父表面读作"可继续"、子表面读作"本轮授权已用尽"。已修：

- 退休事实与"它写记录时的 scope"绑在同一条记录里（`semanticRetiredFact`），scope 不可能再与 grant 错配。
- 事实**只追加不覆盖**：同名再次退休时追加新事实，旧事实（可能正持有一条"结果未定"）不会被抹掉；"结果未定"的判定改为该名字的**所有事实**逐条读，任一条未结算即持有。
- 执行记录一律按退休事实里的 scope 读（`repeatSelectionSpent` / `selectionSpentListsNext` / `semanticRetiredRecordScopeForSelection`），不再硬编码当前表面的 scope；查不到事实时回落到本表面自己的 scope——零 scope 读不到任何记录，而读不到记录就是"已结算"这个危险方向。
- 继承时父的旧条目不再覆盖子自己的条目。

新增用例 `guiapp/semantic_ssh_succession_scope_test.go`：生产形状（子计划保留父 selection）下已结算的会话家族读作"可继续"；同名二次退休后旧持有仍在、请愿仍被拒；mailbox 等待回执跨表面继承后仍在；一次性家族继承后仍走 catalog miss。

### 9.7 验证记录（2026-12-14 合并前）

**窄集群**（本轮全部新用例在内）：`corelib/remote` 全包通过；`corelib/agentservice -run TestHostSSH` 通过；`guiapp` 窄集群（26 个选择器）通过。合并结果树（`origin/main` + 本分支）上重跑同样三组，同样全绿。

**宽集群**（`TestSemantic|TestIMSemantic|TestDirectory|TestPetition|TestToolsSearch|TestRetired`）在**三棵树上各跑一遍**，失败清单逐项完全相同（26 项）：

| 树 | 说明 | 宽集群失败数 |
| --- | --- | --- |
| 本分支最终状态 | 含本轮全部改动 | 26 |
| 原始树 | 本轮改动全部回退后 | 26 |
| `origin/main` | 干净检出，不含本轮改动 | 26 |

结论：**本轮改动零新增失败**。这 26 项是 main 上既有的整簇顺序依赖问题——同一批用例单独跑会红、整簇跑时状态互相污染（症状为"已用尽/可继续/lookup 需要"等记账在用例间串扰），与本轮的分类收紧、完成判定收紧、凭据脱敏、退休事实记账都无关。它们不在本轮范围内，未做改动。

**过程中排除的两个误判**（记录下来，避免下次重蹈）：

1. 只跑失败子集做对照基线 —— 这些用例依赖同进程内其它测试建立的状态，单独跑必红，不能据此判断回归；必须整簇跑同选择器。
2. 早先两份日志各 11 项失败且彼此一致，看似"基线干净" —— 那两份是同一棵树的两次运行，不是两棵不同的树；差异其实来自整簇与选择器口径，不是来自代码。

### 9.8 第二轮独立评审轮（2026-12-14）

上一轮的 P1-1（共享分类）与 P1-4（完成判定收紧）落地后，本轮又走了三路独立评审（只读、逐条给证据）：P1 红线复核、P3-3 脱敏覆盖面、P2 退休事实 scope。P1 红线复核与 P3-3 脱敏评审都拿到了结论（前者 FAIL，后者 FAIL），P2 那路在运行时故障中未拿到结论。

**红线被违反（判定 FAIL，必须修）**：红线"未发出中断的期限到期，不得判为已结算"此前**只在文档里成立**。等待实现在"期限到期、shell prompt 已经回来"这条路径上既不发中断也不写 notice 就返回，分类器据"没有 notice"判 `settled`——而桌面端把 `settled` 渲染成**成功**并把输出交给模型。于是：

- 一条**可能还在远端跑**的命令被当成成功，模型可以立刻递出下一条命令（正是红线要防的重复执行）；
- 同一物理事件在 Hub 端却因为调用点多推了一次 `ctx.Err()` 被报成 `host_ssh_timeout`（结果未定）——**两端判定不一致**，且与等待实现自己的注释（"the command finished; do not interrupt it and do not report a timeout"）直接矛盾。

**已修**（改动落在"等待实现自己记下退出理由"这一层，两端都只信分类器）：

1. 等待实现新增 `SSHWaitDeadlinePromptBackNotice`：期限到期且 prompt 已经回来时追加到捕获文本末行，"每次放弃等待都留一条 notice"这条契约从此字面成立（`corelib/remote/ssh_manager.go`）。
2. 分类器新增这一格 → `unobserved`（`corelib/remote/ssh_outcome.go`）。按红线，"未发出中断的期限到期"不得判为已结算。
3. Hub 端不再用 `ctx.Err()` 二次推导"等待放弃了"，只保留"等待被调用方取消"这一格的保守口径（`corelib/agentservice/dynamic_host_ssh.go`）。
4. 分类器读 notice 改为**末行整行等于**某个 notice 常量才算（此前是"末行包含"）：远端命令把 notice 文本印在更长的行里（`grep` 结果、日志尾巴）不再能左右分类。
5. Hub 端"shell 仍忙"这一格的码由 `host_ssh_timeout` 改为 `host_ssh_outcome_unobserved`，与对照表 §1 一致。两个码都在"结果未定"名单里，**授权消费与"不邀请重试"的行为不变**，改的只是诊断含义。

**对已结算集合的影响：桌面端变窄，Hub 端不变。** 变窄的方向保守：不可能让可能还在远端跑的命令被当成已完成。代价（如实登记）：命令在期限前不足一个稳定窗口（约 600ms）内结束时，桌面端从"返回输出"改判"结果未定"。

**P3-3（凭据脱敏）：评审判定 FAIL——上一轮"结构化遮蔽"只覆盖了一半的形状，事故的原始形状仍然以明文落盘。** 评审用 Go overlay 在包内跑真实函数复现：

- **轨迹的 assistant 行保留明文口令。** `guiapp/credential_redaction.go` 的 `redactCredentialValue` 只认 `string` / `[]interface{}` / `map[string]interface{}`，而 `TrajectoryEntry.ToolCalls` 的真实类型是 `[]llm.ToolCall`，落到 `default` 分支原样返回。落盘文件里同一个会话的两行：`role=tool` 行被遮了（走 map 分支），`role=assistant` 行没有——**这正是事故的原始形状**（模型写出的 ssh 工具调用里带着口令），而上一轮"轨迹脱敏已做结构化遮蔽"的结论只对 tool 行成立。
- **标签规则会被"已知值替换"击穿。** `redactCredentialText` 先跑 `redactKnownCredentialValues`（无边界 `ReplaceAll`），当登记的口令值恰好是标签词的一部分（`pass` 是 `password` 的前缀），标签词先被替换成 `***`，后面的标签正则再也匹配不上——**它标出来的那个值留在了明文里**。
- **遮蔽会把 JSON 变成非法 JSON。** 标签规则的无引号分支把值替换成裸 `***`，于是 `{"password":12345}` 变成 `{"password":***}`，工具参数这个 JSON 字符串不可解析（外层轨迹文件仍是合法 JSON，所以上一轮没看出来）。
- **若干日志写入点没走脱敏**：远端编码子代理把 ssh 命令与结果整段打进日志（`command=%q result=%q`，口令若在 `sshpass -p` 里就整条落地）、`/btw` 子代理的 `starting query`、编码工作台清理请求文本、ASR 转写文本、语音命令的归一化/纠错文本。

已修：

1. `redactCredentialValue` 增加 `[]llm.ToolCall` / `[]map[string]interface{}` / `map[string]string` / `[]string` 分支，助手行的工具参数按文本规则遮蔽（JSON 键形态本来就覆盖）。
2. 规则顺序改为**标签 → 位置 → 已知值**：已知值替换放最后，标签结构不会被它破坏，标签标出来的值一定被遮。
3. 无引号分支改用带引号的遮蔽值（`"***"`），工具参数始终是合法 JSON。
4. 日志写入点补脱敏：`compactCodingSubAgentLogText`（覆盖远端编码子代理的 ssh 命令/结果等全部调用方）、`/btw` 查询、编码工作台请求文本、ASR 转写文本、语音命令的输入与纠错文本。

**登记为残留（本轮不做）**：

- **登记空窗**：口令登记只在 ssh 工具被调用时发生（`semanticSSHInvocationArgsMode`），而回合第一条日志（`[AgentLoop] start`）写在这之前——那一刻只能靠形态规则兜底。纯小写口令（`abcdefgh`）、`pwd=` / `pw=` / `pass=` 这类标签、`root@host:22` 形式、主机名形式都漏。**补 `pwd`/`pw`/`pass` 标签会与既有用例冲突**（`+ pwd: /home/user/project` 是路径不是口令，既有用例明确要求原样保留），所以这三条留作残留而不是顺手改。
- **启发式误伤**：`token = 100`（预算）、`password: /home/user/project`（路径）、`secret: sauce`（散文）会被标签规则遮掉；"目标主机相邻"规则会遮掉 `10.58.34.75 mayong MacLawsrv` 这类普通词。
- **登记表上限 64 条**：满了淘汰最旧，被淘汰的口令在后续日志与轨迹里会继续以明文出现（代码注释自己承认了这一点）。登记表只活在内存，进程重启即清零。
- **`corelib/llm/stream.go:1835`** 把截断成非法 JSON 的工具参数尾部 120 字节打进日志——core 层拿不到桌面端的脱敏引擎，本轮未改。
- **两套规则集并存**：`corelib/security.RedactSensitiveString`（会话持久化）与本引擎（日志与轨迹）规则不同，同一条文本在聊天记录与轨迹里的遮蔽结果可能不一致；未查。

**P2（退休事实 scope）：本轮评审在运行时故障中未拿到结论**，上一轮的结论与已落地的修复不变，本轮不对这块做新改动。

### 9.9 验证记录（2026-12-14 第二轮）

**窄集群**（本轮全部新用例在内）：

| 范围 | 结果 |
| --- | --- |
| `corelib/remote` 全包（含新增 `ssh_wait_notice_test.go`） | ✅ 通过 |
| `corelib/agentservice -run TestHostSSH` | ✅ 通过 |
| `guiapp` 结果分类窄集群 | ✅ 通过 |
| `guiapp` 脱敏窄集群（含 3 条新增用例） | ✅ 通过 |

**宽集群两树对照**：选择器 `TestSemantic|TestIMSemantic|TestDirectory|TestPetition|TestToolsSearch|TestRetired`，在本轮最终树与"回退本轮全部改动后的基线树"（HEAD 树）上各整簇跑一遍：

| 树 | 失败数 |
| --- | --- |
| 基线树（本轮改动全部回退） | 26 |
| 本轮最终树 | 27 |

失败清单**逐项比对：26 项完全相同**（同一批既有整簇顺序依赖问题，与 §9.7 记录的一致），本轮树多出的唯一一项是 `TestSemanticMCPInventorySeparatesSuccessfulSlowFromFailedProbe`，其失败原因是：

```
TempDir RemoveAll cleanup: unlinkat ...\.maclaw\data: The directory is not empty.
```

**这是 Windows 文件锁导致的 TempDir 清理 flake，不是断言失败**——该用例自己的断言通过，挂在测试结束时的目录清理上。AGENTS.md 已登记该类 flake 在干净基线上可复现。本轮没有修好任何既有失败（"仅基线失败"清单为空），也没有引入断言层面的新失败。

**推送**：远端 main 以**快进**方式更新，内容 = 并行会话推送后的 head `114ff428` + 本轮 17 个文件；17 个文件的 blob 摘要与本地提交逐一比对，**0 处差异**。

**为什么不是一个"两个父"的合并提交**：曾构造带两个父的合并提交并推送，被 GitHub 的 pre-receive 钩子拒绝——并行会话的本地分支历史里有 123MB 与 105MB 的实验数据集（`experiments/intent_decision/data/utt_vecs.jsonl` / `utt_vecs_none.jsonl`），超过 GitHub 100MB 单文件上限。按"不改写历史、不强推"的约束，本轮保留内容交付的快进提交；本轮的 6 个工作提交在分支 `release-12944` 上（`511758b2..5e91ea2b`），随下一次分支合入进入 main 的历史。

## 附录 1：本次变更集（A2 评审输入）

**规则与预算**（corelib）
- `corelib/agentservice/intent_capability_rules.go` — LabelSSH `MaxInvocations: 8`（IM 表）
- `corelib/agentservice/reviewed_dynamic_capabilities.go` — 同上（reviewed 表，parity 由测试钉住）
- `corelib/agentservice/reviewed_dynamic_capabilities_test.go` — 预算断言更新（8 兄弟 + 全家族能力校验）
- `corelib/agentservice/intent_capability_rules_test.go` — ssh 预算漂移显式 pin
- `corelib/tool/semantic_repeat.go` — 预算耗尽提示去 office 专属文案（能力中立化）

**语义 ssh 适配器与模式**（guiapp）
- `guiapp/semantic_ssh.go` — connect 模式（provider 门控/schema/args 校验）、模式检测、参数清洗（双模式）、exec schema 字段描述、§B4/D1 观测事件源（`logSSHAvailabilityEvent` + 分母去重 `sshAvailabilityCountEligible`）
- `guiapp/semantic_tool_routing.go` — 1750 gate 放行 connect 模式、地板豁免 + 保护性投影、catalog 双模式挂接、turn_total 分母事件
- `guiapp/semantic_tools_search.go` — petition 门放行 connect 模式
- `guiapp/im_agent_loop_shared.go` — 清洗按模式分派接入两条准入路径、connect+command dispatch、`grantLegacySSHPetition` 无表面救援（含 §B4 层标记）、overlay 跨请求重放、救援消息指明 action 形状、petition_expand 救援事件
- `guiapp/coding_durable_dynamic_surface.go` — durable 路径同等清洗（按 schema 模式）
- `guiapp/im_ssh_tools.go` — root 认证失败增加服务器侧核查指引

**报告可见性与凭据防线**（2026-09-18 追加批）
- `guiapp/frontend/src/components/ai/assistantRoundProse.ts`、`guiapp/frontend/src/components/ai/assistantRoundProse.test.ts` — 实质中间正文（≥40 字符）不再被下一轮清空：修复"模型已汇报但用户不可见"（2026-09-18 生产事故）
- `guiapp/tool_registry_builtin.go` — write_file 描述增加"凭据不落盘"安全规则
- `corelib/tool/semantic_renderer.go` — `fs.write.local` 渲染 cue 同步凭据规则
- `guiapp/tools_browser.go`、`guiapp/tools_computer_use.go` — 过时注释修正（"no intent rule"描述，B3 审计发现）

**RunnerUp 信号链与宁慢勿乱批次**（2026-09-18 17:42 事故追加）
- `corelib/intent/classifier.go` — `lookupHintOrUnknownFromL2` 的 collapse 保留 RunnerUp/RunnerUpScore（**与并行会话共用文件**：他们的 fail-fast 窗口 + 本线的 RunnerUp 激活，提交前与对方核对分割）
- `corelib/intent/classifier_fusion_deadline_test.go` — collapse 保留证据的测试（含不泄漏进声明标签的负向）
- `guiapp/semantic_tool_routing.go` —（既有条目追加）`classificationHasSSHSignal`、入口 RunnerUp 提升、豁免消费
- `guiapp/semantic_routing_miss.go` — 路由 miss 只读地板（`routingMissReadOnlyFloor` + `lansengerGroupFloorAllowed` 群边界门控 + `routingMissFloorDefinitions`）
- `guiapp/im_agent_loop_tools.go`、`guiapp/im_agent_loop_tool_augment.go`、`guiapp/im_agent_loop_tool_restore.go` — 三个 leftover 调用点接入地板
- `guiapp/app_embedding.go`、`guiapp/hardware_agent_runtime.go`、`guiapp/im_handler_standalone.go` — §7 宁慢勿乱：tree 分类时限 12s→30s（三处分类器构造）
- `guiapp/semantic_tool_routing_test.go` —（既有条目追加）只读地板正/负测试

**安全门**
- `guiapp/semantic_schema_gate_test.go` — connect schema 的 host/password 穿越注册 + 债务上限 14→15

**测试**
- `guiapp/semantic_ssh_connect_test.go`（新增）— 8 个用例 + 四场景不变量矩阵 `TestSSHAvailabilityIndependentOfClassifierAndSession`
- `guiapp/semantic_invocation_wash_test.go` — exec/connect 双模式清洗用例
- `guiapp/coding_durable_dynamic_surface_test.go` — durable 路径清洗集成
- `guiapp/semantic_baseline_workspace_test.go`、`semantic_capability_families_test.go`、`semantic_capability_families_s2b2_test.go`、`semantic_remaining_families_test.go` — 4 个旧行为钉桩翻转为 connect 表面断言

**顺带修复**（同一批构建带入）
- `guiapp/im_history_persistence.go` — post-conversation panic 日志增加堆栈

## 附录 2：工作区中必须排除的非本线改动（A2 提交时勿混入）

工作区存在并行会话的在途改动，截至 2026-09-18 包括（清单会随时间增长，提交前重新核对）：

- `corelib/intent/classifier.go` + `classifier_fusion_deadline_test.go` — 分类器融合超时 fail-fast（并行会话）
- `corelib/agent/loop.go` — 共享 LLM HTTP 传输
- `corelib/llm/client.go`、`openai_sdk.go`、`request_retry_guard.go` — LLM 传输/重试
- `corelib/tool/hybrid.go` — 工具嵌入磁盘缓存并发修复
- `guiapp/llm_request_helper.go`、`hub_http_client.go` — LLM 请求助手
- `hub/internal/httpapi/llm_usage_reports.go` — hub 用量报表（并行会话）
- `guiapp/frontend/src/App.css`、`components/layout/SidebarNavRail*`、`components/layout/AppSidebarShell.tsx` — 前端侧栏（并行会话；注意 foreign 文件集随时间增删，提交前必须重新核对）
- `hubcenter/internal/llmservice/*` — hubcenter 分类头
- `build_number`、`guiapp/frontend/src/version.ts`、`guiapp/vscode_ext_asset/*.vsix`、`guiapp/frontend/package.json.md5`、`go.sum` — 构建产物与依赖变动

**提交方法**：`git add` 逐文件指定附录 1 的 35 个文件（含新增的 `guiapp/semantic_ssh_connect_test.go`）+ 本计划文档 + `docs/design/managed-surface-migration-checklist-zh.md`；提交后 `git show --stat HEAD` 必须与附录 1 完全一致。（文件数随追加批次更新，v12 起为 35；`corelib/intent/classifier.go` 与并行会话共用，须与其核对分割后再提交；提交前以 `git status` 实查为准。）

## 附录 3：评审验证命令（A2 评审者照此执行）

```bash
# 1. 不变量矩阵 + ssh 全部用例（核心，必须通过）
cd guiapp && go test . -count=1 -vet=off -run \
  "TestSSHAvailabilityIndependentOfClassifierAndSession|TestSemanticSSH|TestSemanticToolCallPetitionRescuesDegradedTurnSSH|TestIMSemantic|TestSemanticToolsSearchPetitionsUnboundSSHForConnect|TestSemanticS2b2CatalogOnlyFamiliesStayUnmanaged|TestSemanticExternalEffectMixedRequestPlansConnectSurface|TestLeftover|TestUnbound|Wash"

# 2. 安全门（host/password 穿越注册与债务上限）
go test . -count=1 -vet=off -run "TestManagedSchemaGate|TestManagedCallSurface"

# 3. 规则表 parity（IM/reviewed 预算一致性）
cd ../corelib && go test ./agentservice/ -count=1 \
  -run "TestIMAndReviewedIntentRulesShareRepeatBudgets|TestReviewedDynamicIntentRulesResolveSSHWithoutLocalShell"

# 4. 全量回归（两个包）
cd ../guiapp && go test . -count=1 -vet=off -timeout 2400s
cd ../corelib && go test ./agentservice/ ./tool/ ./agent/ -count=1

# 5. 前端单测（追加批的报告可见性修复，2026-09-18 后新增）
cd ../guiapp/frontend && npx vitest run src/components/ai/assistantRoundProse.test.ts

# 6. 构建产物（可选，验证 wails 无关、纯 go build 路径）
cd ../.. && powershell -NoProfile -ExecutionPolicy Bypass -File rebuild_windows_gui.ps1
```

说明：guiapp 全量套件存在两个已确认的预先存在失败（`TestSemanticDynamicBindingStale...` 偶发、`TestGUIAdvertisedNonCoreTools...` 在干净树同样失败），评审时以"未修改代码树上复现相同失败"为准，不作为本变更集的阻塞项。

## 附录 4：B3 受管家族退路审计结果（2026-09-18 执行）

审计方法：按 B2 四场景矩阵逐家族核查，证据到 file:line；只审计不修复（缺口立项）。

### P0 宿主绑定家族

**document.write.office — ✅ 健康（无缺口）**
- ① 降级可达：变更型家族中唯一有正式通道——降级 office 提示 ≥0.70 经 `semanticOfficeGovernedHint` 规划（`semantic_tool_routing.go:616-621`），有 `TestSemanticDegradedOfficeHint*` 三测试钉住
- ② 无发布门控（无条件 `ready:true`）；宿主状态在执行期 fail-closed
- ③ petition 扩展替换 surface 为 child revision，每请求重渲染，授予存活；无 overlay（设计内）
- ④ 预算 8，两表一致
- 场景覆盖：S1/S2/S4 有测试；S3 表面无 legacy 等价物标 N/A（设计内）

**business.data.mis / database — ⚠️ 4 项立项**
- L1（立项）：降级回合 business.data.mis 无任何可达路径也无测试——若是刻意的 fail-closed 姿态，需要一个像 `TestSemanticDegradedOfficeHintPlansBelowResolverFloor` 的反向钉桩测试
- L2（立项）：mis_data/database 缺 leftover 保留的专属测试（office 有 `TestRoutingMissLeftoverDropsPrivilegeAndGovernedGenerate` 同款）
- L3（立项）：mis_data 的托管 petition 只有 label 解析级测试，缺 `PetitionToolCall("mis_data")` 端到端授予测试
- L4（信息项）：`business.data.mis` 未声明 MaxInvocations（同族 read 腿与 office 均为 8），变更型回合调用无上限——需一次评审确认是否有意

**browser.control.web / computer.control.desktop — ✅ 姿态确认为刻意（无违规）**
- 无宿主运行时 → HostReject(unmet)，`TestIMSemanticSSHBrowserCURequireBoundRuntime` 钉住；CU 的 legacy 侧还有 `computerUseIntentActivated` 降级 fail-closed 双保险
- 降级无豁免是评审过的刻意姿态（`semantic_tool_routing.go:1795-1799` 注释明示 ssh 是唯一例外）
- 附注（已修，v8）：`tools_browser.go`/`tools_computer_use.go` 中"no intent rule maps LabelBrowser/LabelComputerUse"注释已过时（规则早已存在），按代码现状重写
- 残余观察：browser 的 legacy 侧无 CU 那样的降级 fail-closed 门，也无测试钉住——低风险（leftover 是迁移前旧表面），若在意可并入 L2 立项

### P1 有状态本地家族 — ✅ 全部 OK

- shell.execute.local：降级不可规划是刻意姿态（变更型，注释明示）；工作区绑定有供给回退链；预算 8；petitionable
- fs.write.local：同构 OK；附注：未声明 MaxInvocations（与 fs.read 相同的非对称，随 L4 一并评审）

### P2 无状态家族 — ✅ 全部 OK（仅过检查表四问）

- search(5)/fetch(5)/download(3) 有预算且降级经只读通道规划；fs.read 无预算（随 L4 评审）
- 审计澄清一处上下文：petition 全名可达（`semanticPetitionableCapabilities`）对所有家族适用；仅"无托管表面"的救援限定 SQL 名 + ssh

### 审计结论

ssh 是当前体系中唯一需要五层补偿的能力，其余家族要么姿态刻意（browser/CU）、要么通道完备（office/P1/P2）。真正的后续工作是 **L1–L4 四个立项**（mis 家族测试覆盖 + 预算非对称评审），均不涉及行为变更。
