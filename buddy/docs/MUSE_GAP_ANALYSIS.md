# buddy × Meta Muse 能力对比与功能路线

- 日期：2026-11-04　对象：`buddy/`（固件 + Go 协议/服务 + GUI 集成）
- 结论一句话：**buddy 现在是一块"只读状态牌"（tasks / standby / prompt / celebrate / attention
  五页 + 5 段内嵌提示音），Muse 是一台"能听、能看、能替你办事、还会主动找你"的随身 agent。**
  两者之间缺的不是算力，而是**双向链路**：buddy 的上行只有 `input` 手势（tap/hold/confirm）
  和 `log` 诊断文本（`buddy_protocol_send_log`，给 host 看日志，不是对话），
  没有语音、没有可下发的任意音频、没有"批准/拒绝"语义，也没有任何 host→设备的主动通知类型。
- 因此最值得做的三件事按顺序是：① 把 host 已有的**主动通知（heartbeat）**送上一块玻璃；
  ② 让设备能**显示并朗读一句话**（字幕/回复），复用已有的 `asset_chunk` 与 `sounds.pcm` 思路；
  ③ 把 `input.confirm` 接成**真正的批准/驳回**，让"替你办事"闭环。

---

## 1. Muse 的能力清单（公开资料）

| # | 能力 | 形态 | 来源 |
| --- | --- | --- | --- |
| M1 | 代执行任务：购物、填表、发邮件、规划行程，跨 Instagram/WhatsApp/第三方 App | 手机/桌面/眼镜同一 agent | Meta《Meet Muse》2026-09-08；Connect 2026 主题演讲报道 |
| M2 | 长期记忆 + 用户可控（可查看/编辑/删除），语音优先、主动式 | 端 + 云 | Connect 2026（proactive, voice-first memory） |
| M3 | 全双工、可打断的低延迟语音对话 | 眼镜/手机 | Connect 2026 |
| M4 | 实时视觉理解（"我看到的是什么"） | 眼镜摄像头 | Meta 多模态眼镜页 |
| M5 | 眼镜端 live captions（实时字幕）、实时翻译、消息、音乐 | 眼镜 HUD | Connect 2026 |
| M6 | 手势/指环交互（Neural Band） | 硬件 | Connect 2026 |
| M7 | 连接器生态（Google Workspace、Ticketmaster、Spotify…）+ 自定义 Muse 开发平台 | 云 | Muse 发布报道 |
| M8 | 自主写代码、把大任务拆给子 agent、设定时任务产出文档/PDF/仪表盘 | 云 | 中文发布报道（环球网/光明网转载 engadget） |
| M9 | 隐私约束：录制指示灯、端侧唤醒词、记忆加密 | 硬件 + 固件 | Connect 2026 |
| M10 | 明确**不做**：不转写对话、不出会议纪要 | 产品定位 | Legend Memory 分析 |

> 引用只作能力对照；具体功能与地区/机型绑定，细节以 Meta 官方博客为准。

---

## 2. buddy 现状（代码事实）

| 维度 | 现状 | 证据 |
| --- | --- | --- |
| 链路 | USB-Serial/JTAG 行帧 JSON ≤1024B，心跳 3s / 离线 10s | `protocol/spec.json`、`docs/PROTOCOL.md` |
| 消息类型 | host→设备 9 种、设备→host 7 种 | `protocol/spec.json` `types` |
| 页面 | tasks / standby / prompt / celebrate / attention | `firmware/main/buddy_ui.h` `BUDDY_PAGE_*` |
| 上行交互 | `tap`（切任务 + 唤起窗口）、`confirm`（双击）、`hold`（静音）、`swipe`（仅设备内） | `buddy_touch.c:21-36`、`protocol.Input` |
| 下行富内容 | 宠物 8×128×128 RGB565+A8，BPT1 二进制分块 + CRC32 + 逐块 ACK | `protocol/bpt1.go`、`buddy_pet.h` |
| 声音 | 5 段 16 kHz 立体声 PCM（内嵌 214 KB），总开关 + 分事件开关，写 NVS | `buddy_sound.c`、`tools/generate_sounds.py` |
| 麦克风 | **未使用**：`i2s_new_channel(..., NULL)` 只建 TX，`.din = I2S_GPIO_UNUSED`；板上有 ES7210(0x40) + DIN 13 | `buddy_sound.c:170-193`、`iot-agentos/main/boards/echoear_2st/echoear_audio_profile_adapter.h:16-19` |
| 摄像头 | **无** | 硬件基线表（`README.md` §硬件基线） |
| 无线 | `CONFIG_BT_ENABLED` 未开；WiFi 虽在 `sdkconfig` 里为 `y`，但**代码未初始化，且镜像里没有一个 `libesp_wifi.a` 成员**（map 实测 0 个），是死配置 | `firmware/sdkconfig`、`firmware/sdkconfig.defaults`、`build/buddy_firmware.map` |
| 体积 | round 构建 2,821,888 B = app 分区 74.2%，剩 979,200 B（956 KiB）；门禁 ≤2.9 MB 只剩 ~219 KB | `firmware/build/buddy_firmware.bin`、`partitions.csv` |
| 主动通知 | host 已有 `agent.HeartbeatEngine`（5 min 轮询），回调里只 `log.Printf` + `// TODO: emit to frontend via Wails event` | `guiapp/openhuman_wiring.go:95-101` |
| 待确认 | host 侧已知"待确认优先于当前任务"，但设备 `confirm` 只做 `WindowShow` | `guiapp/buddy_service.go:147-162` |

---

## 3. 差距矩阵

判据：**硬件是否具备**（麦/摄/屏/触）→ **固件是否已有通路** → **体积是否够** → **host 是否已有能力可复用**。

| Muse 能力 | buddy 现状 | 硬件 | 结论 | 优先级 |
| --- | --- | --- | --- | --- |
| M1 代执行任务 | 只显示任务三计数；`attention` 只带一条标题 | ✅ | **可做**：把待确认项变成可操作项（见 A3） | P0 |
| M2 记忆 + 主动式 | 无任何主动通知类型 | ✅ | **可做**：新增 `notice` 帧，接 heartbeat（A1）；必须同时给"别吵我"（A5） | P0 |
| M3 语音对话 | 无麦克风通路；有喇叭 | 麦在 round 板上（ES7210+DIN13），方屏模块无麦 | **可做（round 限定）**：按住说话 → USB 上传 PCM → host ASR → 回复（B1） | P1 |
| M4 视觉理解 | 无摄像头 | ❌ | **不做**。真要视觉就换成 host 的 `screenshot`/摄像头，屏幕只显示结论 | — |
| M5 实时字幕/翻译 | 无字幕帧；字体已有 16px/24px 两套 | ✅ | **可做且性价比最高**：新增 `caption` 帧，两行大字（A2） | P0 |
| M6 手势/指环 | 已有 tap/hold/double/swipe + 240 模块单键 | 部分 | **可做**：滑动分页、长按菜单已有雏形，补"拒绝"手势 | P2 |
| M7 连接器生态 | 与设备无关（host 侧 agent 已有工具集） | ✅ | **可做**：设备当"入口"——扫码把手机/会话接上（A4） | P1 |
| M8 定时任务/产出物 | host 有 `SlotKindScheduled`、产出物界面 | ✅ | **可做**：完成时用 `celebrate` + 产出物标题（已有 90%） | P2 |
| M9 隐私/端侧唤醒 | 无麦；无指示灯概念 | ❌/部分 | 唤醒词**模型**其实不大（`wn9s_hiesp` 实测 125,783 B），真正吃体积的是 AFE/wakenet **库**：同仓库的 `build-echoear-audio` 只链接了 multinet 命令词栈就已占 326,247 B（`dl_lib` 252,678 + `multinet` 49,660 + `fst` 15,009 + `c_speech_features` 5,408 + `hufzip` 3,492），**再加 AFE 就顶到剩余 956 KB 的一半以上**，且会挤掉字库退路；背光本身可作为"在看/在听"提示 | — |
| M10 不转写对话 | 一致（buddy 不做录音） | — | 保持：**只在用户按住时采音**，不做常开转写 | — |

---

## 4. 建议实现（按投入排序）

### A 档：不动硬件、只加协议帧与页面（每项 ≤1 天）

**A1　`notice` 主动通知帧（把 heartbeat 送上玻璃）**
- 协议：host→设备 `{"type":"notice","notice":{"kind":"info|warn|action","title":"…","body":"…","ttl_s":30}}`，
  `title` ≤64 B、`body` ≤96 B（沿用 `TruncateTitle` 口径）。
- 固件：新页 `BUDDY_PAGE_NOTICE`，插在 `page_of()`（`buddy_ui.c:459`）的
  `prompt` 之后、`celebrate` 之前——注意 `attention` 现在排在 `in_progress > 0` **之后**，
  有任务在跑就看不到，所以 notice 不能照抄它的位置；`ttl_s` 到期自动回原页；
  首次出现触发 `BUDDY_SOUND_ATTENTION`（复用既有去重逻辑 `main.c:57-72`）。
- host：`openhuman_wiring.go` 的 heartbeat 回调改发 `runner.SetNotice(...)`，替掉那条 TODO。
- 验收：`go test ./buddy/...` 绿；设备在 standby 页收到 notice 后 ≤1 s 显示并在 ttl 后回落；
  同 ID 不重复响铃。

**A2　`caption` 实时字幕帧**
- 协议：`{"type":"caption","caption":{"line1":"…","line2":"…","hold_ms":2500}}`，每行 ≤48 B。
- 固件：复用 `draw_prompt_page` 的排版（`buddy_ui.c:1359`），但不进 `prompt` 页——字幕要能
  **叠在任务页上方**，否则用户一有任务就看不到字幕。
- host：来源可以是 `asr` 工具结果、IM 消息、或系统音频转写；**设备不承担识别**。
- 验收：字幕帧 20 Hz 更新不闪屏（`buddy_ui_render` 的 `content_changed` 分支需加 caption 比较）。

**A3　`input.confirm` → 批准 / 拒绝闭环**
- 现状：`focusFromBuddyInput` 只发事件 + 抬窗口（`buddy_service.go:147`），而且只对
  `tap` / `confirm` 生效，`hold` 被直接丢弃。
- **前置阻塞**：`page_of()` 把 `attention` 排在 `in_progress > 0` 之后，只要有一个任务在跑，
  待确认页就永远不上屏——批准闭环必须先把这个优先级改掉（建议 `ask` 插在 `prompt` 之后）。
- 改动：`attention.kind` 增 `"ask"`（带 `options:["批准","拒绝"]`）；设备双击 = 批准，
  长按第二下 = 拒绝（或在 ask 页用 swipe 切换选项）；host 收到后调用已有的 pending decision 处理，
  再把结果用 `state` 回写。
- 价值：这是 Muse「替你办事」在副屏上的最小闭环——**不用打开电脑就能放行一次操作**。

**A4　`handoff` 扫码把手机接上（Muse 的连接器，buddy 版）**
- 现状：`esp32s3-maclaw-client` 已经用 `espressif/qrcode` 在屏上画二维码
  （`board_port_show_qrcode`，`qrcodegen.c` 46 KB），buddy 这边一行都没有。
- 做法：host 生成一次性配对 token，用 `notice` 的 `body` 位置发一个 `handoff.url`；
  固件加 ~3 KB 的 QR 渲染（qrcodegen 的 C 源可直接编进来）画在 standby 圆内。
- 价值：手机扫码直接落到那次会话/那个任务，不用在 PC 上翻。这是 Muse「连接器」在
  副屏上唯一讲得通的形式——设备不联网，但可以是**入口**。
- 体积：+30–40 KB（含 qrcodegen），仍在 956 KB 内。

**A5　`silence` 夜间静默 / 专注勿扰**
- 现状：声音只有总开关 + 4 个分事件开关（`buddy_sound.h`），没有任何时间维度；
  背光只有 `60s 变暗 / 120s 熄灭` 两条固定阈值（`buddy_display.c:68-70`）。
- 做法：`{"type":"silence","silence":{"until_ms":…,"dim_only":true}}`，固件只存一个
  "静默到期时刻"，`buddy_sound_event` 里先比一次时间就返回。**不需要 RTC**——
  用 host 下发的剩余毫秒，断连后按 `BUDDY_OFFLINE_MS` 自然失效。
- 价值：Muse 是"主动找你"的，主动通知一旦做出来，就必须同时给出"别吵我"，
  否则 A1 会变成骚扰。这是 A1 的配套，不是可选项。

**A1 / A5 已落地（2026-11-04）**：`notice` 与 `silence` 两个帧已按本节实现，
口径与代码一致——`protocol.go` 的 `Notice`/`Silence`、`service.go` 的 `SetNotice`/
`SetSilence`/`sendNotice`、固件 `BUDDY_PAGE_NOTICE`（在 `page_of()` 中排在 `prompt` 之后、
`celebrate` 之前）、`buddy_state_apply_notice`/`buddy_state_apply_silence`、
`buddy_sound_event` 单点拦截。协议细节见 `PROTOCOL.md` §4.5 / §4.6。
两处与本节的偏差是有意的：

1. `silence` 传 `for_ms`（剩余毫秒）而非 `until_ms`：设备没有 RTC，绝对时刻无法比较；
   剩余时长让设备本地倒数，断连即自然失效。
2. notice 的正文上限与 TTL 上限进了 `spec.json`（`max_notice_body_bytes` /
   `notice_max_ttl_s`），由 `genspec` 生成到固件头，避免两端各写一份常量。


### B 档：需要协议 v3 + 固件新通路（每项 2–4 天）

**B1　按住说话（round 板限定）**
- 固件：`i2s_new_channel(&ch, &s_tx, &s_rx)`，RX 用 `.din = GPIO_NUM_13`，16 kHz/16 bit/mono，
  先初始化 ES7210(0x40)（`iot-agentos` 有现成寄存器表）；按住时把 PCM 按 **BPT1 二进制帧**
  （已支持 1024 B 负载、magic 分流）反向推给 host，松手发结束标记。
- host：收到 PCM → 写临时 WAV → 现有 `asr` 工具（`guiapp/app_asr.go`、`im_tool_asr.go`）→
  agent 回合 → 回复走 A2（显示）+ B2（朗读）。
- 带宽：16 kHz×16 bit mono = 32 KB/s，USB CDC 无压力；但**每秒约 32 个 BPT1 帧**，
  需要给 `asset_ack` 之外的单向流做限速/丢帧策略（现有逐块 ACK 不能照搬）。
- 风险：ES7210 与 CST816 共 I2C（11/12），`main.c` 的启动扫描已证明二者都在总线上；
  麦克风初始化失败必须**不致命**（沿用 `buddy_sound_init` 的降级风格）。

**B2　`audio_clip` 下发任意一句话**
- 现在设备只能播内嵌 5 段 PCM。要"朗读回复"，两条路：
  ① 端侧 TTS：`esp-tts` 中文库 1.5 MB + 音色 4.5 MB —— **装不进 956 KB，否决**；
  ② **host 渲染 PCM 下发**：复用 `asset_chunk`/BPT1 通道，加 `kind:"audio"` 与
     `{clip_id, offset, total, crc32}`，设备收齐后播放。10 秒 16 kHz 单声道约 320 KB，
     PSRAM 充裕，但要和宠物资产抢同一个重组缓冲区（需分配器或分时）。
- 建议先做 ②，把"一句话"控制在 ≤6 秒。

### C 档：受硬件限制，明确不做

- **视觉/拍照理解**：无摄像头。若产品上必须有，形态应是"host 截图/摄像头 → 结论上屏"，
  而不是给 buddy 加眼睛。
- **端侧唤醒词**：模型只有 125.8 KB（`wn9s_hiesp`），但 AFE + wakenet 的**库**才是开销大头
  （同仓库 `build-echoear-audio` 仅 multinet 栈就 326 KB），叠加后挤掉字库退路，收益不抵成本。
- **无线/脱离 PC**：`CONFIG_BT_ENABLED` 关闭、WiFi 未初始化；buddy 的定位就是"插上即用、免配网"，
  改无线等于换产品。
- **对话转写/会议纪要**：Muse 自己也不做（M10），且与"只在按住时采音"的隐私承诺冲突。

---

## 5. 预算与验证

| 项 | 数值 |
| --- | --- |
| app 分区 | 3,801,088 B（`0x3a0000`） |
| 当前 round 构建 | 2,821,888 B（74.2%），剩 979,200 B |
| 其中字库+音效资产 | 2,441,788 B（cjk24 1.44 MB + cjk16 0.66 MB + ext 23 KB + sounds 214 KB） |
| 其中代码/常量 | ≈ 380,100 B |
| A 档五项预估增量 | A1–A3 + A5 合计 +12–20 KB（新页 + 4 个帧类型，无新资产）；A4 另加 +30–40 KB（qrcodegen） |
| B2 音频下发 | 不加固件体积（走 PSRAM 缓冲） |
| 最坏情况（A1–A5 全做） | ≈ 2.87 MB，仍在门禁 ≤2.9 MB 内，但余量只剩 ~30 KB |

验证口径沿用现有习惯：`go test ./buddy/...`、`powershell -File build\run_idf.ps1 -WorkDir buddy\firmware -B build build`、
真机 `tools/flash-buddy.ps1` 后看 `state_ack` / `missing_glyphs=0` / 页面切换日志。

---

## 6. 一句话取舍

buddy 不该变成"小号 Muse"：它没有眼睛、装不下唤醒词、也不该常开麦克风。
它该做的是 Muse 那套能力里**离人最近的一段**——**通知、字幕、批准、入口**。
这四件事全部落在 host 已有的 heartbeat / asr / pending-decision / 配对之上，
设备只负责"显示 + 一个手势"，是投入产出比最高、也最不破坏现有定位的方向。

落地顺序建议：**A1 + A5 一起做**（主动通知没有静默开关就是骚扰），再做 **A3**（先把
`page_of()` 的优先级理顺，否则批准页被任务页挡住），然后 **A2**，最后 A4 / B 档。
