# MBot 本地访问能力 Review 与改进计划（2026-12-16）

## 1. 范围

- 本地桥内核：`corelib/localrelay`（协议、策略、审批、Broker、ConnDialer、fetch、lan_copy）
- MBot 工具侧：`MaClawSrv/desktop_local_relay.go`、`MaClawSrv/desktop_local_task.go`
- Hub 中继：`hub/internal/httpapi/local_relay_handler.go`
- 本机 GUI：`guiapp/bot_local_relay.go`、`guiapp/bot_local_relay_cloud.go`、`guiapp/bot_local_relay_acp.go`、`guiapp/bot_local_relay_hostkey.go`、`guiapp/desktop_bot_capabilities.go`
- 前端：`guiapp/frontend/src/components/bots/BotLocalAccess*.tsx`、`botLocalAccess.ts`

## 2. 总体结论

链路是完整的：MaClaw GUI 主动向 Hub 建出站 WebSocket → Hub 用 yamux 多路复用 → 请求落到本机 GUI 执行并做权限判断。权限模型分三层：总开关 `FilesEnabled`/`NetworkEnabled` → 调用方三态（`ask`/`full`/`denied`，按 `files`/`network` 分桶）→ 共享白名单（目录 `Roots`、主机 `NetAllow`）。默认 `ask` + 默认根目录只读、`~/MaClaw/<bot>` 可写，方向正确。

三轮 Review 共确认并修复 14 个可复现问题（3.1–3.14），其余风险按优先级列入第 4、5 节。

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

## 4. 待改进项（尚未改代码）

| 优先级 | 问题 | 位置 | 建议方案 |
| --- | --- | --- | --- |
| P1 | `lan_copy` 本地目标校验已前移（3.14），但写入批准仍在远程 `scp -f` 启动之后：用户拒绝写入时远端探测命令已执行；受“先探大小、超限不询问写入”的既有测试契约约束。 | `corelib/localrelay/lan_copy.go` | 若保留大小前置，可在 network 批准后先用 `scp` 头探大小但不创建本地文件，再弹写入批准；或对超限场景改用本地大小上限预告知，并同步调整 `TestLanCopySizeCapBeforeWriteApproval`。 |
| P2 | `find_host` 复用真实 `OpDial` 探测：ask 档会对每台在线电脑弹授权并真实建立 TCP 连接，多机并发提示且无可取消入口。 | `hub/internal/httpapi/local_relay_handler.go`（reach_check）、`MaClawSrv/desktop_local_relay.go`（localRelayFindHost） | 新增独立 `reach_check` op：只做 TCP 拨号与三态判定，不弹写入/主机会话授权（或聚合成单次确认），保持旧 GUI 向后兼容。 |
| P2 | 设置界面不统一：MBot「本地访问」仍是 legacy 单权限（ask/full，无 denied，文件与网络共用一档），cloud-agent 已是三态分资源。 | `BotLocalAccessSettingsDialog.tsx`、`guiapp/bot_local_relay.go`（applyLegacyPermission） | 前端提供 files/network 两套三态控制（含 denied），继续双写 `permission` 兼容旧 GUI；补组件测试与 `applyLegacyPermission` 的“未变更桶不覆盖”测试。 |
| P2 | 设置缓存只用 size+mtime 判定外部改写，同尺寸同时间戳可能漏读。 | `guiapp/bot_local_relay.go`（loadLocalRelaySettingsLocked） | 引入内容哈希或 fsnotify/版本号；在锁内比对。 |
| P2 | MCP 服务器批准的「始终允许」仅按调用方+bot 记忆，不进入共享白名单；其他调用方需各自确认一次。 | `corelib/localrelay/agent.go`、`guiapp/bot_local_relay.go` | 扩展 `Settings`/`WhitelistEntry` 增加 MCP 服务器白名单并纳入共享列表与设置页展示。 |
| P3 | Hub 重启会丢失内存中的 grants 与隧道；`ConnDialer` 已自动重铸，但 MBot 的 Python helper 隧道自愈未在单测中覆盖。 | `corelib/localrelay/broker.go`、`MaClawSrv/localrelay_helper/maclaw_relay.py` | 补 helper 断线重铸集成测试；工具结果明确提示隧道已失效需重开。 |
| P3 | 可观测性不足：缺统一的本地访问审计（谁、何时、哪个目录/主机、结果/拒绝/超时），只有 bot log、`bot_relay_files.json` 与 `Approved`。 | `guiapp/bot_relay_files`、Hub 中继 | 在 Hub/本机增加审计事件并在 owner 面板展示。 |
| P3 | `lan_copy` 的 SSH 密码/私钥随请求体经 Hub 转发（不落盘不记日志）。 | `hub/internal/httpapi/local_relay_handler.go`、`guiapp` | 改为引用本机保存的凭据或一次性密钥代理，避免明文跨 Hub。 |
| P3 | 文件能力只有 list/upload/download（整文件传输），没有受控的小文本 read/write/edit；小文件交互成本高。 | `MaClawSrv/desktop_local_relay.go`、`corelib/localrelay/agent.go` | 增加大小上限的 `read_text`/`write_text`（沿用同一权限/审批/不覆盖策略），在工具描述中区分用途。 |

## 5. 分阶段实施计划

1. **已完成（三轮，3.1–3.14）**：中继目标校验、close 作用域、只读根写升级、弹窗释放按调用方隔离、caller 化授权键、MCP 服务器授权、`lan_copy` 主机密钥 TOFU、`writeFolder` 链接越界、denied summary 裁剪与 full 提示；以及写审批目录白名单、Pipe 原子计数、status denied 判定、旧对话框不降级 denied、`lan_copy` 目标预校验。
2. **下一阶段（P1/P2）**：继续评估 `lan_copy` 写入批准与远端探测顺序；若确认需要，落独立 `reach_check` op；统一本地访问设置 UI（三态、文件/网络分离、denied）；设置缓存加固；MCP 共享白名单。验收：前端 vitest 组件测试 + Go 单测 + 手工走一遍 MBot 与 cloud-agent 的 ask/full/denied 场景。
3. **阶段三（P3）**：隧道自愈集成测试与提示、统一审计视图、LAN SSH 凭据引用化、受控小文本文件动作。

## 6. 验证记录

- `go test ./corelib/localrelay/ -count=1`：通过（含 `relay_hardening_test.go`、`policy_hardening_test.go`、`approval_folder_test.go` 全部用例）
- `go test ./hub/internal/httpapi/ -run "TestLocalRelay" -count=1`：通过
- `go test ./MaClawSrv -run "TestLocalRelay" -count=1`：通过（含本轮新增 2 个 status 用例）
- `go test ./guiapp/ -run "TestLegacySaveKeepsTheMBotDeniedBucket|TestRememberLocalRelayHostKey|TestSettleLocalRelayPrompts|TestRememberLocalRelayApproval|TestSaveLocalRelaySettingsKeepsTheLegacyPermission|TestTheLegacyDialogCanGoBackToAsk|TestLocalRelaySettingsCache|TestLocalRelayRetryWait" -count=1`：通过（第一轮 10 个用例 + 本轮 1 个用例）
- `guiapp/frontend` 下 `node node_modules/vitest/vitest.mjs --run components/bots/BotLocalAccessPrompt.test.tsx`：3 个用例通过
- 未运行：`guiapp` 全量、Hub 全量、前端全量 vitest；工作区同时存在其他未提交改动，全量结果不具代表性。
