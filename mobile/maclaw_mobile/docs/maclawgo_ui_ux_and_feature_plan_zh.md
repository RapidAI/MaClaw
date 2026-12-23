# MaClaw GO 移动 App UI/UX 升级与功能规划方案

> 对标基准：**专业效率软件质感** + **豆包（Doubao）沉浸式对话交互** + **WorkBuddy 移动端工作台布局**，并全面对齐 **MacLaw GUI** 桌面端能力架构。  
> 架构红线：移动端保持纯薄客户端架构，**严禁嵌入 Go `corelib`**（由 `tool/verify_runtime_boundary.py` 守护），登录与模型能力严格通过官方 HubCenter / 手机号验证码及桌面二维码授权，重型执行全部交由 Hub 异步编排。

---

## 1. 设计语言与视觉规范（Design System）

### 1.1 风格定位
- **专业软件基准**：克制的中性灰蓝画布 + 清晰的信息层级 + 细腻的 `0.85px` 细描边与圆角阶梯（`10 / 14 / 18 / 24`），避免过度装饰与低对比度灰雾感。
- **豆包式对话体验**：顶部弱化工具栏视觉重量（去厚重色块按钮），空态采用品牌徽标 + **2×2 场景引导卡** + 可点击能力胶囊，底部采用**悬浮圆角胶囊输入坞**，AI 回复采用卡片化阅读面 + 图标化轻操作栏。
- **WorkBuddy 式工作台结构**：引入**侧边工作台抽屉（Workspace Drawer）**收纳多会话列表、核心模块与扩展工具（远程服务器、MCP、Skills、记忆），底部导航保持 6 Tab 稳定结构并叠加实时任务数徽标与 Bot 运行状态点。

### 1.2 色彩与明暗层级（已落盘 `lib/shared/theme.dart`）
| 语义 Token | 亮色（Light） | 暗色（Dark） | 用途 |
| :--- | :--- | :--- | :--- |
| `brand` / `primary` | `#2563EB`（钴蓝） | `#60A5FA`（亮钴蓝） | 主操作、选中态、品牌强调 |
| `success` / `secondary` | `#0F766E`（低饱和翠绿） | `#5EEAD4` | 在线、健康、完成状态 |
| `scaffold` | `#F5F7FA` | `#0B0F17` | 页面底层画布 |
| `surface` | `#F9FAFC` | `#111827` | 顶栏/底栏承载面 |
| `card` | `#FFFFFF` | `#161F2E` | 内容卡片、AI 回复卡片、抽屉面板 |
| `border` (`outlineVariant`) | `#E5EAF1` | `#273449` | 卡片与分区 `0.85px` 细描边 |
| `ink` / `muted` | `#0F172A` / `#64748B` | `#F1F5F9` / `#94A3B8` | 主正文与次级辅助说明（满足 WCAG AA） |

### 1.3 排版与阅读体验（已落盘 `lib/features/assistant/assistant_markdown.dart`）
- 对话 Markdown 正文：`14.5px`，行高 `1.56`，段间距 `8px`。
- 行内代码与代码块：浅灰蓝底 + 圆角 `10px` + 品牌深/亮钴蓝语法着重色，表格支持横向滚动与清晰表头。

---

## 2. 导航与核心页面布局优化（已落盘）

1. **全局导航壳（`lib/shared/app_shell.dart`）**
   - **底部导航栏**：高度收敛至 `62px`，`11px` 紧凑标签，保留全部既有 Tab 路径与测试契约；「后台」实时显示活跃任务数 `Badge`，「Bot」在有运行中或待处理回合时显示活跃红点。
   - **侧边工作台抽屉（`_WorkspaceDrawer`）**：顶部显示品牌 Logo、账号邮箱/手机号及套餐徽标；内置「新建 AI 对话」主按钮、当前会话标签快速切换、工作台主模块及 MacLaw GUI 扩展区（远程服务器 `/servers`、MCP 连接器、Agent 技能、我的记忆）。
2. **AI 助手工作台（`lib/features/assistant/assistant_screen.dart` + `lib/shared/surface.dart`）**
   - **紧凑顶栏**：集成抽屉入口、单行标题/状态副标题与轻量化图标操作（历史、记忆、连服务器、语音）。
   - **38px 胶囊会话标签条**：更省纵向空间，支持快速新建/关闭副对话。
   - **豆包风格空态欢迎页**：品牌渐变徽标 + 2×2 场景引导卡（联网核查、写文档草稿、远程排障、派发任务）+ 5 个可交互能力胶囊。
   - **悬浮胶囊输入坞**：白底/深色卡片包裹文本输入与底部工具栏（拍照、相册、附件、转后台执行），圆形发送键，视觉紧凑且触控热区充足。
   - **AI 回复卡片**：带 MaClaw AI 徽标头，底部「分享 / 复制 / 记住」升级为图标 + 文字轻量工具栏。
3. **后台任务中心（`lib/features/tasks/tasks_screen.dart`）**
   - 顶部新增 3 栏 WorkBuddy 风格 KPI 概览条（**进行中 / 队列总数 / 异常**），一眼掌握 Hub 异步队列状态。
4. **我的与系统设置（`lib/features/account/account_screen.dart`）**
   - 引入 `SettingsSectionHeader` 将长卡片流重构为 4 大清晰分组：**账户与连接**、**官方 Agent 与服务诊断**、**配额与功能权益**、**偏好与隐私安全**。

---

## 3. 对标 MacLaw GUI 的移动端功能规划路线图

参考桌面端 `guiapp/frontend/src/components/layout/SidebarNavRail.tsx` 的完整功能树，按移动端高频场景与架构边界划分为 P0 / P1 / P2 三阶段及明确不迁移项：

| 阶段 | MacLaw GUI 对应模块 | maclawGO 移动端功能实现 | 落地文件 / 说明 |
| :--- | :--- | :--- | :--- |
| **P0（已全部落盘）** | AI 助手（多标签、流式、语音、会议录音、记忆） | 豆包式对话工作台、多副对话标签、会议录音分片上传与纪要生成、拍照/相册/文件提问、本机+Hub 记忆同步 | `assistant_screen.dart`、`assistant_markdown.dart`、`surface.dart` |
| **P0（已全部落盘）** | 任务管理（后台队列、`runningTaskTotal`） | 顶部 3 栏 KPI 概览、底栏实时活跃数徽标、SSE 长任务自动/手动转后台、任务结果回跳 | `tasks_screen.dart`、`app_shell.dart` |
| **P0（已全部落盘）** | 远程服务器（SSH 快捷排障） | 侧边抽屉与对话顶栏双入口，顶部 3 栏 KPI（档案/命令风险/AI 诊断）与分区卡片，支持高危命令人工确认草案 | `servers_screen.dart`、`app_shell.dart` |
| **P0（已全部落盘）** | Bot 与数字员工对话流 | Bot 对话页升级头部简介、豆包风引导卡、`AssistantMarkdownBody` 渲染与悬浮胶囊输入框；数字员工对话页升级在线绿点状态与悬浮胶囊输入框 | `bot_chat_screen.dart`、`bot_rail.dart`、`bots_screen.dart`、`digital_employee_chat_screen.dart`、`login_screen.dart` |
| **P1（已全部落盘）** | 数字员工置顶（`FavoriteEmployeeButtons`）与派单模板 | 持久化置顶状态（`pinnedDigitalEmployeesProvider`）、卡片星标置顶切换、顶部「置顶与在线直达」横向栏与对话内 4 套常用派单模板 | `pinned_employees_provider.dart`、`digital_employees_screen.dart`、`digital_employee_chat_screen.dart` |
| **P1（已全部落盘）** | 资料库（云文档 / 知识库分段视图） | 「文档」页升级为 4 段视图（全部 / 云端文档 / 导入与预览 / 知识库），内嵌 Hub 知识库索引状态卡片与 3 栏 KPI | `documents_screen.dart` |
| **P1（已全部落盘）** | 扩展与连接（MCP / Skills 健康与检索） | MCP 页新增 3 栏 KPI（已配置/健康节点/可用工具）与双列操作栏；Skills 页新增 3 栏 KPI、实时关键词搜索、按类型 `FilterChip` 筛选与状态徽标卡 | `account_mcp_screen.dart`、`account_skills_screen.dart` |
| **P1（已全部落盘）** | 风险审批与待确认中心（Risk Approvals） | 在「后台」页顶部聚合 Bot 计划/桌面待确认与数字员工待人工审批任务，支持一键跳转审批 | `approvals_center.dart`、`tasks_screen.dart` |
| **P2（已全部落盘）** | 专业功能（`/` 快捷指令：专家预设 + 技能直达） | 在 AI 助手输入 `/` 实时弹出悬浮指令面板，内置 6 套专家/工作流预设（`/review` `/debug` `/doc` `/summary` `/research` `/server`）并自动聚合 Hub 已安装技能 | `assistant_slash_commands.dart`、`assistant_screen.dart` |
| **P2（已全部落盘）** | 系统诊断中心（`SystemDoctor`） | 一键运行 6 项全面体检（官方 Hub 认证、网络链路、远程 MCP 健康、知识库与技能生态、后台队列、安全边界），支持 3 栏评分卡与一键复制诊断报告，接入「我的」与侧边抽屉 | `system_doctor_screen.dart`、`account_screen.dart`、`app_shell.dart` |
| **明确不做（桌面端专属）** | 本地代码仓库管理、IDE/CLI 托管、本地文件系统直接读写、自定义第三方 LLM Endpoint/Key 录入 | **严格保留在 MacLaw Desktop / Hub 侧**；移动端仅通过官方 HubCenter 认证、桌面二维码授权及远程会话协同 | 遵循移动端薄客户端与安全边界 |

---

## 4. 本地验证建议

由于当前受限命令沙箱无法运行 Flutter CLI，建议在本地终端执行以下命令完成静态分析与全量测试验证：

```powershell
cd D:\workprj\aicoder\mobile\maclaw_mobile
flutter analyze
flutter test --concurrency=1
python tool/verify_runtime_boundary.py
```
