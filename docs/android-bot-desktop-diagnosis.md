# 安卓平板/手机桌面（Bot 2）诊断报告

诊断对象：`hub.mypapers.top` 上的 Bot 2
- bot_id: `bot_7d3043e8ffd973a4`
- instance: `inst_bf34341f-b5e8-4829-acdd-c2a6358d1398`
- owner: `u_1787477927156542948_22`（tenant_default）
- 失败 run: `run_c458d0a9-c1ae-4c73-8207-9c0cbb6199ad`（2026-12-07 17:28:49 → 18:07:51）

代码基线：本地仓库 `D:\workprj\aicoder`（HEAD `8cf74c26`）；生产 hub v12856 / commit `210861b2`。

---

## 一、结论（两句话）

1. **安卓平板/手机桌面在架构上就没有浏览器。** redroid 容器里没有 X 显示、没有 CDP、没有完整浏览器包，只有 `com.android.webview` 和 `org.chromium.webview_shell`。bot 的浏览器动作（navigate / probe / publish / CDP 注入）在 Android 类型上不成立；安卓侧的等价能力是「截图 + adb 注入 tap/swipe/text/key」。
2. **但这次失败不是「平板没浏览器」造成的。** 这一轮压根没连到平板——整轮跑在 `:22`（owner Linux 容器里的第二个 Xvfb 屏，1280×800，Chromium 停在京东页）。Bot 2 在 Hub 里明明是 `android_tablet`，却被当成 Linux bot 开机了。**真正的缺陷是设备类型（desktop_type / kind）在某一跳丢失。**

---

## 二、事实链（全部为服务器实测）

### 2.1 Bot 2 的登记信息是正确的

Hub DB `/data/soft/hub/data/codeclaw-hub.db` → `system_settings` key=`bot_management`：

```
bot_7d3043e8ffd973a4 = Bot 2
  desktop_mode = isolated
  desktop_type = android_tablet
```

### 2.2 平板容器本身是好的、也在跑

| 项 | 实测值 |
|---|---|
| 容器 | `maclaw-redroid-af24af109248707fb0ede625fe630eca` |
| adb | `127.0.0.1:44714`（device 状态） |
| 系统 | Android 12，`wm size` = **1920×1200** |
| desktopd 日志 | `16:21:58 redroid ready ... kind=tablet serial=127.0.0.1:44714` |
| 容器启动 | `2026-12-07T08:18:57Z`（= 16:18:57 北京时间），全程 running |

容器名/端口用仓库自身算法在本地复算并与 `docker inspect` 标签核对一致：
`UserKey(tenant_default, u_1787477927156542948_22) = af24af109248707f`，
`BotKey → af24af109248707fb0ede625fe630eca`，
`RedroidADBHostPort = 20000 + (0xaf24af109248707fb0ede625fe630eca 末 8 hex % 40000) = 44714`。

### 2.3 但这一轮运行在 `:22`（Linux 屏），不是平板

```
maclaw_srv.log:
  17:28:49 [desktop] bot screen ensured run=run_c458d0a9... bot=bot_7d3043e8ffd973a4 took=5.195s
  17:29:22 [screen-scan] run=run_c458d0a9... display=:22 shot_bytes=682298 ocr_lines=8
  ... (后续全部 display=:22)
  18:07:51 [bot-pipeline] status=paused text_len=54 images=1 files=0 handoff=true attention=login_wall err=none
```

实测 `:22` 的真实身份：

```
docker exec maclaw-desktop-af24af109248707f bash -lc 'DISPLAY=:22 xrandr'
  Screen 0: current 1280 x 800          <- Linux Xvfb 屏，不是平板的 1920x1200
DISPLAY=:22 xdotool getactivewindow getwindowname
  又好又便宜 - Chromium                  <- 京东页面
```

**决定性反证**：desktopd 日志在 16:30–18:15 窗口内 `grep -E 'redroid|44714|android|adb'` **零命中**——这一轮从未碰过 redroid 容器。同时 desktopd 反复打印

```
[desktopd] bot screen ensured tenant=tenant_default user=u_1787477927156542948_22 bot=bot_7d3043e8ffd973a4
```

这条日志出自 `desktopd/botdisplay.go:142`（`ensureBotScreen`），即**Linux 容器内的 bot 独立显示**分支。同理 `ensureBotProxy` 打印的 `bot proxy entry for u_...::desk::bot_7d3043e8ffd973a4` 也是 Linux 分支——Android 分支是 `dropBotProxy` 直接 return，绝不会建 proxy entry。

### 2.4 截图与日志的「矛盾」由此解释

你截图中 Bot 2 的画面是 **1920×1200 的红色 Android 界面**——那是 GUI「电脑」页在看平板（`POST /api/v1/bots/{id}/desktop/frame` → `bot_desktop_mode_handler.go:312`，该路径用 `bots.DesktopUserForScreenView` **正确注入** kind，拿到的是 redroid 画面）。

而 bot 自己看到的是 `:22` 的 1280×800 Chromium（`[screen-scan] display=:22`）。

**同一个 bot，GUI 看的是平板，bot 操作的是 Linux 屏。**这就是「明明是安卓平板，却在浏览器里操作」的全部原因。

### 2.5 login_wall 的含义

run 结束于 `status=paused ... attention=login_wall`：bot 在 Chromium 里打开京东，站点要求登录，于是按设计交还键盘转人工（`request_takeover`），run 暂停等待人。**它不是下单失败**，而是停在了「请人登录」这一步。而 ledger 里记的 `host=about:blank` 也印证走的是 CDP 浏览器路径，不是 redroid。

---

## 三、根因定位：kind 丢在哪一跳

桌面类型（kind）只有两处被注入到 pool 的 context：

1. `hub/internal/botmgmt/access.go:2486` — `openDesktop()` 里 `withDesktopKind(ctx, bot.DesktopType)`（Hub 自己内部开桌面的路径，**带 kind** ✅）
2. `hub/internal/httpapi/desktop_tool_handler.go:369` / `desktop_admin_handler.go:1739` — `screen_info` 分支用 `bots.DesktopScreenIdentity()` 反查 kind（**带 kind** ✅）

而 bot 实际走的这条路径**都不带**：

| 环节 | 文件:行 | 是否带 kind |
|---|---|---|
| MaClawSrv 开会话 | `MaClawSrv/desktop_remote.go:75-90` `Session()` → POST `/api/v1/desktop-services/session`，body 只有 `tenant_id` + `user_id` | ❌ |
| Hub 收会话 | `hub/internal/httpapi/desktop_admin_handler.go:1137` `PostDesktopSessionHandler` → `pool.OpenDesktop(r.Context(), ...)` | ❌ ctx 里没有 kind |
| pool 开桌 | `hub/internal/desktoppool/pool.go:854-893` `OpenDesktop` | ⚠️ `desktopKindOf(ctx)` 为空 → **走 Linux 分支**（`ensureOp` 拉起 owner 容器，body 不带 `desktop_type`） |
| desktopd 开机 | `desktopd/service.go:725` `OpenSession` | ⚠️ `spec.DesktopType` 为空 → 走 Linux Restore 分支 → `openBotSessionShared` → 分配 `:22` |

**断点 = `PostDesktopSessionHandler` 没有把 kind 放回 ctx。**

生产版本（`210861b2`）逐行核对确认同样缺失：

```
prod_admin.go:841  func PostDesktopSessionHandler(pool, bots) http.HandlerFunc {
prod_admin.go:850      var in struct { TenantID, UserID, BotID }   // 无 desktop_type 字段
prod_admin.go:869      session, err := pool.OpenDesktop(r.Context(), in.TenantID, in.UserID)
                          // ↑ ctx 无 kind，且 in 里也没有 kind 可用
```

对照：同一文件 94 行的 `withPoolDesktopLabels` 里有 `desktoppool.WithDesktopKind(ctx, kind)`，但那是 **botmgmt → pool 的适配层**，只在 Hub 内部路径生效，覆盖不到 `PostDesktopSessionHandler`。

### 为什么 MaClawSrv 明明知道是平板，却没传

MaClawSrv **已经**持有 kind：

- `MaClawSrv/desktop_remote.go:828` — `rememberDesktopOwner()` 从 instance metadata `hub_desktop_type` 读出并存进 `desktopDeviceByInstance`
- `MaClawSrv/desktop_computer.go:424-431` — `operateDesktopCtl` 在 `screen_info` 分支**确实**带上了 `request["desktop_type"] = kind`

也就是说：**MaClawSrv 只在 screen_info 这一条支路上带了 kind，`Session()` 那条支路没带。** 而 session 是「先开机」的那一步——kind 丢了，后面就全走 Linux 了。

---

## 四、修复方向

### 4.1 主修：Hub 侧补回 kind（最小、正确）

`PostDesktopSessionHandler` 在解析出 bot 身份后，把 kind 注入 ctx 再调 `OpenDesktop`。Hub 手上有权威来源，不需要 MaClawSrv 改协议：

```go
// hub/internal/httpapi/desktop_admin_handler.go  PostDesktopSessionHandler
if strings.TrimSpace(in.BotID) != "" && bots != nil {
    ...
    in.UserID = bots.IsolatedDesktopUser(...)
    r = r.WithContext(botComputerContext(...))
}
// ← 这里补：按 bot 记录还原 kind
if kind, orient, ok := bots.DesktopScreenIdentity(in.TenantID, in.UserID); ok {
    if desktop.BotDesktopTypeIsAndroid(kind) {
        r = r.WithContext(desktoppool.WithDesktopKind(r.Context(), kind))
    }
    if orient != "" {
        r = r.WithContext(desktoppool.WithDesktopOrientation(r.Context(), orient))
    }
}
session, err := pool.OpenDesktop(r.Context(), in.TenantID, in.UserID)
```

`bots.DesktopScreenIdentity(tenant, deskUser)` 正是 `screen_info` 分支在用的同一个反查函数（`bot_desktop_resume.go:64`），它内部会 `SplitDesktopUser` 拆出 bot id 再查 bot 记录——**MaClawSrv 发来的 user_id 已经是 `owner::desk::bot_id` 形式**，所以 Hub 侧能自己认出来，不需要 MaClawSrv 改请求体。

同理，`desktop_tool_handler.go` 的 `case "session"`（`dispatchDesktopTool`）也直接调 `pool.OpenDesktop(ctx, ...)`，ctx 同样缺 kind，应一并处理。

### 4.2 连带要处理的两处契约

补上 kind 后，`pool.OpenDesktop` 会走 Android 分支，desktopd 会返回 **adb serial 作为 display、CDP 为空**。此时：

- `MaClawSrv/desktop_remote.go:86` — `if out.CDP == "" || !desktop.ValidDisplay(out.Display)` 会直接判非法。adb serial（`127.0.0.1:44714`）不匹配 `displayPattern = ^:[0-9]{1,3}$`，CDP 也确实为空。**MaClawSrv 的 session 返回值契约必须为 Android 放行**（或改由 Hub 的 `desktop` 工具动作承接）。
- `PostDesktopSessionHandler` 里的 `cdpURLForSession()` 对空 CDP 会报 `DESKTOP_CDP_UNAVAILABLE`。**Android 会话不能走 CDP 这条路**。

这两点是「补 kind 之后会不会换个姿势失败」的关键，动手前必须一起设计。

### 4.3 安卓侧确实没有浏览器

即使上面全部修好，Bot 2 也**不能在平板上用浏览器**：

平板已装包只有 `com.android.webview`、`org.chromium.webview_shell`（AOSP 的 HTMLViewer 壳，`codePath=/system/product/app/Browser2`，非完整浏览器）、`org.fdroid.fdroid`、`com.android.adbkeyboard`。

- `pm resolve-activity -a android.intent.action.VIEW -d https://www.jd.com` → 能解析到 webview_shell，但它没有 CDP、没有地址栏自动化、不能被 CDP 驱动。
- 平板网络：DNS 不通（`ping www.baidu.com` → `unknown host`，容器内无 `/etc/resolv.conf`），但裸 IP 通（`ping 223.5.5.5` OK），且全局 `http_proxy=172.17.0.1:18083`（desktopd 的代理在 `172.17.0.1:18083` 监听中）。**走代理时浏览器理论上可用**，但 DNS 需要代理侧或平板侧补上。

若确实需要平板上跑浏览器：要么装 F-Droid 里的 Firefox/Chromium（注意历史失败记录：`2026-12-06` 多次 `Get "https://f-droid.org/F-Droid.apk": dial tcp ... i/o timeout`），要么装一个带 CDP 的浏览器包。**这一步涉及在生产服务器装 APK，需要你授权。**

### 4.4 建议的落地方案

| 方案 | 内容 | 代价 |
|---|---|---|
| A（推荐） | 修 4.1 + 4.2，让 `android_tablet` bot 真正开自己的 redroid 容器（44714），走「截图 + adb 注入」而不是浏览器 | 改 Hub + MaClawSrv 两处契约，需回归测试 |
| B | 保持现状，但把 Bot 2 的 `desktop_type` 改回 Linux，让它明确用浏览器 | 一条配置改动，但它就不再是「安卓平板」了 |
| C | 给平板装真浏览器 + 修 DNS | 需要在生产装 APK |

---


## 五、已实施的修复（分支 `fix/android-bot-desktop-kind`）

按 4.1 + 4.2 落地方案 A。改的是 Hub 与 MaClawSrv 两处契约，**没有改 MaClawSrv 的请求协议**：kind 由 Hub 从自己的 bot 记录反查（`bots.DesktopScreenIdentity`），MaClawSrv 发来的 `user_id` 已是 `owner::desk::bot_id` 形式，Hub 认得出来。

### 5.1 Hub：`hub/internal/httpapi/desktop_device_kind.go`（新增）

```go
// desktopDeviceContext resolves the device a desktop user drives and puts it
// on the context. ...
func desktopDeviceContext(ctx context.Context, bots []*botmgmt.Service, tenantID, userID string) (context.Context, string)
```

一个入口解析 kind + orientation，四个调用点共用（此前 `desktop_tool_handler.go` 与 `desktop_admin_handler.go` 各抄了一份反查逻辑）：

| 调用点 | 作用 |
|---|---|
| `desktop_admin_handler.go` `PostDesktopSessionHandler` | **开机**这一跳补上 kind（本次缺陷的断点） |
| `desktop_tool_handler.go` `dispatchDesktopTool` `case "session"` | worker 的 session 动作同样补 kind |
| `desktop_tool_handler.go` `desktopToolCtlRequest` | 改为调用同一个入口（行为不变） |
| `desktop_admin_handler.go` `PostDesktopCtlHandler` | 改为调用同一个入口（行为不变） |

`hub/internal/desktoppool/pool.go` 另导出 `DesktopKindOf(ctx)`，便于断言上下文里的设备类型。

### 5.2 Hub：安卓会话不再走 CDP

`PostDesktopSessionHandler` 与 `case "session"` 按会话形状判断：redroid 会话的 display 是 adb serial（`desktop.ValidRedroidADBSerial`），没有浏览器，也就没有 CDP URL——此时**跳过** `cdpURLForSession`（否则会报 `DESKTOP_CDP_UNAVAILABLE`），响应改为：

```json
{"cdp_url": "", "display": "127.0.0.1:44714", "desktop_type": "android_tablet"}
```

`desktop_type` 是新增字段（向后兼容），让 MaClawSrv 不必靠 display 形状猜设备类型。Linux 会话的行为一字未改。

### 5.3 MaClawSrv：安卓会话合法，且不再误用浏览器路径

- `desktop_remote.go` `Session()`：识别 `desktop_type` / adb serial，**放行空 CDP + adb serial display**（原来直接判 `desktopInvalidBodyError`）。
- `desktop_runtime.go`：`desktopEndpoint` 增加 `Device` 字段；`validateDesktopEndpoint` 对安卓设备只校验 adb serial；新增 `desktopEndpointIsAndroid`。
- `operateDesktopBody` 在拿到会话后加一道闸：安卓设备只允许 `screenshot` 与 `screen_info`，其余动作（navigate / click / app_run …）直接回一句「这台是安卓设备，没有浏览器也没有 X 显示，请用 screenshot 看屏幕」，**而不是**去驱动主人的 Linux 屏。
- `desktop_raise.go`：安卓设备不参与窗口查找与浏览器置前；`desktopBrowserSession` 对空 CDP 直接报「no browser」。

### 5.4 测试

- `hub/internal/httpapi/desktop_device_kind_test.go`：`TestPostDesktopSessionOpensTheBotAndroidDevice` 端到端跑通「安卓 bot → session 请求体带 `desktop_type=android_tablet` → 响应 display 是 adb serial、cdp 为空」；`TestPostDesktopSessionKeepsTheLinuxScreenForAnOwnerDesktop` 保证主人自己的 Linux 桌面不受影响。
- `MaClawSrv/desktop_android_session_test.go`：安卓会话可被接受、坏掉的 Linux 响应仍被拒、安卓回合拒绝浏览器动作但截图照常。

### 5.5 这次修复没有解决的事（重要）

1. **安卓 bot 仍然只能「看」，不能「点」。** 桌面工具的动作词表（`corelib/desktopbot/steps.go`）里是 `navigate / click / type / press / app_run / app_open / computer / rich_fill / clipboard_set / window …`，**没有任何安卓输入动作**：`android_input`（tap/swipe/text/key，走 adb）只作为 Hub 侧 ctl op 存在于 `corelib/desktop/ctl.go`，能发的只有 Hub 与 GUI 观众（h264 直播通道），bot 自己发不出去。修好开机之后，这台平板上 bot 能截图、能读屏幕方向，但下单/点击这类任务仍然做不了——**这是一个独立的工具面缺口，需要另开一轮**。
2. **安卓回合的动作面被明确收窄。** 拿到安卓会话后，`operateDesktopBody` 只放行 `screenshot` 与 `screen_info`；其余动作（navigate / click / app_run / probe / verify_state / wait_until / window_list …）一律回一句「这台是安卓设备，没有浏览器也没有 X 显示，请用 screenshot 看屏幕」，而不是去驱动主人的 Linux 屏。这是本次修复带来的一处**行为收窄**，特此写明。
3. **平板上依然没有浏览器。** 见 4.3：装真浏览器 + 修 DNS 仍需单独授权并在生产装 APK。
4. **生产尚未生效。** 本分支只改代码，未部署、未重启 maclaw-hub / maclawsrv。
5. **发布顺序：先 MaClawSrv，后 Hub。** 新 Hub 配旧 MaClawSrv 时，Hub 会返回空 `cdp_url` + adb serial，旧 `Session()` 直接判 `desktopInvalidBodyError`——安卓 bot 的屏幕步骤会**从「静默开错桌面」变成「明确报错」**，失败得更响，但仍是失败。反过来（旧 Hub 配新 MaClawSrv）行为不变：会话照旧开 Linux 屏，新 MaClawSrv 也照常读旧的 Linux 响应。**所以先发 MaClawSrv，再发 Hub。**
6. `build_number` 未递增：版本号随发布批次走，部署时统一 bump。

## 六、本次（修复轮）未做的事

- 未在生产服务器部署或重启任何服务
- 未在平板上安装任何 APK、未改容器内 DNS
- 未改动主人自己的 Linux 桌面路径的行为（由测试锁定）

- `hub.log` 不记录路由，`desktop-services/session` 在 hub 日志里 0 命中，故「这一轮由哪个 HTTP 端点开的机」是**由代码路径 + desktopd 日志 + 分辨率三方交叉推定**，而非直接抓到那条 HTTP 请求。desktopd 侧证据（`:22` 是 1280×800 Xvfb、Linux 分支 proxy entry、窗口内零 redroid 日志）是硬证据。

---

## 七、第二轮：安卓输入动作、平板浏览器与 DNS（2026-12-07）

第一轮把「安卓 bot 开自己的平板」修好之后，剩下三件事：bot 只能看不能点、平板上没有浏览器、生产没部署。本节是第二轮的结论与实施记录。

### 7.1 安卓输入动作：action=android_input

桌面工具的动作词表（`MaClawSrv/desktop_runtime.go` 的 `desktopExecuteActions`）里此前没有任何安卓输入动作，`android_input` 只是 `corelib/desktop/ctl.go` 里的一个 Hub 侧 ctl op，只有 Hub 与 GUI 观众能发。现在：

| 层 | 改动 |
|---|---|
| 模型可见词表 | `desktopExecuteActions` 加入 `android_input`；action 参数描述与工具说明都写清四个内层动作与坐标口径 |
| 参数 | 新增 `input`（tap/swipe/text/key）、`x1/y1/x2/y2`、`duration_ms`、`code`；`x`/`y`/`text`/`key` 的说明补上安卓口径 |
| 构造请求 | `corelib/desktop/computeruse/androidinput.go`：`CtlRequest` 的 `android_input` 分支把截图坐标换算成屏幕坐标（`frame.ToScreen`），键名换 keyevent 码（`corelib/desktop/androidinput.go` 里的名字表：back/home/enter/…） |
| 放行闸 | `desktopAndroidActionAllowed` 加入 `android_input`；**Linux 桌面明确拒绝**这个动作（`desktop android_input needs an Android device`），不去撞 supervisor |
| 语义 | `desktopScreenAffectingActions` 加入 `android_input`：触摸改屏，之后的屏幕 OCR 不再算数 |
| 分类 | 它是**变更类**动作，因此不进 plan 阶段的白名单（`desktop_vocabulary_test.go` 的 mutating 表） |
| 既有链路 | Hub `/api/v1/desktop-services/ctl` 不拦这个 op（只有 desktop MCP 路径拦，而 MCP 路径驱动的是主人的共享 Linux 桌面，本来就没有设备可点）；desktopd 的 `redroidInputCtl` 早就实现了 tap/swipe/text/key，经 adb `input tap|swipe|text|keyevent` 注入 |

链路：**MaClawSrv → Hub /ctl → desktopd → adb → 平板**。desktopd 侧补了一道 adb 就绪守卫：容器重建后 adb 未连上时先重连，而不是回一句 `device not found`。

### 7.2 平板浏览器：为什么是 DuckDuckGo 而不是 Firefox

平板是 **x86_64**（`ro.product.cpu.abi`），redroid 镜像 `maclaw-redroid:12` 也是 x86_64。而 F-Droid 上的 Firefox（`org.mozilla.fennec_fdroid`）**只带 `armeabi-v7a`**，装不上（`INSTALL_FAILED_NO_MATCHING_ABIS`）。逐个查过 F-Droid 索引里带 x86_64 的浏览器包后，选定 **DuckDuckGo Privacy Browser 5.304.0**：

```
包名    com.duckduckgo.mobile.android
文件    com.duckduckgo.mobile.android_53040000.apk
大小    103,726,268 bytes
sha256  480d35685894f0df48e1881ad3cb87e0103273d7e4675e3a8213560b4a7f4b26
架构    arm64-v8a, armeabi-v7a, x86, x86_64
```

摘要与 F-Droid 官方索引里的 `hash` **逐字节一致**（本地下载后按索引核对过）。

安装沿用仓库里已有的「固定包 + 摘要闸」范式（F-Droid 客户端、ADBKeyBoard IME 都是这一套）：`desktopd/browser.go` + `desktopd/redroid_browser.go`，开机后异步装进 bot 自己的容器；摘要不符一律不装。生产上的缓存目录 `/data/soft/maclaw_desktopd/data/browser.apk` 放的是校验过的同一份文件（生产机出网只有约 13 KB/s，下载不是可行的生产路径，缓存才是）。

**实测（2026-12-07 21:30，Bot 2 的平板 `127.0.0.1:44714`）**：装好后用 `am start -a android.intent.action.VIEW -d <url>` 启动，`screencap` 截图确认——`https://www.baidu.com` 与 `https://www.google.com` **都完整加载**（Google 首页的 logo 和搜索框都在）。

### 7.3 DNS：实测结论（不要写成「修好了」）

这一轮把 DNS 逐条试过，结论如下：

| 事实 | 证据 |
|---|---|
| 容器里**根本没有** `/etc/resolv.conf` | `docker exec <c> cat /etc/resolv.conf` → `No such file or directory`；`docker inspect` 的 `HostConfig.Dns` 是 `[]` |
| Android 系统解析器是镜像写死的 | `dumpsys ethernet`：`eth0: IP assignment: STATIC ... DNS servers: [ 8.8.8.8 ]` |
| 运行时改不动 | `setprop net.dns1/net.dns2`（Android 12 已忽略）、`cmd netd resolver setnetdns`（该镜像无此命令）、Private DNS(DoT)（`private_dns_mode=hostname` 写进去了，netd 仍是 `servers: [8.8.8.8]`，`tlsServers: []`）——三种办法全部无效 |
| 本地解析答案是**被污染的** | `ping www.google.com` → `31.13.92.37` / `104.244.42.197`（都是别人的 IP 段） |
| 平板照样能上 google | 因为设备开着**系统代理**：`settings get global http_proxy` = `172.17.0.1:18083`，代理那边解析域名，所以浏览器不依赖本地 DNS |

因此代码侧做的修复只针对**容器自己的解析器**（这才是真正的缺口）：

- `DESKTOPD_DNS_SERVERS`（逗号分隔的 IPv4）→ `desktop.RedroidRunArgs` 带 `--dns`（**容器重建也不丢**）+ 运行期 `docker exec` 补写 `/etc/resolv.conf`（老容器不重建也能修好）。
- 只接受 IPv4 字面量：docker 的 `--dns` 一次一个地址，带端口会改掉 argv。

**安卓侧网页可达靠的是代理，不是 DNS**；这一点写在这里，免得后面有人以为改 DNS 能解决被墙站点。

### 7.4 平板上的浏览器仍然不能被 CDP 驱动

安卓容器里没有 Chromium、没有 CDP。bot 在平板上做网页任务的方式是**截图 + 坐标点击**（`screenshot` → `android_input` → 再 `screenshot`），拿不到 DOM，也拿不到元素树。这是既定取舍，不是缺陷；但它意味着 bot 在平板上只能做「看得见就能点」的事。

### 7.5 本轮提交与发布

- 提交：`feat(desktop): 安卓 bot 的桌面动作加入触摸、浏览器与容器 DNS`（本分支），随后合到 `main`。
- 发布顺序：**先 maclawsrv，再 hub，最后 desktopd**。`deploy/linux/deploy_hub_maclawsrv.sh` 只覆盖 hub/maclawsrv 两个组件（各自备份、健康检查、失败自动回滚）；desktopd 没有同款脚本，按同样的「备份 → 替换 → 重启 → 健康检查 → 失败回滚」手工执行（`desktopd/remote_deploy.sh` 会连镜像一起构建，本次不需要）。
- 本轮同时把 `build_number` 递到 12860（`guiapp/frontend/src/version.ts` 同步），版本三元组仍是 `serviceVersion=build_number`、`serviceCommit=HEAD 短 sha`、`serviceBuiltAt=UTC`，由 `corelib/versioncheck` 比较。

### 7.6 生产部署与验收（2026-12-07 22:05，build 12860）

生产已部署并验收，顺序按 7.5：**先 maclawsrv，再 hub，最后 desktopd**。

| 组件 | 版本 | 落点 | 备份目录 |
|---|---|---|---|
| maclawsrv | 12860（commit 6897fa93） | `/data/soft/maclaw_srv/bin/maclawsrv` | `/data/soft/backup/maclawsrv-20261207220530` |
| maclaw-hub | 12860（commit 6897fa93） | `/data/soft/hub/maclaw-hub` | `/data/soft/backup/hub-20261207220538` |
| desktopd | 12860（commit 6897fa93） | `/data/soft/maclaw_desktopd/bin/desktopd` | `/data/soft/backup/desktopd-20261207220606` |

desktopd 的 `.env` 追加了 `DESKTOPD_DNS_SERVERS=223.5.5.5,119.29.29.29`（旧 desktopd 忽略这个键）。

验收（bot = `bot_7d3043e8ffd973a4`，平板 `127.0.0.1:44714`）：

1. **会话开自己的平板**：`POST /api/v1/desktop-services/session` 返回 `{"cdp_url":"","desktop_type":"android_tablet","display":"127.0.0.1:44714"}`；desktopd 日志 `redroid ready tenant=tenant_default user=... bot=bot_7d3043e8ffd973a4 kind=tablet serial=127.0.0.1:44714`。安卓会话不再落回主人自己的 Linux 桌面。
2. **bot 读屏**：`ctl` 的 `op=screen` 返回 `desktop_type=android_tablet`、`width=1920`、`height=1200`、`scale=1`、`orientation=landscape`。
3. **四种触摸动作全部生效**（每步都返回 `{"action":"...","desktop_type":"android_tablet","ok":true}`，并逐张截图核对）：
   - `tap`（1885,80）：DuckDuckGo 的菜单面板弹出；
   - `key`（code 4）：面板关闭；
   - `text`（maclaw）：地址栏出现 `maclaw`，底部显示 `ADB Keyboard {ON}`（走的是 ADBKeyBoard IME 通道）；
   - `key`（code 66）：进入 `maclaw` 搜索并开始加载；
   - `swipe`（960,1000 → 960,300）：页面从顶部滚到新闻流中部（前后两张截图 sha256 不同）。
4. **容器 DNS 生效**：bot 2 的容器里 `cat /etc/resolv.conf` 现在是 `nameserver 223.5.5.5` + `nameserver 119.29.29.29`——这是**已有**的容器，新 desktopd 在连 adb 时补写的，不是重建出来的。
5. **部署后的浏览器自动装机路径也验过**：把平板上的 DuckDuckGo 卸掉，再开一次会话，desktopd 自己把浏览器装回去了（`versionCode=53040000`，日志无错误）。走的是缓存文件 `/data/soft/maclaw_desktopd/data/browser.apk`（sha256 `480d35685894f0df48e1881ad3cb87e0103273d7e4675e3a8213560b4a7f4b26`，与钉住的摘要一致），不是在线下载——生产出网只有约 13 KB/s。

生产上**只有** `bot_7d3043e8ffd973a4` 这一个 bot 在 Hub 记录里带 `desktop_type=android_tablet`。其余 13 个 redroid 容器属于已删除的 bot（Hub 的 `bot_management` 记录里没有它们），那些 bot 开会话时开的是主人的 Linux 桌面（`display=":20"`），这是记录本身的配置，不是回退。

安卓侧解析器**仍然**是镜像写死的 8.8.8.8（`dumpsys connectivity` → `DnsAddresses: [ /8.8.8.8 ]`），网页可达靠的是系统代理 `172.17.0.1:18083`——与 7.3 的结论一致，本次部署没有改变这一点。

发布说明：生产上跑的二进制 = `main@ce0d835f` + 本轮改动。部署之后 `main` 又前进了一个与本轮无关的提交（`fix(coding): 顾问载荷把宿主上下文标成了「用户原话」`），没有为此重新发版。

### 7.7 本轮测试结论（含一条本机既有的挂死）

| 包 | 结果 |
|---|---|
| `corelib/desktop`、`corelib/desktop/computeruse`、`corelib/desktop/desktopmcp` | ok |
| `hub/internal/httpapi`、`hub/internal/desktoppool`、`hub/internal/botmgmt`（全量） | ok |
| `MaClawSrv` 桌面切片 | 只剩 AGENTS.md 已记录的 Windows 已知失败 + 一个负载下的时间敏感 flake（单跑通过） |
| `desktopd`（全量） | 3 处失败，**在 origin/main 基线上逐条复现**，与本轮无关 |

`desktopd` 的 3 处失败（都在 Windows 本机出现，基线 `941554f8` 同样失败）：

1. `TestDesktopBotWakeCases` —— 挂死在 `wake_case_test.go:281` 的 `<-started`（无超时的裸阻塞）。基线与本分支的 goroutine 栈完全一致，所以是本机既有问题，不是本轮引入。**副作用**：`go test ./desktopd/` 的包级结果永远拿不到绿（20m 预算被这条用例吃光）。想看其余用例，用 `go test ./desktopd/ -skip TestDesktopBotWakeCases`。
2. `TestCachePathIsAbsoluteEvenWhenConfiguredRelative` —— `filepath.Rel` 跨盘失败（临时目录在 C:、包目录在 D:）。
3. `TestSupervisorTakeoverEndsWhenSignedIn` —— 用例内嵌的 python 脚本在 Windows 上退出码 1。

这三条都不在安卓输入、浏览器、DNS 的改动路径上（分别是 wake 飞行、fdroid 缓存路径、supervisor 接管）。

### 7.8 复审后的修正

对本轮改动（`941554f8..f5e483b9`）做了一次逐行复审，改了两处：

1. **触摸的回答会报错设备。** `desktopAndroidInputText` 用 `desktop.BotDesktopTypeName(kind)` 取设备名，而它在 kind 为空时返回的是「Linux 电脑桌面」——不是空串。所以那句 `if device == ""` 的兜底**永远不会触发**：一旦回答里没有 `desktop_type`（旧版 desktopd，或另一种回答形状），模型就会读到「Linux 电脑桌面: tap done.」，被告知自己刚点了主人的电脑桌面。触摸只可能落在安卓设备上（这个 op 由 adb 回答），所以现在只有 kind 是安卓类型时才取设备名，其余一律叫「The Android device」。
2. **模型可见的键名表是手抄的，会漂移。** schema 里那份 `back, home, enter, ...` 是手写的，而 `AndroidKeyEventCodes` 表里有 24 个键名——`backspace`、`call`、`endcall`、`forward_del`、`sleep`、`wakeup` 都不在里面，模型看不见的名字它就不会写。现在 schema 直接由表生成（`desktop.AndroidKeyNames()`），加一个键名必然出现在 schema 里，并由一条测试钉住。

复审没有发现其他要改的地方：坐标口径（`frame.ToScreen`）、键名优先于键码、Linux 侧明确拒绝、`--dns` 在 argv 里的位置（镜像名之前）、缓存摘要在装机前二次校验、`scheduleRedroidBrowser` 按 adb 端口去重，都与仓库既有范式一致；钉住的下载 URL 今天仍可取到（HTTP 200，103,726,268 字节，与生产缓存里那份同摘要）。