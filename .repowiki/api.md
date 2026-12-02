[返回首页](index.md) | [上一页](files.md)

# API 与接口

仅整理快照中有明确证据的接口；证据不足处明确标注。相关背景见 [架构说明](architecture.md)。

## 1. MaClawSrv REST API

来源：`MaClawSrv/README.md`（明确清单，节选主要分组；完整列表见其 README 与 `GET /openapi.json`）。

### 系统

- `GET /health`、`GET /livez`、`GET /readyz`、`GET /version`
- `GET /openapi.json`、`GET /api/v1/openapi.json`

### 管理（Admin）

- `GET /api/v1/admin/system/readiness`、`/overview`、`/dashboard`、`/alerts`、`/audit-events`
- `GET /api/v1/admin/export`（备份导出）；`POST /api/v1/admin/import`（恢复，支持 `overwrite`/`dry_run` 预检）
- 租户 CRUD：`GET/POST /api/v1/admin/tenants`、`GET/PATCH/DELETE /api/v1/admin/tenants/{tenantId}`、`GET .../summary`
- 用户 CRUD：`/api/v1/admin/tenants/{tenantId}/users[/{userId}]`，支持 `status`/`name`/`email` 过滤
- 凭据管理：`.../users/{userId}/credentials[/{credentialId}]`，含 `rotate-secret`、`rotate-key`

### 认证与配置

- `POST /api/v1/auth/token`、`GET /api/v1/me`
- `GET/PUT /api/v1/config`、`GET /api/v1/config/schema`、`POST /api/v1/config/validate`、`POST /api/v1/config/test`
- `GET /api/v1/usage/summary`

### MCP

- `GET/POST /api/v1/mcp/servers`、`GET/PATCH/DELETE /api/v1/mcp/servers/{serverId}`
- `POST .../start`、`POST .../stop`、`POST .../health-check`、`GET .../tools`

### 技能（Skills）

- `GET /api/v1/skills`、`POST /api/v1/skills/search`、`/install`、`/import`
- `GET/DELETE /api/v1/skills/{skillName}`、`GET .../export`、`POST .../validate`、`/improve`、`/upload`
- 任务：`GET/DELETE /api/v1/jobs`、`GET/DELETE /api/v1/jobs/{jobId}`、`POST .../cancel`
- `GET /api/v1/skill-uploads/{submissionId}`、`GET /api/v1/skill-market/account`

### 运行时（实例/会话）

- 实例：`GET/POST /api/v1/instances`、`GET/PATCH/DELETE .../{instanceId}`、`POST .../stop`、`/resume`、`/refresh-readiness`
- `GET .../capabilities`、`.../summary`、`.../bootstrap`
- 消息：`POST /api/v1/instances/{instanceId}/messages`（同步消息有 30 分钟预算，登记后后台执行）
- 会话：`GET/POST .../sessions`、`GET/PATCH/DELETE .../sessions/{sessionId}`、`POST .../archive`、`/restore`

> README 原文在 sessions 部分被截断，快照外的端点不予推测。

### 环境变量（可证实）

`MACLAW_ADMIN_SECRET`、`MACLAW_TOKEN_SECRET`（均必填）、`MACLAW_DATA_ROOT`（默认 `~/.maclaw_srv`）、`MACLAW_TLS_CERT_FILE`/`MACLAW_TLS_KEY_FILE`、`MACLAW_ALLOW_INSECURE_HTTP`、`MACLAW_ENABLE_LOCAL_BASH`、`MACLAW_ADMIN_SETUP_TOKEN`（仅首跑）、`MACLAW_WORKING_STATE=off`（回滚开关）。

## 2. 第三方 IM 网关协议

来源：`ThirdAPIDemo/README.md`。默认网关 `http://127.0.0.1:18777/api/im-gateway/v1`，Bearer token 为用户设置中的第三方网关 apikey。

- `POST /handshake`、`POST /incoming`、`GET /outgoing`、`POST /ack`
- `POST /media/upload-url`：大文件两段式上传——先请求上传 URL，再 `PUT` 到返回的 `/media/{id}/upload`；下载用 `/media/{id}`，URL 必须带 `mediaToken`
- 小文件直接 base64 填 `data`（受 `maxDirectBytes` 限制）；附件类型推断：`image/*`→image、`audio/*`→voice、其它→file；多附件用 `message.attachments[]`

## 3. CodexProxy（TigerProxy）本地协议

来源：`TigerProxy/README.md`。

- OpenAI 协议：`http://127.0.0.1:18086/v1`（`/v1/chat/completions` 原样透传）
- Anthropic 协议：`http://127.0.0.1:18086/anthropic/v1`（`/messages` 转 OpenAI 格式时保留 `model`）
- 本地 API Key 默认 `tigerproxy-local-key`，两协议共用；默认监听 `0.0.0.0:18086`

## 4. buddy 串口协议 v2

来源：`buddy/README.md` 与 `docs/PROTOCOL.md`（快照未含后者正文）。

- 行帧 UTF-8 JSON（≤1024B），`\n` 分隔；非 `{` 开头行丢弃计数
- `state` 帧携带 `counts` 与 `current`，设备校验不变式 `total == in_progress + pending + paused + done + failed`
- `clock` 由 host 下发；心跳 3s、离线判定 10s；`sound` 帧下发音效配置并写入 NVS
- 宠物资产传输：512B 分块、逐块 ACK、逐帧 CRC32

## 5. ClawMateMaker 运行时身份协议

- 仅 nonce-bound `protocol:2` 身份可自动匹配/预取固件；`protocol:1` 仅诊断兼容，自动选择被明确阻止（细节在 `docs/esp32-flasher-design-zh.md`，快照未含正文）。

## 6. CLI 命令（可证实）

- **Ins-maclaw**：`-mode gui|tui|cli`（别名 `-gui`/`-tui`）、`-brand maclaw|tigerclaw|metastaff`、`-check`、`-no-launch`、`-lang zh|en`；环境变量 `INS_MACLAW_LANG`
- **buddy host**：`go run ./buddy/host -list`、`-port COM3`、`-idle`
- **buddy 刷写**：`flash-buddy.ps1 -Port COM3`、`restore-voice-firmware.ps1 -Backup <bin> -Port COM3`
- **审批 E2E**：`scripts/run-approval-e2e-checks.cmd`（或 `.ps1`）；CI 工作流 `.github/workflows/approval-e2e.yml`

## 7. 无法证实/快照外内容

- Hub / HubCenter 的 HTTP API 细节：快照仅有文档标题提及（LLM 调度、Credits 定价、邀请奖励），无端点级证据，不做推测。
- MaClawDataSrv 的具体 API：`docs/README.md` 提到数据集/业务动作/视图/审批等产品设计，但快照未含端点清单。
- AG-UI 事件协议：仅知存在该协议及右侧 Task Panel 设计，具体事件 schema 快照未含。
- `/api/llm/` 路径在超时运维文档中被提及（600 秒超时），但无更多端点证据。