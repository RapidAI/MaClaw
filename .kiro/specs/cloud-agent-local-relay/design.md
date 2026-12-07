# 技术设计：云端 Agent 本地桥

## 概述

本地桥的内核（`corelib/localrelay`）已经是公共模块，GUI（人的电脑侧）、Hub（Broker 侧）、MaClawSrv（MBot 云桌面侧）三方共用。**本设计不新建桥、不复制桥**，只做两件事：

关键事实：**MBot 的云桌面与云端 Agent 都是驻留在同一台 maclawsrv 上的进程内服务**——MBot 是 `maclawsrv.desktop` 这个 agentruntime 模块（`MaClawSrv/desktop_runtime.go:920` 的 `srvDesktopRuntimeModules()`），云端 Agent 是 `MaClawSrv/cloudagent` 运行时，两者都跑在 maclawsrv 进程里。**因此它们天然可以共用同一个桥服务，不必各写一份。**

本设计做三件事：

1. 把「桥」与「调用方」分开：桥不动，调用方适配。
2. 在 maclawsrv 上把桥的**控制面**收敛成**一个共享服务**（Hub 客户端、授权铸造与自愈、隧道状态机与持久化、Go 监听器），MBot 与云端 Agent 都只是它的两个前端。
3. 把权限从「全局两态（ask/full）」升级为「按调用方 × 按资源类型的三态」，并在 GUI 的云端 Agent 设置页暴露。

```
┌────────────────── 云端：maclawsrv（MBot 与云端 Agent 同驻一台机器） ──────────────────┐
│                                                                                          │
│  MBot 云桌面前端                     云端 Agent 前端                                    │
│  ┌────────────────────┐            ┌──────────────────────────┐                        │
│  │ maclawsrv.desktop  │            │ cloudagent 运行时         │                        │
│  │  localRelayModule  │            │  localRelayModule（同一份）│                        │
│  │  工具执行：Docker 容器│           │  工具执行：srv 进程内     │                        │
│  └─────────┬──────────┘            └────────────┬─────────────┘                        │
│            │ 身份适配器                            │ 身份适配器                           │
│            │ desktop API token                    │ admin secret + 实例 id               │
│            └──────────────┬──────────────────────┘                                    │
│                           ▼                                                            │
│        ┌────────────────────────────────────────────────────────┐                      │
│        │  maclawsrv 本地桥服务（共享，一份实现）                  │                      │
│        │   ├── Hub 客户端（凭据可插拔）                            │                      │
│        │   ├── 授权铸造 + Hub 重启自愈重铸                        │                      │
│        │   ├── 隧道生命周期状态机（open / list / close）          │                      │
│        │   ├── 隧道状态持久化（重启后重建）                        │                      │
│        │   └── Go 监听器（SOCKS5 / forward）                      │                      │
│        └────────────────────────┬───────────────────────────────┘                      │
└─────────────────────────────────┼────────────────────────────────────────────────────────┘
                                  │
                                  ▼
┌──────────────────────────── Hub ────────────────────────────────────────┐
│  local_relay_handler.go                                                 │
│   ├── serveLocalRelayOp(ctx, key, base, in)   ← 抽出，两入口共用        │
│   └── caller 判定：mbot / cloud-agent                                    │
│  localrelay.Broker（yamux 多路复用 + 授权铸造）                          │
│  cloud_agents 表新增 relay_socks_enabled（实例级能力位，默认关）        │
└─────────────┬───────────────────────────────────────────────────────────┘
              │ yamux 流（人的电脑主动建立的出站 WebSocket）
              ▼
┌──────────────────────────── 人的电脑 ───────────────────────────────────┐
│  guiapp/bot_local_relay.go → localrelay.Agent                           │
│   ├── Settings.Callers：按调用方 × 资源类型的三态权限 + 白名单           │
│   ├── CheckNet / CheckPath：策略判定仍在这里                            │
│   ├── approve：逐次向人确认；「始终允许」→ 自动写入白名单（F7）         │
│   └── 白名单持久化在本机（bot_local_access.json），GUI 可读写            │
└──────────────────────────────────────────────────────────────────────────┘
```

## 共享模块的边界

既然两者同驻一台 maclawsrv，共享就分**三层**做，边界按「变化的原因」切，不按「谁在用」切。

### L0 桥内核（`corelib/localrelay`）：GUI / Hub / maclawsrv 三方共用

| 共用部分 | 位置 |
|---|---|
| 线协议（Request/Response/Op/错误码） | `corelib/localrelay/protocol.go` |
| 策略判定（CheckPath / CheckNet / 三态权限 / 白名单） | `corelib/localrelay/policy.go` |
| 电脑侧执行与审批 | `corelib/localrelay/agent.go` |
| Hub 侧多路复用与授权 | `corelib/localrelay/broker.go` |
| 直拷（lan_copy） | `corelib/localrelay/lan_copy.go` |

### L1 maclawsrv 本地桥服务（**本次新建，两侧共用一份**）

MBot 与云端 Agent 的**控制面**完全相同，不该各写一遍。收敛成一个进程内服务：

| 能力 | 内容 |
|---|---|
| Hub 客户端 | 一次实现，凭据可插拔（desktop API token / admin secret） |
| 授权铸造 | 铸 `KindForward` / `KindSocks`，统一处理失败语义 |
| 自愈重铸 | Hub 重启后授权失效 → 自动重铸 + 重连（退避封顶） |
| 隧道状态机 | open / list / close / 复用，避免重复开隧道 |
| 隧道持久化 | 隧道落库，重启后重建而不是从零 |
| Go 监听器 | SOCKS5 / forward 的本地端口监听 |

两侧**各自只剩一个身份适配器**：

| 前端 | 身份 | 工具执行介质 | 监听器落点 |
|---|---|---|---|
| MBot（`maclawsrv.desktop`） | desktop API token | Docker 容器（容器自有 netns） | 容器内（`127.0.0.1` 是容器自己） |
| 云端 Agent（`cloudagent`） | admin secret + 服务端解析归属 | srv 进程内 | srv 进程内（`127.0.0.1` 即宿主机） |

### L2 两侧薄前端

工具面（名称 / 参数 / 描述 / 结果文案）**一份**，两侧注册同一份模块；差异只有「用哪个凭据」和「监听器在哪」。

### 为什么不把 L1 的监听器也统一

差异来自**工具执行介质**，不是来自服务位置：

- MBot 的 bot 轮次在 Docker 容器里跑 bash（`MaClawSrv/desktop_runtime.go` 的 `docker exec`），容器有独立 netns，模型侧的地址是 `127.0.0.1:<port>`——监听器必须在容器 netns 内才可达。
- 云端 Agent 的 bash 是 `exec.Command` 直接跑在 srv 进程里（`MaClawSrv/cloudagent/jail.go:439`），srv 进程内的 `127.0.0.1:<port>` 直接可达。

因此**控制面统一、数据面落点保留差异**：python helper 退化为容器内的纯转发器（它现在本来就只做转发 + SOCKS 握手），铸授权、重铸、状态机、持久化全部上移到 L1 共享服务。

**收敛条件**：若桌面容器改用 host 网络，或容器侧改用 docker 网关地址访问 srv 侧监听器（srv 已有 `MACLAW_RELAY_CONTAINER_HOST` 这类网关映射机制，`localRelayHubURL()` 正在用它让容器访问 Hub），则两边可用同一个 Go 监听器，python helper 整体退役。这条列为后续收敛项，不阻塞本期。

新增代码落在共享层时，必须同时对两侧可用；只对一侧有用的代码留在该侧。

## 关键判断

### 为什么云端 Agent 用原生 Go 隧道，MBot 继续用 python helper

MBot 的桌面跑在独立容器里，容器有自己的网络命名空间，`127.0.0.1` 是它自己，所以需要把 helper 脚本塞进容器、再把容器地址映射回 srv（`MACLAW_RELAY_CONTAINER_HOST`）。

云端 Agent 的 bash 是 `exec.Command` 直接跑在 srv 进程里（`MaClawSrv/cloudagent/jail.go:439`），与运行时同宿主同网络栈，**srv 进程内起的 `127.0.0.1:<port>` 监听器，agent 的 bash 直接可达**。因此不需要 helper 进程、不需要容器网桥、不受 jail 的 shell 白名单限制（jail 约束的是命令行，不是网络）。

这个差异只影响**监听器的落点**，不影响控制面：铸授权、重铸、隧道状态机、持久化全部在共享服务里，MBot 的 helper 退化为容器内的纯转发器（它现在本来就只做转发 + SOCKS 握手）。

### SSH 走桥必须注入拨号器，不能让模型改连 127.0.0.1

`corelib/remote/ssh_dial.go:55` 目前直接 `net.DialTimeout("tcp", addr, ...)`，没有可注入点。若让模型按现有 `tunnel_open` 的做法改连 `127.0.0.1:<local_port>`：

- **host key 校验会错**：`ssh.NewClientConn(conn, addr, cfg)` 用 `addr` 匹配 known_hosts。改成回环地址后，校验对象变成 `127.0.0.1`，真实主机的指纹校验失效——这是安全退化，不是便利性取舍。
- 模型要自己拼 `ssh -p <port>`，与「使用内置 SSH 工具」的产品预期不符。

因此给 SSH 连接加一个**拨号器注入点**：

```go
// corelib/remote/ssh_types.go
// Dialer 建连时被调用；为 nil 时按现在的直连方式拨号。
// 云端 Agent 注入一个走本地桥的拨号器。
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)
```

注入点落在 `dialSSHDirect`：拨号时若 cfg 带 Dialer，则用它取代 `net.DialTimeout`，**但 `ssh.NewClientConn` 的 addr 参数仍传真实地址**，使 host key 校验对象不变。

云端 Agent 的桥拨号器行为：

1. 目标主机在云侧可直接拨号 → 直连（不打扰人）。
2. 目标不可达但用户有这台电脑在用 → 向桥申请 per-host 隧道，拨号到隧道本地端口。
3. 桥不可用（人离线 / 未授权）→ 返回明确错误，工具层转成可读话术。

第 2 步的关键：**host key 仍按真实主机名校验**，隧道只是换了底层传输路径。

其他端口（数据库、HTTP 内网服务等）同理：只要目标在内网，走同一条 per-host 隧道机制，模型仍按真实地址使用。

## 组件与接口

### 1. `corelib/localrelay`：线协议扩展

`Request` 与 `Grant` 各加一个字段，用于让电脑侧知道「这次请求是谁发起的」——隧道复用连接时请求体已经不在了，来源必须随授权一起走。

```go
// protocol.go
// Caller 是发起本地桥请求的一方："mbot" 或 "cloud-agent"。
// 空值按 "mbot" 处理，保证旧版本互通。
Caller string `json:"caller,omitempty"`

// Grant 同样带 Caller：ConnectPath 上只有 token，
// 电脑侧靠它区分是谁要连接这台机器。
```

### 2. `corelib/localrelay/policy.go`：三态权限与白名单

现状是全局两态（`Settings.Permission` = ask | full）+ 全局白名单（`Roots` / `NetAllow`）。要支撑「按调用方 × 按资源类型」的三态，且保持旧配置可读：

```go
// Access 是某一类调用方对某一类资源的权限。
type Access string

const (
    AccessAsk    Access = "ask"    // 每个新目标问人（默认）
    AccessFull   Access = "full"   // 不问，直接放行
    AccessDenied Access = "denied" // 一律拒绝
)

// CallerAccess 是一个调用方对本地文件与内网访问的权限。
//
// 白名单**不按调用方分开**：白名单是「这台电脑上的资源」（Roots / NetAllow），
// 所有调用方共用；调用方之间的隔离由 Access 的 denied 档承担。
type CallerAccess struct {
    // Files 是本地文件的权限，Network 是内网访问的权限。
    Files   Access `json:"files,omitempty"`
    Network Access `json:"network,omitempty"`
}

// Settings 新增：
// Callers 按调用方存放三态权限。缺失的调用方按 AccessAsk 处理。
//
// 读时：Callers 缺 "mbot" 桶 → 用旧的全局 Permission 兜底；
//       缺 "cloud-agent" 桶 → 一律 ask（不继承全局 full）。
// 写时：Callers["mbot"] 与全局 Permission 双写，旧版 GUI 读到同一语义。
Callers map[string]CallerAccess `json:"callers,omitempty"`
```

向后兼容（决策 D3：**懒迁移 + 双写**）：

- 旧的全局 `Permission`（ask | full）继续解释为 **MBot 的权限**；`Roots` / `NetAllow` 继续是**共享白名单**，语义不变（MBot 现状本来就是全局白名单）。
- `Normalize()`：缺失的 `Callers["mbot"]` 补成旧 `Permission` 的值；`Callers["cloud-agent"]` 缺失时补成 `{Files: ask, Network: ask}`（**不继承**全局 full）；每个 `Access` 空值归一为 `AccessAsk`。
- 写回时总是同步两处：`Callers["mbot"]` ↔ 全局 `Permission`。多台电脑升级进度不一致时，旧版 GUI 仍读到「完全访问」。
- 优先级规则（唯一口径）：**以 `Callers` 为准**，全局 `Permission` 只在 `Callers` 缺项时生效。

判定入口收敛为两个方法，Agent 侧只调它们：

```go
// FileAccess 返回调用方对本地文件的权限。
func (s Settings) FileAccess(caller string) Access
// NetworkAccess 返回调用方对内网访问的权限。
func (s Settings) NetworkAccess(caller string) Access
```

白名单仍是**共享**的 `s.Roots` / `s.NetAllow`，不再按调用方分桶（决策 D4）。

**判定顺序（唯一口径，三态先判）**：

1. `denied` → 一律拒绝，**即使白名单命中**。
2. `full` → 直接放行，不询问，不看白名单。
3. `ask` → 白名单命中则直接放行；未命中则询问。

**白名单自动沉淀（F7）**：`Agent.approve` 收到 `AnswerAlways` 时，除写入 `Approved` 外，还要把该目标并入**共享白名单**并持久化：
- 目录类（`class` 以 `root:` 或 `path:` 开头）→ 并入共享 `Roots`；
- 网络类（`class` 以 `net:` 或 `netrule:` 开头）→ 并入共享 `NetAllow`。

这需要 `Agent` 拿到一个持久化回调。现有 `Remember(key string) error` 只存 `Approved`，不够——扩展为：

```go
// Remember persists an "always allow" decision: the key, and any
// whitelist entry the decision implies.
Remember func(key string, whitelist WhitelistEntry) error
```

`guiapp` 侧实现它：更新 `bot_local_access.json` 的 `Approved` 与共享白名单（`Roots` / `NetAllow`）。**只写本机，不写 Hub**。

### 3. `corelib/localrelay/client.go`（新增）：原生隧道客户端

```go
// Dialer 通过 Hub 打开一条到 person 网络的连接。
type Dialer struct {
    HubURL string       // Hub 基址，例如 http://127.0.0.1:9399
    Token  string       // localrelay 授权 token
    Client *http.Client
}

// Dial 连到 Hub 的 ConnectPath 并升级，返回承载原始字节的连接。
// 目标 host:port 已固化在授权里（KindForward），调用方不传目标。
func (d *Dialer) Dial(ctx context.Context) (net.Conn, error)

// ListenSocks 在本地监听一个端口，把每个连接的 SOCKS5 目标
// 经 Hub 转发到人的网络（KindSocks，每次带 X-Relay-Target）。
func (d *Dialer) ListenSocks(ctx context.Context, ln net.Listener) error
```

要点：
- 升级握手沿用现有协议：`GET {ConnectPath}` + `X-Relay-Token`（SOCKS 再带 `X-Relay-Target`）→ Hub 回 `101 Switching Protocols` + `Upgrade: maclaw-relay`。
- `Dial` 必须能识别 Hub 的失败语义：`410 Gone` / `code=expired` 表示授权已失效（Hub 重启），由调用方重铸后重试。
- SOCKS 客户端只做**目标校验**（拒绝非法端口、拒绝把 token 写进日志），不代替人侧做允许判定——允许判定在 GUI 侧逐目标进行。

### 4. MaClawSrv：工具面共用 + 身份适配器

把 `localRelayModule`（现 `MaClawSrv/desktop_local_relay.go`）拆成两部分：

| 部分 | 位置 | 谁用 |
|---|---|---|
| 工具面（名称 / 参数 / 描述 / 结果文案） | 抽出为共享文件 | MBot 云桌面 + 云端 Agent |
| 身份适配器（怎么调 Hub） | 各自实现 | 见下 |

```go
// RelayClient 是工具面与 Hub 之间的唯一接缝。
type RelayClient interface {
    Post(ctx context.Context, op string, body map[string]any) (RelayReply, error)
}
```

- `desktopRelayClient`：现有 `localRelayPostHub`，用 desktop API token（行为不变）。
- `grantRelayClient`（云端 Agent）：用 `X-MaClaw-Admin-Secret`，走 `/api/v1/cloud-agents/{id}/relay`。

闸门放宽：`localRelayAvailable` 当前要求 `desktopTurnUsesContainer(request)`（`MaClawSrv/desktop_local_relay.go:191`），改为「桌面容器轮次 **或** 云端 Agent 轮次」。

云端 Agent 的工具面（按已决策的 per-host 粒度）：

| action | 提供 | 说明 |
|---|---|---|
| `status` | 是 | 连接状态、允许的目录、在线电脑列表 |
| `find_host` | 是 | 先确定「哪台电脑能到达该地址」（多台电脑在不同网络） |
| `tunnel_open` | 是 | per-host 隧道，`host=` `port=` `machine=` `local_port=` |
| `tunnel_list` / `tunnel_close` | 是 | 隧道生命周期 |
| `list` / `upload` / `download` / `lan_copy` | 是 | 本地文件，沿用同一座桥 |
| `socks_open` | **条件提供** | 仅当实例的 SOCKS 能力位为开；默认无此工具 |

`socks_open` 默认**不出现**在工具列表里（而不是出现了再拒绝）：工具列表是给模型看的，默认不出现比默认被拒更省一轮试探，也少一次无意义的审批弹窗。

### 5. MaClawSrv：SSH 等内置工具走桥

给 `corelib/remote` 的 SSH 连接加拨号器注入点（见「关键判断」），云端 Agent 在注入时提供桥拨号器：

```go
// MaClawSrv/cloudagent/local_relay.go
// bridgeDialer 让 SSH 等内置工具能到达用户的内网。
// 直连优先；不可达时改走 per-host 隧道。
func (r *Runtime) bridgeDialer(ctx context.Context) remote.Dialer
```

行为：
1. 先按现在的直连方式拨号（短超时）。
2. 直连失败且目标是内网地址 → 向桥申请 per-host 隧道（`grant_forward`），拿 token 与隧道本地端口，改为拨该本地端口。
3. 桥不可用 → 返回可读错误（人离线 / 权限禁止 / 未授权）。

**host key 仍按真实主机校验**：`ssh.NewClientConn(conn, addr, cfg)` 的 `addr` 传真实地址，只有底层 TCP 连接换成了隧道。

模型侧的呈现：调用 SSH 工具时参数仍是 `host=10.0.0.5 port=22 user=…`，**不需要** `127.0.0.1` 或端口改写。工具描述里说明「内网地址会自动通过用户的电脑到达」。

其他内置工具（HTTP 内网服务、数据库）若走同一个拨号点，同样受益；本期先接 SSH，其余工具按需接入。

### 6. Hub：grant 身份入口

新增路由：

```
POST /api/v1/cloud-agents/{id}/relay
Header: X-MaClaw-Admin-Secret: <srv admin secret>
Body:   { "op": "...", "host": "...", "port": 0, ... }   ← 不含 tenant_id / user_id
```

鉴权与归属解析（照抄既有 `cloudAgentLLMChat` 的形状）：

1. `svc.InstanceOwner(ctx, {id})` → (tenant, owner, srvNode) —— **服务端解析，不采信请求体**。
2. `svc.SrvAuth(ctx, tenant, srvNode, X-MaClaw-Admin-Secret)` → 确认调用方是该租户允许的 srv。
3. 非 node srv 时要求来源是 loopback（既有 `LoopbackAddr` 规则）。
4. `key = localRelayKey(tenant, owner)`；`base.Request.BotID = {id}`、`BotName = 实例名`、`Caller = "cloud-agent"`。

op 分发逻辑复用：把 `PostLocalRelayHandler` 里那一大段 op switch 抽成

```go
func serveLocalRelayOp(ctx context.Context, key string, base localrelay.Request, in localRelayRequest) (map[string]any, error)
```

两个入口共用，MBot 侧行为不变（`Caller` 置 `"mbot"`）。

**SOCKS 能力位**：`cloud_agents` 表新增列 `relay_socks_enabled TEXT NOT NULL DEFAULT '0'`（ALTER 迁移，按既有 `srv_node_id` 的写法）。在 `grant_socks` 分支前检查：能力位为关时直接拒绝，并给出「云端实例未开放通用代理，可在实例设置里开启」的可读原因。**该位只由能力位决定**，不因 GUI 的「完全控制」或 `NetAllow` 命中而放行。

### 7. GUI：按调用方的权限与云端 Agent 设置页

`Settings.Callers` 是唯一的权限数据源，落在本机 `bot_local_access.json`。

「设置 → 云端 Agent」页（`guiapp/frontend/src/components/settings/CloudAgentSettingsPanel.tsx`）新增一张卡片：

- **内网访问权限**：三态选择（询问／完全控制／禁止）。
- **本地文件权限**：三态选择（询问／完全控制／禁止）。
- **允许的目录列表**：可增删（复用 `PickBotLocalAccessFolder` 的目录选择器）。
- **允许的主机列表**：可增删（host:port / CIDR / 通配域名，与 `NetAllow` 同格式）。

卡片必须写清四件事（决策 D2 / D4 / D9 / D16）：

- 「**仅对本机生效**」：策略存在这台电脑上（`bot_local_access.json`），别的电脑要分别设置。
- 目录 / 主机列表是**这台电脑上共享的白名单**，MBot 与云端 Agent 都受它约束；调用方之间的隔离靠上面的三态权限。
- 三态语义：「询问」= 白名单内不问、白名单外问；「完全控制」= 不询问也不看白名单；「禁止」= 一律拒绝（含白名单命中）。
- 这张卡管的是「**云端 Agent 访问我这台电脑**」，不是模型或算力设置。

后端新增两个 App 方法（供该页读写）：

```go
// GetCloudAgentLocalAccess 读出云端 Agent 的权限与白名单。
func (a *App) GetCloudAgentLocalAccess() (*CloudAgentLocalAccessState, error)
// SaveCloudAgentLocalAccess 保存云端 Agent 的权限与白名单。
func (a *App) SaveCloudAgentLocalAccess(in CloudAgentLocalAccessState) (*CloudAgentLocalAccessState, error)
```

它们只改 `Settings.Callers["cloud-agent"]` 这一段，不触碰 MBot 的现有策略。默认值为询问，白名单为空。

文案中立化：
- `corelib/localrelay/agent.go:251-252` 的 `errFilesOff` / `errNetOff` 写死「MBot管理 → 设置 → 本地访问」→ 改成中性的「本地访问设置」。
- GUI 通知与询问文案按 `req.Caller` 分支：MBot 说「MBot 请求访问这台电脑」，云端 Agent 说「云端 Agent（实例名）请求访问这台电脑」。

`Approved` 的键是 `<bot id>|<class>`，云端 Agent 用实例 id 作 bot id，天然与 MBot 的授权记录分开，无需改键结构。

## 恢复设计

三个「重启」分开处理。

### (a) MaClawSrv 重启

已有（不得回退）：`reload()` 扫 `meta.json` + sqlite `transcript.db` 重建实例；持久化输入队列按序继续（`drainQueue`）；plan 与子任务记录在 book 里。

新增：**从安全检查点续跑**。不引入新的 checkpoint 表——已有的 plan 步骤完成状态与 `childComplete` 记录**就是** checkpoint（它们已经表示「哪些只读/可重放阶段已完成」）。Recover 时：

1. 把 running 轮次标为 interrupted（保留现有 `restartNote`）。
2. 把该轮次已完成的 plan 步骤 / 子任务结果回灌给 agent，让它**重新规划剩余部分**，而不是重放已执行的命令。
3. 写类工具的结果不自动重放：若上一个完成的动作是写类，重新规划时必须由 agent 重新发起并（按 F5）经过策略判定。

### (b) Hub 重启

Hub 侧轮次状态是够的：影子行在 DB，`Service.Start` 每 60s 跑 `InterruptStale`（miss=90s）退休没心跳的 running 行；`DispatchCloud` 会按需 `settleStaleTurns` 问运行时「到底在跑吗」，以及 404 后幂等重 provision。

**桥的授权是纯内存的**（`corelib/localrelay/broker.go:90`：「Everything is in memory; a Hub restart drops grants」）。因此：

- 隧道客户端遇到 `410 Gone` / `code=expired` → 自动重铸授权后重连，退避 1s→2s→4s→…→60s 封顶；一轮次内最多 N 次（N 取够用即可，超限按 R3 报「Hub 重启导致桥不可用」）。
- 人的「始终允许」记在 `bot_local_access.json` 里，重启不丢；「一次性」是内存态，重启后需重新问——这是既有语义，不改。

### (c) 人的电脑离线

`CodeOffline` / `CodeTimeout` 不是网络故障，是「人不在」。工具层必须：

- 不重试风暴：同一轮次内对同一目标最多重试一次，退避不低于 60s。
- 给模型明确话术：「用户的电脑当前未连接，无法访问内网资源；请等用户上线后重试」——沿用 `ErrOffline` 的既有文案口径（`corelib/localrelay/broker.go`）。
- 把工作挂起而不是失败：模型应把该步骤留待后续轮次。

## 隧道状态持久化

隧道状态由**共享服务**持久化（决策 D12），存在 maclawsrv 数据目录，与实例无关——MBot 的隧道同样需要跨 srv 重启存活。

持久化字段：隧道 id、kind（forward | socks）、host、port、local_port、machine、grant_id、state（open | closed | stale）、创建与更新时间。

srv 重启后共享服务重建仍处于 `open` 的隧道：重新铸授权、重建监听器；旧 grant_id 已被 Hub 清掉时以新授权覆盖。

云端 agent 的 book 不再单独存隧道表——隧道属于共享服务，实例只是使用者。

## 数据流

### 一次 per-host 隧道

1. 模型调用 `tunnel_open host=10.0.0.5 port=22 machine=<id>`。
2. 工具面（云端 Agent 版）→ `grantRelayClient` → Hub `POST /api/v1/cloud-agents/{id}/relay` op=`grant_forward`。
3. Hub：解析实例归属 → 校验 srv 身份 → `localRelayKey(tenant, owner)` → 经 Broker 向指定电脑发 `OpCheckDial`。
4. 电脑侧 `Agent.dial`：按该调用方的网络权限与白名单判定 → 未预批准则向人询问 → 批准后回 `Addr`。
5. Hub 铸 `KindForward` 授权（含 host/port/machine/caller），把 token 交给调用方。
6. 工具面起 `127.0.0.1:<local_port>` 监听器（Go，srv 进程内）。
7. 模型用 `ssh -p <local_port> user@127.0.0.1` 连过去 → 监听器用 token 连 Hub `ConnectPath` → Hub 用 yamux 流让电脑侧拨 `10.0.0.5:22` → 字节直通。
8. 电脑侧记 `TransferEvent{direction:"tunnel", target:"10.0.0.5:22"}`；Hub 记 instance + machine + target。

### 一次 SSH 工具调用（走桥）

1. 模型调用 SSH 工具，参数 `host=10.0.0.5 port=22`。
2. 桥拨号器先试直连（短超时）→ 失败且目标是内网地址。
3. 拨号器向桥申请 per-host 隧道，拿到 `local_port` 与 token。
4. 拨号器拨 `127.0.0.1:<local_port>`，但 `ssh.NewClientConn` 的 `addr` 仍传 `10.0.0.5:22`。
5. host key 按真实主机校验；隧道只是换了传输路径。

## 安全

| 风险 | 处理 |
|---|---|
| 认证越权 | 云端 Agent **不得**使用 desktop API token（该 token 鉴权后信任请求体 tenant/user）。只走 `{id}/relay`，归属由服务端解析 |
| 跨用户访问 | `localRelayKey` 由服务端解析出的 owner 决定；实例 id 必须属于该 owner |
| 授权串味 | 权限与白名单按调用方分桶；`Approved` 按 bot id（云端用实例 id）天然分命名空间 |
| host key 退化 | SSH 走桥必须注入拨号器，**不得**让模型改连 127.0.0.1；`NewClientConn` 的 addr 保持真实地址 |
| 能力面放大 | SOCKS 只由实例级能力位开放，默认关；GUI 的「完全控制」与白名单命中均不自动放行它 |
| 自主 agent 被诱导 | 默认三态为「询问」；每类调用方独立白名单；`socks_open` 默认连工具都不出现 |
| 凭据泄漏 | token 只出现在 Authorization / `X-Relay-Token` 头与进程内存；日志与工具输出必须脱敏（复用 `RedactSecret`） |

## 测试要点

- `corelib/localrelay/client_test.go`：101 升级、token 失效（410）返回可识别错误、SOCKS 握手与目标校验、token 不出现在错误文案里。
- `corelib/localrelay/policy_test.go`：三态归一（空 → ask）、按调用方取权限与白名单、`denied` 拒绝、旧配置迁移成 mbot 保留 + cloud-agent 默认 ask、白名单自动沉淀写入对应桶。
- `corelib/remote`：注入 Dialer 后拨号走注入点、`NewClientConn` 的 addr 仍是真实地址（host key 不退化）。
- `hub/internal/httpapi/cloud_agent_relay_test.go`：grant 缺失/越权 → 拒绝；请求体带 tenant_id 不影响归属；socks 能力位关闭 → 拒绝且原因可读；`serveLocalRelayOp` 两入口行为一致。
- `MaClawSrv/cloudagent`：隧道落库与重开、Hub 重启后重铸重连、工具列表默认不含 `socks_open`、能力位开启后含、SSH 走桥时 host key 仍按真实主机校验。
- `guiapp`：云端 Agent 调用方的询问文案与通知包含「云端 Agent（实例名）」；云端 Agent 设置页读写 `Callers["cloud-agent"]` 且不影响 MBot 的既有策略。

## 落地顺序

1. **共享服务成型 + 打通**：maclawsrv 本地桥服务（Hub 客户端 / 授权铸造 / 隧道状态机 / Go 监听器）落地 → Hub grant 身份入口 + 抽出 `serveLocalRelayOp` → 工具面抽出、两侧前端接入。
2. **权限模型**：三态权限 + 按调用方白名单 + 自动沉淀 + GUI 云端 Agent 设置页。
3. **SSH 走桥**：`corelib/remote` 拨号器注入 + 云端 Agent 桥拨号器。
4. **不重启就废**：共享服务的授权自愈重铸 + 隧道状态落库与重开。
5. **任务级续跑**：Recover 时把已完成阶段回灌，重新规划剩余部分（写类不自动重放）。
6. **可见性与文案**：调用方闸门、文案中立、TransferEvent 归因。
7. （可选）数据面收敛：容器改 host 网络或走网关地址 → python helper 退役，两边共用同一个 Go 监听器。
8. （可选）Broker 授权落库，Hub 重启后隧道可恢复而非重建。

## 已定决策（Decisions）

以下 16 点已拍板。逐条记录**决定**与**理由**，并标出决定带来的设计变更。

### T0 — 阻塞 Phase 1（已定）

| 编号 | 决策点 | 决定 | 理由 |
|---|---|---|---|
| D1 | 共享服务的代码归属边界 | **分两层**：与身份无关的连接层进 `corelib/localrelay`；凭据注入、隧道状态机与持久化、身份适配留在 `MaClawSrv` | `corelib/localrelay` 被 guiapp、hub、MaClawSrv 三方 import；塞进 srv 专属概念会让这个包同时知道两侧身份，边界变糊 |
| D2 | 权限存储粒度 | **每台电脑一份**（本机 `bot_local_access.json`），UI 注明「仅对本机生效」 | 策略在电脑上执行，就该存在那台电脑上；跨电脑同步会把「我的电脑上有哪些目录/网段」搬到云端 |
| D3 | 三态权限与既有全局 `Permission` 的迁移 | **懒迁移 + 双写**：读时新字段兜底全局，写时两处都写；优先级以 `Callers` 为准 | 多台电脑升级进度不一致；双写让旧版 GUI 仍读到「完全访问」 |
| D4 | 白名单命中的效力 | **共享**：白名单是「这台电脑上的资源」，所有调用方命中即豁免 | 与 MBot 现有 `NetAllow` 全局语义一致、迁移成本最低；隔离由三态的「禁止」档承担 |

**D1 的代码落点**：

| 层 | 内容 | 位置 |
|---|---|---|
| L0 连接原语（与身份无关） | 101 升级握手、SOCKS5 客户端、grant 重铸退避、错误语义、`Caller`/`Identity` 类型、共享 `Reply` | `corelib/localrelay` |
| L1 服务层 | 凭据注入、隧道状态机、隧道持久化、身份适配器 | `MaClawSrv` |

**D3 的落地规则**：读时 `Callers` 缺 `"mbot"` 桶 → 用旧全局 `Permission` 兜底；缺 `"cloud-agent"` 桶 → 一律 ask（不继承全局 full）。写回时总是把 `Callers["mbot"]` 同步到全局 `Permission`。两份值不一致时**以 `Callers` 为准**。

**D4 的落地规则**：白名单不再按调用方分桶——`Settings.Roots` / `Settings.NetAllow` 就是共享白名单，`Callers` 只存三态权限。**判定顺序固定为「三态先判」**：denied 一律全拒（即使白名单命中）→ full 直接放行 → ask 才看白名单。

**D4 的安全前提**：三态权限判定必须**先于**白名单判定，「禁止」必须真的全拒。否则共享白名单会让云端 agent 自动获得 MBot 之前批准过的网段，而用户没有一键断掉它的入口。

### T1 — 影响 Phase 1 形态（已定）

| 编号 | 决策点 | 决定 |
|---|---|---|
| D5 | 云端 agent 默认用哪台电脑 | 最新应答的那台（沿用 MBot 现状）；工具描述引导内网类先 `find_host` |
| D6 | SSH 走桥的落地范围 | 本期**仅 SSH**，为其它 TCP 工具留钩子（云端 agent 没有数据库类工具，接了没有调用方） |
| D7 | `web_fetch` 的内网限制 | **维持拒绝**：工具描述明确写了「内网地址…不会打开」（`MaClawSrv/cloudagent/session_tools.go:206`），这是 SSRF 护栏；内网 HTTP 走隧道 + bash 里的 curl |
| D8 | SOCKS 能力位的开关位置 | **云端 agent 实例设置**（它是「这个实例的能力」，不是「这台电脑的策略」）；租户管理员保留全局关停权 |
| D9 | 「完全控制」的语义边界 | 不询问**且不看白名单**（等同 MBot 现有 full 语义），UI 文案写死 |

### T2 — 影响恢复阶段（已定）

| 编号 | 决策点 | 决定 |
|---|---|---|
| D10 | 续跑粒度 | **plan 级回灌**：book 里已有的 plan 完成状态与 `childComplete` 记录本身就是 checkpoint；工具级 checkpoint 要新表且写类不可重放 |
| D11 | Hub 重启后 grant 恢复路径 | **客户端自愈重铸先做**（不改 Broker 语义、风险小）；Broker 授权落库作为可选优化 |
| D12 | 隧道持久化的归属 | **共享服务统一持久化**（maclawsrv 数据目录）：MBot 的隧道同样需要跨 srv 重启存活，与实例无关 |

### T3 — 工程与验收（已定）

| 编号 | 决策点 | 决定 |
|---|---|---|
| D13 | 接口冻结与并行开发 | Phase 0 先定 Go 接口 + 两侧 fake 实现，再并行推进 |
| D14 | 跨版本兼容矩阵 | 新 GUI + 旧 srv → 降级为旧行为并提示「服务器版本不支持」；旧 GUI + 新 srv → 靠 D3 双写保住「完全访问」；新 + 新 → 完整 |
| D15 | 回归测试边界 | 不可破坏 `corelib/localrelay` 现有全部测试、`MaClawSrv/desktop_local_relay_test.go`、GUI 与前端的本地访问用例 |
| D16 | 设置入口的可发现性 | 卡片写明「管的是云端 agent 访问我这台电脑」「仅对本机生效」；问询弹窗里给出入口指引 |

## Phase 0：接口冻结

先定接口再并行开发，避免两侧各自长出一套（决策 D13）。

```go
// corelib/localrelay/identity.go —— 与身份无关的连接层

// Caller 标识桥的调用方类别。
type Caller string

const (
    CallerMBot       Caller = "mbot"
    CallerCloudAgent Caller = "cloud-agent"
)

// Identity 是一次桥调用所代表的身份。
type Identity interface {
    Caller() Caller
    BotID() string
    BotName() string
}
```

```go
// corelib/localrelay/reply.go —— 共享回答类型
// 把 MaClawSrv 现有的 localRelayReply 收进共享包：ID / Token / Kind /
// IdleMinutes 等 op 相关字段两侧都要用。
type Reply struct {
    OK          bool   `json:"ok"`
    Code        string `json:"code,omitempty"`
    Error       string `json:"error,omitempty"`
    ID          string `json:"id,omitempty"`
    Token       string `json:"token,omitempty"`
    Kind        string `json:"kind,omitempty"`
    Addr        string `json:"addr,omitempty"`
    IdleMinutes int    `json:"idle_minutes,omitempty"`
    Machine     string `json:"machine,omitempty"`
    // …按需扩展
}
```

```go
// MaClawSrv/localrelay_service.go —— 服务层（凭据注入 / 状态机 / 持久化）

// RelayClient 是工具面与 Hub 之间的唯一接缝。两侧各实现一个。
type RelayClient interface {
    Post(ctx context.Context, op string, body map[string]any) (localrelay.Reply, error)
}

// TunnelService 是隧道生命周期：开、列、关、复用、重铸自愈、持久化。
type TunnelService interface {
    Open(ctx context.Context, id localrelay.Identity, kind, host string, port, localPort int) (Tunnel, error)
    List(ctx context.Context, id localrelay.Identity) ([]Tunnel, error)
    Close(ctx context.Context, id localrelay.Identity, tunnelID string) error
}

// Dialer 是 SSH 等工具的拨号注入点。
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)
```

```go
// corelib/remote/ssh_types.go —— SSH 拨号注入
// SSHHostConfig.Dialer 为 nil 时保持现在的直连行为。
Dialer func(ctx context.Context, network, addr string) (net.Conn, error)
```

Phase 0 交付物：以上接口 + 两侧各一份 fake 实现 + 编译通过。此后两侧可并行推进。
