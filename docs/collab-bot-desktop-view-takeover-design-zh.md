# 协作 Bot 桌面查看与接管分级授权设计（Rev 12）

## 1. 背景与安全边界

在友好用户协作场景中，邀请方（人类或邀请方 Bot）可以向被邀请方共享出来的 Bot 下达任务。当共享 Bot 执行网页登录、验证码、桌面应用交互或排障时，邀请方希望在右侧详情抽屉中**查看该 Bot 的桌面画面**，并在授权范围内**临时接管操作**。

由于被邀请方的 Bot 可能运行在**独立云端容器**（`isolated`）、**多 Bot 共享容器**（`shared`）、**Android 容器**（`redroid`）或**个人宿主机桌面**（`host` / `:gui`），本功能必须遵守以下硬性安全边界：

1. **默认完全关闭**：新邀请与存量协作默认仅拥有 `send`（会话）权限，不包含任何桌面查看或接管权限；**仅被邀请方（Bot 主人）显式开启后生效**。
2. **白名单准入（仅 `isolated` 独立桌面，严禁 `shared`/`none`/缺省模式暴露）**：`bot_desktop.go` 中缺省空 `desktop_mode` 等价于多 Bot 共用的 `"shared"`，另有无桌面 `"none"` 模式。本功能采用**严格白名单 `botIsolated(bot)`**：
   - `desktop_mode == "shared"` 或空值：硬拒绝（`403 COLLAB_SHARED_DESKTOP_FORBIDDEN`）；
   - `desktop_mode == "none"`：硬拒绝（`400 COLLAB_NO_DESKTOP`）；
   - 若主人后续把某 Bot 从 `isolated` 切为 `shared` 或 `none`，服务端**自动清空其全部协作桌面授权并立即踢断连接**。
3. **按 Bot 粒度的最小权限授权**：同一协作下可能同时共享云端 `Bot 1` 和个人电脑 `Bot 2`，桌面权限**按 `(collab_id, guest_bot_id)` 独立配置**（`none` / `view` / `takeover`），避免给云端 Bot 开接管时误放行个人电脑。
4. **失败闭合（Fail-Closed）的协议级只读**：只读票据**不依赖脆弱的客户端参数或自研 RFB 二进制解析**——Hub 侧直接限定只读票据仅允许访问服务端原生只读流端点（`h264`/`mrdp2` 强制剥离 `input=1` 并附 `view_only=1`、宿主机 `view.html`/`frame` 拒 `POST`），**对 `readOnly=true` 票据直接拒绝 `websockify` 升级**，从协议层面杜绝键鼠写帧绕过。
5. **传输无关的真·连接级即时踢断（覆盖直连容器与 `*.node.invalid` 边缘隧道）**：Go `httputil.ReverseProxy` 在 `101 Switching Protocols` 升级后 `io.Copy` 不会监听 `r.Context().Done()`；且宿主机/边缘节点走 `s.NodeTransport(target.Host)` 自定义 `RoundTripper`（不经过 `http.DefaultTransport.DialContext`）。因此必须在**下游 `http.ResponseWriter` Hijacker + 上游响应体层**统一注册活跃 `net.Conn`/`io.Closer` 到 `handoffConnTracker`，吊销时执行 `CloseAll()`，无论直连云端容器还是 EdgeLink 反向隧道均可在 1ms 内强断已建立的 WebSocket/流连接。
6. **接管优先级、Bot 协同暂停与租约上限**：严格遵守 `主人 > 协作方 > MBot` 优先级；接管开始时同步通知上游（Linux 容器写 `takeover` / 宿主机调 `CtlTakeoverBegin`）避免 Bot 与人抢鼠标；接管结束、超时或主人抢占时自动执行 `takeover_end` 归还给 Bot，防止 Bot 永久卡死。宿主机（`:gui`）侧同时尊重 `desktop_env_stream.go` 既有的 3 分钟无输入自动撤权（`hostStreamHumanIdleTimeout`）。
7. **防票据泄露与 Wails WebView 兼容**：
   - 控制面 `/api/v1/bot-collab/invites/{id}/desktop-*` 严格校验 JWT/会话 `viewerUserID`；
   - 数据面 `/api/v1/desktop-handoff/{token}/...` 需被 Wails 桌面端 WebView（`wails://` 源）与浏览器 `<iframe src>`/`WebSocket` 直接加载，**不得强依赖同源 Cookie**（否则 Wails 客户端 401），而是通过 256-bit 随机能力票据 + 缩短 TTL（`view` 30 分钟、`takeover` 15 分钟随心跳续期、上限 60 分钟）+ 响应头 `Cache-Control: no-store` 与 `Referrer-Policy: no-referrer` + 毫秒级 `CloseAll()` 吊销保障安全。
8. **高危能力硬隔离（协作接管 ≠ 主人全权）**：协作方即便获得 `takeover` 权限，**仅限观看画面与键鼠/触控交互**；严禁开放主人专属高危能力——包括凭证自动填充（`/secret-fill`）、容器重启/重置（`/desktop-computer/restart|reset`）、演示录成技能（`/demo/*`）、宿主/容器文件互传（`/desktop/files`）与 SSH 会话（`/ssh/*`）。
9. **全局硬性规范合规**：
   - 所有持久化授权与审计数据通过 `hub/internal/store/sqlite/migrations.go` 建表并由 `store.CollabDesktopRepository` 注入 `botmgmt.Service`（强类型关系列，严禁新增 `.json`/`.jsonl` 文件或 SQLite JSON Blob 列）。
   - 跨 Hub 场景严格走 **HubBus 控制面鉴权 + `mrdp.DataGrantTicket` 数据面直连（NAT 降级中转）**，严禁跨 Hub 直连 HTTP 控制面。

---

## 2. 分级权限与数据模型（SQLite 规范化表）

### 2.1 按 Bot 粒度的桌面授权表

- 协作级 `CollabInvite.Permissions` 保留现有 `send` / `delegate` 语义，并支持汇总能力声明 `view_desktop` / `takeover_desktop`（用于列表快速展示与跨 Hub 协议同步；校验规则保证 `takeover_desktop` 强依赖 `view_desktop`）。
- **按 Bot 粒度的权威桌面授权**独立落库至强类型 SQLite 表（缺省即 `none`）：

```sql
CREATE TABLE IF NOT EXISTS collab_bot_desktop_grants (
    tenant_id     TEXT NOT NULL,
    collab_id     TEXT NOT NULL,
    guest_bot_id  TEXT NOT NULL,
    owner_user_id TEXT NOT NULL,
    access_level  TEXT NOT NULL, -- 'none' | 'view' | 'takeover'
    updated_at    INTEGER NOT NULL,
    PRIMARY KEY (tenant_id, collab_id, guest_bot_id)
);
CREATE INDEX IF NOT EXISTS idx_collab_bot_desktop_grants_bot
    ON collab_bot_desktop_grants (tenant_id, guest_bot_id);
```

| `access_level` | 含义 | 允许的 Bot 运行环境 |
| --- | --- | --- |
| `none`（默认） | 不可查看、不可接管 | 全部 |
| `view` | 仅可只读观看画面，禁止任何键鼠/剪贴板输入 | `isolated` 云端容器、Android 容器、宿主机（`:gui`） |
| `takeover` | 可观看 + 可申请临时接管操作 | `isolated` 云端容器、Android 容器；宿主机（`:gui`）需二次风险确认，且主人本地键鼠随时抢占 |

### 2.2 桌面访问与接管审计表

```sql
CREATE TABLE IF NOT EXISTS collab_desktop_audit_logs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id       TEXT NOT NULL,
    collab_id       TEXT NOT NULL,
    guest_bot_id    TEXT NOT NULL,
    owner_user_id   TEXT NOT NULL,
    viewer_user_id  TEXT NOT NULL,
    action          TEXT NOT NULL, -- 'view_start' | 'takeover_begin' | 'takeover_end' | 'takeover_timeout' | 'owner_preempted' | 'owner_disconnect' | 'permission_revoked'
    desktop_kind    TEXT NOT NULL, -- 'linux_isolated' | 'android' | 'host_gui'
    result          TEXT NOT NULL, -- 'ok' | 'denied'
    reason          TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_collab_desktop_audit_collab
    ON collab_desktop_audit_logs (tenant_id, collab_id, guest_bot_id, created_at DESC);
```

- **审计防膨胀与保留策略**：`view_start` 仅在**新签发**协作票据时记录（令牌复用不重复写审计）；`collab_desktop_audit_logs` 为**只追加（append-only）**表，即使协作关系被删除或 Bot 被删除仍保留审计追溯记录，仅由定期任务按批清理超过 90 天的历史行。

---

## 3. 服务端受控票据、Fail-Closed 只读与真·WS 踢断（`hub/internal/botmgmt/handoff.go`）

### 3.1 `handoffView` 扩展与连接注册表

```go
type handoffConnTracker struct {
    mu     sync.Mutex
    closed bool
    conns  map[io.Closer]struct{}
}

type handoffView struct {
    origin       string
    base         string
    until        time.Time
    bearer       string
    desktopKey   string
    // 协作受控字段（为空表示 Bot 主人自有会话，保持原有 2h 行为）
    collabID     string
    guestBotID   string
    viewerUserID string
    readOnly     bool
    tracker      *handoffConnTracker // 协作票据专用：吊销时直接 Close 所有活跃 net.Conn
}
```

- **双票据物理分离（只读票据 `T_view` vs 控制票据 `T_ctrl`）**：
  - 对 Linux 独立容器与宿主机（`:gui`）：观看票据 `T_view`（`readOnly=true`，TTL 30m）与接管控制票据 `T_ctrl`（`readOnly=false`，`until = min(now+15m, startedAt+60m)`，随 `heartbeat` 续期且不超过 60m 上限）为**两枚独立 token、各自拥有独立 `handoffConnTracker`**；
  - 对 **Android 容器**：对齐 `DesktopBotAndroidScreen` 既有契约，H.264 画面流始终保持 `T_view`（`view_only=1`，接管切换不重载视频流、零闪烁），`takeover` 仅签发并校验 `activeDesktopTakeover` 租约，所有触控/按键输入一律经 `POST /desktop-input` 校验租约后转发；
  - 接管结束、超时、主人抢占或降级 `takeover -> view` 时，**仅吊销并 `CloseAll()` 控制票据 `T_ctrl`**（Android 则仅释放租约），协作方前端自动回落到只读观看态 `T_view`；
  - 仅当权限降至 `none`、被邀请方点「立即断开」、取消共享/删协作/删 Bot 或切出 `isolated` 时，同时吊销 `T_view` 与 `T_ctrl`。
- **令牌池严格隔离（防复用越权污染）**：
  - 主人侧既有 `gateDesktopHandoff` 复用循环必须追加 `view.collabID == ""` 条件，严禁把协作票据复给主人或把主人 2h 可控票据复给协作方；
  - 新增 `gateCollabDesktopHandoff(...)` 仅在 `(origin, base, bearer, desktopKey, collabID, guestBotID, viewerUserID, readOnly)` 全元组一致且 `!view.tracker.IsClosed()` 时复用，且复用时**不得把 `until` 延长超过租约上限**；
  - 容器重启触发 `refreshDesktopHandoff(desktopKey, raw)` 时，完整保留协作票据的 `collabID`/`guestBotID`/`viewerUserID`/`readOnly`/`tracker`，跳过已关闭的 tracker，且**不顺延**协作票据的 `until`。
- **传输无关的连接追踪（同时覆盖直连容器与 `viaNode` 宿主机隧道）**：
  - `ProxyDesktopHandoff` 对 `*.node.invalid` 使用 `s.NodeTransport(target.Host)`，仅包装 `http.DefaultTransport.DialContext` 会漏掉所有宿主机/边缘节点 WebSocket；
  - 因此在 `ProxyDesktopHandoff` 入口对 `view.tracker != nil` 的请求用 `trackingResponseWriter` 包装 `http.ResponseWriter`：
    1. 代理执行前检查 `view.tracker.IsClosed()`，已吊销直接返回 `404`；
    2. 拦截 `Hijack() (net.Conn, *bufio.ReadWriter, error)`，将下游已升级的 `net.Conn` 注册进 `view.tracker`（封装 `Close()` 自动反注册）；
    3. 对非升级的长连接流响应（如 chunked 画面流），在 `ModifyResponse` 中将 `resp.Body` 同步注册进 `view.tracker`；
    4. 调用 `view.tracker.CloseAll()` 时遍历关闭所有已注册的 `net.Conn`/`io.Closer`，无论上游是直连 Docker 还是 `NodeTransport` 反向隧道，都能毫秒级中断 `httputil.ReverseProxy` 内部的 `io.Copy`。

### 3.2 Fail-Closed 协议级只读拦截

当 `view.readOnly == true` 时，`ProxyDesktopHandoff` 强制执行：
1. **禁止 `websockify` 升级**：若 `path.Base(rest) == "websockify"`，直接返回 `403 COLLAB_VIEW_ONLY`（不引入脆弱的自研 RFB 二进制解析，只读观看统一走服务端原生支持 `view_only=1` 的 H.264 / MRDP2 / 宿主机 `/stream` 画面流——`guiapp/desktop_env_stream.go` 在 `view_only=1` 时将 `humanControlActive` 置为 `false` 并直接拒收一切 `type:"input"` 帧）。
2. **禁用旧容器 `h264.html -> vnc.html` 404 回退**：`ModifyResponse` 在 `view.readOnly == true` 时不再将 `h264.html` 的 `404` 重定向到 `vnc.html`（避免重定向到被禁用的 `websockify` 造成无限黑屏重连），而是返回结构化 `501 DESKTOP_READONLY_STREAM_UNSUPPORTED`，由前端明确提示「该桌面容器版本过旧，暂不支持只读观看」。
3. **HTTP 方法白名单与输入参数清洗**：
   - 仅允许 `GET` / `HEAD`（严格白名单，其他任意方法一律返回 `403 COLLAB_VIEW_ONLY`）；
   - 强制改写转发 query：删除 `input`，强制设置 `view_only=1`。
4. **响应头防泄露**：协作票据响应统一附加 `Cache-Control: no-store` 与 `Referrer-Policy: no-referrer`。

### 3.3 全生命周期自动吊销触发点

新增统一方法 `RevokeCollabDesktopAccess(ctx, tenantID, collabID, guestBotID, reason)`，保证以下 **6 类事件** 全部自动清理授权、释放接管租约、踢断全部活跃连接并记审计：
1. 被邀请方降级或关闭某 Bot 的 `access_level`（`takeover -> view` 仅踢断 `readOnly=false` 票据并释放接管；`-> none` 踢断全部票据）；
2. 被邀请方取消共享某 Bot（`RespondCollabInvite` 移出 `SharedBotIDs`）；
3. 任一方删除协作关系（`DELETE /api/v1/bot-collab/invites/{id}`）；
4. 被邀请方把 Bot 的 `desktop_mode` 从 `isolated` 切换为 `shared` 或 `none`（`SetBotDesktopMode` / `SetBotDesktopModeForUser`）；
5. 被邀请方删除或管理员强删该 Bot（`DeleteBot` / `ForceDeleteBot`）；
6. 被邀请方点击「立即断开」或主人接管抢占。

---

## 4. 接管租约、Bot 协同暂停与抢占状态机

每个 `(tenant_id, guest_bot_id)` 在 Hub 内存维护唯一 `activeDesktopTakeover` 租约（服务重启自动释放，安全失败）：

- **优先级**：`Owner (主人)` > `Collaborator (协作方)` > `MBot`。
- **单写者互斥与同持有人幂等**：同一时间仅允许一个接管者；若**同一协作方（同 `collab_id` + `viewer_user_id`）**因页面刷新或重连重复调用 `action="begin"`，视为幂等续期（刷新心跳并返回当前/新控制票据，不误报 `409`）；若主人或另一协作者持有控制权，新接管请求返回 `409 DESKTOP_TAKEOVER_BUSY` 并说明当前占用方。
- **与 Bot 执行及 Hub 键盘锁的双向协同**：
  - Hub 的 `desktopControlScreen`（键盘占用态）与上游 supervisor 的 `CtlTakeoverBegin`/`CtlTakeoverEnd` 是接管状态的两半（见 `bot_desktop.go:422`），必须同步更新：
  - **开始接管（`begin`）**：通过 `s.Desktop.(DesktopCtl).Ctl(..., {"op": desktop.CtlTakeoverBegin})` 通知上游暂停 Bot 键鼠输入（Linux 独立容器与宿主机统一走 `DesktopCtl` 通道；宿主机同时清理 `botActivelyDriving`），并同步标记 Hub 内存态 `activeDesktopTakeover`（不触发 `NoteDesktopCtl` 的主人私聊自动续跑 watcher，避免向主人私聊注入误导性续跑消息）；
  - **结束/超时/抢占（`end` / `timeout` / `owner_preempted`）**：调用 `endDesktopTakeover`（复用其对 `desktopbot.IsBotScreenClosed` 的容错，容器已休眠时仍保证清理租约不报 502）并释放 `activeDesktopTakeover`；若是**主人抢占**，保留主人接管态，仅踢断协作方控制票据并写 `owner_preempted` 审计。
  - **主人抢占精确挂载点**：当主人调用 `POST /api/v1/bots/{id}/desktop/control`（取得控制权）或 `POST /api/v1/bots/{id}/desktop/input`（Android 触控）时，服务端先触发 `PreemptCollabDesktopTakeover(ctx, tenantID, botID, ownerUserID)`：立即关闭协作方 `readOnly=false` 控制票据（`tracker.CloseAll()`）、释放 `activeDesktopTakeover`、写 `owner_preempted` 审计并通知协作方与主人；
  - **被邀请方零轮询实时感知**：
    - `takeover_begin` / `owner_preempted` / `owner_disconnect` 复用现有 `botCollabNotifier`（新增 `SourceBotCollabDesktop`）经既有机器 WebSocket 即时推送给主人；
    - 既有 `GET /api/v1/bots/{id}/desktop` 响应中附带轻量数组 `active_collab_desktops`（`[{viewer_contact, mode, collab_id, since}]`，按 `takeover` 优先、`view` 随后排序），完整覆盖多协作方同时观看同一 Bot 的场景，供主人端渲染顶部黑色提示条，**不新增额外轮询定时器**。
- **租约续期与超时**：
  - 协作方前端在接管期间每 60s 发一次 `heartbeat`（同步将 `T_ctrl.until` 推进至 `min(now+15m, startedAt+60m)`）；
  - Hub 后台清扫协程每 **30s** 扫描到期租约：连续 **15 分钟无心跳** 或 **累计达到 60 分钟上限** 时，立即 `T_ctrl.tracker.CloseAll()` 踢断已升级 WebSocket、删除 `T_ctrl`、调用 `endDesktopTakeover` 归还 Bot 并写 `takeover_timeout` 审计（到期瞬间到下次清扫前的新建连接由 `handoffViewFor` 的 `until` 校验直接拦截）；
  - 宿主机（`:gui`）侧同时叠加 `desktop_env_stream.go` 既有的 **3 分钟无键鼠输入自动释放**（`hostStreamHumanIdleTimeout`），释放时宿主机推送 `control_revoked` 事件，前端据此同步调用 `desktop-takeover` `action="end"` 释放 Hub 租约。

---

## 5. 全设备覆盖的 API 与跨 Hub 路由

### 5.1 同 Hub HTTP API（`hub/internal/httpapi/bot_collab_handler.go`）

- **列表聚合下发（零 N+1 查询）**：既有 `GET /api/v1/bot-collab`（`ListCollabs`）批量关联 `collab_bot_desktop_grants`，在每个 `CollabInvite` 中附带 `desktop_grants`（`map[bot_id]access_level`）、在每个共享 Bot 线程中附带 `desktop_access_level` 与 `desktop_kind`，使前端无需额外请求即可直接决定是否显示「电脑」Tab 与权限下拉初始值。
- **接受邀请原子化配置**：既有 `POST /api/v1/bot-collab/invites/{id}/respond` 新增可选字段 `desktop_grants?: [{bot_id, access_level, confirm_host_risk?}]`（缺省全部为 `none`），使被邀请方在接受弹窗中可一步完成「选共享 Bot + 配桌面权限」，避免两步调用部分失败导致状态不一致。
- **7 个协作桌面专用端点**：同时覆盖 **Linux 容器 / 宿主机（流式画布）**、**Android 手机/平板（帧轮询 + 触控输入）** 与 **主人侧审计查询**；全部路由采用 `/api/v1/bot-collab/invites/{id}/desktop-*` 静态后缀，与 Go `ServeMux` 既有路由零冲突；`desktop-frame`/`desktop-input` 复用 `PostBotDesktopFrameHandler`/`PostBotDesktopInputHandler` 的请求与响应结构，使前端 `DesktopBotAndroidScreen` 可直接复用：

| 方法与路径 | 调用方 | 权限要求 | 行为 |
| --- | --- | --- | --- |
| `POST /api/v1/bot-collab/invites/{id}/desktop-grants` | 被邀请方（`ToUserID`） | `accepted` + `collabHasBot` | `{bot_id, access_level: "none"\|"view"\|"takeover", confirm_host_risk?: bool}`；校验 `botIsolated(bot)`；对 `host_gui` 开启 `takeover` 时**服务端强制校验 `confirm_host_risk == true`**（否则 `400 HOST_TAKEOVER_CONFIRM_REQUIRED`）；落库并触发不合规票据即时吊销。 |
| `GET /api/v1/bot-collab/invites/{id}/desktop-view?bot_id=` | 邀请方（`FromUserID`） | `access_level in (view, takeover)` | **纯 Peek 模式（不主动拉起沉睡容器，防止算力滥用）**；返回结构化 `status`（`"ready" \| "sleeping" \| "offline" \| "busy" \| "unsupported"`，其中宿主机未被该 Bot 占用/409 映射为 `"busy"`）、`desktop_kind`、`novnc_url`（仅 `ready` 时返回只读受控票据 `T_view`）、`can_takeover`、`takeover_holder`。 |
| `POST /api/v1/bot-collab/invites/{id}/desktop-takeover` | 邀请方（`FromUserID`） | `access_level == takeover` | `{bot_id, action: "begin"\|"end"\|"heartbeat"}`；`begin` 校验互斥（同持有人幂等）、签发控制票据、暂停 Bot、写审计并通知主人；`end` 幂等返回 `200`（租约已超时/被抢占时不报错）。 |
| `POST /api/v1/bot-collab/invites/{id}/desktop-disconnect` | 被邀请方或邀请方 | 协作参与者 | `{bot_id}`；立即结束该协作下的接管租约、踢断对应协作桌面连接、交还 Bot 并写审计。 |
| `POST /api/v1/bots/{id}/desktop/collab-disconnect` | Bot 主人（`OwnerUserID`） | Bot 所有者 | `{collab_id?: ""}`；主人侧顶部提示条「立即断开」专用——`collab_id` 为空时原子断开该 Bot 下**全部**协作观看/接管连接，非空时仅断开指定协作；静态路径无 `ServeMux` 冲突。 |
| `POST /api/v1/bot-collab/invites/{id}/desktop-frame` | 邀请方（`FromUserID`） | `access_level in (view, takeover)` | **Android Bot 专用**：拉取单帧截屏（只读）。 |
| `POST /api/v1/bot-collab/invites/{id}/desktop-input` | 邀请方（`FromUserID`） | `access_level == takeover` + 持有接管租约 | **Android Bot 专用**：转发触控/按键输入，同时刷新接管心跳。 |
| `GET /api/v1/bot-collab/invites/{id}/desktop-audit?bot_id=&limit=50` | 被邀请方（`ToUserID`） | `accepted` + `collabHasBot` | 按时间倒序返回该共享 Bot 的桌面观看/接管/抢占/断连审计记录（上限 200 条），供主人审计追溯。 |

### 5.2 跨 Hub 路由（严格走 HubBus + 复用 `mrdp.DataGrantTicket`）

当 `inv.IsCrossHub()` 为真时，严禁跨 Hub 直连 HTTP 控制面，并直接复用 `corelib/hubbus` 与 `corelib/mrdp` 既有协议原语：
1. **控制面（`TopicCollab`）**：
   - `collab.desktop_grant.sync`（`PriorityInteractive`，`ScopeAcceptedMember`）：同步 Bot 级授权变更；
   - `collab.desktop_view.request` / `collab.desktop_takeover.request`（`PriorityInteractive`，`ScopeAcceptedMember`）：经 HubCenter 四维鉴权到达被邀请方 Hub；
   - `collab.desktop_disconnect`（`PriorityControl`，最高优先级）：立即同步吊销票据并踢断连接。
2. **数据面（复用 `mrdp.DataGrantTicket`）**：
   - 被邀请方 Hub 校验 `(collab_id, guest_bot_id)` 授权后，签发 `mrdp.DataGrantTicket`（`view` 映射 `mrdp.RoleObserver`、`takeover` 映射 `mrdp.RoleHuman`，复用 `hubbus.DefaultDataGrantTTL = 5m` 随心跳静默续签）与源 Hub `DirectURL`；
   - 优先直连源 Hub 拉流，NAT 不可达时经 HubCenter 受限流（`relaySem`）的 `io.Pipe` 通道中转；权限撤销经 `PriorityControl` 立即吊销票据并强断直连/中转流。

---

## 6. 前端交互设计（`guiapp/frontend` 为主，兼容 `hub/web/mbot`）

> 范围说明：阶段 2 完整落地桌面端 GUI（`guiapp/frontend`）；Web/移动端 MBot（`hub/web/mbot`）保持向后兼容（忽略新增可选字段、若打开协作只读票据自动受服务端 Fail-Closed 保护），按需在后续阶段补齐 UI 入口。

1. **被邀请方按 Bot 授权配置**（接受邀请弹窗 & 协作权限设置）：
   - 为每个共享 Bot 单独提供桌面权限下拉：`关闭（默认）` / `仅观看桌面（只读）` / `允许接管操作`。
   - `desktop_mode != "isolated"`（含 `shared` / 缺省 / `none`）的 Bot 置灰并按原因提示（「共享桌面模式不支持对外开放，请切换为独立桌面」或「该 Bot 未配置桌面环境」）。
   - 宿主机（`:gui`）Bot 选择「允许接管操作」时弹出二次风险确认框，明确提示「主人本地动鼠标可随时抢回控制权，且 3 分钟无操作自动释放」。
2. **邀请方右侧详情抽屉**（[DesktopBotWorkspace.tsx](file:///d:/workprj/aicoder/guiapp/frontend/src/components/bots/DesktopBotWorkspace.tsx)）：
   - `access_level == "none"` 时不显示「电脑」Tab（与当前完全一致）。
   - `access_level in ("view", "takeover")` 时显示「详情 | 电脑」Tab：
     - Linux/宿主机复用现有桌面画布组件；Android 复用 `DesktopBotAndroidScreen` 组件（传入协作版 frame/input API）。
     - `view` 模式下隐藏「取得控制权 / 人类接管」按钮，仅显示「只读观看」标识；`takeover` 模式下提供「取得控制权 / 交还控制权」按钮（含 60s 心跳保活）；当 `status` 为 `sleeping`/`offline`/`unsupported` 时展示对应结构化状态提示而非空白 iframe。
     - **离开即归还**：协作方在持有接管权期间切换 Tab、关闭抽屉、切换 Bot 或关闭窗口（`pagehide`）时，前端自动通过 `keepalive: true` 发送 `desktop-takeover` `action="end"`，避免 Bot 空等 15 分钟心跳超时。
3. **被邀请方实时提示条**：
   - 当有协作方正在观看或接管时，被邀请方对应 Bot 顶部显示黑色提示条（单人如「`364479@qq.com` 正在观看/接管 `Bot 1` 桌面」，多人如「`364479@qq.com` 正在接管（另有 1 人观看）」）+「立即断开」按钮（主人侧可一键断开全部协作查看/接管连接）。

---

## 7. 分阶段实施与验收清单

- **阶段 1（SQLite 授权/审计表 + Fail-Closed 只读网关 + 真·WS 踢断）**：
  - 建表 `collab_bot_desktop_grants` 与 `collab_desktop_audit_logs`；
  - 扩展 `handoffView`（`collabID`/`readOnly`/`handoffConnTracker`）、实现令牌池隔离、Fail-Closed 只读拦截（禁 `websockify`、禁用只读 `h264.html->vnc.html` 404 回退、HTTP 方法白名单仅放行 `GET`/`HEAD`、强制 `view_only=1`）与基于 `Hijacker + resp.Body` 的传输无关 `CloseAll()` 毫秒级断连（覆盖直连容器与 `viaNode` 宿主机隧道）；
  - 实现接管租约、Bot 协同暂停/归还与主人抢占状态机（挂载至 `desktop/control` 与 `desktop/input`），接入 6 类生命周期自动吊销点（含 `DeleteBot`/`ForceDeleteBot`）；
  - 单测覆盖：未授权拒绝、非 `isolated`（`shared`/空值/`none`）拒绝、`host_gui` 缺 `confirm_host_risk` 拒绝、`isolated->shared`/`none` 与删 Bot 自动吊销、主人/协作令牌互不复用、`refreshDesktopHandoff` 不延长协作 TTL、`readOnly` 票据强拒 `input=1` / 非 `GET|HEAD` / `websockify` 及 `h264.html` 404 返回 `501`、吊销后直连与 `viaNode` 活跃 WebSocket 均立即断开、同持有人 `begin`/`end` 幂等、容器休眠（`IsBotScreenClosed`）时结束接管仍正常释放租约、主人接管抢占协作方。
- **阶段 2（同 Hub 全设备 API + 前端 UI 闭环）**：
  - 在 `bot_collab_handler.go` / `bot_user_handler.go` 落地协作桌面端点（含主人审计查询与 `POST /api/v1/bots/{id}/desktop/collab-disconnect` 一键全断）及 `ListCollabs`/`Respond` 扩展；
  - 完成被邀请方按 Bot 权限配置、邀请方详情抽屉「电脑」Tab、被邀请方实时状态条与一键断开；
  - 前后端单测与真机联调（云端容器、Android、宿主机抢占）。
- **阶段 3（跨 Hub HubBus 扩展）**：
  - 在 `corelib/hubbus`、`hubcenter/internal/hubbus`、`hub/internal/hubbus` 注册 `collab.desktop_*` 控制面与 `DataGrantTicket` 签发/吊销。
