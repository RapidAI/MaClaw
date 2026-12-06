# 桌面 H.264 观看与接管（maclaw-h264/1）

人类查看/接管桌面不再依赖 VNC：desktopd 容器内 supervisor 的 noVNC gate（6080）在
默认（未设置 `MACLAW_DESKTOP_H264`，或设为 `off`/`0`/`false`/`no` 以外的值）提供 H.264 播放器 `h264.html` 和同路径的 `/h264` WebSocket，
视频下行与键鼠/剪贴板上行走**同一条 WebSocket**，因此 Hub handoff 代理、desktopd 隧道与
nginx（maclaw.top）无需新增端口或路由。noVNC 保留为备用。

设计思路参考 trycua/cua 公开的协议文档（`libs/cua/proto/MEDIA.md`、`PRESENCE.md`：
长度前缀帧 + JSON 描述符、连接即关键帧、只保留最新帧、输入租约）。cua 的实现代码
（`cua-spacesd`、`cua-spacesd-html5`、`cua-media-*` 等）为 FSL-1.1-MIT，**未使用其任何代码**；
本实现与线格式均为 MaClaw 自有。

## 开关与参数（容器环境变量）

| 变量 | 默认 | 说明 |
|---|---|---|
| `MACLAW_DESKTOP_H264` | 开 | 默认 gate 提供 `h264.html` / `/h264`；`off`/`0`/`false`/`no` 关闭。关闭时 `h264.html` 302 到 `?vnc=` 指定的 noVNC 页 |
| `MACLAW_DESKTOP_H264_FPS` | 15 | 5..30 |

观看端查询参数（`/h264` WebSocket，播放器页 `h264.html` 会转发 `w`/`fps`）：

| 参数 | 默认 | 说明 |
|---|---|---|
| `w` | 原生宽 | 输出流的目标宽度（≥320 且小于原生宽才生效，等比缩到偶数）。x11grab 仍抓全屏，`scale` 滤镜缩小编码输出；手机等窄链路观看端用它降低码率 |
| `fps` | env 值 | 客户端只能调低（3..env 值），不能超过 `MACLAW_DESKTOP_H264_FPS` |

不同 `(display, 宽, 高, fps)` 各有独立共享编码器：原生观看、缩流观看互不复用 ffmpeg；
接管（`input=1`）应回传原生参数以保证点击精度（坐标是 0..1 归一化的）。

每个容器最多 4 路；镜像没有 ffmpeg 时 `/h264` 返回 503（播放器重试 3 次后回退 noVNC）。

## 链路

```
GUI iframe ─ Hub /api/v1/desktop-handoff/<t>/h264.html?view_only=0|1&vnc=<noVNC 页>
           └ WS  /api/v1/desktop-handoff/<t>/h264     (Hub 附加 gate Bearer)
                → gate 6080 → 每个 (display, 宽, 高, fps) 一个共享 ffmpeg(x11grab → libx264 → FLV)
                → supervisor 解析 FLV → Annex B 访问单元 → 扇出到各观看者 WebSocket
浏览器：WebCodecs VideoDecoder(optimizeForLatency) → canvas
        无 WebCodecs → `/h264?mse=1`（原始 fMP4，MSE <video>）
        `h264.html?mse=1` 也可强制走 <video>——移动端 Android WebView 的
        canvas.drawImage(VideoFrame) 会退到 16 位有序抖动软光栅（画面呈半调
        噪点），App 统一传 mse=1 绕开 canvas 路径
        WebCodecs 与 MSE 都没有 / 连不上 → 跳转 `vnc` 参数里的 noVNC 页
```

Hub 兜底：上游对 `h264.html` 返回 404（旧 supervisor）时，Hub handoff 代理把它改成 302 到
`?vnc=`（只接受同目录 `vnc.html?...`，不是开放重定向）。

## 线格式

服务端 → 客户端
- 二进制（默认 Annex B 模式）：`u32 BE 头长度` `u32 BE 负载长度` `JSON 头` `负载`。
  头：`{seq, key, ts(µs, 单调时钟), codec("avc1.PPCCLL"，仅关键帧), w, h}`；负载为一个完整
  H.264 访问单元，IDR 前总带 SPS/PPS。Annex B 模式的帧边界来自 FLV tag 的精确长度，帧完成即发送；MSE 模式保留原始 fMP4 字节。
- 二进制（`?mse=1`）：编码器原始 fMP4 字节。
- 文本：
  - `hello {proto:"maclaw-h264/1", width, height, fps, mode, input, clipboard, display_state}`；
    `display_state!="running"` 时服务端不启动编码器，播放器显示休眠/未运行说明并慢速重试，不留黑画布
  - `display_state {state}`：观看中 X 屏幕停止/休眠时发送 `display_stopped`，服务端随后关闭流；播放器显示休眠说明并慢速重试
  - `lease {holder: "you"|"human"|"bot"|"", input, takeover}`（变化时发送，0.5 s 检查）
  - `clipboard {text}`、`input_error {code: sequence_gap(带 expected)|view_only|lease_busy|inject_failed|clipboard_unavailable}`

客户端 → 服务端（文本）
- `input {seq, events:[...]}`：批次序号必须连续（第一批任意起点）。事件：
  `{t:"move",x,y}`、`{t:"down"|"up",b:1|2|3|8|9,x,y}`、`{t:"wheel",dx,dy,x,y}`（步数）、
  `{t:"key",code:<KeyboardEvent.code>,down}`、`{t:"release"}`。x/y 为 0..1 归一化坐标。
- `frame_ack {seq}`、`request_keyframe {reason?}`（`decoder_busy` 只等待下一个周期 IDR，不重放缓存）、`clipboard_set {text}`、`clipboard_get`。

## 低延迟与背压

- Annex B 观看者共享同屏 ffmpeg；新观看者从编码器缓存的最近 IDR 链开始，不为新观看者重启采集。
- `libx264 ultrafast zerolatency baseline`，`-g fps*2`，`force_key_frames=gte(t,n_forced*2)`，
  `mpdecimate`（含 `max=fps`）+ VFR：画面不变几乎不发数据，但约 1 s 出一个很小帧，避免关键帧边界前的普通帧重置丢帧计数后把 IDR 拖长；
  关键帧按呈现时间强制（`-g` 只按编码帧计数，静屏时不能单独保证墙钟周期）。这是损伤驱动的近似，未写 XDamage 原生代码。
- 服务端某观看者队列 ≥3 帧或未确认帧 >8（收到过 `frame_ack` 后启用）时，只丢弃该观看者的 P 帧，
  直到下一个 IDR；被丢弃且从未发送的帧不消耗 seq，避免 ack 空洞把拥塞判断永久锁死。
  已排队 IDR 也是有效恢复点：它一旦进入该连接有序的 TCP 发送流，后续 P 帧就恢复排队，而不是再等一个完整 GOP。
- `request_keyframe` 不再重启共享编码器：把编码器缓存的一段完整 GOP（至多一个关键帧周期）原子重放给
  这一个观看者；缓存更新、重放和实时帧扇出在同一把编码器锁下排序，所以重放链不会漏掉准备期间产生的帧。
  更长的链等待编码器周期 IDR（静屏下也在播放器的 6 s 重连预算内）。原因明确为 `decoder_busy` 时不重放，避免向已经拥塞的解码器追加带宽。
  编码器只因输入模式变化重启；X 屏幕消失时编码器退出且不重启。
- 浏览器端解码队列 >4 时丢 P 帧并请求关键帧；IDR 到达时若队列仍拥塞，则先重建解码器，避免新关键帧排在陈旧参考链之后。
  解码错误时同样重建解码器。只有真正渲染出帧才算收到画面：
  若 WebSocket 有数据但解码/渲染停滞，播放器先请求关键帧，持续 6 s 无渲染则重连；反复失败回退 noVNC，
  没有 noVNC 时显示明确错误说明而不是黑屏。

## 输入、租约、剪贴板

- 注入：每个显示一个持久 XTEST 连接，supervisor 直接用 X11 协议（setup、QueryExtension、
  GetKeyboardMapping、XTestFakeInput）实现，不依赖 python-xlib；Xvfb 以 `-ac` 启动无需授权。
  键盘按物理键 `KeyboardEvent.code` → keysym → keycode；中文输入由桌面里的 fcitx 处理。
  macOS 的 Cmd 映射为 Ctrl。
- 权限：owner 自己的屏幕可输入；bot 的屏幕仅在 takeover（`request_takeover`/GUI 人类接管）
  期间可输入，其他时候只读（服务端强制，`view_only=0` 只是客户端意愿）。
- 租约：同一屏幕同一时刻只有一个观看者能输入；最后一次输入后 5 s 失效。租约转移或失效、
  takeover 结束、断开连接时释放该观看者按下的所有键和鼠标键；浏览器失焦时客户端发 `release`。
- 人与 bot：人的输入写 `human_input`；`ctl bot_state` 返回 `lease: "human"|"bot"` 和
  `lease_ttl`，bot 准备动作（不需让出）时写 `bot_input`。MaClawSrv `desktopBotYield` 在
  `yield` 或 `lease=="human"` 时让出。播放器角标显示「你在控制 / Bot 正在操作 / 仅观看」，
  并向父窗口 `postMessage({type:"maclaw-desktop-lease"})`。
- 剪贴板：浏览器粘贴（Ctrl/Cmd+V）先 `clipboard_set`（xclip）再发送 V 键；
  Ctrl+C/X 后 250 ms 自动 `clipboard_get` 并写入本机剪贴板（iframe 需 `allow="clipboard-write"`，
  GUI 已加）。

## 未做 / 限制

- 无 GPU 时 CPU 成本按 libx264 ultrafast 估算；共享编码器避免同屏多观看者线性放大采集/编码成本。
- 无音频、无远端光标/presence 图层（光标由 ffmpeg 画进视频）。
- 只读观看者（非 takeover）不显示他人的指针。
- 浏览器：WebCodecs 需 Chrome/Edge 94+、Safari 16.4+/17、Firefox 130+；更旧的走 MSE 或 noVNC。
