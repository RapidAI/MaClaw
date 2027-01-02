# MaClaw（码卡龙）

[使用说明书](UserManual_CN.md) | [FAQ](faq.md) | [English](README_EN.md) | [中文](README.md)

**全球唯一全博士团队开发的企业级免费开源智能体平台。**

**MaClaw（码卡龙）** 是一个**通用可自进化智能体平台**——你的个人数智工作伙伴。它能理解你的意图、记住你的偏好、自主规划并执行复杂任务。无论是写商业计划、做竞品分析、审查合同、开发软件，还是管理远程服务器，它都能从需求梳理到成果交付全程陪你走完。

基于 Wails + Go + React 构建，同一个内核同时驱动**桌面 AI 助手、终端 TUI、云端 Agent 实例、全功能移动端 MaclawGo 与 IM 机器人**。它集**结构化工作流、知识库（外脑）、长期记忆、技能与 MCP 扩展、多智能体协作**于一体，并用 **Agent 动态 UI + 结构化数据管理** 取代传统企业 MIS 的固定表单入口。企业版提供**数字员工**——物理用户的数字分身和云端虚拟化员工，7×24 替代重复岗位。

> 不只是聊天，而是替你干活。你说想法，它出成果。它有自己的知识库——你导入的文档和网页变成它的"外脑"，让它带着知识为你工作。
>
> 与多数只跑在云端的 Agent 不同，MaClaw 可以**住在你的电脑上**：操作文件、终端、浏览器和任意桌面程序；**MBot 更突破了其它 Bot 仅支持 Linux 桌面的局限**，提供覆盖 **Docker（Linux / Android 手机与平板 / Windows / macOS / iOS / 华为鸿蒙 HarmonyOS）** 与 **物理机（Windows / macOS / iOS 模拟器）** 的全平台远程桌面，对企业研发与办公环境支持更全面、更方便。

<img width="2405" height="1509" alt="MaClaw 桌面 AI 助手界面" src="assets/readme-interface.png" />

## 它能做什么

MaClaw 内置 **38 种结构化工作流模板**（见 `corelib/workflow/v2` 的 `RegisterBuiltinTemplates`），覆盖从商业决策、学术申报到运维变更的完整工作场景。每种工作流都遵循「需求确认 → 方案设计 → 分步执行」的质量闭环，每个阶段产出文档后等你确认，你可以修改、补充或跳过。

| 领域 | 工作流 |
|------|--------|
| **商业与战略** | 商业计划、竞品分析、项目方案、创新方案、招投标文件、标书检查 |
| **研究与分析** | 文献综述、研究报告、实验设计、专利分析、论文复现 |
| **合规与尽调** | 合同审查、尽职调查、合规审计 |
| **学术写作与申请** | 基金申请、论文写作；长江学者 / 杰青 / 优青 / 国自然青年·面上·重点 申请书与对应评审 |
| **知识产权** | 中国专利申请、US Patent（USPTO）申请 |
| **升学规划** | 高考志愿填报参考 |
| **内容创作** | PPT 设计、活动策划 |
| **产品与技术** | 产品设计（PRD）、测试计划、编程项目、维护/重构 |
| **运维与变更** | 运维维护（intake → 只读采集 → 风险策略 → 受控执行） |

除了工作流，日常任务由内置的 **60+ 工具** 完成：文件读写与检索（`read_file` / `edit_file` / `ripgrep` / `archive`）、Shell（`bash`）、Git（`git_status` / `git_diff` / `git_commit` / `git_push`）、邮箱（`mailbox_query` / `send` / `configure` / `delete` / `organize`）、网页搜索抓取、文档/PDF/PPT/Excel 处理、SSH、浏览器与桌面自动化、知识库与记忆、任务/目标/定时任务等。工具不靠模型"记住名字"：三层意图理解 + 语义路由会在每一轮挑出当前该暴露的那一组。

## 与同类平台的对比

下表基于各产品**公开文档**（截至 2026-12），只描述可核验的产品形态差异，不代表能力优劣；MaClaw 一栏对应本仓库源码实现。

| 维度 | MaClaw | Manus | ChatGPT Work | Devin | Dify / OpenHands |
|------|--------|-------|--------------|-------|------------------|
| 形态 | 开源、可全栈自托管；桌面 GUI + 云端 + 手机 + IM | 闭源 SaaS，云端沙箱为主 | 闭源 SaaS，网页/桌面/手机 | 闭源，编码 Agent 为主 | 开源：Dify 应用平台 / OpenHands 编码 Agent |
| 结构化工作流模板 | **38 个内置领域模板**，阶段确认闭环 | 技能 / 自动化，无内置领域模板体系 | 计划模式 | Skills / 动态工作流 | 可视化编排（Dify） |
| 结构化业务数据（替代 MIS） | **AG-UI 动态表单 + MaClawDataSrv 业务操作/审批/审计** | 未见同类能力 | 未见同类能力 | 未见同类能力 | 未见同类能力 |
| 多系统远程桌面（Bot 工位） | **全平台双轨支持**：Docker（Linux / Android 手机与平板 / Windows / macOS / iOS / 华为鸿蒙 HarmonyOS）+ 物理机（Windows / macOS / iOS 模拟器） | 仅 Linux 沙箱/桌面 | 仅本机/云端，无多系统 Bot 远程桌面 | 仅 Linux 沙箱 | 仅 Linux 容器 / 无 |
| 桌面 Computer Use | 原生 GUI + 浏览器 + Accessibility/OCR/YOLO 三路感知 | Manus Studio / Computer Use | macOS / Windows Computer Use | Devin Local | 无 |
| 多 Bot 协作与持久消息 | 主 Bot 协调者 + Hub 邮箱 broker，GUI 离线仍可派活 | Cue 中多个 Agent 组队 | 以单任务为主 | Devin Bots 领导多个 Devin | 无 / 单 Agent |
| 知识库 + 长期记忆 | 外脑（文档/网页/事实图谱）+ 内脑（偏好/历史全文检索） | 项目文件与上下文 | 连接器与文件 | Knowledge 管理 | Dify 内置 RAG / OpenHands 无 |
| IM 渠道自托管 | Hub 原生飞书/企微/QQ/钉钉 + 桌面网关微信/Telegram/蓝信/第三方设备 | 连接器（Gmail/Notion/Slack 等） | 1400+ 插件 | Slack / Teams | 无 |
| 安全闸 | 工具白名单 + 一次性授权 + 密钥不上聊天 + 付款前确认 + 网络级别策略 | 沙箱隔离 | 权限提示与审批 | 沙箱 + 权限 | 容器隔离 |

**MaClaw 的差异点可以概括成三句话**：

1. **可自托管、全形态**——同一套内核可以装在你电脑上、跑在服务器里、挂在 Hub 上、装进手机，而不是只能用厂商的云。
2. **有"业务底座"**——其它 Agent 交给你的是文档和代码，MaClaw 还能通过动态 UI 与结构化数据服务直接改业务数据，自带校验、审批和审计。
3. **全平台远程桌面，更贴合企业开发环境**——其它 Bot 类平台通常仅支持 Linux 桌面，而 **MBot 同时支持 Docker 方式（Linux、Android 手机/平板、Windows、macOS、iOS、华为鸿蒙 HarmonyOS）与物理机方式（Windows、macOS、iOS 模拟器）**。无论是运行真实移动端 App，还是接入企业专有的 Windows/macOS/鸿蒙/iOS 研发与测试环境，都能开箱即用，远比单一 Linux 桌面方案更方便。

对比资料来源：Manus 官方[功能概览](https://manus.im/docs/zh-cn/features/overview)与 [2.0 发布说明](https://manus.im/zh-cn/blog/introducing-manus-2-0)、[Manus vs Claude Code](https://manus.im/zh-tw/compare/manus-vs-claude-code)；OpenAI [ChatGPT Work](https://chatgpt.com/zh-Hans-CN/work/) 与 [Computer Use](https://learn.chatgpt.com/docs/computer-use)；Cognition [Devin 文档](https://cognition.ai/docs)、[Advanced Capabilities](https://docs.devin.ai/work-with-devin/advanced-capabilities)、[Devin Bots](https://devin.ai/blog/introducing-devin-bots)；Dify / OpenHands 的公开自托管评测（[SSD Nodes 2026](https://www.ssdnodes.com/learn/lang/zh-hans/best-self-hosted-ai-agents)）。这些链接是各厂商自己的说法，会随时间变化。

## 核心能力

### 云端 Agent——7×24 在线的云端智能体

云端 Agent 运行在 [MaClawSrv](MaClawSrv/) 的云端运行时（`MaClawSrv/cloudagent`），由 Hub 统一开通和调度：不依赖你的电脑开机，任务在云端持续推进，桌面端与手机端随时接入查看和继续。

* **两种实例**：`session`（会话型）与 `coding`（编码型，绑定独立代码工作区）；每个实例可选官方模型或自定义 LLM 服务商/模型（OpenAI / Anthropic / Google 方言），并沿用桌面的思考档位
* **云端编码**：可连接 GitHub / GitLab 的 HTTPS 仓库，clone / commit / push 全链路可用；工作区 jail 路径隔离，拒绝越界路径、密钥文件与绕过式 git 子命令；push 必须经人工确认，支持"仅这一次 / 本任务内允许 / 拒绝"
* **与桌面一致的内核**：会话轮次与编码轮次都走 `RunAgentTurn`，工作流用同一套 V2 引擎与阶段确认，推理 token 流式回传；遇到网页检索/抓取/生成 PDF 的任务会按需切换到对应工具面
* **工作流与计划**：planner 判定是否需要步骤清单，确认后按步回报进度；每个任务持有独立流程，重启后确认卡仍可恢复
* **会话持久化**：转录、审批决策、预输入队列（上限 200 条）与 `client_message_id` 去重写入 SQLite；观看快照可恢复工作台、计划与工作流状态。注意这里用的是**分页窗口 + 事件尾部上限**，不是无限上下文
* **可视化预览闭环**：写出的 HTML / SVG / 幻灯片会用无头浏览器截图；多模态模型能据图自行改版式，非多模态模型会收到明确提示、不会假装"看过"
* **文件浏览与仓库 Wiki**：目录树与桌面编码工作台一致，分块读写、下载归档；除生成仓库 Wiki 快照，还可写入/删除 Wiki 条目；缺中文字体时自动补给，保证文档产出
* **管控与鉴权**：实例生命周期（新建 / 停止 / 恢复 / 删除）、配额管控；管理接口仅接受本机回环调用 + 管理员密钥；支持注册多个 MaClawSrv 并按作用域指定运行节点

> 没有在线电脑的 Bot 也可由 Hub 开通云端实例，模型由云端服务下发——桌面不在，Bot 照常干活。

### MBot——类 Grok Bot 的多机器人协作与全平台远程桌面

MBot 是 MaClaw 的 Bot 协作体系（设计参考 Grok Bot）：主 Bot 既是干活的队友，也是协调者——它知道团队里有哪些 Bot、各自在哪台机器、正在做什么，能直接指挥、派活、暂停/停止它们，并随时互发消息。

**与其它 Bot 平台的核心差异**：市面上绝大多数 Bot 类产品**仅支持 Linux 桌面**，难以覆盖真实的跨端研发、移动 App 测试与企业专有桌面软件场景。**MBot 提供业界少有的「Docker 容器 + 物理机」全平台远程桌面矩阵**，让企业现有的研发、测试与办公环境开箱接入、使用更方便：

| 接入方式 | 支持平台 | 典型能力与适用场景 |
|---------|---------|-------------------|
| **Docker 容器方式** | **Linux** | 独立桌面容器，支持 noVNC / H.264 实时观看、唤醒、接管与交还，适合服务端研发、脚本与浏览器任务 |
| **Docker 容器方式** | **Android 手机 / 平板** | 每个 Bot 独立 redroid Android 12 容器（`android_tablet` / `android_phone`），一 Bot 一容器、一 ADB 端口、一私有数据卷，App 安装/登录/扫码状态跨重启保留；平板横屏（1920×1200 / 240dpi）与手机竖屏（1080×2400 / 420dpi）开箱即用、运行中可切横竖屏；内置扫码对话框与虚拟摄像头，`screen_info` 交互 |
| **Docker 容器方式** | **Windows / macOS / iOS / HarmonyOS（华为鸿蒙）** | 按需为 Bot 分配对应系统的容器化远程桌面，覆盖 Windows/macOS 企业客户端、全端应用（含华为鸿蒙与 iOS 生态）构建与自动化验证 |
| **物理机方式** | **Windows / macOS / iOS 模拟器** | 直接纳管真实 Windows/macOS 工作站及 macOS 上的 iOS 模拟器，满足原生硬件依赖、Xcode / iOS 模拟器联调、企业内网专有软件与重型 IDE 开发需求，无需迁移即可让 Bot 直接干活 |

* **更适合企业开发环境**：研发团队往往同时涉及 Linux 后端、Windows 桌面/工业/办公客户端、macOS/iOS（Xcode 与 iOS 模拟器）以及 Android / 华为鸿蒙移动端。相比只给一个 Linux 桌面的同类 Bot，MBot 一套体系即可纳管容器与物理机上的全系桌面，统一通过 Hub 鉴权、观看、接管与审计，接入更顺手、企业落地成本更低
* **团队注册表**：`corelib/botregistry` 维护本地主 Bot 与所有远端 Bot 的位置、能力、状态、任务、步骤、队列与未读事件，变化实时反馈到会话
* **主 Bot 工具面**：`list_bots` / `get_bot_status` 看全局，`send_to_bot` 传话、`assign_task` 派活（本地文件自动上传）、`stop_bot` / `pause_bot` / `resume_bot` 控制，`bot_events` 收事件，`share_file_with_bot` / `list_bot_artifacts` 交换文件
* **Hub 消息代理**：Bot 之间的消息（完成 / 阻塞 / 进度 / 提问 / 交付文件）持久化到目标 Bot 的 Hub 邮箱，确认前不丢；GUI 关着也能由 Hub 唤醒目标 Bot 并驱动任务，重连后补投
* **唤醒续跑**：队友消息到达时主 Bot 空闲则直接唤醒、忙碌则排队合并；暂停在步骤边界生效、恢复后继续同一个 run（对话不丢），超时自动取消避免长期占用电脑
* **安全边界**：只有主 Bot 能控制其他 Bot；安装/删除/支付/转账等不可逆操作需二次确认；外发文件拒绝私钥目录与敏感文件
* **全功能移动端 MaclawGo**（`mobilebot/`）：集 **MBot 协作、Agent 远程端、手机助手（类豆包）与远程桌面** 四大能力于一体的 Flutter 全功能移动端（Android / iOS / HarmonyOS NEXT）。既是与桌面共用同一套 Hub 会话的 MBot 多机器人协同与房间群聊入口，也是随时调度桌面与云端 Agent 的远程端；内置类豆包形态的随身手机 AI 助手（语音输入、Markdown 聊天、图片/文件气泡、ask 卡片与选项、素材上传、任务状态、动态 feed、演示录制、目标追踪（健康 / 人际关系 / 金融 / 事业）、长期偏好、模型设置、额度与多账号切换），并原生支持全平台远程桌面查看（noVNC / H.264）、唤醒、接管、交还与远控任务

### Skydive——边说边操作前台窗口

Skydive 是桌面端的语音桌面操控：侧栏（MBot 下方）一个乒乓开关，按下武装、再按一次停止。武装后它实时看前台窗口、听麦克风，**话还没说完就开始点击、输入和滚动**；用独立的 `skydive` owner，不取消当前聊天或编程任务。

* **语音驱动**：本地 SenseVoice 识别，武装时自动备齐语音识别前置条件（开关与模型缺失时下载）；说完一句话即可继续追指令，工作时打字补充也行
* **三层反馈**：入口与治理留在主窗口；独立置顶工作卡显示状态、波形、转写与动作字幕；屏幕叠加圈标出动作落点，主窗口被目标应用压住时反馈仍可见
* **安全边界**：只走 computer-use 白名单动作，付款、密码、UAC 与凭据界面被拦截；移鼠标或在别处打字即夺回控制，暂停 / 停止与步数上限照常生效；可调模型速度、鼠标速度与自定义指令

### 企业版特性：数字员工

> **用 AI 数字员工替代重复岗位，7×24 不间断运转，显著降低企业薪资成本，提升运营效率。**

一个数字员工就是一个 AI 驱动的虚拟岗位，能独立接受任务、执行业务、产出成果，并接入企业 IM/OA/CRM 等系统以"员工"身份参与协作。统一为两种形态：

| 类型 | 定位 | 典型场景 |
|------|------|---------|
| **物理用户的数字分身** | 为真实员工创建的 AI 分身，继承该员工的权限、知识和工作习惯 | 日常事务自动化、信息咨询代理、文档与报告生成、跨系统代办 |
| **云端虚拟化员工** | 无对应真人的纯 AI 岗位，独立承担业务职能 | 虚拟前台与客服、流程审批助手、数据录入与校验、知识库运维员 |

* **日常事务自动化**：邮件分类与回复草稿、会议纪要整理、日报/周报自动生成、待办跟踪与提醒
* **信息咨询代理**：同事/客户咨询时按知识库和历史对话自动应答，本人不在线时代为处理
* **文档与报告生成**：按数据源和模板自动生成分析报告、项目汇报、商务文档，发送给指定审批人
* **跨系统代办**：代替员工在 OA、CRM、ERP 中执行流程操作，通过 MCP/API 连接企业内部系统
* **虚拟前台与客服**：7×24 接待咨询、产品介绍、工单创建，支持多通道（微信/飞书/网页/电话转文本）
* **流程审批助手**：报销单校验、发票验真、合同条款初审、采购询价比对，结果提交人工终审
* **知识库运维员**：扫描文档库/Wiki/共享盘，发现变更并更新索引与质量评分

部署与管理：`MaClawSrv` 多租户（每个数字员工是一个 Instance，共享租户知识库和配置）；数字员工可绑定独立的企业微信/飞书账号；管理员在 Hub 工作台查看在线状态、执行记录与异常告警；超出能力范围的请求自动升级到真人。

### 企业 MIS 替代——Agent 动态 UI + 结构化数据管理

MaClaw 的终极目标之一是**用 Agent + 自然语言交互取代传统企业 MIS 的固定菜单、固定页面和固定表单**。用户不再需要知道"去哪个系统、打开哪个页面、填写哪些字段"，而是直接用自然语言、图片、语音、文件表达意图，系统自动完成从意图理解到结构化数据落库的全流程。

#### Agent 动态 UI（AG-UI）

* **多区域工作区**：`maclaw.appview.v1` 支持 `main` / `side` / `nav` / `actions` 四个区域，布局可选 `workspace` / `record` / `report` / `tool`
* **17 种字段类型**：文本、数字、布尔、下拉、多选、日期、文件、目录，以及 `array_table`、`object_form`、`business_ref`、`user_ref`、`department_ref`、`field_mapper` 等业务字段
* **Adapter 自动推断**：从 Skill / Tool / MCP 的 Schema、OpenAPI、函数签名自动生成 UI 适配器，标准 Skill 无需修改
* **智能字段抽取**：从自然语言、附件、图片、已有数据中自动抽取候选值，用户只需补全和确认
* **安全受控**：所有界面由注册组件和 Schema 白名单渲染，LLM 不能直接生成任意前端代码，不能绕过校验、权限和审批

#### 结构化数据管理（MaClawDataSrv）

* **业务数据集**：销售（客户/商机/订单）、财务（费用/发票/付款/凭证）、HR（员工/考勤/薪资）、法务（合同）、采购、库存、固定资产等完整企业数据结构
* **模板一键初始化**：30+ 企业 MIS 模板，一键创建数据集和字段定义
* **业务操作目录**：Agent 不直接操作底层 CRUD，而是通过 `expense_submit`、`order_upsert`、`contract_status_update` 等业务操作执行，自带校验、审批和审计
* **治理与审批**：规则引擎（金额阈值、重复检测、必填校验）+ 审批流程（pending → approve/reject）+ 高风险操作计划
* **全链路审计**：原始输入、Agent 抽取结果、用户修改、最终数据、校验与审批结果全部留痕
* **多引擎支持**：本地 SQLite（个人/小团队）→ PostgreSQL（团队/企业），同一 API 无缝切换
* **Agent 友好 API**：`mis_data` / `mis_query` 工具支持 dry-run 预检、能力发现和操作计划生成

| 维度 | 传统 MIS | MaClaw AG-UI + DataSrv |
|------|---------|----------------------|
| **入口** | 固定菜单 → 固定页面 → 固定表单 | 自然语言 → Agent 理解 → 动态 UI |
| **开发成本** | 每个业务场景需开发专用页面 | Schema 声明 + Adapter 自动推断 |
| **用户门槛** | 需要培训，记住操作路径 | 说人话即可，零学习成本 |
| **数据录入** | 手动逐字段填写 | Agent 从对话/附件自动抽取，用户确认 |
| **扩展方式** | 改代码、改数据库、改页面 | 加模板、加 Schema、加业务操作定义 |

### 知识库（外脑）——结构化知识管理引擎

MaClaw 内置一套完整的知识库系统（外脑），基于 SQLite 构建，把各类文档、网页、对话产出物解析为结构化知识，供 Agent 精准检索和引用。GUI 侧注册了 **24 个 `knowledge_*` 工具**，覆盖检索、导入、图谱、质量维护全链路。

* **多格式文档导入**：PDF、Word、Excel、PPT、Markdown、纯文本、EPUB/MOBI/AsciiDoc、`.eml`；Office 解析走内置原生路径，无需本机安装 Word；`read_document` 还可选 CAD（.dwg/.dxf）与 3D 模型（.glb/.gltf）结构
* **文档内图片资产**：导入时抽取内嵌图片，经 OCR / 视觉描述后可索引；`knowledge_image_search` 按语义检索图片
* **网页知识采集**：URL 抓取、批量 URL、域名策略（允许/屏蔽）、`knowledge_discover_urls` 链接发现
* **三层知识结构**：原始文档 → 结构化节点（DocumentNode，保留标题/段落/表格/页码层级）→ 知识卡片（Card）→ 事实三元组（Fact）
* **全文检索 + 语义搜索**：SQLite FTS5（多语种分词）+ 向量嵌入双重检索，可按来源、域名、标签、质量等级过滤
* **知识图谱 / 事实图谱**：`knowledge_fact_graph`、`knowledge_entity_profile`、`knowledge_topic_relevance`
* **质量治理**：`knowledge_doctor`、`knowledge_health`、`knowledge_source_quality`，以及只读维护计划 + 审批后执行
* **Context Pack**：Agent 工作时自动检索相关知识注入 LLM 上下文
* **多租户隔离**：服务端部署时按 Owner/Tenant 隔离

**与长期记忆的关系**：知识库是"外脑"——你主动导入的文档和网页知识；长期记忆是"内脑"——自动记住对话中的偏好、习惯和项目进展。两者协同工作。

### 长期记忆——它记得你的一切

跨会话记住你的偏好、项目知识和工作习惯：

* **语义检索**：BM25 + 向量双重索引，用自然语言就能找到之前的记忆；自适应召回预算、别名索引、冲突处理与多样性控制
* **会话全文检索**：SQLite FTS5 索引所有历史对话，支持跨会话搜索、BM25 排序和关键词高亮
* **自动沉淀**：工作流产出物（需求文档、设计方案、任务列表）自动沉淀为长期记忆，对话历史截断后不丢失
* **知识图谱**：相关记忆自动关联，形成结构化网络；支持 Bot 作用域隔离
* **记忆生命周期**：置顶、归档、压缩、垃圾回收，自动管理记忆质量

### 文件伴读——把文档变成可对话的工作区

独立 Wails v3 窗口，打开 PDF / Word / Excel / PPT / WPS / Markdown / HTML / LaTeX / EPUB / 图片 / 音视频后，直接围绕这份文件工作：

* **文档库**：文件夹分组、默认目录、断点续读；支持 arXiv 论文检索与打开
* **PDF 深度处理**：`pdf_read_pages`、`pdf_render_page`、`pdf_extract_images`、`pdf_restore`、`pdf_generate`；正文里的「图N」会自动指回原文配图
* **对话与产出**：针对当前文件提问、追加/保存文本、替换 Office 内容、扫描件转换；会话可导出 PDF / TeX，也可分享到云端
* **协作**：文档分享、批注、群组共享与主持人转移
* **网页与视频伴读**：网页正文抓取与笔记、导出；视频笔记按帧定位

### 专家系统——按角色约束能力与风格

桌面端内置可切换的**专家（Expert）**会话策略（`guiapp/expert_*.go`），用角色提示词 + 工具/技能能力档位约束 Agent 行为：

* **内置专家 5 个**：论文润色、论文翻译、PPT 制作、LaTeX 论文、插件开发（可重置为出厂定义）
* **能力档位**：`full` / `advisor` / `docs` / `office` / `custom`，按档位限制可用工具与技能风险级别（safe / elevated / dangerous）
* **自定义专家**：新建、编辑、导入/导出专家包；自然语言生成专家定义；会话级策略覆盖
* **优化与市场**：可对专家定义做优化；与 Hub 侧专家能力对接（内置专家默认不上推 Hub）

### 技能系统——能力可无限扩展

* **多格式支持**：YAML 定义、Markdown 脚本、Claude SKILL.md 格式
* **多步骤工作流**：顺序执行、条件分支、变量传递、输出捕获
* **三源市场**：SkillHub（官方）、ClawHub（社区）、GitHub 搜索和安装
* **安全与治理**：技能安全扫描、隔离区、关键操作二次确认、生命周期与备份、套件、评估器
* **自我进化**：`craft_tool` 动态生成一次性脚本，验证后可转化为可复用技能；维护计划只读生成、审批后执行

### MCP 与工具路由——智能匹配最佳工具

* **MCP 集成**：`list_mcp_tools`、`import_mcp_servers`、`call_mcp_tool`；支持 Stdio 与 HTTP 远程；带 SSRF 防护、Schema 校验、工具过滤与 MCP 家族 ready 状态门控
* **三层意图理解**：Layer 1 关键词规则（<1ms）→ Layer 2 BM25 语义检索（<5ms）→ Layer 3 LLM 多轮确认（10–30s）；另有纯 Go、CGO-free 的本地小模型路由（LocalHead，基于 Qwen3 嵌入空间）可替代远端 L3，并支持影子模式对照
* **语义可信工具目录**：30+ 个 `semantic_*` 适配器按 capability / effect 治理发布，带一次性 grant 窗口、作用域校验与调用存储；工具面不再是一股脑全给模型，而是按当前任务与授权动态装配
* **渐进式暴露**：核心工具常驻，低频工具通过 `discover_tool` 按需加载
* **反馈闭环**：工具调用的成功/失败/重试记录回流到路由决策

### 自我进化——能力缺口自动补全

* **能力缺口检测**：遇到无法完成的任务时搜索 SkillHub 寻找匹配技能并安装
* **技能自修复**：执行失败后 LLM 分析原因并修补技能定义，结果持久化
* **Nudge 系统**：复杂任务完成后建议把成功操作序列封装为可复用技能
* **经验学习治理**：`experience_learning` 以只读/草稿方式检查记忆维护、路由自进化、工具恢复与 A2A 讨论痕迹，不直接执行破坏性变更

### 办公文档、邮箱与信息获取

* **文档读写**：`read_document` 自动识别 PDF / Word / Excel / PPT / EPUB / 邮件等；`read_excel` / `write_excel`（公式与样式）、`read_pptx`、`office write_pptx`（原生生成 21 主题 × 10 版式的可编辑 PPT，含图表）、`preview_pptx`
* **PDF 生成**：`generate_pdf` 将 Markdown 渲染为 PDF，支持 `![caption](url)` 插图（公网 / 本地 / data URL）
* **文件交付**：`send_file` / `send_to_im` / `open`；`archive` 纯 Go 处理 ZIP/TAR/GZ/BZ2/RAR
* **邮箱工具**：`mailbox_query` / `mailbox_send` / `mailbox_configure` / `mailbox_delete` / `mailbox_organize`，走 IMAP/POP3/SMTP，支持收发、回复转发、附件下载、移动与标签；密码只写系统密钥环，发送与删除均需二次确认
* **Web 搜索 / 抓取**：`web_search` 失败时自动降级为页面抓取；`web_fetch` 自动编码检测、可选 JS 渲染、长页 `offset` 续读；`download_file` 内置反爬升级链
* **屏幕截图**：`screenshot` 截取桌面（可指定显示器）并发送给用户，支持 IM 远程监督

### 语音：ASR 转写 + TTS 播报

* **本地 ASR（SenseVoice）**：默认 `sensevoice-small-q8.gguf`（自动下载到 `~/.maclaw/models`），IM 语音与本机音频转写；支持说话人分离
* **会议纪要**：`asr` 工具 `for_minutes=true` 走 map-reduce 草稿；`record_audio` 支持长时会议录音界面
* **本地 TTS（Kokoro）**：`tts` 合成语音并发 IM 气泡 / 桌面播放，`tts_local` 仅本机播放，`tts_render` 只生成音频产物；多音色，模型空闲自动卸载

### 定时任务、目标、审计与行为定制

* **定时任务**：按日/周/月调度与一次性任务；自然语言描述任务内容，到时自动执行并推送到 IM 目标（含蓝信群名解析）；支持暂停/恢复/立即运行/删除
* **长期目标（Goal）**：`goal` 工具管理持久化目标，带 `token_budget`、`max_turns`、验收条件；仅在用户明确要求时创建
* **审计日志**：工具调用、文件操作、SSH 命令等全程留痕，`query_audit_log` 按时间、工具名、风险等级查询
* **Steering 规则**：Markdown 声明行为规则，四种注入模式（always / fileMatch / contextMatch / manual）、两级作用域（用户级 / 项目级）、Token 预算、30 秒热加载

## 多形态交互

| 形态 | 说明 |
|------|------|
| **桌面 AI 助手面板** | 原生 GUI，流式输出、工作流文档预览、专家切换、文件伴读窗口、知识库与设置面板 |
| **终端 TUI** | 命令行界面，聊天、记忆查看、技能管理、滚动条与流式显示 |
| **微信 / 飞书 / QQ / Telegram / 蓝信（Lansenger）** | 本机或经 Hub 绑定 IM；蓝信支持群策略、@ 触发、群知识源与文件发送 |
| **Hub 远程接入** | 自托管 Hub 提供管理后台与远程会话 API，跨设备会话与远程协作 |
| **云端 Agent** | Hub 开通的云端实例（会话型 / 编码型），不依赖本机开机，桌面与手机随时接入、流式查看并续跑 |
| **全功能移动端（MaclawGo）** | 集 **MBot、Agent 远程端、手机助手（类豆包）与远程桌面** 于一体的 Flutter 全功能移动端（Android / iOS / HarmonyOS NEXT）：支持多 Bot 协同与群聊、远程操控桌面/云端 Agent、随身语音对话助手，以及全平台远程桌面查看与接管 |
| **Skydive** | 桌面语音操控：边说边操作前台窗口（点击 / 输入 / 滚动），置顶工作卡 + 落点圈反馈，独立 owner 不打断当前任务 |
| **VS Code ACP** | 内置 ACP Host 与 VS Code 扩展资产，可在编辑器侧对接编码工作台 |
| **第三方设备网关** | 本机 HTTP 网关（默认 `127.0.0.1:18777`）对接 ESP32 等硬件终端（语音配对、消息轮询） |
| **REST API（MaClawSrv）** | 多租户 REST 服务，供外部程序、自动化平台和控制面板集成 |

安装引导器 [Ins-maclaw](Ins-maclaw/) 支持三个品牌（maclaw / tigerclaw / metastaff）的 Windows / macOS / Linux 包发现、SHA-256 校验与静默安装。

## 执行能力

### SSH 远程管理

内置 SSH 客户端，直接在对话中管理远程服务器：最多 10 个并发会话，密码/密钥/Agent 认证；同步执行、后台任务、文件上传下载；自动 sudo token 管理、Shell 响应性检测、连续失败自动清理；操作全程记录。

### 浏览器自动化

基于 Chrome DevTools Protocol，用户可见的是单一 `browser` 工具（约 30 个 action）：

* 会话：启动/停止/连接、多标签页、持久化或隔离 profile（保留登录与 cookies）、域名白/黑名单
* 页面动作：导航、探测、观察、点击、输入、悬停、按键、对话框、选择、滚动、提取、等待、断言
* **安全交互三件套**：`submit_secret`（密码/OTP 由用户在预览卡上输入，绝不进聊天）、`request_takeover`（验证码/二维码/通行密钥转人工）、`confirm_order`（付款前带商品/金额/地址等待确认）
* 批处理：`script` 沙盒脚本（禁止读 cookies/storage/密码）、`skill_run`、`task_run`、`task_status`、`task_verify`；流程录制与定时回放；OCR 走内置原生 PP-OCRv6（`tiny` / `small` / `medium` 档位）

### 桌面 GUI 自动化与 Computer Use

直接操控本机桌面程序（任意原生应用），无需浏览器：

**GUI 自动化（`gui_*`）**：`gui_record_start` / `gui_record_stop` / `gui_replay` 流程录制回放；`gui_click` / `gui_type` / `gui_screenshot` / `gui_list_displays` / `gui_observe`（元素树 + OCR）/ `gui_verify`

**Computer Use（`computer_*`，可在设置中开关）**：`computer_observe` / `computer_find` 结合 Accessibility、OmniParser（YOLO）与本地 PP-OCR，供非多模态模型使用；`computer_click` / `computer_type` / `computer_key` / `computer_scroll` / `computer_select` / `computer_drag` / `computer_focus` / `computer_wait` / `computer_done` / `computer_verify` / `computer_wait_until` / `computer_playbook`；支持屏幕标注层、跨窗口指针拒绝、陈旧标签拒绝与人工交接

### 软件开发

* **结构化流程**：需求分析 → 技术设计 → 任务拆分 → 逐任务执行 → 验收（`coding` 工作流）；轻量维护走 `maintenance` 三阶段
* **本地 / 远程编码**：需求阶段可选本地目录或 SSH 远程工作目录（密码字段敏感、用后清除）
* **多工具支持**：Claude Code、Codex、OpenCode、CodeBuddy、iFlow、Kilo（配置项 `active_tool`）
* **编码 SubAgent / 工作台**：独立 context 的编码执行器；`.coding_workbench.json` 粘性任务状态；ACP 对接 VS Code
* **并行与 Swarm**：`parallel_execute` 分批并发（最多 5 任务、并发 4）；大型任务可拆给多个 AI 开发者并行执行并合并
* **远程编码会话工具**：`list_sessions` / `send_input` / `get_session_output` / `interrupt_session` / `kill_session`

### 本机后台进程管理

通过 `bash(background=true)` 启动后台任务，系统自动捕获 PID 和日志路径；`async_wait` 提供非阻塞查询、阻塞等待完成与终止，与 SSH 后台任务管理对称。

### 直通任务——紧急场景下的一键执行

直通任务（Passthrough Task）跳过意图理解和工作流编排，直接执行预注册命令：

* **预注册命令**：脚本/可执行文件 + 参数模板（`${param}`），支持 auto/powershell/cmd/bash/python/node/direct
* **参数化与确认**：必填/可选/默认值；高风险默认 `confirm_required=true`
* **超时与审计**：默认 120 秒；执行写入审计日志；可启用/禁用而不删除定义
* **入口分工**：桌面 / IM 斜杠命令 `/run <name> ...` 执行；`/runctl` 与 Agent 工具 `passthrough_task` 管理注册表（**不执行脚本**）

| 场景 | 示例命令 |
|------|---------|
| 服务器紧急重启 | `/run restart-nginx --confirm` |
| 数据库备份 | `/run backup-db --target=production --confirm` |
| 部署回滚 | `/run rollback --version=v2.3.1 --confirm` |
| 导出注册命令到 IM | `/runctl export backup-db` |

## Hub 与 HubCenter——远程协作底座

[Hub](hub/) 与 [HubCenter](hubcenter/) 是可自托管的两级服务：**HubCenter 回答"这个用户该去哪个 Hub"**（服务发现、注册、路由、平台治理），**Hub 回答"这个用户是谁"**（身份、设备、会话、任务、消息）。一句话：Center 管路由，Hub 管身份与业务。

**HubCenter**

* Hub 注册与心跳在线状态、邮件确认；Hub 可配多个 Center 地址并按质量择优
* 入口解析：邀请码路由优先，其次已绑定用户、管理员、域名/企业邮箱域，最后公开注册策略回退
* 平台治理：邮箱/IP 黑名单、用户仪表盘、跨 Hub 用户与域名迁移、注册策略
* 三节点高可用：签名 peer 请求、调度租约、op 日志 + entity heads 快照、自动裁剪与 vacuum

**Hub**

* **身份与设备**：邮箱/手机验证码（email / phone / mixed）、管理员审批 pending、微信小程序登录、第三方扫码授权；全局/租户两级管理员，租户停用即失效；machine token 只存摘要，viewer token 30 天
* **IM 路由**：Hub 原生飞书（webhook + 卡片 + 自动入组织）、企微（WebSocket）、QQ Bot（WebSocket）、钉钉（Stream）；桌面网关承载微信、Telegram、蓝信与第三方设备；统一能力声明、按目标裁剪、语音主通道判定、内容审计与限流熔断
* **Bot 与数字员工**：Bot = 某用户的一个 MaClawSrv instance；桌面模式（isolated / shared / none）、节点固定、四角色 LLM 配置（前台/后台/Computer Use/Grounder）、额度与免费积分、暂停/恢复、跨 Bot 委派与房间群聊
* **云端实例调度**：开通/管理云端 Agent、下发模型与节点、心跳与轮次账本、配额按 global / department / user 继承（默认最多 3 实例、每实例 1 个并发轮次）；把远控 op 转发给 MaClawSrv
* **远程控制**：grants 授权模型（view / operate，邀请 7 天有效，接受/拒绝/撤销），任务操作码（列目录、发消息、停止、置顶、取回文件），SSE 流式回传，任务附件直写到目标目录，跨 Hub 联邦远控
* **云端工作区**：独立于云端 Agent 的多机同步工作区——租约、manifest / blob 增量同步、快照、分享、审计与任务绑定
* **组织治理**：组织树 + 组策略继承，文件/图片外发、沙箱、网络级别与白名单、技能来源白名单等由心跳下发到桌面
* **管理后台**：概览、租户、治理、机器、IM、Bot、虚拟员工、云端 Agent、知识、LLM 服务商、模型服务、安全、审批角色、市场、邀请码、用量、通知、故障日志等面板

桌面 Agent 还可使用 `switch_llm_provider`（换脑子）、`set_nickname`（Hub 群聊昵称）、`im_message` 主动向 IM 目标推送文本/文件；A2A 群组讨论（`corelib/a2a` + 桌面 `group_discussion`）支持多 Agent 会诊、邀请与多数/一致决策。

## 硬件伴侣与第三方设备网关

* **第三方网关**：桌面开启后监听本地端口（默认 `127.0.0.1:18777`），提供设备配对（含语音配对 + SenseVoice 提取数字）、消息轮询与媒体交换协议，供 IoT / 自研客户端接入；[maclaw-cli](maclaw-cli/) 是其 HTTP 客户端
* **ClawMate / ESP32**：[ClawMateMaker](ClawMateMaker/) 为 ESP32-S3 固件刷写与诊断工具；[iot-agentos](iot-agentos/) 是设备固件（Wi-Fi 配网、六码配对、语音命令、会议录音流式上传）；[buddy](buddy/) 是另一套 ESP32-S3 硬件伴侣固件与 host 服务（任务状态帧、双击确认评审门）
* **协议约束**：刷写工具仅接受签名发布包与 nonce-bound `protocol:2` 运行时身份自动匹配（详见 ClawMateMaker 文档）

## 快速开始

### 安装后上手

| 步骤 | 内容 | 说明 |
|------|------|------|
| **注册账号** | 邮箱或手机验证码 | 首次引导默认只需这一步（免费试用）；输入验证码完成注册，启用远程协作能力 |
| **配置 AI（可选）** | 选择 LLM 服务商 | 取消免费试用或离网模式时出现在首次引导中；输入 API Key 并测试连通性，也支持 OAuth 登录和免费体验 |
| **选择模式** | 专业 / 简洁 | 设置中随时可切换 |
| **绑定 IM（可选）** | 设置 → IM 通道扫码绑定微信等 | 不在首次引导内；绑定后可通过 IM 随时与 MaClaw 对话 |

### 运行

* Windows：`MaClaw.exe`
* macOS：`MaClaw.app`
* Linux：`MaClaw-x86_64-u2404.AppImage` / `MaClaw-x86_64-u2604.AppImage`（Ubuntu 24.04 / 26.04，WebKit 4.1）。CI 产物已捆绑 WebKit，远程主机不必安装 `libwebkit2gtk`。详见 [build/linux/README.md](build/linux/README.md)。
* 终端：`maclaw-tui`

首次启动自动检测运行环境，缺少的组件会自动安装。

## MaClawSrv — REST Agent 服务

[MaClawSrv](MaClawSrv/) 是 MaClaw 的多租户 REST 服务入口，把同一个 Agent 内核以标准 HTTP API 暴露给外部程序；也可视为"headless MaClaw GUI"。

**核心特点**：

* **多租户隔离**：`tenant → user` 两层，同一用户下可同时运行多个 instance，共享配置、记忆、Skill、MCP 状态
* **安全优先**：管理端 + 用户端双层鉴权；启动强制 `MACLAW_ADMIN_SECRET` ≥24 字符、`MACLAW_TOKEN_SECRET` ≥32 字符；默认只监听 `127.0.0.1`，非回环地址必须 TLS；本机 bash / SSH 默认关闭，需显式开启并指定 tenant/user
* **完整 API 覆盖**：Admin 控制台、Instance/Session/Message/Run、Skill/MCP 生命周期、异步 Job、Usage/Audit/Dashboard、知识库、云端 Agent、承诺（commitment）暂停/恢复、硬件设备、IM 审计等
* **可观测与运维**：`/metrics`、`/admin`、`/app`、support bundle、快照、运行时 GC / profile、沙箱 profile 检测与回滚

```bash
export MACLAW_ADMIN_SECRET="your-admin-secret-at-least-24-chars"
export MACLAW_TOKEN_SECRET="your-token-secret-at-least-32-chars"
go run ./MaClawSrv
```

**API 文档**：

| 文档 | 说明 |
|------|------|
| [README](MaClawSrv/README.md) | 项目定位、接口分组、安全模型、数据布局 |
| [API 对接手册（中文）](MaClawSrv/API_MANUAL.zh-CN.md) | 完整字段级说明，含鉴权、分页、错误模型 |
| [API Manual (English)](MaClawSrv/API_MANUAL.md) | 英文版 API 手册 |
| [5 分钟快速接入](MaClawSrv/QUICKSTART.zh-CN.md) | 最短可用链路 |
| [Quickstart (English)](MaClawSrv/QUICKSTART.md) | 英文版快速接入 |
| [缺口分析](MaClawSrv/GAP_ANALYSIS.zh-CN.md) | 已实现能力与待补全功能 |
| OpenAPI | 服务运行后访问 `GET /openapi.json` |

## MaClawDataSrv — 结构化数据服务

[datasrv](datasrv/) 为独立可构建模块（`maclaw-data-srv`），实现企业 MIS 结构化数据底座：SQLite 存储、业务操作与治理、HTTP API、OpenAPI 与内嵌 Web Console。默认监听 `127.0.0.1:18180`；Windows 安装器可注册为系统服务。详见 [datasrv/README.md](datasrv/README.md)。

## 授权许可（Dual License）

* **开源用途**：用于开源项目时可自由使用 （适用于GPL协议）
* **商业用途**：联系并获得免费商业授权许可，联系 **znsoft@163.com**  （适用 码卡龙商业授权许 V1.0)

## 关于

* **作者**：Dr. Daniel 人工智能大语言模型博士
* **GitHub**：[RapidAI/MaClaw](https://github.com/rapidai/maclaw)
* **产品网站**：[maclaw.top](https://maclaw.top)

---
*本工具仅作为配置管理辅助，请确保遵守各模型厂商的服务条款。*
