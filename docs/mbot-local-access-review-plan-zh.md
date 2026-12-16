# MBot 本地访问能力 Review 与改进计划（2026-12-16）

## 1. 范围

- 本地桥内核：`corelib/localrelay`（协议、策略、审批、Broker、ConnDialer、fetch、lan_copy）
- MBot 工具侧：`MaClawSrv/desktop_local_relay.go`、`MaClawSrv/desktop_local_task.go`
- Hub 中继：`hub/internal/httpapi/local_relay_handler.go`
- 本机 GUI：`guiapp/bot_local_relay.go`、`guiapp/bot_local_relay_cloud.go`、`guiapp/bot_local_relay_acp.go`、`guiapp/bot_local_relay_hostkey.go`、`guiapp/desktop_bot_capabilities.go`
- 前端：`guiapp/frontend/src/components/bots/BotLocalAccess*.tsx`、`botLocalAccess.ts`

## 2. 总体结论

链路是完整的：MaClaw GUI 主动向 Hub 建出站 WebSocket → Hub 用 yamux 多路复用 → 请求落到本机 GUI 执行并做权限判断。权限模型分三层：总开关 `FilesEnabled`/`NetworkEnabled` → 调用方三态（`ask`/`full`/`denied`，按 `files`/`network` 分桶）→ 共享白名单（目录 `Roots`、主机 `NetAllow`）。默认 `ask` + 默认根目录只读、`~/MaClaw/<bot>` 可写，方向正确。

七轮 Review 共确认并修复 38 个可复现问题（3.1–3.38），原第 4 节待改进项已在第五轮全部落地。

## 3. 已实现

### 3.1 中继升级请求头注入（安全，P1）

- 问题：SOCKS5 客户端在握手请求里给出的域名会作为 `X-Relay-Target` 拼进升级 HTTP 请求头，`socks5Target`/`ConnDialer.open` 未校验 CR/LF 等控制字符，恶意本地客户端可注入额外请求头。
- 修复：`corelib/localrelay/client.go` 的 `open()` 拒绝含换行的 token 与非法 `host:port` 目标；新增 `validRelayHost`/`validRelayTarget`；`socks5Target` 拒绝含控制字符或空格的主机名。
- 测试：`TestSocks5TargetRejectsAHostThatWouldInjectAHeader`、`TestConnDialerRejectsATargetOrTokenWithLineBreaks`（`corelib/localrelay/relay_hardening_test.go`）。

### 3.2 close 授权作用域越界（授权，P1）

- 问题：`Broker.List` 按 `botID` 过滤，但 `serveLocalRelayOp` 的 `close` 走 `Broker.Revoke(key, id)` 只校验 owner。同账号的另一个 MBot 或云端 Agent 只要拿到 grant id，就能关闭别人的隧道/授权。
- 修复：新增 `Broker.RevokeForBot(key, botID, id)`（`corelib/localrelay/broker.go`），`close` 改用它（`hub/internal/httpapi/local_relay_handler.go`）。owner 侧 SSH 面板仍用 `Revoke`（owner 级操作）。
- 测试：`TestRevokeForBotLeavesAnotherBotsGrantAlone`；`TestLocalRelayCloseIsScopedToTheCallingBot`（`hub/internal/httpapi/local_relay_handler_test.go`）。

### 3.3 「始终允许」写入不会升级已有只读根（功能，P2）

- 问题：默认根 `Downloads`/`Desktop`/`Documents` 是只读。用户对写入询问选择「始终允许」后，`rememberLocalRelayApproval` 因路径已在 `Roots` 中而跳过追加，共享白名单没有获得写权限；只有当前 bot 的 `Approved` key 生效，其他调用方仍会再问，设置页也仍显示只读。
- 修复：`guiapp/bot_local_relay.go` 的 `rememberLocalRelayApproval` 命中同路径根时把 `Write` 提升为 `true`（只升不降，后续只读回答不会降级）。
- 测试：`TestRememberLocalRelayApprovalUpgradesAReadOnlyRootForWrites`（`guiapp/bot_local_relay_cloud_test.go`）。

### 3.4 弹窗释放串调用方（授权/UX，P1）

- 问题：`SaveBotLocalAccess` 在 MBot 切到 full 时调用 `settleLocalRelayPrompts(AnswerOnce)`，给**所有** pending 问题按「允许本次」回答，包括 cloud-agent 的待答问题以及尚未切到 full 的另一资源类别（例如 network 仍是 ask 时）。
- 修复：改为 `settleLocalRelayPromptsFor(s, caller)`（`guiapp/bot_local_relay.go`）：只释放该调用方的问题，并按 `kind` 区分 files/network；`full` → once（`approve` 会重读设置放行），`denied` → deny 立即撤下，`ask` → 保持等待。`SaveBotLocalAccess` 与 `SaveCloudAgentLocalAccess`（`guiapp/bot_local_relay_cloud.go`）均接入。
- 测试：`TestSettleLocalRelayPromptsForReleasesTheCallersQuestion`、`TestSettleLocalRelayPromptsForLeavesOtherCallersAlone`、`TestSettleLocalRelayPromptsForDeniesWhenTurnedOff`（`guiapp/bot_local_relay_prompt_test.go`）。

### 3.5 第三方 MCP 服务调用无确认（授权，P1）

- 问题：`OpMCP` 在 `handle` 中只检查 files 是否 denied，随后直接执行；GUI 侧仅以 `FilesEnabled || NetworkEnabled` + MCP host 开关做门。默认 ask 下，MBot/云端 Agent 可调用本机已配置的第三方 stdio MCP 服务器（可执行本地命令）而无需确认。
- 修复：`corelib/localrelay/agent.go` 的 `mcp()` 对非内置任务服务（server 不是 `maclaw` / `maclaw-gui`）走 `approve`：参数 kind=files、class=`mcp:<server>`。full 跳过，ask 首次弹窗（once 会话内复用，always 写入 `Approved`），denied 在 `handle` 直接拒绝；内置 maclaw 仍由 GUI 的 MCP host 开关与知识库只读豁免控制。`Prompt.Kind` 新增 `mcp`。前端 `BotLocalAccessPrompt.tsx` 增加 MCP 请求文案，`botLocalAccess.ts` 类型补充；托盘 `localRelayPromptLine`（`guiapp/bot_local_relay.go`）增加 mcp 文案。
- 测试：`TestThirdPartyMCPAsksAndBuiltinDoesNot`、`TestThirdPartyMCPDeniedAndFull`（`corelib/localrelay/policy_hardening_test.go`）；前端 `BotLocalAccessPrompt.test.tsx` 新增 MCP 描述用例。
- 说明：MCP 的「始终允许」目前按调用方+bot 记忆在 `Approved` 中，未进入共享白名单。

### 3.6 lan_copy SSH 主机密钥 TOFU（安全，P1）

- 问题：未传 `host_key_fingerprint` 时 `lanHostKeyCallback` 直接返回 `ssh.InsecureIgnoreHostKey()`，不校验主机密钥。
- 修复：`corelib/localrelay/agent.go` 新增可选 `HostKey func(host string, key ssh.PublicKey) error`；`lanHostKeyCallback` 改为方法（`lan_copy.go`）：显式 `host_key_fingerprint` 精确校验优先，其次调用 `HostKey(host:port, key)`，返回错误则握手拒绝；未安装回调（旧嵌入/测试）保持原行为。
- guiapp 新增 `guiapp/bot_local_relay_hostkey.go`：在数据目录 `bot_local_access_hostkeys.json` 按 `host:port` 固化 SHA256 指纹（host 大小写归一、原子写、互斥锁），首次记录，后续密钥不同即拒绝并提示删除对应条目；`startLocalRelay` 注入 `HostKey: rememberLocalRelayHostKey`。
- 测试：`TestLanCopyHostKeyHookIsAskedAndCanRefuse`、`TestRememberLocalRelayHostKeyPinsFirstKeyAndRefusesAChange`。
- 遗留：本地写入批准仍晚于远程 `scp -f` 启动（保留“先探测大小、超限不问写入”的既有契约），见第 4 节。

### 3.7 授权键按调用方隔离（授权，P2）

- 问题：授权键为 `botID + "|" + class`，不含 caller；MBot 与云端 Agent id 碰撞时会共享授权。
- 修复：`corelib/localrelay/agent.go` 新增 `approvalKey(caller, botID, class)`，格式 `caller|botID|class`；`legacyApprovalKey` 让旧格式键只对 MBot 继续生效（云端 Agent 旧键安全地重新询问一次）；更新 `TestRelayAlwaysIsRemembered` 的新键前缀断言。
- 测试：`TestApprovalKeysAreScopedToTheCaller`。

### 3.8 writeFolder 符号链接越界创建（安全，P2）

- 问题：`writeFolder` 在 `CheckPath` 之前对 bot 目录 `MkdirAll`；若目录下已有指向外部的 symlink/junction，可能先在外部创建目录再被策略拒绝。
- 修复：`agent.go` 新增 `mayCreateBotFolder`：找到包含目标的可写根；根尚不存在时视为安全（其下不可能有链接）；根已存在时要求目标最深已存在祖先经 `EvalSymlinks` 后仍位于解析后的根内。不满足时不创建，交由 `CheckPath` 返回 NotFound 或进入正常审批。
- 测试：`TestWriteFolderDoesNotCreateOutsideThroughSymlink`（平台不支持符号链接时跳过）。

### 3.9 denied 调用方的文件夹信息与 full 提示（信息暴露/一致性，P2）

- 问题：`OpPing` 的 summary 对 files=denied 的调用方仍返回 `Roots`/`BotFolder`；`localRelayList` 用 legacy `Summary.Permission` 判断 full，而非调用方的 `FilePermission`。
- 修复：`agent.go` 的 `summary` 对 files=denied 调用方不返回文件夹信息；`MaClawSrv/desktop_local_relay.go` 的 `localRelayList` 优先用 `Summary.FilePermission` 判断 full，为空时回退 legacy `Permission`。
- 测试：`TestPingHidesRootsFromADeniedCaller`、`TestLocalRelayListFullAccessDoesNotMarkFoldersReadOnly`。

### 3.10 写审批 Prompt 漏传 Folder，导致「始终允许」把文件路径写入根（授权/白名单，P1）

- 问题：`fetch` 与 `lan_copy` 的写审批 `Prompt` 只带 `Target`（含文件名的完整路径），没有 `Folder`；`whitelistFor` 在 `Folder` 为空时回退到 `Target`，于是「始终允许」会把**文件路径**当成根目录追加进共享白名单 `Roots`，同目录其他文件仍会再问，root 语义也变成指向文件。
- 修复：`corelib/localrelay/fetch.go`、`corelib/localrelay/lan_copy.go` 的写审批 Prompt 补充 `Folder: d.Resolved`，与 `read`/`write` 保持一致。
- 测试：`TestFetchAlwaysAllowWhitelistsTheDestinationFolder`、`TestLanCopyAlwaysAllowWhitelistsTheDestinationFolder`（`corelib/localrelay/approval_folder_test.go`）。

### 3.11 Pipe 双向计数数据竞态（并发，P2）

- 问题：`Pipe` 在两个 goroutine 中直接写 `ab`/`ba`，主流程在第二个方向等待 30s 超时后立即读取返回，与仍在收尾的 `io.Copy` 形成数据竞态，计数可能不准确。
- 修复：计数改为 `sync/atomic.Int64`，各方向完成时 `Store`、返回时 `Load`；半关闭与超时等待行为不变。
- 测试：`TestPipeCountsBothDirections`。

### 3.12 localRelayStatus 未体现调用方 denied（功能/一致性，P2）

- 问题：`MaClawSrv/desktop_local_relay.go` 的 `localRelayStatus` 只读 legacy `Summary.Permission`。MBot 被设为 denied 时 legacy 字段是 `ask`，状态结果仍输出 `Files: on` / `Allowed folders` 与 `Network relay: on`，引导 bot 继续重试；反过来 legacy `full` 也会覆盖调用方自己的 `ask` 而误报全权。
- 修复：新增 `localRelayCallerMode(mode, legacy)`，优先 `FilePermission`/`NetworkPermission`，缺失时才回退 legacy `Permission`；denied 分支明确说明被本机拒绝且不要重试；`localRelayList` 复用同一判定。
- 测试：`TestLocalRelayStatusReportsDeniedCallerInsteadOfEmptyFolders`、`TestLocalRelayStatusPrefersTheCallersOwnPermission`（`MaClawSrv/desktop_local_relay_test.go`）。

### 3.13 旧版设置对话框保存会把 MBot denied 降级为 ask（授权，P1）

- 问题：legacy `Permission` 字段没有 denied 拼写，持久化时 denied 写成 `ask`。旧版对话框加载后原样保存（改目录、改上限甚至未改权限）会回传 `permission: "ask"`，`applyLegacyPermission` 直接覆盖 MBot 桶，把 denied 静默放宽为 ask。
- 修复：新增 `foldLegacyPermissionForSave(cur, in)`（`guiapp/bot_local_relay.go`）：仅当传入 legacy permission 与已存储 legacy permission 不同（或当前 MBot 不是 denied）时才应用；否则保留原 MBot 桶的 files/network 值。`SaveBotLocalAccess` 在锁内读取当前设置后调用它；真实修改仍生效（denied→full、full→ask）。
- 测试：`TestLegacySaveKeepsTheMBotDeniedBucket`（`guiapp/bot_local_relay_legacy_test.go`）。

### 3.14 lan_copy 先校验本地目标再接触网络（优化/体验，P2）

- 问题：`lanCopy` 先做网络审批、建立 SSH 并启动 `scp -f`，之后才用 `writeFolder`/`CheckPath` 校验本地目标；目标目录不存在或不是目录时，用户已被询问、远端命令也已执行。
- 修复：把 `writeFolder`、`CheckPath(AccessWrite)` 与目录校验前移到 `CheckNet` 与网络审批之前；保留「先取得远端文件大小、超限不询问写入」的既有顺序与测试契约。
- 测试：`TestLanCopyRefusesABadLocalDestinationBeforeAskingOrDialing`。

### 3.15 第三方 MCP「始终允许」未进入共享白名单（授权/白名单，P2）

- 问题：3.5 引入的第三方 MCP 审批把「始终允许」只按 `caller|bot|class` 记入 `Approved`；同机其他调用方（另一个 MBot 或云端 Agent）使用同一 MCP 服务器仍要各自确认，与目录/主机「一次允许、共享生效」的模型不一致。
- 修复：`corelib/localrelay/policy.go` 的 `Settings` 新增 `MCPAllow []string`（`mcp_allow`，`Normalize` 去重、大小写不敏感比较）与 `WhitelistEntry.MCP`，新增 `Settings.MCPAllowed(server)`；`agent.go` 的 `whitelistFor` 为 `mcp:<server>` 产出 `MCP` 条目，`whitelistHit(class, s)` 命中共享 MCP 列表时不再询问（锁内 fresh 复查同样生效）；caller 为 denied 仍在 `handle` 先被拒绝。`guiapp/bot_local_relay.go` 的 `rememberLocalRelayApproval` 持久化 `MCPAllow`，`cloneLocalRelaySettings` 克隆该字段；新增 `foldMCPAllowForSave`：旧版设置负载不带 `mcp_allow` 时保留现有列表，设置页「全部清除」（`approved` 为空）时一并清空 MCP 允许列表，显式传入 `mcp_allow` 仍以负载为准。前端 `botLocalAccess.ts` 补充可选字段类型。
- 测试：`TestAlwaysAllowThirdPartyMCPJoinsTheSharedWhitelist`（`corelib/localrelay/approval_folder_test.go`）、`TestRememberLocalRelayApprovalSharesAnAllowedMCPServer`、`TestSaveKeepsTheSharedMCPListUnlessThePersonForgetsIt`（`guiapp/bot_local_relay_cloud_test.go`）。

### 3.16 知识库只读豁免未受文件访问总开关约束（授权，P2）

- 问题：`localRelayMCPHost` 在 MCP 任务服务关闭时对 `knowledge_search` / `data_ontology_*` 放行（只读、沿用文件访问的同意信封），但只判断了工具名，没有检查 `FilesEnabled`；用户关掉「本机文件」且 MCP 服务也关闭时，知识库仍对云端可达。
- 修复：`guiapp/desktop_bot_capabilities.go` 在 MCP 服务关闭分支中要求 `loadLocalRelaySettings().FilesEnabled`，否则返回新错误 `errLocalRelayKnowledgeReadOff`（提示知识库搜索随文件访问开关关闭，不会自动开端口或启动 MCP 服务）；MCP 服务开启时的行为不变，任务类工具仍由 MCP 服务开关控制。
- 测试：`TestLocalKnowledgeReadClosesWithFileAccess`（`guiapp/desktop_bot_local_mcp_test.go`）；并把两个已有用例改为使用 `withLocalRelayDataDir` 隔离设置文件、将旧断言收窄为“未被 MCP/文件开关拒绝”。

### 3.17 Hub 关闭租户时未归一化默认租户（一致性，P3）

- 问题：中继链接/授权键由 `localRelayKey` 用 `store.NormalizeTenantID`（空租户归一为 `default`），但 `StopTenantConnections` 直接调用 `localRelay.CloseTenant(tenantID)`，用原始空串前缀匹配不到默认租户的链接与 grant。
- 修复：`hub/internal/httpapi/tenant_connection_stop.go` 关闭中继时改传 `store.NormalizeTenantID(tenantID)`。
- 测试：`TestStopTenantConnectionsClosesTheDefaultTenantsRelayGrants`（`hub/internal/httpapi/tenant_connection_stop_test.go`）。
### 3.18 lan_copy 先探测大小并先取得写入批准，再启动远端传输（安全/体验，P1）

- 问题：3.14 把本地目标校验前移，但写入批准仍在 `scp -f` 启动之后：用户拒绝写入时远端传输命令已经执行。
- 修复：`corelib/localrelay/lan_copy.go` 新增 `probeLanFileSize`（独立 SSH 会话执行固定命令 `wc -c < <quoted path>`）。顺序改为：本地目标校验 → `CheckNet` + 网络批准 → 预探测大小（超 `MaxBytes` 直接返回 `too_large`，不弹写入批准）→ 写入批准（提示真实大小）→ `startLanPull`（scp，cat 回退）→ 再检查大小防变更 → 创建文件并复制。远端传输命令只在写入批准后启动。
- 测试：更新 `TestLanCopyThroughGUI`、`TestLanCopyCatFallback` 的命令序列断言；新增 `TestLanCopyWriteRefusalNeverStartsTheTransferCommand`（拒绝写入时仅有 `wc -c <`，无 scp/cat，无本地文件）；`TestLanCopySizeCapBeforeWriteApproval` 保持仅 1 次网络提示且不询问写入。

### 3.19 独立 reach_check 探测不触发授权弹窗（授权/体验，P2）

- 问题：`find_host` 复用真实 `OpDial`，ask 档会为每台在线电脑弹授权并建立主机会话连接。
- 修复：`protocol.go` 新增 `OpReachCheck`；`agent.go` 的 `reachCheck` 只做 `CheckNet` + TCP 拨号（成功即关闭）并返回 `addr`，不调用 `approve`；caller 为 denied 或 `NetworkEnabled=false` 仍在 `handle` 拒绝。Hub `reach_check` 改用 `OpReachCheck`，遇到旧 GUI 返回 `invalid/unknown request` 时回退 `OpDial` 保持兼容。
- 测试：`TestReachCheckDoesNotAskThePerson`（corelib，含 denied、网络关闭、拨号失败）；`TestLocalRelayReachCheckAndTextOps`（Hub，验证无弹窗及三态路径）。

### 3.20 本地访问设置页 MBot 三态（files/network，含 denied）（授权/一致性，P2）

- 问题：MBot 设置页仍是 legacy 单权限 ask/full，无 denied，文件与网络共用一档；保存合并逻辑在未改动时也可能覆盖三态桶。
- 修复：`guiapp/bot_local_relay.go` 重写 `foldLegacyPermissionForSave`：负载中的 `callers.mbot` 与当前值不同时视为显式三态编辑并优先；否则仅当 legacy `permission` 相对当前值真实变化时应用（旧对话框 full↔ask 仍可用）；否则保留当前 MBot 桶（含 denied），其他调用方桶保持不变；`permission` 继续双写兼容旧 GUI。前端设置对话框改为 files 与 network 两套 ask/full/denied 单选组，保存时写入 `callers.mbot` 与派生的 `permission`。
- 测试：`TestMBotThreeStateBucketEditAndLegacyFold`（guiapp）；`BotLocalAccessSettingsDialog.test.tsx` 重写为 6 个用例覆盖默认 ask、双 full、denied+其他调用方保留、MCP 移除、清空与凭据。

### 3.21 设置缓存改为内容哈希（可靠性，P2）

- 问题：`loadLocalRelaySettingsLocked` 只用 size+mtime 判定外部改写，同尺寸同时间戳写入会漏读。
- 修复：`guiapp/bot_local_relay.go` 改为每次读取文件后以 SHA-256 内容哈希比对缓存，变化才重新解析并缓存；`saveLocalRelaySettingsLocked` 写后以写入字节哈希更新缓存，缺失文件缓存保留。
- 测试：`TestLocalRelaySettingsCacheSeesSameSizeSameMtimeRewrite`；既有 `TestLocalRelaySettingsCacheIgnoresCallerEditsAndSeesAnExternalRewrite` 继续通过。

### 3.22 MCP 允许列表设置页展示与逐项移除（功能，P3）

- 问题：`mcp_allow` 已进入共享白名单，但设置页只能在「全部清除」时一起清空。
- 修复：`BotLocalAccessSettingsDialog.tsx` 展示已允许的 MCP 服务器（chip 列表）与逐项移除按钮，保存时携带 `mcp_allow`；「全部清除」同时清空 `approved` 与 `mcp_allow`。
- 测试：`BotLocalAccessSettingsDialog.test.tsx` 的移除单服务器与全部清除用例。

### 3.23 Hub 重启后授权/隧道失效提示（体验，P3）

- 问题：Hub 内存 grants 在重启后丢失；`ConnDialer` 已有自动重铸，但工具结果未明确提示重新打开隧道。
- 修复：`ConnDialer` 的自动重铸由既有 `TestConnDialerRemintsAnExpiredGrantAndConnectsAgain`、`TestTheProxyRemintsAnExpiredGrant` 覆盖；`MaClawSrv/desktop_local_relay.go` 对 `CodeExpired` 追加“re-open it with action=tunnel_open or action=socks_open”提示；`maclaw_relay.py` 在授权过期时写入 `code=expired` 与重开说明。
- 测试：`TestLocalRelayExpiredGrantTellsToReopen`（MaClawSrv）。说明：Python helper 的 POSIX 集成 rig 在 Windows 下按既有原因跳过，未在本机运行。

### 3.24 统一本地访问审计（可观测性，P3）

- 问题：缺统一的本机/Hub 本地访问审计。
- 修复：`corelib/localrelay/agent.go` 新增 `AuditEvent` 与 `Agent.Audit` 钩子，`ServeStream` 在请求结束后上报操作、调用方、bot、目标路径/主机、结果码、耗时与截断错误，不含 Password/PrivateKey/Args/Text。`guiapp/bot_local_access_audit.go` 写本机 JSONL（0600、原子写、保留最近 500 条）；`BotLocalAccessState` 增加 `audit`（最近 50 条）并在设置对话框展示；Hub `serveLocalRelayOp` 输出 `[local-relay-audit]` 日志行（不含请求体与凭据）。
- 测试：`TestAuditEventRecordsRequestWithoutSecrets`（corelib）、`TestLocalRelayAuditRecordsAndTrims`（guiapp）、前端审计展示用例。

### 3.25 lan_copy 使用本机保存的 SSH 凭据引用（安全，P3）

- 问题：`lan_copy` 的密码/私钥原先随请求体经 Hub 转发。
- 修复：`protocol.go` 增加 `Request.Credential`；`agent.go` 增加 `Agent.Credential` 钩子与 `SSHCredential`，`lanCopy` 按名称解析本机保存的登录（明文 password/private_key 兼容保留）。`guiapp/bot_local_access_credentials.go` 以 0600 原子写保存本机 `bot_local_access_credentials.json`，提供保存/删除/按名解析与只含名称/用户的视图；`startLocalRelay` 注入解析钩子；新增 Wails 方法 `SaveBotLocalAccessCredential`/`DeleteBotLocalAccessCredential` 与设置页凭据增删 UI。Hub 转发 `credential` 字段；MaClawSrv `local_computer` 工具新增 `credential` 参数（与 password/private_key 互斥），仅发送凭据名称。
- 测试：`TestLanCopyUsesASavedCredentialReference`（corelib）、`TestLocalRelayCredentialsStayOnComputerAndResolveByName`（guiapp）、`TestLocalRelayLANCopyUsesSavedCredentialName`（MaClawSrv）、前端凭据增删用例。

### 3.26 受控小文本 read_text / write_text（功能，P3）

- 问题：文件能力只有整文件 upload/download，小文本读写交互成本高。
- 修复：`protocol.go` 新增 `OpReadText`/`OpWriteText`、`MaxTextBytes=256KB`、`Request.Text`；`agent.go` 实现 `readText`（CheckPath 读权限、regular file、UTF-8 校验、大小上限、沿用 read 审批）与 `writeText`（writeFolder/CheckPath 写权限、`SafeName`、大小上限、沿用 write 审批、`CreateUnique` 不覆盖、失败删除半成品）。Hub 新增 `read_text`/`write_text` 路由并将请求体上限提高到 2 MB 以容纳 JSON 转义；MaClawSrv 新增两个 action、schema `text` 参数与工具说明（大文件仍用 upload/download）。
- 测试：`TestReadTextAndWriteTextUseTheFilePolicy`（corelib）、`TestLocalRelayReachCheckAndTextOps`（Hub）、`TestLocalRelayReadWriteTextRoutes` 与 schema 用例（MaClawSrv）。

### 3.27 256 KB 文本最坏 JSON 转义超出 1 MB 行上限（协议，P1）

- 问题：`MaxLine = 1 MB` 而 `MaxTextBytes = 256 KB`；控制字符按 JSON 转义为 6 字节 `\u00XX`，256 KB 最坏约 1.57 MB，`WriteLine` 会报 `header line is too long`，`read_text`/`write_text` 在最坏内容下无法完成。
- 修复：`corelib/localrelay/protocol.go` 将 `MaxLine` 提高到 `2 << 20`；同时修正 `fitMCPText`：`mcpTextAlwaysFits` 随 `MaxLine` 增大后会越过 200000 字节的优先截断阈值，改为只在 `len(text) <= prefer` 时才走“总能放下”的快速放行，避免超过 200 KB 的 MCP 结果不再截断。
- 测试：`TestWorstCaseJSONEscapingFitsTheRelayLine`（Response/Request 塞满 256 KB 控制字符仍可写行）、更新 `TestFitMCPTextStaysInsideTheRelayLine`。

### 3.28 审计错误字段未脱敏（安全，P1）

- 问题：`ServeStream` 把 `err.Error()` 截断后直接写审计；MCP 工具错误可能回显 `req.Args`（例如 SSH 密码），请求级 Password/PrivateKey/KeyPassphrase 也可能随错误进入本机 JSONL 与设置页。
- 修复：`corelib/localrelay/agent.go` 的 `auditErrorText(req, err)` 先用 `RedactSecret` 对 Password/PrivateKey/KeyPassphrase 与 `Args` 内所有字符串值（递归数组/对象；非 JSON 则整体）脱敏，再折叠空白并截断 240 字符；新增 `collectAuditStrings` 递归收集。
- 测试：`TestAuditErrorRedactsSecretsEchoedByATool`（嵌套 Args 回显、请求级密钥、含 JSON 转义字符的密文）。

### 3.29 Hub 审计日志缺少操作目标（可观测性，P3）

- 问题：`[local-relay-audit]` 只有 op/caller/bot/machine/code/ms，无法看出访问了哪个路径、主机或工具。
- 修复：`hub/internal/httpapi/local_relay_handler.go` 的 `serveLocalRelayOp` defer 增加 `path=%q host=%q port=%d server=%q tool=%q`（`path` 为空时回退 `remote_path`）；仍不记录请求体、凭据、password、args、text。
- 测试：由既有 Hub `TestLocalRelay*` 用例覆盖该 defer 路径（未新增日志捕获测试）。

### 3.30 过期提示对所有 op 都建议重开隧道（体验，P3）

- 问题：`localRelayCall` 对任何 `CodeExpired` 都提示 `action=tunnel_open/socks_open`，但文件/文本等 op 不涉及隧道，提示会误导模型。
- 修复：`MaClawSrv/desktop_local_relay.go` 仅对 `grant_forward`/`grant_socks` 保留重开隧道提示，其余 op 改为 `retry the action`。
- 测试：扩展 `TestLocalRelayExpiredGrantTellsToReopen`，断言非隧道 op 提示重试且不含 `tunnel_open`。

### 3.31 凭据引用未清空请求中的旧明文密钥（安全，P2）

- 问题：`credentialFor` 只在保存的凭据字段非空时覆盖；若请求同时携带旧的明文 password/private_key/key_passphrase，而保存凭据对应字段为空（例如仅密钥登录），旧明文会残留到 SSH 拨号。
- 修复：`corelib/localrelay/lan_copy.go` 解析命名凭据后无条件用保存值覆盖 `Password`/`PrivateKey`/`KeyPassphrase`，`User` 仍只在请求为空时填充。
- 测试：`TestCredentialReferenceClearsStalePlaintextSecrets`。

### 3.32 lan_copy 大小预探测混入 stderr 与目录识别（可靠性，P2）

- 问题：`probeLanFileSize` 使用 `CombinedOutput`，stderr 的警告/登录横幅会混入 `wc -c` 输出导致解析失败；远端路径是目录时只返回通用失败。
- 修复：`corelib/localrelay/lan_copy.go` 改用 `session.Stdout`/`session.Stderr` 分离捕获，仅解析 stdout；识别 stderr 中的 `is a directory` 返回 `CodeInvalid`（`folder, not a file`），其余保持 not_found/failed 分类。
- 测试：`TestLanCopyProbeKeepsStderrOutOfTheSize`、`TestLanCopyProbeReportsADirectoryAsInvalid`。

### 3.33 read_text 无上限读取（可靠性，P1）

- 问题：`readText` 先 `os.Stat` 再 `os.ReadFile`，审批等待期间文件被替换或增长后会整文件读入内存，绕开 256 KB 小文本上限。
- 修复：`corelib/localrelay/agent.go` 改为先打开文件，再用同一句柄 `f.Stat()` 校验普通文件与大小，并通过 `io.LimitReader(f, MaxTextBytes+1)` 有界读取；超过上限返回 `too_large`。
- 测试：新增 `TestReadTextAcceptsExactlyTheLimit`（恰好 256 KB 可读）；既有超限、二进制与非 UTF-8 用例继续通过。

### 3.34 审计与 Hub 日志字段未限长、未转义（可靠性/安全，P2）

- 问题：`AuditEvent` 的 Path/Host/Server/Tool 等字段直接记录请求原值，超长路径（可达 MB 级）会让本机审计 JSONL 膨胀，且每记录一次都重写整个文件；Hub `[local-relay-audit]` 日志的 op/caller/bot/machine 也未转义，换行可伪造日志行、超长字段可撑大日志。
- 修复：`agent.go` 新增 `clipAuditField`，写入审计事件前按字段上限（Op 64、Bot/Run/Server/Tool 128、Host 256、Path 512 rune）截断并加省略号；Hub 新增 `clipRelayAuditField`，审计日志所有字符串字段改为 `%q` 并截断。
- 测试：新增 `TestAuditEventBoundsOversizedTargets`；Hub 既有 `TestLocalRelay*` 覆盖该 defer 路径。

### 3.35 本地诊断日志未按请求密钥脱敏（安全，P1）

- 问题：3.28 只对被审计的 `Error` 脱敏；同一错误仍原样交给 `botlog.Write`，MaClawSrv 的 `[local-relay] run=... err=%v` 也直接打印错误。MCP 工具错误回显非关键字参数值时，SSH 密码等仍会进入本地日志文件。
- 修复：`agent.go` 抽出 `redactRequestError`，对 Password/PrivateKey/KeyPassphrase 与 Args JSON 字符串递归调用 `RedactSecret`；`ServeStream` 的 botlog 与审计共用脱敏结果。MaClawSrv 新增 `localRelayLogError`，对 password/private_key/key_passphrase 与 args JSON 字符串脱敏后再写运行日志。
- 测试：新增 `TestBotlogErrorRedactsSecretsEchoedByATool`（corelib，读取临时 botlog 文件断言无密钥）、`TestLocalRelayLogErrorRedactsToolArguments`（MaClawSrv）。

### 3.36 write_text 超大文本在入口提前拒绝（体验/可靠性，P2）

- 问题：MaClawSrv 与 Hub 在转发前不检查 `text` 大小；超大或转义后超限的文本可能先被 Hub 的 2 MB 请求体拒绝（泛化为 invalid relay request），或让下游写的协议行超限，而不是给出明确的 256 KB 上限错误。
- 修复：MaClawSrv `localRelayWriteText` 与 Hub `serveLocalRelayOp` 的 `write_text` 分支先检查 `len(text) > MaxTextBytes`，直接返回 `too_large` 及可读说明；GUI 仍保留最终校验。
- 测试：扩展 `TestLocalRelayReadWriteTextRoutes` 与 Hub 的 `TestLocalRelayReachCheckAndTextOps`，断言超限文本返回 `too_large` 且不再发起中转请求。

### 3.37 本地访问文件原子写遗留临时文件（安全/可靠性，P2）

- 问题：设置、审计、SSH 凭据与主机密钥文件都写入固定 `<file>.tmp` 后重命名；写或重命名失败时临时文件留在数据目录，其中凭据临时文件含明文 SSH 密码/私钥。
- 修复：`guiapp/bot_local_relay.go` 新增 `writeLocalRelayFileAtomic`：同目录 `os.CreateTemp` 唯一临时文件、显式 chmod 0600、Sync 后重命名，任一步失败都会删除临时文件；设置、审计、凭据与主机密钥四处统一改用该 helper。
- 测试：新增 `TestLocalRelayAtomicWritesLeaveNoTempFiles`（三种写入后目录无 `.tmp` 且凭据仍可解析）。

### 3.38 仅剩 MCP 允许项时设置页没有“全部清除”按钮（体验，P3）

- 问题：设置对话框只在 `approved` 非空时显示“全部清除”，当授权列表已清空但 `mcp_allow` 仍有条目时只能逐项移除。
- 修复：`BotLocalAccessSettingsDialog.tsx` 改为 `approved` 或 `mcp_allow` 任一非空即显示清除按钮；`approved` 为空时不再渲染“已记住 0 条”文案。
- 测试：`BotLocalAccessSettingsDialog.test.tsx` 新增“仅剩 MCP 允许项也可全部清除”用例。

## 4. 原待改进项（已全部落地）

第五轮把原 9 项（1 个 P1、3 个 P2、5 个 P3）全部实现并补测试：

| 优先级 | 原问题 | 落地条目 |
| --- | --- | --- |
| P1 | `lan_copy` 写入批准晚于远端 `scp -f` 启动 | 3.18：先 `wc -c` 预探测并拒绝超限，再写入批准，后启动传输命令 |
| P2 | `find_host` 复用 `OpDial` 会弹授权 | 3.19：独立 `reach_check` op，不弹授权；旧 GUI 回退 `OpDial` |
| P2 | MBot 设置页缺少 files/network 三态与 denied | 3.20：前端双三态控件 + 后端 `foldLegacyPermissionForSave` 合并规则 |
| P2 | 设置缓存只看 size+mtime | 3.21：SHA-256 内容哈希缓存 |
| P3 | MCP 允许列表无展示/移除入口 | 3.22：设置页 chip 列表 + 逐项移除，清除时一并清空 |
| P3 | Hub 重启后隧道失效提示/helper 说明不足 | 3.23：工具与 helper 明确提示 `tunnel_open`/`socks_open` 重开；ConnDialer 重铸已有测试 |
| P3 | 缺统一本地访问审计 | 3.24：`Agent.Audit` + 本机 JSONL/设置页列表 + Hub `[local-relay-audit]` 日志 |
| P3 | `lan_copy` SSH 密钥明文跨 Hub | 3.25：本机凭据库按名称引用 + 设置页凭据管理 + Hub/MaClawSrv `credential` 参数 |
| P3 | 缺受控小文本读写 | 3.26：`read_text`/`write_text`（256 KB、UTF-8、不覆盖、沿用审批） |

## 5. 分阶段实施计划

1. **已完成（前四轮，3.1–3.17）**：中继目标校验、close 作用域、只读根写升级、弹窗释放按调用方隔离、caller 化授权键、MCP 服务器授权、`lan_copy` 主机密钥 TOFU、`writeFolder` 链接越界、denied summary 裁剪与 full 提示；写审批目录白名单、Pipe 原子计数、status denied 判定、旧对话框不降级 denied、`lan_copy` 目标预校验；MCP 共享白名单、知识库只读随文件总开关关闭、Hub 关闭租户键归一化。
2. **已完成（第五轮，3.18–3.26）**：`lan_copy` 预探测与写审批顺序、独立 `reach_check`、MBot 三态设置 UI 与保存合并、内容哈希缓存、MCP 允许列表设置页、Hub 重启失效提示、统一审计、SSH 凭据本机引用、受控 `read_text`/`write_text`。
3. **已完成（第六轮，3.27–3.32）**：2 MB 协议行上限与 MCP 截断阈值、审计错误脱敏、Hub 审计目标字段、过期提示按 op 区分、凭据引用清空旧明文密钥、`lan_copy` 预探测 stderr 分离与目录识别。
4. **已完成（第七轮，3.33–3.38）**：`read_text` 有界读取、审计与 Hub 日志限长转义、botlog/MaClawSrv 运行日志按请求密钥脱敏、`write_text` 入库前大小预检、本地访问文件原子写清理临时文件、设置页仅剩 MCP 允许项时的全部清除入口。
5. **后续可选观察点**：Python helper 的 POSIX 集成 rig 在 Windows 单测中按既有原因跳过，建议在 Linux 容器环境补一次真实 Hub 重启后的 helper 过期重开演练；其余原计划项全部完成。

## 6. 验证记录

- `go test ./corelib/localrelay/ -count=1`：通过（含 `relay_hardening_test.go`、`policy_hardening_test.go`、`approval_folder_test.go` 全部用例）
- `go test ./hub/internal/httpapi/ -run "TestLocalRelay" -count=1`：通过
- `go test ./MaClawSrv -run "TestLocalRelay" -count=1`：通过（含本轮新增 2 个 status 用例）
- `go test ./guiapp/ -run "TestLegacySaveKeepsTheMBotDeniedBucket|TestRememberLocalRelayHostKey|TestSettleLocalRelayPrompts|TestRememberLocalRelayApproval|TestSaveLocalRelaySettingsKeepsTheLegacyPermission|TestTheLegacyDialogCanGoBackToAsk|TestLocalRelaySettingsCache|TestLocalRelayRetryWait" -count=1`：通过（第一轮 10 个用例 + 本轮 1 个用例）
- `guiapp/frontend` 下 `node node_modules/vitest/vitest.mjs --run components/bots/BotLocalAccessPrompt.test.tsx`：3 个用例通过
- 第 4 轮：`go test ./corelib/localrelay/ -count=1` 通过（含 `TestAlwaysAllowThirdPartyMCPJoinsTheSharedWhitelist`）；`go test ./hub/internal/httpapi/ -run "TestStopTenantConnections|TestMobileRealtime|TestLocalRelay" -count=1` 通过（含 `TestStopTenantConnectionsClosesTheDefaultTenantsRelayGrants`）；`go test ./MaClawSrv -run "TestLocalRelay" -count=1` 通过；`go test ./guiapp -run "TestLocalKnowledgeReadClosesWithFileAccess|TestLocalKnowledgeSearchBypassesTheMCPServiceSwitch|TestLocalRelayMCPHostStaysOffUntilTheServiceIsEnabled|TestLocalRelayMCPKeepsOtherServersClosedWithoutFileAccess|TestRememberLocalRelayApprovalSharesAnAllowedMCPServer|TestSaveKeepsTheSharedMCPListUnlessThePersonForgetsIt|TestRememberLocalRelayApproval|TestLegacySaveKeepsTheMBotDeniedBucket" -count=1` 通过；`TestOntologySurfaceManagedTurnListsCheckAndAskOnly` 通过；`guiapp/frontend` 下 `node node_modules/vitest/vitest.mjs --run components/bots/BotLocalAccessPrompt.test.tsx` 3 个用例通过。
- 第 5 轮：`go test ./corelib/localrelay/ -count=1` 通过（含 `TestReachCheckDoesNotAskThePerson`、`TestReadTextAndWriteTextUseTheFilePolicy`、`TestAuditEventRecordsRequestWithoutSecrets`、`TestLanCopyWriteRefusalNeverStartsTheTransferCommand`、`TestLanCopyUsesASavedCredentialReference`）；`go test ./hub/internal/httpapi/ -run "TestLocalRelay|TestWireLocalRelay|TestStopTenantConnections" -count=1` 通过（含 `TestLocalRelayReachCheckAndTextOps`）；`go test ./MaClawSrv -run "TestLocalRelay" -count=1` 通过（含文本读写、凭据引用与过期重开提示用例）；`go test ./guiapp -run "TestMBotThreeStateBucketEditAndLegacyFold|TestLocalRelaySettingsCacheSeesSameSizeSameMtimeRewrite|TestLocalRelayAuditRecordsAndTrims|TestLocalRelayCredentialsStayOnComputerAndResolveByName|TestLegacySaveKeepsTheMBotDeniedBucket|TestTheLegacyDialogCanGoBackToAsk|TestLocalRelaySettingsCacheIgnoresCallerEditsAndSeesAnExternalRewrite|TestRememberLocalRelayApprovalSharesAnAllowedMCPServer|TestSaveKeepsTheSharedMCPListUnlessThePersonForgetsIt" -count=1` 通过；`guiapp/frontend` 下 `node node_modules/vitest/vitest.mjs --run components/bots/BotLocalAccessSettingsDialog.test.tsx` 6 个用例通过。
- 第 6 轮：`go test ./corelib/localrelay/ -count=1` 通过（含 `TestWorstCaseJSONEscapingFitsTheRelayLine`、`TestAuditErrorRedactsSecretsEchoedByATool`、`TestCredentialReferenceClearsStalePlaintextSecrets`、`TestLanCopyProbeKeepsStderrOutOfTheSize`、`TestLanCopyProbeReportsADirectoryAsInvalid`、更新后的 `TestFitMCPTextStaysInsideTheRelayLine`）；`go test ./hub/internal/httpapi/ -run "TestLocalRelay|TestWireLocalRelay|TestStopTenantConnections" -count=1` 通过；`go test ./MaClawSrv -run "TestLocalRelay" -count=1` 通过（含过期提示分 op 断言）。`go test ./guiapp -run "TestMBotThreeStateBucketEditAndLegacyFold|TestLocalRelaySettingsCacheSeesSameSizeSameMtimeRewrite|TestLocalRelayAuditRecordsAndTrims|TestLocalRelayCredentialsStayOnComputerAndResolveByName" -count=1` 通过（首次尝试被工作区其他未提交改动 `guiapp/security_firewall.go:143` 的 `mandatoryConfirmDecision` 未定义短暂阻断，并发修复后已通过，未修改他人文件）。
- 第 7 轮：`go test ./corelib/localrelay/ -count=1` 通过（含 `TestReadTextAcceptsExactlyTheLimit`、`TestAuditEventBoundsOversizedTargets`、`TestBotlogErrorRedactsSecretsEchoedByATool`）；`go test ./hub/internal/httpapi/ -run "TestLocalRelay|TestWireLocalRelay|TestStopTenantConnections" -count=1` 通过（含 write_text 超限预检）；`go test ./MaClawSrv -run "TestLocalRelay" -count=1` 通过（含 `TestLocalRelayLogErrorRedactsToolArguments` 与 write_text 超限预检）；`go test ./guiapp -run "TestLocalRelayAtomicWritesLeaveNoTempFiles|TestMBotThreeStateBucketEditAndLegacyFold|TestLocalRelayAuditRecordsAndTrims|TestLocalRelayCredentialsStayOnComputerAndResolveByName|TestRememberLocalRelayHostKey|TestLocalRelaySettingsCache" -count=1` 通过；`guiapp/frontend` 下 `node node_modules/vitest/vitest.mjs --run components/bots/BotLocalAccessSettingsDialog.test.tsx components/bots/BotLocalAccessPrompt.test.tsx` 10 个用例通过。
- 未运行：`guiapp` 全量、Hub 全量、前端全量 vitest；工作区同时存在其他未提交改动，全量结果不具代表性；Python helper 的 POSIX 集成 rig 在 Windows 下跳过。
