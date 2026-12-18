# MBot 用本机 Computer Use 操作本地电脑（2026-12-18，评审修订版）

> 相对讨论稿的修订：
>
> 1. 分叉信号不用 bot 的 `desktop_type`。那个字段只区分 Android（`android_tablet` / `android_phone`）和空（Linux 云桌面）。GUI 会话 JSON 里的 `desktop_type: "host"` 到不了 MaClawSrv：`PostDesktopSessionHandler` 回写的 `desktop_type` 来自 bot 记录（`desktopDeviceContext`，非 Android 一律空）。真正已有的信号是节点 `HostKind=="gui"`，再用 `display` 区分本机屏幕（`:gui`）和同一进程里的 iOS 模拟器（UDID）。
> 2. 「Hub 对个人电脑不再要求 CDP」只说对了一半。`Pool.OpenDesktop` 在节点 `hostKind=="gui"` 且 CDP 不是 http(s) 时已经放行。GUI 现在却返回 `cdp_url: http://127.0.0.1:<port>/v1/desktops/cdp`，这条假地址让上面的豁免失效，会话接口仍会去要 CDP。失败的具体形状见第 6 条。个人电脑会话要在这一层跳过 CDP，并且 GUI 不再宣布一个不存在的 CDP。
> 3. 执行入口有两条，都会发出 xdotool 参数：`operateDesktopSteps`（`action=computer`，以及非旧式 `app_run`）和 `desktopAppRun`（旧式 `app_run`：`desktopAppSteps` 能解析，且当前截图比例为 1、区域为空）。`app_list` 还会发 `xdotool search`。只改 `operateDesktopSteps` 会漏掉旧式 `app_run`。
> 4. 带输入的步骤在发到电脑之前会走 `beforeInsert`，去附着浏览器并检查密码框。个人电脑没有 CDP，这一步不能先失败，否则记事本里的输入永远到不了 GUI。密码框改由 GUI 按控件拒绝。
> 5. 不把 xdotool 参数翻译成本机输入。个人电脑在 `StepArgv` 之前分叉，发送已经解析的步骤。请求到不了 GUI 时（旧 Hub 拒绝未知 op，或旧 GUI 回 `ok:false`），服务端把这句交给模型，不退回 xdotool。
>
> 第二轮（对照代码）：
>
> 6. 假 CDP 不总是 `DESKTOP_CDP_UNAVAILABLE`。`nodeEndpoint` 只改写带 `/v1/desktops/tunnel/` 或 `/v1/desktops/frame/` 的地址，`http://127.0.0.1:<port>/v1/desktops/cdp` 原样留下。带 edge origin 的会话在 `issueCDPTicketURL` 里因它不是隧道地址而失败；没有 origin 时这个地址会原样回到 MaClawSrv，然后仍被 `ValidDisplay` 拒绝。两种都打不开。
> 7. 新操作不能只加在 GUI 上。`Pool.Ctl` 用 `desktop.ValidCtlOp` 过滤，不在 `CtlOps` 里的 op 到不了节点。`computer_step` 要先写进 `corelib/desktop/ctl.go` 的 `CtlOps`。云桌面 supervisor 不实现它；只有本机路径会发送。旧 Hub 会以「op 不在名单里」拒绝，服务端把这句交给模型，不改走 xdotool。
> 8. 不另写一套步骤循环。`computeruse.Run` 仍负责 `PixelRefusal`、元素 id、截图、粘贴和结果文本。给 `Env` 增加可选的 `Act(Step)`：设了它，本来要变成 xdotool 参数的步骤改叫 `Act`，不再调用 `StepArgv`。
> 9. 验收里的「打开记事本」现在做不到。GUI 没有 `/v1/desktops/open`，`app_open` 会 404。本机屏幕要补这一条，只启动一个被 `OpenArgv` 允许的程序名，不提供 shell。`validateDesktopEndpoint` 也会拒绝 `:gui` 和空 CDP，只改 `Session()` 不够。
>
> 第三轮（对照代码）：
>
> 10. `FocusWindow` 找不到窗口时会 `launchDesktopApp`（Windows 上是 `ShellExecuteW`）。MBot 的 `focus` 不能走这条。只在已经列出的窗口里 `ActivateWindow`；没有匹配就 `ok:false`。启动程序只走 `app_open`。
> 11. `computeruse.Run` 的粘贴在写入剪贴板之后仍调用 `env.Exec([][]string{{"key", "ctrl+v"}})`。本机 app 接口会把 `ctrl+v` 当成一个键名，`KeyCombo` 对不上。设了 `Act` 之后，这下按键改走 `Act`，键是分开的 `ctrl` 和 `v`（终端是 `ctrl`、`shift`、`v`）。本机的 `Env.Exec` 直接返回错误，避免漏改的调用再把参数打进 `/v1/desktops/app`。
> 12. 输入成功之后 `desktopVerifySteps` 默认会再打 `a11y_probe`，并读取 `focused_text`。字段缺失时结论是 unknown，输入仍算成功。若回了别的控件的文字，成功结果后面会被加上「未生效」。本机探查在 `focused_text: true` 时只回当前焦点控件的文字；读不到就不带这个字段。密码框不回文字。
>
> 第四轮（对照代码）：
>
> 13. 本机放行要写在 Android 判断之前。`OpenDesktop` 看到请求体里的 Android `desktop_type`，就要求返回的 display 是 adb 序列号；GUI 本机屏幕回的是 `:gui`，会话在 CDP 判断之前就失败。`Session()` 和 `validateDesktopEndpoint` 看到 endpoint 上的 Android 种类，同样先走 redroid 分支。`desktopEndpointIsAndroid` 为真时，`action=computer`、`app_open`、`app_probe` 被 `desktopAndroidRefuse` 拒绝，只剩截图和 `android_input`。HTTP 响应里的 `desktop_type` 仍是 bot 记录的种类；记到 `desktopEndpoint` 上时，本机屏幕的 `Device` 留空，只记 `HostKind`。
> 14. `Session()` 的结构体只有 `cdp_url`、`display`、`desktop_type`，多出来的 `host_kind` 会被丢掉。`DesktopSession` 也没有 host kind，`PostDesktopSessionHandler` 现在只拿得到 display 和 bot 种类。放行前要读到这次节点的 `HostKind`（让 `DesktopSession` 带上它）。
> 15. `PixelRefusal` 只在 `action=computer`（`StructureFirst`）时跑。类名非空时，没有元素 id 的批次直接失败，文案是「先 app_probe」。`WindowClass` 要和 `a11y_probe` 同一期才返回真实类名；在那之前继续返回空，坐标步骤才能执行。`WindowIsBrowser` 精确匹配 `chrome`、`msedge`、`firefox`，不认 `chrome.exe`。类名报进程名时，带元素 id 的步骤不会被「不点浏览器窗口」拦住。浏览器报这些不带 `.exe` 的名字。关窗口守卫是子串匹配，`chrome.exe` 已经能拦住关闭，两处口径不同。
>
> 第五轮（对照代码）：
>
> 16. 元素右键、双击、带修饰键的点击在 `runElementStep` 里被改成 `a11y_act` 的 `do=locate`。服务端看到 `method` 是 `locate` 或 `xdotool` 时，用中心点再走 `env.Exec`。本机 `Exec` 会让这次回退失败；GUI 若把 `locate` 当成已经点过并回别的 `method`，右键就变成一次成功的左键。`do=locate` 时 GUI 只回 `method=locate` 和 `center`，不点击。服务端这次回退改走 `Act`（代码里已经按 `Scale: 1` 当成屏幕像素）。带修饰键的 `Act` 仍回 `ok:false`。
> 17. `set_text` 失败后若只在中心点点击、再回一个非 `xdotool` 的 `method`，服务端会把「字已经输入」当成成功。回退要点一下中心再 `Type` 这段文字。密码框在回退之前 `ok:false`。
> 18. `EnumElements("")` 深度只有 1，记事本编辑框不在这一层。探查要带前台窗口标题。`Element` 没有 id，GUI 按这次快照编 1 开始的整数。`Keys` 的每一项已是 `+` 拼好的 X 键名（`ctrl+v`、`Page_Up`）。按 `+` 拆开再映射；`Page_Up` 不含加号。`Scroll` 的 `up` 是正的 `deltaY`（滚轮向前），`down` 为负。`wait` 在本机睡，`move` 只移动光标，`cursor_position` 回 `X=` `Y=`。`hold_key`、`mouse_down`、`mouse_up` 这一期 `ok:false`。
>
> 第六轮（对照代码）：
>
> 19. `ClickElement(nil)` 和 `TypeInElement(nil)` 都返回 nil。id 对不上时若把空元素交进去，服务端会收到成功。`ClickElement` 只在中心点找 Invoke/Toggle/Select/Expand，不是鼠标点击。记事本编辑框没有这些模式，按 id 点击会失败。失败时用 `InputSimulator.Click` 点快照中心。`TypeInElement` 用 ValuePattern 整段替换。回退若只 `Type`，字会追加在原文后面，服务端仍报成功。回退先点中心，再全选，再 `Type`。密码框在调用 `TypeInElement` 之前拒绝。
> 20. 带窗口标题时，sidecar 的 `enum` 只返回窗口那一个节点，编辑框在 `children` 里。`elements` 要把子节点摊成各自的一项。id 必须是 1 到 10000 的整数（`stepID` 的上限），不能用 HWND。`center` 必须是两个数的 JSON 数组：`runElementStep` 只认 `[]any`。`do=locate` 回退的坐标已经是屏幕像素。这次 `Act` 不再用当前截图帧做 `ToScreen`，否则比例不是 1 时会点偏。
>
> 第七轮（对照代码）：
>
> 21. `operateDesktopCtl` 先过 `CtlOK`：响应没有 JSON 布尔 `ok: true` 时，`ProbeText` 不会被调用。`elements` 和 `windows` 必须是对象数组。`bounds` 必须是四个整数的数组 `[x, y, width, height]`。把 `Element.Bounds` 原样编出去会变成对象，模型看到的位置是 `0,0 0x0`。窗口 `id` 必须是 JSON 字符串，`active` 必须是 JSON 布尔。`desktopWindowsNow` 对不上这两种类型就把窗口丢掉，打开记事本之后会说没有新窗口。元素 id 在请求里按数字比较；JSON 解码后是 float64，用字符串当键会全部对不上。
> 22. `app_probe` 的 `window` 为空或 `focused` 时用前台标题。其它字符串交给标题匹配。`all` 这一期回 `ok:false`，不把前台窗口说成全部窗口。`desktopEnvCtlHolder` 对占着 iOS 模拟器的 bot 返回真。`computer_step` 和 `/v1/desktops/open` 还要确认设备是本机屏幕，模拟器请求回 `ok:false`，不调用 `InputSimulator`。
>
> 第八轮（对照代码）：
>
> 23. `Set-ValueAt` 找到 ValuePattern 就 `SetValue`，不读 `Current.IsPassword`。密码编辑框常有 ValuePattern，现有的 `TypeInElement` 会把密码写进去。角色名是 `Edit`，和普通编辑框一样，不能靠角色名分辨。动作前要先读中心点上的 `IsPassword`。为真时 `ok:false`，不调用 `set_value_at`，也不走点中心再输入的回退。`focused_text` 同样不读这个框的值。sidecar 里现在没有这个读取。
> 24. `ClickElement`、`TypeInElement`、`FocusElement` 都用 `FromPoint` 打中心点，打到的是当时最上面的窗口。`EnumElements` 不返回窗口 id。快照记下这次探查的窗口标题，动作前在窗口列表里找到同一扇窗并 `ActivateWindow`。列表里没有就 `ok:false`。不前置时，字会写进盖在上面的窗口，服务端仍报成功。
>
> 第九轮（对照代码）：
>
> 25. 云桌面的 `focused_text` 在 `a11y_probe` 写快照之前就返回，不更换元素 id。输入成功后 `desktopVerifySteps` 一定会再打一次这样的探查。本机若把它当成一次新的 `app_probe` 并重新编号，模型手里的 id 在每次输入之后失效。`focused_text: true` 只附加焦点文字，沿用当前快照。
> 26. 按标题再找窗口会在两扇「无标题 - 记事本」之间选错。探查当时用 UIA 窗口矩形和 `ListWindows` 的矩形重合（或互相包含）来选定一条窗口 id，写进快照。多条都重合就 `ok:false`，不猜。动作时只 `ActivateWindow` 这个 id。它已不在列表里就 `ok:false`。`IsPassword` 的 `FromPoint` 放在这次前置之后，否则读到的是盖在上面的窗口。
>
> 第十轮（对照代码）：
>
> 27. 第 26 条的矩形重合不能用来认窗口。`ListWindows` 的矩形来自 DPI 感知的 GUI 进程里的 `GetWindowRect`。UIA sidecar 是没有 manifest 的 C# 程序，或 PowerShell，默认不是 per-monitor DPI aware。125% 或 150% 下它的 `BoundingRectangle` 和 `FromPoint` 不是物理像素，和窗口列表、`InputSimulator` 对不齐，重合会失败或对上另一扇窗，记事本探查就没有 id。窗口 id 在 GUI 进程里取：`window` 为空或 `focused` 时用 `ForegroundWindowID()`，并把它的标题交给 `EnumElements`。点了名字时，用和 sidecar 相同的标题计分在 `ListWindows` 里选。只剩一条就记下它的 id。多条同分就 `ok:false`。sidecar 在读矩形和 `FromPoint` 之前要变成 per-monitor DPI aware。
> 28. `ActivateWindow` 前置失败时返回 `window stayed in the background`。这时 `ok:false`，不再 `FromPoint`。忽略这个错误会把字写进仍盖在上面的窗口，服务端仍报成功。
>
> 第十一轮（对照代码）：
>
> 29. 窗口 id 和元素树不能各找一次。C# sidecar 的 `FindWindowBySubstring` 按标题计分，同分时留下 `FindAll` 里的第一扇，不看前台。GUI 用 `ForegroundWindowID()` 记下的是另一扇。树是 A 的，前置和 `FromPoint` 打在 B 上。sidecar 的 `enum` 增加窗口句柄，用 `AutomationElement.FromHandle` 取这一扇。PowerShell 回退同样用句柄，不再用 `Select-BestWindow`。句柄来自 GUI：前台用 `ForegroundWindowID()`，点名时只在 `ListWindows` 里计分。没有前台、句柄取不到元素，或点名有多条同分，都 `ok:false`。
> 30. `OpenArgv` 只接受一个程序名（`notepad`、`notepad.exe`）。带反斜杠或盘符的 Windows 路径通不过。GUI 启动的就是这个名字。
>
> 第十二轮（对照代码）：
>
> 31. 不要调用现有的 `EnumElements(title)`。它只把标题传给 sidecar，找不到窗口时返回 `nil, nil`，调用方会当成一棵空树并回 `ok: true`。句柄用十六进制字符串传给 sidecar。现有的 `GetInt` 是 32 位有符号整数，句柄超过 2^31−1 会变成 0，`FromHandle(0)` 取不到这扇窗。JSON 数字同样会在 2^53 以上丢精度。
> 32. `ActivateWindow` 不把窗口移回探查时的位置。前置之后用这扇窗当前的 `GetWindowRect` 看中心点还在不在矩形里。不在就 `ok:false`，不再 `FromPoint`。否则字会写进现在占着那个坐标的另一扇窗，服务端仍报成功。
>
> 第十三轮（对照代码）：
>
> 33. 点名计分用现成的 `computeruse.ScoreWindowHint`，不要按「整段相等或 ` - ` 两边」另写一套。`BestWindowTitle` 在同分时留下先遇到的那扇，注释写明这是 Z 序第一。点名探查在同分时仍然 `ok:false`，不沿用这个 tie-break。两扇「无标题 - 记事本」都是 1000 分，沿用 tie-break 又会选错。
> 34. sidecar 调 UIA 的线程要是 STA。C# `Main` 没有 `[STAThread]`，控制台默认是 MTA。PowerShell 的启动参数没有 `-STA`。`FromHandle` 和 `FromPoint` 放在这条 STA 线程上。per-monitor DPI 感知要在进程第一次碰到 UIA 之前设置。设晚了会访问被拒绝，坐标仍是错的。中心点和 `GetWindowRect` 的比较放在这之后，两边都是物理像素。
>
> 第十四轮（对照代码）：
>
> 35. `enum` 是共用协议。聊天的 computer use、预热、GUI 自动化、录制和状态观察都调用 `EnumElements`，请求里只有 `window` 标题。句柄是新增字段：有句柄时用 `FromHandle`，没有句柄时保留 `FindWindowBySubstring` 和 `Select-BestWindow`。不要改 `EnumElements` 的签名。MBot 另走一条带句柄的调用，不把找不到窗口的 `nil, nil` 当成空树。
> 36. sidecar 成为 per-monitor DPI aware 之后，矩形已经是 GUI 进程的像素。`monitorDPIScale` 写进 `DisplayInfo.Scale`，注释说明它只是信息，边界仍是本进程像素。不要再乘这个比例。聊天的 `MapScreenToCapture` 在截图和显示器同尺寸时比例是 1，再乘 `Scale` 会把元素标到 1.25 倍的位置。
>
> 第十五轮（对照代码）：
>
> 37. 第 21 条把两种 `windows` 说成同一种。窗口列表的 `windows` 是对象数组。`a11y_probe` 的 `windows` 是窗口个数，云端返回整数（`len(windows)`）。`ProbeText` 把它印在「N window(s)」里。探查响应若放进窗口数组，模型看到的是整张列表，不是个数。
> 38. sidecar 节点没有 `bounds`。C# `NodeFromElement` 和 PowerShell 写的是 `x`、`y`、`width`、`height`，子节点在 `children`。把这份 JSON 原样交给 Hub，`ProbeText` 读不到 `bounds` 数组，位置印成 `0,0 0x0`。GUI 摊平之后组成 `[x, y, width, height]`。带句柄的遍历要把请求里的 `max_depth` 传进去。sidecar 把深度夹在 1 到 8，深度 1 只有窗口自己，记事本的编辑框在子节点里。缺省节点数按云端的 120，超出时 `truncated` 是 JSON 布尔 `true`。`IsPassword` 为真的节点不要带 `value`。
>
> 第十六轮（对照代码）：
>
> 39. `runElementStep` 的回退不经过 `Run` 的批处理。元素步骤的 id 不是 0，`StepArgv` 直接返回空，`Run` 里准备替换 `Exec` 的 `Act` 钩子看不到这次回退。回退在 `runElementStep` 末尾单独调用 `env.Exec(argvs)`。这组 argv 里有 `mousemove --sync`、`click`、`key ctrl+a`，以及 `type --delay 20 正文`。正文为空时最后一条是 `key BackSpace`，不是空的 `type`。只改 `Run` 的 flush，本机 `Exec` 仍会失败，或者有人把 argv 交给 GUI 时会把 `--delay` 和 `20` 打进编辑框。这里要改成几次 `Act(Step)`：按原来的按钮和次数点击中心，`set_text` 再全选。有正文就输入正文，没有就按 `BackSpace`。右键和双击的 `do=locate` 要保留原来的按钮和次数，不能收成一次左键。
>
> 第十七轮（对照代码）：
>
> 40. `Run` 现在把一次 `Exec` 的输出只写进这一批的最后一步。`Act` 一步一次之后，每一步的返回文本写进这一步的 `Detail`。`cursor_position` 不在批末时，原来的写法会丢掉坐标。`CursorText` 要的是两行 `X=`、`Y=`，数字是屏幕像素。GUI 用 `GetCursorPos`（本进程的物理像素）。服务端先写成这两行再交给 `CursorText`，由它按当前帧 `FromScreen` 换成截图像素。GUI 直接回截图像素会被换第二次。
> 41. `InputSimulator.DoubleClick` 是两次左键，`Click` 是一次左键，另有 `RightClick`。左键次数不是 1 或 2、右键次数不是 1、或按钮不是 1 和 3 时，这一期 `ok:false`。不要把右键双击收成一次左键双击。
>
> 第十八轮（对照代码）：
>
> 42. 非 ASCII 文本的 `Type` 不是逐键输入。`typeUsesClipboard` 看到大于 127 的字符就改走剪贴板：写入文本、按 `ctrl+v`、再把原来的文本剪贴板写回。剪贴板里是文件或图片时不改，退回 Unicode。不要在 `Type` 之外再粘贴一次。`Type` 固定按 `ctrl+v`。前台进程名命中 `WindowIsTerminal`（`WindowsTerminal.exe` 含 `terminal`）时，这个按键不是粘贴。这种窗口的非 ASCII 改按 `ctrl+shift+v`，不要调用 `Type`。
> 43. `Scroll` 内部把 `deltaX`、`deltaY` 再乘 120。传给它的是滚轮次数：`up` 为正、`down` 为负、`right` 为正、`left` 为负。不要先乘 120。`wait` 的 `Duration` 单位是秒。`parseOpenAI` 把毫秒除以 1000 放进这个字段。按毫秒去睡会把一秒睡成一毫秒。
>
> 第十九轮（对照代码）：
>
> 44. `InputSimulator` 没有只移动光标的方法。`setCursor` 未导出，GUI 包调不到。`Click`、`RightClick`、`DoubleClick`、`Scroll`、`DragDrop` 都会按下按键或滚动。用 `Click` 实现 `move` 会点下去。用 `Scroll(x, y, 0, 0)` 现在碰巧只移动，因为两个增量为 0 时不发滚轮；以后有人把空滚动改成错误，移动就坏了。在接口上增加 `Move`，Windows 实现只调用 `setCursor`。`noop`、Linux、Darwin 的实现一起补上，否则接口改完编不过。越出虚拟桌面的坐标由 `setCursor` 夹到边缘，和点击相同。
>
> 第二十轮（对照代码）：
>
> 45. 步骤 `wait` 不是 GUI 已有的 `op=wait`。`StepArgv` 把它编成 `sleep` 秒数，最长 30 秒。GUI 的 `op=wait` 是另一件事：每秒截一张图，直到画面变化；默认等 30 秒，画面没变就 `ok:false`。把步骤交到那个 op，记事本窗口一动画就会提前返回，画面不动则整步失败。`Run` 在调用 `Act` 之前在服务端睡 `Duration` 秒，不发 `computer_step`，也不发 `op=wait`。睡眠要能被 `env.Ctx` 打断。
>
> 第二十一轮（对照代码）：
>
> 46. 跳过 `cdpURLForSession` 时，Hub 仍要调用节点的 `/v1/desktops/session`。`handleSession` 里的 `prepare` 才把屏幕占给这个 bot。不调用的话，下一步截图在 `screenshotAllowedFor` 返回 409 `interactive session is not held by this bot`。`OpenDesktop` 的请求体没有单独的 `bot_id`，bot 在 `user_id` 的 `::desk::` 后面。会话、截图、`ctl` 必须用同一个 `user_id`。`computer_step` 用现有的 `desktopEnvCtlHolder`，空的 bot id 直接拒绝。不要在 Hub 里自己拼一份会话响应来代替这次调用。
>
> 第二十二轮（对照代码）：
>
> 47. 屏幕没占到时 `handleSession` 仍返回 200。`granted` 为假时 `desktop_state` 是 `occupied`，`occupied` 为 true，`holder` 是当前占着的 bot。`OpenDesktop` 只解码了 `cdp_url`、`display`、`novnc_url`，这种响应会被当成会话成功。随后截图才 409。Hub 看到 `occupied` 或 `desktop_state` 不是 `running` 时直接返回错误，并带上 `holder`。不要进入截图或 `computer_step`。同一个 bot 再次 `Acquire` 仍是成功，`desktop_state` 仍是 `running`，不要把这次误判成占用。
>
> 第二十三轮（对照代码）：
>
> 48. 聊天 Computer Use 不调用 `lock.Acquire`。`desktopEnvCtlHolder` 看不到聊天回合。互斥只在本进程的占用者上。只在 `computer_step` 里查，聊天的 `cuHandleClick`、`cuHandleType`、`cuHandleKey`、`cuHandleScroll`、`cuHandleDrag` 仍会在 MBot 两步之间点下去。MBot 的占用者从会话占到屏幕起保持到 `releaseBot`，不是一次 `computer_step` 的来回。聊天这些输入函数在动手前占用、返回后放开，并在占用者是 `mbot:<botId>` 时失败。聊天不要去 `Acquire` 那个座位，否则 `prepare` 会把 bot 拒掉。`CtlTakeoverBegin` 只回 `input_granted: true`，不释放座位，也不要只在那里清占用者。
>
> 第二十四轮（对照代码）：
>
> 49. `handleCtl` 在新分支之前就会命中 `desktopEnvCtlUnsupportedOps`。`windows`、`window`、`a11y_probe`、`a11y_act` 现在都在这张表里，请求直接 `ok:false`，文案是去截图点坐标。做实这些操作时先从表里删掉，再在这个分支之前接上。`computer_step` 不在表里，会落到 default，文案是 `is not a desktop control operation`。它也要有自己的分支，并且仍在 `CtlOps` 里。
> 50. 会话占屏不看聊天占用者。聊天正在点的时候 `prepare` 仍会把座位交给 bot，`desktop_state` 仍是 `running`，Hub 当成会话成功。要在同一把锁里先看占用者：已经是聊天回合就不 `Acquire`，按 `occupied` 返回，`holder` 写明是聊天。占到之后立刻写上 `mbot:<botId>`，再离开这把锁。否则聊天的下一次输入会插在占座和写占用者之间。
>
> 第二十五轮（对照代码）：
>
> 51. `/v1/desktops/open` 的请求是 `program` 加 `args` 数组，不是一整条命令。`OpenArgv` 允许程序名、绝对 POSIX 路径，以及分开的参数。带反斜杠或盘符的 Windows 路径通不过程序名。GUI 按这两个字段启动，不拼进 `cmd /c`。成功时 JSON 的 `output` 用 `desktop.OpenedText`，例如 `opened notepad`。只回 `ok: true` 时，MaClawSrv 的 `Open` 只读 `output`，工具结果是空字符串。这条路由也要查 `desktopEnvCtlHolder`，和 `/v1/desktops/app` 一样。请求体没有单独的 `bot_id`，bot 仍在 `user_id` 的 `::desk::` 后面。只读 `bot_id` 字段会把每一次打开都拒掉。
>
> 第二十六轮（对照代码）：
>
> 52. `desktopRaiseNewWindow` 从窗口数组的末尾往前找第一扇新窗口并前置。云端 `_NET_CLIENT_LIST` 把后出现的窗口放在末尾。`ListWindows` 用 `EnumWindows`，最上面的在前。GUI 若按这个顺序放进 `windows`，打开记事本时会把数组末尾那扇旧窗口前置。交给服务端之前把顺序反过来，最上面的在最后。
> 53. 这次跳过浏览器只看类名里有没有 `chrome` 或 `chromium`（`desktopIsBrowserClass`）。本机类名按 `WindowIsBrowser` 报成 `msedge`、`firefox` 时，新开的 Edge 窗口会被当成记事本的新窗口并前置。这个判断要同样认识 `msedge` 和 `firefox`。程序名本身是这些浏览器时不要跳过。
>
> 第二十七轮（对照代码）：
>
> 54. `desktopWindowsNow` 只在 `id` 不是非空字符串时丢掉窗口。`active` 不是布尔（包括字符串 `"true"`）时窗口还在，只是被当成不在前台，接着就会发 `window do=activate`。已经在前台的窗口要带 JSON 布尔 `true`，模型那一行才会标出 `active`。
> 55. 列表上的 `x,y,width,height` 用 `GetWindowRect`。`hwndWindowBounds` 把小于 64×64 的窗口当成失败，`ListWindows` 会把位置留成 0。`window_list` 就把这扇窗印成 `screen 0,0 0x0`。中心点是否还在窗口里，也用这组完整矩形，不用那个 64 的下限。
>
> 第二十八轮（对照代码）：
>
> 56. `action=app_list` 不走 `window_list`。它在 `desktop_runtime.go` 里单独进 `operateDesktopApp`，发出 `search --onlyvisible --name . getwindowname %@`，打到 `/v1/desktops/app`。GUI 的 `applyDesktopInput` 不认识 `search`，返回 `unsupported input "search"`。做实 `op=windows` 不会改这条。本机要在这个 `app_list` 分支里改调 `op=windows`，并用 `desktopCtlResultText` 的 `window_list` 排版。提示词让模型在 `app_open` 之后调用的就是 `app_list`。`ok` 必须是 JSON 布尔 `true`，`CtlOK` 才收这张列表。
>
> 第二十九轮（对照代码）：
>
> 57. `computer_step` 的字段名要写成小写。`Step` 没有 JSON 标签，直接编出去是 `Kind`、`HasXY`、`X`。GUI 若只认 `kind`、`x`、`y`，点击会落在 0,0。请求放在 ctl 的 `request` 里：`op`、`kind`、`x`、`y`、`text`、`keys`、`button`、`clicks`、`modifiers`、`direction`、`amount`、`path`、`repeat`、`name`。`x`、`y` 和 `path` 上的每个点都已经是屏幕像素。点击缺省 `button=1`、`clicks=1`；缺了这两个字段按左键一次，不要当成按钮 0 拒绝。`keys` 是字符串数组，每一项是一个已经用 `+` 拼好的组合；不要先把数组用 `+` 接成一条再拆。`repeat` 缺省或 0 是按一次。成功响应要有 JSON 布尔 `ok: true`。只有 `output` 时 `CtlOK` 判失败，模型会以为点击没发生。`cursor_position` 的响应用数字 `x`、`y`，服务端再写成 `X=`、`Y=`。
>
> 第三十轮（对照代码）：
>
> 58. `scale==1` 时图像像素仍不是屏幕像素。`desktopAppStepsLegacy` 还要求 `Region` 全为 0。本机截图是主屏矩形（`desktopEnvHostPNG`）。主屏在 `x=1920` 时区域是 `1920,0,1920x1080`，比例仍是 1，图像上的 0 加上区域原点才是屏幕上的 1920。`ToScreen` 会加上这个原点，再夹到 `0 .. ScreenWidth-1`。`ScreenWidth` 是这块屏延伸到的远端（这里是 3840），不是它的宽度。省掉 `ToScreen` 时，点在图像左上角会落到另一块屏的原点。窗口列表里的 `x,y` 已经是虚拟桌面坐标，不要再送进 `ToScreen`。
>
> 第三十一轮（对照代码）：
>
> 59. 普通截图到不了 `ToScreen`。没设 `MACLAW_DESKTOP_SHOT_WIDTH` 时选项是 `Plain()`。`desktopCaptureShot` 走 `screenshot()`，只留 PNG，帧被写成 `Shot{Scale: 1}`，区域是空的。Hub 响应里的 `region`、`scale`、`screen_width` 被丢掉。之后的 `ToScreen` 原点一直是 0。本机这张全屏图要留下这些字段（`screenshotWith` 已经会解码）。云桌面原点在 0，那条仍写 `Scale: 1`。光标同样用这一帧：`CursorText` 在区域为空且比例为 1 时把屏幕坐标直接当图像坐标。
>
> 第三十二轮（对照代码）：
>
> 60. 点击之后 `Run` 用帧里的选项再截一张。`frame.set` 会把选项里的区域清掉，所以这张仍是 `Plain()`，再次执行 `frame.set(Shot{Scale: 1})`。只改 `action=screenshot` 留不住原点，下一步点击又从 0 算。改动要落在 `desktopCaptureShot` 的 `Plain()` 分支，并且只对本机改。云桌面若写下带宽度的 `Region`，`Region.Empty()` 变假，`desktopAppStepsLegacy` 不再成立，旧式 `app_run` 会全部改道。`ProbeText` 在帧有区域时已经会多印一行图像像素，不用再改它。
>
> 第三十三轮（对照代码）：
>
> 61. `screen_info` 印给模型的 `Screen %dx%d` 用的是 `shot.ScreenWidth`/`ScreenHeight`。这是 `ToScreen` 夹取用的远端，不是这张图的宽高。主屏在 `x=1920`、图为 1920×1080 时，模型看到的是 `Screen 3840x1080`。响应里已经有 `image_width`、`image_height` 和 `region`，句子要用这三项，点击仍按图像上的像素。截图头里的远端不要改成区域宽度，否则主屏上的点会被夹回 0。横竖方向也是在比远端：竖放的主屏只要不从 0 开始，就会被说成横屏。方向用区域的宽高来比。
>
> 第三十四轮（对照代码）：
>
> 62. 点击用的帧按 `desktopRunKey` 存在，键只有租户和用户，没有显示号。同一用户的本机截图和云桌面截图会互相覆盖。本机把区域写进这帧之后，云桌面的下一次点击会加上本机原点；云桌面再截一张，本机原点又变回 0。本机几何要按显示号分开存。`screenshotWith` 在 `screen_width <= 0` 时整段几何都不要，退回 `ShotFromPNG`（区域从 0 开始，而且宽度不为 0，`Region.Empty()` 为假）。主屏整块在原点左边时远端是 0，区域仍会丢。留下几何要看 `image_width` 和 `region.width`，不能看远端大于 0。
>
> 第三十五轮（对照代码）：
>
> 63. 窗口列表为了 `desktopRaiseNewWindow` 把最上面的放在数组末尾。`ScoreWindowHint` 同分时留下先遇到的那一扇，注释写明这是在最上面的在前时才选中最上面的。用倒序后的数组做按名字聚焦，两扇「无标题 - 记事本」会激活最下面的那扇。倒序只用于交给服务端的那份数组。按名字聚焦仍用 `EnumWindows` 的原序计分；同分和点名探查一样回 `ok:false`，不留下先遇到的那一扇。
>
> 第三十六轮（对照代码）：
>
> 64. 按类名或标题找回已有窗口的逻辑写在 `desktopRaiseWait`（12 秒）用完之后。记事本已经开着时，第二次 `app_open` 不新建 HWND，这次打开会先空等满 12 秒，再按类名前置。本机在第一次成功的列表里没有新窗口、但已有窗口的类名含程序名时，再等一轮 `desktopRaisePoll`（500ms）给可能出现的新 HWND；这一轮仍没有，就按类名前置。云桌面仍等满 12 秒，慢启动的新窗口还在这段里出现。
>
> 第三十七轮（对照代码）：
>
> 65. `KeyName` 把 `pagedown` 写成 `Page_Down`，和 `Page_Up` 一样。`vkMap` 里的名字是 `pagedown`，没有 `page_down`。只映射 `Page_Up` 时，`Page_Down` 经 `resolveVK` 变成 `page_down`，这一键回 `ok:false`。`Page_Down` 也要映射成 `pagedown`。`Return`、`Up`、`Escape`、`BackSpace` 转成小写后已经在 `vkMap` 里。
>
> 第三十八轮（对照代码）：
>
> 66. `Keys` 的两项是先后两个组合，不是一个和弦。`ctrl+s Return` 解析成 `["ctrl+s", "Return"]`。每一项拆开后单独调用一次 `KeyCombo`。放进同一次调用时，`ctrl`、`s`、`Return` 会一起按下再一起松开。`repeat` 缺省或 0 是每一项按一次，不是把整个数组只按一遍。
>
> 第三十九轮（对照代码）：
>
> 67. `StepArgv` 在 `repeat` 大于 1 时给整段加上 `xdotool key --repeat`。`["ctrl+s", "Return"]` 且 `repeat` 为 2，顺序是 `ctrl+s`、`Return`、`ctrl+s`、`Return`。按每一项各连按两次会变成 `ctrl+s`、`ctrl+s`、`Return`、`Return`。`repeat` 为 0 或 1 时整段按一遍。带修饰键的滚动同样这一期 `ok:false`：`Scroll` 不接受修饰键，丢掉 `ctrl` 再滚会把缩放滚成普通滚动。
>
> 第四十轮（对照代码）：
>
> 68. 不带坐标的 `left_click`、`right_click`、`double_click` 和 `scroll` 能通过解析。`StepArgv` 只在 `HasXY` 时才 `mousemove`，然后在当前光标处点击或滚动。`click` 这个名字本身没有坐标会被拒绝，这几个别名不会。请求里不要在 `HasXY` 为假时仍写 `x:0`、`y:0`。GUI 会把这对 0 当成图像原点，`ToScreen` 之后点到主屏原点。没有这两个字段时，点击和滚动留在当前光标。
>
> 第四十一轮（对照代码）：
>
> 69. 只有两个点的拖拽，`StepArgv` 会在中间再插一个点再移动。注释写明有的界面要看到移动才开始拖。`DragDrop` 按下之后直接 `setCursor` 到终点，中间没有这一点。本机按下后按路径逐点移动，两点时先到中点再到终点，然后松开。多于两个点时也要走完路径，不能只留起点和终点。`mouse_down`、`mouse_up` 作为模型步骤仍是 `ok:false`。这次按下和松开包在同一次拖拽里。
>
> 第四十二轮（对照代码）：
>
> 70. `computer_step` 的数字经 JSON 解码后是 float64。`request["x"].(int)` 得到 0，点击落到主屏原点；`button` 同样变成 0。用现有的 `desktopEnvCtlNumber`。`keys`、`modifiers`、`path` 是数组。`desktopEnvCtlText` 只认字符串，读不到修饰键，带修饰键的点击会变成一次普通点击。`path` 的每个点是两个数的数组。失败原因放在 `error`：`CtlOK` 只读这个字段，写到别的键上时模型只看到 `desktop control failed`。

## 1. 目标与验收

GUI 正在运行，这台电脑已注册，MBot 的画面选的是这台电脑的本机屏幕，并且这个 bot 占着屏幕。MBot 仍用 `desktop` 的 `app_probe`、`window_list`、`window`、`action=computer`、`app_run` 操作这台电脑。执行落在本机 Computer Use 的原语上：窗口列表与前置、无障碍树、输入模拟。云桌面的 Linux 容器继续用 xdotool，模型侧不新增工具。

验收：

- 打开记事本，`app_probe` 之后按元素 id 输入一行字。输入框里是这行字，不出现 `--delay` 或其他 xdotool 参数。
- 聊天里关掉 Computer Use，或暂停聊天里的 Computer Use，这次输入仍然成功。
- 聊天回合正在操作本机屏幕时，MBot 的下一次点击失败，并说明是聊天占用。反过来也一样。
- 密码框、MaClaw 自己的窗口拒绝操作，错误写明原因。
- 云桌面 bot 的 `action=computer` 仍走 xdotool，会话仍要求数字显示号和 CDP。
- iOS 模拟器不走这条路径。

## 2. 现状（已核对）

MBot 的电脑操作在 MaClawSrv。画面如果是 GUI 注册的个人电脑，Hub 把 `/v1/desktops/*` 转到该节点。截图、剪贴板、屏幕信息、等画面变化、人工授权已经做实。像素输入的查看器票据（人在画面上点）走 `writeHostTicketInput` → `applyDesktopInput`，只认 `click` / `type` / `key` / `scroll`。

模型的 `action=computer` 不走这条票据。它的路径是：

```
desktop 工具
  MaClawSrv/desktop_runtime.go  action=computer | app_run | app_list
    operateDesktopSteps          非旧式步骤，以及全部 action=computer
    desktopAppRun                旧式 app_run（比例为 1 且截图区域为空）
      computeruse.StepArgv      编成 xdotool 参数（mousemove --sync、type --delay、滚轮写成按键 4/5）
      desktopHubClient.App      Hub /api/v1/desktop-services/app
        GUI /v1/desktops/app     applyDesktopInput
```

`applyDesktopInput` 对 `mousemove` 有一个特例：参数不少于 4 个就点 `args[2], args[3]`，其余丢掉。`type --delay 20 正文` 会把 `--delay 20` 和正文一起打进去。拖拽、右键、双击、修饰键到不了。

结构操作被明确拒绝。`guiapp/desktop_env_ctl.go` 的 `windows` / `window` / `a11y_probe` / `a11y_act` 回 `ok:false`，并建议改去截图点坐标。服务端的元素点击要 `a11y_act`；若返回的 `method` 是 `xdotool` 或 `locate`，`runElementStep` 会再用 xdotool 点一次中心。前台类名来自 `getactivewindow` + `getwindowclassname`（`desktopWindowClassRead`），本机 app 接口回「不支持的输入」，类名一直为空，`PixelRefusal` 的「先 app_probe」在本机上不生效。

会话现在打不开这条电脑：

| 位置 | 行为 |
|---|---|
| `guiapp/desktop_env_runtime.go` `handleSession` | 本机屏幕返回 `display: ":gui"`、`desktop_type: "host"`，以及 `http://127.0.0.1:<port>/v1/desktops/cdp`。该 CDP 路由不存在 |
| `hub/internal/desktoppool/pool.go` `OpenDesktop` | 节点 `HostKind=="gui"` 且 CDP 不是 http(s) 时允许没有 CDP。假的 http CDP 绕过这个判断 |
| `hub/internal/httpapi/desktop_admin_handler.go` `PostDesktopSessionHandler` | 非 Android 一律 `cdpURLForSession`。带 edge origin 时假 CDP 不是隧道地址，返回 `DESKTOP_CDP_UNAVAILABLE`；没有 origin 时假地址原样返回。响应里的 `desktop_type` 是 bot 记录上的种类，个人电脑得到空字符串 |
| `MaClawSrv/desktop_remote.go` `Session` 与 `validateDesktopEndpoint` | `ValidDisplay` 只接受 `:0`–`:999`。`:gui` 被拒。非 Android 还要求 CDP 以 `http://` 或 `https://` 开头，并且不保留 `Device` |
| `edgenode.Node.HostKind` | `"gui"` 表示 GUI 托管的桌面环境电脑。`DeviceKind` 区分 macOS 本机与 `ios_simulator`。Windows 本机屏幕的 `DeviceKind` 为空 |

本机 Computer Use（`computer_observe`、`cuHandleClick`、聊天会话里的 `eN`）只服务本机聊天。它看 `computer_use_enabled`、这一轮是否已激活、以及文件租约提供者 `maclaw-gui`。同一进程里聊天和 MBot 都叫这个名字，文件租约分不开两边。MBot 不调用这些聊天处理函数。

可用的原语：`accessibility.ListWindows`、`ActivateWindow`、`WindowOwnedBySelf`、`accessibility.Bridge`（按中心点再找控件，不保留上次探查的句柄）、`guiautomation.InputSimulator`。

## 3. 方案

### 3.1 会话：让 MaClawSrv 知道这是本机屏幕

Hub 在 `PostDesktopSessionHandler` 里，节点 `HostKind=="gui"` 且本次会话的 `display==":gui"` 时：

- 不调用 `cdpURLForSession`。响应里 `cdp_url` 为空。仍调用节点的 `/v1/desktops/session`：`prepare` 才把屏幕占给这个 bot。不调用的话，截图返回 409 `interactive session is not held by this bot`。没占到时节点仍返回 200，`desktop_state` 为 `occupied`。`OpenDesktop` 要认出这个状态并返回错误，带上 `holder`，不要当成会话成功。bot 在 `user_id` 的 `::desk::` 后面，会话、截图、`ctl` 用同一个 `user_id`。
- 增加 `host_kind: "gui"`。`display` 仍是 `:gui`。
- `desktop_type` 保持 bot 记录的含义（Android 或空），不把 `"host"` 写进这个字段。

GUI 的 `handleSession` 对本机屏幕不再填写 `/v1/desktops/cdp`。iOS 模拟器的会话不变（`display` 是 UDID）。

`DesktopSession` 现在没有 host kind。`PostDesktopSessionHandler` 在跳过 CDP 之前要拿到这次节点的 `HostKind`（`OpenDesktop` 把节点种类一并返回）。`Session()` 增加 `host_kind` 字段，否则 JSON 里的这个键会被丢掉。

本机放行写在 Android 判断之前，三处都是：`OpenDesktop`（请求体带了 Android 种类时不再要求 adb 序列号）、`Session()`、`validateDesktopEndpoint`。条件仍是 `host_kind=="gui"` 且 `display==":gui"`。这种会话没有 CDP、显示号不是数字也有效。`HostKind` 记在 `desktopEndpoint` 上，`Device` 留空。bot 记录上的 Android 种类留在 HTTP 的 `desktop_type` 里，不复制到 `Device`：`desktopEndpointIsAndroid` 为真时，`action=computer` 和 `app_open` 会被 `desktopAndroidRefuse` 拒绝。其它会话仍走原来的 Android 或云桌面判断。不要放宽 `ValidDisplay` 本身。

之后「这是本机屏幕」只认 endpoint 上的 `HostKind` 和 `:gui`。空的 CDP、bot 的 `desktop_type` 都不算。

`app_open` 在这条路径上由 GUI 实现 `/v1/desktops/open`。Hub 已经用 `OpenArgv` 检查过。请求体是 `program` 和 `args` 数组。GUI 按这两个字段启动，不拼进 `cmd /c`。带反斜杠或盘符的程序名通不过 `OpenArgv`。成功时 JSON 写 `output`，用 `desktop.OpenedText`（`opened notepad`）。只回 `ok: true` 时，MaClawSrv 读到的结果是空字符串。这条路由和 `/v1/desktops/app` 一样先查 `desktopEnvCtlHolder`。请求体没有 `bot_id`，用 `user_id` 里的 `::desk::`。只读 `bot_id` 会拒绝每一次打开。启动之后现有的 `desktopRaiseNewWindow` 会调用 `windows` 和 `window do=activate`。这两条还没做实的时候，`desktopWindowsNow` 失败会让打开直接返回，不再前置窗口。窗口列表做实之后，同一次打开才会把新窗口放到前台。已有窗口的类名匹配写在 12 秒之后。记事本再次打开不新建 HWND，会先空等满这段时间。本机在第一次列表里没有新窗口时，再等 500ms；仍没有新窗口，就按类名前置。云桌面仍等满 12 秒。

### 3.2 执行：步骤原样交给 GUI

`host_kind=="gui"` 且 `display==":gui"` 时，`computeruse.Run` 仍是唯一的步骤循环。分发处现在是 `action=="computer" || !desktopAppStepsLegacy` 才进 `operateDesktopSteps`，否则进 `desktopAppRun`。本机两条都进 `operateDesktopSteps`，旧式 `app_run` 不再进 `desktopAppRun`。

`Env.Act` 有值时，`Run` 把本来交给 `StepArgv` 再 `Exec` 的那一步改交给 `Act`。`wait` 除外：它在服务端睡眠，不发给 GUI。`action=computer` 本来就是一步一次 `Exec`。`app_run` 会把多步合成一次 `Exec`；`Act` 仍是一步一次，不把多步合成一个请求。粘贴仍先 `clipboard_set`，随后的按键也改成 `Act`。是否加 shift 沿用 `WindowIsTerminal`：类名里带 `terminal` 等子串时是 `ctrl`、`shift`、`v`，否则是 `ctrl`、`v`。`WindowsTerminal.exe` 含 `terminal` 会加 shift；`cmd.exe`、`powershell.exe`、`wt.exe` 不加。元素 id、`PixelRefusal`、截图、缩放和结果文本仍走 `Run` 里现有的分支。本机 `Env.Exec` 返回错误，不向 `/v1/desktops/app` 发参数。元素步骤里 `method` 为 `locate` 或 `xdotool` 的回退也改走 `Act`。`app_list` 不是一个 `Step`。现在它单独进 `operateDesktopApp`，向 `/v1/desktops/app` 发 `search --onlyvisible --name . getwindowname %@`。GUI 会回 `unsupported input "search"`。本机在这个分支改调 `op=windows`，再用 `desktopCtlResultText` 的 `window_list` 排版。只做实 `op=windows` 不会改到 `app_list`。`ok` 要是 JSON 布尔 `true`。带 `window=` 的截图本机已经拒绝（`capturing one window is not available on this computer`），这一期保持拒绝。

`WindowClass` 在 `a11y_probe` 能用之前继续返回空，并且不发 `getactivewindow`。`PixelRefusal` 只约束 `action=computer`。类名一旦非空，没有元素 id 的批次会失败，文案是「先 app_probe」。探查还回 `ok:false` 时填上真实类名，坐标步骤就做不成。

`Act` 把这一步发给 GUI 的 `op=computer_step`（`/v1/desktops/ctl` 的 `request`）。这个名字要写进 `desktop.CtlOps`，否则 `Pool.Ctl` 在转发前就拒绝。字段用小写 `kind`、`x`、`y`、`text`、`keys`、`button`、`clicks`、`modifiers`、`direction`、`amount`、`path`、`repeat`、`name`。不要直接编 `Step`：它没有 JSON 标签，字段名会变成 `Kind`、`HasXY`。数字解码后是 float64，用 `desktopEnvCtlNumber`，不要 `.(int)`。`keys`、`modifiers`、`path` 是数组；`desktopEnvCtlText` 读不到它们。`path` 的每个点是两个数的数组。失败原因放在 `error`，`CtlOK` 只读这个字段。普通步骤的 `x`、`y` 和 `path` 上的每个点在服务端用当前截图帧的 `ToScreen` 换成屏幕像素再发送；GUI 按屏幕像素交给 `InputSimulator`，不再猜比例。`scale==1` 也要走 `ToScreen`：本机截图是主屏矩形，主屏不在原点时图像上的 0 要加上区域原点。`ScreenWidth` 是这块屏延伸到的远端。窗口列表里的 `x,y` 已经是虚拟桌面坐标，不再换算。普通全屏截图现在是 `Plain()`，`desktopCaptureShot` 把帧写成 `Shot{Scale: 1}` 并丢掉区域。本机要在这个 `Plain()` 分支留下 Hub 返回的 `region`、`scale`、`screen_width`，并且按显示号分开存放。现在的帧键只有租户和用户，云桌面会把这份原点盖掉。`screenshotWith` 在远端不大于 0 时会丢掉整段几何。点击之后 `Run` 会用清掉区域的选项再截一张，同一条分支会把原点再写成 0。云桌面仍用原来的 `Scale: 1`：写下带宽度的 `Region` 会让 `desktopAppStepsLegacy` 失效。光标读数用同一帧，否则 `CursorText` 会把屏幕坐标当成图像坐标。`screen_info` 现在把远端印成 `Screen %dx%d`。本机这句改用响应里已有的 `image_width`、`image_height` 和 `region`。横竖方向用区域的宽高，不用远端。截图头里的 `ScreenWidth` 仍是远端。点击缺省是左键一次（`button` 1、`clicks` 1）。`HasXY` 为假时不要发送 `x`、`y`：`left_click`、`right_click`、`double_click` 和 `scroll` 可以不带坐标，服务端是在当前光标处动作。写成 0 会被当成图像原点。`keys` 的每一项单独是一个 `+` 组合，各自调用一次 `KeyCombo`。把 `ctrl+s` 和 `Return` 拆开后放进同一次调用，会变成同时按下的三个键。`repeat` 为 0 或 1 时整段按一遍；大于 1 时把这一段按顺序再做这么多遍，与 `xdotool key --repeat` 相同。成功时响应带 JSON 布尔 `ok: true`；只回 `output` 时 `CtlOK` 会把已经发生的点击判成失败。`cursor_position` 回数字 `x`、`y`。`do=locate` 回退的 `X`、`Y` 已经是屏幕像素，这次不再 `ToScreen`。

GUI 按步骤字段执行，不解析 argv：

| 步骤 | 原语 |
|---|---|
| 左键一次、左键两次、右键一次，且没有修饰键 | `Click` / `DoubleClick` / `RightClick`。左键次数不是 1 或 2、右键次数不是 1、按钮不是 1 和 3 时，这一期 `ok:false`。`DoubleClick` 是两次左键，不能用来表示右键双击。请求里没有 `x`、`y` 时点当前光标，不把缺省的 0 当成坐标 |
| 带 ctrl / shift / alt / super 的点击 | 这一期 `ok:false`。`InputSimulator.Click` 不接受修饰键，不能把修饰键丢掉再点 |
| `focus`（按窗口名） | 只在 `EnumWindows` 的原序里匹配，然后 `ActivateWindow`。找不到，或不止一扇同分，就 `ok:false`。不要用倒序后的那份数组：`ScoreWindowHint` 会留下先遇到的那一扇。不调用 `FocusWindow`：它在没有窗口时会按标题启动程序 |
| 输入 | 调用 `Type`，只用步骤里的 `text`。非 ASCII 时 `Type` 会写入剪贴板并按 `ctrl+v`，再写回原来的文本剪贴板，不要在外面再粘贴一次。前台进程名命中 `WindowIsTerminal` 时，非 ASCII 改按 `ctrl+shift+v`，不调用 `Type`。焦点控件是密码框时 `ok:false`，不输入 |
| 按键 | `KeyCombo`。`Keys` 的每一项已是用 `+` 拼好的 X 键名（`ctrl+v`、`Page_Up`）。按 `+` 拆开；`Page_Up`、`Page_Down`、`super` 再映射成 `pageup`、`pagedown`、`win`。`Page_Down` 转成小写是 `page_down`，`vkMap` 里没有这个名字。仍不认识的键回 `ok:false`，不把键名当字符打进去。每一项单独一次 `KeyCombo`。`repeat` 为 0 或 1 时整段按一遍；大于 1 时整段按顺序再做这么多遍，不把每一项各连按这么多次 |
| 滚动 | `Scroll`。传入的是次数，函数内部乘 120。`up` 的 `deltaY` 为正，`down` 为负；`right` 的 `deltaX` 为正，`left` 为负。次数是 `Amount`。带修饰键时这一期 `ok:false`，不丢掉修饰键再滚。没有 `x`、`y` 时在当前光标处滚动 |
| 拖拽 | 在起点按下，沿 `path` 逐点移动，再松开。只有两个点时先到中点，和 `StepArgv` 一样。不要用 `DragDrop` 从起点直接跳到终点。`mouse_down`、`mouse_up` 作为单独的步骤仍是 `ok:false` |
| `move` | 调用新增的 `InputSimulator.Move`，只走 `setCursor`，不按下按键。不要用 `Click` 或 `Scroll(x, y, 0, 0)` 代替 |
| `wait` | `Run` 在调用 `Act` 之前于服务端睡 `Duration` 秒，并监听 `env.Ctx`。不发 `computer_step`，也不发已有的 `op=wait`（那个 op 是轮询画面变化，画面不变会失败） |
| `cursor_position` | GUI 用 `GetCursorPos` 回屏幕像素。服务端写成 `X=`、`Y=` 两行再交给 `CursorText`。这一步的文本写进它自己的 `Detail`，不借批末那一次输出 |
| `hold_key`、`mouse_down`、`mouse_up` | 这一期 `ok:false` |

认不出的步骤回 `ok:false`，不退回 xdotool。云桌面不设置 `Env.Act`，仍走 `StepArgv`。

`beforeInsert` 在这条路径上跳过。它会调用 `desktopBrowserSession`；CDP 为空时该函数返回 `desktop browser: this device has no browser`，带输入的步骤会在离开服务端之前失败。发布按钮检查在截图失败时已经返回不拦截，保持这个行为。页面接管同样只在已有浏览器会话时生效。

截图仍走已经做实的 `/v1/desktops/screenshot`。人在查看器画面上的点击仍走票据输入，不改成 `computer_step`。

### 3.3 窗口与无障碍

`windows`、`window`、`a11y_probe`、`a11y_act` 在本机屏幕上做实，回答云桌面已经在用的 JSON。`desktopCtlResultText` 和 `ProbeText` 认这些字段。

窗口列表的响应带 `ok: true`。`windows` 是对象数组，每项含 `id`、`title`、`class`、`pid`、`x`、`y`、`width`、`height`、`active`。`id` 是 JSON 字符串，`active` 是 JSON 布尔。数字 id 会被 `desktopWindowsNow` 丢掉，`app_open` 随后报没有新窗口。`active` 不是布尔时窗口还在，只是被当成不在前台，服务端接着发 `window do=activate`。已经在前台时 `active` 必须是 JSON 布尔 `true`。列表和随后的 `action=window` 用同一套 id。数组顺序是最上面的在最后：`desktopRaiseNewWindow` 从末尾往前找新窗口。`EnumWindows` 最上面的在前，放进响应前要反过来。这份倒序只给服务端的 `windows` 数组。按名字聚焦仍用原来的顺序计分；`ScoreWindowHint` 同分时留下先遇到的那一扇，倒序之后那就是最下面的窗口。同分回 `ok:false`。位置用 `GetWindowRect` 的完整矩形。`hwndWindowBounds` 把小于 64×64 的窗口当成失败，照 `ListWindows` 的结果交出去会印成 `screen 0,0 0x0`。`desktopIsBrowserClass` 还要认识 `msedge` 和 `firefox`，否则打开记事本时会把新的 Edge 窗口前置。HWND 可以写成十六进制，但两边必须一致。`class` 用进程名，浏览器去掉 `.exe`：`chrome`、`msedge`、`firefox`、`notepad.exe`。`WindowIsBrowser` 只精确匹配前三个这类名字，`chrome.exe` 对不上，带元素 id 的步骤就会点进网页。关窗口的 `desktopWindowLooksLikeBrowser` 是子串，`chrome.exe` 也能拦住，不能只靠这一处。读不到进程名时窗口仍列出，`class` 留空，不把整张列表藏掉。`TitleBlocked` 挡住的窗口（UAC 等）不列出。`WindowOwnedBySelf` 为真的窗口不列出，避免 bot 点掉正在提供能力的 MaClaw。

`window` 的 `activate` / `focus` 用 `ActivateWindow`。最小化、最大化、移动、关闭这一期回 `ok:false` 和一句做不到的说明，不回 `ok:true`。

`a11y_probe` 的响应带 `ok: true`，否则 `CtlOK` 直接失败，模型看不到元素。请求里的 `window` 为空或 `focused` 时，窗口句柄用 `ForegroundWindowID()`。点了名字时，只在 `ListWindows` 里用 `computeruse.ScoreWindowHint` 计分。只剩一条高于 0 分就用它的句柄。多条同分就 `ok:false`。`BestWindowTitle` 会在同分时留下先遇到的那扇，点名探查不沿用这个 tie-break。`all` 这一期回 `ok:false`。没有前台窗口也回 `ok:false`。sidecar 的 `enum` 收到这个句柄的十六进制字符串，解析成指针宽度的整数，再用 `AutomationElement.FromHandle` 取这一扇。不走现有的 `EnumElements(title)`：那个函数只传标题，找不到时返回 `nil, nil`，会被当成空树并回 `ok: true`。句柄不要用 JSON 数字，也不要走 sidecar 现有的 `GetInt`（32 位有符号，超过 2^31−1 变成 0）。C# 的 `FindWindowBySubstring` 同分时会留下遍历到的第一扇，和前台不是同一扇。有句柄时 PowerShell 也用 `FromHandle`。没有句柄时保留 `Select-BestWindow`，聊天的 `EnumElements` 仍按标题探查。空标题的深度只有 1，不拿它来探记事本。带句柄时把请求里的 `max_depth` 传给 sidecar。深度夹在 1 到 8；深度 1 只有窗口自己，记事本的编辑框在 `children` 里，所以缺省深度用 8。节点缺省保留 120 个，超出时 `truncated` 是 JSON 布尔 `true`。`a11y_probe` 的 `windows` 是窗口个数（整数），不是窗口列表那个对象数组。sidecar 节点的坐标是 `x`、`y`、`width`、`height`，没有 `bounds`。GUI 摊平子节点后组成 `[x, y, width, height]`，不要把 sidecar JSON 原样交出去。`IsPassword` 为真的节点不带 `value`。`elements` 是对象数组，子节点各自一项。每项的 `id` 是 1 到 10000 的 JSON 数字，`bounds` 是四个整数的数组 `[x, y, width, height]`，`states` 是字符串数组。`bounds` 是屏幕像素。sidecar 调 UIA 的线程要是 STA：C# `Main` 加上 `[STAThread]`，PowerShell 启动参数加上 `-STA`。per-monitor DPI 感知要在进程第一次碰到 UIA 之前设置，设晚了会访问被拒绝。这之后 `bounds` 才和 `InputSimulator`、`GetWindowRect` 是同一套物理像素。不要再乘 `DisplayInfo.Scale`。现在的 C# sidecar 没有 manifest，也没有 `[STAThread]`；PowerShell 启动参数里没有 `-STA`。不要把 `Element.Bounds` 原样编进去，那会变成对象，`ProbeText` 把位置印成 `0,0 0x0`。id 快照跟这次占屏走。普通探查作废旧 id。动作请求里的 id 按数字比较：JSON 解码后是 float64，用字符串当键会全部对不上。另一个 bot 的 id 不能点到这一次的控件。快照记下的就是这次 `FromHandle` 的窗口 id。请求带 `focused_text: true` 时只附加当前焦点控件的 `focused_text`，不重新编号（`desktopVerifySteps` 在每次输入成功后都会打这一次；云桌面也是在写快照之前返回）。读不到就不带这个字段：缺字段时服务端结论是 unknown，成功的输入保持成功。回了别的文字，结果会被标成「未生效」。密码框不回文字。

`a11y_act` 先按数字 id 取出快照里的元素。对不上就 `ok:false`，不把 nil 交给 `ClickElement`、`FocusElement` 或 `TypeInElement`（三者对 nil 都返回 nil，服务端会当成成功）。这三个函数都用 `FromPoint` 打中心点，打到的是当时最上面的窗口。动作前只 `ActivateWindow` 快照里的那条窗口 id。这条 id 已不在列表里，前置返回 `window stayed in the background`，或中心点已不在这扇窗当前的 `GetWindowRect` 里，就 `ok:false`，不再 `FromPoint`。`ActivateWindow` 不会把窗口移回探查时的位置。

密码编辑框的角色名也是 `Edit`。`Set-ValueAt` 现在不读 `Current.IsPassword`，有 ValuePattern 就会把字写进去。前置之后再读中心点上的 `IsPassword`。为真时 `ok:false`，不调用 `set_value_at`，也不走后面的键盘回退。`focused_text` 不回这个框的文字。sidecar 里要新加这个读取。

`do=click` 用 `ClickElement`。它只找 Invoke/Toggle/Select/Expand，不是鼠标点击。编辑框没有这些模式。失败时用 `InputSimulator.Click` 点快照中心，再回一个不是 `xdotool`、也不是 `locate` 的 `method`。`do=focus` 用 `FocusElement`。`do=set_text` 用 `TypeInElement`，这是整段替换。失败时点中心、全选、再 `Type` 这段文字，然后回同样的 `method`。只 `Type` 会把字追加在原文后面，服务端仍报成功。服务端这条回退不在 `Run` 的批处理里：`runElementStep` 末尾直接 `env.Exec`，argv 含 `--delay` 和 `20`。本机要改成 `Act(Step)`，不要把这组 argv 交给 GUI。正文为空时按 `BackSpace` 清掉原文。`do=locate` 的点击保留原来的按钮和次数。

`do=locate` 是右键、双击或带修饰键的元素点击。GUI 不点击，回 `method=locate` 和 `center`。`center` 是两个数的 JSON 数组。服务端的回退改走 `Act`，坐标已是屏幕像素，不再 `ToScreen`，也不再 `Exec`。带修饰键时 `Act` 回 `ok:false`。

前台类名与窗口列表用同一套 `class`，供 `PixelRefusal` 使用。浏览器报 `WindowIsBrowser` 认识的名字之后，坐标批次和带元素 id 的步骤都被服务端拒绝；页面内容交给人。不拿无障碍树去点网页里的控件。

### 3.4 谁可以动这块屏幕

`windows`、`window`、`a11y_probe`、`a11y_act` 先从 `desktopEnvCtlUnsupportedOps` 删掉，新分支写在这张表的分支之前。留在表里时，请求到不了新代码。`computer_step` 单独一个分支，否则 `handleCtl` 的 default 说它不是桌面控制操作。只有当前占着屏幕的 bot 能读树、能点（现有 `desktopEnvCtlHolder`）。`handleCtl` 的入口不检查占用者，`computer_step` 这个新分支要自己查。占着 iOS 模拟器的 bot 也会被判成占用者。`computer_step` 和 `/v1/desktops/open` 还要确认这次设备是本机屏幕。模拟器请求回 `ok:false`，不调用 `InputSimulator`，也不启动程序。

聊天 Computer Use 和 MBot 的互斥记在本进程里。聊天不调用 `lock.Acquire`，`desktopEnvCtlHolder` 看不到它。MBot 的占用者是 `mbot:<botId>`。`handleSession` 在同一把锁里先看占用者：已经是聊天回合就不 `Acquire`，按 `occupied` 返回。占到之后立刻写上 `mbot:<botId>`，保持到 `releaseBot`。聊天的 `cuHandleClick`、`cuHandleType`、`cuHandleKey`、`cuHandleScroll`、`cuHandleDrag` 在动手前占用、返回后放开。一边的占用者还在时，另一边失败并写明谁占着。聊天不要去拿 bot 的座位。文件租约继续只用来挡住别的进程。

`computer_use_enabled` 和聊天里的暂停不约束 MBot。bot 被停止时 `releaseBot` 放开座位，同时清掉 `mbot:<botId>`。`CtlTakeoverBegin` 不释放座位。

## 4. 顺序

1. **会话与打开程序。** Hub 对 `host_kind=gui` 且 `display=:gui` 跳过 CDP，响应带上 `host_kind`。`DesktopSession` 带上节点种类。GUI 不再宣布假 CDP，并实现 `/v1/desktops/open`。请求体是 `program` 和 `args`，成功时 JSON 的 `output` 用 `desktop.OpenedText`。bot 从 `user_id` 的 `::desk::` 读出。MaClawSrv 的 `Session()` 和 `validateDesktopEndpoint` 在 Android 判断之前接受这个会话，endpoint 的 `Device` 留空。adb 序列号的手机会话和数字显示号的云桌面仍走原来的判断。单测覆盖：bot 记录是 `android_tablet` 但画面是 `:gui` 时会话被接受且 `action=computer` 不被拒绝、`:99` 的云桌面仍要 CDP、模拟器 UDID 不带这个标记、`notepad` 能打开、`bash` 被拒。
2. **语义步骤。** `computer_step` 写入 `CtlOps`。本机的 `action=computer` 和旧式 `app_run` 都进 `operateDesktopSteps`。`Env.Act` 从 `Run` 发到 GUI，粘贴的按键也走 `Act`。本机 `Exec` 返回错误。`WindowClass` 仍返回空。点击、输入、按键、滚动、拖拽用上面的原语。按窗口名聚焦这一期还没有窗口列表，回 `ok:false`。`beforeInsert` 在这条路径上不跑。不认识的键、带修饰键的点击、密码框上的输入回 `ok:false`。
3. **窗口与无障碍。** `windows`、`window` 的前置、按已列出的窗口名聚焦、`app_list`、`a11y_probe`、`a11y_act`。响应带 `ok: true`。窗口 `id` 是字符串，`active` 是布尔。列表最上面的窗口在数组末尾，位置用完整的 `GetWindowRect`。MaClaw 自身窗口和 `TitleBlocked` 的窗口不列入。这一期前置就开始跑，不能留到下一期再排除。探查用 GUI 选定的窗口句柄交给 `FromHandle`，`all` 回 `ok:false`。子节点摊进 `elements`，`bounds` 由 sidecar 的 `x,y,width,height` 组成四个整数的数组，`windows` 是整数个数，id 从 1 编到 10000，按数字比较。深度至少能走到编辑框。对不上的 id 回 `ok:false`。元素树用十六进制句柄交给 `FromHandle`，不走 `EnumElements(title)`，也不走 `GetInt`。前置失败或中心点已不在当前窗口矩形里，就不再 `FromPoint`。sidecar 在碰到 UIA 之前成为 per-monitor DPI aware，并在 STA 线程上调用。没有句柄的 `enum` 仍按标题选窗口。坐标不再乘 `DisplayInfo.Scale`。点名同分不沿用 `BestWindowTitle` 的 tie-break。`focused_text` 不重新编号。`do=click` 在编辑框上改用鼠标点击。`do=set_text` 的回退先全选再输入。`do=locate` 的 `center` 是两个数的数组。回退改的是 `runElementStep` 里的 `Exec`，变成保留按钮和次数的 `Act`，不再换算坐标，也不把 `--delay` 当正文。浏览器 `class` 用 `WindowIsBrowser` 认识的名字。`IsPassword` 为真时，在 `SetValue` 和键盘回退之前拒绝。这一期起 `WindowClass` 返回真实类名。模拟器上的这些请求回 `ok:false`。
4. **门。** 本进程占用者。聊天回合和 `mbot:<botId>` 共用一把锁。

## 5. 不做

- 不把 `computer_observe` / `computer_click` 加进 MBot 的工具表，也不调用 `cuHandleClick`。
- 不在 GUI 里解析或翻译 xdotool 参数。
- 不做文件、shell、浏览器 CDP。`app_open` 的参数是已经通过 `OpenArgv` 的 argv，不经过 shell。
- 不做 iOS 模拟器。
- 不把聊天 Computer Use 的开关和暂停绑到 MBot。
- 不实现窗口的最小化、最大化、移动、关闭。

## 6. 测试

- Hub：gui 节点、`display=:gui` 的会话响应没有 CDP、带 `host_kind=gui`，即使请求带了 edge origin；Linux 节点仍要 CDP；Android 仍按 adb 序列号。`computer_step` 不在 `CtlOps` 里时 `Pool.Ctl` 拒绝它；加进名单后请求体原样到达节点。
- MaClawSrv：响应里的 `desktop_type` 是 `android_tablet`、`host_kind=gui`、`display=:gui` 时，`Session()` 得到的 endpoint `Device` 为空，`validateDesktopEndpoint` 接受它，`action=computer` 不被 `desktopAndroidRefuse` 拒绝。发出的请求体是步骤 JSON（含屏幕像素），不是 `mousemove` / `--delay`。粘贴的第二跳是分开的键名，不是 `Exec` 的 `key ctrl+v`。云桌面用例仍看到 xdotool 参数。`Page_Up` 和带 ctrl 的点击不会变成一次普通点击。类名还是空时，没有元素 id 的 `action=computer` 不会被「先 app_probe」拒绝；类名是 `chrome` 时，带元素 id 的批次被拒绝。`focused_text` 缺失时，已成功的输入结果里没有「未生效」。
- GUI：`computer_step` 的输入不包含参数碎片；`scroll` 方向 `down` 的 `deltaY` 为负；`Page_Up` 不会被拆成两个键，`Page_Down` 映射成 `pagedown`。`a11y_probe` 的 `ok` 是布尔真，`bounds` 是由 `x,y,width,height` 组成的四个整数的数组，编出来的位置不是 `0,0`；`windows` 是整数；密码框的探查结果没有 `value`。窗口列表的 `id` 是字符串、`active` 是布尔，`desktopWindowsNow` 能看见新窗口。`a11y_act` 对未知 id 回 `ok:false`，用 float64 形式的 id 仍能命中。`do=set_text` 成功时 `method` 不是 `xdotool` 或 `locate`，框里的原文被换掉；服务端回退不调用 `Exec`，也不把 `--delay` 打进编辑框；空正文用 `BackSpace` 清空。`do=click` 打在没有 Invoke 的编辑框上时仍是一次鼠标点击。`do=locate` 回 `method=locate` 和两个数的 `center`，并且没有点击。非占屏 bot 被拒；模拟器请求被拒且没有本机点击；密码框在 `SetValue` 和键盘回退之前被拒，框里的字不变；盖在记事本上面的窗口不会收到这次输入；`focus` 对没有打开的窗口名返回 `ok:false`，并且不启动程序；MaClaw 窗口不在列表里；探查结果里编辑框有自己的 id；`window=all` 回 `ok:false`；第二次普通 `a11y_probe` 之后旧 id 失效；`focused_text: true` 只带回焦点控件的文字，id 仍能命中；两扇同名记事本在点名探查时回 `ok:false`，不留下 Z 序的第一扇；前台探查的树来自 `FromHandle(ForegroundWindowID())`，不是标题计分的第一扇；没有句柄的 `EnumElements("")` 仍返回顶层窗口；`bounds` 不乘 `DisplayInfo.Scale`；带反斜杠的程序路径被 `OpenArgv` 拒绝；句柄以十六进制字符串进入 sidecar，不经过 `GetInt`；窗口被挪走后中心点落在矩形外时没有 `FromPoint`；前置失败时没有 `FromPoint`；未知 `op` 仍是 `ok:false`。
- 占用者：聊天占用时 MBot 步骤失败，文案里有占用者；MBot 占用时聊天 Computer Use 的输入失败。`computer_use_enabled=false` 不拒绝 `computer_step`。
