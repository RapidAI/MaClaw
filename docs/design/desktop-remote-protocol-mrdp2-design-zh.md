# 桌面环境服务重构与 MRDP/2 远程桌面协议设计

| 项 | 值 |
| --- | --- |
| 文档版本 | **v13（对齐 `origin/main` `2a92b0b6` 镜像自动打包与 Review 修复闭环）** |
| 文档状态 | Shipped-Baseline（Phase 1 核心、Linux CGO 采集编码、`pion/webrtc/v4` 网关、镜像自动打包 `/usr/bin/maclaw-rdpd` 与远控双模式 UI 均已推送至 `origin/main`；剩余原生平台项见 §12.2） |
| 创建 / 修订日期 | 2026-12-31 |
| 适用范围 | `desktopd` 云桌面容器（`maclaw-gui:2`）、独立桌面服务模块 `maclaw-rdpd`、`desktopd` 宿主机媒体网关、Hub / HubBus 控制面、`MaClawSrv` Bot 控制端、`desktopd /mcp` 外部代理入口、`guiapp` / `mobilebot` 人类接管端；Phase 4 扩展至 Windows/macOS/Linux 宿主机 |
| 参考对标 | RDP（虚拟通道 DVC、硬件光标、动态分辨率、实时剪贴板、高精度滚轮）、网易 UU 远程 / Parsec / RustDesk（UDP/WebRTC 低延迟、脏矩形按需高帧率、自适应码率） |
| 相关文档 | `docs/desktop-h264-takeover.md`、`docs/desktopd-agent-computer-architecture.md`、`docs/desktop-computer-use-cua-upgrades.md`、`docs/desktopd-user-microisolation.md`、`docs/cross-hub-message-bus-design-zh.md` |

> **七轮 Review 修订要点汇总（累计修正 33 项源码、协议与运维细节）**：
> - **Round 1（架构与部署约束，9 项）**：
>   1. 修正安装路径：遵守 `Dockerfile.v2` 契约（禁止放 `/opt`、`/usr/local`），改为 `/usr/bin/maclaw-rdpd` 与 `/usr/lib/maclaw/`。
>   2. 修正动态分辨率基础：`Xvfb` 不支持动态 `XRandR`，改为 `Xorg + xserver-xorg-video-dummy`（保留 `Xvfb` 降级）+ 仅人类接管态缩放 + 300ms 防抖 + `display_epoch` 坐标版本校验。
>   3. 修正微隔离网络架构：容器严禁开放公网 UDP 端口，拆分为「容器内 `maclaw-rdpd` + 宿主机 `desktopd` 单端口边缘媒体网关」。
>   4. 明确单容器多屏模型：每容器 1 个 `maclaw-rdpd` 主进程 + 按 `display_id` 隔离 `DisplayWorker`，空闲屏零 CPU。
>   5. 明确 CPU-only 4 vCPU 算力预算：CPU 节点默认交互上限 30fps（静屏 0fps、只读 10~15fps），有硬件编码器再放开 60fps，保留同屏共享编码器扇出。
>   6. 明确宿主 IME 中文直通实现：基于容器现有 `fcitx5` 环境，通过 `fcitx5` 文本提交桥（`commitString`）实现零剪贴板污染落字，保留原子剪贴板粘贴兜底。
>   7. 增强 `ActAndSettle` 防动画/光标闪烁死等：增加 `min_dirty_area_ratio` 过滤、前置断言 `precondition`、结构化 `settle_reason`。
>   8. 增加源头隐私脱敏：`Observe` 与 `TakeoverHandoffSummary` 在容器内强制屏蔽 `type="password"` / `ROLE_PASSWORD_TEXT`。
>   9. 对齐版本协议与 Redroid 协同：接入 `build_number` / `GET /v1/capabilities`；预留 `Touch` 事件统一 Android 播放器。
> - **Round 2（实现与边缘场景审校，6 项）**：
>   10. 去掉宿主机 UDS bind-mount 依赖：改为宿主机 `desktopd` 通过容器内部端口 `6081` 的**持久多路复用连接池（HTTP/2 或 Yamux）**直连 `maclaw-rdpd`（零存量容器重建，兼容 Firecracker）。
>   11. 长连接权限实时撤销：`desktopd` 网关订阅 HubBus 撤销事件，毫秒级断开或降级活跃 WebRTC/WSS 会话。
>   12. Windows RDP 下 WebView2 硬件解码黑屏防护：Phase 3 WebRTC 明确双渲染路径，Windows RDP 走不可靠 DataChannel Annex B → WebCodecs 软解 → `<canvas>`。
>   13. 多屏独立 D-Bus / PulseAudio / CDP 上下文：`DisplayWorker` 按屏注入专属 `DBUS_SESSION_BUS_ADDRESS`、`PULSE_SERVER` 与 `cdp_port`。
>   14. 高精度平滑滚轮：`ch_input` 同时支持 `wheel_notch` 与 `wheel_smooth`（映射 XInput2 平滑滚动）。
>   15. Bot `ActAndSettle` 幂等键防重复点击：必带 `idempotency_key`（对接 `tool_call_id`），重试绝不二次点击提交/支付按钮。
> - **Round 3（故障模式、休眠生命周期与安全加固，5 项）**：
>   16. 对齐休眠与唤醒不变量（`desktopd/sleep.go`）：只读观看与心跳不重置休眠计时；休眠前广播 `sleeping` 并停止客户端自动重连；禁止对已停容器探测 `6081`。
>   17. 租约权威上移至宿主机 `desktopd`（`desktopd/botdisplay.go`）：权威租约持久化至宿主机 SQLite `mrdp_leases`，屏停或 `maclaw-rdpd` 重启后人类 Handback 永不卡死。
>   18. `maclaw-rdpd` 崩溃自愈与熔断回退：`desktop_supervisor.py` 指数退避守护，30s 内 5 次崩溃触发 `mrdp_degraded` 自动回退旧链路，单屏崩溃互不影响。
>   19. 剪贴板防回声循环与文件传输安全限幅：`readonly` 禁写；`origin_session_id` + `sha256` 防环路；文本 ≤ 1MiB、图片 ≤ 4MiB、单文件 ≤ 100MiB（64KiB 分块 + 路径穿越过滤）。
>   20. 量化可观测性与核心 SLO 指标（第 9 节）。
> - **Round 4（X11 并发安全、CDP 协同、MCP 统一与无状态边界，4 项）**：
>   21. **X11 连接分域与无锁双缓冲帧快照**：每个 `DisplayWorker` 拆分为独立的 `xconn_capture`（XDamage+XShm 写入原子切换的 `latestFrame` 双缓冲）与 `xconn_input`（XTEST+XFixes+XRandR）；`Observe` 截图直接读取 `latestFrame`，彻底规避 libX11 多线程竞态与抓屏/编码争锁。
>   22. **Chromium CDP Browser-Target 复用与 `quiesce` 兼容**：`maclaw-rdpd` 连接 `127.0.0.1:(18000+display)/json/version` 的 Browser 级 CDP 并采用 `Target.attachToTarget(flatten=true)`，与容器内 `loginsync` 和外部 DevTools 并发共存、不抢占 Page 会话；浏览器重启或 `quiesce` flush 时自动断开重连，绝不阻塞 profile 落盘。
>   23. **`/mcp` 透明受益与 `executor_id` 替换保护（对齐 `desktop_tool_rpc.go` 与 `desktopd/mcp.go`）**：`desktopd` 的 `Service` 底层统一路由至 `maclaw-rdpd`，使 `MaClawSrv` 与 `/mcp` 外部代理同步获得低延迟与脱敏收益；`ch_bot_rpc` 严禁承载任何对话历史/记忆字段，响应携带 `executor_id`（容器实例 ID）并区分只读/写动作语义，容器替换时绝不重放写操作。
>   24. **常量时间令牌校验与 `desktopd` 重启无感重连**：`6081` 端口鉴权采用与 `desktopGates` 一致的 `sha256` 摘要索引防时序侧信道；`desktopd` 重启后在下次 `OpenSession`/`Ensure` 时无缝重建 `6081` 连接池，无需重启运行中的用户容器。
> - **Round 5（跨平台编译隔离、容器内存/线程上限与离线测试架构，3 项）**：
>   25. **CGO 构建标签严格隔离**：`corelib/mrdp/` 保持 **100% 纯 Go（零 CGO）**，`rdpd/` 所有 X11/libx264 CGO 绑定严格置于 `//go:build linux && cgo` 并提供纯 Go 桩文件（`//go:build !linux || !cgo`），确保 Windows 开发机与 `CGO_ENABLED=0` CI 下的 `go test ./...` / `go build` 零报错。
>   26. **容器内存与 `libx264` 线程硬帽**：显式钉死编码器参数（`threads=2`、`rc_lookahead=0`、`sync_lookahead=0`、`sliced_threads=1`、`bframes=0`），单屏双缓冲 + 压缩 GOP 缓存上限 ≤ 4MiB，避免多屏并发时 x264 线程与缓冲膨胀触发容器 OOM 或打满 `pids.limit=4096`。
>   27. **离线可测性与分级验证体系**：为 `CaptureBackend` / `InputBackend` / `PerceptionBackend` 提供纯内存 `FakeBackend`，使帧编解码、租约状态机、`ActAndSettle` 脏区过滤、幂等防重、密码脱敏、剪贴板防回声与权限实时撤销均可在 Windows/Linux 无 Xorg 环境下毫秒级跑通 `go test`，辅以容器级端到端冒烟脚本 `desktopd/scripts/smoke_mrdp2.sh`。
> - **Round 6（零改路由握手、文件落盘权限与慢消费者背压，3 项）**：
>   28. **零改 nginx/Hub 路由的子协议握手**：客户端在现有 handoff/viewer 路径上通过 `Sec-WebSocket-Protocol: mrdp.v2, maclaw-h264.v1` 单次握手协商；服务端不回显 `mrdp.v2` 时客户端零重试延迟直接回退 `maclaw-h264/1`，nginx 与 Hub 代理无需新增任何路由规则。
>   29. **`ch_file` 原子落盘、`O_NOFOLLOW` 防符号链接逃逸与 uid 1000 属主对齐**：容器 `USER root` 但桌面应用以 `desktop`（uid 1000）运行；拖放文件采用临时文件原子 `rename` + `O_NOFOLLOW` 校验 + `chown(1000:1000)`，避免浏览器/LibreOffice 无法编辑或删除拖入文件。
>   30. **多通道防阻塞背压与信用流控**：`ch_video` 为每个观看者分配独立 2 帧有界队列（满则仅丢该端 P 帧并置 `need_keyframe`，绝不拖慢共享编码器与其他观看者）；`ch_file` 采用显式信用窗口流控（`FileCredit`），防止 100MiB 文件上传塞满 TCP 发送缓冲导致键鼠与视频延迟飙升。
> - **Round 7（RFC 6455 浏览器兼容、状态机收敛与 fcitx5 插件落地，3 项）**：
>   31. **修正 RFC 6455 浏览器子协议握手失败陷阱**：浏览器 `new WebSocket(url, ['mrdp.v2', ...])` 若遇旧服务端未回显 `Sec-WebSocket-Protocol` 会直接握手报错断连；改为复用现有 `/h264` 路径并携带 `?proto=mrdp2` 查询参数，新网关回发 `MRDP/2` 握手帧、旧 `desktop_supervisor.py` 忽略未知参数并回发 `hello {proto:"maclaw-h264/1"}`，实现零报错单次握手兼容且不改 nginx/Hub 路由。
>   32. **收敛租约状态机（移除孤立状态 `human_assist`）**：统一为 3 个权威持久状态（`idle` / `bot_active` / `human_takeover`），只读观看（`observer`）归属连接角色而非租约状态，消除文档内状态枚举与状态图不一致。
>   33. **明确 `fcitx5` 文本提交三层路由与插件产物**：原生 `fcitx5` 无内置 D-Bus `commitString` 方法；明确在镜像中编译轻量 C++ 插件 `/usr/lib/x86_64-linux-gnu/fcitx5/libmaclaw_ime.so` 监听按屏 Unix Socket 调用 `mostRecentInputContext()->commitString(utf8)`，并采用三层分发（纯 ASCII → XTEST；Unicode + 聚焦 IC → `libmaclaw_ime.so`；无 IC 原始 X11 应用 → 原子剪贴板粘贴兜底）。

---

## 1. 背景与核心理念

桌面环境服务的本质是**「Bot 可操作的远程桌面」**，而人类接管时它就是**「远程控制桌面」**。

过去的两条路径是割裂的：
- **人类接管端**走 `maclaw-h264/1`（`ffmpeg -f x11grab` 抓屏 + Python 解析 FLV + 单条 TCP WebSocket + 物理键码注入），体验明显弱于 RDP / 网易 UU 远程；
- **Bot 控制端**走 `desktopd -> docker exec python3 /desktop_supervisor.py ctl ...`，每次操作冷启动 Python 进程，感知、动作与画面变化检测彼此割裂。

本设计的核心思想是**统一底座、双模消费**：
1. 抽离独立原生常驻服务模块 **`maclaw-rdpd`**（安装在云桌面镜像与后续宿主机安装包内），统一托管虚拟显示、采集编码、光标与输入、剪贴板、文件传输以及 Bot 感知与执行；
2. 宿主机 **`desktopd` 承担统一边缘媒体与控制网关**，持有权威租约状态与 SQLite 审计，对外以单一端口承接 WebRTC/WSS 直连与 HubBus 票据验签，对内通过持久多路复用连接池连接容器内 `maclaw-rdpd`；
3. 制定统一协议 **`MRDP/2`（MaClaw Remote Desktop Protocol v2）**，一套底层引擎同时服务两个消费者（且透明覆盖 `desktopd /mcp` 外部代理）：
   - **人类接管端**：低延迟、按需高帧率（动态 0~30/60fps）、硬件光标零拖影、宿主 IME 中文直通、高精度平滑滚轮、动态分辨率与实时剪贴板；
   - **Bot 控制端**：零 `docker exec`、结构化语义树 + 像素 ROI 混合感知、带幂等键与脏矩形稳定判定的原子动作（`ActAndSettle`）、毫秒级人机无缝交接（`Takeover Diff`）。

---

## 2. 现状根因诊断

基于仓库当前实现（`desktopd/image/desktop_supervisor.py`、`guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx`、`guiapp/frontend/src/components/bots/desktopH264.ts`、`desktopd/viewer.go`、`desktopd/botdisplay.go`、`desktopd/sleep.go`、`desktopd/container_ops.go`、`desktopd/mcp.go`、`MaClawSrv/desktop_tool_rpc.go`、`desktopd/image/Dockerfile.v2`）：

| 维度 | 人类接管痛点 | Bot 控制痛点 | 现有代码根因 |
| :--- | :--- | :--- | :--- |
| **进程模型** | 媒体流、输入注入、网关全挤在 13,600+ 行单文件 Python 脚本中，CPU 波动直接拖慢画面 | 每次 `screenshot`/`ctl`/`a11y`/`file` 都执行一次 `docker exec python3 /desktop_supervisor.py`，单步冷启动 **200~1000ms+** | `desktop_supervisor.py` 承担全部热路径；`desktopd` 通过 `docker exec` 逐次调用 |
| **显示服务与采集** | 默认 15fps，滚动/拖拽发卡；小改动（光标/选区）易被 `mpdecimate` 丢帧或延迟；无法动态改分辨率 | 截图与视频流割裂，等待页面变化靠轮询 `ctl_screen_hash`，慢且耗 CPU | 使用 `Xvfb`（无动态 XRandR）+ `ffmpeg -f x11grab` 固定帧率轮询全屏 + `mpdecimate` 启发式近似，无 **XDamage + XShm** 脏矩形事件驱动 |
| **传输链路** | 丢包时视频与键鼠一起卡死；窗口尺寸变化必须**断开重连 WebSocket** | 经 Hub → desktopd → container 多跳转发，长尾延迟高 | 单条 TCP WebSocket 承载全部流量（TCP 队头阻塞）；无 WebRTC/UDP、无拥塞自适应码率/帧率 |
| **鼠标、滚轮与输入** | 光标烘焙在视频帧内（`-draw_mouse 1`），移动有 150~400ms 拖影；中文输入受限于远程 `fcitx5`；触控板滚动顿挫 | 输入依赖离散 XTEST 模拟或剪贴板中转，无统一坐标系与幂等原子执行反馈 | 无独立硬件光标通道；前端仅发物理键码 `KeyboardEvent.code`；滚轮按 `100px` 整数格折叠 |
| **外设与感知** | 剪贴板靠 `Ctrl+C` 后 250ms 定时器兜底；音视频走分离通道（`/audio` 独立 HTTP 流） | CDP / AT-SPI2 / EWMH / XTEST 拼接松散，无跨层统一元素句柄与坐标版本防漂移 | 未接入 XFixes 剪贴板事件；缺少统一会话内元素句柄与 `display_epoch` |
| **人机交接与撤销** | 租约 0.5s 轮询，抢占与释放有滞后；会话中撤销权限不会立刻断流 | 人类接管操作完成后交还，Bot 不了解接管期间发生了什么变更 | 租约靠状态文件轮询；`viewer.go` 仅在 WS 建连时调 `ConfirmViewer`；无接管增量摘要 |

---

## 3. 全局架构约束对齐

本设计严格遵守仓库全局硬性规范：

1. **控制面与数据面分离（HubBus 规范）**
   - **控制面（强制走 HubBus）**：会话创建、四维权限校验（`view` / `takeover` / `bot_operate`）、实时权限撤销通知、能力协商、签发短时效 `DataGrantTicket` + `DirectURL`、WebRTC SDP/ICE 信令、审计落盘，全部通过 HubBus 路由，严禁私自维护跨 Hub 直连 HTTP 回调。
   - **数据面（直连优先、降级中转）**：人类音视频/键鼠流与 Bot 控制流优先凭 `DataGrantTicket` 直连宿主机 **`desktopd` 边缘媒体网关**（WebRTC ICE/UDP 或直连 WSS）；仅在 NAT/企业防火墙受限时降级经 HubCenter 受限流通道（`relaySem`）或 `HubLink` 隧道中转。
2. **禁止使用 JSON 进行数据持久化与检索**
   - 凡涉及持久化状态（权威租约、会话审计、租约变更历史、连接遥测统计），一律采用 **SQLite 规范化关系表**存储，禁止新增 `.json`/`.jsonl` 状态文件或 `payload_json` 列。网络协议层仅使用二进制帧（数据面）或临时网络传输序列化（控制面信令）。
3. **禁止使用自然语言关键字/正则进行语义判断**
   - 人机抢占、画面稳定（settle）、系统弹窗/登录拦截、动作成功与否，全部由协议结构化字段、状态枚举和操作系统/渲染引擎信号（XDamage、AT-SPI2、CDP、EWMH）驱动，严禁解析自然语言文本作分支判定。
4. **容器微隔离、休眠唤醒与无对话泄漏契约**
   - 遵守 `Dockerfile.v2` 契约：**禁止向 `/opt` 或 `/usr/local` 安装任何镜像文件**；
   - 遵守 `isolation.go` 微隔离契约：容器保留在 `maclaw-desktops` 隔离桥内，**绝不为容器开放公网 UDP/TCP 端口**；
   - 遵守 `sleep.go` 唤醒契约：仅 `bot-desktop` 与 `human-wake` 可唤醒休眠容器，探测、心跳与只读观看绝不阻止休眠或触发唤醒；
   - 遵守 `desktop_tool_rpc.go` 状态与计算分离契约：`MRDP/2` 的 `ch_bot_rpc` 严禁传输任何对话历史、用户记忆或 `send_to_user` 文本，容器只执行纯工具调用。

---

## 4. 总体架构（分层解耦：容器守护进程 + 宿主机媒体网关）

```mermaid
flowchart LR
    subgraph Clients["客户端（双模消费者）"]
        Human["人类接管端<br/>guiapp / Web / mobilebot"]
        Bot["Bot 控制端<br/>MaClawSrv / 外部 MCP Agent"]
    end

    subgraph ControlPlane["控制面（HubBus）"]
        HubBus["HubBus / HubCenter<br/>权限校验 · 实时撤销 · DataGrantTicket · ICE 信令"]
    end

    subgraph Host["宿主机：desktopd 边缘媒体与控制网关"]
        GW["desktopd MRDP Gateway + /mcp<br/>单端口 WebRTC (ICE/SRTP/DC) + 直连 WSS<br/>权威租约协调器 · 实时撤销 · 持久连接池 · SQLite"]
    end

    subgraph Container["受控容器（maclaw-desktops 微隔离桥，零公网端口）"]
        Init["desktop_supervisor.py (PID 1)<br/>守护 maclaw-rdpd · 指数退避重启 · 熔断回退"]
        Daemon["maclaw-rdpd (/usr/bin/maclaw-rdpd)<br/>单容器单主进程 · 按 display_id 隔离 Worker<br/>端口 6081 (sha256 摘要鉴权)"]
        Xsrv["Xorg + dummy 驱动<br/>xconn_capture (XDamage+XShm)<br/>xconn_input (XTEST+XFixes+XRandR+XI2)"]
        IME["fcitx5 文本提交桥<br/>按屏独立 D-Bus · commitString(utf8)"]
        Auto["常驻感知池<br/>Browser 级 CDP (flatten) · AT-SPI2 · EWMH"]
        Init -.->|"守护/熔断"| Daemon
        Daemon --- Xsrv
        Daemon --- IME
        Daemon --- Auto
    end

    Human <-->|"控制面信令 / 票据"| HubBus
    Bot <-->|"控制面信令 / 票据"| HubBus
    HubBus <-->|"节点注册 / 撤销广播 / 票据公钥"| GW

    Human <==>|"数据面 L1: WebRTC (SRTP+DC)<br/>L2: 直连 WSS · L3: HubRelay/HubLink"| GW
    Bot <==>|"数据面: 持久双向流 / /mcp"| GW
    GW <==>|"持久多路复用连接池 (containerIP:6081)<br/>仅对 running 容器建连 · 零 docker exec"| Daemon
```

### 关键架构决策说明
1. **宿主机 `desktopd` 终结 WebRTC/WSS**：整台宿主机只需开放 **1 个 UDP 端口（ICE/Mux）+ 复用现有 HTTPS/WSS 端口**，100% 兼容 `maclaw-desktops` 隔离防火墙与 `HubLink` 内网穿透，无容器端口爆炸。
2. **容器内部端口 `6081` 持久连接池（零存量容器重建）**：宿主机 `desktopd` 对每个运行中容器维护 1 条持久多路复用连接（HTTP/2 或 Yamux，鉴权采用与 `desktopGates` 一致的 `sha256` 摘要索引防时序攻击），本地桥接 RTT < 0.5ms；`desktopd` 重启后在下次 `OpenSession`/`Ensure` 自动无感重建连接池，不重启用户容器；未来迁往 Firecracker VM 时无缝切至 `vsock` / VM 私有 TCP。
3. **权威租约归宿主机 `desktopd`**：租约按 `(tenant_id, user_id, bot_key)` 持久化于宿主机 SQLite，不绑定容器内存态；即使某 bot 屏幕停止或 `maclaw-rdpd` 重启，人类交还（Handback）永远成功。

---

## 5. 独立服务模块设计：`maclaw-rdpd`

### 5.1 模块布局、构建、安装与崩溃自愈

- **仓库目录规划**：
  - `corelib/mrdp/`：**100% 纯 Go（零 CGO）**协议库（16B 二进制帧编解码、通道多路复用、租约状态机、错误码、Ticket 结构），被 `desktopd`、`MaClawSrv`、`maclaw-rdpd`、`guiapp` 共享，确保任何平台 `CGO_ENABLED=0` 构建与单测零依赖。
  - `rdpd/`：`maclaw-rdpd` 服务端实现（平台抽象 `CaptureBackend` / `InputBackend` / `PerceptionBackend`；Linux X11/XDamage/XFixes/XRandR/XI2/libx264 CGO 绑定严格使用 `//go:build linux && cgo` 隔离，并提供 `//go:build !linux || !cgo` 桩实现以保障 Windows 开发机与跨平台构建；Phase 4 新增 Windows/macOS 实现）。
  - `cmd/maclaw-rdpd/`：可执行入口，嵌入统一构建元数据（`-X main.serviceVersion/serviceCommit/serviceBuiltAt`）。
- **构建与安装（云桌面镜像）**：
  - 在 `desktopd/image/Dockerfile.v2` 中新增多阶段构建 `FROM ${BASE_IMAGE} AS rdpd-builder`（复用同一 `debian:bookworm` 与 `APT_MIRROR`，兼容 Docker 20.10 legacy builder）。
  - 安装路径：**`/usr/bin/maclaw-rdpd`**，fcitx5 桥接组件放 `/usr/lib/maclaw/`（严禁触碰 `/opt` 与 `/usr/local`）。
- **单容器多屏与按屏上下文隔离**：
  - 每容器仅启动 **1 个 `maclaw-rdpd` 主进程**，按 `display_id`（`:10` owner、`:11` bot1、`:12` bot2…）动态创建/销毁隔离的 `DisplayWorker`。
  - **按屏独立会话环境**：`DisplayWorker` 挂载屏幕时接收该屏专属 `DisplayContext { display, dbus_session_bus_addr, pulse_server, cdp_port, screen_token }`，严禁继承 PID 1 环境变量。
  - **空闲零消耗**：某 bot 屏幕停止或无观看者且无活跃 Bot 会话时，立即销毁其采集/编码/AT-SPI 协程。
- **崩溃自愈与熔断回退**：
  - 容器内 `desktop_supervisor.py` 以指数退避（200ms → 1s → 5s）守护 `maclaw-rdpd`；
  - 30s 内连续异常退出 5 次触发熔断并标记 `mrdp_degraded`，`desktopd` 感知后自动平滑回退至 `maclaw-h264/1` + 旧 `ctl` 路径；
  - CGO / X11 异常在 `DisplayWorker` 边界隔离，单个 bot 屏故障不波及同容器其他屏。

### 5.1.1 跨平台安装与自配置方案（Windows / macOS / Linux 宿主机）

结合仓库现有三端分发形态（`build/windows/installer/*.nsi`、`build/scripts_universal/*` `.pkg`、`build/linux/package_appimage.sh` AppImage 及 `Ins-maclaw`），统一抽出一套幂等的 Go 安装/校验逻辑（`corelib/mrdp/install/`），按平台差异化落地：

| 平台 | 分发形态 | 安装与注册时机 | 运行会话与权限模型 | 升级与卸载 |
| :--- | :--- | :--- | :--- | :--- |
| **Windows** | NSIS 安装包 `<Brand>-Setup.exe`（`build/windows/installer/`） | **安装器阶段完成**：打包 `maclaw-rdpd.exe` 至安装目录，同步配置防火墙放行规则；**与主程序同证书 Authenticode 签名** | **双模式避免 Session 0 黑屏**：<br/>• **默认用户态模式**：安装器注册当前用户登录自启（或由 `maclaw-gui` 拉起），运行在交互会话 Session 1+，零 UAC 即可用 DXGI + SendInput + UIA；<br/>• **可选系统服务模式**（需操控 UAC 弹窗/锁屏时）：NSIS 以管理员权限安装至 `Program Files` 受信任目录（满足 `uiAccess=true` 签名+路径强制要求），注册轻量 Windows Service（Session 0），经 `WTSQueryUserToken` + `CreateProcessAsUser` 在活动交互会话拉起高权限 `maclaw-rdpd.exe --worker` | 覆盖安装前停服务/进程并替换二进制；卸载脚本自动移除服务、自启项与防火墙规则 |
| **macOS** | Universal `.pkg`（`build/scripts_universal/`） | **`.pkg` `postinstall` 阶段完成**：随 App 安装至 `<Brand>.app/Contents/Helpers/maclaw-rdpd`（**必须随 `.app` 统一 Hardened Runtime 签名与公证，不得解压到外部目录，否则 TCC 权限在每次升级后失效**），写入并加载 **LaunchAgent**（`~/Library/LaunchAgents/com.maclaw.rdpd.plist`） | 必须运行在**图形用户会话（LaunchAgent，绝不用 LaunchDaemon）**，否则无法调用 `ScreenCaptureKit` 与 `CGEvent`/`AXUIElement`；首次启用远控时由 `maclaw-gui` 检测并引导用户授予「屏幕录制」与「辅助功能」TCC 权限 | `.pkg` 升级时 `preinstall` `bootout` 旧 Agent、`postinstall` 重新 `bootstrap`；因签名 Team ID 一致，升级免重复授权 TCC；卸载清理 plist |
| **Linux（桌面 AppImage）** | AppImage（`build/linux/package_appimage.sh`，目标含 Ubuntu 24.04/26.04，无传统 `postinstall` 钩子） | **由主程序 `maclaw-gui` 自动处理**（`Ins-maclaw` 共用 `corelib/mrdp/install/` 预置）：<br/>1. `maclaw-rdpd` 内置打包在 `$APPDIR/usr/bin/maclaw-rdpd`；<br/>2. 若系统路径 `/usr/bin/maclaw-rdpd` 不存在或版本落后，原子释放至稳定目录 `~/.local/lib/maclaw/maclaw-rdpd`（绝不直接指向临时 FUSE `/tmp/.mount_*`）；<br/>3. 写入 `~/.config/systemd/user/maclaw-rdpd.service`（声明 `After=graphical-session.target`、`PartOf=graphical-session.target`），启动前由主程序执行 `systemctl --user import-environment DISPLAY WAYLAND_DISPLAY XAUTHORITY`，无 `systemd --user` 时自动降级为 XDG autostart 或主程序子进程守护 | **X11 / Wayland 双后端自动适配**：<br/>• **X11 会话**：直接复用容器同款 XDamage + XShm + XFixes + XTEST 后端；<br/>• **Wayland 会话（Ubuntu 24.04/26.04 默认）**：走 **XDG Desktop Portal（`RemoteDesktop` + `ScreenCast` → PipeWire 视频流 + `libei`/Portal 输入）**，将 Portal `restore_token` 持久化至本地 SQLite（零 JSON），避免每次重启重复弹出系统共享授权框 | AppImage 替换后主程序首次启动自动比对 `build_number` 原子升级并 `restart`；设置页提供一键「修复/重装/卸载桌面服务」入口 |
| **Linux（云桌面容器）** | Docker 镜像 `maclaw-gui:2`（`Dockerfile.v2`） | 镜像构建阶段直接安装至 `/usr/bin/maclaw-rdpd`（严禁放 `/opt`、`/usr/local`） | 容器内 `desktop_supervisor.py` 守护，监听内部端口 `6081` | 随镜像滚动升级，旧镜像自动回退 `maclaw-h264/1` |

> **关键设计原则（三端一致）**：
> - **启动自检**：三端 `maclaw-gui` 启动时均运行轻量的 `EnsureRDPDInstalled()` 自检（校验版本、服务存活、权限就绪），防杀软误删、便携移动或版本滞后；
> - **物理机本机 IPC 隔离（防本地端口劫持/DNS Rebinding）**：物理宿主机（Windows/macOS/Linux 桌面）不运行 `desktopd`，由 `maclaw-gui` 充当 HubBus 边缘代理；此时 `maclaw-rdpd` **严禁监听未鉴权的 `127.0.0.1` TCP 端口**，必须绑定**当前用户独占 IPC**——Linux/macOS 使用 `0600` 权限 Unix Socket（`~/.maclaw/run/rdpd.sock`），Windows 使用限定当前用户 SID + SYSTEM DACL 的命名管道（`\\.\pipe\maclaw-rdpd-<userSID>`），并叠加每次启动随机 256-bit 令牌校验。

### 5.2 虚拟显示升级：`Xorg + dummy` 替代 `Xvfb`

- 在 `maclaw-gui:2` 安装 `xserver-xorg-core` + `xserver-xorg-video-dummy`（纯软件渲染，内存/启动与 `Xvfb` 同量级），支持 `1024×640` ~ `2560×1440` 动态 `XRandR` 分辨率切换。
- `maclaw-rdpd` 启动 `DisplayWorker` 时探测 `XRandR >= 1.4`；在旧容器 `Xvfb` 下自动关闭 `dynamic_resize` 能力位并回退编码端 `scale` 缩放。

### 5.3 五大核心子引擎

#### 1) Display & Capture Engine（X11 连接分域 + 双缓冲快照 + 自适应编码）
- **X11 并发安全分域**：每个 `DisplayWorker` 持有两条独立 X11 连接——`xconn_capture`（专责 `XDamage` + `XShmGetImage`）与 `xconn_input`（专责 `XTEST` + `XFixes` + `XRandR` + `XI2`），彻底避免 libX11 多线程竞态与死锁。
- **无锁双缓冲帧快照（`latestFrame`）**：`xconn_capture` 收到脏矩形时将最新 RGBA 帧写入双缓冲并原子切换指针；视频编码器与 Bot `Observe` 截图直接读取 `latestFrame`（零额外 X11 往返，不互抢锁）。
- **CPU-only 宿主机算力预算与动态帧率**：
  - 硬件编码（VAAPI / NVENC / QSV）或 ≥8 vCPU：人类交互上限 **60fps**；
  - CPU-only 小核节点（现网 4 vCPU）：人类交互上限 **30fps**（静屏自动降至 **0~1fps**），被动只读观看上限 **10~15fps**；
  - **同屏共享编码器扇出**：同一 `(display_id, profile)` 的多个观看者共享 1 个编码器实例；
  - **进程内低延迟编码与资源硬帽**：直调 `libx264`（`ultrafast` + `zerolatency` + `threads=2` + `rc_lookahead=0` + `sync_lookahead=0` + `sliced_threads=1` + `bframes=0` + 动态码率/QP），单屏双缓冲与压缩 GOP 缓存硬帽 ≤ 4MiB，消除 `ffmpeg` 子进程解析开销并防止多屏并发触发容器 OOM 或线程膨胀。
- **受控动态分辨率（防抖与防 Bot 漂移）**：
  - 仅允许 `role == human_takeover` 且桌面/平板大屏客户端触发 `ResizeDisplay`；只读观察者与移动端窄屏走编码端缩放；
  - 300ms 防抖、合法区间限幅（`1024×640` ~ `2560×1440`，偶数对齐），每次变更递增单调 **`display_epoch`** 并广播，**不断流、不重连**。

#### 2) Cursor & Input Engine（光标与输入引擎）
- **独立硬件光标通道（对标 RDP）**：通过 `XFixesSelectCursorInput` 监听光标形状变化，按内容哈希生成 `cursor_id`，客户端缓存后本地渲染，实现 **0ms 跟手移动**；客户端支持独立光标时关闭视频内光标绘制。
- **宿主 IME / Unicode 文本直通（三层路由、零剪贴板污染）**：
  - 客户端捕获本地输入法 `compositionend` / `beforeinput` 事件并发送 `TextCommit{utf8}`；
  - **L1（纯 ASCII 可打印字符）**：直接经 `xconn_input` XTEST 注入，零 IM 依赖；
  - **L2（Unicode / 中文主路径）**：在 `Dockerfile.v2` 编译极简 C++ `fcitx5` 插件（`/usr/lib/x86_64-linux-gnu/fcitx5/libmaclaw_ime.so` + `/usr/share/fcitx5/addon/maclaw-ime.conf`，约 120 行，监听按屏 Unix Socket），由 `maclaw-rdpd` 直接调用 `instance->mostRecentInputContext()->commitString(utf8)`，原生支持 Chromium / GTK3·4 / Qt5 / LibreOffice / xfce4-terminal；
  - **L3（兜底路径）**：当焦点窗口无活跃 InputContext（极少数原始 X11 应用）时，自动退回「原子保存剪贴板 → 写入 UTF-8 → 注入粘贴 → 还原剪贴板」。
- **高精度平滑滚轮 + 防卡键**：
  - 同时支持离散滚轮 `wheel_notch` 与高精度平滑滚轮 `wheel_smooth`（映射 XInput2 平滑滚动）；
  - 按会话维护按下键集合，失焦、租约转移或心跳超时（1.5s）自动精确释放所有按下键。

#### 3) Bot Automation & Perception Engine（Bot 感知与执行引擎）
- **常驻长连接池与 Browser 级 CDP 共存**：
  - 每个 `DisplayWorker` 常驻维护该屏专属 AT-SPI2（DBus）、EWMH 窗口管理器及 Chromium CDP 连接；
  - **CDP 连接规范**：连接 `127.0.0.1:(18000+display)/json/version` 获取的 **Browser-level `webSocketDebuggerUrl`**，通过 `Target.attachToTarget(flatten=true)` 多路复用页面会话，与容器内 `loginsync` 及外部 DevTools 并发共存、不抢占 Page 通道；Chromium 重启或 `quiesce` profile flush 时自动断开重连，绝不阻塞浏览器优雅退出。
- **混合感知（`Observe`）与源头脱敏**：
  - 一次调用返回：`executor_id`、`display_epoch`、屏幕尺寸、活动窗口列表、融合结构化 UI 树（Chrome CDP DOM + AT-SPI2，每节点含会话内稳定 `handle`、角色、状态位、逻辑像素与 `[0..1]` 归一化 `bbox`），以及直接取自 `latestFrame` 的全屏或 ROI 裁剪图。
  - **源头隐私脱敏**：在 `maclaw-rdpd` 出口处强制屏蔽 HTML `input[type="password"]` 与 AT-SPI `ROLE_PASSWORD_TEXT` 的 `value/text`（输出 `redacted: true`），凭据绝不离开容器。
- **幂等原子动作 + 防动画死等稳定判定（`ActAndSettle`）**：
  - **幂等键（`idempotency_key`）与容器替换语义**：对接 `MaClawSrv` 的 `tool_call_id`；`DisplayWorker` 维护近期 64 条结果 LRU 缓存，重试直接返回原结果或 `ERR_ACTION_IN_FLIGHT`；响应携带 `executor_id`，配合 `MaClawSrv` 区分只读/写操作语义，容器替换时绝不重放写点击；
  - **前置断言（`precondition`）**：校验 `{ display_epoch, active_window_id? }`，画面尺寸或焦点漂移立即返回 `ERR_PRECONDITION_FAILED`；
  - **防动画/光标闪烁死等**：`settle_policy` 支持 `quiet_ms`、`max_wait_ms`、`min_dirty_area_ratio`（如 `0.002`，过滤闪烁光标/小图标）、`wait_for_first_change_ms`、`watch_cdp_network_idle`；返回明确 `settle_reason`（`quiet` / `cdp_idle` / `timeout_animated` / `no_change`）、`dirty_bbox`、窗口/URL 变更及稳定后截图。

#### 4) Session, Sleep & Arbitration Engine（会话、休眠与人机仲裁引擎）
- **毫秒级事件驱动租约（宿主机权威 + 容器执行）**：权威租约状态收敛为 3 态：`idle` / `bot_active` / `human_takeover`（只读观看 `observer` 属于连接角色，不持有租约），权威状态落在宿主机 `desktopd`（SQLite 持久化），变更即时同步至 `maclaw-rdpd` 并经 `ch_control` 广播给所有端。
- **实时权限撤销**：`desktopd` 网关订阅 HubBus 撤销事件；权限收回时毫秒级断流或降级为 `readonly` 并释放所有按下键。
- **休眠与唤醒隔离**：
  - 仅 `ch_input`（有效人类输入）与 `ch_bot_rpc`（活跃 Bot 动作）推进容器空闲计时器；`readonly` 观看与 `ch_control` 心跳**不阻止休眠**；
  - 休眠停容器前，`desktopd` 向所有活跃 `MRDP/2` 客户端广播 `DisplayStateChanged{state: "sleeping"}` 并主动关闭该容器连接池，客户端展示休眠态并停止自动重连；
  - `desktopd` 绝不对已停止容器探测 `6081` 端口，严守 `bot-desktop` / `human-wake` 唤醒门禁。
- **接管增量回传（`TakeoverHandoffSummary`）**：人类点击「交还给 Bot」时，自动汇总接管期间的焦点窗口变化、浏览器当前 URL、起止 `display_epoch`、最新稳定截图与脱敏 UI 树摘要，交付 Bot 无缝衔接。

#### 5) Virtual Channels（多路虚拟通道与安全限幅）

| Channel ID | 名称 | 可靠性策略 | 优先级 | 职责与安全边界 |
| :--- | :--- | :--- | :--- | :--- |
| `0x01` | `ch_control` | 可靠有序 | 最高 | 能力协商、心跳、租约、权限撤销、休眠通知、`ResizeDisplay`、`display_epoch`、错误通知 |
| `0x02` | `ch_input` | 可靠有序 | 高 | 键鼠、离散/平滑滚轮、多点触控、宿主 IME `TextCommit`、防卡键释放（`readonly` 禁写） |
| `0x03` | `ch_cursor` | 可靠有序（形状）/ 最新优先（位置） | 高 | 光标形状缓存（`cursor_id`）、热点坐标、显隐状态 |
| `0x04` | `ch_video` | 半可靠/最新优先（SRTP / 不可靠 DC / 每端 2 帧有界队列） | 中 | H.264 / H.265 / AV1 视频帧、关键帧请求（PLI）、拥塞反馈；**慢消费者满队只丢本端 P 帧并置 `need_keyframe`，绝不阻塞共享编码器** |
| `0x05` | `ch_audio` | 半可靠/低延迟（Opus） | 中 | 48kHz/20ms Opus 音频流（Phase 2 兼容 `/audio`，Phase 3 合并至 WebRTC 同源时钟） |
| `0x06` | `ch_clipboard` | 可靠有序 | 低 | `XFixes SelectionNotify` 实时双向剪贴板；**`readonly` 禁写；带 `origin_session_id` + `sha256` 防回声死循环；文本 ≤ 1MiB、图片 ≤ 4MiB** |
| `0x07` | `ch_file` | 可靠有序（64KiB 分块 + `FileCredit` 信用窗口流控） | 低 | 拖放文件直传；**`readonly` 禁写；单文件 ≤ 100MiB；`O_NOFOLLOW` 防符号链接逃逸 + 原子 `rename` + `chown(1000:1000)`；绝不阻塞输入与视频** |
| `0x08` | `ch_bot_rpc` | 可靠有序（多路复用 ReqID） | 高 | Bot 专用 `Observe`、`ActAndSettle`、`SubscribeEvents`、`TakeoverHandoffSummary`（零对话/记忆载荷） |

---

## 6. `MRDP/2` 协议规范与客户端渲染适配

### 6.1 分级传输策略（直连优先，平滑降级）

| 层级 | 传输机制 | 适用场景 | 降级条件 |
| :--- | :--- | :--- | :--- |
| **L1（首选）** | **WebRTC（ICE/DTLS/SRTP + DataChannel）** | 人类远程接管（PC / Web / Mobile），经宿主机 `desktopd` 网关终结 | ICE 建连超时（3s）或 UDP 被防火墙阻断时自动降级 L2 |
| **L2（次选）** | **直连 WSS / QUIC（二进制帧）** | UDP 受限环境、局域网 `DirectBase`、或同机房 `MaClawSrv → desktopd` Bot 通道 | 宿主机位于 NAT 后无法直连时自动降级 L3 |
| **L3（兜底）** | **HubCenter 限流中转 WSS / `HubLink` 隧道 / `maclaw-h264/1`** | 内网部署无公网 IP 或旧版容器镜像 | 始终可用，100% 向后兼容 |

- **零改路由、零报错协议协商**：L2/L3 WebSocket 复用现有 handoff/viewer 的 `/h264` 路径并附加 `?proto=mrdp2` 查询参数（不使用 `Sec-WebSocket-Protocol`，避免浏览器在旧服务端未回显子协议时按 RFC 6455 直接报错断连）；支持 `MRDP/2` 的网关以 `MRDP/2` `HelloAck` 响应，旧版 `desktop_supervisor.py` 忽略未知参数并照常回复 `{"type":"hello","proto":"maclaw-h264/1",...}`，客户端据此单次握手零重试自动回退，nginx 与 Hub 反向代理无需新增任何路由规则。

### 6.2 客户端渲染双路径（防范 Windows RDP 与 Android WebView 黑屏/抖动）

| 客户端环境 | 推荐视频传输与解码路径 | 原因 |
| :--- | :--- | :--- |
| **常规 PC 桌面 / 浏览器** | L1 WebRTC SRTP → `<video>`（或 WebCodecs `no-preference` → `<canvas>`） | 最低延迟，支持原生硬件解码 |
| **Windows RDP 会话下的 `guiapp`（`DesktopH264PreferMSE()==true`）** | L1 WebRTC **不可靠 DataChannel（`ch_video` Annex B）** 或 L2 WSS → `VideoDecoder({ hardwareAcceleration: 'prefer-software' })` → `<canvas>` | Windows RDP 下硬件解码 `VideoFrame` 与 `<video>` 叠加层均会合成黑屏，必须显式走软解 Canvas |
| **Android WebView（`mobilebot`）** | L1 WebRTC SRTP → `<video>` 或 L2/L3 MSE `<video>` | Android WebView 的 `canvas.drawImage(VideoFrame)` 会退化为 16 位抖动噪点，走 `<video>` 原生 MediaCodec |

### 6.3 二进制帧格式（L2 WSS / QUIC 与 DataChannel 通用）

```text
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|  Version (8)  |  Channel (8)  |   MsgType (8) |   Flags (8)   |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                         Seq / ReqID (32)                      |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                      Timestamp_us (32, mod)                   |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                        PayloadLength (32)                     |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
|                      Payload (variable...)                    |
+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
```

- `Version`: `0x02`（`MRDP/2`）。
- `Flags`: bit0=`KEYFRAME`, bit1=`COMPRESSED`, bit2=`END_OF_STREAM`, bit3=`URGENT`。
- `ch_video` / `ch_input` / `ch_cursor` 采用定长二进制结构体载荷；`ch_control` / `ch_bot_rpc` 采用紧凑结构化编码（Protobuf 或临时 JSON 载荷）。

### 6.4 核心协议原语

1. **能力协商（`Hello` / `HelloAck`）**
   - 客户端声明：`codecs`、`hw_cursor`、`ime_commit`、`dynamic_resize`、`smooth_wheel`、`touch`、`audio_opus`、`prefer_sw_canvas`、`role`（`human` / `bot` / `observer`）。
   - 服务端返回：选定配置、`executor_id`、`display_epoch`、当前分辨率/DPI、`monitors: [{ id, name, x, y, width, height, scale_factor, primary }]`（云容器单屏即 1 项，物理机多屏含混合 DPI 缩放比）、`display_state`（`running` / `sleeping` / `starting`）、当前租约状态、服务端能力位与版本号。
2. **人类控制原语**
   - `SelectMonitor { monitor_id }`（物理机多屏切换单屏或全屏视图，对标 UU 远程/RDP）
   - `ResizeDisplay { width, height, dpi }` → `DisplayResized { display_epoch, width, height, dpi }`
   - `CursorShape { cursor_id, width, height, hotspot_x, hotspot_y, format, pixels }` / `CursorSet { cursor_id, visible }`
   - `InputBatch { seq, display_epoch, events: [Move|ButtonDown|ButtonUp|WheelNotch|WheelSmooth|Touch|KeyDown|KeyUp|ReleaseAll] }`
   - `TextCommit { text_utf8, replace_len? }`
   - `ClipboardOffer { mime_types[], serial, origin_session_id, content_sha256 }` / `ClipboardData { mime, bytes, origin_session_id, content_sha256 }`
   - `Telemetry { rtt_ms, loss_rate, decode_queue, render_fps, suggested_bitrate_kbps }`
3. **Bot 专用原语（`ch_bot_rpc`）**
   - `Observe { include_windows, include_a11y, include_cdp, screenshot_mode, roi?, max_depth }`
   - `ActAndSettle { idempotency_key, precondition?, actions[], settle_policy, return_screenshot }`
   - `SubscribeEvents { mask: window_focus | dialog_opened | screen_dirty | lease_changed | display_state }`
   - `TakeoverHandoffSummary {}`

### 6.5 人机租约状态机

```mermaid
stateDiagram-v2
    [*] --> idle
    idle --> bot_active: Bot ClaimLease
    idle --> human_takeover: Human Takeover (authorized)
    bot_active --> human_takeover: Human Preempt / Bot RequestTakeover
    human_takeover --> bot_active: Human Handback (附 TakeoverHandoffSummary)
    human_takeover --> idle: Human Disconnect / Release / Revoked / DisplayStopped
    bot_active --> idle: Bot Release / Run Finished / DisplayStopped
```

### 6.6 结构化错误码
- 鉴权与票据：`ERR_UNAUTHORIZED`、`ERR_TICKET_EXPIRED`、`ERR_TICKET_REVOKED`、`ERR_SCOPE_DENIED`
- 租约与并发：`ERR_LEASE_HELD_BY_HUMAN`、`ERR_LEASE_HELD_BY_BOT`
- 显示与坐标：`ERR_DISPLAY_ASLEEP`、`ERR_DISPLAY_UNAVAILABLE`、`ERR_DISPLAY_EPOCH_MISMATCH`、`ERR_RESIZE_REJECTED`
- Bot 执行：`ERR_HANDLE_STALE`、`ERR_PRECONDITION_FAILED`、`ERR_ACTION_IN_FLIGHT`、`ERR_SETTLE_TIMEOUT`
- 媒体与安全：`ERR_CODEC_UNSUPPORTED`、`ERR_RATE_LIMITED`、`ERR_PAYLOAD_TOO_LARGE`、`ERR_FILE_PATH_INVALID`

---

## 7. 持久化数据模型（SQLite，零 JSON 存储）

宿主机 `desktopd` 将权威租约、会话与审计写入本地 SQLite 关系表（严禁 `.json`/`.jsonl` 或整对象 JSON 列）：

```sql
CREATE TABLE IF NOT EXISTS mrdp_leases (
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    bot_key           TEXT NOT NULL, -- '' 表示 owner 屏幕
    state             TEXT NOT NULL, -- 'idle' | 'bot_active' | 'human_takeover'
    holder_role       TEXT NOT NULL,
    holder_id         TEXT NOT NULL,
    display_epoch     INTEGER NOT NULL DEFAULT 1,
    updated_at_ms     INTEGER NOT NULL,
    expires_at_ms     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, user_id, bot_key)
);

CREATE TABLE IF NOT EXISTS mrdp_sessions (
    session_id        TEXT PRIMARY KEY,
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    display_id        TEXT NOT NULL,
    client_role       TEXT NOT NULL, -- 'human' | 'bot' | 'observer'
    transport_layer   TEXT NOT NULL, -- 'webrtc' | 'wss_direct' | 'hub_relay'
    video_codec       TEXT NOT NULL,
    width             INTEGER NOT NULL,
    height            INTEGER NOT NULL,
    started_at_ms     INTEGER NOT NULL,
    ended_at_ms       INTEGER NOT NULL DEFAULT 0,
    end_reason_code   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS mrdp_lease_events (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    bot_key           TEXT NOT NULL,
    from_state        TEXT NOT NULL,
    to_state          TEXT NOT NULL,
    actor_role        TEXT NOT NULL,
    actor_id          TEXT NOT NULL,
    reason_code       TEXT NOT NULL,
    occurred_at_ms    INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_mrdp_sessions_user ON mrdp_sessions(tenant_id, user_id, started_at_ms);
CREATE INDEX IF NOT EXISTS idx_mrdp_lease_events_key ON mrdp_lease_events(tenant_id, user_id, bot_key, occurred_at_ms);

-- Linux 桌面 Wayland Portal 授权恢复令牌（避免重启重复弹系统共享确认框）
CREATE TABLE IF NOT EXISTS mrdp_portal_tokens (
    user_uid          INTEGER NOT NULL,
    desktop_env       TEXT NOT NULL,
    restore_token     TEXT NOT NULL,
    updated_at_ms     INTEGER NOT NULL,
    PRIMARY KEY (user_uid, desktop_env)
);
```

---

## 8. 安全、版本协商、MCP 统一与兼容回退

1. **票据、越屏防护与实时撤销**：所有数据面连接必须携带 HubBus 签发的短时效 `DataGrantTicket`（绑定 `tenant_id`、`user_id`、`display_id`、`role`、`exp`），常量时间/摘要索引验签；bot token 严禁访问 owner 屏幕；HubBus 撤销事件实时触发活跃会话断流/降级。
2. **版本与能力协商（遵循 `corelib/versioncheck` 规范）**：`maclaw-rdpd` 与 `desktopd` 共享仓库单调 `build_number`；`desktopd` 在 `GET /v1/health` 与 `GET /v1/capabilities` 中上报 `mrdp_version: 2` 及能力位，Hub 与客户端据此确定性协商，不做盲目 HTTP 探测。
3. **`/mcp` 透明受益**：`desktopd/mcp.go` 通过 `desktopd` `Service` 层调用底层桌面能力；当 `Service` 切换至 `maclaw-rdpd` 连接池后，外部 MCP Agent 自动获得零 `docker exec` 提速、统一脱敏与 `ActAndSettle` 能力，对外 MCP 工具签名零破坏。
4. **Android（Redroid）协同演进**：`MRDP/2` 的 `ch_video` 与 `ch_input`（含 `Touch` 事件）可直接复用于 `desktopd/redroid_h264*.go`，后续可将桌面与 Android 统一到同一播放器组件。
5. **零容器重建与熔断回退**：通过 `MACLAW_MRDP_ENABLED` 控制开关；`desktopd` 仅对运行中容器探测 `6081` 端口，旧镜像或容器内 `mrdp_degraded` 熔断时自动无缝回退现有 `desktop_supervisor.py`、`maclaw-h264/1` 与 noVNC。

---

## 9. 可观测性与核心 SLO 目标

| 维度 | 指标名称 | 现状基线（估算/实测） | MRDP/2 目标 SLO |
| :--- | :--- | :--- | :--- |
| **人类远控** | 光标移动感知延迟 | 150~400ms（画在视频内） | **0ms（本地硬件光标渲染）** |
| **人类远控** | Click-to-Photon P95（L1 直连 / L2 WSS） | 250~500ms | **< 120ms（局域网 L1）/ < 220ms（公网 L1）** |
| **人类远控** | 交互帧率（CPU 节点 / GPU 节点） | 固定 15fps | **动态 0~30fps（CPU）/ 0~60fps（GPU）** |
| **人类远控** | 静屏单屏 CPU 占用 | 持续 x11grab 轮询 | **< 2% 单核** |
| **人类远控** | 窗口缩放/全屏断连次数 | 每次必断流重连 | **0 次（XRandR 无缝切换）** |
| **Bot 控制** | `Observe`（树 + 截图）P95 | 300~1000ms（`docker exec`） | **< 80ms** |
| **Bot 控制** | `ActAndSettle` 本地 UI 交互 P95 | 800~2000ms（含盲等与轮询） | **< 250ms** |
| **Bot 安全** | 幂等键重复物理点击率 / 密码泄漏率 | 无幂等防重 | **0%** |

### 9.1 分级验证与测试策略
1. **纯 Go 离线单测（Windows / Linux / `CGO_ENABLED=0` CI 必跑）**：基于纯内存 `FakeCapture` / `FakeInput` / `FakePerception` 后端，全覆盖测试 16B 帧编解码、租约状态机、实时撤销、`ActAndSettle` 脏区与闪烁光标过滤、幂等键防重、密码源头脱敏、剪贴板防回声及 `desktopd` 休眠不唤醒不变量。
2. **前端播放器单测（Vitest）**：扩展 `DesktopBotH264Player.test.tsx` 与 `desktopH264.test.ts`，覆盖硬件光标渲染、`TextCommit`、平滑滚轮、`DisplayResized` 不断流、Windows RDP 软解路径与休眠停重连。
3. **容器级集成冒烟（`desktopd/scripts/smoke_mrdp2.sh`）**：在真实 `maclaw-gui:2` 容器中验证 `Xorg + dummy` 动态 XRandR、`fcitx5` 中文 `TextCommit`、Browser 级 CDP 与 `loginsync` 共存、以及 `maclaw-rdpd` 连续崩溃后的熔断回退。
4. **三端安装与权限集成验收**：覆盖 Windows NSIS 安装/升级/卸载与 Session 1 DXGI 采集、macOS 签名公证 `.pkg` 升级免重复授权 TCC、Linux AppImage 首次释放与 `systemd --user` 自启（含 Wayland `restore_token` 重启复用）及本机 IPC 越权访问拒绝测试。

---

## 10. 分阶段实施路线图与验收标准

### Phase 1：独立服务骨架与 Bot 控制提速（1~2 周）
- **交付物**：
  1. 新建 `corelib/mrdp/`、`rdpd/`、`cmd/maclaw-rdpd/`，在 `Dockerfile.v2` 多阶段编译并安装至 `/usr/bin/maclaw-rdpd`；
  2. 实现单容器多屏 `DisplayWorker`（按屏注入独立 `DBUS_SESSION_BUS_ADDRESS` / `PULSE_SERVER` / `cdp_port`、`xconn_capture` 与 `xconn_input` 双连接隔离、`latestFrame` 无锁双缓冲、Browser 级 CDP `flatten` 共存），监听容器内部端口 `6081`（`sha256` 摘要鉴权），由 `desktop_supervisor.py` 指数退避守护与熔断；
  3. 落地 **XDamage 脏矩形检测**、**源头密码脱敏**、**带幂等键与 `executor_id` 的 `Observe` / `ActAndSettle`**（含 `display_epoch` 与防光标闪烁策略）；
  4. 宿主机 `desktopd` 落地权威租约 SQLite 表（`mrdp_leases`）与每容器持久多路复用连接池（严守休眠不唤醒契约，`MaClawSrv` 与 `/mcp` 透明受益），旧镜像自动回退。
- **验收标准**：`Observe` P95 < 80ms、单步延迟降 ≥ 70%；重复 `idempotency_key` 零二次点击；密码 100% 脱敏；屏停/进程重启后人类 Handback 永不卡死；`desktopd` 重启无感重建连接池；现有回归测试全绿。

### Phase 2：人类远控核心体验升级（2~3 周）
- **交付物**：
  1. `maclaw-gui:2` 引入 `Xorg + xserver-xorg-video-dummy`（保留 `Xvfb` 兜底）；
  2. `maclaw-rdpd` 实现 **XDamage + XShm 采集 + 进程内低延迟 H.264 编码 + 动态帧率（CPU 0~30fps / GPU 0~60fps）+ 同屏共享扇出**；
  3. 实现 **XFixes 独立硬件光标通道**、**fcitx5 宿主 IME `TextCommit` 中文直通**、**高精度平滑滚轮**、**XRandR 动态分辨率/DPI（防抖 + `display_epoch`）**、**XFixes 实时双向剪贴板（防回声 + 限幅）**；
  4. 升级 `guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx` 为 `MRDP/2` 播放器（跑在现有 L2/L3 WSS 链路，兼容现有 `/audio`），接入毫秒级租约、实时撤销、休眠零重连与 **`TakeoverHandoffSummary`**。
- **验收标准**：光标 0ms 跟手、触控板平滑滚动、静屏 CPU < 2%；本地中文输入法直接上屏不污染剪贴板；缩放不中断 WS；只读观看不阻止容器休眠；撤销权限 1s 内断流/降级。

### Phase 3：宿主机 `desktopd` WebRTC 网关与音画同步（2~3 周）
- **交付物**：
  1. HubBus 接入 `MRDP/2` WebRTC 信令（Offer/Answer/ICE）与 `DataGrantTicket` 签发；
  2. `desktopd` 集成宿主机单端口 WebRTC 网关（Pion WebRTC：SRTP 视频 + Opus 音频 + DataChannel 输入/光标/剪贴板，以及针对 Windows RDP 的 **不可靠 DataChannel Annex B 软解路径**）；
  3. 接入 TWCC 拥塞自适应码率、硬件编码探测（VAAPI/NVENC）及 L1→L2→L3 3s 自动降级。
- **验收标准**：5% 丢包 / 80ms RTT 模拟弱网无 TCP 队头阻塞卡死；Windows RDP 下的 `guiapp` 与 Android WebView 均无黑屏/抖动噪点；UDP 被阻断 3s 内降级 WSS 不断流；音画同步偏差 < 50ms。

### Phase 4：跨平台宿主机安装包与旧脚本瘦身
- **交付物**：
  1. 为 `maclaw-rdpd` 实现 Windows（DXGI + SendInput + UIA）、macOS（ScreenCaptureKit + CGEvent + AX）与 Linux 桌面 Wayland（XDG Desktop Portal + PipeWire + `restore_token` SQLite 持久化）后端，支持多显示器 `SelectMonitor` 与混合 DPI；
  2. 落地 `corelib/mrdp/install/` 统一幂等安装与自检库，集成至 `build/windows/installer/*.nsi`、`build/scripts_universal/*`（含签名公证与 LaunchAgent）、`build/linux/package_appimage.sh`、`Ins-maclaw` 与 `maclaw-gui` 启动自检，并启用本机独占 IPC 安全隔离；
  3. 统一 `redroid` Android 屏幕到 `MRDP/2` 播放器；将 `desktop_supervisor.py` 瘦身为仅保留容器启动初始化与 profile 同步（或迁入 Go 服务）。
- **验收标准**：Windows / macOS / Linux 三端全新安装、覆盖升级与卸载全流程自动完成 `maclaw-rdpd` 配置；macOS 升级免重复授予 TCC 权限；Linux AppImage 重启复用 Wayland `restore_token`；非本机授权进程无法连接本机 IPC；双屏混合 DPI 切换流畅无坐标漂移。

---

## 11. 待确认决策点

在正式启动 Phase 1 编码前，建议确认以下 3 项：

1. **三端与云容器的排期顺序**：Windows / macOS / Linux 三端安装包集成已纳入目标方案；请确认是否按「**Phase 1~2 先交付云桌面容器（`maclaw-gui:2` / `desktopd`）快速见效，Phase 4 落地三端物理机后端与安装器**」，还是希望在 Phase 1 同步搭好 `corelib/mrdp/install/` 三端安装骨架？
2. **传输层推进节奏**：是否采用「**Phase 2 先在现有 WSS 链路上落地 `MRDP/2` 核心体验（硬件光标 + fcitx5 IME 直通 + 平滑滚轮 + XDamage 动态帧率 + Xorg/XRandR 动态分辨率），Phase 3 再在宿主机 `desktopd` 上叠加 WebRTC/UDP 网关**」的渐进路线？
3. **服务模块语言**：确认使用 **Go（+ 少量 C/CGO 绑定 X11/XShm/XDamage/XFixes/XRandR/XI2/libx264）** 与仓库现有主栈统一，还是倾向于 Rust？

---

## 12. 实施进度与查缺补漏（对照代码实况，2026-12-31）

对应提交：`ed4f480d` → `41c160ff` → `e78d21e6` → `83a3a336` → `c6ada0fb` → `f8a4c735` → `aa0e0cb0` → `56870703` → `5253ee1e` → `dfd53d1f` → `2a92b0b6`（均已推送至 `origin/main`）。

### 12.1 已落地并实测通过

| 模块 | 代码路径 | 验证状态 |
| :--- | :--- | :--- |
| 纯 Go 协议库（零 CGO） | `corelib/mrdp/`（帧编解码、3 态租约、票据校验、密码脱敏、WebRTC 降级状态机） | `go test ./corelib/mrdp/...` PASS |
| 三端幂等安装与自检库 | `corelib/mrdp/install/` + `guiapp/mrdp_ensure.go` | `go test` + `guiapp` linux/purego PASS |
| 独立服务守护进程 | `rdpd/` + `cmd/maclaw-rdpd/`（无锁双缓冲、`Observe`/`ActAndSettle` 幂等防重、3 层 `TextCommit` 路由） | Windows 单测 + `hub.mypapers.top` TCP `:6081` & `0600` UDS PASS |
| Linux CGO 原生后端 | `rdpd/x11_cgo_linux.go`（`XShm` + `XDamage` + `libx264` + `XFixesGetCursorImage` + `XTest` + `CaptureBackend`/`XRandR` 动态缩放） | `hub.mypapers.top` Go 1.27.5 + `Xorg dummy` `:99` 抓帧编码 3706B IDR PASS（0.084s） |
| `fcitx5` 文本提交插件 | `desktopd/image/fcitx5-maclaw-ime/` + `Dockerfile.v2` `maclaw-ime` 多阶段构建 | Docker 20.10 实编 `libmaclaw_ime.so`（26KB）PASS |
| `Xorg + dummy` 配置 | `desktopd/image/xorg-dummy.conf` + `Dockerfile.v2` | `1280x800` ↔ `1600x900` ↔ `1280x720` 动态切换 PASS |
| 宿主机 `desktopd` 集成 | `desktopd/mrdp_store.go`（SQLite 4 表零 JSON）、`mrdp_pool.go`、`mrdp_gateway.go`、`mrdp_http.go`、`mrdp_webrtc.go`（`pion/webrtc/v4` 单端口 UDP mux）、`cmd/desktopd/main.go` | `TestMRDP*` 5/5 PASS + Win/Linux 双端构建 PASS |
| 前端播放器协商与扩展 | `DesktopBotH264Player.tsx` + `desktopH264.ts`（`?proto=mrdp2`、`cursor_shape`/`cursor_set` 64 条缓存、`compositionend` → `text_commit`、防回声与缩放门控） | Vitest 29/29 PASS |
| 远程控制工具面板与通知 | `RemoteControlPanel.tsx` + `RemoteDesktopViewport.tsx` + `UtilitiesPage.tsx` + 通知中心双模式（`通过（仅查看）`/`通过（全功能控制）`/`拒绝`/`忽略`）+ Hub `AcceptWithPermission` | Vitest 19/19 + 32/32 PASS；Hub `remotecontrol`/`httpapi` PASS |
| 三端安装脚本 | `build/windows/installer/maclaw_rdpd.nsi`、`build/scripts_universal/postinstall`（LaunchAgent）、`build/linux/package_appimage.sh`（`--extra-binary`） | 模板与路径契约对齐 |
| 容器冒烟脚本 | `desktopd/scripts/smoke_mrdp2.sh` + `desktopd/image/Dockerfile.rdpd-cgo` | `hub.mypapers.top` 隔离容器 PASS |
| 熔断守护模块 | `desktopd/image/mrdp_watchdog.py`（指数退避 + 30s 内 5 次崩溃熔断 `mrdp_degraded`） | Python `unittest` 3/3 PASS |
| Browser 级 CDP 发现 | `rdpd/cdp_client.go`（`18000+display` `/json/version` + `Target.attachToTarget(flatten=true)`） | `TestCDPBrowserDiscoveryAndFlattenCommand` PASS |
| 实时撤销联动 | `desktopd/mrdp_revoke.go` + `POST /v1/mrdp/revoke`（原子释放 SQLite 租约并锁外安全关闭活跃 WebRTC `PeerConnection`） | `TestRevokeMRDPSessionReleasesLease` PASS |
| CI 与镜像自动打包 | `.github/workflows/mrdp2-build.yml` + `.github/workflows/desktop-image.yml`（先编译 `Dockerfile.rdpd-cgo` 并将 `/usr/bin/maclaw-rdpd`、`libmaclaw_ime.so`、`xorg-dummy.conf`、`Xorg` 一并打包校验发布至 `ghcr.io/rapidai/maclaw-gui:2`） | 已推送触发 CI |
| Review 并发/资源修复 | `Resize` 全程持锁防 `XShm BadMatch`、`shmat`/`XShmAttach` 失败释放 SysV shm、`old.Close()` 移出互斥锁、`openSeqRef` 防异步 URL 串台、`.gitignore` 忽略暂存二进制 | `go test` + Vitest 30/30 PASS |
| 跨平台后端边界 | `rdpd/backend_windows.go`、`rdpd/backend_darwin.go`、`rdpd/backend_wayland_linux.go`（`PortalTokenStore`） | 3 端 `CGO_ENABLED=0` 构建 PASS |

### 12.2 尚待补齐的缺口（后续优先级清单）

1. **高优（端到端实时流生产切换）**：
   - `desktop_supervisor.py` 生产启动路径默认调用 `mrdp_watchdog.py` 拉起 `/usr/bin/maclaw-rdpd`（当前镜像已内置二进制与熔断模块），并打通 `/h264?proto=mrdp2` 二进制帧桥接；
   - Hub 侧补齐 `GetRemoteControlStreamURL` 绑定，为 `RemoteDesktopViewport.tsx` 签发真实对端桌面流 URL。
2. **中优（自动化感知与控制面联动）**：
   - `maclaw-rdpd` 接入真实 **AT-SPI2（DBus）** 与 **Browser-level CDP（`cdp_client.go`）** 常驻连接池（当前 `backend_linux.go` 感知层仍回退 `FakeBackend`）；
   - HubBus 控制面收到权限撤销事件时自动调用 `desktopd` `POST /v1/mrdp/revoke`。
3. **中优（跨平台物理机原生实现）**：
   - Windows（DXGI + SendInput + UIA）与可选管理员服务模式（`CreateProcessAsUser`）；
   - macOS（ScreenCaptureKit + CGEvent + AX）与统一 Hardened Runtime 签名公证；
   - Linux 桌面 Wayland（XDG Desktop Portal + PipeWire + `mrdp_portal_tokens` 读写串联）。
4. **低优（三端自动发版）**：
   - 将 `maclaw-rdpd.exe` 与 `maclaw-rdpd` 正式纳入 `main.yml` Windows NSIS / macOS `.pkg` / Linux AppImage 自动发版构建步骤。
