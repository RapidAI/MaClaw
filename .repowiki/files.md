[返回首页](index.md) | [上一页](modules.md)

# 文件导航

各模块代表性代码文件（按快照重要性排序选取，快照已截断，非完整清单）。模块说明链接见 [模块划分](modules.md)。

## 核心与服务入口

| 文件 | 说明 | 模块 |
|---|---|---|
| `MaClawSrv/main.go`（18.7KB） | REST 服务入口，Windows 可注册为 NT 服务 | [服务入口](modules.md#2-服务入口-maclawsrv) |
| `MaClawSrv/README.md` | 服务定位、安全模型、数据布局、完整 API 分组清单 | 同上 |
| `go.mod` / `package.json` | Go 模块与前端依赖根 | [核心库](modules.md#1-核心库-corelib) |

## 命令行工具（cmd/）

| 文件 | 说明 |
|---|---|
| `cmd/maclaw-needle/main.go`（61KB） | 体积最大的独立 CLI 工具 |
| `cmd/office-read-dual-report/main.go`（63KB） | Office 文档读取/对比报告 |
| `cmd/maclaw-tool/main.go`（13.6KB） | 通用 CLI 工具入口 |
| `cmd/maclaw-gui-v3/main.go` / `cmd/maclaw-gui/main.go` | 桌面 GUI 入口 |
| `cmd/botnode/main.go` | Bot 节点入口 |
| `cmd/maclaw-acp-bridge/main.go` | ACP 协议桥接（设计见 `docs/acp-bridge.md`） |
| `cmd/maclaw-desktop-mcp/main.go` | 桌面 MCP 入口 |
| `cmd/connnectMaClaw/main.go`、`cmd/ws-test/main.go` | 连通性/WebSocket 测试 |
| `cmd/genphasemeta/main.go` | 工作流阶段元数据生成 |
| `cmd/volcengine-probe/main.go` | 火山引擎探测 |
| `corelib/asr/cmd/asr_record/main.go`、`asr_live_test/main.go` | ASR 录音/实时测试 |

## buddy 伴侣屏

| 文件 | 说明 | 模块 |
|---|---|---|
| `buddy/README.md` | 协议、固件验证、硬件基线、刷写回滚全流程 | [buddy](modules.md#4-桌面伴侣硬件-buddy) |
| `buddy/host/main.go` | 联调 CLI（`-list` / `-port` / `-idle`） | 同上 |
| `buddy/protocol/cmd/genspec/main.go` | 协议 spec 生成器（单一来源） | 同上 |
| `buddy/firmware/main/CMakeLists.txt`、`buddy/firmware/README.md` | ESP-IDF 固件构建 | 同上 |

## ClawMateMaker 固件安装工具

| 文件 | 说明 |
|---|---|
| `ClawMateMaker/app.go`（60KB） | Wails 主应用：设备发现、固件下载校验、刷写与恢复状态 |
| `ClawMateMaker/tools/fwpack/main.go`（16.8KB） | 固件打包 |
| `ClawMateMaker/tools/fwverify/main.go`、`sidecarverify/main.go`、`sidecarsign/main.go`、`protocolcheck/main.go` | 验证/签名/协议检查工具链 |
| `ClawMateMaker/cmd/readonlyprobe/main.go` | 只读探测 |

## TigerProxy / CodexProxy

| 文件 | 说明 |
|---|---|
| `TigerProxy/app.go`（57KB） | 协议转发主逻辑：多登录方式、OpenAI/Anthropic 双协议输出 |
| `TigerProxy/main.go` | 入口 |

## ThirdAPIDemo

| 文件 | 说明 |
|---|---|
| `ThirdAPIDemo/app.go`（28KB） | 第三方网关接入 Demo 主逻辑（handshake/incoming/outgoing/ack、媒体上传） |

## Ins-maclaw 安装器

| 文件 | 说明 |
|---|---|
| `Ins-maclaw/main.go`（7.9KB） | GUI/TUI/CLI 三模式安装引导 |

## 关键文档（docs/）

| 文件 | 主题 |
|---|---|
| `docs/README.md` | 文档总索引 |
| `docs/00-overview.md` ~ `08-roadmap-and-milestones.md` | Hub/HubCenter/桌面远程引擎/PWA 系列架构文档 |
| `docs/agent-unification-design.md`（33KB） | Agent 统一设计 |
| `docs/agent-security-mechanism.md`（31KB） | Agent 安全机制 |
| `docs/computer-use.md`、`docs/cua-driver-computer-use.md` | 桌面 Computer Use |
| `docs/bot-nodes-design.md`、`docs/bot-message-timeout-ops-zh.md` | Bot 节点设计与消息超时运维 |
| `docs/datasrv-*.md` | MaClawDataSrv 架构/运维/边界 |
| `docs/design/` | 大量专项设计文档（语义路由、工作流、ESP32、embedding 优化等） |
| `docs/DEAD-CODE-*.md`、`LEAN-CODE-CANDIDATES.md` | 死代码审计报告 |

> 注：快照中 `docs/` 还包含若干 Python 生成脚本（如 `create_maclaw_ppt_*.py`）与 `_upstream` 参考源码，非运行时组件。