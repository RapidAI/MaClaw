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

## 五、本次未做的事

- 未修改任何代码（本地仓库、服务器均未动）
- 未重启 maclaw-hub / desktopd / maclawsrv，未清理任何容器
- 未在平板上安装任何 APK
- `hub.log` 不记录路由，`desktop-services/session` 在 hub 日志里 0 命中，故「这一轮由哪个 HTTP 端点开的机」是**由代码路径 + desktopd 日志 + 分辨率三方交叉推定**，而非直接抓到那条 HTTP 请求。desktopd 侧证据（`:22` 是 1280×800 Xvfb、Linux 分支 proxy entry、窗口内零 redroid 日志）是硬证据。
