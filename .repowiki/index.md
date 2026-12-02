# MaClaw（码卡龙）仓库 Wiki

MaClaw 是一个**通用可自进化智能体平台**（企业级免费开源），基于 **Wails + Go + React** 构建。同一个内核同时驱动桌面 AI 助手、终端 TUI、云端 Agent 实例、手机端 Bot 与 IM 机器人，集结构化工作流、知识库（外脑）、长期记忆、技能与 MCP 扩展、多智能体协作于一体，并用 Agent 动态 UI + 结构化数据管理取代传统企业 MIS 固定表单入口。

## 主要特征（据快照证据）

- **38 种内置结构化工作流模板**（`corelib/workflow/v2` 的 `RegisterBuiltinTemplates`），覆盖商业、研究、合规、学术、运维等领域，遵循「需求确认 → 方案设计 → 分步执行」质量闭环。
- **60+ 内置工具**：文件读写检索、Shell、Git、邮箱、网页搜索抓取、文档/PDF/PPT/Excel 处理、SSH、浏览器与桌面自动化、知识库与记忆等；三层意图理解 + 语义路由按轮选取工具面。
- **云端 Agent**：运行在 `MaClawSrv` 云端运行时，由 Hub 统一开通调度，支持 session/coding 两类实例，云端编码可连 GitHub/GitLab，push 需人工确认。
- **MaClawSrv**：REST 服务入口，对外暴露 agent 能力，多租户（tenant → user）数据隔离。
- **硬件生态**：ESP32-S3 伴侣屏（buddy）、ClawMate Maker 固件安装工具、MBot Android 手机桌面（redroid 容器）。
- **配套组件**：Ins-maclaw 安装器、TigerProxy/CodexProxy 协议转发、ThirdAPIDemo 第三方接入 Demo、MaClawDataSrv 结构化数据服务。

## 目录

- [架构说明](architecture.md) — 技术栈、分层、关键组件与数据流
- [模块划分](modules.md) — 按职责划分的模块及相互关系
- [文件导航](files.md) — 各模块代表性代码文件
- [API 与接口](api.md) — 可证实的 API、命令与协议

## 文档资源

仓库 `docs/` 目录包含大量中文设计文档与运维手册，索引见 [docs/README.md](https://github.com/)（仓库内 `docs/README.md`），涵盖：

- Docker 桌面（desktopd）与 Bot 消息超时运维
- LLM 服务商调度（Trae/LobsterAI 接入、Load Balance、Token Credits 定价）
- 语义工具路由、Adaptive prompt、J-Space 推理控制
- Agent 动态 UI 与企业 MIS 替代方案
- 知识库（外脑）与三层记忆架构
- MaClawDataSrv 架构与生产运维

> 注：本 Wiki 基于有界快照生成，文件清单经过截断，不代表完整仓库。