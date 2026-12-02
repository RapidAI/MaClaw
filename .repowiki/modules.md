[返回首页](index.md) | [上一页](architecture.md)

# 模块划分

按职责划分的主要模块如下。文件级导航见 [文件导航](files.md)。

## 1. 核心库 `corelib/`

**职责**：全部共享业务逻辑——agent 执行循环、工具集、工作流引擎、知识库/记忆、MCP、ASR/TTS、embedding 推理等。

- `corelib/agent`：共享 agent 执行（`RunAgentTurn`、语义路由、WorkingState）。
- `corelib/agentservice`：服务层核心业务逻辑，供 MaClawSrv 复用。
- `corelib/workflow/v2`：38 个内置工作流模板（`RegisterBuiltinTemplates`）与阶段确认引擎。
- `corelib/embedding`：Gemma/EmbeddingGemma 推理热路径（SIMD、算子融合优化规划，不改 `Embedder` 对外接口）。
- `corelib/structureddata`：结构化数据共享层（与 datasrv 的边界见 datasrv 文档）。
- `corelib/asr`：语音识别（含 `cmd/asr_record`、`asr_live_test` 调试入口）。

**关系**：被 MaClawSrv、桌面 GUI、云端运行时及各类 cmd 工具共同依赖，是全仓库的中心模块。

## 2. 服务入口 `MaClawSrv/`

**职责**：对外 REST 服务（无头版桌面），HTTP 路由、认证、JSON 映射、控制面编排、多租户管理、云端 Agent 运行时（`MaClawSrv/cloudagent`）。

- `MaClawSrv/main.go`：服务入口；Windows 下可作为 NT 服务运行。

**关系**：重度依赖 corelib；与 Hub/HubCenter 协同（Hub 开通调度云端实例）；向 ThirdAPIDemo 类第三方客户端暴露 IM 网关。

## 3. 命令行工具 `cmd/`

**职责**：各类独立可执行入口：

- `cmd/maclaw-gui` / `maclaw-gui-v3`：桌面 GUI 入口。
- `cmd/maclaw-tool`：CLI 工具。
- `cmd/maclaw-needle`：体积最大的独立工具（约 61KB 源码）。
- `cmd/botnode`：Bot 节点。
- `cmd/maclaw-acp-bridge`、`cmd/maclaw-desktop-mcp`：ACP 协议桥接与桌面 MCP。
- `cmd/connnectMaClaw`、`cmd/ws-test`、`cmd/volcengine-probe` 等：连通性与测试工具。
- `cmd/office-read-dual-report`、`cmd/pptx-preview`：Office 文档处理辅助。

## 4. 桌面伴侣硬件 `buddy/`

**职责**：ESP32-S3 有线伴侣小屏——USB 串口接入，显示任务状态/宠物动画/天气。

- `buddy/protocol/`：Go + spec 单一来源的串口协议 v2（行帧 JSON ≤1024B、心跳 3s、离线 10s）。
- `buddy/firmware/`：ESP-IDF 6.0.2 固件（360×360 圆屏 ST77916，CST816 触摸，ES8311 音效）。
- `buddy/service/`、`buddy/serialport/`：Go 串口服务。
- `buddy/host/`：联调 CLI（`go run ./buddy/host -list`）。
- `buddy/tools/`：刷写/回滚脚本（只写 app 分区 `0x10000`）。

**关系**：GUI 侧栏任务口径由前端计算，Go 只传输，避免口径漂移。

## 5. 固件安装工具 `ClawMateMaker/`

**职责**：面向 MaClaw ESP32-S3 设备的跨平台固件安装与诊断（Wails 桌面应用）。仅允许 GitHub Release 中四种签名固件包；下载含 SHA-256/digest/签名验证；写前兼容性校验、写后读回哈希验证；失败时持久化恢复状态。

- `ClawMateMaker/app.go`：主应用逻辑（约 60KB）。
- `tools/fwpack` / `fwverify` / `protocolcheck` / `sidecarsign` / `sidecarverify`：固件打包与验证工具链。

## 6. 安装器 `Ins-maclaw/`

**职责**：原生 GUI/TUI 引导安装器，复用与在线升级相同的发布链（GitHub latest.json → Cloudflare R2 → release asset，SHA-256 校验）。支持 Windows/macOS/Linux，品牌可选 maclaw / tigerclaw（奇安信 OEM）/ metastaff。`-mode gui|tui|cli`、`-brand`、`-lang zh|en` 等参数。

## 7. 协议转发 `TigerProxy/`（CodexProxy）

**职责**：面向 Codex / Claude Code 的桌面协议转发服务。多种登录方式（CodeGen SSO、OpenAI/xAI/Claude/智谱/Kimi/Devin/Qoder/WorkBuddy/OpenCode）凭据分开保存；输出 OpenAI（`/v1`）与 Anthropic（`/anthropic/v1`）双协议，默认监听 `0.0.0.0:18086`；单实例 + 系统托盘。

## 8. 第三方接入 Demo `ThirdAPIDemo/`

**职责**：Go + Wails 桌面 Demo，演示第三方网关协议（handshake/incoming/outgoing/ack、媒体上传两段式）。

## 9. 文档 `docs/`

**职责**：架构笔记、设计记录、运维手册的中英文文档库（快照中多数文件为设计文档，含部分生成脚本）。索引见 `docs/README.md`。

## 模块间关系总览

```text
桌面 GUI / TUI / cmd 工具 ─┐
                          ├─▶ corelib（共享内核）◀─ MaClawSrv ◀─ Hub/HubCenter 调度
ESP32 buddy ◀─USB─ GUI ◀──┘                          │
                                                     ▼
第三方客户端 ──▶ IM 网关(/api/im-gateway/v1)    MaClawDataSrv（业务数据/审批）
Codex/Claude Code ──▶ CodexProxy ──▶ LLM 服务商
```

返回 [项目介绍](index.md)。