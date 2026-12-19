# Skydive：本机实时桌面（2026-12-18，评审修订版）

左侧栏 MBot 下方一个乒乓开关。按下后边说边操作前台窗口，再按一次停止。computer use 用单独的 owner `skydive`，但模型回路不是助手会话，解除不取消当前聊天或编程任务。动作仍走现有 `computer_*` 的工具处理器。这不是第二个桌面代理，也不改 [MBot 用本机 Computer Use](mbot-local-computer-use-plan-zh.md) 那条 bot → ctl 路径。

> 相对讨论稿的修订：
>
> 1. 「人把屏幕拿回去就停」接错了机制。`noteDesktopHold` / `desktopBlockedByPerson` 是 MaClawSrv 给 bot 占桌面用的。本机操作者本来就在键盘前。停手只来自再按一次、现有的 `ComputerUsePause` / `ComputerUseStop`、进程退出，以及租约被别的进程抢走（`Lease.Lost`）。
> 2. 解除时不调用 `releaseComputerUseLease`。`computer-use/lease.json` 是整个 maclaw-gui 进程的声明，只在 `app.go` 退出时交还。Skydive 把它放掉，旁边的普通 computer use 会把桌面让出去。
> 3. 不对其它标签调用 `Session.Pause()`。路由测试写明：操作者按下的 Pause 不会被新任务抬起。Skydive 用自己的武装标记拒绝别的 owner 的操作类工具；解除时清标记。那些会话没有被 Pause，不用 Resume。也不走 `ComputerUseStop`：它会清掉 sticky，并在验收驱动时走到 `acceptanceStopCancel`。解除只取消 Skydive 自己那一轮。
> 4. 「做完了没有」不塞进 `computer_verify`。`guiapp/tools_computer_verify.go` 是 Cua Driver 的确定性断言（窗口在不在、控件是否可用），还要 `MACLAW_CUA_SOCKET`。目标是否完成仍由同一步模型看工具带回的新图。三字段只是这一轮提示的形状，不是新工具。
> 5. 不用 `GUIStateObserver.WaitForStable` 当变化检测。它比的是压缩后的字节长度，注释写明这不是像素比较。盯屏新写前台裁剪的降采样差分。动作后现有的 `WaitForIdle`（约 80ms）保留，再要求新图时间晚于这次点击，最多再等 400ms。
> 6. 点击方式不收成一律 `eN`。`docs/computer-use.md`：视觉模型看截图、点图像素，不跑 OmniParser；文本模型才是 `eN`，默认禁止裸像素。Skydive 跟着这个模型已经选好的 playbook。partial 白名单两种都覆盖，Policy（过期 ref、付款、密码、UAC、锁屏、凭据界面）照旧。
> 7. 没有流式 ASR。`SenseVoiceModel.Transcribe` 吃整段 PCM。开着时把增长中的缓冲每 250ms 送一次，同一时刻只跑一次。助手语音原来的「说完再识别」不改。麦克风已经被占用就不武装。
> 8. 第一次确认只放前端本地存储。不新增 Go 配置字段：新键没有 `PatchConfigFields` 的 case，prebuild 会失败。
>
> 第二轮（对照代码）：
>
> 9. 解除不能取消当前助手会话。`CancelAIAssistantSession` 取消的是最近那个桌面 owner。`CancelAIAssistantSessionForSession` 还会 `revokeDesktopCodingTaskRelation`、`cancelWorkflowForUser`，并把这一轮收成整次任务停止。Skydive 用单独的 owner `skydive`，只取消这个 owner。气泡仍发到按下时 `getActiveSessionKey()` 记下的那个会话，不把 computer use 的 session 并进编程或聊天的 owner。
> 10. 按钮预检不能调用 `computerUseLeaseRefusal`。它内部会 `ensureComputerUseLease`，空文件时直接把桌面占下。预检只 `ReadLease`：持有者不是空、也不是 `maclaw-gui` 才拒绝。本进程还没有租约时允许武装；第一次真正的工具调用仍按今天的路径去领取。武装和解除都不领取、不释放。
> 11. 停手不是「下一次 Policy 检查失败」。`Policy` 只挡安全窗口、暂停、停止、裸像素和步数。付款和密码在 `computer_click` / `computer_type` 的处理器里（`DesktopPayClickRefusal`、secret handoff）。武装拒绝加在 `cuGuardDisabled`，和租约检查同一层，在动作发出之前。已经进了输入模拟的那一下会做完。解除取消的是 `skydive` 这一轮模型，让它发不出下一步。
> 12. 上一版漏了 `computer_focus` 和 `computer_scroll_into_view`，这两个都会动前台。会移动指针、输入或前置窗口的工具都拒绝。`computer_observe`、`computer_find`、`computer_windows`、`computer_playbook`、`computer_done` 仍可用，和租约守卫把 done / playbook 留开是同一理由。
> 13. `NotifyDesktopPetMicBusy` 只通知宠物，不记住麦克风是否开着。轨道按钮读不到它。`useVoiceInput` 另发一个模块级的「正在听」标志给轨道读。宠物通知仍只做动画。
> 14. 现在的 VAD 在端点才把整段送去识别，没有一份已经切开、还在增长的缓冲。partial 要在端点之前读当前这段 PCM，并且只在武装时这么做。文本没有比上一次已经执行过的 partial 更长，就不再准备。同一时刻只跑一次 `Transcribe`，因为它每次都重算整段。
> 15. 按钮不要放进 `{botAllowed && ...}`。Hub 没开 MBot 时，MBot 入口消失，Skydive 仍在。截屏预检是试一次前台裁剪，失败就保持关闭。Windows 走 GDI `BitBlt`，没有 macOS 那种屏幕录制权限弹窗。
> 16. 给人看的圈是一扇小的置顶窗口，不接入主窗口那套圆角区域重算。只有对这扇窗使用 `SetWindowRgn` 时才必须 `WS_EX_LAYERED`，否则挖空会被合成成黑块。不跑那条 750ms 的子窗口重算。
>
> 第三轮（对照代码）：
>
> 17. `skydive` 不能当助手会话号。`normalizeAIAssistantSessionUserID` 只接受 `desktop-user`、专家、ACP 和项目路径，其它返回 `invalid AI assistant session userID`。它只作 computer use 的 owner（`setComputerUseOwner` / 本轮 goroutine 上的 `computerUseCallOwners`）。解除直接取消 Skydive 自己的 loop context，不调用 `CancelAIAssistantSession` 或 `CancelAIAssistantSessionForSession`。
> 18. 画面变化和 partial 不走聊天发送。那条路会进意图分类，可能把一次屏幕变化开成新任务，或把 computer use 的 sticky 记到当前聊天 owner 上。`clearComputerUseSessionActive` 是全局的，Skydive 既不置位也不清除。结束时只 `releaseComputerUseSessionForOwner("skydive")`，那个函数在标记不属于自己时不动别人的框。
> 19. 气泡要先发 `ai-assistant-foreground-round-started`，`session_key` 用按下时记下的 `getActiveSessionKey()`。没有这个事件，后续 token 会被面板丢掉。没有活跃键时用 `desktop-user` 只做显示，仍然不取消那个 owner。
> 20. 默认步数是 40（`computeruse.Config.MaxSteps`）。用尽之后 `cuAttemptFinished` 连 `computer_observe` 都拒绝。一次唤醒或一句定稿结束只检查步数是否耗尽，**不重置**步数（v5 PR-1，保持跨 wake 累计与 `TestSkydiveWakeKeepsTheStepCount`）；只有再次武装复用留下的 `skydive` session 时才 `ResetSteps`，不调用 `resetComputerUseSessionsLocked`。步数用尽只停 Skydive，并 toast，其它标签的 session 不动。
> 21. `nativeScreenshot` 是桌面 DC 上的 `BitBlt`，置顶的圈会进画面。差分和给模型的裁剪在抓取前先藏起这个圈，抓完再画。否则圈本身会一直被当成画面变化，模型也会去点它。
>
> 第四轮（对照代码）：
>
> 22. 不调用 `setComputerUseOwner`。`activeOwner` 是进程全局的，写上 `skydive` 之后，没绑 owner 的下一次工具调用会进 Skydive 的 session。Skydive 只在自己的 goroutine 上用 `callWithComputerUseOwner("skydive")`。
> 23. `cuSessionLocked` 无条件把 `globalComputerUse.session` 改成这次调用的 session。`GetComputerUseStatus` 读的就是这个指针。Skydive 的工具调用要记下原来的指针，返回后写回。不写回的话，设置页上的步数、暂停和引用个数会变成 Skydive 这一轮的。
> 24. `getActiveSessionKey` 是前端模块变量，Go 读不到。轨道在 `SkydiveArm` 的参数里把这个键传下去。
> 25. `ResetSteps` 只清步数，不清暂停。`ComputerUsePause` 会暂停当时已经存在的每一个 session，包括 `skydive`。解除时丢掉 `skydive` 这个 session，不调用 `Resume`。其它 session 仍暂停时，再次武装直接拒绝，等操作者自己 `ComputerUseResume`。新造一个未暂停的 `skydive` session 等于把操作者的暂停抬掉。
> 26. partial 每次文本变长最多有一次模型调用在飞。更新的 partial 替换它，不排队。宿主执行的是模型发出的那一个白名单动作，不是宿主自己挑一个点去点。模型仍用当前助手的视觉或文本 playbook，不另配一套模型。
>
> 第五轮（对照代码）：
>
> 27. 暂停和停止只写在 session 的 `Policy` 上，没有进程级副本。`ComputerUsePause` / `ComputerUseStop` 只改当时已经存在的 session。新造的 session 是未暂停、未停止的。解除时若 `resetComputerUseSessionForOwner("skydive")`，而这是唯一的 session，暂停或停止就一起没了，再按一次等于把操作者的暂停抬掉。
> 28. 因此解除不删仍处于暂停或停止的 `skydive` session。再次武装先看每一个 session 的 `ControlState`：有暂停就拒绝，等 `ComputerUseResume`；有停止就拒绝，等 `ComputerUseReset`。按钮自己的解除只在这个 session 既没暂停也没停止时才忘掉它。
> 29. `evictComputerUseSessionsLocked` 会在空闲两小时或超过 24 个 session 时忘掉 owner。它只跳过当前这次调用和 horizon claim，不看暂停。回收不能忘掉仍暂停或仍停止的 session，否则两小时后武装又绕过操作者的暂停。
> 30. `callWithComputerUseOwner` 的绑定只在解析到的那条 goroutine 上。工具处理不能再起 goroutine 去调 `cuSession`，否则退回 `activeOwner`。`.session` 的写回放在 `defer` 里，工具中途失败也写回。差分抓前台裁剪时不调用 `cuSession`，避免为了看画面就创建 `skydive` session 并改掉全局指针。
>
> 第六轮（对照代码）：
>
> 31. 步数用尽、窗口无响应、输入被拒，都不会让 `ControlState` 变成暂停或停止。`cuAttemptFinished` 仍拒绝包括 `computer_observe` 在内的工具。`ResetSteps` 只清步数，输入闩还在。解除时若已经因为这三样停下，session 留着，下一次允许武装时要先 `ResetSteps`、`ClearInputDenied`、`ClearWindowHung`。不调用 `ResetControl`，那个会把暂停和停止一起清掉。
> 32. playbook 按这次即将调用的模型能不能看图来选，不读 session 上一次 `SetMode` 留下的模式。`PlaybookBeforePerception` 写明：提示词在选模型之前组装，上一次工具调用写下的视觉标志不能决定这一轮。
> 33. 一次唤醒只执行一个会动前台的动作。工具带回的新图不在同一次唤醒里再触发点击。下一次差分过线，或这句话定稿，才用这张图做决定。声称做完或同一动作来回振荡时，再问一次三字段，这一问本身不点击。
>
> 第七轮（对照代码）：
>
> 34. `NewSession(DefaultConfig())` 的 `AllowPixelClick` 是 false，模式是 `text_primary`。视觉模型发出的 `x,y` 会得到 `pixel x,y disabled for text-primary mode`。每次唤醒在观察之前对 `skydive` 这个 session 调用 `ApplyPerceptionMode`：这次模型能看图就 true，不能就 false。只改 playbook 文本不够，观察走哪条感知路径也由这个模式决定。
> 35. 麦克风是 `useVoiceInput` 里的一次 `getUserMedia`。Skydive 不另开一路。武装期间助手语音的 start 直接返回，不创建第二个 `AudioContext`。解除后助手语音恢复原来的开启路径。
>
> 第八轮（对照代码，改掉第 34 条里「唤醒前自己调用 `ApplyPerceptionMode`」）：
>
> 36. `computer_observe` 自己调用 `cuSession()` 和 `ApplyPerceptionMode(computerUseLLMSupportsVision())`。唤醒前再调一次会被这次覆盖。`computerUseLLMSupportsVision` 先看进程级的 `turnVisionKnown`：上一次助手回合留下的值还在，生产路径没有清它。Skydive 不调用 `setComputerUseTurnVision`，这一轮就用这个已经写下的值；还没写过时才落到 `computerUseVisionFn`。
> 37. `pendingModelImage` 和 `lastModelImage` 也是进程级的，不是按 owner。观察在视觉模式会盖掉它们，文本模式会 `clearComputerUseModelImages`。聊天回合用 `takePendingComputerUseModelImage` 把待发图取走。Skydive 的观察返回后立刻把这两项写回观察前的值，发给本轮模型的图用观察结果的副本。模型调用期间全局槽里不留这张图。
> 38. 差分图只用来判断过不过线。模型看到的是这次 `computer_observe` 存进 session 的那张，`VisionWidth` 记在 `last.Meta` 上。`computer_click` 的像素路径用 `MapVisionClick` 按这个宽高换算。`last` 为空时原样返回 `x,y`，点会偏。观察和点击都包在记下 `globalComputerUse.session` 的那次 `defer` 里，因为观察也会把指针指到 `skydive`。`cuSessionForOwner` 不创建 session，也不改这个指针。
>
> 第九轮（对照代码，收紧第 37、38 条）：
>
> 39. 成功的 `computer_observe`，以及点击、聚焦、滚动等动作，都会 `markComputerUseSessionActive`。它把 `activated` 置真、`activatedOwner` 写成当前调用 owner、`frameEpoch` 加一。Skydive 的工具调用包在 `callWithComputerUseOwner` 里，所以 owner 是 `skydive`。调用前记下 `activated`、`activatedAt`、`activatedOwner`、`frameEpoch`。返回后只有 epoch 仍是这次加一、且 owner 仍是 `skydive` 时才写回。期间别的调用又 mark 过，就不回滚。写回使 `activated` 从真变假时刷新托盘。`computer_focus` 还会写下进程级 `computerUseExplicitFocusTitle`，同样记下再写回。
> 40. `CommitObserve` 存在 session 上的是原始截图。发给视觉模型的是之后 `prepareVisionScreenshot` 产生的 SoM 图，只放进 `pendingModelImage`，长边不超过 1568，`VisionWidth` 对的是这张。不要把 `ScreenshotB64` 发给模型。观察返回时先复制当前 `pendingModelImage`。仅当这个槽仍等于这次写下的值时，才把 `pendingModelImage` 和 `lastModelImage` 写回观察前的内容。已经被 `takePendingComputerUseModelImage` 取走，或换成了别的图，就不动。
>
> 第十轮（对照代码）：
>
> 41. `computer_observe` 在没传 `window` 时，用这个 session 上一次裁剪的标题当 `raiseHint`。前台已经换成别的窗口，`cuRestoreOperatedApp` 会把旧窗口拉回前台。Skydive 的观察必须带上当前前台标题。盯屏要拍现在的窗口，不能把上一次的应用拉回来。说话期间的点击也先做这一次观察，动作收尾的 `cuRefreshForeground` 同样会按旧裁剪去拉窗口。
> 42. 观察成功末尾 `noteComputerUseNamedWindow` 把操作光环画到该窗口（`computerUseHaloID`，再 `presentComputerUseWindowHalo`）。`window` 为空也会落到当前前台。记下光环 id，返回后若仍是这次写下的值就写回并收起光环。人看见的圈是后面那扇小窗，不是这道光环。同一次返回还会 `clearComputerUseExplicitFocus()`，并用 `cuAppendRaisedNote` 清掉 `computerUseRaisedNote`。这两个值也是每次工具调用前记下、返回后写回，不只在 `computer_focus` 里。
>
> 第十一轮（对照代码）：
>
> 43. 别的 owner 的 `computer_observe` 和 `computer_find` 也会进 `computerUseObserve`，空的 `window` 同样把上一次裁剪的窗口拉回前台。武装期间这两样和会动前台的工具一起拒绝。`computer_windows` 只列窗口，`computer_playbook` 和 `computer_done` 仍可用。
> 44. 点击、滚动、输入的收尾 `cuRefreshForeground` 在视觉模式 `setPendingComputerUseModelImage`，文本模式和失败路径 `clearComputerUseModelImages`。图槽的快照包住每一次工具调用，不只是观察。返回后槽里仍是这次写下的图，或这次把它清空了，才写回调用前的值。已经换成第三张就不写回。
> 45. 模型的下一张图就是这次刷新放进 session 的那张（`ApplyRefreshCapture` 或文本模式的 `CommitObserve`），`VisionWidth` 对它。另拍一张而不经过这个刷新，换算仍按上一张。400ms 加在这次刷新抓取之前。等不到更新的画面时，沿用刷新自己的失败结果，不把点击前的图再附一次。
>
> 第十二轮（对照代码，收紧第 41、43 条）：
>
> 46. 传入当前前台标题只在 `CropIsForeground` 为真时跳过拉回。标题为空，或观察到调用时前台已经变了，仍会 `cuRestoreOperatedApp`。Skydive 的观察和点击后的 `cuRefreshForeground` 跳过这段拉回，普通 computer use 仍拉回。跳过之后捕获若返回「不在前台」，这次唤醒结束，不再前置那个窗口。刷新拍当前前台，不把刚点过的窗口拉回来盖住新对话框。
> 47. `cuGuardDisabled` 里先调用 `cuAttemptFinished`（内部 `cuSession()`，会改 `globalComputerUse.session`），再调用 `computerUseLeaseRefusal`（内部 `ensureComputerUseLease`，租约文件不存在就会创建）。武装期间拒绝别的 owner 的判断放在这两步之前。Skydive 自己的调用靠 `computerUseCallOwner()=="skydive"` 放行。没绑 owner 的调用不算 Skydive。
>
> 第十三轮（对照代码，收紧第 46 条）：
>
> 48. 点击、输入、按键、滚动、选择、滚入视图、拖拽在发出动作之前走 `cuRequireSameWindow` 和 `cuReassertOperatedWindow`。两者都进 `cuSameWindow`，前台对不上上次裁剪时调用 `cuRestoreOperatedApp`。只改观察和 `cuRefreshForeground` 的两处拉回，动作仍会把上次观察的窗口拉回来再点。Skydive 在这里不拉回：对不上就返回「前台已变」，refs 按现有失败路径作废。
> 49. 跳过拉回之后，刷新不能再拿 `cuOperatedWindow` 给出的旧标题去拍。`captureComputerUseScreen` 发现该标题不在前台会直接报错，新对话框不会进 session。武装时的刷新裁当前前台。普通 computer use 仍拍刚操作的那扇窗，对不上就拉回。
>
> 第十四轮（对照代码）：
>
> 50. `computerUseSettle` 是进程级的一张刷新图。`takeComputerUseSettle` 先把这张清空，再判断窗口匹不匹配；不匹配也已经丢掉。Skydive 的动作收尾会吃掉聊天回合还没取走的那张，自己留下的那张也会被聊天的下一次刷新拿去用。每次工具调用前记下这张，返回后写回。Skydive 不把这张留在全局槽里。
> 51. `computerUseTrace` 也是进程级的一份（`focused`、`typed`、`observes`）。观察会把 `observes` 加一，聚焦会把 `focused` 置真并清掉 `typed`。这份痕迹决定下一次查找要不要写成搜索经验。调用前记下，返回后写回，不调用 `resetComputerUseExperienceTrace`。
> 52. `cuSameWindow` 失败时 `computerUseRememberExperience` 把 `NoteWindowChanged` 写入 `computer-use-experience/lessons.json`。`ExperiencePrompt` 按应用读这个文件，不按 owner。Skydive 不写这份经验，否则聊天回合会学到「先把那个应用聚焦回来」。观察路径上的经验同样不写。
>
> 第十五轮（对照代码）：
>
> 53. `storeComputerUseLastObserveMetrics` 写下的 `cuLastObserveMetrics` 和最近 16 条 `cuObserveHistory` 是操作者面板的数据，`GetComputerUseLastObserveMetrics` 直接读它。`computer-use:observe` 和 `computer-use:action` 没有 owner。操作者面板、快捷条、就绪条都订阅这两条。Skydive 的观察和动作不调用 `storeComputerUseLastObserveMetrics`，也不 `emitComputerUseEvent`。事件发出去之后再写回指标，面板上已经画上的那次观察不会消失。
> 54. `cropLabels` 是进程级的一份预读。视觉刷新调用 `cuPrefetchCropLabels` 会把 `gen` 加一，聊天回合正在跑的那次 OCR 被丢掉。失败路径的 `cuCancelLabelPrefetch` 会清掉已经读完的行。Skydive 不碰这个槽。要标签时在自己的 session 上读，不把结果放进 `cropLabels`。
>
> 第十六轮（对照代码）：
>
> 55. Windows 的 `windowsInputSimulator` 没有锁。`Click` 是 `SetCursorPos`、按下、睡 15ms、抬起。`typeViaClipboard` 在 `Ctrl+V` 之后还空出约 60ms 才把原剪贴板写回去。守卫只拦住还没进函数的下一次调用。已经在 `Click` 或 `Type` 里的那次不会停，会和 Skydive 的注入交错。Skydive 的鼠标和键盘要和这次调用共用一把锁，等按下/抬起或剪贴板恢复结束再动。macOS 模拟器自带的锁不能当成 Windows 也有。
>
> 第十七轮（对照代码，收紧第 55 条）：
>
> 56. 锁不能在 `Click` 或 `Type` 返回时放开。`cuHandleClick` 在注入之后还要 `cuPostActionSettle`（先睡 80ms，再最多等 300ms）和 `cuFinishAction`。刷新里面仍会 `cuRestoreOperatedApp`。无障碍点击 `cuTrySemanticClick` 不走 `SendInput`，然后同样进入这段收尾。已经进了函数的那次，从注入一直持有这把锁到函数返回。Skydive 等到返回后再观察、再注入。只等到鼠标抬起，这段收尾仍会把窗口拉回来，并拍到 Skydive 刚改过的画面。
>
> 第十八轮（对照代码，收紧第 56 条）：
>
> 57. 已经进了 `computer_observe` 或 `computer_find` 的那次不在点击锁上。它一进 `computerUseObserve` 就可能 `cuRestoreOperatedApp`，然后 YOLO、无障碍和 OCR 还要跑完。脚本 `cuHandleScript` 在同一条 goroutine 里直接调用 `cuHandleClick`。锁从守卫通过后持有到这三个函数返回。同一条 goroutine 再次进入要放行，否则脚本进到点击时把自己卡死。Skydive 也要等到观察和脚本返回，不只是等到点击返回。
>
> 第十九轮（对照代码，收紧第 57 条）：
>
> 58. 再次进入要加计数。内层返回只减一，外层返回才到零。同一条 goroutine 看到锁就直接跳过、内层再用 `defer` 放开，会把脚本还持有的锁放掉。
> 59. 验收驱动和本机桌面环境不进 `cuGuardDisabled`。`acceptanceSendDesktopClick`、`acceptanceSendDesktopKey` 各自 `NewInputSimulator()` 然后点击或按键。`applyDesktopInput` 和 `clickAt` 同样直接注入。工具函数上的锁等不到它们。这两处注入也要拿同一把锁，ctl 和验收的步骤不改。`acceptanceDriving` 为真时 Skydive 不观察、不注入，也不调用 `acceptanceStopCancel`。
>
> 第二十轮（对照代码，收紧第 59 条）：
>
> 60. 锁如果在观察返回后就放开，模型还在算的这段时间里 `applyDesktopInput` 可以先动鼠标。接下来的点击仍用观察时的坐标。一次唤醒从自己的观察持有这把锁，直到那一个动作返回，中间的模型调用也算在内。
> 61. `gui_click` 和 `gui_type` 用另一只 `NewInputSimulator()`，不进 computer use 的守卫。GUI 回放用的是同一只。它们也要拿这把锁。
> 62. 等这把锁时不能拿着 `globalComputerUse.mu`。已经在工具里的那次会在 `markComputerUseSessionActive` 里再锁这把互斥。先等注入锁、再记快照。已经武装的回路每一拍都再看 `acceptanceDriving`，不是只在 `SkydiveArm` 看一次。
>
> 第二十一轮（对照代码，收紧第 60 条）：
>
> 63. 屏幕占用已经有 `desktopScreenInputGate`。`beginChat` 把占用者设成 `chat` 并给 `chatDepth` 加一。`blocksMbot` 直接返回「the screen is in use by a chat computer-use turn」，不等。`ctlComputerStep` 在 `runComputerStep` 之前查它，所以键入、滚动、拖拽、移动都算，不只 `clickAt`。`computer_click` 的 `cuLeaseScreenForInput` 只包住点击那一段，不包观察，也不包模型调用。
> 64. 一次唤醒在观察之前 `beginChat`，这一拍结束时 `endChat`，失败和验收让路也要减。嵌套的点击再加一、再减一。忘了减，机器人会一直被拒绝。机器人已经占着屏幕时 `beginChat` 失败，这一拍不做。
> 65. `handleApp` 里的 `applyDesktopInput` 不查这道门。`gui_click` 也不查。它们发现 `chatDepth > 0` 时返回同一句忙，不把 HTTP 或工具挂到模型返回。注入互斥只包住真正的 `Click` 到函数返回，不包模型调用。
>
> 第二十二轮（对照代码，收紧第 65 条）：
>
> 66. `ctlComputerStep` 只在进 `runComputerStep` 之前查一次 `blocksMbot`。这次检查通过之后，键入、滚动、拖拽、点击不再查。唤醒已经 `beginChat` 的模型调用期间，这个请求仍会注入。注入前要再查一次；忙就返回现有的那句，不发 `SendInput`。`applyDesktopInput` 和 `gui_click` 也是在注入前查，不是只在函数入口查。
> 67. 模型返回后、真正点击前再读一次 `acceptanceDriving`。这期间验收已经开始的话，这一拍 `endChat` 并且不点击。入口处的那一次检查盖不住这段模型调用。

## 按钮

放在 `SidebarNavRail.tsx` 里 MBot 按钮的下一个兄弟节点，不包在 `botAllowed` 里。几何和 MBot 相同：竖排、32px 线稿、12px/600 的标签，字是 Skydive。图标是圆角屏幕加一耳声波，笔画用 `--theme-primary`。

MBot 的高亮是「这一页开着」（`aria-current`）。Skydive 的按下是「回路在跑」（`aria-pressed`），不改 `navTab`。开着时图标右上 8px 圆点，颜色仍是主题蓝。窄轨 64px 时标签不换行。

| 状态 | 按钮 | 读屏 |
| --- | --- | --- |
| 关 | 线稿，无圆点 | Skydive，未开启。按下后听你说话并操作前台窗口 |
| 开启中 | `aria-busy`，不再响应点击 | 正在打开麦克风 |
| 开 | 行底用现有选中色，加圆点 | Skydive 已开启。再按一次停止 |
| 正在操作 | 仍是按下态 | 正在操作前台窗口。再按一次停止 |

悬停，关着时：「按下后，边说边操作当前窗口。再按一次停止。」开着时：「正在听，并看着前台窗口。再按一次停止。」

第一次按下先问一句，记在前端，之后不再问：

> 开启后会使用麦克风；你说话或前台窗口变化时，Skydive 会读取当前前台画面和窗口文本并发送给你配置的模型服务，然后操作这个窗口。密码和付款不会代填。再按一次 Skydive 即停止。

设置里 computer use 关着、助手语音正在听，或试一次前台裁剪失败：按钮保持关闭，用现有 toast 说明原因。`ReadLease` 看到别的进程持有租约时同样保持关闭。麦克风是否开着看 `useVoiceInput` 发出的「正在听」标志，不看宠物的 mic-busy。武装之后只有这一路 `getUserMedia`；助手语音再按开始也不另开设备。解除后那条开始路径恢复。

## 会话

武装标记是进程级的。computer use 的 owner 固定是 `skydive`，只通过 `callWithComputerUseOwner` 绑在 Skydive 这条 goroutine 上。工具处理停在这条 goroutine 上，不另起 goroutine 去调 `cuSession`。不调用 `setComputerUseOwner`。每次工具调用前记下 `globalComputerUse.session`，用 `defer` 写回。它不是助手会话号：`normalizeAIAssistantSessionUserID("skydive")` 会直接拒绝。轨道把当时的 `getActiveSessionKey()` 传给 `SkydiveArm`，中途换标签不改这个键。没传时，气泡的 `session_key` 用 `desktop-user`，只做显示。前台窗口和 observe 时的裁剪对不上时，现有逻辑作废 `eN`，这一条不改。

开着时，别的 owner 上会移动指针、输入、前置窗口或重新观察的工具直接拒绝，包括 `computer_click`、`computer_type`、`computer_key`、`computer_scroll`、`computer_select`、`computer_scroll_into_view`、`computer_drag`、`computer_focus`、`computer_script`、`computer_observe`、`computer_find`。后两个会把上一次裁剪的窗口拉回前台。说明桌面正在 Skydive。`computer_windows`、`computer_playbook`、`computer_done` 仍可用。拒绝写在 `cuGuardDisabled` 的最前面，早于 `cuAttemptFinished` 和 `computerUseLeaseRefusal`。否则拒绝本身会改掉 `globalComputerUse.session`，并在租约文件不存在时把它创建出来。`computerUseCallOwner()` 是 `skydive` 的调用放行，没绑 owner 的调用不放行。解除后这些工具恢复，不需要 `ComputerUseReset`。

再按一次、`ComputerUsePause`、`ComputerUseStop`、进程退出，都解除武装，并取消 Skydive 自己的 loop context。不调用 `CancelAIAssistantSession`，也不调用 `CancelAIAssistantSessionForSession`。已经进了函数的那一次会做完，还没进函数的下一次发不出来。这把共享锁从守卫通过后持有到点击、观察、查找或脚本返回。再次进入要加计数，内层返回只减一。验收的 `acceptanceSendDesktopClick`、本机桌面的 `applyDesktopInput`、`gui_click` 和 `gui_type` 也拿这把锁。一次唤醒在观察之前 `beginChat`，结束时 `endChat`。等模型的时候占用者仍是 `chat`，机器人的 ctl 得到现有的忙句子，不挂起。`applyDesktopInput`、`gui_click` 和已经进了 `runComputerStep` 的 ctl 步骤在注入前再查一次占用，忙则返回现有的句子。注入互斥不包模型调用。等这把互斥时不拿 `globalComputerUse.mu`。模型返回后若 `acceptanceDriving` 已为真，这一拍 `endChat` 并且不点击。工具处理器会把全局 sticky 标成 `skydive`。每次调用前记下 `activated`、`activatedAt`、`activatedOwner`、`frameEpoch`，返回后按第九轮的条件写回，不在这里调用 `clearComputerUseSessionActive`。每次工具调用前还记下 `computerUseExplicitFocusTitle`、`computerUseRaisedNote`、`computerUseHaloID`、`computerUseSettle` 和 `computerUseTrace`，返回后写回；光环 id 被这次改过就收起光环。Skydive 不调用 `computerUseRememberExperience`，也不调用 `resetComputerUseExperienceTrace`。不调用 `storeComputerUseLastObserveMetrics`，不发 `computer-use:observe` 和 `computer-use:action`。不调用 `cuPrefetchCropLabels` 和 `cuCancelLabelPrefetch`。Skydive 的观察、动作前的 `cuSameWindow`、点击后刷新都跳过 `cuRestoreOperatedApp`。前台对不上上次裁剪时，动作失败返回，不把那扇窗拉回来再点。刷新裁当前前台，不用旧标题。结束时只 `releaseComputerUseSessionForOwner("skydive")`，写回之后这个标记通常已经不是 `skydive`，所以不会清掉别人的 sticky。这个 session 若已暂停或已停止，就留着，不调用 `resetComputerUseSessionForOwner`，也不调用 `Resume`。按钮解除时它既没暂停也没停止，才忘掉它。再次武装先看每一个 session 的 `ControlState`：有暂停就拒绝，等操作者 `ComputerUseResume`；有停止就拒绝，等 `ComputerUseReset`。不新造一个未暂停的 session 来绕过。通过这道检查、并且复用留下的 `skydive` session 时，先 `ResetSteps`、`ClearInputDenied`、`ClearWindowHung`，不调用 `ResetControl`。监视每拍读一次租约：持有者换成别的进程，或本进程的 `Lease.Lost` 为真，就解除，不再开新一轮。不取消验收驱动，不调用 `acceptanceStopCancel`。一次唤醒或一句定稿结束只检查步数是否耗尽，不重置步数；再次武装复用留下的 `skydive` session 时才调用 `ResetSteps`。默认 40 步用尽、窗口无响应或输入被拒时，停 Skydive 并 toast，不重置其它标签；这些状态留在 session 上，等下一次允许的武装再清。空闲回收不能忘掉仍暂停或仍停止的 session。

`computer_script` 在脚本期间不逐动作截屏，只在最后取一次裁剪。武装期间拒绝它。普通 computer use 仍可使用。

## 步骤

后一步依赖前一步。不要并行做「边说边点」和「盯屏叫醒」。

**1. 开关外壳，不叫模型**

前端按钮加上面的状态。后端 `SkydiveArm` / `SkydiveDisarm` 只翻武装标记。宠物 mic-busy 只跟着动画走，不作为占用记录。不领取、不释放进程租约。完成标准：操作进行中再按一次能停，且当前助手会话和编程任务还在；停完普通 computer use 不用 Reset。

**2. 前台差分，仍不叫模型**

只裁前台窗口，降采样后算变化像素比例。抓这张裁剪不调用 `cuSession`。第一版阈值：变化约 3%、间隔至少 0.6s 才记一次「醒了」；正在操作时收到约 1.2%、120ms。这些数来自 MiniSkydive 的 `config.toml`，是起点，不是接口。差分不过线，模型调用次数为零。`WaitForStable` 不参与。

**3. 画面变化叫醒一轮**

只有差分过线才由宿主直接开一轮，不经过聊天发送，也不经过意图分类。这一轮调用现有的 `computer_observe`，并跳过里面的 `cuRestoreOperatedApp`。随后的点击也跳过 `cuSameWindow` 里的拉回：前台已经变了就失败返回，不把上次观察的窗口拉回来再点。只改观察那一处不够。跳过拉回之后，捕获说窗口不在前台，这次唤醒就结束。不在观察之外调用 `ApplyPerceptionMode` 或 `setComputerUseTurnVision`。观察按已经写下的 `turnVision` 决定看图还是走文本；还没写过时用 `computerUseVisionFn`。模型就是当前助手的这个模型，不另配。提示附在现有 playbook 后面，不替换它：这一轮最多一个会动前台的动作；跟按下时那句话无关就不动。发给模型的图是 `pendingModelImage` 里那张 SoM 图的副本，像素尺寸等于这次的 `VisionWidth`，不是差分图，也不是 session 上的 `ScreenshotB64`。观察和点击返回后都按第十一轮的条件写回 `pendingModelImage` 和 `lastModelImage`：点击收尾会再次写入或清空这两个槽。视觉模型的 `x,y` 交给 `computer_click`，由它按 `VisionWidth` 换算。文本模型按 `ref` 点。工具带回的新图留到下一次差分或这句话定稿再用，不在同一次唤醒里接着点。气泡先发 `ai-assistant-foreground-round-started`，再发 token。观察和点击都在记下 `globalComputerUse.session` 的 `defer` 里。完成标准：一次变化最多一轮、最多一次点击，前台窗口没有被拉回上一个应用，操作光环不留在那个窗口上，无关变化没有点击，当前聊天的 computer use sticky 不变，`globalComputerUse.session` 仍指向唤醒前的那个 session，两个全局图槽也是唤醒前的内容。

**4. 话没说完只做可逆准备**

仅在武装时，端点到达之前每 250ms 把当前这段已经录到的 PCM 送一次现有 `Transcribe`。上一次没回来就不发下一次。文本没有长于上一次已经执行过的 partial，就不再准备。同一时刻最多一次模型调用；更新的 partial 替换正在飞的那次，不排队。模型发出一个白名单动作，宿主再交给现有工具处理器，不经过聊天发送，也不自己挑坐标。点击或聚焦之前，先对当前前台做一次带 `window` 的 `computer_observe`，避免收尾把旧窗口拉回来。这次观察不算那一个白名单动作。助手面板原来的「端点到了再识别」不改。

说话期间只允许聚焦、滚动、以及点已经出现在当前裁剪里的目标（文本模型是 ref，视觉模型是这张图上的 x,y）。一句话最多 5 次。`computer_type`、`computer_key`、发送、删除、付款等这句定稿。定稿如果不再包含刚才那个准备，取消还没发出的那一次。这些调用走现有工具处理器，因此付款、密码、安全窗口和过期 ref 的拒绝都还在，不只是 `Policy`。完成标准：说话期间 `computer_type` 和 `computer_key` 被拒绝，第 6 次准备被拒绝。

**5. 给人看的圈，和给模型的落点**

SoM 编号框只发给模型。按下之前在目标上画一个圈，人能看见，这一下本身不是点击。圈是一扇小的置顶窗口，不接入主窗口的圆角重算。这扇窗若用 `SetWindowRgn` 挖空，必须带 `WS_EX_LAYERED`，否则挖空会被合成成黑块。差分和给模型的裁剪抓取前先藏起这个圈，抓完再画。`nativeScreenshot` 的桌面 `BitBlt` 会把置顶窗口拍进去。

下一步那张图是 `cuRefreshForeground` 放进 session 的刷新图，上面标出指针真正落下的位置。`VisionWidth` 对这张图。这次刷新也跳过拉回，并且不拿旧标题去拍：那个标题不在前台时捕获会报错，新对话框进不了 session。武装时直接裁当前前台。不另附一张没经过 `ApplyRefreshCapture` 的截图。`WaitForIdle` 仍约 80ms。400ms 只加在 Skydive 这次刷新抓取之前，不加进所有 computer use 共用的 `cuPostActionSettle`。等不到更新的画面时，沿用刷新的失败结果，不把点击前的图再附一次。

**6. 核对，和这一轮的图**

新图留给下一次决定。只有模型声称做完，或同一动作来回振荡，才再问一次。这一问不点击。C1 起问法固定为纯 JSON `{"done":bool,"continue":bool,"next":"...","escalate":false,"say":"..."}`，解析容忍 fenced block 与宽松布尔（bool/0-1/是-否），并保留旧三字段自然语言的兼容判定；解析失败的按未完成、不解除处理，不自动重问。有 Cua Driver 时，窗口是否存在仍可另走 `computer_verify`，不拿它代替核对。

这一轮的裁剪按时间留在内存里，解除时丢掉，不进知识库，不写长期屏幕档案。助手要说的短句走底部一条字幕，不新开卡片。

## 不做什么

不把点击改成整屏像素代理。不做 128K 只追加的前缀缓存，上下文里继续只留最近几张图。不在慢路径加 shell。不做 Metal 墨迹。按钮关掉之后不录屏。不改 `corelib/desktop` 的 ctl，也不改 MBot 本机那条 `Act`。

## 验收

每步先有测试再接线。

- 武装、解除、解除后不用 `ComputerUseReset`。解除不调用 `releaseComputerUseLease`，不调用 `CancelAIAssistantSession`、`CancelAIAssistantSessionForSession`，也不调用 `acceptanceStopCancel`。解除之后，按下时那个助手会话上的编程任务还在。`normalizeAIAssistantSessionUserID("skydive")` 保持失败，计划不依赖它成功。
- 别的 owner 已经进了点击、输入、观察、查找或脚本时，Skydive 的观察和注入等到该函数返回。脚本再进入点击不会把外层锁放掉。
- 一次唤醒在观察之前 `beginChat`，结束、失败或验收让路时 `chatDepth` 回到进入前的值。已经通过门口检查的 `runComputerStep`、`applyDesktopInput` 和 `gui_click` 在注入前再查一次，忙则返回「the screen is in use by a chat computer-use turn」，并且不发 `SendInput`。模型返回后 `acceptanceDriving` 为真时不点击。Skydive 不调用 `acceptanceStopCancel`。
- 一次屏幕唤醒返回后，`activated`、`activatedOwner`、`frameEpoch` 与调用前相同，除非期间别的 owner 又 mark 过。`computerUseExplicitFocusTitle`、`computerUseRaisedNote`、`computerUseHaloID` 写回，操作光环收起。观察传入的 `window` 是当前前台标题，前台应用不被换成上一次裁剪的那个。`releaseComputerUseSessionForOwner("skydive")` 在标记属于别的 owner 时不把它清掉。
- 唤醒发出的第一个助手事件是 `ai-assistant-foreground-round-started`。
- 别的 owner 的 `computer_focus`、`computer_scroll_into_view`、`computer_observe`、`computer_find` 在武装期间被拒绝，而且这次拒绝不创建租约文件，也不改 `globalComputerUse.session`。`computer_windows` 和 `computer_done` 仍可用。
- Skydive 的观察、`cuSameWindow` 和点击后刷新在前台对不上时都不调用 `cuRestoreOperatedApp`。动作返回前台已变，不把上次的窗口拉回来再点。刷新进 session 的是当前前台，不是旧标题那一次失败捕获。
- 一次 Skydive 工具调用返回后，`computerUseSettle` 和 `computerUseTrace` 与调用前相同。`computer-use-experience/lessons.json` 没有新增 `NoteWindowChanged`。`cuLastObserveMetrics` 和 `cuObserveHistory` 不变。`cropLabels` 的 `gen` 不变。这次调用不发 `computer-use:observe` 和 `computer-use:action`。
- 预检调用 `ReadLease` 之后，租约文件仍不存在时不会被创建。
- 差分不过线不叫模型。`Lease.Lost` 或 `ComputerUsePause` 之后不再开新一轮。
- partial 不能 `computer_type`、不能 `computer_key`，第 6 次准备被拒绝。同一段文字不重复准备。定稿改口后，未发出的准备不发出。
- 武装期间 `computer_script` 被拒绝。
- 刷新图的时间晚于点击，并且就是 session 上 `ApplyRefreshCapture` 记下的那张。等不到 400ms 时结果是刷新失败，不是旧图，也不是另一张未入库的截图。抓取时圈不在图里；圈的出现不使差分过线。
- `skydive` session 步数用尽、窗口无响应或输入被拒时只停 Skydive，其它 owner 的 session 仍能 `computer_click`。下一次武装在确认没有暂停、没有停止之后调用 `ResetSteps`、`ClearInputDenied`、`ClearWindowHung`，暂停标志还在。`ResetControl` 不被调用。
- 一次屏幕唤醒里第二个会动前台的工具被拒绝。核对那一问不产生点击。
- Skydive 不调用 `setComputerUseTurnVision`。发给这一轮模型的图像素尺寸等于 `VisionWidth`，不是 `ScreenshotB64`。观察返回后，只有槽里仍是这次写下的图时才写回 `pendingModelImage` 和 `lastModelImage`。没有这次观察时，`MapVisionClick` 不换算，`x,y` 不被当成已经对齐的落点。文本模式仍拒绝像素点击。
- 武装期间助手语音的开始不调用 `getUserMedia`。解除之后可以再开。
- 一次 Skydive 工具调用返回后，`globalComputerUse.session` 与调用前是同一个指针。`GetComputerUseStatus` 的步数不是 Skydive 这一轮的。
- 唯一的 session 是已暂停的 `skydive` 时，解除不删它。再次 `SkydiveArm` 失败，这个 session 仍暂停。有任一 session 已停止时同样失败，直到 `ComputerUseReset`。空闲回收之后，已暂停的 session 还在。
- 解除之后这一轮裁剪不在内存里，磁盘上也没有新的截图目录。

前端用现有的 `SidebarNavRail` 测试锁住：按下是 `aria-pressed`，不是 `aria-current`。

## 只从 MiniSkydive 取这些

| 来源 | 取什么 |
| --- | --- |
| `prompts.py` 的 `partial_speech` | 说话期间的白名单和禁令。不搬整段 system prompt |
| `config.toml` 的 `early_action_max_per_utterance = 5`、`watch_min_change_ratio = 0.03`、`watch_min_interval_s = 0.6`，动作中 `0.012` / `0.12s` | 第一版阈值 |
| 动作后换新帧，最多再等 400ms | 补在现有 80ms `WaitForIdle` 之后的时间断言 |
| `test_streaming_partial_asr.py`、`test_proactive_watch.py`、`test_post_action_fresh_frame.py` | 上面三条验收的合同 |

`memory.py` 的 KV 窗口、慢路径 `run_bash`、Metal 墨迹、Quartz 点击器都不参考。


## v5 评审决策与实现同步（2026-12-19）

v5 评审的未确认项全部按推荐默认实现，代码、测试与本节对齐：

| 编号 | 决策 | 实现要点 |
| --- | --- | --- |
| D1 | diff 唤醒需要新鲜用户语音（TTL 60s，partial/定稿刷新计时） | `skydiveVoiceTTL = 60s`；`SkydiveHearPartial` 与 `SkydiveFinishUtterance` 写 `utterance/utteranceAt`；无新鲜语音时 diff 只观察不调模型、不动作，状态 `reason` 不置为错误 |
| D2 | 早动作立即执行 + 代次校验，删除定稿 pending 重放 | `SkydiveFinishUtterance` 取消在飞 actor/partial、清空 partial 队列、重置句级预算与 `partialLastActed`，不重放取消掉的那一次动作（迁移 `TestSkydiveFinishDropsAContradictedPartial`）；模型返回后、拿到注入锁后都校验 `epoch/actorGen/observeGen` |
| D3 | 三字段核对改为普通文本补全并消费结果 | `skydiveAskCheck` 用本次 actor ctx 调 `skydiveAskTextModel`（15s 超时、`skydiveUntrustedObserve` 包裹，partial 抢占或解除可取消）；返回后校验 `armed/actorGen/observeGen`，过期结果不消费；`skydiveConsumeCheck` 发 `ai-assistant-token` 气泡“Skydive 核对：…”，`skydiveCheckSaysStop` 判定完成时 toast 并以 `reason=done` 解除；不点击 |
| D4 | diff 唤醒禁止 type/key，仅语音驱动允许 | `skydiveToolAllowedForSource`：wake 允许 click/scroll/focus/drag/select/scroll_into_view，禁 type/key；partial 只允许 focus/scroll/click；voice/空来源允许全部交互工具；未知工具显式拒绝并以 `reason=whitelist_denied` 记录 |
| D5 | 截图/前台文本上传范围、同意文案、禁止窗口不观察 | 同意文案明确“前台画面和窗口文本会发送给你配置的模型服务”；`skydiveForegroundBlocked`/`skydiveObserveForWake` 对 `computeruse.TitleBlocked` 安全窗口不观察并以 `reason=security_window` 记录；`SkydiveArm` 探针遇安全窗口拒绝；解除时清空 utterance、帧缓存、partial 队列且不落盘 |

### 状态与提交闸门（PR-1/PR-4）

- 状态结构固定 `{seq, armed, phase, reason, pending_wake, session_key}`；`SkydiveStatus`/`SkydiveArm`/`SkydiveDisarm`/`SkydiveMicFailed` 返回同一结构并发出 `skydive:status` 事件。`reason` 覆盖 `disarmed`、`paused`、`stopped`、`lease_lost`、`steps_exhausted`、`window_hung`、`input_denied`、`mic_failed`、`chat_busy`、`backoff`、`whitelist_denied`、`stale_observe`、`partial_budget`、`no_voice`、`done`、`security_window`、`escalated`、`repeat_failed`。
- 单决策者：`skydiveActorMu` 串行 observe→model→commit；partial 到达时 `SkydiveHearPartial` 立即返回、更新代次并在锁内 `skydiveCancelActorLocked` 抢占旧 wake/旧 partial（`actorGen++` + 取消 actor ctx）。wake 单飞 worker + `pendingWake` 合并；partial 活跃时 wake 只置 `pending_wake`，句尾或 partial 队列清空且语音仍新鲜、非退避且屏幕空闲时补跑一次；`skydiveClaimPendingWake`、`SkydiveFinishUtterance` 与 partial worker 都在 `skydiveRT.mu` 内原子认领 `pending_wake`（置 `wakeRunning`），同一请求不会被两个 worker 重复拉起。进入 observe 前先拿 `skydiveActorMu` 再经 `beginSkydiveChat` 获取屏幕：另一轮 chat computer use 或 MBot 占屏都记 `reason=chat_busy` + `pending_wake`，不嵌套、不忙等；观察期间到达的 partial 让位给下一拍，不花旧观察的模型调用。
- 提交闸门：`skydiveCommitAction` 先做来源白名单/单动作/重复检查，再等 `skydiveInject`，在锁内重查 armed、epoch、actorGen、observeGen、partial 预算、退避、屏幕占用、租约与 `acceptanceDriving`；`inFlightTools` 从 dispatch 前到 `restoreSnap` 后计数。模型/等锁阶段解除立即 release+forget；工具阶段解除 deferred release，重武装后旧 epoch 的 cleanup 不生效。提交成功才写入 `lastAction`、预算、`noVoiceActions`、`observeGen++` 与 `markActing`；中途被解除的工具不算进新一轮状态与 reason。
- 阈值：模型超时 wake 45s / partial 15s；模型错误从第 3 次起进入退避 30s→60s→120s→上限 5min，连续 6 次 toast“模型连续失败，Skydive 已关闭。”并以 `reason=backoff` 解除；连续 5 次无新鲜语音的成功移动动作 toast“长时间没有新的语音，Skydive 已关闭。”并以 `reason=no_voice` 解除；`SkydiveArm` 预检 ASR 与模型配置，预检失败不改写已武装状态；武装与解除清空 `actingUntil` 窗口。
- 语音新鲜度与安全：`skydivePartialMax=5` 为句级预算，句尾重置；`SkydiveHearPartial` 在预算用尽时仍刷新 `utteranceAt` 但不调模型并记 `partial_budget`；观察文本使用 `skydiveUntrustedObserve` 的 `<untrusted-observe>` 不可信分区；`actingUntil` 使用 `atomic.Int64`，`landing`/`circle` 使用锁与位图缓存。

### 语音闭环与等待（PR-2/PR-3）

- 前端 `skydiveMicrophone.ts`：`openSkydiveMicrophone(8s)` 超时拒绝“麦克风没有响应，Skydive 已关闭”，晚到的流会被停止；无 `mediaDevices` 宿主返回 noop 句柄。
- `skydivePartialClock.ts`：缓冲上限 20s（保留最近片段）；VAD RMS 阈值 0.015、静音 800ms 触发句尾：整句转写→`finish(finalText)`→清缓冲/重置语音状态→继续监听；普通 250ms 部分转写仍单飞；WAV 头写实际 `audio.sampleRate`（`startSkydivePartialCapture` 用真实 `AudioContext.sampleRate`），`track.onended` 走 onFatal 自动解除；`end/cancel` 清缓冲，`cancel` 不调用 `finish`；错误全部被捕获，捕获层忽略 `skydive is off`。
- 后端 `skydiveWaitFreshFrame`：按帧完成时间戳（`skydiveRememberFrame`）与动作时间（`skydivePreviewClick`/`cuFinishAction`/`skydiveMarkActionTime`）比较，命中即返回不固定睡，超时 400ms 返回失败；`cuRefreshForeground` 在 `fresh=false` 时清空旧模型图并返回 refresh failed；`observeGen` 只在提交成功后递增，`skydiveApplyRefresh` 不再 bump。
- 删除死代码 `skydiveStagePartial/skydiveTakePartial/skydivePartialBusy/skydivePartialBeginTranscribe/skydivePartialEndTranscribe`；旧注释“可同时运行”迁移为观察代次/单决策者说明；`TestSkydiveObserveFlagStaysOnTheGoroutineThatObserved` 保留 per-goroutine 观察代次语义。
- 前端 `useVoiceInput.ts` 导出 `voiceInputBusy()`（starting / listening / holdRecording）；`SkydiveRailButton.tsx` 状态 reducer 只接受更大 `seq`，`EventsOn('skydive:status')` 在 StrictMode 下只保留一个订阅并在 cleanup 取消，捕获 effect 只依赖 active 布尔（on→acting 不重启采集），开启前检查 `IsASRReady`，麦克风致命错误调用 `SkydiveMicFailed`。
- 测试：Go 新增 `guiapp/skydive_v5_test.go` 覆盖状态契约与 seq 事件、陈旧 actor/observe 代次拒绝、来源白名单、安全窗口不观察、三字段文本消费与不点击、句级 5 次预算连续 6 句、模型退避与 6 次熔断、无语音 5 次解除、最新 utterance 与不可信观察、diff 需新鲜语音、fresh-frame 命中/超时、刷新超时清旧图、模型阶段立即释放、工具阶段 deferred release 与旧 cleanup 失效、MBot 与普通 chat 占屏不忙等及释放后 pending_wake 补跑、pending_wake 原子认领只消费一次、句尾补跑 pending_wake、过期三字段核对不解除新语音会话、preflight 拒绝、解除清空状态；前端新增 `skydiveStatus.test.ts`、`skydivePartialClock.v5.test.ts`、`skydiveRailButton.test.tsx` 并扩展 `skydiveMicrophone.test.tsx`。


## 第 6/7 版实施同步（PR-1..PR-11）

按 `docs/skydive-review-improvement-plan-zh.md` 第 7 版实施 Phase A–C（PR-1..PR-11；Phase D 与 C4b 未做）。以下为对既有合同的扩展与同步，实现与 `guiapp/skydive_v6_test.go` 对齐：

- **核对（C1）**：`skydiveCheckPrompt` 只教纯 JSON `{"done":bool,"continue":bool,"next":"...","escalate":false,"say":"..."}`；`parseSkydiveCheck` 容忍 fenced、宽松布尔与「是/否」；非 JSON 走旧自然语言兼容（`skydiveCheckSaysStop`），无法识别时按未完成、不解除并记录一次诊断。气泡文案仍为 `Skydive 核对：<say>`（`say` 经 `skydiveParseSay` 清洗/限 40 字）；`done` 或显式 `continue:false` 时 toast 并以 `reason=done` 解除；核对失败与主模型共用失败计数与退避。
- **escalate（C2）**：wake/voice（以及核对 JSON 的 `escalate:true`）可返回 `{"tool":"escalate","reason":"...","say":"..."}`；partial 不允许，仍走 `whitelist_denied`。处理顺序固定为：先以 `reason=escalated` 解除 Skydive（取消 actor、清 `pendingWake`、隐藏圆窗、释放屏幕与麦克风），再异步经 `SendAIAssistantMessage`（`HostAuthored:true`，`ProjectPath=projectPathFromSessionOwnerID(sessionKey)`）发送「Skydive 需要你接手：<reason>」+ 当前前台标题 + 最近动作摘要；每句一次，reason 经 `redactCredentialText` 脱敏，永不点击。
- **状态合同扩展（C4a）**：固定六键 `{seq, armed, phase, reason, pending_wake, session_key}` 不变，新增可选键 `paused_until`（Unix 秒，0 = 未暂停）。`reason` 枚举新增 `escalated`、`repeat_failed`。前端 `skydiveStatus.ts` 对缺省字段兼容。
- **有界决策记忆（B3）**：内存保留最近 6 步结构化摘要（source、工具名、参数键名、`text` 长度、成功/失败状态、diffRatio；不保存工具输出原文，因为输出可能携带窗口标题/元素标签等屏幕文本；也不含 `args` 原文或 `computer_type` 文本），Arm/Disarm 清空；wake/voice/partial 提示追加「最近几步」块（≤360 rune）。同一动作签名连续失败 2 次后提交闸门以 `reason=repeat_failed` 拒绝。
- **诊断环（C3）**：`App.SkydiveDiagnostics()` 返回内存快照（64 条上界、并发安全、Arm/Disarm 不清空）；字段仅 `ts/source/phase/reason/diff_ratio/model_ms/image_included/image_dropped_reason/tool/arg_keys/text_len/arg_hash/result_ok/partial_text_len/check_verdict`，另含 diff 可选 `changed_rect`（`x,y,w,h` 坐标串）与 escalate 发送失败条目（`phase=escalate, reason=send_error`）；不存截图、屏幕文本、输入文本与 `args` 原文，含 `text` 的参数不参与哈希。默认不落盘，仅当 `MACLAW_SKYDIVE_DIAG_DIR` 设置时追加 JSONL。
- **停语与软暂停（C4a）**：整句停语（`停/停止/别动了/别动/停下/停一下/stop`）与取消标注（`取消/清除标注/取消标注/清除标记`）前后端同表，整句匹配（规范化 key ≤6 字符，不做包含匹配）零模型直接处理：停语立即解除并取消 actor/pendingWake/在飞语音；取消语清空落点与圆窗、取消在飞决策但保持武装与麦克风。`SkydivePause(seconds)` 保持 armed/麦克风/阶段枚举不变，丢弃而非排队 partial/diff（不刷新 `utteranceAt`、清 `pendingWake` 与 partial 缓冲），暂停期间停语/取消语仍生效；`SkydiveResume()` 不补跑暂停期间事件。动作可读 caption 与核对气泡经 `ai-assistant-token`（`request_id` 前缀 `skydive-`）在 rail 面板字幕行展示。
- **回滚开关**：`MACLAW_SKYDIVE_VOICE=off`（关闭句尾 voice 决策）、`MACLAW_SKYDIVE_PARTIAL_FULL=1`（partial 整段转写）、`MACLAW_SKYDIVE_DIFF=legacy`（回到 B1 前 32×32 严格不等差分、无掩码/阈值抬高）、`MACLAW_SKYDIVE_DIAG_DIR`（显式开启 JSONL 诊断落盘，默认关闭）。

### 第 7 版查缺补漏同步（2026-12-19）

对照改进计划逐项核对后的补齐：
- **C1 核对 prompt**：`skydiveAskCheck` 在 JSON 核对指令后追加与 wake/voice/partial 同一份「最近几步」结构化摘要（`skydiveRecentBeatsPrompt()`），不引入屏幕文本或输入原文；`TestSkydiveCheckPromptCarriesRecentBeats` 固定。
- **C2 escalate 失败**：发送失败不再静默：写一条 `phase=escalate, reason=send_error` 诊断并 toast「Skydive：没能把问题交给助手。」，不自动重试；`TestSkydiveEscalateSendFailureToastsWithoutRetry` 固定。
- **B1/B3 changed-rect**：差分结果的 `changed/changedRatio` 写回刚采集的帧元数据（`skydiveRT.frames` 环兼作 B3 最近帧来源）；diff 诊断条目带可选 `changed_rect`（`x,y,w,h` 坐标串），B3 beat 记录同步 `ChangedRect`；`TestSkydiveLoopRecordsChangedRectInFrameMetadataAndDiag` 固定。
- **B2 滑窗退化与长句**：超过窗口的实时 partial 按计划退化为只显示当前窗口文本（不做前缀合并），只影响 `hear`/字幕；句尾 `finalizeEndpoint` 仍对整段缓冲转写并 `finish`；`TestSkydiveTranscribePCMMatchesWAVAndDropsStaleReq` 增加推理中被新请求覆盖的旧结果丢弃断言，前端 v6 用例固定 >10s 长句整段定稿与短句一致路径。
- **C4a 取消标注/停语**：新增 Go 用例固定「取消/清除标注」清空落点与圆窗、保持武装且不调模型；前端捕获层新增句尾停语用例（静音端点转写为「停」时直接解除且不调 `SkydiveFinishUtterance`）。停语/取消语在 rail 层由捕获层拦截（rail 单测 mock 了整段采集），语义覆盖落在 `skydivePartialClock.v6.test.ts` 与 `skydive_v6_test.go`。
- **A5/B3 最近帧读取**：`App.SkydiveDiagnostics()` 增加只读 `latest_frame`（`source/at/changed_ratio/changed_rect/frame_count`，不含像素），使 `skydiveRT.frames` 环在生产代码中正式被读取；新增 `TestSkydiveDiagnosticsExposesLatestFrameMetadataWithoutPixels`。
- **A4 partial 动作字幕**：partial worker 提交成功且观测非空时也发 `ai-assistant-token` 字幕（`request_id` 复用当前 `skydive-` 轮次或生成 `skydive-partial-*`），`TestSkydivePartialActionEmitsCaptionToken` 固定。
- **C4a 暂停期间短语**：新增 `TestSkydivePauseStillHonorsStopAndCancelPhrases` 固定暂停中「停止」仍立即解除、「取消」仍清圆窗并保持暂停与武装；前端 `skydiveStatus.test.ts` 增加可选 `paused_until` 载荷兼容用例。

### 第 7 版查缺补漏同步（第二轮）

- **B3 结果摘要隐私**：`skydiveBeatRecord` 不再保存工具输出原文（窗口标题/元素标签可能出现在首行之后或成功文本里），只保留成功/失败状态；提示词、诊断与 `skydiveEscalationText` 都不会带入该文本。`TestSkydiveRecentBeatsExcludeRawScreenText` 与 `TestSkydiveRecentBeatsExcludeTypedText` 改为让工具输出本身含敏感串并断言不泄漏。
- **A4 say 提示**：wake/partial 提示词补齐 `say` 字段与 40 字说明，与 voice 提示和 `skydiveParseAction`/`skydiveParseSay` 对齐；`TestSkydiveCaptionIsReadableAndClampsSay` 增加三类提示词均包含 `say` 的断言。
- **reason 文档同步**：状态 `reason` 清单补上实现已有的 `escalated` 与 `repeat_failed`。

### 第 7 版查缺补漏同步（第三轮）

- **A1 定稿 voice 与旧 partial worker 竞态**：voice worker 不再用 `partialWorker` 布尔值判定抢占，而是与定稿瞬间的 `partialGen` 快照 `voicePartialGen` 比较；旧句被取消后尚在收尾的 partial worker 不会让本句定稿语音静默退出，新 partial 到达（`partialGen` 变化或 `partialHas` 为真）仍会抢占。`TestSkydiveVoiceStartsWhileOldPartialWorkerUnwinds` 固定该行为。

### 第 7 版查缺补漏同步（第四轮）

- **A3/C1 连续失败计数**：`skydiveAskCheck` 的模型调用成功后（且结果仍属当前 `armed/actorGen/observeGen`）调用 `skydiveRecordModelSuccess()` 清零 `modelFailures`/退避与 `reason=backoff`，使核对与主模型共用同一「连续失败」阈值语义；过期核对结果仍不触碰新状态。`TestSkydiveCheckSuccessResetsConsecutiveFailures` 固定「失败→成功清零→再失败两次不进第三次退避」。

### 第 7 版查缺补漏同步（第五轮）

- **C2 交接摘要**：`skydiveEscalate` 原先在 `skydiveDisarmWithReason` 之后才调用 `skydiveEscalationText`，而解除会执行 `skydiveResetMemoryLocked()` 清空 `recentBeats`，使计划要求的「最近动作摘要」恒为空。现改为解除前先生成交接文本（含当前前台标题与最近动作摘要），随后仍先解除 Skydive、再异步发送，保持「先解除后交回」顺序与隐私清理不变。`TestSkydiveEscalateKeepsRecentActionsInHandoff` 固定。
- **B2 VAD 端点**：前端 `noteSpeechEnd()` 不再要求本地 RMS 已过阈值；Silero VAD 给出的端点可直接定稿当前缓冲区（安静语音 RMS 未越线时也能触发），缓冲区为空时忽略。`skydivePartialClock.v6.test.ts` 新增安静语音端点用例。
- **C1 空核对响应**：`skydiveConsumeCheck` 对空/纯空白核对响应记录一次 `phase=check, check_verdict=empty` 诊断，保持武装、不自动重问；`TestSkydiveEmptyCheckAnswerRecordsDiagnosticWithoutDisarming` 固定。

### 第 7 版查缺补漏同步（第六轮，review/fix/optimize）

- **C4a 控制取消竞态**：取消语（`取消/清除标注` 等）与软暂停原先只取消「已进入 `beginActor` 的 actor」；若 wake/voice/partial 已认领或发起、但还在观察屏幕（尚未 `beginActor`），取消之后它们仍会新建 actor 并提交动作；wake 在模型调用中被取消后，错误路径还会把 `pendingWake` 重新置位并重跑旧句。现 `skydiveRuntime` 增加单调 `cancelSeq`（不随 Arm 复位）：取消语、软暂停与 disarm 走 `skydiveCancelForControlLocked()` 递增它（语音抢占与句尾定稿不递增，仍由 `partialGen`/`voicePartialGen` 及 `pendingWake` 规则处理）；wake 在 `skydiveClaimPendingWake`/`skydiveRunWake`／partial worker 与 `SkydiveFinishUtterance` 的补跑处记录 `wakeCancelSeq` 快照，voice/partial 在发起时记录快照；三路在初始门、观察后检查与 `skydiveBeginActorSince(epoch, 快照)`（同一把 `skydiveRT.mu` 内校验）拒绝过期决策，`skydiveMarkPendingWakeSince` 在取消发生后不再重排 `pendingWake`。取消语同时清空 `utterance/utteranceAt`，旧句在新鲜度 TTL 内不会再被 diff 唤醒发起决策，只有新语音能再次触发。回归：`TestSkydiveCancelMarkDuringWakeObserveAbortsWithoutModelCall`（取消语/暂停两路）、`TestSkydiveCancelMarkAfterClaimAbortsWakeBeforeObserve`、`TestSkydiveCancelMarkDuringVoiceObserveAbortsWithoutModelCall`、`TestSkydiveCancelMarkDuringPartialObserveAbortsWithoutModelCall`、`TestSkydiveCancelMarkDuringWakeModelCallDoesNotRequeuePendingWake`（模型报错/返回动作两路，且取消中断不计模型失败）。

### 第 7 版查缺补漏同步（第七轮，review/fix/optimize）

- **C4a 取消语丢弃当前句音频缓冲**：前端采集时钟命中取消语时原先只清字幕并转给 Go 侧清状态，但时钟仍保留本轮音频；窗口化 partial（6s 尾窗）把「取消」识别为整句后，整段缓冲在静音端点仍会走一次 `finish`（旧句较长时整段转写可能不再是短语，从而对被取消的旧句发起新的 voice 决策），后端 VAD 流也保留旧语音状态。现 `SkydivePartialClock` 新增 `discardSentence()`：丢弃当前句 chunk、识别文本与端点状态并递增句代次（在途 partial 转写结果按代次丢弃），但不变为 stopped、麦克风继续监听；捕获层取消语分支调用 `discardSentence()` 并把后端 VAD 流串行复位（`SkydiveVADFeed('', sampleRate, true)`）。回归：`skydivePartialClock.v6.test.ts` 新增「取消语丢弃整句缓冲后静音端点不触发 finish」「丢弃后在途转写结果不调用 hear」「捕获层取消语清缓冲并复位 VAD、后续静音不 finish」。
- **B2 前端 AudioWorklet 构造修复**：`AudioWorkletNode` 构造漏传 `AudioContext`（`new Ctor('skydive-capture')`），浏览器中必然抛 `TypeError` 后被 catch 静默回退到已弃用的 `ScriptProcessor`，AudioWorklet 路径实际不可用；现改为 `new Ctor(audio, 'skydive-capture')`，同时修掉通用 `ArrayBufferView` 分支对 `DataView` 读取 `length` 的类型错误（按 `byteLength` 拷贝为 Float32）。新增 AudioWorklet 成功路径用例（断言构造参数为上下文与处理器名、worklet 端口分片能触发转写且不创建 ScriptProcessor），并修复类型检查下测试里 `release` 回调的类型标注；`tsc --noEmit` 现已通过。

### 第 7 版查缺补漏同步（第八轮，review/fix/optimize）

- **C4a 取消语同时清空 rail 动作字幕**：取消/清除标注先前只清 live partial 文本，rail 面板的 `caption`（动作可读气泡/核对气泡）要等离开 on/acting 才消失，不符合计划「清空圆窗/字幕」。现 `SkydivePartialCaptureOptions` 新增 `onCancelMark` 回调，采集层在 partial 与句尾两条取消语分支清 partial 文本后调用它；`SkydiveRailButton` 传入 `() => setCaption('')`，取消语命中即清空字幕且保持武装/监听。回归：`skydiveRailButton.test.tsx` 新增「取消语回调清空 caption」，`skydivePartialClock.v6.test.ts` 捕获用例断言 `onCancelMark` 触发一次。
- **圆窗矩形原子读取**：`skydiveCircleScreenRect` 原先先查 `skydiveCircleIsPlaced` 再单独加锁读坐标，中间若 `skydiveClearLanding` 清空落点会返回已不存在圆窗的旧矩形，使该帧差分多挖一块掩码；改为同一把 `skydiveLandingMu` 内同时读取 placed 与坐标。

### 第 7 版查缺补漏同步（第九轮，review/fix/optimize）

- **C1 核对回答消费的代次校验**：`skydiveAskCheck` 原先只在调用核对模型前判一次 `stillCurrent`，模型返回后到 `skydiveConsumeCheck` 之间仍有窗口：取消语或软暂停在此时落地会递增 `actorGen`，但旧的 `done`/`escalate`/空回答仍会被消费，可能解除已取消的会话或把过期任务交回助手。现 `skydiveConsumeCheck` 接收发起核对时的 `actorGen/observeGen` 快照，在同一把 `skydiveRT.mu` 内重新校验 `armed/actorGen/observeGen` 后才处理（空响应诊断也在校验之后）；取消后过期的 done 不再解除、escalate 不再发送。回归：`TestSkydiveConsumeCheckIgnoresStaleAnswerAfterCancel` 固定取消语后过期的 done/escalate 回答均被忽略、保持武装。

### 第 7 版查缺补漏同步（第十轮，review/fix/optimize）

- **B2 端点定稿吞掉下一句开头音频**：`finalizeEndpoint` 原先在整段转写与 `finish` 完成后才调用 `resetSentence()` 清空句缓冲；转写期间麦克风仍在采集，用户紧接着说的下一句开头会被这次重置一并清掉。现端点开始即把当前句的 chunk、总采样与回退文本分离出来（`clearSentence()` + `sentenceGen++`），用分离快照编码 WAV；转写期间新到的音频进入新句缓冲，`finally` 只释放 `inflight` 不再清缓冲；取消/丢弃仍通过代次与 `stopped` 生效。回归：`skydivePartialClock.v6.test.ts` 新增「端点转写期间到达的新句音频保留到下一拍并被识别」。

### 第 7 版查缺补漏同步（第十一轮，review/fix/optimize）

- **C4a/B2 取消语句尾定稿路径不重置后端 VAD 流**：取消/清除标注命中句尾定稿（端点转写得到的取消语）时，前端 `handleFinish` 只清 partial 文本、清字幕并转给 Go，未像 partial 路径 `handleHear` 那样复位 VAD 流；Go 侧 `skydiveHandleCancelMarkPhraseGo` 也只清落点/圆窗而不复位后端 Silero VAD 流，因此被取消句子遗留的 active 状态会在新句开始后仍按旧句静音计时触发端点。现 `skydiveHandleCancelMarkPhraseGo` 在清理标记时同时调用 `skydiveResetVADStream()`（partial 与句尾两条取消路径共用，前后端同口径）；前端 `handleFinish` 取消语分支补 `resetVadStream?.()`，但因 `finalizeEndpoint` 已提前分离被取消句子、下一句开头音频可能已在缓冲中，不再调用 `discardSentence()`，避免吞掉下一句。回归：`TestSkydiveCancelPhraseResetsVADStream`（partial 与句尾定稿两路：取消前 VAD 流已 active，取消后 `skydiveVADCurrent` 为空且保持武装）、前端 `skydivePartialClock.v6.test.ts` 新增「句尾取消语复位 VAD 流」用例。
- **B2 VAD 复位失败残留旧流**：`SkydiveVADFeed` 的 `reset` 分支原先在模型加载失败时保留旧的 `skydiveVADCurrent`，下一次 feed/reset 会继续复用被取消句子的 VAD 状态；现 `reset` 先清空当前流再加载，失败后保持无流状态。回归：`TestSkydiveVADResetFailureClearsStaleStream`。

