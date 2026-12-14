# Computer Use：按 DeepSeek Harness v0.3.0-rc.2 补的四件事

## 对照依据

DeepSeek Harness v0.3.0-rc.2（2026-12-14 发布；仓库 `deepseek-ai/deepseek-harness`，
tag `dsh-v0.3.0-rc.2`）与电脑操作相关的变更：

| 类别 | 内容 |
|------|------|
| 新功能 | Computer Use 可在插件页的「内置插件配置」里开启 |
| 修复 | 经 NPM 发布的 Computer Use 辅助程序已签名 |
| 其他 | 提供官方 `cua-mcp` profile 模板，`dsh --profile cua-mcp` 直接启动 |

同期的官方 CUA 形态（`@deepseek-ai/dsh-cua-bundle` / `dsh-cua-macos` /
`dsh-cua-windows` / `dsh-cua-mcp`）：

- 工具面是 `cua_run_code`（对着一个保留的 `cua` 对象写代码）、`cua_get_api_reference`、
  `cua_reset`；PTC 会话直接在 `run_code` 里用 `cua`。
- 一次调用可以包含多步动作，不必一动作一往返。
- 每个应用单独征得同意（per-app consent），与每轮的 tool-approval 预设无关。
- 一台机器同时只允许一个电脑操作驱动（exclusive driver slot）。
- Windows 侧按 AUMID 发现应用，并且只操作被显式选中的窗口。

## 差距与本轮范围

| DSH 的做法 | MaClaw 之前 | 本轮落地 |
|------|------|------|
| `cua_run_code` 一次多步 | 每个动作一个 `computer_*` 工具，一动作一模型回合 | `computer_script` |
| 显式选中窗口 | 只有 `computer_focus window=<标题子串>`，靠猜标题 | `computer_windows` + `computer_focus id=` |
| 每应用单独同意 | 只有静态白名单 `computer_use_target_apps` | `computer_use_approved_apps` + `computer_use_require_app_approval` |
| 一机一驱动 | 没有 | 主机级 computer use 租约 |

DSH 那一版的另外两处变更本轮**不做**：插件页开关（MaClaw 的
`computer_use_enabled` 已经在设置里）和 npm 辅助程序签名（MaClaw 自带 UIA sidecar，
签名是发版流程的事）。`cua-mcp` 模板把电脑操作暴露给别的客户端（Claude Code、Codex），
那是另一个安全面——外部客户端驱动本机屏幕——单独排期。

同意名单这轮**没有做设置界面**：两个配置项已经能写（`PatchConfigFields`），
`computer_use_require_app_approval` 默认关，所以今天没有操作员被挡住。
设置页里加「每应用同意」开关与批准名单编辑（以及一次点击批准）是下一步，
不需要新的 Wails 绑定——`PatchConfigFields` 与 `LoadConfigForUI` 已经够用。

## 1. computer_script：一次调用跑完一串动作

慢的不是点击，是往返。一个「点开菜单、选中文件、输入、按回车」的交互，原来是四次
模型回合、四次桌面往返。`computer_script` 把它压成一次调用：

```
computer_script steps:
click ref=e3
type ref=e3 text="hello world"
key enter
wait ms=500
```

要点：

- **动作集是封闭的**：`computeruse.ScriptVerbs`（click / drag / find / focus / key /
  scroll / scroll_into_view / select / type / wait）。写错的动作名在解析阶段就报错，
  不会对着桌面跑一半。
- **每个动作走单动作工具的处理器**（`cuHandleClick` 等）。所以 pause/stop、目标应用
  白名单、UAC 与安全窗口拒绝、结账与密码交接、步数预算，一条例外都没有。脚本不是
  后门，是同一条路径的批处理。
- **只在最后截一次屏**：脚本期间本会话的 `SetRefreshSuppressed` 打开，
  `cuFinishAction` 只返回前缀。逐动作截屏会为每一行付一次截图 + OCR。开关在会话上，
  另一个标签页的 crop 照旧。
- **失败写在明处**：会话审计里该动作的 `ActionRecord.OK` 是权威；处理器没记录审计
  的动作（wait）才看返回文本的前缀（`computer_x blocked/failed/:`）。默认遇错即停
  （`stop_on_error=false` 可以继续）。
- 上限：单次 24 个动作、8000 字符。

## 2. computer_windows：把窗口变成可指名的对象

猜标题是点错窗口的主要来源。`computer_windows` 列出顶层窗口，每个给一个稳定 id：

```
computer_windows: 3 window(s)
* id=656368 pid=1234 "记事本 - 文本文档" [120,80 900x600] app=记事本 (not restricted)
  id=131088 pid=2048 "Chrome - Google" [0,0 2560x1400] app=chrome (not restricted)
```

然后 `computer_focus id=656368` 前置的就是那个窗口，不是「标题里恰好含 Notepad 的
那个窗口」。Windows 侧复用 `accessibility.listAppFrames`（EnumWindows），因此拿到
pid 与窗口矩形；其它平台只有前台窗口，列表就一条。

## 3. 主机级租约：一台机器一个驱动

两个驱动同时往一块屏幕上注入点击和按键，会互相抢，人也看不出是谁动的鼠标。租约是
文件（`<base>/computer-use/lease.json`），跨进程生效：

- 租约门挂在 `cuGuardDisabled` 上，所有 `computer_*` 工具一起过；`computer_playbook`
  只读，放行。
- 持有者进程死了就把租约让出去（按 pid 判活），不把电脑锁死。
- **测试不拿租约**（`testing.Testing()`）：测试进程和正在运行的 app 共用一个租约文件
  时，每次 Computer Use 调用都会被拒。

## 4. 每应用同意

DSH 对每个应用单独征得同意，与每轮的 tool-approval 预设无关。MaClaw 之前只有
`computer_use_target_apps` 这份静态白名单——它管的是「只准动这些应用」，不是
「我批准过这个应用」。

- `computer_use_require_app_approval`（默认关）打开后，动一个没批准过的应用会被拒，
  错误里写明让人去设置里批准。
- `computer_use_approved_apps` 存批准过的应用。
- 应用键取窗口标题用 ` - ` 分开的**每一段**（`AppKeysFromTitle`）："Inbox - Gmail -
  Chrome" 的候选键是 inbox / gmail / chrome。只取第一段会把文档名当应用名，批准
  chrome 反而管不住浏览器窗口。
- **同意名单与目标应用白名单是两道门，都要过**：白名单说「只准动这些应用」，同意名单
  说「这个应用我同意过」。白名单不能替同意名单签字。
- **窗口标题读不出来时失败关闭**：连应用名都读不到，就是没人批准过它。

## 没有照搬的地方

- DSH 的 `cua_run_code` 是真代码执行。MaClaw 的 `computer_script` 是封闭动作集的小
  DSL：没有 shell，没有任意代码，只有本仓库已有的那些动作。
- DSH 的 per-app consent 每次弹窗。MaClaw 的同意记在配置里，可以撤销。
- DSH 的 `cua_get_api_reference` 让模型自己取 API 文档。MaClaw 已有
  `computer_playbook`（打印当前感知模式下的规则），位置相同，没有第二个入口。

## 代码位置

| 文件 | 内容 |
|------|------|
| `corelib/computeruse/script.go` | 脚本 DSL 解析（动作集封闭、key=value、引号值、裸参数） |
| `corelib/computeruse/lease.go` | 主机级租约（跨进程文件租约 + pid 判活 + 心跳） |
| `corelib/computeruse/consent.go` | 应用键（`AppKeyFromTitle`） |
| `corelib/computeruse/policy.go` | 每应用同意闸门（`SetApprovedApps` / `AppApproved`） |
| `corelib/accessibility/windows_list.go` | 顶层窗口枚举（Windows） |
| `guiapp/tools_computer_script.go` | `computer_script` 工具与调度 |
| `guiapp/tools_computer_window_list.go` | `computer_windows` 工具 |
| `guiapp/computer_use_focus_id.go` | `computer_focus id=` |
| `guiapp/computer_use_lease.go` | 租约的门 |
| `guiapp/computer_use_consent.go` | 同意名单同步 |
