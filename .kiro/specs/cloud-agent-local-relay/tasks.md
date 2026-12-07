# 实施计划：云端 Agent 本地桥

## 概述

复用 `corelib/localrelay` 这座已有的本地桥（**共享模块，不复制一份**），为云端 Agent 补齐调用方接线、三态权限与白名单、SSH 走桥，并补上重启后的恢复能力。

核心策略：桥不动，把「调用方」抽象出来——工具面共用、身份适配器可插拔、权限按调用方分桶、能力位分层、隧道状态落库。

按依赖顺序推进：先让云端 Agent 能经桥访问内网与本地文件（Phase 1），再给权限模型与 GUI（Phase 2），接上 SSH 走桥（Phase 3），然后是重启恢复（Phase 4、5），最后补可见性（Phase 6）。

## 任务

- [x] 0. Phase 0：接口冻结（决策 D13）
  - [x] 0.1 `corelib/localrelay/identity.go`：`Caller`（mbot / cloud-agent）与 `Identity` 接口（Caller / BotID / BotName）
  - [x] 0.2 `corelib/localrelay/reply.go`：共享 `Reply` 类型（MaClawSrv 的 `localRelayReply` 已改为指向它的类型别名，两侧读同一种应答）
  - [x] 0.3 `corelib/localrelay/client.go`：与身份无关的连接原语（101 升级、SOCKS5、grant 重铸退避、错误语义）
  - [x] 0.4 共享服务层（`RelayClient` / `TunnelService` / `Dialer`）：**落点为 `MaClawSrv/relayservice/`**——`MaClawSrv` 是 package main，`MaClawSrv/cloudagent` 无法 import 它，故落为 MaClawSrv 下的独立包（仍是一份实现、两侧共用）
  - [x] 0.5 `corelib/remote/ssh_types.go`：`SSHHostConfig.Dialer` 字段（`json:"-"`，nil 时保持直连）
  - [x] 0.6 两侧各写一份 fake 实现 + 编译通过；接口冻结后不再随意改动
    - _Requirements: F1, F2, F3_

- [x] 1. 线协议与授权：区分调用方
  - [x] 1.1 `corelib/localrelay/protocol.go`：`Request` 与 `Grant` 各加 `Caller string`（`json:"caller,omitempty"`），空值按 `"mbot"` 处理以兼容旧版本
  - [x] 1.2 `corelib/localrelay/broker.go`：`Broker.ServeConnect` 构造 Request 时带上 `g.Caller`，使隧道复用连接仍能追溯发起方
  - [x] 1.3 `corelib/localrelay/broker.go`：`Broker.Mint` 保留 `Caller`
  - [x] 1.4 单元测试：空 Caller 按 mbot 处理；Grant.Caller 随 ConnectPath 抵达电脑侧（`TestTheGrantCarriesTheCallerToTheComputer`）
    - _Requirements: F3, F10_

- [x] 2. 三态权限 + 共享白名单（共享模块）
  - [x] 2.1 `corelib/localrelay/policy.go`：新增 `AccessMode`（ask/full/denied）与 `CallerAccess`（Files/Network）
  - [x] 2.2 `corelib/localrelay/policy.go`：`Settings` 新增 `Callers map[string]CallerAccess`；**白名单不分桶**，`Roots` / `NetAllow` 继续是这台电脑上共享的白名单（D4）
  - [x] 2.3 迁移（D3）：`Normalize()` 缺 `mbot` 桶 → 兜底旧全局 `Permission`；缺 `cloud-agent` 桶 → 一律 ask（不继承全局 full）；写回时 `Callers["mbot"]` 与全局 `Permission` 双写；读取时以 `Callers` 为准
  - [x] 2.4 `corelib/localrelay/policy.go`：`FileAccess(caller)` / `NetworkAccess(caller)` 两个判定入口
  - [x] 2.5 判定顺序固定为三态先判：denied 全拒（即使白名单命中）→ full 放行 → ask 才看白名单。**落地方式**：`CheckPath` / `CheckNet` 的签名不变，调用方闸门在 `Agent.handle`，白名单命中由 `approve` 依 class 前缀（`root:` / `netrule:`）判定——问档下白名单命中直接放行，任何调用方都适用（D4 / F6 / F7 / F11）
  - [x] 2.6 `corelib/localrelay/agent.go`：`Agent.handle` 按 `req.Caller` 取策略；`denied` 直接返回 `CodeDenied` + 可读原因
  - [x] 2.7 单元测试：三态归一、按调用方取权限、白名单共享、denied 拒绝、ask 档白名单命中免问、full 档不问、旧配置迁移与双写（`corelib/localrelay/caller_policy_test.go`）
    - _Requirements: F4, F5, F6, F7, F11, F13_

- [x] 3. 白名单自动沉淀
  - [x] 3.1 `corelib/localrelay/agent.go`：`Agent.approve` 的 `Remember` 回调扩展为 `func(key string, whitelist WhitelistEntry) error`，携带目录 / 主机白名单项
  - [x] 3.2 `corelib/localrelay/agent.go`：`AnswerAlways` 时按 class 前缀（`root:`/`path:` → 目录，`net:`/`netrule:` → 主机）构造白名单项
  - [x] 3.3 `guiapp/bot_local_relay.go`：`rememberLocalRelayApproval` 改为同时更新 `Approved` 与**共享白名单**（`Roots` / `NetAllow`，不按调用方分桶），只写本机
  - [x] 3.4 单元测试：批准后目录进入共享 `Roots`、主机进入共享 `NetAllow`；另一类调用方同样受益（`guiapp/bot_local_relay_cloud_test.go` + `TestAnAlwaysAnswerOpensTheTargetForEveryCaller`）
    - _Requirements: F7, F11_

- [x] 4. GUI 云端 Agent 设置页：三态权限 + 共享白名单
  - [x] 4.1 `guiapp/bot_local_relay_cloud.go`：新增 `GetCloudAgentLocalAccess` / `SaveCloudAgentLocalAccess`——读写 `Callers["cloud-agent"]` 与共享白名单 `Roots` / `NetAllow`；**不触碰**全局 `Permission`（那是 mbot 桶，由双写规则维护）
  - [x] 4.2 `guiapp/frontend/src/components/settings/CloudAgentLocalAccessCard.tsx`：新增「本地与内网访问」卡片——内网访问权限三态、本地文件权限三态、允许的目录列表、允许的主机列表
  - [x] 4.3 目录选择复用 `PickBotLocalAccessFolder`；主机列表按 `NetAllow` 同格式（host:port / CIDR / 通配域名）
  - [x] 4.4 卡片文案写清四件事（D2 / D4 / D9 / D16）：「仅对本机生效」；目录与主机列表是这台电脑上**共享**的白名单、**编辑它们同时影响 MBot**（有提示）；三态语义；这张卡管的是「云端 Agent 访问我这台电脑」
  - [x] 4.5 默认值：两项权限均为询问；白名单为空时提示「白名单为空时按询问执行，批准过的目标会自动加入」
  - [x] 4.6 前端测试：默认值为询问、三态都在、共享白名单的提示文案在、保存带上选中的档与共享列表（`guiapp/frontend/src/components/settings/__tests__/CloudAgentLocalAccessCard.test.tsx`）；读写不破坏 MBot 既有权限桶与全局 `Permission` 由 Go 侧用例覆盖（`TestSaveLocalRelaySettingsKeepsTheLegacyPermission` / `TestRememberLocalRelayApprovalLandsInTheSharedWhitelist`）
    - _Requirements: F6, F7, F9, F11, F12, F16_

- [x] 5. Hub 侧 grant 身份入口
  - [x] 5.1 `hub/internal/httpapi/local_relay_handler.go`：把 op switch 抽成 `serveLocalRelayOp(ctx, key, base localrelay.Request, in localRelayRequest)`，供两个入口共用
  - [x] 5.2 `hub/internal/httpapi`：新增 `POST /api/v1/cloud-agents/{id}/relay`，鉴权 = `InstanceOwner` 解析归属 + `SrvAuth` 校验 srv + 非 node srv 限 loopback；归属**不采信请求体**
  - [x] 5.3 该入口构造 `base`：`BotID={id}`、`BotName=实例名`、`Caller="cloud-agent"`、`key=localRelayKey(tenant, owner)`
  - [x] 5.4 `hub/internal/httpapi/router.go`：注册新路由
  - [x] 5.5 单元测试：缺 secret / 错 secret → 拒绝；请求体带 tenant_id 不影响归属；未知实例 → 404（`hub/internal/httpapi/cloud_agent_relay_test.go`）
    - _Requirements: F3, F5_

- [x] 6. SOCKS 能力位（实例级，默认关）
  - [x] 6.1 `hub/internal/cloudagent/service.go`：`ensureSchema` 增加 `ALTER TABLE cloud_agents ADD COLUMN relay_socks_enabled TEXT NOT NULL DEFAULT '0'`
  - [x] 6.2 `hub/internal/cloudagent`：新增 `SetRelaySocks` / `RelaySocksEnabled`，只有实例所有者可开
  - [x] 6.3 `serveLocalRelayOp` 的 `grant_socks` 分支：能力位为关 → 拒绝，原因可读；**不因「完全控制」或白名单命中而放行**；能力位在 ping 电脑之前判定（fail fast）
  - [x] 6.4 开关位置（D8）：**实例级 API**（`POST /api/v1/cloud-agents/{id}/relay-socks`，仅 owner）；租户管理员保留全局关停权（`EffectiveLimits` 闸门）。**未做**：实例设置页上的开关 UI（Hub 管理端 / 桌面端都没有实例设置页可挂）
  - [x] 6.5 单元测试：默认关 → 拒绝；owner 可开；他人不可改（`hub/internal/cloudagent/relay_socks_test.go` + `TestCloudAgentRelaySocksNeedsTheInstanceBit`）
    - _Requirements: F6, F14_

- [x] 7. `corelib/localrelay` 原生 Go 隧道客户端
  - [x] 7.1 新增 `corelib/localrelay/client.go`：`ConnDialer{HubURL, Token, Grant, Dialer, Timeout}`
  - [x] 7.2 `ConnDialer.Dial`：`GET {ConnectPath}` + `X-Relay-Token` → 101 升级 → 返回承载原始字节的连接
  - [x] 7.3 `ConnDialer.ListenSocks`：本地监听，SOCKS5 解析目标后逐连接带 `X-Relay-Target` 连 Hub
  - [x] 7.4 错误语义：识别 410 / `code=expired` 为「授权失效」（Hub 重启），与其他失败区分（`IsExpired`）
  - [x] 7.5 脱敏：token 不出现在错误文案与日志（复用 `RedactSecret`）
  - [x] 7.6 授权失效时自动重铸重试一次（`ConnDialer.Grant` 回调）
    - _Requirements: F1, R3_

- [x] 8. maclawsrv 本地桥服务（共享）+ 两个前端
  - [x] 8.1 新建**共享服务层**（`MaClawSrv/relayservice/`）：Hub 客户端、授权铸造、隧道状态机、隧道持久化、Go 监听器——**一份实现，两侧共用**
  - [x] 8.2 Hub 客户端凭据可插拔：`DesktopClient`（desktop API token）与 `CloudAgentClient`（admin secret + 实例 id）两种，分别落到不同的 Hub 路径（`relayservice.PostHub`）
  - [x] 8.3 MBot 前端与云端 Agent 共用同一份 `Reply` 与同一个 Hub 客户端（`localRelayReply` 改为 `localrelay.Reply` 的别名；`localRelayPostHub` 改走 `relayservice.PostHub`）——**工具面本身仍各有一份**（MBot 的 `local_computer` 与云端 Agent 的 `local_computer` 参数不同：前者带 `machine` 与容器语义）
  - [x] 8.4 能力闸门：云端 Agent 有自己的工具面（`local_computer` / `ssh`），MBot 侧闸门不变——两侧各按自己的轮次类型开放
  - [x] 8.5 MBot 前端接共享服务的**Hub 客户端与应答类型**，行为不变（铸授权 / 状态机 / 持久化仍由 MBot 前端自己的 token 与 state 文件持有，属收敛项 15 的范围）
  - [x] 8.6 云端 Agent 前端接**同一个**共享服务：`local_computer` 按 per-host 提供；`socks_open` 在能力位关闭时**不出现在工具列表里**
  - [x] 8.7 云端 Agent 的隧道用共享服务的 Go 监听器（srv 进程内监听，`MaClawSrv/cloudagent/jail.go` 同宿主），不跑 python helper
  - [x] 8.8 单元测试：共享服务的状态机对两侧一致（`MaClawSrv/relayservice/service_test.go`）；能力位关闭时工具列表不含 `socks_open`（`MaClawSrv/cloudagent/local_relay_test.go`）
    - _Requirements: F1, F8, R3, R4_

- [x] 9. SSH 等内置工具走桥
  - [x] 9.1 `corelib/remote/ssh_types.go`：`SSHHostConfig` 增加 `Dialer`（`json:"-"`），为 nil 时保持现在的直连行为
  - [x] 9.2 `corelib/remote/ssh_dial.go`：`dialSSHDirect` 在 cfg.Dialer 非 nil 时用它取代 `net.DialTimeout`，但 `ssh.NewClientConn` 的 addr 参数**仍传真实地址**（host key 校验不退化）
  - [x] 9.3 `MaClawSrv/cloudagent/local_relay_ssh.go`：`bridgeDialer`——直连优先（短超时）→ 失败且目标为内网地址时申请 per-host 隧道 → 改拨隧道本地端口
  - [x] 9.4 桥不可用时返回可读错误（人离线 / 权限禁止 / 未授权），不暴露内部细节
  - [x] 9.5 工具描述说明「内网地址会自动通过用户的电脑到达」，模型参数仍是真实 host/port，不需要改写为 127.0.0.1
  - [x] 9.6 范围（D6 / D7）：本期**只接 SSH**；**`web_fetch` 维持拒绝内网地址**（SSRF 护栏不变），内网 HTTP 走隧道 + 命令行访问
  - [x] 9.7 `ssh` 工具执行一条命令（非交互），回显观测到的主机指纹
    - _Requirements: F2, F1, F14_

- [x] 10. 隧道状态落库与重启重开（共享服务，D12）
  - [x] 10.1 共享服务侧：隧道状态持久化到 maclawsrv 数据目录（`<rt.root>/relay/relay-tunnels.json`，与实例无关）；字段含 id、kind、host、port、local_port、machine、grant_id、state
  - [x] 10.2 隧道建立 / 关闭 / 失效时写状态
  - [x] 10.3 srv 重启后：共享服务重建仍处于 `open` 的隧道（重新铸授权 + 重建监听器），旧 grant 失效时以新授权覆盖
  - [x] 10.4 单元测试：隧道落库、重启后重建、重铸覆盖旧授权、起不来的隧道被关闭（`MaClawSrv/relayservice/service_test.go`）
    - _Requirements: R3, R4_

- [x] 11. 授权自愈（Hub 重启）——实现在共享服务，两侧同时受益
  - [x] 11.1 共享服务遇到 410 / `code=expired` → 重铸授权后重连（`ConnDialer.Grant` 回调 + `cloudRelayTunnel.remint`）
  - [x] 11.2 单轮次内重试次数上限；超限报「Hub 重启导致桥不可用」，不无限重试（当前实现为一次重铸一次重连）
  - [x] 11.3 单元测试：授权失效后自动重铸重连成功（`corelib/localrelay/client_test.go`：假 Hub 先回 410 `expired`、再回 101 升级；断言重铸一次、第二次握手带新 token、字节可读；无重铸回调时错误如实上报）
    - _Requirements: R3_

- [x] 12. 重启后任务续跑（安全检查点）
  - [x] 12.1 `MaClawSrv/cloudagent/runtime.go`：`Recover()` 在标记 interrupted 后，把该轮次已完成的 plan 步骤 / 子任务结果回灌给 agent（`recovery.go` 的 `recoverySet` / `cloudRecoveryNote`）
  - [x] 12.2 续跑语义为「重新规划剩余部分」，**不重放已执行的写类操作**；写类结果不自动复用
  - [x] 12.3 单元测试：重启后从已完成阶段继续；写类动作不自动重放（`MaClawSrv/cloudagent/recovery_test.go`：running 轮次被 `interrupt` 后 `recordRecovery` 留下检查点；断言已完成步骤标为「不会重放」、未完成步骤待重排、写类动作声明「不要自动重放」；无计划的轮次也留检查点；轮次结束后检查点被清除）
    - _Requirements: R1, R2_

- [x] 13. 人的电脑离线的行为
  - [x] 13.1 工具层对 `CodeOffline` / `CodeTimeout`：**不重试**，直接挂起（R5：人的电脑离线是常态，不是故障）
  - [x] 13.2 明确话术：「用户的电脑当前没有连接……请把这个步骤挂起，等用户上线后再继续，不要反复重试」
  - [x] 13.3 单元测试：离线话术正确（`TestAnOfflineComputerParksTheWork`）
    - _Requirements: R5_

- [x] 14. 可见性与文案
  - [x] 14.1 `corelib/localrelay/agent.go`：`errFilesOff` / `errNetOff` 的「MBot管理 → 设置 → 本地访问」改为中性的「本地访问设置」
  - [x] 14.2 `guiapp/bot_local_relay.go`：`askLocalRelay` 通知与询问文案按 `req.Caller` 分支，云端 Agent 显示「云端 Agent「<实例名>」请求访问这台电脑」
  - [x] 14.3 电脑侧每次隧道访问记 `TransferEvent{direction:"tunnel", target}`；Hub 侧日志记录 instance id + machine + target
  - [x] 14.4 单元测试：云端 Agent 的一次隧道在电脑上留下可读记录（`corelib/localrelay/visibility_test.go`：云端 agent 开隧道，字节过桥后电脑侧留下 `TransferEvent{Direction:"tunnel"}`，含实例 id、实例名与目标主机；全程未弹问）
    - _Requirements: F10_

- [ ] 15.（可选）数据面收敛：让 MBot 与云端 Agent 用同一个 Go 监听器
  - [ ] 15.1 桌面容器改用 host 网络，或容器侧改用 docker 网关地址访问 srv 侧监听器
  - [ ] 15.2 容器内 python helper 整体退役，MBot 的模型指令随之从 `127.0.0.1:<port>` 改为网关地址
  - [ ] 15.3 回归：MBot 现有隧道 / SOCKS 流程与 host key 校验不退化
    - _Requirements: F1, F2（收敛项，不阻塞 Phase 1-5）_

- [ ] 16.（可选）Broker 授权落库
  - [ ] 16.1 `corelib/localrelay`：Broker 的授权从内存迁到可持久化存储，Hub 重启后重建
  - [ ] 16.2 清理策略：过期 / 闲置授权的回收
    - _Requirements: R3（可选路径，不阻塞 Phase 1-5）_

## 实施说明（与原计划不同的地方）

1. **共享服务层的落点**：`MaClawSrv` 是 package main，`MaClawSrv/cloudagent` 无法 import 它，所以共享服务落为 `MaClawSrv/relayservice/` 独立包；「一份实现、两侧共用」不变。
2. **判定入口的形态**：`CheckPath` / `CheckNet` 签名未改；调用方闸门在 `Agent.handle`，白名单命中在 `approve` 里按 class 前缀判定。这样「三态先判、ask 才看白名单」只在一处实现。
3. **问档下白名单命中不再询问**（目录侧与主机侧一致）：这是 F6 / F7 / D4 / F11 的口径，也与 GUI 既有文案（「询问时，未列出的主机会先问你」「其他位置会先问你」）一致；实现上落在 `approve` 的白名单豁免。受此影响的既有仓库用例已同步更新（`localrelay_test.go` / `broker_multi_test.go` / `lan_copy_test.go`）。
4. **离线不重试**：R5 要求「不得重试风暴」，实现取「完全不重试、挂起等上线」，比原计划 13.1 的「最多重试一次」更保守。
5. **SOCKS 开关**：实例级 API 已就位，实例设置页的开关 UI 未做。
6. **MBot 前端**：共用 `Reply` 与 Hub 客户端；工具面与隧道状态机仍是 MBot 自己那一份（属收敛项 15，不阻塞主链路）。
7. **收敛项 15 / 16 未做**：MBot 与云端 Agent 尚未共用同一个 Go 监听器（MBot 仍跑容器内 python helper），Broker 授权也仍未落库（Hub 重启后靠客户端自愈重铸，即 R3 的路径）。两项在文档里本就标为可选、不阻塞主链路。
8. **检查点在轮次开始前读一次，随 ctx 传进提示词**（12.1 的落地形态）：检查点不放在提示词构建里现查——book 只有一条 sqlite 连接，且轮次的 start beat 是异步的，beat 与模型调用之间多一次数据库往返会让慢 beat 先取消这一轮（表现为 `TestPulseHonorsHeartbeat/disabled` 的「session turn did not reach the model」）。检查点的读写都带 2 秒上限：它是加分项，不是轮次的前置。
