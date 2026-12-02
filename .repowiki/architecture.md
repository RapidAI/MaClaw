[返回首页](index.md) | [上一页](index.md)

# 架构说明

## 技术栈

| 层 | 技术 |
|---|---|
| 核心逻辑 | **Go**（`corelib/`、`cmd/`，go.mod 使用 Go 1.26） |
| 桌面 GUI | **Wails v3** + React 前端（`guiapp/frontend`，含 TypeScript 组件） |
| 服务入口 | Go HTTP 服务（`MaClawSrv`） |
| 固件 | ESP-IDF 6.0.2 / C（`buddy/firmware`，ESP32-S3） |
| 工具链 | PowerShell/bat 构建脚本、GitHub Actions CI |

## 总体分层

```text
┌──────────────────────────────────────────────────┐
│  客户端形态                                        │
│  桌面 GUI (guiapp) · TUI · 手机/PWA · IM Bot · ESP32 │
├──────────────────────────────────────────────────┤
│  服务层                                            │
│  MaClawSrv (REST) · Hub · HubCenter · DataSrv      │
├──────────────────────────────────────────────────┤
│  核心库 corelib                                     │
│  agent (共享执行循环) · agentservice · workflow/v2   │
│  tools (60+ 工具) · 知识库/记忆 · MCP · ASR/TTS      │
├──────────────────────────────────────────────────┤
│  外部能力                                          │
│  LLM 服务商 (OpenAI/Anthropic/Google 方言)          │
│  MCP 服务器 · SSH · 浏览器/桌面自动化 · Git 仓库      │
└──────────────────────────────────────────────────┘
```

## 关键组件与职责

### 共享 Agent 内核（corelib）

- **核心业务逻辑在 `corelib/agentservice`**；共享 agent 执行复用自 `corelib/agent`，通过服务适配层接入。
- 会话轮次与编码轮次都走统一的 **`RunAgentTurn`**；工作流使用同一套 V2 引擎与阶段确认机制。
- **推理时控制（J-Space 启发）**：loop 自持 `WorkingState`（P0–P5 已落地）——`Ensure` vs splice、文件工具白名单、确定性 `SelectAction`、`CloseOpenOnTrust`、一次性 done-check 等；可用 `MACLAW_WORKING_STATE=off` 回滚。
- **语义工具路由**：三层意图理解 + 语义路由逐轮选择暴露的工具组；未命中时使用有界遗留面兜底（剥离 bash/写文件等）。
- **记忆架构**：三层记忆系统（对话历史 → 长期记忆 → 冷存储）；知识库采用「干净工作集 + 按需检索」——首轮工作集为空，记忆与知识通过工具按需取回。

### MaClawSrv（服务入口）

- 专注 HTTP 路由、认证、JSON 映射与控制面编排，是「无头版 Maclaw GUI」。
- 数据隔离为 `tenant → user`；每个用户一个共享数据根（默认 `~/.maclaw_srv`），配置/记忆/技能/MCP 状态跨实例复用；一个用户下可同时运行多个逻辑实例。
- 安全：强制 `MACLAW_ADMIN_SECRET` / `MACLAW_TOKEN_SECRET`；默认监听 `127.0.0.1:18080`；scrypt 加盐存储凭据；API key 只存 hash+prefix；本地 bash 默认禁用（`MACLAW_ENABLE_LOCAL_BASH=true` 才开启）。

### Hub / HubCenter（云端调度）

- Hub 统一开通和调度云端 Agent 实例，兼作多 Bot 协作的邮箱 broker（GUI 离线仍可派活）。
- Hub/HubCenter 按服务商倍率自动成组做平滑加权 WRR 负载均衡；按接入模型配置输入/输出 Credits 单价。
- IM 渠道：Hub 原生飞书/企微/QQ/钉钉；桌面网关支持微信/Telegram/蓝信/第三方设备。

### MaClawDataSrv（结构化数据服务）

- 提供数据集、业务动作、视图、仪表盘、治理与审批工作流；包边界分 `corelib/structureddata`、`datasrv/structureddata`、`datasrv/cmd/maclaw-data-srv` 三块。
- 与 Agent 动态 UI（AG-UI 事件协议）配合，替代传统企业 MIS 表单入口。

## 数据/控制流

```text
用户(桌面/手机/IM) ──▶ MaClawSrv / 桌面 GUI
                        │
                        ▼
                 RunAgentTurn (corelib/agent)
                        │
        ┌───────────────┼────────────────┐
        ▼               ▼                ▼
   语义工具路由      工作流 V2 引擎      LLM 服务商
   (60+ 工具)      (阶段确认闭环)      (倍率 LB 调度)
        │               │
        ▼               ▼
   工具执行(文件/git/  审批/确认卡 ──▶ 人工确认
   浏览器/SSH/MCP…)         │
                        ▼
              记忆/知识库读写（三层记忆）
```

Buddy 伴侣屏数据流：GUI 侧栏任务口径 → 进程内 buddy service（串口/心跳/重连）→ USB 串口 → ESP32-S3 固件（任务页/待机页）。

详见 [模块划分](modules.md) 与 [API 与接口](api.md)。