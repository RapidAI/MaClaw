# buddy 串口协议 v2

- 状态：草案（取代 v0）
- 变更依据：`DESIGN_REVIEW.md` P0-2（日志污染）、P1-2（计数桶）、P1-3（降级语义）
- 链路：ESP32-S3 USB-Serial/JTAG（PC 枚举为 COM 口）
- 版本：`proto: 2`

---

## 1. 链路与分帧

| 项 | 规定 |
| --- | --- |
| 帧格式 | UTF-8 JSON 文本行，`\n`（LF）分帧，可选容忍 `\r\n` |
| 单行上限 | **1024 字节**（含 `\n`）；超出即丢弃该行并计数 |
| 控制台隔离 | 设备 `CONFIG_ESP_CONSOLE_NONE=y`，**USB 口只承载协议帧**（见 §5） |
| 波特率 | 原生 USB-Serial/JTAG **无意义**；若用 CP210x/CH340 桥则必须正确设置（默认 115200） |
| DTR/RTS | host 打开端口时显式置 **false**（避免复位开发板） |
| 方向 | host 主动推送；设备只回执与上报 |

**容错规则**：接收方遇到不以 `{` 开头的行 → 丢弃并 `nonjson_lines++`；
非法 JSON → 丢弃并 `bad_json++`。二者通过 `log` 上报，**不影响状态机**。

## 2. 消息目录

### Host → Device

| type | 用途 |
| --- | --- |
| `hello` | 连接建立/重建，携带协议版本与全量重发标志 |
| `state` | 任务状态（核心） |
| `ambient` | 天气 |
| `clock` | 本地日期/星期（设备无 RTC/NTP，必须由 host 下发） |
| `celebrate` | 任务完成庆祝页：任务名 + 5 秒烟花动画 |
| `sound` | 通知音效配置：总开关 + 运行/完成/待机各自开关与选择 |
| `pet` | 宠物情绪（`idle/happy/busy/sleep`）。空状态按页面推导：离线为 sleep，背光变暗或熄灭为 sleep，任务页为 busy，庆祝页为 happy，其余为 idle。Host 在助手这一轮正在跑时发 `busy`，轮次结束发 `idle`。`busy`/`happy` 在连线时优先于变暗；`idle` 在变暗或熄灭时仍改为睡。idle/happy/busy 播主机下发的宠物帧，并按情绪改变帧间隔；sleep 改画内置闭眼睡姿，不播这些帧。该帧不点亮背光 |
| `heartbeat` | 保活（3s） |
| `asset_chunk` | 宠物资产分块（逐块 ACK 流控） |
| `notice` | 主动通知：`kind`(info/warn/action) + `title` + `body` + `ttl_s`，见 §4.5 |
| `silence` | 勿扰窗口：`for_ms`（剩余毫秒）+ `dim_only`，见 §4.6 |

### Device → Host

| type | 用途 |
| --- | --- |
| `hello` | 自报 `proto/fw/board/disp`（玻璃宽高、是否圆屏、`panel`、`font`）、`touch`、`key`；`asset_mode:"bpt1"` 表示接受裸宠物帧 |
| `input` | `tap`：短按，`index` 是切到的轮播任务。Host 打开待确认任务，没有待确认时打开 `index`。`confirm`：双击，不翻任务；没有待确认时 Host 不动作，有待确认才打开并在评审门上执行确认。左右滑只在设备上钉住或放开 3 秒轮播，不发 `input` |
| `state_ack` | 已应用 + 当前页面 + 缺字计数；带回 `ts_ms` |
| `heartbeat` | `uptime_s` / `heap_min` / `page` / 累计缺字数 `missing_glyphs` |
| `log` | 设备日志（替代 printf） |
| `asset_ack` | 已提交的资产块 `{frame,bytes,ready}`；Host 据此逐块推进 |

## 3. 任务状态 `state`（核心）

```json
{"type":"state","proto":2,"ts":1769900000,"seq":42,"stale":false,
 "counts":{"total":7,"in_progress":2,"pending":1,"paused":0,"done":4,"failed":0},
 "current":[
   {"id":"task-a1","title":"整理会议纪要并导出 Word","progress":0.8,"phase":"编码执行","elapsed":"12 分钟"},
   {"id":"task-b2","title":"文档导入：季度报表.xlsx","progress":-1}
 ],
 "attention":{"kind":"pending","id":"task-c3","title":"确认技术方案"}}
```

### 3.1 计数语义（与侧栏严格对齐）

计算发生在 **GUI 进程内**（见开发计划 §5.1），设备**不自行推断**。

| 字段 | 判定（`taskStatusBucketFor` 语义） |
| --- | --- |
| `in_progress` | `bucket=='running'` 或 `isLiveRunningTaskRow()` |
| `pending` | `bucket=='pending'`（待我确认） |
| `paused` | `bucket=='paused'` |
| `done` | `bucket=='completed'` |
| `failed` | `bucket=='other'`（失败/取消/阻塞；设备标签为"异常"） |
| `total` | 上述五者之和 |

**不变式**：`total == in_progress + pending + paused + done + failed`。
设备校验失败 → 显示"数据异常"页 + `log{level:"error"}`，**不渲染错误计数**。

### 3.2 字段约束

- `seq`：单调递增，设备用于丢弃乱序/重复帧。
- `stale`：`true` 表示数据超过 60s 未刷新（host 卡住/系统休眠）。
- `current`：≤5 条，按侧栏顺序；`title` UTF-8 ≤64 字节（设备端按字节截断，
  不切断多字节字符）。
- `progress`：`0..1`。主机按已生成的工作流目录取 `(阶段序号 + 1) / 阶段数`。编程目录里的最后一段是 `review`（验收确认）；引擎若写成 `verification`，按同一段计算。对不上的阶段传 `-1`，设备画来回移动的进度块。
- `phase`：该阶段的中文名，UTF-8 ≤48 字节。不知道则省略。
- `elapsed`：这条进行中任务距 `last_activity`（没有则用 `created_at`）的时长，主机格式化成「刚刚」「12 分钟」「2 小时」「3 天」，UTF-8 ≤16 字节。大约每 30 秒重算；文字没变就不重发。不知道则省略。
- `attention`：当前最需要看的一条。`kind` 为 `pending`、`failed`、`paused`，优先级按这个顺序，只带一条 `title`（UTF-8 ≤64 字节）。没有则省略。
- `ts_ms`：Host 发送时刻的 Unix 毫秒。设备在 `state_ack` 里原样带回；Host 用本机时钟相减得到上屏延迟，不使用设备时钟。缺省或 0 表示旧固件，不计算。

### 3.3 设备端渲染

- `in_progress > 0` → 任务页。否则若有 `attention` → 注意力页，写出种类和标题，顶上留主机发来的日期，不按住背光；接受这条 `state` 时点亮一次。再否则 → 待机页。
- 任务页底部在有 `attention` 时改画「待确认/异常/已暂停」加标题，不再只显示个数。任务页另有一枚不动画的小宠物，跟着当前情绪。圆屏把阶段名和已进行多久画在顶部弧线上，方屏画在顶栏；两项都没有时仍写 MaClaw。
- `current` >1 时每 3s 轮换；短按触摸立刻切到下一条并重新计时。长按约 0.7s 切换音效总开关。
- 标题默认截断 + 省略号；长按才滚动。

## 4. 天气 `ambient`

字段对齐 `guiapp/device_ambient_weather.go` 的 `deviceAmbientWeather`：

```json
{"type":"ambient","proto":2,"ts":1769900000,"stale":false,
 "weather":{"summary":"晴","temperatureC":23,"location":"北京"}}
```

- 设备写入 NVS（复用 `weather_cache_service` 语义）；断连后显示并标陈旧。
- `stale:true` 由 host 在数据超过 `deviceAmbientExpiresAfter`（2h）时设置。

## 4.1 时钟 `clock`

设备没有 RTC 与 NTP，待机页的日期完全由 host 提供。Host 在连接时、每分钟、
以及日期跨天时下发：

```json
{"type":"clock","proto":2,"clock":{"date":"10月27日","weekday":"周二"}}
```

- 字符串由 host 按本地时区格式化，设备不做日历运算。
- Host 每秒/每分钟重发是幂等的；设备只覆盖显示值。

## 4.2 任务完成庆祝 `celebrate`

Host 在快照对比中检测到"某个进行中任务消失且 done 计数增加"时，先发
`state`（更新计数），随后发：

```json
{"type":"celebrate","proto":2,"celebrate":{"title":"整理会议纪要","seconds":5}}
```

- `title`：刚完成的任务名（UTF-8 ≤64 字节，设备端与 `state.current[].title`
  同样截断）。
- `seconds`：庆祝页时长，默认 5，设备端夹在 2–10 秒。
- 设备行为：立即切到 celebrate 页；前 2.2 秒显示"✓ 任务完成 + 任务名"，
  任务名随后消失；烟花动画持续到 `seconds` 结束，然后自动回到任务页
  （仍有进行中任务）或待机页（无进行中任务）。
- Host 判定是保守的：删除任务（`total` 减少）不庆祝；无法确定任务名
  （例如完成的任务不在上一次 `current` 列表中）不庆祝；同一完成只发一次。
  有任务 id 时按 id 判断离开，同名的另一条还在进行也会庆祝。

## 4.3 通知音效 `sound`

Host 在连接时和每次修改后下发完整配置：

```json
{"type":"sound","proto":2,"sound":{
  "master":true,
  "running":{"enabled":true,"effect":0},
  "complete":{"enabled":true,"effect":0},
  "standby":{"enabled":true,"effect":0},
  "attention":{"enabled":true,"effect":0}}}
```

- `master=false` 时设备完全静音，忽略各事件自己的开关。
- `effect`：`0..4`，对应固件内置的 5 段 16kHz 立体声 PCM 音效。
- 触发时机（每个事件每次只响一次）：
  - 运行中：待机页 → 任务页；
  - 完成：进入庆祝页（任务完成）；
  - 待机：任务页 → 待机页（从庆祝页返回待机不重复响）；
  - 需要查看：注意力那一条第一次出现。有 `id` 时按 `id`，否则按标题。同一条一直在就不重复；这条消失后再出现会再响一次。注意力页仍不按住背光。
- 旧主机没带 `attention` 时，设备保持这一项的现有开关（缺省为开）。
- 设备持久化到 NVS；Host 重连后再次下发覆盖。旧的三事件存档会保留，需要查看这一项用缺省。
- 默认值：总开关开、四个事件全开、`effect=0`。
- 设备长按屏幕或正面按键后用同一条 `sound` 帧把新配置回给 Host。Host 只保存，不再回发，避免来回覆盖。背光已变暗或熄灭时，这一下只点亮屏幕，不翻任务，也不切换静音。
- 短按等 280ms，没有第二下才算 `tap`：`{"type":"input","proto":2,"input":{"gesture":"tap","page":"tasks","index":0}}`。这 280ms 里若下一笔是滑动或长按，先发出这次 `tap`，再钉住轮播或切换静音。
  Host 把窗口带到前面，并打开第一条待确认任务；没有待确认时打开 `index` 对应的进行中任务。Host 不回发。
- 280ms 内第二下是 `confirm`，不翻轮播。Host 只在存在待确认任务时打开它；该任务带 `pending_review` 时再执行「确认并推进」。没有待确认则忽略。
- 圆屏在任务页左右滑过约 48px 钉住当前轮播，序号改成强调色。中途滑回起点仍然算滑过。滑过阈值后继续按住也不会改成静音，松手才钉住。采样只拿到一个点时，触摸芯片在这一按里新出现的左滑或右滑同样算，上一笔留下的手势码不算。再滑一次恢复 3 秒轮换。只剩一条任务时钉住放开，计时回到第一条，下一轮重新等 3 秒。短按在钉住时仍会切到下一条。提问页和庆祝页不钉轮播。方屏按键没有坐标，不能滑。
- 240 方屏没有触摸芯片。正面按键是 GPIO0，低电平按下，短按和长按与圆屏相同，hello 用 `key:true` 标出。

## 4.4 宠物资产 `asset_chunk`

Host 连接后把 GUI 当前宠物渲染成 **8 帧 128×128 RGB565+A8**
（450ms/帧，约 3.6s 循环）下发：

```json
{"type":"asset_chunk","proto":2,"asset":{
  "frame":0,"frames":8,"w":128,"h":128,
  "offset":0,"total":49152,"crc32":123456,"frame_ms":450,
  "data":"<512 字节原始数据的 base64>"}}
```

- 单帧 49152 字节（RGB565 小端 + 1 字节 alpha）。设备 `hello.asset_mode` 为
  `bpt1` 时，Host 改发裸帧：魔数 `BPT1`、小端头 28 字节、单块最多 1024 字节原始像素，
  块内可以含 `0x0A`，不能按行切分。`asset_ack` 仍是 JSON。旧设备不带 `asset_mode`，
  Host 继续按 512 字节 base64 JSON 行发送。
- **逐块 ACK**：设备每提交一块回
  `{"type":"asset_ack","proto":2,"asset_ack":{"frame":0,"bytes":512,"ready":false}}`，
  Host 收到匹配的 `frame/bytes` 后才发下一块。USB CDC 会整体缓冲一次突发
  写入，固定延时在 Windows 上又受 15ms 定时器粒度影响，只有 ACK 能同时保证
  不丢块和可接受的传输时间（8 帧 768 块实测约 4s）。
- 设备按 `offset == 已收字节数` 严格顺序落盘；出现空洞直接拒绝且不回 ACK，
  Host 在超时后中止本次传输，避免“看似成功、CRC 才发现缺块”。
  设备 USB 接收缓冲 16 KiB，坏帧日志限量输出，防止日志反压放大丢包。
- PSRAM 分配 8×49152 字节缓冲；每帧收满后校验 CRC32（IEEE），全部帧通过后
  整包切换渲染，最后一帧的 ACK 带 `ready:true`。
- 传输中或校验失败时继续显示内置矢量宠物；传输不阻塞状态帧与心跳。
  连接时先下发 `state/ambient/clock`，再传宠物资产。
- 待机页布局：**日期画在顶部内环**（r=138，整体上移 3px，全角数字），
  “未连接/待确认”在 y=50（240×240 方屏上按 1.25 倍单元格绘制，玻璃上占
  y=33..52，与宠物顶部（canvas y=82，玻璃 y=54）留 1px 间隙）；宠物居中放大到 176px（底边 y=258）；
  **天气+温度画在底部外环**（r=142）、**地点画在内环**（r=112），
  字符沿弧旋转，为宠物留出中心空间。

## 4.5 主动通知 `notice`

Host 侧的 heartbeat / 后台任务 / 提醒把一句话推到玻璃上。它不是 `state` 的一部分：
`state` 帧不能把它冲掉，它自己按 TTL 过期。

```json
{"type":"notice","proto":2,"notice":{"id":"hb-42","kind":"warn","title":"备份失败","body":"外置磁盘未挂载","ttl_s":30}}
```

| 字段 | 约束 |
| --- | --- |
| `kind` | `info` / `warn` / `action`，缺省按 `info`；只影响标签颜色与文案 |
| `title` | 必填，≤64 B（`MaxTitleBytes`），单行居中，超出加省略号 |
| `body` | 可选，≤96 B（`MaxNoticeBodyBytes`），最多两行 |
| `ttl_s` | 1..600（`MaxNoticeTTL`），缺省 30 |

- 设备行为：`page_of()` 把 notice 排在 `prompt` 之后、`celebrate` 之前，**优先于任务页与待确认页**——
  一个"有任务在跑就看不到"的提醒不算提醒。页面显示 kind 标签 + 标题 + 正文，并保持背光。
- 同 `title`+`body` 重复下发只刷新到期时间、不重新响铃（与 `attention` 的去重口径一致）。
- 下发空 `title` 的 `notice` 帧即"收起"，Host 用它在 TTL 到期前撤下；设备侧另有 TTL 兜底，
  即使这一帧丢了也不会把提醒永久钉在屏上。
- Host 重连时若提醒仍在 TTL 内会重发一次，过期则不重发（旧提醒上屏比没有提醒更糟）。

## 4.6 勿扰 `silence`

```json
{"type":"silence","proto":2,"silence":{"for_ms":5400000,"dim_only":true}}
```

| 字段 | 约束 |
| --- | --- |
| `for_ms` | 剩余毫秒；`0` 表示解除。设备无 RTC，所以传**剩余时长**而不是绝对时刻 |
| `dim_only` | 为真时只静音、不熄屏（`60s` 变暗仍然生效，`120s` 熄屏跳过） |

- 设备行为：`buddy_sound_event()` 在选曲之前先比一次窗口，命中就直接返回。
  规则只有这一处，任何调用点都不可能漏掉；画面照常刷新，只是扬声器安静。
- 断连不会让设备永久静音：窗口按本地单调时钟倒数，到点自动失效。
- 这是 `notice` 的配套而非可选项：主动通知一旦存在，就必须给出"别吵我"。

## 5. 控制台隔离（P0-2，强制）

`iot-agentos/sdkconfig.defaults:30-31` 当前启用 USB 控制台，日志与协议会交织。
buddy 固件必须：

```ini
CONFIG_ESP_CONSOLE_NONE=y
```

或保留 UART0 调试（`CONFIG_ESP_CONSOLE_UART_DEFAULT=y` + `CONFIG_ESP_CONSOLE_SECONDARY_NONE=y`）。

**验收**：刷入后 USB 口抓包必须 100% 为 `{` 开头的 JSON 行。

## 6. 时序与容错

```text
host                                   device
 │ ── hello{proto:2,full_resend:true} ─▶ │
 │ ◀── hello{proto:2,fw,board,disp} ──── │
 │ ── state{seq:1,...} ─────────────────▶ │ 任务页
 │ ◀── state_ack{applied:1,page:"tasks"} │
 │ ── ambient ──────────────────────────▶ │ 写 NVS
 │ ── heartbeat (3s) ───────────────────▶ │
 │        （10s 无任何 host 消息）         │ 判离线 → 待机页 + 离线角标（保留最后计数）
 │ ── hello{full_resend:true} ──────────▶ │ 重连，全量重建
```

- **心跳 3s**；设备 **10s** 超时判离线。`state`/`ambient` 和宠物帧（含 BPT1）也算保活，不点亮背光。
- 心跳、每分钟时钟、天气刷新不点亮背光。被接受的任务状态、庆祝、静音和 `hello` 会点亮。任务页或错误页还在显示时背光保持常亮，空闲计时从回到待机页才开始。
- 任务统计和标题没变时 Host 不重发 `state`。陈旧只在收下统计时它就已经过期才标上；统计在内存里放久了，或 USB 重连，都不会再被标成陈旧。天气内容没变时 Host 只刷新观测时间，不重发 `ambient`；若玻璃上还挂着陈旧标记，则补发一帧把它清掉。天气变了也只发 `ambient`，不连带 `state`。超过两小时没有新的观测时，Host 补发一次带陈旧标记的 `ambient`。设备只在摘要、地点或温度变化时写天气 NVS，仅过期标记变化不写。
- **重连必须全量重发**（`hello.full_resend=true`），设备不做会话记忆。
- 离线时**保留最后已知计数**并打"离线"角标，**不清零**（避免误以为任务消失）。断线超过 60 秒时顺带标陈旧；心跳恢复后这个标记回到主机上次下发的值，不会因为中间断过一直挂着。
- `seq` 回退或重复 → 设备忽略该帧，不点亮背光，`log{level:"warn"}`。
- 设备缓冲满 → 丢弃最老的未处理帧（新状态覆盖旧状态是期望行为）。

## 7. 威胁模型

**物理接入即信任**：任何能打开 COM 口的本机进程都可读写。不做鉴权，理由：
- 与现有工具一致（`ClawMateMaker` 刷机、`scripts/wake-esp32-devices.ps1` 均无鉴权）；
- 设备不持有凭据、不连接网络，被写入的最坏结果是显示错误内容；
- 若日后需要，可在 `hello` 增加 token 字段（协议预留，首版不实现）。

**不写入敏感数据**：buddy 不下发 API Key、Token、文件内容；`state.current[].title`
来自任务标题，属用户本机可见信息。

## 8. 单一来源与双端一致性（P2-1）

协议常量在 C（固件）与 Go（host）两侧各写一份必然漂移。规定：

1. `buddy/protocol/spec.json` 为**唯一来源**（消息类型、字段、上限）。
2. 由脚本生成 C 头与 Go 结构体常量。
3. 双端各有一组**协议回放测试**：用同一批录制帧跑解析，断言结果一致。

## 9. M0 spike 待验证项（结果回填本节）

- [ ] 打开/关闭端口是否导致复位（看启动日志时间戳）
- [ ] 显式 DTR=false / RTS=false 下的行为
- [ ] host 持有端口时 esptool 能否烧录（预期不能 → 定义释放流程）
- [ ] `CONFIG_ESP_CONSOLE_NONE` 后 USB 口是否纯净
- [ ] 1024B 行吞吐与丢包
- [ ] 快速插拔 10 次：COM 号是否漂移、重连耗时
- [ ] 刷 buddy 固件后 NVS/storage 是否保持（分区表未变的前提下应保持）
