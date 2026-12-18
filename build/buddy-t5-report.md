# T5 验证运行报告 — buddy 固件

日期：2026-11-02

## 1. 代码基线

- git HEAD：`f75eac7675a593d2325ff50d34380150cc6022c3`
  `feat: V8.1.0.12490 发版——token bank 共享与管理端、windsurf 客户端跟进`
- 工作区唯一与固件相关的改动：`buddy/firmware/main/buddy_protocol.c`
  （`rx_task` 栈 4096 → 8192，修 state 帧导致的栈溢出复位）
- 未提交目录：`buddy/firmware/build-debug/`、`buddy/firmware/tools/host_preview/`（本地构建产物/工具，不参与本次烧录）

## 2. 构建

```
powershell -File build\run_idf.ps1 -WorkDir buddy\firmware fullclean
powershell -File build\run_idf.ps1 -WorkDir buddy\firmware -B build build
```

- 工具链：ESP-IDF 6.0.2，target esp32s3，panel `CONFIG_BUDDY_PANEL_ST77916_360`
- 结果：1094/1094 步完成，`Project build complete`，0 error / 0 warning
- 产物：`buddy/firmware/build/buddy_firmware.bin`
  - 2,129,728 字节（0x207F40，2.03 MiB，占 0x3A0000 app 分区 56%，剩 44%）
  - SHA256 `6b8e15342a888ccd678b3fcd2909b6786127c0e0007814b3230b84064b6b75b0`
  - 日志：`build/buddy-build.log`、`build/buddy-clean.log`、`build/buddy-build-manifest.txt`

## 3. 烧录

- 端口：COM5（USB VID_303A&PID_1001，Espressif USB-Serial/JTAG）
- 芯片：ESP32-S3 (QFN56) rev v0.2，8MB PSRAM，16MB flash，MAC 98:a3:16:d1:61:bc
- 命令（esptool 5.3.1）：

```
python -m esptool -p COM5 -c esp32s3 -b 460800 --before default-reset --after hard-reset \
  write-flash --flash-mode dio --flash-size 16MB --flash-freq 80m \
  0x10000 build/buddy_firmware.bin
```

- 结果：压缩 1,252,803 字节写入 0x10000，21.4 s / 797.8 kbit/s，`Hash of data verified`
- 独立复验：`verify-flash 0x10000 buddy_firmware.bin` → `Verification successful (digest matched)`
- 日志：`build/buddy-flash.log`、`build/buddy-verify.log`、`build/buddy-flash-manifest.txt`

## 4. 运行时验证（复位后）

复位方式：`esptool --before default-reset --after hard-reset read-mac`
（板子 `CONFIG_ESP_CONSOLE_NONE=y`，日志走协议 `log` 帧而不是 ESP-IDF 串口日志，
所以版本确认靠 `hello` 帧 + 心跳 + 复验 digest。）

脚本：`build/verify_t5.py COM5` → 日志 `build/buddy-t5-verify.log`

| 检查项 | 实测 |
| --- | --- |
| 固件版本（`hello.fw`） | `buddy-0.1.0`，与构建版本一致 |
| board / 面板 | `echoear-2st` / `st77916-360` 360x360 round，字体 `cjk24-ext1` |
| 启动日志帧 | `buddy firmware started`（info）+ 2 条 warn（见遗留问题） |
| error 级日志帧 | 0 |
| panic / reset 标记 | 0（无 Guru Meditation、无 `rst:0x`、无 Backtrace） |
| state 帧 ack | 8/8 `applied:true`（含 5 任务 × 64B CJK 标题的最坏帧） |
| 页面渲染 | `standby` → `tasks` → `celebrate` → 回到 `standby` |
| 心跳 | 10 条，`uptime_s` 3→30 单调递增，`heap_min` 稳定在 ~7.95MB |
| 长稳 | `build/probe_full.py` 连跑 70 s / 48 帧 state_ack，`RESETS []` |

## 5. 遗留问题

1. **`touch:false`、`sound_available:false`**：启动 warn 为
   `touch controller unavailable` / `sound codec unavailable`。
   `buddy_touch.c` 在 CST816 探测（I2C 11/12，地址 0x15 读 status）失败时返回
   `ESP_ERR_NOT_FOUND`，`buddy_sound.c` 在 ES8311（0x18）初始化失败时返回错误，
   两者按设计都是「非致命、降级运行」。功能层面不影响显示/协议/宠物/庆祝页，
   但触摸翻页与提示音在这块板子上不可用。历史文档（DEVELOPMENT_PLAN 9.1）记录
   过 `touch=true`，说明这台机器的触摸/编解码 I2C 侧需要单独排查（接线、上电顺序
   或 bus 抢占），本次只做验证，未改驱动。
2. **bootloader 未随本次更新**：本次只写 app（0x10000）。回读 0x0 的 bootloader
   是 2026-10-30 15:25:46 的旧镜像（自校验通过、可正常引导），partition table
   （0x8000）与构建产物字节一致。若需要 bootloader 与 app 同批更新，要另跑
   `write-flash 0x0 bootloader.bin 0x8000 partition-table.bin 0x10000 buddy_firmware.bin`。
3. **`celebrate` 帧格式**：固件要求 `{"type":"celebrate","celebrate":{"title":...}}`
   （spec.json / protocol.go 同款嵌套）。早期探针脚本发的是扁平
   `{"type":"celebrate","title":...}`，会被回 `warn celebrate without payload`，
   已在本轮脚本中修正，不是固件缺陷。
