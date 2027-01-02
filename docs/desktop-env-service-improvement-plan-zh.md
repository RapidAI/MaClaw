# MaClaw 桌面环境服务深度改进计划（画质锐度 · 操作跟手 · 低带宽）

> **文档日期**：2027-01-02  
> **适用范围**：`rdpd/`（`MaClawRDPD` 系统服务）、`guiapp/desktop_env_*`（MBot 硬件电脑桌面环境）、`guiapp/remote_control_*`（远程控制桥接）、`guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx`、`guiapp/frontend/src/components/pages/RemoteDesktopViewport.tsx`、`hub/internal/remotecontrol/`、`corelib/mrdp/`  
> **合规约束**：严格遵循 [AGENTS.md](../AGENTS.md) 全局规范——控制面统一经 **HubBus** 路由与鉴权，数据面直连优先、NAT 降级中转；配置与遥测持久化使用 SQLite 关系表，禁止新增 JSON 持久化文件；禁止使用自然语言正则做语义判断。

---

## 1. 背景与核心目标

当前 MaClaw 已具备基础可用的跨 Hub / 局域网远程控制与 MBot 硬件电脑操控能力，但在高分屏（4K 200% DPI）、跨公网弱网、老旧核显（如 Intel HD 4000）以及 MBot 硬件电脑交互场景下，距离 **UU远程、Parsec、RustDesk、Sunshine/Moonlight、AnyDesk** 等头部产品仍有明显差距。

本计划围绕用户最敏感的三个核心指标制定系统性演进路线：

| 维度 | 当前基线（实测/审计） | P0 目标（1–2 周） | P1 目标（2–4 周） | P2 目标（4–6 周） |
| :--- | :--- | :--- | :--- | :--- |
| **端到端操作延迟**（LAN） | 远控 ~80–200ms；MBot ~250–600ms | 远控 ≤ 45ms；MBot ≤ 60ms | 远控 / MBot ≤ 20ms | 局域网 ≤ 15ms；公网 P2P ≤ 40ms |
| **画面清晰度 / 文字锐度** | H.264 4:2:0（红蓝小字轻微发虚）；MBot JPEG 运动模糊 | H.264 High + 按需清晰度无黑屏切换 | **混合无损文字补帧** + 可选 **HEVC/AV1 4:4:4** | 4K60 锐利办公 + 动态 ROI 文本保真 |
| **带宽占用**（1080p 办公） | 活跃 2.5–6 Mbps；静止 ~150 kbps；MBot 公网 JPEG 4–10 Mbps | 活跃 1–2.5 Mbps；静止 **< 10 kbps** | 同画质再降 **35%–50%**（HEVC/AV1 + ABR） | 弱网 1%–5% 丢包不卡顿，中转带宽降 > 80%（P2P） |
| **被控端 CPU 占用**（4K30） | 软编 + CPU 像素往返 ~30%–60% | DXGI 脏矩形跳过静止帧 ~15%–30% | **GPU 全链路零拷贝 `< 5%`** | GPU 零拷贝 + 虚拟屏原生分辨率 `< 3%` |

---

## 2. 行业标杆源码与架构调研（UU远程 / RustDesk / Sunshine / Parsec / AnyDesk）

### 2.1 六大标杆技术横向对比

| 维度 | 网易 UU远程 | RustDesk（开源） | Sunshine + Moonlight（开源） | Parsec | AnyDesk（DeskRT） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **采屏与显存路径** | DXGI + 驱动级虚拟屏，全 GPU 零拷贝 | DXGI `ID3D11Texture2D` → `hwcodec` 直通 VRAM 零拷贝 | `DXGI` → `ID3D11VideoProcessor`（GPU 缩放/转 NV12）→ 硬件编码器 | DXGI GPU 零拷贝 + 自研虚拟显示驱动（ParsecVDD） | 系统级抓取 + 脏矩形差分（Dirty Rects） |
| **色彩与文字锐度** | **4:4:4 真彩模式**（无色度抽稀）+ 高码率上限 | 支持 YUV420 / YUV444 切换，VP9/H.265/AV1 | 支持 **HEVC/AV1 YUV444** + HDR | 高级设置支持 4:4:4，运动优先 | **DeskRT 专有 GUI 编解码器**，区分文字矢量与视频区 |
| **编码器与低延迟调优** | NVENC / AMF / QSV，支持 H.265 / AV1，0 B 帧 | FFmpeg `hwcodec`（NVENC/QSV/AMF）+ VP9/AV1 | 直调 NVENC/QSV/AMF SDK + MMCSS 实时线程优先级 | 0 B 帧、单帧刷新、RFI 参考帧失效 | 静止画面 0 码率，仅编码变化块 |
| **传输协议与抗丢包** | 私有 UDP（NECO 优化）+ ARQ/FEC，无 TCP 队头阻塞 | UDP（KCP / WebRTC）+ STUN/ICE 打洞 + `hbbr` 中继 | UDP + Reed-Solomon FEC 前向纠错 | **BUD（Better User Datagrams）** over DTLS/UDP | 自研低开销流控协议 + 多节点中继 |
| **P2P 穿透策略** | 多路并发探测（LAN + P2P + 专网中继），打洞率 > 90% | `hbbs` 信令 + UDP 打洞，失败无缝切 `hbbr` 中继 | 局域网 / 公网直连 UDP | STUN/ICE 打洞 + Relay | 自动直连 + 中继 |
| **光标与输入体验** | 输入高优带外通道 + 独立光标形状与 0ms 本地渲染 | 独立光标形状缓存 + 本地渲染，不烧录进视频帧 | 原生低延迟硬件光标 + 原始输入（Raw Input） | 独立光标通道 + 即时按下/抬起 | 独立光标渲染 + 极速键盘/鼠标同步 |
| **虚拟显示器** | 驱动级虚拟屏，支持手机竖屏/自适应分辨率/隐私屏 | 支持 IddCx 虚拟屏与隐私模式 | 配合 Virtual Display Driver 支持无头 4K HDR | ParsecVDD（IddCx）无头高刷虚拟屏 | 隐私屏与多屏切换 |

### 2.2 可直接落地的核心工程原理提炼

1. **为什么画质与低带宽能兼得？**
   - **色度抽稀（YUV 4:2:0）是文字发虚的根源**：4:2:0 将色度分辨率在横纵方向各砍一半，导致纯色背景上的 1px 细字、彩色代码高亮出现明显彩边。解决之道有两条互补路线：
     - **通用无硬件门槛路线（Hybrid Video + Lossless Polish）**：运动期（滚动、拖窗）用低码率 H.264/HEVC 保证 60fps 跟手；画面静止 250–300ms 后，仅对变化区域补发一帧**无损 RGB（PNG/WebP lossless）锐化层**叠加在 `<canvas>` 上，文字立刻达到本地显示器级锐利，而平均带宽远低于全程 4:4:4。
     - **高配显卡直通路线**：当被控端 GPU 编码器与主控端 WebCodecs 均支持时，启用 **HEVC / AV1**（同画质省 35%–50% 带宽）及可选 **YUV 4:4:4 真彩模式**。
2. **为什么操作会“慢半拍”？**
   - **CPU 像素往返（GPU → CPU → GPU）**：DXGI 纹理经 `D3D11_USAGE_STAGING` 拷回内存、CPU 缩放转 NV12、再传回 GPU 编码，在 4K 分辨率下每帧仅搬运就消耗 20–40ms，并直接导致 AMD AMF / 部分 Intel QSV 硬件编码器因未收到 GPU 显存表面而拒绝工作。
   - **TCP 队头阻塞 + 视控同通道**：单个 WebSocket 上若突发一个 200KB 的 4K 关键帧，或公网出现 1% 丢包触发 TCP 重传，紧跟其后的鼠标点击与后续视频帧会被整体卡住 100–300ms。
   - **双轨割裂**：MBot 硬件电脑绕公网 Hub 传 JPEG 脏矩形且等 `pointerup` 才发点击，天生比局域网 H.264 慢一个数量级。

---

## 3. MaClaw 现有桌面环境服务深度审计（基于源码实证）

### 3.1 现状架构全景

```mermaid
flowchart LR
    subgraph Host["被控端物理电脑 (Windows)"]
        RDPD["MaClawRDPD (SYSTEM 服务)<br/>rdpd/windows_capture_windows.go<br/>DXGI -> Staging CPU / CreateDIBSection<br/>rdpd/h264_mf_windows.go (MF H.264)<br/>rdpd/h264_ws.go (:19100 WS)"]
        GUI_ENV["MaClaw GUI (用户态)<br/>guiapp/desktop_env_live.go (GDI RGBA)<br/>guiapp/desktop_env_stream.go (JPEG 脏矩形)<br/>guiapp/desktop_env_rdpd_input.go (走 RDPD)"]
    end

    subgraph Control["控制端 (ZNSOFTPC / 移动端)"]
        RC_UI["远程控制 RemoteDesktopViewport.tsx<br/>DesktopBotH264Player.tsx (WebCodecs)"]
        MBOT_UI["MBot 桌面 DesktopBotWorkspace.tsx<br/>iframe view.html (JPEG Canvas)"]
    end

    subgraph Relay["Hub (公网)"]
        HUB["HubBus 控制面 / HTTP-WS 中转"]
    end

    RDPD -- "LAN 直连 TCP WS (H.264)<br/>(NAT 时降级 Hub)" --> RC_UI
    GUI_ENV -- "公网 Hub 隧道 WS (JPEG 脏矩形)<br/>(无 LAN 直连、无 H.264)" --> HUB --> MBOT_UI
    GUI_ENV -. "输入借道本地 127.0.0.1:19100" .-> RDPD
```

### 3.2 已完成的基础建设（可复用的资产）

- **底层权限与虚拟屏**：`MaClawRDPD` 已以 Windows NT Service（Session 0 守护 + Session 1+ 交互 Worker）运行，支持跨 UAC/管理员窗口输入（[windows_input_windows.go](../rdpd/windows_input_windows.go)）；安装包已集成正版签名 ParsecVDD 0.45 安装、检测与 WOW64 安全卸载（[multiarch.nsi](../build/windows/installer/multiarch.nsi)）。
- **零外部依赖编解码**：纯 Go Media Foundation H.264 MFT（[h264_mf_windows.go](../rdpd/h264_mf_windows.go)），零 CGO、零 FFmpeg，已支持 High Profile、4s GOP、按需强制关键帧、Async 硬件 MFT 解锁与 1 帧运行时自检缓存。
- **近期已落地的快速修复**：Per-Monitor DPI Aware v2（解决 4K 200% 缩放裁切）、常驻 `CreateDIBSection` + 3 槽环形缓冲（消除 GDI 每帧 33MB 分配与 `GetDIBits`）、`FrameNotify()` 零轮询唤醒、带内无黑屏切分辨率（`set_resolution`）、MBot 硬件电脑输入接入 `MaClawRDPD`（[desktop_env_rdpd_input.go](../guiapp/desktop_env_rdpd_input.go)）以及 MBot 8 核并行降采样（[desktop_env_live.go](../guiapp/desktop_env_live.go)）。

### 3.3 经代码核验的 8 大核心短板

| 编号 | 所在模块与文件 | 问题现状（代码实证） | 对画质 / 延迟 / 带宽的影响 |
| :--- | :--- | :--- | :--- |
| **G1** | [windows_dxgi_windows.go](../rdpd/windows_dxgi_windows.go)<br/>[h264_mf_windows.go](../rdpd/h264_mf_windows.go) | DXGI 采到 `ID3D11Texture2D` 后立即 `CopyResource` 到 `D3D11_USAGE_STAGING` 拷回 CPU，CPU 做 BGRA→RGBA→缩放→NV12 再送 MFT；未用 `ID3D11VideoProcessor` + `MFCreateDXGISurfaceBuffer` | 4K 帧额外多出 15–35ms CPU 拷贝；AMD AMF / Intel QSV 因缺少 GPU 纹理表面在运行时自检失败（实测 `AMDh264Encoder` 返回 `0x8000ffff`，`DESKTOP-IOJ9BTN` 退回软件 `CMSH264EncoderMFT`） |
| **G2** | [windows_dxgi_windows.go](../rdpd/windows_dxgi_windows.go) | 仅枚举默认适配器 `EnumOutputs(0)`，且未调用 `GetFrameDirtyRects` / `GetFrameMoveRects` | 多显卡/ParsecVDD 环境下易初始化失败回退 GDI；光标闪烁或局部文字变动仍整屏 4K 拷贝与编码 |
| **G3** | [desktop_env_runtime.go](../guiapp/desktop_env_runtime.go)<br/>[desktop_env_stream.go](../guiapp/desktop_env_stream.go)<br/>[desktop_env_viewer.go](../guiapp/desktop_env_viewer.go) | MBot 硬件电脑仍走独立 `view.html` + 公网 Hub 隧道 JPEG 脏矩形流，未复用 `MaClawRDPD` 的局域网直连与 H.264 视频流；且 `view.html` 等 `pointerup` 才发 `click` | MBot 硬件电脑操作延迟比远程控制高 2–4 倍，带宽高 4–8 倍，两套代码维护成本翻倍 |
| **G4** | [h264_ws.go](../rdpd/h264_ws.go)<br/>[DesktopBotH264Player.tsx](../guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx) | 仅支持 H.264 YUV420，缺少静止无损文字补帧，也未接入 HEVC/AV1 与 4:4:4 协商 | 4K/1080p 细小文字、彩色代码高亮发虚；同等清晰度下带宽比 HEVC/AV1 高 35%–50% |
| **G5** | [h264_ws.go](../rdpd/h264_ws.go) | 码率静态按宽度分档（`6M / 2.5M / 1.2M`），收到前端 `frame_ack` 后未做 RTT/inflight 统计与动态码控（ABR） | 弱网下持续按固定码率猛发导致 TCP 堆积、延迟雪崩（秒级卡顿）；好网下文字锐度受限于静态上限 |
| **G6** | [h264_ws.go](../rdpd/h264_ws.go)<br/>[DesktopBotH264Player.tsx](../guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx) | 视频流与输入事件共用单条 TCP WebSocket，无 UDP/WebRTC 通道 | 跨公网丢包触发 TCP 队头阻塞；大关键帧排队会拖慢紧随其后的鼠标点击和键盘输入 |
| **G7** | [cursor_windows.go](../rdpd/cursor_windows.go)<br/>[DesktopBotH264Player.tsx](../guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx) | 操作模式固定显示本地默认箭头（解决双鼠标和 0ms 跟手），但未采集远端光标图标（`GetIconInfo`）同步到前端 CSS `cursor` | 悬停在输入框、超链接、窗口拉伸边框时本地光标不变形，削弱“像在本地操作”的精准感 |
| **G8** | [vdd_windows.go](../rdpd/vdd_windows.go) | 仅检测 ParsecVDD 是否安装，尚未通过 IOCTL 动态创建/移除虚拟屏、按主控端窗口自适应分辨率、或开启隐私黑屏 | 无头主机、手机竖屏控制 PC、或被控端 4K 与主控端 1080p 比例不匹配时仍需缩放，损失锐度 |

---

## 4. 目标架构设计：全新二进制协议 MRDP/3（无历史包袱，双轨合一）

> **战略决策（2027-01-02）**：当前尚无存量老版本用户包袱，直接**放弃 MRDP/2 与旧版 `view.html`（`maclaw-frame/1`）兼容**，采用全新设计的**纯二进制 MRDP/3 协议**，一套协议 + 一套 `MaClawRDPD` 引擎同时服务“远程控制”、“MBot 硬件电脑”与移动端 Flutter，同步清理旧的 JSON 帧头与 `desktop_env_stream.go` 重复链路。

### 4.1 为什么全新 MRDP/3 比兼容 MRDP/2 更有优势？

| 对比项 | 旧版 MRDP/2（兼容包袱） | 全新 MRDP/3（无包袱设计） |
| :--- | :--- | :--- |
| **热路径帧封装** | 每帧视频拼装 JSON 头（`{"key":true,"codec":"avc1..."}`）+ 每次鼠标移动/ACK 都 JSON 序列化与 GC 分配 | **固定 16 字节二进制帧头 + 12 字节二进制输入事件**，热路径 **0 JSON 序列化、0 堆分配** |
| **鼠标坐标体系** | 像素坐标随分辨率切换动态换算，切换瞬间易漂移 | **全链路 `uint16`（`0..65535`）归一化坐标**，4K/2K/1080p/虚拟屏切换永不漂移 |
| **多编码与真彩** | 每帧重复传 `codec` 字符串，仅围绕 H.264 设计 | 帧头 1 字节 `CodecID` 原生支持 `H.264 / HEVC / AV1 / 4:4:4`，握手 1 RTT 协商最优硬编硬解 |
| **弱网分片与无损补帧** | 需在旧协议上打补丁 | 协议层原生内建 **`VideoChunk`（12KB MTU 分片，直通 WebRTC UDP）** 与 **`PolishRect`（带 `base_seq` 无损文字补帧）** |
| **代码维护成本** | 同时维护 `rdpd` H.264、`desktop_env_stream` JPEG、`view.html`、`maclaw-h264/1` 四套逻辑 | **统一一套 MRDP/3 引擎与播放器**，物理机彻底下线 `desktop_env_stream` 与 `view.html` |

### 4.2 MRDP/3 二进制线缆协议规范（精简零开销）

**统一 16 字节帧头（Big-Endian，WebRTC DataChannel 与 WebSocket 完全同构）**：

```text
 0               1               2               3
+---------------+---------------+---------------+---------------+
| Version (0x03)|    MsgType    |     Flags     |  Codec / Sub  |
+---------------+---------------+---------------+---------------+
|                         Seq (uint32)                          |
+---------------+---------------+---------------+---------------+
|                  TimestampMS / BaseSeq (uint32)               |
+---------------+---------------+---------------+---------------+
|                      PayloadLen (uint32)                      |
+---------------+---------------+---------------+---------------+
```

- **字段约束**：
  - `TimestampMS`：**会话启动起的相对单调毫秒**（避免 Unix Epoch 毫秒溢出 `uint32`，单会话可连续运行 49.7 天无回绕）。
  - `VideoChunk` 关键帧自包含：凡 `Flags bit0=1` 的关键帧，Payload 必须自包含解码参数集（H.264 带 `SPS+PPS`，HEVC 带 `VPS+SPS+PPS`，AV1 带 `Sequence Header OBU`），确保弱网丢包或中途切清晰度后单帧即可恢复解码。
- **`MsgType` 定义**：
  - `0x01` `VideoChunk`：视频帧分片（Payload 前 4B 为 `[chunk_idx:u16][chunk_total:u16]`，12KB MTU，单片可直走 WebRTC `unordered/maxRetransmits=0`；`Flags bit0=KeyFrame`）。
  - `0x02` `PolishRect`：静止无损文字补帧（`BaseSeq` 字段填对应视频帧 `Seq`，Payload 前 8B 为目标画布 `[x:u16][y:u16][w:u16][h:u16]` + 无损 PNG/WebP 字节）。
  - `0x03` `InputBatch`：高优二进制键鼠事件批（每条固定 12B：`[evType:u8][btnOrMod:u8][nx:u16][ny:u16][dxOrVK:i16][dyOrExtra:i16][flags:u16]`，支持 120Hz 零卡顿鼠标、即时 `down/up` 与物理按键扫描码/VK）。
  - `0x04` `FrameAck`：仅 16B 帧头（`Seq` = 已渲染帧号，`TimestampMS` = 回显发送端相对时间戳，服务端直接算精准 RTT 与 inflight）。
  - `0x05` `CursorShape` / `0x06` `CursorPos`：独立光标形状（`cursor_id:u32 + hotX:u16 + hotY:u16 + PNG`）与观战模式光标位置（`nx:u16 + ny:u16 + vis:u8`）。
  - `0x07` `AudioOpus`：20ms Opus 实时音频帧。
  - `0x08` `TextCommit`：UTF-8 原始字节（专用于中文/日文/韩文 IME 输入法上屏与剪贴板文本直输，无需 JSON 转义）。
  - `0x10` `ControlJSON`：仅用于低频控制信令（`ClientHello` / `ServerHello` 能力协商、切分辨率 `set_resolution`、租约变更 `lease`、剪贴板元数据、结构化错误码）。

```mermaid
flowchart TB
    subgraph ControlPlane["控制面（强制经 HubBus）"]
        HB["HubCenter / HubBus<br/>四维权限校验 · 角色隔离 DataGrantTicket (observer/human_takeover)<br/>WebRTC SDP/ICE 交换 · 租约控制 (Human vs MBot)"]
    end

    subgraph HostEngine["被控端统一引擎：MaClawRDPD (SYSTEM 服务 · MRDP/3)"]
        CAP["GPU 采屏层<br/>多适配器 DXGI Duplication + GetFrameDirtyRects<br/>(失败/UAC 降级 CreateDIBSection 3槽环) + ParsecVDD IOCTL"]
        VP["GPU 预处理层 (VRAM 零拷贝 · 4-6 槽纹理池)<br/>ID3D11VideoProcessor: 缩放 + BGRA->NV12/AYUV<br/>(MBot Observe 按需懒回读 Staging 纹理)"]
        ENC["多编码器 + 混合锐化层<br/>NVENC / QSV / AMF (MFCreateDXGISurfaceBuffer)<br/>AV1 / HEVC / H.264 High + 静止 250ms 带 base_seq 无损补帧<br/>动态 ABR 码控 (ICodecAPI)"]
        CUR["独立元数据通道<br/>Cursor Shape LRU 缓存 + 剪贴板 + 20ms Opus 音频"]
        INP["高优二进制输入执行器<br/>uint16 归一化坐标 -> DesktopControlGate -> SendInput"]
    end

    subgraph Transport["自适应数据面（MRDP/3 二进制 · 直连优先）"]
        P2P["优先：LAN 直连 / WebRTC DataChannel UDP P2P<br/>DC-Video (unordered, maxRetransmits=0): 12KB VideoChunk<br/>DC-Control (ordered, 高优): InputBatch + FrameAck + Cursor + PolishRect"]
        RELAY["兜底：Hub 受限流中转 (io.Pipe + H264RelayQueue 丢旧保关键帧)"]
    end

    subgraph Client["主控端（GUI WebView2 / 移动端 Flutter）"]
        DEC["统一 MRDP/3 播放器 (WebCodecs 硬件解码 + RDP 软解兜底)<br/>Canvas2D 合成 + base_seq 校验无损文字补帧<br/>0ms 本地硬件光标 (动态远端形状)"]
    end

    HB -. "信令 / 签发票据 / 租约" .-> HostEngine
    HB -. "信令 / 签发票据" .-> Client
    CAP --> VP --> ENC --> P2P --> DEC
    CUR --> P2P
    DEC -- "12B 二进制高优输入" --> P2P --> INP
    ENC -. "NAT 穿透失败降级" .-> RELAY -.-> DEC
```

---

## 5. 分阶段工程实施计划

### P0 阶段：双轨统一、零闲置带宽与实时流控（周期：1–2 周，最高投入产出比）

> **目标**：让 MBot 硬件电脑追平远程控制的流畅度；解决静止画面浪费带宽与弱网延迟堆积；补齐远端光标形态与多显卡 DXGI 兼容。

#### P0.1 上线 MRDP/3 二进制核心并彻底统一 MBot 与远程控制
- **现状问题**：`guiapp/desktop_env_runtime.go` 发布 `view.html`（经 Hub 传 JPEG），未走 `MaClawRDPD`；旧 MRDP/2 热路径每帧/每次鼠标移动都在做 JSON 编解码。
- **改动方案**：
  1. 在 `corelib/mrdp/mrdp3.go` 实现 16 字节二进制帧头与 12 字节 `InputBatch` 编解码（纯 Go 零分配），在 `rdpd` 新增 `/v1/mrdp3/stream` 端点；同步升级前端 `DesktopBotH264Player.tsx` 为统一 MRDP/3 播放器（`DataView` 二进制收发，零 JSON 热路径）。
  2. **严格最小权限与票据隔离（安全红线）**：`guiapp/desktop_env_runtime.go` 签发物理机会话时**严禁透传整机 `MACLAW_MRDP_TOKEN`**，必须签发角色绑定的短时效 `mrdp.DataGrantTicket`（`T_view → observer`、`T_ctrl → human_takeover` + `scope_id`），同时提供局域网直连候选与 Hub 中转地址。
  3. **退役旧链路**：物理机（`desktop_type == "host"`）全面切换到 MRDP/3，逐步下线 `desktop_env_stream.go`（JPEG 脏矩形 WS）与 `desktop_env_viewer.go`（`view.html`），仅保留 `Observe()` 截图观测接口供 MBot AI 视觉使用。
- **涉及文件**：`corelib/mrdp/mrdp3.go`（新增）、`rdpd/h264_ws.go`、`guiapp/desktop_env_runtime.go`、`guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx`、`guiapp/frontend/src/components/bots/DesktopBotWorkspace.tsx`。

#### P0.2 DXGI 多适配器/多输出自动探测 + `GetFrameDirtyRects` 零闲置带宽
- **现状问题**：`windows_dxgi_windows.go` 只看默认适配器 `EnumOutputs(0)`，多显卡或 ParsecVDD 挂载时容易 `DuplicateOutput: 0x8000ffff` 回退 GDI。
- **改动方案**：
  1. 使用 `CreateDXGIFactory1` 遍历全部 `IDXGIAdapter1` 与 `IDXGIOutput`，自动跳过无桌面附着的离屏输出，优先匹配 `AttachedToDesktop == TRUE` 且与主屏分辨率一致的输出（并在 ParsecVDD 激活时自动切换）。
  2. 在 `AcquireNextFrame` 成功后调用 `GetFrameDirtyRects` 与 `GetFrameMoveRects`：
     - 若 `DirtyRects == 0 && MoveRects == 0`（仅指针移动等无像素变化），**直接跳过整帧拷贝与编码**，静止桌面码率降至 **< 5 kbps**（仅心跳包）。
     - 保留脏矩形边界 `DirtyBBox` 写入 `FrameSnapshot.DirtyRect`，供 MBot `waitSettle()` 与后续混合无损文字补帧直接使用。
- **涉及文件**：`rdpd/windows_dxgi_windows.go`、`rdpd/windows_capture_windows.go`、`rdpd/h264_ws.go`。

#### P0.3 基于 `frame_ack` 的动态码率控制（ABR）与输入高优调度
- **现状问题**：前端每帧都在发 `frame_ack {seq}`，但 `rdpd/h264_ws.go` 完全忽略它，码率静态锁死。
- **改动方案**：
  1. `h264_ws.go` 记录 `sentSeq -> sentTime` 滑动窗口，收到 `frame_ack` 计算实时 **RTT** 与 **inflight 帧数**。
  2. 拥塞控制策略（类 GCC / Parsec 简化版）：
     - `inflight >= 3` 或 `RTT > 120ms`：立即将目标码率下调 25%（最低 `400 kbps`），通过 `ICodecAPI::SetValue(CODECAPI_AVEncCommonMeanBitRate)` 在线调整，**无需重启编码器、不闪屏**；超过 `inflight >= 5` 时暂停喂新帧避免队列雪崩。
     - 连续 3 秒 `inflight <= 1 && RTT < 40ms`：每次平滑上调 15% 直至档位上限。
  3. 写锁分离/高优队列：确保 `cursor_shape` / `pong` / 控制响应与输入处理永不被大视频帧阻塞；在被控端设置 `TCP_NODELAY` 与较小 `SO_SNDBUF`（64KB）避免内核缓冲区膨胀（Bufferbloat）。
- **涉及文件**：`rdpd/h264_ws.go`、`rdpd/h264_mf_windows.go`、`rdpd/h264_encoder.go`。

#### P0.4 远端光标形状独立同步（0ms 跟手 + 正确形态）
- **现状问题**：操作模式为了 0ms 跟手保留本地光标，但永远是箭头，悬停输入框不变 `I-beam`、拖边框不变双箭头。
- **改动方案（含 Windows 光标避坑细节）**：
  1. `rdpd/cursor_windows.go` 扩展 `CurrentCursorShape()`：当 `CURSORINFO.hCursor` 句柄变化时，先查本地 LRU 缓存（按 `HCURSOR` 索引，上限 64 项）；未命中时调用 `GetIconInfo`（**务必 `defer DeleteObject(hbmColor/hbmMask)` 防止 GDI 句柄泄漏**）。
  2. **兼容单色 XOR 光标（如 `I-beam` 文本光标）**：当 `hbmColor == 0` 时，`hbmMask` 为双倍高度 1bpp AND+XOR 掩码，必须解析掩码合成高对比度 RGBA 图标（避免办公最常用的 `I-beam` 光标隐形）；高 DPI 下的 64×64 光标按比例归一为 32×32（同步缩放 `hotspot_x/y`）以兼容浏览器 CSS `cursor: url(...)` 尺寸上限。
  3. 编码为 ~1KB PNG 下发 `cursor_shape` + `cursor_set`（前端 `DesktopBotH264Player.tsx` **已实现** `cursor_shape`/`cursor_set` 协议与 CSS 缓存）。
  4. 效果：0ms 本地渲染零延迟 + 100% 同步远端指针形态，无双鼠标。
- **涉及文件**：`rdpd/cursor_windows.go`、`rdpd/h264_ws.go`。

---

### P1 阶段：全链路 GPU 零拷贝 + 办公文字无损锐化（周期：2–4 周，核心体验质变）

> **目标**：彻底打通 AMD AMF / Intel QSV / NVIDIA NVENC 真硬件编码；实现 4K 文字媲美本地显示器的锐度，同时降低带宽。

#### P1.1 Windows 全链路 GPU 零拷贝管线（Sunshine / RustDesk 架构）
- **根因回顾**：目前 `AMDh264Encoder`（及部分 Intel QSV）在纯 CPU `MFCreateMemoryBuffer` 模式下 `ProcessOutput` 返回 `0x8000ffff`，核心原因是硬件 MFT 需要 **同一块物理 GPU 上的 D3D11 NV12 显存表面**。
- **零拷贝实现蓝图（纯 Go COM，0 CGO）**：
  1. **共享同一 `ID3D11Device`**：由 `DXGIDuplicator` 与 `mfH264Backend` 共享带 `D3D11_CREATE_DEVICE_VIDEO_SUPPORT` 与 `ID3D10Multithread::SetMultithreadProtected(TRUE)` 的同一 D3D11 设备，并通过 `MFCreateDXGIDeviceManager` 绑定给硬件 MFT。
  2. **GPU 缩放 + 色彩转换（`ID3D11VideoProcessor`）+ 显存纹理池防竞态**：
     - 输入：DXGI 采到的 `ID3D11Texture2D`（`DXGI_FORMAT_B8G8R8A8_UNORM`，4K 原图留在显存）。
     - **关键防撕裂设计（4–6 槽 NV12 纹理环）**：Async 硬件 MFT 在 `ProcessInput` 返回后仍在 GPU 后台异步读取该表面，若立即复用同一纹理会导致花屏/绿块。必须维护 **4–6 个池化 `ID3D11Texture2D`**（`DXGI_FORMAT_NV12`，带 `D3D11_BIND_RENDER_TARGET | D3D11_BIND_VIDEO_ENCODER`），每次 `VideoProcessorBlt` 写入空闲槽位并调用 `ID3D11DeviceContext::Flush()` 后再交给 MF。
  3. **零拷贝喂给硬件 MFT（`MFCreateDXGISurfaceBuffer`）**：
     - 调用 `MFCreateDXGISurfaceBuffer(IID_ID3D11Texture2D, nv12Tex, 0, FALSE, &mediaBuf)` 直接包装显存纹理为 `IMFSample` 送入 `ProcessInput`。
     - 数据直到压缩成 H.264/HEVC 码流（几 KB~几十 KB）才离开显存，**全程 0 次 33MB CPU 内存拷贝**！
  4. **MBot `Observe()` 兼容（按需懒回读）**：
     - 视频热路径留在显存不回读；仅当 MBot 调用 `POST /v1/mrdp/observe` 或 HTTP 兜底调用 `/v1/mrdp/frame` 时，才触发一次按需 `CopyResource` 到常驻 `Staging` 纹理回读 CPU，保证 MBot 观测 0 回归且不拖慢 60fps 视频流。
  5. **设备丢失与 UAC 原子重置状态机**：
     - 遇到 `DXGI_ERROR_ACCESS_LOST` / `DXGI_ERROR_DEVICE_REMOVED`（UAC 弹窗、锁屏、分辨率切换）时，按 `释放 Duplication → 临时切 CreateDIBSection 保活不断流 → 重建 D3D11/VideoProcessor/MFT → 补发 IDR 关键帧` 原子切换，确保 UAC 场景不黑屏。
  6. **优雅降级**：若老旧核显（如 HD 4000）或无头环境不支持 `VideoProcessor` / 硬件 MFT，自动回退至现有常驻 `CreateDIBSection` + 8 核并行 NV12 + `CMSH264EncoderMFT` 路径，保证 100% 兼容。
- **预期收益**：4K30/60 采编总耗时从 ~40–100ms 降至 **`< 6ms`**，CPU 占用从 30%–60% 降至 **`< 5%`**，AMD/Intel/NVIDIA 硬编激活率从 < 20% 提升至 > 90%。
- **涉及文件**：`rdpd/windows_dxgi_windows.go`、`rdpd/windows_vp_windows.go`（新增）、`rdpd/h264_mf_windows.go`。

#### P1.2 混合文字无损锐化（Hybrid Video + Lossless Polish）与 HEVC/AV1 4:4:4 协商
- **痛点**：传统 H.264 4:2:0 编码在阅读代码、Excel 表格、小号红蓝字体时必然有色度模糊；但全程开 4:4:4 在弱网或核显上带宽与解码压力大。
- **双模清晰度方案**：
  1. **默认“清晰办公模式”（Hybrid Lossless Polish — 全硬件通用）**：
     - 运动期（滚动/拖窗/视频）：正常走低码率 H.264/HEVC 30–60fps，极速跟手。
     - 画面静止达到 **250ms** 且网络健康（`inflight == 0 && RTT < 80ms`）后：`rdpd` 将 `GetFrameDirtyRects` 的物理坐标映射到**编码目标画布坐标系**（与 `hello.width × hello.height` 对齐、偶像素边界，单次面积上限 ≤ 25% 屏幕、体积预算 ≤ 150KB，超大区域分片补帧避免突发拥塞），以无损 PNG/WebP 编码并通过独立二进制消息 `polish_rect` 发送，**携带 `base_seq`（对应最新视频帧序号）与目标 `(x, y, w, h)`**。
     - **防乱序覆盖与坐标对齐**：前端 `DesktopBotH264Player.tsx` 收到 `polish_rect` 后先校验 **`polish.base_seq >= lastPaintedVideoSeq`**（过期直接丢弃，杜绝残影竞态），校验通过后 `createImageBitmap` 解码并 `ctx.drawImage(bmp, x, y, w, h)` 精准覆盖对应矩形。
     - **效果**：运动时丝滑低带宽，停手 0.25 秒文字立刻像本地屏幕一样针尖般锐利，且不挑显卡、不挑解码器！
  2. **可选“HEVC / AV1 + 4:4:4 真彩模式”（按实测解码能力自动协商）**：
     - 前端启动时调用 `VideoDecoder.isConfigSupported()` 探测真实硬件解码能力（注意：Windows 未必预装商店版 HEVC 扩展，而 AV1 与 H.264 High 覆盖面更广；且 RDP 会话下 `prefer-software` 仍须保留以防黑屏），按实测优先级 **`AV1 HW → HEVC HW → H.264 High HW → H.264 High SW`** 自动协商；NVIDIA/新 Intel 显卡开启真彩档位时支持 4:4:4 色度输出。
- **涉及文件**：`rdpd/h264_mf_windows.go`、`rdpd/h264_ws.go`、`guiapp/frontend/src/components/bots/DesktopBotH264Player.tsx`。

#### P1.3 Windows 实时线程调度（MMCSS）
- 在 `rdpd` 的 DXGI 采屏线程与 MF 编码线程启动时，调用 `avrt.dll` 的 `AvSetMmThreadCharacteristicsW("Games")`（或 `"Capture"`）提升多媒体调度优先级，防止后台杀毒、索引或编译任务导致帧时间毛刺。

---

### P2 阶段：UDP / WebRTC 抗弱网与 P2P 穿透（周期：4–6 周，跨公网体验质变）

> **目标**：彻底消灭跨公网 / 跨运营商场景下的 TCP 队头阻塞，通过 P2P 打洞把 Hub 中转带宽成本降低 80%+。

#### P2.1 WebRTC DataChannel 双通道传输（控制面走 HubBus，数据面直连优先）
- **为什么选 WebRTC `DataChannel` + WebCodecs `<canvas>`（而不是 RTP `<video>` `MediaStreamTrack`）**：
  - 浏览器 `<video>` 播放 RTP 流内置不可控的 50–150ms 抖动缓冲，且无法在 `<canvas>` 上叠加 `PolishRect` 无损文字补帧；
  - 采用 **WebRTC `DataChannel` + WebCodecs `<canvas>`** 直接复用 **MRDP/3 16 字节二进制帧与 12KB `VideoChunk` 分片**，无需任何协议转换，同时借助 WebView2 原生 `RTCPeerConnection` + Go 纯 Go `pion/webrtc`（零 CGO）获得完整 ICE/STUN/DTLS/SCTP UDP 能力；
  - 完美契合 [AGENTS.md](../AGENTS.md) 规范：**SDP Offer/Answer 与 ICE Candidate 交换通过 HubBus 控制面完成**（复用现有四维权限与 `DataGrantTicket`），**数据面优先 STUN/ICE UDP P2P 直连**，对称型 NAT 穿透失败时降级经 Hub TURN / 现有 WebSocket 中转。
- **双通道隔离与 MTU 分片设计**：
  1. **输入高优通道（DataChannel `mrdp-ctrl`：`ordered: true`）**：专传 MRDP/3 二进制 `InputBatch`、`FrameAck`、`CursorShape`、`PolishRect` 与 `ControlJSON`，完全不受视频帧大小和丢包重传影响。
  2. **视频低延迟通道（DataChannel `mrdp-video`：`ordered: false, maxRetransmits: 0`）**：
     - 直接发送 MRDP/3 `VideoChunk`（每片 ≤ 12KB，避开浏览器 SCTP 16KB 单消息上限）；
     - 接收端对超过 15ms 仍缺片的非关键帧直接整帧丢弃不阻塞后续画面，关键帧缺片则立即发送 `request_keyframe`，结合 ABR 动态码控在 1%–5% 丢包环境下保持流畅不卡死。
- **多观看者并发与移动端兼容**：
  - `WindowsCaptureBackend` 按屏幕单实例共享采屏（避免多观看者重复抓 DXGI），编码会话按客户端分辨率独立（或按 `(display_id, targetW, targetH, codec)` 共享编码桶）；
  - 移动端 Flutter（`mobilebot`）直接接入同一套 MRDP/3 二进制协议与 HubBus 信令，优先走 WebRTC / 硬件解码，不支持时无缝回退 WebSocket。
- **收益**：公网跨省直连延迟从 TCP 80–250ms 降至 **25–50ms**；Hub 服务器流量成本大幅下降。

---

### P3 阶段：虚拟显示器深度整合与多端生态（周期：6–8 周）

1. **ParsecVDD 运行时 IOCTL 操控**：
   - 在 `rdpd/vdd_windows.go` 中补全 ParsecVDD IOCTL（`AddDisplay` / `RemoveDisplay` / `Update` / `SetDisplayConfig`）：
     - **无头主机支持**：物理机未接显示器时自动拉起虚拟屏，解决无显示器无法 DXGI 采屏的问题。
     - **自适应主控端分辨率与比例**：手机竖屏连 PC 时自动切为竖屏高 DPI 虚拟屏，笔记本连 4K 台式机时自动匹配 `1920×1080` 或 `2560×1440` 原生渲染，**零缩放模糊**。
     - **隐私屏模式**：远控期间可一键关闭物理显示器输出或切至独立虚拟屏，保护现场隐私。
2. **低延迟 Opus 实时音频**：
   - 将当前 HTTP 轮询 WAV 片段（`POST /v1/mrdp/audio`）升级为 WASAPI Loopback → 20ms Opus 帧，复用 WebRTC / WebSocket 音频子通道，实现音画同步延迟 `< 40ms`。
3. **跨平台对齐（macOS / Linux）**：
   - macOS 接入 `ScreenCaptureKit` + `VideoToolbox` 硬编；Linux 接入 PipeWire / X11 SHM + VAAPI/NVENC，统一复用相同的 **MRDP/3** 二进制协议与前端播放器。

---

## 6. 验证体系与量化验收标准

为杜绝“主观感觉变快”的盲调，所有阶段必须通过以下自动化基准与真机指标验收：

### 6.1 端到端遥测指标（SQLite 强类型关系表 + 实时日志）
在 `rdpd` 与 `DesktopBotH264Player` 埋点并统计以下 P50 / P95 指标（严禁写入 JSON 持久化文件，需落盘分析时统一写入 SQLite 强类型表 `rdpd_stream_metrics`）：

```sql
CREATE TABLE IF NOT EXISTS rdpd_stream_metrics (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    recorded_at_ms    INTEGER NOT NULL,
    session_id        TEXT    NOT NULL,
    transport         TEXT    NOT NULL, -- lan_ws | webrtc_p2p | hub_relay
    capture_method    TEXT    NOT NULL, -- dxgi_zc | dxgi_cpu | gdi_dib | printwindow
    codec             TEXT    NOT NULL, -- h264 | hevc | av1
    encoder_name      TEXT    NOT NULL,
    hw_encode         INTEGER NOT NULL, -- 0/1
    hw_decode         INTEGER NOT NULL, -- 0/1
    width             INTEGER NOT NULL,
    height            INTEGER NOT NULL,
    fps_x10           INTEGER NOT NULL,
    bitrate_kbps      INTEGER NOT NULL,
    cap_ms            INTEGER NOT NULL,
    vp_ms             INTEGER NOT NULL,
    enc_ms_x10        INTEGER NOT NULL,
    net_rtt_ms        INTEGER NOT NULL,
    inflight_frames   INTEGER NOT NULL,
    polish_frames     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rdpd_metrics_time ON rdpd_stream_metrics(recorded_at_ms);
```

### 6.2 灰度开关与自动熔断回退矩阵（零破坏性发布）

| 能力模块 | 开关（环境变量 / 配置项） | 异常触发条件 | 自动回退路径 |
| :--- | :--- | :--- | :--- |
| GPU 零拷贝管线（P1.1） | `MACLAW_RDPD_ZERO_COPY=auto\|off` | `VideoProcessorBlt` 或硬件 MFT 1 帧自检失败 | 进程内缓存失败驱动名，自动回退 `CreateDIBSection` + 并行 CPU NV12 + 软件 MFT |
| 混合无损补帧（P1.2） | `MACLAW_RDPD_POLISH=auto\|off` | `inflight > 0` 或 `RTT > 80ms` 或单帧超 150KB | 暂停补帧，仅保流畅视频流 |
| WebRTC P2P 数据面（P2.1） | `MACLAW_RDPD_WEBRTC=auto\|off` | ICE 建连超时（> 2.5s）或对称 NAT 失败 | 0 感知无缝降级为 LAN WS 或 Hub 中转 WS |
| 硬件解码（客户端） | 自动探测 + RDP 检测 | `perfSessionIsRemote()==true` 或 `VideoDecoder` 报错 | 自动切 `prefer-software` 防止黑屏/解码死循环 |

### 6.3 分阶段验收红线

| 阶段 | 必过验收项 |
| :--- | :--- |
| **P0** | 1. MBot 硬件电脑打开物理机自动走 H.264，局域网延迟 ≤ 60ms；<br/>2. 静止桌面 10 秒内码率降至 `< 10 kbps`；<br/>3. 模拟 2Mbps 限速 + 80ms RTT 弱网，ABR 自动降码率且 `inflight` 不堆积、不触发断连；<br/>4. 悬停文本框/链接/窗口边框时本地光标 0ms 切换正确形态且无双鼠标。 |
| **P1** | 1. AMD / Intel / NVIDIA 物理机 GPU 零拷贝硬编激活率 `hw=true`，4K30 `cap_ms + vp_ms + enc_ms ≤ 10ms`，被控端 CPU `< 5%`；<br/>2. 4K 代码编辑器静止 300ms 后触发无损补帧，小号彩色字体无 4:2:0 色度模糊；<br/>3. 硬件不可用环境（如 RDP 虚拟机）100% 无缝回退软编不黑屏。 |
| **P2** | 1. 双端跨 NAT 环境通过 HubBus 信令建立 WebRTC UDP P2P，直连成功率 ≥ 85%；<br/>2. 模拟 3% 丢包 + 60ms RTT，点击响应仍 `< 100ms`，无 TCP 队头冻结；<br/>3. 穿透失败自动降级 Hub 中转，断连恢复 `< 1.5s`。 |
| **P3** | 1. 无物理显示器主机自动拉起 ParsecVDD 虚拟屏并正常 60fps 远控；<br/>2. 手机竖屏与 PC 窗口切换时虚拟屏自适应分辨率，断开后干净还原。 |

---

## 7. 推荐执行优先级总结

1. **立刻启动 P0（1–2 周）**：把 MBot 硬件电脑统一并入 `MaClawRDPD` H.264 链路、补齐 DXGI 多适配器 + 脏矩形跳过静止帧、上线 `frame_ack` 动态 ABR 码控与远端光标形状同步——改动可控、零外部依赖、对当前最痛的“MBot 慢、弱网卡、闲置耗流量”立竿见影。
2. **紧接着攻克 P1（2–4 周）**：落地 `ID3D11VideoProcessor` + `MFCreateDXGISurfaceBuffer` 全链路 GPU 零拷贝（真正解放 AMD/Intel/NVIDIA 硬件编码）+ **静止 250ms 无损文字补帧**（不挑显卡实现媲美 4:4:4 的办公文字锐度）。
3. **中长期推进 P2 & P3（4–8 周）**：通过 HubBus 信令接入 WebRTC UDP P2P 消除公网 TCP 队头阻塞，再补全 ParsecVDD 运行时分辨率自适应与隐私屏。

---

## 8. 实施进度核验清单（截至 2027-01-02）

| 模块 | 状态 | 落地文件与验证 |
| :--- | :--- | :--- |
| **MRDP/3 纯二进制协议（Go + TS）** | ✅ 已完成 | `corelib/mrdp/mrdp3.go`、`mrdp3_test.go`、`guiapp/frontend/src/components/bots/mrdp3.ts`、`mrdp3.test.ts`（单测全绿） |
| **`/v1/mrdp3/stream` & `/v1/mrdp3/probe` 服务端** | ✅ 已完成 | `rdpd/mrdp3_ws.go`、`mrdp3_ws_test.go`、`rdpd/server.go`（含 `DataGrantTicket`、`FrameAck` ABR、250ms `PolishRect`、`InputBatch`、`TextCommit`、带内 `set_resolution`） |
| **Media Foundation 在线调码率（ABR）** | ✅ 已完成 | `rdpd/h264_mf_windows.go`（`CODECAPI_AVEncCommonMeanBitRate`）、`rdpd/h264_encoder.go` |
| **DXGI 多适配器枚举 + 仅指针移动零拷贝跳过** | ✅ 已完成 | `rdpd/windows_dxgi_windows.go`（`CreateDXGIFactory1` + `LastPresentTime == 0` 跳过） |
| **远端光标形状同步（LRU + 单色 XOR `I-beam`）** | ✅ 已完成 | `rdpd/cursor_windows.go`、`rdpd/cursor_other.go` |
| **Windows MMCSS 实时线程调度** | ✅ 已完成 | `rdpd/windows_mmcss_windows.go`、`rdpd/windows_mmcss_other.go` |
| **SQLite 强类型遥测表 `rdpd_stream_metrics`** | ✅ 已完成 | `rdpd/metrics_sqlite.go`、`metrics_sqlite_test.go`、`rdpd/server.go`、`rdpd/mrdp3_ws.go` |
| **`localRDPDBridge` 探测 MRDP/3 + `view.html` 立即点击** | ✅ 已完成 | `guiapp/remote_control_desktop_bridge.go`、`guiapp/desktop_env_viewer.go` |
| **前端播放器默认切换至 `/v1/mrdp3/stream`** | ✅ 已完成 | `DesktopBotH264Player.tsx` 已集成 `mrdp3.ts` 二进制模式（`VideoChunk` / `FrameAck` / `PolishRect` / `CursorShape` / `InputBatch` / `TextCommit`）；`remote_control_desktop_bridge.go` 探测成功默认返回 MRDP/3 |
| **P1.1 `ID3D11VideoProcessor` + `MFCreateDXGISurfaceBuffer` 全 GPU 零拷贝** | 🟡 核心模块已落地 | `rdpd/windows_vp_windows.go` + `_other.go`（6 槽 NV12 显存池 + `VideoProcessorBlt` + `MFCreateDXGISurfaceBuffer`）；待与 `DXGIDuplicator`/`mfH264Backend` 串接热路径并真机压测 |
| **P1.2 HEVC / AV1 + 4:4:4 硬编硬解协商** | ✅ 协商贯通 | `corelib/mrdp/codec_negotiation.go` + 前端 `probeMRDP3HardwareCodecs()` `client_hello` + `mrdp3_ws.go` `codec_selected` 闭环（`AV1 HW -> HEVC HW -> H.264 4:4:4 -> H.264 HW -> SW`）；待硬件机扩充 HEVC/AV1 MFT 编码后端 |
| **P2.1 WebRTC `DataChannel` + HubBus 信令** | 🟡 协议层已落地 | `corelib/mrdp/webrtc_signaling.go`（`mrdp-video` / `mrdp-ctrl` 双通道与 SDP/ICE HubBus 信令结构）；待按需引入 `pion/webrtc` 依赖并接入 PeerConnection |
| **P3 ParsecVDD IOCTL / 20ms Opus 音频** | ✅ 设备枚举/IOCTL 就绪 | `rdpd/vdd_windows.go`（SetupAPI GUID `OpenParsecVDD()` + `AddDisplay`/`RemoveDisplay`/`Update` IOCTL）；`corelib/mrdp/webrtc_signaling.go`（20ms `AudioOpus` 帧封装）；待接 Opus 编码库 |
