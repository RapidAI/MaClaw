# 独立 RDP Relay 服务与多级远程控制路由设计文档

> **状态**：设计评审终版（v1.7 — NAT-Traversal Integrated）  
> **日期**：2027-01-02  
> **适用模块**：`corelib/rdprelay`（共享核心引擎）、`cmd/maclaw-rdprelay`（独立服务封装）、`corelib/mrdp`、`rdpd`（复用已有 WebRTC in-band NAT 打洞）、`hub`（内置公有通道挂载 / HTTP API / SQLite / HubBus / Admin Web）、`guiapp`（远程控制面板 / 本地 TLS-Pinning 代理 / Agent SSH 安装器 / MRDP 传输层）

---

## 1. 背景与目标

### 1.1 现状与痛点
当前 MaClaw 的远程控制（「功能 → 远程控制」）在传输层存在两种路径：
1. **同局域网直连**：被控端 `maclaw-rdpd` 通过 `probeH264Stream()` 自动发现局域网 IP，主控端 `DesktopBotH264Player` 直连 MRDP/3（`/v1/mrdp3/stream`），低延迟、高画质、零 Hub 带宽。
2. **跨网 / NAT 兜底通道**：当双端不在同一局域网且无法直连时，退化为经由 Hub 的 `RemoteControlOp("desktop_frame")` 轮询/WebSocket 转发（或 Hub 有限并发的 H.264 Relay）。这会导致：
   - Hub 出口带宽与 CPU 成为瓶颈，高分辨率（1080p/2K/4K）远控体验受限；
   - 拥有自有公网 Linux 服务器（VPS / 办公网边缘节点）的个人或团队无法利用自己的带宽进行高速 MRDP/3 中继；
   - 管理员也无法将 Hub 的公有远控流量平滑卸载到独立的专用中继集群。

### 1.2 核心建设目标
1. **共享核心引擎 + 独立 `maclaw-rdprelay` 服务封装**：将 RDP 中继转发核心（房间配对、MRDP/3 协议感知转发、关键帧优先拥塞队列、连接即时吊销、票据验签）沉淀为共享包 `corelib/rdprelay`，**Hub 内置默认通道与独立 `maclaw-rdprelay` 服务复用同一套核心代码**。独立服务仅作轻量外壳封装（CLI/TLS/注册密码管理/SQLite 节点配置），纯 Go 无 CGO 依赖，可一键部署到任意 Linux 服务器。
2. **账号级私有 Relay 注册与自动降级路由**：用户可在「功能 → 远程控制」注册/绑定私有 Relay。该账号相关的所有远控优先走私有 Relay；仅当私有 Relay 不通时，自动无感降级到公有 Relay 或 Hub 默认通道。
3. **Hub `/docs/rdprelay` 独立安装文档 + Agent 一键安装与自动注册（对齐 `botnode` 安装范式）**：在 Hub 的 `/docs` 下新增公开安装手册 `GET /docs/rdprelay`（及 `/docs/rdprelay.md`，与 `/docs/botnode` 同构）；「功能 → 远程控制」的 Relay 安装工具输入 Linux 服务器的 `IP / 端口 / 用户名 / 密码`，采用与 `botd`/`botnode` 服务安装一致的方式调用 Agent 按 `/docs/rdprelay` 通过 SSH 自动部署，**安装完成后自动将其注册到当前用户的 Hub 账号下成为私有 Relay**，并向用户展示注册密码（其他用户凭该注册密码亦可将其注册为自己的私有 Relay）。
4. **多用户共享与密码管理**：知道注册密码的多个用户可绑定并共享同一个私有 Relay；支持在客户端（用户侧）与 Hub 管理后台（管理员侧）查看和修改注册密码，修改时联动更新远端 `rdprelay` 节点。
5. **Hub 管理后台「RDP 服务」Tab**：在 Hub Admin 侧边栏与 **MBot**（`bots`）同级新增 **「RDP 服务」** Tab，集中管理公有 Relay（默认走 Hub，管理员可注册/切换外部公有 Relay）与所有已注册的私有 Relay 及其绑定用户。

---

## 2. 总体架构

### 2.1 系统拓扑

```mermaid
flowchart TB
    subgraph Controller["主控端 (guiapp / RemoteDesktopViewport)"]
        UI["功能-远程控制 UI<br/>Relay注册 / 改密 / SSH一键安装"]
        Player["DesktopBotH264Player<br/>MRDP/3 Client"]
        Installer["Agent SSH Installer<br/>(corelib/remote/ssh)"]
    end

    subgraph Hub["MaClaw Hub (控制面 + 内置默认数据面)"]
        API["HTTP API & Admin API<br/>/api/remote-control/relays<br/>/api/admin/rdp-relays"]
        DocsEP["安装文档路由<br/>GET /docs/rdprelay (.md)"]
        AdminUI["Hub Admin<br/>RDP服务 Tab (与MBot同级)"]
        DB[("SQLite 关系表<br/>rdp_relays / bindings / sessions")]
        HubBus["HubBus 跨Hub控制面"]
        Fallback["Hub 内置 RDP 中继<br/>(复用 corelib/rdprelay.Engine<br/>+ 旧版 RemoteControlOp 兜底)"]
    end

    subgraph Relay["独立 maclaw-rdprelay 服务 (复用 corelib/rdprelay.Engine)"]
        AdminEP["管理面外壳<br/>/healthz /verify /rotate-password"]
        DataEP["数据面 WS/WSS<br/>(corelib/rdprelay.Engine)<br/>/v1/relay/host & /v1/relay/viewer"]
        RelayDB[("SQLite<br/>节点配置与密码")]
    end

    subgraph Target["被控端 (guiapp + maclaw-rdpd)"]
        Bridge["localRDPDBridge<br/>反连 rdprelay Agent"]
        RDPD["maclaw-rdpd<br/>127.0.0.1:19100 (MRDP/3)"]
    end

    UI -- "1. 注册/查询/改密/签发会话票据" --> API
    Installer -. "读取 /docs/rdprelay 手册" .-> DocsEP
    AdminUI -- "管理公有/私有Relay与绑定用户" --> API
    API <--> DB
    API <--> HubBus
    API -- "校验密码 / 探测健康 / 轮换密码" --> AdminEP
    Installer -. "SSH 按手册部署 -> 自动注册到Hub" .-> Relay

    Player == "2a. 优先: MRDP/3 二进制流 (WSS)" ==> DataEP
    Bridge == "2b. 主动反连: MRDP/3 二进制流 (WSS)" ==> DataEP
    Bridge <--> RDPD

    Player -. "3. 降级: Relay不通时走Hub默认通道" .-> Fallback
    Target -. "Hub WS 长连接" .-> Fallback
```

### 2.2 控制面与数据面分离原则
- **控制面**：由 Hub（跨 Hub 时经由 HubBus）负责 Relay 注册、密码核验、多用户绑定、路由决策以及短时效 `RelaySessionTicket` 签发。
- **数据面**：被控端与主控端均直接连接目标 `rdprelay` 实例的 `/v1/relay/...` WebSocket 端点，高带宽音视频帧与鼠标键盘事件**完全不经过 Hub**（仅在所有外部 Relay 均不可达时，降级到 Hub 默认通道）。
- **硬性架构合规**：
  - **禁止 JSON 持久化**：Hub 与 `rdprelay` 所有持久化数据均使用 SQLite 强类型关系表，禁止 `*_json` 列与 `json_extract`。
  - **禁止自然语言正则判定**：安装结果、探活状态、降级原因全部使用结构化枚举与协议错误码。
  - **跨 Hub 走 HubBus**：跨 Hub 远控授权时，目标 Relay 地址与短时效票据通过 HubBus 传递，不新增直连联邦 HTTP 协议。

---

## 3. 共享核心引擎（`corelib/rdprelay`）与独立服务（`cmd/maclaw-rdprelay`）设计

### 3.1 代码共享与分层封装架构
为避免 Hub 内置转发与独立中继服务维护两套重复代码，按「共享引擎 + 双宿主封装」拆分：

```text
corelib/rdprelay/                  # 100% 纯 Go (CGO_ENABLED=0)，Hub 与独立服务唯一共享核心
├── engine.go                      # 房间配对管理器、双工 WS 泵、空闲超时回收、统计采集
├── mrdp_forwarder.go              # MRDP/3 (0x03) 16字节头解析、高优控制队列、只读输入拦截
├── queue_limiter.go               # 下沉自 hub/internal/remotecontrol/h264_relay.go (Limiter/Queue/Bitrate)
├── conn_tracker.go                # 复用 hub/internal/botmgmt/handoff.go 的即时断连追踪机制 (<1ms 吊销)
├── ticket.go                      # HKDF 密钥派生 + HMAC-SHA256 房间票据签发/校验（对接 corelib/mrdp）
└── handler.go                     # 标准 http.Handler (/v1/relay/host, /v1/relay/viewer, /healthz)

hub/internal/remotecontrol/
└── h264_relay.go                  # 保留类型别名/薄包装指向 corelib/rdprelay，兼容既有单测与调用方
hub/internal/rdprelaymgr/
└── service.go                     # Relay 注册、AES-GCM 密钥托管、Argon2id 密钥缓存、巡检与路由规划
hub/internal/httpapi/
├── rdp_relay_handler.go           # 挂载 BuiltinEngine (/api/v1/rdp-relay) + 用户/管理员 REST API
├── rdprelay_doc.go                # 暴露 GET /docs/rdprelay (.md)
└── rdprelay.md                    # 内嵌安装与升级运行手册

cmd/maclaw-rdprelay/               # 独立部署二进制外壳（仅封装独立运行所需壳层）
├── main.go                        # CLI/环境变量、TLS/WSS 监听、优雅退出
├── config_store.go                # 轻量 SQLite 存储节点 ID、注册密码哈希、密码版本号
└── admin_api.go                   # /api/v1/relay/{verify,rotate-password,stats} 管理面接口
```

**双宿主复用效果**：
- **Hub 内置公有通道**：在 Hub Router 中直接挂载 `corelib/rdprelay.Engine`（如 `/api/v1/rdp-relay/host` 与 `/api/v1/rdp-relay/viewer`），使用 Hub 自身签名密钥验签；当主控/被控均支持 MRDP/3 时，即使降级走 Hub 默认通道也能享受与独立 `rdprelay` 一致的二进制低延迟转发（仅对不支持 MRDP/3 的旧版客户端保留原有 `RemoteControlOp("desktop_frame")` 兜底）。
- **独立 `maclaw-rdprelay` 服务**：同一份 `corelib/rdprelay.Engine` 封装为独立 Linux 静态二进制（`linux/amd64`、`linux/arm64`，零 CGO 依赖，SQLite 统一复用纯 Go `modernc.org/sqlite`），默认监听 TCP `19200`（可配置 TLS/WSS 或前置 Nginx/Caddy 反代），本地 SQLite（`/var/lib/maclaw-rdprelay/rdprelay.db`）仅保存节点元数据、注册密码哈希、派生盐与运行指标，不保存任何录屏或明文用户凭据。
- **单点演进**：后续对 MRDP/3 拥塞控制、QUIC/WebRTC 扩展或安全拦截的优化，只需在 `corelib/rdprelay` 迭代一次，Hub 与独立 `maclaw-rdprelay` 同步受益。

### 3.2 协议适配与双端房间配对机制

`rdprelay` 面向 **MRDP/3（`0x03`）** 设计为**协议感知型（Protocol-Aware）双工转发器**（不再兼容已废弃的 MRDP/2），不解码视频像素（零转码开销），仅解析 MRDP/3 固定 16 字节大端头以实现 QoS 调度、拥塞丢帧与只读权限拦截。

#### 3.2.1 会话建立与主控驱动协同降级时序

为避免“主控端已降级到备用通道、被控端却仍卡在不可达的私有 Relay 上”的配对死锁，采用**主控端驱动选路（Controller-Driven Dial）+ `session_epoch` 抢占取消**机制：

```mermaid
sequenceDiagram
    participant C as 主控端 (guiapp Go本地代理 + Player)
    participant H as MaClaw Hub
    participant R as rdprelay 服务 (WSS + Cert Pinning)
    participant T as 被控端 (guiapp + rdpd)

    C->>H: POST /api/remote-control/grants/{id}/relay-session
    H->>H: 规划有序候选链路 [私有Relay, 公有Relay, Hub内置Relay]
    H-->>C: 返回 { session_id, candidates: [{attempt_idx, mode, relay_url, cert_sha256, room_id, viewer_ticket}, ...] }

    loop 按 attempt_idx 顺序尝试候选链路
        C->>R: 1. Go本地代理直连 WSS /v1/relay/viewer (TLS指纹钉扎, 超时3s)
        alt 主控端建连成功
            C->>H: 2. POST .../relay-session/{session_id}/dial { attempt_idx, room_id }
            H->>T: 3. 复用 remote_control.exec (op="desktop_relay_dial", 自动兼容HubBus)
            T-->>H: 4. 50ms 同步回执 { ok: true } 或 { ok: false, reason: "rdpd_unavailable" }
            Note over C,H: 若被控端无 rdpd，立即快速降级到 builtin 截屏，免去 5s 盲等
            T->>R: 5. 被控端连 WSS /v1/relay/host (本地桥接 127.0.0.1:19100/v1/mrdp3/stream)
            R->>R: 校验双方 ticket、room_id、权限(view/operate)
            R-->>C: 双方配对就绪 -> 开始 MRDP/3 双向透传
            R-->>T: 双方配对就绪 -> 开始 MRDP/3 双向透传
        else 建连失败 / 配对超时(5s)
            C->>H: 上报 { attempt_idx, fallback_reason_code } 并切换下一个 candidate
            Note over T: 收到更高 epoch 的 desktop_relay_dial 时立即取消旧拨号
        end
    end
```

#### 3.2.2 MRDP/3 整帧粒度（Frame-Unit）协议感知转发策略
MRDP/3 将大视频帧按 `MRDP3VideoChunkSize = 12 KiB` 切分为多个 `VideoChunk`（共享同一 `Seq` 帧号，1080p/4K Keyframe 可达 10~30 个分片）。若按单个 Chunk 丢弃会导致解码器花屏甚至卡死，因此 `corelib/rdprelay` 严格以**整帧 `Seq` 为原子调度单位**：
1. **高优先级无丢弃队列（Control Lane）**：`InputBatch (0x03)`、`FrameAck (0x04)`、`CursorShape (0x05)`、`CursorPos (0x06)`、`TextCommit (0x08)`、`ControlJSON (0x10)`、`PolishRect (0x02)`、`AudioOpus (0x07)`。任何视频拥塞都不得阻塞输入与 Ack。
2. **整帧拥塞感知视频队列（Video Lane）**：`VideoChunk (0x01)`，按**字节预算上限**（默认 `2 MiB` 或最多 64 个 chunk，确保单个 4K Keyframe 完整容纳）管理：
   - **整帧丢弃一致性**：当队列满且新到达的普通 Delta 帧触发丢弃时，记录 `droppedVideoSeq = hdr.Seq`，该 `Seq` 后续到达的所有分片必须**全部静默丢弃**，杜绝半截残帧进入解码器；
   - **关键帧优先驱逐**：当含 `MRDP3FlagKeyframe (bit0)` 的帧到达且队列空间不足时，优先按完整 `Seq` 驱逐队列中所有更早的非关键帧分片，保证最新 Keyframe 完整送出。
3. **只读权限强约束**：若 `viewer_ticket` 声明 `role=observer`（即 `view` 权限），`rdprelay` 在转发层直接丢弃来自 Viewer 的 `InputBatch (0x03)` 与 `TextCommit (0x08)` 帧，实现中继层二次安全兜底。
4. **非法版本拒绝**：`raw[0] != 0x03` 的非 MRDP/3 二进制帧直接关闭连接并返回协议错误。

#### 3.2.3 抗离线爆破密钥派生（Argon2id + HKDF）与无状态票据校验
- 每台 `rdprelay` 在首次 `init` 时生成唯一的 `relay_node_id` 与 16 字节随机 `kdf_salt`（持久化于节点 SQLite，并通过 `GET /healthz` 公开返回）。
- 为防止用户自设较弱密码时被离线暴力破解：
  1. 强制注册密码最低长度 12 位（自动生成默认 24 位高熵串，API 拒绝弱密码并返回 `ERR_WEAK_PASSWORD`）；
  2. 先使用 **Argon2id**（固定参数 `t=1, m=64MiB, p=1`）拉伸出 32 字节主密钥 `MK = Argon2id(register_password, kdf_salt)`（两端按 `password_version` 在内存中缓存 `MK`，日常请求零耗时）；
  3. 再用 HKDF-SHA256 从 `MK` 派生两把独立子密钥：
     - `K_admin = HKDF-SHA256(ikm=MK, salt=kdf_salt, info="maclaw-rdprelay-admin-v1")`：管理面接口鉴权；
     - `K_ticket = HKDF-SHA256(ikm=MK, salt=kdf_salt, info="maclaw-rdprelay-ticket-v1")`：房间会话票据签发与验签。
- **优势**：不同 `rdprelay` 实例的密钥空间完全隔离（防跨节点重放与彩虹表），离线爆破成本提升百万倍；Hub 本地即可直接签发短时效（5m）`host_ticket` 与 `viewer_ticket`（载荷含 `room_id`, `role`, `grant_id`, `permission`, `exp_unix_ms`, `pwd_ver`），零额外建连往返。
- **长会话与断线重连策略**：5 分钟 TTL 仅约束**初次 WebSocket 握手建连**，已建立的长连接可持续运行数小时不受影响；若发生网络抖动导致断线，主控端保持 `RemoteDesktopViewport` 窗口与全屏状态不退出，自动重新调用 `POST /api/remote-control/grants/{id}/relay-session` 申请新票据无缝重连（同时让 Hub 再次校验授权 `grant` 仍处于 `active` 状态）。
- **跨 Hub（HubBus）最小权限签发**：跨 Hub 远控时，**由持有目标 Relay 注册记录的 Hub 负责签发双端票据**（例如使用主控方在 Hub-A 的私有 Relay 时，Hub-A 本地签发 `viewer_ticket` 与 `host_ticket`，仅将短时效 `host_ticket` + `relay_url` + `tls_cert_sha256` 经 HubBus 传递给 Hub-B 下发给被控端），对端 Hub **永不接触**该 Relay 的 `register_password` 或 `K_ticket`。

#### 3.2.4 纯 IP 场景 TLS 加密、CA 续期兼容与 WebView2 证书穿透
多数个人自建 VPS 只有公网 IP、没有域名与 CA 证书；而 Wails WebView2 中的浏览器 `WebSocket` 会直接拒绝自签名 `wss://` 证书。为此采用**全程 TLS + CA 优先 / 自签名指纹钉扎（TOFU Pinning）+ 客户端本地 Go 代理**：
- **正规 CA / Nginx / Caddy 反代场景**：若 Hub 注册时目标节点通过系统 CA 校验（如 Let's Encrypt / 商用证书），`rdp_relays.tls_cert_sha256` **强制留空**，客户端始终走系统 CA 校验，Let's Encrypt 每 90 天自动续期零中断。
- **纯 IP 自签名场景**：`maclaw-rdprelay init` 默认自动生成长期自签名 ECDSA TLS 证书并计算 `tls_cert_sha256`；Hub 注册时仅在系统 CA 校验失败时启用 TOFU，提取握手层真实 `PeerCertificates[0]` 指纹（与 `/healthz` 一致）存入 `rdp_relays.tls_cert_sha256`。若日后手动重签自签名证书，Owner/管理员可通过「重新同步凭据」重新校验并更新指纹。
- **主控端与被控端统一由 `guiapp` Go 侧建连**：
  - 主控端 `guiapp` 监听本地临时 loopback WS 端口（`127.0.0.1:<ephemeral>`）供 `DesktopBotH264Player` 连接，Go 侧使用 `tls.Config`（有 `tls_cert_sha256` 则指纹钉扎，否则走系统 CA）直连远端 `wss://`；
  - **本地代理防本机劫持**：每个会话生成一次性 256-bit 随机 `local_token`，本地 WS 升级强制校验 `?local_token=...` 与 Wails WebView `Origin`，拒绝本机其他浏览器页面或进程跨站连接；关闭视口立即关闭监听端口；
  - **画质切换零断房**：当用户在 `RemoteDesktopViewport` 切换画质（`smooth`/`hd`/`ultra`/`4k`）触发 `DesktopBotH264Player` 以新 `?w=` 重连本地代理时，Go 代理**保持远端 `rdprelay` 长连接不中断**，直接复用 `rdpd/mrdp3_ws.go` 已原生支持的 MRDP/3 `inband_resize` 控制帧（`ControlJSON`）在线调整编码宽度并请求关键帧，避免销毁房间重走 Hub 签票；
  - 彻底消除 WebView2 自签名拦截、CORS、Mixed Content 问题，同时即使纯 IP 部署也具备防中间人窃听的强加密能力，并让 Go 侧拿到精确 TCP/TLS 错误码实现快速降级。

### 3.3 `rdprelay` HTTP / WebSocket 接口清单

| 路径 | 方法 | 鉴权方式 | 用途 |
|---|---|---|---|
| `/healthz` | `GET` | 公开（限流） | 存活探测，返回版本、`relay_node_id`、`kdf_salt`、`tls_cert_sha256`、活跃房间数、最大容量、协议版本 (`mrdp3`) |
| `/api/v1/relay/verify` | `POST` | `X-Relay-Auth` (HMAC of `K_admin` + timestamp + nonce) | Hub 注册/绑定/巡检时校验注册密码是否正确，返回节点规格与 `pwd_ver` |
| `/api/v1/relay/rotate-password` | `POST` | `X-Relay-Auth` (基于旧密码派生 `K_admin`) | 远程修改注册密码；校验旧密码后原子更新新密码、递增 `pwd_ver` |
| `/api/v1/relay/kick` | `POST` | `X-Relay-Auth` | 即时断开活跃会话（支持按 `room_id`、`grant_id` 或 `min_pwd_ver` 调用 `ConnTracker.CloseAll()` 立即踢出） |
| `/api/v1/relay/stats` | `GET` | `X-Relay-Auth` | 查询在线房间数、总转发字节数、平均 RTT、丢帧率（供 Hub 管理后台展示） |
| `/v1/relay/host` | `GET (WS)` | Query `ticket` (`host_ticket`) | 被控端接入房间，绑定本地 `maclaw-rdpd` 的 MRDP/3 流 |
| `/v1/relay/viewer` | `GET (WS)` | Query `ticket` (`viewer_ticket`) | 主控端接入房间，收发 MRDP/3 二进制流 |

### 3.4 `rdprelay` 安全、抗 OOM 与资源防护
- **防重放**：管理面请求头携带 `X-Relay-Timestamp`（允许 ±60s 偏差）与 `X-Relay-Nonce`（内存 LRU 去重）。
- **防暴力破解**：`/verify` 与 `/rotate-password` 对来源 IP 实施令牌桶限流（例如 10 次/分钟，连续失败退避）。
- **房间槽位唯一占用与防票据泛洪**：每个 `room_id` 严格仅允许 **1 个 Host + 1 个 Viewer**，同一 `(room_id, role)` 重复建连返回 `ERR_ROOM_SLOT_TAKEN`，防止单个有效票据在 5 分钟内重复并发占满 `max_rooms`。
- **心跳保活与僵尸房间回收**：服务端每 15s 发送 WS Ping，45s 无 Pong 强制关闭连接并立即释放房间槽位；单边等待超时 30s 自动回收；无流量 5 分钟空闲自动断开。
- **单帧与单房间内存硬上限（抗 OOM）**：每个 WS 连接强制 `SetReadLimit(1 << 20)`（1 MiB，足以覆盖 MRDP/3 最大 600 KiB `PolishRect` 与 12 KiB `VideoChunk`），单房间 Control Lane 上限 64 帧 + Video Lane 上限 2 MiB，确保 512 MB 低配 VPS 在 32 并发房间下零 OOM 风险。
- **并发与带宽限制**：支持通过启动参数/环境变量配置 `--max-rooms`（默认 32）、`--max-bitrate-mbps`（单房间上限）。
- **TLS 要求**：默认自动生成自签名 TLS（`wss://`）；支持正规 CA / Nginx 反代；管理面 `rotate-password` 额外使用由旧 `MK` 派生的 AES-256-GCM 密文封装新密码，实现双层加密保护。

---

## 4. Hub 服务端设计与数据模型

### 4.1 关系型 SQLite 表设计（严格遵循零 JSON 持久化规范）

所有新增表放入 Hub SQLite 迁移（`hub/internal/store/sqlite/migrations.go`），全部使用强类型关系列，不引入任何 `*_json` 列。

#### 4.1.1 `rdp_relays`（公有与私有 Relay 注册表）
```sql
CREATE TABLE IF NOT EXISTS rdp_relays (
    id                      TEXT PRIMARY KEY,              -- 例如 "rdpr_<uuid>"
    tenant_id               TEXT NOT NULL DEFAULT '',      -- 租户隔离 ID
    scope                   TEXT NOT NULL,                 -- 'private' | 'public'
    name                    TEXT NOT NULL DEFAULT '',      -- 展示名称（如 "上海阿里云中继"）
    endpoint_url            TEXT NOT NULL,                 -- 规范化基地址，如 "https://1.2.3.4:19200"
    endpoint_host           TEXT NOT NULL,                 -- 提取后的 host:port，用于唯一性索引
    relay_node_id           TEXT NOT NULL,                 -- rdprelay 上报的物理节点唯一标识（去重主键）
    kdf_salt                TEXT NOT NULL,                 -- 节点独立 HKDF 盐（注册时从 /healthz 获取）
    tls_cert_sha256         TEXT NOT NULL DEFAULT '',      -- 自签名证书指纹（空表示走系统 CA）
    owner_user_id           TEXT NOT NULL DEFAULT '',      -- 私有Relay创建者；公有Relay为空或管理员ID
    register_password_enc   BLOB NOT NULL,                 -- AES-256-GCM 加密后的注册密码密文
    register_password_nonce BLOB NOT NULL,                 -- 12字节 GCM Nonce
    register_password_hash  TEXT NOT NULL,                 -- SHA-256(salt || password) 十六进制，用于快速比对
    register_password_salt  TEXT NOT NULL,                 -- 随机盐
    password_version        INTEGER NOT NULL DEFAULT 1,    -- 密码版本号，每次改密递增
    is_default_public       INTEGER NOT NULL DEFAULT 0,    -- 仅 scope='public' 有效：1=设为默认公有通道
    priority                INTEGER NOT NULL DEFAULT 100,  -- 同类多节点排序权重（越小越优先）
    enabled                 INTEGER NOT NULL DEFAULT 1,    -- 1=启用, 0=禁用
    health_status           TEXT NOT NULL DEFAULT 'unknown', -- 'online' | 'degraded' | 'offline' | 'unknown'
    last_rtt_ms             INTEGER NOT NULL DEFAULT 0,
    active_rooms            INTEGER NOT NULL DEFAULT 0,
    max_rooms               INTEGER NOT NULL DEFAULT 32,
    relay_version           TEXT NOT NULL DEFAULT '',
    last_checked_at         INTEGER NOT NULL DEFAULT 0,    -- Unix 毫秒
    last_error_code         TEXT NOT NULL DEFAULT '',      -- 结构化错误码，如 ERR_RELAY_UNREACHABLE
    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_rdp_relays_tenant_node
    ON rdp_relays(tenant_id, relay_node_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_rdp_relays_tenant_endpoint
    ON rdp_relays(tenant_id, scope, endpoint_host);
CREATE INDEX IF NOT EXISTS idx_rdp_relays_scope_enabled
    ON rdp_relays(tenant_id, scope, enabled, priority);
CREATE INDEX IF NOT EXISTS idx_rdp_relays_owner
    ON rdp_relays(tenant_id, owner_user_id);
```

#### 4.1.2 `rdp_relay_user_bindings`（用户与私有 Relay 绑定表，支持多用户共享）
```sql
CREATE TABLE IF NOT EXISTS rdp_relay_user_bindings (
    id          TEXT PRIMARY KEY,
    tenant_id   TEXT NOT NULL DEFAULT '',
    relay_id    TEXT NOT NULL,                 -- 关联 rdp_relays.id
    user_id     TEXT NOT NULL,                 -- 绑定用户的 user_id
    role        TEXT NOT NULL DEFAULT 'member',-- 'owner' | 'member'
    is_primary  INTEGER NOT NULL DEFAULT 1,    -- 该用户当前激活的默认私有 Relay（每人最多1条=1）
    bound_at    INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    FOREIGN KEY (relay_id) REFERENCES rdp_relays(id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_rdp_relay_bindings_relay_user
    ON rdp_relay_user_bindings(tenant_id, relay_id, user_id);
CREATE INDEX IF NOT EXISTS idx_rdp_relay_bindings_user_primary
    ON rdp_relay_user_bindings(tenant_id, user_id, is_primary);
```

#### 4.1.3 `rdp_relay_sessions`（远控中继会话审计与观测表）
```sql
CREATE TABLE IF NOT EXISTS rdp_relay_sessions (
    room_id              TEXT PRIMARY KEY,
    tenant_id            TEXT NOT NULL DEFAULT '',
    grant_id             TEXT NOT NULL,
    relay_id             TEXT NOT NULL DEFAULT '',  -- 为空表示走 Hub 默认内置通道
    transport_mode       TEXT NOT NULL,             -- 'lan_direct' | 'private_relay' | 'public_relay' | 'hub_fallback'
    controller_user_id   TEXT NOT NULL,
    target_user_id       TEXT NOT NULL,
    target_machine_id    TEXT NOT NULL,
    fallback_reason_code TEXT NOT NULL DEFAULT '',  -- 发生降级时的结构化错误码
    status               TEXT NOT NULL DEFAULT 'issued', -- 'issued' | 'active' | 'closed' | 'failed'
    created_at           INTEGER NOT NULL,
    closed_at            INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_rdp_relay_sessions_relay
    ON rdp_relay_sessions(tenant_id, relay_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_rdp_relay_sessions_created
    ON rdp_relay_sessions(created_at);
```
> **存储治理**：后台巡检任务每日清理超过 30 天（或超出 10 万条上限）的历史已结束 `rdp_relay_sessions` 记录，避免 SQLite 无限增长。

#### 4.1.4 系统默认公有通道配置（复用 Hub 现有 `system_settings` 表）
- `rdp_public_relay_mode`：`'hub_builtin'`（默认） | `'external_relay'`
- 当为 `'hub_builtin'` 时，公有通道直接走 Hub 内置通道；当管理员在「RDP 服务」Tab 将某个已注册的公有 Relay 设为默认时，切换为 `'external_relay'`，且当该外部公有 Relay 不可达时仍自动降级回 `'hub_builtin'`。

---

### 4.2 密码加密、展示、共享与修改机制

#### 4.2.1 密钥托管（支持安全明文查看）
- Hub 使用独立的信封主密钥（来自环境变量 `MACLAW_RELAY_MASTER_KEY` 或首次启动生成的 Hub 持久化密钥），以 **AES-256-GCM** 加密 `register_password` 后存入 `register_password_enc` + `register_password_nonce`。
- 默认列表查询接口**不返回明文密码**，仅返回 `has_password: true` 和脱敏掩码（如 `rdpr_••••••9f2a`）。
- 当以下授权主体调用 `GET .../password` 显式查看密码时，Hub 解密返回明文并写入审计日志：
  1. **Hub 管理员**：可查看任意公有/私有 Relay 的注册密码；
  2. **已绑定该私有 Relay 的用户（Owner 或已通过密码验证加入的 Member）**：可在客户端「功能 → 远程控制」查看当前绑定 Relay 的注册密码（方便分享给团队其他成员）。

#### 4.2.2 注册、物理节点去重与多用户共享逻辑
当用户在「功能 → 远程控制」提交 `{ endpoint_url, name, register_password }` 时：
1. Hub 规范化 `endpoint_url`，先调用 `GET /healthz` 取得 `relay_node_id`、`kdf_salt` 与 `tls_cert_sha256`，再派生 `K_admin` 调用 `POST /api/v1/relay/verify` 校验密码（超时 5 秒）。不可达返回 `ERR_RELAY_UNREACHABLE`，密码错误返回 `ERR_RELAY_AUTH_FAILED`。
2. 以 `(tenant_id, relay_node_id)` 为唯一键查询 `rdp_relays`（防止同一物理机被分别用 IP 和域名重复注册导致密码分裂）：
   - **已注册为 `scope='public'`**：拒绝重复注册为私有 Relay，返回 `ERR_RELAY_ALREADY_PUBLIC`（提示该节点已作为公有中继提供服务）。
   - **不存在（首次注册）**：插入新 `rdp_relays` 记录（`scope='private'`、`owner_user_id = current_user`），并在 `rdp_relay_user_bindings` 插入 `role='owner', is_primary=1` 记录（同时将该用户原有的其他私有 Relay `is_primary` 置 0）。
   - **已存在 `scope='private'`（多用户共享加入 / Owner 更新地址）**：远端 `/verify` 已证明调用方掌握正确注册密码，**直接将当前用户绑定到同一个物理 Relay**，插入 `role='member', is_primary=1` 记录。若调用方本身是该节点的 `owner`（或管理员在 `resync` 时）且传入了新的 `endpoint_url`（如更换弹性 IP / 切换域名），则同步更新 `endpoint_url` 与 `endpoint_host`；普通 `member` 不可修改节点地址，防地址劫持。
3. **Owner 解绑/退出边界**：当私有 Relay 的 Owner 解绑时，若仍有其他 `member` 绑定，前端让 Owner 二选一：① **自动转让 Owner** 给最早绑定的 Member；② **彻底注销该私有 Relay**（同步调用 `/api/v1/relay/kick` 断开活跃会话并清理所有绑定）。

#### 4.2.3 修改注册密码逻辑与活跃会话即时踢出
- **权限边界**：
  - 私有 Relay：**Owner**（在客户端「功能 → 远程控制」操作）与 **Hub 管理员**（在管理后台「RDP 服务」Tab 操作）有权修改注册密码；普通共享 Member 不可篡改 Owner 的 Relay 密码（可解绑或切换其他 Relay）。
  - 公有 Relay：仅 **Hub 管理员**有权修改。
- **修改联动流程**：
  1. 前端提交 `{ new_password, revoke_other_members?: bool }`（客户端或管理后台）。
  2. Hub 开启对该 `relay_id` 的内存互斥锁（防 Owner 与管理员并发改密），从 SQLite 读取当前 `password_version` 并解密 `old_password`。
  3. Hub 使用 `old_password` + `kdf_salt` 派生的 `K_admin` 调用远端 `rdprelay` 的 `POST /api/v1/relay/rotate-password`（携带 `expected_pwd_ver` 乐观锁与加密的 `new_password`）；远端校验版本一致后原子更新。
  4. **仅当远端节点返回 `200 OK` 并返回新 `password_version` 后**，Hub 在单个 SQLite 事务内更新 `register_password_enc` / `nonce` / `hash` / `salt` / `password_version`。
  5. 若 `revoke_other_members == true`，同一事务中删除 `rdp_relay_user_bindings` 中 `role='member'` 的绑定记录（保留 Owner），并立即使用新 `K_admin` 调用 `POST /api/v1/relay/kick { min_pwd_ver: new_ver }` 断开所有旧密码签发的活跃中继房间（同理，当远控授权被 `Revoke` 时也调用 `/kick { grant_id }` 立即断流）。若为 `false`（默认），已绑定用户无缝保持共享，新用户必须用新密码加入。
  6. 若远端节点离线导致旋转失败，Hub **不修改本地密码**，返回 `ERR_RELAY_UNREACHABLE`，保证 Hub 与 `rdprelay` 密码强一致。
- **节点手工重置后的凭据自愈（Re-sync）**：若用户在 Linux 服务器上通过 `--force-reset` 手工重置了密码或重签了自签名证书，导致 Hub 巡检报 `ERR_RELAY_AUTH_FAILED` 或 TLS 指纹不匹配，Owner 或 Hub 管理员可在界面点击 **「重新同步凭据」**，输入节点当前最新注册密码，由 Hub 重新执行 `/healthz` + `/verify` 校验并覆盖更新本地加密密码、`kdf_salt` 与 `tls_cert_sha256`，避免失步死锁。

---

### 4.3 多级路由与自动降级策略

当主控端打开某个远程控制授权 `grant` 时，Hub 执行确定性的多级候选链路规划，返回有序的 `candidates` 列表：

1. **优先级 1 — 同局域网直连（LAN Direct，可选，默认开启）**
   - 若被控端 `probeH264Stream` 上报局域网可达地址，且主控端在 800ms 内 TCP/WS 握手成功，则直接走局域网 MRDP/3，不消耗任何 Relay 带宽。
2. **优先级 2 — 账号绑定的私有 RDP Relay**
   - 查找顺序：
     - 同账号远控（主控与被控为同一账号）：取该账号 `is_primary=1` 且 `enabled=1` 的私有 Relay。
     - 同 Hub 跨账号远控：按 `[主控账号私有 Relay, 被控账号私有 Relay]` 依次加入候选（去重）。
     - 跨 Hub 跨账号远控：主控所在 Hub 优先纳入主控私有 Relay；若主控未绑定私有 Relay，通过 HubBus 向目标 Hub 查询被控账号的私有 Relay 候选（由目标 Hub 本地签发双端票据返回）。
   - 若该 Relay 健康状态非永久禁用，Hub 签发该 Relay 的 `host_ticket` 与 `viewer_ticket` 并加入候选队列首位。
3. **优先级 3 — Hub 配置的公有 RDP Relay**
   - 若管理员在「RDP 服务」Tab 注册并启用了外部公有 Relay（且模式为 `external_relay`），按 `priority` 升序将在线的公有 Relay 加入候选队列并签发票据。
4. **优先级 4 — Hub 默认内置通道（兜底）**
   - 始终作为最终兜底项（现有 Hub WebSocket / `RemoteControlOp` 或 Hub 内置 H.264 通道）。

#### 客户端探测与无感降级规则
- 主控端与被控端按候选队列顺序尝试连接 `rdprelay`：
  - **连接超时阈值**：单节点建连 + 双端配对超时 **3.0 秒**。
  - **触发降级的结构化条件**：
    - `ERR_RELAY_UNREACHABLE`（DNS 失败 / TCP 拒绝 / TLS 失败 / 3s 超时）
    - `ERR_RELAY_CAPACITY_FULL`（`rdprelay` 返回房间数已满）
    - `ERR_RELAY_AUTH_FAILED`（密码不同步或票据失效）
    - `ERR_RELAY_PAIR_TIMEOUT`（对端在 5s 内未能连上同一 Relay，例如一方公司防火墙屏蔽了非 443 端口）
  - **降级动作**：立即释放当前尝试，顺延切换到下一个候选通道（如私有 Relay → 公有 Relay → Hub 默认内置通道），并向 Hub 上报 `fallback_reason_code` 更新会话记录；**特殊短路规则**：若 `POST .../dial` 同步回执返回 `target_reason == "rdpd_unavailable"`（被控端未安装或未启用 `maclaw-rdpd` MRDP/3），主控端直接跳过剩余所有 MRDP/3 Relay 候选，一步降级到现有 `RemoteControlOp("desktop_frame")` 兜底通道（总耗时 `<100ms`）。同时在远控视口顶部状态条显示当前链路徽章（如 `私有中继 · 24ms` 或 `Hub默认通道（私有中继不可达已降级）`）。
- **后台健康巡检**：Hub 启动定时巡检任务（每 60 秒对已启用 Relay 发起 `GET /healthz`），实时更新 `health_status`、`last_rtt_ms`、`active_rooms`，既为路由提供参考，也在管理后台与客户端 UI 实时呈现节点状态。

---

### 4.4 Hub API 接口设计

#### 4.4.1 用户侧 API（供 `guiapp`「功能 → 远程控制」调用，需机器/用户登录态）

| 方法与路径 | 说明 |
|---|---|
| `GET /api/remote-control/relays/mine` | 获取当前用户绑定的私有 Relay 列表（含当前激活项、在线状态、RTT、脱敏密码、绑定人数、角色 owner/member）以及当前生效的公有通道说明 |
| `POST /api/remote-control/relays/register` | 注册新私有 Relay 或凭注册密码加入共享已有私有 Relay |
| `DELETE /api/remote-control/relays/{id}/bind` | 解绑当前用户与该私有 Relay 的关系（若 Owner 解绑且无其他成员，可选注销节点） |
| `PUT /api/remote-control/relays/{id}/primary` | 切换当前用户默认使用的私有 Relay |
| `GET /api/remote-control/relays/{id}/password` | 获取该私有 Relay 的明文注册密码（仅已绑定用户可调用，写审计日志） |
| `PUT /api/remote-control/relays/{id}/password` | 修改该私有 Relay 的注册密码（仅 Owner 可调用，联动远端 `rdprelay`） |
| `POST /api/remote-control/relays/{id}/resync` | 当节点被手工重置密码/证书导致失步时，Owner 输入节点当前密码重新校验并同步 Hub 凭据与指纹 |
| `POST /api/remote-control/relays/{id}/probe` | 立即触发一次 Hub → `rdprelay` 连通性与延迟测试 |
| `POST /api/remote-control/grants/{id}/relay-session` | 为指定远控授权规划多级路由候选列表并签发短时效票据（跨 Hub 场景通过 HubBus 协调） |
| `POST /api/remote-control/grants/{id}/relay-session/{sid}/dial` | 主控端连上指定 `attempt_idx` 候选 Relay 后触发 Hub 通知被控端拨号同一房间（带 `epoch` 抢占旧拨号），或上报降级原因 |

#### 4.4.2 管理员侧 API（供 Hub Admin「RDP 服务」Tab 调用，需 Admin Session）

| 方法与路径 | 说明 |
|---|---|
| `GET /api/admin/rdp-relays` | 获取完整视图：默认公有通道模式、公有 Relay 列表、私有 Relay 列表（含各节点绑定用户明细、在线状态、活跃房间数） |
| `POST /api/admin/rdp-relays/public` | 管理员注册一个新的公有 Relay（校验连通性与注册密码） |
| `PUT /api/admin/rdp-relays/public/default` | 设置默认公有通道（切回 `hub_builtin` 或指定某个外部公有 Relay ID） |
| `PUT /api/admin/rdp-relays/{id}` | 编辑 Relay 名称、启用/禁用、优先级 |
| `DELETE /api/admin/rdp-relays/{id}` | 删除/注销指定公有或私有 Relay |
| `GET /api/admin/rdp-relays/{id}/password` | 管理员查看任意 Relay 的明文注册密码（写审计日志） |
| `PUT /api/admin/rdp-relays/{id}/password` | 管理员修改任意 Relay 的注册密码（联动远端 `rdprelay`，可选踢出其他绑定用户） |
| `POST /api/admin/rdp-relays/{id}/resync` | 管理员重新同步失步节点的当前密码与 TLS 证书指纹 |
| `DELETE /api/admin/rdp-relays/{id}/bindings/{user_id}` | 管理员手动解绑某个私有 Relay 下的指定用户 |
| `POST /api/admin/rdp-relays/{id}/probe` | 管理员手动触发健康检查 |

---

## 5. 客户端「功能 → 远程控制」UI 与 Agent 一键安装工具设计

### 5.1 界面布局规划（`RemoteControlPanel.tsx`）
在现有「功能 → 远程控制」页面中新增可折叠/分组卡片 **「私有中继（RDP Relay）」**（位于顶部工具条或主列表上方/侧边抽屉，不打断原有设备列表与邀请操作）：

1. **当前中继状态条**：
   - 未绑定私有 Relay 时：显示 `当前通道：默认公有通道（Hub）`，提供两个主按钮：**「注册已有 Relay」** 与 **「一键安装 Relay」**。
   - 已绑定私有 Relay 时：显示 Relay 名称、Endpoint、实时状态绿/红点与延迟（如 `在线 · 28ms`）、角色徽章（`创建者` / `共享成员`）、说明文案 `账号相关远控优先走此中继，不通时自动降级到默认通道`，提供操作：
     - **「显示（10s）/ 复制」**（默认以 `************` 隐藏显示；点击密码本身或「显示」按钮按需拉取明文并显示 **10 秒** 附实时倒计时，超时自动重新隐藏为 `*` 号；旁侧常驻「复制」按钮方便分享给其他用户共享注册）
     - **「修改密码 / 重新同步」**（仅 Owner 可见，弹窗输入新密码 + 勾选“是否同时解绑其他共享成员”）
     - **「设为默认 / 测试连通 / 解绑」**（支持账号绑定多个私有 Relay 并一键切换主节点）
2. **注册 / 绑定 Relay 弹窗**：
   - 表单字段：`Relay 地址`（如 `https://1.2.3.4:19200` 或 `1.2.3.4:19200`）、`显示名称`（可选）、`注册密码`（必填）。
   - 提示文案：“输入已部署的 Relay 地址和注册密码。若该 Relay 已被他人注册，只要密码正确即可直接共享使用。”
   - 提交时展示进度（“正在校验 Relay 连通性与密码…”），成功后自动刷新状态条。

### 5.2 Hub `/docs/rdprelay` 安装手册与 Agent 一键安装（对齐 `botnode` 安装方式）

#### 5.2.1 Hub 独立安装文档（`GET /docs/rdprelay`）
严格对齐现有 `hub/internal/httpapi/botnode_doc.go` + `botnode.md` 的设计：
- **源码位置**：
  - `hub/internal/httpapi/rdprelay.md`（独立安装与升级运行手册，通过 `//go:embed rdprelay.md` 内嵌到 Hub 二进制）
  - `hub/internal/httpapi/rdprelay_doc.go`（`serveRDPRelayDoc`，复用 `writePlainDoc(w, rdprelayDoc)`）
- **暴露路由**：
  - `GET /docs/rdprelay` 与 `GET /docs/rdprelay.md`（公开只读，不含任何密钥，供安装 Agent 直接读取执行，亦可供管理员手工部署公有 Relay 时查阅）。
- **手册核心章节**（结构对齐 `botnode.md`）：
  1. **环境要求**：Linux `x86_64` / `aarch64`、`systemd`、`git`、`curl`、Go 1.26+（自动安装至 `/usr/local/go`），无需 Docker、无需 Python。
  2. **版本与源码获取**：读取 `$HUB_URL/version`，按与 `botnode.md` 一致的 tag 对齐逻辑获取配套源码到 `/opt/maclaw-src`（或从 Hub/Release 拉取预编译二进制并校验 SHA256），设置 `CGO_ENABLED=0 GOOS=linux GOTOOLCHAIN=local` 编译 `./cmd/maclaw-rdprelay` 并原子替换到 `/opt/maclaw-rdprelay/maclaw-rdprelay`。
  3. **初始化配置与幂等保护**：写入 `/etc/maclaw/rdprelay.env`（`RDPRELAY_LISTEN_ADDR`、`RDPRELAY_PUBLIC_URL`、`RDPRELAY_TLS_MODE=selfsigned|custom|none`（默认 `selfsigned`）、`RDPRELAY_MAX_ROOMS`）；若 `/var/lib/maclaw-rdprelay/rdprelay.db` **已存在**，默认拒绝覆盖（保留既有 `relay_node_id`、证书指纹与注册密码，避免冲断已绑定的共享用户；仅在显式 `--force-reset` 时才重置）；首次安装时通过 `maclaw-rdprelay init --db /var/lib/maclaw-rdprelay/rdprelay.db --password-stdin` 写入调用方传入的 `REGISTER_PASSWORD`（严禁打印到终端/日志）并自动生成 ECDSA 自签名证书。
  4. **配置 systemd 与防火墙**：创建 `/etc/systemd/system/maclaw-rdprelay.service` 并 `enable --now`，自动检测 `ufw`/`firewalld` 放行监听端口。
  5. **健康自检与结束标记**：按当前 `RDPRELAY_TLS_MODE` 验证本机健康接口（默认自签名 TLS 模式使用 `curl -fsSLk https://127.0.0.1:<port>/healthz`，无 TLS 模式使用 `http://`）返回 `"ok":true`，最后一行输出固定协议标记 `RDPRELAY_INSTALL: OK`（升级模式输出 `RDPRELAY_UPGRADE: OK`）；失败则输出 `RDPRELAY_INSTALL: FAILED <原因>`。

#### 5.2.2 输入表单（`RemoteControlPanel.tsx`）
用户点击 **「一键安装 Relay」** 打开安装向导面板：
- **Linux 服务器 IP / 域名**（必填，如 `47.100.xx.xx`）
- **SSH 端口**（默认 `22`）
- **SSH 用户名**（默认 `root`，支持具备 `sudo` 权限的普通用户，复用 `desktopNodePrivilege` 提权检测）
- **SSH 密码**（密码输入框，支持切换显示；明文仅用于本次安装会话，**不落盘、不写入聊天历史、不进入轨迹学习**）
- **高级选项（默认折叠）**：
  - `Relay 名称`（可选，默认 `Relay (<ip>)`）
  - `Relay 监听端口`（默认 `19200`）
  - `公网访问地址 / 域名`（可选；未填时默认 `https://<ip>:<port>`，与 `RDPRELAY_TLS_MODE=selfsigned` 一致；配置自有域名时可填 `https://<domain>:<port>`）
  - `最大并发房间数`（默认 `32`）

#### 5.2.3 Agent 自动化安装与自动注册闭环（`guiapp/rdp_relay_deploy.go`，对齐 `bot_node_deploy.go`）
1. **本地安全生成注册密码**：安装启动前，由 `guiapp` 本地加密随机数生成器生成 24 位高强度随机注册密码（如 `rdpr_7k9m-p2x4-q8v1-n5w3`）。这样既遵守 `botnode` 规范“Agent 严禁打印密码”，又避免从 Agent 自由文本中解析密码（零自然语言正则）。
2. **下发与 `botnode` 同构的 Agent 安装 Prompt**：
   - 指定安装文档地址：`安装文档：<HUB_URL>/docs/rdprelay`
   - 传入服务器 SSH 信息、提权方式、`HUB_URL`、`RELAY_PORT`、`PUBLIC_URL`、`REGISTER_PASSWORD`（声明严禁在对话或日志中打印 SSH 密码与 `REGISTER_PASSWORD`）
   - 说明“这不是安装 Hub 或 Bot 节点，不要修改 desktopd/botnode，不要自己调用 Hub 注册接口，由客户端在健康检查通过后自动注册”。
3. **实时进度与协议标记判定**：
   - 通过 Wails Event（`rdprelay:install:progress`）实时推送阶段日志；
   - 仅依据固定协议标记 `RDPRELAY_INSTALL: OK` / `RDPRELAY_INSTALL: FAILED <原因>` 判定安装成败。
4. **安装完成后自动注册为当前用户的私有 Relay**：
   - 收到 `RDPRELAY_INSTALL: OK` 后，`guiapp` **自动调用 `POST /api/remote-control/relays/register`**，传入 `{ endpoint_url, name, register_password }`；
   - Hub 立即调用该节点的 `/api/v1/relay/verify` 完成连通性与密码核验，创建 `scope='private'` 记录并绑定当前用户为 `owner` 且 `is_primary=1`；
   - 若因云服务器安全组未放行公网端口导致 Hub 侧回连 `/verify` 失败，前端保留本次安装草稿（仅驻留进程内存，不落盘）并高亮展示已生成的 `relay_url` 与 `register_password`（带一键复制），明确提示“Relay 服务已在服务器启动，请先复制保存注册密码并在云厂商安全组放行端口 `<port>`，随后点击「重试注册」或稍后通过「注册已有 Relay」完成绑定”。
5. **完成展示与多用户共享**：
   - 自动注册成功后，界面弹出结果摘要：显示 **已绑定为您的私有 Relay**、**Relay 地址** 与 **注册密码**（支持一键复制）。
   - 其他用户只要拿到该 **Relay 地址** 和 **注册密码**，在自己客户端的「功能 → 远程控制 → 注册已有 Relay」中填入即可直接绑定共享同一台 Relay。

### 5.3 远控视口（`RemoteDesktopViewport.tsx`）链路集成
- 打开远控会话时，先调用 `POST /api/remote-control/grants/{id}/relay-session` 获取有序候选列表。
- 依次尝试 `LAN 直连 → 私有 Relay → 公有 Relay → Hub 默认通道`。
- 顶部工具条增加轻量链路指示标签（Hover 显示完整路径、协议 `MRDP/3`、RTT、码率、是否发生降级及原因）。
- 被控端（`guiapp/remote_control_desktop_bridge.go`）新增 `op="desktop_relay_dial"` 处理器与 `relayDialer`（复用现有 `remote_control.exec` 同步回执通道，自动兼容跨 Hub HubBus）：先快速检查本地 `maclaw-rdpd` 健康与 MRDP/3 可用性（不可用时 50ms 内返回 `{ ok: false, reason: "rdpd_unavailable" }` 供主控端立即降级）；可用时返回 `{ ok: true }` 并异步向本地 `127.0.0.1:19100/v1/mrdp3/stream` 发起连接，显式携带 `input=(operate?1:0)&relay=1&session_id=relay-<room_id>`（直接命中 `rdpd/mrdp3_ws.go` 原生支持的 `q.Get("relay") == "1"` 逻辑，自动启用公网 ABR 码率曲线 `abr.isRelay=true` 与 `mrdp3FramePace`；**复用既有 WebRTC UDP P2P NAT 打洞**：`rdpd/mrdp3_ws.go` 在 `isRelay` 模式下将 `webrtc_signal` 置为 `false` 避免前端发 HTTP 404，但**保持 `webrtc_inband: true`**，主控与被控通过 `rdprelay` 的高优无损 `ControlJSON` 通道带内交换 `webrtc_offer` / `webrtc_answer` / `webrtc_ice_candidate`，打洞成功后自动升级为 `mrdp-video` + `mrdp-ctrl` 双 DataChannel UDP P2P 直连，零中继带宽；仅在对称型 NAT 或 UDP 被封锁时保留在私有 Relay / Hub 默认通道），与远端 `rdprelay /v1/relay/host`（TLS 指纹钉扎）建立双向二进制泵。**多主控并发隔离**：`relayDialer` 按 `grant_id` 维度维护拨号槽位，同一 `grant_id` 内仅由更高 `epoch` 抢占旧拨号，不同 `grant_id`（例如多台设备同时 `view` 查看同一电脑）互不顶掉，并在会话结束时释放各自本地 lease。

---

## 6. Hub 管理后台「RDP 服务」Tab 设计

### 6.1 导航位置与模块规范
严格遵循 `hub/web/admin/MODULES.md` 规范：
- **侧边栏位置**：`hub/web/admin/index.html` 的 `Devices & Channels` (`data-nav-group="devices"`) 分组中，紧跟 `bots`（MBot）之后、与 `bots` 同级新增：
  ```html
  <button data-tab="rdpservice" onclick="openTab('rdpservice')">...</button>
  ```
- **独立前端模块**：`hub/web/admin/rdp-service-tab.js`（纯 ASCII 源码，通过 `AdminTabRegistry.registerTab({ id: 'rdpservice', ... })` 注册，并加入 `admin-lazy-module-loader.js` 与 `admin-lang.js` 多语言词条 `en`/`zh`/`mn`）。
- **交互弹窗规范**：确认/修改密码/删除均使用 `AdminUI.confirmDialog` / `AdminUI.promptDialog` 或内嵌模态框，不使用原生 `window.alert/prompt/confirm`。

### 6.2 页面功能分区

1. **顶部概览卡片（4 格 Metrics）**：
   - 当前公有默认通道（`Hub 内置通道` 或外部公有 Relay 名称）
   - 在线 / 总计公有 Relay 数
   - 在线 / 总计私有 Relay 数
   - 活跃中继会话数 / 已绑定私有 Relay 用户数
2. **公有 Relay（默认通道）管理区**：
   - 明确展示内置项：**Hub 默认通道（内置，永不可删除，作为全局兜底）**，带「设为默认」单选/按钮状态。
   - 工具栏提供 **「+ 注册公有 Relay」** 按钮（输入名称、Endpoint URL、注册密码、优先级；提交前校验连通性与密码）。
   - 公有 Relay 表格列：名称、Endpoint 地址、状态与 RTT、活跃会话/容量、注册密码（默认隐藏，点击「显示/复制」或「修改密码」）、默认标记、操作（设为默认 / 探测 / 启停 / 删除）。
3. **私有 Relay 与绑定用户管理区**：
   - 支持按用户名、Relay 名称/地址、在线状态筛选。
   - 私有 Relay 表格/展开卡片列：
     - **Relay 名称 & Endpoint**（含版本与节点 ID）
     - **创建者（Owner）**
     - **状态 & 负载**（在线/离线、RTT、活跃房间/容量）
     - **注册密码**：默认掩码展示，管理员可点击 **「查看」**（解密显示 + 一键复制）或 **「修改」**（联动远端节点更新密码，可选是否解绑其他共享成员）
     - **绑定用户列表**：直观展示所有共享该私有 Relay 的用户（`Owner` 标徽 + 所有 `Member` 账号及绑定时间），支持管理员对单个成员点击 **「解绑」**
     - **操作**：探测连通性 / 禁用或启用 / 注销删除

---

## 7. 安全与合规设计

| 维度 | 设计措施 |
|---|---|
| **SSH 安装凭据安全** | SSH 密码仅驻留本次安装任务的内存结构体，绝不写入 SQLite、配置文件、日志文件或 `skill_evolution` 轨迹；安装结束立即清零内存引用。 |
| **注册密码存储安全** | Hub 端使用独立主密钥 AES-256-GCM 加密存储 + SHA-256 加盐哈希；`rdprelay` 端仅保存加盐哈希与派生密钥材料；默认列表接口不返回明文，仅授权主体显式点击查看时解密并记审计日志。 |
| **会话数据隔离** | 每个远控房间由 Hub 签发独立 `room_id` 与短时效（5m）HMAC 票据，绑定 `grant_id`、`role`、`permission`；即使多个用户共享同一台 `rdprelay`，彼此房间完全隔离，无法互窥或注入输入。 |
| **只读权限中继层强校验** | `view` 授权在 `rdprelay` 转发层直接拦截 MRDP/3 `InputBatch` / `TextCommit` 帧，防止恶意客户端绕过前端限制。 |
| **防 SSRF 与 DNS Rebinding** | Hub 不仅校验 `endpoint_url` 合法性，所有访问外部 `rdprelay` 的 HTTP Client 均在自定义 `DialContext` 中对**实际解析后的目标 IP**做即时拦截（禁止回环 `127.0.0.0/8`/`::1`、链路本地、云元数据 `169.254.169.254` 及私网网段，防 DNS Rebinding 攻击；管理员可通过 `MACLAW_ALLOW_PRIVATE_RELAY_CIDR` 显式放行内网白名单）；限制单用户注册私有 Relay 数量上限（默认 5 个）。 |
| **跨 Hub 协作** | 跨 Hub 远控的 Relay 路由发现与票据下发统一走 **HubBus** 控制面，且由持有 Relay 记录的 Hub 本地签发票据，对端 Hub 仅拿到短时效 `host_ticket`，永不接触注册密码或 `K_ticket`。 |

---

## 8. 分阶段实施计划与验收标准

### 阶段一：共享引擎 `corelib/rdprelay` 与独立外壳 `cmd/maclaw-rdprelay`
- **交付物**：
  - 将 `hub/internal/remotecontrol/h264_relay.go` 的限流/拥塞队列与 `handoff.go` 的连接即时吊销机制下沉并整合到 `corelib/rdprelay`（MRDP/3 协议感知队列、房间配对、HMAC 票据校验、标准 `http.Handler`），原有 `hub/internal/remotecontrol` 保持兼容包装；
  - Hub 侧挂载 `corelib/rdprelay.Engine` 作为内置默认公有 RDP 通道；
  - `cmd/maclaw-rdprelay/` 独立服务外壳（管理面 `/verify` & `/rotate-password` & `/stats`、SQLite 节点配置、交叉编译脚本 `linux/amd64` & `linux/arm64`）、单元测试与压测。
- **验收**：Hub 内置通道与独立 `maclaw-rdprelay` 共用同一引擎且既有 Hub 单测全部通过；双端 NAT 模拟下 MRDP/3 1080p@30fps 流畅转发；拥塞注入下关键帧优先且输入延迟 < 50ms；`view` 权限输入帧被拦截；改密后旧票据失效。

### 阶段二：Hub 存储、API、路由与健康巡检
- **交付物**：SQLite 迁移（3 张新表）、AES-GCM 密码托管服务、用户侧与管理员侧 REST API、多级路由规划与票据签发（含 HubBus 跨 Hub 支持）、后台 60s 巡检器、完整单测与集成测试。
- **验收**：多用户凭密码共享同一私有 Relay；改密原子联动 `rdprelay`；私有 Relay 离线时自动规划降级候选列表。

### 阶段三：Hub 管理后台「RDP 服务」Tab
- **交付物**：`hub/web/admin/rdp-service-tab.js`、`index.html` 导航项（与 `bots` 同级）、多语言词条、`validate-admin-modules.js` 与 `check-admin.ps1` 校验通过。
- **验收**：管理员可查看/切换公有 Relay（默认 Hub 或外部节点）、查看所有私有 Relay 及其绑定用户、查看/修改注册密码、解绑用户。

### 阶段四：Hub `/docs/rdprelay` 手册、客户端「功能 → 远程控制」集成与 Agent 一键安装自动注册
- **交付物**：
  - Hub 新增 `hub/internal/httpapi/rdprelay.md` 与 `rdprelay_doc.go`（暴露 `GET /docs/rdprelay` 及 `.md`）；
  - `guiapp/rdp_relay_deploy.go`（对齐 `bot_node_deploy.go`，读取 `<HUB_URL>/docs/rdprelay` 调度 Agent 安装，成功后自动调用 Hub 注册为当前用户私有 Relay）；
  - `guiapp` Relay 注册/查密/改密/探活 Wails 绑定、被控端 `relayDialer` 与主控端多级自动降级逻辑、`RemoteControlPanel.tsx` UI、端到端联调测试。
- **验收**：访问 `<HUB_URL>/docs/rdprelay` 可读完整手册；在真实 Linux 服务器上通过 SSH 密码一键安装 `maclaw-rdprelay` 后自动注册为当前用户的私有 Relay 并展示注册密码；其他用户凭该注册密码成功绑定共享同一 Relay；同账号与跨账号远控自动走私有 Relay；手动停止 `rdprelay` 后，3 秒内自动降级走 Hub 默认通道并在界面提示。
