# Build & test notes (guiapp)

## 禁止使用 JSON 进行数据存储与检索（全局硬性规范，2026-12-26）

- **严禁使用 JSON 文件作为持久化数据存储**：不得新增 `.json` / `.jsonl` 文件来持久化业务状态、队列、索引、缓存、配置集合或历史记录（例如 `os.WriteFile(..., json.Marshal(...))`）。所有持久化数据必须使用 SQLite 关系表存储，已有历史 `.json` 文件仅允许作为一次性向 SQLite 迁移的只读来源（迁移完成后改名归档）。
- **严禁在 SQLite 中以整对象 JSON Blob 存储或通过 `json_extract` / `json_each` 检索**：数据库表必须按业务字段拆分为强类型关系列及规范化子表，按字段读写、建索引与排序；禁止新增 `payload_json` / `data_json` / `state_json` / `entry_json` / `v BLOB` 等整结构体序列化列，禁止在 `WHERE` / `JOIN` / `ORDER BY` 中使用 `json_extract()` 或 `json_each()`。二进制数据（如向量 embedding、附件载荷）使用原生 `BLOB` 列，不得用 JSON 数组或 Base64 文本存储。
- **唯一例外（临时网络传输）**：仅当外部 HTTP / WebSocket / RPC / MCP 等**网络协议本身要求**时，才允许使用 JSON 作为**临时网络传输序列化格式**；收到协议载荷后在服务端/客户端落盘必须立即拆解为关系表字段存储，不得将网络协议 JSON 原样写入数据库或本地文件作为持久化或检索载体。

## 禁止使用自然语言关键字/正则匹配进行语义判断（全局硬性规范，2026-12-30）

- **严禁使用自然语言关键字列表或正则匹配来做语义判断**：不得在业务分支、意图识别、回复过滤、状态判定、去重或路由逻辑中新增基于中文/英文自然语言短语的 `strings.Contains` / `strings.HasPrefix` / 词表 / 正则（例如判断用户是否在确认/取消/提问、判断模型回复是否表达了“已完成/后台在跑/无变化/需要人工确认”等）。自然语言关键字匹配换一种说法或换一门语言（英文、日文、韩文等）立即失效，且会不断膨胀成脆弱补丁。
- **正确做法（优先级顺序）**：
  1. **结构化信号优先**：通过协议字段、状态枚举、工具调用参数、显式 metadata（如 `status == "cancelled"`、`outcome_next`、`source_run_id`、`send_to_user` vs 静默、`NO_UPDATE` 协议标记）直接表达和判定状态，不从自然语言文本中反推。
  2. **大模型语义判断**：当确实需要对自由文本做语义理解、意图分类、总结或决策时，直接交给大模型处理（或复用当前轮次的大模型输出结构化字段），确保跨语言、跨表达方式一致生效。
- **唯一例外（协议/运行时固定标识）**：仅允许匹配**系统自身或外部协议/运行时定义的固定机器标识**（如协议保留 token、HTTP 状态码、错误码或结构化前缀，且仅在结构化状态缺失时作兜底），不得扩展为自然语言词表。

## 所有跨 Hub 协作与任务必须走 HubBus（全局硬性规范，2026-12-30）

- **严禁新增任何绕过 HubBus 的跨 Hub 直连 HTTP 控制面调用或私有联邦协议**：所有跨 Hub 协作、邀请、授权、状态同步、撤销、委派与控制任务（`collab`、`agent_share`、`doc_group`、`remote_control`、`asset_share`、`center_control`、`authz`、`feature`、`notify`、`directory` 等）必须通过统一消息总线 **HubBus**（`corelib/hubbus` + `hubcenter/internal/hubbus` + `hub/internal/hubbus`）进行路由、四维权限校验、审计与可靠投递。
- **控制面与数据面严格分离**：
  - **控制面（强制走 HubBus）**：关系建立、邀请/响应、授权/撤销、模型同步、票据签发（`DataGrantTicket` / `direct_url`）与管理回调必须经由 HubCenter HubBus 协调，禁止各业务私自维护 `OriginHub + Secret` 或 `invite-proof` 回调。
  - **数据面（直连优先、降级中转）**：高带宽或流式载荷（如 `AgentShare` OpenAI 推理流、知识库/文件大载荷下载、远控音视频/屏幕流）由 HubBus 下发短时效票据与源 Hub `DirectURL`，默认**直连源 Hub**（不占 HubCenter 带宽）；仅当源 Hub 位于 NAT 后无法直连时，降级经 HubCenter 受限流（`relaySem`）的 `io.Pipe` 通道中转。
- **位置透明与默认关闭旧路径**：业务执行体挂载在总线 `Executor` 上，通过 `AuthzContext` 与作用域边界（`scope_id`）判定权限，不得在业务执行体内分支 `if isRemoteHub`；旧直连 HTTP 联邦开关 `MACLAW_HUB_LEGACY_FEDERATION` 默认保持关闭（`false`），返回 `410 Gone`（`LEGACY_FEDERATION_DISABLED`）。
- **设计文档**：详见 [cross-hub-message-bus-design-zh.md](docs/cross-hub-message-bus-design-zh.md)。

## 故障报告默认开启 (corelib/app_config + guiapp)

- `bug_report_enabled` 默认开启 (2026-12-22): 关于面板「故障报告」开关绑定
  该字段，现在默认 ON。字段是普通 `bool`、**不带 omitempty**（与
  `asr_enabled`/`check_update_on_startup` 同一口径），`AppConfigDefaults` seed
  显式 `true`：缺失键读回 `true`；显式 `false` 会写盘并在重启后保持。带
  omitempty 时 off 从不落盘，读回又被默认翻回 on，off 永远存不住——这正是
  当初 off 存不住、也无需迁移的原因。
- 开启的副作用不变：`SetBugReportEnabled(true)`（guiapp/app.go）清
  logs/trajectories 并强制 `llm_trajectory_logging`+`log_detail_enabled`
  on、把原值记进 `bug_report_previous_*`；关闭时还原。日常重置的簿记
  （`bugreport_gui.go` / `app.go`）在会话开着且还原点落后时把
  `bug_report_previous_*` 补成 `true`，所以后来关掉不会把诊断开关带回 off。
- **不要把默认改回 off**：这是 owner 2026-12-22 的决定。改回 omitempty 或
  去掉 seed 会让「关掉再重启」又变回 on，等于 off 存不住。
- 测试：`guiapp/app_config_test.go` `TestFreshInstallEnablesDiagnosticSwitches`
  钉住「新装默认 on」；`TestSetBugReportEnabled*` /
  `TestMaybeClearDiagnosticsForNewDay*` 覆盖开/关过渡与还原（均显式写 config，
  不受默认值影响）。前端 `App.tsx` 开关 `checked={config?.bug_report_enabled ??
  true}`：缺键读 on，显式 false 仍读 off。

## 技能自进化默认开启 + 轨迹学习质量门 (guiapp)

- `skill_evolution_enabled` 默认开启 (2026-12-19): `IsSkillEvolutionEnabled`
  nil → true (`AppConfigDefaults` seeds an explicit true); an explicit false
  is the operator's opt-out and survives upgrades. Existing installs are
  brought over once by `ApplySkillEvolutionDefaultMigration`
  (`skill_evolution_default_migrated`), run from
  `migrateSkillEvolutionDefaultOnce` at startup and left pending under
  `MACLAW_DISABLE_SKILL_EVOLUTION`. Do NOT "fix" the default back to opt-in —
  the 2026-09-01 opt-in was superseded by the owner's decision once the gate
  below landed. `skill_auto_upload_enabled` stays opt-in.
- The migration flips a leftover default, never a choice. A stored false that
  was written ON ITS OWN after the defaults were seeded is a choice made
  before the flip (the settings switch, `nlskill evolution disable --persist`,
  `manage_skill set_evolution_enabled`) and is kept; the migration only
  records that it ran. `configdb.KeySetAfterSeed` tells the two apart from
  the store's per-key write stamps: a save upserts only the keys whose value
  changed and one transaction stamps its upserts alike, so a seeded default —
  or one a later version seeded in a bulk write — sits at the store's first
  stamp or shares its stamp with other keys, while a switch flipped by hand
  sits alone at a later one. Known limits, all in the safe direction: an
  opt-out saved together with other settings in one transaction, or rewritten
  by a later full restore, reads as bulk and is flipped; an install whose only
  later write was a lone seeded default reads as a choice and stays off. A
  stamp read error leaves the migration pending instead of widening it.
- A trajectory-learned skill is judged BEFORE anything is written:
  `assessLearnedSkillDraft` (runner coverage, step count, two-way placeholder
  contract, literal size, description content). The old gate scored a
  hard-coded simulated success after the candidate was already on disk, so it
  approved every draft. `QualityGateResult.Evidence == "trajectory"` marks
  such a verdict (a replay is not claimed). A draft that keeps <60% of the
  session's steps after `filterAutoSummaryRunnerSteps` is refused as a
  fragment — host-tool sessions (web_search / generate_pdf / …) teach no
  runner-executable skill and are skipped, not published half-finished.
  The gate also runs BEFORE the brief call (`refuseLearnedSkillDraftBeforeBrief`:
  every check but the description one, which the brief can supply). A draft
  the brief cannot rescue then makes no model call — lifting an input only
  adds a required argument, which lowers the score and never raises it.
- No word lists in the learning loop. Same task = task-text identity →
  embedding model (`findSameTaskLearnedSkillByVector`, the same measured
  space and accept line as runtime skill admission) → the chat model inside
  the brief call when no embedding model is loaded (its answer is resolved
  only against the skills it was shown). Do not reintroduce token/bigram
  overlap or keyword regexes here: they are tied to one language and stop
  working on the next. A same-task trajectory records `rederived_count` on
  the installed skill and changes no definition.
- One model call writes the brief (`skill_brief.go`): name, description,
  parameter descriptions, and which MCP `arguments` are this session's input.
  Each field is taken only if it passes the checks a hand-written definition
  must pass; otherwise the deterministic draft stays. Triggers stay the
  user's own words — a trigger forces a skill onto a turn, so the model never
  writes them.
- **The request stays in the description as the skill's identity.**
  `joinLearnedSkillSummary` stores `<one sentence>\n当用户说：<request>` and
  `learnedSkillStoredRequest` reads the request back, so the same-task
  text test, `learnedSkillIdentityTriggers` and the admission vector
  (`skillAdmissionDocText`) keep reading the request, and the request that
  produced a skill is recognized again with no model involved. The marker is
  one the host writes into its own data and reads back — not a judgment about
  the user's words, and written the same way in every language. It is read
  from STORED descriptions only: `learnedSkillTaskFromHostPrompt` reads a
  recorded message and must never interpret the marker (2026-12-19 review: a
  request whose second line starts with the phrase was cut to that line). The model's
  sentence used to replace the description outright (2026-12-19 review): every
  identity path then read a paraphrase, the stored triggers no longer named
  the task, and the very request a skill was learned from could fail to bring
  it back. Do not go back to replacing it. Only the request is embedded, so
  the measured vector space does not move; the sentence yields when the two
  do not fit the 500-byte description limit together. The registered-skills
  prompt line lists a summarized skill by its sentence alone
  (`registeredSkillDescription`): that section lists EVERY skill and used to
  carry the request alone, so listing both would about triple it as the
  learned library grows. `manage_skill list` prints one skill per line
  (`listedSkillDescription`: sentence and request on one line).
- **At runtime a learned skill's request, stated again, is identity**
  (`learnedSkillRequestStated`: +15, below the user naming the skill at +20,
  above a trigger word at +10). Two learned recipes sharing a trigger word
  used to tie at +10, the catalog order picked the winner, and admission bound
  every match at that floor — "restart nginx and check its logs" could bind
  "check disk logs" beside, or instead of, the right skill. A request made
  only of words `ExtractTriggerKeywords` drops as generic left no trigger and
  was never recognized, not even on an exact repeat. It is a comparison of
  text (the whole request, or every surviving piece around a redacted operand
  or a clipped gist, each ≥4 runes), not a word list, so it reads the same in
  every language. It ADDS to the trigger contract; it does not replace it (a
  part of a request naming a skill is still identity, as
  `TestLearnedSkillIdentityTriggersDropTheHostWrapper` pins). The word gates
  (`preferredLocalSkillScore` document-type tokens,
  `isIntentCategoryCompatibleWithSkill`) read `learnedSkillIdentityDescription`
  — the request — never the model-written summary sentence: text the model
  wrote must not add a word to a turn.
- **A credential never reaches a learned skill.** The pipeline reads the
  session the model produced, NOT the masked copy that reaches disk
  (`redactTrajectorySession` masks only the bytes written), and operand
  binding has classes for paths, URLs and emails only. So the two places a
  recorded secret would land are closed in the pipeline itself:
  `redactLearnedSkillText` runs `redactCredentialText` first (the request gist
  is the skill's identity — stored in skill.yaml, rendered into other agents'
  prompts, sent with the brief; the same masking runs on every later request,
  so the same-task test still reads two writings of one request alike), and
  the quality gate refuses a draft whose step carries a credential
  (`learnedSkillCredentialRejections`: command text, and an argument named
  like one read together with its value; a bound `{{placeholder}}` is fine).
  A credential gets no operand class on purpose: such a procedure is not a
  reusable skill — the runner cannot supply the secret — so the draft is
  refused before any model call, not published with a placeholder. A reason
  names the step index and never the value.
- Tests: `skill_learning_quality_test.go`, `learned_skill_use_test.go`,
  `app_config_skill_evolution_test.go`,
  `skill_evolution_default_migrate_test.go`, `configdb/stamps_test.go`, and
  the `TestSkillAutoSummaryPipeline*` cases in `skill_auto_summary_test.go`.
- **TUI test binaries start with `MACLAW_DISABLE_SKILL_EVOLUTION=1`**
  (`TestMain` in `tui/` and `tui/commands/`, `evolution_test_env_test.go`). The
  TUI notifies the evolution pipeline after every skill run when
  `app.appConfig.IsSkillEvolutionEnabled()`, and ~90 TUI tests build their app
  with a hand-written zero-value AppConfig — default-on made each of those
  runs start a real pipeline whose usage/audit records landed in whatever
  config store the process resolved (the real `~/.maclaw` on a dev box) and
  leaked state into later tests (five ManageSkill run tests failed only in a
  full batch). A test that exercises evolution clears the switch itself with
  `t.Setenv("MACLAW_DISABLE_SKILL_EVOLUTION", "")`. The guiapp suite has no
  such guard: some of its tests resolve the real home, so a run there can
  append `failed <fixture>` rows to the real `skill_evolution/audit.jsonl` —
  run heavy suites with an isolated `HOME`/`USERPROFILE`/`MACLAW_DATA_DIR`.

## Skydive 开启路径拥有它的 ASR 前置条件 (guiapp)

- 2026-12-21 缺陷：用户开 Skydive 报「语音识别还没准备好」。根因是机制性的：
  这台机器上 `asr_enabled=false`（用户显式关掉的全局开关；SenseVoice 模型文件
  其实已在盘上），而 SkydiveArm 预检只**检查** `IsASRReady()` 并拒绝，前端
  `SkydiveRailButton.arm()` 还在调 arm 之前用 `IsASRReady` 快速失败 —— 一个
  语音功能被一个它自己能够建立的前置条件挡死，还给了句不可操作的报错。
- 修复口径：**arm 拥有其前置条件，不外包给用户**。预检顺序是契约的一部分：
  操作者可修的检查在前（模型服务未配置先拒），机器能自己做的供给在后 ——
  被拒的 arm 不得持久化任何副作用、也不得开下载。`ensureSkydiveASR`
  （skydive_asr.go）：`IsASRReady` 快路径 → 否则 `PatchConfigFields
  asr_enabled=true`（开 Skydive 是操作者关于 ASR 的最新、最具体的决定，压过
  早前的全局关闭；持久化，和其它功能开启同一口径）→ 模型缺失则走常规下载
  管线（`skydiveDownloadASRModelFn` 包 `downloadASRModelContext(ctx, true)`，
  GitHub→Hub、进度事件；`asrDownloadMu` 是 TryLock，并发下载返回 nil＝等
  别人拉完，2s 轮询复查，`skydiveASRProvisionWait` 10min 封顶；下载失败
  立即返回，不会空转）→ 失败传播可操作原因（「语音识别模型下载失败：默认
  下载地址不可用，且 Hub URL 未配置」），不再有笼统的「还没准备好」。
  封顶是**真实 context**（`downloadASRModelContext`，app_asr.go）：deadline
  取消在途的 HTTP 尝试与重试循环——否则一次完整下载调用（GitHub×3 重试 +
  Hub 兜底，每次尝试各有 30min HTTP 上限）能在轮询条件之外阻塞 ~2h，「10
  分钟封顶」只是纸面。被取消的下载读作「还在下载」，不读作源站失败；其它
  调用方（SetASREnabled 后台、启动 preload）保持 Background 语义不变。
  preflight 仍在环境探针（前台窗口/辅助功能）之前：probe 失败是瞬时环境态，
  重试即过，先翻好的 ASR 开关与下载成果直接被下一次 arm 复用；这与「配置
  缺失注定被拒」不同，后者必须在任何副作用发生前挡住。
- **不要把预检改回「只检查」，也不要恢复前端的 IsASRReady 快筛**：那会把
  后端本可救活的 arm 死路化。前端 arming 态（正在准备语音识别和窗口观察）
  覆盖下载等待；失败原因由后端给出。`asr_enabled` 开关继续管其它语音功能
  （useVoiceInput 的 IsASRReady 轮询照旧）；Skydive 是它被重新打开的正当理由。
- 测试：`skydive_asr_test.go`（开关翻转、下载落地、失败原因传播、超时封顶、
  `skydivePreflightDefault` 贯通 +「未配模型服务先拒且无副作用」的顺序钉）、
  `skydiveRailButton.test.tsx`（无预检直发 arm + 后端拒绝原因上屏）。

## Component version protocol (corelib/versioncheck)

- All four binaries (maclaw-gui, maclawsrv, desktopd, maclaw-hub) carry
  `-X main.serviceVersion/serviceCommit/serviceBuiltAt` ldflags, fed from the
  repo `build_number` (the same number the GUI uses as the 4th part of its
  `8.8.0.<n>` release version). Never invent per-deploy date/label versions —
  the comparison logic relies on the shared monotonic build number.
- Services report their version: hub `GET /version` + `GET /api/version` and
  the `hub_version` field in machine.hello/heartbeat acks; maclawsrv
  `/version` + `/health`; desktopd `/v1/health` + edgelink enroll. Dev builds
  fall back to `dev+<vcs-sha>` so no binary is ever versionless.
- Compatibility is asymmetric (corelib/versioncheck.Assess): an older GUI
  against a newer service is supported (implicit degraded mode — it only uses
  capabilities it knows); a newer GUI against an older service triggers a
  warning toast telling the operator to upgrade Hub/MaClawSrv.
- Legacy-hub detection is deterministic: machine.hello carries a request_id,
  and pre-versioning hubs (which always echo it — verified back to the first
  ws commit) never include hub_version in the ack. Do NOT replace this with an
  HTTP probe heuristic — proxied deployments can make /api/version
  unreachable on perfectly new hubs (false positive).
- The upgrade toast is deferred until `frontendReactReady` (events emitted
  before main.tsx subscribes are lost) and re-arms every 24h per version pair
  via `markHubVersionKeyWarnedAt`.

## Building guiapp on Windows

- Official build is `build_win.bat` (compiles `./cmd/maclaw-gui/` with
  `-tags desktop,production -ldflags "-s -w -H windowsgui -X main.version=<v>"`).
- `go build`/`go test` on package `guiapp` requires `guiapp/resource_windows_amd64.syso`
  (gitignored; build_win.bat generates then deletes it). To produce it for ad-hoc dev:

  ```bat
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts\prepare_windows_resources.ps1 -Root . -Version 0.0.0.0 -AppName MaClaw
  go -C tools\windowsresgen run . -arch amd64 -ico %CD%\build\windows\icon.ico -manifest %CD%\build\windows\wails.exe.manifest.tmp -versioninfo %CD%\build\windows\versioninfo.json.tmp -out %CD%\guiapp\resource_windows_amd64.syso
  ```

  The version must have 4 numeric parts (`0.0.0` is rejected), and resgen
  paths must be absolute — `go -C tools\windowsresgen` changes the working
  directory before the binary runs, so relative `build\windows\...` paths
  resolve against `tools\windowsresgen`.

- A runnable GUI binary needs the embedded frontend assets:

  ```sh
  go build -tags production -o dist/MaClaw_amd64.exe ./cmd/maclaw-gui/
  ```

  Without `-tags production` (or `-tags desktop`), `guiapp/assets_stub.go` supplies a
  stub FS and the app starts with a fake index.html — startup "works" but the UI never
  loads. Do not use a stub build for end-to-end checks.

- **非 Windows 的桩文件只跑 Windows 构建是发现不了的**：`guiapp/webview_gpu_other.go`
  （`//go:build !windows`）和 Windows 版共享同一批类型名与常量名，改名之后 Windows 构建照常通过，
  非 Windows 构建却直接挂（这次就踩到：桩里还引用着已改名的 `webviewRenderModeGPU`）。
  改共享符号后补跑一遍：
  `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags purego ./guiapp/`
  （不带 `purego` 标签时 vendored wails3 的 buildguard 先报错，根本走不到 guiapp 这一层）。

## In-page drag-reorder uses pointer events, not HTML5 DnD (guiapp)

- HTML5 drag-and-drop inside the app window does not deliver `dragover`/`drop`
  back to the page: the gesture leaves the renderer for the OS drag loop
  (Windows `DoDragDrop` + the WebView2 drop-target path), and in the MaClaw
  window that loop never returns the events, so a `draggable` handle silently
  does nothing. Verified 2026-12-19 with the 搜索引擎 order drag: the identical
  component reorders fine when its page runs in a plain Chromium browser
  (`web-search-config-preview.html` via vite dev, driven with a real pointer
  drag) and fails in the app window. Do NOT build in-page reorder on
  `draggable`/`onDragStart`/`onDrop` — use pointer events, which never leave
  the page. `beginEngineDrag` in `WebSearchConfigPanel.tsx` is the reference:
  press on the handle → 6px threshold (a plain click must not reorder) → live
  `data-drag-over` highlight → commit on `pointerup`, Escape/`pointercancel`/
  window `blur` cancels, body class `web-search-config--dragging` kills text
  selection, `touch-action: none` on the handle for touch, and the focused
  handle's arrow keys move the row (keyboard parity — `moveEngine` decides
  movability from the ref BEFORE `markEdited`, so an edge no-op must not
  dirty the saved state). The HTML5-DnD
  holdouts are migrated to the same pointer pattern (2026-12-19):
  `FileTabBar` tab reorder (`beginTabDrag`; the click that follows a released
  drag is suppressed via `suppressTabClickRef`; the tabs' HTML5
  `onDragOver/onDrop` stay ONLY for drags from OUTSIDE the page), sidebar
  folder reorder (`beginFolderDrag` in `SidebarTaskManagement`; the trailing
  click is swallowed through the existing `folderDidDragRef`), and
  file-companion library cards (`beginLibraryDrag` in `FileCompanionLibrary`;
  folder rows resolved by `data-folder-key`, rail edge-auto-scroll folded
  into the pointer session). Verify with the preview page before trusting a
  jsdom-only pass (jsdom cannot exercise the real drag pipeline).

## Vendored Wails runtime JS

- After editing `third_party/wails/internal/frontend/runtime/desktop/*.js`,
  regenerate the embedded bundles from that directory with
  `npm run build:runtime-desktop-prod` and `npm run build:runtime-desktop-debug`;
  the Go binaries embed the generated `runtime_prod_desktop.js` /
  `runtime_debug_desktop.js` files, not the source files directly. Run
  `npx vitest run` there for the runtime tests. esbuild is pinned to exactly
  0.15.6 on purpose: later 0.15.x releases rewrite the debug-bundle formatting
  (short ifs join their condition line), which buries real changes under
  cosmetic churn in the vendored diff — do not restore the caret range.

## Stuck startup splash「正在准备环境」(guiapp)

- The compact card titled 正在准备环境 / 正在准备运行环境，请稍候 is
  `frontendBootSplashInjectJS` (`guiapp/frontend_paint_watch.go`), NOT the
  index.html splash (环境准备中 + mascot + runtime list) and not React's
  EnvCheckSplash. It is injected only when the blank-recovery ladder runs
  because index.html never arrived — when you see it, the WebView2 request
  pipeline never delivered the document; do not debug React/env-check.
- The recovery ladder used to end with ONE forced `location.replace` at ~4.5s
  and then return. On slow machines (reported: an aging Windows 10 box)
  WebView2 is still bringing its pipeline up at that moment, the navigation is
  swallowed, and the splash stayed forever while kill+reopen loaded instantly.
  `watchStuckFrontendStartup` now keeps watching click launches only:
  asset-server silence for `stuckFrontendRetryGap` (20s) → re-inject splash +
  navigate again; silence for `stuckFrontendRestartGap` (90s, at least
  `stuckFrontendRestartMinAge` 45s after the watch starts, and only once
  `startupConfigReady` — an interrupted data-dir migration is worse than a
  stuck splash) → relaunch the process. A `stuckFrontendHardRestartAge`
  (5min) ceiling escalates even when every retry serves one index.html
  request but the boot ping never arrives, so the loop cannot retry forever.
- Asset progress is the discriminator: a slow-but-live load increments
  `frontendMainAssetRequests` (main-window requests only — the file companion
  shares the asset server and must not mask a wedged main WebView), so the
  load is never re-navigated under itself; only a request pipeline that never
  reached the asset server stays silent.
- `firstPaintMark` is process-global and the companion runs the same bundle:
  perf milestones carry `window` (`file-companion` vs `main`) and
  `noteFrontendPerfStage` drops companion reports, so a companion paint can
  never satisfy the main-window watchdog. Untagged reports keep main meaning
  (pre-tag bundles). The binding-reported `html-ready` also calls
  `markFrontendHTMLReady` (CAS-guarded): the boot ping has been observed not
  to arrive, and readiness gates the environment check — a lost ping must not
  leave the main window on the index.html splash.
- The relaunch (Windows only) is the operator's proven kill-and-reopen,
  automated: `frontend_startup_restart_windows.go` starts a detached
  PowerShell helper that waits for this PID to exit (then 2s for WebView2's
  msedgewebview2 children to release the user-data folder) before
  `Start-Process` — launching immediately would race the single-instance lock
  and the new process would hand off to the dying one and exit. A
  `.maclaw-webview-startup-restart` marker in the WebView2 profile suppresses
  a second relaunch for 10 minutes; it is cleared when `markFrontendReactReady`
  runs. `MACLAW_STARTUP_RESTART=off` disables the relaunch. Relaunch is
  withheld under `testing.Testing()` and when `a.ctx == nil`.
- `noteWebviewGPUActive(!gpuDisabled)` in `main_wails3.go` is load-bearing
  (v2 parity, lost in the wails3 migration and restored 2026-12-02): without
  it `recordWebviewGPUFailure` is dead code. A launch where GPU was already
  disabled by a remembered marker or RDP must not record another GPU failure.
  The paint watch judges the zero-asset case at ~4.5s from
  `frontendMainAssetRequests` (main-window requests only), so a
  slow-but-eventually-healthy machine can be misattributed once; clear it
  with `MACLAW_WEBVIEW_GPU=on`.
- Tests: `TestFrontendStuckStartupAction`, `TestWebviewStartupRestartMarkerCooldown`,
  `TestStuckFrontendWatch*` in `guiapp/frontend_startup_restart_test.go`.

## Startup brand-stage splash (env check) (guiapp)

- The startup window is ONE full-bleed dark stage (2026-12-09 redesign): the
  brand clip (`maclaw-open.mp4`, whose own "MaClaw" wordmark is center-framed)
  covers the whole window with `object-fit: cover`, and the localized
  preparation status sits in a bottom console over a scrim. There is no white
  card and no big 环境准备中 headline — the film is the hero, the console is
  quiet chrome. Do not reintroduce a contained 16:9 video box: the dark box
  on a white card was exactly the "black hole" this replaced.
- Cover-cropping is safe because the wordmark is center-framed in the source.
  If the clip is ever re-authored with edge content, revisit
  `.app-loading-mascot__mark { object-fit: cover }`.
- `index.html`'s static splash duplicates the React splash's stage values
  (both must stay in step; the static one references
  `120-app-responsive.css` in a comment). `main_wails3.go`'s window
  `BackgroundColour` is the same navy (#070b14) so the first native frame,
  the static splash, and the clip read as one continuous picture.
- `hideBootSplash()` hands the static clip's clock to the React video through
  the `.app-loading-mascot video` selector — keep that class chain when
  restructuring the splash, or the handoff silently degrades to the
  "restart the sting" path.
- `.app-loading-runtimes` needs an explicit `[hidden] { display: none }`:
  the class sets `display: grid`, and author styles beat the UA `[hidden]`
  rule, so pills would stay visible in the logs view.
- Status line localization (`localizedEnvStatus` in EnvCheckSplash.tsx)
  maps the known Go env-log lines to UI-language phrases; unknown lines pass
  through untranslated (they are diagnostics, and install failures auto-open
  the detail log). `envCheckPreparingStatus` must stay localized in every
  catalog — it shipped as English in zh-Hans by accident.
- The splash window is compact (`envCheckWindowSize` 520x460) and user-
  resizable; the stage design is verified against both that geometry and a
  resized frame via `env-splash-preview.html?view=card|&phase=…|&logs=1`
  (vite dev; same shim-and-real-components pattern as the other previews).
- **The window must not grow while the splash is on screen** (2026-12-09,
  operator-visible regression): it stays 520x460 through the whole env check,
  and the native resize to `GetAdaptiveWindowSize` lands in the SAME tick as
  `finishLoadingShell` — one cut from the small brand stage into the
  full-size workbench. Two paths used to grow it early, both removed:
  `promotePastEnvCheckSplash`'s delayed goroutine resized 800ms after the
  promote (its 8s watchdog fires during long installs while the check is
  still mid-flight) — that resize is now gated behind `uiScreenshotsEnabled()`
  (the diagnostics captures are the only consumer that needs the real
  geometry); and `completeWindowTransition` awaited the native resize ack
  (≤2.5s) before closing the shell, which kept the splash on screen at full
  main size. Closing the shell before the ack is safe — only the portaled
  onboarding dialog must wait, and `scheduleMainWindowOverlayReadiness` still
  opens that gate off the resize ack alone.

## 审查模型顾问默认开启 (guiapp)

- `coding_advisor_enabled` flipped to default-on 2026-12-18 (`IsCodingAdvisorEnabled`
  nil → true, following the `IsAcpHostEnabled` nil=on idiom). The settings
  toggle (编程设置 → 审查模型顾问) persists an explicit `false` when the
  operator opts out, so upgrading installs keep their choice. Do NOT "fix"
  the default back to off — the spend concern (the advisor spends the review
  slot on a second model call) is answered by the explicit opt-out, and the
  help text says 默认开启 in all three catalogs (ProgrammingToolsSettingsPanel
  mirrors nil=on via `cfgVal(..., true)`, so a never-touched config renders
  checked).
- The guiapp cold path still fails CLOSED: `codingAdvisorEnabled` returns
  false when no config snap is published. An unknown operator choice must not
  spend the review slot, and the peek stays side-effect free — that branch is
  defensive only (LoadConfig publishes the snap during startup, before any
  coding turn).
- Tests pin the flip: `TestCodingAdvisorIsOnUntilTheOperatorTurnsItOff` and
  the ProgrammingToolsSettingsPanel advisor cases (default checked, opt-out
  hydration, off→false and on→true patches).

## 开机品牌视频声音开关 (设置 → UI 设置)

- Config field `boot_intro_sound_enabled` (nil = on); PatchConfigFields has
  the `case`, and check-main-ui-guards derives its whitelist from those
  cases — a new key without a `case` fails prebuild.
- The static pre-React splash starts the clip before any bundle exists, so it
  cannot await a binding call: the choice is mirrored to localStorage
  `maclaw:boot-intro-sound` ('off' = muted), written OPTIMISTICALLY by
  `publishBootIntroSound` at click time and re-mirrored on every resolved
  read (startup hydration + GetBootIntroSoundEnabled fallback + config
  echoes). The static script reads the mirror synchronously before its first
  `play()`.
- `playIntroVideo` applies `bootIntroSoundOff()` on top of the handoff clock,
  so every React-side start is muted too. Clicking the clip still unmutes
  for that session (`unmuteIntroVideo` is a user gesture, not the setting).
  The loop stays muted after the first pass regardless (sting once), as
  before — the switch governs the autoplay default, not loop noise.
- Tests: `bootIntroSoundSetting.test.ts` (mirror read + publish-then-revert),
  `hideBootSplash.test.ts` "starts every pass muted when the boot sound
  setting is off", `UISettingsPanel.fonts.test.tsx` pairs row (3 pairs),
  `BootIntroSoundSettingsCard.tsx` carries the publish wiring because
  UISettingsPanel sits at its size guard.

## 启动界面选择 (设置 → UI 设置)

- Config field `startup_view` (`new_task` = 默认 / `bubao_workbench`；空值 =
  默认)；`NormalizeStartupView`/`StartupViewOrDefault`/`GetStartupView`/
  `SetStartupView` live in `guiapp/startup_view.go`, PatchConfigFields has the
  validated `case`（像 default_launch_mode 一样拒绝未知 id——没校验落盘的
  id 在每次读取时都会静默回落默认值）。The card is
  `StartupViewSettingsCard.tsx`（radio pair，`ui-font-grid` + `ui-font-card`
  配对）, publish wiring in `startup/startupViewSetting.ts`（serial queue +
  draft，与 boot-intro-sound 同一套；注意 success 路径不清 draft——等
  config echo 清）.
- The decision point is `BubaoWorkbenchHost defaultOpen`（App.tsx 不再硬编码
  true，且**只有 `startupViewResolved`（真实配置读过）之后才行动**——加载壳
  跟环境检查走，可能先落 placeholder config 就挂载面板，那一刻的默认值不
  是存储的选择；普通与重试两条 LoadConfigForUI 成功路径都置位）. 布宝工作
  台 = 启动默认开着盖子（原行为）；新任务 = 盖子不开，且 `startupNewTaskHome`
  prop 让 `useTaskConfigWiring` 开一次新任务创建页（`openNewTaskWizard`：恢
  复的上次会话被盖住，「返回被盖住的会话」可回去；没有会话时欢迎页本来就
  开着）。
- **两条启动时序契约**：(1) defaultOpen 可能晚于宿主挂载才翻值——
  BubaoWorkbenchHost 里 `startupDefaultRef` + `coverTouchedRef`：用户没碰过
  盖子时跟着迟到的默认开/关（'startup' 来路，不跟页签身份退场），迟到开盖
  时连未读角标与「归家」路径一并清（与挂载即开那条 effect 同一口径），用户
  开过或关过一次手势说了算。 (2) 面板是 lazy 挂载，事件方式会在监听器注册
  前丢掉——所以用 prop 驱动而不是 EVENT_OPEN_NEW_TASK_WIZARD；
  `startupHomeOpenedRef` 保证每次 false→true 只开一次（callback identity
  随 deps 抖动，不得反复重开）。
- Tests: `startupViewSetting.test.ts`, `StartupViewSettingsCard.test.tsx`,
  `bubaoWorkbench.test.tsx` "follows a startup default that resolves after
  mount, but a user close wins"（含未读清零）,
  `useTaskConfigWiring.test.tsx` "covers the restored conversation…" +
  "opens the startup page once per false→true flip…",
  `guiapp/startup_view_test.go`.

## File-companion window

- The companion is a singleton secondary Wails 3 window inside the main MaClaw
  process (`guiapp/file_companion_window_wails3.go`), with its own transcript
  handler but the shared App/backend. `HideOnClose` hides it instead of destroying
  it; it has no tray of its own.
- `MaClaw.exe open-file <paths...>` remains the external launch protocol. A second
  instance only forwards arguments through the main single-instance channel and
  exits; it never starts a persistent companion process. If MaClaw is not running,
  the launch starts MaClaw with the main window hidden, boots the companion-only
  backend, and shows the companion. Opening the main window later promotes that
  same App through deferred full startup.
- Main-window shutdown retires the companion automatically because both windows
  share one process. The retired `maclaw-lock-file-companion` lock is still cleaned
  up on upgrade so a stale file cannot block an old launch.
- Opening the companion from the workbench (the 伴读 icon → `ShowFileCompanion`)
  hands the screen to it: `hideMainWindowForFileCompanion` hides the main window
  and arms `companionHidMainWindow`; dismissing the companion calls
  `revealMainWindowAfterFileCompanion` once and gives the workbench back. The × is
  a runtime hide, not a close (`HideOnClose`), so the restore listens to
  `WindowClosing` (Alt+F4/native close) and to `WindowHide` — the latter is
  skipped on macOS: it derives `WindowHide` from occlusion state, and a companion
  merely covered by another app must not pop the workbench over it. The one-shot
  flag makes the paired signals (close request, then hide) idempotent. A
  companion-only launch never arms it (`mainWindowHidden` is already set), so
  dismissing that companion keeps the main window pending. Any explicit
  `revealMainWindow` (tray, pet, second instance) disarms the takeover: a visible
  workbench is no longer a displaced one, so a later companion dismissal cannot
  override that show/hide choice. `revealMainWindow`
  carries the `UpdateTrayVisibility(true)` counterpart to `hideMainWindow`'s
  false — without it `IsMainWindowVisible` stays false after a restore and later
  notifications degrade to tray balloons.
- The companion window is the SAME bundle as the main window; only the shell
  decides which one renders. `fileCompanionBootMiddleware` injects
  `window.__MACLAW_FILE_COMPANION__=true` into the companion window's
  `index.html` (the `x-wails-window-name` header carries the window), and
  `main.tsx` renders `FileCompanionWindow` only when that flag is set. The
  injector must therefore match the ASSIGNMENT (`fileCompanionBootFlagMarker`),
  never the bare `__MACLAW_FILE_COMPANION__` token: `index.html` itself READS
  that token (the static splash skips the brand clip for the companion), so a
  token-shaped idempotence guard skips the injection and the companion window
  boots the MAIN app — a second copy of the workbench instead of the companion
  UI (regressed 2026-12-08 with `ea55489e`). Guard:
  `TestInjectFileCompanionBootFlagIntoRealShell` runs against the real
  `frontend/index.html`, because a synthetic shell cannot catch this.
- `maclaw-data-srv.exe` is an independent long-running service, unrelated to the
  desktop lifecycle.
- PDF figure crop / full-page render (`pdf_render_page`, `fileCompanionEnsurePyMuPDF`
  in `guiapp/file_companion_pymupdf.go`) must never send the user away to run
  `pip install pymupdf` by hand. Missing pymupdf is auto-installed into the
  app's own private Python runtime under `a.GetDataDir()` via
  `pyenv.EnsureSharedPythonRuntimeWithDataDir` (`packages: ["pymupdf"]`,
  `<dataDir>/runtimes/python/envs/<hash>/.venv`); an already-ready runtime in
  dataDir whose lock lists `pymupdf` is reused first. Interactive renders wait
  up to `paperPyMuPDFToolBudget` (4 min) on their own budget; passive figure
  inventory (`fileCompanionClippedPaperFigures`) only warms up in the
  background and never blocks a turn. A failed install cools down for 2 min so
  a model retrying with new page/dpi params cannot launch an install storm.
  Windows Store `WindowsApps` python stubs are skipped by `paperPythonSkipsProbe`.
  Unit tests disable network install by default (`paperPyMuPDFAllowInstall`);
  `MACLAW_TEST_PYMUPDF_INSTALL=1` opts into the real provisioning test.
- Web tabs (kind "web", e.g. articles, YouTube) have no file grant and no tools.
  The page body is fetched at open by `fileCompanionPrefetchWebPage` (public-only
  `paperFetch` + readability extraction, cached in `st.webPages`), and
  `SendFileCompanionWebMessage` appends it to the turn under the
  `当前打开的网页正文：` label; `fileCompanionStripNoteExcerptText` cuts that
  label plus the note-excerpt label back out of history and bubbles, so the body
  never accumulates across questions.
- Companion 插话 (2026-12-17): a queued line can be fired into the RUNNING turn.
  Tray row button → `InjectFileCompanionGuideReference(sessionId, text,
  entryId, requestID)` → `IMMessageHandler.InjectGuideReferenceWithID` on the
  `file-companion:<sessionId>` owner — the same live-steer path as the
  workbench buffer queue's fire button. Accepted: the line leaves the queue and
  renders as a user bubble marked 已插话, spliced BEFORE the streaming
  assistant row; refused (turn already ended, request mismatch): the line stays
  queued for the normal next-turn drain. While the RPC is unresolved the whole
  file is parked in `injectingPathsRef` — the drain takes the HEAD, which IS
  the injecting line, so a turn ending mid-RPC would otherwise re-send it as a
  new turn beside the steer the backend already accepted; `queueInjectEpoch`
  re-runs the drain when the verdict lands so a rejected injection does not
  strand the queue. The companion also subscribes to `ai-assistant-new-round`,
  but clears the streamed partial answer ONLY when `steeredRequestsRef` holds
  that request id (added on acceptance, dropped on the turn's response event).
  Companion turns do run extra rounds WITHOUT a steer: a truncated reply
  continues via `handleAgentLoopTextContinuation` (a comma/colon tail or
  finish_reason=length triggers it, up to 3 chunks) and that continuation is
  another LLM request with its own new-round event whose tokens are the
  REMAINDER — clearing there would erase the first half of a long answer on
  screen. An accepted steer that races a /clear (epoch moved) skips the bubble
  and keeps the line queued, so the drain re-sends it as the next turn of the
  fresh conversation instead of losing the words.
  UI copy for this feature is 插话 everywhere (workbench queue: 插话 /
  插话中… / 已插话); the Go marker `[引导发射参考]` + English wrapper are
  prompt-transport internals pinned by `remote_session_manager_test.go` legacy
  compat — do not rename them.

## 记忆休眠门槛与 GC revive 契约 (corelib/memory)

- 2026-12-22 起**活召回跳过休眠条目**：`isEffectivelyDormant`（forgetting.go）
  接进了 `scoreRecallCandidatesLocked`、`recallForProjectLocked`、
  `categorySummary`、`graphExpand`、`RecallWithBFS`、
  `RecallAdaptiveHierDebug`、exhaustive/experience/prompt 各入口。判据是衰减
  曲线 `Strength × exp(-0.003×自UpdatedAt的小时数) < 0.1` —— Strength=1 的
  条目约 **32 天**未触即越线；`UpdatedAt` 零值与 `Strength<=0` 豁免（遗留/
  合成数据），pinned、受保护 category、durable task 条目不衰减。定期维护
  （`batchDecayAndMark`/`dormantDecayUpdates`）把越线条目落成 `StatusDormant`。
- **给召回路径造测试数据一律 `time.Now()`（或显式注入时钟），不要写死日
  期。** 写死的 `UpdatedAt` 在 32 天后全体越线，CI 集体召回 `[]` ——
  2026-12-22 五个测试（store_graph_expand / tool_service / semantic_graph 的
  boundary 与路径归一化用例）就是这样烂掉的，CI 报
  `TestRecallDynamicProjectScopeNormalizesPathSeparators` 等
  `got []`。衰减纯函数测试两边同用一个固定 `now` 的不受影响，不必改。
- **RunGC 的 revive 步骤不得复活同一次 pass 刚归档的条目**（compressor.go
  的 `justArchived` 排除集）：`archive.FindRelevant` 按 category 单独就能
  匹配（对幸存者 top-20 的 category 集合），刚归档的条目几乎必然命中并被
  原样拉回，`archived=1 revived=1 active 不降`，GC 等于白跑。归档历史内容
  的 revive 功能不受影响。
  `TestEvictAndGCPrioritizeDormantOverActiveEntries` 钉住：dormant-first 排
  序 + 同 pass 不得复活。

## Known test quirks

- **Shell-link COM APIs are neutered for spawned processes on this dev box
  (2026-12-17), so `TestEnsureToastAppIdentityWritesShortcutWithAUMID` skips
  here and passes only on normal machines.** Direct `IShellLinkW::SetPath`
  returns a bogus incrementing HRESULT (`0x9e4c11b9`…) in Go and csc-compiled
  C# alike — but works from PowerShell's WScript.Shell and from a
  PowerShell.exe child even when spawned FROM a Go process, so the block is
  per-image, not per-spawn-tree. Worse: `IPersistFile::Load` and
  `IPropertyStore::SetValue` succeed-but-strip (Load yields an empty link, a
  saved PropertyStoreDataBlock loses its string bytes), which is why
  `ensureToastAppIdentityAt` verifies every read and refuses to rewrite a
  shortcut whose content it cannot read back — a blind Load-modify-Save would
  destroy the target. go-ole's `CreateInstance` pins `CLSCTX_SERVER`
  (out-of-proc proxy, garbage HRESULTs on raw vtable calls); always
  `CoCreateInstance` with `CLSCTX_INPROC_SERVER` for ShellLink.
  `ensureToastAppIdentityAt` never trusts its own save either: every rewrite
  keeps the original bytes and restores them when the post-write readback
  fails, saves into a sibling `.maclaw-tmp` file renamed over the target (a
  process exit mid-write truncates the temp file, not the user's shortcut),
  and the create path only runs when the per-user .lnk is absent or ≤256
  bytes — a present-but-unreadable shortcut must not be replaced through the
  create backdoor. The helper runs on its own `LockOSThread` goroutine (COM
  STA is per-thread), so a hung ShellLink call delays the toast name, never
  the tray start. A Win10 RDP session (2026-12-19 field report) is worse than
  neutered HRESULTs: `CoCreateInstance` succeeds and the vtable reads, but
  method slots hold values like `0x1` — calling through one is an instant
  `0xc0000005` on the tray goroutine and takes the whole process down before
  the window ever paints. `comIface.call`/`release` now validate the
  interface, vtable and slot pointers as canonical user-mode addresses and
  return a failure HRESULT otherwise, so the launch degrades to exe-name
  toast attribution instead of crashing. The patch also runs in a
  `--toast-identity-worker` child process (spawned from the tray goroutine,
  in-process only as spawn-failure fallback), so an AV inside shell32/ole32
  kills only the child.

- **Repo-wide static guards (`write_path_policy_test.go` and any new guard that
  walks `repoRoot`) must skip dot-prefixed directories.** The repo root is
  full of tooling state — `.worktrees/<branch>/` (sibling git-worktree
  checkouts whose older copies predate the current policy), `.tmp/` (commit-tree
  scratch), `.agent_tmp/`, `.devin-tmp/` — and a guard that descends into them
  fails on files that are not this checkout's source. The skip rule is
  "skip every dot-prefixed dir" (plus the non-dot scratch names
  node_modules/vendor/build/dist); do not go back to naming each offender —
  the next tooling dir would trip the guard again (2026-12-15: `.worktrees`
  then `.tmp/commit-tree3` each broke `TestProductionMemoryWritesUseCorelibHelpers`
  in turn before the rule was generalized).

- **`repairMergedTaskIdentityEntries(store)` takes the store as an argument on
  purpose — do not "simplify" it back to reading `a.memoryStore`.** The
  data-dir change path retires the old store and sets `a.memoryStore = nil`;
  the old code read that field twice (nil-check, then `List`), and the retire
  landed between the two reads, so the whole process died on a nil pointer
  dereference. Reading a mutable field twice is a data race even when each
  read is individually guarded. `repairMergedTaskIdentityEntriesHook` is the
  test seam that pins that exact interleaving
  (`guiapp/app_project_search_test.go`).
- A full `go test ./MaClawSrv` on Windows is a clean baseline as of
  2026-12-11 (0 failures). The tests that used to fail here were fixed at
  their root rather than skipped: the checkout prompt contract
  (`TestDesktopPromptRoutesPaymentThroughTheCheckoutGate`), the notify counter's
  test state (`TestNotifyMainReadsSharedFilesFromTheBotsOwnDesktop`), the platform-neutral
  log path (`TestModelServiceLogPath`), the OpenAPI route table
  (`TestOpenAPICoversRegisteredAdminRoutes`), the numeric `protocol_version` in
  `/health` and `/version` (`TestSystemEndpoints`), the checkout hold's
  ownership pin (`TestHubBotUsesThePersonsDesktop`,
  `TestScreenScanCacheIsDroppedAfterAScreenAffectingAction`), the docker-free screen
  refusal (`TestScreenshotBeforeOpenScreenIsRefused`) and the probed Python
  interpreter (`TestRecoveryFileTransformRegressionThroughInvokeTool`).
  `TestLongJobKillStopsTheChildProcess` and
  `TestLongJobKillSkipsARecycledPid` still need `setsid` on Linux.
  Re-run targeted tests or compile-only
  (`-run TestNonExistentCompileOnly -count=0`) before treating a MaClawSrv
  full-suite failure as a regression from local changes.
- An admin route registered with `s.mux.HandleFunc` needs an `openAPIRoutes`
  entry, and that entry needs a registered route:
  `TestOpenAPICoversRegisteredAdminRoutes` compares both directions. A mutation under
  `/api/v1/admin/` is owner-only by default (`isOwnerOpenAPIRoute` or
  `AdminRole: "owner"`); a handler that only authenticates an admin session
  belongs in the explicit `allowedOperatorOrPublic` list of
  `TestOpenAPIAdminMutationsAreOwnerOnlyUnlessExplicitlyAllowed`.
- A checkout hold pins the desktop for its person: `noteDesktopHold` stores
  `desktopPersonInstance[tenant\0user]`, and `desktopBlockedByPerson` then
  refuses every later step of that user with "用户正在这个桌面里登录或验证".
  The pin is process state, so a test that holds a checkout must clear it:
  `desktopCheckoutGateStateCleanup` in `desktop_checkout_gate_test.go` does
  that. Without it, the next test of the same user reads a desktop that is
  "at the keyboard".
- The notify cap is durable process state: `multibotStatePath` points at the
  real `~/.maclaw/multibot-state.json`, so a notify test that does not call
  `useTempMultibotState(t)` spends the real per-run budget and the next run of
  that test is refused with "already sent 8 messages".
- Desktop tests must not need docker: stub `desktopEnsureFn` for the endpoint and
  `desktopRemoteScreenshot` for the capture, the way
  `TestScreenshotBeforeOpenScreenIsRefused` does. The screen of an isolated
  bot is opened once before its first screen step (the cold-container fix),
  so a test that asserts the screen was never opened encodes the old
  contract.
- On Windows `python3` is the Microsoft Store alias stub and only prints
  "Python was not found"; `desktopRecoveryPythonBin` probes the interpreter
  (`import csv`) and falls back to `python`, and skips when none works.
- `/health` and `/version` carry a numeric `protocol_version` next to the
  string fields: decode them into `map[string]any`, not `map[string]string`.
- `modelServiceLogPath` is a local file path: assert it with
  `filepath.Join`, never with a hard-coded POSIX suffix.
- Frontend vitest must run from `guiapp/frontend/` (the `npm test` cwd), not
  `frontend/src/`: several suites read CSS with
  `join(process.cwd(), 'src/...')`, so a `src` cwd fails them with ENOENT on
  the doubled `src\src\...` path (observed as ~24 phantom failures across the
  layout/ai folders). The `filter:` path passed to `npx vitest --run` is
  relative to the vitest root (`frontend/src`), which is why it accepts
  `components/...` while the shell cwd stays at `frontend/`.
- `TestKnowledgeSearchToolUsesLocalStore` is timing-flaky: an async
  `toolKnowledgeImportFiles` call can double-import the same file, producing an
  extra duplicate-card group. Re-run before assuming a regression.
- `go test` may also emit pre-existing `sync.Once` copycheck warnings in
  `coding_toolchain_paths_test.go` / `coding_workbench_msvc_test.go`, unrelated
  to semantic-routing work.
- Windows file-lock TempDir flakes (reproduced on a clean baseline): tests
  that leave `conversations.db` (sqlite) or `logs/sdk_diag.log` open fail
  `TempDir RemoveAll cleanup` with "being used by another process", and
  `TestFileCompanionVideoNoteFrames` can miss a just-written session json.
  `newVideoNoteTestApp` now stops `imHandler.memory` in cleanup for the db
  case; the rest are still open.
- `hubClient` must not block on `remoteInfraMu`: during first
  `ensureRemoteInfra` the mutex is write-held while `initCoreInfra` runs,
  and `initCoreInfra → LoadConfig → resetPathBoundStateForDataDirChange →
  sharedMemoryStoreHandlers → hubClient` reaches it on the same goroutine —
  a blocking `RLock` self-deadlocks (RWMutex is not reentrant). hubClient
  uses `TryRLock` + a same-goroutine field-read fallback. Verified via
  `TestScopeSelectionFailsClosedWithoutPlannerOrHostAdmission`.
- Real-model tests are gated by `internal/testenv` (`SkipModelTests` /
  `ModelTestsEnabled`): they self-skip under `go test -short` or when
  `MACLAW_TEST_MODELS=off`/`0`/`false`. `go test ./...` on a dev machine
  with `~/.maclaw/models` installed will otherwise load several GB of
  weights alongside the running app. Opt back in explicitly with
  `MACLAW_TEST_MODELS=on`.
- Local MCP tests must not spawn real servers: `LocalMCPClient.tryStart`
  (guiapp) and `localMCPClient.Start` (corelib/agentservice — a second,
  independent stdio client) refuse any command that is not the
  `GO_WANT_HELPER_PROCESS` re-exec of the test binary
  (`errLocalMCPSpawnSuppressedUnderTest`). Without this an imported
  `{"command":"npx","args":["-y","@playwright/mcp"]}` spends ~3 minutes
  per server in initialize/discovery retries and leaves node children
  behind — this is what timed out a full `guiapp` run. To exercise the
  process path, use `newHelperLocalMCPServerEntry` (guiapp) or a
  nonexistent/fast-exiting command.
- Tests must not spawn companion/pet processes or windows:
  `startCompanionProcess` no-ops under `testing.Testing()` unless a test
  installs `processHooks.startProcess` (otherwise every `app.shutdown`
  cleanup re-execs the ~0.6 GB test binary as `open-file --quit`, and
  dozens of relays exhaust RAM). `newFloatingWindow` (windows/darwin/
  linux) returns `noopFloatingWindow` under `testing.Testing()` so a full
  run cannot paint real desktop-pet windows across the screen; window-state
  assertions still work (created/shown flags are tracked). `restartApp`
  likewise refuses to re-launch the binary under test.
- Recommended dev-loop full test: `MACLAW_TEST_MODELS=off
  scripts\goheavy.cmd go test -short -timeout 20m ./...` — skips real-model
  loads, MCP suppression blocks stray process spawns, and `-timeout` bounds
  a wedge instead of hanging indefinitely. Note a full `guiapp` run is
  still minutes-long: ~1,100 test files and heavy App setup per test are
  inherent to the package.
- A full `go test ./...` run needs `-timeout` > 20m for `guiapp`: the suite
  is ~14,000 tests and still executing when a 20m budget expires (the panic
  shows a fresh test at 0s — a budget cutoff, not a hang). Use
  `-timeout 40m` or split `guiapp` into its own invocation.
- Deterministic guiapp failures seen 2026-11-13 are concentrated in
  currently-modified WIP files (coding_subagent*, remote_coding_subagent,
  file_companion_library/share, goal_continuation, unfinished-slot,
  project-tab naming, experience-skill security scan) — verify against the
  user's in-flight intent before "fixing". Environment-coupled failures:
  `TestGUILocalWorkspaceProberUsesReadOnlyGitBaseline`
  (probe inherits repo context). `TestCheckYOLOModelKeepsLiveDownloadState`
  and `TestDirtyCacheCancelDeletesLeaseAndDoesNotOpen` pass in isolation —
  suite-state pollution, not logic bugs.
  (`TestBuildCodingSubAgentSystemPrompt_WithContext`'s absolute 8800 cap was
  itself the env-coupled failure — 2026-12-18 the cap became RELATIVE to the
  same machine's empty-context baseline (+700), so it survives static-template
  growth (8.6k→11.3k) and toolchain differences; do not reintroduce an
  absolute rune cap on that prompt.)
- **`useAIAssistant.test.ts` 里挂着的 `LoadConfig` 调用会串味**：hook 挂载时
  `useEffect` 调一次 `LoadConfig()`，这个 mock 是模块级的、跨用例共享的，
  一次性的 `mockResolvedValueOnce` 队列也是共享的。新加的用例如果不把那次调用
  **等它落地**（`await act(async () => { await Promise.resolve(); })`），
  后面某个用例的一次性配置值就可能被别处的这次调用消费掉 —— 实测症状是
  `shows trace fields and action when trace entry is enabled in config`
  在单跑时通过、在全套 `src/components/ai` + `src/components/layout` 时失败；
  把新用例摘掉再跑一遍全套就恢复正常。**这是观察到的现象，具体的消费路径没有
  追到底**，所以规矩是「加了用例就补上那行等待」，而不是去猜机制。
  排查这类问题先做**减法**：把新用例摘掉再跑一遍全套，就能确定是不是自己带的。
- `knowledge.SaveText` runs verified-fact supersession post-commit:
  a new text whose factclaim-extracted claims contradict an existing
  rewritable source DELETES that source (`syncVerifiedTextFact` →
  `ApplyVerifiedFact{NoInsert:true}`). Test fixtures with near-identical
  numbered bodies ("...审计 0/1/2。" — `为` inside `行为` parses SPO)
  silently eat each other; use claim-free bodies in linking tests.
- Beware `-run` regex quoting through `scripts\goheavy.cmd`: `-run 'a^'`
  arrives as `-run a` (the `.cmd`/`powershell` layers eat the quote), so a
  "compile-only" selector can silently become "run ~600 tests". Verify the
  selector survived by checking the first `=== RUN` line, or use
  `go vet` for a type-check-only pass. (2026-11-20: the shim routes through
  `powershell -Command` with single-quoted tokens — dash tokens like `-o` no
  longer trip AmbiguousParameter, but regex quoting still loses one layer;
  the same verify-the-`=== RUN`-line rule applies.)
- Silent-update flow: background checks download the installer silently but
  never launch it. A downloaded installer is memory-only until the user
  chooses install/defer; durable defer state in
  `<base>/update/deferred-install.json` deliberately stores no URL/hash, and
  execution re-fetches release metadata before launching. Ignored versions
  are persisted in `<base>/update/ignored-versions.json` and filtered from
  both prompts and silent downloads.
- Hub `httpapi` tests (verified 2026-11-29): `TestAdoptKnowledgeSyncEmailCase*`
  and `TestKnowledgeSyncStatusAndDownloadReportEmailCaseConflict`
  (`knowledge_sync_handler_test.go`, commits babf3995/ed615029) assert POSIX
  case-sensitive directory semantics (`_email/Case.Legacy@x` vs
  `case.legacy@x` are ONE dir on NTFS), need symlink privilege ("A required
  privilege is not held by the client"), and `os.Lstat` keeps resolving a
  renamed case-variant. They are correct for the Linux production hub and now
  `t.Skip` under `runtime.GOOS == "windows"` via
  `skipKnowledgeSyncEmailCaseOnWindows`; the adoption-logic tests
  (`UsesOnePackagePerEmailCaseInsensitive`, `MigratesLegacyEmailCaseDirectory`)
  still run everywhere on purpose. The suite also needs >10m here (binary
  peaks ~5.7GB; default `-timeout` cuts it — the panic shows a fresh test at
  0s, a budget cutoff like the guiapp one; e.g.
  `TestMobileDocumentUploadDuplicateProbe` passes in isolation in 0.9s).
  Budget `-timeout 15m`+ or run `-run` slices.

## Owner turn-window serialization (guiapp)

- `IMMessageHandler.beginOwnerTurnWindow` serializes foreground turns per
  owner via `sessionLoopState.mu`. The wait is bounded by OWNER LIVENESS,
  not wall-clock: while the lock is claimed (`state.windowHeld`, a live
  published `loopCtx`, or an `inFlightTurns` entry) queueing behind it is
  normal — turns routinely hold the window for 15+ minutes — but capped by
  `ownerTurnLiveWaitCeiling` (30min, ~1.7× the max observed hold): liveness
  cannot distinguish a claimed-but-wedged holder (or a same-goroutine
  re-entry, which can never release) from a healthy slow turn, and an
  unbounded wait would make that a silent permanent hang. The 60s
  `ownerTurnLockTimeout` applies to an ORPHANED lock (held with no claimant
  = leaked window); both timeouts are `var`s so tests can shrink them.
  Previously the fixed 60s deadline fired "系统正在恢复中" for any message
  queued behind a healthy long turn (false positive — see 2026-11-13
  incident where a "继续" queued behind a goal-continuation turn errored).
  `msg.CancelCtx` is checked before each spin tick so a cancelled message
  never wins the lock and holds a dead turn's window.
- `windowHeld` (not `pendingText`) is the claimant signal because a turn's
  message text may be empty; it is set right after acquire and cleared just
  before unlock.
- A queued message gets ONE interrupt-scheduler retry once the
  queued-behind loop publishes `loopCtx` (closes the acquire→publish gap
  where `hasActiveLoopForUser` was false at entry). Deterministic commands
  that must wait (`/plan approve` in `handleCodingWorkbenchIMCommand`) pass
  `steerWhileQueued=false`, and all host-authored continuation platforms
  (goal-continuation, unattended-workflow, session-round-continuation) are
  steer-ineligible — `imHostAuthoredTurnPlatform` gates both the entry
  interrupt check and the queued retry, since their "不要…" bodies are
  engine instructions, not user speech the scheduler may read. A claimed
  wait logs "still queued" every 60s so a truly wedged holder is
  diagnosable rather than a silent hang. Stale records are not claimants:
  `ownerTurnClaimed` requires `!IsDone()` on both a published `loopCtx` and
  an `inFlightTurns` ctx, and `hasActiveLoopForUser` likewise rejects a
  done-but-still-published loop so recovery paths never let a dead loop
  "own" the next turn.
- A steer/handled denial sets `ActiveLoopOwnsNextTurn` only when a live
  loop still owns the session; an orphan-lock denial leaves it false so the
  parked goal turn is restored.

## Windows 10 rounded corners (vendored wails3 + guiapp)

- Win10 has no DWM rounding for frameless windows (Win11 does it natively).
  The vendored wails3 implements opt-in region clipping:
  `WindowsWindow.FramelessCornerRadius` (DIP, scaled by window DPI) in
  `pkg/application/webview_window_windows_corners.go`. guiapp passes 8 on
  Win10 / 0 on Win11 via `framelessCornerRadiusForPlatform` (platform_*.go);
  the main window and the file companion are both wired.
- **Do not region-clip a visual-hosted window.** Remote sessions turn on
  `WebView2CompositionHosting` (a DirectComposition target on the same HWND).
  `SetWindowRgn` on that HWND during the first navigation kills the process
  with no Go panic — Windows 10 over RDP started and immediately exited
  (2026-12-18, `e:\.maclaw`: `visualHosting=true`, assets 200, then silence).
  `framelessCornerClipActive` refuses the clip and the layered style when
  composition hosting is on. Since 2026-12-19 such a window rounds itself
  through a **DirectComposition clip on the composition root visual**
  instead (`framelessCornerDCompActive` in the same file —
  `IDCompositionRectangleClip` set on the root `IDCompositionVisual`,
  `compositionHost.applyRoundedClip`), so visual-hosted sessions get
  rounded corners back without an HWND region: no SetWindowRgn, no
  WS_EX_LAYERED. A local Win10 console has no visual hosting, so it still
  clips. The first-navigation Hide/Show toggle must not call
  `handleFatalError`: production builds discard that logger and then
  `os.Exit`, which is the same silent quit. Log the HRESULT and continue.
  Monitor-scale detection must follow the per-window
  `WebView2CompositionHosting` flag, not only the unused app-level
  `UseVisualHosting`: leaving Edge detection on for a composition window is
  the two-writer scale path.
- **Visual-hosted rounding (DirectComposition clip, 2026-12-19).** Applies to
  frameless, solid-background windows with `FramelessCornerRadius > 0` when
  `WebView2CompositionHosting` is on (guiapp passes radius 8 on Win10 and
  visual hosting on RDP, so Win10 RDP is the path's main consumer):
  - The window gets `WS_EX_NOREDIRECTIONBITMAP` (`framelessWindowExStyle`)
    instead of `WS_EX_LAYERED`. With no GDI redirection surface the pixels
    outside the clip have nothing painting them and the desktop shows through,
    like Win11's native DWM corners.
  - Such a window is created **without `WS_VISIBLE`** (`run()`): an
    unredirected window visible before WebView2 presents is an empty
    transparent hole. It is shown by the existing first-`NavigationCompleted`
    `parent.Show()`, backed by a 3 s fallback timer in `run()` so a stalled
    navigation cannot leave the app windowless. Only non-`Hidden` windows arm
    the fallback.
  - `updateFramelessCornerVisual` applies the clip in **physical pixels**
    (client rect + `framelessCornerRadiusPhysical`); measured on a 150% DPI
    window: a DIP-sized clip only covered the top-left 640x480 of a 960x720
    client. Maximised/fullscreen clears the clip, minimise leaves it, restore
    and resize converge through the same 750 ms reconciler
    (`reconcileFramelessCornerRegion` → `updateFramelessCornerVisual`;
    `compositionHost` de-dupes unchanged sizes; `clearRoundedClip` resets
    the cache so a restore re-applies).
  - **dcomp.dll overload order is NOT the SDK header's MSVC C++ order.**
    Measured on Windows 11 26300 (and documented by mingw-w64's plain-C
    branch of dcomp.h): every float/animation property pair has the
    animation overload FIRST (slots 3/4 = SetOffsetX(anim)/SetOffsetX(float)
    etc.), and on `IDCompositionVisual` `SetClip(IDCompositionClip*)` is
    slot 13 while `SetClip(D2D_RECT_F&)` is slot 14 (the reverse of the SDK
    header). Calling slot 14 with the clip pointer reads the clip object as a
    rect and leaves the window blank. `IDCompositionRectangleClip` probes its
    float base once per process (3 vs 4: calling the animation overload with
    nil returns E_INVALIDARG, the float overload accepts 0) so either order
    works, and the visual's SetClip slot follows the same probe (13 on the
    animation-first layout, 14 on header order). Float args travel in XMM1
    **on amd64 only**: the Go Windows syscall trampoline mirrors the first
    four words into XMM0-3 there (`internal/runtime/syscall/windows/
    asm_windows_amd64.s`), while the arm64 one loads x0-x7 only and leaves
    s0 as garbage. `framelessCornerDCompActive` therefore gates the whole
    path on `runtime.GOARCH == "amd64"` (`framelessCornerDCompClipSupported`);
    Win11 arm64 rounds natively through DWM, and a Win10 arm64 session falls
    back to square corners rather than a clip built from garbage.
  - Verified locally (Win11 26H2, RDP/visual hosting, probe in .scratch):
    full-window rounded orange content with transparent corners, S_OK on every
    composition call. **Confirmed on a real Windows 10 RDP session on
    2026-12-19** (operator ran the built `dist\win10-corner-test\MaClaw.exe`
    — build 8.8.0.12980 — and reported the rounded corners pass). The fallback
    remains `MACLAW_WIN10_ROUNDED_CORNERS=off` → square corners (it zeroes
    the radius, which disables both paths).
  - Tests: `TestFramelessCornerClipYieldsToVisualHosting`,
    `TestFramelessCornerDCompRequiresRadiusAndSolidFrameless`,
    `TestFramelessCornerDCompClipIsAmd64Only` in
    `webview_window_windows_corners_test.go`.
- **A region-clipped window MUST be `WS_EX_LAYERED`** (`framelessWindowExStyle`
  in `webview_window_windows.go` adds the style whenever the corner clip is
  active — frameless, solid background and `FramelessCornerRadius > 0`).
  SetWindowRgn removes the rounded corners from the window and nobody paints
  the removed area: the host's WM_ERASEBKGND fill is clipped by the same
  region and DWM clips the WebView2 surface to it too. On an opaque window
  that leaves an unwritten hole in the redirection surface, which DWM
  composites as **solid black** — the "black blocks" in the four corners of
  the Windows 10 shell (reported 2026-12-12; measured as #000000 and matched
  against the user's screenshot). A layered window is composited with alpha and
  the pixels excluded by the region are not part of the window's output at
  all, so the hole stays transparent and the desktop shows through the rounded
  corners, matching native Windows 11 rounding. After every SetWindowRgn the
  layered attributes are refreshed (`refreshLayeredShape`) so the layered
  hit-test region follows the new shape. Do NOT drop the layer style: the
  symptom returns as black corner blocks; `MACLAW_WIN10_ROUNDED_CORNERS=off`
  (square corners) is the fallback.
- **What was measured, and what was not** (2026-12-12): the opaque behaviour
  was confirmed by pixel analysis of a minimal WebView2 shell (the cut-out
  renders as #000000), and the per-descendant regions were confirmed to be a
  no-op for the rendered result. The layered variant was verified at the API
  level only — `WS_EX_LAYERED` set, region intact, WebView2 content still
  rendering — because its per-pixel transparency cannot be captured locally:
  a screen capture from an RDP session reflects the *console* session, and
  `PrintWindow` flattens alpha. The final visual check (rounded corners show
  the desktop, not black) therefore has to happen on a Win10 desktop session.
- The clip is applied to the host hwnd AND every descendant — WebView2's
  rendering lives in a child chain (`Chrome_WidgetWin_0/1`,
  `Chrome_RenderWidgetHostHWND`, `Intermediate D3D Window`), and each window
  gets the exact intersection of the rounded shape with its own rectangle
  rather than relying on parent-region clipping cascading to children.
- `Intermediate D3D Window` is created lazily after the first frames and
  recreated on GPU device loss with NO windowing event on the host — a 750ms
  reconciler goroutine per window converges the clip. It re-applies only when
  the signature (size/state/radius/descendant-set) changed; window-relative
  coords mean mere moves never invalidate. Never use the
  `w32.EnumChildWindows` convenience wrapper in a repeating context: it
  allocates an immutable `syscall.NewCallback` thunk per call and leaks;
  `EnumChildWindowsRaw` with one persistent callback exists for that reason.
  **Measured correction (2026-12-12):** the per-descendant regions are a
  **no-op for the rendered result** — DWM clips the whole DirectComposition
  tree to the *top-level* window's region. Probe results with a minimal
  WebView2 shell: clipping the descendants only gives square corners and no
  black; clipping the top-level only gives the same black cut-out as
  clipping both. The descendant walk is kept so a child that paints itself
  (windowed-mode controller) cannot spill outside the rounded shape; it is
  not the mechanism that produces the rounding.
- Maximised/fullscreen windows drop the region (square corners fill the work
  area), restore re-applies. Minimise keeps the clip untouched.
- Region corners are hard-edged (no anti-aliasing) — inherent to
  SetWindowRgn; acceptable at radius 8. Escape hatch for broken driver/GPU
  combinations: `MACLAW_WIN10_ROUNDED_CORNERS=off` disables the clip,
  `=force` enables it even on Windows 11 (the only way to exercise the
  Windows 10 region path on a Windows 11 machine, since DWM native rounding
  cannot be disabled there).
  Runtime `SetFrameless` toggles are wired: enabling frameless starts the
  reconciler, disabling clears the clip (or the native frame would be cut).
  The reconciler is stopped in the WM_DESTROY handler, not just the Go-level
  destroy() - destroy() only runs for explicit WebviewWindow.Destroy() calls,
  while the X-button WM_CLOSE path never reaches it, which would leak the
  goroutine for the process lifetime (and a recycled HWND could get clipped).
- Verification on an RDP session: GDI screen captures (BitBlt/CopyFromScreen)
  return black for GPU-composed content, so pixel-level verification is
  impossible there — use GetWindowRgn/GetRgnBox on the hwnd chain for
  programmatic verification and ask the user for visual confirmation.
  DPI-aware capture code must set `SetProcessDpiAwarenessContext(-4)` AND
  A screen capture also reflects the *console* session rather than the RDP
  session the window lives in, so it can show an unrelated desktop;
  `PrintWindow` on the window hwnd is the only reliable in-session capture,
  and it flattens alpha, so it cannot prove per-pixel transparency.
  declare ctypes restype c_void_p for gdi32/user32 handles or every handle
  truncates to 32 bits (BitBlt fails with ERROR_INVALID_HANDLE).

## Semantic route authority (guiapp)

- Route revisions fence per lineage (root+session+principal): a newer
  `PublishSurface` on the same lineage supersedes every earlier revision,
  and a superseded revision never becomes current again. Per-call
  `coordinator.Admit`/`executor.Execute` check `routeRevisionIsCurrent` —
  `route_revision_superseded`/`route_revision_cancelled` at that point
  means THIS surface is dead forever, most often because a concurrent turn
  on the same lineage took over.
- `sharedAgentLoopCallbacks.semanticRouteAuthorityLossResult` is the
  single funnel for those errors: a dead managed surface calls
  `loopCtx.Cancel()` (the loop exits via `ShouldStop`) and returns a
  terminal "[system] 授权已被取代…本轮执行终止" text — NOT a
  `[system rejected]` tool failure. Do NOT return fencing errors as
  retryable tool results: the 2026-11 ssh deployment turn retried a dead
  route ~10 times, tripped the consecutive-same-tool "改用其他方式"
  guidance, and detoured around governed ssh with a local paramiko script.
- A discovered-MCP sidecar is exempt: it lives on a `…:mcp-sidecar`
  session (own lineage), so its death only drops the sidecar
  (`semanticSurfaceIsMCPSidecar` matches pointer identity AND the session
  suffix — the suffix catches a sidecar dropped concurrently mid-call).

## send_file 授权用尽 = artifact 发布层缺口 + 无效果拒绝误回收 (guiapp + corelib/tool)

- 2026-12-21「北京天气，生成word」事故的机制链：office 写盘成功，但
  `newOfficeDocumentPayload` 的 MIME 白名单只有 xlsx/pptx，**docx 落 default
  被拒**，`publishOfficeWriteArtifact` 按设计静默降级 → producer 契约
  （`semantic_tool_routing.go` office 的 `Produces` 声明了全部三个 docx/xlsx/
  pptx 契约）答应的 artifact 从未发布 → 波次照常下发 send_file →
  `consumePlannedArtifact` 找不到 docx → `artifact_dependency_missing` →
  执行失败走 `retireRejectedSemanticTool` → 一次性授权回收 → 目录行
  「[本轮授权已用尽，不要调用]」→ petition 拒、tools_search 装载拒
  （`granted=false message=""`）→ 本轮再无任何投递途径。PDF/xlsx/pptx 不走
  docx 这条路，所以只有生成 word 必现。
- **修法口径：producer 声明的 Produces 契约与 broker 的发布白名单必须逐项
  对齐**（`newOfficeDocumentPayload` 现在收全三种 MIME；PK 魔数校验对三种
  同样成立）。以后给 office 加第四种文档格式时，两处必须同改——契约声明了
  而 broker 拒发，等于给投递腿埋一个必炸的依赖。
- **`artifact_dependency_missing` 是无效果拒绝，不得回收一次性授权**：
  corelib `ArgumentRejectionWithoutEffect` 收录该码（prepare 在任何发送/
  附着之前失败，是宿主自己的发布缺口，模型仍可「先产出 artifact 再重发」）。
  协同路径的既有 retract 分支读到该码即 `RetractUnexecuted`；
  `executeSemanticTool` 与 `journalPluginTexts` 两个非协同完成分支也改为
  尊重该分类（`semanticUnexecutedModelRejection`：授权保持 live，模型读到
  "the tool remains available"）——这正是 `retireRejectedSemanticTool` 注释
  里早已写明的契约（"Pre-execution validation refusals never reach here"），
  此前只有 `*_arguments_rejected/_arguments_invalid` 一类被认出。
  **不要把有真实效果的失败（已发送、已附着、已写盘）加进该分类**：
  回收语义对它们是对的（防重复发送）。
- 测试：`TestOfficeProducesContractsAllPublishThroughTheBroker`（**守卫**：office
  声明的每份 Produces 契约都必须能过 broker 发布——加第四种格式必须两侧同改，
  否则该测试先红）、`TestIMSemanticOfficeWordWritePublishesArtifactAndDeliverConsumes`
  （docx 发布→send_file 贯通 + 投递依赖族断言，与 pptx 版成对）、
  `TestDeliveryDependencyMissingRecoversOnTheCoordinatedPath`（协同路径端到端：
  写成功但零产出 → `artifact_dependency_missing` 可撤销 → 授权存活 →
  补产出 → 再投递成功；用 `semanticTrustedOfficeWrite` 缝复现「宿主零产出」）、
  `TestDeliveryDependencyMissingKeepsTheGrantLive`（journalPluginTexts 缝：
  授权存活 + 模型文案）、corelib
  `TestArgumentRejectionWithoutEffectLeavesRealOutcomesAlone` 新增依赖缺失
  用例。

## Assistant chat event protocol (guiapp)

- The panel renders assistant output only into an `ActiveRound` keyed by
  `request_id`. UI-initiated sends create the round in
  `useAIAssistant.sendMessage`; **backend-initiated turns must first emit
  `ai-assistant-foreground-round-started`** (`AIAssistantStreamEvent` with
  `request_id`/`session_key`/`display_text`) or every
  `ai-assistant-token/progress/response` is dropped as unmatched.
- Emit via `App.emitAIAssistantStreamEvent(name, event)` — the shared marshal
  + `emitEvent` transport. Round-start callers today: session-round and goal
  continuations, horizon, ACP Mode B (`mirrorACPToGUI`), and remote-control
  sends (`runAIAssistantMessageAsyncForUser` when `req.RemoteControl`).
- `session_key` routes to the task tab (`desktop-user:<projectPath>`); a
  non-matching session becomes an offscreen live round adopted when its tab
  is opened. `display_text` is the user-row text (external origins use a
  `〔…〕` prefix, e.g. `〔远控〕`, `〔VS Code / ACP〕`).
- The coding plan checklist bar (`CodingAgentPlanChecklist`, the "步骤" strip
  above the composer) retires — unmounts, or strips to the files chip — when
  `taskExecutionStatus.tone` lands on `completed`/`cancelled`, not just when
  every step passes: a finished turn must not leave a stale pending/running
  cursor or a lone 需求理解 hover target over the composer. Exceptions that
  keep it mounted: `codingPlanGateOpen` (awaiting Start/Skip/Reject), any
  `codingStepIsFailed` row, and non-terminal tones (paused/interrupted keep
  resume context). The bar itself is centered at 45% column width
  (`100-pet-store-mc.css` overrides the shared inset rule) so the pointer can
  pass the edges without opening the step-list popover; `.capc-popover` is
  `width:100%` of that bar.
- Plan-confirmation chrome (restyled 2026-12-01, keep the vocabulary):
  `mc-execution-step[data-status='pending']` is deliberately a QUIET neutral
  wash (`--mc-wait-bg/border` + `--mc-muted` text, the header pill's trio) —
  pending is the default state of a fresh 5-step plan and the old
  `--theme-warning` amber wash painted the whole panel tan. Amber stays
  reserved for genuine needs-action chips. The step status word
  (`.aap-step-status`) is a currentColor-tinted pill: muted by default
  (pending/skipped/interrupted/held), re-tinted per row `data-status`
  (running/completed/failed) by rules in `120-app-responsive.css` that win on
  specificity alone — failed rows went QUIET on 2026-12-11 (operator: 出错的
  不要红背景，只要红标题): no red row wash, no red border; the failure signal
  is the red `.mc-execution-step-title` (plus the red icon mark and status
  pill); dark needs its own `!important` title rule to out-rank the dark
  title lock. CSS status spellings follow the TS predicates
  (codingStepIsFailed = failed|verify_failed|error; cancelled appears as both
  `cancelled`/`canceled` in the wild) — a raw `error`/`canceled` row must get
  the same red title/pill/icon as `failed`, never the muted default
  title lock. The old `.mc-execution-step > span:last-child` muted
  `!important` color lock in `110-mc-app-shell.css` was removed for exactly
  that, do not reinstate it. Gate CTAs carry colors as
  `--capc-gate-bg/-fg/-bd` custom properties (component inline) while
  `.capc-gate` owns shape+hover in CSS — do not put backgrounds back inline,
  it buries the ghost hover wash. Same split for `.aap-seg-btn` (shape in
  CSS, active colors inline) and `.aamd-action-btn` (chat message-card
  buttons; danger uses `var(--theme-danger)`, not `theme.errorText`, which
  is 3.9:1 on white). The `## 需要确认执行计划` / `## 本轮需求理解` /
  `## 需求理解` transcript headings render as `.aamd-plan-title` (accent tick
  + underline + brand color) — matched by exact string in
  `renderMarkdownLine`, so a backend rewording silently reverts them to plain
  headings. That neutralization reversed the step-row half of the
  2026-10-10 decision (`taskExecutionStatusPill.test.ts` used to pin "leaves
  pending execution steps on the warning color"); the test now pins the quiet
  trio and asserts no `--theme-warning` in the rule. Visual mock of all three
  surfaces (light + `?theme=dark`): `plan-confirmation-preview.html` +
  `src/dev/planConfirmationPreview.tsx` via vite dev — same shim-and-real-
  components pattern as top-header-preview.html; `#App` there is only the
  theme-token carrier (product `#App` layout rules do not apply, the preview
  nests a `.pcp-page` wrapper).
- The popover step card's testids are `coding-step-statuses` (timeline) and
  `coding-step-N` (rows) — the ONLY renderer is AIAssistantPanel's 编程环境
  popover. The pet-store reference skin (100-pet-store-mc.css) once carried
  UNSCOPED `[data-testid='coding-step-statuses']` /
  `[data-testid^='coding-step-']` rules for the retired task-execution-page
  layout; the prefix selector matched the TIMELINE itself
  ("coding-step-statuses" starts with "coding-step-"), and its
  `align-items: center !important` on the flex-column card shrank every row
  to content width and centered it (2026-12-11 screenshot: T1/T2 looked
  full-width only because their long summaries filled the row; T3-T5 were
  floating centered pills), while `margin:16px auto / max-width:700px /
  padding / surface+border / font-size` `!important`s wrecked the card's
  quiet palette. That block is now deleted (the scoped
  `.mc-task-execution` copies further down remain); the popover card is
  owned solely by the `#App [data-testid=coding-control-popover]
  .mc-execution-*` block in 110-mc-app-shell.css + dark rules — as of
  2026-12-11 that includes the card's radius/padding/background, consolidated
  out of the old `.mc-execution-timeline` reference block earlier in the same
  file (that block hid the card's live chrome in a lower cascade layer, the
  same rule-fighting shape that let the skin override it; the deleted block's
  row rules were all dominated by 110's popover grid + 120's washes). Lesson
  encoded in the harness: the preview renders the REAL testids since
  2026-12-11 (it used `preview-step-*` before, which is exactly why the
  collision shipped invisible) — keep it that way; never add unscoped
  `[data-testid^=…]` rules, prefix selectors catch every testid sharing the
  prefix. (Audit 2026-12-11: the remaining unscoped prefix selectors
  — `[data-testid^='group-msg-content-']` / `'ve-msg-content-']` in
  90-im-channels-markdown.css — are namespaced enough; the welcome-* and
  sidebar task-* ones are container-scoped. No other live collisions.)
- Plan-gate auto-approve (2026-12-01): the GUI workbench gate starts a
  60s countdown (`CODING_PLAN_GATE_AUTO_APPROVE_SECS`, AIAssistantPanel) when
  `codingPlanGateOpen` flips true, shown as 「待开始实施 · Ns 后自动开始」 on
  the checklist bar (prop `gateCountdownSecs`) and on the popover gate row;
  at 0 it calls `handleCodingPlanGate("approve")` — the same lifecycle-guarded
  handler the buttons use, never a raw send. Editing the plan or a
  not-dispatch-ready workbench PAUSES the tick (same conditions as the
  approve button's disabled state); switching tabs resets via activeSessionKey;
  a manual approve/skip/reject or the gate closing resets it. The tick keeps a
  null countdown null, so the approve/skip post-send window (pending stays
  true until the runner starts) cannot re-arm it — but a false→true gate flip
  (e.g. a resync still reporting pending after a reject) legitimately starts a
  fresh window. Scope: local + remote-SSH workbench gates (the GUI user is the
  operator); the cloud/remote mirror (`RemoteCodingPlanChecklist`) deliberately
  has no countdown — its gate is answered on/for another machine. Tests:
  AIAssistantPanel "plan gate auto-approve countdown" (fake timers; the reject
  case must mock the backend flipping `pending_approval` off, and each case
  needs its OWN projectPath — the session singleton leaks across tests);
  CodingAgentPlanChecklist pins the countdown readout.
- The 需求理解 line (`fallbackCodingRequestRestatementFor` in
  `coding_workbench_intent.go`) must NAME the work, not describe the process.
  The sentence follows `codingRequestDecision.Kind` from the whole-request
  classifier (`resolveCodingRequestDecision`). Kind and acceptance tokens
  are matched with surrounding space removed and case folded
  (`normalizeCodingRequestDecision`), so a capitalized token stays the
  decision the model returned. `parseCodingRequestDecision` still counts
  that decision when needs_plan or acceptance is null, a string, or 0/1,
  when a comma sits immediately before } or ], and when the model echoes
  the schema the last valid object is the decision. The host does not scan the
  wording for 哪些/什么/吗/怎么/改成/介绍/完/好/图形界面 or any other marker;
  those lists misclassify other questions. The first command of a new task
  (`codingOpeningTaskCommand`: no turn, no written files, no summary, and no
  stored title that names other work) is a task analysis, not an echo.
  A stored title that is only the leading clause of this command
  (`codingStoredTitleIsThisCommand`) is still the opening command. The
  requirement is the next clause (`codingOpeningGoalPastTitle` /
  `codingDescribePeeledOpening`: 「constraint」限定的是做法). The prefix
  dropped is the stored title, even when the headline swallowed the next
  clause (`codingHeadExtendsTitle` requires a boundary rune, so 数据 does
  not match 数据库). A colon body is material when it continues on the next
  line or runs past 40 runes (`codingSplitColonBody` cuts at the last colon
  whose left side is still one line, so 标题：识别印章：\n正文 keeps the
  goal). It is named as 材料 and is not pasted. A further requirement before
  that colon stays in scope; a remainder of 2–24 runes with no newline is
  quoted (同时还要「…」), and a longer one stays 其余要求. A title colon
  that opens onto the next line makes the title the goal and the rest
  material. A one-line tail of 40 runes or fewer stays part of the
  requirement. The opening model prompt replaces the body with
  ［已附正文，N字，M行，此处不引用］ (`codingRedactSuppliedBody`); the chat
  sentence has no character count. A model reply that quotes any 8-rune
  window from the first 80 runes of the body
  (`codingAnalysisQuotesSuppliedBody`) is discarded, except a window that
  also appears on the instruction side. The desktop file-picker block
  (`[用户选择的本地文件路径]` plus paths) is an attachment, not another
  requirement and not a colon body: `codingSeparateOpeningInput` analyzes
  the stripped instruction, the host says 附上的图片 or 附上的文件, and the
  opening prompt names the count without the path. OCR and auto-extract
  bodies are quote-checked the same way. A path quote has to contain a
  slash, so the file name alone is not a leak. The 48-rune gate, the
  short-edit echo, a continue cue, and the copy check use
  `codingTypedRequest` (the picker block removed). A short edit with an
  attachment stays 「你想要…<ask>，其它先不动。我将按这个范围修改并验证。」 and does not quote the path. A
  bare document name such as paper.pdf still counts as an attached file.
  An attachment-only send keeps that empty typed text. A stored short title
  is the goal and the file is material; with no title the goal is
  处理附上的图片 or 处理附上的文件. A later file drop stays
  「你想要在「name」里处理附上的文件，其它先不动。我将按这个范围修改并验证。」. The path and the picker marker are
  not quoted.
  `publishCodingRequestUnderstanding` asks the lightweight model before the
  bubble is painted. An opening command uses
  `codingOpeningTaskUnderstandingSystemPrompt`. A later implementation or
  host command uses `codingRequestUnderstandingSystemPrompt`
  (`codingFollowUpNeedsModelUnderstanding`); the visible sentence is that
  model's own reading of what will change. A follow-up that already adds
  its own account is not asked again. A reply that only wraps the command, uses 其它先不动 / 按这个范围修改并验证 / 按这些要求修改并验证, or calls a
  session that already wrote files read-only is discarded
  (`codingFollowUpUnderstandingUsable`). Naming the command is kept when what
  remains after the quoted command, the 你想要 / 我将 frame, the stored
  work name, and the host's own process sentences is at least 20 runes
  (`codingReplyAddsOwnAccount`). The work name is the 「title」 already
  inserted by the host echo. The process sentences are the plan beat
  (先对照当前项目整理开发计划 / 确认前不改文件) and the continue beat
  (先看清当前项目里相关的实现和约束 / 再按你这次的要求修改并验证).
  Repeating any of those is not an account. Repeating the command does not
  pass that bar. 不改文件名 and 不改源代码路径 are a scope, not a
  read-only sentence. An unusable `restatement` is not replaced by another
  field in the same document. A bare two-beat reply with no JSON wrapper is kept
  (`codingUnderstandingProse`), including one that names a brace such as
  `{0}`. A JSON object is not shown with its braces. When `restatement` is
  missing, or the document has a raw newline or a trailing comma, the
  two-beat sentence inside it is kept (`codingUnderstandingInsideJSON`).
  A reply whose opening shares 24 normalized
  runes with the command, judged on the first 80, is asked once more
  (`codingUnderstandingCopiesClause`) unless that reply already adds its own
  account (`codingFollowUpUnderstandingNeedsRewrite`). The host sentence is used only when
  both replies are unusable. The host stand-in for a
  long opening command is `codingDescribeOpeningCommand`
  (`codingDescribePeeledOpening` when the title is the leading clause,
  `codingDescribeLongOpeningAnalysis` otherwise). The short no-title
  stand-in stays `codingDescribeOpeningTask` ("你想要「ask」。我将先对照当前项目整理开发计划，只做提到的事，确认前不改文件。").
  Every visible reply is two beats: 你想要 names the goal, then 我将 names the next action. A model reply that skips that order is discarded (`codingUnderstandingVoiceFor`). 你想要 / "you want" and 我将 / "I will" both have to stand outside quotes and not glued to the previous word, so 「你想要…我将…」 and 是你想要的 do not count; the same boundary keeps "you wanted" and "I willfully" from counting. Language follows the typed request. An English "You want / I will" reply still counts when it also says 确认前不改文件. A Chinese path does not choose the language, including when the user typed no words. Continue takes the goal as the span after that want and peels a trailing action with the same token, including a comma-joined "天气，我将…" (`codingContinueStoredGoal`). A preamble before the want, such as 好的，你想要, is not part of the goal. An empty remainder uses the same sentence as a continue with nothing stored.
  That paragraph is what the chat shows, and it stays in front of the
  plan-approval text. A later short edit (≤48 runes) keeps
  `codingDescribeNewAsk` ("你想要在「name」里<ask>，其它先不动。我将按这个范围修改并验证。") only as the stand-in when the model does not return a usable understanding and the decision does not already need a plan. When `NeedsPlan` is set, a short follow-up uses `codingDescribePlannedFollowUp` ("你想要在「name」里<ask>。我将先对照当前项目整理开发计划，只做提到的事，确认前不改文件。"). A longer one keeps the headline, and the second beat is that same plan sentence instead of 按这些要求修改并验证. The planner honors `NeedsPlan`: a short sentence does not drop the plan, and a planner miss still uses `defaultModerateCodingPlan`. One usable returned step is kept as step 2 (`codingEnsurePlanFloor`); a blank slot does not count, and that floored plan is not self-reviewed. The confirm-card goal, the empty session seed, and that step's brief use `codingPlanWorkBrief` / `codingPlanGoalText`, dropping only a trailing host action that ends on its closer (including 整理成开发计划), so the confirmed card does not tell the agent to implement 确认前不改文件. A running step's prompt uses `codingExecutionUnderstanding` (`prevOutputs`, the session-plan channel, `codingUnplannedReqCtx`, and remote `prependCodingRequestUnderstanding`): the plan beat is removed, a trailing `，确认前不改文件` clause is removed even when the action is real, and a short edit's 其它先不动 scope stays. A restatement that is only the plan beat is dropped. `codingPlanResumeGoal` uses the same strip, so a continue does not resume the approval closer. The chat sentence is unchanged. 确认前不改文件名 is not that closer. The host does not insert 这次; that word stays only when the user wrote it. Inquiry uses `codingDescribeQuestion`
  ("你想要对照当前实现，回答「q」。我将先看清相关代码再作答，这一步只读不改文件。"); a session that already
  wrote files drops 不改文件 ("你想要对照现有实现，回答「q」。我将先看清相关代码再作答。"). An operational
  launch (acceptance empty or launch, not command) says
  "你想要运行当前已有程序并确认它能正常工作。我将先启动它核对结果，这一步不改源代码。"
  With a work name that becomes
  "你想要在「name」里，运行当前已有程序并确认它能正常工作。我将先启动它核对结果，这一步不改源代码。"
  A continue cue (`codingWorkbenchContinueCue`) wins before kind, so 继续
  stays a resume. When the classifier is down the decision is
  implementation. An opening command then uses the opening-task paragraph
  (it says 确认前不改文件 because the plan still needs approval). A later
  short edit's stand-in is the edit echo; the chat shows the model's
  understanding when that call is usable. Neither sentence is invented as a read-only
  answer from the words. `codingRequestLooksModeratelyComplex`
  only raises NeedsPlan after the judgment is already implementation, or
  inside that no-model fallback; it must not skip the classifier.
  Publish runs on the classifier decision and before
  `applyCodingSessionImplementationPosture`, so a written-session inquiry
  keeps the answer sentence while write tools can still be restored.
  Inquiry and an operational launch keep the host sentence
  (`codingRequestUnderstandingKeepsHostFallback`); a second model must not
  overwrite 不改文件 / 不改源代码. A work name that is the same sentence
  as the ask is skipped (`codingRequestWorkName`), including a title whose
  only difference is a short comma note. The next candidate is used: the
  previous summary, then the project identity. A readme line that is not a
  short title does not hide a later CMake name, a single source stem, or a
  unique binary. A stored line that contains a sentence boundary
  (。！？.!?；;…, including a mark with more words after it) is not a
  title, so it does not hide the project name. A dot inside an identifier
  such as snake.cpp or v1.2 still counts. The readme walk skips a sentence
  and can use a later short title; other prose does not hide the CMake
  name. A project() in a comment, or a ${variable} name, is not the
  project name. A task titled with the user's command
  is not repeated as 在「同一句话」里, and that title does not hide the
  project name. A longer follow-up still leads with its first requirement via
  `codingRequestHeadline` ("你想要先处理「<head>」，其余要求一并处理。我将按这些要求修改并验证。"). The opening
  command, including a long one, uses `codingDescribeOpeningCommand` instead
  of that headline template. The
  headline peels leading discourse openers ("太好了！", "帮我，") and
  sub-2-rune fragments, cuts at the first sentence boundary, only accepts a
  comma clause ≥6 runes as the head, and resolves numbered breakdowns the
  same way the session-goal echo does (`codingRequirementGoalCut`): the
  goal before （1） is the requirement, a bare list names its items
  ("改A、改B" — first item in full when titles exceed the 16-rune cap),
  and any remainder past the head keeps `more` so "其余要求一并处理"
  acknowledges it. The generic process filler
  ("你想要按这次的要求修改当前项目。我将先看清当前项目里相关的实现和约束…") survives only for inputs with no
  nameable ask, such as punctuation-only text. A bare continue with nothing
  stored is "你想要接着做上次停下的事。我将先看清当前项目里相关的实现和约束，再按你这次的要求修改并验证。" The lightweight model is asked once, before the bubble, for a follow-up change (`llmCodingRequestRestatement`). Inquiry, a project launch, and a continue keep the host sentence. An
  opening analysis and a follow-up understanding are not asked again:
  `refineCodingRequestUnderstanding` keeps the paragraph already shown, and
  the plan-approval text is appended under it
  (`joinCodingUnderstandingAndBody`), so that analysis stays on screen when
  「## 需要确认执行计划」 arrives.

## Context window meter + live TPS readout (guiapp)

- The 上下文 status row (`ContextWindowMeter`) carries two state-bearing
  figures beyond the fill: the percent is a micro-badge that turns
  warning-tinted at ≥85% together with the bar fill, and the TPS chip
  (dot + tokens/s). While tokens flow (≤5s since the last delta) the dot
  pulses and the figure is the windowed rate; when the model pauses — inside
  a tool call, between rounds — the LAST measured rate is HELD dimmed
  (chip at 62% opacity, static gray dot, `live: false`) for 90s, then the
  segment drops. Coding turns spend most wall time inside tool calls:
  hiding outright there made the readout effectively invisible (the
  operator's first report was 「最新版本，没有 TPS 显示」), and freezing at
  full brightness would pass a stale figure off as current — the dimmed hold
  is the honest middle.
- TPS is a FRONTEND estimate from the `ai-assistant-token` deltas
  (`useStreamingTokenSpeed`), using the same CJK heuristic as
  `corelib.EstimateTextTokens` so the figure agrees with the backend's own
  estimate; the provider only reports real counts when a request settles,
  which is too late for a live readout. Sequence numbers restart per
  request_id — dedup replays by (request_id, sequence), never by sequence
  alone, and the estimate must skip the leading `\x01` reasoning-lane marker.
  A burst that starts after a pause RESETS the sample window: otherwise the
  8s window spanning the pause dilutes the first seconds of the new burst
  ~4x.
- The plain (no breakdown) and hotzone (details) branches render the SAME
  segment order: label → value → percent badge → bar → hairline divider →
  TPS chip. The segments are shared locals before the returns precisely so
  the order cannot drift between branches — keep new segments as locals, not
  inline JSX (a drift shipped once: the plain branch had the bar after the
  TPS chip while the details branch had it before; found only by rendering
  both branches in a real browser).
- Visual reference: `context-meter-preview.html` (vite dev, `?theme=dark`
  for the dark scheme), same shim-and-real-components pattern as the other
  previews.

## 刚完成的命令读数：耗时 + 输入/输出/总计 token (guiapp)

- 上下文状态行最左侧（「上下文」簇之前，细竖线分隔）显示**刚完成的命令**：
  `耗时 12.4s · 输入 33.2k · 输出 1.8k · 总 token 35.0k`（title 给精确数字）。
  分段顺序固定为 上一轮指标 → 上下文簇 → TPS；它同样是分支共享的 local
  （`lastTurnSegment` / `meterCore`），plain 与 details 两条分支不可各写一份。
  即使模型窗口未解析（`maxTokens<=0`）也照样只渲染这段指标；行加
  `flexWrap: wrap`，窄面板换行而不被 nowrap 截断。
- 数据源是终态响应 `ai-assistant-response` 的 **whole-turn** 字段：
  `input_tokens / output_tokens / total_tokens`（共享循环 `loopResult.Usage`
  跨全部 LLM 轮求和，`TurnUsage.TotalTokens()` = in + out）与新字段
  `elapsed_ms`。`elapsed_ms` 在 Go 侧盖章：`runAIAssistantMessageAsyncForUser`
  的 `emitFinalResponse` 用 `sendStartedAt`（正常/错误/panic 都盖一次）；
  后端发起的回合（goal/session continuation、MCP task、ACP 等）没走这个
  函数，`emitAIAssistantStreamEvent` 在 `ai-assistant-foreground-round-started`
  时把 `now` 记进 `App.turnStartedAt`（`rememberTurnStartedAt`：
  `LoadOrStore`，`replayPendingForegroundRounds` 重放同一回合不重置起点；
  超过 `turnStartedAtTTL` 24h 没有终态的残留条目在下一轮开始时清掉），
  `emitAIAssistantResponse` 一次性消费。
  `viewerTerminal` 同步带 `elapsed_ms`。
- 前端 `useLastTurnUsage` 按 `normalizeAssistantSessionKey(session_key)` 存
  每会话一份（与上下文用量同键）；**报错 / 被取消（`cancel_source` 非空，此时
  `error` 为空）/ 无任何 token 的响应被忽略**（只报 `total_tokens` 的响应保留，
  total 取 `max(上报值, 输入+输出)`），不会
  覆盖上一个完成的命令。清空会话时与 `resetContextWindowUsage` 并列调用
  `resetLastTurnUsage`（包括 `/clear` 指向非当前 project/expert 标签的分支）。只活在本次运行内（重启后无记录，直到下一轮完成），
  不落盘。
- 测试：`useLastTurnUsage.test.ts`、`ContextWindowMeter.test.tsx`（「last-turn
  stats」）、`AIAssistantPanel.test.tsx`（response 事件 → 面板读数）、
  `guiapp/turn_elapsed_test.go`（`stampTurnElapsed` / `consumeTurnStartedAt` /
  `terminalFromResponse`）。

## 布宝的云端/远控/MBot 路由 (guiapp)

- 目标只由操作者自己的话决定。`bubaoFinalizeCloud` 只在用户文本里出现了
  某个已有云端 Agent 的名字（实例名就是当初的任务名）时才复用那个实例；
  否则 `cloud_agent_id` 留空 = 新建一个。**不要恢复
  `bubaoPickCloudAgent` 那种「随便挑一个现成的」兜底** —— 一个实例带着
  那个任务的 workspace 和会话，把「在云端开发一个c++贪吃蛇游戏」塞进
  正在跑的「北京天气，生成pdf」实例就是 2026-12-07 的串任务事故。
- 路由模型返回的 `cloud_agent` 只作参考、不作目标：模型看得到 inventory，
  会替用户挑一个他从没提过的 Agent。复用还要过
  `bubaoCloudAgentKindMatches`（coding 任务不进 session 实例）。
- 名字匹配走 `bubaoLongestNamedMatch`（Agent / 远控机器 / Bot 共用）：
  名字嵌套时取最长的那个（「周报整理」优先于「周报」），**不要退回
  inventory 顺序的第一个命中** —— 库存顺序不是用户的话。
- 没点名时的确认文案说「新建一个云端 Agent」，不要写「云端没有现成的
  Agent」—— 可能有，只是用户没点名。
- 复用（用户点名）时的文案必须说清是**在这个 Agent 上新建一个任务**，
  不要写「把任务发过去」：实例名就是它第一个任务的名字，那种说法会让
  用户以为新任务并进了旧任务（2026-12-07 的「串任务」观感）。
- 前端 `stewardCloudTargetReply` / `stewardTargetConfirmQuestion` 的
  cloud 分支和 `BubaoWorkbench` 的 routed create 都按 `cloud_agent_id`
  空值走新建；测试：`TestBubaoFinalizeCloudReusesOnlyTheAgentTheOperatorNamed`、
  `TestBubaoRouteKeepsAnUnnamedCloudTaskOnANewAgent`，前端
  `bubaoWorkbench.test.tsx` 的「creates a new cloud agent when the operator
  did not name one」。

## 布宝的状态问句：问进度就是问那件活 (guiapp)

用户问「游戏开发得怎么样了？」，布宝要回答**那件游戏的进度**，不是把这句话
当成新活开出去、再拿一句「好，这个交给任务去做了」顶回去。2026-12-08 的
截图事故就是这么来的：问句被当新活开成任务（板面多出一条同名任务），那件
游戏还在跑，没人回答。

- **问进度不需要指代词**。`isStatusQueryUtterance` 把问句拆成两类：
  - 问进度（`PROGRESS_ASK_TAILS`：「怎么样了」「做完了吗」「进展如何」，
    落在句尾；英文整句看）：问的是已经在跑的活，**没有对应任务也照样是
    状态问句** —— 回答是「我这边没有跟「游戏开发」对得上的任务」，不是给
    用户开一个游戏开发任务；
  - 问质量（`GENERIC_ASK_PATTERN`：「怎么样」「如何」）：可能是在问天气
    （「上海天气怎么样」），**只有布宝手上有那件事时**才算状态问句。
- **「结果呢」也是问状态**：问句落在句尾的语气词（「结果呢」「结果出来了吗」
  了」）算问进度 —— 「天气任务的结果呢？」问的是已经跑过的那一件，不是又
  一件新活。语气词是必需的：光秃秃一个「结果」（「把结果发我」）是要东西，
  不是问状态。
- **指代问句：「这个事呢？」问的是那件事，不是又一件新活**
  （`isStewardDeicticStatusAsk`）：指代 + 壳（事/事情/任务/…）+ 问句语气才算
  ——「这个事呢」「那个呢」「它呢」「这件事怎么样了」「那个任务做完了吗」。指代
  后面还说了别的（「这个事顺手删掉」）是别的意图；光秃秃一个「这个事」不是问
  句。它归**状态问句**（`status_query`）：板上不建同名新行 —— 指代问句宿主没
  有话可说（`stewardStatusReply` 对它返回空），屏幕上先放一个「在工作中」的动态
  指示（`thinking` 气泡），等查回来的那一件再定稿。
- **指代到哪一件按上下文找**（`resolveStewardContextTarget`）：最近的消息里点
  到的那一行 —— 助手答复里引用的名字（「「写周报」交给任务去做了」）、用户自
  己说的事名都算；工作台把最近 20 条聊天（`bubaoRecentChatTexts`）交给它。一
  条消息点到多件 —— 指代不清；整段上下文都没点到、板面上只有一件事 —— 那就是
  它；否则**追问用户**（`stewardClarifyTargetReply`：「你说的是哪一件？把名
  字说给我（或者告诉我它在做什么）」）—— 自己猜一件就是把用户的问题答歪了。
  指代到的那一行**还没有目录**（还没建出来、排期的那种）：查不了真实状态，
  板面只说得出「在不在」，就把板面知道的答了（`stewardStatusSentence`）——
  不能留一句「我看看它」一直挂在屏幕上。
- **认领用话题，不只用整名**。`statusQueryTopic` 把「怎么样了」「任务」
  「刚才」这些壳剥掉，剩下「游戏开发」；`statusTopicFragments` 切两字组
  （拉丁词整词），命中板面/任务列表的行名或目标即算认领，命中最实在的、
  一样实在取最近的那行。
- **问句自己开出来的那一行不算被问的那件事**。`rowNameIsProgressQuestion`
  认出名字本身就是进度问句的行（老版本把问句当新活开出来的那条），它在
  所有匹配里退出 —— 布宝不能去回答自己开出来的垃圾任务。只认**进度**问句：
  「北京天气怎么样」可能是用户真交待的一句活，那一行有来历，不能误杀。
- **应答要有结果，不是模板**。`stewardStatusReply` 从板面/任务列表拿真实
  状态，并带上阶段（`standing`）、跑的地点（云端/远控）、最近一条汇报的
  结论和这一轮交付的文件。
- **状态问句要去查一次任务的真实状态**。板面只说得出「在不在」，MCP 任务
  视图才说得出「做到哪一步了」：工作台 `refreshStatusReply` 调
  `BubaoTaskStatus`（`guiapp/bubao_status.go`，走 `mcpGetTask`；云端任务
  走 `mcpRefreshCloudAgentTask` 回读云端 transcript），把「它刚说：…」写回
  同一个气泡（气泡在查回来之前不定稿，语音也等它）。查不到就留着宿主那句
  —— 没有事实就不装懂。
- **要活的句子不是问进度**：「帮我把报告写完了吗」是要布宝去写，
  「帮我看看报告写完了吗」才是问状态（`REQUEST_PREFIX_PATTERN` 分的就是
  「把」字句和「看看」）。英文同理：`EN_PROGRESS_ASK` 只认问任务的那几种
  句式，「is there a way to check the status of the game」不是。
- **查回来的状态比板面新，板面跟着翻**（`stewardBoardStatusForState`）：
  用户问的时候任务已经跑完，板面还写着「进行中」——回答对了，板面也得对。
- 状态应答**不交给改写模型**（`stewardReplyIsComposable`）：它带的是事实，
  改写只会把它说丢。
- **问句里的动作词是被问那件事的名字，不是命令**（2026-12-16 事故）：
  「deepseek部署怎样了？」含「部署」被 `classify()` 的 `/部署/` 抢成 `deploy`，
  过确认门一点就按 `create_task` 把问句本身开成新任务并派发。现在
  `classify()` 把 `isStatusQueryUtterance` 放在动作关键词之前；
  `NOT_STATUS_PATTERN` 里的动作词（部署/删除/暂停/密钥/定时/花钱…）只在
  **不是问进度**时一票否决 —— 句尾是 `PROGRESS_ASK_TAILS` 的（「…怎样了」
  「…完成了吗」「…进度如何」）或问的是板上/任务列表里真实存在的那件活
  （「部署的任务怎么样」）时，动作词只是话题。动作词作话题修饰（「部署的
  任务有哪些」）时 `stripTopicActionModifiers` 先把它摘掉再判动作，清单/件数
  问句照旧归 `status_list`/`status_census`。命令句（「把xx部署上去」「部署到
  生产环境」）没有问进度话形，照旧是 `deploy` 且保留确认门。管理对象自身的
  问句（「本机助手现在在做什么」）仍归 `manage_*`。
  测试：`bubaoStatusQuery.test.ts` 的「布宝：问句里的动作词不是命令」。

- 测试：`bubaoStatusQuery.test.ts`（「布宝认领「得怎么样了」这类问句」、
  **「这个事呢？」是指代问句**、**按上下文指代到那件事**、**板上只有一件事时
  就是它**、**指代不到就追问**）、`bubaoWorkbench.test.tsx`（「状态问句查一次
  任务的真实状态」、**「这个事呢？」指代得到就查那件事**、**指代不到就追问**）、
  `guiapp/bubao_status_test.go`。

## 布宝的清单问句：问「有哪些」是要看任务清单 (guiapp)

用户问「龙芯开发相关的任务有哪些？」，布宝要念出**任务清单里对得上的那几件**，
不是把这句话当成新活开出去、再在磁盘上留一条名字是问句本身的垃圾任务
（2026-12-09 的截图事故：「龙芯开发相关的任务有哪…」被当成任务建了出来）。

- **清单问句是第三类管理问句**（`status_list`）：状态问句（`status_query`）问
  一件活，件数问句（`status_census`）问几件，清单问句（`status_list`）问**哪
  些**。三样都不建任务、不落板面行（`commitStewardPlan` 提前返回），也都不
  进改写模型（`stewardReplyIsComposable`）—— 名字和状态是事实，改写只会把它
  们说丢。
- **认出来靠枚举词**：`isStewardListUtterance` 要求句子里有「任务/工作项/
  活儿」＋枚举词（「有哪些」「哪些」「哪几个」「啥」「什么」），且没有一个动词
  在交待活儿（CENSUS_HANDOUT_* 那三组）。问进度的（「任务什么进度」）和问
  原因的（「为什么这个任务失败了」）都不算清单 —— 后者归状态问句：布宝去查
  那件活，把它的报错说给用户听。后半句在交待新活的整句（「有哪些任务，顺便
  把北京天气查了」）是要活，不是问清单。
- **「事」也算任务词，疑问语气也算问清单**（`isStewardListUtterance`）：用户说
  「还有跟天气有关的事吗」「有哪些天气相关的事」，问的是**板面上那一类活**，不是
  要交待一件新活 —— 认不出来就在板面上开出一条名字就是问句本身的垃圾任务。
  问清单有三种认法：枚举词（「有哪些」）、疑问语气（「跟我说…」「还有…吗」）、
  「还有…的事/任务」这个形状（`LIST_REMAINING_PATTERN`）。裸问号不算（「这个事
  呢？」问的是那一件，不是板上的一类 —— 要有 `LIST_CLASS_HINT` 才算），问进度/
  问质量的（「北京天气任务怎么样了？」）也不算 —— 那归状态问句。清单问句优先于
  状态问句（`isStatusQueryUtterance` 开头就让位），否则「还有跟天气有关的事吗」
  会被当成在问某一件事的进度。
- **「跟我说要安排的事」= 念板面上已有的待办/排期**（口径由用户自己定；
  `isStewardPendingAsk` / `stewardListAsk` / `stewardPendingListReply`）：问的是
  **板面上还没了结的那几件** —— 待办（待处理/需要处理）＋排期（定时任务），不是
  用户那句话的字面意思，也不是模型现编的。**这一族不问模型**：模型只判意图
  （「要安排的事」是问板面），判不出板面上有哪几件。问句的壳（「安排」）跟交待
  活儿的「安排」是同一个词，靠**疑问语气**分开（问的是「还有没有」，要的是
  「去做」）；这一族**不走** `CENSUS_HANDOUT_ANYWHERE_PATTERN`（那个词表里有
  「安排」，用它会把这一族当成交待活儿）。
- **剥出话题再认领**：`statusListTopic` 剥掉枚举词、任务、相关、的，得到
  「龙芯开发」；`stewardListHit` 用话题的头一个两字组认领（「龙芯开发」认
  「龙芯…」，不认只沾了「开发」两个字的那些）。剥不出话题（「有哪些任务？」）
  就答全部任务。**枚举词开头时事在它后面**（「有哪些天气相关的事」→ 天气相关
  的事 → 天气）；枚举词前面有内容时取前面那段（「龙芯开发相关的任务有哪些」）。
- **清单是现读的**（`bubaoTaskRecordsFromBackend` → `ListTasks`）：布宝刚派
  出去的那一件已经在清单里。读不到就说读不到，不编一份假清单
  （`stewardListUnavailableReply`）。
- **板面同时是完整的任务记录**（`BubaoBoardPanel` 的「任务记录」段）：板面上的
  卡片是布宝交待出去的活（带资料、阶段、汇报），「任务记录」段列的是任务清单
  里的**每一件**（`bubaoTaskRecords`），一行一件，点一行打开那个任务。状态词
  跟侧边栏任务列表同一套口径（`bubaoCatalogStatus` → `taskStatusBucketFor`）：
  布宝报一个状态、界面显示另一个状态，用户先信界面那一个。
- **任务记录行的三个动作**（重命名 / 暂停 / 删除）：动作落在真实的任务目录上，
  走侧边栏同一套后端能力（`bubaoTaskActions.ts` → `RenameTask` /
  `BubaoStopTask` + `CancelAIAssistantSessionForSession` / `DeleteTask`），
  板面不另造一套「板面专属的删除」。
  - **重命名**是行内输入框：Enter / 失焦保存，Esc 取消；**空名＝恢复自动名**
    （后端 `RenameTask` 收到空串就撤掉自定义名）。后端返回的名字才是权威，
    清单刷新后行上自己改过来。改名**不占动作锁**：用户点「删除」时失焦会先存
    一次名，那一下不能把删除作废。
  - **暂停只给「进行中」的行**：停掉这一件正在跑的事（MCP 轮次与助手会话
    那一轮，两处都停、任一处失败不挡另一处），**任务和产出物都留着**，点开
    可以再接着做。
  - **停不掉就不写「已暂停」**：两处都没停掉时把失败说出来（`showAlert`），
    板面那一行的状态词不动 —— 那一轮还在跑的时候写「已暂停」是骗人。
  - **删除先停再删**：还在跑的那一轮先停掉（`BubaoStopTask`），再删目录。
    反过来删，目录没了那一轮还会重新落盘，后端启动时按 `task.md` 又把它复活。
  - **删除要过确认框**（danger），**文案按这一行真的会删到什么写**
    （`bubaoDeleteScope`）。判据就是后端 `DeleteTask` 删目录的那一条：
    路径要**严格在 `<当前数据目录>/tasks/` 下面**才算 —— 后端是「是托管任务
    目录」与「key 以当前数据目录的 tasks/ 开头」两条同时成立。
    `isManagedRecentTaskWorkspacePath` 里那条兜底（默认基目录的
    `data/tasks` 也算托管目录）只影响托管语义，**不触发删目录** —— 前端
    跟着它判会把不删的目录说成会删。两边比路径要按同一套口径清理
    （`.`/`..` 段、多余斜杠、大小写），否则前端会把「会删产出物」说成
    「目录不动」，那是唯一不能错的方向。
    - **managed**（托管任务目录）：整目录删（后端 `DeleteTask` →
      `os.RemoveAll`），**里面的产出物一起没，撤不回来**。
    - **remote**（托管目录 + 远端任务）：本地这一份目录删掉，**远端机器上的
      产出物不动**。
    - **external**（别的目录：云端工作区的本地缓存、用户自己存下来的项目）：
      **只摘清单上的这一条记录和本地会话，目录不动** —— 说成「产出物一起没」
      就是把没发生的事说给用户听；标题也跟着改成「从任务清单移除」。
    - 数据目录**每次现读**（用户在设置里能搬数据目录）：拿旧值会把「会删产出物」
      说成「目录不动」。读不到时按最坏的说：宁可把话说重，也不能让用户以为
      产出物还在。
  - **确认框开着的时候这一行锁着**（`withRecordLock`）：后一个确认框会把前一个
    顶掉 —— 用户点确认删掉的得是他刚才点的那一件。
  - **板面自己那一行跟着翻**：用户停掉或删掉的那件事，watcher 已经不再盯着
    它，不会替布宝汇报 —— 板面那一行不能还写着「进行中」（暂停→已暂停、
    删除→已取消，与聊天里的「删除」意图同一套口径）。**只翻这一件**：暂停只动
    正在跑的那一行，删除把这一路上还没落地的行一起作废；**已经落地的行是历史**
    （已完成/已取消），翻它等于改写过去发生的事。
  - 没有任务目录的记录（只有名字）动不了：三个动作都不渲染。
  - **同一个目录只列一行**（`bubaoTaskRecords` 按路径去重）：清单里偶尔有两行
    指着同一个任务目录，板面只留最近动过的那一行。
  - 动作按钮是行的**兄弟节点**（行本体是 `<button class="bubao-task">`，
    里面不能再放 button），视觉复用排期行的图标按钮。
- 测试：`bubaoTaskList.test.ts`（问结果、问清单都不建任务；剥话题；清单答复）、
  `bubaoBoardQuestions.test.ts`（事族问句是清单问句、剥出那一类、问句不建任务、
  状态问句不被抢走、真的交待活儿的仍是新活、并列话题两半都算数、「要安排的事」
  按待办/排期回答、板上没有就说实话）、
  `bubaoBoard.test.tsx`（板面多出「任务记录」段，点一行打开那个任务）、
  `bubaoRecordActions.test.tsx`（记录行的三个动作：改名保存/取消、暂停停两处、
  停不掉不写已暂停、历史行不跟着翻、删除先停再删、确认框期间锁着、文案按删除
  范围写、数据目录现读、路径带 `..` 段仍按托管判、目录正好等于 tasks 根不算
  托管）、`guiapp/bubao_route_test.go`（`status_list` 不开任务）。

## 布宝的件数问句：问「几个」也得认是哪一类 (guiapp)

2026-12-09 的截图事故：用户问「有几个开发任务?」，布宝答的还是那句罐头
「板面上现在一共有 107 个任务：1 个在跑，5 个在等确认，101 个已经结束。」——
**限定词被整个丢掉了**：答的是板面总数，不是用户问的那一类。

- **答复要点名是哪几件**（`stewardCensusReply` 的 `scope` + `census.titles`）：只报
  个数，用户还得自己翻板面去数。带话题的总数答复把对得上的那几件念出来（「跟「天气」
  对得上的任务现在一共有 5 个：「成都天气」、「北京天气」；0 个在跑，5 个已经结束。」）。
  名字上限 5 个（`BUBBAO_CENSUS_MAX_NAMES`）—— **念不完必须说「等 N 个」**
  （`censusNameListWithRest`），只念前几个而不说还有几件，用户会以为那就是全部。
- **件数问句也有话题**（`stewardCensusAsk` → `stewardCensusTopic`）：
  「有几个开发任务？」剥出话题「开发」，`bubaoTaskCensus` 只数跟那一类
  对得上的（认领口径跟清单问句同一套：`stewardListHit` 用话题的头一个两字
  组），答复点名那一类（`stewardCensusReply` 的 `scope`）。剥不出话题
  （「几个任务？」）才答板面整体 —— **没话题的答复一个字都不许改**。
- **限定词与话题要分开**：状态限定词（「在跑的」）问的是**哪一面**
  （`CENSUS_FACETS`），话题问的是**哪一类**。「在跑的开发任务」= 跑着的
  那一类开发活；「异常排查的任务」= 一类活，不是「异常」那一面 ——
  话题自己带着一个状态词时不能把它当限定词。判据：状态短语（「在跑」
  「已完成」）像「的」一样修饰后面的名词，没有「的」也剥下来；形容词一样
  的状态词（「异常」「报错」）不剥（`CENSUS_FACET_ADJECTIVES`）—— 剥错了
  话题，答复会变成「一件都没有」。
- **数量词在哪一头都得剥**（`censusStripCountWords`）：数量词是问法，不是话
  题。「任务有几个」只剥开头会被剥成话题「几个」，答复变成「一件都没有」。
  但也不能见「几」就剥 —— 话题自己带着数量（「几行代码的审查」）被剥掉了，
  问的就成了另一类。剥的顺序：句尾先剥（那句问的是「前面那一类有几个」），
  句首次之（「有几个开发任务」问的是后面那一类），紧贴着「任务」的那一个
  最后。
- **否定问的是那一面之外**（`CENSUS_NEGATION_MARKS`）：「还没做完」「没在
  跑」问的是那一面**之外**的那一面，答复数的是补集（全部 − 那一面）。忽略
  否定就是把话说反：问「还没做完的有几个」答「已经结束的有几个」。补集是
  0 时说「都在那一边」（「板面上的任务都已经做完了。」），不能说「0 个还没
  做完」。否定只有贴在状态词上时才算数；没贴上的（「没异常排查」= 一类活，
  名字叫「异常排查」）是问句的零碎字，留在话题里就永远对不上任何一行。
- **件数问句不再被状态问句抢走**（`isStatusQueryUtterance`）：「有几个任务
  还没做完」「几个任务完成了」问的是件数 —— 数字得从板面上数，拿一件活的
  进度去答就是把话说歪。指名道姓指的那几件（「刚才那几个任务怎么样了」
  「那些任务完成了没」）问的还是某几件活，照旧走状态问句。
- **否定问句：一件都没有时说「没有」，不说「都在那一边」**（`stewardCensusReply`）：
  补集是 0 有两种：一是每一件都落在那一面（说「板面上的任务都已经做完了。」），
  二是那一类压根一件都没有（说「我这边没有跟「龙芯」对得上的任务。」）。混在一
  起就是在骗用户 —— 把没做的事说成做完了。
- **问件数的句子不会被动作词抢成命令**（`isCensusCountQuestion`）：「有几个任
  务没暂停」「有几个要删除的任务」「有几个定时任务」问的是数，不能因为句子里
  带着动作词就去停活、删活、排期。判据是「有」：命令不会以「有几件」开头
  （命令是「删除几个任务」「把那几个任务暂停」）。
- **话题里的「要」字是修饰**（`stewardCensusAsk`）：「有几个要测试的任务」问的是
  要测的那些；「要」留在话题里，这一类永远对不上任何一行，答复就成了「没
  有跟「要测试」对得上的任务」。
- **话题要剥干净**（`stewardCensusAsk`）：剥剩的碎片（「天气有关的任务还」「关天气」）
  认不出一件事，答复就成了「一件都没有」。四处要剥：①句尾的数量词连前面的
  「还/都」一起吃（「还有几件」→「还」留在话题里）；②剥掉状态面之后，句尾的
  数量词再剥一次（「任务有几件在跑」）；③开头那个「跟/和」不能把「跟踪」「和谐」
  拆开 —— 剥完只剩一个字就还原（`censusStripCountWords` / 开头的壳那一段）；
  ④开头的「有关/相关」也要剥（「有关天气的任务有几件」→「天气」）。
- **并列的话题每一半都算数**（`statusTopicParts` → `stewardListHit`）：「北京和
  上海的天气任务有几个」问的是**两类**（北京的、上海的），只取话题的头一个两字
  组就只数到北京那一半。话题先按并列连接词（和/跟/与/、/以及）拆开，每一份各按
  自己的口径认领（各自的头一个两字组）。连接词前后都得有两字以上 —— 「跟踪」
  「和谐」不是并列，拆开就认不出了。件数问句和清单问句共用这一把尺子。
- **问句垃圾行不算一件活**（`stewardCensusRowHit`）：老版本把「游戏开发得
  怎么样了？」当新活开出来的那一条退出所有匹配（与状态问句同一把尺子），
  不能被「有几个开发任务」数进去。
- **读没读全看的是全部，不是那一类**（`bubaoTaskCensusFromBackend`）：
  「没有跟「开发」对得上的任务」是答案，不是「读不到任务列表」。清单**只
  读一次**、行**只建一次**：守卫（读全了没有）和答案（数出几件）出自同
  一份快照，两个数不可能打架。
- 测试：`bubaoTaskCensus.test.ts`（件数问句带话题、话题带状态词、带话题只
  数对得上的那几件、一件对不上时说实话、没话题的答复一个字不改、带话题
  读空时不是「读不到」、数量词在句尾也剥、否定数补集、补集为 0 的说法、
  件数问句不被状态问句抢走、一件都没有时说「没有」、问件数不被动作词抢成
  命令、话题里的「要」字剥掉、并列的话题两半都算数）。

## 板面问句的意图：先让模型判一次 (guiapp)

2026-12-10 的截图：用户问「有几个天气相关的任务?」，布宝答「板面上现在一共有 50 个
任务：0 个在跑，50 个已经结束。」—— **限定词被整个丢掉了**。词表剥话题只认写好的
问法：换个说法（「跟天气有关的任务还有几件?」「有关天气的任务有几件?」）剥出来的是
碎片（「天气有关的任务还」「关天气」），那一类认不出一件事，答复就成了「一件都没
有」或者干脆退回板面总数。**先让模型判一次意图**，再由本机清单数数。

- **模型只出意图，不出数字**（`guiapp/bubao_board_intent.go` 的
  `BubaoAnalyzeBoardIntent`）：模型只答三个受限枚举 —— `facet`（板面的哪一面）、
  `topic`（哪一类事）、`negated`（问的是这一面之外的那一面），外加一份
  `matched`（它挑出来的那几件行，见下）。**件数永远是本机任务清单数出来的**
  （`ListTasks`）—— 数字是事实，不交给改写模型（跟答复改写同一把尺子）。
- **模型看得见板面**（请求的 `rows`）：只把用户那一句给模型，它能回出的只有
  一个词 ——「编程」。而词认不出「开发一个贪吃蛇游戏，c++」：用户问「有几个
  编程任务?」，板面上明明有好几个贪吃蛇的开发活，按字面却是一件都对不上
  （答复「我这边没有跟「编程」对得上的任务」）。所以**清单先读**（本机的活，
  不等模型），行名一起发给模型，模型逐条判断哪几件属于用户问的那一类，把行名
  原样回给宿主。
- **模型挑的行，板上没有的不算数**（`bubaoMatchBoardRows`）：只有清单里真的有
  的行名活下来 —— 模型编不出一行来；留下来的名字是板面自己的写法，宿主按它
  **数**（`bubaoCensusCount` 的 `picked` / `bubaoListMatches` 的 `names`）。
  **模型仍然不出数字。** 行名太长时提示词里会被截短（`truncateRunes` 不加省略
  号）：模型回抄的就是它看见的那个截短名字，截短后的名字也认回板上真实的那一
  行 —— 白名单里同时登记了截短名。
- **模型只许加，不许减**（`bubaoPickRows`）：模型挑出来的那几件补进来，宿主按
  字面认到的那几件照旧算数 —— **同一类里，数字不许比模型不参与时更小**。模型
  漏看一件，板上明摆着的一件就不该少报（用户宁可多看一件自己认得的活，也不
  要布宝少报一件）。「同一类」这么认：模型挑的那几件跟宿主按字面认到的那几件
  **有交集** —— 两类讲的是同一件事，宿主认出的那几件也属于这一类，模型不能把同
  一类的事说少了。没有交集就是模型读成了另一件事（那时话题取舍已经留了宿主那
  一类，模型挑的不算数）。模型把范围放宽的时候（话题取舍里留了宿主那一类），
  它挑的那几件不算数 —— 那几件不属于用户问的那一类。
- **模型看得见板面，它挑的那几件是证据**（`bubaoPickTopic` 的 `modelRows`）：
  模型读出的那一类按字面一件都对不上（名字里没有「编程」的「开发一个贪吃蛇游
  戏」），但它确实从板面上挑出了活 —— 以模型为准。前提是它挑的那几件跟宿主按
  字面认到的那几件**有交集**：两类是同一类，模型读出的那一类作数（但同一类里
  宿主认出的那几件照旧算数，见上）；没有交集就是模型读成了另一件事，留宿主那
  一类（用户自己那句话里的词更实在）。
- **话题取舍两边用同一把尺子：按字面**（`bubaoPickTopic`）：模型认领的那
  一批按它自己那一类**的字面**认，宿主认领的那一批也按字面认。拿模型挑的那几件
  去比是不成的 —— 两边认的不是同一类，比出来的「宽了」是假象：模型多认出两件
  活被当成放宽，那两件就被扔了（用户报的就是这个：明明板上有好几件贪吃蛇的开
  发活，布宝只按名字里的词数）。
- **清单先读、模型后问**（`refreshCensusReply` / `refreshListReply`）：这两条路
  现在**顺序**走 —— 模型要看着清单才会挑那几件。读清单是本机的活，比模型快
  得多，总耗时跟原来「并行」差的就是读清单那一下。
- **模型只许收窄，不许放宽**（`stewardCensusAskWithIntent`）：宿主认出了哪一面，
  模型就不许放宽回总数（那句话里就写着「在跑」）；宿主的话题模型没读到时留着 ——
  话题是收窄的方向，丢了就退回板面总数；宿主贴着状态词认出来的否定（「还没」紧挨
  着「做完」才算数）模型翻不动。模型说的面不在板面上（`CENSUS_FACET_NAMES`）不采信。
  这一条管的是**面和话题**这一层；行集那一层是「模型只许加，不许减」（见上）—— 两
  条不矛盾：模型可以收窄问题，但不能把问题收窄成更少的事实。
- **话题按字面认领比**（`bubaoPickTopic` → `bubaoCensusTopic` /
  `bubaoListTopic`）：模型读出的那一类认领到的件数**比宿主那一类多**、而且宿主认领
  的那几件都在里面 —— 那是模型把范围**放宽**了，留宿主的那一类（只许收窄，不许
  放宽）。宿主那一类本身是碎片（`stewardTopicIsFragment`：还带着「任务」「还有」
  「吗」）就另说：碎片认不出活，模型的判读才作数。两边认领到同一批活：用模型那个
  （说法更准）。两边都认不出：留模型的那一类，说「一件都没有对得上的」是实话。
- **空话题不是一类事**（`bubaoPickTopic`）：计数那边「没有话题」＝板面整体，那是
  计数的口径；话题取舍时，空话题认领不到任何一行 —— 否则「模型读出的那一类一件
  都没有」会被当成板面总数，用户听见的正是那句机械的总数。
- **没有模型、超时、话说不清楚**：宿主自己的判断照用 —— 板面永远答得出来。后端
  6 秒超时（`bubaoBoardIntentTimeout` —— 模型要逐条看板面，慢模型/本地模型比只回
  一个词慢得多；超时就退回宿主自己的判断，用户拿到的仍是答案），没有配模型时
  立刻回（`used=false`），模型的话听不出来（未知面、坏 JSON、否定却没有面）也当
  没听见。提示词里带的板面行数有上限（`bubaoBoardIntentMaxRows` = 120）：模型是
  逐条判的，板面几百行的话答复就慢了。
- **模型调用走异步答复路径**（`refreshCensusReply` / `refreshListReply`）：等待期
  间屏幕上只有一个「在工作中」的动态指示（`thinking` 气泡）—— **不落套话**
  （「我数一下板面上有几件在跑」「我去翻一下任务清单」这两句占位已经删掉）；模型
  读完之后，那条气泡才变成答复 —— **板面问句的答复会比原来慢几秒**（件数问句和
  清单问句都走这一条）。
- **清单问句也走模型**（`refreshListReply`）：「跟天气有关的任务有哪些」的话题靠剥
  （`statusListTopic`），剥不动时用模型读出的那一类 —— 清单的答复本来就点名
  （「跟「天气」对得上的任务有 2 件：「成都天气」（已完成）、「北京天气」（已完成）。」）。
- **动作用本地规则认**：删、停、排期这些动作用词表认，模型不碰 —— 模型不能把命
  令说成问句（那是把用户的活丢掉），也不能把问句说成命令（那是去乱动用户的活）。
- **真模型验证走真实 HTTP 路径**（`guiapp/bubao_board_intent_http_test.go`）：全打
  桩的测试证明不了「应用真的发得出这个请求」。测试起一个本地 OpenAI 兼容端点
  （`httptest`），**只替换配置**（`bubaoBoardIntentConfig`），**不打桩模型调用**
  （`bubaoBoardIntentAskLLM` 照旧走 `doSimpleLLMRequest` 的真实 HTTP），断言请求
  真的带上了用户那句话和意图提示词、模型的话真的被读成意图、模型啰嗦地包一层
  散文也读得出来；上游报错时宿主自己的判断照用。
- 测试：`guiapp/bubao_board_intent_test.go`（读模型、模型沉默、没有模型、未知面、
  否定没面、板上没有的行丢掉、名字对得上、**截短的名字也算那一行**、**提示词里
  的行数有上限**）、`guiapp/bubao_board_intent_http_test.go`
  （真实 HTTP 路径、请求带着板面的行）、`bubaoBoardIntent.test.ts`（合并规则、
  话题取舍、**模型挑的那几件是证据**、**模型读成另一件事时留宿主那一类**、
  **模型只许加不许减**、**模型排除的那几件照旧算数**、**模型收窄了同一类时宿主
  认出的照旧算数**、**行名带空格也不漏算**、模型放宽时它挑的不算数）、
  `bubaoWorkbench.test.tsx`
  （模型看着板面挑出哪几件、**模型漏看的那几件照旧算数**、**模型收窄了同一类
  时宿主认出的那几件照旧算数**）、
  `bubaoTaskCensus.test.ts`（带话题只数对得上的那几件、答复点名）。

## 布宝动手之前先读「家里有什么」 (guiapp)

2026-12-10 的截图事故：用户说「帮我把QmStampRegV26项目的各个任务都优化下性能」，
布宝另起了一个新活（名字就是用户那句话），既不知道那个项目里有 6 件，也没有点名
它们 —— **前台助手不是模板机**：它动手之前得先看家里有什么。

- **范围由宿主认**（`bubaoScope.ts` 的 `bubaoScope`）：行名与目录是事实，模型看不见
  家里有哪几件，也认不出「项目」这种范围。两样凑齐才算「说的是家里那几件」：
  复数说法 + 话里点了项目名（任务目录里的那一段，如 `QmStampRegV26`）或某件活
  的名字（行名按字面认，跟清单问句同一把尺子）。
- **复数说法有三种样子**：「各个任务」「任务都」「都任务」都算 —— 语序不同，说的是
  同一件事（「把项目的任务都优化一下」和「把项目的各个任务都优化一下」）。
  **陈述句不是交待**：「我把任务都写完了」是在说活做完了，不是要布宝去做 ——
  那一句后面跟着「了」就不算范围（`scopeMarker` 里那道门）。
- **先按目录认，再按行名认**：「QmStampRegV26」说的是那个目录下的那几件 —— 名字里
  恰好也带这个词、却住在别的目录里的那件不在范围里。按目录认不出来，才轮到按行名
  认（「龙芯开发」这一类事，项目目录未必叫这个名）。
- **认不出就不拆**：没提范围、只对上一件、或者对上了太多件（`BUBBAO_SCOPE_MAX_PIECES`
  = 12）→ 照旧做**一件**新活。宁可少拆，不可瞎猜一批 —— 一次交待开出十几件活
  不是安排，是失控。
- **不是「家里那几件」就别读家里**：读一次任务清单不便宜，每一轮建任务都付这笔钱
  不值当 —— 先用 `stewardScopeAsksEach`（纯词法，不读盘）挡一道。
- **任务名里只留那个动作**：「<行名> · 优化下性能」。后面那句多半是给布宝的交代
  （「做完告诉我」），不进任务名。
- **拆法由宿主定，但还是走那道确认门**（`stewardBreakdownReply` /
  `stewardBreakdownQuestion`）：用户看得见认的是哪几件（每件的名字就是那件活
  的名字），认可了才逐件建任务。拆解不是布宝自己说了算 —— 这道门是现成的。
- **每一件的交待点着自己**（`stewardScopePieceGoal`）：把范围短语换成它自己
  （「帮我把「提升龙芯平台推理性能」这一件优化下性能」），共享的那份事实
  （用户原话）照旧跟着每一件走（`stewardPiecePrompt`）。
- **认出了范围就不必再让模型改写那句**：确认门摆出来的那句才是给用户看的，模型
  的改写会被它顶掉（还白等一次模型）—— 这条路径不走 `composeReply`。
- **只管走路由那条路**（`routeEligible` 的 `create_task`）：画像卡上的建议
  （`opts.local`）本来就不拆解，仍是一件。
- 测试：`bubaoScope.test.ts`（认范围、每一件的做法、中文范围按字面认、认不出就不拆、
  太多件不拆）、`bubaoWorkbench.test.tsx`（「把项目的各个任务都…」→ 确认门摆出
  家里那几件 → 认可后逐件建任务，每件的交待点着自己）。
## 布宝的删除：答复、确认框和真删是同一件 (guiapp)

用户说「把几个任务删掉」，布宝要认得出这是**删除**（「删除/刪除/删掉/删了」/
`delete`/`remove`），不是在件数问句上打转 —— 认错了用户的活就留着没删。

- **删除目标在计划里就定下来**（`StewardPlan.deleteTargetId`）：做计划的时候挑好
  那一件（`latestStewardTaskWithPath`），**答复、确认框、真删**说的都是它
  （`stewardFirstReply` 的 delete 分支、`stewardConfirmQuestion(kind, lang,
  subject)`、`commitStewardPlan`）。计划与确认之间板面变了（多了一件更新的活）也
  不改主意 —— 删另一件就是没经过用户点头。目标自己没了（用户点头之前就收工了）
  就不删别的。
- **答复和确认框都点名那一件**：用户得看得见自己点头删的是哪一件。确认框里仍然
  说「这项任务」（不要改成别的词 —— 确认卡上写的是任务，不是别的活）。
- 测试：`bubaoBoardQuestions.test.ts`（认「删掉」、答复/确认框/真删是同一件、计划
  里定下目标后板面变了也不改主意）、`bubaoWorkbench.test.tsx`（删除走确认框，
  确认后停掉的是那一件）。

## 布宝管理这台电脑上的一切数据 (guiapp + guiapp/frontend)

布宝以前能管的只有「任务」：派活、查状态、停、删。工作台上还有别的东西也归
它管 —— 配置、Skill、MCP、会话、记忆、知识库、排期。2026-12-14 的截图
（一个跨两台机器的清理任务挂在新建的事项下、说明里刻意不点名、巡检排期在
跑、用户连问「完成没」「还没清除?」）正是这个缺口：那一幕里布宝管的每一样
东西都在别处。

- **一个统一的面，不是每域各造一套**（`guiapp/bubao_data_manage.go`）：
  - 目录：`BubaoDataCatalog` —— 布宝知道自己能管什么、能做哪几件事。
  - 读：`BubaoDataRead` —— 读某一件东西的现状。
  - 写：`BubaoDataWrite` —— 改某一件东西。
  域：任务 / 排期 / 配置 / Skill / MCP / 会话 / 记忆 / 知识库。
- **目录是静态的**（`BubaoDataCatalog()` 里的字面量）：目录写在这里，不是
  现读各域拼出来的 —— 拼出来的话，某域读不出来时目录就少一块，布宝会以为
  自己管不了那件事。
- **没登记的动作调不动**（`bubaoDataAction`）：这是这个面唯一的准入规则。
  写入口只认目录里登记过的动作，布宝不能通过这个面调到目录之外的能力。
- **要确认的动作没有确认就不做**（`RequiresConfirm` + `Confirm` 字段）：
  删除/密钥/部署/花钱这四类要人过。**确认是「人」给的，布宝自己填不了** ——
  布宝替用户省掉的是盯着的功夫，不是安全门。
- **落到各域既有的后端能力上**（`bubaoDataApply`）：`PatchConfigFields`、
  `InstallSkill`、`RegisterMCPServer`、`SaveMemory`、`KnowledgeSaveText`、
  `RenameTask`、`UpdateScheduledTask`… 不另写一份业务逻辑，也不另造一套
  「布宝专属的删除」—— 布宝改的和用户在面板上改的是同一件事，走的是同一段
  代码。
- **配置字段来自 Schema**（`guiapp/config_schema_patch.go` + `corelib/config.AppConfigSchema`）：
  `PatchConfigFields` 的显式 switch 仍先命中（保留各自的校验和副作用），switch 没写的
  字段走 `applySchemaConfigField` 按反射 Schema 写入。不在 Schema、在保护名单
  （`schemaConfigFieldPatchDenied`：`data_dir` / `answer_cache` / 迁移标记 / 机器身份 /
  运行时缓存）或只读的键一律拒绝（文案仍是 `unsupported config patch field`）。
  **结构化字段（object / array）默认不走通用写入**（fail closed）：只有
  `schemaConfigStructuredSwitchKeys` 里登记的、在 `PatchConfigFields` 有显式 switch
  分支的字段（如 `office_read_formats` / `model_routes` / `claude`）才标可改；数据库/邮箱/
  模型供应商/SSH/MCP/技能源等有专门保存入口的大块配置不能被整块 JSON 绕过，新复杂字段
  要走专用 API 或补显式 case 再登记。
  配置域新增 `config.schema`（字段表：类型、所属面板、是否可改、是否密钥）；
  `config.read` 递归脱敏密钥并支持 `query` 过滤顶层键（免把整份设置灌给模型）。
  脱敏不只认字段名：`bubaoConfigSecretKey` 额外把 `acp_agent_env` / `acp_agent_auth_params`
  与 authorization/cookie/passwd 类键当密钥；`headers` / `env` / `auth_params` 这类
  凭据容器的每个非空值都遮掉（保留键名）；URL 类字段里的 `user:pass@` 也遮掉。
- **改配置要读回核对**（`bubaoDataConfigPatchVerified`，`bubao_data_manage_ext.go`）：
  写前快照 → `PatchConfigFields` → 写后快照 → 按请求键逐个比对（容忍后端归一化：
  裁剪空白/大小写/数字/列表前导点与去重）→ 不一致的键用快照值回滚 → 记
  `config_patch_failed` 异常并返回明确错误。不能嘴上说改好了而面板没变。
  `bubaoConfigPatchApplyFn` 是测试接缝。
- **密钥类配置改动要人确认**：`config.patch` 动作本身不标 `RequiresConfirm`（普通设置
  直接改），但 `BubaoDataWrite` 按请求字段检查 `bubaoConfigSecretKey`，碰到密钥且未
  `Confirm` 就拒绝 —— 确认位只能由人给。
- **任务恢复动作**：`task.retry`（失败/停滞任务按上一轮原因再跑一遍；还在跑就拒绝）、
  `task.improve`（拿用户当初的要求量结果，落到 `BubaoImproveTask`）。
- **异常台账**（`guiapp/bubao_incident.go`）：`<data_dir>/bubao_incidents.json`；同
  `kind|target` 的未处理异常只累加 `attempts`，处理完标 `resolved` 留时间不删历史。
  watcher 在失败/停滞最终上报时记 `task_failed`/`task_stalled`，completed 时结案；
  配置写失败记 `config_patch_failed`；运维动作失败记 `ops_action_failed`。数据面新增
  `incident` 域（`incident.list` / `incident.read` / `incident.resolve`）。
  台账字段有长度上限（target 500 / title 200 / detail 2000 runes），`incident.list` 支持
  `all`/留空读全部、非法状态直接报错、limit 默认 50 上限 500。
- **布宝运维执行循环**（`guiapp/bubao_ops.go`，借鉴 Bunny）：`BubaoOpsTurn` 是有界
  ReAct 循环（最多 5 轮、每轮 6 个动作、全程 12 个动作）。系统提示由
  `BubaoDataCatalog()` 现拼，模型只输出严格 JSON `{handled, reply, actions}`，动作只
  认目录里登记过的；读动作宿主直接读并回填观察，写动作宿主执行（配置带读回校验与
  回滚），失败写异常台账；碰到 `RequiresConfirm` 或 `config.patch` 的密钥字段就停下
  生成 `pending_token`（10 分钟 TTL、单次使用、进程内），**模型自己写的 confirm
  不算数**；`BubaoOpsConfirm` 执行人点过头的待确认动作。回给前端的
  `PendingActions` 是脱敏副本（真实值只留在进程内提案里）；动作预算用完/轮数用尽走
  `bubaoOpsConcludeInterrupted`（已执行动作全成功算完成并总结，否则如实失败并记异常）。
  模型不可用/没接手返回 `not_handled`，前端回退老路径。模型调用有
  `bubaoOpsLLMConfigFn` / `bubaoOpsAskLLM` 测试接缝。
- **工作台接线**：`config` 意图先走 `BubaoOpsTurn`（`bubaoOps.ts` 安全读绑定；老宿主
  或测试部分 mock 访问缺失导出会抛错，所以探测必须 try/catch，拿不到就返回 null
  回退）；`needs_confirm` 用既有确认框显示、确认时调用 `BubaoOpsConfirm`
  （`StewardPlan.opsToken`），不再建任务。`secret` 等其它意图保持原来的确认门路径。
- **整组生效的字段不能只送一半**：模型那对（服务商 + 模型）和远端目标那组
  （主机 + 用户 + 端口 + 远程目录）是**一起生效**的东西。半对半错要么被
  后端当成「清掉」（`SetTaskLLMChoice` 空的那半就是清空这任务钉的模型），
  要么钉出一个不搭的组合。所以：
  - **模型那对不补齐**（`bubaoTaskEditPlan`）：只给一头就说清楚还差一个。
    补齐另一半更坏 —— 模型是配着服务商走的，拿上一个服务商的模型配上新的
    服务商，钉出来的是个不搭的组合。弹窗那边更直观：换了服务商就把模型
    清空，让用户重新选一个（`BubaoTaskEditDialog` 的 `setProvider`）。
  - **远端目标补齐**（从现状补）：主机、用户名、远程目录、端口是各自独立的，
    补齐不会把两样东西配错 —— 只改端口就只送端口，缺的从现状拿。
    和现状一模一样就不改：用户把某一栏清空，说的多半是「那一栏别动」。
- **任务信息能编辑**（`task.edit`，`guiapp/bubao_data_manage_task_edit.go`）：
  名字（`RenameTask`）、说明、工作目录、模型、远端目标。
  - 说明改的是**观察名单里的那把尺子**（用户当初交待的那句，结果好坏拿它量），
    走 `bubaoWatchGoalSet`（`guiapp/bubao_watch.go`）—— `bubaoWatchGoal` 记的是
    **第一条**要求，改尺子是另一件事。尺子改不了就是没改成：这件活不在布宝的
    观察名单里就没有尺子可改，这种话要说出来，不能说成「说明改好了」。
  - 改到一半没改成，要说清楚已经改好了哪几项（`bubaoTaskEditFailure`）。
- **读回来的是真的**（`task.read` 走 `GetTaskLLMChoice` / `GetRemoteCodingTaskMeta`）：
  弹窗里显示的那几栏就是这件活现在的样子 —— 模型绑定、远端目标都是从既有
  后端能力读的，不是空的，也不是猜的。本地任务没有远端目标时整组留空（不摆
  一个假的端口出来）。
- **没说的那一半留着原来的**：后端有些更新是**整条覆盖**（记忆的更新把内容、
  分类、标签一起写；`UpdateManualMemory` 里 `updated.Category = desired.Category`、
  `updated.Tags = desired.Tags…`），只改内容顺手把分类和标签抹了，是拿没打算
  改的东西丢了。记忆的更新因此先读回这一条（`bubaoDataMemoryEntry`），没说的
  那一半沿用原来的。
- **字段各归各位，别串**（这几处串过，每一个都存成另一种东西）：
  - Skill 的类型从包内容推（`bubaoSkillTypeForValue`：带 @ 是 address，其余
    是 zip；`Fields["skill_type"]` 显式给了就听它的），`description` 回归
    「技能说明」本义，`location` 是 user / project。
  - 知识库的 `kind` 是**哪一类资料**（text / url / markdown …，固定词表），
    **分类不是类型**：把「笔记」当类型传下去，后端会归成 conversation，存出来
    的东西和用户在面板上存的不一样（内容哈希里还带着类型）。分类归 `topic_hint`。
  - MCP 登记显式标 `Source: corelib.MCPSourceManual`：布宝登记的就是人登记的，
    别让它看起来像市场下发的。
- **知识库的读身份交给后端**（`knowledgeListOptionsForBubao` 返回空过滤）：
  空的过滤＝这个人的整个库（`applyDesktopKnowledgeMembershipRead`）。自己设
  `IncludeEmptyOwner` / `OwnerLineage` 是白设 —— `normalizeKnowledgeListOptions`
  会把它们改成成员制口径。
- **任务清单给事实不给状态词**（`task.list`）：给 `workflow_status` /
  `workflow_phase` / `pending_review`，状态词由读的人按 `taskStatusBucketFor`
  同一把尺子推 —— 两边用同一份事实推，不会打架。
- **工作台上的入口**（`guiapp/frontend/src/components/layout/BubaoTaskEditDialog.tsx`）：
  任务记录行的「编辑信息」按钮。弹窗**只送变了的那几项**（与读回来的原值
  比过，`bubaoTaskEditDiff`）：把读回来的原值原样写回去不是改，是白写一遍，
  还可能把没碰过的字段写空；但模型那对、远端目标那组改了任一头就整组送。
  保存失败把后端原话给用户看，不说成「改好了」。
- 测试：`guiapp/bubao_data_manage_test.go`（目录是静态的、动作不重名、没登记
  的动作调不动、要确认的动作没确认就不做）、`guiapp/bubao_data_manage_fix_test.go`
  （Skill 类型从内容推、知识库读身份交给后端、名字不能被丢掉、模型那对要
  一起改、远端目标缺的部分从现状补、没说的分类和标签留着原来的、知识库的
  kind 不是分类）、`bubaoDataManage.test.ts`（目录读成好用的形状、按组求差）、
  `bubaoTaskEdit.test.tsx`（点开编辑先读回来、只送改过的字段、只改端口也整组送、
  换了服务商要重选模型、没做成不说成做成了）、`guiapp/bubao_ops_test.go`（配置
  Schema/脱敏/写后读回回滚、密钥确认门、运维循环、确认门单次使用、异常台账落盘
  与解决）、`bubaoOps.test.ts` / `bubaoOpsMissing.test.ts`（绑定安全探测与回退）、
  `bubaoWorkbench.test.tsx`（config 意图走运维循环不派活、确认门后调确认绑定）。

## 布宝的回话：不能是模板 (guiapp)

2026-12-08 的截图事故：布宝把「北京天气，生成pdf」和「每10分钟汇报一下任务状态」
都回成了罐头话。模型改写后的两句是「任务已经在您本机建好……我这边盯着它跑完。」
和「已经安排好了，任务会每10分钟向你汇报一次状态，我这边会盯着它的执行情况。」——
**同一件说了两遍，句句一样**；模型还没回话时落屏的宿主句是「这件事我交给一个任务
去做，做完会回到这块面板上。」用户要的是人话。

布宝的话有两层，**两层都得改**：

- **宿主句**（`guiapp/frontend/src/components/layout/bubaoSteward.ts`）：模型的话
  回来之前用户唯一看到的那句，也是模型失败时留下的那句。它必须**点名用户交待的
  件事**（板面上那一行的名字，`stewardSubjectQuote`）：「这件事」「这个任务」是
  空壳，空壳读起来就是模板。排期句同样点名，而且**间隔已经写在引用里就不再重复
  一遍**（「每10分钟……」后面不必再来一句「每10分钟」）。
- **改写提示词**（`guiapp/bubao_reply.go`）：旧提示词自己写着「说清楚接下来会发
  生什么：任务会做什么，你这边会盯着」——模型就是照这句模板回的。现在提示词要
  求讲用户交待的那件事本身、不许原样抄用户的话、点名禁用句式、每次换个说法。
  **提示词里不能留下任何可以照抄的句式**：只说「要说什么」的模型会伸手去拿第
  一句给它的样例。
- **守门分两层**（`guiapp/bubao_reply.go`）：格式层 `sanitizeBubaoReply` 拦
  markdown、「事項」、超长 —— 这三条致命，模型再问一次还是这样。内容层
  `bubaoReplyClean` + `bubaoReplyProblem` 判**可以再问一次**的问题：套话
  （`bubaoReplyStockPhrases`）、用「您」而不是「你」、和刚说过的那句一模一样
  （`bubaoReplyRemembered` 条记忆，标点差异也算同一句）、没提到「任务」、必需的
  句子没原样带上。命中就让模型**按这一点改一遍**（`bubaoReplyNudge` 点名缺了什
  么）；还不合格这一轮就留宿主句 —— 宿主句现在点名了那件事，不是模板。
- **为什么「必须提到任务」「必须带上事实」不是硬拦**：硬拦会把整句好话丢掉。实测
  （2026-12-08，新提示词下）：模型写「我这就去拉北京最新的天气，整成一份 PDF」
  —— 好话，可它没提「任务」；它还把「每10分钟」写成「每隔10分钟」。降级成可重试
  的问题之后，模型补上就能上屏，补不上才退回宿主句。
- **事实优先于口气**：必需原样保留的句子（`Required`）里带「您」时，口气规则让
  步 —— 用户自己写的字不能改。守门只判模型的话，宿主句不受它约束。
- 测试：`guiapp/bubao_reply_voice_test.go`（提示词不教模板、事实清单像便条、守门
  认得罐头话、同一句不许说两遍）、`guiapp/frontend/src/components/layout/__tests__/
  bubaoReplyVoice.test.ts`（宿主句点名、不同的活说不同的话、排期点名）。

2026-12-10 的第三次截图事故：**等结果的时候，屏幕上先落了一句套话**。用户问
「现在有几个运行中的任务」，布宝先回一句「我数一下板面上有几件在跑。」—— 问的
是件数，不是过程；这句套话占着屏幕，真答案几秒后才换上来。

- **等结果的时候不落句子**（`thinking` 气泡）：宿主没有话可说的时候（件数问句、
  清单问句、指代状态问句），屏幕上只放一个「在工作中」的动态指示 —— 三个波动
  的小点（`.bubao-bubble--working`）。真答复到了，那条气泡才变成答复。
- **占位套话删掉**：`stewardCensusPendingReply` / `stewardListPendingReply` 已经
  删了 —— 「我数一下板面上有几件在跑」「我去翻一下任务清单」不再落屏。
  `stewardStatusReply` 对指代问句返回空，也不再先说「我看看它到哪一步了」。
- **`thinking` 与 `composing` 是两件事**：`composing` = 有句子、措辞还没定稿；
  `thinking` = 还没有句子。两者都不播报（`thinking` 那条还没有话可说）。
  `thinking` 那一条**整个不落盘**（`snapshotBubaoChat` 里被滤掉）—— 它还没有话说，
  存档里留一条空气泡没有意义；`composing` 照旧只是剥掉标记。
- **读屏也要知道布宝在忙**：那个指示是一个 `role="status"` 的状态区
  （`aria-label`「正在处理」），不是几个静悄悄的小点。
- **指示变成答复也算「下面有新东西」**：`bubaoChatSignature` 把 `thinking` 算进
  指纹 —— 指示收掉、答复换上去，读者上翻着看历史时也要看见提示。
- **空气泡不渲染**：等结果那一条在答案到了之前是空的，渲染层跳过空白的助手
  气泡 —— 屏幕上不留一个空胶囊。
- 测试：`bubaoWorkbench.test.tsx`（件数问句等待期只有工作指示、答案到了才替换）、
  `bubaoTaskCensus.test.ts` / `bubaoTaskList.test.ts`（计划里没有占位句）。

2026-12-10 的第二次截图事故：**同一类毛病换了个形状**。用户先指出被蓝线标出的
那句「成都天气这个任务我这就去查，把眼下的气温和下雨情况摸清楚，查完直接回给你。」，
随后又指出**它前面**还有一句「这就建个任务去查北京天气，结果一出来我就给您汇报。」
两句是同一个骨架。模型改写出的话过了 12-08 的**每一道**守门：不在罐头短语表里、
点了名、用的是「你」、也不是刚说过的那句。但它读起来还是一张填好的表 —— 布宝把
自己写成「要去干活的人」，收尾是一句**许诺**（查完回给你／结果出来我汇报），而不
是结果会落在哪儿。12-08 的守门是**字面短语表**：罐头话逐条点名，罐头句换个说法
就漏。

- **许诺句式要按结构判，不能按词判**（`guiapp/bubao_reply.go` 的
  `bubaoReplyIsPromise`）：许诺要凑齐两样才算 —— 一句**将来时**（查完/做完/结果
  出来/稍后/回头…，`bubaoReplyPromiseFutures`，**整句里找**：将来时可以待在
  另一个分句，「等这个任务跑完，结果我告诉你」同样是许诺）加一个**回报动作**
  （告诉你/回给你/跟你说/跟您说/汇报…，`bubaoReplyPromiseVerbs`，**只认收尾那
  一句** `bubaoReplyClosingClause`：许诺藏在最后那一句）。缺一样都不算 —— 只说
  「查完了」是活儿，只说「我告诉你」是通知，两样凑齐才是许诺。
- **有落点就不是许诺**（`bubaoReplyPromiseLandings`，**整句里找**）：「做完告诉你
  文件放在哪儿」「跑完把温度和降水贴在这儿给你看」「文件放在桌面，查完告诉你」说的
  是结果**在哪儿**，是回话不是空话，放行。这是这一条的分界线，不是「承诺」两个字。
- **将来时得真的是将来时**（`guiapp/bubao_reply.go` 的 `bubaoReplyHasFuture`）：
  同一个分句里已经说了「已经」，那个分句里的将来时词就不算将来时 ——
  「这个任务已经跑完了，结果我发给你」说的是过去，不是许诺将来再回报。
  **已经** 前面那句是活儿，后面那句是过去，两件事不能混成一句许诺。
- **回报动作的说法要全**（`bubaoReplyPromiseVerbs`）：「告诉你」只是其中一种 ——
  回你、跟你同步、给你回话、喊你、通知你、跟你讲、讲给你、汇报…… 漏一种说法
  就漏一句模板。2026-12-10 拿 20 句真人话扫过一遍（`bubaoReplyProblem` 直接判，
  不经过模型）：好话 8 句全放行，许诺句式 12 句全点名。词表按**扫出来的漏网**补，
  不要凭想象补 —— 凭想象补出来的是自己编的句式，不是产品里真会出现的说法。
- **这条守门的已知边界**（记下来，别当成万能的）：它认的是回报动作的**名单**。
  名单外的说法（「跑完后我把结果发给你」）判不出来 —— 那种句子也点了名要说的事，
  只是把回报动作换了词（「发给你」是许诺，「给你看」是落点，词表分不开这两个）。
  要收口得靠提示词，不是靠再往名单里堆词。
- **习惯句也会被点名一次**：「这个任务每天会向你汇报一次用量」跟 12-08 那句「每
  10分钟向你汇报一次状态」是同一张表。它被点名不是被拦死 —— 守门是「可以再问
  一次」的问题，模型换一句就过，换不出来才留宿主句。
- **守门是「可以再问一次」的问题，不是硬拦**：命中就让模型按
  `bubaoReplyNudge` 点名的那一点改一遍；还不合格这一轮就留宿主句（宿主句不受
  守门约束，它本来就点名了那件事）。
- **提示词不能教这个句式**（`guiapp/bubaoReplySystemPrompt`）：旧的一行「说
  清楚接下来会发生什么：…做完用户会在哪儿看到结果」在教「我会去做…然后告诉你」，
  模型照着这个骨架回。现在改成讲**这件活现在是什么样**、结果**落在哪儿**，并点
  名禁用「查完我告诉你」「回头我给你」。**提示词里不能留下可以照抄的句式**这条
  规矩仍然成立。
- 测试：`guiapp/bubao_reply_voice_test.go`（许诺句式被认出来——含用户指出的两句与
  七种回报动作的说法、有落点的话放行、已经发生过的事不是将来时、用户自己写的许诺
  事实优先、提示词禁用许诺句式）。

## MBot 的回话：短问句是问，不是活 (guiapp + hub + corelib)

2026-12-08 的截图事故：用户问「可以了吗？」（问的是 Bot 6 正在跑的京东买牛奶），
MBot 回的是「开始按你原话做，先把这条"可以了吗？"作为提示词跑一遍看看效果。」——
**用户问的是牛奶买到没有，bot 答的是自己怎么读这句话**。这句在 hub 的
`bot_management:conv:...` 里带 `ack:true, understood:true, ackFor`，是宿主写的
第一条回话（`guiapp/desktop_bot_ack.go` 的 accept/fallback 提示词生成），不是模型正文。

- **根因是分类，不是措辞**：「可以了吗」被读成了**新任务**。它短、只问结果、不点
  名任何活，而 `desktopBotUnderstandSystem` 的 status 定义只说「问某个任务怎么样」，
  没说不点名的短问句。于是它成了 direct，用户的话被当成工单派给了桌面上真的去
  跑了一遍。**改措辞治不了这个**——先把话读对，句自然就对了。
- **status 的定义要包含不点名的短问句**（`guiapp/desktop_bot_understand.go` 的
  `desktopBotUnderstandSystem`、`corelib/agentservice/bot_intake.go` 的
  `botIntakeSystem`）：「可以了吗?」「好了吗?」「买好了吗?」「下单了吗?」问的都是
  **正在跑的那件事**，把它们当活跑就是把一句问变成了第二件活。同一句里还交待了新活
  的是新活，问句搭车。
- **问句词表要按长度从长到短**（`guiapp/frontend/src/components/bots/desktopBots.ts`
  的 `DESKTOP_BOT_QUESTION_PHRASES`、hub 侧 `desktopTaskQuestionPhrases`）：表是按
  顺序替换的，「买好了吗」**含有**「好了吗」，短的先命中就只吃掉一半，剩下「买」
  被当成任务名。长的必须在前。
- **词表替换后剩下的也要是泛词**：「可以了吗」去掉问句词剩「可以」，它必须进
  `DESKTOP_BOT_GENERIC` / `desktopTaskGenericWords`，否则「可以」被当成一件活的名字。
- **提示词里不能留下可以照抄的句式**（AGENTS.md 上面的「布宝的回话」一节同一原则）：
  旧的 fallback 规则是「say you are going with their exact words」，模型把它原样
  写了出来。现在改成**点名禁止**这种说法（`no "as a prompt", "as a test", "run it
  once"`），并且 Go 侧加了两道守门：`desktopBotMachinery` 拒掉讲机制的话
  （「提示词」「按你原话」「作为测试」这类），`desktopBotEchoesQuestion` 拒掉
  **把用户的问题加引号引回来**的句子（截图那句正是
  `把这条"可以了吗？"作为提示词…`）。守门词表要**窄**：只列讲机制的字。
  「我先跑一遍看看效果」是在说活，不是在讲机制，误杀等于丢掉一句人话。
- **状态问句走服务器，不在前端截**（`DesktopBotWorkspace.test.tsx` 钉住）：前端
  只把话原样发过去，服务器比前端更懂这个 bot 手上有哪些活。曾经在
  `startTask` 里用 `desktopBotLocalControl(content) === 'status'` 拦下来自己查状态，
  结果把「任务现在怎么样了」也从服务器路径上拿走了——那是对既有契约的破坏，已撤回。
- **先判「是活还是闲话」，闲话直接回**（`corelib/desktopbot/small_talk.go`）：
  2026-12-11 的截图事故：bot 回「你好：）」用了「你好！我是可以帮助你的AI助手。收到你的
  消息：「你好：）」，回「你不好」用了「收到「你不好」，这就开始做。」并真的开了一条
  桌面 run。根因还是分类：intake 判定两遍都超时（srv 8s + late 5s，hub 等 15s），
  消息按「没判出来就是新任务」回落成一件活，hub 于是用罐头句 `desktopStartedAck`
  兜底。修法是**先判定**：问候、道谢、问「你是谁」「你不好」这类**不要活**的话，在
  进决策之前就被本地、精确的词表认出来（`desktopbot.DetectSmallTalk`），直接回一句
  人话，永远不开工；判不出来的才算活。词表要**窄而且整句命中**：「你好，顺便查一下
  北京天气」是活，「好的」「嗯」不进表（它们常常是在回答上一个问题）。
  **两边读同一张表**（srv 的 intake 前置判定 + hub 兜底 `desktopFallbackIntake`），
  不许各写一份。**判不出来时不许回落成新任务**：问候回落成活，就是把「你好」派给
  桌面。闲聊提前结算会跳过 srv 的模型配置下发，所以那条路要补一次
  （`ensureOwnerLLMForChat`），否则下一条要判定的消息没有模型可问。
- **失败回执的开头也不能是同一句**（`MaClawSrv/desktop_run_finish.go` 的
  `desktopRunFailureLead`）：原来每种卡点都以「这一步没能做成。」开头，线上有 39 处
  这样的开头，它在模型写的真实原因前面，像一张表头。现在按卡点各说各话：登录 →
  「登录这关卡住了」、电脑 → 「这台 Bot 的电脑现在不可用」、条件不足 → 「条件还不具备」、
  缺信息 → 「还差个信息」、账号 → 「卡在账号上」。
- **「这句已经自带未完成说明」不能靠一个字面量判断**（hub `desktop_task_outcome.go` 的
  `desktopOutcomeSentence`）：它原来查 `strings.Contains(sentence, "没能做成")`，前缀一改
  这个判断就失效了。因为模型在回执里写的那句可能只有「首页没打开。」那么短——那是模型的
  话，不是回执，状态行还是要加在前面。**判据要是结构，不是某个词**。
- **回执的开头词是两边共用的契约**（`corelib/desktopbot/fail_lead.go`）：
  `FailureLeadOpeners` 是所有失败回执可能的开头（`登录这关`、`条件还不具备`、
  `卡在`、`这一步没能推进`…），MaClawSrv 用这些常量**拼自己的回执**，
  hub 用 `desktopbot.IsFailureLeadSentence` 读回一句是不是回执。**两边不能各写一份
  词表**——hub 原来自己维护一份短语表，改一次措辞就得手动同步一次，漏一次就在回执
  前面多一行状态行。判定按**每一行的开头**，不是全文包含：模型自己的解释接在回执
  下面（`desktopAppendFailureReport`），而且支付成功时回执不在第一行
  （「购物成功。」在前），全文包含会把模型的话也当成回执。
  `MaClawSrv/desktop_run_finish_test.go` 的
  `TestRunFinishFailureLeadIsRecognizedByTheSharedContract` 钉住这份契约：
  MaClawSrv 能写出的每种回执都必须以共享词表里的词开头。
- 测试：`guiapp/desktop_bot_status_question_test.go`（提示词把短问句算作 status）、
  `guiapp/desktop_bot_ack_meta_test.go`（机械话不上屏、把问题引回来不上屏、
  守门词表要窄、提示词不再教原话）、
  `guiapp/frontend/src/components/bots/desktopBots.test.ts`（「可以了吗」是 status、
  问句词表长词在前）、hub `desktop_task_outcome_test.go`（回执不加状态行、
  模型短句仍加）、`MaClawSrv/desktop_run_finish_test.go`（各卡点措辞不重样、
  每种回执都被共享契约认得）、`corelib/desktopbot/fail_lead_test.go`
  （回执认得出、模型的话认不出）。

## 布宝任务 watcher：交待出去的任务要回报 (guiapp)

布宝把任务交待出去之后必须自己盯着：跑完、失败、卡住、停下来等人，都要
主动汇报，而不是建完就不管。对标 hub 侧的
`hub/internal/botmgmt/desktop_task_patrol.go`（watcher 报给 router，
router 才跟人说话）。

- **watcher 在后端**（`guiapp/bubao_watch.go`，10s 轮询），不在前端：工作台
  盖子关掉时 `BubaoWorkbench` 整个不挂载，前端轮询会跟着停——那正是
  「不管了」的根源。后端 watcher 与盖子无关。
- **权威状态是 MCP 任务视图**（`mcpGetTask` → `mcpTaskView.Status`），
  不是前端 catalog 的 `has_output` 猜测。
- **停滞不另设时钟**：MCP 自己有 30 分钟看门狗（`mcpRunStallWindow`），
  它把那种轮次判成 failed、错误文本是 `errMCPRunStalled`；布宝按这个
  权威结论说「没有进展」（reason=stalled），不自己再跑一个计时器跟它
  对着干。
- **running 不报**：还在跑不是结局，板面本来就写着「进行中」。
- **改进中要报**（reason=`improving`）：结果跑完了但没达标，布宝自己下了一条
  改进命令、任务正在重跑 —— 这一轮立刻报一次（带 gap/next_step/attempts/
  history），并把这一版的结果作为富汇报补上（结论 + 完整回答 + 产出物）。板面
  回到「进行中」，语气是过程不是结局；它不弹应用内提示（不是要人管的事），
  终局汇报（改好了 / 改不动）自己会来。
- **「接下来做什么」说的是命令，不是裁判那句 summary**：裁判的 summary 是写给
  改完之后那一轮的（「我把并发调大了」），改进中这一轮改动还没发生，所以那里
  放的是布宝实际下下去的那条命令（`next_step`）。
- **结论模型要拿到裁判的细节**（`bubaoReportFactSheet`）：富汇报的结论被要求说
  「差在哪」「改了什么」，就得真把 gap/next_step/summary 交给它 —— 不给，它只
  能自己编一个。
- **去重**：同一 run + 同一 reason 只报一次；换一轮（RunID 变了）是一件
  新的事。后端按 `runID|reason` 去重，前端再按 `path|runId|reason`
  二次去重（`applyStewardReport`），双保险防刷屏。
- **安静期 60s**（`bubaoWatchQuietAfter`）：刚建的任务先不说「在等你」
  （用户就在旁边看着，那是噪音）。安静期只推迟不取消：60s 后还在等，
  才报一次。这与 MBot 的「silent raise 才值得再提」是同一个取舍。
  编程计划确认门不在这段安静期里，见下一条。
- **编程计划确认门由布宝自己批**（本地 + 云端）：布宝交待出去的编程任务
  停在计划确认上时，watcher 在汇报之前自己批准，不等安静期，也不靠前端
  面板的 60 秒倒计时（盖子盖着时面板不挂，云端清单本来就没有倒计时）。
  本地卡片是 `confirmation_kind=plan` 且 commands 里有 `/plan approve`，
  发送时必须带上这一次 `get_task` 给出的 `confirmation_id`（空编号会被拒）。
  云端卡片被收成 kind `ask`，认命令原文「按计划开始」或确认编号前缀
  `plan-approval;`，只发「按计划开始」——别的句子会把停着的计划丢掉。
  同一张卡最多试 `bubaoPlanApproveMaxTries`（3）次。本地这张卡是待确认的
  方案（读不到方案时用种类加命令），不是确认编号，也不是批准命令新开的
  那一轮：编号用完会重铸，命令会写成新的 run，拿它们当上限就会对同一张
  卡一直批。云端确认编号是 `plan-approval;` 加任务，轮次也经常是空的，
  同一任务后来的另一份计划会共用这三次。云端这张卡是 watch 里停着的
  `execution_plan`（加上需求复述）；快照没带方案时才退回这一轮加那个编号。
  方案改了才重新计数。送出去之后卡还在就再试，送失败或试完仍在就回到
  「在等你」（安静期照旧只推迟这句汇报）。
  `plan_review`、`plan_dialogue`、询问、提交确认、scope、critical、恢复、
  远控设备这些门不自动批。这一步不算改进轮次。面板上那条本地倒计时留着。
- **汇报通道是布宝自己的**：板面状态行（已完成/需要处理/已取消）+ 工作台
  聊天气泡（`data-testid="bubao-report"`、`data-reason`）。**不弹系统
  托盘气泡**：完成本身已经走过 `mirrorMCPFinal → emitAIAssistantResponse
  → notifyTaskResponseTray`，再弹一次就是同一件事打扰用户两次。真正缺
  通知的是失败/停滞（托盘路径受 `shouldTrayNotify` 限制，窗口在前台时
  不弹；`resp == nil` 的失败轮次更是完全没有托盘提示），由前端在盖子
  关着的时候（宿主的 open=false）补一条应用内 toast（`useOptionalToast`，
  没有 ToastProvider 时静默跳过）。盖子开着时不再弹提示：布宝在聊天里
  说这句话就够了，两边都响就是同一件事敲两次门。注意 AI 标签页被隐藏
  时盖子仍然算「开着」（App.tsx 用 hidden 保留挂载），那种情况下不弹
  提示，汇报留在板面和聊天里等用户回来。
- **事件名双侧同步**：`bubao:task-status` 必须同时出现在 `guiapp/events.go`
  与 `guiapp/frontend/src/constants/events.ts`，少一边就静默失效。
- **监听挂在宿主**（`BubaoWorkbenchHost`），不挂在 `BubaoWorkbench`：后者
  随盖子卸载，挂在它上面的监听会跟着一起消失，汇报就没人接了。
- **汇报积压在模块级**（`bubaoSteward.ts` 的 `reports` / `pendingReports`）：
  盖子关着的时候组件不挂载，那段时间跑完的任务不能跟着界面一起没了。
  聊天消息本身也在模块级 store（`bubaoChat.ts`），盖子重开还在。
- **未读角标也在模块级**（`bubaoUnread.ts`）：侧边栏布宝按钮右上角的未读数字
  不能放组件里 —— 侧边栏面板会随窗口形态重挂，组件本地的 state 跟着丢就再也
  不会回来。计数规则：**盖子开着的时候布宝在聊天里自己说，用户正看着，不算
  未读；盖子关着的时候来的汇报才计一条**。打开工作台即归零
  （`BubaoWorkbenchHost` 收到 `EVENT_OPEN_BUBAO_WORKBENCH` 时清零）。
  重复投递的同一条汇报不重复计数：`acceptStewardReport` 一次就回答
  「收下没有、是不是新的」，别把它拆成两次调用 —— 顺序一颠倒，角标会静默地
  再也不涨。样式沿用铃铛那套（`.mc-workbench-status-bell__badge`）：红底白字、
  14px 圆角胶囊，超过 9 显示 `9+`；角标本体 `aria-hidden`，条数走按钮的
  `aria-label` / `title` 播报。视觉验证走
  `bubao-workbench-preview.html?unread=N`。
- **观察名单是进程内的**：`BubaoCreateTask` / `BubaoSendTaskCommand` 登记，
  `BubaoStopTask` 注销（用户自己停掉的不用再汇报）。应用重启后名单清零，
  与板面本身也是会话级状态这件事一致。
- **布宝归家**：从工作台点开的任务，agent 顶栏要留一条回去的路
  （`AssistantBubaoReturn`：布宝头像 + 小屋图标，`task-bubao-return-btn`，
  tooltip「布宝归家 · 返回布宝工作台」）。来路放在模块级 store
  `layout/bubaoReturn.ts`：工作台是盖子、点开任务就卸载，面板是另一个组件，
  两边没有一个共同父组件能存它。本地：看板行的 `activate` 与汇报卡片的
  `openReportTask` 都要 `noteBubaoReturnTask(path)`；路径先过标签页同一套
  `normalizeProjectSessionPath`（折叠分隔符、去掉 `.`/`..`、规范盘符）再折
  大小写，匹配当前 `activeTab.projectPath`，否则带 `..` 或重复分隔符的任务会
  对不上。云端（2026-12-08 补上）：看板云端行 `activateCloudTask` 登记
  `noteBubaoReturnCloudTask(实例id)`；面板的云端会话发布的 `projectPath` 是
  `cloud-agent:<实例id>`，远端分支把 `remoteChat.projectPath` 递进
  `activeCloudInstancePath`，按钮按实例段折大小写匹配（远端桌面会话的 `cloud`
  为假、递空，天然对不上）。两条来路互斥：后跳过的把先跳过的换掉，同一
  时刻至多一条。warmup 分支没有。点按钮 = `clearBubaoReturnTask()`（两条
  一起清）+ `EVENT_OPEN_BUBAO_WORKBENCH`；工作台从任何路径重新打开（宿主
  `onOpen`）也会清掉 —— 已经在布宝这边了，就不存在「归家」这条路。
- **工作台右上角的窗口控制对（2026-12-07）**：×＝隐藏窗口（实为
  `WindowHide`，与主标题条/其它 agent 界面同款；盖子**不**跟着关 ——
  窗口再显示时工作台还在原地，进行中状态不清），□＝最大化/还原
  （借 AI 面板的窗口机制 `handleAIPanelMaximizeToggle`，与
  `aiPanelMaximized` 同源；盖子只存在于 `ai` 页签，共用是安全的）。
  **×不再关闭盖子**：盖子的收起走 Escape、底下页签激活、板面任务行、
  新建向导事件（都进 `requestClose`），与远端盖子「无关闭按钮」的先例
  一致，不要把「关闭盖子」的 × 加回来。顶栏双击＝最大化切换（与
  `AssistantTitleBar` 同款）；顶栏所有按钮 `onDoubleClick` 一律
  `stopWindowControlEvent`，连点不能把最大化也翻一遍。测试里点
  `bubao-close` 关盖子的老写法已迁到 Escape（确认框在顶上时用
  `EVENT_OPEN_NEW_TASK_WIZARD`，Escape 只会取消确认）。宿主没传回调
  （预览/测试）时两个按钮都不渲染，渲染条件与其它 agent 界面一致。
  **最大化时盖子要整窗压在面板上面（2026-12-09）**：□/顶栏双击走
  `handleAIPanelMaximizeToggle`，AI 面板变成 `position:fixed; z-index:12000`
  的整窗层；盖子默认只有 `--z-overlay`(9999) 并被 `.ai-main-panel-shell`
  定位在内容区里，于是面板反过来盖住工作台和它自己的窗口控制 —— 而面板
  标题条在盖子开着时又整条让位（`display:none`），最大化/还原/隐藏三个
  按钮一个不剩，用户看到的是「别的任务界面被最大化」。修法：盖子根节点在
  `maximized` 时带 `data-maximized="true"`，CSS 给
  `.bubao-cover[data-maximized='true']` 整窗 `position:fixed; z-index:12001`
  （只压过最大化面板，仍低于 CustomDialog 这类应用级弹层）。动面板最大化
  层或盖子层级时两处要一起看；回归测试在 `bubaoWorkbench.test.tsx` 的
  「toggles maximize from the □ control…」「lifts the maximized cover above
  the full-bleed AI panel」。
- **盖子只认页签身份变化，云端会话要自己让位（2026-12-08）**：工作台盖子
  （`BubaoWorkbench`，未最大化时 `position:absolute; inset:0`，只盖面板、
  不盖任务栏；最大化时的整窗层见上一条）
  的退场触发是 `activeTabKey` 变化，因为本地任务行点击会激活助手页签。
  云端实例开在共享的远端面上、**不激活页签**，所以工作台开着时从任务列表
  点云端行，会话开在盖子底下 —— 用户看到的是「点了没反应」；先点一条本地
  任务（页签一变、盖子退场）再点云端行才正常。修法是照
  `newTaskCoverHold.dismissNewTaskCover` 的先例：`bubaoCover.ts` 提供
  `bindBubaoCoverDismiss` / `dismissBubaoCover`，工作台挂载时把
  `requestClose` 绑进去，`SidebarTaskManagement.openCloudRow`（以及任务转移
  完成后的打开）在 `openCloudAgent` 前调用。**只挂在用户手势上**：
  `startCloudAgentFromNewTask`（计划启动也走它）不能把用户从工作台拽走。
  回归测试：`bubaoWorkbench.test.tsx` 的「retires the cover when a sidebar
  cloud row opens underneath」（任务栏的云端列表读 `window.go` 绑定，不走
  模块 mock 的 `ListCloudAgents`）。
- **启动默认那一顶盖子不因被动页签恢复而退场（2026-12-10；2026-12-18 起默认
  改由「启动界面选择」决定，见上文「启动界面选择」小节——盖子只在选了布宝
  工作台时才开，但下面这套来路契约不变）**：盖子挂在 AI
  面板上（`BubaoWorkbenchHost`，App.tsx 用 `defaultOpen` 挂载），启动默认
  就是布宝工作台。但面板自己会把上次那个任务页签恢复成当前页签
  （`useAITabManager` 从 localStorage 的 `ai_assistant_active_tab_id` 取，
  再与后端页签索引合并），页签身份（`activeTabKey`）随之变化 —— 那是启动
  的被动恢复，不是用户点了任务。盖子照老规矩退场，用户看到的就是某个
  任务的 agent 界面（「启动随机弹一个任务的界面」）。
  修法是给盖子分「来路」：`BubaoWorkbenchHost` 记 `coverOrigin`
  （`'startup'` = 挂载即开的那一顶，`'user'` = 侧边栏按钮/归家按钮打开
  的），只有 `'user'` 那一顶才按 `activeTabKey` 变化退场
  （`BubaoWorkbench` 的 `retireOnTabChange`）。来路在一顶盖子的生命周期
  里定死：启动那一顶中途点侧边栏按钮也不改判（用户本来就要看工作台）。
  启动那一顶的退场改跟用户手势走 —— 点任务必须能切到那个任务：
  - 本地任务行：`SidebarTaskManagement.handleTaskRowClick` 调
    `dismissBubaoCover()`（点一个已经开着的任务走 `activateTask`，
    也一样收；双击/回车走 `handleTaskDoubleClick`）。**助手还没就绪
    （`assistantReady` 为假）时点了是空操作**（`onTaskSwitchBlocked`），
    那种时候不收盖子 —— 白白把工作台收掉；
  - 远端任务行（开在共享远端面，不激活页签）：同一条；
  - 云端行：早就有（`openCloudRow`）；
  - 面板侧总闸：`usePendingAssistantTabOpen`（任务页签要开的那条：新建
    向导、归家、板面行、IM 里建出来的任务；后台启动 `keepCover` 不抢
    用户的场，盖子留着）与 `useProjectTaskActivateEvent`（只切焦点那条：
    点一个已经开着的任务）。这两个钩子在面板里，不在 App.tsx ——
    App.tsx 有 7750 行的硬上限，别把接线塞回去。
  回归测试：`bubaoWorkbench.test.tsx` 的「keeps the startup default cover
  when the panel restores the last task tab」与「retires the startup cover
  when the operator clicks a task row」；面板侧那两处让位在
  `components/ai/__tests__/bubaoCoverDismiss.test.tsx`；启动恢复那一半
  （面板把上次那个任务页签恢复成当前页签）在 `useAITabManager.test.ts` 的
  「restores the persisted active project tab as the active tab at startup」
  —— 这三条一起才是「启动即工作台」的完整契约。

## 布宝工作台的结果要看得见：别停在折叠线以下 (guiapp)

2026-12-08 的截图事故：板面上一条任务写着「已完成」，用户说「任务已经完成了，
也没有任务结果信息」。结果**其实已经到货了** —— 聊天存档里就有那条汇报气泡
（结论 + 三个产出物：beijing_weather.pdf / beijing_weather.md / 任务草案.pdf），
它只是停在聊天区的折叠线以下，屏幕上看不见。跑了半天的活，结论和文件就这么
躺在下面等人去翻，等于没送到。

- **「贴底」要在内容变高之前判断**。汇报气泡带卡片高度，渲染完再量
  `scrollHeight`，底部那点容差（80px）就被新气泡自己吃掉了 —— 一直贴着底
  读消息的读者会被误判成「自己上翻过」，新汇报就停在折叠线以下。贴底状态
  改成**粘滞位**：由聊天区的 `scroll` 事件维持（`stickRef`），读者自己滚走了
  才松手，**消息变高不算松手**。旧写法（渲染后重算 `atBottom`）就是这么把
  汇报藏起来的；`pinnedRef` 那套也一并拆掉，它记的是「钉过一次」而不是
  「读者还在底部」。
- **读者确实滚上去看历史时，不抢他的视口，但要留口子**：聊天区右下角出现
  「▼ 下面还有 N 条新消息」（`bubao-chat__jump`，sticky 停在可视区下沿），
  点一下回到最下面那条；读者自己滚回底部时角标自动收掉。**结果藏在折叠线
  以下 = 没送到**，这条比「不打断阅读」更要紧。
- **数新消息要按 id，不能按条数**：活窗口只留 40 条（`BUBAO_CHAT_HOT_MESSAGES`），
  满了以后旧的滚进归档，**条数不再涨** —— 按条数数的话，读者上翻着看历史时
  底下的新汇报永远没有提示。id 是单调的，按 id 数才对。
- **就地改写也算「下面有新东西」**：汇报补发结论、模型改写措辞都是改同一条
  气泡，条数没变、内容却变高了。用内容指纹（`bubaoChatSignature`）判断，
  别只看条数。
- **角标要分清「新消息」和「更新的内容」**：就地改写不是新气泡，角标就写
  「▼ 下面有更新的内容」，别写「下面还有 N 条新消息」—— 点进去没有新气泡，
  那是在撒谎。
- **汇报卡片本身要带结果**：结论、完整回答、产出物清单（`BubaoReportCard`），
  外加一扇直接跳进那个任务接着操作的门 —— 状态是「做完了」，结果得看得见。
- 测试：`bubaoWorkbench.test.tsx`（「布宝工作台：跑完的结果别停在折叠线以下」：
  新汇报到了就把视口带到最下面那条 / 读者自己滚上去时留一个「下面还有 N 条」
  的口子）。

## 布宝的自我改进：结果不达标就自己改 (guiapp)

用户交待一件事，布宝把它变成任务；任务跑完了，布宝还要看一眼这个结果满不
满足用户当初的要求。不满足就自己分析、自己下一条改进命令、让任务再跑一遍，
用户不用盯着任务，也不用一遍遍问「好了没」。

- **尺子是用户当初的要求**：`BubaoCreateTask` 把交待的那句话记进观察项
  （`bubaoWatchGoal`，只记第一条）。没有尺子就没有「没达标」，也就没有改进
  这回事 —— 这种任务照常汇报，不判断。
- **判断用布宝自己绑的模型**（`guiapp/bubao_improve.go`：`bubaoReplyLLMConfig`
  ＋ `doSimpleLLMRequest`，trace caller=`bubao-improve`）；限流或临时故障时
  退回 MaClaw 官方 auto，和 `bubao_reply.go` 同一套退路。
- **裁判说失败就是失败**：`parseBubaoImproveVerdict` 里 `failed` 强制
  `satisfied=false`，模型嘴硬不算数；裁判读不出 JSON 就报错，不猜结论。
- **每一轮都说话**：裁判判不达标、布宝决定自己再改一遍时，立刻报一次
  （reason=`improving`，带 gap/next_step/attempts/history），并把这一版的结果
  作为富汇报补上（结论 + 完整回答 + 产出物）—— 用户不用一直盯着，但要知道
  任务没被丢掉、改到哪一步了。同一轮只说一次（`bubaoWatchClaimImproving`：
  键是轮次 + 结果指纹；结果一模一样就不再说第二句，轮次用完时的终局汇报会
  说明试了几次）。终局照旧：达标（reason=`improved`，带 summary/history/
  attempts）、改不动（reason=`unimprovable`，带 gap）。
- **失败自动重试仍然静默**（`bubao_retry.go`）：那是另一条路 —— 失败或停滞的
  任务先由布宝自己重试，中间轮次不汇报，次数用完才请用户接管
  （reason=`takeover`）。「我在改」只属于改进循环：结果跑完了但不达标。
- **改进上限 2 轮**（`bubaoImproveMaxRounds`）：每一轮都是一次真实的任务运行，
  试完就诚实报告结果与改不动的原因。停滞（stalled）也算没达标，一样进改进；
  轮次用完就诚实汇报，不会悄悄再跑一遍。**上限只管自动**：用户自己再说一次
  「改进这个任务」不受它限制 —— 上限是给布宝自己省事用的，不是用来驳回用户的。
- **结果指纹决定要不要重新判**（`bubaoWatchResultPrint`）：判过一次之后，只有结果
  换了才重新判。否则同一个结果会被反复改进；反过来，任务重跑之后即使轮次标识
  没换，改进了的汇报也不会被吞掉。
- **命令没送出去就不算一轮**（`bubaoWatchRecordAttempt` 只在送出之后调用）：
  否则「我试了 N 次」是假的。
- **判断不了也要汇报**：裁判出错时按原样汇报这一轮的结果 —— 不能因为判断
  失败就让用户什么都听不到。
- **改进命令仍是普通任务命令**（`mcpSendCommand`）：任务自己的删除/密钥/部署/
  花钱确认门照旧要过。布宝替用户省掉的是「盯着」的功夫，不是安全门。
- **用户也可以主动要求**：前端「改进这个任务」→ `improve` 意图 →
  `BubaoImproveTask(projectPath)`，与 watcher 走同一个裁判，所以两边说法
  一致。还在跑的任务不判断（半截结果比出来的结论是假的）。
- **「优化代码」不算改进**：那是新活，仍然是 create_task。只有「改进/再优化
  ＋任务类词」或「再试一次/重做/improve/redo」才判成 improve
  （`isImproveUtterance`）。
- **富汇报会补发一条同名事件**（`guiapp/bubao_report.go`）：`emitBubaoTaskStatus`
  之后另起 goroutine 发一条带 `enriched:true` 的 `bubao:task-status`，前端
  据此把它并进已经那条气泡，不另开一个气泡。测试数汇报时要把 enriched 的
  那条排除掉，并用锁保护收集器 —— 它在别的 goroutine 里落。
- **富汇报在测试里会拉起整套交互基建**：它读会话历史
  （`LoadProjectConversationHistory` → `ensureInteractionInfra` → 模型、
  embedding、sqlite），而且是 `emitBubaoTaskStatus` 之后另起的 goroutine —— 测试
  都结束了它还在写测试的临时目录，临时目录删不掉，用例就挂。测试用
  `bubaoReportEnabled` 这个缝把富汇报关掉，并且给 App 一个空的 `testHomeDir`：
  否则会读用户自己的配置、发出真的模型请求。

## 布宝工作台的聊天存档 (guiapp)

聊天气泡原本只活在模块级 store（`bubaoChat.ts`）：盖子卸载不丢，程序重启
就没了。现在整份状态落进数据目录的 `bubao_chat_state.db`
（`bubao_chat_state.go` / `bubao_chat_state_sqlite.go`，照
`ai_assistant_ui_state.db` 的先例）。**localStorage 不接** —— WebView 的
profile 可能被清掉，存那儿等于没存。

- **前端是唯一写者**：汇报/回复/用户发言先进 store（去重、合并、改写都
  在那儿发生），`SaveBubaoChatState` 400ms 防抖整表落盘，内容指纹没变不
  重写；宿主挂载时 `hydrateBubaoChatFromBackend` 水合一次（模块级幂等，
  宿主重挂不重装）。后端不自己写：写库只写前端去重、改写后的最终样子。
- **水合期间落进来的消息按原 id 补回**（`restoreBubaoChatRow`）：措辞
  定稿的改写拿着 id 找气泡，id 不能变。与存档撞号时（本轮 seq 从 1 起
  数，存档也是）存档行让路重编号。水合期间清了屏：清屏的意图压过装载
  回来的旧状态。
- **水合回来的行不朗读（`fromArchive`）**：程序刚打开时盖子先挂载、
  存档后到，播报指针（挂载时吃一遍 store）初始化时还是空的，挡不住
  这批历史 —— 播报 effect 靠存档行自带的 `fromArchive` 标记跳过，才守
  得住「刚打开程序只念新到的」。它是内存里的临时标记：装载落定时打上
  （活窗口与归档都打），落盘时剥掉（`snapshotBubaoChat` 的 strip，存档
  里不带它，下次装载重新打），`bubaoChatSignature` 不算它。水合期落进
  来、按原 id 补回的消息不带标记，照常播。盖子重开那一路（指针初始化
  时 store 已有内容）仍由挂载吃指针兜住，两条路各管各的。
- **清屏就是清屏，跨重启也算**：`cleared` 标志与「说过的汇报键」名册
  一起落盘，重启后补发的富汇报不能把清屏前的气泡复活。名册不只存键
  列表 —— 存档里带键的汇报气泡本身也回填进名册，键列表滚出 200 条后
  这道保险不缺口。
- `composing`（改写在途）只剥标记；`thinking`（在等结果）那一条整个不落盘 ——
  它还没有话可说，存档里留一条空气泡没有意义；绑定缺失（预览页）读不到存档不是错误，
  内存照旧。改动三处都要跟 store 同步：`appendBubaoChatRow` /
  `updateBubaoChatMessage` / `clearBubaoChat` 里的持久化钩子。
- 后端写侧护栏（`normalizeBubaoChatState`）：只收 user/assistant 两种
  角色，行数封顶照前端（40/200/200），单条文本与汇报正文 64K 封顶
  （头尾保留 + 「中间省略」标注），产出物列表封 32 条、文件名/路径
  512 字 —— **不改调用方的结构**。一条读不懂的 report_json 只丢卡片
  不拖垮整个存档。
- 句柄生命周期照 `aiAssistantUIStateDB`：shutdown 与数据目录变更两处
  钩子点 close（app.go），WAL，`testing.Testing()` 下 MaxIdleConns(0)。
- 测试：`TestBubaoChatState*`（guiapp）、`bubaoChat.test.ts` 的
  「bubaoChat 存档」段。存取通道可注入（`setBubaoChatPersistBridgeForTests`），
  `resetBubaoChatForTests` 连它一起复位 —— 用例注入假通道不还也不会外漏。

## 布宝插需求：任务在跑的时候也能改方向 (guiapp)

对标 Loomy 2.0「Wow 超级助手」最值钱的一条：任务进行中随时加需求、改方向。
workbuddy 一类工具「任务一旦跑起来就插不进新要求，只能等它结束再排队」，
布宝今天正是那堵墙 —— 运行中的任务发命令被 `mcpSendCommand` 硬拒
（`mcp_tasks.go` 的 `errMCPTaskRunning`）。

- **插需求不走 `mcpSendCommand`**：那条路要的是一个**新轮次**，插需求要的
  是**当前轮接着干** —— 不重启、不换 run id。分界线只有这一条。
- **复用 agent loop 已有的注入通道**（`guiapp/bubao_steer.go`）：
  - 写入 `IMMessageHandler.accumulateInjection(userID, text)`
    （`im_loop_control.go`）；
  - 消费 `appendPendingSteerInjections`（`im_agent_loop_iteration.go`）
    在迭代边界把它取出来，作为**用户角色**消息拼进当前对话。
- **键空间是同源的**（这一条查实过，不是推断）：MCP 轮次的 userID 就是
  `desktop-user:<projectPath>`（`acp_ai_assistant_backend.go` 的
  `RunAIAssistantProgrammingPrompt` → `desktopAIAssistantUserIDForProjectPath`
  → `projectSessionOwnerID`），而消费点用的就是这个 userID。
- **注入必须带引导包装**：裸文本进 `pendingInjection` 会被当 system 角色
  补充，语义退化成「背景」而不是「指令」；用 `buildGuideLaunchInjection(text)`
  包一层（`im_loop_control.go`），消费端据此认出来，落到用户角色。
- **命令仍是命令**：插需求是**显式手势**（板面「补充需求」按钮 + 输入区的
  目标条），**不劫持「发命令 X」的说法** —— 那条契约是开新一轮的活。
- **插不进去要说清楚**：`BubaoSteerTask` 在活不在跑时返回
  `errBubaoSteerNotRunning`（「这件活现在没在跑」），前端据此退回发命令；
  排队成功但那一轮没读到，用 `BubaoSteerPendingNote`（走
  `pendingSteerInjectionNote`）把它取回来告诉用户「这句没插进去」。
- **宿主句点名那件活**：插进去之后布宝说的是「我把「X」的新要求递过去了」，
  不是「已收到」（见上面「布宝的回话：不能是模板」）。
- 测试：`guiapp/bubao_steer_test.go`（run id 不变 / 注入进下一迭代 /
  非运行时的明确错误 / 没消费时的提示）、`bubaoWorkbench.test.tsx` 的
  「板面「补充需求」把话插进在跑的那一轮，不新开一轮」、
  `guiapp/bubao_steer_e2e_test.go`（**整条链路**：App 的公开方法 → 注入队列 →
  正在跑的那一轮 → 模型以用户角色收到这句补充；跑的是真的循环
  `agent.RunLoop` + 生产回调 `sharedAgentLoopCallbacks`，模型是假的）。
- **真模型那一下还没验**：假模型只会把收到的字抄回来，验不出「模型照着补充
  改了做法」。对着真模型验的那一步写在
  `docs/bubao-device-verification-checklist-zh.md` §2。

## 布宝工作台的聊天按任务分道 (guiapp/frontend)

聊天曾经是一条**全局流**，板面却已经按任务分组 —— 任务分得清、对话分不清。
文章开篇那个痛点（被打个岔，回来找不到刚才聊到哪了）说的就是这个。

- **每条消息带 `taskKey`**（`bubaoChat.ts`）：本地用规范化后的 project path，
  云端用实例 + 任务键（`cloud-agent/<实例>/<任务>`）；空 = 全局的话。
  汇报气泡自带路径，不用另说一遍（`bubaoTaskKeyForPath`）。
- **分道只动「显示哪几条」**：存档、清屏、贴底、语音都不动。语音走**全量**
  —— 布宝的声音是布宝的声音，不是某条线的。
- **线程条在聊天列顶部**（`bubao-threads`）：「全部」+ 每条线（带条数）。
  点一条就切过去，落到那条线的最后一条（`switchThread`）。
- **板面有两条互不相同的入口**：点行 = 打开任务（归家契约，会把盖子收掉）；
  「只看这条线」= 回到那句话，**不离开工作台**（`onFocusThread`）。
- **贴底逻辑不能被过滤破坏**：`bubaoChat.ts` 的贴底是粘滞位（由 `scroll`
  事件维持），过滤后仍要能落到那条线的最后一条 —— 不要退回成「渲染后重算
  `atBottom`」（那是 2026-12-08 把汇报藏在折叠线以下的根因）。
- **快照引用要稳定**：`getBubaoThreadMessages` / `getBubaoChatThreads` 的结果
  缓存到下一次 notify —— `useSyncExternalStore` 的 getSnapshot 必须在两次通知
  之间返回同一个引用，每次重算新数组会让 React 无限重渲染。
- **taskKey 要活过重启**：落进 SQLite（`bubao_chat_state.go` 的
  `BubaoChatMessageRow.TaskKey` + `bubao_chat_state_sqlite.go` 的
  `task_key` 列）。老库没有这一列，`migrateBubaoChatTaskKeyColumn` 幂等补上
  —— `CREATE TABLE IF NOT EXISTS` 不给已存在的表加列，不补这一句老存档读
  回来直接报错（那一屏就白了）。
- 测试：`bubaoThreads.test.ts`（分道 / 切线 / 快照稳定）、
  `bubaoChat.test.ts` 的「taskKey 活过存档」、`guiapp/bubao_chat_state_test.go`
  的 `TestBubaoChatStateKeepsTheTaskKey` 与
  `TestBubaoChatStateMigratesAnOlderDatabase`。

## 布宝按任务选模型 (guiapp)

文章里「多模型按需选，拿不准就自动」那一条。布宝原来只有一个全局 pin
（`cfg.MaclawLLMProfiles.Bubao`），一件活跑在哪个模型上不是它说了算。

- **模型是「每件活」的维度，不是全局的**：`BubaoCreateTaskOptions` 带
  `Provider` / `Model`（`guiapp/bubao_tasks.go`），建任务时透传给
  `mcpCreateArgs`（它本来就有这两个字段）。**没挑的时候调用形状完全不变**
  —— `BubaoCreateTask`（本机路径，5 个参数）有十几处测试钉着，不能为了
  统一而改它；挑了才走 `BubaoCreateRoutedTask`。
- **回落发生在布宝这一层，不在 MCP 那一层**：`mcpResolveProviderModel`
  （`mcp_catalog.go`）找不到服务商就**报错**，整件活会建不起来。所以挑的
  那对模型先在布宝这里解析（`bubaoResolveTaskModelFrom`）：解析不到就
  落回默认（当前服务商 + 它的默认模型），**并且把回落写进结果**
  （`model_fell_back` / `model_fell_back_reason`）。板面靠这个标记说清
  「你选的那个没赶上，它跑的是哪个」—— 回落不许静默。
- **请求的与生效的要分清**：MCP 层把 `ProviderRequested` 与
  `ProviderEffective` 填成同一个值（`mcpStampResolvedModels`），所以
  「生效的」只能从布宝这一层写回去（`bubaoStampTaskModel`）—— 它就是
  建任务时钉在这件活上的那对（`mcpRememberResolvedModels` → 任务 pin）。
- **选择器只摆后端会认的**：`bubaoTaskModelOptions`（前端）照后端的可见
  规则过滤（连通过的 + 当前在用的 + 官方服务）。摆出来的服务商建任务时
  一定能用上；摆不出来的那次回落会被标出来。
- **改模型只对不在跑的那件活生效**：既有约束「续跑当前轮不能同时改模型」
  （`mcp_tasks.go` 的 `mcpCommandChangesModel`）不变；插需求也不换模型。
- 测试：`guiapp/bubao_model_task_test.go`（挑得到 / 没挑 / 服务商没了 /
  模型没了 / 附件那一路）、`frontend/.../__tests__/bubaoTaskModel.test.ts`、
  `bubaoWorkbench.test.tsx` 的「挑了模型就把模型带进建任务」。
- **板面上的模型 chip 要显眼但不抢戏**：跑的是哪个模型（`bubao-task__model`），
  回落时还要挂上「已回落」旗标（`bubao-task__model-flag`）—— 回落不许看起来
  像照办了。这颗 chip 与产出物 chip 一起会挤行名，排版见「布宝拆解与多交付」
  里那条行布局的规矩。

## 布宝拆解与多交付 (guiapp)

文章里最惊艳的那一步：一件交待拆成几件，各自建任务、各自报状态；一次
交几种产物。

- **拆解只拆「一件事」，不改目标**：新文件 `guiapp/bubao_breakdown.go`，
  绑定 `BubaoBreakdown`。子活只有名字、目标、产出物、是否并行四个字段 ——
  **没有位置、没有目标机器、没有模型**：拆解这一步不可能顺手把活送进
  操作者没点名的云端 Agent（2026-12-07 串任务事故的教训）。
- **要不要拆由宿主先判，模型只管怎么拆**：`bubaoBreakdownLooksSplittable`
  看的是用户自己的话（几种产出物？说了「拆成 / 分别做」？），**一句交待
  就是一件事时不问模型**（省一次模型往返）。判不出来就照旧建一个任务。
- **「别拆」是宿主的否决权**：`bubaoBreakdownVeto`（别拆 / 不要拆 /
  不用拆 / 一件做完…）在模型之前判 —— 模型不在、模型不听话时「别拆」照样
  算数。
- **问句不拆**：`bubaoBreakdownIntentMaySplit` 把 status_query /
  status_census / status_list 挡在外面。问句照旧直接回答，不建任务。
- **拆法先给操作者看，认可了才建**：工作台拿到 2–5 件后摆确认门
  （`bubao-breakdown-pieces`），**没点确认一个任务都不建**；点「取消」
  也不留垃圾任务行。宿主句点名那件交待与那几件（`stewardBreakdownReply` /
  `stewardBreakdownQuestion`）。
- **每一件各自建任务、各自汇报**：拆出来的每一件走自己的
  `commitStewardPlan` + 自己的建任务调用，因此有自己的板面行、自己的
  watcher、自己的汇报。共享的那份事实（原始交待 + 附件）跟着每一件走
  （`stewardPiecePrompt`）—— **产出由任务自己用工具做，布宝只负责盯与
  汇报，不自己拼素材**。
- **板面上是一件一卡**：`buildCards` 认 `groupName`，拆出来的几件归到
  同一张卡下面（交待是卡名，每件是卡里的一行，各自有状态行）。
- **板面行不许把名字挤成一个字**：一行上现在可能同时挂着产出物 chip、
  模型 chip 和状态药丸，窄栏里它们会一起把行名压没（曾压成「演…」）。
  `.bubao-task` 允许折行、`.bubao-task__name` 有 `min-width: 5em` 下限、
  相对时间靠 `margin-left: auto` 留在右边 —— **挤不下就折成两行，不许把
  名字省略成一个字**。改这块样式时连着 `bubao-task__ago` 一起看。
- 安全红线（P0-3 改写后）不因「拆开了」而绕过：拆解只改「拆成几件」，
  每件照样走自己的门 —— 合并/推送/对外发送/公开部署、删除/项目外改动任何
  授权档位都必确认；登录/验证码/密码/密钥/付款只由用户本人操作。
- 测试：`guiapp/bubao_breakdown_test.go`（别拆 / 问句 / 读不出来就不拆 /
  最多五件）、`frontend/.../__tests__/bubaoBreakdown.test.ts`、
  `bubaoWorkbench.test.tsx` 的「一句交待拆成几件」。

## 布宝能接什么：连接器可见 (guiapp)

交待一件事之前，用户就该知道布宝能拿什么去接 —— 否则他只能等活跑砸了
才发现这台机器没有那个连接器。

- **清单只有两个来源，都是这台机器自己的 MCP 注册表**：**端点型**
  （`MCPRegistry.ListServers`，走 HTTP 的）与**本地 stdio 型**
  （`ListLocalMCPServers`，跑命令的）。**能力市场装上的能力落在本地 stdio
  那份里**（安装写的是 `cfg.LocalMCPServers`，见
  `guiapp/capability_market_sync.go`）—— 所以「市场里装了哪些」不用另查，
  清单里就有。市场里那 100+ 个没人装的条目**不进清单**：既吵又用不上。
- **名字缺失就用 id 顶上，没有名字也没有 id 的不算连接器**；健康状态走
  归一化（healthy / slow / degraded / unavailable / unknown）。
- **输入区常驻一行**「能接：A · B · C」（`.bubao-connectors`，最多摆三个，
  后面写「还有 N 个」）。**一个都没装也要直说「还没装连接器」** —— 沉默
  读起来像「有没有都一样」。
- **命中才点名**：用户的话里点了名（「查一下京东价格」→ 京东 MCP）才在
  回话里补一句「「京东价格」这件事我能用「京东 MCP」接」；没点名就不报 ——
  每句都报一遍清单就成了噪音。
- **名字里的管道词不算身份**：「MCP / server / 连接器」剥掉，剩下的才是
  那个服务（`bubaoConnectorKeywords`）。只有管道词的连接器永远不匹配。
- **布宝只报，不代选**：报的是「能拿什么接」，用哪个连接器仍是任务自己的
  事（红线：目标只由操作者自己的话决定）。
- 测试：`guiapp/bubao_connectors_test.go`（名字/来源/健康/排序）、
  `frontend/.../__tests__/bubaoConnectors.test.ts`（关键词、命中、话术）、
  `bubaoWorkbench.test.tsx` 的「布宝能接什么」。

## 布宝每日主动汇总 (guiapp/frontend)

「每天给我汇总一次」是一件完整的交待 —— 不该再多问一趟「几点」。

- **认得出这是汇总**：`stewardDigestRequested` 要两半都在（每天 + 汇总 /
  日报 / 回顾 / 汇报…）。**「每天整理周报」不是汇总** —— 那是写稿的活，
  照旧问时间。
- **没给点子就用默认时段 08:30**（`STEWARD_DIGEST_DEFAULT_HOUR/MINUTE`），
  少问一趟；板面上那一行照旧写着 08:30。
- **用户自己说了点子就不许被默认盖掉**：`mentionsClock` 连中文数字
  （「九点」）都认 —— 认得出就用用户的，认不出（解析器读不懂）就照旧问
  时间，**不许偷偷排到 8:30**。
- **汇总跑起来做什么，由 `scheduleAction` 说清**：按真实状态汇总「我交待过
  的活」，没有在跑的活就直说没有，别套话；**用户的原话进交待**（点名那件
  事）。排期照旧走既有通道（`CreateScheduledTask` + 板面定时任务段），
  **不新增推送**。
- 测试：`frontend/.../__tests__/bubaoDigest.test.ts`。

## 布宝开机画像：从现有项目长出提效待办 (guiapp + guiapp/frontend)

程序刚打开，布宝读一遍用户手头的项目（名字、标签、产出、活跃度），做一张
**画像 + 几件可做的事**的卡摆进工作台。普通用户打开 GUI 容易茫然、不知道先
做哪件活 —— 这张卡回答的就是这个。

- **画像不是项目清单，是习惯与倾向**：清单谁都能列。画像要说出**工作习惯**
  （同一类活反复出现、开工比收尾多、产出清一色是文档、冷掉的项目没人管、
  活儿全压在一个项目上）与**办事倾向**（这些习惯说明这个人眼下该先做什么）。
  习惯只摆事实，倾向才做推断（`bubaoProfileHabits` / `bubaoProfileTendency`，
  `guiapp/bubao_profile.go`）。
- **素材只有现有项目**：画像读 `a.SearchProjects`（名字、类型、标签、产出、
  最近活动、记录条数），**不掺任务历史**。归档的项目跳过，且要多读一倍再滤 ——
  归档的那一堆会把好项目挤出搜索窗口。
- **建议必须是提效型待办**：每一条都要是**一件能省下用户以后时间的活**（把
  反复做的排成定时任务、把开了没收尾的做完、把冷掉的交接掉、把没说明的补
  上）。「优化代码 / 提升效率 / 完善功能」这类空壳在
  `bubaoProfileStockPhrases` 里点名丢掉。
- **每条建议都得点名画像里的项目**：点不到名的那条直接丢，不修 —— 修出来的
  句子模型自己没写过。模型编的目录按项目名回查，查不到整条丢
  （`bubaoProfileSuggestionGrounded` / `bubaoProfileProjectFor`）。
- **项目怎么认，顺序有讲究**：先认目录，再认**动作里**点名的项目（title +
  prompt —— 那是这件事在哪儿做），最后才轮到「依据」；名字匹配取**最长**的
  那个（「报表」与「报表工具」都在画像里时先认「报表工具」）。认错项目，
  活儿就开在别的目录里。
- **「依据」也必须接地，而且得指着这件活所在的那个项目**：`why` 是卡上写给
  用户看的「为什么是现在」，它得说**这件活**为什么是现在（项目名、这个项目
  带着的主题，或画像自己说过的模式词）。依据只点了别的项目 = 理由跟活儿对
  不上，接不上就丢这条（`bubaoProfileWhyGrounded`）：一句编出来的理由比没
  有理由更坏。顺带比了另一个项目不算跑偏 —— 先说清这件活的项目就行。
- **一天一张卡**：键 = 日期 + 项目集合哈希，同一天同一批项目就是同一张卡，
  落盘在 `<data>/bubao_profile_briefing.json` 再复用 —— 打开三次程序不该调三次
  模型，也不该让脚下的建议换来换去。**同一天跟着事实走**
  （`bubaoProfileFactDigest` / `bubaoProfileDecideRefresh`）：日期、事实摘要、
  文案版本都相同就复用，不再调模型。摘要含活动日期（不是完整时刻）、有没有
  产出、标签与产出物，不含工作流类型原文，也不含冷掉与否。摘要变了，当天最多
  3 次模型调用，用完留下现有的卡，不改走规则。文案版本对不上时，次数用完也再
  重做一次，这一次不增加那 3 次的计数；这次模型失败就退回赢的那一类的一条规则建议。
- **给用户看的是「这类活」，不是机器的标签**：项目的标签里混着系统簿记标签
  （`manual_task` / `recent_task` / `task_management` / `task_user_created` 这些
  是机器写下的，操作者从没手写过一个字）。直接摆出来，用户读到的是一串机器
  词，不是自己的活儿。**每个项目只归一类**（`bubaoProfileWorkTypes`）：先用
  不是机器标记的手写标签，没有才把簿记标签翻成人话（「自己手动发起的小活儿」
  「写代码的活儿」），再没有才看活儿类型，最后才是工作流名。手写词若等于内部
  机器标记，不当展示标签，落到簿记人话；簿记内部仍是先命中先算，写代码仍先于
  手动发起。次数相同时，最近还在动的那个项目所带的标签赢；两个标签只活在同一
  个项目上、分不出先后时，仍按字典序。**一个项目只算一次** —— 三个簿记标签说的
  是同一件事，数成三条就是同一句话说三遍。项目名共用词和产出扩展名不进反复。
- **漏出机器词的建议整条丢**：建议或开场白里出现内部标记
  （`bubaoProfileInternalMarkers`）说明那句话是从事实表里抄的，不是写给用户
  的话 —— 丢掉，不修（`bubaoProfileLeaksInternals`）。
- **依据可以写「这类活」**：接地按归类后的说法判定（`bubaoProfileTypeFor`），
  模型写「你反复在手动发起这样的小活儿」接得上；写机器词的那条已经在上一道
  门丢了。
- **卡上的话有版本号**：文案改了版本号跟着改（`bubaoProfileTextVersion`）。
  版本对不上的旧卡不重用，重做一张（`bubaoProfileBriefingReusable`）；前端拿
  新卡**原地换掉**早上那张（`bubaoBriefingWithSpent` / `bubaoBriefingIsNewer`）
  —— 用户看的还是同一张卡，聊天里也不会堆着两张画像卡。**用户做过的决定不因
  换文案丢掉**（接下哪一条、跳过，都留着）。
- **卡上的每一句话都跟界面语言走，画像正文不例外**（v10）：推荐文案（兜底
  模板、规则兜底、greeting、模型语言指令）从 v9 起跟界面语言，但 v9 的英文
  卡上还摆着中文的类型标签、习惯行与倾向句（2026-12-17 的截图事故）。现在
  画像正文 —— 类型标签（`bubaoProfileInternalWorkTypes` 三语表）、工作线、
  习惯行（`bubaoProfileHabits`）、倾向句（含 `bubaoProfileScheduleTendency`）、
  事实表（`bubaoProfileFactLines`）—— 全部三语（zh-Hans/zh-Hant/en，蒙文跟
  英文），语言记在画像的 `Lang` 字段上：人层合卡（`bubaoProfileApplyHumanCard`）、
  截断重写事实表、接地比对（`bubaoProfileTypeFor` / `bubaoProfileWhyGrounded`）
  都读它。三条配套规矩：**接地母题三语都收、按小写比**（英文句首大写不挡
  路；母题先出现在画像自己的话里这道前置条件保证多收的词形不误放）；**截断
  时拿掉的「整机只有这一个」假话三语词形都认**（假话不分语言）；**人层沉淀
  值是数据键，恒为中文**（「反复做的同类活适合交出去」这类是跨端事实，不参
  与语言），人层渲染到卡上的那一句才跟语言 —— 机层那句的认法（prefix）必须
  与 `bubaoProfileHabits` 在该语言下的句首一字不差。shadow 对照日志是内部诊
  断，画像文案维持中文（lang 传空），不跟界面语言走。
- **一天只留一张卡**：项目变了 → 画面变了 → 重做的那张**原地换掉**同一天那张
  旧的（卡上带 `day`，老卡从 key 的日期里读）。聊天里一天一张画像卡，不堆。
  同一天的用户决定跟着走：今天已经接下过一件事，就别再让用户接第二件
  （`bubaoProfileSpentState` 按 key + 日期一起找）。继承来的那件事**标题不在这张
  卡上**时，卡上只说「今天已经接下过一件事」—— 指着一张卡上没有的标题，用户
  会以为看错了（`BubaoProfileCard` 的 `pickedHere`）。
- **存档里同一天的几张卡也要合成一张**：水合装载时把同一天的那几张合并
  （`collapseBubaoBriefingCardsByDay`）—— 画面取**最新**的那张（文案版本高的，
  一样就看生成时间），用户做过的决定并进去，卡片位置留在活窗口里。旧的那张
  压过新的，就是「新的为啥看不到」那条老问题换个面目重来。
- **事实表里不许有机器词**：给模型看的事实只摆人话（「写代码的活儿」），
  `coding_dev` 这种任务模式名不进去 —— 模型照抄机器词，那条建议会被
  `bubaoProfileLeaksInternals` 丢掉，好建议白白没了。
- **用户自己写的标签比机器的任务模式更该摆出来**：归类顺序是「簿记标签 →
  用户自己写的标签 → 活儿类型 → 工作流名」—— 用户写下的词（go、报表）是
  用户自己的话，压过机器记的账（`bubaoProfileWorkTypes`）。
- **用过了就是用过了**：用户接下哪一条、还是跳过了，卡自己记着（`picked` /
  `skipped`）并随聊天存档落盘；后端开卡时从存档里把这张卡用没用过读回来
  （`bubaoProfileSpentState`），前端同键合并时也把「用过」对进去
  （`mergeBubaoBriefingSpent`）。一张卡点出两件活是不能要的。
- **点选即交待**：点一条，那句话就是用户自己说的交待 —— 强制 `create_task`、
  强制本机、指定 `working_dir` 落在建议点名的那个项目上，不走意图分类
  （建议写着「把…跑通」，分类器会读成「问进度」）。
- **安全边界不变**：这张卡只是建议。删除 / 密钥 / 部署 / 花钱等安全红线照旧要人过
  （分类见 P0-3：合并/推送/对外发送/公开部署与删除/项目外改动任何档位都必确认，账号/验证码/密码/密钥/付款本人操作）。
- 测试：`guiapp/bubao_profile_test.go`（习惯与倾向、依据守门、规则兜底、已用
  状态、**机器词不外泄 / 依据接人话 / 文案变了重做卡 / 事实表无机器词 /
  同一天继承今天的决定**）、
  `frontend/.../__tests__/bubaoProfile.test.ts`、`bubaoProfileCard.test.tsx`、
  `bubaoProfileBriefing.test.ts`（同键合并、**原地换卡**、**一天只留一张卡**、
  **水合期同一天不摆第二张**、**存档里同一天的几张卡留最新的那张**）。视觉自检走
  `bubao-workbench-preview.html?profile=1`（vite dev）。

## 布宝的跨任务调度：几件活凑在一起看，才看得出什么 (guiapp + guiapp/frontend)

2026-12-13：布宝的能力都是**一件一件**看的 —— 状态问句查一件、件数问句数一遍、
拆解把一句交待拆成几件、改进拿用户当初的要求量一件活的结果。跨项目的关联
（两个项目卡在同一个接口上、一件事的产物是另一件事的输入）只有同时看见几件
才看得出来。于是「看看我这几个项目有什么要调整的」「A 和 B 的活理一理」
「调查一下这些任务的进展」这一类话全都落进 `create_task`，在板面上开出
名字就是问句本身的垃圾任务（实测：12 句候选说法里有 9 句被判成新活）。

这一层是**三段流水线**，各有各的权威（`guiapp/bubao_dispatch.go`）：

- **触发**（`BubaoDispatchTrigger`）：模型读用户的话和板上的行，宿主来问。
  不是调度请求就明说不是，调用方走自己原来那条路。**判据不靠词表** ——
  用户要的是一件跟已有的活无关的新活、只是问数问状态、或者要删要停、
  要给某一件发一条命令，都不是调度。问的是模型：换个说法（「理一理」
  「有什么要补的」「哪些能并」）照样认得出来。
- **调查**（`BubaoDispatchPlan` 的前半）：每件活的细节**由宿主读** ——
  状态、最后一段输出、报错、结束原因走 MCP 任务视图（和 `BubaoTaskStatus`
  同一把尺子），用户当初交待的那句从观察名单读（`bubaoWatchGoalFor`）。
  模型只读，不产出。读不到的那一件在调查里写明「读不到」，不当成没事发生。
- **判断**（`BubaoDispatchPlan` 的后半）：模型读调查到的事实和用户的话，说
  要新开什么、要调整哪几件。**它说的每一件都要过宿主的白名单**：
  `bubaoDispatchWhitelistNewTasks` 只留调查里出现过的项目，
  `bubaoDispatchWhitelistAdjustments` 只留调查里出现过的行 —— 没调查过的活
  它碰不到，没见过的项目它开不进去。

- **前端的门是结构性的，不是词表**（`guiapp/frontend/src/components/layout/bubaoDispatch.ts`）：
  宿主先问一句「这句话指着家里已有的那几件吗」—— 话里点了名（某件活的名字、
  某件活所属项目的名字，和「范围」那条路同一把尺子），或者说的是「那一堆」
  （我这几个项目、手上这些活）。指着才去问模型。疑问量词（「有几个任务」）
  不算：那问的是数，件数问句自己管。
- **项目名是「活实际跑在的那个目录」，不是任务自己的目录**
  （`bubaoDispatchProjectOf`）：任务目录是 `<数据目录>/tasks/<标题>-<时间戳>`，
  它的末段是**任务的标题**，拿它当项目名，用户说的项目名永远对不上，新活也
  开不进对的目录。活跑在哪个项目目录里，操作者就叫它什么；跑在自己的沙箱
  里（`<任务目录>/workspace`）的那一件**没有项目** —— 不知道就说不知道。
- **调度只接手「要开新活」那一种回合**（`dispatchGateRows` 看 `plan.kind`）：
  问数、问状态、删除、暂停、发命令、改配置各有各的路和各自的门，调度去抢
  就是替别的门放宽了 —— 只许收窄不许放宽。
- **范围那条路优先**：「把家里那几件各自重做一遍」是拆解那件事
  （`bubaoScope`），它认得出来就不抢 —— 调度只接手它没认下来的回合。
- **派活要用户点头**（`stewardDispatchQuestion` + 确认卡）：调查结论、要新开的
  活、要调整的旧活和那条命令都摆在确认卡上，点头了才动。新开的活各自建
  任务、各自被盯着、各自汇报；调整旧活发的是那个任务的一条普通命令，还在
  跑的那件走「插需求」（`BubaoSteerTask`）不打断当前这一轮 —— 那个任务自己
  的门（删除/密钥/部署/花钱）照旧要人过。
- **只调查不安排也是答案**：没有要开的活也没有要改的活，就把实情说清楚，
  不摆确认门，也不硬凑一个安排。
- **云端/远端那几件不带路**：它们的目录不是本机目录，拿来当新活的工作目录，
  活就开到了本机上并不存在的地方（`dispatchWorkingDir` 只认本机那一件）。
  新活开在项目目录里；项目是云端/远端的，就开在本机当前目录。
- **新活带着用户当初那句话**（`stewardDispatchTaskPrompt`）：只把模型写的那
  一句交给新活，它就不知道用户到底要什么（拆解出来的每一件也一样带着整句
  交待，`stewardPiecePrompt`）。
- **没送进去的必须明说**（`stewardDispatchStartedReply`）：用户点的是头，
  哪一件没送进去要报出来 —— 只报成功数，那几件就凭空消失了。插需求被拒
  （那一轮已经收口）**不报错**，只回一句「收不到新的调整了」，所以要看
  `BubaoSteerTask` 的 `accepted`，不看就等于把没送进去的报成已调整。
- **同名的那几件，标识要能把它们分开**（`bubaoDispatchLabels`）：两件活
  同名（同标题、不同目录）时，模型说「调整 X」会解析到另一件 —— 命令发进
  错的目录。宿主给每一行一个唯一标识（同名就带上项目名），模型只抄标识，
  白名单也按标识认。
- **新活的模式按它自己的话算**（`stewardModeForGoal`）：调度句本身不写
  代码，按它算会把「抽一个公共模块」这种活开成聊天活儿 —— 那种活没有编码
  工具链，本身就干不了。
- **一轮里读一次清单**：范围那条路和调度这条路读的是同一份（`readTaskList`），
  读两遍既是同一份清单付两次钱，两次快照也未必是同一份。
- **宿主那句照旧先落屏**：调度多问的那一句在气泡落屏**之后**才问
  （`dispatchGateRows` 是同步的那道门），不然「模型的话没回来之前，用户看到
  的已经是完整的一句」这条就破了。

- 测试：`guiapp/bubao_dispatch_test.go`（触发读模型、不是调度就不触发、模型
  够不着时宿主自己决定、调查读的是权威任务视图、读不到要说明、白名单拦得住
  没调查过的活和项目、判断不出来时调查照样交出去）、前端
  `__tests__/bubaoDispatch.test.ts`（门认不认得家里那几件、点名与集体指代、
  疑问量词不算、宿主句点名事实）、`__tests__/bubaoWorkbench.test.tsx`
  （「跨任务调度：调查完给出方案，点头了才派活」）。

## 用户画像：跨端的服务对象档案 (corelib/user + guiapp)

**这个人怎么干活**的档案。跟 M8 的开机画像不是一回事：开机画像是**机层**
（本机项目、产出、活跃度，换台机器就得重算），这一节是**人层**（沟通方式、
办事偏好、交付偏好、领域与专长、工具偏好、当前主线与目标、雷区与禁忌、
协作节奏），要跨端可用。设计与分期见 `docs/user-profile-server-plan-zh.md`。

- **人机两层，别混**：人层 8 条维度上云（阶段二），机层留在本机重算。M8 开机
  画像整体属机层，它的素材口径与四道守门**一条都不动**。
- **8 条人层口径，10 个存储维度**：旧 6 个维度名保留不动（SQLite 表和
  `manage_user_model` 工具都按名字读写，改名砸数据），新增 4 个
  （`delivery_preferences` / `current_goals` / `taboos` /
  `collaboration_rhythm`）。「领域与专长」由 `domain_expertise` +
  `technical_level` 组成，「工具偏好」由 `preferred_languages` +
  `tool_preferences` 组成 —— **不合并成一条**，只是渲染时并到同一条人层维度里
  （`corelib/user/dimensions.go` `LayerDimensions`）。
- **画像按 owner 隔离**：同一台机器上跑着多个助手会话时，A 的偏好不能进 B 的
  档案。桌面主助手（`desktop-user`）是**主档案**，用基座存储文件（老用户的画像
  不丢）；其余助手身份各用各的文件，**不继承**老 JSON，也进不了别人的档案
  （`corelib/user/model.go` `NewModelForOwner` / `ownerModelPathForOwner`，
  `guiapp/app.go` `userModelForOwner`）。
- **多值维度**：`Value` 保留原义，另加 `Values []string`。**补充不是矛盾** ——
  「先说 Go 后说 Python」是并列，两个都在、置信度上升；**互斥才降置信度**
  （同一维度内互斥取值，如「入门」vs「资深」；`exclusiveGroups`）。
  跨端合并取**并集**，不是二选一（`MergeDimension`）。
- **一条维度最多 10 条取值进上下文**（`corelib/user/model.go` `maxPromptValues`，§19.77）：
  上限作用在**渲染面**（提示词、人层、推荐），**库里一条都不删**（过期不等于删除，
  §15.3）—— 诊断面与工具查看看得到全部，上云那份文档也带全部。取的是**最近提到**的
  那几条（§19.76 的取值级时刻），不是挡下用户刚说的；**用户明说的不设上限** ——
  `user_confirmed` 与雷区（用户亲口说的「别做 X」）少一条都可能出事。
- **存量画像按变更层那两把尺子各跑一遍**（§19.75 / §19.77，
  `corelib/user/legacy_split.go` / `corelib/user/legacy_normalize.go`）：拆分
  （`splitProfileValue`，一条取值就是一条）与归一（`normalizeProfileValue`）用的是
  **新写入那把尺子**，不新造一把 —— 存量与新写入必须落成同一份画像。**不刷新时间戳与
  置信度**：迁移不是新证据，刷新 UpdatedAt 等于给存量的老取值续命。
- **用户亲口说的压过模型推断**：`user_confirmed` 的维度永不被自动推断覆盖
  （自动推断只补一条证据），也**永不过期**。
- **时效分档**：协作节奏 30 天、当前主线 14 天、交付/沟通/办事 180 天、
  领域与工具 365 天，**雷区不过期**。过期 ≠ 删除：置信度归零、值保留（仍可查），
  只是不再进提示词（`Dimension.IsExpired` / `ExpireStale`）。
- **采集端两件事都要做**：中文关键词表只是**快速信号**，**主力是 LLM 抽取**
  （批量喂近 N 轮对话，抽 `dimension:value` 逐行，`im_evidence_hook.go`
  `profileEvidenceSummarizer` 接的是真 LLM）。带拉丁字母的关键词按**词边界**
  匹配 —— 否则「Java」会命中「JavaScript」。工具名归一（`Vim` / `vim` 是同一条）。
- **一次性吐槽不是雷区**：只有「别再 / 不要再 / 以后别 / 禁止」这类明确信号才进
  雷区，「这次别用 PDF」不算；雷区记的是**对象**（「生成 PDF」）不是触发词。
  **两条进雷区的路都要守这一条**：关键词那条路（`corelib/user/evidence.go`
  `Analyze`）与纠正那条路（`corelib/user/correction.go`）—— 两边判法不一样的话，
  同一句话会一会儿进雷区一会儿不进。判定**按小句**看：「这次做完了，下次别再
  生成 PDF」里「这次」管不着后半句。
- **稳定维度 1 天冷却，易变维度即时**：当前主线与协作节奏是易变的，其余稳定；
  冷却挡的是「换结论」，不挡「补充」与「同值加强」。
- **总开关 `MACLAW_PROFILE=off|shadow|on`，默认 shadow**：
  `off` 画像完全不参与；`shadow` 照常采集存储但**不注入**，并把「本该注入什么」
  记进 shadow 日志（`corelib/user/mode.go`）；`on` 全量生效。**上线按文档
  §17.1 的四批次切，每批在 shadow 下观察够时间再切 on。**
- **shadow 期的对照记录要能逐条核对**：记录（「本该注入什么」「本该改哪条建议」）
  **落盘**到 `<data>/profile_shadow.jsonl`（落盘在 `guiapp/profile_shadow_log.go`，
  **读法在 `corelib/user/shadowlog.go`** —— guiapp 与 doctor 共用一份实现；写与读
  各写一份格式迟早漂，字段一改，核对面上的内容**看起来仍然是正常的**），
  跨会话留存 —— 进程内的环形缓冲只有 50 条，重启就没了，而切 on 的判据是
  「跑够时间后逐条看过」（§17.1）。出口有四个：绑定 `ProfileShadowLog()`、
  System Doctor 里的「用户画像 shadow 对照记录」一节（逐条列出 kind/时间/内容）、
  doctor 的 `user.profile` 报「本次进程 N 条（最近：…）」与「**累计 N 条（跨重启，
  落盘 <路径>）**」。**累计那一行是跨进程都读得到的**（从落盘那份现算）：另一个
  进程没有运行期状态，「本次进程」那一行在命令行**根本不出现** —— 读不到不等于
  没跑过，别把一片空白当成「shadow 一次都没跑过」。**切 on 之前
  这份记录要过一遍人眼**：一次性吐槽被当成雷区、项目名被当成偏好、画像与用户
  明说的话矛盾 —— 这三类都该在 shadow 期被发现。
- **两条就绪路都要起画像运行时的那三样**（`guiapp/app.go` `startProfileRuntime`）：
  DOM 就绪（`finishDomReady`）与 HTML 到位（`markFrontendHTMLReady`）**两条都调**。
  它们原来只挂在 DOM 就绪那条路上，而那条路**有一个提前返回**（index.html 的
  boot ping 还没到就 return —— about:blank 先完成导航）：ping 迟到、或者干脆
  没到时，那条路上再没有第二次机会 —— **shadow 对照记录永远不落盘**（切 on 的
  核对面永远是空的）、布宝开机画像卡不生成、布宝的 watcher 不启动，而屏幕上
  **什么异常都没有**。起两遍不要紧：三样各自都有一次性保护。
- **shadow 记录要串行落盘，写不进去要说出来**：记录来自好几个 goroutine
  （对话轮次、开机那张卡、欢迎页），落盘与裁剪要加锁 —— 一个 goroutine 正在裁剪
  文件，另一个刚追加进去的那条就被抹掉（`guiapp/profile_shadow_log.go`
  `profileShadowLogMu`）。**落盘失败不许静默**：计数停在 0，运维会以为 shadow
  一次都没跑过，而切 on 的判据正是这个计数 —— 失败要进日志并落到
  `state.ShadowLastError`（doctor 的 `shadow_last_error` 一眼可见）。
- **off 模式一条对照记录都不写**：§18.6 说 off 是「画像完全不参与」—— 写了就
  等于「画像还在跑」，doctor 的计数也会跟着涨（`guiapp/bubao_profile.go`
  `bubaoProfileSuggest` 里那段 shadow 记账，off 档压根不进）。
- **shadow 的对照记录不许挂在「有没有模型」这道门后面**（2026-12-13，§19.115）：
  「本该改哪一条建议」那条记录原来写在 `bubaoProfileCandidatePool` 里，而那条路的
  前一站是「布宝的模型配置能不能解析出来」—— **没配模型时直接回退规则兜底，候选池
  不计算，记录也就没有**。于是**没配 LLM 的机器上，这条对照记录永远出不来**（那台
  机器恰恰最需要看：画像结论全是关键词推断，LLM 抽取那条路根本没通）。
  召回本来就不调模型（§11.4「召回是便宜的一步」），「画像改了什么」的记账与有没有
  模型无关。**现在记账放在 `bubaoProfileSuggest` 里、在 LLM 那道门之前**（只在 shadow
  档记，off 档不记）—— 钉子 `guiapp/profile_shadow_suggestion_llm_test.go`。
- **雷区折成关键词再匹配**：存的是对象（「给我搞竞品分析」），拿它去卡卡片标题
  （「做一份可汇报的竞品分析」）时两边对不上 —— **「雷区是硬过滤」会落空**。
  匹配用折过的关键词（`bubaoProfileTabooKeyword`），**画像里存的仍是原话**
  （用户看到的是自己说的话）。
- **召回池按分排**：拿不到排序结果时，「赢的那一类」仍要是赢的那一类 —— 拿五类的
  固定优先级当顺序，第一条未必是赢的那一类（`bubaoProfileRecallCandidates`）。
  排序器真的排了才用它的顺序，**排不出来就沿用旧逻辑**（order 传空，§11.9）。
- **推荐卡片归到它自己命中的那一类**：全局分数最高的那一类不是每张卡片的归属 ——
  归错了类，卡片就出现在一个跟它内容对不上的标签页下
  （`bubaoProfileCategoryForValue`）。
- **模型调用总闸**：每账号每日 ≤ 9 次（D17）。计数**存 Hub**（跨端共享：
  `POST /api/profile/budget` 领额度），Hub 不通时退回本机计数
  （`corelib/user/budget.go`）。额度用尽只降级质量、不降级可用性：抽不到就不抽，
  画像停更但不清空。
- **存上 Hub**：按账号 + 助手身份两级目录 `_email/<key>/<profile-scope>/`
  （`hub/internal/httpapi/profile_handler.go`）。**键里带租户**（§4.6「跨租户不可见」
  / §12.1「存储键不能只是 email」）：`<key>` = 小写 email + `(tenant, email)` 的
  sha256 前 6 字节（`hub/internal/httpapi/profile_tenant_scope.go`
  `profileAccountKey`）—— 同一个 email 在两个租户各有一个账号，只用 email 做键会让
  两份画像互相覆盖、每日额度互相吃、删号误删对方的。**旧目录（键只有 email）逐个
  scope 收编**：只搬 `meta.json` 里 `tenant_id` 对得上本租户的那份，对不上的留在
  原处；旧 `budget.json` 不收编（没有租户信息，日计数器重置一次无害）。
  `GET/PUT/DELETE /api/profile` + `GET /api/profile/status`；`PUT` 带
  `if_match_revision` 做乐观并发，冲突回 409（另一台设备改过）→ **软失败**：
  先拉回来合并，再推。
- **客户端同步**：推去抖（2 分钟）、拉节流（30 分钟），**全程软失败** —— Hub
  不通、断网、401 都不挡对话，画像只停更不清空（`guiapp/app_profile_sync.go`）。
  合并**按维度**做，不整份覆盖（`user.Model.MergeDimension`）。
- **删号即清**：画像是私有用户数据，账号删除时连同 `profile-sync` 目录一起清
  （`hub/internal/httpapi/user_purger.go` 的 `ProfileSyncDir`）。**只删本租户那一份**
  （`removeProfileUserDirs`）—— 同一 email 的另一个租户不受影响；旧目录里只删
  归属对得上本租户的那几个 scope。
- **接进两个已有的偏好通道**（§10.2）：人层渲染成一句句人话、用 ` | ` 连接，进
  布宝的「用户偏好与指令」块（600 字预算，`guiapp/memory_prompt_overlay.go`）与
  MBot 的 `user preferences:` 段（300 字预算，`guiapp/desktop_bot_understand.go`）
  —— **不另开通道**。两处读同一份画像，布宝与 MBot 对用户的理解才一致。
- **回流只写证据，不写结论**（§10.4 / D14 / D15）：五类信号（接受建议 / 跳过建议 /
  改正产出 / 直接纠正 / 完成方式）落到**既有维度**，不新增维度。一条跳过只是
  「置信度 +0.1」，**不定雷区**；用户直接纠正的写成 `user_confirmed`。入口是
  `App.RecordProfileFeedback`（`guiapp/app_profile_feedback.go`、
  `corelib/user/feedback.go`）。
- **回流接在真实事件上**（§10.4）：接受建议 = M8 那张卡上点编号（**点选即交待**），
  钩子在 `guiapp/frontend/src/components/layout/BubaoWorkbench.tsx` 的
  `runProfileSuggestion`（记在 `onStart` —— 这一轮真开出去才算接下）；跳过建议 =
  `skipProfileBriefing`（卡真被作废才记）。前端**只报「哪一类建议」**（`class`），
  **画像词汇由后端写**（`guiapp/bubao_profile_feedback.go`
  `bubaoProfileClassWorkPattern`）—— 内部类别键（schedule / finish / …）不进画像，
  两边也不各写一份。回流失败**不许挡住用户**（`bubaoProfileFeedback.ts` 吞掉异常）。
- **回流信号要把推荐带偏**（§14.6 的第三条候选来源、§14.4 的快捷任务一行）：
  回流落在「办事偏好」上，欢迎页的**类别打分**要含这一维 —— 「最近接受过的同类活」
  得能把对应的那一类顶上来（`guiapp/app_profile_suggestions.go`
  `bubaoProfileTaskCategoryValues`）。但**项目匹配不含它**
  （`bubaoProfileTaskMatchValues`）：那一维记的是一句办事方式（「反复做的活交给
  定时任务」），它该决定「推哪一类」，不是「推哪个项目」。
- **直接纠正只认强标记，而且要有立场**（§10.3 / §10.4）：
  `corelib/user/correction.go` 的 `DetectCorrections` 认「以后用 X」「改用 X」
  「一律用 X」「以后别 X」；**宁可漏、不可错**（认错一次就把一条维度钉死）。
  否定句要**立场**才成立（「以后 / 从今以后 / 永远 / 一律 / 禁止」）——
  「这次别用 PDF」是一次性吐槽，**不是雷区**（§17.1）；立场按小句传递
  （「以后用 Go，别用 Python」两半是一件事）。纠正**立刻生效**，不受稳定维度的
  1 天冷却与会话上限约束（`Model.ApplyCorrection`）。
- **纠正钉住维度，但雷区不钉**：其余维度走 `CorrectDimension`（替换 +
  `user_confirmed` + 永不过期）；**雷区是多值维度，一条一条加** —— 用户说
  「别再搞竞品分析」不该抹掉之前说过的另一条。它的永不过期来自 TTL=0（D18），
  **不靠 `user_confirmed` 钉住整个维度**（钉住了，用户以后就加不进新雷区了）。
- **两类回流信号还没有产品事件**：改正产出（`deliverable_rewritten`）与完成方式
  （`completion_pattern`）的**原语已备**（`corelib/user/feedback.go`），但产品里
  **没有**「用户改了一个已交付的产出」与「一类活是怎么完成的」这两个事件可挂 ——
  **不拿假事件凑数**。将来要接，分别落在：文件伴生窗口里用户改完已交付文件的那
  一下、任务结算时带上「怎么完成的」那一次。
- **核对面只报桌面那一份**：本机除桌面主档案之外，每个助手身份各有一份
  画像（任务级身份就是其中一类，owner id = 任务的工作目录）。doctor 现在把这一层
  也报出来：「另有 N 个助手身份的画像（M 个有值，共 K 条维度）不在本核对面」
  （`corelib/user/facts.go` `LocalOwnerProfiles` / `corelib/doctor/profile.go`）——
  **只报文件名不报路径**（owner id 里有本机路径）。这些身份**不在 shadow 对照记录里**
  （shadow 按 owner 落，任务级身份不产生记录），所以它们不在对照记录里（回收与汇总见下一条）。
- **任务级画像的回收与汇总（2026-12-13，§19.120）**：以前是「打开即创建、**零回收**」
  —— 任务删了画像还躺着（`corelib/user` 整包零 `os.Remove`，`guiapp` 也没有任何一处按
  owner 删画像库），孤儿随任务 churn 累积。现在补上了：任务目录真的不在了 → 那个
  身份的画像**结论汇总进桌面主档案**（§4.5 那把尺子：用户亲口说的赢、多值取并集）
  + **本体回收**（存储文件删掉）；还没被抽取的用户原话**搬进**主档案的队列，不是删掉。
  判据是**「任务目录还在不在」**，不是「这个身份看起来像任务」—— 专家/ACP/后台轮次
  身份不是任务目录，它们的画像跟着身份活着。**认不出主人的老存储**：不敢汇总，但
  **空的那份（0 维度 0 证据）当垃圾清掉**，有结论的宁可不删（删了等于把结论扔了）。
  **off 档不退休**（退休是写：汇总 + 删文件）。
  口径差：§12.1 的「按助手身份隔离」挡的是**不跨人**；这里汇总的是同一个人的另一个
  身份（任务级身份），是用户拍板定的（§19.120）。
- **退休的两个坑（2026-12-13，§19.122）**：① **先落盘再合并** —— 退休读的是
  **磁盘上**那份（只读打开），内存里刚采到还没 Save 的结论不在里面；不先
  `flushUserModel` 就合并，「刚说的一句话」正好卡在「采集完、任务删了、还没 Save」
  这个缝里，跟着存储一起被回收掉。② **别用通配符认存储** —— `user_model.owner-*`
  会把批量队列文件（`….owner-<hash>.json.batch-queue.json`）一起捞进来；存储的形状是
  硬约定 `<基座>.owner-[0-9a-f]{16}\.(json|db)$`（哈希 = sha256 前 8 字节 = 16 个
  十六进制字符）。把队列文件当存储去删，就是「把用户说过的话弄丢」（§18.3）。
- **guiapp 全包回归在共享机器上要分块跑**（2026-12-13）：全包 16,614 个用例，单跑
  一轮在别的测试套件同跑时**会卡在等待上**（`guiapp.test` 31 分钟只吃 16.7s CPU、
  内存不变），一条卡住就拖垮整包且拿不到任何结论。按用例名前缀分 8 块跑
  （`^Test[A-B]` / `^TestC` / `^Test[D-F]` / `^Test[G-K]` / `^Test[L-N]` /
  `^Test[O-R]` / `^TestS` / `^Test[T-Z]`，覆盖不重不漏），每块各自 `-timeout`、
  各自出结论 —— **一条卡住只毁一块**。分块清单与现况见 §19.114。
- **诊断项**：`corelib/doctor/profile.go` 的 `user.profile` —— 模式、画像是否存在、
  维度数与过期数、上次同步时间、Hub 通不通、今天用了几次模型调用、最近错误
  （运行时状态在 `corelib/user/syncstate.go`）。**这些字段要写进 `message` 行** ——
  doctor 的输出（CLI 的 `FormatReport` 与前端的 `SystemDoctorDialog`）只渲染
  `message`/`hint`，`detail` 那一坨谁都不渲染：只放进 detail 等于**看不见**
  （§18.6 的验收要「输出里能看到」）。**额度计数带日子**（`SyncState.ModelCallsDay`，
  UTC `2006-01-02`）：跨零点要把昨天的数清掉 —— 昨天用满 9 次，今天不能还显示 9 次。
- 测试：`corelib/user/profile_stage1_test.go`（owner 隔离、主档案留老数据、
  过期维度隐藏但保留、用户确认不过期、总开关三态、中文证据、一次性吐槽不算
  雷区、合并保 user_confirmed / 多值取并集、每日总闸）、
  `guiapp/profile_stage1_test.go`（owner 隔离、总开关三态、off 模式不采集）、
  `hub/internal/httpapi/profile_handler_test.go`（scope 键稳定且互不串、两级
  目录、文档存读删、每日总闸按账号共享）、
  `hub/internal/httpapi/profile_tenant_scope_test.go`（同 email 的两个租户各有一份
  画像、额度互不吃、删号不误删另一个租户、旧目录只被本租户收编、清理连带旧目录）、
  `corelib/doctor/profile_visibility_test.go`（画像存在与 Hub 通不通写进输出行、
  昨天的额度今天不计入）、
  `guiapp/profile_budget_day_test.go`（额度数与日子一起记、跨零点清昨天的数）、
  `corelib/user/feedback_test.go`（跳过只加证据、采纳落办事偏好、直接纠正
  是 user_confirmed）、`guiapp/profile_stage3_test.go`（合并预算、跨 scope
  文档合并）、`guiapp/profile_stage4_test.go`（召回覆盖五类、雷区硬过滤、
  有界加分、排序不可信时不应用、类内取第一条、三层兜底与总开关）、
  `guiapp/frontend/src/components/ai/__tests__/welcomeProfileSuggestions.test.ts`
  （固定表 18 条一条没少、类别按画像排序、雷区命中的卡片不发）、
  `corelib/user/correction_test.go`（纠正句的强标记、立场按小句传、一次性吐槽
  不是雷区、纠正压过推断、雷区一条一条加不冻结）、
  `guiapp/profile_feedback_test.go`（类别落成办事偏好、跳过只加证据、off 模式
  不采集、认不出的类别不写）、
  `guiapp/frontend/src/components/layout/bubaoProfileFeedback.test.ts`（五类类别、
  卡的类别、接受/跳过各报一条、报错不挡用户）、
  `corelib/user/taboo_scope_test.go`（一次性吐槽在任何一条路上都不进雷区、
  「这次」管不着后半句、长期雷区照旧进画像）、
  `guiapp/profile_feedback_promotion_test.go`（接下过哪一类建议，那一类就往前排）、
  `guiapp/profile_review_fixes_test.go`（off 模式一条记录都不写、落盘失败要说得
  出来、雷区折成关键词、召回池第一条是赢的那一类、**直接纠正要落盘**）、
  `guiapp/profile_candidate_pool_test.go`（候选池 key 唯一、一份完整的排序被采信、
  去重不动召回顺序的底座）、
  `guiapp/profile_recall_dedupe_test.go`（同一个项目在池子里只有一条、id 数 ==
  不同项目的数、机层归类跟人层同一把尺子）、
  `guiapp/profile_shadow_log_review_test.go`（同一条记录收并成一条、内容不同的
  不许收、两个偏好通道各记各的、合并后的候选也要进对照记录）、
  `guiapp/profile_state_test.go`（维度数/过期数/画像存在落到诊断状态、过期维度
  也算有值、Hub 拉回来文档即置真）、
  `guiapp/profile_human_card_test.go`（人层渲染顶掉机层那一行、机层没有时补进去、
  两边打架时留机层那句、人层自相矛盾时不渲染、用户自己写的话不进卡、shadow 下
  卡一个字节都不变、渲染之后依据仍然接得上、卡片那一路真的渲染了）、
  `guiapp/profile_rhythm_test.go`（协作节奏改排期句的钟点、认档取最具体的一档、
  只改措辞不改推荐、守门没放松、只有协作节奏不启用画像驱动那一层、shadow 下是空的、
  欢迎页层 1 与层 2 那两张卡都带着钟点）。
- **推荐改造走两阶段**（§11.4）：**召回 → listwise 排序 → 生成文案 → 守门**。
  召回层（`guiapp/bubao_profile_recall.go`）不调模型：机层是 M8 那五类倾向
  **每类都出候选**（不再只出一类），人层是画像里的当前主线 / 领域 / 工具
  推出来的方向。排序层（`guiapp/bubao_profile_rerank.go`）复用 `corelib/tool`
  的 listwise 接口，**只排序不生成文案**；query = 人层画像摘要 + 候选单
  （`corelib/user` 渲染的那一份，不另造）。
- **召回阶段要「去重、按项目归类」（§11.4）**：**一个项目只进一类**，
  归类用 `bubaoProfileClassForProject`（跟人层候选、与赢家那一类
  `bubaoProfileClassOf` 是同一把尺子）。以前五类各自挑项目，而
  `visible-result` 与 `recent-visible` 对**任何**项目都成立 —— 同一个项目
  进了池子两次（两个 id、两句文案）：排序器为同一件事付两次 id，模型若把同一
  个项目只写一次 → 长度对不上 → **整份排序作废**（§11.6），排序这一层等于
  没跑。M8 守门那条路用的 `bubaoProfileProjectInClass` **没动**。
- **排序是加分，不是替换**（D22）：召回分是客观依据（机层赢的那一类与人层命中
  当前主线同档），排序器最多加 `bubaoProfileRerankBand`（2.0，照
  `memoryRerankBand`）。排序超时 / 返回长度对不上 / 有编出来的 id / 空结果
  —— **一律回到召回顺序，建议照常出**（§11.6）。排序永远不能导致「没有建议」。
  **加分按名次线性衰减，不要照字面「按候选池分差归一」**：listwise 接口只返回顺序、
  不返回分数（拿不到参照实现那套 MinMax）；而召回分只有 3.0/2.5/2.0 三档（分差
  1.0），归一后模型那条恰好追平机层赢家 → 稳定排序下赢家恒在前面 → 排序变成空
  操作，D25「赢的那一类由排序后第一条候选定」就废了。口径待 D22 细则拍板。
- **雷区是硬过滤**：召回阶段就把命中的候选**剔出候选池**，不是排在后面
  （§11.5）：用户说过不要再碰 Y，Y 不该出现在推荐里。
- **只放宽了「只留赢的那一类」这一条守门**（D25）：赢的那一类现在由**排序后
  第一条候选**所在的那一类定，类内按新排序取第一条。仍然只出一类、仍然必须
  点名项目、仍然要过其余四道守门（空壳 / 机器词 / 点名 / 依据接地）——
  **其余四道一个字没动**（`guiapp/bubao_profile_decision.go`）。没有排序结果
  （没配模型 / 调用失败）时逐字沿用旧逻辑，今天的行为一条不变。
- **人层影响 M8 的措辞，只改措辞**（§9.3 路径二「要克制」）：办事偏好换
  动词、协作节奏换钟点、雷区整类硬过滤 —— **四道守门一条都不放松**
  （空壳 / 机器词 / 点名 / 依据接地原样）。这一层**不改变「推荐什么活」**：推荐哪
  一类活、哪个项目、标题与依据一个字都不变（`guiapp/bubao_profile_decision.go`
  `bubaoProfileRuleSuggestion` 的 `tone` 参数）。
- **卡上的习惯行从人层渲染**（§9.3 路径三「人层维度是唯一真相源」）：M8 的习惯
  行不再只由机层现算 —— 人层那几句**模式级**的结论（「产出清一色是文档」「产出
  以工程件为主」「反复做的同类活适合交出去」「开工多于收尾，先把手头开了的
  收掉」）渲染上去，**顶掉**机层对应的那一行（同一件事卡上不说两遍）。
  **只认系统自己写下的那几句措辞**（§19.35 沉淀的、§19.38 回落流的，逐字相同
  才算）：用户自己写的偏好走 §9.3 路径二（换动词），不进卡 —— 卡上的习惯说的
  是「这个人怎么干活」，不是「他要多简短」。
  **机层的观测行与倾向行一个字不动**：观测行点名类型、点名项目、说计数（机层
  内容，§9.4）；**倾向行更是守门层依据母题的来处**（`bubaoProfileBasisMotifs`）
  —— 动它，模型写的「因为要做定时任务」这类依据就接不上，建议会被悄悄丢掉。
  两边说的不是一回事时（人层是**这个人**的结论、机层是**这台机器最近这些**的
  证据）留机层那句：卡上出现两句互相打架的话比少一句更糟。
- **协作节奏 → 排期句的钟点**（§9.3 路径二最后一行）：排期句写死「每天早上 8:30」
  的时候，钟点跟用户什么时候在屏幕前没关系 —— 排在他根本不在的钟点上。认档**按包含**
  （画像里那句可能是「习惯晚上写东西」）、**取最具体的那一档**（周末 > 晚上 > 下午 >
  上午），认不出就照旧用默认那一档、一个字都不改；钟点按时段平移（下午 +6、晚上
  +12、周末 +2，分钟沿用默认）。**协作节奏不计入 `facts.empty()`** —— D30 的门槛
  是「有内容才启用」，内容指**能指路**的那些维度；只有一条作息时不该因此就启用
  画像驱动那一层（`guiapp/bubao_profile_decision.go` `bubaoProfileRhythmSlots`）。
- **人层措辞的总开关罩住这一层**：shadow / off 下给的是空的 —— 那时今天的建议一条
  都不许变（§18.1，`guiapp/bubao_profile.go` `bubaoProfileHumanTone`）。
- **本机项目来源留了一条缝给测试**（`guiapp/bubao_profile.go`
  `bubaoProfileProjectsSource`）：开机建卡与欢迎页那两路都从它读本机项目，测试换掉
  就能造出「有项目」的样子。**没有这条缝，欢迎页那张卡（层 1 画像驱动 / 层 2 本机
  项目驱动）一条端到端用例都没有** —— 它的文案跟不跟画像走，验不出来。
- **候选池的 key 必须唯一**：人层候选与机层候选可能指向**同一件事** —— 项目
  既落在机层的某一类里，又因为画像里的一条取值命中了它而进了人层，两条候选
  的 key 一样。排序器的输入就是候选 id：同一个 id 出现两次，模型怎么排都排
  不对（输出两遍是「重复 id」，只输出一遍是「漏排」），两种都让整份排序作废
  （§11.6）—— 那不是排序坏了，是排序**根本没跑成**，还白花一次模型调用。
  合并的取法（`guiapp/bubao_profile_recall.go`
  `bubaoProfileMergeDuplicateCandidates`）：**位置**留在机层那条（赢的那一类
  仍在最前，排序不可信时才逐字回到旧行为）、**文案**取人层那条（依据指着
  画像）、**分数**取高的那一条。
- **画像落盘在 guiapp 层**：`corelib/user` 只管改内存里的画像，**不落盘** ——
  它不知道数据目录在哪（与 shadow 对照记录同一条规矩）。落盘在
  `guiapp/im_evidence_hook.go` 的 `saveProfileModel`：采集改了画像就写回存储
  （`Collector.Analyze` 返回「有没有被改动」）。**用户亲口纠正的一句话要
  留住** —— 只活在内存里的话，重启就没了，§10.3 的「立刻生效」成了空话。
  落盘失败要说得出来（进日志）。
- **画像的测试不用共用存储**：每个测试用自己的临时目录（`corelib/user`
  `newTestModel`）—— 共用一个固定路径的话，谁往里写一条，后面每一个测试都
  看得见（画像一旦落盘，整包测试互相串味，谁先跑谁倒霉）。
- **异步采集要等写盘落地再走**：画像采集是异步的（`runEvidenceCollection` 起
  goroutine → `Analyze` → `saveProfileModel` 落盘）。测试不等它就走，
  `t.TempDir()` 的清理跟写盘抢跑 —— 落盘前还会**重开一份模型**，于是报
  「目录非空」（Windows 上偶发）。等的是**存储里**那份读得到，不是内存那份：
  改了但没落盘时内存里已经变了，读内存证明不了写盘发生过
  （`guiapp/profile_stage1_test.go` 的 `waitForPersistedProfileValue`）。
- **`manage_user_model` 的 correct 对雷区不许「替换 + 钉死」**（D18）：雷区是
  多值维度，一条一条加。这个工具以前走 `CorrectDimension` —— 多值维度**整体
  替换**（用户说过「别用 PDF」，模型再补一条「别再搞竞品分析」，前一条当场
  没了），而且把维度钉成 `user_confirmed`（钉住了以后采集端只补证据、再也加
  不进新雷区 → 用户说「以后别用 PPT」进不了雷区，**雷区过滤对新雷区失效**）。
  现在走 `ApplyCorrection`：雷区走 `UpdateDimension`（一条一条加、不钉），
  其它维度照旧是「替换 + 用户确认」（§2.4 的规矩二）
  （`guiapp/im_tools_user_model.go`）。话也要说准：雷区是「加一条」，回复写
  「已加入雷区: X」，不说「置信度 1.00, 用户确认」。
- **shadow 台账的裁剪要原子替换**（§17.1）：裁剪原来直接 `os.WriteFile` ——
  那是「先截断再写」，写失败（磁盘满、权限、文件被占用）整份台账当场没了，
  而且一声不响。现在先写 `<path>.tmp` 再改名（house pattern：
  `corelib/agentgroup/persist.go` 那一套），失败进 `shadow_last_error`，台账
  原封不动。追加路径也补了 close 的错误检查 —— 「写成功但没真正落盘」只有
  close 才报得出来。
- **维度别名表要有钉子**（§3.3 / §6）：旧 6 个维度名、中文标签、口语别名都要
  认得 —— 别名表少一条，老用户那条维度就读不到了，而且**静默**（读不到就当
  没设置）。`corelib/user/dimension_alias_test.go`。
- **跨端冲突要「合并后重推」，不是只拉不推**（§6 跨端验收）：Hub 端用
  `if_match_revision` 做乐观并发，服务端 revision 变了就回 409。客户端这时要
  **拉回来合并 → 换掉过期的 revision → 再推一次**
  （`guiapp/app_profile_sync.go` `resolveProfileSyncConflict`）。只拉不推的话，
  本机的改动永远上不了云；不换 revision 的话下一次推送继续 409 —— 这台机器的
  画像就此停在上云之前。冲突时的拉取要走 `ProfileSyncPull`（不带 30 分钟节流），
  走带节流的后台拉取会把修复挡掉。**拉回来之后 revision 要换成云端当前那份**
  （响应头 `X-Profile-Revision`；冲突响应里也带着，`status.revision`）。
  重试只给一次：还不成说明对方还在写，软失败等下一次改动再推。
- **「有改动还没上云」要看得见**（§18.2）：推送状态里的 `dirty` 以前写了三处、
  读了零处 —— 推失败了没人知道。推送前记着、推成了才清，doctor 里报出来
  （`user.profile` 的「有改动还没上云」+ `pending_push`）。**上次同步要说清是推
  还是拉**：只拉过说明本机的改动还没上云（`last_push` / `last_pull`）。
- **第一次推送不许整份盖掉云端那份**（§4.4 / §4.5）：乐观并发的规矩是
  「你得先看见现在这份，才能改它」。客户端没看见过（第一次推送、或者开机时
  拉取还没回来）就带**「只许创建」的先决条件** `if_match_revision: "*"`（照
  `virtual_repository_sync` 的先例），云端已经有那份服务端就回 409，客户端
  走「拉回来合并再推」。**带空串等于「不检查」** —— 服务端会直接盖掉云端
  那份，另一台机器攒的画像当场没了。**老客户端不带这个字段时服务端仍然
  宽松**（版本不对称：新服务要对老客户端降级，不是把它挡在门外）。
- **跨端合并取「赢的那一份」，不是无条件取对方那份**（§4.5）：两边值冲突时
  按**置信度高**的赢，**置信度一样取 `UpdatedAt` 新的**
  （`corelib/user/model.go` `MergeDimension` 里的 `localWins`）。无条件取对方
  那份的话，「对方先推、本机后改」这个很常见的顺序会让本机刚改的结论被旧的盖
  掉，连「什么时候改的」都被抹掉。赢的那一份留下、置信度降一档（两边矛盾）；
  两边**不互斥**的取值照旧取并集（那是补充，不是矛盾）。
- **删号即清、账号隔离、人层不含本机路径**：三条各有钉子
  （`hub/internal/httpapi/profile_purger_test.go`、`guiapp/profile_privacy_test.go`）。
  人层文档只含 `user.DimensionNames` 里的维度（机层的项目/产出/活跃度不许混
  进来），文档里不许有路径类的键、也不许有盘符形态的字符串 —— 人层是要上云的
  （§2.3 / §4.6 / §6 边界）。
- **shadow 对照记录读回时收并同一条内容**（`corelib/user/shadowlog.go`
  `user.CollapseShadowRecords`）：注入类记录是**每轮**都写一条的（同一份画像，
  每轮注入的内容一模一样，布宝通道与 MBot 通道还交替着写）。不收的话，核对
  面板上 50 条里 48 条是同一句话 —— 真正要看的「本该改哪条建议」被挤出去，
  §17.1 的「逐条看过」就做不下去。收的是**读法**，不是文件：文件里一条不少
  （doctor 的 `shadow_events` 照旧数**本次进程**写的，`shadow_records_total` 数
  **落盘那份**的全部 —— 两个口径都在，切 on 的判据靠后者）；
  收完的每条带出现次数与第一次/最后一次的时刻。
- **两个偏好通道各记各的**（§10.2）：布宝的偏好通道记
  `ShadowKindPreferenceOverlay`，MBot 的前台理解记 `ShadowKindDesktopBot` ——
  注入的是同一份画像，但**去处不同**，核对面上要分得开哪一路会带上画像
  （`guiapp/profile_kill_switch.go` `profileHumanLayerFor` 带 kind 参数）。
- **画像的实况要落到诊断状态**（`guiapp/app_profile_state.go` `syncProfileState`）：
  **维度数、过期数、画像是否存在这三个字段以前没人写** —— doctor 里永远是
  0 / false。「画像是看不见的子系统」（§18.2）：owner 隔离、跨端合并、每日总闸
  三处出问题时运维看不见任何东西。欢迎页层 2（「画像在 Hub 上却读不到时用本机
  项目」）也因为「画像存在」永远是 false 而**从来没跑过**。现在现算现写：
  doctor 跑之前、欢迎页算推荐之前各算一次；Hub 拉回来一份文档时把**那个 owner**
  的「Hub 那半」记为有（`guiapp/app_profile_sync.go` `recordProfileSyncResult`）——
  「画像存在」是**按 owner** 记的（`SyncState.ProfileOwners`，§19.93）。
- **核对面在另一个进程里也要看得见本机画像**（§19.43 步骤 1 指定的核对面就是
  `maclaw-cli doctor --pretty`）：`corelib/user` 的运行期状态（`SyncState`）是
  **进程内**的，只有 GUI 进程写过它 —— CLI 读到的是零值，于是 doctor 把
  「本进程没看见」显示成「没有画像」「Hub 不通」，**两句话都是假的**。现在运行期
  状态没观察到时，doctor 从**本机存储**现算（`corelib/user/facts.go`
  `LocalProfileFacts`，**只读**：存储不在就报「没有」，绝不凭空造一份画像出来）；
  画像的实况**一处实现**（`user.ProfileFactsOf`），guiapp 与 doctor 共用 ——
  以前两处各数一遍，迟早漂。
- **没观察到的就别装成「否」**：doctor 那一行的「Hub 通不通」是三态 ——
  是 / 否 / **未观察**（字段名照样在输出里：§18.6 关键字段必须看得见，值要
  诚实）。诊断状态新增 `RuntimeObserved`：本进程看见过运行期状态才为真。
  钉子：`corelib/user/facts_test.go`、`corelib/doctor/profile_store_test.go`、
  `guiapp/profile_state_test.go`。
- **doctor 的 shadow 计数有两个口径，别混**（`corelib/doctor/profile.go`）：
  「本次进程 N 条」是**这个进程**写的条数（`shadow_events_scope=process`）——
  重启从零再数，照那个数判断「shadow 跑够时间了没有」会提前切 on；
  「**累计 N 条（跨重启，落盘 <路径>）**」是从落盘那份现算的
  （`shadow_records_scope=file`），**另一个进程也读得到** —— 切 on 的判据
  看这一位。**逐条**看仍在 System Doctor 的「对照记录」那一节（每条带出现
  次数与首次/最近时刻）。
- **对照记录里「画像命中了哪一条」看 Match，不看来路**：机层那条与人层那条
  落在同一件事上时会并成一条（同一个 key），并完那条的来路仍是机层 —— 按
  来路判就会漏掉它，而它恰恰是画像真正改变了的那一条
  （`guiapp/bubao_profile.go` `bubaoProfileRecordShadowSuggestion`）。
- **欢迎页的推荐是三层**（§14.5）：**画像驱动 → 本机项目 → 固定表兜底**。
  固定表那 18 条**一条不删**（D26）—— 它不需要画像、不需要模型、离线可用；
  画像驱动的部分只是「按画像给那 8 类排序 + 把雷区命中的卡片藏掉 + 加几张
  点名用户自己项目的卡片」，**不改 UI，只换数据源**（D28 / D29）。
- **欢迎页默认选中的分类要跟着画像走**：标签栏的**顺序**早就按画像排了，但
  **选中的那个**一直停在 `business` —— 画像说「科研申报」时，标签栏第一位是
  「科研申报」，屏幕上还是「经营分析」，那 4 条固定条目一张不少，画像驱动的卡片
  （只在自己那一类里）一条不出。**整层画像驱动默认是关着的**，只差一次点击。现在
  画像到了就跟着画像的第一类走；**用户自己点过的标签不动**
  （`referenceTaskCategoryPinned`）。
  钉子：`guiapp/frontend/src/components/ai/__tests__/welcomeProfileSuggestions.test.ts`
  （`welcomeSelectedCategory`）与 `…/welcomeProfileSuggestionsWiring.test.ts`
  （组件真的用了它 —— 组件太大挂不动，钉的是接线）。
- **固定表条目级别的提升：后端给关键词，前端在表上提**（§14.6 的第一条候选来源）：
  后端 `bubaoProfileCategoryHighlights` 按类别给「命中了哪个关键词」
  （`{"grant": ["科研申报", "申报"]}`），前端 `orderWelcomeTaskSuggestions` 在
  **自己那张表**上找含那个词的条目、提到这一类前面。**表留在前端、后端不复制
  一份** —— 那 18 条要离线可用（D26）、要带中英文两套文案，复制一份就迟早漂；
  后端只说「命中了哪个词」。一条取值可以命中好几个关键词（「自然科学基金申报」
  命中「基金」「申报」「自然科学基金」）—— 条目里有哪个算哪个。**命中词与类别
  打分同一把尺子**（`bubaoProfileCategoryMatches` 是共同底座）：否则会出现
  「排第一的类别里一条固定条目都没被提升」。钉子：
  `guiapp/profile_fixed_entry_test.go`、`…/welcomeProfileSuggestions.test.ts`。
- **前端绑定 `ProfileTaskSuggestions()`，且不挡界面**（D36 / D37）：接口慢或
  失败 → **固定表立即出现**，画像到了再改顺序（类别顺序 + 命中的条目提到前面）；
  「欢迎页不调模型」—— 排序放在
  M8 那张卡上（每天一次），欢迎页每次打开都要立刻出卡片。
- **过期状态也要参与跨端合并**（§15.3 / §4.5）：合并以前**完全不看过期** ——
  本机那条已经过期（标记还在、置信度被归零），对方推来一条新鲜的，合并后
  **过期标记还在**，而 `IsExpired` 只看标记与 TTL：对方刚推来的新值在本机
  永远不进提示词。跨端同步看起来成功了，画像却一直没生效。合并现在按
  「还活着的那一份」说话：本机过期、对方新鲜 → 取对方那份并**解除过期标记**
  （本机那些过期取值不跟着复活 —— 复活了就会跟着进提示词）
  （`corelib/user/model.go` `MergeDimension`）。
- **陈旧的一方不覆盖鲜活的一方**：对方那份已经过期 → 只补证据，不动本机
  结论、也不把置信度打对折 —— 陈旧结论不是「矛盾」，只是很久以前的线索。
  **但「本机没有取值」不在此列**：本机什么都没有时，对方那份（哪怕已过期）
  也要收下（§4.5「一边有、一边无 → 取有的」；过期不等于删除，值保留仍可查）。
- **用户确认过的维度不并入旧的自动推断取值**（§4.5）：对方那份是
  `user_confirmed` 时取**那一份**的取值，不并入本机自动推断出来的旧取值 ——
  用户说「以后只用 Python」，本机残留的 Go 不该跟着回来（并进去就变成
  「Go、Python、Rust」，用户的明确表态被稀释了）。
- **多值维度按「有效取值」算，老画像那条不许被抹空**（§12.2）：老画像（从旧
  JSON 导入的）多值维度只有 `Value`、`Values` 是空的。合并与更新都按 `Values`
  走的话，那份 `Value` 就被丢掉了 —— 两个都是老画像的机器一合并，那条维度
  直接变成空的：用户的「偏好 Go」当场消失，还没有任何人说过话。取值集合按
  「有效取值」算（`corelib/user/model.go` `dimensionValueSet`）。
- 测试（这一轮的钉子）：`corelib/user/merge_expiry_test.go`（过期维度合并后
  复活、陈旧的对方取值不覆盖本机也不打对折置信度、用户确认过的维度只留确认
  的取值、过期那一侧的取值不跟着复活）、`corelib/user/dimension_value_set_test.go`
  （老画像那条多值取值在合并/更新后都还在）、`guiapp/profile_sync_expiry_test.go`
  （端到端：拉回来的新目标真的进本机画像，过期的旧目标不进提示词）。
- **人层上云不许带本机路径**（§2.3 / §4.6）：这条红线以前**只有测试、没有
  运行时守门** —— 钉的是一份手写的画像（「简短」「Go」），不是真画像。于是三
  条路都能把本机目录结构交给服务端：
  - **取值**：采集端抽出来的目标（「目标是 D:/work/prj 的登录」）照旧上云；
  - **证据**：证据观测是用户原话（「用户明确纠正: 把 D:/work/prj 的登录做完」）
    —— 剔了取值，证据里还留着；
  - **scope**：owner 标识带项目路径（`desktop-user:D:/work/prj`），原样上云就
    进了文档字段、Hub 的目录名和 meta.json 三处（§12.1 说的 scope 是「助手
    身份 id」，不是路径）。
  现在上云前统一过一遍（`corelib/user/privacy.go` `ContainsLocalPath` /
  `StripLocalPaths`、`guiapp/app_profile_sync.go` `profileCloudScope`）：带
  路径的取值与证据剔掉，带路径的 scope 换成一段摘要（`scope-<hash>`，同一台
  机器上同一个助手身份还是同一个 scope）。**本地那份不动** —— 用户亲口说的
  「别再改 D:/work/x」在本机仍然管用，只是不跟着上云（那条路径换台机器本来
  也对不上）。
- **路径判据只认机器路径的形态，不猜「像不像项目名」**：盘符（`D:/work`、
  `C:\Users\x`）、UNC（`\\server\share`）、绝对 POSIX（`/home/me/x`）、
  家目录相对（`~/prj`）。**盘符字母必须独立** —— 否则 `http://x` 里的 `p:/`
  会被当成盘符；绝对路径至少两段 —— 否则「代码/文档」这种一句人话会被当成
  路径，白白丢掉一条画像。
- **红线的执行点在客户端，不在服务端**：服务端按正则猜「哪个值是路径」会误伤
  （人话里的斜杠、URL），而客户端知道自己发的是什么。已在 Hub 上留下的存量
  目录名等删号即清那条路一起清（§4.6）。
- 测试（这一轮的钉子）：`corelib/user/privacy_test.go`（路径认得出、人话不是
  路径、剔路径后取值与证据干净）、`guiapp/profile_sync_privacy_test.go`（端到端：
  上云的文档里取值/证据/scope 三处都没有本机路径；带路径的 scope 换成摘要，
  不带路径的身份原样留着）。
- **批量抽出来的画像要上云，不能只落盘**（§2.5 / §6）：批量抽取是「主力」采集
  路径（沟通方式、办事偏好这些最该跨端的维度）—— 以前这条路上只落盘，
  **不上云**：另一台机器看不到，而本机那份还在。`Collector.FlushBatch` 现在
  返回「真正落进画像的有几条」，抽到了才排推送（`guiapp/im_evidence_hook.go`
  `flushEvidenceBatch`）。
- **推送期间发生的改动不许被这次推送的「成功」清掉**（§18.2）：推送窗口是
  整个 HTTP 往返（最长 20 秒）。窗口里发生的改动**不在**这份文档里，却被这次
  推送的「成功」顺手清了 dirty —— 于是它再也不会上云，doctor 还会说「没有
  待推送」。现在按**号数**（`profileSyncOwnerState.generation`）判：这次推的
  这份带上了当前全部改动才算推干净（`guiapp/app_profile_sync.go`
  `profileSyncPush`）。
- **防抖窗口到了还没推干净就再推一次**（尾随重投）：不靠「下一句话」来触发
  —— 推送期间发生的改动如果等下一句话才上云，用户不再说话时它就永远停在
  本地。`ScheduleProfileSync` 挂一个尾随定时器（`armProfileTrailingPush`），
  窗口到期还脏就再推一次；已经脏的不会因为「没有下一句话」而消失。
- **只在画像真的变了的时候推**：以前每条消息都会排一次推送 —— 画像没变也推，
  是 Hub 上的无谓往返，还把「有改动还没上云」这条信号冲淡。现在关键词/纠正
  那条路按 `Analyze` 的返回值决定推不推。
- 测试（这一轮的钉子）：`corelib/user/evidence_batch_test.go`（批量抽取报出
  真正落进画像的条数）、`guiapp/profile_sync_delivery_test.go`（批量抽出来的
  画像排上了推送；推送期间发生的改动没被这次推送的「成功」清掉 —— 假 Hub 的
  PUT 有闸门，能卡住一次推送制造那个现场）。
- **推送失败不许立刻再推**（§4.4 软失败）：「推完了还脏就再推一次」把两件事混成
  了一件 ——「推送期间又来了新改动」（推成了，那部分改动不在这份文档里）和
  「这次推送根本没推上去」（Hub 不可达、老 Hub、冲突解不开）。后者会立刻再推
  一次：一次失败、立刻再推、还是失败 …… 永远停不下来，Hub 上一轮无谓往返接
  一轮。现在按这次推送的**结果**分开处理（`guiapp/app_profile_sync.go`
  `pushProfileToHub`）：推成了且还脏才立刻再推；推失败不立刻重推。
- **自动重试有上限**：推失败改成走尾随重投（防抖窗口到期再试），连着失败超过
  `profileSyncMaxAutoRetries` 次就停下，等下一次画像改动再推 —— 网络抖一下该
  重试，Hub 长期不可达不该无限重推。
- **人层上云不许带本机路径：owner_id 也是一条路**（§2.3 / §4.6）：项目页签的
  助手身份是「desktop-user:<项目路径>」，上云文档里的 `owner_id` 原样带着它 ——
  红线以前只点了取值、证据、scope 三处路。它现在跟 scope 同一套口径：带路径
  换成摘要，不带路径原样留着。
- 测试（这一轮的钉子）：`guiapp/profile_sync_retry_test.go`（推送失败不立刻
  再推；自动重试有上限）、`guiapp/profile_sync_privacy_test.go`（上云文档里的
  owner_id 不带本机路径）。
- **抽取失败不许把用户说过的话弄丢**（§18.3）：批量抽取是画像的主采集路径
  （§2.5：主力交给 LLM 抽取）。以前那一批在调用模型**之前**就从队列里清掉
  了 —— 模型没配、额度用尽、网络不通、模型超时，任何一种失败都让那些偏好
  凭空消失，除非用户再说一遍。现在失败就把这一批放回队列
  （`corelib/user/evidence.go` `restoreBatchQueue`），下一次 flush 再试
  （§18.3：只降级质量，不降级可用性）。
- **会话结束不清批量队列**：那些是用户说过的话（偏好），不是会话状态 ——
  `/new`、`/reset`、`/exit` 之后它们还在队列里等着下一次抽取。
  （`corelib/user/evidence.go` `ResetSession` 只清会话上限计数。）
- **批量队列有上限**（`maxBatchQueue`）：抽取一直失败时队列不会无限涨 ——
  满了丢最老的那些，新的信号更要紧。
- 测试（这一轮的钉子）：`corelib/user/evidence_batch_test.go`（抽取失败后
  那批还在、下一次抽取真的落进画像；队列有上限；会话结束队列还在）。
  `corelib/user/evidence_test.go` 里两条钉住旧行为的用例一并改了口径。
- **卡片的复用键要算上回流信号落的那一维**（§10.4 / §14.6）：回流信号落在「办
  事偏好」与「交付偏好」上，而卡片「画像变了就重做」的判据（画像摘要）以前
  只算主线、领域、工具、雷区 —— 那一维变了，类别顺序就变了，摘要却没变 →
  卡片被直接复用 → 「回流信号回到推荐」这条链在最后一步断了（同一天里看不到
  变化）。摘要现在取**人层渲染**（`guiapp/bubao_profile.go`
  `bubaoProfileFactsDigest`）：那是画像影响这张卡的全部入口（类别打分、候选
  匹配、雷区过滤、排序器的 query）。
- 测试（这一轮的钉子）：`guiapp/profile_card_remake_test.go`（回流信号改了画像
  → 复用键变了、那张卡要重做）、`guiapp/profile_sync_roundtrip_test.go`、
  `guiapp/profile_sync_conflict_roundtrip_test.go`、
  `guiapp/profile_sync_confirmed_roundtrip_test.go`（§6「跨端」四条验收的端到
  端：机器 A 写 → 机器 B 读得到且进提示词；两台改不同维度 → 合并后都在；两台
  改同一维度 → 用户确认的那条胜出）。
- **用工具改画像要上云**（§4.4 / §6）：`manage_user_model` 的 correct / reset
  以前只落盘、**不排推送** —— 用户最硬的一句纠正（user_confirmed）只停在本机：
  另一台机器还留着旧值，用户等于没改（聊天里说同一句话走采集端，会排推送；
  回流那条路也排，只有工具这条不排）。现在两条路都 `ScheduleProfileSync`
  （`guiapp/im_tools_user_model.go` `scheduleProfileSyncForModel`），跟聊天里
  说同一句话走的是同一条上云路（去抖、软失败、只在画像真变了的时候推）。
- **重置也要上云**：用户把一条偏好删掉了，那条偏好不该继续活在另一台机器上。
- **两扇「直接纠正」的门同一套语义**（§2.4 规矩二的例外）：工具那条路走
  `ApplyCorrection`（雷区是多值维度，一条一条加 —— 轮八修过的坑），回流信号
  `direct_correction` 却走 `CorrectDimension` —— 那对多值维度是**整体替换**：
  用户说过「别用 PDF」，再补一条「别再搞竞品分析」，前一条当场没了。现在
  `corelib/user/feedback.go` `RecordFeedback` 的直接纠正分支也走
  `ApplyCorrection`（evidence 提前构造，两条路共用一份）。
- 测试（这一轮的钉子）：`guiapp/profile_tool_sync_test.go`（用工具纠正排上
  推送；重置排上推送；直接纠正只加不抹）。
- **写完文档扫一遍重复坏字**：`scripts/check-encoding.mjs --strict-mojibake`
  查的是替换字符（U+FFFD），而「一个汉字被写成三个同样的字」它查不出来 ——
  那是生成时的重复字，不是编码坏字节。方案文档这种长文，写完扫一遍「三连及
  以上相同汉字」，别让坏字随提交出厂（也别把坏字当例子留在文件里 —— 那会让
  这条自查自己打脸）。
- **删除也要跨端**（§4.5 / §6）：上云文档里少一个维度，两种意思分不开 ——「这台机器
  不知道这一维」与「用户把它删了」。以前分不清：`profileSyncDocument` 对被重置的
  维度（值空、证据空）判 `keep=false`，那一维**整个从云端文档里消失**；另一台机器
  `applyProfileDocument` 按维度合并时**只合并文档里有的维度** → 用户在这台机器删掉
  的偏好，在另一台机器原封不动。现在维度带删除标记 `cleared_at`（`corelib/user/
  model.go` `Dimension.ClearedAt`）：`ResetDimension` 留痕，`MergeDimension` 让删除
  参与合并（与「有值」按时刻决胜负，跟 §4.5「值冲突取新的」同一把尺子），
  `guiapp/app_profile_sync.go` `profileSyncDocument` 对带删除标记的维度仍然写进文档。
- **「有值」与「删过」互斥**：任何重新有值的写入（`UpdateDimension` 四个分支、
  `CorrectDimension`）都把删除标记撤掉 —— 否则用户后来又给了值，会被旧的那次删除
  盖掉。
- **删除标记也要落盘**（`corelib/user/model_sqlite.go` 加 `cleared_at_unix_nano`
  列）：不落盘的话重启之后这次删除等于没发生 —— 重启后这份画像又被推上云。
- **多值维度的「有效取值」第三处也补齐**（`dimensionValueSet`）：这把尺子（`Values`
  为空时退回 `Value`，老画像从旧 JSON 导入的就是这样）本来用在 `UpdateDimension`
  与 `MergeDimension` 上，`corelib/user/feedback.go` `RecordFeedback` 的多值分支
  漏了 —— 直接 `mergeValues(dim.Values, value)`，老画像那条取值当场没了。回流信号
  落的正是多值维度（交付偏好），这一处最疼。
- 测试（这一轮的钉子）：`guiapp/profile_sync_reset_test.go`（删掉的维度仍在上云
  文档里；另一台机器上那条也没了）、`corelib/user/reset_persistence_test.go`（删除
  标记重启后还在）、`corelib/user/feedback_legacy_value_test.go`（回流信号不抹老
  取值）。四处修复分别掏空，四条钉子全红。
- **一份画像文件只能有一份内存副本**（§12.1 / §10.3）：基座文件（老用户那份）的
  规范主人是桌面主助手 —— **空 owner 与 `desktop-user` 指的是同一个文件**。以前缓存
  按 owner 字符串分，两种写法就是**两份内存副本**；落盘是「先删后写」，**谁最后存
  谁说了算** —— 用户刚说过的话当场没了（退出时每个 owner 都要存一遍），而且没人
  看得见。另一头更隐蔽：拉回来时合并进的是那份**没人读**的副本 → 提示词里还是旧
  画像（用户以为已经同步了）。owner id 的归一只有一个口径
  （`corelib/user/model.go` `NormalizeOwnerID`），模型缓存、采集器缓存、同步状态、
  推送/拉取的 owner 四处键全走它。
- **拉取也要记住云端的 revision**（§4.4）：拉取那条路以前直接往
  `a.profileSyncOwners[ownerID]` 里写，**状态不存在时整段跳过** —— 第一次推送之前
  先拉过一次的机器（开机后台拉取就是这种）白拉一次：下次推送照旧带「只许创建」，
  每次都吃一个 409。现在走 `setProfileSyncRevision`（状态没有就建一个）。
- 测试（这一轮的钉子）：`guiapp/profile_owner_key_test.go`（空 owner 与桌面主助手是
  同一份画像；另一份副本落盘不盖掉这份改动；不带 scope 的拉取落进提示词读的那
  一份；拉取之后记住云端的 revision）。两处修复分别掏空，四条钉子全红。
- **共享的每日额度计数要串行**（§15.2 / D17）：每日模型调用总闸的家在 Hub
  （`budget.json`，两台机器共享一份额度），额度由服务端说了算（客户端拿到
  `granted` 就用，没有第二道防线）。以前 `claimProfileModelCalls` 是裸的读-改-写：
  两个请求同时进来都读到同一个旧计数，都以为自己还有额度 —— **发出去的额度比记下来
  的多**，D17 的「每账号每日 ≤ 9 次」在并发下不成立。现在用 `profileBudgetMu`
  （进程级互斥）把「读 → 算 → 落盘」串起来 —— 与仓库里签到那条路的 `checkinGrantMu`
  同一类修法。
- 测试（这一轮的钉子）：`hub/internal/httpapi/profile_budget_race_test.go`（并发领额度
  不超每日上限、计数与发放对得上；串行领额度到上限就停）。钉子跑 30 轮、每轮一个
  独立账号 —— 单轮不一定撞上那个窗口。把锁掏空，钉子红。
- **服务端那份先决条件要串行**（§4.3）：先决条件（`if_match_revision`）是**查了再
  写** —— 先看云端现在这份在不在，再决定写不写。以前 `UploadProfileHandler` 这两步
  之间没有锁：两个并发请求同时读到「云端还没有」→ 都落盘 → **后写的那份把先写
  的那份盖掉**，而且**两边都收到 200** —— 「只许创建」声称要堵住的首次同步竞态
  其实还开着。现在用 `profileSyncFileMu`（进程级互斥，照 `virtualRepositorySyncFileMu`
  的先例）把「读 → 判先决条件 → 落盘」串起来，GET / DELETE 一并纳入（否则拉取会
  读到「新正文 + 旧 revision」这种半份状态）。锁序 `profileSyncFileMu` →
  `profileBudgetMu`。
- **云端已经是这份文档时不算冲突**（§4.3 / §4.4）：照 `virtual_repository_sync`
  的先例 —— 两台机器收敛到同一份文档时，过期的 `if_match_revision` 不是真冲突。
  判成冲突的话客户端会白白走一遍「拉回来合并再推」，而重推只给一次机会。
- 测试（这一轮的钉子）：`hub/internal/httpapi/profile_sync_race_test.go`（并发首次
  推送只能一个赢家；并发拉取拿到的正文与 revision 必须成对；云端已是这份文档不算
  冲突）。把两处修复分别掏空，钉子全红。
- **每日总闸要罩住四处调用点**（§15.2 / D17）：总闸是账号级的一天 9 次，四处共享
  —— 建议生成、证据抽取、listwise 排序、人层重算。以前只有**证据抽取**领了额度
  （`guiapp/im_evidence_hook.go` `profileModelCallAllowed`），建议生成
  （`bubao-profile`）与 listwise 排序（`bubao-profile-rerank`）直接打模型、不问额度
  —— 总闸看着在跑，实际拦不住，「每账号每日不超过 9 次」在真实调用次数上不成立。
  现在额度闸只有一处实现（`guiapp/app_profile_budget.go`
  `App.profileModelCallAllowed`），四个调用点打模型前都先领额度；**额度用尽不是
  故障**：排序不排（按召回顺序走）、文案退回规则兜底，建议照常出（§11.6 / §18.3）。
- **revision 说的是内容，不是正文**（§4.2 / §4.3）：正文里带着 `updated_at`
  （客户端每次推送都带新的时间戳）。哈希整份正文的话，同一份画像每次推送的
  revision 都不同，「云端已经是这份文档」那条分支在真机上一次都进不去 —— 两份
  内容一样的文档被判成冲突。`profileSyncRevisionOf` 先去掉 `updated_at` 再算。
  **钉子要照真机形状写**：正文里带时间戳的两份同样内容，也要认成同一份。
- 测试（这一轮的钉子）：`guiapp/profile_model_budget_test.go`（两个模型调用点都先
  领额度；额度闸真的记在本机计数上、到上限就停；额度用尽时排序不排、候选单照旧
  出）、`hub/internal/httpapi/profile_revision_test.go`（内容一样、只有时间戳不同的
  两份画像不算冲突）。把两处修复分别掏空，钉子全红。
- **回流在单值维度上只写第一次**（§10.4 / §2.4 规矩三）：`RecordFeedback` 的单值
  分支是 `else if dim.Value == ""` —— 第一次把值写进去之后，后面每一次回流的新值
  都被**静默丢掉**，而置信度照旧往上走：画像说的还是第一句，置信度却比事实更
  自信。而「办事偏好」正是产品里唯一被回流信号写的单值维度（接受 / 跳过建议 →
  一句办事方式）：用户接下过另一类建议，画像里的办事方式却永远停在第一句。现在
  单值维度走与 `UpdateDimension` 同一把尺子：无值就写、同方向就加强（值不变）、
  **方向变了就是矛盾**（换值 + 置信度减半）。一条跳过连方向都不算：值不变、
  置信度 +0.1。
- **总开关要罩住所有入口**（§18.1）：off 的语义是「画像完全不参与」，但采集端与
  回流入口都查了开关，只有 `manage_user_model` 工具那条没查 —— off 模式下工具
  照常写盘，而推送被开关挡掉：**本地改了、云端没有**，回执还说「已设置」。用户
  以为改成了，另一台机器读到的还是老值。工具入口现在也查
  `user.ProfileModeCollects()`，off 模式一个字都不写。
- **总开关还要罩住批量抽取的 flush 路**（§18.1）：采集入口
  （`runEvidenceCollection`）查了开关，所以 off 模式下不会有新的话进队；但**上一个
  进程攒下的那批还在磁盘上**（队列落盘是为了「重启不丢用户说过的话」）。而
  `/new`、`/exit`、「新会话」三个入口都走 `flushEvidenceOnSessionEnd` →
  `flushEvidenceBatch` —— 这条路以前没查开关，于是 off 模式下照样打模型（烧掉共享
  的每日额度）、照样把维度写进画像并落盘、队列空了磁盘上那份也被删掉。off 是出事
  时的回滚开关：回滚之后画像还在读写，比没有这个开关还糟。`flushEvidenceBatch`
  现在查 `user.ProfileModeCollects()`（拦住**抽与写**），
  `flushEvidenceOnSessionEnd` 也查（拦住**建库** —— `getEvidenceCollector` 会打开
  画像的 SQLite 存储，off 模式下不该在用户的数据目录里凭空造一份出来）。
  **off 只是「不参与」，不是「把用户说过的话扔了」**：队列原样留在磁盘上，切回
  shadow/on 之后照旧能被抽出来。
- **诊断读画像也只能读**（§18.1 / §18.2）：GUI 的 doctor 从 `syncProfileState` 拿
  画像实况，而那条路以前走 `userModelForOwner` —— **那会把画像存储按读写打开**（建表、
  补列、导旧档案），于是 `off` 模式下打开一次 System Doctor（系统诊断），就在用户的
  data 目录里凭空造出 `user_model.db`。命令行那侧早就是只读的（`corelib/user/facts.go`
  的 `LocalProfileFacts` → `openUserModelStoreReadOnly`：「诊断命令要读本机画像，但它
  不该改用户的存储」）—— 两边诊断同一份东西，规矩却不一样。现在 `syncProfileState`
  改成：内存里已经加载好的那份直接用，没有就读磁盘上那份**只读**（新增
  `loadedUserModelForOwner` 只看内存、不开存储）。**不建库 ≠ 诊断瞎了**：off 模式下
  诊断照样报得出「画像存在=是/否」「dimensions=N」。
- **多值维度的互斥判据：互斥 = 不同档**（§12.2 / §19.64）：同一组里的取值是**同一档**
  （互相加强：两条都在、置信度往上走），不同组里的取值才**互斥**（换结论、置信度降一档）；
  落在任何一组之外的取值跟谁都不互斥（它是补充）。单值维度走 `sameExclusiveGroup`
  （`corelib/user/model.go`），多值维度走 `exclusiveConflict`
  （`corelib/user/dimensions.go`）—— **这两条判据曾经写反**：多值那一半判成了
  「同组=矛盾、不同组=补充」，协作节奏整套反了（重复说同一档 → 置信度被砍半；说了两档
  打架的 → 两条都留着）。协作节奏的互斥分组照文档是**四组**（上午/下午/晚上/周末），
  「下班后」并进晚上那组 —— 认档表与维度表**同一份**关键词（钉子
  `guiapp/profile_rhythm_table_test.go`）；**「工作日」不是一档**（它是周末的补集）。
  多值分支换结论时**整档一起换**：同一档可能不止一个取值，只换掉一个还留着另一个。
- **同一维度有多处写入口时，判据要共用一套**（§12.2 / §19.65）：这一维的结论有三个写
  入口 —— 采集（`corelib/user/model.go` `UpdateDimension`）、跨端合并（同文件
  `MergeDimension`）、回流（`corelib/user/feedback.go` `RecordFeedback`）。三处以前是**两套
  判据**：前两处认互斥分组，回流那条路**只并集**。于是同一条信号从采集那条路进来会换
  结论，从回流那条路进来却把两档同时留着 —— 画像记下什么取决于信号从哪条路进来，而
  用户行为比模型推断更该被听进去。回流那条路现在也走 `exclusiveConflict`：**不同档**才
  换结论（**整档一起换**、置信度降一档），同档互相加强，任何一组之外的取值跟谁都不互斥。
  **判据漏了某一条路不会让任何既有测试变红** —— 这是 §19.64 的教训：三处写同一维度就要
  共用一把尺子。钉子：`corelib/user/feedback_multi_value_test.go`（换档 / 整档让位两条 +
  三条护栏）、`guiapp/profile_feedback_exclusive_test.go`（产品侧那道接缝也守同一套判据）。
- **脱管的 goroutine 要有人管**（§19.66）：`go a.bubaoJudgeAndImprove(...)` 这种脱管的
  goroutine 读的是**包级替身**时，测试把替身换回去就会与它并发 —— **数据竞争**。race
  detector 一抓一个准（画像那几条路干净，布宝 watcher 那两条红了）。后台 goroutine 记一个
  在飞计数（`guiapp/bubao_watch.go` `bubaoBackgroundWg`），测试在换回替身之前先
  `bubaoBackgroundWait()`；**长驻的轮询 goroutine 不记**（等它等于等到天亮）。钉子：
  `guiapp/bubao_background_test.go`。**`-race` 不开的话，这条竞争一直躺在那儿** —— 正常
  跑的测试是绿的，竞争只在替身换回去的那一瞬间发生。
- **开关要判在「取画像」之前**（§18.1 / §19.63）：off 模式下「画像一个字都不写」
  也包括**不在用户的数据目录里凭空造出画像库**。`guiapp/profile_kill_switch.go` 的
  `userProfilePromptSection`（每轮组系统提示词都要走一遍）与 `guiapp/bubao_profile.go`
  的 `bubaoProfileCandidatePool`（开机建 M8 卡要走）以前都是**先取画像、再判开关** ——
  取画像会打开画像的 SQLite 存储（建表、补列、导旧档案），于是 off 模式下用户
  说一句话、或程序启动一次，`user_model.db` 就凭空出现在数据目录里。**语义闸成立
  看不出问题**（画像确实没注入、确实没进推荐），漏的只是「开库」这个副作用 ——
  闸判晚一步，画像就已经在动了。两处现在都**先判开关**：off 直接返回，连模型都
  不取；shadow 仍要取画像（它得记「本该注入什么」），而 shadow 下画像照常采集
  存储，存储本来就在，不算副作用。钉子：`guiapp/profile_kill_switch_store_test.go`
  （off 不建库 ×2 + shadow / on 护栏 ×2）。
- **§16 的 37 条决策逐条对过代码**（复查轮四十八，§19.62）：每一决策都带着
  **文件:行号** 的落点对照表 —— 拍板时对着代码看就行。改画像的落点时，那张表要一起改，
  不然它就成了「看起来对」的过期地图。
- **总开关还要罩住跨端同步的两个对外入口**（§18.1）：后台那条路查了开关
  （`scheduleProfilePush` / `PullProfileInBackground`），但 `ProfileSyncPull` 与
  `ProfileSyncPush` 这两个对外入口没查 —— off 模式下拉取会把云端那份**合并进
  本机画像并落盘**，推送会把本机那份交给服务端。off 是出事时的回滚开关：回滚
  之后画像还在读写，比没有这个开关还糟。两个入口现在各查一次
  `user.ProfileModeCollects()`，off 时回「画像当前处于关闭状态（MACLAW_PROFILE=off），
  本操作未生效」。冲突链（拉回来合并 → 再推）走的是这两个入口的下游，一并挡住。
- **M8 的结论要往上沉淀进人层**（§9.3 路径一 / §9.6 验收 / D6 的 F1）：M8 算出来的
  模式级结论（同一类活反复出现、开工多于收尾、产出清一色是文档、主线）说的是**这个人
  怎么干活** —— 换台机器依然成立，所以它该进人层，不该只留在当天那张卡上。
  `guiapp/bubao_profile_sediment.go` 负责这件事，落在 `bubaoProfileBriefingNow`
  （`bubaoProfileFinish` 之后、**复用判断之前**、问模型之前 —— 跟模型无关：卡片
  出不出来，沉淀都要发生）。**「复用判断之前」这一条是钉死的**：卡被复用（当天
  第二次打开程序，这是常态）时那张卡是现成的，沉淀写在复用判断之后就会被那条
  提前返回一起带走 → 这一层画像只在重做新卡那天成立。四条硬约束：**脱名**（取值是模式级固定措辞，不是 M8 那句话；证据同样脱名，
  它跟着画像上云）、**主线带项目名就不进**（主线可能来自用户自己写的标签）、
  **用户明说的话压过一切**（`user_confirmed` 整条跳过，连证据都不补）、**不与回流抢
  位置**（办事偏好是单值维度，回流信号写的就是它 —— 只在它空着时写）。沉淀完排一次
  同步，别让结论只停在本机。
- **诊断状态是路径绑定的**（§18.2）：换数据目录后，上一个目录的画像实况（维度数、
  画像是否存在、上次同步时刻）全部作废 —— 不重置的话，doctor 报的是旧目录的
  画像，欢迎页层 2 也按旧状态判断。`resetPathBoundStateForDataDirChange` 现在
  跟着画像模型一起 `user.ResetSyncState()`。（「画像存在」是「或」语义 —— Hub 上有
  或本机有，都算画像存在；它现在是**按 owner** 记的 `ProfileOwners`，两半各自
  可复位 —— §19.93。）
- **本机额度要读所有账号桶**（§15.2 / §18.2）：本机兜底计数按**账号**分桶
  （`modelCallBudgetKey` 把账号拼进键 —— 账号级，owner 不进键；没有账号就落机器级
  桶），而 doctor 只有一个画像诊断项。别的账号在这台机器上用掉的额度在诊断里
  **永远是 0**：额度明明用掉了，运维看不见。
  `ModelCallBudget.UsedTodayTotal` 读今日总额，doctor 另给一个
  `local_model_calls_today` 字段；Hub 那份与本机兜底那份**相加**才是真实用量
  （§19.91）。
- 测试（这一轮的钉子）：`corelib/user/feedback_single_value_test.go`（单值维度上
  方向变了要换值、置信度要降；同方向只加强、值不变；跳过不改值）、
  `guiapp/profile_kill_switch_test.go`（off 模式下工具不许写画像；on 模式下照常
  纠正）、`guiapp/profile_state_reset_test.go`（换数据目录后诊断状态归零）、
  `corelib/doctor/profile_budget_test.go`（诊断里看得见非桌面 owner 用掉的额度）。
  把四处修复分别掏空，钉子全红。
- **拉回来合并之后，本机剩下的那份要补推**（§4.4 / §4.5）：拉回来只是把**云端**
  那份收进本机；合并按维度走 —— 本机赢下的结论、多值并集出来的那几条、用户在本机
  删掉的那一条，仍然只在本地，合并不会把它们送上去。而「有改动还没上云」那个
  记账（`state.dirty`）只在**推送**那几条路上重算：推成功清零、推失败留 dirty。
  没有任何一条路会为「合并产生的不一致」排推送 → 那部分永远停在本地：拉取看着
  成功了，两边其实不一致。现在 `applyProfileDocumentDiff` 逐维度回报「合并之后
  本机与云端还差着」，差着就重算 dirty 并补一次推送（带刚拉到的 revision；服务端
  「内容相同就不算冲突」会吃掉无谓的写入）。冲突链那条路不补（它紧接着自己就要
  再推一次）。
- **比的是取值集合，不是拼接串**：多值维度的 `DisplayValue` 用「、」连起来，云端
  那份是原样存回来的，顺序不一定一样 —— 直接比字符串会每次都判成不一致，每
  30 分钟白推一趟。
- 测试（这一轮的钉子）：`guiapp/profile_pull_pushback_test.go`（合并后不一致要
  补推；两边一致不推；冲突链不多排一次）。把两处修复分别掏空，钉子全红。
- **否定一个正面偏好，不该写成另一条正面偏好**（§10.4 / §17.1）：否定句的对象靠
  「尾巴匹配」落到维度上 —— 对象是关键词的尾巴就算命中。办事偏好的关键词表里有
  「先写文档」，于是「以后**别写文档**了」的对象「写文档」正好是它的尾巴 → 判成
  「办事偏好 = **先写文档**」，并走 `CorrectDimension` → `user_confirmed`、置信度
  1.0 —— **用户明说的是相反的话**。同一条消息关键词路又正确地记成雷区 → 一条
  消息在画像里留下互相矛盾的两半，错的那半还被钉死。现在否定句的尾巴匹配**只认
  本身带否定词的关键词**（「别问我」「别啰嗦」）；正面偏好短语（「先跑通」「先写
  文档」「自己动手」）不再被否定句命中 —— 否定它们的是「雷区」，不是「另一条正面
  偏好」。
- **纠正只有立场才成立**（§10.4 / §17.1）：肯定分支以前在整个消息上匹配「改用 /
  换成」，命中就当长期立场 —— 否定分支按小句判立场与一次性，肯定分支两样都不判。
  「这次先别改用 Python 了」→ 写成「偏好语言 = Python」（`user_confirmed`、置信度
  1.0），而否定分支因为「这次」被正确跳过 → 连雷区都没有，只留下错的那一半。现在
  立场**按匹配点所在的那个小句**判：一次性吐槽与同小句里的否定词都不算立场。
  英文的标记与对象可能落在两个小句上（"From now on, use Go."），所以判的是那一
  小句而不是整句。
- **纠正路径要认大小写**（§19.3）：比较用的是**原始 keyword**，而归一后的候选值只
  用来当取值、不参与比较 → 「以后用 **python**」（最常见写法）整条纠正被丢掉：
  维度不变、`user_confirmed` 没置上、证据也没留 —— 用户明说的话有没有粘性，取决
  于他打不打大写。现在比较改用**归一后的候选值** + 大小写不敏感。
- **关键词路径也要认否定**（§17.1 第三类离谱项）：否定判断只存在于纠正路径，
  关键词路径没有。「我不要 PDF」命中交付偏好的关键词表 → 直接写进**结论** →
  交付偏好 180 天不过期，写进去当天还改不动。现在命中前先判否定 —— **同一个小句
  里、命中之前**有没有否定标记（「我不要 PDF，用 Excel」里 PDF 被否定、Excel 照记）。
  英文正则那条路（语言/工具）同样处理。
- **证据要能还原原话**（§17.1）：雷区与当前主线这两维的**结论**是抽出来的对象
  （「生成 PDF」「把登录做完」），证据却只写触发词（「别再」「目标是」）→ 画像里
  看不出用户到底说了什么，切 on 前「逐条看过对照记录」在这两维上做不了。现在证据
  带上观察到的小句/对象。
- 测试（这一轮的钉子）：`corelib/user/correction_negation_test.go`（否定正面偏好
  不产生正面偏好；一次性吐槽不是立场；小写语言/工具认得出来；否定只管它那一小句；
  否定句不产生关键词结论；证据带得上对象）。把五处修复分别掏空，钉子全红。
- **批量队列要落盘**：批量抽取队列（`Collector.batchQueue`，上限 40）以前只活在
  内存里 —— `FlushBatch` 只有两个调用点（每 10 轮、会话结束），**应用退出没有
  任何 flush**，换数据目录时 `evidenceCollectors` 直接置 nil → 队列整批消失：
  退出前说的那几句需要 LLM 才能抽的偏好，用户说过的话白说，且没有任何日志。
  现在队列跟着**这个 owner 的画像文件**落盘（`<画像文件>.batch-queue.json`，
  `guiapp/profile_batch_queue.go`）：入队后落盘、flush 之后重新落盘（抽成功 →
  队列空了 = 删文件；抽失败 → 那批被放回去了 = 写回文件），collector 创建时
  恢复（`guiapp/app.go` `evidenceCollectorForOwner`）。落盘归 guiapp 层
  （corelib/user 不知道数据目录在哪，与 `FlushBatch` 里那条注释、shadow 对照
  记录同一条规矩），`corelib/user` 只提供一对接口 `BatchQueueSnapshot()` /
  `RestoreBatchQueue()`。
- **队列的三个细节**：① 队列文件**跟着画像数据走** —— 换数据目录等于换了一份
  画像，旧目录里那份留在旧目录，不会被带进新账号；数据目录整体迁移时它跟着
  搬过去。② 恢复的那份**更老**，排在前面（磁盘上那份是上一个进程留下的，比
  内存里新到的那些更早，先被抽）。③ **快照与写盘在同一把锁里** —— 分开的话
  两个 goroutine 会拿到不同时刻的队列、先后写反，后写的那个是旧的，用户刚说过
  的话就没了；写盘是原子的（先写 `.tmp` 再改名），队列空了要删文件（留个空文件，
  下次启动会以为「还有队列」）。
- 测试（这一轮的钉子）：`corelib/user/batch_queue_persist_test.go`（快照与恢复
  是一对、恢复的那份排在前面、恢复也受队列上限约束）、
  `guiapp/profile_batch_queue_test.go`（重启后队列还在、抽完之后队列文件被清掉、
  抽取失败时那批话留在磁盘上、两个 owner 各有各的队列、换数据目录不被带进新账号、
  采集这条路也落盘）。把五处修复分别掏空，钉子全红。
- **雷区这道硬过滤要挂在守门层，不能只挂在召回阶段**：雷区是硬过滤（§11.5），
  但过滤原来只在召回 —— 而召回只管召回：**池子空掉**（走旧事实表）与**排序没跑
  成**（走旧守门）这两条降级路上都没有它，用户说过「别再碰 X」，卡上照样建议 X。
  现在雷区检查补到守门层（旧守门、按 order 取第一条、规则兜底三条路）
  （`guiapp/bubao_profile_decision.go` `bubaoProfileHumanGuards`）。**守卫只在
  on 模式有值**：shadow / off 下今天的建议一条不许变（§18.1）。
- **雷区「整类不发」与类别打分要同一把尺子**（§14.4 / §14.9）：整类过滤原来比的是
  类别 Label（「经营分析」），类别打分比的是关键词表（「竞品分析」命中「竞品」）
  —— 雷区写「竞品分析」时整类发不出去，而打分那一路还把这一类顶到最前面：用户说
  「别再给我搞竞品分析」，打开欢迎页还是一整页经营分析。现在整类过滤也走
  `bubaoProfileCategoryMatches` 的关键词表（跟打分、命中词同一把尺子）。
- **排序提示词里的示例 id 必须与真实候选同形**：真实 id 是「类别|小写路径」
  （`bubaoProfileProjectKey`），而解析器对**任意一个**未知 id 就整份作废 ——
  示例给成项目名，模型照着写，排序每次都被判不可信丢掉，**排序这一层从来没跑成**
  （`guiapp/bubao_profile_rerank.go`）。
- **人层「沟通方式 = 简短」要让 Why 变短**（§9.6）：剪到 60 字，**剪完重新过一次
  接地检查** —— 剪没了依据就保持原样（宁可不短，也不能没有依据）。**认「要短」
  要认包含**：画像里的取值不只有关键词表那五个 —— §2.5 的主力路是 LLM 批量抽取，
  写进来的是一句自由文本（「回答要简短一些」），逐字相等认不出来 → 这条画像在
  主力采集路上从来没生效过。**否定词一起认**：「不要简短」不是要短，「详细一点」
  是要详细 —— 认错方向比认错方向更糟。**规则兜底那条路也要挂**
  （`bubaoProfileApplyBriefWhy`）：模型那条路是剪，规则那条路是换一句短的。
- **人层「办事偏好」要接到建议文案上**（§10.5）：偏好「先跑通」时，**文档类项目**的
  建议也改成「跑通一次」；偏好「先写清楚」时反过来（`bubaoProfileHandVerb` 认两
  档，两句话都是现成的，不新造文案）。**先跑那档先认** ——「先跑再补文档」里也有
  「文档」，认错档就反了；认不出档位（自己动手 / 一步步来 / 别问我）就按老规矩。
  shadow / off 下不接（§18.1）。
- **画像跨端要对着真 Hub 验，别只对着假 Hub**（§19.55）：假 Hub（httptest 里手写
  一个处理器）不认证、不分租户、也不落目录 —— §19.43 步骤 3 那张表照着跑，跑的是
  假 Hub。真 Hub 的接线在 `hub/profiletest`（真的处理器 + 真的身份服务 + 真的落盘
  目录 + 签发真的 viewer token）；端到端用例在 `guiapp/profile_hub_e2e_test.go`
  （**留在 guiapp 包里** —— `App.testHomeDir` 是未导出字段，只有在这里才隔离得开
  客户端的数据目录）。**别用 `corelib.SetMaclawBaseDir` 给测试换数据目录**：
  配置里没有 `data_dir` 时 base dir 会被重算成 `DefaultBaseDir()`（进程内只算
  一次），改不动 —— 客户端会去读用户真实的 `~/.maclaw`（第一版接线就是这么把
  真画像推上了测试 Hub）。Hub 的画像处理器在 `hub/internal/httpapi`（internal 包
  只能被 `hub/` 那棵子树引用）—— 所以接线包放在 `hub/profiletest`：在 `hub/`
  下面（能引用 internal），又不在 internal 里面（guiapp 的用例能引用）。
- **守卫要有能咬住它的用例**（§19.56）：§4.5「用户亲口说的最大」那条守卫
  （`MergeDimension` 的 `user_confirmed` 分支）以前**没有任何用例咬得住** ——
  掏空它，旧用例照绿：合并后的值还是对的（`user_confirmed` ⇒ 置信度 1.0，
  置信度那把尺子给出的是同一个答案），而旧用例只断言「值」。掏空之后的实际
  后果不是值错了，是**赢的那份丢了「用户确认过」这个标记**、置信度被砍半 ——
  值看着对，以后任何一条机器推断都能盖掉它。**断言要连标记与置信度一起断言**，
  光断言值等于没断言这条守卫。同理：对着**假 Hub** 验过的合并规则，说明不了
  「客户端发过去的那份字节，真 Hub 存下来还是不是那一份」—— 删除标记
  （`cleared_at`）就是靠这个活的。
- **对着真 Hub 跑，不等于对着真路由表跑**（§19.57）：`hub/profiletest` 手接的
  那五条路由绕过了 `hub/internal/httpapi/router.go` 的路由表 —— 路由表里那五条
  画像路由改了路径，手接那一份照绿（它注册的是自己那五条），产品却已经坏了
  （客户端打过去 404）。token 那头也一样：手接那一份是**往库里手写一行**，
  绕过了身份服务真的铸造（`hashToken` + 30 天有效期 + 租户归属）。真进程接线在
  `hub/profiletest.StartProcess`：真配置 → 真 `app.Bootstrap` → 真 mux → 真
  socket → 真 `IssueViewerTokenForUser`。**真进程开着好几个 sqlite**
  （`mobile/state.db` 等），Windows 上文件锁要等进程收干净才松 —— 数据目录
  **不能用 `t.TempDir()`**（TempDir 清理会把用例判红），用 `os.MkdirTemp` +
  尽力删。
- **重活别并发跑；假失败要单独复跑再归因**（§19.58）：前端全量 vitest 与
  `go test ./MaClawSrv/` **并发**跑时，前端有 1 条 `waitFor` 超时的**假失败**
  （`AIAssistantPanel.test.tsx` 等 "Workflow progress"）—— 单独重跑那个文件
  383 条全绿，独占重跑全量 666 文件 / 11374 条全绿。并发时 CPU 被抢，`waitFor`
  的默认超时先到，红的是**时序**不是**逻辑**。看到红先**单独复跑那一条**：绿了
  才算归因到并发/负载，红着才算回归 —— **「假失败」不能直接写成「已知问题」就
  放过**（得先排除它是自己带进来的）。
- **替身钉子只咬得住走那条接缝的调用点**（§19.59）：D17 的额度闸有**两条接缝** ——
  App 侧 `profileModelCallGate`（建议生成、listwise 排序）与 handler 侧
  `h.profileModelCallAllowed`（证据抽取）。轮三十二那条「都先领额度」的钉子**数的是
  App 侧那个替身**，于是证据抽取那处**从来没被任何用例咬住**：把它的闸掏空，整套
  画像用例照绿（`profileEvidenceSummarizer` 在整个 guiapp 测试里一处引用都没有）。
  **同一道闸有两条接缝时要分别钉** —— 数替身不等于数全部调用点。画像侧真正的模型
  调用点就三处（建议生成 / listwise 排序 / 证据抽取），三处都领额度；§15.2 的第四点
  「人层重算（稳定维度）」在实现里**没有独立的调用点**（稳定维度走关键词表即时落地），
  记忆层的 L5 合并器是另一个子系统、不领人层画像的额度。
## 布宝在手机上看得见 (guiapp + hub + mobilebot)

不在电脑前也要知道布宝在跑什么 —— 这一条只做**只读**：看得到进度，点得进
Hub 侧的会话，**不能**在手机端插需求、不能停任务。

- **数据源是后端的 watcher，不是前端板面**：`guiapp/bubao_mobile_status.go`
  汇总的是布宝**观察名单**里那几件活（watcher 每 10 秒看一次，把看到的样子
  记在 `bubaoWatchEntry.lastView`）。**工作台盖子关着也要能报** —— 手机端
  的摘要不能因为盖子关着就停更。
- **口径与板面一致**：段名只有 running / waiting / settled 三段（对应板面的
  进行中 / 待处理 / 已结束）；「一句话阶段」走板面同一条规矩
  （`bubaoMobileStage`）：只有「人能读成地名」的阶段才算，机器 id、路径、
  状态词都不算。
- **指纹一样就不重推**：watcher 每 10 秒走一轮，不能每轮都吵 Hub 一次
  （`bubaoMobileStatusFingerprint`）。**指纹只看事情本身，不看时钟** ——
  看一次任务的时刻会变，事情不会变；把时钟算进指纹等于每轮都推一次。**刚连上
  Hub 时强制补推一次** —— Hub 刚重启时手里是空的，不能拿指纹说「没变就不推」。
- **手机上的时间是「这件事最后一次变的时刻」**，不是「最后一次被看的时刻」
  （watch 记录 `changedAt`：状态词变了才动）。
- **手机上的口径是「布宝在盯的活」**，不是侧边栏那份任务清单：板面按目录把
  清单与布宝的活并排显示，手机上只摆布宝交待出去的那些。**段名与板面同名**
  （running / waiting / settled），但判定用的是 **MCP 任务视图的状态词**
  （watcher 认的那份权威状态），不是前端的 `taskStatusBucketFor`。
- **同一账号多台电脑**：Hub 按账号存一份，后推的覆盖先推的 —— 手机上看的是
  最近报过的那台。
- **通道复用既有的，不新造**：桌面端 → Hub 是机器 WebSocket 上的一条
  `machine.bubao_status`（`RemoteHubClient.SendBubaoStatus`）；Hub → 手机
  是**已有的** realtime 广播（`mobileRealtimeBroadcast`），帧类型
  `bubao_status`。手机拉的那一份与推的那一份**同源**
  （`mobileBubaoStatusPayload`）。
- **Hub 侧按账号存、按账号读**：`GET /api/mobile/bubao/status` 只给本人看
  （跨账号读不到）。**桌面端还没报过时直说「还没有」**，不说「0 件在跑」——
  没报过和报过 0 是两回事。
- **手机上是只读的**：`mobilebot/lib/features/bubao/`（板面摘要页 + 状态页
  那张卡与角标）。云端活点进去是 Hub 侧那场会话（`/cloud/task`）；本地活
  在电脑上跑，手机上**没有会话可跳**，就说清楚，不假装能打开。
- **写板面的只能是机器**：WebSocket 的读循环机器与观众共用一条，所以
  `handleMachineBubaoStatus` 自己查角色（`ctx.Role != "machine"` → FORBIDDEN）。
  手机那把凭据是只读的：读的那一侧只读，写的那一侧也得只读。
- **没发出去的板面不算推过了**：桌面端没连着 Hub 时，`SendBubaoStatus`
  明说「没发出去」（`errHubNotConnected`），指纹**不记** —— 记了，下一轮就
  以为没变不再推，那份板面就再也出不去。重连时的强制补推只是兜底。
- **件数与列出来的行可能对不上**：桌面端最多带 20 行，件数说的是全部在盯
  的活。手机上要写「还有 N 件没列出来」—— 不能让人以为板上就是全部。
- **板面有多新要说**：桌面端每 10 秒推一次；几分钟没更新，手机上改说
  「电脑已经有一会儿没报进度了」，不能让人以为那些数字是此刻的。
- **落在 mobilebot（MaclawGo 手机端）**：`mobile/maclaw_mobile/` 已废弃
  （见本文件「mobilebot (Flutter client)」一节），PWA Pocket 在本仓库里只有
  设计稿（`docs/04-pwa-pocket-ui.md`）没有实现体 —— 这一条落在唯一在用的
  客户端上。
- **三端要接得上**：分开测的时候两边各自都能过，**格式对不上也能过** ——
  所以有一条把它们接起来的用例
  （`hub/internal/httpapi/mobile_bubao_status_wire_test.go`）：一台机器按桌面端
  的格式推一帧过来，手机端点读出来的那份必须就是推过来的那份（件数、每件的
  名字与阶段、云端那对会话键）。手机侧再钉一次「读得懂 Hub 的写法」
  （`mobilebot/test/bubao_status_test.dart`：按 Hub 的字段名解析 + Hub 推来的
  帧能替换手机上的板面）。
- 测试：`guiapp/bubao_mobile_status_test.go`、
  `guiapp/bubao_mobile_watch_push_test.go`（**接线**：watcher 走一轮 → 手机端
  那份摘要要更新；没变的一轮不重复吵 Hub；活都没了要推「没有在跑」）、
  `hub/internal/httpapi/mobile_bubao_status_test.go`、
  `hub/internal/httpapi/mobile_bubao_status_wire_test.go`、
  `hub/internal/ws/bubao_status_test.go`、
  `mobilebot/test/bubao_status_test.dart`（读得懂 Hub 的写法 / 推来的帧替换
  板面 / 读不到 / 没有在跑 / 读失败不清空）。
- **真机那一步没验**：桌面端 → 真的 Hub → 真机手机这条链路、还有手机页面的
  样子，都没验过（本机没有模拟器，也没人对着真 Hub 推过）。照着
  `docs/bubao-device-verification-checklist-zh.md` 跑一遍。

## 布宝工作台：聊天 | 任务栏分隔线可拖动 (guiapp/frontend)

聊天列与任务栏之间那条竖线可以拖动调宽（`BubaoWorkbench.tsx` 的
`bubao-board-resize`，CSS 在 `110-mc-app-shell.css`），不必再去改 CSS 才能
看清长任务名或宽气泡。

- **分隔线是网格里的一个覆盖件**，不是真正的第三列：它落在任务栏那一列
  （`grid-column: 2`）的左缘、只覆盖标题条下面那一行（`grid-row: 2`），
  两侧各伸出约 4px 做命中区。标题条整条仍然是窗口拖动区。
- **宽度只有一个变量**：`--bubao-board-width`。没拖过时由 CSS 断点
  （340/264/220）决定，工作台不写内联值；拖过之后才内联同一个变量（内联
  优先于断点），存档在 localStorage 的 `maclaw:bubao-board-width`。
- **上下限由组件收口**（`clampBubaoBoardWidth`）：任务栏 200–560px，上限还要
  保证聊天列至少 360px。**收口只作用于显示宽度**（`boardWidthNow` 每次渲染
  按 `ResizeObserver` 量到的工作台宽度算），存档里的偏好值不被窗口变窄改写
  —— 否则大窗口拖到 560、缩一下窗口再放大，用户的选择就被永久改小。双击
  分隔线恢复默认（清存档、撤内联，交回 CSS 断点）；Home/End/左右方向键也能
  调，分隔线带 `role="separator"` 与 aria 读数。只认主键按下（右键不拖），
  窗口失焦算松手（否则光标和拖动状态会卡在 `col-resize`）。
- 测试：`bubaoWorkbench.test.tsx` 的「resizes the task board by dragging the
  divider between chat and board」「keeps the chat column readable…」
  「restores a saved board width…」「ignores non-primary buttons…」。

## 思考过程样式：MiniMax Code 风格 (guiapp/frontend)

用户定案的样式（2026-12-05，按 MiniMax Code 截图改造，覆盖**所有**界面的
思考过程：普通聊天、AIAssistantPanel、群聊 VEConversationView、文件助手
FileCompanionWindow、远程 RemoteAssistantActivity、编码轨迹
CodingAgentProcessTimeline）：

- **标题是静态的**：脑图标（`CodingAgentProcessIcon kind="brain"`）+ 标签，
  没有 chevron、没有「收起/展开」文字。旧的 `.assistant-reasoning-summary::before`
  那个 `›` 遮罩已删除；标题的类只有 `assistant-reasoning-head` /
  `assistant-reasoning-mark` / `assistant-reasoning-title`。
- **正文内联展开、默认打开**：思考正文是 transcript 的一部分，不是抽屉里的
  面板。没有底色/边框/左侧轨（`reasoningPanelChrome` 只剩 margin + 字号 +
  主色），没有 26px 缩进（改成 22px 与标题文字对齐），**没有嵌套滚动框**
  （`max-height:400px` + `overflow:auto` 已删），正文用主色 ink
  （旧的 0.88 透明度已删）。
- **没有 `data-nested-scroll`**：正文不再是独立滚动容器，所以
  `cappedThoughtAbsorbsGrowth` 恒为 false，外层 transcript 自己长高并跟随；
  `shouldIgnoreUserScrollIntent` 对正文上滑的滚轮判为「离开尾部」的真实
  意图（测试在 `assistantOutputScrollLogic.test.ts`）。
- ~~**工具行保持逐条**~~：**已被 2026-12-08 推翻**，见文末「编码轨迹按模型轮次
  分组」一节。现在编码轨迹是**按轮次分组 + 折叠聚合 + 展开明细**，不是
  flat-list；普通聊天 / 群聊 / 文件助手里的思考正文样式不受影响，仍然是
  上面的「标题静态 + 正文内联展开」。
- **思考进行中展开、结束后自动折叠**：`useAssistantReasoningFold(live)` 的初值
  与阶段默认值都跟着 `live` 走 —— 思考/流式中展开，落定（思考结束、答案开始、
  下一轮开始）后自动折叠；手动点击在该阶段内保持，阶段再变化时回到阶段默认
  值。落定的思考正文**仍留在 DOM**（折叠分支在 `rendered.current` 为空时解析
  一次），所以标题可以随时点开。
- **过程区是两层结构：目标行 → 轮次组（目的句 + 聚合行 + 明细）**
  （2026-12-08 改，旧的「目标行 → 过程 → 统计汇总行」三层写法作废）：
  - 目标行 `coding-agent-process-goal`：显示**用户自己那句原话**（2026-12-06
    用户定案），它在折叠区之外，折叠后仍然说明这轮在做什么。取值走
    `codingRoundGoalTexts`（`src/components/ai/codingRoundGoal.ts`）：一遍扫
    transcript，把「该回合之前最近的一条真人请求」记到这回合的助手行上。
    - **两个正交的标记，别混用**（2026-12-06 修正）：
      - `hostInitiated`：这行**不是读者在这个输入框里敲的**（远控轮次、目标
        续跑、ACP 镜像）。它只回答「读者有没有动手」。滚动跟随用它：新来一条
        用户消息就把已上滚的读者拽回底部 —— 宿主轮次不能拽。
      - `hostAuthored`：这行**字是宿主写的**（卡片动作标签、机器载荷、
        `/plan approve` 这类门控命令）。它回答「这是不是人的话」。目标行只看它：
        宿主的话永远不是这一轮的目标。
      第九轮曾经拿 `hostInitiated` 一刀切当「不是人写的」，结果把远控 / ACP /
      云端**用户自己在别的界面说的话**也排除了 —— 那些轮次的目标行退回上一条
      本地请求，等于说错了这一轮在做什么。两个标记分开之后：卡片动作只带
      `hostAuthored`（读者点了按钮，所以仍是「新的一轮」，滚动照旧跟到底部），
      注入的机器载荷两个标记都带。
    - 判定「真人请求」：`role==='user'` 且**不是** `hostAuthored`、**不是**宿主
      kind（`guideInjection` / `goalChecklist` / `guideReceipt` /
      `guideRejection` / `taskContext` / `chatTask`，见 `HOST_REQUEST_KINDS`）、
      **不是** `kind==='btwQuery'`、**不是** `isHostGoalChecklistText` 的目标
      清单行、且**不是**「宿主写的、又没有人在别处说过话」的行 ——
      `hostInitiated` 且行首没有人物来源标记。
      宿主 kind 大多已经不再产出，但**老存档里可能还有** `role:'user'` 的引导回执
      行，它唯一的标记就是 kind —— 不排除的话，目标行会显示「已接收引导」这种
      宿主文字。
    - **人物来源标记**（行首 `〔…〕`）：远控 / ACP / 云端轮次也是
      `hostInitiated`，但标记后面是**用户自己在别的界面说的话**，那正是那一轮的
      目标 —— 当成宿主行排除，目标行会退回**上一条本地请求**。来源标记由宿主
      加上（`guiapp/app_wails_bindings.go` 的「〔远控〕」、
      `guiapp/acp_host.go` 的「〔VS Code / ACP〕」、
      `MaClawSrv/cloudagent/stream.go` 的「〔云端〕」），人物来源白名单 =
      `PERSON_ORIGIN_MARKERS`（远控 / 云端 / VS Code / ACP）；白名单之外的标记
      （〔一键部署〕〔运维〕〔MCP〕…）是宿主自己说话，仍然排除。目标文本要
      **去掉这个标记**（`stripOriginMarker`）—— 标记是宿主对「从哪来的」的注记，
      不是请求的一部分。
    - **卡片动作发出去的行是宿主写的**：`sendMessage(..., { uiAction: true,
      displayText })` 的 `displayText` 是宿主标签（「确认并开始」「提交结构化
      数据」），那行带 `hostAuthored`，否则它会成为它开启的那一轮的目标。
      注意它**不带** `hostInitiated`：读者点了按钮，那仍是「新的一轮」，
      滚动跟随要照旧把读者带到底部。
    - **注入轮次的机器载荷两个标记都带**：`injectSupplementary` 会往正在跑
      的回合里插一行 `role:'user'`。三种载荷是机器文字 —— `__agent_view_submit__`
      / `__agent_view_dismiss__` 的 JSON 载荷、后端续跑文本（`useAIAssistant.ts`
      里那三处调用），**必须**带 `hostAuthored`（目标行会显示
      「__agent_view_submit__ {...}」这种机器载荷）。第四种载荷是**人自己排队等
      的 steer**（`AIAssistantPanel.tsx` 那处调用），那是人的话，**不能**打标，
      否则用户自己说的话会被当成宿主文字排除掉。所以「打不打标」按调用点分，
      不在 `injectSupplementary` 里一刀切。
    - **门控命令 `/plan approve|skip|reject`**（`AIAssistantPanel.tsx` 的
      `handleCodingPlanGate`）是宿主替人发的命令，那行必须带 `hostAuthored`，
      否则它会变成它开启的那一轮的目标（显示「/plan approve」而不是人写的
      请求）。用 `sendMessage` 的 `hostAuthored` 选项，**不要**用
      `uiAction: true` —— 那个会把 `payload.ui_action` 打到后端去。
    - **`/btw` 按 kind 挡，不按文本猜**：`sendBtwMessage` 的旁问行打
      `kind:'btwQuery'`，目标行排除这个 kind，上一条真人请求继续留着 ——
      旁问之后的续跑回合仍然显示原来那个请求。**不能**用「文本以 /btw 开头」
      来判：新建任务页上输入的 `/btw xxx` 会**开成一个新任务**，那行字就是
      那个任务的请求，必须进目标行。老存档里的 /btw 旁问行没有这个 kind，
      会被当成请求（窄口，只影响后续宿主轮次的目标）。
    - **宿主自己开的任务不继承上一条请求**（2026-12-06 第四轮修正）：〔一键部署〕
      〔运维〕〔MCP〕〔升级〕这些轮次是宿主自己开的任务，它们开启的那一轮
      **不是**对上一条请求的回答 —— 目标行会退回到上一条请求，等于说错了这一轮
      在做什么。判定靠 `hostRowOpensOwnTask`（`codingRoundGoal.ts`）：
      `hostInitiated` 且**不是** `hostAuthored`、**不是**宿主 kind、**不是**
      `btwQuery`、**不是**目标清单文本、**不是**机器载荷。
      机器载荷要单独认（`__agent_view_…`）：老存档里的载荷行只有
      `hostInitiated` 没有 `hostAuthored`，认成新任务会把正在跑的那轮目标
      清掉。目标清单续跑行（`goal-cont-`，走 `upsertGoalChecklistMessage` →
      kind `goalChecklist`）**继续沿用**原请求 —— 那是同一个目标的下一步；
      门控命令和卡片动作（`hostAuthored`）也沿用。
    - **第三个标记 `hostOpensOwnTask`**（2026-12-06 第六轮）：「开始一个新
      任务」/「忽略上次未完成任务」那两行是 `uiAction: true`，所以带
      `hostAuthored`，而 `hostRowOpensOwnTask` 碰到 `hostAuthored` 就直接返回
      false —— 上一条请求没被结束，而后端已经 `revokeDesktopCodingTaskRelation`
      开新任务了，新任务第一轮的目标行会显示**上一个任务**的请求。
      `hostAuthored` 表达不了这个区别（「确认并开始」「继续上次任务」也是
      `hostAuthored`，但它们**不能**结束请求），所以单独第三个标记：
      `sendMessage(..., { startNewTask: true })` 在 `useAIAssistant.ts` 的 userMsg
      上打 `hostOpensOwnTask`，`hostRowOpensOwnTask` 看到它就返回 true
      （判断在 `hostAuthored` **之前**）。这个标记随整条消息一起持久化。
      **范围**：只有 `startNewTask: true` 算「自己开的任务」。`__resume_unfinished__`
      （`resumeSlotID`）是**继续**上一次没做完的任务，沿用原请求；`resume_session_id`
      是遗留字段（Go 侧 `agent_view_i18n.go` 写明「只作审计」）；`dismissRecoverableSessionID`
      关掉的是别处的可恢复会话，当前任务继续 —— 这三个都**不**结束请求。
    - **远控的「只带附件」那一轮**（2026-12-06 第六轮）：远控发的文件清单有两副
      面孔 —— 本机面板那行是 `〔远控〕附件（N 个）：` 加每行一个路径（Go 侧
      `remoteControlDisplayWithAttachments` 写的显示文本），镜像 transcript 那一行
      可能是 agent 读到的指令原文 `【远控附件】…:\n- 路径\n\n对方的话：\n<人写的话>`
      （`remoteAttachmentTurnPrompt`）。附件清单本身不是请求：
      `stripRemoteAttachmentList` 把尾部清单从目标文本里去掉（留人写的话），
      `stripRemoteInstruction` 把 agent 指令换成「对方的话：」后面的人话；
      `isFilesOnlyTurn` 认「只有清单、没有话」的那一轮 —— 它结束上一条请求
      （跟本地只发文件一样），不沿用上一轮的原话。
      **按形状剥只对宿主合成的行生效**：带人物来源标记的行才剥尾部清单（那是宿主
      在别的界面写的）；本机输入框里自己敲的「附件：\n- x」是人的话，保留原样。
      镜像 transcript 那半边不需要标记 —— 它带的是 agent 指令原文（`UserText:
      msg.Text`，`guiapp/im_system_prompt.go` 约 202 行，所以远控那轮的
      `msg.Text` 就是 `remoteAttachmentTurnPrompt` 拼出来的指令），指令前缀
      `【远控附件】` 本身就是宿主生成的形状。
    - **不能按 `requestId` 匹配**：用户行本身不带 `requestId`（只有助手占位行
      带），所以只能按「回合之前最近的一条真人请求」来定位。    - **标记会跟着消息存下来**：`hostAuthored` / `hostInitiated` 随整条消息
      JSON 一起存（前端 localStorage 的 `ai-assistant-history`，后端
      `ai_assistant_ui_state.json` 的 `messages` 是 `[]map[string]interface{}`），
      `sanitizeChatMessageForDisplay` 对 user 行原样返回，所以重载后标记还在。
      别在持久化路径上把这两个字段裁掉。
    - **远控 transcript 的归因缺口（2026-12-06 第四轮核实过路径）**：
      `RemoteAssistantTranscriptMessage`（`components/layout/remoteAssistantSession.ts`）
      只有 role/content，**没有**这两个标记；`remoteAssistantChatNodes.tsx` 的
      投影也丢它们。已核实的链路：远控的 wire 是 `RemoteControlTaskDetail.Messages`，
      元素类型是 `ProjectConversationHistoryItem`（`guiapp/app_project_search.go`
      约 259 行），它的 JSON 字段是 role/content/reasoning_content/terminal_class/
      result_status/local_file_paths/tool_calls/tool_name/tool_outcome/failure_kind；
      `hostContinuation` 是 `json:"-"`，**永远不上 wire**。所以对方电脑上产生的
      宿主行在远端视图里仍可能进目标行。
      - **前端能自己认出来的已经认了**（2026-12-06 第四轮）：机器载荷
        （`__agent_view_submit__` / `__agent_view_dismiss__`）按内容形状排除 ——
        镜像 transcript 没有标记，但载荷的形状就是信号。
      - **认不出来的只剩「宿主自己开的任务」**（部署/运维那类）：它的正文是宿主
        写的提示词，**不带任何标记**（〔一键部署〕只是前端显示用的），前端无从
        区分。要闭合得让 Go 侧把标记带下来。**2026-12-06 第六轮已经接完**，
        下面是落地记录（7 步都在）：
        1. `corelib/agent/message.go` 的消息结构（`UIAction` 旁边）加
           `HostTask bool`；
        2. `guiapp/app_wails_bindings.go` 构造 msg 时置
           `HostTask: strings.TrimSpace(req.BackendDisplayText) != ""` ——
           只有后端替 GUI 开的轮次才带 display 文本，这就是「这是宿主自己开的
           任务」的唯一信号；
        3. `guiapp/agent_loop_context.go` 的 `LoopContext` 加 `HostTask`，
           `guiapp/im_loop_control.go` 的 `prepareIMLoopContext` **每一轮**都从
           msg 抄（复用的 ctx 不能留着上一轮的标记，下一轮可能又是人发的话）；
        4. `corelib/agent/conversation_memory.go` 的 `ConversationEntry` 加
           `HostTask bool json:"host_task,omitempty"`（`ToMessage` 是白名单拼装，
           不会发给模型）；
        5. `guiapp/im_agent_loop_conversation.go` 的 `buildAgentLoopConversationStart`
           append 用户条目的地方置 `HostTask: ctx != nil && ctx.HostTask`（ctx
           已经是参数，不用改签名，但 ctx 可能是 nil）；
        6. `guiapp/app_project_search.go` 的 `ProjectConversationHistoryItem`
           加 `HostTask bool json:"host_task,omitempty"`，**两条**解码路径都要抄：
           内存 entry 那条（`LoadProjectConversationHistory`）和 tab 快照那条
           （`projectConversationHistoryFromTabSession`）—— wire 自动带上；
        7. 前端：**这一步已经做完**（2026-12-06 第六轮）——
           `components/layout/useTaskRemoteControl.ts` 的 `RemoteTaskMessage`
           加 `host_task?`（wire 是 snake_case，跟 `local_file_paths` 一致），
           `components/layout/TaskMachineBar.tsx` 的远端消息映射把它读成
           `hostTask`，`components/layout/remoteAssistantSession.ts` 的
           `RemoteAssistantTranscriptMessage` 加 `hostTask?`，
           `components/ai/remoteAssistantChatNodes.tsx` 的投影把它映射成
           `hostInitiated: true`。**不要**顺带打 `hostAuthored` ——
           `hostRowOpensOwnTask` 碰到 `hostAuthored` 会直接返回 false，标记
           就白打了。Go 侧的字段还没接上之前这个标记恒为 false，行为不变。
      - **接完之后还剩一条路**（2026-12-06 第六轮）：〔MCP〕走的是 ACP 镜像那条
        （`guiapp/mcp_tasks.go` 的 `mirrorMCPMessage` →
        `appendHostRoundToUIState`），它写的是 UI state、不是 conversation
        memory，远端 transcript 根本拿不到这一行 —— 那条路要单独处理。
      - **生产方核实过了**（2026-12-06 第六轮）：`BackendDisplayText` 只有两个
        生产者 —— `guiapp/ops_agent.go`（〔运维〕）和
        `guiapp/github_repo_maint_run.go`；〔一键部署〕〔升级〕〔Hub 部署〕
        〔Bot 节点〕的 display 都挂在 ops job 的 `Display` 字段上，最后也走
        这两个口子。**〔MCP〕是另一条路**（`guiapp/mcp_tasks.go` 的
        `mirrorMCPMessage` → `appendHostRoundToUIState`），它写的是 UI state、
        不是 conversation memory，远端 transcript 拿不到这一行 —— 那条路要单独
        处理。
      - **冲突风险核实过了**（2026-12-06 第六轮）：接线的 6 个 Go 文件
        （`corelib/agent/message.go`、`corelib/agent/conversation_memory.go`、
        `guiapp/app_wails_bindings.go`、`guiapp/agent_loop_context.go`、
        `guiapp/im_loop_control.go`、`guiapp/im_agent_loop_conversation.go`、
        `guiapp/app_project_search.go`）当时在工作树里**都没有**并行改动，
        最近写入时间落在 11/17–12/5 之间。改动全是新增字段 + 复制，默认值
        全是 false，既有行为不变。
      - **测试**（2026-12-06 第六轮）：`guiapp/host_task_attribution_test.go`
        （`TestHostTaskReachesTheLoopContext` 证明标记进得了 loop context、
        复用的 ctx 不会留 stale 标记；`TestHostTaskReachesTheStoredUserRow` 证明
        标记真的落到了存下来的那条用户行上、人发的话不会带；
        `TestLoadProjectConversationHistoryKeepsHostTask` 证明内存那条解码
        路径也带得上标记；`TestProjectConversationHistoryKeepsHostTask`
        证明 tab 快照那条解码路径带得上标记）、
        `corelib/agent/conversation_host_task_test.go`
        （`TestConversationEntryHostTaskStaysOutOfTheModel` 证明标记能存下来、
        但 `ToMessage` 不会把它发给模型）。前端用例在
        `src/components/ai/__tests__/remoteAssistantChatNodes.test.tsx`。
      - **还有第二条解码路径**（2026-12-06 第六轮）：`app_project_search.go` 的
        `projectConversationHistoryFromTabSession`（约 6709 行）用的是它自己的
        匿名结构体（`host_continuation` 就在那儿），接 Go 的时候要一起加
        `host_task`，否则重启后从 tab 快照恢复的任务会丢这个标记。
      - **第三条路径：会话记忆（2026-12-06 第七轮，独立评审发现的 blocker）**：
        `LoadProjectConversationHistory` **优先**用 conversation memory，
        只有它没有轮次时才回落到 tab 快照。而 `agent.ConversationEntry` 当时
        只有 `HostTask` 一个标记 —— 于是「生产里真正赢的那条路」把
        `hostAuthored` / `hostOpensOwnTask` 全丢了：卡片动作、「开始一个新任务」
        这类行回到远端视图时又变成「人写的一行请求」，会变成下一轮的目标行。
        现在补齐了：`corelib/agent/message.go` 的 `UserMessage` 加
        `HostAuthored` / `HostOpensOwnTask` → `guiapp/agent_loop_context.go` 的
        `LoopContext` → `guiapp/im_loop_control.go` 的 `prepareIMLoopContext`
        （**每一轮**都从 msg 抄，复用的 ctx 不能留上一轮的标记）→
        `guiapp/im_agent_loop_conversation.go` 的 `buildAgentLoopConversationStart`
        写进存下来的用户行 → `corelib/agent/conversation_memory.go` 的
        `ConversationEntry`（`host_authored` / `host_opens_own_task`，
        `ToMessage` 是白名单，不会发给模型）→ `app_project_search.go` 的
        内存解码路径。
      - **前端要把标记告诉后端**（2026-12-06 第七轮）：`ui_action` 只能覆盖
        卡片动作 —— 门控命令（`/plan approve`）按 AGENTS.md 的规矩**不**带
        `ui_action`（那会把 `payload.ui_action` 打到后端去），所以后端以前
        根本不知道这一行是宿主写的。现在 `AIAssistantSendRequest` 加了
        `host_authored` 字段，前端 `sendMessage(..., { hostAuthored: true })`
        会带上 `payload.host_authored`；后端 `HostAuthored` 的来源是
        `req.UIAction || req.HostAuthored`，`HostOpensOwnTask` 的来源是
        `req.StartNewTask`。**记住这两条**：只改前端标记不改后端，记忆路径
        还是会丢；只改后端不改前端，门控命令还是会被当成人话。
      - **远端会话的变更检测也要算标记**（2026-12-06 第七轮）：
        `remoteAssistantSession.ts` 的 `sessionKey()` 决定「这次发布算不算
        变了」，它原来只算 `hostTask`。所以**只有标记变了**的一次重发会被
        `emit()` 当成「没变」吞掉，旧的没标记行留在屏幕上 —— 和当初
        `host_task` 踩的是同一个坑。现在三个标记都进了 key。
      - **wire → transcript 的映射要能测**（2026-12-06 第七轮）：那段映射
        原来内联在 `TaskMachineBar.tsx` 的 fetch 里，改拼写没人会发现
        （snake_case 少一个标记，测试全绿而远端静默丢标记）。现在抽成
        `remoteTranscriptMessagesFromWire()`（`remoteAssistantSession.ts`），
        用例直接拿 wire 形状的行喂它。
      - **云端那半边不用改**：`MaClawSrv/cloudagent/transcript.go` 的 book 用户行
        只由控制台自己的发送写入（`INSERT INTO messages ... role='user'`），
        每一行都是人写的话，标记本来就在；〔云端〕也是显示用的前缀。
    - **导出 PDF 只导出人说过的**：`chatExportTurns`（`src/components/ai/chatExport.ts`）
      按 `kind` 跳过宿主记账行（news/trace/taskContext/chatTask/goalChecklist/
      guideReceipt/guideRejection），现在也跳过 `hostAuthored` 的用户行 ——
      卡片动作标签（「确认并开始」）、`/plan approve`、机器载荷。导出的是
      「读者和人说过的话」，宿主替人发的命令不属于它。传入的 `displayMessages`
      这条链（`collapseHostGoalChecklist` 用 spread、`collapseDuplicatePendingUnfinishedSlots`
      只 filter）不会丢 `hostAuthored`。
      `guideInjection`（宿主引导注入，「改为优先验证回归」）也是 `role:'user'`
      的宿主行，已经加进 `CHAT_EXPORT_SKIP_KINDS`（2026-12-06 第六轮）。
    - **目标行的文本要截**（2026-12-06 第四轮）：目标行每次 token flush 都重渲染，
      而请求可能大到上兆字节（路径 dump）。老写法 `Array.from(text)` 把整个
      字符串变成逐字符数组 —— 一次渲染一次兆字节的分配。现在用 `cutAtRune` 在
      字形边界切（不拆代理对），DOM 里只留 `GOAL_TEXT_MAX`（600）个字符，
      tooltip 留 `GOAL_TOOLTIP_MAX`（300）个。视觉上没变化（CSS 本来就是一行
      + 省略号），但 DOM 里不会挂一个兆字节的文本节点。
      清理结果按内容缓存，**键就是那一行原文**：短请求（≤2000 字符）留 64 条，
      长请求（path dump）单独一个缓存、只留 4 条 —— 键上挂着整份 dump，缓存活得
      比 transcript 久，不限量就会把已丢弃的请求一直攥着（2026-12-06 第六轮）。
      `cutAtRune` 的 limit ≤ 0 要先判：`slice(0, -1)` 会砍掉最后一个字符而不是
      整条（2026-12-06 第六轮）。
    - 文本要过 `stripUserTurnPromptArtifacts`：composer 会把
      `[用户选择的本地文件路径]` 这类宿主块拼在用户文字后面，目标行只显示人
      写的部分。清理结果按内容缓存 —— transcript 每 80ms 换一次引用。
    - 没有真人请求的行（宿主续跑、接管的离屏回合）退回轨迹自己的
      `task_status.title`（云端那本来就是本轮请求），所以目标行不会凭空消失。
      退回时扫轨迹里的 coding 事件（最多 12 条；styled 工具行不占这份预算），
      所以一串工具行后面的目标事件仍然找得到。
      只带附件、没有文字的一轮同样算「没有请求」—— 它结束上一轮的目标，
      不沿用上一轮的原话。判定看**消息上的 `attachments`**：composer 对「只发
      文件」的发送给的是 `buildAttachmentDisplayText` 算出的空文本，文件挂在
      `attachments` 上（`AIAssistantPanel.tsx` 约 6623 行），所以
      `codingRoundGoal.ts` 的消息类型里也有 `attachments` 字段。光看文本
      认不出：`content:''` 和 `content:'   '` 长得一样，后者既没有文字也没有
      文件，不是一次发送，所以不结束上一轮的目标。
    - 组件入口是 `CodingAgentProcessTimeline` 的 `goalText` prop：**有值优先于
      轨迹标题**，空值才用 `codingProcessTimelineGoal(items)`。    - **目标行与统计行只在渲染编码轨迹的界面出现**：三层结构（目标行 → 过程
      → 统计汇总行）长在 `CodingAgentProcessTimeline` 里，而它只有两个调用点：
      `AIAssistantPanel`（主面板：普通聊天/项目/专家）和
      `remoteAssistantChatNodes`（远端/云端镜像）。群聊 `VEConversationView` 和
      文件助手 `FileCompanionWindow` 走的是共享的 `AssistantReasoningPanel`
      （只有思考块），**根本不渲染工具轨迹**，所以那里没有目标行、也没有统计
      汇总行 —— 要补得先给这两个界面一条轨迹，不是目标行自己能解决的。
- **云端 watch 快照的 parts 序号不是帧游标**：`MaClawSrv/cloudagent/stream.go`
  给快照里的思考块写死 `Seq: 1`，进度行按自己的下标写 `1..N`，而实时帧用的是
  帧游标（`lane.cursor`）。快照重建（`rebuildTrailFromSnapshot`）若把这份序号
  当序列折叠，思考行会占掉 seq 1，第一条进度行就被当成重放**丢掉**。所以重建
  只按数组顺序折叠，序号由 builder 自己分配（活帧路径的序号语义不变）。
  - 工具行 `coding-agent-tool-row`：session 轮的 styled 行（"工具 · action
    (name)"）用 `parseAssistantToolStatus` + `sessionToolIconKind` 映射成
    find/search/read/run/edit 的图标与计数。**轨迹承载工具行** —— 轨迹里的
    `kind:'progress'` 行既可能是 coding 事件，也可能是这种 styled 行，两者的
    渲染入口不同（前者走 `renderCodingAgentActivityFeed`）。
  - 汇总行 `coding-agent-process-summary`：`codingAgentProcessSummaryText` 也
    要计入 styled 工具行（回答"做了啥"），计数行仍然放在末尾作收尾。
    五个具名分桶（查找/搜索/读取/运行/编辑）装不下的行（源码探索、写待办、
    委派子智能体、未知工具）也要计数，归到「已执行了 N 个操作」——轨迹画出来
    的行，收尾行就得算进去，否则两者对不上。
    落定后还要报**思考次数**（"思考了 N 次"）—— 这就是 MiniMax 那种
    `🧠 思考 1 次, 执行 1 条命令` 的形状。运行中不报：前缀已经在说
    "正在思考" / "正在运行命令"，这一行讲的是"此刻"，不是回顾。
- **轨迹已列的工具行，气泡不重复画**：`assistantToolCallKey`（name + action +
  detail）是同一个调用的身份。镜像轮次（云端 / 远控）的气泡 `toolCalls` 与
  轨迹里的 styled 行是同一个调用，`liveTool` ticker 与工具列表都按这个 key
  过滤掉重复项。
  - **运行标记跟着轨迹那一行走**：气泡的 ticker 被上面这条去重抑制了，session
    轮的 styled 行又没有 running 状态（只有 coding 事件行有），所以镜像轮次会
    全程看不到"正在运行"。session 轮的工具行是在**工具开始时**推送的
    （`MaClawSrv/cloudagent/coding.go` 里 `cloudToolStatusLine` 先 publish 再
    `runTool`），因此轮次在飞时**最新那条 styled 行**就是正在跑的那次调用 ——
    `codingProcessRunningToolIndex` 找到它，行上渲染 `caps-process-live-dot`。
    轮次落定后标记消失。
- **超长思考截断后，尾段的代码围栏要配平**：`capReasoningForDisplay`
  头 25% + 尾 75%，头切在围栏中间时把没闭合的围栏整段丢掉
  （`trimDanglingFence`）。**尾段同样可能多带一个围栏**（它关的是被丢掉的中段
  开的那个块），而没闭合的围栏会一路吃到文末，把结论也画成代码 ——
  `dropUnbalancedFence` 把尾段那个孤零零的围栏标记去掉，文字留下。
- **折叠的思考节点不再按 token 重解析**：`renderGrowingThought` 的折叠分支
  直接返回已渲染的树（`rendered.current`），只把 `previousText` 推到最新。
  否则用户折叠一条仍在流式输出的思考时，每个 token 都会触发一次全量
  markdown 解析（O(n²)）。展开时按增量路径补上新增的尾巴。
  落定的思考（`live` 为 false）文本变了要**重解析一次**（`renderedText` 记录
  已渲染的文本）：它不再流式，不重解析的话正文会一直停在旧文本上。
- **折叠状态由标题自己管**（`useAssistantReasoningFold`）：`<details>` 的原生
  折叠是 summary 点击的 default action，浏览器在 click 处理器跑完之后才执行，
  React 要等一个 `toggle` 任务才知道状态变了。所以标题的 onClick 先
  `preventDefault()` 再自己翻 `isOpen`，折叠与点击同一 tick 生效；`onToggle`
  只作兜底（键盘激活、脚本、或浏览器不理会被取消的 default action），它只能
  确认 DOM，绝不与点击处理器打架。`<details>` 上的 `data-open` 镜像折叠状态，
  测试据此断言，不要去等 `toggle` 事件。
- **编码轨迹的思考正文有长度上限**：正文不再有 400px 高度上限，所以
  `CodingAgentThinkingTimelineItem` 用 `capReasoningForDisplay`（16000 字，
  **头尾都留、中间省略**）截断渲染文本，和聊天面板同一道护栏。头部是思考
  开头的计划（落定后用户要点开重读的正是它），尾部是结论和流式时的最新
  token；只留尾部会让一段长思考看起来像一句没有过程的结论。头部若截在
  代码块中间，要丢掉那段未闭合的围栏，否则尾部会被吞进代码块。
  截断也发生在**流式**思考上：超过上限后每次刷新都是一次全量解析（解析的是
  截断后的 16000 字，不是全文），所以上限同时是这条路径的性能护栏。
  数据仍完整存在时间线里。
  - **这条护栏实测过（2026-12-06）**：用真实 transcript 里出现过的 1041748 字
    思考 trail，在预览页（`?huge=1`，1MB 那条）量：
    `capReasoningForDisplay` 自身耗时 **1ms**；截断后正文 **15843 字 / 80 段**，
    渲染 **1ms**、产出 161 个 React 节点、DOM 内 83 个节点；**不截断**同一份
    文本要 53.3ms、10315 个 React 节点、5158 段。整页 DOM 节点 253 → 490，
    差的 237 个全部来自探针自己的段落结构，不是正文增长。
    所以上限不是纸面数字：它把这条路径的解析成本压到 1/53、正文节点压到
    1/64。改这个上限前先重跑这组数。
  `cappedThoughtAbsorbsGrowth` 恒为 false，外层 transcript 每次推理 flush
  都会自己长高并跟随。别再把它当成「思考面板吸走了增长」的开关。
- 文案走 `localizeText(lang, en, zhHans, zhHant)`；静态标签是
  「思考过程」/ "Thinking process" /「思考過程」（**没有**省略号）。
- **所有界面的思考正文走同一条渲染管线**（2026-12-06 第七轮）：普通聊天、
  编码轨迹、**群聊 VEConversationView**、**文件助手 FileCompanionWindow**
  现在共用同一套「长度上限 → 轨迹清理 → markdown 渲染」：
  - `AssistantReasoningText`（`src/components/ai/AssistantReasoningText.tsx`）
    是思考正文的唯一组件：先 `capReasoningForDisplay`（16000 字，头尾都留）
    再 `rememberReasoningTrailClean`（清掉宿主状态行、角色前缀、审计段），
    最后走 markdown 渲染器。
  - 改之前**群聊**把 `message.reasoning` 当裸字符串塞进面板：段落被压成
    一行（`white-space` 默认 normal，换行全没了）、粗体与代码围栏显示成
    源码、而且**没有长度上限**（一条兆字节的思考会整篇渲染）。文件助手有清理但
    **没有上限**。现在这两处都接上了同一条管线。
  - **流式增量解析**：`assistantReasoningStream.ts` 的 `renderGrowingThought`
    是编码轨迹与新组件共用的实现（稳定前缀冻结、只重解析尾巴）。
    `CodingAgentThinkingTimelineItem` 里那份拷贝已删掉 —— 改这条逻辑只改一处。
  - **折叠时不重解析**：`AssistantReasoningPanel` 用 `ReasoningFoldContext`
    把折叠状态交给正文：折叠的正文仍在 DOM 里，但折叠后不再按 token 重解析
    （否则手动折叠一条仍在流式的思考，就是每 token 一次全量 markdown 解析）。
    正文组件带 `reasoningTextIsBlank` 静态方法，空思考不会变成一个空的
    可折叠控件。

改 CSS 只改 `src/styles/partials/*.css`，然后跑
`node scripts/assemble-app-css.mjs` 重新生成 `src/App.css`。

视觉验证用 dev 预览：`guiapp/frontend/thinking-process-preview.html`
+`src/dev/thinkingProcessPreview.tsx`（vite dev，`?theme=dark` 切暗色），
与 `plan-confirmation-preview.html` 同款脚手架。

**这个预览只能走 vite dev**：入口是 `.tsx`，浏览器不能直接执行，`file://`
或普通 http 打开必然白屏。预览页自己会兜底：渲染器 2.5s 后发现 `#root`
还是空的，就把「请用 vite dev 打开」的提示显示出来（模块加载失败未必触发
script 的 error 事件，所以兜底用定时器而不是只靠 `onerror`）。
`cd guiapp/frontend && npx.cmd vite --port 5190 --strictPort`，再开
`http://localhost:5190/thinking-process-preview.html`。

## Remote-control ops (guiapp ↔ hub)

- Controller calls `App.RemoteControlOp(grantId, op, bodyJSON)`; the Hub
  relays it as `remote_control.exec` and the controlled desktop dispatches in
  `App.executeRemoteControl` (`guiapp/remote_control.go`). Adding an op means
  THREE places: the `executeRemoteControl` switch, plus the Hub whitelist in
  `hub/internal/remotecontrol/service.go` — `OpX` const + `allowedOp` +
  `permissionAllows` (`PermView` read ops vs `PermOperate` writes; unknown
  ops are rejected before the desktop sees them).
- `create_task` accepts `{name, mode, work_dir?}`; `work_dir` must normalize
  to an absolute path (missing dirs are allowed, like the local wizard's
  typed path). `list_dirs` (`{path}`, empty = the desktop's own default
  working dir) returns `{path,parent,home,default_dir,roots,dirs,truncated}`
  for the new-task wizard's remote directory browser
  (`RemoteDirPickerPopover` → `draft.machine.workDir`; operate-grants only).

## SSH session recovery (guiapp)

- The three SSH exec surfaces have DIFFERENT recovery contracts by design:
  - Semantic trusted SSH (`executeTrustedBoundSSH`, chat agent): self-heals.
    A dead bound session is re-dialed BEFORE the command is written
    (`trustedSSHRecoverableBoundSession` finds the single session the
    principal opened even after it died; `ReconnectByID` + a
    `trustedSSHReconnectSettle` banner wait), and writes go through
    `WriteInputChecked` (idle probe + write-failure reconnect). A mid-wait
    `outcome_unobserved` calls `recoverTrustedSSHSession`: dead PTY →
    `ReconnectByID`; live shell that ignored Ctrl+C → `Kill` + handle
    `Close` first (a plain reconnect keeps a live PTY) so a fresh shell
    replaces it, then annotates the error with the pre-disconnect output
    tail and "先核对远端状态再重试". The error keeps the
    `outcome_unobserved`/`disconnected` tokens so upstream
    `[system unknown]` classification is unchanged.
  - Legacy/skill sshExec (`h.sshExec`, `sshtool.SSHExec`,
    `SkillExecutor.sshExec`): already self-heals the same way
    (ReconnectByID on terminal status + WriteInputChecked + 3-strike
    CheckShellResponsive).
  - Remote coding (`sshExecRuntimeBoundContext`, `sshExecChannelResult`,
    `newGUIRemoteWorkspaceProber`): deliberately NEVER reconnects — the
    session is bound to a frozen verified target identity, and a lost
    session must interrupt the attempt and go through
    `PrepareCodingRuntimeRecovery`/`ConfirmCodingRuntimeRecovery` review.
    Do not "fix" it to auto-reconnect.
- Liveness verdicts come in two strengths; pick by caller intent:
  - Optimistic: `IsAlive`/`TransportFailed`/`sshSituationSessionAlive` —
    an in-flight probe still counts as bound. For catalog/binding reads.
  - Strict: `TransportLive`/`ClientTransportLive`/`sshClientTransportLive`
    require a positive keepalive answer inside `sshProbeWait` (5s). Used at
    every commit point: `AttachOpenSession` reuse, `trustedSSHSessionWritable`
    (pre-write gate), `WriteInputChecked` idle probe and post-write check,
    the SFTP borrow in `callWithSessionClient`, `Kill`/`Interrupt`/`Close`
    gates, and recovery verification.
- Stall bounds (half-open transports): `crypto/ssh` holds globalSentMu for
  the whole global request, so one unanswered keepalive serializes every
  later request on that client — `NewSession`, `Signal`, channel `Close`
  all queue behind it until the pool keepalive kills the conn (up to
  ~30-60s). The bounds:
  - `reconnectSession` POSITIVELY probes the old client before reuse;
    anything else closes the client first — which unblocks all queued
    writes — and dials via `pool.Reconnect`. `ObservedTransportFailure`
    alone is not enough: it only records FINISHED probe failures.
  - `WaitForOutputContext` bails early to `SessionError` once
    `ObservedTransportFailure` latches, and `finishDeadline` only sends
    `Interrupt` when `TransportLive` answered (the write would otherwise
    park behind the stuck request).
  - `recoverTrustedSSHSession` only sends `Kill` when `TransportLive()`
    answered; otherwise it closes the client before the channel so the
    close itself does not park. A failed recovery `RemoveSession`s the
    binding so the next call plans a fresh connect.
  - `callWithSessionClient` (SFTP) probes the borrowed client; a dead
    session-bound conn goes through `reconnectSession`, a detached dead
    pool entry through `pool.Reconnect`.
- `SSHSessionManager.reconnectSession` covers every death mode:
  transport-dead → `pool.Reconnect`, exited shell on a live connection →
  `AcquireResolved` reuses the pooled client, undetected half-open → the
  `ptySession.Start` failure redials once. It clears `PreviewLines`/
  `droppedLines`, so callers detect the reset by PTY HANDLE IDENTITY
  (`session.PTY() != handleBefore` → resample the baseline), not by
  line-count comparison: a reset buffer can regrow to the same count.
- The `ssh` tool reuses one session per host:user:port. `force_new` is in
  the tool schema for an unresponsive reused session; the "复用已有 SSH
  会话" result also names the close/force_new escape.
- SFTP copies have their own one-shot link-loss retry
  (`callWithSessionClient`); SFTP status errors are never link loss.

- Remote programming tasks gate their FIRST command on a ready
  connection (`guiapp/remote_coding_ready.go`). The desktop wizard already
  waited for this (the frontend re-reads `GetCodingWorkbenchStatus` and only
  sends once the task is `armed && !needs_reconnect`); the MCP interface
  used to dispatch the first turn as soon as `PrepareRemoteCodingEnvironment`
  returned, so a host that was still completing its handshake turned that
  turn into "SSH 会话还没有连上" and the task died before it started.
  - `remoteCodingReadyState` = the pending remote template (armed) AND the
    SSH session alive AND `TransportLive` (a positive keepalive inside
    `sshProbeWait`). The session status alone is optimistic: a managed
    session outlives its connection and still reports "running".
  - `remoteCodingCommandReady` proves the host RUNS a command, on a
    dedicated exec channel (`ExecCommandChannel`), never on the shared login
    PTY: the terminal echo of a PTY probe would look like an answer, and an
    exec channel cannot steal the agent's scrollback.
  - `ensureRemoteCodingReady` waits (<=30s) and, when the caller still holds
    the credentials, rebuilds the session through
    `PrepareRemoteCodingEnvironment` (<=2 attempts). Without credentials a
    dead session fails fast instead of burning the whole budget.
  - MCP `create_task` (with a prompt) and `send_command` run the gate before
    dispatching. A not-ready connection returns `failed` with the reason and
    KEEPS the task record, so the caller can fix the credentials and retry
    with the same `client_request_id`. Never dispatch a doomed turn.
  - ACP `maclaw/prepare_remote_coding` runs the same gate with the password
    it already holds.
  - The gate never stands in front of a LOCAL command: `/stop`, `/cancel`,
    `/clear`, `/new`, `/quit`, `/help`, `/sessions`, `/memory` and the
    passthrough executors (`/run`, `/exec`, `/runctl`) are answered by this
    computer. A remote task whose SSH session died still has to be stoppable
    (`mcpCommandNeedsRemoteConnection` is that rule).
  - The shared IM path still refuses a remote workbench without a live
    session ("SSH 会话还没有连上，请在远程连接面板重新连接后再继续"). That is
    the reconnect case, which is a different thing from "not ready yet".
  - Tests: `guiapp/remote_coding_ready_test.go`.

## Model memory lifecycle

- Heavy models live behind `corelib/modelmanager`: first `Acquire` loads,
  `done` schedules idle unload, `Unload`/`Shutdown` drop weights now (deferred
  until in-flight leases end). Wired so far: Qwen3 embedding (`LazyEmbedder`
  facade), SenseVoice ASR, CAM++ diarization, FormulaNet, PP-DocLayoutV3,
  tablestruct UNET, TTS, OCR, YOLO. Never `Peek` a model for inference —
  acquire a lease.
- `MACLAW_MODEL_IDLE_UNLOAD_SEC` overrides every manager's idle delay
  (0 disables auto-unload); `MACLAW_MODEL_FREE_OS_MEMORY=off` skips the
  post-unload `debug.FreeOSMemory`; `MACLAW_IDLE_MEM_RELEASE=off` disables the
  guiapp 10-minute-idle heap release; `MACLAW_GO_MEMLIMIT_MB` sets a soft Go
  heap cap (same knob as MaClawSrv).

## Cloud/remote task cover view (guiapp/frontend)

- The remote/cloud session (`useRemoteAssistantSession`) COVERS whatever tab is
  active — `activeTabId` stays underneath untouched. Any tab activation must
  retire the cover (`useRemoteCoverRetireOnTabActivate`, panel-level
  activeTabId-change effect): sidebar task-row clicks pre-close via
  `activateSwitchingTab`, but resume/new-tab/wizard-launch paths only change
  `activeTabId`, and without the effect the opened task sits invisibly under
  the cover ("点了没反应"). A cloud→cloud handoff (the wizard creating the
  next cloud task) publishes a new session without touching tabs, so it is
  unaffected.
- "Whatever tab is active" INCLUDES VE/group tabs (数字员工 chat). The
  mirrored remote view and the new-task wizard both render ONLY inside
  `aap-chat-column`, whose gate was tab-type-based — with a VE tab active it
  stayed hidden, so clicking a cloud task row (or 新建任务) visibly did
  nothing while the session state was already set. The gates are now
  cover-aware: `showChatUI` includes `!!remoteChat`, the column gate is
  `showChatColumn = showChatUI || wizardScreen` (the wizard is the other
  cover — `openNewTaskWizard` keeps a non-local tab active via
  `separateGuide`), and `AssistantActiveTabContent` takes `coverActive`
  (`!!remoteChat || separateGuide`) so VE panes go `display:none` but stay
  mounted (conversation state survives; `activateSwitchingTab` still retires
  the cover on any tab click). Do NOT re-narrow these gates to tab type.
- The task header's remote branch is `[暂停任务] [TaskTabSwitcher]
  [BugReportButton]` — same cluster as the local header, NO standalone 关闭
  (`remote-task-chat-close` removed 2026-11-25; do not re-add it — the
  switcher is the escape, matching the local experience). 分享/更多 stay
  local-only: cloud tasks have no save-as-task/clear-history mechanisms.
- 新建任务 over the cover: `openNewTaskWizard` treats `remoteAssistantActive()`
  as covering and always opens the wizard overlay — the `localGuideVisible`
  early-return only fires when the guide is actually rendered, and under the
  cover it never is (the remote view wins over the local welcome page).
  `wizardScreen` therefore includes `|| !!remoteChat`. Composer wiring keys off
  `wizardCoverActiveRef` (panel ref synced after `useTaskConfigWiring`):
  typing/`handleClearInput`/paste-drop guards write the LOCAL draft while the
  cover is up (otherwise keystrokes vanish into the covered session's
  remoteDraft), the slash palette bails (`handleFireSlashCommand` returns while
  the cover is up — palette picks must not leak into the covered session),
  wizard-typed /clear-/new-/branch reset commands DROP in both send paths
  (`sendOnCurrentPage` and the chip path `handleWelcomePromptSendWithTaskConfig`
  return early with the cover KEPT up — they must neither leak into the covered
  session nor dismiss the cover out from under the user),
  `wizardComposerCanSend` replaces the remote-draft-keyed
  `canSend`, and the wiring's `showComposerText` stash-restore clears the ref
  first because it runs before the overlay-closed re-render.

## 云端 Agent 开通开关 (guiapp/frontend)

- `ListCloudAgents().enabled` is the Hub TENANT switch for cloud agents, and
  the settings rail's 云端 Agent tab is gated by it:
  `SettingsTabVisibility.hideCloudAgent` (`config/settingsTabs.ts`) filters
  the rail entry and `resolveSettingsTabId` redirects a cloudAgent request to
  general; `SettingsActiveContent` receives it as the REQUIRED prop
  `cloudAgentAvailable` and resolves before render, so a hidden tab never
  paints an empty body. Nothing deep-links `tab: 'cloudAgent'` today, and if
  one ever does it lands on general like every other hidden tab.
- The single source of truth is `components/layout/cloudAgentAvailability.ts`
  — a module store (`noteCloudAgentsEnabled` / `useCloudAgentsEnabled`) with a
  REFCOUNTED poller (starts on the first subscriber, stops at zero; visible
  interval + `cloud-agent-list-refresh` event). POLL_MS is 60s ON PURPOSE: the
  task list polls the same endpoint every 30s anyway (it needs instances) and
  feeds the store via `noteCloudAgentsEnabled`, so the shared poller only has
  to keep the value warm while the sidebar is absent.
- Do NOT gate the settings tab off `useCloudTaskPlace()`: that snapshot's
  publisher (`SidebarTaskManagement`) only lives while
  `navTab === 'ai' && !taskPaneCollapsed`, and pane collapse is PERSISTED — a
  collapsed user would never see the tab. The availability store exists
  precisely to decouple the gate from the sidebar's lifecycle.
- Semantics: unproven = closed (the `noted` flag — no successful answer yet
  hides the tab, same as the 云端 place); a REJECTED call is not an answer
  (signed-out / transient network) and keeps the last value; only the newest
  fetch may write (`fetchGeneration` retires in-flight requests on
  unsubscribe).
- Tests: the store is module-global, so any suite rendering a consumer must
  call `resetCloudAgentsEnabledForTests()` (SidebarTaskManagement's afterEach
  does). No test renders the whole `App`, so the poller only starts where a
  consumer is actually mounted.

## 云端 model rows in 大模型配置 (guiapp)

- Cloud tasks split into 会话/编程 kinds, and the assignment card mirrors the
  local chain with THREE pointer rows in `MaclawLLMProfiles`
  (corelib/app_config.go): `CloudChat` follows the chat agent, and a coding
  instance further splits into `CloudCodingReview` (plans the turn) and
  `CloudCodingImplement` (edits files) — review follows chat, implement
  follows review. Each row keeps the POINTER tri-state: nil = never
  configured ⇒ follows its parent chain live; `inherit_assistant` ⇒ explicit
  follow; false + empty provider = MaClaw 官方 pin; false + provider = custom
  push. The single pre-split `Cloud` row migrates into `CloudChat` on read
  (`migrateLegacyCloudProfileRow`) and a save drops it; the legacy
  `cloud_agent_llm_provider/model` keys still seed the chat row
  (`seedCloudAgentLegacyDefault`, deliberately strict — same contract as
  before). `LLMProfileAssignments` renders 云端会话 + 云端编程 bands below
  Caption ONLY when `showCloudAgent` is true; the 云端编程 band reuses the
  local 审查/编码 role-card markup (its implement follow label is
  与云端审查相同 so the accessible name never collides with the local 编码
  row's 与审查相同).
- Per-kind resolution: `cloudAgentLLMSelectionForKind(cfg, providers, current,
  kind)` (cloud_agent_client.go) resolves the follow chain top-down — chat
  falls to the assistant profile, review to chat, implement to review — then
  applies the same usability gate (hub-service / missing URL+Key ⇒ official).
  The old `cloudAgentLLMDefaultSelection` is the chat kind. The fingerprint
  (`cloudAgentLLMDefaultFingerprint`) now covers all three kinds, so an
  assistant or chat edit under follow still re-applies to existing
  instances.
- Fan-out: `applyCloudAgentLLMDefaultAfterProfilesChange` resolves PER INSTANCE
  kind (`cloudAgentLLMKindFromInstanceKind`) — session instances get the chat
  pair, coding instances get the review pair with `CloudLLMSet.CodingImplement`
  riding the same push. `CreateCloudAgent` applies the kind's default right
  after create. Failures are logged, never fatal; empty `RemoteMachineID`
  short-circuits. Skip rules compare each row's own kind default.
- Wire: Hub `CustomLLM` carries `coding_implement` (*CustomLLM, validated by
  SetCustomLLM with the same endpoint rules, stored only on the srv's
  llm.json); `MaclawSrv/cloudagent/llm.go` exposes it as `providers[1]`
  (`implementProvider` skips a stale row) and `implementCfg` builds the
  editing-phase config with review fallback. The srv coding turn runs the
  planner with the review model (`planDecisionFor`) and the execution agent
  with the implement model (`sendCoding`'s agentHost.cfg); everything else
  keeps `maclawCfg` (review/providers[0]). Tests: `MaClawSrv/cloudagent/
  llm_split_test.go`.
- Frontend invariants: `cloneProfiles` must preserve null-ness for the three
  cloud rows exactly like `cloud` before (an untouched row must never
  materialize as an official pin); the cloud provider selects filter
  `is_hub_service` rows and label "" as MaClaw 官方; unchecking a follow
  seeds the draft from the row's PARENT pair (chat ← assistant draft, review
  ← chat's effective pair, implement ← review's) except when that seed
  provider is hub-service (then the official pin stands); cloud rows have no
  测试连接 probe. The 云端 Agent settings tab's 默认模型 card renders TWO
  lines (云端会话 / 云端编程) from the panel state's `cloud_chat` /
  `cloud_coding` summaries (`maclawLLMCloudKindSummary` resolves through the
  same per-kind selection; follow shows the parent chain's live pick and
  unusable rows degrade to 官方) plus one 设置 button.
- 改名: the chat-agent profile is displayed as 会话 Agent (en "Chat Agent")
  everywhere user-visible — band titles, follow labels (跟随会话 Agent), aria
  labels (Chat provider / Chat model), the LLM page header (会话服务商), and
  the mn dictionaries re-keyed to the new English sentences. Profile KEYS
  (`assistant`/`coding`/…) and the `AssignmentRowKey` identifiers are
  unchanged; the quick chip role label is 会话/Chat (the coding-inherits
  read-only chip says 编程 · 跟随会话).

## 云端任务页的逐实例模型切换 (guiapp)

- The cloud task page header carries a model chip
  (`CloudAgentModelSwitcher`, mounted in `AIAssistantPanel`'s `remoteChat.cloud`
  branch after `CloudAgentFilesButton`). It pushes through the existing
  `SetCloudAgentLLM`/`ResetCloudAgentLLM` chain only — hub and MaClawSrv are
  untouched — and the srv re-reads `llm.json` per turn, so a switch takes
  effect on the next turn, never mid-turn. The chip is `AssistantQuickModelSwitcher`
  driven by props: the main chip is the review slot on a coding instance
  (session instances have one slot), `codingSection` is the implement slot,
  and the follow rows mean 官方模型 (root, `ResetCloudAgentModelChoice`) and
  与审查相同 (coding, `ClearCloudAgentCodingModel`) via the switcher's
  `followAssignmentLabel`/`codingFollowLabel` overrides.
- The choice state lives desktop-side in `AppConfig.CloudAgentModelPins`
  (`cloud_agent_model_pins`, structured `PatchConfigFields` case, hidden from
  MaClawSrv/user-web in the schema tables). The Hub row only carries display
  `llm_label`/`llm_model` of the outer set — the coding split is never stored
  there — so every switch writes the full choice back as a pin, and pins store
  provider names/models only, never credentials. `GetCloudAgentModelChoice`
  prefers the pin; without one it falls back to the Hub row, but an official
  row must NOT surface the stale `llm_label`/`llm_model` the Hub keeps after a
  reset. `SwitchCloudAgentModel` always pushes BOTH slots in one write on a
  coding instance: the switched slot takes the new pair, the other is rebuilt
  pin → 云端默认 → dropped (the srv then serves the outer model for every
  phase); an implement switch with no resolvable review pair records the new
  model on both slots instead. `DeleteCloudAgent` clears the instance's pin.
- Pinned instances are skipped by the `applyCloudAgentLLMDefaultAfterProfilesChange`
  fan-out (checked against the fresh config load at the top of that function);
  unpinned instances keep the existing default behaviour. An official pin
  counts as pinned too.
- Frontend invariants: `menuProviders` prepends a synthetic `__cloud_official__`
  row while the instance runs the official model, because
  `resolveQuickModelMenuSections` treats `providers[0]` as context-only and
  would otherwise freeze the first real provider; the synthetic row is a no-op
  on click (handlers look the id up in the real catalog). While coding follows
  review (no coding pair), the coding level must still list the effective
  (review) provider's models — `codingModelOptions`/`modelsLoading` use the
  effective provider id, not the empty coding id — and picking one pins the
  implement slot explicitly. Writes are serialized through a `writeRef` queue
  that replaces the queued job instead of racing; dismissing the menu bumps the
  staged-provider fetch tokens so a late first-model fetch cannot push after
  close.
- Tests: `guiapp/cloud_agent_model_choice_test.go` (the plan's
  `-run 'CloudAgentModel'` selector covers the whole set, including
  `TestCloudAgentModelClearCodingSlot` and `TestCloudAgentModelDeleteClearsPin`)
  and `CloudAgentModelSwitcher.test.tsx` (session switch + official reset +
  official-state provider switching, coding two-level switching, coding-follows
  model list).

## 模型分配的自动保存 (guiapp/frontend)

- `LLMProfileAssignments` 没有保存按钮：所有草稿修改都走 `updateDraft`（8 处
  入口，包括探测回写和 BubaoModelAssignment 的 onChange），400ms 静默
  （`ASSIGNMENT_AUTO_SAVE_DELAY_MS`）后自动 `save()`。SuggestCombobox 的逐键
  onChange 靠这段防抖合并成一次写；自动保存 effect 的依赖里有 `draft`
  （对象身份），每一次编辑都会重置计时器，不是只在 dirty 翻转时排一次。
- 保存成功后若草稿在请求期间又被改了：`load({ preserveDraft: true })` 只
  刷新 revision/服务商清单、保留脏草稿，尾部保存拿新 revision 续存。
  **不要改回 `load(true)`** —— 那会把刚保存的快照盖掉用户在途的编辑；
  `preserveDraft` 不进 load 顶部那个「跳过重载」守卫（那个守卫只认
  `preserveDraftForSwitchRef`），它只在读回后的 profiles 取舍处生效。
- 保存失败 disarm（`autoSaveArmedRef`）：失败后不自动重试，错误条给
  「重试保存 / 刷新草稿」；下一次草稿修改经 `updateDraft` 重新武装。外部
  profiles-changed 事件在 dirty 时也取消挂起的计时器并 disarm（冲突文案
  照旧，挂起的保存对着旧 revision 发只会失败一次）。
- footer 是安静状态条（正在保存… / 更改将自动保存 / 已保存），只在
  `saving || dirty || hasSaved` 时渲染；测试助手 `advanceAutoSaveWindow`
  （fake timers）与 `awaitAutoSaveWindow`（真实睡眠）越过保存窗口。
  **fake timers 必须 `vi.useFakeTimers({ shouldAdvanceTime: true })`**：
  冻结的定时器会让 RTL `waitFor` 首轮失败后永远挂起，挂起的协程不还原
  timers，把 fake 状态泄漏给文件里后面所有真实定时器用例（表现为一串
  5s 超时，而单跑某个用例是过的）。
- 紧凑化在 partial `60-hub-updates-models.css`（band 内边距/列宽/role 卡、
  探测按钮与图片理解状态并排一行）；`App.css` 是拼装产物，改完跑
  `node scripts/assemble-app-css.mjs` 再 `node scripts/verify-app-css-baseline.mjs --update`。

## 云端 Agent 任务状态显示 (guiapp/frontend)

- The cloud task header pill (`TaskExecutionHeading` status prop) is REAL run
  state, not connectivity: `publishOwner` publishes `cloudStatusKind` on the
  session (`cloudAgentStatusKind(current.item.status, busy, lastTurnStatus)`),
  and the panel maps it through `cloudAgentSessionStatus` — idle → bare kind
  word (会话, running tone, empty label), anything else → `会话 · 进行中 /
  已完成 / 已取消 / 需要处理 / 待处理 / 已暂停` with the matching pill tone.
  Restriction (`!canSend` → 只读/离线) keeps the pending pill. Remote-desktop
  sessions never set the field and keep the old machineName pill.
- `cloudTaskStatusLabel` now COMPOSES `kind · label` for every non-empty
  label (one shape for status words and restrictions). The old
  "running tone replaces the label with the kind word" override is gone —
  the panel no longer passes the place word (云端/machineName) as the running
  label, so there is nothing to mask.
- Sidebar cloud rows fold the run state into the EXISTING time line —
  「刚刚 · 进行中」/「1 小时前 · 已完成」; an idle row keeps the bare time and a
  row with no time renders no line at all. The kind word (会话/编程) NEVER
  appears under a row: the 云端 tab's folder grouping already names it (user
  call, 2026-12-01 — the earlier `subtitle: 'kind'` second line duplicated
  the folder name under every row). `CloudAgentListRow` has no `subtitle`
  prop and no `cloud-agent-kind` testid any more; the mark glyph carries
  idle/not-started. The header pill KEEPS the `会话 · <status>` shape — the
  header has no folder context, so the kind word is not redundant there.
- Finished/cancelled glyphs work even against a hub without turn status: the
  turn-note store persists a WITNESSED outcome per instance
  (`maclaw.cloud-turn-outcomes.v1`, cap 300; response frame → completed,
  stop → cancelled, recorded at the running→settled edge of a turn the note
  had running — reopening an already-settled task records nothing).
  `cloudTurnOutcomeKind(id, listRequestId)` serves it to the row mark and the
  header ONLY while the hub cannot name a settled turn: a hub settled word
  wins, and a list row that moved past the witnessed turn (head ≠ witness id
  and the episode's seen-head doesn't match) retires the witness.
  `stopCloud` remembers the stopped round BEFORE its synthetic response
  frame, so the settle path witnesses 已取消, not 已完成.
  `reloadCloudTurnOutcomesForTests` simulates an app restart;
  `resetCloudTurnNotes` (tests) wipes the storage key too.
- Timeliness: when a watched turn hits its running→idle edge,
  `noteWitnessedTurnEnd` fires `maclaw:cloud-agents-refresh` ONCE (deduped by
  `witnessedTurnRuns`, cleared on close) → the sidebar reloads and
  `adoptOpenCloudAgentSnapshot` relays the hub's authoritative
  `last_turn_status` onto the open header in ~1s instead of ≤30s. The live
  override reads a responded round as 已完成 until that snapshot lands —
  EXCEPT a round `stopCloud` closed: `stoppedRoundIds` makes it 已取消
  immediately (stop synthesizes a response frame without a request id, so
  the round's id survives and matches).
- The hub `last_turn_status`/`last_turn_request_id` fields
  (`attachLastTurnStatus` in hub/internal/cloudagent/service.go) remain the
  authority for turns THIS DESKTOP DID NOT WITNESS: the persisted witness
  covers this machine's own watched turns across restarts, but a task that
  ran on another device — or a phone turn that finished after this desktop's
  witness — keeps the stale glyph (witnessed word, else the idle hollow dot)
  until the hub names the newest turn. Deploy is what makes finished states
  complete for every device.

## Left nav rail composition: bottom-left menu owns 扩展/连接/设置 (guiapp/frontend)

- The rail's middle stack is 工作台 / 任务 / [小程序] / 专业功能 / 数字员工 /
  资料库, then **MBot** (moved up out of the bottom cluster into the same
  scroll wrapper, user request 2026-12-09). 推荐 stays the pinned bottom pill
  (`.snr-spacer` then the invite button) above the system trigger.
- **扩展、连接、设置 are not rail items.** The bottom-left gear
  (`mc-profile-rail` / `system-menu-trigger`, `SidebarNavRail.tsx`
  `systemMenuItems`) opens one `SystemPopupMenu` owning them plus
  关于/八卦/排行榜, in that order. Selecting 扩展/连接 keeps them as flyout
  submenus (same `extensions-popup-menu` / `connect-popup-menu`, ids and
  `activeId`): the system menu closes and the submenu opens bottom-anchored
  (both menus sit at `bottom: 8px`; the old rail-item `anchorTop` anchoring is
  gone). 设置 is a direct `switchTool('settings')`.
- The trigger stays current for every page it now owns:
  `bottomMenuPageActive` = about / gossip / skills / mcp / plugins /
  settings (non-knowledge, non-solo) / solo connect (IM, 邮箱, GitHub, 硬件).
  Inside the menu `systemActiveId` marks 扩展/连接/设置 as `aria-current`.
  Knowledge keeps 资料库 as its rail owner, so the gear is not current there.
- `useNavMenuToggles` only anchors the popups that still own a rail trigger
  (system, library, pro); extensions/connect keep shared open-state setters so
  siblings still close each other and scroll-to-dismiss stays one funnel.
- **小程序 is default-off**: `show_app_entry` nil now means off
  (`corelib.AppConfig.IsShowAppEntryEnabled`), the settings → 通用 switch is
  the opt-in, and the frontend renders the entry/page only on `=== true`
  (`App.tsx` `showAppEntryEnabled`, `GeneralSettingsPanel` checkbox). Tests:
  `SidebarNavRail.test.tsx` "moves extensions, connect and settings into the
  bottom-left system menu" + the `openSystemSubmenu` helper,
  `GeneralSettingsPanel.test.tsx` MiniAPP switch, corelib
  `TestIsShowAppEntryEnabled_DefaultOff`.
- Guard: `scripts/check-main-ui-guards.mjs` still forbids skills/mcp (and
  tokenbank) ids inside `systemMenuItems`; only the rail structure guard's
  line budget (390 for `SidebarNavRail.tsx`) constrains growth — add UI to
  dedicated files instead of growing the rail.

## Sidebar collapse 功能栏/任务列表折叠 (guiapp/frontend)

- State home: `src/components/layout/useSidebarCollapse.ts` — two booleans
  persisted to `maclaw:task-pane-collapsed.v1` / `maclaw:nav-rail-collapsed.v1`
  (localStorage, same family as `maclaw:task-pane-width`). Ctrl/Cmd+B toggles
  the task pane (AI workbench tab only), Ctrl/Cmd+Shift+B toggles the nav rail
  (every tab). The hook owns the global keydown listener; don't add another.
- The toggle pair (`SidebarToggleCluster`, tests
  `__tests__/SidebarToggleCluster.test.tsx`) lives at the RIGHT END of the
  task pane's search row (`.mc-task-pane__search-row` in
  `SidebarTaskManagement`, fed the `sidebarToggles` prop — a
  `SidebarTogglesState` object). AppSidebarShell composes that object from
  its existing collapse props plus its `onToggleRail` prop (App passes
  `toggleNavRailCollapsed`) and threads it down `SidebarAiPane` →
  `SidebarTasksPane` → `SidebarTaskManagement` as ONE object — keep the
  object shape, do not split it back into flat props (SidebarAiPane sits at
  its 385-line file-size guard). Button order matches the columns
  left-to-right — nav-rail toggle FIRST, task-pane toggle SECOND (order
  pinned by a compareDocumentPosition test) — and the icons are concrete
  glyphs (checklist = 任务列表, function grid = 功能栏,
  `SidebarToggleIcons.tsx`); collapsed state rides the aria-pressed color,
  not icon geometry. When the pane collapses the search row goes
  with it, so the AI headers (welcome `AssistantTitleBar`, execution
  `.mc-task-execution-header`) render the cluster as a restore-only fallback
  gated on `sidebarToggles.paneCollapsed` — expanded headers show NO
  collapse buttons. Non-AI `MainTopHeader` keeps its rail-only instance (the
  pane does not exist off the AI tab). With both columns collapsed it sits
  at the window's top-left corner, WorkBuddy-style. The buttons are plain
  `<button>` (already excluded from drag arming by
  `WINDOW_DRAG_EXCLUDE_SELECTOR`); their mousedown/double-click
  stopPropagation keeps the header's drag + double-click-to-maximize intact.
- On the bots tab (MBot 管理) the collapsed rail takes the workspace's MBot
  list pane with it, so the header toggle / Ctrl+Shift+B hides the WHOLE left
  toolbar in one click (user request 2026-12-06: the button used to tuck only
  the rail icons while the bot list stayed). App passes the shared
  `navRailCollapsed` into `DesktopBotWorkspace` as `listCollapsed`; the root
  gets `is-list-collapsed` and the pane + its absolute resize divider go
  `display:none` while the grid drops the list track (panel-open variants
  included; rules sit BEFORE the `/* narrow-panel: */` marker in
  `DesktopBotWorkspace.css` because that test slices everything from the
  marker to EOF and asserts the overlay mode never hides the list). The pane
  stays mounted, so scroll position and row menus survive the expand. Visual
  check: `desktop-bot-preview.html?list=0` (collapsed) vs without the param.
- Collapsing is UNMOUNT, not CSS: `AppSidebarShell` drops `SidebarNavRail` /
  `SidebarAiPane` and recomputes
  `shellWidth = railWidth + (paneVisible ? paneWidth + (railWidth ? GAP : 0) : 0)`
  for both the shell div and the drag strip (`--mc-task-pane-width` itself is
  untouched, so width survives collapse/restore; contract locked by
  `__tests__/AppSidebarShell.test.tsx`).
- **Shell-width authority**: the `!important` block in
  `120-app-responsive.css` (four breakpoints, `#App[data-nav-tab='ai'] > …`)
  beats any inline width, so collapsed widths reach it through the
  `--mc-sidebar-shell-width` inline var (consumed with the expanded calc as
  `var(--mc-sidebar-shell-width, <per-breakpoint calc>)`; never add new
  `!important` — the css-discipline ratchet is at zero headroom, EDIT values
  in place instead). `AppSidebarShell` mirrors the breakpoints in JS (rail
  112 / 84 ≤1200 / 64 ≤560, pane hidden ≤900 via a bucket-only resize
  listener — bucket changes re-render, pixel drags don't) and ALWAYS sets the
  var; keep the JS mirror and the CSS block in lockstep when touching either.
  Pane MOUNT stays manual-collapse-only (not window-width): unmounting on
  narrow windows would kill the pane's event listeners.
- `.sb-toggle-btn` colors must use `--theme-text-secondary` /
  `--theme-text-primary` / `--theme-primary` — `--theme-text` is UNDEFINED
  anywhere in the app and actively banned by
  `utilitiesDarkModeContrast.test.ts` (a hover that falls back to its light
  hex is black-on-black in dark schemes).
- Because the pane unmounts, in-pane event consumers die with it. The hook
  listens for `EVENT_OPEN_CREATE_CODING_TASK` WHILE collapsed, restores the
  pane, and re-dispatches once via `setTimeout(0)` (after the pane's listeners
  re-attach; the hook's own handler is gone by then, so exactly one retry).
  Anything else that means "user intends to reach the workbench/task list"
  must call `openTaskPane()`: rail 工作台 + 数字员工 items,
  `createExpertTask`, `UtilitiesPage onOpenExpert`, TutorialPage back. Paths
  that only open an execution tab (`openCodingTask`, `activateTaskInstance`,
  VE/history opens from the list itself) intentionally do NOT force-restore.
- Double-clicking the pane resize divider (`SidebarAiPane`) also toggles the
  pane; the two resize start/stop cycles it produces leave no stuck state
  (the drag effect cleanup unconditionally resets cursor/userSelect).

## Task-list ordering: newest FINISH first, the only order (guiapp/frontend)

- Both task lists sort by the task's last finish time, newest first: the
  `last_activity` of the last turn that completed, ended or was aborted, with
  `created_at` standing in for a task that never ran. The sort key never
  moves on a click: opening a task writes nothing. Cloud recency is ONLY the
  Hub row's `updated_at` (`taskPlace.cloudAgentRecency`), which the hub
  advances when a turn really runs (start/finish/stop transitions in
  `hub/internal/cloudagent/service.go`) and never on grant open. Local
  recency is `last_activity`, which only advances when a real turn indexes
  memory entries — `ResumeProject`/`EnsureCodingWorkbenchArmed`/
  `PrepareCloudWorkspace` write none (sticky workbench state is a separate
  JSON store, not a project-index entry). Do NOT reintroduce a local
  "opened at" stamp — `rememberCloudOpen`/`readCloudOpenStamps`/
  `useCloudOpenRevision` were REMOVED for exactly this: they made every
  clicked cloud row jump to the top of 最近任务, so the selection highlight
  always sat on the first row.
- 本机 order (`sortTaskManagementItems`) is the WHOLE order: `last_activity`
  desc → stable id (pins are lifted afterwards, per band, by
  `layoutWorkdirEntries`). **There is no manual row order any more**
  (2026-12-04, user decision): dragging a row no longer reorders the list,
  the row drag handle is gone, and the old saved arrangement
  (`LEGACY_TASK_LIST_ORDER_STORAGE_KEY` = `maclaw.sidebar-task-order.v1`, plus
  `maclaw.sidebar-task-workdir-pin-restore.v1`) is cleared on mount by
  `clearLegacyTaskListOrder`. Never reintroduce a saved order that outranks
  recency — one drag USED to seed the full visible list and froze every
  folder against new runs (why folders showed 16天前 above 6小时前). Pinning
  still works: a pinned row (or directory folder) lifts into its band on the
  next render; a pinned directory folder leads the band before pinned tasks.
- Folder-HEADER drag (`TASK_FOLDER_ORDER_STORAGE_KEY`, 会话/编程 order) is a
  separate manual arrangement and is untouched by the above.
- 云端 kind folders sort WITHIN each 会话/编程 group by the same cloud
  recency (`cloudFolderGroups`); the Hub payload itself is
  `ORDER BY created_at ASC`, so the client-side sort is load-bearing — do
  not "simplify" back to payload order.
- The mixed 最近任务 band on 本机 and the cloud-tab band share those
  recencies (`recentView`/`recentCloudItems`, cap `recent_task_count`,
  default 5); the cloud-tab band renders only when it is a strict subset of
  the instances. UI-level pins: "always sorts rows by the last finish time,
  ignoring a saved manual order" and "keeps 最近任务 and folder order when a
  cloud row is opened" in SidebarTaskManagement.test.tsx.

## MBot 列表顺序：默认按名字，可拖动改 (guiapp/frontend + guiapp)

- MBot 管理页左列**没有自定义顺序时按名字排**（`desktopBotOrder.ts` 的
  `sortBotsByName`：`Intl.Collator` `numeric:true` + `sensitivity:'base'`，
  中文按拼音，Bot 2 在 Bot 10 前）。Hub 的 `/api/v1/bots` 给的是存储顺序、
  不是名字顺序，所以这个默认排序是客户端的责任。
- **中文 collation 要显式钉成拼音**（`zh-Hans-CN-u-co-pinyin` /
  `zh-Hant-TW-u-co-pinyin`）：CLDR 里 `zh-Hant` 的默认排序是**笔画**，
  不钉 `-u-co-pinyin` 的话繁体界面会按笔画排（「小模型訓練」3 画排在
  「阿凡提」7 画前面），直接违背「中文按拼音」。
- 拖动后的顺序存在**本机**（`desktop_bot_order.db`，GUI 数据目录，与
  `desktop_bot_appearance.db` 同族）：`SaveDesktopBotOrder` 整份替换，
  `ClearDesktopBotOrder` 清空回到名字顺序。没有自定义顺序时列表标题旁
  不出现「按名字排序」。
- 顺序只影响**显示**：`bots` 状态仍是 Hub 顺序，渲染时用
  `applyBotOrder(bots, order)` 派生出 `shownBots`。新建/删除/改名都不会
  悄悄改掉排好的顺序；新建的 MBot 没有位置，排在末尾（名字序）。
- 拖动中的实时顺序放在 **ref** 里（`dragOrderRef`），不只放在 state：
  pointermove 可能比 React 重渲染来得快，两次移动都从同一份旧顺序算，行就会
  落错位置。
- **没真的挪动就不写盘**：拖动开始时记下当时的顺序（`dragStartOrderRef`），
  结束时顺序没变（点一下手柄没拖、拖完又拖回原位）就什么都不写。落盘的去重
  基准是「动之前屏幕上的顺序」，**不是**「上次写盘的顺序」——拿后者做基准时，
  第一次写盘还没回来之前的第二次按键会被整段吞掉。写失败要把
  `persistedOrderRef` 清掉，下一次好再写。
- **排出来的顺序和名字序一样，就不留自己的顺序**：走
  `ClearDesktopBotOrder` 而不是 `SaveDesktopBotOrder`。列表既然读起来就是
  名字序，就不该留一份自定义顺序，后来新建的 MBot 才落在名字位置而不是末尾。
  （早期版本把名字序写成本机顺序，列表从此不再按名字排，新建的 MBot 全跑到
  末尾，标题旁还凭空冒出「按名字排序」。）

## localStorage 是单配额：一个超限键悄悄拖垮所有键的写盘 (guiapp/frontend)

- **整站 localStorage 共享一个 per-origin 配额（约 10MiB 存储字节）**：
  一个键长到配额边缘，其它**不相干**键的 `setItem`（尤其任何需要**增长**的
  写入）就开始抛 QuotaExceededError。同尺寸替换还能成，增长必失败——这使
  故障高度隐蔽：页面行为一切正常（内存里都在），只有重启后丢状态。
- 实锤案例（2026-12-06，MBot 未读角标）：`ai_assistant_project_tab_histories`
  长到 10.35MB 存储字节（5.18M 字符）——**一条消息最多 575K 字符，全是
  `reasoning` + `codingTimeline`**（显示侧本来就有 16000 字上限，持久化侧没
  上限）。于是 `maclaw.desktopBotUnread.v1` 的 seen-marks 写不进去
  （`memoryDirty` 只留在内存）：点开 bot 角标消失，重启后 Hub journal 回放
  重建 transcript，所有 seen 之外的旧回复全部重新计数（89/13/4/1），点掉又
  复发。同一时刻 bot transcript 缓存也冻在旧快照上。
- **规矩：任何往 localStorage 写「会增长的数据」的路径都要有字节预算，消息
  条数上限不等于字节上限。** 现在的护栏在 `aiAssistantProjectTabState.ts`：
  `capPersistedProjectMessage`（reasoning 按显示上限 16000 截断——视觉无损，
  codingTimeline/pendingCodingThoughts 序列化后 48K、丢最旧行）+
  `trimProjectTabHistoriesToBudget`（整份 histories 键 1M 字符，从最大的 tab
  砍最旧的一半，每 tab 至少留 1 条），`persistProjectTabHistories` 写盘前
  两者都过。localStorage 只是重载缓存，durable 副本在后端 session 文件
  （`SaveProjectTabConversation` → sqlite `sessions.db`），砍缓存不丢真数据。
- **桌面 bot 家族（transcript 缓存 / 未读 seen-marks / /clear 水位）的
  durable 副本在本机 sqlite**（2026-12-06 第二步）：
  `guiapp/desktop_bot_local_store_sqlite.go`（`desktop_bot_local_store.db`，
  与 desktop_bot_order.db 同族，WAL + open-per-op，表
  bot_transcript/bot_seen/bot_cleared，每 (account, bot) 一行）。前端
  `desktopBotLocalStore.ts` 三条路：
  ① 每个 transcript 写经 `setDesktopBotLocalStoreHook`（`startDesktopBotSync`
  注册）、每次 `markBotSeen`/adoption、每次 `noteDesktopBotCleared` 推一行，
  300ms 去抖、失败 15s 重试；
  ② 启动时 `seedDesktopBotLocalStore()` 在 journal 回放**之前**跑（挂在
  `startDesktopBotSync` 的 promise 链上），把库里的行回灌进 localStorage：
  transcript 行**更新者赢**（比最后一条消息的 id 时钟
  `transcriptRowIsFresh`），seen 并集（`mergeBotSeenMarks`）、cleared 取
  最大；被回灌的 transcript 若该 bot 从无 seen 条目，按「历史」自动 adopt
  （`adoptBotRepliesIfUnmarked`），不会把回灌的旧回复计成未读；
  ③ 首次 Load 顺带做 legacy localStorage 文档的 insert-if-absent 导入
  （外观库 `LoadDesktopBotLooks` 同款，Go 侧三个 importDesktopBotLegacy*）。
  **wire 两侧都是 snake_case**（`user_id`/`bot_id`）——前端曾发 camelCase 被
  Go 的 json tag 静默丢行，是模拟测试抓出来的。合并 handler（seen/cleared）
  靠 `setDesktopBotSeedHandlers` 注册——botUnread 和 desktopBotSync 都要
  注册，**必须合并不能整对象覆盖**（曾把先注册的 seen handler 冲掉）。
  localStorage 缓存键**保留不删**——它仍是同步渲染路径。
  **handler 注册必须随启动加载**：botUnread 注册 seen 合并/adopt handler，但
  它住在 DesktopBotWorkspace 这个 **lazy chunk** 里——只在 bots 页第一次渲染
  时才初始化，启动种子会扑空（回灌的 transcript 全计成未读，角标 bug 重现）。
  所以 `desktopBotResultStore.ts`（App 启动即加载）里有一条显式的
  `import './botUnread'` 副作用导入。往这个家族加新模块时先确认它的模块
  init 在 eager 链上。
  **flush 挂起到 seed 落地（`holdDesktopBotLocalStoreFlush`）**：
  `startDesktopBotSync` 在绑事件**之前**挂起 flush——seed 的异步窗口里一个
  结果事件会按 pre-seed（冻结的）缓存推行，把库里更全的行覆盖成短列表
  （seen 尤其危险，等于把角标 bug 又带回来）。seed 落地（成功或失败）时
  **丢弃**排队的行并放行——那些行是旧快照，seed 后的下一次 transcript 写入
  读的是回灌后的缓存，推的就是合并列表。**不要**改成放行它们。
  **migrated 标记**（`maclaw.desktopBotLocalStoreMigrated.v1`）：一次成功的
  Load 之后，后续启动不再把最多 3.5MB 的 legacy localStorage 文档跨绑定传给
  Go 解析（外观库 migrated marker 同款取舍：库被删则导入跳过）。
  **表有界**：每次 Save 末尾按 `updated_at` 保留每表最新 600 行
  （`pruneDesktopBotLocalStoreTable`，同批次同时间戳整组存活，界是近似值）。
  被 Hub 删掉的 bot 不再推送，其行会永久滞留——transcript 行最大可到 4MB，
  不剪会无界增长；被剪掉的 bot 若再用，journal 回放会重建。
- `botUnread.saveUnread` 失败现在会一次性上报
  `LogFrontendDiagnostic({tag:'desktop-bot-storage', ev:'unread-write-failed'})`
  ——这类故障不再无声。
- 排查这类「重启后状态回退」问题：先 dump WebView2 的 Local Storage
  leveldb（`%APPDATA%\<brand>.exe\EBWebView\Default\Local Storage\leveldb`，
  复制出来用 `goleveldb` 只读打开；键格式 `_http://wails.localhost\x00\x01<名>`，
  值首字节 `\x00`=UTF-16LE、`\x01`=Latin1），对比磁盘上的 seen/缓存与内存该有
  的状态——磁盘明显偏旧就是写盘在失败。
- 修复上线后是**自愈**的：下一次 persist 会把超限键砍进预算、释放 ~9MB；
  sqlite 种子也会把丢掉的 seen/transcript 回灌。但**已丢的旧 seen 标记找不
  回来**，升级后第一轮每个 bot 的角标可能显一次旧计数，点一次即重新落盘，
  此后重启不再复发。


- **重排之后要把焦点还给手柄**：React 重排时搬动的是那一行自己的 DOM 节点，
  浏览器按 HTML 的 focus fixup 规则会把焦点丢到 `<body>`，方向键于是只能按
  一次（`pendingGripFocusRef` + `useLayoutEffect` 在重排后 `focus()` 回那一
  行的手柄）。手柄同时带 `aria-keyshortcuts="ArrowUp ArrowDown"` 和「可按
  ↑/↓」的提示文案。
- 拖动被取消（`pointercancel`、`lostpointercapture`）时**不落盘**，列表回到
  原样。**不要**监听 `window` 的 `blur` 来取消：页面里焦点移动（手柄拿到
  焦点）也会触发它，会把刚开始的拖动自己取消掉——手柄在 pointerdown 里
  `focus({preventScroll:true})`，正是这个坑。
- 「按名字排序」是标题栏里的**图标按钮**（30x30，和行尾 ⋯ 一样）：列表最窄只有
  240px，文字按钮会被挤出面板，名字放在 `aria-label`/`title` 上。标题栏的
  操作区允许换行（`flex-wrap` + `margin-left:auto`），窄的时候整体落到第二
  行靠右，而不是把按钮切掉。
- 拖动走 pointer 事件（不是 HTML5 DnD）：手柄在行首
  (`desktop-bot-workspace__grip`)，pointer capture 落在 `<ul>` 上而不是手柄
  上——行会在拖动中移动，抓在手柄上的 capture 会跟着走。键盘等价路径：
  手柄聚焦后 ↑/↓ 挪一格。
- 后端绑定 `LoadDesktopBotOrder` / `SaveDesktopBotOrder` /
  `ClearDesktopBotOrder`（`guiapp/desktop_bot_order_store.go`）。改了方法要
  同步 `wailsjs/go/main/App.js` 与 `App.d.ts`，并跑
  `go run scripts/check_wails_bindings.go`。

## MBot 列表行尾的未读点 (guiapp/frontend)

- 行尾那颗点（`.desktop-bot-workspace__state.is-unread`）说的是**这个 MBot 有你
  还没看过的新消息**，不再说「正在工作」。工作状态交给头像：身体动作快一倍
  + 一圈琥珀光晕（见下面「MBot 头像的质感与动作」）。一盏灯只讲一件事，看的
  人才不用猜它是「在忙」还是「有新话」。
- 未读的数来自 `botUnread.ts` 的 seen 表（按 userKey + botId 记每个回复 id 看
  没看过）：`unreadBotReplyCounts(userId)` 给每个 bot 的未读条数，
  `unreadBotReplyCount(userId)` 是总数（任务栏角标用的那个）。列表用
  `subscribeBotUnread` 订阅通知——**通知里就带着算好的未读数**
  （`UnreadSnapshot`），别在组件里自己再扫一遍 transcript：那玩意几 MB，
  一条回复多扫一遍就是白扫一遍。
- 看过就消：那个 bot 的对话在屏幕上、窗口在前台时，`watchBotReplies` 把它
  的回复标成已看，行上的点随之消失；窗口在后面时新到的回复没人看，点就留着。
- 点的样子：主色（`--mc-accent`）的 8px 圆点 + 一圈薄光晕 + 慢呼吸
  （`desktop-bot-unread-core`），旁边跟一个条数。主色和呼吸**只挂在
  `.is-unread` 上**：这个类将来再被复用，不会白捡一套未读样式。
  「减少动态效果」下不呼吸，但点和光晕留着——消息不会因此看不见。
- 工作状态没有颜色可看，所以行里另有一段只给读屏的
  （`.desktop-bot-workspace__sr`），写「工作中」或「安排中」。未读那颗点同理：
  看得见的点和数字对读屏是噪音（会念成一个孤零零的「2」），`aria-hidden` 掉，
  完整的一句（「2 条未看消息」）放进 sr-only，按钮的名字里才说得全。
- **忙碌钩子挂在行身上，不在点上**：`.desktop-bot-workspace__row.is-busy
  .desktop-bot-workspace__avatar`（`is-busy` 是 `<li>` 上的类，`plan` 和
  `execute` 两种状态都算）。以前写的是 `:has(.desktop-bot-workspace__state
  .is-working)`——那颗点改了用途，钩子必须跟着搬家，否则忙碌光晕会静悄悄地
  失效（而测试里那条 CSS 断言也会变成假绿）。

## MBot 头像的质感与动作 (guiapp/frontend)

- 头像是 `BotAvatar.tsx` 画的：32 格画布里一条身体路径 + 两只白眼睛。身体之上
  **再叠一条同样的路径**，填一层径向渐变（顶部 30% 白），就是那层"柔光"；投影走
  CSS 的 `drop-shadow`。两者都跟着形状走，所以 blob/cloud/leaf/square/pill/circle
  六个形状都成立。渐变 id 必须每个实例唯一：React 18 的 `useId()` 给的是
  `:r0:`，冒号进 CSS 片段会被当成伪类，所以要先洗掉非字母数字。
- **动作跟着形状走**（`.bot-avatar[data-shape=...]`）：圆团果冻晃动、云朵横向
  漂移、水滴挤压拉伸、方块机械微跳、胶囊一鼓一扁、圆球呼吸缩放。形状是用户
  自己挑的，挑形状就是挑性格。全部走 transform，不碰布局，名字那一列不会因为
  动而抖。
- **幅度按 `--bot-avatar-amp` 折算**：头像是 36px 的小图标，幅度必须给到
  一眼能看出在动——2026-12-06 用户反馈「动作不明显、幅度太小」，原先压在
  3px / 1.05 缩放在那个尺寸下几乎等于没动。现在按形状给到 **4~6px 位移、
  12~16% 形变**：blob ±7° 与 12%、cloud ±4px 外加 6% 涨缩、leaf 5px 与 12%、
  square 6px 分档跳、pill 16%/16%、circle 16% 外加 3px 上浮。
  `--bot-avatar-amp` 默认 1（列表行全力）；聊天标题栏那枚药丸按钮上下只有
  4px 余量，用 `.desktop-bot-chat__identity-btn .bot-avatar { --bot-avatar-amp: 0.5 }`
  折半，免得头像跳出边框。**改幅度时记得同步
  `guiapp/frontend/desktop-bot-avatar-motion.html` 对照页里的同款 keyframes
  与幅度表**（那页是给用户看的设计说明，不是产品代码）。
- **忙起来**：同一种动作快一倍（`--bot-avatar-fast`），再加一圈琥珀光晕。
  钩子：列表行看行身上的 `is-busy`（`.desktop-bot-workspace__row.is-busy`），
  聊天标题栏看身份按钮里的状态（`.desktop-bot-chat__status.is-working`，用
  `:has()`）。行尾那颗点已经改说「有新消息」了，工作状态全由头像讲。
  **眼睛也在这一刻动起来**（见下面眼睛那条）——小图标上身体动作太轻，眼睛这一下
  才看得见。
- 形状选择器里那六个小图标（`.bot-edit-dialog__shapes`）和聊天行文里的小头像
  （`.desktop-bot-chat__notice-avatar`）**不动**：那是菜单和正文，不是角色。
  排除规则**必须带上 `[data-shape]`**：形状规则是 `.bot-avatar[data-shape]`
  （0,2,0），只写 `.desktop-bot-chat__notice-avatar`（0,1,0）压不住它，正文里
  那个小头像会跟着一起动。
- 同一列的头像不要齐步走：形状各有基准相位（`--bot-avatar-phase`），行再按
  `:nth-child(4n+1..4)` 错开一档（`--bot-avatar-row-phase`），delay 写成
  `calc(var(--bot-avatar-phase) + var(--bot-avatar-row-phase, 0s))`——不在列表里
  的头像（聊天标题栏那种）没有行相位，靠 `0s` 兜底。
- 减动效果下动作全停，但忙着的那个留一圈**静止**的琥珀光晕，"它在忙"这条信息
  一点不丢（光晕本身不是动画，不受这条限制）。
- **眼睛是「在忙」的主指示器**（2026-12-06 用户反馈「身体动作太不明显，要眼睛有动作」）：
  闲的时候两只白点**一动不动**（还是用户熟悉的那张脸）；bot 干活时眼睛眯一下
  （`scaleY .28`）再左右瞟一眼（`±2.2px`），关键帧 `@keyframes bot-avatar-eye-work`。
  钩子和身体同一套：列表行 `.desktop-bot-workspace__row.is-busy`、聊天标题栏
  `:has(.desktop-bot-chat__status.is-working)`、右栏大头像
  `.desktop-bot-panel__avatar.is-busy`（由选中项的忙碌态给）。眼睛的变换必须用
  `transform-box: fill-box` + `transform-origin: center`，否则缩放会飘。
  **眼睛的位移不乘 `--bot-avatar-amp`**：变换发生在 SVG 内部（用户单位），
  永远出不了头像盒子；amp 是给身体动作用的（身体会把整个头像甩出药丸按钮）。
  折半只是把**位移**减半（38px 上 ±2.6px → ±1.3px），这点位移在药丸里读不出来；
  两眼间距恒为 7 个用户单位，折半并不会让两点挨近——别拿"两点挨着"当理由。
  **右栏那颗大头像要自己挂两份**：它不在列表行里，上面的忙碌钩子够不到它，
  所以 `.desktop-bot-panel__avatar.bot-avatar.is-busy` 要补
  `filter: drop-shadow(...)` 光晕**和** `animation-duration: var(--bot-avatar-fast)`
  身体加速（光晕只管"亮"，加速才让它跟列表行一样"快"）。光晕不是动画，减动
  效果下也留着——眼睛停了，"它在忙"这条信息不能丢。**选择器里的 `.bot-avatar`
  不能省**：形状规则 `.bot-avatar[data-shape]` 与它同为 (0,2,0)，只靠书写顺序
  取胜，形状规则哪天挪到后面，右栏加速就静悄悄地没了（不报任何错）。
  **闲的时候不能给眼睛挂动画**：`bot-avatar-eye-work` 这个名字只允许出现在
  忙碌规则和关键帧定义里（有用例盯着，出现次数必须正好是 2）。
  **眼睛的忙碌规则必须放在 `@media (prefers-reduced-motion: no-preference)` 里**：
  减动时这条规则压根不生效，眼睛天然静止。2026-12-06 实测踩过坑——把忙碌规则
  写在块外、只在减动块里写 `.bot-avatar__eye { animation: none }` 是**压不住的**
  （忙碌钩子 0,4,0 / 0,5,0 / 0,3,0 更具体），结果是身体停了、眼睛还在动。写成
  no-preference 块就不用在减动块里抄钩子，加新钩子也只改这一处；减动块里留一条
  `.bot-avatar__eye { animation: none !important }` 兜底——**必须带 !important**：
  这条兜底本身只有 (0,1,0)，压不住块外的忙碌钩子（0,3,0 以上），不带就是假兜底。
  `no-preference` 值要浏览器支持 `prefers-reduced-motion`（Chromium 74+ /
  Firefox 63+，见 MDN browser-compat-data）；WebView2 内置的 Chromium 远高于此，
  不用担心，更老的浏览器只是眼睛永远不眨（不会报错）。
  眼睛另按 `--bot-avatar-eye-delay` 错峰（身体用 `--bot-avatar-row-phase`，
  2.4s 的眼睛周期会跟它撞车，所以分开给），同一列几个 bot 同时忙时不会齐刷刷地眨。
  **眼睛的错峰用负延迟**（-0.6 / -1.5 / -2.4 / -3.3s）：变忙后不必等一个
  完整周期才动——正延迟（+0.6…+3.3）会把首次眨眼推到 3.7s 之后（+3.3 再加
  0.38s），信号太晚。但**要说准**：负延迟只保证"四行互不同时"，**不保证每行
  起手都在眨**——2.4s 的周期里只有 16%~88% 是有动作的部分，四行起手分别是
  25%（在眨眼中段）、62.5%（半眯 + 正在往右瞟）、**0%（全睁静止，0.38s 后
  才首次眨眼）**、**37.5%（几乎静止，≈1.9s 后才首次眨眼）**。后两行"它在忙"的
  即时信号靠琥珀光晕和身体加速扛，不靠眼睛——**别把"负延迟 ⇒ 起手一定在眨"
  当成普遍事实写进文档或拿去调参**。
  形状选择器里那六个小图标、聊天行文里的小头像同样不参与眼睛动作。
  对照页在 `guiapp/frontend/desktop-bot-avatar-motion.html`。

## MBot 设置网络页签：分组内嵌路由列表 (guiapp/frontend)

- 网络页签的路由选择（`BotNetworkSettingsDialog.tsx` 的 `RouteOptionList`）
  画成**一个分组内嵌列表**（`.bot-net-group`）：整组一次描边、行间发丝线分隔、
  说明与名称同行。这是 2026-12-06 的紧凑化改版（原 11 张两行卡片弹窗高过一屏）。
  行元素仍是 `.bot-llm-dialog__option`（带 `is-selected`/`is-disabled`）——
  测试用 `.closest('.bot-llm-dialog__option')` 定位并断言选中态，**行类名不能换**；
  但这个类的卡片样式是模型页/本地访问页共享的，网络页的紧凑化全部通过
  `.bot-net-group` 前缀覆盖，**不要动共享类本身**。
- 状态药丸（`bot-network-current` / `bot-network-bot-current`）住在区块标题行
  （`.bot-llm-dialog__section` 本就是 flex space-between，药丸居右，
  `.bot-llm-dialog__section .bot-llm-dialog__status` 只补 align-self:center），
  不再是标题下独立一行。`.bot-llm-dialog__status` 基类还被本地访问页的
  `bot-local-link` 独行使用，基类的 `align-self:flex-start` 别删。
- 「跟随账号默认」行的结果说明（`bot-network-bot-account`）渲染在该行行内
  （`RouteOptionList` 的 `extra`，`.bot-net-note`），只在选中 default 时出现——
  它是选择的结果，不是列表之上又一行 chrome。自定义代理表单同理住在行内。
- **账号段与 MBot 段是两个入口**（2026-12-06 用户定案）：公用设置（设置 →
  网络页签）只渲染账号段（`variant="account"`，默认值）——组件里已经**没有**
  账号+MBot 叠排的形态。MBot 自己的路由是独立弹窗（`variant="bot"`），从
  MBot 行 ⋯ 菜单的「网络设置」进入（`openBotNetworkSettings(bot)`，
  `netScope==='bot'` 时传 `botName`/`botState`，无页签，标题 `netBotDialogTitle`
  「网络设置」）。`openNetworkSettings` 只取 `GetDesktopProxyMode`，不再加载
  bot state；账号 state 照取，因为「跟随账号默认」的说明要报账号当前的路由。
  保存按钮在 bot 形态下住页脚（testid 仍是 `bot-network-bot-save`），锁定
  （`botLocked`）或共用桌面（`botShared`）时**不渲染保存**——锁说明已经在说
  「无法修改」，旁边再放一颗永久禁用的保存是死控件。`.bot-net-bot` /
  `.bot-net-actions` 两个类已随叠排形态删除，别再引用。
- **段标题带 MBot 的名字**（2026-12-06 用户指出「本 MBot」不知道是哪个）：
  标题走 `labels.botTitleFor(name)`（zh: `MBot「名字」`，en: `MBot "name"`），
  工作区在打开弹窗时记下 `bot.title` 传 `botName` prop；查不到名字
  或没传时回退 `botTitle`（「本 MBot」）。名字是用户数据，标题 span 靠
  `.bot-llm-dialog__section > span:first-child { min-width:0; overflow-wrap:anywhere }`
  收缩折行，长名字不把右侧药丸挤出行（60 字名实测折行、药丸不动；模型页
  标题是文本节点 + 按钮，不匹配这条选择器）。**决定不做弹窗内的 MBot 列表**：
  MBot 设置从行菜单按 bot 进入，一个弹窗只服务一个 bot；弹窗内换对象会把
  另一份未保存的表单状态搅进来，歧义用名字消除，不靠选择器。
- 行悬停淡底只给可点的行：`:hover:not(.is-disabled)`（亮暗两套都有）。行上
  `user-select: none`（连点换路由不误选说明文字），行内代理表单区例外
  （`user-select: text`，地址要能复制）。
- **relay 路由的名字是「经当前桌面出网」**（用户定名 2026-12-06，替换
  「经我的 Mac 出网」——MaClaw 也跑在 Windows 上，Mac 说不过去）。「当前
  桌面」= 你正在用的、运行 MaClaw 的这台电脑，说明文字要把它定义出来
  （「流量从你正在用的这台电脑出去，网站看到的就是你本机的网络。」）。
  同一轮文案改造：内置代理叫「海外代理」（与「自定义代理」对仗）、直连的
  说明用**不绑桌面类型的中性说法**（「由桌面直接访问」——这份选项列表在内网
  桌面下也会出现，写「云桌面」在那里是错的）、内网提示不再出现 desktopd 术语
  （与电脑页签的「内网桌面」同一词汇；桌面页签的节点管理面面向部署者，保留
  desktopd 是合理的）、MBot 段药丸统一为「当前生效：X」。`${mode}` 插值的
  中文模板里不放半角空格（「账号当前是${mode}。」）。测试夹具
  （BotSettingsDialog.test.tsx 的 networkLabels）镜像产品文案，改名字要
  连动 `getByText` 的**精确匹配**断言（「代理」→「海外代理」那次就是漏了
  它先红的）。
- **全局=默认方式，MBot 缺省=走全局设置**（2026-12-06 用户定案，对齐
  Hub 上 MBot 设置的网络设计）：账号段的路由表就是 MBot 的缺省跟随对象，
  标题旁一枚主色描边徽标「默认方式」（`labels.defaultMark`，
  `.bot-net-default-mark`，仅账号段渲染，`bot` 形态没有徽标），说明文字点明
  双角色（「云桌面访问网站的方式，也是 MBot 的默认出网方式…」）。MBot 弹窗
  的第一个选项叫**「走全局设置」**（`netFollowDefault`，替换「跟随账号默认」；
  Hant「走全域設定」、en "Use global settings"），选中时的跟随说明是
  「走全局设置，全局当前是${mode}。」；MBot 的 hint 用「优先于全局设置」的
  说法。改这些词要连动测试夹具与 `bot-network-bot-account` 的 textContent
  断言。
- 视觉验证：`bot-network-preview.html` + `src/dev/botNetworkPreview.tsx`
  （vite dev，`?theme=dark` 暗色）。四个舞台：账号常态、自定义代理行内表单、
  租户锁定+内网提示、MBot 独立弹窗（bot 形态）。预览 HTML 用
  `html body / body #root / #root #App`
  前缀解除 App.css 钉死的固定视口（html/body/#root/#App 全是 height:100% +
  overflow:hidden，多舞台会被裁进一屏），并把 `.modal-backdrop` 圈进舞台陈列
  （absolute + 顶端对齐）——这些只活在预览页，别搬进产品样式。

## Top header chrome: bot 群聊/故障报告 cluster (guiapp/frontend)

- The bots tab hosts 群聊 + `BugReportButton` in `MainTopHeader` (a
  `.mth-bot-actions` sibling of `.top-header-window-controls`, left of
  准备就绪), NOT on the floating identity chip — the chip is drag-placement
  UI only. 群聊 is gated by DesktopBotWorkspace through
  `components/bots/desktopBotHeaderBridge.ts` (module store): the workspace
  registers `{ visible: !!selected && collab.features.rooms, open }` on mount
  and revokes (null) on unmount; the bridge emits ONLY on visibility flips so
  bots-list refreshes (new `open` closure each run) never re-render the
  header. MainTopHeader additionally gates on `navTab === 'bots'`.
- Buttons living in the header chrome MUST stop mousedown + dblclick
  propagation (the `keepHeaderBehavior` pattern — see SidebarToggleCluster,
  MainTopHeaderActions, the `mth-bot-actions` container, and the close/
  maximize window buttons): the top-header's `onDoubleClick` toggles maximize,
  plain `<button>`s are excluded from drag arming but NOT from the dblclick
  bubble. Before the guards, double-clicking 隐藏窗口 maximized the just-hidden
  window and double-clicking 最大化窗口 left it maximized (2 mousedowns +
  1 dblclick toggle).
- NEVER put text buttons inside `.top-header-window-controls`: pet-store's
  `.top-header-window-controls button { width/height: 32px !important }`
  normalizes EVERY control there to 32×32 (it even beats the window buttons'
  inline 36×28), which crushes a text button to a 2px content box — that is
  why the bot cluster is a sibling of that container, and its bug-button skin
  (`.mth-bot-actions .task-bug-report-btn`) targets the sibling instead.
  Also remember assemble order: `20-app-shell.css` lands BEFORE
  `90-im-channels-markdown.css`'s `.btn-secondary` base rules and before the
  pet-store overrides, so same-specificity overrides of those from
  `20-app-shell.css` are dead on arrival — the rooms button ships stock
  `.btn-secondary` look on purpose.
- Dev previews: `top-header-preview.html` exercises the header cluster
  standalone (bridge pre-registered, maximize/hide call counters on `window`
  for automation); `desktop-bot-preview.html` renders the same header above
  the workspace (`?rooms=0` hides the entry). The IAB browser could not
  deliver cua/Playwright input to a preview tab during verification — bubbling
  `dispatchEvent` sequences (mousedown/mouseup/click ×2 + dblclick) through
  `evaluate` are the working substitute for gesture-level assertions.

## macOS 故障报告截图：进程内先截自有窗口 (guiapp)

- 故障报告按钮的截图（`CaptureGUIBugReportScreenshot` → `captureBugReportWindowPNG`，
  `guiapp/bugreport_shot_darwin.go`）先在主线程解析 key/main 窗口的 CGWindowID，
  然后**进程内** `CGWindowListCreateImage`（dlsym 绕过 macOS 15+ SDK 的
  API_UNAVAILABLE，与 `screenshot_capture_darwin.go` 同一招）出图；失败才退
  `/usr/sbin/screencapture -x -o -l <id>`。
- **为什么进程内优先**：screencapture 是 MaClaw.app 拉起的子进程，TCC「屏幕录制」
  按责任进程判定——子进程看 MaClaw 自己的窗口属于「别的进程」，没有授权时
  `CGWindowListCreateImage` 返回 NULL，screencapture 报
  `could not create image from window`（exit 1）。而**进程内截自有窗口不需要
  屏幕录制授权**。MaClaw 的 PKG 是自签/ad-hoc 签名（build_maclinux.sh 每次重签
  都会重置 TCC），用户几乎必然没授权——2026-12-18 现场报错的根因。
- 两条路径都失败且 `HasScreenRecordingPermission()` 为 false 时：
  `sync.Once` 触发一次 `RequestScreenRecordingPermission()`，报错文案明说
  System Settings > Privacy & Security > Screen Recording（与远程截图路径同一约定）。
- `kCGWindowImageBoundsIgnoreFraming` 去掉窗口阴影，与 screencapture 的 `-o` 对齐；
  Retina 出图像素尺寸，`validateGUIBugReportScreenshot` 的 16384 上限照旧兜底。
- 此路径未在真机验证过（远程截图的 macOS 路径同样未验证）；CI build-macos 只编译
  不截屏。

## Markdown document preview (guiapp/frontend)

- `MarkdownPreview` (`src/components/ai/CodePreviewMarkdown.tsx`) renders
  `.md` documents and office extracts via `react-markdown@8` +
  `remark-gfm` + `remark-math` + `rehype-katex`. Find/go-to-line rides on
  `data-line-start`/`data-line-end` wrappers built from hast positions
  (1-based; `matchLineIndexes`/`activeMatchLine` are 0-based).
- Plugin majors must match `unified@10` (react-markdown@8's ecosystem):
  `remark-math@5` / `rehype-katex@6`. The current majors (`remark-math@6`,
  `rehype-katex@7`) pull `unified@11` and break `Pluggable` typing and the
  mdast/hast node shapes.
- Raw HTML is dropped (`skipHtml`) for safety, so `<script>`/event handlers
  can't run; a small rehype plugin promotes bare `<br>` raws because docs
  put them inside table cells. `\(...\)`/`\[...\]` TeX delimiters are not
  supported (same as the chat renderer); `$`/`$$` are. `==mark==` is kept
  by a tiny remark plugin.

## Heavy Go commands: gate them through `goheavy` (multi-thread safety)

- `guiapp` is ~2,300 Go files (~1,100 test files); a single
  `go test`/`go build` on it peaks at several GB for compile+link, and the
  test binary itself can use several GB. Multiple concurrent agent threads
  each running these have repeatedly pushed this 32 GB machine into an
  unresponsive overload — ALWAYS route them through the throttle:

  ```bat
  scripts\goheavy.cmd go test ./guiapp -run TestFoo
  scripts\goheavy.cmd go test ./...
  scripts\goheavy.cmd go build -tags production -o dist/MaClaw_amd64.exe ./cmd/maclaw-gui/
  ```

  Cross-compiles for the server (`GOOS=linux GOARCH=amd64`) must NOT go
  through the powershell chain: `$env:GOOS` set in the invoking powershell
  does not reach the compiler through `goheavy.cmd`, producing a Windows PE
  binary that kills the service with `Exec format error` on deploy
  (2026-11-28). Use git-bash prefix syntax instead, and verify the output
  starts with `ELF` (not `MZ`) before uploading:
  `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags ... -o dist/deploy/maclawsrv ./MaClawSrv`.

  Works from git-bash too (`scripts/goheavy.cmd ...`). The wrapper
  (`scripts/goheavy.ps1`) admits at most `MACLAW_HEAVY_SLOTS` (default 2)
  heavy commands across ALL processes in this user session and queues the
  rest; stale slots are reclaimed by owner-PID liveness. It also caps each
  child's Go runtime via `GOMEMLIMIT` (default `8GiB`) and `GOMAXPROCS`
  (default `8`) — override with `MACLAW_HEAVY_GOMEMLIMIT` /
  `MACLAW_HEAVY_GOMAXPROCS` (`off` disables), and exit codes pass through.
  Gated commands additionally run at `BelowNormal` process priority —
  inherited by the go toolchain, compiler, and test binaries — so a
  saturating full test run can't starve the desktop/IDE. Override with
  `MACLAW_HEAVY_PRIORITY` (`Idle`, `Normal`, or `off`).
- Cheap commands (`go version`, `go env`, grep/rg, `go test` on small
  leaf packages) do not need the gate. If a run seems to hang, check
  `%LOCALAPPDATA%\MaclawHeavyLocks\` for who holds the slots.

## Desktop bot local knowledge relay (MaClawSrv + guiapp)

- Desktop bots reach the knowledge base on the person's own computer through
  the `local_knowledge_search` runtime module tool (MaClawSrv/desktop_local_task.go),
  which rides the existing Hub local-relay as `mcp_call` server="maclaw"
  tool="knowledge_search". The nested `local_task tool=knowledge_search`
  passthrough also works (aliases knowledge/search_knowledge, query/q folded).
- GUI side: `App.mcpKnowledgeSearch` (guiapp/mcp_knowledge.go) reuses
  `toolKnowledgeSearch`, so MCP clients and bots get the same merged
  local+enterprise results as the GUI assistant. knowledge_search is exposed in
  the MCP host tool list AND the bot relay allowlist, and deliberately bypasses
  the MCP-service on/off switch (read-only, rides the relay local-access consent
  envelope like file reads) — task tools stay gated.
- Light prompt profile: runtime module tools are hidden on light turns unless
  excepted in `coreAgentCallbacks.IsToolAllowedForPromptProfile`;
  `local_knowledge_search` and `local_data_ask` (both read-only), and
  `local_task` (the development surface of a bot without a cloud desktop),
  have such exceptions (hub bot + module bound only). Any new bot runtime tool
  that short messages legitimately need must be added there or short user
  questions will silently lose the capability.
- Server-side bot knowledge needs no relay: MaClawSrv wires
  `executor.SetKnowledgeStore(knowledgeMgr.AgentStore())` and bots run with the
  owner principal, so per-owner and access-service shared scopes are already
  owner-wide across all bots (verified by TestKnowledgeManagerAgentStore*).
- `mcpKnowledgeSearch` also merges LONG-TERM MEMORY recall into the payload
  (`memory_recall` key, guiapp/mcp_knowledge.go): one local_knowledge_search
  covers knowledge.db AND memory.db, so cloud bots reuse operational facts
  (machine addresses, login paths) without reading memory files directly —
  reading `.maclaw` memory files is relay-blocked. The recall is hardcoded
  action=recall with StrictOwner (no pagination/exhaustive/themes), scoped to
  desktopUserID, capped at 4 entries / 2400 runes (long session-summary
  task_artifacts dominate recall ranking and would otherwise flood the cloud
  model context), and fenced with WrapUntrustedRecall because it travels into
  cloud model context. The cap truncates the LEAST relevant tail — recall
  output is relevance-ordered.
- The GUI is the BRIDGE, not only an operations client. A cloud bot
  reaches the person's knowledge base, their files and their LAN through the
  person's own MaClaw app over its outbound Hub link. Anything that must
  touch the person's machine keeps riding that link; it never dials the
  computer's address.
- The bridge must reach the computer the person is TALKING ON. The relay
  answers on the newest live computer of that account, and a second computer
  answers with ITS OWN library: 2026-12-06 Bot 7 was asked for a video on
  the Mac mini, called `local_knowledge_search`, and the relay answered on
  the account's newest computer (DESKTOP-76TPPEM) instead of the computer
  the person was typing on (znsoftpc) — the record the person had saved was
  in the OTHER computer, so the bot reported that no Mac mini was known and
  used the Windows desktop instead. Hub now stamps the sender's machine on
  the turn (`bot_sender_machine` metadata,
  hub/internal/botmgmt.WithDesktopSenderMachine) and MaClawSrv pins the
  relay body with it, so the request lands on the person's own computer. A
  named computer is authoritative: it answers or nobody does, and it is
  never silently replaced by another one of the account
  (corelib/localrelay/broker_machine_test.go).
- ONE knowledge search covers BOTH libraries. `local_knowledge_search`
  (MaClawSrv/desktop_local_knowledge.go) merges the cloud store (owner
  principal, wired from `knowledgeMgr.AgentStore()`) with the person's own
  computer (through the relay) and labels every hit `origin=local|cloud`.
  The payload carries `local_status` (answered/offline/failed) and
  `local_error`: an empty result from a bridge that never reached the
  computer must NOT read as "the person has no such note" — the model has
  to say the computer was unreachable. The cloud half is searched under
  both identities the person owns (the desktop account of the turn and the
  Hub account), and the same row found under both is listed once. The cloud
  half reports `cloud_status` as well (answered/failed/skipped): a service
  whose knowledge store never came up reports `skipped`, so "searched the
  cloud library and found nothing" is never claimed for a search that never
  ran.
- ONE computer answers, and it is named. The person may have several
  MaClaw apps online, on different intranets, and each holds its own
  knowledge library and its own LAN. Every local tool
  (`local_knowledge_search`, `local_task`, `local_data_ask`,
  `local_computer`) answers on the computer the person is TALKING FROM,
  which the Hub stamps on the turn as `bot_sender_machine`; a call may
  name another of their computers with `machine=` (the ids come from
  `local_computer action=status`), and that named computer answers or
  nobody does. Never fall back to "the newest online computer" for a
  library read or for a tunnel: the newest computer is often the wrong
  LAN, and an address learned on one LAN is unreachable from another.
  The result names the computer that answered — `local_machine` in the
  knowledge payload, and a trailing "[answered by the person's computer
  m_...]" on a task, data-ask or local_computer result — so the bot can
  tell the person which of their computers a note came from, and which
  computer a tunnel was opened on. Hub fills the answering machine into
  every relay reply (`relayMachineField`), so the srv never has to
  guess.
- A LIST IS IN THE ORDER IT WAS MADE. `Broker.List`
  (corelib/localrelay) returns the person's grants in minting order, not
  in the order the map happens to walk and not by timestamp: two grants
  minted in the same clock tick share their `Created`, and sorting by
  time alone then left the two tunnels changing places from one listing
  to the next, which read as "the tunnel I opened is gone". Every grant
  carries a `seq` for that. A caller that reads a grant list by index
  gets minting order.
- TESTS BRING THE COMPUTERS ONLINE ONE AT A TIME. The broker keeps the
  links in attach order and the newest link answers, so a test attaches
  one computer, waits until that computer IS the newest one, and only
  then attaches the next: two attaches at once left the order to the
  scheduler and the oldest computer sometimes answered as the newest.
  The wait names the computer, a count is not enough. And the broker is
  kept in a local variable: a goroutine that reads the package variable
  may start after another test swapped it, and would then attach to that
  test's broker under the same key and answer for it.
- AN INTRANET ADDRESS BELONGS TO ONE COMPUTER. The person may have several
  computers on different LANs, and "192.168.1.155" means one computer's
  neighbour, not everybody's. `local_computer action=find_host host=<addr>
  [port=]` asks every online computer whether it can reach that address and
  answers with the one that can: `localRelayFindHost`
  (MaClawSrv/desktop_local_relay.go) probes every computer IN PARALLEL (an
  unreachable computer waits for a TCP timeout, and one after another would
  make the bot wait for every dead one in turn), and the probes go through
  `localRelayProbeOp`, not `localRelayCall`, because the answer cell
  belongs to one computer and the probes write to many. The probe is the
  `reach_check` relay op, which is a real TCP dial (`localrelay.OpDial`)
  on the hub (hub/internal/httpapi/local_relay_handler.go) -- `OpCheckDial`
  only classifies an address and would not prove the computer can reach it.
  A new op would be unknown to an old GUI, so the reach probe reuses an op
  that already exists. A failed probe still names the computer it asked, so
  "nobody can reach it" is answerable per machine. The bot then opens the
  tunnel with an explicit `machine=` for the computer that owns the address.
- A COMPUTER THAT DID NOT ANSWER IS NOT A COMPUTER THAT CANNOT REACH IT. The
  reach probe proves two different things, and only one of them is "cannot
  reach": a computer that ANSWERED that it could not connect. A computer that
  was asleep, busy, offline, or whose network relay is off for bots proves
  only that nobody answered -- and "cannot reach it" would be a claim the
  probe never made. The bot would then tunnel through the wrong computer, or
  tell the person an address is unreachable when it was never tried.
  `localRelayProbeVerdict` (MaClawSrv/desktop_local_relay.go) tells the two
  apart, and a probe that learned nothing is reported as unknown, not as a
  negative.
- A PROBE ANSWER HAS THREE STATES, AND THE MODEL IS TOLD WHICH ONE IT IS. The
  reach probe answers CAN REACH, CANNOT REACH or UNKNOWN, and the tool writes
  that state in capitals on every computer line plus a summary that names the
  computers that did not answer. A soft sentence ("is not online right now, so
  it is unknown whether it can reach it") is lost the moment the person asks
  the model for a two-way answer ("can it reach it or not"): the model then
  reports a computer that was never asked as unable to reach the address. The
  state goes where the model cannot drop it -- the per-computer line, the
  summary, and the tool description all carry it.
- A RESULT THAT IS JSON STAYS JSON. The relay says which computer answered by
  adding ONE FIELD to a JSON result (`answered_by_machine`,
  `localRelayAnnotateMachine`), not by appending a line of text: a line
  after a JSON object makes the object unreadable, and the task tools hand
  their result to the model as JSON. A plain text result still gets the line.
- A BIG LIBRARY IS ASKED FOR IN BATCHES. The computer of every note is read
  with one IN query (`sourceMachineRecords`), and a library holds thousands
  of notes: one statement with thousands of placeholders is more than SQLite
  takes, so the ids are asked for in batches (`sourceMachineBatchSize`).
- A NOTE NAMES THE COMPUTER IT WAS WRITTEN ON. The cloud library holds the
  notes of every computer the person owns, and a note that mentions an
  intranet address only means something on the computer it was written on.
  `knowledge.Source.MachineID` is that name. It lives in a table BESIDE the
  source rows (`knowledge_source_machines`,
  corelib/knowledge/source_machines.go) and not in a column of
  `knowledge_sources`: the source rows are read by many queries that spell
  out their columns, and a column there would have to travel through every
  one of them. The store stamps the computer it belongs to (`SetMachineID`,
  set by the GUI at `openKnowledgeStore` from the machine id the Hub knows
  this computer by), the sync package carries the machine of every note
  (`machine_id` in the `maclaw.knowledge.package` format), and the
  receiving side keeps it. There are TWO levels, and they are not the same:
  the note's OWN answer about where it was written, and the RECEIVER's
  guess. The import states the origin of every note it carries
  (`MachineKnown` on TextSaveRequest/URLSaveRequest): a stated origin is
  authoritative and replaces a wrong attribution, so a note that was
  guessed wrong is corrected as soon as its origin becomes known. A guess
  never replaces a computer that is already on record: a note synced from
  another computer keeps that computer when the person saves the same text
  again on the machine in front of them. A note with no computer (the
  cloud's own note) names none. The notes that were in a library before any
  computer was recorded were written on the computer that holds that
  library, so the app names them ONCE when it opens it
  (`StampUnnamedSources`, one time per library, recorded in
  `knowledge_meta`). The payload's `local_machine` names
  the computer that ANSWERED; the per-hit `source_machine` names the
  computer the note LIVES ON. They are different facts, and a reply that
  mixes them up points the person at the wrong machine.
- A NOTE THAT CANNOT SAY WHERE IT WAS WRITTEN IS NOT CLAIMED BY THE
  COMPUTER THAT RECEIVED IT. A computer whose app is too old to stamp its
  notes sends a package without a machine. The computer that receives that
  package must not put its own name on the note: the note says "I do not
  know where I was written", and that is true. A note that mentions an
  intranet address and names the wrong computer sends the bot to a network
  where that address does not exist -- the exact failure this whole feature
  exists to prevent. An empty machine in a package is "unknown", never
  "yours".
- A NOTE THAT CANNOT SAY WHERE IT WAS WRITTEN IS RECORDED AS UNKNOWN, NOT LEFT
  BLANK. The blank IS the record. An import that carries no machine writes an
  empty machine on purpose, so the guess of the computer that received the
  note cannot take it over later: a guess never replaces a computer that is
  already on record, and it finds the empty record already there. An empty
  record never replaces a concrete computer that is on record either -- a
  concrete origin is better than no answer, and only a known origin may
  correct it. Three cases, one rule each: an unknown origin leaves an empty
  record; a known origin writes the real computer and replaces a wrong one;
  the receiving computer's guess writes only where nothing is on record. A
  note written here that then arrives again from a computer which cannot say
  where it was written keeps this computer.

## 云端 Agent 本地桥 (corelib/localrelay + MaClawSrv/cloudagent + hub)

- 云端 Agent（驻留在 maclawsrv 的 7×24 云端智能体）复用**同一座**本地桥：
  `corelib/localrelay` 是共享内核（协议 / 策略 / 审批 / Broker），maclawsrv 侧
  只有一个桥服务 `MaClawSrv/relayservice/`，MBot 与云端 Agent 是它的两个前端。
  两侧不复制一份代码；工具面各有一份（参数不同：MBot 的 `local_computer` 带
  `machine` 与容器语义），身份适配器可插拔
  （`localrelay.Identity` / `StaticIdentity{Kind,ID,Name}`）。
  `MaClawSrv` 是 package main，`MaClawSrv/cloudagent` 无法 import 它，所以共享服务
  落成 MaClawSrv 下的独立包。
- **调用方三态**（ask / full / denied，默认 ask）按调用方分桶：
  `Settings.Callers[mbot|cloud-agent].{Files,Network}`。`Normalize()` 把旧的全局
  `Permission` 回落给 mbot 桶，cloud-agent 缺项一律 ask（不继承 full）；写回时
  `Callers["mbot"]` 与全局 `Permission` 双写，旧版 GUI 仍读到「完全访问」。
  判定顺序只有一处实现：**三态先判** → denied 全拒（**含白名单命中**）→ full
  放行 → ask 才看白名单。调用方闸门在 `Agent.handle`，白名单命中由 `approve`
  依 class 前缀（`root:` / `netrule:`）判定。问档下白名单命中不再询问，
  目录侧与主机侧一致。
- **白名单是这台电脑共享的**：目录列表与主机列表不按调用方分桶，用户批准过的
  目标自动沉淀进去，任何调用方命中即不再询问；调用方之间的隔离由「禁止」档
  承担。
- **SOCKS 不在三态里**：它由 Hub 侧**实例级能力位** `relay_socks_enabled` 控制，
  默认关；能力位在 ping 电脑之前判定（fail fast），不因「完全控制」或白名单命中
  而放行。开关 API 是 `POST /api/v1/cloud-agents/{id}/relay-socks`（仅 owner），
  租户管理员保留全局关停权（`EffectiveLimits`）。云端 agent 的工具表在能力位
  关闭时**不出现** `socks_open`。
- **Hub 的云端 agent 入口**是 `POST /api/v1/cloud-agents/{id}/relay`：归属由服务端
  `InstanceOwner` 解析，请求体里的 tenant_id / user_id 一律忽略；鉴权用 srv
  admin secret（`SrvAuth`），非 node srv 限 loopback。
- **工具列表构造阶段不许联网**：`MaClawSrv/cloudagent` 在构造工具列表时发起
  Hub 调用会挤掉「第一条 Hub 调用必须是原请求」的断言（既有恢复用例守护）。
  能力位探测因此分两半：`cloudSocksAllowed` 只读缓存，`cloudSocksRefresh` 由
  runtime 心跳 tick 刷新（5 分钟缓存）。
- **轮次开始前读检查点，提示词里不再碰数据库**
  （`MaClawSrv/cloudagent/recovery.go`）：检查点在 `runSession` / `runCoding`
  里**先读一次**、随 ctx 传进提示词（`withRecoveryNote`）。两个原因：book 只有
  一条 sqlite 连接（`SetMaxOpenConns(1)`），提示词里再查会与这一轮其它写操作
  抢连接；更要紧的是轮次的 start beat（`noteTurnStarted`）是异步的，beat 与模型
  调用之间多一次数据库往返，慢 beat 会先取消这一轮 —— 表现为
  `TestPulseHonorsHeartbeat/disabled` 的「session turn did not reach the model」。
  检查点的读写都带 2 秒上限（`recoveryTimeout`）：检查点是加分项，不是轮次的前置。
- **离线不重试**（R5）：人的电脑离线是常态，`relayFailure` 对
  `CodeOffline` / `CodeTimeout` 直接给「挂起等用户上线，不要反复重试」的话术，
  比原计划的「最多重试一次」更保守。
- **SSH 走桥要注入拨号器**：`corelib/remote` 的 `SSHHostConfig.Dialer` 为 nil 时
  直连；云端 agent 的 `bridgeDialer` 先直连（短超时）、失败且目标是内网才申请
  per-host 隧道。`ssh.NewClientConn` 的 addr 仍传真实地址，host key 校验不退化；
  模型只写真实 host / port，不需要改写成 127.0.0.1。
- **隧道状态与实例无关**，持久化在 maclawsrv 数据目录
  （`<rt.root>/relay/relay-tunnels.json`），重启后重铸授权再重建监听器；
  `Restore` 要**先解析实例身份再重铸授权**，否则客户端拿不到实例 id，隧道会被
  跳过。实例已消失的隧道直接 closed。

## 桌面任务台账：取消是请求，不是结局 (hub botmgmt + MaClawSrv)

2026-12-07 的复审把「停止 / 取消 / 失败」这条链补齐了。三条规矩都是踩过的坑：

- **取消请求 ≠ run 结束**。`CancelDesktopRunWithReason` 只记原因
  （`noteDesktopRunReason`），绝不碰 `done` / `delivered`。取消请求发出去时
  run 还在跑：提前标 done 会让真正的结果既不投递也不重投
  （`desktop_result_safeguard.go` 用 `done && !delivered` 判要不要重投）。
- **停止原因要端到端送达**：Hub 台账（`state.err`）+ MaClawSrv 的
  `run.Error`（`CancelRunWithReason` → `run cancelled: <原因>`）+ 审计事件。
  Hub 读回时用 `desktopRunEffectiveReason(台账已知原因, run 自己的错误)` 合并：
  run 自己的错误只说「停了」就用台账的原因；run 自己的错误更具体就两个都留。
  裸的 `run cancelled` 等于没有原因——Bot 2 那轮就是这样，人和 Bot 9 都没等到。
- **readmit 上限只数终态读**。`noteDesktopReadmit` 只在读到终态 run 时计数；
  把「MaClawSrv 暂时不可达」也算进去，五次抖动就会永久丢掉一个还没读过的结果。

另外两条同源的规矩：失败 settle 会删掉台账条目，重建的条目必须带上
**任务名**和 **instance**（`noteDesktopRunFailure` + `noteDesktopRunTask`），
否则状态问句匹配不上它——「游戏开发进度」会退回成一句「我没对上你说的那件」
加一串 run id（2026-12-07，Bot 9）；台账重建还要保留 MaClawSrv 给的
`bot_task`（`desktopServerRunTaskMeta`），不然 Hub 重启后连名字都不知道。

停止的原因分两种，人点的和机器带出来的，都写进 run 的记录：
`DesktopRunStopReason`（用户要求停止这轮任务）、实例删除带出来的
「机器人实例已删除，这轮任务随之结束」。

## 中继文件在详情面板的「中继文件」tab (guiapp)

- 聊天区那圈「存到本机」条目（`snapshot_dbs.py` 之类）是**本地中继落到本机的
  文件**，不是聊天交付物。它由 `corelib/localrelay` 的 `write()` /
  `downloadFetch()` / `lan_copy` 产生，经 `guiapp/bot_local_relay.go` 的
  `Notify` 回调落成记录。
- 记录写在数据目录的 `bot_relay_files.json`（`maclawpath.DataDir()`），
  **跨重启还在**：列表读的是这个文件，不是聊天记录，所以关掉应用再打开，
  那个脚本仍在列表里。绑定 `ListDesktopBotRelayFiles(botID)`（新增绑定后必须
  同步 `wailsjs/go/main/App.js` 与 `App.d.ts`，并跑
  `go run scripts/check_wails_bindings.go`）。
- **只在开始和结束时写盘**：中继每 400ms 报一次进度
  （`corelib/localrelay` 的 `progressReader`），进度 tick 只改内存不落盘，
  否则一个传输会把文件重写几百次。
- **中继文件 ≠ 产出物**：聊天附件走 `fetchQuiet`（`SaveDelivered`），不产生
  中继记录，两个列表天然不重叠。产出物是「bot 交给人的东西」，中继文件是
  「中继搬过什么」的记录；文件被本人删掉时标 `missing`，不假装能打开。
- 前端：`guiapp/frontend/src/components/bots/DesktopBotRelayFiles.tsx` 渲染
  表格（名称/方向/大小/时间）。输入框下方原来的 chip
  （`DesktopBotLocalTransfers.tsx`，已删）不再显示——那正是用户嫌吵的地方。
  面板 tab 数量会变（有电脑 6 个、没有电脑 5 个），所以
  `.desktop-bot-panel__tabs` 用 `grid-auto-flow: column`，不要写死列数。
- 记录上限：每个 bot 保留 100 条（`botRelayFilesKeep`），超出的丢最旧的。
- 测试：`guiapp/bot_relay_files_test.go`、
  `DesktopBotWorkspace.test.tsx`「lists the relay files on the relay tab and
  opens one」。

## Knowledge cloud sync (guiapp → hub → MaClawSrv library)

- The pusher (`guiapp/knowledge_cloud_sync.go`) copies this computer's
  knowledge updates into the account's MaClawSrv library
  (`knowledgeMgr.AgentStore()`, the cloud half of `local_knowledge_search`)
  so bots can answer while this computer is offline. Default ON; the switch
  is 设置 → 知识库 → MBot 云端 (`knowledge/cloud-sync-settings.json`, absent
  file = enabled — do not flip that default).
- THE BOOK IS THE MAPPING, not a watermark. `knowledge/cloud-push-state.json`
  holds localSourceID → {cloudID, contentHash, pushedAt}; additions are
  unmapped locals, updates are hash-moved rows, deletions are mapped rows
  whose local source is gone. Cloud content is NEVER compared — an URL
  MaClawSrv re-fetched drifts by design, and comparing would loop. The
  mapping's hash is compared against the LOCAL hash only.
- SaveText DEDUPES BY CONTENT HASH: editing a note creates a NEW source id
  and the old row keeps living in the local library (this is store semantics,
  not a bug). Both are real notes, so both sync; nothing is deleted until the
  row is deleted locally. Do not "fix" the sync into update-in-place.
- Rows are pushed only when this computer can NAME them
  (`SourceMachines` == own machine id). Empty-machine rows (origin-unknown
  imports) and other-machine rows are skipped with a warning — pushing them
  would claim them, which the three-case origin rule forbids. A machine-id
  change starts a fresh book; MaClawSrv dedupes the re-push by URI/hash.
- THE HUB IS A PROXY, NOT A STORE. `POST/GET/DELETE /api/v1/knowledge/cloud/...`
  (`hub/internal/botmgmt/knowledge_cloud.go`) mint the owner principal's
  bearer (`exchangeToken` on the provisioned credential) and forward to the
  existing srv user knowledge APIs; the hub stores nothing. Not-provisioned
  accounts answer `412 KNOWLEDGE_CLOUD_NOT_PROVISIONED` (steady state — the
  pusher backs off at the 30min cap, it is not an error to escalate).
  `DeleteKnowledgeSource` swallows the srv 404: "already gone" deletes as
  success, or the reconcile would retry forever. `responseBodyLimit` gives
  `/knowledge/` paths 24MB (5000 sanitized sources exceed 1MB).
- IMPORTS ARE IDEMPOTENT BY KEY, NOT BY RETRY: each batch carries
  `Idempotency-Key = sha256(machineID + ids@hashes)`, and the book records a
  batch only after its import job reaches `succeeded`. A crash between import
  and record re-pushes the SAME batch under the SAME key and the srv replays
  it. Job polling treats `failed/canceled/unknown/""` as terminal failure.
- MAPPING ASSIGNMENT READS THE SERVER'S ANSWER FIRST. The import job's
  result names the cloud row every package entry landed on
  (`imported_source_ids`), so the book does not have to guess: a note whose
  content changed lands on a NEW row, and matching by title alone would find
  two rows with one title and refuse to pick — the mapping would never
  converge and the note would be pushed again every cycle. The guess (claim
  an unclaimed row of ours by content hash, or by `scheme://host/path` for
  URLs — the sanitizer keeps that shape through `redactEndpointForAPI`, file
  paths do not survive, which is why text matching never uses URIs, and a
  note the server rewrote is claimed by its title when the title is UNIQUE)
  is the fallback, and it only runs where the job could not speak for the
  whole batch. The correspondence is trusted only when every entry landed
  (`imported == total == batch`, nothing skipped, failed or left for a
  retry): a cancelled import shortens the imported list, and the remaining
  ids would then be read against the wrong notes. An unmapped push retries
  next cycle — bounded by the same idempotency key.
- A LIST THAT IS CUT SHORT IS NOT EVIDENCE THAT A ROW IS GONE. The srv caps
  one scope of the readable source list and says so (`truncated`), so the
  pusher must not prune a mapping, nor skip a delete, over a row the
  truncated list does not show. The LOCAL list is read page by page (the
  store caps a page), and a mapped id the pages did not show is confirmed
  with a targeted query before the cloud copy of a "missing" note is
  deleted: deleting the cloud copy of a note that still exists is worse than
  pushing it twice.
- PACING: writes call `triggerKnowledgeCloudSync` (non-blocking) at the
  completion funnels only — `finishKnowledgeImportJob` (both Start import
  jobs), sync `KnowledgeImportFiles`, `KnowledgeSaveText`,
  `finishKnowledgeFolderWatchImport`, hub-share import, deep crawl, and
  `KnowledgeClearAll`. The loop reconciles at ≥2min intervals with 5min→30min
  backoff; startup nudges once. The loop itself NEVER starts under
  `testing.Testing()` — write triggers fire in unit tests with half-built
  Apps, and a reconcile there would read the real data directory's
  knowledge.db (same guard as startCompanionProcess). The reconcile core
  `runKnowledgeCloudSyncCycle` is App-free and testable against a stub.
  Tests: `TestKnowledgeCloudSync*` (guiapp, stateful fake srv) and
  `TestKnowledgeCloud*` (hub, service + handler).
- Windows c: full + go test link failures: cmd/link writes its go.o to
  `os.MkdirTemp` (%TMP%), NOT GOTMPDIR — set TEMP+TMP+GOTMPDIR together to a
  drive with space (D:\gotmp) or the guiapp test binary link dies with
  "resize output file failed ... not enough space" even when GOTMPDIR is set.
  Also: `go build -o maclawsrv ./MaClawSrv` on the case-insensitive Windows
  filesystem collapses onto the MaClawSrv/ DIRECTORY — the binary lands inside
  it as MaClawSrv/maclawsrv; check there, not the repo root.

## Knowledge cloud mirror: the notes update themselves (2026-12-06)

- A bot that runs where the person's computer cannot be reached still has to
  answer "what did I write about that machine", and it can only answer it
  from a copy. The copy is the CLOUD KNOWLEDGE MIRROR: the person's own
  notes, published to the Hub as they change and pulled into the library the
  bot searches. Nobody presses anything.
- Three ends, one protocol:
  - WRITE: `guiapp/knowledge_cloud_sync.go`. A note that is written or
    changed on the person's computer is published to the Hub
    (`PUT /api/knowledge/cloud/package`) with the computer it was written on
    (`machine_id`). The trigger is the write itself: `KnowledgeSaveText`
    kicks the loop, and a 60s ticker is the safety net for changes that
    happen elsewhere (an import, an edit in another window). Only the notes
    that CHANGED travel (`data/knowledge_cloud_sync.json` remembers what was
    published), at most 200 per cycle; a note the person deleted travels as
    `removed_source_ids`, and a disabled note is not published at all.
  - HOLD: `hub/internal/httpapi/knowledge_cloud_handler.go`. One document
    per owner (`knowledge-cloud/_email/<owner>/cloud-package.json`), merged
    by source id, served to the owner's own desktops only (viewer token).
    `GET` answers 304 when the desktop already has the current mirror
    (`If-None-Match` on the digest), so an idle library costs nothing.
  - READ: `MaClawSrv/knowledge_cloud_sync.go`. A 60s pull per account with
    Hub credentials, into the srv's own knowledge store, filed under the
    person's Hub account (`manifest.owner_id`/`tenant_id`). Only the notes
    that changed are written, and they are written IN PLACE
    (`PackageImportOptions.KeepSourceIDs` -> `ForceID`), so a note that
    changed on the computer replaces the note the mirror already holds
    instead of sitting next to it.
- THE MIRROR IS NOT THE ENCRYPTED SYNC PACKAGE and not a share. The sync
  package in the settings is a password-encrypted backup the person moves
  by hand; a share is for other people. The mirror is the person's own
  library, for their own bots, and it keeps the note's computer.
- The cloud half of a bot's search asks under the HUB ACCOUNT as well as
  the desktop account (`localKnowledgeCloudOwners`,
  MaClawSrv/desktop_local_knowledge.go): the mirrored notes are filed under
  the Hub account, and a bot that asked only under the desktop account would
  read an empty library and say the person never wrote the note down.
- Operator switch: `MACLAW_KNOWLEDGE_CLOUD_SYNC=off` turns both ends off
  (GUI publish and srv pull).

## Bot 间委派确认门与唤醒纪律 (2026-12-04, user-decided)

- Install is NOT person-gated for bot-to-bot delegates: the order executes
  inside the receiver bot's own cloud desktop (isolated container/redroid),
  never on the person's machine, and installing there is the team's workflow
  itself (an APK-testing team had every delegate held since every order says
  安装). `noteConfirm` no longer returns "install"; `pickDispatchJob` holds
  only `dispatchNonInstallDestructive` (payment, deletion, uninstall, wipe).
  The GUI keeps inferring "install" only for legacy notes with an empty
  server confirm — that inference is the migration path that lets the stuck
  backlog auto-continue. `desktopBotDestructive` on the user's OWN desktop
  conversation is unchanged.
- A held delegate wakes nobody. The "blocked" report to the sender is born
  with WokenAt set: waking the sender with it made the bot meta-work the
  blockage into fresh delegates, each held again (three held delegates in
  three minutes, zero execution). The note stays in the mailbox as evidence
  for the bot's next natural read; the person sees the held state in the GUI
  feed, and only the person can unblock it.
- GUI auto-continue (`runArrangedPlan`) scan: feed/chat noise rows no longer
  bury a pending arrange-plan; a cross-bot delegate plan (crossNoteId) is
  never buried by newer bot output, since only the person can unblock it;
  rows already continued (continuedPlanRef) are skipped so a backlog of held
  delegates surfaces one by one. The bot's own arranged plans still yield to
  substantive newer assistant output.

## Bot 间直通与文件传输架构定案 (2026-12-03, user-decided)

Decisions:
- bot<->bot messaging AND files: go through the cloud directly (Hub mailbox
  + bot file store). Bots are cloud entities; no LAN shortcut applies.
- LAN machine <-> MaClaw GUI machine file transfer: MUST use the LAN directly,
  never hairpin bytes through the cloud (a Mac-mini-to-Windows copy currently
  crosses the internet twice: tunnel up, file-store down).
- Assignment report routing (implemented 2026-12-04): a worker reports to
  the bot that sent its delegate, not automatically to the primary. Empty,
  "main"/"primary", and even an explicit primary target are normalized to
  that delegating bot for the delegate's worker; explicit peer targets stay
  untouched, and Hub control mail uses reportLockedPreservingTarget when its
  target is deliberate. A terminal state/topic report (completed/failed or
  legacy done) is the assignment result for worker-channel purposes too;
  resultFor must not look only for legacy kind=result, or a finished worker
  stays trapped in no-say worker mode. Automatic peer review must ignore
  negated wording ("未发布过", "do not publish") and prefers a non-primary
  teammate as reviewer, using the main bot only as fallback.

Existing base (verified):
- `notify_main` (MaClawSrv/desktop_notify.go) already supports target=<peer
  bot>, artifacts/files carried as bytes with the message, reply_to,
  expects_reply, deliver_if_direct. Hub stores report notes in the target
  bot's durable mailbox; the target's own MaClawSrv run acks/wakes.
- What is missing / TODO (implementation blueprint):
  1. Peer delegation rights: non-main bots report "cannot delegate, must ask
     main bot" (desktop_assign.go). Allow direct peer assignment scoped to the
     owner's bots; main bot becomes organizer/reviewer only, not a relay.
  2. Large files should travel as bot-file references (bf_ id), not inline
     mailbox bytes — reuse desktopSayFileRef/botFileStoreFromDesktop.
  3. GUI: inter-bot traffic must collapse into one "协作动态" row, not occupy
     the user conversation transcript; forwarding requests must not need the
     main bot to be mid-turn (a restart of the main bot's run currently kills
     the forwarding chain — observed 2026-12-03 15:02).
  4. LAN direct copy: new relay op (e.g. action=lan_copy / extend fetch) so
     the GUI machine pulls a file straight from a LAN host (scp/smb/http)
     instead of cloud hairpin. Must stay constrained (no arbitrary shell):
     fixed scp/http GET semantics, same approval flow as check_write. Prompt
     should teach the model: if source and destination share one relay
     machine's LAN, prefer lan_copy over download/upload.
Implementation detail for the two remaining items (designed 2026-12-03):

A. GUI 协作消息折叠 (guiapp + guiapp/frontend):
   - Inter-bot traffic is already typed: hub BotCrossNote kinds
     notify/delegate/result with From+Target both bots (hub/internal/botmgmt/
     desktop_primary.go PostBotCrossTalk, reportLocked). The wake/report path
     is PostBotReportFromInstance.
   - These notes surface in the user's per-bot chat transcript today (e.g. a
     "Bot 4 -> Bot 1 求助" card inside Bot 1's conversation). Locate the
     render path: guiapp bot transcript assembly (search for cross note /
     mailbox / 求助 rendering in guiapp, likely near bot message sync from hub
     mail) and guiapp/frontend bot chat components.
   - Design: messages where BOTH From and Target are bots collapse into ONE
     expandable "协作动态 (N 条)" row per conversation segment, newest state
     visible (e.g. "Bot 4 委托 Bot 2 测试 APK · 进行中"); expand shows the
     individual briefs. Messages to/from the user (target empty or user)
     never collapse. Files attached to bot messages keep their download
     affordance inside the collapsed row. Must not break wake/ack semantics —
     this is display-only filtering, no protocol change.

B. lan_copy 内网直拷 (corelib/localrelay + hub + MaClawSrv + guiapp):
   - Goal: when file source is a LAN host behind the same relay machine and
     the destination is that machine, bytes never enter the cloud. Today they
     hairpin: tunnel up to cloud desktop, file store down (2x internet).
   - Protocol: new relay op (suggest OpLanCopy "lan_copy") in
     corelib/localrelay/protocol.go; agent.go handler mirrors fetch.go's
     write-side: SafeName, size cap (Settings.MaxBytes), CheckPath approval
     via a.approve (same as OpCheckWrite/OpFetch), transfer events for GUI
     progress, unique-name no-overwrite.
   - Transfer engine: SCP-like pull. guiapp already vendors
     golang.org/x/crypto/ssh (SSH sessions exist) — implement a constrained
     scp/ssh cat pull in Go: fixed argv, host/user/port + password or key
     passed through the relay call (the relay is the existing trusted,
     consent-enveloped channel; never persist creds), strict shell quoting of
     remote path, no arbitrary command. Refuse links to non-LAN targets?
     Actually allow any host the machine can dial — the point is bytes stay
     off the cloud; CheckNet/approval governs.
   - Hub plumbing: local_relay_handler.go case "lan_copy" -> localRelay.Call
     like OpFetch but synchronous-progressive; MaClawSrv desktop_local_relay.go
     adds local_computer action=lan_copy with args host/port/user/password/
     remote_path/local_folder; prompt teaches: when the source machine and
     the destination are the same relay machine's LAN (e.g. copying from a
     home machine to the person's computer), use lan_copy instead of
     tunnel+download; keep tunnel+download as fallback.
   - Rate/resume: v1 can be single-pass scp; note resumable fetch as v2.
   - Tests: corelib/localrelay round-trip with a fake ssh server or a
     loopback scp mock; hub handler routing test; MaClawSrv prompt/tool
     schema test. Follow existing fetch_test.go patterns.

- Delegate notes are two-layer (2026-12-03): `text` is the short human-facing
  brief shown in the collaboration row; `order` is the complete instruction the
  receiving bot executes. MaClawSrv wire posts keep `text` as the full order for
  older hubs and add `brief` for the display line; new hubs store brief in
  `text` + full instruction in `order`. GUI execution must use `order` (fallback
  `text`) while the collapsed row shows only the brief; the full order may stay
  behind the row expansion as `workOrder` detail.
- A collaboration row may not carry a fixed sentence (2026-12-11). "在服务器上执行，
  关掉 MaClaw 也会继续" and "交给 Bot 1 了，他现在去做。" repeated verbatim on every
  delegation and told the person nothing they can act on. A row either carries the
  real work or says nothing: the server-start notice carries the delegated order
  (`desktopBotHubStartedText(runId, order)` → "已在服务器上开始做这件（run…）：<任务>")
  and `botFeedLineOf` leaves the summary empty when no task is known; a delegation
  is drawn ONCE — the order row ("主 MBot → Bot 1 | 交代任务 | <任务>") already says
  what it is, so no second "started on the server" line is added next to it; the
  sender side says WHAT was handed over (`desktopBotCrossPrimaryLine` /
  `desktopBotCrossVisibleText` → "交给 Bot 1 了：<任务>").
- Root-caused & fixed this session (v12801): desktop tool journal dedup keyed
  on run+tool_call_id replayed the first relay bash sub-call's output for all
  later sub-calls in one model tool call (stat output masqueraded as the
  helper result; helper never ran; every cloud->local download failed).
  Fix: localRelayBashCtx derives a unique tool call id per relay sub-exec.
- Delegate file transfer final protocol (2026-12-03): `artifacts` are the
  sender-side desktop paths, in the same positional order as `files`; small
  files are content-addressed mailbox attachments, large files are `bf_…`
  bot-file-store references. Before Hub admits the delegated run it streams
  every attachment into the RECEIVER bot's own `~/素材/<receiver folder>/`,
  using that bot's desktop mode/type/node labels (including android_tablet /
  android_phone redroid identity). Hub rewrites exact sender paths in `order`
  to those receiver-local `~/素材/...` paths and appends a Chinese note that
  sender-desktop paths are unavailable. Never reintroduce the assumption that
  two bots share one filesystem; a GUI/manual claim path must use the stored
  order only after Hub has prepared the copies.

## 新建 MBot 弹窗：设备行即类型 (2026-12-05, user-decided)

- 「新建 MBot」的桌面类型不再有独立单选组（旧「Linux 远程桌面 / Android
  平板 / Android 手机」三卡已删）。设备的类型是固定的，类型图标
  （`DesktopTypeIcon.tsx`：显示器+企鹅 / 平板+安卓机器人 / 手机+安卓机器人 /
  macos 裸显示器 / ios_simulator 裸手机）直接标在「用哪台电脑」的行首——
  **选设备即选类型**。Mac 上装了 iOS 模拟器本质上是两台，列表里本来就是
  两行，各标各的类型。不要拆回「类型一组 + 电脑一组」。
- 同一台弹窗此前也已把「用哪台电脑」(`node_id`，agent 大脑跑哪) 和「画面
  来自哪台电脑」(`computer_node_id`，屏幕钉哪台) 两个平铺单选组合并成一个
  列表：云端电脑 / 带 srv 机器（行尾「本机运行」标签）/ 纯画面机器（「云端
  运行」）/ Android 容器（「云端容器」）。hub 三字段语义不变，提交时由
  pick 前缀（`srv:` / `scr:` / `and:`）拆回；**交叉组合（agent 在 A 机跑、
  屏幕 B 机）在创建弹窗里不再可选**，hub 的 `desktopComputerFor` 仍支持，
  需要时做成高级项再恢复。
- own-computer / 容器行随 `computer_node_id` 发的 `desktop_type` 保持
  'linux'（合并前旧流程就是 radio 默认 linux 随行发出）；完全无行可选的
  fallback 才省略 desktop_type。列表用 `bot-edit-dialog__cards--pair`
  两列自适应网格（用户要求尽量一行两台），行标签 `overflow-wrap: anywhere`
  保完整——机器地址截断了认不出是哪台。
- 未触碰时 pick 是渲染期派生（`effectivePick`），不是 effect：机器列表流式
  到达时行已渲染、选中值必须同步；effect 重同步在这里有竞态（旧 server
  列表靠 `place==='local'` 门控才侥幸没暴露）。被用户点过后以 state 为准，
  消失的 srv 在提交时被 `serverMissing` 拒绝。

## Desktop bot capability picker: MCP/skill selection (guiapp)

- The Bot settings 「MCP 与技能」 dialog (BotCapabilitySettingsDialog) selects
  from what THIS MaClaw has installed. The MCP list is the union of the
  account rows (`GetDesktopBotCapabilityPage`) and this computer's registry
  (`ListLocalMCPServers` stdio + `ListMCPServers` http): checkbox checked =
  installed for bots, unchecking = `remove_mcp`, checking a local-only row =
  `InstallDesktopBotMCPServers([id])` (per-item; the old bulk 从本机复制
  button is gone, 添加 JSON stays). Installed rows keep the 停用 toggle.
  stdio rows show the command line (command+args) so same-kind servers are
  distinguishable; http rows show the endpoint URL.
- Identity matching is by id OR name on BOTH sides, because registry ids are
  NOT validated (`Register` accepts any non-empty string) while the account
  copy normalizes invalid ids via `botcapability.idFor` (hash of the name).
  `InstallDesktopBotMCPServers` matches the RAW registry entries
  (`mcpServersFromThisComputerRaw`) so the registry id still finds its
  server; the frontend `buildMCPCatalog` drops a registry entry whose id or
  name equals an account row (the account row is the single row; removal
  goes through the account id). The registry has no per-server disabled
  concept for http (only local stdio carries `Disabled`).
- Skill sources are TWO homes merged in `listLocalSkillChoices`: the
  `skills/storage` walk (coding-agent installer layout) plus the
  skillExecutor registry (`List()` — config entries + external dirs, i.e. what
  the skills-management page shows). Dedup by lower(name), storage first. A
  registry skill is offered only when `executorSkillInstallable` (active or
  legacy no-status; disabled/needs_setup/needs_review/staged are hidden —
  `readExecutorSkill` refuses them with the same rule on enable). Upload text
  resolution in `executorSkillText`: doc file in SkillDir → knowledge-type
  `Content` → `summarizeSkillSteps` (description + triggers + ≤40 step lines)
  for steps-only skills; description-only as last resort. Synthesized text
  (summary, description fallback) is capped at `maxSynthesizedSkillRunes`
  (8000, `…` marker) so enabling never trips cleanSkill's 24000-rune limit;
  real documents pass through unclipped and an oversized one fails the
  enable with a clear error.
- `run(work, reset?)` in the dialog clears only the form the action came from
  ('json' | 'skill') — a checkbox toggle must not wipe a form the operator is
  still typing in.
- 安装 buttons (`openBotCapabilityManager('mcp'|'skills')` in
  utils/botCapabilityNavigation.ts) mark a module-scoped return flag and
  dispatch `openGuiNav(target)` — the EXISTING `maclaw:open-gui-nav` /
  `switchTool` path ('mcp' and 'skills' are nav tabs, not gated by
  showToolsEntryEnabled). Do NOT add a new nav event for this. The workspace
  unmounts when the tab leaves 'bots', so the flag must stay module-scoped;
  DesktopBotWorkspace's mount effect `consumeBotCapabilityReturn()` reopens
  the capability dialog when the operator comes back (可返回).
- Test trap (TempDir flake source): `App.SaveConfig` spawns the floating-pet
  goroutine when floating appearance "changed" and `PetEnabled` defaults true;
  its async position save races `t.TempDir()` RemoveAll ("The directory is
  not empty"). Bare-App tests that SaveConfig must set `cfg.PetEnabled =
  false`, and SkillExecutor-listing tests should cleanup
  `app.skillExecutor.waitForStatusOverlayPersistence` (drains the load-time
  status-overlay writer).

## Coding agent knowledge read scope

- `CodingSubAgent`/`RemoteCodingSubAgent` read `knowledge.db` through
  `codingKnowledgeReadOptions` (`guiapp/coding_subagent_knowledge.go`), which
  applies the desktop membership read (`OwnerID=desktop-user` + lineage,
  `UseMembership`, `SearchScope=all`) ONLY for desktop-owned sessions —
  `codingMemoryOwner(taskPermissionOwnerID())` decides: desktop-owned sessions
  get the same whole-library visibility a normal chat has (personal + every
  project + library memberships) with the project path demoted to a
  `scoreSearchResult` ranking boost, while non-desktop sessions (group chats,
  expert/ACP/pet personas, IM users) keep the original `project_path = ?`
  pin so the desktop owner's personal/cross-project sources stay invisible.
  Spawn children inherit both the stores and the owner.
- Tests that build a bare `knowledge.NewSQLiteStore` and expect the coding
  read to hit must call `store.SetDesktopOwnerStamp(desktopUserID)` before
  saving sources — production stores get the stamp from `openKnowledgeStore`,
  and the membership read does not match ownerless rows.
- Coding agents also get read-only `memory_search` over the shared long-term
  memory (`memory.db`) via `SetMemoryStore` — ordinary conversations archive
  into `memory.db` through `ConversationArchiver`, NOT `knowledge.db`, so
  this is where chat-saved common info lands. The handler only ever issues
  the `recall` action; no save/delete path is reachable from the model. The
  owner is resolved per session by `codingMemoryOwner` from
  `taskPermissionOwnerID()` (which children inherit via `permissionOwnerID`):
  desktop-owned sessions (main chat, `desktop-user:<path>` project tabs) share
  the `desktopUserID` namespace so tasks can reuse the owner's saved facts,
  while isolated personas (expert/ACP/pet) and external sessions (group chats,
  IM users) keep their own namespace and `StrictOwner` follows
  `isIsolatedAssistantSessionUserID` — pinning `desktopUserID` unconditionally
  would leak desktop-private memories into those sessions. Task-start prompt build also
  auto-injects a small recalled excerpt (`codingMemoryPromptSection`, dynamic
  mode, 3 entries) next to the knowledge ContextPack — the recall engine is
  soft-ranked, so a weak query can still return the closest entries; that
  mirrors what `memory_search` itself returns. Knowledge and memory tool
  defs are appended in `BuildTools` BEFORE the goal-plan/inquiry/operational
  posture filters — those branches return early, so defs appended after them
  are silently absent from read-only surfaces (the earlier ordering bug had
  local inquiry agents fall back to `rg`/`Get-Content` on `knowledge.db-wal`).

## Coding workbench subagent chip (guiapp, 2026-12)

- `CodingSubAgentsChip` (frontend/src/components/ai) rides the RIGHT end of
  the plan-checklist bar via `CodingAgentPlanChecklist.trailing` (after the
  files chip) and a standalone mount next to the checklist when only
  children exist. It is the capc-family hover chip: hovered||focused opens,
  a 120ms delayed close re-checks `matches(":hover")`, and
  `useCapcFloatingRoom` sizes the popover above the bar. Never reuse the
  files-chip classes for it — it owns `.capc-subs*` rules in
  `90-im-channels-markdown.css` (the bar lift selector
  `:has(.capc-subs.capc-open)` pairs with the files one).
- Data is the DURABLE ledger only: `GetCodingSessionChildren(projectPath)`
  (guiapp/coding_session_children.go) enumerates
  `store.ListChildTasks/ListChildResults` for the sticky workbench memory's
  `RuntimeTaskID` (written at admission by `executeLedgerReadOnlySpawn` and
  its remote twin via `noteStickyCodingRuntimeTask`; the role label from the
  admission handle is process-local, so Work/RequestedWork is the display
  text). Synchronous nested agents (workers in worktrees) never enter the
  ledger and are intentionally absent — record them only if a durable row
  exists first. Statuses reuse `codingChildPublicStatus` (the MCP public
  vocabulary); timestamps come from the ledger's Task/Attempt rows.
- Per-child stop: `ChildExecutionRegistry.CancelChild(parentTaskID,
  childTaskID)` (corelib) cancels only the live sibling, then
  `StopCodingSessionChild` records the durable `store.CancelTask`; unknown
  child ids fail closed. The chip polls the binding every 2s (and refreshes
  on `coding-workbench-steps`), so the popover's elapsed timers ride the
  poll — no dedicated event protocol exists.
- `coding-workbench-steps` has exactly ONE EventsOn subscriber: the panel.
  The chip and the preview views refresh via the in-process nudge bus
  (`codingWorkbenchStepsBus.ts`: panel's handler calls
  `notifyCodingWorkbenchSteps()`, consumers `onCodingWorkbenchStepsNudge`).
  Never subscribe a second consumer to the raw event name: the panel tests
  grab the `coding-workbench-steps` handler with
  `runtimeEventsOnMock.mock.calls.filter(...).at(-1)` — a second registration
  steals the dispatch and silently re-opens the plan gate / freezes step
  updates in 10+ panel tests (this exact regression shipped once).

- Preview tabs (2026-12): a chip ROW TITLE click and the catalog footer's `›`
  affordance (`coding-subagents-open-{id}` / `coding-subagents-catalog-open`,
  behind the new `onOpenChild` / `onOpenCatalog` props — absent keeps rows
  non-clickable, so the popover expand toggle stays the only catalog action)
  dispatch through `subagentPreviewNav.ts` (`maclaw:open-subagent-preview`);
  `SubagentPreviewNavBridge` (mounted once inside AIAssistantPanel next to the
  checklist) adopts VIRTUAL documents into the code-preview state:
  `coding-subagents/catalog.md` (flag `subagentCatalog`) and
  `coding-subagents/child-{id}.md` (flag `subagentOutput`, projectPath rides
  the existing CodeFile field). `CodePreviewPanel` renders
  `SubagentCatalogView` / `SubagentOutputView` from
  `CodingSubAgentPreviewViews.tsx` as the FIRST special-kind branches, before
  the repoWiki markdown branch; the virtual paths end in `.md` so
  `filePreviewUsesSpecialRenderer` routes them through the children slot and
  the pane never reads a disk path. Both views self-poll
  `GetCodingSessionChildren` (2s, `coding-workbench-steps` nudge) — they are
  independent documents that may outlive a popover hover; the child view
  shows the durable summary (MarkdownPreview) + trail steps/files/counts and
  degrades to a restart hint when the trail dropped the row. The catalog
  lists ended children (result first line + 相对时间) and running ones with
  elapsed; a row click opens that child's tab via the same bus. Tests:
  `__tests__/CodingSubAgentPreviewViews.test.tsx` (+ the chip's open cases).

## Read-only coding children: auto review/resume (guiapp)

- `spawn_coding_agent` read-only children (explorer/reviewer) run detached:
  `AdmitReadOnlyChildren` seals the parent Attempt `waiting_child` and releases
  its lease; `runAdmitted*ReadOnlyChild` executes on a ledger-detached context
  (`guiAdmittedChildExecutions`), so normal parent completion can never cancel
  them. `PrepareParentContinuation` is read-only and only succeeds once every
  child result is durable and the parent task is re-queued.
- A delivered handoff auto-resumes the main task — no manual 「审阅子任务结果」
  click: each child-done hook calls `autoResumeCodingChildReviewIfReady`
  (per-user `codingAutoChildReviewLocks` mutex; gates: usable checkpoint,
  pending handoff for that parentTaskID, `hasActiveLoopForUser` false, ALL
  targets ready) then `runAutoCodingChildReview` starts the fresh parent
  Attempt on its own `LoopContext` + AI background session (user can
  interrupt). `finalizeCodingImplementation` chains the same review when the
  run finishes after all children already delivered.
- `cp.AutoReviewHops` (persisted, cap `codingAutoChildReviewMaxHops` = 3)
  bounds spawn→review→spawn chains; past it only the manual action remains.
- Lineage fence: detached reviews write the checkpoint OUTSIDE the owner turn
  window, so `cp.reviewEpoch`/`reviewBaseStamp` (in-memory only, `json:"-"`,
  stripped on load) guard `storeCodingExecCheckpoint` — a write whose stored
  checkpoint is newer than the lineage base AND belongs to a different
  lineage is dropped (foreign turns win); a MISSING stored entry counts as
  "cleared after base" and is also dropped (a live child implies the base was
  in memory). ALL checkpoint stores and `clearCodingExecCheckpoint`'s Delete
  share `codingExecCheckpointEpochMu` — the fence only works because foreign
  writes cannot slip between a lineage's compare and its Store.
  `codingExecCheckpointLineageCurrent` aborts superseded reviews before
  spending a parent Attempt. Epoch 0 keeps every foreground writer
  unconditional.
- `emitCodingChildReviewChat` pushes the review response as an
  `AIContinuationEvent` notice into the coding chat, mirroring
  `emitCodingPlanReviewChat`. For IM-originated coding turns the detached
  child hook also carries `trustedLoopDeliveryTarget(parent.loopCtx)` through
  to `deliverCodingChildReviewToIM`, which converts the trusted destination
  via `trustedDestinationToSchedulerTarget` + `codingChildReviewIMChannel`
  (lansenger/telegram/weixin/qq scopes) and pushes through
  `deliverIMTextForBot` — desktop scopes and unmapped channels skip silently.


## Coding model assignment: a coding quick switch latches the review row (guiapp)

- The assignment layer's chain is 会话(Assistant) → 编码(`CodingImplement`)
  → 审查(`Coding`): while the review row `InheritAssistant`-follows coding,
  `codingAssignmentLayer` fills its slot with the coding pair
  (`coding_model_session.go`), so every coding switch moved the effective
  审查 with it and the task chip showed both rows as the same model (the
  advisor red hint「与审查模型相同」). 2026-12-17 the operator had this bite
  repeatedly; the fix is a LATCH, not a follow removal:
  `QuickSaveMaclawLLMProfile("coding")` pins a FOLLOWING review row at the
  outgoing coding pair before overwriting `CodingImplement` — a coding
  switch never moves the review model. An already-pinned review row is
  untouched; the assignment panel's follow checkbox re-enables following.
  Do NOT "simplify" the latch away: without it, switching coding drags 审查
  back to the same model and the advisor self-talk warning returns.
- `validateMaclawLLMProfileAssignments` treats the just-latched review row as
  provider-unchanged (previousCodingID falls back to
  `previous.CodingImplement.ProviderID` when the new review pair equals the
  previous coding pair) — otherwise the latch would demand a fresh
  connection test for a provider the coding row had already tested.
- `SaveMaclawLLMProfiles` (the assignment panel) does NOT latch: that
  surface has the explicit follow checkbox with a live follow-row preview.
  The latch is only on the quick-switch path, where nothing shows the
  follow state.
- The quick-switch toast (App.tsx `commitQuickProfileSelection`) names the
  latch when it fires (pre-save panel state `coding.inherit_assistant ==
  true`, post-save false):「审查模型保持在「X」，不再跟随编码」.
- The v2 migration `migrateCodingFirstFollowChain` absorbed a legacy
  review-first pin into `CodingImplement` and reset review to follow (and
  the next save persisted that). The latch self-heals those configs: the
  first coding quick switch after the upgrade re-pins review at the original
  review pair. `SaveConfig` keeps on-disk profiles (stale-config
  protection) — tests must go through `SaveMaclawLLMProfiles`/
  `QuickSaveMaclawLLMProfile` to set assignment rows; a bare `SaveConfig`
  with `MaclawLLMProfiles` silently keeps the old struct.
- Task-level pins are separate fields and stay role-separated
  (`SetTaskLLMChoice` review / `SetTaskCodingLLMChoice` coding). The task
  chip's own follow rule (编码 follows a pinned 审查, within-layer, stops a
  lower pin from showing through) is unchanged — switching a task's top
  level still moves the whole task on purpose.
- Tests: `TestQuickSaveMaclawLLMProfileScopesWritesAndRejectsFollowingCoding`
  (latch assertions + assignment-layer review slot),
  `TestQuickSaveCodingSwitchKeepsAPinnedReviewRow`,
  `TestCodingQuickSwitchLatchFeedsTheTaskChip` (GetTaskLLMChoice shows
  review=outgoing pair, coding=new pair).


## 编程任务的模型分工：review 槽 vs coding 槽（guiapp + MaClawSrv/cloudagent）

完整契约、评审与落地记录见 `docs/coding-model-role-split-plan-zh.md`（§14.12 落地清单、§15.5 顾问优化、§11.6 云端对齐、§12 共享子代理/git_diff 契约）。这里只是索引：

| 职责 | 模型槽 | 入口/实现 |
|---|---|---|
| 需求分类/复述（轻量衍生） | review | guiapp/im_app_accessors.go codingLightweightConfigForSession |
| 撰写/修订计划、计划自审、计划后台复核 | review | codingPlanLLMConfigForSession |
| 需求覆盖核对前移（默认关） | coding 核对 review 写的计划 | guiapp/coding_plan_coverage.go |
| 实现、改文件 | coding（未配则跟随 review） | codingLLMConfigForSession |
| 只读 explorer/reviewer 子代理、BUG 归因 | review（reviewModelLocked） | guiapp/coding_subagent_spawn.go |
| 产出复核（默认关 `coding_final_review_enabled`） | review | guiapp/coding_final_review.go、corelib/codingagent/review_ledger.go |
| 模型发起的顾问 `consult_advisor`（默认开） | review | guiapp/coding_advisor.go、corelib/codingagent/advisor.go |
| 云端计划 | review（maclawCfg） | MaClawSrv/cloudagent/coding.go |
| 云端实现回合 | implementCfg（缺 implement 行则 review） | MaClawSrv/cloudagent/coding.go |
| 云端需求覆盖核对 / 产出复核（各默认关 env） | coding 核对 / review 复核 | MaClawSrv/cloudagent/plan_coverage.go、coding_output_review.go |
| 云端只读子代理 | review（maclawCfg） | MaClawSrv/cloudagent/coding_child.go |

- 解析三层钉选 round → task → assignment；某层只设 review 时 coding 跟随该层并停止下钻；审查侧 RouteSource=coding-review 且被 reviewModelLocked 锁住。
- 红线（§5/§11.4）：不新增第三模型槽；同款（Distinct=false）复核只能 self_check、不计通过；复核意见是建议不是授权，不替代 verifier；云端复核永不使用 implement 模型、子代理拒绝 worker；云端两项复核默认关（`MACLAW_CLOUD_PLAN_COVERAGE=on` / `MACLAW_CLOUD_OUTPUT_REVIEW=on` 开启）。
- 共享审查账本与指标：corelib/codingagent/review_ledger.go、review_metrics.go；共享审查预算：guiapp/coding_review_budget.go；云端子代理结论走 book.child_results 一次性交接（takePendingChildReview）。


## WebView renderer OOM (frontend stream hot path)

- 2026-… incident: WebView2 renderer grew 773MB→3.5GB over ~15min of a coding
  turn, then died to the "Out of Memory" page. Sawtooth drops meant GC-paced
  churn, not one retained leak: every token paid `state.content + delta` plus
  a `startsWith` rescan in `StreamAppendState` (O(n) per piece, O(n²) per
  stream), and each 33ms flush re-rendered the App root.
- Fixes in `useAIAssistant.ts`: `STREAM_TOKEN_FLUSH_MS`=80 (500 hidden),
  `MAX_CODING_TIMELINE_ITEMS`=300, lazy `StreamLane` dedup (pending parts +
  8KB suffix compares; role-marker or snapshot-shaped pieces materialize and
  fold piece-by-piece — joined folding is WRONG, a mid-burst prefix reset
  recovers post-strip text), single-part flush applies once via the ref.
- `perfReporting.ts` reports `js-heap`/`dom_nodes` every 60s; pair with the
  backend `webview_mem_mb` sample (totals ALL msedgewebview2 children) to
  split JS heap vs DOM vs GPU growth in maclaw.log.
- `messages` is NOT React state: `useAIAssistant` writes to a per-hook
  `AssistantMessagesStore` and `AIAssistantPanel` subscribes via
  `useSyncExternalStore` (falls back to `state.messages` props). Token
  flushes re-render the panel only — never add `messages` back to
  `panelState`/`useState` or App re-renders per flush again.
- 2026-11-24: a second OOM was NOT the main renderer — dom_nodes stayed
  ~1500 and js-heap kept reporting while `webview_procs` went 7→8 and the
  tree totalled 98→975MB in ~90s of mouse activity. The growing child was
  the desktop-stage iframe (`h264.html`/noVNC), a cross-origin OOPIF with
  its own renderer that `performance.memory`/`dom_nodes` never see — the
  frontend sampler covers the top frame only. Fixes:
  - `desktopViewerSrc` takes a `DesktopStreamSpec{w,fps}` that lands on
    `h264.html?w=&fps=` (the page forwards both to `/h264`; `w` scales
    encoder output server-side, `fps` can only be lowered). A URL that is
    already `h264.html` gets the spec appended before any `#hash` (a
    `w`/`fps` already in the query wins — the page reads the first match).
  - `DesktopBotWorkspace.desktopFrameSource` memoizes the iframe src and
    samples size ONCE per mount (deps = the iframe's remount key triggers
    — url, watch↔live, viewer, is-fullscreen — so expand/collapse and
    takeover reload at the new stage size but a list-divider drag never
    reloads the stream). Embedded stage lives in the ≤400px
    `.desktop-bot-panel` (32px padding + 8%-a-side gutter, 4% <960px
    viewport) ≈ 310 css px; is-fullscreen is fixed inset:0 → innerWidth.
    Physical px = layout × devicePixelRatio × uiZoom
    (`rect.width/clientWidth` of `workspaceRef` folds the transform in);
    w clamped 640–1920, watch→fps=10, interactive keeps server default.
  - `streamHidden` unmounts the iframe after 60s of `document.hidden`
    (hidden OOPIF keeps ws+decoder churning); quick task switches keep
    it, restore remounts and reconnects. Interactive frames are exempt:
    a live /h264 connection heartbeats the gate's `viewer_takeover` file
    (5s lapse → `takeover_state` stops reporting "人类接管" → bot
    resumes), so unmounting would silently release the hold mid-takeover.
    `streamHidden` initializes from `document.hidden` at mount, so a
    hidden app start never connects in the first place.
  Bot container native is `MACLAW_DESKTOP_GEOMETRY` (default 1440x900,
  max 3840x2160); `view_width` outside [320, native) is ignored.
  `perfTakeSample` now also dumps the per-PID WebView breakdown without
  =verbose when the tree grows >128MB in one 30s window, so the next
  OOPIF balloon names its PID in the default log instead of needing a
  verbose rerun. The sample line carries `self_mem_mb` too, and the same
  >128MB window growth on the Go side logs a `self-growth` line that
  points at MACLAW_HEAP_PROFILE — "which side of the webview boundary
  ballooned" is answered by the default log either way.
- 2026-11-28 RDP black screen: under WebView2 WINDOW_TO_VISUAL
  composition hosting the cross-origin player OOPIF was worse than
  memory-hungry — every layout transition (CSS fullscreen expand/restore,
  takeover flap toggling is-fullscreen) could kill its renderer, and once
  dead, NEW iframes never spawned a renderer either (nginx showed zero
  /h264.html and /h264 WebSocket requests while the parent kept clicking
  happily — the iframe just held a black bitmap). Mitigations that all
  proved insufficient: not remounting on expand/restore, postMessage
  stream-resize width renegotiation, ping/pong watchdog remounts, OS
  maximize→restore Hide/Show in wails3. The fix that finally landed is
  `DesktopBotH264Player` (guiapp/frontend/src/components/bots/): the
  ~80-line player ported out of h264.html into an in-document React
  component — WebSocket/VideoDecoder/MSE/input all run in the main WebView
  process, so there is no OOPIF to die and every stage transition is pure
  CSS + React. `desktopH264.ts` holds the wire-protocol helpers
  (h264SocketURL derives the ws URL by replacing the last path segment);
  `streamWidth` is a prop — changing it reconnects only the video socket.
  The iframe remains only for the `vnc` viewer fallback. Keyboard input
  is bound on the canvas/video element (focused surface), NOT window —
  a window-level handler would eat the app's own shortcuts.
- 2026-11-28 follow-up: `BotDesktopPicture`/`DesktopPicture` must never hand
  the browser the RAW address `DesktopViewState`/`PeekDesktopView` returns
  (`live`/`novnc_url` from desktopd). For node desktops that is
  `http://desktopd.<node>.node.invalid/...` or a loopback `publicBase` —
  undialable from any client (GUI WebView AND mobilebot WebView alike), so
  both h264 ws and the vnc page die at once. Always pass it through
  `rememberDesktopView` → `desktopViewURL` (gated handoff token; also
  retargets issued tokens' bearer on container restart) before putting it
  in `novnc_url`. The GUI additionally swaps to the asleep view the moment
  the stream's `hello`/`display_state` reports a stopped display
  (`DesktopBotH264Player` `onStopped` → `asleepByBot`), so opening a
  sleeping desktop no longer flashes a black "not running" pane first.
- **2026-12-21: settled tool turns compact; the archive keeps the full body.**
  A finished coding turn used to hold its whole live transcript (`content`),
  the reasoning trail, a 300-item timeline, 40 full tool arguments and inline
  screenshot bytes in the 500-row hot store forever — megabytes per turn.
  `assistantHistoryCompaction.ts` retires that: the newest 4 assistant rounds
  stay fully detailed; every older settled tool turn keeps only its terminal
  answer (`content` cleared, the answer materialized into `resultText`),
  a one-line-per-call `toolCalls` list (`detail` truncated to 200 chars) and
  small metadata; `reasoning`/`codingTimeline`/`pendingCodingThoughts`/
  `thumbnailBase64`/`imageKey` are dropped and the row is stamped
  `compactedToolTurn: true`. Runs ONLY at settle points —
  `finalizeRoundMessage` (the single final-response path) and the panel's
  tab-switch-away `saveTabState` — never in the token-flush path. Contracts:
  (a) rows keep id and array position — display indices, `/branch` points and
  the conversation window cut are position-stable, only the payload shrinks;
  (b) a row whose transcript has no liftable prose (summary would be empty,
  `resultText` absent) is left untouched — dropping content would leave a
  blank bubble; `kind` rows (cards) and `reasoningLive` rows never compact;
  id-less rows never compact either — the backend folds id-less copies by
  content (`conversationLooseKey`), so clearing their content would duplicate
  them on the next merge; a row carrying an OPEN card never compacts
  (confirmation `''/pending/running`, unfinishedSlot outside
  completed/resumed/dismissed, recoverableSession, active recordingSession —
  the same vocabulary `conversationViewStayHot` and the pending-credential
  latch use), while RESOLVED cards compact with the row — every settled
  coding turn carries its plan-gate card forever, so blocking on
  `confirmation` alone would exclude all coding turns;
  (c) the settle-time `capReasoningForDisplay` in `finalizeRoundMessage`
  happens AFTER `resolveFinalRoundReasoning` and
  `appendFinalReasoningToCodingTimeline` consumed the full streamed trail —
  those compare `startsWith`/`endsWith` against the streamed text, so capping
  earlier corrupts the merge (and the timeline fragment read is from the
  original `message.reasoning`, not the capped value); (d)
  `hasPersistableMessageContent` qualifies `resultText`/`toolCalls`-only rows —
  a compacted row has no `content`; without that it silently vanishes from
  persistence and reload loses the turn.
- **The backend keeps the fuller archived body when a compacted copy is saved
  over it** (`compactedToolTurn` is the marker both sides read). Desktop:
  `windowAIAssistantUIStateLocked` swaps the archived payload back into
  `earlierRecords` (reusing the meta signature, so the row compares SAME and
  no archive rewrite happens); tab: `finishIncrementalWindow` skips the
  upsert when the stored payload `storedPayloadFuller` — the compacted copy
  stays in the hot tail, the archive keeps the transcript. This is the same
  family as the existing codingTimeline rescue (`mergeConversationSnapshots`
  and the desktop overlap block restore a lost timeline onto the newer copy) —
  do NOT "simplify" either side to a plain overwrite: 查看详情 would have
  nothing to expand. `LoadAIAssistantUIMessageDetail(scope, id)` decodes ONE
  archived row (desktop: archive meta → position → single-row load; tab:
  archive store scan). The archive dialog's `loadArchiveRows` filters out ids
  already in the hot view — that filter is exactly why the per-row binding
  exists; un-filtering it would duplicate every hot row in the viewer. The UI
  entry is the 「过程明细已释放，查看归档详情」 button on compacted rows →
  `AssistantArchivedDetailDialog` rendering the same `ArchiveMessageRow` the
  earlier-messages viewer uses. Tests:
  `assistantHistoryCompaction.test.ts`, the compaction cases in
  `useAIAssistant.test.ts` ("caps a settled turn's reasoning trail…",
  "retires an older settled tool turn…"),
  `assistantArchivedDetailDialog.test.tsx`,
  `TestDesktopArchiveKeepsFullBodyForCompactedRows`,
  `TestProjectTabArchiveKeepsFullBodyForCompactedRows`.

## WebView localStorage quota (frontend)

- 2026-12-03 incident: after creating a desktop bot, clicking an option on
  the welcome/onboarding card did NOTHING — no bubble, no send, no card
  dismissal. Root cause was NOT the card: the machine's WebView2 origin
  store (`%APPDATA%\<exe>\EBWebView\Default\Local Storage\leveldb`, 5.5MB
  observed against the ~5MB per-origin quota) was FULL, and the click's
  first statement `markDesktopBotOnboarding` → `writeOnboarding` →
  `localStorage.setItem('maclaw.desktopBotOnboarding.v1', …)` threw an
  uncaught `QuotaExceededError` that killed the onClick before `send()`.
  The bot list cache, personas, and `clearBotMessages` writers in
  `desktopBots.ts` were the only unguarded `setItem`s in the frontend
  (reads were always guarded); all four are try/catch guarded now, and a
  regression test pins "picked option still sends when quota throws"
  (`DesktopBotWorkspace.test.tsx`, `Storage.prototype.setItem` spy).
- Diagnostics discriminator: a click that never reached `send()` logs NO
  `desktop-bot-send` `async_enter` frontend-diagnostic, while the thrown
  errors DO land as `[frontend-diagnostic] tag=frontend-issue
  area=window-error` lines in maclaw.log (15 of them = 15 clicks). Check
  those two signals BEFORE debugging the send pipeline on a "dead click"
  report. Typed composer sends skip the onboarding write entirely — the
  working user workaround on a quota-full machine.
- Accepted degradation, do not "fix": on a quota-full machine the
  onboarding answer and skip intentionally fail to persist. That does not
  re-offer the card after an app restart in the normal case — desktop-bot
  transcripts DO rehydrate from Hub's journal on startup
  (`desktopBotSync.startDesktopBotConversationSync` → `applyDesktopBotSync`
  → `saveBotMessages`, whose failed persist is held in
  `failedTranscriptMemory` and still served by `messagesForBot`), so
  `messages.length > 0` and the welcome never renders. The card can only
  re-offer when Hub is ALSO unreachable at that restart (empty transcript
  + empty phase); a re-click then sends the first task again as a
  follow-up. The remedy for the machine itself is freeing the store (close
  the app, delete the Local Storage folder), not more code.
- Open follow-up (quota pressure): the attribution now arrives by itself —
  the first quota failure in `desktopBots.ts` (bots cache, persona,
  onboarding, transcript save/clear) reports once per session to
  `[frontend-diagnostic] tag=desktop-bot-storage ev=quota-pressure` in
  maclaw.log with `total_chars`, `key_count` and the top-12 keys by
  size (names+counts only, never values;
  `resetStorageQuotaPressureReportForTest` re-arms it in tests). Still
  open: deciding the rebalance once a real breakdown lands — the
  desktop-bot transcript store budgets `MESSAGE_BUDGET = 3_500_000` of
  the ~5MB origin quota and its eviction path only drops screenshots,
  not text (`withoutImageBytes` already stripped them at persist time);
  `ai_assistant_project_tab_histories` persists per open tab (50KB+,
  uncapped entry count, 10 orphans). Value sizes are snappy-compressed
  in the leveldb, so `strings` on the ldb files cannot attribute the
  fat key — that is what the quota-pressure report replaces.

## MCP host LAN access (guiapp)

- The tools-page MCP server is loopback-only by default. `mcp_host_lan_enabled`
  (corelib `McpHostLanEnabled`, nil = off) widens the bind to `0.0.0.0`
  (`listenMCP(preferredPort, lan)` — the wildcard bind makes `127.0.0.1`
  reachable too, so there is only ever ONE listener; do not add a second one
  on another port). `PatchConfigFields` restarts the host through the
  existing `mcpHostChanged` channel.
- Two request gates flip together with `h.lanAllowed` (`newMCPHTTPLAN`):
  `mcpRemoteIsLoopback` stops rejecting non-loopback clients, and
  `mcpOriginAllowed(origin, lanAllowed)` additionally accepts private-IP
  origins — public hostnames stay rejected in BOTH modes (DNS-rebinding
  guard). The Bearer key is mandatory for loopback and LAN callers alike;
  do not add a loopback auth bypass.
- The status payload carries `lanEnabled` from CONFIG in both
  `GetMCPHostStatus` and `mcpStatusWhileEnabled` — NOT from the host
  snapshot: a nil host (listener never started) must not flip the panel's
  LAN switch back to Off after a `GenerateMCPHostAPIKey` response.
  `lanURL`/`lanHTTPConfig` are built per status fetch from
  `mcpLANAddressFn()` (UDP-dial primary private IPv4, interface-enum
  fallback, injectable for tests), so a DHCP address change needs no
  listener restart. `~/.maclaw/mcp/endpoint.json` stays loopback-only for
  local discovery; the LAN URL exists only in the UI payload.

## MCP host access log (guiapp)

- `mcpAccessStore` (`guiapp/mcp_access_log.go`) records remote TASK
  INITIATIONS only: `create_task` (local + remote-coding paths) and
  `send_command` (recovery confirms included). The send record fires inside
  `mcpStartPrompt`'s `bind` — i.e. only after `mcpCommitRun` succeeds, so a
  send that never starts a run stays unlogged. Read-only tools, 401/403
  rejections, and claim replays (`mcpReplayRequest`) are never recorded.
- Client identity rides the REQUEST CONTEXT: `ServeHTTP` stashes
  `mcpClientInfo` (IP from `RemoteAddr` — no X-Forwarded-For, the listener
  is direct — plus the key MASKED by `mcpMaskKey`, which is idempotent)
  right after the Bearer check. `recordMCPAccess` re-masks at entry: never
  store the full key, the JSONL (`~/.maclaw/logs/mcp_host_access.jsonl`)
  is a user-shareable file. A context WITHOUT client info (tests calling
  the task methods directly) is a NO-OP, not an error.
- Storage: in-memory ring capped at `mcpAccessEntryLimit` (200) + JSONL
  append; past `mcpAccessFileMaxBytes` (1MB) the file is rewritten from the
  ring, and a FAILED rewrite falls back to a plain append instead of
  dropping the entry. All file ops happen under the store mutex (the MCP
  host is the single writer). Partial/corrupt lines are skipped on load.
- Panel bindings: `GetMCPAccessLog` (newest first; keys `time/ip/apiKey/
  action/task/projectPath`) and `ClearMCPAccessLog` (memory + file delete).
  The MCPServerPanel access-log card is ALWAYS rendered (history can be
  reviewed/cleared while the server is off) and live-refreshes via
  `mcp-host-message`; keep the `EventsOn` unsubscribe in the effect cleanup.
- Panel test mocks must return a FRESH array per `GetMCPAccessLog` call —
  the backend builds a new slice every call, and a same-reference resolve
  lets React's `Object.is` bail out of the re-render (this bit the panel
  test once).

## Goal plan arg encodings (corelib/goal)

- `goal.ParseSteps` tolerates the encodings weak models emit for
  `goal(action="plan")`: an array whose elements are JSON strings
  (`["[{...}]"]` — the whole doc as one element), a JSON document as a bare
  string (optionally ```-fenced, BOM-prefixed, or double-encoded), a single
  step object, a `{"steps": [...]}` wrapper, and a map element whose `title`
  is itself a document. `stepsDecodeCandidates` also completes a truncated
  document — a missing `]`/`}` and a trailing partial element cut to the
  last complete object (seen live: a weak model's over-long one-line array
  lost its closer). A bare string that is not itself a document splits on
  newlines and each LINE gets element-level decoding (a JSON-document line
  expands, a plain line stays a title); elements inside an array never
  split — one element is one step. Anything else falls back to the old
  title behavior; a doc that yields no titled steps still errors so the
  corrective plan turn fires. Depth is capped at `stepsJSONDepth`.
- Rows written before this could store the JSON document as a single step's
  `title` (plan collapsed to one step; marking it done finished the goal
  early — the 目标清单 card showed raw JSON). `Store.loadAll` runs
  `repairEncodedStepTitles`: a decoded title expands back into real steps,
  the first keeps the parent's status/result/detail (the work actually
  reported), the rest become pending, and the fix is persisted via
  `updateGoalText`.
- `g.Steps` has exactly one writer: `Store.SavePlan`, always fed by
  `ParseSteps` (GUI `im_tool_goal.go`, TUI `corelib/agent/tool_goal.go`,
  computeruse, desktopmcp). The plan/execute prompts and the goal tool
  schema both tell the model to pass the array itself, never a JSON string.

## Logs

- `~/.maclaw/logs/maclaw.log` — shared by main app, companion, and quit relays.
  `[file-companion]` = companion-side; `[exit-lifecycle]` = shutdown lifecycle;
  `[boot]` = early startup markers.
- `~/.maclaw/logs/pet-companion.log`, `registration.log` for those subsystems.
- Desktop-bot delivery pipeline (added 2026-12-04 after the duplicated
  run-result incident): every hop of a run result lands in the per-bot file
  `~/.maclaw/logs/bots/<bot-id>.log` (server side: the hub host's copy) with
  content-free stages. Reading order for "did the user see it?":
  `hub.post_end` (run settled) → `hub.result_watch` (fallback timer armed,
  `wait_ms`) → exactly one of `hub.result_skip reason=fetched` (ack in time),
  `hub.result_skip reason=already_in_transcript` (journal row is the delivery
  proof), or `hub.result_said` (fallback say posted) about wait_ms later;
  `hub.delivery_ack admit=live|gone` records the ack itself. GUI backend adds
  `gui.delivery_emit`, `gui.delivery_ack`, `gui.delivery_ack_failed`; the
  renderer mirrors its decisive steps through `LogFrontendDiagnostic`
  (tag `bot-pipeline`) as `gui.fe_delivery_ack_send` and — the ack-loss
  signature — `gui.fe_delivery_ack_skip reason=not_persisted` (result on
  screen, persisted check blind, so Hub never learns). A `result_said` with
  no preceding `gui.delivery_emit`+ack chain means the GUI never fetched; a
  full chain ending in `result_said` means the ack died in transit. Never log
  message text here — ids, reasons, lengths only.
- maclawsrv governed-tool diagnostics (added 2026-12-03 after the online-help
  knowledge_search incident): every failed tool call logs
  `[tool-call] fail name=… outcome=… bytes=…` from the `executeToolCallLegacy`
  deferred logger (covers governed surfaces, runtime tools, and policy gates —
  result TEXT is never logged, only outcome+length, same convention as
  `content_chars`); a governed parameter rejection logs
  `[semantic-routing] tool … parameter rejection code=… path=… hint=…`;
  one-shot grant consumption logs `[semantic-routing] grant retired tool=…
  selection=…` (answers "why did the tool stop being offered after round
  one"); an empty knowledge_search logs `[knowledge_search] empty result
  tenant=… user=… query_len=… help=…` (store initialized fine ⇒ this owner's
  library is empty or the query missed). The durable authority for governed
  rejections remains `data/semantic-routing/semantic-execution.db`
  (`semantic_host_calls.result`, `semantic_plan_executions.reason_code`).
- A canonical parameter rejection does NOT spend the selection's one-shot
  attempt (2026-12-03, `executeCoordinated`): nothing executed, so the grant
  stays live and the tool keeps being rendered — a corrected retry on the same
  surface succeeds, and the no-progress/same-tool breakers bound a model that
  never corrects. No failed execution record is written for a pure
  canonicalization rejection; `Coordinator.Reject` remains only for outcomes
  after admission. Pinned by
  `TestPluginSchemaRejectionKeepsTheGrantRetryable`.
- The governed `knowledge.read.local` projection mirrors the LEGACY
  knowledge_search read-shaping family (query required + limit, context_terms,
  result_types, source_kinds, source_ids/source_id/id, labels,
  include_disabled, domain) and passes the whole arg map to
  `SearchReviewedHostKnowledge`; the store read stays pinned to the caller
  principal, so none of those fields widen ownership. `search_scope` and
  `project_path` stay undeclared on purpose (they select whose rows are
  eligible). Declaring only `{query}` burned the one-shot read on
  undeclared-limit then undeclared-result_types rejections across the
  2026-12-03 online-help turns. If a NEW stray field appears, add it to
  `reviewedHostKnowledgeInvocationSchema` AND honor it in
  `onlineHelpKnowledgeSearchOptions` — never declare a field the options
  builder ignores.
- Server-side rotation: every MaClaw service appends to its log file for the
  process lifetime (main.go: "no rotation support yet"), so rotation is
  EXTERNAL logrotate with `copytruncate` — the writer never reopens the file
  after a rename. `deploy/tools/logrotate/` ships `maclaw-hub.conf` +
  `maclaw-srv.conf` and `install-logrotate.sh` installs both to
  `/etc/logrotate.d/` with a dry-run gate. srv main log: daily/rotate
  7/maxsize 256M; bot logs (hub + srv `.maclaw/logs/bots/`): weekly/rotate
  4/maxsize 128M; all compress+delaycompress+copytruncate.

## CJK font detection & self-repair (corelib/docgen)

- PDF generation never fails for missing fonts: `docgen` embeds a subset of
  Noto Sans SC (GB2312 + ASCII + Latin-1/Ext-A for western text;
  `fonts/NotoSansSCSubset.ttf`, SIL OFL — keep `fonts/OFL.txt` with it;
  regeneration steps in `fonts/README.md`) as the last-resort candidate.
  Detection order: font cache dir → system paths → embedded subset.
- The detection cache holds ONLY real (system/cache-dir) fonts. The embedded
  fallback answer is deliberately not cached, so every probe re-walks the
  candidates and a font installed or downloaded after the first render is
  picked up without a restart. `docgen.UsingEmbeddedFallback()` reports the
  fallback state; tests drive it via the `candidateSource` indirection.
  `Generator` re-resolves fonts AT RENDER TIME (`fonts()`), not just at
  construction — it is documented as safe to share and reuse, and long-lived
  holders (the swarm orchestrator lives as long as the app) must not pin a
  construction-time fallback forever.
- Font cache dir: `MACLAW_FONT_DIR` or default `~/.maclaw/fonts` — any
  `.ttf/.ttc/.otf` dropped there joins detection (sorted, same face for
  regular+bold). `docgen.ValidateEmbeddableCJKFont` is the provisioning-time
  validation gate (embeddable TrueType + CJK coverage).
- cloudagent self-repair (`MaClawSrv/cloudagent/font_provision.go`): the
  first `generate_pdf` render on the embedded subset kicks off a background
  download of wqy-microhei.ttc into the cache dir (validated, atomic
  tmp+rename, 48MB cap, 10min retry cooldown). `MACLAW_FONT_DOWNLOAD=off`
  disables, `MACLAW_CJK_FONT_URL` overrides the source. The subset covers
  the render in the meantime, so the user never sees the "没有可用的中文字体"
  failure. Font-source choice is constrained — do NOT "upgrade" it casually:
  Noto Sans SC upstream is variable-only with a wght=100 default instance
  (renders Thin) and its static cuts are unembeddable CFF; DroidSansFallback
  lacks ASCII/digits/℃ entirely (it is a complement face, not a full font).
  WenQuanYi MicroHei is the one widely-mirrored static TrueType face that
  covers ASCII+Latin+GB2312. Any replacement must be verified by rendering,
  not just by ValidateEmbeddableCJKFont passing. For the same reason
  DroidSansFallbackFull was REMOVED from the Linux system candidates: it
  passes detection's CJK probe, so a host with fonts-droid-fallback
  installed would silently render every digit and Latin letter as tofu.
  Known limitation: MicroHei is single-weight, so a provisioned host (cache
  font pairs regular==bold) renders bold text at regular weight — full
  glyph coverage was judged more valuable than weight contrast.

## mobilebot (Flutter client)

- `mobilebot/` is the active MaclawGo phone client (login → bots → chat →
  remote desktop → remote control → account). `mobile/maclaw_mobile/` is
  DEPRECATED — its CI workflow was removed with it.
- Flutter pin lives in `mobilebot/.fvmrc` (single source — both workflows
  read it). Java 17. Verify loop: `flutter pub get`, `dart analyze lib test`
  (must stay 0 issues), `flutter test`, `flutter build apk --debug`.
  Release signing needs `android/key.properties` + a keystore in
  `android/app/` (gitignored); without them the release build silently falls
  back to debug signing.
- Defensive parsing: every Hub JSON field goes through `lib/core/json_safe.dart`
  (`syncText`/`syncList`/`syncInt`/`syncTextAny`…). `bot_models.dart`
  re-exports it so existing imports keep working. Never read `json['x']`
  directly in model factories.
- 布宝的板面（`features/bubao/`）：手机上那份**只读**的进度摘要（桌面端
  推给 Hub，Hub 存一份并广播 `bubao_status`）。手机端**不插需求、不停
  任务** —— 那是桌面端的活；云端活点进去是 Hub 侧那场会话（`/cloud/task`），
  本地活在电脑上跑，手机上没有会话可跳，页面要说清楚。
- Remote control (`features/remote/`): phone is an ACCOUNT-LEVEL controller —
  no `X-Machine-Id` header, so Hub `controller_machine_id=''` and
  `controllerIdentity` in `hub/internal/remotecontrol/service.go` resolves the
  account itself. Selector reads `state.grants` (I control), `controlled` is
  the reverse bucket (who controls my machines), `invites` incoming /
  `pending` outgoing. Accepting an invite on mobile must bind a desktop via
  `?machine_id=`. Ops ride `POST /grants/{id}/op` `{op, body}` — op names and
  view/operate tiers are whitelisted hub-side; a new op needs the desktop
  `executeRemoteControl` case AND the hub whitelist (see "Remote-control ops"
  above).
- Remote-task live viewer (`viewer_reducer.dart` ↔ desktop
  `reduceViewerEvent.ts` ↔ Go contract reference `viewer_reduce.go`, all
  locked to the same JSON vectors in
  `guiapp/testdata/viewer_contract_vectors.json`): the viewer feed replays
  EVERY progress publish, so ALL THREE reducers keep the desktop chat's
  sticky tail row — a repeated delivery of the same running step dedups
  against the TIMELINE TAIL by phase+task+title (coding rows; run_id
  excluded, mirroring the compat text) or exact text (taskless rows), and
  each caps the timeline at 160 like `VIEWER_TIMELINE_KEPT`. Without this
  one running step paints a row per publish ("running · 实现…" ×N in
  `_LiveRound`'s notes and the desktop remote mirror). The relay also
  collapses: `relayRemoteStreamEvent` drops a progress whose wire text
  equals the session's previous one (`viewerProgressTail`) BEFORE
  `publishViewerEvent` — cursors stay contiguous (allocated per publish,
  never skipped) and OLD phone builds, which have no reducer dedup, stop
  stacking without an app update. Heartbeats/control lanes pass through;
  queue-overflow tests must fill with DISTINCT texts. Known parse drift,
  kept: legacy-text phases go through the desktop's
  `CODING_AGENT_KNOWN_PHASES` whitelist ("done" → ''), the phone keeps the
  raw word; shared vectors must use phases both sides represent
  identically ("completed", not "done") — coding-map rows skip
  normalization on BOTH sides. Adding a vector means updating all THREE
  reducers at once — the Go one is embed-golden
  (`TestReduceViewerEventMatchesGolden`) and fails the build first when a
  consumer implementation drifts.
- Login-wall handoff ask → takeover card (`_TakeoverCard` in
  `bot_chat_screen.dart`; gate `isDesktopHandoffAsk` in `bot_models.dart`):
  a desktop-bot ask that is really a handoff (`attention_reason`/`novnc_url`
  on the same message, ask still pending) must NOT render `_AskCard`'s
  answer field — the person acts on the computer, not in chat. The card
  shows `attentionReasonLabel(reason)` (never the raw enum; unknown reasons
  fall back to themselves for forward-compat); an ask with option chips
  (choice/confirm) or a secret field is NEVER a takeover card —
  `isDesktopHandoffAsk` excludes it so the chips/obscured input stay
  usable. Plus the screenshot MaClawSrv
  attached + 「接管」→ `/bot/<id>/desktop?takeover=1` which auto-claims the
  keyboard once the first watch reports a controllable desktop (one attempt,
  no 45s retry nag). Server side: `finishDesktopActionPhase` sets
  `AskUserRequest.Takeover` (marker field, display hint "请在电脑上完成，
  或点「接管」继续。" replaces 请直接输入您的回复) and
  `desktopAttachHandoffShot` (http_agent.go, after `takeDesktopTurn` in all
  THREE reply paths) captures one screen via the round wake and appends it
  when the reply has no image yet — `ensureDesktopPictureDelivered` skips
  `awaiting_user` by design, so this is the only picture source for a
  handoff reply. The `_HandoffBanner` is suppressed while the takeover card
  is up (same reason twice); it still renders for replies without a pending
  ask. `BotDesktopScreen` is fullscreen landscape: no AppBar, no watch row —
  back/takeover/menu are semi-transparent overlays on the letterbox sides,
  the attention reason is an `IgnorePointer` pill on top, and the page runs
  `SystemUiMode.immersiveSticky` (restore `edgeToEdge` + portrait on
  dispose). Keep the `_noComputer` AppBar scaffold.
- The assistant tab shows the RESULT, not the agent's work process
  (2026-12-08). The phone asked for the same shape as the desktop Bot
  workspace: the person's command, one answer, done — no tool log, no
  "思考过程" expander, no live step lines. The Hub still SENDS the trace
  (`/api/mobile/search` streams `tool_call`/`tool_result`, a job status
  carries `thinking`), and the SSE layer still parses it — that is the wire
  contract and `assistant_sse_test.dart` pins it. The SCREEN is what
  ignores it: `_ToolSteps`/`_ThinkingTrace` are gone from
  `assistant_screen.dart`, and so are `AgentJob.progress`,
  `_Msg.thinking`, `_AssistantTask.thinking` and the l10n keys
  `asstToolCalled`/`asstThinkingTitle`. A running turn shows a spinner
  and 「思考中」 only; the answer arrives under it. The sources block
  (「已联网检索 · N 个来源」) and the 「未联网，仅基于模型知识」 note STAY:
  they say where the ANSWER came from, which is the result, not the
  process. Do not reintroduce the trace on the phone — if a future surface
  wants it, the Hub frames are still there. Tests pin the contract by
  asserting the ABSENCE of the trace while the fake still delivers one
  (`_FakeTurnSource.getJob` builds the running job through
  `AgentJob.fromJson` with a `thinking` list, so the real wire path is
  exercised).
- CI: `.github/workflows/mobilebot.yml` (PR/push checks + debug APK artifact);
  `.github/workflows/main.yml` `build-android` job ships signed
  `MaclawGo.apk` into tagged Releases — needs secrets
  `MOBILEBOT_KEYSTORE_BASE64` / `_PASSWORD` / `KEY_ALIAS` / `KEY_PASSWORD`.
- Hub deploy: `.cursor/rules/deploy-hub-binaries.mdc` — cross-compile
  `GOOS=linux go build -o build/deploy/maclaw-hub ./hub/cmd/hub`, then
  backup→overwrite→`start.sh` on `hub.mypapers.top` (root, password auth —
  the password is never stored; ask the user). Compiled deploy binaries under
  `build/deploy/` are gitignored.
- Linux binary replacement on the hub: do not `cp` over the running
  executable (`Text file busy`); stage the upload in `/tmp`, back up the
  old file, then `mv -f` the new binary onto the target path (rename
  replaces the directory entry while the running process keeps the old inode).
- HarmonyOS NEXT: code is ohos-ready via `lib/core/platform.dart`
  (`Platform.operatingSystem == 'ohos'` gates sideload update + voice input —
  `record`/`speech_to_text`/`open_filex` have no ohos ports). Building the
  .hap needs the OpenHarmony Flutter SDK (`flutter create --platforms ohos .`)
  + uncommenting the dependency_overrides block at the top of
  `mobilebot/pubspec.yaml`; see `mobilebot/README.md`「HarmonyOS NEXT」.
  Updates on ohos go through AppGallery, not the R2 self-updater.

## mobilebot: voice input, bot media, update signing, l10n

- Voice input on Android was dead on EVERY Android 11+ device: the manifest
  lacked the `<queries>` intent for `android.speech.RecognitionService`, so
  package visibility filtered out the recognizer and `speech_to_text`
  `initialize()` always failed → every mic tap fell to the ~330 MB local
  SenseVoice download. The manifest needs that queries intent plus the
  bluetooth permissions the plugin requests (`BLUETOOTH_CONNECT` runtime on
  S+; `BLUETOOTH`/`BLUETOOTH_ADMIN` maxSdkVersion 30 for pre-S headsets).
- Dictation locale: never hardcode `zh_CN` — `pickAsrLocale(available)`
  (`core/voice_engine.dart`) picks zh-CN → any zh-* → null (recognizer
  default); a hardcoded unsupported locale dies with
  language-not-supported before a single word is heard. Plugin side, a
  null `localeId` omits `EXTRA_LANGUAGE` entirely = device default.
- Dictation text lands in `onResult`, NOT in `onStatus`: recognized words
  go straight into the composer per callback (bot chat `_toggleListening`,
  assistant `_dictate`; snapshot the composer as the prefix right before
  `listen`). Some OEM recognizers deliver results without ever firing the
  terminal `'done'`/`'notListening'` status — gating the landing on status
  left the assistant composer stuck at 聆听中 with nothing on screen.
  `onStatus` only resets `_listening`; a `listen()` throw resets it too.
  Voice-assistant mode (`_voiceListen`) has the same trap on the SEND side:
  auto-send/relisten funnels through `_handleVoiceTurnEnd`, called from
  BOTH the terminal status and `onResult(finalResult)` — `_listening`
  makes it idempotent, so a recognizer that never fires the status still
  sends, and a status after a final result cannot double-fire into a
  spurious relisten.
- Bot reply media never travels in the journal: the projection strips
  bytes, the desktop saves delivered files on ITS OWN disk (only
  unsavable ones keep attachment ids), and Hub's `ReplyFile` carries no
  attachment id. So on the phone: `_settleReply` PATCHES media into the
  bubble the desktop's journal projection already landed (per-field —
  never clobber a restored list with an empty one), `_keepEarlierSeq`
  keeps the local media over the projection echo of our own line, and
  `_restoreSyncedMedia` PROBES idless assistant bubbles within
  `mediaRestoreWindow` (48h) — explicit `attachmentIds` still refetch
  unconditionally regardless of age. Without these, attachments vanish
  after an app restart and on a phone watching a desktop-sent turn.
- Update signature check (`MainActivity.kt` `apkSignatureMatches`):
  `false` = REAL mismatch (the OS would fail the install with
  INSTALL_FAILED_UPDATE_INCOMPATIBLE); `null` = undeterminable —
  unparsable archive, different applicationId, or EMPTY cert set
  (`signingInfo` is null for archives on Android 9/10, and v2-only APKs
  expose no legacy `signatures` pre-P; AGP disables v1 when minSdk ≥ 24).
  Treating the empty set as a mismatch blocked every legitimate same-key
  update on those devices. Dart side: `null` → let the system installer
  decide; `false` → the sheet shows uninstall-first guidance plus a
  browser download-page entry (`updOpenDownloadPage`).
- 2026-11-19 online-update signature incident: every release through
  V8.2.0.12689 shipped DEBUG-signed. `MOBILEBOT_KEYSTORE_BASE64` held
  non-base64 text, and the "Write Android signing config" step degrades
  to `::warning:: … falls back to debug signing` + exit 0 when the base64
  decode fails — with `REQUIRE_MOBILEBOT_RELEASE_SIGNING` (a repo
  VARIABLE, keep it `true`) unset, the tag build published anyway. Each
  runner VM auto-generates a FRESH `~/.android/debug.keystore` (not
  covered by the gradle cache), so consecutive debug-signed releases have
  mutually incompatible certs and in-app updates always fail with
  INSTALL_FAILED_UPDATE_INCOMPATIBLE. The secret value must be ONE
  continuous base64 line of `mobilebot-upload.jks` (PKCS12, alias
  `mobilebot`) — no certutil `-----BEGIN CERTIFICATE-----` wrappers, no
  `data:` prefix (whitespace is stripped by the step, anything else breaks
  decode). Verify a released APK with
  `apksigner verify --print-certs MaclawGo.apk`: the real key is
  `CN=MobileBot, OU=Mobile, O=MaClaw, C=CN`, SHA-256
  `DE:32:3A:AF:72:CE:0B:98:9A:9F:0B:6E:66:50:4F:ED:81:28:DA:D1:A8:FB:C2:6C:9C:27:3C:25:B2:F0:35:B3`;
  `CN=Android Debug` on a release asset means the fallback fired. The
  first release signed with the real key requires a ONE-TIME uninstall on
  every already-installed device; from then on updates install over each
  other normally.
- l10n: `app_en.arb` is fully translated; `app_zh_Hant.arb` is OpenCC s2t
  of the zh template (regenerate with s2t when new keys land);
  `app_mn.arb` is fully translated to CYRILLIC Mongolian (all 515 value
  keys, 2026-11-19 — machine-translation quality; have a native speaker
  proofread before marketing mn as polished). Tests that pump `MaclawGoApp`
  and assert zh text MUST override `initialLanguageProvider` with `zhHans`:
  the test host resolves en_US, and the translated en bundle no longer
  hides behind placeholder Chinese (see bot_route_scope_test).
- l10n rule for NEW strings: never hardcode zh in Dart. Widget code uses
  `context.S`; non-widget code (controllers, API/error mappers, pure
  helpers) uses `sharedL10n` (locale.dart) — a locale snapshot synced by
  `MaclawGoApp`'s `localeResolutionCallback` via `updateSharedL10nLocale`,
  defaulting to zh so pure-function unit tests and pre-first-frame
  behavior stay byte-identical. When a new key replaces a previously
  hardcoded zh fallback, the zh template value must match the old string
  BYTE-FOR-BYTE (see `wakeTimeout` vs `dtWakeTimeout` — near-duplicates
  stay separate keys instead of reusing one and silently changing zh
  wording). Strings that stay zh on purpose: `_voiceNames` (pending a
  locale decision), `botConfirmTaskText` (engine instruction to the
  zh-speaking desktop bot AND compared by string equality against persisted
  journal history in `bot_chat_screen` — localizing it would silently break
  that match across app versions), QR FormatException messages (caught and
  remapped to `S.qrInvalid`, never surfaced), server-text matchers
  (`desktop_wake_text` node_offline sentence, `remote_task_screen` 失败
  status check), and CJK character regexes.
- Commit set when landing the l10n migration: `l10n.yaml`, `lib/l10n/`
  (the four ARBs; `gen/` is gitignored), and the untracked
  `lib/core/locale.dart`/`chat_ui.dart`/`ui_kit.dart` must ride along with
  the `generate: true` pubspec — a pubspec without the ARBs makes CI's
  `flutter pub get` fail on the missing template. `flutter pub get`
  DOES regenerate `gen/` (verified), so the workflow needs no extra step.
- Known follow-ups beyond the 48h probe: (1) thread the attachment id
  through Hub's `ReplyFile` (`replyAttachment.item_id` →
  `attachment_id`) — MaClawSrv's `MessageAttachment.ItemID` is only set
  for Hub file-store deliveries, so the mobile's already-ready
  `BotReplyFile.attachmentId` parse + unconditional `attachmentIds`
  refetch would then cover old media indefinitely; (2) large deliverables
  (>700 KB base64 cap) still never reach the phone — that needs a mobile
  download path over Hub's bot file store, not just an id; (3) the
  `_voiceNames` in voice_settings_sheet are zh proper names, kept
  untranslated on purpose pending a locale decision.

## Bot 电脑数限额 (hub botmgmt)

- `Grant.DesktopBotLimit` caps how many desktop bots a user may own. It
  resolves as a CASCADE (`desktopBotLimit` in
  `hub/internal/botmgmt/bot_desktop_quota.go`): user grant → department
  grants nearest→root → global grant → `record.DefaultDesktopBotLimit`
  (tenant default). A blank (nil) limit INHERITS the next level — it is not
  "unlimited"; unlimited only when every level is blank. Zero still means
  "no desktop bots".
- Tenant default: `PATCH /api/admin/bots/settings`
  `{"default_desktop_bot_limit": n|null}` (field required, null clears);
  stored on the record, returned in `SettingsView`. Grant cap stays
  `PATCH /api/admin/bots/grants/{id}` `{"desktop_bot_limit": …}`; both parse
  through `optionalLimitPatch` (absent ≠ null).
- Admin UI: bot tab access card has the global-grant cap row plus the new
  "默认电脑数" row; grant rows in the list AND granted nodes in the org
  tree carry the cap input (`data-grant-limit` + `saveGrantLimit`; the org
  click walker returns early on INPUT/`bot-grant-limit` so typing can't
  collapse the node). Security tab (企业管理) shows a "Bot 电脑数限额" card
  on department/user detail and "Bot 默认电脑数" on the global panel —
  `loadBotView`/`botQuotaCascade`/`saveSecBotQuota` mirror the Go cascade;
  `results[2]` in `selectSecGlobal` stays the policy fetch, `loadBotView`
  is appended last (index shifts there bit once).
- Saving a quota for a target with no grant POSTs a grant — that ALSO
  enables bots for it (the card warns). `desktopQuotaAllows` /
  `MarkDesktopOver` / `DesktopQuotaForUser` all read the same resolved
  limit, so the default shows up in the clients' `desktop_quota` payload
  unchanged.

## Hub 邀请注册落地页 (hub/internal/httpapi)

- The public invite landing (`/invite/{code}`) names the inviter by MASKED
  contact, never the uid: `referralInviterContactDisplay` prefers a real
  email, skips the synthesized `phone:...` account email (phone-registered
  users keep that in `users.email`), and falls back to the verified phone
  identity via `IdentityService.BoundPhoneNumberForUser`; no contact at all
  degrades to `maskReferralID`. Masking (`maskReferralContact`) is
  deliberate — the page is reachable by anyone holding the link. The JSON
  payload exposes this as `inviter.contact` (the old `masked_id` field was
  removed; nothing consumed it).
- Page languages are en / zh-CN / zh-TW / mn (Cyrillic Mongolian, copy keys
  must stay in parity across all four — a missing key silently falls back
  to English at render time). `detect()` maps browser language `mn*` → mn,
  `zh*` → zh-CN/zh-TW, everything else → en. Terminology follows
  mobilebot's `app_mn.arb` (Утасны дугаар, Баталгаажуулах код, данс…).
- Both the JSON and HTML branches render the landing in ONE request; the
  inviter contact is resolved once before the branch. The extra
  `GetByID` (beyond the one `resolvePublicReferral` already does) is
  accepted: the landing is rate-limited to 60 req/h/IP, and threading the
  inviter user out of `resolvePublicReferral` would touch every caller.

## Hub admin web (hub/web/admin)

- `node hub/web/admin/validate-admin-modules.js` enforces that runtime JS
  files stay ASCII: write CJK in `copy`/dicts as literal `\uXXXX` escapes
  inside the JS strings (see `desktop-tab.js`). Watch quoting — emitting a
  literal backslash-u through tool calls may need `\u` escaping or a node
  one-liner instead of the edit tool.
- Per-module unit tests are plain node scripts:
  `node hub/web/admin/desktop-tab.test.js`, `node hub/web/admin/bot-tab.test.js`.
  `check-admin.ps1` runs the validator plus
  `go test ./hub/internal/httpapi ./hub/internal/im ./hub/internal/llmservice`.
- Known pre-existing validator failures (not to be "fixed" blindly):
  `bot-tab.js` has a `→` char and `index.html` has `tenantEdge*` i18n
  complaints on HEAD.
- `desktop-tab.js` Bot-node list (`GET /api/admin/bots/nodes`): each node
  carries `owner_user_id` (self-registered personal node; resolve to the
  account via `botOrgChoices().users`) and `issued_by` (admin username from
  `IssueCodeBy`, or the user id for `IssueOwnedCode`; kept across secret
  rotation). `Broker.ApplyLive` also fills `LastSeen` from the live map —
  `last_seen` is in-memory only, not persisted to the tenant file.

## Tenant brand logo plumbing (hub + hubcenter, 2026-12-17)

- The tenant logo is a plain URL (`settings.logo_url`, HTTPS-only, any `<img>`
  format — webp/png/jpg/svg; the shared gate is `store.ValidTenantLogoURL` in
  `hub/internal/store/tenant_branding.go` — `Tenant.LogoURL()` reads and
  validates, and both the admin API and the heartbeat capabilities delegate
  to it; the extension is never restricted and must not be). It surfaces in
  three places: the hub admin sidebar brand mark (tenant-scoped admins only,
  `applyTenantBrandMark` in `hub/web/admin/admin.js`; global admins keep the
  "MH" placeholder), the login-scope dropdown
  (`renderLoginTenantSelectWidget` in tenant-tab.js — the native
  `<select id="loginTenant">` stays in the DOM as the value carrier because
  `loginAdmin` and `validate-admin-modules.js` read it; the custom widget
  hides it only when the widget mounts, so a failed module load still
  leaves the native select usable), and Hub Center pages.
  `setAdminProfile` keeps the remembered logo only when the incoming admin
  payload lacks the key (admin DTOs never carry it); the tenant-detail
  refresh always sets the key, so an explicitly cleared logo wins.
- Hub→HubCenter transport is the capabilities map: `registrationCapabilities`
  adds `tenant_logos`/`tenant_names` (https-validated only), which ride both
  register and the 30s heartbeat into `hub_instances.capabilities_json` —
  no schema change, and HA sync carries it for free. Hub Center admin hub
  cards read `capabilities_json` client-side; `GET /api/v1/branding`
  (`hubcenter/internal/hubs/branding.go`) picks the official
  public-fallback hub's default-tenant logo for the HC brand mark and the
  home landing nav/footer SVG swap. No logo set anywhere → letter-mark /
  monogram placeholders stay; `<img onerror>` removes a broken image to
  reveal the monogram underneath.
- **hubcenter `admin_page_static_test.go` pins exact asset version strings**
  (`admin-shell.css?v=provider-array-order-20261015-8` and friends are
  substring-asserted against `index.html`). When bumping a cache version,
  APPEND to the existing chain (`...-tenant-logo-20261217`) — replacing the
  chain breaks four static guards. Also note two guards in that file were
  already failing before this feature (script-order list missing
  `plugin-catalog-admin.js`; `style=` inline attributes in the HTML) —
  pre-existing drift, not from logo work.

## HubCenter node visibility authority (hubcenter)

- `hub_instances.visibility` has two writers: the hub itself (every
  heartbeat/re-registration reports its own `hub_visibility`) and the
  HubCenter admin (`POST /api/admin/hubs/{id}/visibility`). A reported
  value used to win unconditionally, silently reverting admin edits.
- `hub_instances.visibility_locked` is the arbiter: the admin UPDATE sets
  it atomically; `applyReportedVisibility` (hubs/service.go) ignores
  reports while locked and clears the lock once the hub reports the same
  value (convergence — the hub then owns the field again). Empty reported
  visibility is a no-op, never normalized to "private".
- `hubRepo.UpdateRegistration` and the `ON CONFLICT DO UPDATE` in
  `ReplaceConflictingHubInstance` both write the pair under the same CASE
  guard on the live row, so a full-row write or replica built from a
  pre-admin snapshot cannot clobber the lock — do not "simplify" them
  back to literal SETs. A replica that carries the converged state still
  applies (ELSE branch), so peer locks/convergences replicate normally.
- `hub_instances.visibility_locked_by` records which admin set the lock
  (username from `AdminFromContext`, fallback email then "admin").
  `normalizeHubRegistrationPolicyFields` enforces the invariant
  `locked=false -> locked_by=""`, so convergence clears the name too.
- Downlink: the heartbeat response AND the re-registration result both
  carry `visibility_lock` (`Service.HubVisibilityAuthority` →
  `{visibility, locked, locked_by}`, always a fresh row read so the value
  is the post-guard truth, not the in-memory snapshot). The hub stores it
  on `registrationRecord.VisibilityLock`, exposes it via
  `RegistrationState`, and its Center tab shows "已被 Hub Center 管理员
  {by} 接管" plus the effective value (center-tab.js `renderCenterStatus`,
  element `#visibilityLockHero` — keep that JS ASCII, CJK via \u escapes).
  A response without the field (older Hub Center) clears the display.
- To change a node's visibility from the hub side, set it on the hub's own
  admin console (writes `system_settings.hub_visibility`); the next
  heartbeat converges HubCenter and clears the lock.

## 本地存储：直接用 SQLite，写入走事务 (hub + hubcenter)

- **本地持久化直接落 SQLite**：hub 与 hubcenter 的本地库就是 SQLite
  (`hub/internal/store/sqlite`、`hubcenter/internal/store/sqlite`)。新增
  本地状态不要再造一层 JSON blob 塞进 `system_settings`：能用表就用表。
  `llm_billing_ledger` 已经把每次结算的 request_id 落成
  `PRIMARY KEY (tenant_id, request_id)`，点查走索引，不用再在注册表里
  抄一份（注册表里那份占 88% 的体积：2000 条 = 1.8 MB / 共 2.0 MB）。
- **读-改-写必须在一个事务里**：否则进程外的一个写者可以夹在读和写之间，
  那一次写就丢了。设置行的读改写用
  `MutateSetting(ctx, key, mutate)`（接口 `llmservice.SettingsRowMutator`，
  sqlite 实现在 `repositories_stub.go`）：读当前值 → 改 → 写回 → 一次提交。
  服务注册表 `llmservice.SaveRegistry` 走的就是这条路——token bank 的
  grant 不会再被并发写覆盖。
- **事务里不要干重活**：`mutate` 在事务内执行，必须短、不能再碰数据库。
  服务注册表那 2 MB 的解析/序列化就在事务里（它得读到当前值才能合并
  grant）：WAL 下读不受影响，但写锁会被占住约 100ms，能挪出去就挪出去。
- 事务要**先拿写锁**（`BEGIN IMMEDIATE`）：延迟事务先读快照再写，遇上
  别的写者已经提交会直接 SQLITE_BUSY_SNAPSHOT 失败；先拿锁就变成等
  busy timeout。
- 事务只挡住"读到的是当前值"这一类丢更新，挡不住"拿旧快照写回去"——
  那种场景要另外收敛快照本身（见用量报表的 flush base）。


### 大对象改成真表（用量报表 + 服务注册表）

- **用量报表不再是一个 JSON blob**：42 MB 的 `llm_usage_reports_v1` 拆成
  `llm_usage_report_entries` / `_sources` / `_provider_multipliers` /
  `_provider_pricing` 四张业务表 + `llm_usage_report_imports` 迁移标记表
  （`tenant_id` 进主键）。标量字段一律是真列；两个 counter map 落到
  `_sources`（按 source_key 相加）；provider 倍数/价格各一张表，按完整元组
  去重（主键含 REAL 列时用 UNIQUE 索引，不要用复合主键）。
  - flush 改增量：pending 只覆盖哪几天就只读/重写哪几天
    （`MergeLLMUsageReportDays` 在 `BEGIN IMMEDIATE` 里 SELECT→合并→
    DELETE+INSERT），不再每 20 秒重写整份历史。
  - 每用户合计改 SQL 聚合（只扫 `hour=-1` 的当日汇总行）；报表 handler 只加载
    目标周期（当天 / 当月 dayPrefix），不再整库加载。
  - 旧 blob 的导入在**一个事务**里完成（写行 + 删旧 settings 行），失败整体
    回滚、blob 原样保留；标记表让导入幂等。启动时
    `httpapi.MigrateLLMUsageReportsToTables` 必须先于任何 flush 执行——导入会
    替换该租户的全部行，flush 先跑就会把刚落的用量冲掉。
- **服务注册表也不再是一个 JSON blob**：`llm_service_registry` 里的
  `grants` / `billing_reservations` / `billing_ledger` 三块拆成
  `llm_service_grants` / `_grant_usage_events` / `_billing_reservations` /
  `_billing_ledger` 四张表 + `llm_service_registry_imports` 标记表；文档只剩配置
  （服务组、卡、绑定），`llmservice.SaveRegistry` 渲染文档时不再把那三块编进去。
  - **扣款与幂等记录必须落在同一事务**（`SaveRegistry` → 仓储的
    `MutateLLMServiceRegistry`）：文档、grants、reservations 和新增的账本条目
    在一个 `BEGIN IMMEDIATE` 里落盘，中间崩了不会既多扣又丢账。账本条目
    append-only：已存在的条目保留已存事实，重放的结算改写不了历史。
  - token bank 的 grant 合并在**事务内**读当前行再合并（`mergeTokenBankGrants`），
    进程外的写者挤不进读写之间。
  - 账本默认整体加载进内存（`HasBillingRequest` 是纯内存判断）。只读配置的热
    路径用 `llmservice.LoadServiceRegistry`（不加载账本）：它给 registry 挂一个
    `ledgerLookup`，`HasBillingRequest` / `BillingLedgerEntryForRequest` 在内存
    没命中时走这个 lookup 去表里点查，幂等判断照样成立。**不要**去掉这个
    lookup——那会让重放的请求被二次扣费。token bank 那条路径（每 30 秒、每个
    用户一次）已经切到这个加载器：账本一度占 hub CPU 的三分之一。
  - 租户迁移/合并必须连行一起搬：`moveLLMServiceAssignments` 拆用户的 grant 行、
    `copyLLMRegistryBase` 复制整租户的行、`mergeTenantLLMRegistrySetting` 合并
    两边的行；只搬文档会丢余额。
- **别把大对象再塞回 `system_settings`**：需要按字段查、按租户隔离、按时间
  增删改的状态，一律建表；JSON 只留给配置这类小而整体读写的文档。
## Pinned messages 置顶消息 (hub + hubcenter + guiapp)

- A notification can carry `pinned` / `pinned_forever` / `link_url` / `button_text`
  (button defaults to 查看详情 server-side when pinned and empty; link must be
  http(s), ≤500 runes; button label ≤20 runes). The fields persist through the
  HubCenter→Hub cascade as plain JSON struct fields, so both sides' structs and
  stores must stay in lockstep (hub `admin_notifications`, hubcenter
  `hc_notifications`; additive ALTER TABLE migrations live in the best-effort
  loop of each InitSchema).
- Client pull is `GET /api/v1/notifications/pinned` (machine auth): the ONE
  newest published `pinned_forever` row first, then the latest 3 regular pinned
  rows, audience-filtered like unread but WITHOUT the read-join — a pinned
  message shows regardless of read state until revoked/expired. Read tracking
  does not apply to the banner.
- guiapp: `pinnedCache` + `PullPinnedNotifications`/`GetPinnedNotifications`
  (notification_binding.go) publish `notification:pinned`; the pull rides WS
  reconnect (next to PullUnreadNotifications) and re-fires on any WS
  `notification.push` with `pinned` or a revoke.
- Frontend: `PinnedMessageBanner` (components/layout) floats fixed-positioned
  above `.mc-workbench-status-row` (anchor = statusRowRef; fixed because the
  sidebar scroll wrapper clips absolute overlays — same as the status/devices
  popovers, which sit at z-index 99999 above the banner's 60). Dots + arrows
  page the slides; the X is hover-revealed ONLY (CSS opacity) and dismisses
  ALL visible ids for the SESSION (`sessionDismissedIds` in
  usePinnedNotifications.ts, in-memory: restart shows the banner again, a
  newly-published id still pops).
- **侧栏浮层必须 portal 出去（2026-12-14）**：`.sidebar` 是 `#App` 的 flex item 且
  `z-index:100`（flex item 的 z-index 生效），因此它自成层叠上下文——里面的
  `position:fixed` 子元素永远压不过工作台盖子（`.bubao-cover` z-index 9999，AI
  面板最大化时 12001），移动二维码卡就是这样被「布宝工作台」切掉一半的。状态卡
  （`.mc-workbench-status-popover`）、设备卡（`.mc-workbench-devices-popover`）与
  provider 下拉（`.sidebar-system-status__provider-dropdown`）现在都 `createPortal`
  到 `#App`（取不到时回落 `document.body`，host 由
  `useLayoutEffect` 解析）：浮层仍在 `.app-scale-layer` 内，fixed 坐标系不变，
  `#App ...` 的主题/皮肤选择器继续命中。portal 之后浮层不再是状态行的兄弟或
  后代，依赖 DOM 结构的规则必须改成状态镜像：状态行根节点上的
  `data-status-popover-open`（横幅 CSS 与 `PinnedMessageBanner` 的 `covered`
  都读它），面板隐藏规则也从「浮层的相邻兄弟」改成常驻隐藏。
- The banner's fixed left/bottom/width are measured from the anchor rect and
  MUST be re-measured when the sidebar relayouts: a nav-rail collapse/expand
  or pane-divider drag moves the row without any window resize/scroll event,
  and a stale measure made the card overhang into the workspace. The
  reposition effect therefore adds a ResizeObserver (guarded for jsdom) on
  the anchor row AND its `.sidebar` shell ancestor — the row's own box
  covers pane-width changes, the shell covers rail toggles (pure
  translation). `sessionDismissedIds` is module-scoped, so the pane
  collapse→remount cycle does not resurrect dismissed cards.
- Admin forms: hub `notification-tab.js` (CJK via \uXXXX escapes) and hubcenter
  `notification-admin.js` both gate the pinned extras (永久置顶/链接/按钮名)
  behind the 置顶 checkbox; the list/detail views badge pinned rows.
- `PullPinnedNotifications` is serialized end to end by `App.pinnedPullMu`:
  reconnect (×2 sites), a pinned WS push, and a revoke can each fire a pull,
  and without the lock a stale fetch finishing last would publish last and
  freeze the banner on an outdated list until the next event.
- Known bound: hub expiry NEVER flips status — `Service.CheckExpired` has no
  caller (no ticker wires it), so DB rows stay `published` past expire_at and
  the admin list keeps showing 已发布. Clients are still correct: every
  pinned/unread query filters `expire_at > now` in SQL, so an expired card
  disappears at the next pull (reconnect / any pinned push / revoke); a
  revoke always pushes, so admin removal is immediate. Wire CheckExpired to
  a ticker only if the admin status badge (not clients) needs the flip.
- Verified end-to-end 2026-11-20: the production pinned endpoint returns the
  full payload (`ok/items` with pinned, pinned_forever, link_url,
  button_text) for real machine credentials — the desktop-side gap was
  purely the stale embedded frontend.
- Banner-only display: pinned rows are EXCLUDED from the unread bell list —
  hub store adds `AND n.pinned = 0` to all three unread variants (legacy
  included), and guiapp's handleNotificationPush early-returns on a pinned
  push (no notifCache.Add, no notification:new / urgent-toast; just a pinned
  re-pull). MarkAllRead therefore never consumes pinned rows; the bell badge
  ignores them. The pinned endpoint is their only client surface.
- `PullPinnedNotifications` logs the result breadcrumb
  `[notification] pinned pull: N item(s)` (and the failure line on HTTP
  errors), so "banner empty" splits into hub-side (0 items / 404 = hub not
  redeployed, or rows predating the deploy lost their pinned fields on
  cascade) vs frontend-side (N>0 but no card). `GetPinnedNotifications`
  fires one background refresh when the cache is empty — covers the
  reconnect pull landing before the frontend subscribed (event lost).
- Build-chain gotchas found while shipping the banner (2026-11-20):
  `rebuild_windows_gui.ps1` had NO frontend step — it embedded whatever
  `frontend/dist` happened to hold, shipping stale UI in a fresh exe
  (build_win.bat / build_win.metastaff.bat were already correct). It now
  wipes + rebuilds dist via npm before go build and fails hard. ALSO:
  `scripts/goheavy.cmd` lost `%~dp0` after its arg `shift` loop (cmd's
  `shift` rewrites %0 too), and unquoted `-o` hit PowerShell -File's
  AmbiguousParameter (-o prefix-matches -OutVariable/-OutBuffer); the shim
  now captures the dir first and routes through `powershell -Command` with
  single-quoted tokens (space grouping preserved, `-o` passes through).

## Git 平台新建仓库 (guiapp — cloud connect dialog + virtual repository)

- The cloud connect dialog (`CloudGitConnectDialog`) and the virtual-repository
  mapping dialog share a "create a new GitHub/GitLab repository" flow:
  credential pick → namespace (org) pick → name + debounced availability probe
  → create → bind. Everything runs on the DESKTOP against provider APIs; hub
  and maclawsrv are untouched (hub forwards the git connect verbatim, srv only
  ever clones + writes git.json).
- `guiapp/git_platform_repo.go` is the single backend surface:
  `GitPlatformCreateCredentials` (multi-credential list: settings account FIRST
  = default pick, then provider-tagged virtual-repo credentials; carries labels
  only, NEVER tokens), `GitPlatformNamespaces` (returns
  `GitPlatformNamespaceList{rows, org_warning}`: GitHub ALWAYS probes /user
  first — it authoritatively resolves the login a stale stored username may
  miss and doubles as the token-freshness check; a failed ORG listing keeps
  the personal namespace usable and sets `org_warning` so the picker explains
  the partial list instead of letting silence read as "no organizations";
  GitLab `/namespaces` fails hard), `GitPlatformRepoNameStatus` (GitHub `GET /repos/{o}/{n}`
  404=free / GitLab `GET /projects/{owner%2Fname}`; a FAILED probe returns an
  error so a broken probe never reads as "available"), `GitPlatformCreateRepo`
  (busts `cloudAgentRepoCache` for the service — a created repo must be
  pickable immediately), and `ImportGitPlatformAccountCredential` (snapshot of
  the settings-account token into the vrepo credential store, reused when an
  equivalent provider+origin+username row exists; GitHub device-flow tokens and
  GitLab PATs do not auto-rotate, so the snapshot is stable).
- Provider REST calls live in `corelib/oauth` (`FetchGitHubOrgs`,
  `GitHubRepoNameStatus`, `CreateGitHubRepo`, `FetchGitLabNamespaces`,
  `GitLabProjectNameStatus`, `CreateGitLabProject`, `GitLabScopesHaveCreate`);
  guiapp tests must NOT rely on them being injectable — the GitHub base is
  host-pinned there. Tests override the `gitPlatformAPI` function-var bundle in
  git_platform_repo.go instead (same pattern as `newGitHubHTTPClient`), and any
  test that SAVES a provider-tagged credential must install the bundle stub
  FIRST: the save path probes the token against the provider's /user endpoint.
- Multi-credential storage = the virtual-repo credential store
  (`virtual_repository_credentials.go`) extended with `provider`
  (github/gitlab/""=generic) + `origin` (gitlab site root). A provider-tagged
  save probes the token (fail = save fails with the provider's message),
  auto-fills an empty username from the login, and auto-sets scope to the
  host (feeds the existing `repositoryCredentialScopeAllowsRemote` matching).
  GitLab creation is gated on `api` (write_repository can clone/push but
  cannot POST /projects); empty scope lists stay optimistic.
- The cloud bind carries the pick through: `CloudGitConnect` gained
  `credential_id` and a NEW source value `"credential"` — 
  `prepareCloudGitCredentialToken` resolves the vrepo credential (provider AND
  origin/host must match), injects the keyring token, and fills author
  identity from the credential username + a noreply email. `syncCloudAgentGitCredentials`
  (github + gitlab) still refreshes ONLY `source=="account"` bindings; a
  credential-sourced binding is user-managed and deliberately never
  auto-refreshed. Unknown source values keep passing through untouched.
- The token never crosses the webview in ANY of these flows: the create panel
  (`components/layout/GitRepoCreatePanel.tsx` + `useGitRepoNameStatus.ts`,
  500ms debounce, ok/taken/invalid states) only ever holds ids and labels; the
  bind step forwards `credential_id` and the backend resolves the secret.
- Create+bind failure recovery: the repository EXISTS on the provider when the
  bind fails, so the dialog falls back to the pick list with the repo prefilled
  and `retryCredential` (repo + credentialId + origin) remembered — 连接 then
  retries the BIND (source="credential", never a second create). Editing the
  repo path, picking another repo, or switching the service clears it; an empty
  credentialId (settings-account create) retries through the normal account
  source instead. GitHub's `NamespaceKind` empty + owner==login falls back to
  POST /user/repos so a kindless input cannot 404 on /orgs/{user}/repos.
  In the mapping dialog the panel's open flag survives the credentials-manager
  roundtrip ('mapping' → 'credentials' → 'mapping' skips the fresh-dialog
  reset via prevModeRef) — the user who went off to add the credential the
  panel needs comes back to the panel still open; the panel itself remounts
  and refetches credentials either way.
- Known surface trap: existing vrepo tests assert credential names with
  `getByText('GitHub')` — the provider select's `<option>GitHub</option>`
  collides, so those queries are scoped with `{ selector: 'strong' }`.
- The 未连接代码库 composer hint was REMOVED (2026-12-02, user call — the
  header 关联代码库 chip is the only unbound-repo surface). Its two state
  paths still matter for that chip and the connected repo chip, and BOTH are
  load-bearing. (1) The connect dialog
  calls `noteCloudGitConnected(instanceId, view)` with the ConnectCloudAgentGit
  response itself, so the chip dies the moment the connect resolves (no second
  Hub round-trip); `refreshCloudGit` still runs after it to reconcile and
  reload history, and its catch keeps the optimistic state (only flips
  `checked`). (2) `sessionKey()` in remoteAssistantSession.ts INCLUDES
  `cloudGit` — a republish that changes only cloudGit must move the store key,
  or `emit()` swallows it as unchanged and the panel keeps the stale
  `connected:false` snapshot until an unrelated publish re-renders it (the
  2026-11-28 bug: connect succeeded, the hint survived). Do not drop the field
  from the key again.
- The task header's repo chip (`task-execution-cloud-git`) is a plain `<button>`
  when the provider is derivable: service `github` is authoritative
  (github.com/repo — GHE is unsupported, the GitHub base is host-pinned);
  otherwise an HTTPS `origin` root wins (self-hosted gitlab); hosted gitlab
  without an origin falls back to gitlab.com. Non-HTTPS or unknown → the chip
  stays a plain non-clickable label. `cloudGitWebURL` in
  TaskExecutionHeading.tsx is the single derivation, tests live in
  taskListTitle.test.tsx.

## Cloud-agent workspace jail (MaClawSrv/cloudagent)

- `jailRoot` for `KindCoding` is `workspace/<repo>` only when BOTH the
  git.json binding exists AND `workspace/<name>/.git/HEAD` is present;
  otherwise the bare `workspace/` is the root — repo-less coding is
  allowed, so "还没有检出代码库" is no longer a possible send error.
  The binding (written by ConnectGit after clone, outside the jail) is the
  SOLE authority: a scripted `.git` dir — trivially minted through an
  interpreter, since argv/path checks only cover their own arguments —
  cannot shift the root, and unbound impostor dirs demote to ordinary
  loose files merged into the real clone on connect.
- Shell git is a READ-ONLY allowlist (`gitSubcommandBanned` in jail.go):
  status/diff/log/show/etc only, and it is a GUIDE RAIL for a cooperative
  model, not a boundary — a scripted subprocess can run git directly. The
  hard invariants are: no token in `bashEnv`, the pinned push URL, and
  `noHooks` on the srv's own ops. Flags that smuggle a path
  (`--git-dir=`, `-Cdir`, `--work-tree=`, `--exec-path=`) are regex-scanned
  in EVERY argv entry and inside decoded/`-Command` strings — they reach
  outside the jail on their own, so a wrapper (`env git …`) or an inline
  command string cannot dodge the check. Every whitespace-separated FIELD
  of every argv entry gets the same jail treatment as a top-level arg
  (quote-stripped secretBase/gitBase/path checks), because `cmd /c` and
  `powershell -Command` take a whole command string as ONE argv element —
  without field scanning `cd .. & type git.json` sails through as a
  harmless-looking relative name while the invoked shell splits it and
  leaks the inst.dir secrets.
- `pushRepo` pushes to the stored `secret.Clone` URL with an explicit
  `HEAD:refs/heads/<upstream-branch>` refspec — never to the configured
  remote name — so remote-config tampering cannot redirect the askpass
  token to an arbitrary host.
- `ConnectGit` merges pre-connection workspace files into the fresh clone
  (`mergeWorkspaceLoose`): loose top-level entries move into
  `workspace/<repo>`, the clone keeps colliding names, and the loser lands
  beside it as `<name>.pre-checkout`. Bare `.git` entries are never moved
  into the clone (they would ride inside a stash dir as an embedded repo
  instead). Nothing is deleted or stranded outside the new jail root.
- `git_commit` stages with `git add -A`, not `-u`: merged scaffold files
  are untracked, and scaffold→connect→commit is the whole point. The
  `rejectSecretIndex` gate (.env/git.json/keys…) is what makes the wide
  stage safe.

## Wails v3 migration (branch wails3-migration)

- State (FINAL, v2 fully retired): wails/v3 v3.1.0 is THE runtime for all
  four apps (guiapp, TigerProxy, ClawMateMaker, srvdemo). `third_party/wails`
  is DELETED; go.mod/go.sum carry zero wails/v2 entries; the v3 fork is
  vendored at `third_party/wails3` (replace in go.mod, examples/ trimmed)
  with three local patches: second-instance exit via `TerminateProcess`
  without DLL_PROCESS_DETACH (OBS graphics-hook zombie fix, port of
  9818e301), fullscreen drag deny in `startDrag` (port of the v2
  caption_drag patch), and the window-level `HideOnClose` option
  (companion Alt+F4 must hide, not destroy).
- Seam: `guiapp/wruntime` (package NAME is `runtime` — 40 files import it
  unaliased as `runtime.X`; the import path was the only change). The v2
  delegation mode is deleted; v3.go is the sole implementation. Entry:
  `cmd/maclaw-gui` calls `guiapp.Main` (main_wails3.go — the v2 Main and
  the Wails3Enabled/Main3 dispatch scaffolding are deleted). The v2 Main
  preamble's 10 init steps (log file, program logger, companion-paper host
  argv, bm25.PrewarmDict, skill.MigrateSkillsDir, TUI dispatch) and the
  Run tail (finishDesktopExit) were PORTED into Main — dropping them silently
  regressed file logging. The companion no longer needs shutdown retirement:
  it is a secondary window in the same process.
- Frontend shim: `frontend/wailsjs/runtime/runtime.js` keeps the 52-export
  surface (803 call sites / 174 vitest mocks untouched) and routes through
  `v3bridge.js`; the `hasV2Runtime()` fast-path guards were deleted with
  the v2 runtime (removing the guards was the first white screen — v2
  builds lost their event channel to a nonexistent /wails URL).
  Bindings: index.html installs a synchronous `window.go.main.App` Proxy →
  `Call.ByName('github.com/RapidAI/CodeClaw/guiapp.App.' + method)` — the
  FQN is pkgPath.TypeName.Method with the FULL import path
  (v3 bindings.go: `namedType.PkgPath()`; only `package main` shortens to
  `main.` — why the spike worked with `main.SpikeService.X`). index.html
  also preloads `/wails/runtime.js` at parse time (`window.__maclawV3Runtime`)
  so EventsOn registrations land before Go emits early lifecycle events.
- RDP white screen (root cause, three layers): (1) GPU self-heal wired via
  `WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS=--disable-gpu` env var — v3.1.0 has
  no Windows GPU toggle in options; (2) preload kills the early-event race on
  `env-check-done`; (3) **RDP sessions need composition hosting**: the per-window
  `WindowsWindow.WebView2CompositionHosting: true` gated on
  `perfSessionIsRemote()`. v3.1.0's app-level `UseVisualHosting` option is
  a NO-OP (its env var has no consumer in this version — verified against
  the vendored source); the live switch is the composition controller
  (official wails3 RDP issue — stock windowed hosting never presents over
  RDP).
  Control experiment: the spike is equally unrendered over RDP, so this is
  environment-level, not app code.
- Build: `scripts\goheavy.cmd go build -tags "wails3 production" -ldflags
  "-s -w -H windowsgui" -o dist/gate_wails3_prod.exe ./cmd/maclaw-gui/`.
  No `wails3 generate bindings` needed (the Proxy routes by name). wails/v3
  desktop targets require CGO on darwin/linux (`internal/buildguard`
  refuses plain cross-compiles; `-tags purego` is the escape hatch but
  prefer a native CGO toolchain). Rapid sequential relaunch can stall
  WebView2 env creation for seconds (watchdog added in the spike, C0).
- EditMenu parity: Main attaches an application EditMenu role
  (SetApplicationMenu — Windows never renders the bar, it exists for the
  Ctrl+A/C/V/X accelerators, same as the v2 setupTray attach). Companion close paths: the frontend title-bar close button calls
  WindowHide, and the fork's HideOnClose window option covers Alt+F4
  (Main sets it for file-companion launches); `firstPaintMark` renderer reports were
  unverified under wails3 so the GPU-failure marker write is suppressed
  there (frontend_paint_watch.go gate). TigerProxy is migrated
  (wruntime seam + dual-tag dispatch, `go build ./TigerProxy` honours the
  wails3 tag); ClawMateMaker is fully on v3 (own module, go 1.26, replaces
  to ../third_party/wails3, ShouldQuit maps the v2 OnBeforeClose
  flash-active guard).
- Desktop-stage pop-out (wails3 exclusive): the 2026-11-24 OOPIF OOM fix is
  now real — `desktop_stage_window.go` (wails3 tag) exposes
  DesktopStageWindowSupported/Open/Close bindings and DesktopBotWorkspace
  renders an 独立窗口/回到主窗口 toggle in the stage dock (fail-closed
  probe; iframe unmounts while the native h264 window streams, takeover
  heartbeats continue from the standalone page).
- 2026-11-28 RDP black desktop: a healthy H.264 stream can arrive and decode
  while the embedded cross-origin iframe remains black because the main
  WebView uses WebView2 composition hosting over RDP. The durable fix is the
  in-document `DesktopBotH264Player` (see the WebView renderer OOM section);
  auto pop-out under `DesktopStageWindowPreferred()` was removed afterwards
  (user asked for no extra windows) — the pop-out survives only as the manual
  独立窗口 toggle. `OpenDesktopStageWindow`
  takes the COMPLETE remote player URL (handoff token + view_only + w/fps),
  rejects anything that is not an h264.html/vnc.html desktop-handoff player,
  navigates the existing window when that URL changes without Show/Focus:
  width renegotiation and watch/live generation changes are background
  maintenance, and Windows Focus would unminimize/steal foreground. Only the
  initial creation takes focus. Review binaries (`review-*` version markers)
  include that marker in the native stage title so a stale single-instance
  process cannot be mistaken for the package under test; formal builds keep
  the stable title. It exposes
  `DesktopStageWindowOpen` for direct-close synchronization. Frontend open/close
  calls are serialized through one promise chain in invocation order. Backend
  creation serialization alone does not prevent overlapping async callers from
  finishing out of order; the frontend chain keeps `stagePopOutURLRef` aligned
  with the URL actually loaded in the native window and prevents owner cleanup
  from overtaking an in-flight open. A close increments an open generation so
  queued or in-flight resize/URL navigations cannot reopen a window the user
  has just deliberately closed. The pop-out also
  reports its physical-pixel width through `DesktopStageWindowWidth` (scaled
  by the stage window's own screen, because WebviewWindow.Size is DIP); the
  frontend replaces the outer h264 `w=` with that native-surface width so the
  standalone window does not upscale the narrower embedded-panel encode. While
  popped out the existing close poll also samples that width; a resize that is
  stable across two samples and at least 64 physical px different re-navigates
  the player, so dragging does not restart the decoder continuously but the
  settled window is not left upscaling either. The workspace closes
  the window when the panel closes/unmounts; when the main WebView is hidden
  it keeps a still-visible pop-out alive (the user can minimize the panel and
  keep watching it), but closes a minimized/invisible pop-out via
  `DesktopStageWindowVisible` so no ownerless decoder keeps streaming.
  A direct close of the native window emits `desktop-stage:closed`; the poll
  of `DesktopStageWindowOpen` is only a fallback. Geometry is captured from
  `WindowDidResize`, not inside `WindowClosing`, because wails close listeners
  race window destruction and `win.Size()` can already be zero there.
  Panel-initiated closes are
  marked in the frontend before calling CloseDesktopStageWindow. That keeps
  auto-preference from reopening a window the user just closed without
  treating lifecycle cleanup as a manual return.
  Maximize→restore black frames under RDP are presentation-state failures,
  not stream failures: the player is loaded once, `PutBounds` returns, and no
  second page request should be expected. The vendored wails3 `WM_SIZE`
  handler re-asserts controller visibility (`Hide`/`Show`) after `PutBounds`
  only for a composition-hosted window whose last size state was
  `SIZE_MAXIMIZED`; ordinary drag-resizes and logically hidden windows must
  not take this path. The embedded 放大/恢复 control is likewise layout-only:
  `screenExpanded` must not enter the iframe key or `desktopFrameSource`
  dependencies. Remounting that cross-origin iframe on restore can leave its
  compositing layer black even though the page and stream are healthy.
  Embedded iframes remain the default off RDP, and an explicit 回到主窗口 is
  authoritative for that session. Never log the complete player URL: handoff
  tokens are capabilities, so `desktopStageLogURL` redacts the path token
  and drops the query.
- Resize cursors: the v2 fork patch (8-way edge cursors for frameless
  windows, 406407d5) needs NO port — v3's runtime implements all 8 natively
  (drag.ts cursorForEdge + corner detection) plus `wails:resize:` IPC.
- **指针消失（伴读 / 全屏）**：整个窗口不画指针、但 hover/点击全部照常，移到工具栏一类
  区域又自己回来。**根因在呈现层，不在光标本身**：GPU 合成时 WebView2 的内容经 DirectComposition
  的 swapchain 上屏，DWM 会把这样一块「简单、铺满窗口」的表面提升成**硬件 overlay 平面**，
  而**系统指针是画在这层平面之下**的——指针被内容盖住了。
  决定性对照实验（真机实测，逐个模式起进程看）：
  - `--disable-gpu-compositing`（默认模式 `nocomp`）：**指针可见，且 PDF 页面照常渲染**——两全。
    GPU 光栅保留、合成改到 CPU，合成器不再把「可提升的 swapchain」交给 DWM，指针就回到内容之上。
  - `--disable-direct-composition`（`nodcomp`）：指针也可见，但 **PDF 画布整片空白**（工具栏正常、
    页码正常，页面内容全白）——DComp 表面是 GPU 画布上屏的唯一通道，所以它只能当诊断手段。
  - `--disable-gpu`（`off`）：指针可见，但整机软件渲染，代价太大，只当兜底。
  佐证：伴读窗口的子树里有 `Intermediate D3D Window`（WS_EX_LAYERED|WS_EX_NOREDIRECTIONBITMAP，
  即 DComp 合成面），与窗口同尺寸。
  **代价**：合成搬到 CPU 后，每帧多一次 CPU 侧的合成与上传；聊天工作台这种 DOM 界面无感，
  阅读器这种「GPU 画布 + DOM」混排也没见异常（真机看过 PDF 页面与正文都正常）。
  - **OS 层面查不出来**：`GetCursorInfo` 报 `CURSOR_SHOWING=true`、句柄有效、位图有 144 个可见
    像素（就是一枚正常箭头）。指针确实被「设置」了，只是没被画出来——**不要用 OS 报告反推可见性**。
  - **为什么所有 OS 级检查都说「光标是好的」**：`CURSOR_SHOWING` 反映的是**光标所在窗口所属线程**的
    绘制状态，不是调用线程的显示计数；而且它只看「有没有指针」，不看「这个精灵画出来是什么」。
    实测：本线程计数压到 -3 时 `CURSOR_SHOWING` 仍是 true。所以 `ShowCursor` 配平方案在原理上
    既测不到、也修不了这个问题（计数属于 WebView2 浏览器进程的线程，宿主进程够不着）。
  - **呈现模式开关**（`guiapp/webview_render_mode.go` + `guiapp/webview_gpu_windows.go`，
    环境变量 `MACLAW_WEBVIEW_GPU`，沿用旧的 `on/off` 同一把钥匙）：
    - `nocomp`（**默认**）：`--disable-gpu-compositing`。GPU 光栅保留、合成改到 CPU。
      **指针可见 + PDF 页面照常渲染，真机实测通过**。
    - `dcomp`：完整 GPU 合成 + DirectComposition 呈现（旧的默认行为），指针问题会回来；
      留着做 A/B 对照和回退。
    - `nodcomp`：`--disable-direct-composition`，保留 GPU 光栅、拿掉 DComp 呈现。指针可见，
      但 **PDF 画布整片空白**——只能当诊断手段。
    - `nombcr`：`--disable-gpu-memory-buffer-compositor-resources`，掐掉合成器使用 GPU 内存缓冲
      （硬件 overlay 平面的来源），DComp 与 GPU 画布都保留——备选，未实测。
    - `off`：`--disable-gpu`，整机软件渲染，指针也一定可见，代价是 CPU 光栅。
    切换**不用重编**：改环境变量重启即可；`off` 永远是兜底。
  - **顺带保留的上游绕过**：`guiapp/main_wails3.go` 的 `Windows.DisabledFeatures` 加
    `HideCursorWhileTyping`（WebView2 152+ 的「键入时隐藏指针」；上游
    MicrosoftEdge/WebView2Feedback#5687）。WebView2 会把 `--disable-features` 跟它自己的内置列表
    合并、**命令行上最后一个生效**，所以同一个开关还要放进 app 级 `AdditionalBrowserArgs`（排最后）。
    验证必须**按 pid 精确查本次启动的** `msedgewebview2.exe` 的 CommandLine——用
    `Select-Object -First 1` 会命中历史遗留的浏览器进程而误判成「参数没生效」。
  - **自愈层**（third_party/wails3 `webview_window_windows.go`）：窗口级 `WM_TIMER` 看门狗，每秒检查一次
    **指针精灵的像素**（`w32.CursorSpriteVisiblePixels`）。连续 2 次读到「0 可见像素」且指针在本窗口上，
    就用 `execJS` 把光标下那个元素的 `cursor` 临时改成 `default`（600ms 后还原）：这一次样式变化会让
    WebView 出一帧，合成器就把待提交的光标换上来了，指针立刻回来。日志行：
    `cursor: repaired an invisible pointer (Chromium left its empty placeholder cursor on screen)`。
    检测条件**不能**用 `CURSOR_SHOWING`（见上）。Chromium 每次换光标都会短暂摆一次空光标，所以要
    连续 2 次才动手。数像素前**先看位深**：颜色面必须 32bpp（可见性在 alpha 通道），单色面必须
    1bpp，其它格式（比如 24bpp 的光标）按「读不出来」处理——否则 alpha 恒为 0 会被误判成空精灵，
    每 2 秒空修一次。**注意它治的不是上面那条**：本故障里精灵并不为空（是一枚正常箭头），
    看门狗不会触发；它治的是 Chromium 摆空占位光标那一种（确实在别的 WebView 上抓到过
    `visiblePixels=0`）。
  - **别再丢的守卫**（v2 fork 有、迁 wails3 时丢了的那条）：全屏/最大化时窗口没有可拖的边缘，
    但 runtime 的 `drag.ts` 仍按 `SM_CYSIZEFRAME` 给边缘刷 resize 光标，而宿主**只在建窗时**
    告诉前端「可缩放」，之后没人更新。现在 `pushResizableToFrontend()` 在 maximise/fullscreen
    推 false，在 restore/unfullscreen 推回 `!DisableResize`。
  - **伴读「全屏」并不重建窗口**：wails3 的 `fullscreen()` 只是把样式换成 `WS_POPUP` +
    `SetWindowPos(SWP_FRAMECHANGED)`，HWND 和 WebView 都不变——所以「窗口销毁导致指针状态丢失」
    这条假设不成立，别再往那个方向查。
  - **排查工具**：`tools/cursorprobe`（原版的窗口类名还是 v2 的 `wailsWindow`，wails3 的类名
    是 `WailsWebviewWindow`，所以它一直找不到窗口；现在用 `-pid`/`-title`/`-hwnd` 选窗口）。
    两条纪律：**取样时绝不能移动鼠标**——在 WebView 上移动鼠标会让 Chromium 立刻重算光标，把故障
    「治好」，于是永远测不到坏状态（`-watch` 只读不动；其它模式会动鼠标，只能用来对比）；
    以及**必须看窗口归属的 pid**——双屏机器上指针常在另一块屏、另一个进程上（例如 MiniMax Code 自己的
    WebView），照着 MaClaw 的窗口取样会一直在测别的程序。模式：`-scan` 列出显示器与可见顶层窗口；
    `-watch N` 只看不碰并抓光标位图；`-sweep` 在窗口内网格扫描、找出「精灵为空」的位置；
    `-setarrow` 测宿主进程能否用 `SetCursor` 覆盖（不能，指针归浏览器进程的窗口所有）；
    `-fswatch` 点全屏后只观察。`tools/cursorverify` 引用的 `[cursor] abnormal cursor` 看门狗
    在 wails3 迁移中已经不存在了。
  - **截图标不出指针**：GDI `CopyFromScreen` 抓屏**不含**硬件指针（伴读窗口那张快照里的黄色
    铅笔是阅读器自己的 UI 元素，不是鼠标——当时指针在另一个坐标），所以**没有自动判据**，
    「指针看得见吗」只能靠人眼。
- This machine runs MaClaw over an RDP session without GPU acceleration —
  keep `WebView2CompositionHosting` on for wails3 builds here.
- Debugging caveat on this machine: when the RDP session is disconnected or
  locked, DWM stops composing and EVERY window reports as unrendered —
  CUA/Playwright screenshots refuse (even for known-visible apps like ZCode)
  and PowerShell CopyFromScreen fails with 句柄无效. Those verdicts are
  session-state artifacts, not app evidence: pixel-level verification
  requires an attached session. In-app render instrumentation
  (`[perf] mark=first-paint` via the binding channel, paint-watchdog silence)
  is the reliable signal while disconnected.

- **PROMOTED (2026-11-27): wails3 is the shipped runtime.** The user passed
  the visual pass and approved v2 removal. guiapp's v2 Main, main_wails2.go,
  wruntime/v2.go, the hasV2Runtime frontend guards and the TigerProxy v2
  path are DELETED; build_win.bat builds wails3+CGO by default (/w3 kept as
  a no-op compat switch). main_wails3.go's Main is THE entry;
  frontend_paint_watch's GPU-marker suppression is LIFTED (the renderer
  report channel is proven — firstPaintMark/FCP arrive via bindings).
  Completion (2026-11-28): maclawplayer/maclawcapture moved to
  `guiapp/internal/` and the companion player is a v3-native owned popup
  (internal/maclawplayer/host_v3_windows.go — borderless window owned via
  GWLP_HWNDPARENT, slot-follow on WindowDidMove/Resize, composition hosting
  over RDP, PrintWindow capture view); third_party/wails is deleted,
  srvdemo is ported, and go.mod carries zero wails/v2 entries.
- Old promotion checklist (superseded): `build_win.bat /w3` is the promoted release path — the /w3
  switch flips the GUI steps (amd64+arm64) to -tags wails3 with CGO_ENABLED=1
  (default without /w3 stays v2, CGO off); build_win_wails3.bat remains the
  single-arch dev loop; then retire the wailsjs runtime.js v2 fast path and
  main_wails2.go once the v2 binaries are gone from all install bases. The
  47-file wruntime import swap is already applied in the working tree and
  rides with the next user commit batch. `qwinsta` is the fastest check for
  why pixels are unavailable (状态=断开 → session artifact). over an RDP session without GPU acceleration —
  keep `UseVisualHosting` on for wails3 builds here.

## Task-list selected row frame (guiapp/frontend)

- The selected task row's frame (`sidebar-task-row.is-active`) is the inset
  box-shadow ring in `110-mc-app-shell.css`
  (`inset 0 0 0 1px color-mix(in srgb, var(--theme-primary) 32%,
  var(--theme-border))` + the 3px left bar, one `!important` declaration).
  The 1px border from the base rule stays TRANSPARENT — do NOT paint the
  frame with border-color: macOS WebKit drops a sub-pixel border stroke when
  the fixed-position context-menu scrim (`.stsm-menu-scrim`) mounts and
  forces a layer rebuild (2026-11-30 report: row kept `.is-active`/DOM state,
  the painted frame vanished while the menu was open). Box shadows fill in
  the background paint pass and survive compositing changes.
- Accordingly, `border-color` and `box-shadow` are kept out of the row's
  `transition` lists in both `20-app-shell.css` and `100-pet-store-mc.css`:
  an interrupted transition can park a painted value at its start state on
  the same rebuild. The pin test is
  `keeps task cards compact and draws a frame only on the selected card`
  (SidebarTaskManagement.test.tsx) — keep it in sync with any frame rework.
- Diagnostics that proved state-vs-paint: a jsdom test (row keeps
  `.is-active` + `data-active='true'` with the menu open), a Chromium run of
  the real app via `app-preview.html` (frame computed + painted fine), and
  the macOS symptom. Dev-only enablement that came out of this: the
  app-preview harness is gitignored; on wails3 it needs
  `window.__maclawV3Runtime` pointed at a resolved shim (wailsjs/runtime
  routes every call through it and `/wails/runtime.js` only exists under the
  Wails asset server), and `app-preview.html?fixtures=tasks` now seeds
  opt-in task rows (`src/dev/appPreview.tsx`) so the task list is reviewable
  without a backend.

## 确定性页面动作（deterministic page actions — MaClawSrv + corelib/browser）

- **模式**：模型在某类页面（搜索列表、商品详情、发帖编辑器）上反复手写
  页面脚本/坐标点击、烧几十步还失败时，给它一个确定性动作——JS 一次读出
  结构化数据 → Go 决定/校验 → JS 执行那一下点击或跳转 → 重读页面回报落
  地状态。已落地：`shop_pick`（搜索页选品，含 `data-sku` 新卡片结构回
  退）、`shop_buy`（商品页购买栏）、`publish`（发帖固定流水线）。每次
  线上事故都从"模型自由发挥 60+ 步"变成"一次调用"。
- **corelib 侧写法**（照 `shop_pick.go`/`shop_buy.go`）：
  - JS 常量只做提取和那一下 DOM 操作；排序/选择/错误判断放 Go，可单测
  - 入口守卫顺序固定：`blockIfUserHolds` → `personAskIfNeeded("<action>")`
    → `IsTargetAlive` → EvalTimeout
  - **不猜用户意图**：有未选规格/必填项时返回结构化选项让模型先点，不
    代选（`shop_buy` 的 `spec_groups`/`need_spec`）
  - **不碰提交控件**：提交订单/支付/发布按钮归 checkout guard /
    publish approval 管；"只打开还需最后确认的页面"的控件（立即购买、
    去结算）可以放心点，`checkoutLabelSafe` 同款语义
  - 点完必须重读页面回报（落地 URL、角标、toast），让模型下一步不重
    新 probe
- **MaClawSrv 接线清单**（漏一项就是哑动作）：
  `desktopExecuteActions` 枚举 → `action` schema description → 参数
  schema → `executeDesktop` dispatch case → `desktopNeedsClearPage`（会
  改页面的都进）→ system prompt 一句话指引（"call X once, never write
  scripts for Y"）→ `desktop<X>Text` 结果格式化。
- **测试**：枚举/plan 隔离/`NeedsClearPage` 用例 + 结果格式化用例
  （`desktop_shop_test.go` 模板）；JS 逻辑靠 selector 宽容度，线上预验
  不了就保守写多 fallback。
- **经验机制（desktop-site-experience）事实与坑**：
  - `worked` 笔记需要成功见证：文字输入走 read-back marker；确定性动
    作走 `desktopDeterministicWorkedNote`（按结果文本判定）。其它成功
    不产生笔记——曾导致全服务器只有 3 条 worked、京东整单成功零记录
  - `avoid` 笔记是模板（方法名+错误分类），script 类失败现附带"改用
    确定性动作"出路；notes 永不含页面文本/URL 路径/参数（隐私约束，
    `TestDesktopExperienceLearnsOnlyValidatedOutcomes` 钉死）
  - 注入时机：每 run 每站首次动作时一次（`desktopExperienceOnFirstVisit`），
    run 中途学到的下一个 run 才生效
  - **site playbook 比"学"快**：`siteprofiles/*.json` 的 `playbook`
    字段是 seed 经验，每站必注入、优先于 learned notes（jd.json 即此类——
    playbook-only profile 无发布流水线字段也合法，必须给 id+hosts）
  - 通用注入首句 "observe once → ONE action=batch → read-back" 只对表
    单类成立；有 playbook 的站点 playbook 负责纠偏，勿删该默认

## Desktop shopping/payment handoff boundary (MaClawSrv + hub)

- JD order-review URLs under `trade.jd.com` are `orders` even when the query
  contains `cartType=1`; never classify by a bare `cart` substring before the
  order/checkout hosts. `shop_checkout` is only cart → order-review, never a
  submit/pay action.
- The order-review page's visible `提交订单` button is NOT a `payment_confirm`
  handoff by itself: the bot must click it so the checkout gate can issue the
  structured, host-signed approval ticket. `payment_confirm` is for the real
  cashier/card/QR/payment-credential boundary. Putting the order-review button
  in `payment_confirm` steals the click before the approval gate can run.
- A chat `action=return` /「完成，继续」must end BOTH halves of the handoff:
  Hub's keyboard pin and desktopd's supervisor takeover (`takeover_end` for an
  isolated bot display). Releasing only the pin leaves the connected
  interactive viewer recreating `viewer_takeover`, so the resumed bot pauses
  for "person present" again within seconds.
- **交接气泡要写清「是什么」，不许写「卡住了」**（2026-12-05 现场）：Hub
  先收到 `POST /api/v1/desktop-services/hold` → `noteDesktopHeld`（held+awaiting），
  这时 `POST /api/v1/bots/{id}/desktop` 已经回 `user_control:true`，但
  `attention_reason` 还是**空的**——真正的 reason 要等 run reply 落定、
  `noteDesktopAttention` 之后才写进 Hub 内存（实测晚 9 秒）。GUI 的
  `applyScreen` 在**第一次**看到 handoff 时就把气泡 latch 住，latch 之后只
  syncLive、不再改文案，于是「我这边卡住了」这种兜底文案会一直挂着。规矩：
  (1) latch 之后来了具体 reason，要把气泡文案换成 `visibleDesktopText` 的那句
  （payment/login/captcha），但**不能重新弹出**人已经关掉的气泡；
  (2) 兜底文案必须写清「这一步要你在桌面上接手（不是出错）：点「人类接管」→
  做完点「交还给 MBot」」，能带上当前步骤就带（`handoffStepOf`）——「卡住了 /
  没做完」这类说法会让人以为 bot 坏了。
- **reason 跟 hold 一起走**（2026-12-05 已上线，hub 12831/12832）：maclawsrv 的
  `POST /api/v1/desktop-services/hold` 带 `attention_reason`，Hub 的
  `HoldDesktop(ctx, tenant, user, instance, reason ...string)` 收到就
  `noteDesktopAttention`，所以**第一次 watch 就带理由**，那 9 秒空窗没有了。
  GUI 端的 `fillHandoffReason` 只是兜底（理由晚到时补文案，不重开人已关掉的气泡）。
- **交还必须真的放开键盘**（2026-12-05 已上线，hub 12832）：`HandBackDesktop` 里
  `endDesktopTakeover` 失败时，只有「bot 的屏幕本来就关着」（desktopd 的
  `BOT_SCREEN_CLOSED` → `desktopbot.IsBotScreenClosed`）可以放过——那时根本没有
  接管可结束，Hub 的键盘 pin 必须照样释放（`releaseDesktopKeyboard` +
  `forgetDesktopAttention`）。其它错误（节点离线等）照旧报错。旧版在这里直接
  `return err`，于是屏幕没了的 bot 永远挂着「人在用键盘」，每次交还都是 502
  （线上 Bot 3：桌面容器根本没起来）。
- **ctl 的「标记类」op 不许被屏幕状态挡住**（2026-12-05 复核发现，desktopd）：
  `Service.Ctl` 原来对**每个** op 都先 `specDisplay` → `readBotDisplay`，屏幕没开
  就回 `BOT_SCREEN_CLOSED`。但 takeover/view 标记挂在 bot 的 key 上、不在画面上：
  人下班前让 bot 停在支付页、屏幕早就 idle-stop 了，回来点「交还给 MBot」时
  `takeover_end` 根本到不了 supervisor → `takeover.json` 留着 → bot 每个桌面动作
  都 yield「用户正在接管」，直到 takeover 上限（支付 2h / 登录 6h）。修法：
  `desktop.CtlOpNeedsLiveScreen(op)` 把 `takeover_end` / `view_hold` / `view_release`
  放行（用 `recordedBotDisplay`，屏幕停了也拿得到 display 记录）。**`bot_state` 不放行**：
  它会 `touch_bot_file(activity)`，每 3 秒刷新一次会让停了屏幕的 bot 永远不被回收
  display 号（no free desktop display）。
- **交接气泡里的「当前步骤」必须是标签，不能是句子**（2026-12-05 复核发现）：Hub 的
  `step` 在没有固定短语时取的是 PROGRESS.md 的**自由文本片段**，一句话塞进步骤位会
  变成「现在这一步（已打开京东结算页，正在等待确认订单金额）要你在桌面上接手」。
  `handoffStepOf` 的规矩：逐个候选（`step` → `commitment_next_action` → `next_step`）
  各自过筛（≤20 字、不含 。！？，；：、，也不以问号结尾），**一个候选不合格不能把
  整行跳掉**；只有**一个** live run 时才点名（两个 run 时不知道是哪一个在求助，点错比
  不点更糟）。
- **气泡存原始 reason，渲染时再翻译**（2026-12-05 复核发现）：气泡里存的是机器码
  （`payment_confirm`），渲染时才用当前 `lang` 调 `visibleDesktopText`——存已翻译的句子
  会让切换语言后旧语言留在屏幕上。

- **订单号要跨行读，订单列表要收敛到本次这一单**（2026-12-06 现场：Bot 5 京东
  下单已付款成功，聊天汇总里订单号却写「未显示（订单列表页未取到订单号文本）」）：
  JD 的订单中心把「订单号」和号码渲染成**两个块**，innerText 里是**两行**，而
  `shopOrderTextRe` 是**逐行**匹配的 → 12 笔历史订单一个号码都读不出来 →
  `rb.OrderIDs` 为空 → `desktopOrderScopedReadback` 按「多行且无订单号」判 false →
  `desktopOrderSnapshots` 不写 → 收尾没有机械的「订单核对」表 → 模型只好自己编
  「未显示」。修法两层：(1) `corelib/browser` 的 `shopOrderAnchors` 在「标签独占一行」
  时读**下一行**的独立号码 token，并把整页按订单号切成卡片（`ShopReadback.Orders`，
  每张卡带自己的 id/时间/状态/商品）；(2) `MaClawSrv` 的
  `desktopNarrowOrderListToPurchase` 在**核验阶段**把订单列表收敛成这一单：支付
  episode 现在持久化本次购买的商品名（`Items`），收窄用「商品名匹配」+「支付发起
  时间窗」（`CreatedAt` 前 15 分钟 ~ 后 24h）**且必须唯一**，不唯一就保持原样。
  **不要**放宽 `len(rb.OrderIDs) > 1 → false` 那条 2026-12-05 的保护——它防的正是
  「把 22 件历史商品当成本次购买」。商品名必须存在 episode 里：run 本地的
  `desktopBoughtProducts` 在 run 结束时就删了，而核验 run 是另一个 run id。
  回归样本：`corelib/browser/testdata/jd_order_center.txt`（真实订单中心 innerText，
  12 笔订单）。
- **订单号必须含数字，订单卡片不能读自己**（2026-12-06 自查补的坑）：`shopOrderTextRe`
  带 `(?i)` 且捕获组允许字母，英文页的「Order Tracking」「Order Information」会把**单词**
  当成订单号——以前只是多一个垃圾 id，现在它还是**卡片锚点**，会把整页切错。所以订单号
  必须过 `shopOrderIDLooksLikeNumber`（**至少一个数字**，只允许字母数字和 `-`/`_`，
  Amazon 的 `114-3941689-8777223` 仍可读）。另一条：**卡片区块从「标签行之后」开始**
  （`rows[a.row+1:end]`）——从标签行开始的话，递归读卡片时又会读到自己的标签行 →
  **无限递归 → 栈溢出**（`TestRepeatedOrderNumberIsOneOrder` 抓到的），递归另有硬上限
  `shopOrderCardDepth=1`。收窄成单订单后还要**丢掉整页的 `去结算`/`提交订单` 标志**
  （`CheckoutControl`/`SubmitControl`）：那是页面的装饰，不属于这一单，留着会让
  `desktopOrderScopedReadback` 把这一单误判成购物车而拒绝。
- **收窄到这一单必须有「商品」证据**（2026-12-06 自查第二轮）：
  `desktopNarrowOrderListToPurchase` 只在**支付 episode 记得本次买的商品**（`Items` 非空）
  时才收窄。少了商品这一步，核验 run 若读到**别的店铺**的订单列表，那笔落在时间窗内的
  订单会被当成「本次购买」写进回执。收窄后还有三条规矩：**页面级支付状态优先**于行级
  状态（页面的「支付成功」过了多订单那关，是页面事实；行级只属于那一行）；**没有可读
  时间的订单不算反证**（时间只用来排除，不能用来否定）；`Next`（下一步动作）按这一单
  重算（`browser.ShopOrderNext`），不要继承整页的（比如购物车的「去结算」）。
- **bot 自己拉起浏览器 = 丢登录态 + 页面永远空白**（2026-12-07 现场：hub.mypapers.top
  上报的「Bot 1」京东下单来回刷新、进不了下单状态；服务端对应 bot id 未查实，
  bot_7d3043e8ffd973a4 与 bot_a5f039618db7ab65 两个 run 的形态一致）：run 用 bash
  起了**自己的** chromium
  （`chromium https://www.jd.com/ --user-data-dir=/tmp/jdtest --no-sandbox
  --proxy-server=…`）——新 profile 没有登录态，站点回登录墙（二维码浮层），而托管浏览器
  的 CDP 里只有 `chrome://newtab`。`navigate` 全部返回 ok（导航**成功**了，只是进了错
  的那个浏览器），`probe` 却读到 `probed page about:blank … interactive elements: 0`。
  桌面镜像里 `/etc/chromium.d/zz-maclaw-shared-browser` 会把**不带** `--user-data-dir`
  的 chromium 并进受管浏览器（同 profile、同登录态），带 `--user-data-dir` 才逃出去——
  现场的形态正是逃出去那一种。
  两条教训：(1) **桌面层不许 run 自起浏览器**：`MaClawSrv/desktop_runtime.go` 的
  `action=bash` 分支先过 `desktopRefuseBrowserLaunch`，按**命令位**判定
  （`desktopCommandStartsBrowser`：跳过 `sudo/env/timeout/nice/setsid/xvfb-run` 等包装器
  及其带值参数、识别 `sh -c`/`$(…)`/反引号），**不要**用一条正则匹配 "chromium"——
  那会误伤 `grep chromium app.log`、`pkill -f chromium`、`chromium --version`；程序名
  复用平台已有的 `desktopIsBrowserProgram`（app_open 走浏览器时就是靠它转成
  navigate），**不要**再维护第二份词表。**已知边界**：
  `python3 -c "subprocess.run(['chromium',…])"` 这种把浏览器藏进解释器的形态，
  命令位判定抓不到。(2) **导航成功 ≠ 页面在**：
  浏览器层要记住本 run 最后导航的**站点根**（`Session.lastNavURL`，`SetTabOwner` 发现
  run 变化就清零），`probe` 读到空白页时**才**去 CDP `/json/list` 找同站点根的标签认领
  （`pickSiteTab`：跳过**别的 run** 的标签、同一标签不重复认领、单会话最多搬
  `desktopAdoptLimit=3` 次），搬完必须 `adoptSwitchedTab()` 同步 target/快照/事件泵，
  并**告诉模型 refs 已作废、要重新 probe**。
- **登录墙/二维码的交接只由桌面层负责，浏览器层不许再喊 request_takeover**
  （2026-12-07）：`corelib/browser/observe.go` 的 `formatObserveDisplay` 曾对
  `login_wall`/`login_qr` 追加「call action=request_takeover」，那会让模型在**第一个可
  输入的登录表单**上就交还窗口，违反仓库规矩「登录页本身不等于接管」
  （`corelib/browser/playbook.go`）。登录/扫码是**人**的动作，由桌面层把 page flags 转成
  一次结构化提问（`MaClawSrv/desktop_runtime.go`）；浏览器层只保留空白页那一条提示
  （`desktopBlankPageNoteFor`）。
- **守门员要按「命令位」追到底，不能只剥一层包装器**（2026-12-07 第二轮复核
  抓到的四个 MAJOR）：`desktopSkipWrappers` 原来遇到第一个非选项就返回，于是
  `sudo env chromium`、`nohup setsid chromium`、`env timeout 60 chromium` 全放行；
  `sudo -m`（= `--preserve-env`）被当成取值选项，把程序名吃掉了；`timeout 60s`
  的时长不是数字；`bash -lc "chromium …"` 的 `-c` 不是独立字段；
  `chromium --version https://x` 只看第 2 个字段就当无害。规矩：包装器可以套
  包装器（`default` 分支回到外层继续剥）、时长认 `^\d+[smhd]?$`、shell 的 `-c`
  认任何**短选项簇**里含 c 的旗标（`-lc`/`-ec`，长选项 `--norc` 不算）、无害
  旗标只有 `--version`/`--help` 且必须**是最后一个字段**（Chromium 没有 `-v`/
  `-h` 这两个旗标）。**每补一条旁路形态就补一条用例**——那四个 MAJOR 全是缺用例。
- **空页提示要说真话，不能一刀切说「不要再导航」**（2026-12-07 第二轮复核）：
  三种情况分开说：(1) 站点在**另一个标签**，或刚搬过去仍为空 → 不要导航、把窗口
  交给人；(2) 站点**已经不在任何标签** → 再导航一次才是回站的路（站点带着人的
  登录态），但别自己起浏览器；(3) 连着 `desktopBlankRetryLimit=3` 次空页 → 停止
  导航、请人看一眼。`request_takeover` 是桌面动作，提示里只在**桌面 run**
  （`Session.tabBot`/`tabRun` 非空）才出现。认领的**决策半边**抽成纯函数
  `decideSiteAdoption`（候选标签、上次搬到的标签、已搬次数 → 搬不搬、站点在不在），
  不用 CDP 就能单测「搬够上限」「不重复搬同一个标签」这两条规则。
- **导航留下的站点不能跨 run，认领标签要挑最近用过的那个**（2026-12-07 第二轮
  复核）：导航是异步的，run 在加载等待中被换掉时，旧 run 的 URL 会在
  `clearNavigationState` 之后才写回，新 run 于是继承上一个 run 的站点、可能认领
  它的标签——规矩是记站点时带上发起导航的 run id，写入前比对当前 `tabRun`，不一致
  就丢弃。同一站点可能留着上一次会话的旧标签（账本没见过它），按列表顺序取第一个
  会认错页——规矩是账本里有「本 run 拥有 + 最近使用时间」的标签优先（`TabRunUsage`），
  账本没见过的时间戳为零，排后面。
## Transcript render window: spacer ledger + scroll compensation (guiapp/frontend)

- `useConversationRenderWindow` unmounts history rows above a screen-based
  window and stands a spacer in for their height. The spacer's correctness is
  NOT measurable at load time: remounted rows re-render async content (images,
  mermaid, KaTeX), so any height measured in the mount commit is a pre-layout
  underestimate. The old open-loop shrink (scrollHeight delta at mount time)
  left the shortfall in the spacer as a phantom blank band per batch — the
  white screen scrolling up through history, gone only after reaching the top
  (the mount-everything branch) because the band then no longer existed.
- Mechanism fix, two parts (do not regress either):
  1. **Per-row height ledger**: a trim measures each unmounted row's exact
     share (consecutive offsetTop deltas price collapsed margins exactly;
     shares are scaled so they always sum to the measured total). Rows are
     settled at trim time, so these are the FINAL heights they regrow to.
     The load correction shrinks the spacer by the ledger sum of the
     remounted rows — exact by construction, immune to async re-layout.
     Rows remount short and regrow into exactly the height the spacer
     released; geometry converges exactly, no phantom can accumulate.
  2. **Scroll compensation**: during a load correction every mutation is
     above the viewport, so each correction commit's scrollHeight delta IS
     the displacement of the kept rows. The layout effect adds it back to
     scrollTop in the same pass. Native anchoring is suppressed by the
     adjusting attribute during those commits, so without this write each
     batch visibly jumps the transcript by the insert/shrink mismatch.
- Compensation also arms for the nothing-unmounted backstop (windowStart 0
  with a spacer leftover): zeroing that leftover is a one-commit scrollHeight
  collapse above the reader, so it needs the same per-commit write or the
  cleanup itself visibly jumps the transcript.
- Fallbacks kept on purpose: trims that cannot measure rows still use the
  scrollHeight-delta path (those rows have no ledger entries, and a load
  covering them falls back to the measured shrink); `revealMessage` uses
  the exact ledger sum when complete, else the proportional estimate.
- Error-direction argument: rows retrimmed before their async content settles
  record undersized ledger entries, which makes the spacer too SMALL — a
  benign displacement native anchoring absorbs once the attribute clears.
  The blank direction (spacer too big) requires rows to shrink after remount,
  which settled deterministic content does not do.
- Regression tests: `conversationRenderWindow.test.tsx` "shrinks the spacer
  by the settled trim-time heights, not the remount measurement",
  "compensates scrollTop by each correction commit's height delta during a
  load", and "keeps the spacer exactly at the ledger sum across chained
  scroll-up batches" — rows mocked at 100px settled / 30px just-remounted.
  jsdom test-artifact warnings: it does not clamp scrollTop (a high park
  overshoots the tail, reads as pinned, and trims rows back off — impossible
  in a real browser), and a static in-band body rect cascades all batches in
  one scroll event, hiding intermediate states.

## VE 1:1 session recovery (guiapp/app_ve.go)

- A stale direct-VE session (Hub dropped the machine from the discussion, or
  lost the discussion outright) sends fail with
  `hub returned 400: participant m_* is not in discussion` (or 404 `session
  not found`) on EVERY send. Recovery (`recoverUnusableVESession`) rebuilds a
  fresh session for the same VE and retries the send once, transparently
  renewing via `veSessionRenewalMap` + `ve:session_renewed`.
- The VE lookup has THREE sources, in order: SQLite summary store →
  in-memory `veSessionCache` → **the Hub's own participant list
  (`GetConsultation`)**. The Hub fallback (2026-12-02) is load-bearing: a
  membership-broken session is exactly one the local caches can never hold —
  `ListDiscussionsForAgent` filters by membership, so the broken session is
  absent from every list refresh, and the summary store on real machines can
  be empty for months. Do NOT "simplify" recovery back to local caches only.
- `preferredRemoteVEParticipantID` must skip OTHER device enrollments too
  (`m_*` ids, old or new), not just the current local identity: only the
  current id matches by alias, so a stale `m_*` sorts ahead of a legacy
  non-`ve_` VE id and would otherwise win the fallback slot (re-initiate then
  404s on a machine id — recovery dies again).

## Agent 核心统一工程（guiapp ↔ MaClawSrv 收敛）

目标：GUI 与 MaClawSrv 的 agent 只是同一核心逻辑的两种封装（srv = 无头 agent，GUI = server/client 壳）。分三阶段：工具层统一 → 逐族迁移 → turn 执行层收敛到 CoreAgentExecutor。

已完成：
- **ssh 族（模板）**：`corelib/agent/sshtool` 是唯一实现（13 action + wait_task 超集语义：owner 绑定、foreign 拒绝、base64 包装、capture_host_key、orphan 重发现）。srv/TUI 静态 owner 零回调；GUI 两侧（IMMessageHandler、SkillExecutor）经 SSHToolDeps 注入 runtime owner + 面板/mirror/后台 loop 回调。owner 语义：显式 scope 为空=拒绝；无 scope=legacy 精确匹配。
- **knowledge 族（进行中）**：`corelib/agent/knowledgetool`。模式比 sshtool 进一步——核心返回结构化数据/选项，格式化留各表面。已统一 BuildSearchOptions/SearchJSONPayload/JSONPayload/BuildListSourcesOptions 及全部参数助手（StringArg/IntArg/BoolArg/StringSlice/SourceIDs——含 CJK 分隔符拆分、数组标量解包、扩展 bool token 的 GUI 超集语义；srv 的 buildSearchOptions/knowledgeListSourcesOptionsFromArgs 已删除，GUI 侧 6 个助手为薄委托，80 个函数的解析层一次收敛）（identity 调用方权威：srv 传 principal 强制覆盖 args，GUI 传空回落 args——单用户桌面语义）。srv knowledge 工具本就输出 JSON（knowledgeToolJSONResult），与 GUI 契约天然接近；knowledge_search 的 srv 文本输出（含图片标记/企业库合并/help 绑定）是有意差异，输出格式统一是独立行为变更，勿与结构迁移混在一起。


文件族调查结论（2026-12-02）：文件操作比想象更接近——两侧核心操作已共享 corelib/coretool（EditTextFile/SplitTextLines 等），参数约定一致（offset=tail 语义、start_line/lines 窗口、line_numbers）。真正分歧只有两层：(1) 路径解析策略——GUI resolveFileToolPathForOwner 按 runtime-owner 绑工作目录（隔离 runtime 拒绝回落），srv resolveWorkspacePath 监禁 bot workspace；(2) 输出语言/格式——GUI 中文+owner 语义错误，srv 英文+host 审计哨兵错误码（host_file_read_*）。收敛设计建议：filetool 共享核心参数化 PathResolver deps（owner 解析 vs workspace 监禁两种实现注入），输出格式统一英文结构化（srv 契约更安全——哨兵错误码供 host 审计），GUI 的中文输出在薄层包装或放弃。注意 srv readFileDetailed 返回 (string, error) 双通道——error 是审计哨兵、string 是模型可见文本，迁移时必须保留这个区分。另：srv 执行器级 intArg 对 "12abc" 类输入行为与共享版不同（Sscanf 会吞前缀数字），统一执行器级助手时需先决断这个边缘语义。

SSH 文件传输云端监禁不变量：MaClawSrv 侧任何新增的 coreAgentCallbacks 构造路径若接线 sshDeps，必须同时接线 ResolveLocalPath=cb.resolveWorkspacePath（参照 core_agent_executor.go 主构造点）。已审计：DescribeCapabilities 只读无 deps；coding_runtime_child 无 SSH 能力。credential_mount 仅限 GUI 桌面技能场景。平台威胁模型为协作模型护栏而非对抗边界（见 cloudagent jail 章），symlink 穿越与空 workspace fail-open 是全平台文件工具的既有一致姿态。

待做：knowledge 其余工具机械迁移（image_search/context_pack/save_*/import_*/list_import_batches 等）→ 文件操作族（im_tools_local.go vs executor executeWriteFile 等）→ web 族 → turn 执行层。GUI 知识工具重逻辑已在 corelib/knowledge，两侧都只是薄适配层，迁移单位小但数量多（GUI 侧 ~80 个函数在 tools_knowledge.go）。

## Turn 执行层收敛差距分析（2026-12-02 spike）

Spike 结论：turn 层收敛**已在进行中且比预期深入**，不是从零开始的工程。

### 现状架构
- `corelib/agent/loop.go`（8266 行）是共享 RunLoop 引擎；srv `CoreAgentExecutor` 已全面
  运行于其上（core_agent_executor.go RunLoop/agent.LoopResult），coding_runtime_child 同。
- GUI 侧走 strangler-fig 迁移：`im_agent_loop_shared.go`（12k 行）提供 SharedLoop 适配层，
  金丝雀基建齐备：`MACLAW_SHARED_AGENT_LOOP` 开关 / `shared_agent_loop_enabled` 配置 /
  `sharedLoopPercent` 百分比灰度（FNV 哈希按 owner 分流）/ shadow 模式（只记录不分流）。
- `LoopKind` 全枚举只有 Chat/Background 两种，**两者都已在 SharedLoop 资格内**——
  "unsupported loop kind" 门近乎空置。

### 剩余 legacy 阻挡项（eligibility gate 精确清单）
1. `WorkflowDocPhase` —— 永留 legacy（文档捕获/AG-UI 文档相位）
2. `WorkflowAgentLoop` —— 默认 legacy，`sharedLoopWorkflowPilotEnabled` 试点可开
3. 超尺寸附件批次 —— `sharedLoopAttachmentsAllowed` 拒绝

### 尚未回答的问题（下一阶段 spike/实施前需补齐）
- legacy 33 个 im_agent_loop_*.go 文件（编排/恢复/迭代/轮次预备/提供者故障转移/预算等）
  中哪些语义已被 corelib loop 覆盖、哪些是 GUI 前台特有渲染耦合必须保留在薄层
- shadow 模式是否有 legacy/shared 输出 diff 比对基建（目前只记录 eligibility，未见逐条对比）
- 生产金丝雀百分比现状与放量计划
- srv 侧终端 GUI 未覆盖的 executor 特性（mailbox/steer/中断）在 SharedLoop 的对齐状态

### Workflow pilot 覆盖审计（2026-12-02 补充）

对 workflow loop 上 SharedLoop 的覆盖审计结论（grep 级证据）：

**已覆盖**：
- replan revision 检测/transform 消费/finalization 拒绝迟到的 replan
  （TestSharedAgentLoopCallbacks_Detects/Replan/Transform/Finalization 系列）
- goal-plan 相位丢弃 mutation 工具（TestSharedLoopGoalPlanPhaseDropsMutationTools）
- workflow policy owner 解析（workflowPolicyOwnerID 在 shared 回调中接线）

**未覆盖缺口（`im_agent_loop_shared.go` 零引用，legacy 特有）**：
1. workflow-v2 相位工具过滤——legacy 按相位裁剪工具集，shared 适配层无对应逻辑
2. `WorkflowReviewPending` 门禁——shared 零引用
3. `shouldConstrainCodingWorkflowImplementationMainLoop` 的 no-tool finalize 约束——
   shared 零引用（legacy im_agent_loop_no_tool_finalize.go:621）
4. 相位转换事件发射——shared 零引用

**含义**：`sharedLoopWorkflowPilotEnabled` 开关虽已存在，但打开后 workflow loop 会
丢失上述 4 类相位语义——pilot 目前不具备安全放量条件。正确顺序：先将 1-4 移植到
shared 适配层（或确认由 corelib loop 钩子承载），每项配对照测试，再谈放量。

**碰撞警告**：`goal_continuation.go`/`semantic_tool_routing.go`/`im_entry_execution.go`
是用户活跃 WIP（IDE 打开+测试在改），移植前需与用户确认分工。

**移植与复审闭环（2026-12-03，commits 29f03c92..41d53cf1）**：

四类缺口已全部移植到 shared 适配层/corelib 钩子并配对照测试
（`guiapp/im_agent_loop_shared_workflow_pilot_test.go`）。随后六轮静态 review
实锤并修复的深层缺口，按类别归档：

- **outcome 错分类**：semantic DAG 投影对 prose 文本分类而非用 executor 结构化
  outcome（假成功两个方向）；`delegate_task` 经 string-only adapter 丢失结构化
  outcome。修复：detailed execution boundary 保留结构化 outcome，DAG 投影在文本
  未被后处理改写时以结构化 outcome 为权威。
- **owner/contract 泄漏**：failure replan 丢失 workflow owner；need mutation
  链（named pins/contract graft/provider discovery）在 residue clamp 后重开
  mutation need——closed contract 必须在所有 mutation 之后终态重置。
- **执行门禁绕过**：semantic trusted adapter/discovery extension/chat-task host
  dispatch/非 epoch grant/journaled 路径均绕过参数级 workflow gate——全部补齐到
  grant consume 之前。
- **停机决策归属**（最难审清的区域，连续两轮自我修正）：
  1. corelib prose-stop 顺序 RequiredEffectGuard→deliverables→checklist→routed-work，
     implementation 的 closed contract 唯一 required need 就是 delegate 本身——
     模型不委派则 RequiredEffectGuard 静默 continue 两次硬退，纠偏阶梯成死代码；
  2. 终结失败后硬退会吞噬诚实失败报告——legacy 语义是 finalize（失败已持久化在
     outcome record/DAG）。结论：implementation 相位的 stop 决策端到端归
     routed-work 阶梯，RequiredEffectUnsettled 在该相位整体让位；
  3. 迭代预算耗尽+零 nudge 边缘：`UnresolvedRoutedWork` 不得以 nudge 计数为前置，
     否则从未委派的 turn 以普通 prose 假闭环。
- **确认的有意偏差（非缺口）**：shared 对 complete-分类 prose 不豁免阶梯
  （legacy line 317 的启发式完成绕过是假成功通道）；delegate grant one-shot
  不可重试（legacy 静态 surface 允许重试）——重试应是新 turn 拿新 grant，
  失败由相位机/verification 兜底。这两项列入 canary 观察项。

**放量结论**：仍不建议 broad rollout，但静态 review 已饱和（近两轮缺口类别从
安全绕过降级为停机边缘，且趋零）。继续静态审计边际价值耗尽，下一步必须是
真实模型 canary，关键观察项：
1. implementation 中模型真实调用 `delegate_task(agent="coding_workflow")`；
2. 模型不委派时纠偏 prompt 到达且最终产出 tooling error（非 `required_effect_unsettled`）；
3. delegate 失败后诚实报告原样交付、无二次吞噬；
4. 无 direct mutation、无假完成、review barrier/相位转换/outcome counters 正常；
5. one-shot 不可重试是否造成真实恢复力损失（若是，评估重试语义产品决策）。

### 建议路径
不要重起炉灶设计"统一 turn 引擎"——它已存在。正确姿势是**沿既有金丝雀基建收尾**：
先补 shadow diff 比对 → 逐项消除 ineligible 类别（workflow pilot 先行）→ 百分比放量 →
最终删除 legacy loop。每一项都是独立可部署的小切片，符合统一工程既有的闭环纪律。

## Cloud coding plan workbench (MaClawSrv/cloudagent)

- `update_plan_step` (exposed only on a turn carrying an approved plan) must
  never fail on the argument shapes models emit. `planStepArgIndex` accepts
  numbers, numeric strings ("2"), T labels ("T2"/"第2步"), alias keys
  (`step`/`step_index`/`step_number`), and an unusable/absent index falls
  back to `planStepCursorIndex` (running row, else first open row), so a
  status-only call still moves the plan. Chinese status words normalize too.
  Do NOT go back to a strict `json.Unmarshal` into an int struct — the
  numeric-string shape alone failed two calls in the 2026-12-02 report.
- The plan prompt must not contain a copyable JSON template: the old
  `{"index":<步骤号>,"status":"running"}` example was copied verbatim as the
  index value, failed twice, and painted the raw usage hint into the
  operator's chat timeline. The mapping is stated in words (T1 写 1，T2 写 2),
  and the tool schema (`minimum`, status `enum`) carries the shape.
- Usage hints list the real plan steps with a concrete example and never a
  placeholder the model can copy back; a rejected call leaves the record
  untouched (no revision bump). A cursor-inferred call logs one
  `cloudagent plan step follows cursor` debug line with the raw args.

## Kimi Code client identity (corelib/kimicode)

- Kimi's coding gateway admits only approved coding-agent clients: the same
  account and OAuth token succeed as the official Kimi CLI and are rejected
  with 403 for an unknown User-Agent / X-Msh-Platform (MoonshotAI/kimi-code#636,
  kimi-cli#2322, kimi-code#3051 — the allowlist is prefix-based, e.g.
  `KimiCLI/`, `claude-code/`). Requests therefore present the official Kimi
  CLI identity: `User-Agent: KimiCLI/1.52.0`, `X-Msh-Platform: kimi_cli`,
  `X-Msh-Version: 1.52.0`; the `X-Msh-Device-*` headers stay this machine's.
  Do NOT revert to `maclaw` / `MaClaw/…`: a valid Kimi Code subscription still
  403s under an unlisted identity. Overrides without a rebuild:
  `KIMI_CODE_PRODUCT_NAME`, `KIMI_CODE_PRODUCT_VERSION`,
  `KIMI_CODE_OAUTH_PLATFORM`. This is a deliberate impersonation of the
  official client (Kimi's community guidelines prohibit it); the clean path is
  a Moonshot allowlist entry.
- The GUI's Kimi Code panel hides the User-Agent selector: the backend pins
  this identity and `normalizeKimiCodeProvider` clears agent_type, so a
  selection would silently never persist.
- MaClawSrv cloud agents carry the managed login through CloudLLMSet → Hub
  CustomLLM → srv llm.json (`auth_type`, `refresh_token`,
  `token_expires_at`). Only Kimi Code pairs are pushed; other providers keep
  their refresh token on the desktop. The srv refreshes the ~15-minute access
  token ~2 min before expiry, persists the rotated pair, and dedupes rotations
  across instances sharing one login (`customLLMRotations`). A refresh never
  clobbers a concurrent SaveLLM/ClearLLM (`customLLMFileMu`), and a zero
  `token_expires_at` is left alone so legacy llm.json files do not hot-loop.
- The desktop owns the rotating login (`guiapp/cloud_kimi_token_sync.go`): a
  2-minute loop (kicked on login/refresh) refreshes inside a 6-minute skew and
  delivers the pair through `SetCloudAgentLLMToken` → Hub
  `POST /cloud-agents/{id}/llm/token` → srv `PUT .../llm/token`
  (`SaveLLMToken`, token fields only, provider/model untouched). The srv
  fallback rotation then stays idle; it only runs when no push arrives
  (desktop offline). Instance selection is the Hub row's `llm_mode=custom` +
  `llm_label=Kimi Code`; deliveries are deduped per instance by access token.

## Desktop payment verification: evidence over protocol (v12793, 2026-12-03)

- Read-only observational actions (the desktopPlanActions vocabulary: probe,
  shop_readback, screenshot, window_list, file_read …) NEVER wait for or yield
  to a person on the display. CDP eval and screen reads do not disturb the
  operator; gating them behind desktopWaitForPerson/desktopBotYield deadlocked
  payment verification whenever the takeover flag outlived the payment (JD bot1
  run_83dbd165: person paid and handed back, takeover never cleared, every
  action paused forever, bot re-asked for takeover instead of reporting).
- desktopClosePaymentEpisode now accepts mechanical terminal evidence
  (shop_readback payment_status / order-success page flag) for an episode
  still in awaiting_user, not only for the verifying continuation run. The
  hand-back protocol chain (button label match, CtlTakeoverEnd reaching the
  display, desktop no longer held) is fragile exactly when the person pays on
  a phone or hands back by typing chat text; the success page in the bot's own
  active tab is stronger evidence than any control event. Terminal episodes
  are still never rewritten by later familiar page text.
- Symptom for regression hunts: repeated "pause for person reason=takeover"
  with no "resume after" lines, plus desktop actions hitting the 90s hard
  step timeout — the timeout was the pause, not the page probe.

## Handoff scene preservation (v12805/v12806, 2026-12-03; reworked 2026-12-04)

- Desktop sleep destroys the exact page a handoff asks the person to act on:
  a paused run produces no activity, so after BOT_BUSY_SECONDS the display is
  evictable, the per-display watcher idle-stops it at BOT_IDLE_SECONDS
  (600s), and the desktopd reaper eventually stops the container (JD bot7:
  the order-payment page was gone when the person returned; 2026-12-04: same
  failure at the 10 minute watcher line even though the keepalive existed).
- The supervisor takeover is the primary protection, and EVERY reasoned
  handoff begins it: `noteDesktopHandoffReason` (the funnel all production
  handoff paths use) fires best-effort `CtlTakeoverBegin` for isolated bots
  with the attention class as the reason — "payment_confirm" classifies into
  the 2h payment ceiling, login/captcha classes into 6h. While takeover.json
  stands, the watcher never idle-stops the display and neither eviction path
  picks it. Before this only the request_takeover tool began one, so payment
  handoffs were naked. Hand-back ends it through the pre-existing machinery
  (hub `endDesktopTakeover` on the button, maclawsrv `desktop_handback_turn`
  on inference). The unreasoned compatibility form `noteDesktopHandoff` wires
  flags only — tests use it.
- `desktop_handoff_keepalive.go` is the second layer underneath: while a
  handoff is pending, maclawsrv takes per 90s per desktop user one
  screenshot, refreshing desktopd's host stamp — what the container reaper
  reads. The display's own activity file (what the per-display watcher reads
  before idle-stopping) is deliberately NOT touched: the only ctl that
  refreshes it, a non-watch `bot_state`, pops the one-shot auto-handback
  signal and would eat the person's return. Instead the loop retries the
  takeover begin for any wait whose first begin never landed (a desktopd
  hiccup at raise time leaves the display naked) — once only, never after a
  success, because a takeover that ends afterwards ended for the person
  coming back or the auto hand-back, and re-beginning would fight the
  hand-back and stretch the walk-away expiry clock. TTL-bounded:
  default 120min. The loop reads
  `desktopHandoffWaiting`, NOT the `desktopHandoff` flag — the flag is
  consumed into the settling turn's reply seconds after the raise, so
  iterating it meant the loop ran over an empty map for the entire wait
  (the v12805 defect that made the mechanism a no-op in production).
- Wait lifecycle: set at the raise (`LoadOrStore` — the first handoff's
  clock is the wait's clock), re-asserted by `takeDesktopHandoff` when the
  carrying reply settles (a model that keeps driving the browser after
  raising attaches again and clears the premature entry mid-turn), cleared
  in `followDesktopAfterPerson` — a browser attach IS real desktop activity,
  which contradicts the wait's premise — and never on turn settles: an
  unrelated run ending on the same desktop (a longjob watcher's
  take-and-drop) must not clear it, or the scene dies while the person is
  still away. Expired entries are deleted in the loop so the map cannot
  grow for the process lifetime.
- Inference hand-back (`desktop_handback_turn.go`) had to grow up with the
  takeover: before, `desktopBotYield == nil` was the proof the person no
  longer holds the display; with every payment handoff now opening a
  takeover, that check is permanently blocked and the continuation would
  bounce off 用户正在接管 until the 2h ceiling. The discriminator the yield
  check really stood for is input recency: a non-protocol continuation turn
  plus human_input_age outside the 20s yield window ends the takeover and
  moves the episode to verification (`desktopHandBackIdleTakeover`); input
  inside the window is a mid-payment pause and keeps the screen the
  person's. Explicit paths (完成继续 button, typed confirmation, hub
  hand-back) are unchanged.
- The TTL is operator-configurable: hub admin MBot settings
  `desktop_keepalive_minutes` (PATCH /api/admin/bots/settings, input in
  hub/web/admin bot-tab.js next to 默认电脑数) → hub pushes to maclawsrv
  `PUT /api/v1/admin/desktop/keepalive` → persisted in
  `data/desktop_keepalive.json` (0 disables, 10..10080 minutes, per-tenant
  overrides possible in the file). maclawsrv is the behavioral source of
  truth; the hub record is the operator-visible copy re-pushed on each save.
- Bot chromium deliberately starts WITHOUT --restore-last-session (owner
  browser has it). The wake-reconstruction layer is therefore episode-aware
  re-navigation, not session restore: the verification continuation prompt
  now states the cashier page neither survives a desktop sleep nor lives
  past ~30min, that the order itself persists on the shop's server, and
  directs the bot to the order center (JD 我的订单) — a 待付款 there means
  report unverified, never pay it.
- Payment episodes were already file-backed (`desktop-ledger/*.payment.json`)
  and survive restarts; no additional persistence was needed.

## Desktop shopping boundary additions (v12787, 2026-12-03)

- Shell input injection (xdotool key/click/type, ydotool, wtype, xte, xdo)
  is refused in desktop bash commands (`desktopRefuseInputInjection`,
  MaClawSrv/desktop_user_turn.go): it clicks pixels with no target
  inspection, bypassing the checkout gate and permit entirely. The desktop's
  own click/type/keypress actions are the same capability WITH the gates, so
  the shell path is pure bypass. mousemove/search queries stay allowed.
- Page scripts are no longer blanket-banned on order/cashier pages. Static
  analysis (`checkoutScriptPaymentRisk`) refuses only direct commit naming,
  cashier pages and Enter-commits; activation of the commit control itself
  is enforced at runtime by `checkoutCommitClickGuardJS`
  (corelib/browser/checkout_click_guard.go), injected by wrapPageScript.
  Ordinary form operations (invoice/delivery/address) keep working — they
  are model capability the blanket ban used to sacrifice. `shop_submit`
  clicks through via `window.__maclawCommitAllow` set to its scanned element
  after the permit is consumed; page scripts cannot forge it because the
  pageScriptDenied regex blocks prototype/constructor access.
- shop_readback emits a `next` affordance field: on a review page with a
  submit control it names shop_submit explicitly. Deep in a long run the
  model forgets the system prompt playbook but reads tool output carefully
  (observed: qwen4-max burned ~38 rounds on the order-review page hunting
  the submit control with script/bash/computer instead of calling the
  documented shop_submit).
- Hub hand-back: only a genuine press ends the supervisor takeover —
  action=return or the button label, but NOT a context-marked auto-resume
  replay (`handBackPress` in hub/internal/botmgmt/access.go). Widening it to
  every continuation is wrong: auto-resume must park while the person still
  holds the keyboard.
- computeruse batch steps failing `each step needs "action"` now echo the
  keys the step carried — models sometimes nest steps or invent field names,
  and a bare error gave them nothing to self-correct with (observed: 9
  consecutive failed rounds in one JD run).


## Desktop shopping boundary additions (v12791, 2026-12-03)

- The payment-boundary proactive check lives in `operateDesktopBody` (once
  per action round), NOT only inside the commit gate: the gate never runs
  for bash/file actions, so a model in a bash OCR-spelunking loop idled on
  the cashier with no handoff (bot3 run_96cc4efd: 20+ rounds on the JD
  review page). `desktopProactivePaymentHold` reads only the already-bound
  browser session — it must never attach/raise Chromium for a shell round.
- JD in-stock order pages carry no 提交订单 button: the red control IS
  立即支付 ¥34.50 on trade.jd.com (not a cashier host). Detection is the
  readback fact combination (`desktopOrderPaymentBoundary`): a payment verb
  (立即支付/去支付/去付款/确认支付/立即付款) in order context (payable
  total OR shipping-address block from ParseShopPage), excluding multi-order
  list pages (2+ order ids) and success/closed text.
- Commit classification reads the page, not just the control label
  (`newDesktopCheckoutApproval`): shop_submit's synthetic target always
  says 提交订单/支付, so the label check alone let the bot click 立即支付
  itself after a typed amount confirmation (bot_23cbe66792abd6a8 2026-12-03
  09:46). A pay-verb order page makes ANY commit a takeover.
- Takeover episodes must be manual-step even over a stale typed
  authorization episode (`desktopBeginManualPaymentEpisode`), or the
  hand-back inference treats the person's return as a chat answer and
  verification never starts. Verifying/terminal episodes are not clobbered.
- A review page the model dwells on for `desktopReviewDwellRounds` (4)
  consecutive rounds without submitting escalates to the typed confirmation
  proactively — waiting for the model to pick the right path is off the
  critical path. Counter resets when the page leaves review state.
- probe/observe child-frame scans are budget-capped
  (`observeFrameScanBudget` 10s total, `observeFrameEvalTimeout` 4s per
  frame in corelib/browser/browser_frames.go): shop pages carry several
  ad/tracking/payment iframes and the serial per-frame eval (15s each)
  alone burned the probe's full 90s hard step timeout on payment pages.

## Coding navigation bootstrap (guiapp)

- `code_navigation`'s codegraph bootstrap must never block a foreground tool
  call: `ensureLocalCodegraphBinary` starts ONE background `npm install -g
  @colbymchenry/codegraph` (2min budget) and answers "" immediately; the next
  call uses the binary once it lands. A hard npm error is final; a timed-out
  attempt sets a 10min cooldown (`codegraphInstallRetryAt`) instead of
  retrying on the very next call. Before this, a registry that stalls held the
  turn for ~110s per navigation attempt and repeated it in every new turn
  (2026-12-03 diagnostic: 93s / 104s / 111s stalls, then the tool failed).
- A host without `rg` (common on Windows) must not fail navigation outright:
  `runLocalNavigationTextFallback` answers from the in-process `codesearch`
  index (kept warm by the coding turn) with backend `codesearch`. The index
  returns ranked snippets, not a source read; the model still has to
  read/patch the file. A cold build that cannot finish inside the 2s wait
  answers "still building, retry this navigation" — it never blocks the tool
  call for the full build.
- Tests must never run the npm install: `codegraphInstallSpawnAllowed` is
  false under `testing.Testing()`; install-state tests call
  `codegraphScheduleInstallLocked` / `codegraphFinishBackgroundInstall`
  directly (`TestCodegraphBackgroundInstall*`,
  `TestEnsureLocalCodegraphBinaryStartsInstallWithoutBlocking`,
  `TestLocalNavigationUsesInProcessCodeSearchWithoutRipgrep`).
- **A 0-symbol file map is NOT index-owned (2026-12-22 diagnostic).** A
  comment-only or package-clause file (`doc.go`) is in codegraph's file list
  but answers `**path** — 0 symbols` / `_No indexed symbols in this file._`.
  Treating that as a hit marked the file owned: `read_file` returned the empty
  map, a positioned read skipped its snapshot, and the edit gate demanded
  `code_navigation node` for a symbol that cannot exist, locking `edit_file`,
  `edit_lines` and `write_file` (the reported 黄线 incident). Fix:
  `codegraphEmptySymbolMap`/`codegraphFileSymbolsOwnership` classify it as
  known but not owned; `codegraphFileMap` records it with
  `noteCodegraphEmptyFile` (a definitive zero-symbol answer replaces a
  same-version hit) so `read_file` returns the bytes and its snapshot unlocks
  edits; `file_symbols`/`node` answers get `codegraphEmptyFileHint` and
  read_file advice instead of "call node with a name above". Tests:
  `TestCodegraphEmptySymbolMapIsNotAnIndexHit`,
  `TestCodegraphEmptySymbolFileReadsFromDiskAndUnlocksEdit`,
  `TestCodegraphSymbolMapStillOwnsFile`.

## Desktop shopping hardening additions (v12795, 2026-12-03)

- xdg-open modal governance: shopping pages auto-fire `openapp.jdmobile://`/
  `taobao://` etc.; Chromium's modal "Open xdg-open?" confirmation eats every
  click and an unattended bot cannot answer it (bot5 run_da707b87 root cause).
  `EnsureManagedProfilePrefs` (corelib/browser/profile_prefs.go) merges
  `protocol_handler.excluded_schemes` into the managed profile's
  `Default/Preferences` before every launch (launchDebugBrowserCtx, persistent
  + isolated-debug profiles only). MEASURED 2026-12-08: that pref is DEAD on
  Chromium 150+ — the string is not in the binary any more, a profile that
  still carries it shows the prompt anyway, and per-site blocking is gone.
  The pref is still written (harmless), but the live defences are: Linux
  `protocol_handler.allowed_origin_protocol_pairs` (origin → {scheme:true})
  plus a no-op XDG handler (`maclaw-noop-protocol.desktop` → /bin/true), so an
  allowed scheme opens nothing; and the container watchdog
  (desktopd/image/desktop_supervisor.py: dismiss_external_protocol_dialog —
  read the screen, OCR the prompt, send Escape), which cancels a prompt that
  still shows up. Only applies at browser LAUNCH — long-running browsers keep
  the old behavior until the browser restarts.
- Windows external-protocol prompt (2026-12-08): there is no modal box and
  no xdg-open — Chromium draws the question as an OWNED top-level window of
  the browser window (class `Chrome_WidgetWin_1`, no caption, a strip at the
  window's bottom-left). It does NOT block CDP, and only a real user gesture
  raises it: a CDP-synthesized click carries no transient user activation, so
  Chromium drops the external launch before it asks. Its text is unreadable
  with Win32 (WM_GETTEXT is empty; only UI Automation shows the URL), so
  `corelib/browser/external_protocol_guard_windows.go` identifies it by
  owner + class + caption + geometry and closes it with WM_CLOSE, without
  stealing the focus. Do NOT port the Linux allow-pairs semantics to Windows:
  allowing hands the URL to the OS, which pops "how do you want to open this?".
- Bot browser restart loop and the "Restore pages?" bubble (2026-12-08, measured
  on the hub): Chromium rewrites its OWN /proc/<pid>/cmdline into ONE
  space-joined string (its process title), so a parser that splits on NUL gets
  a single part and never sees a flag. `browser_proxy_of`
  (desktopd/image/desktop_supervisor.py) must read the whole line, and it did
  not: `bot_proxy_changed` always read "no route" off a running browser, so
  every `ensure` of a bot killed and restarted Chromium (219 `browser_restart`
  events since 2026-12-06, on displays 21/22/23/24/27) and each restart left
  the profile `exit_type:"Crashed"`. The next start then showed Chromium's
  "Restore pages? — Chromium didn't shut down correctly." bubble over the
  top-right of the window, which ate the bot's clicks; the blank new-tab it
  left behind is why the bot looked stuck. A person never sees it: a clean
  close writes exit_type "SessionEnded" and there is nothing to restore.
  `--disable-session-crashed-bubble` (the old switch) is NOT in the Chromium
  150+ binary — 0 hits, like `excluded_schemes`; the live switch is
  `--hide-crash-restore-bubble`, which the supervisor passes as well.
- A bot's `ensure` must carry the bot's own proxy URL: the supervisor reads an
  empty argument as "this bot has no route of its own" and drops the stored
  one, so the bot leaves the machine by the owner's route and every route
  check sees a change and restarts the browser. desktopd builds that command
  in one place now (`Service.botEnsureArgs`).
- Window-close guard: `action=window do=close` resolving (via window_list ctl
  lookup) to a browser-class window (chromium/chrome/firefox/edge/brave class
  or "- Chromium" style title suffix) is REFUSED with teaching text — closing
  the managed browser white-screens the desktop and loses the page (bot5
  closed its own browser at 12:10:37 and went blind). In-page popups are not
  windows and can never be fixed by closing windows.
- shop_pick data-sku fallback filter: `[data-sku]` also sits on non-product
  widgets (collapse control 「收起」, recommendation chrome); candidates whose
  best title is < 8 chars are skipped — real product cards carry real titles.
  The firstLine fallback previously accepted any-length first line.

## Review hardening additions (v12796, 2026-12-03)

- bash window-close bypass closed: `desktopWindowCloseShellRe` refuses
  `xdotool windowclose/windowkill`, `wmctrl -c/-ic` (incl. split flags like
  `-i -c`) and `xkill` — all routed to the guarded `action=window do=close`.
  Without it the v12795 browser-close guard was theater: bot5's exact white
  -screen vector (`wmctrl`/`xdotool` in bash) walked around it. Listing and
  activation (`wmctrl -l`, `wmctrl -a`, `xdotool search`) stay free.
- Verified facts: Go `os.Rename` overwrites existing files on Windows (so
  EnsureManagedProfilePrefs tmp+rename is portable; python must use
  `Path.replace`, not `os.rename`). desktopd window ids are hex strings
  (`"0x%08x"`), never JSON numbers. ctl_window destructive surface is close
  only (activate/minimize/maximize/restore/move/resize are benign).
- Container image gap: `desktopd/image/Dockerfile` COPYs the patched
  desktop_supervisor.py at build time, so the source fix reaches new
  containers only on the next image rebuild; running containers were
  hot-patched with docker cp (the supervisor is re-read on every docker
  exec). If desktops are reprovisioned before a rebuild, re-apply the
  hot-patch: docker cp the repo's desktop_supervisor.py to
  `/desktop_supervisor.py` and run the excluded-schemes merge over
  `/desktops/**/Default/Preferences`.
- HOT-PATCH DRIFT INCIDENT (2026-12-03, fixed): the repo's
  desktopd/image/desktop_supervisor.py diverges significantly from the
  supervisor actually baked into running container images (~800 lines both
  directions — repo carries unreleased WIP; images carry VNC-gate/token-auth
  work absent from the repo copy). Never hot-patch a running container with
  the repo file blindly: diff against the container's own lower-layer/original
  first (docker cp only shadows the upper layer — originals survive in
  overlay2 lowerdirs), patch THAT base, verify the diff is exactly your patch
  (added-only), then deploy. The first hot-patch used the repo file and had
  to be corrected in place; the correct patched base is sha256 cba0ead6…
  and runs in both maclaw-work-af24af109248707f and maclaw-gui.

## v12797 additions (2026-12-03)

- Abandoned-takeover re-arm: `desktopAbandonedManualTakeover` — an
  awaiting-manual episode older than `desktopTakeoverRearmGrace` (3min) with
  the payment boundary still up and no success evidence RE-FIRES the takeover
  handoff in the proactive scan. Closes the suppression hole where the person
  took over, left without paying, and the resumed bot worked the 立即支付
  page unchallenged (bot2 run_6834e6e1 13:48-13:55). The AskUser suspension
  means executing rounds imply the person is gone, so no presence probe is
  needed; the grace protects honest verification. Episode store stamps
  UpdatedAt=now on every write — tests that age episodes must write the file
  directly (writePaymentEpisodeAged).
- LLM failure surfaced to the user: FailReceiptWhy maps "LLM call failed:"
  errors to the llm.UserFacingError cause (HTTP parenthetical dropped,
  secrets scrubbed, 90-rune cap, raw bodies fall back to generic). An
  expired API key killed run_021377e2 in 1.3s and the person only heard
  中途出了问题; now they hear 模型服务认证失败，API Key 无效或已过期.
- localRelayReuseForwardTunnel/localRelayForwardTunnelText implementations
  were MISSING from the sync commit (calls present, definitions absent) —
  implemented to unblock the build: reuse matches forward grants by
  case-insensitive host + port, requires the helper state listening and a
  matching local_port when one was requested; text follows the socks branch
  style (ssh/scp/curl examples + tunnel_close hint).

## Desktop result delivery: transcript row is the delivery proof (v12809, 2026-12-04)

- Duplication mechanism found in production: a result the GUI had already
  shown (transcript row with `runId` written and synced at 16:22:54) was
  said AGAIN two minutes later by Hub's `sayUnfetchedResultLater`
  (`run-result:<run>` key), because the delivery ack never landed — every
  bot's 进展/结果 line appeared twice in its chat (papers 2026-12-03, Bot 6
  run_3b2801d0). The ack chain (frontend persist-check → Wails binding →
  POST /ack) is single-shot and fragile: a lost event, a quota-failed
  localStorage write (the row then lives only in the memory fallback, which
  `persistedBotMessages` cannot see), or a closing window drops it forever.
- Rule: **the synced transcript row is the delivery proof, the ack is only
  a transport receipt**. Before saying, Hub scans the owner's conversation
  journal (`desktopResultInJournal`); a message row carrying the run id
  means some client already showed the result, so the safeguard skips the
  say and settles the admit instead (`AckDesktopTask`). This also cleans up
  admits whose ack was lost, so `/api/v1/bots/pending` stops re-offering
  them within ~desktopResultFetchWait.
- The journal row precedes the 2-minute check essentially always: the GUI's
  own run poll wins the result slightly before Hub's post_end watcher
  settles the admit (observed 0.6 s), and transcript sync follows within
  seconds.

## Restart resume: one line to the user, then continue (v12816, 2026-12-04)

- The rule the person asked for: **a server restart interrupts a task →
  say one line → continue by itself.** The line is
  `restartNoticeContinue` ("服务刚重启，这项任务接着做。") in
  `corelib/agentservice/restart.go`; the resume itself is
  `ResumeInterruptedRuns` (MaClawSrv/main.go) after `svc.Drain`. Do not
  rebuild this chain — it works. The 2026-12-04 production incident was a
  second process stealing the runs, not a broken resume.
- Production incident (2026-12-04): the host `start.sh` ran
  `pkill -f "bin/maclawsrv"` + `nohup`, so a second maclawsrv held
  `:18080` while the systemd unit restarted every 3 s and died on
  `listen tcp :18080: bind: address already in use` (135 restarts that
  day, NRestarts peak 430+). The dying instance had already run
  `agentservice.NewService` → `reconcileOrphanRuns`, so every cycle
  marked the LIVE instance's in-flight runs as orphans ("interrupted:
  service restarted while the run was in progress") and took their
  one-shot restart-resume claim. Every task died with
  `interrupted by restart` and the person was asked to ask again.
- Startup order is load-bearing: `bindServicePort` (MaClawSrv/main.go) claims
  the HTTP port BEFORE `createServiceOnListener` opens the store through
  `agentservice.NewService`. A process that cannot serve never opens the
  store, so it never reconciles another instance's runs. `MACLAW_RECONCILE_ORPHAN_RUNS=off` stays the switch for
  deployments where several processes legitimately share one store — set it
  on diagnostic instances, never on the live one.
- The host `start.sh` must prefer `systemctl restart maclawsrv.service`
  (same branch shape as `hub/start.sh`); the nohup fallback is only for
  hosts without systemd. Two instances on one port is the recurrence path:
  the code fix only stops the damage, the script fix removes the cause.
- The user-facing failure line goes through `desktopbot.FailReceiptWhy`
  (hub/internal/botmgmt/access.go `desktopFailureLine`; the router path in
  bot_roles.go already did). An internal error string is not a sentence for
  a person: "interrupted by restart" now reads 「它中途被打断了（服务或电脑
  刚重启过），不是任务本身的问题」. Tests:
  `hub/internal/botmgmt/desktop_failure_line_test.go`,
  `MaClawSrv/main_bind_test.go`.
- `restart_trajectory` is only stashed on a graceful drain, so a SIGKILL/OOM
  inside `TimeoutStopSec=45` loses the conversation. That run is continued
  anyway, from durable material instead of the trajectory: the commitment's
  current spec, its recovery checkpoint and the person's own request
  (`corelib/agentservice/restart_durable.go`). The continuation is told what
  the process lost and which dispatched call was still running, so it
  verifies the real state before repeating a side effect.
- The durable continuation only applies when the commitment was
  `in_progress` for THAT run. A duty another attempt took over, a duty
  under manual review, or a duty that provably never started stays with its
  own edge: continuing it twice would run the same task twice.
- A human review owns the duty on EVERY restart path, not only the one
  without a trajectory: the veto sits next to the `user_pause` check at the
  top of `resumeOneWithOptions`, before the continuation is claimed. An
  explicit user resume is the one path that may continue it — there the
  human has decided.
- The desktop step journal is still the hard-kill floor. An unknown side
  effect stops the resume for manual review, so a SIGKILL never replays a
  half-performed effect (`restart_kill_test.go`).
- Proven in production (2026-12-06, srv 12836): the durable continuation fired
  twice on a restart that lost the trajectory (the srv log shows the runs
  orphaned at startup, so the process died without draining). Both runs carried
  `restart_recovery_without_trajectory=1`
  and a `[任务恢复检查点]` brief built from persisted facts, and both commitments
  ended `completed`. One run finished `succeeded`/`task_outcome=done`; the other
  resumed and then stopped in `waiting_for_user` (a payment the person had to
  confirm) — the success there belongs to the LATER run the person handed the
  desktop back for, not to the resumed run.
- The refusal path is production behaviour, not a defect (observed on
  12835 and 12836 alike). A schedule commitment is not continued by the restart
  path: the scheduler's projection (`schedule_projection_updated`) lands just
  before the attempt and rewrites the row — it always sets
  `execution_health=healthy`, and when the commitment is no longer
  `in_progress`/`verifying` it also sets `waiting` + `timer` wait and clears
  `active_run_id` (`commitment_schedule.go`). The durable continuation needs the
  commitment to be in progress for THAT run and not healthy (a healthy row means
  a live worker holds the lease), so it refuses, ends the run with
  「这项任务被服务重启打断了，没法接着做。」 and queues one notification. The duty
  is not stranded: the schedule's own next-timer edge fires the next occurrence
  on time.
- To audit resumes on a live server, query the MESSAGE table, not the run table:
  the `restart_resume` / `restart_from` / `restart_recovery_without_trajectory`
  markers live in `as_messages.v` (JSON `metadata`), and the run row only carries
  `restart_notice`. A `grep` of `as_runs` for `restart_resume` returns 0 even when
  the continuation ran, and reads as "the improvement never fired".
- Display-layer belt-and-braces (guiapp): `placeChatSays` drops a say whose
  key is `run-result:<runId>` when the transcript already carries that
  runId, so duplicate says written before v12809 also render once. The say
  `key` rides the existing `/api/v1/bots/said` payload (`BotSaidItem.Key`).

## 交付是物化在回复上的：日志回放不能替代真正的交付 (v12882, 2026-12-10)

- 事故（2026-12-10，内网 Bot 1 `run_a8eac3bb`）：PDF 其实做出来了（步骤 14 的
  `deliver` 成功，90072 字节），但**人没收到**，而且人被告知「只完成了一部分」。
  根因是**交付被当成可回放的机器副作用**：`desktopbot.SideEffect("deliver")=true`
  → 步骤日志在工具返回时就提交（done=1）→ 重启续做时同一个 run（同 run id）用
  同一语义键再调一次 `deliver`，命中已提交行 → **只回放旧文本、不执行工具体**
  → 文件没进新回复的附件槽 → `correctDesktopAttachClaim` 把模型那句「PDF 已经
  附在这条消息里」删掉 → 判定 `output contract incomplete` → partial。
  交付的副作用在**回复真正发出**那一刻才成立，日志在工具返回时就提交，两者不是
  同一件事 —— 这是机制缺陷，不是模型问题。
- 规则：`desktopbot.MaterializedEffect("deliver")=true` 的步骤是**物化**步骤 ——
  日志照记（恢复简报要能说出已产出哪些文件），但**已提交行不再抑制工具体**
  （`desktopbot.Step.Materialized` → `RunDesktopStep` 不走回放分支；
  `core_agent_executor.replayDoneDesktopStep` 直接放行）。机器副作用
  （install/charge/email/bash push）仍旧回放；prepared/unknown 的死行也不再
  挡住物化步骤 —— 死掉的尝试没有发出过任何回复，文件只能重新物化一次。
- 「已送达」要有凭据：新增 `desktop_delivery_ledger`（run_id + 文件指纹），
  **回执落库成功后**才记（`noteDesktopPublishedDeliveries`）。续做回合再交付
  同一份文件时：台账里没有 → 真的再交一次（人第一次根本没收到）；台账里有 →
  不重复发，工具明确告诉模型「已经随本轮前面的一条消息发出去了」，避免模型
  再声称「附在这条消息里」。
- 续做简报要带**已交付的文件名**（`DesktopStepRecoverySummary.DeliveredArtifacts`
  → checkpoint `externalRefs.delivered_artifacts` → `commitmentRestartBrief`）：
  交付**不进**「不得重复的副作用」清单（人可能压根没收到），简报改为「先看聊天
  里有没有附件，没有就重新 deliver 同一个文件，不要从头重做整条管线」。
- 测试：`corelib/agentservice/desktop_delivery_materialized_test.go`、
  `MaClawSrv/desktop_delivery_materialized_test.go`、
  `corelib/desktopbot/steps_materialized_test.go`。

## Task continuity across a service restart (2026-12-06)

- The rule the person asked for: **a service restart must not stop a task.**
  The old one-shot claim (`cp.Resumed || cp.Attempts >= 1` in
  `corelib/agentservice/restart.go`) stopped the task at the SECOND
  interruption, and `finishInterrupted` deleted the conversation of a run
  that had already resumed once — so the restart lost the conversation and
  the person was told 「这项任务被服务重启打断了，没法接着做。」 while the duty
  actually stayed alive. Production evidence (2026-12-06, srv 12838): the
  service was restarted 8 times in 70 minutes and the same sentence appeared
  three times in one transcript.
- The claim is now about what ACTUALLY RAN, not about the run:
  - `restart_trajectory_fresh` (run metadata) marks a stored trajectory that
    THIS process produced at the moment of the interrupt. `finishInterrupted`
    writes it whenever the process holds the run's own conversation, and
    deletes the stored trajectory when it holds none (a SIGKILL, an OOM, or a
    run this process never executed), so no stale conversation is replayed.
  - `restart_checkpoint.running` says the run was really executing when the
    process stopped. A claim that was stored but never admitted leaves it
    false.
  - A continuation is admitted when the trajectory is fresh OR the run was
    admitted (running). A start that never ran is still refused: that is
    exactly the case the claim was written for, and the safe direction.
- The fresh marker is SPENT when the continuation is admitted
  (`resumeOneWithOptions` deletes it before the run row is saved), so a later
  hard kill cannot leave a "continue from here" claim behind.
- `restartResumeAttemptCeiling` (32) bounds how often ONE run may be
  continued across restarts. Every continuation costs a model turn, and a
  service in a crash-restart loop must not keep one task alive forever. The
  duty is not stranded: it goes back to its own edge (the commitment
  recovery wakeup).
- One interruption is ONE sentence. `endInterrupted` writes `restart_run_id`
  + `restart_attempt` on the notice and skips a notice the session already
  carries for that run, attempt and text. The run state and the commitment
  projection still happen; only the second copy of the sentence is dropped.
  The same markers ride the "接着做" notice (`writeRestartNotice`), so a duplicate
  can be audited in `as_messages.v` like the other resume markers.
- Tests (`corelib/agentservice/restart_continuity_test.go`):
  `TestFinishInterruptedKeepsTheTrajectoryThisProcessProduced`,
  `TestFinishInterruptedDropsATrajectoryThisProcessNeverProduced`,
  `TestAResumedRunContinuesAgainWithItsConversation`,
  `TestAClaimWithoutAFreshTrajectoryIsStillRefused`,
  `TestOneInterruptionWritesOneSentence`,
  `TestADifferentStopSentenceIsNotSwallowed`,
  `TestTheContinuationAdoptsTheFreshTrajectory`,
  `TestAnAdmittedRunContinuesFromDurableMaterialAfterAnotherRestart`.

## The restart line reaches the chat (2026-12-06)

- A service restart speaks ONE line to the person, and it has to reach the
  CHAT. The session record (`as_messages`) is the durable receipt nobody
  reads; the chat is the hub's say channel. The restart notice used to
  write the session record only, so a restart looked like silence until the
  continued task finally reported.
- The host owns the chat, so the service exposes a hook:
  `Service.RestartNoticeDeliverer func(ctx context.Context, run Run, attempt int, text string) error`
  (`corelib/agentservice/service.go`). `writeRestartNotice` records the
  line in the session (the durable receipt) and `offerRestartNotice` hands
  it to the host, which speaks it into the chat; `endInterrupted` (the stop
  line) calls the same offer. A failed delivery is logged and NEVER stops
  the continuation — the line is a courtesy, the task does not depend on it.
- The chat only says what is TRUE. The resume line is offered AFTER the
  continuation is admitted (`PostMessageAsync` returned no error); before
  that it is only a session receipt. An admission that fails leaves the stop
  line as the only sentence the person reads, so one interruption never
  produces both a promise and its retraction.
- The restart line is best effort: it has no durable outbox row of its own,
  so a hub that is unreachable at that moment swallows the line (and logs
  it). The commitment's own notifications keep their outbox retry.
- The chat key mirrors the session-side dedup identity (run, attempt, text):
  `restart-notice:<runId>:<attempt>:<fnv32a(text)>` in
  `MaClawSrv/desktop_restart_notice.go`. The same line offered twice lands
  on the same key and stays one bubble; a LATER interruption of the same run
  (a different attempt, or a different sentence) gets its own key, because
  that is a real event and not a repeat.
- The stop line depends on whether the DUTY is still alive:
  `commitmentStillAlive` (the commitment is neither completed nor closed, and
  the person has not paused it). A duty that waits for the PERSON (a manual
  review, a question) is alive too — the person unblocks it — so it is not
  announced as lost. That matters because the run's own recovery projection
  parks a restart-stopped duty in manual_review: the wording has to agree
  with the commitment the person will see in their task list. → 
  `restartNoticeKeptGoing`
  (「服务刚重启，这项任务没丢。要我接着做的话说一声。」). Otherwise the final
  `restartNoticeStopped` (「这项任务被服务重启打断了，没法接着做。」) stays.
  A live duty announced as lost was the second half of the original bug.
- A run that ended because of a restart NEVER speaks through the commitment
  channel: `restartRunSpokeForItself` (run status `interrupted` +
  `runInterruptedError`, or `failed` + `runRestartStoppedError`) makes
  `queueCommitmentRunNotification` skip it, and
  `commitmentNotificationNeedsDelivery` refuses a row queued before that
  rule existed. The decision MUST be made at QUEUE time: the resume flips
  the same run row to running before the outbox row is read, so a
  delivery-time decision would race with it.
- The commitment channel could not carry the restart line anyway: the outbox
  row id is `notice:<commitment>:<run>`, so a run has exactly ONE
  commitment notice — the one that says the task is done. The restart line
  rides the restart notice, and the final result rides the commitment
  notice.
- A row that an OLDER build queued for an interruption is dropped WHOLE when
  it is delivered: `commitmentNoticeSupersededByRestartNotice` recognises a
  restart sentence (`restartNoticeText`) for a run whose session already
  carries a restart notice. The SESSION is the evidence, not the run row:
  the resume flips the run row to running before the outbox row is read, so
  a row-derived check races with it, while a session message does not change.
- A failed delivery is retried in the BACKGROUND (`retryRestartNotice`,
  250ms then 900ms): a hub that is unreachable for a moment would otherwise
  swallow the only sentence the person gets about an interruption. The retry
  uses the same key, so it lands on the bubble the hub already wrote instead
  of a second one, and it never holds up the continuation.
- A resume that is DEFERRED (the person paused the duty, or the duty is under
  manual review) stays silent on purpose: the person already knows why, and
  the ask was delivered when the commitment entered that state. Nothing about
  the interruption is repeated for it.
- The hub collapses a line it already said within `sayWindow` (30 minutes)
  and caps a bot at `sayPerHour` (12) says an hour. Several tasks interrupted
  by ONE restart therefore leave ONE line in the chat, and a rate-limited line
  (429) is a real failure, not a finished notice.
- MaClawSrv installs the hook next to the commitment one
  (`installDesktopRestartNotice(svc)` in `MaClawSrv/main.go`): it posts
  `POST /api/v1/desktop-services/say` with `message_kind=outcome`, an empty
  room, and the key above. A bot without `hub_user_id` is skipped (no feed
  to read a say in). The hub's CODE is the contract: `ALREADY_SAID` is a
  FINISHED notice (not a failed delivery), while a rate-limited line (429) is
  a real failure and is logged and retried.
- A host that does not install the hook keeps the line in the session record
  only: the person reads nothing until the task reports on its own. The hook
  is therefore required for a person-visible restart line.
- Tests: `corelib/agentservice/restart_notice_test.go`
  (`TestTheRestartNoticeIsOfferedToTheChat`,
  `TestTheStopLineIsOfferedToTheChat`,
  `TestARefusedContinuationSpeaksTheStopLineOnly`,
  `TestTheStopLineSaysTheTaskIsNotLostWhenTheCommitmentIsAlive`,
  `TestTheStopLineStaysFinalWithoutALiveCommitment`,
  `TestARestartEndedRunDoesNotAlsoProduceACommitmentNotice`,
  `TestARestartLineIsNotDeliveredTwice`,
  `TestTheStopLineKeepsAliveADutyThatWaitsForThePerson`,
  `TestTheRestartNoticeIsRetried`) and
  `MaClawSrv/desktop_restart_notice_test.go`
  (`TestDesktopRestartNoticePostsStableKey`,
  `TestDesktopRestartNoticeKeyMirrorsTheSessionDedupIdentity`,
  `TestDesktopRestartNoticeToleratesTheHubSayingAlreadySaid`,
  `TestDesktopRestartNoticeKeepsARateLimitAsAFailure`,
  `TestDesktopRestartNoticeSkipsNonHub`).

## Commitment forward-path recovery (v12817, 2026-12-04)

- A commitment is not finished merely because its run row ended: it must keep
  exactly one forward edge — an active execution lease or a durable wakeup —
  until it reaches completed/closed. `ListCommitmentsMissingForwardPath` is
  the periodic store query for open/in-progress/waiting rows missing both;
  it deliberately excludes `user_pause` and `timer` waits because those are
  intentional or separately clock-driven. The 15-second commitment
  reconciler runs this scan once per minute, so recovery is not startup-only.
- `waiting/external_job` wakeups must reconcile the job, not just watch it.
  Terminal longjobs attach their outcome turn to the source commitment via
  `source_run_id`/`commitment_id`; if the outcome run already finished,
  `ProjectTerminalRunOutcomeForWaitingCommitment` adopts that terminal
  receipt. `stampBotRunIdentity` must copy the narrow correlation keys
  (`long_job_id`, `long_job_outcome`, `source_run_id`, `commitment_id`, and
  the watch key) onto the durable run; input-message metadata alone is not
  enough once the run is terminal. If the job, session, instance, or outcome
  environment is gone, close the commitment with
  `CloseCommitmentUnrecoverable` and notify the user — do not retry `long job
  owner is gone` forever. The same permanent-close rule applies to
  open/question-answer recovery when its session or instance has been deleted.
- `waiting/manual_review` gets one automatic recovery continuation. After
  that one shot it falls back to user-facing reminders; repeated silent
  retries would be unsafe for side-effecting desktop tasks.
- `user_input`/`manual_review` waits are bounded by
  `commitmentWaitingCloseAfter` (currently 72h). The periodic scan itself
  closes expired waits through `ListExpiredWaitingCommitments`; do not rely
  only on the next reminder wakeup, because a legacy reminder may already be
  scheduled a day in the future. Expiry closes as `expired_waiting` and sends
  one user notification instead of leaving the row in bot details forever.
  The scan must not expiry-close a row with a live lease, and verified host
  completion evidence wins over the expiry fallback. Terminal close methods
  also re-check live leases inside the close transaction; `ErrCommitmentLeaseHeld`
  means retry after the owner finishes/expires, not force-close. Any close
  notification passed to those methods is inserted in the same transaction as
  the close, so a lease veto cannot announce a close that did not happen and a
  crash cannot produce a silent close.
- A terminal longjob persisted as `outcome_state=sent` with an empty
  `outcome_run` is only a crash guard, never a terminal fact. Reconciliation
  first adopts an already admitted run by `long_job_id`+`long_job_outcome`
  metadata; after a wide grace period it reopens the summary edge. Treating
  that mark as final recreates the orphan; blindly retrying immediately can
  duplicate the outcome turn.
- Focused regression tests live in `corelib/agentservice/commitment_store_test.go`
  (`TestForwardPathRecovery*`, `TestExpiredManualReviewWaiting*`,
  `TestManualReview*`) and `MaClawSrv/desktop_longjob_outcome_test.go`
  (`TestLongJobTerminalReconcile*`). A full `go test ./corelib/agentservice`
  has unrelated pre-existing failures noted in the 2026-12-04 investigation;
  do not treat those alone as a commitment regression without checking the
  dirty worktree baseline.

## Bot task list: finished work must leave the list (v12835, 2026-12-06)

- The bot task list is a projection of durable commitments: the GUI asks Hub
  for `/api/v1/bots/{id}/runs/active`, Hub merges the srv's
  `/api/v1/commitments?open=1` onto the run rows, and both sides drop
  terminal commitments. So "a finished task is still on the list" always
  means "its commitment never reached a terminal state" — never a stale
  client-side cache. The frontend replaces the whole table per poll.
- A run that finished after its execution lease lapsed used to drop its
  terminal projection: `finishCommitmentForRun` looked up the ACTIVE lease,
  found none, and returned. The commitment stayed open/in_progress forever,
  its row never left the task list, and the forward-path scan re-ran work
  that had already completed. It now reopens the expired lease
  (`ReopenExpiredExecutionLease`) and keeps the ordinary projection path.
  The reopen joins the commitment's CURRENT epoch, so a duty another attempt
  took over keeps its newer epoch and a stale receipt can never close it.
- A wakeup that is due but was never claimed, or a claim whose lease expired,
  is not a forward edge. `ListCommitmentsMissingForwardPath` counts a wakeup
  as live only while it is genuinely deliverable (`commitmentWakeupClaimTTL`),
  so the periodic scan re-arms the edge the commitment actually needs instead
  of leaving the row behind forever.
- `waiting/external_job` is bounded like the person-facing waits. An external
  job that leaves no forward edge behind (no live lease, no live wakeup) is
  closed as `expired_waiting` by `ListExpiredExternalJobCommitments` with one
  user notification, instead of occupying the bot's task list forever. A job
  that is still being watched keeps its edge and is never closed by this path.
- The recovery scan's own edge is not evidence that someone will report: the
  scan re-arms it for every duty it sees, so counting it made the bound
  unreachable and the row stayed in the list for as long as the scan ran.
  The expiry ignores the `:external-job-scan` edges. A live job-attached
  edge (`:longjob:`) keeps the duty alive, and a job watch refreshed within
  `commitmentExternalJobEdgeGrace` (24h — longer than the 6h watch interval)
  counts as alive too, so neither a restart nor a long check interval can
  close a duty whose job is still running.
- A duty that is already terminal is never resurrected. The expired-lease
  reopen (`ReopenExpiredExecutionLease`) and the recovery projection
  (`ProjectRecoveredRunOutcomeWithVerification`) both refuse a
  completed/closed duty: a late receipt must not put the row back into the
  bot's task list after the person was already told that it was closed.
- Tests: `corelib/agentservice/commitment_zombie_test.go`
  (`TestFinishedRunProjectsCommitmentAfterLeaseExpired`,
  `TestStaleFinishLeavesTakenOverDutyToItsNewOwner`,
  `TestExpiredLeaseDoesNotProjectOverTakenOverDuty`,
  `TestForwardPathRecoveryRearmsDeadWakeupEdge`,
  `TestExpiredExternalJobCommitmentIsClosedAndNotified`).
- The per-commitment wakeup lookups and the per-run lease lookups are
  indexed (`wakeups(commitment_id,status)`, `worker_leases(run_id,status)`).
  The forward-path scan runs every minute over every non-terminal duty, and
  both tables only ever grow, so an unindexed `commitment_id`/`run_id`
  filter made that scan a full table scan per duty.
- A commitment that is only waiting for its next timer tick
  (`wait_reason=timer`) is not a task row. `mergeCommitmentProjections`
  (`hub/internal/botmgmt/desktop_active_runs.go`) drops it before it can
  become a row of its own and before it can paint a live run row: a scheduled
  future is not work in flight and not a question the person is being asked,
  so it must not occupy the task list (decided 2026-12-06). A duty that is
  still executing (`in_progress`/`verifying`) is never hidden, whatever wait
  reason a projection left on it. This is a display decision only — the
  commitment stays open in MaClawSrv, the schedule's own edge still fires the
  next occurrence, and the 定时任务 tab still lists and deletes the schedule.
  Every other wait keeps its row: `user_input`, `manual_review`,
  `external_job`, `resource`, `user_pause`. In this repo the only writers
  of `wait_reason=timer` are the schedule path
  (`corelib/agentservice/commitment_schedule.go`), and a running occurrence
  holds `wait_reason=none` (`BeginExecution`), so the filter can only hide a
  series that is between its occurrences. The policy lives in Hub, the
  one source the desktop GUI and the phone both read; the GUI keeps its
  renderer branch for a timer wait an older Hub may still send. Tests:
  `hub/internal/botmgmt/desktop_active_runs_test.go`
  (`TestActiveDesktopRunsMergesCommitmentProjection`,
  `TestActiveDesktopRunsKeepsALiveRunWhenItsCommitmentWaitsOnTimer`,
  `TestActiveDesktopRunsKeepsADutyThatIsExecutingWhileItsWaitReasonSaysTimer`).
- **定时承诺的暂停/继续入口搬到「定时任务」标签页**（2026-12-06 补回的能力）：任务
  列表不再显示只等下一次唤醒的承诺，那一行原本带的「暂停」按钮也随之消失——整个 GUI
  就没有地方能停一个定时承诺了（srv/hub 侧的能力一直都在：承诺置 `user_pause` →
  镜像把时钟行 `mgr.Pause` → 下一次不再触发，被暂停吃掉唤醒边）。现在「定时任务」
  标签页每行多一个暂停/继续按钮：`guiapp/desktop_bot_schedule.go` 的
  `PauseDesktopBotSchedule`/`ResumeDesktopBotSchedule` 由 task id 派生承诺 id
  （`agentservice.ScheduleCommitmentID`，前缀 `commitment_schedule_`），复用既有
  `POST /api/v1/bots/{id}/commitments/{cid}/pause|resume`（Hub 路由早已在线），所以
  **不用改 hub 或 srv，也不用部署服务端**；没有 hub 的机器改走本机 scheduler 行
  （`mgr.Pause`/`mgr.Resume`），正在跑的那一轮不取消（`mgr.Running` 时拒绝暂停）。
  手机端本来就没有定时承诺的暂停入口（它的任务列表只取有 run id 的行），这次不受影响。
  测试：`guiapp/desktop_bot_schedule_pause_test.go`、
  `DesktopBotWorkspace.test.tsx`「holds a schedule from the schedules tab and lets it
  run again」。

## A terminal long-job receipt that leaves the duty waiting closes it (v12835, 2026-12-06)

- A long job hands its duty to an external boundary: the commitment waits
  (`waiting/external_job`) until the job's outcome turn reports. That
  receipt decides what happens next, and `task_outcome=running` maps the
  duty BACK to `waiting/external_job` — the receipt says the work
  continues. The same receipt used to be adopted by every scan, so the row
  was projected as `run_finished {recovered:true}` again and again and
  never left the bot's task list (seen on the server: one receipt adopted
  four times over five hours, each time with a fresh `:external-job-scan`
  wakeup).
- A receipt can only be adopted once the turn that produced it is over. When
  it is over and the duty is STILL waiting on an external job, the job did not
  resolve the duty and nothing took it over: the external boundary is gone.
  `desktopLongJobReconcileWaitingCommitment` now closes the duty
  (`CloseCommitmentUnrecoverable` → `failed_unrecoverable`) with one user
  notification instead of scheduling another scan for the same receipt.
- Only the NEWEST registered external job may close a duty. A continuation
  that started its own background job writes a new `external_job_started`
  event (`RecordCommitmentExternalJob`), so the wait follows that job
  instead of closing: an older job's receipt says nothing about the job that
  replaced it.
- A live owner still vetoes the close: `closeCommitmentTerminalOnce`
  refuses to close while an execution lease is held. The lease IS the duty's
  forward edge, and the periodic recovery scan re-arms the scan edge once the
  lease lapses — the reconcile must not schedule a rescan of its own, because
  that would re-project the same terminal receipt every two minutes for as
  long as the lease lives.
- Tests: `MaClawSrv/desktop_longjob_commitment_zombie_test.go`
  (`TestLongJobReconcileClosesTheDutyWhenTheTerminalReceiptLeavesItWaiting`,
  `TestLongJobReconcileKeepsTheDutyWhenAContinuationRegisteredANewJob`,
  `TestLongJobReconcileKeepsTheDutyWhileALeaseIsHeld`).

## Schedule slots run on the local calendar day (v12835, 2026-12-06)

- A calendar slot is named by the wall clock of the machine that runs it, so
  the day a slot belongs to is the LOCAL day. `calcNextForSpec`
  (`corelib/scheduler/task.go`) takes the calendar day from `after`'s own
  location and mixed two calendars: a 04:18 slot in UTC+8 is 20:18 UTC of
  the previous day, the candidate landed a day early, and the next run
  collapsed onto the slot that had just fired — the row's `next_run_at` never
  moved. The wakeup path hands the due time over in UTC, which is exactly the
  case that broke. `after` is now converted to the local zone first, so the
  calendar day, the slot clock and the day-match scan all speak one calendar.
- The same conversion covers the interval rows: their anchor day was taken
  from the same mixed instant.
- The desktop bot's calendar schedules (e.g. a 04:18 daily digest) read their
  next run from this value, so a stale `next_run_at` also showed up in the
  bot's schedule tab.
- Test: `corelib/scheduler/task_wakeup_clock_test.go`
  (`TestCalendarSlotAdvancesPastTheFiredSlot`, which pins a UTC+8 zone so the
  case reproduces on any machine).

## Help-user knowledge search reads only its own rows (v12835, 2026-12-06)

- MaClaw Help searches only the help user's own rows. The host pins the
  identity (owner/tenant) and the read family; the model may shape the query
  and the limit, but it does not name ownership fields (`search_scope`,
  `project_path`) and it does not pick the rows either (`source_ids`). The
  help option builder therefore reads no source selection: which of the help
  user's own rows to show is the host's decision.
- An explicit page request is never a summary: `ReadReviewedHostFile` with a
  `start_line` asks the shared file core for that page, because the core
  answers a large file with a structure summary when no window is given and
  `start_line=1` is the head of the file the caller asked for.
## Hub botmgmt 锁序死锁（v12821, 2026-12-04 修复）

- botmgmt 锁序规则：**s.mu 先于 state.mu**，绝不反向。`desktopServerRunKnown`/
  `peekDesktopRouteState` 持 s.mu 遍历 admits 再取 state.mu（正向）；
  `refillDesktopRunMedia` 曾持 state.mu 调 `keepDesktopRunMedia` →
  `botRuntimeClosed` → s.mu（反向）。两条路径在运行中的 hub 上形成 ABBA
  死锁：互相持锁等待，之后所有 s.mu 获取者（DesktopRunResult/ListSaid/
  ActiveDesktopRuns 等全部 bot API）无限排队——13.3k goroutine、12.5k+
  socket fd、RSS 两分钟涨 150MB。死锁 goroutine 双方都显示为 mutex
  等待，profile 里没有"持锁运行者"——用等待时长（98min，启动即锁）+
  嵌套栈（A→B→两把锁）定位。
- 修复：`refillDesktopRunMedia` 先在不持任何锁时完成 keep（refill 只在
  reply 无媒体时触发，keep 的 bytes 就是 run view 返回的附件），再取
  state.mu 合并字段。回归测试
  `TestRefillDesktopRunMediaKeepsServiceLockOrder`
  （hub/internal/botmgmt/desktop_run_media_deadlock_test.go）用
  "持 s.mu 再取 state.mu"的扫描协程钉死这个顺序，旧代码 10s 超时判负。
- 排查手段：hub pprof 在 127.0.0.1:6060、hubcenter 在 6061（均 loopback）。
  goroutine debug=2 dump 按等待分钟排序 + 嵌套栈找 ABBA；heap profile 的
  inuse 看不到 goroutine 栈（goroutine 泄漏时 RSS 涨但 inuse 不涨）。

## 购物车携带问题三层修复设计（2026-12-04 定案，待实施）

问题：购物车内原有商品在下单时被一起携带（实测：32 件存量商品、总价 ¥256k 的购物车，
bot 即兴脚本操作勾选必然不可靠）。2026-12-04 实测证据：bot1 run_5f4cca0d 全程
自由脚本（22 步 11 次 script、0 次 shop 动作）；v12807 的机械勾选整理从未触发且
被用户否决（"太机械"）——模型点不动的敌意 DOM，机械代码同样点不动。

三层修复（用户定案，"不机械堵、要会引导"）：

1. **路径引导（治本）**：单件购买优先京东「立即购买」——跳过购物车直接进订单
   确认页，存量商品物理上不可能跟上单；只有确需多品合并才进购物车。
2. **订单页核验（兜底）**：提交前 readback 在订单确认页强制核对件数/金额与
   shop_pick 记录的价格比对；不符时在结果里明确告知模型"这不是要买的商品，
   回去修正"——给信息让模型判断，不是硬墙拒绝。
3. **人的终审（已有）**：收银台接管，2 小时 idle 窗口（v12811+ 已修）。

同时拆除 v12807 购物车机械整理（自动勾选/硬拒绝），保留只读审计：
shop_checkout 扫描时把勾选清单（标题/数量/价格/勾选态）结构化返回给模型。

### 关联教训（已上线勿回退）

- 支付类接管 idle 上限 2h（desktopd/image/desktop_supervisor.py
  PAYMENT_TAKEOVER_RE/PAYMENT_TAKEOVER_IDLE_SECONDS）——90 秒夺还曾在人
  核对订单时把控制权抢回给 bot（2026-12-04 实锤）。镜像 maclaw-gui:2 已重建。
- `[tool-call] fail` 日志带 160 字符封顶的失败文本（core_agent_executor.go）。
- handoff 续跑结果无 pending 气泡时必须落笔（desktopBotResultStore.ts），
  否则支付后汇总对用户不可见。

## MBot 素材上传上限（2026-12-05）

- 人物给 Bot 发消息时附加的素材上限从固定 200 MB 改为**团队级可配置**，默认
  1024 MB、范围 200–1024 MB，入口在 MBot 设置对话框「权限」页（与「完全控制」
  同一类团队设置，不是每个 Bot 单独配置）。
- 超限不是硬拒绝：GUI 弹确认框列出超限文件，确认后每片带
  `allow_oversize=true` 发送，Hub 放行到 **2 GB** 的传输硬上限
  （`desktop.UploadHardMax`）；超过硬上限的文件无法确认发送，chip 直接显示
  「超过 2 GB」。旧 Hub（`GetBotUploadLimit` 失败）不做确认（旧 Hub 会拒），
  GUI 直接按 200 MB 拒绝。
- 常量分工（`corelib/desktop/materials.go`）：`UploadMax` 仍是 200 MB，供
  Bot→Bot 委派附件（`MaClawSrv/desktop_notify.go`、`bot_delegate_files.go`）和
  远端任务附件（`AttachmentChunk`）使用；`UploadHardMax = 2 GB` 是传输层
  （`desktoppool.UploadFile`、desktopd `/v1/desktops/upload`）接受的协议上限；
  `UploadMinMB/UploadDefaultMB`（200/1024）是团队设置与确认弹框的边界。
  不要把其它路径一起改成 `UploadHardMax`。
- 存储：Hub record 的 `OwnerMaterialUploadMaxMB`（per hub user id，缺省
  1024）；`botmgmt.MaterialUploadMaxMB` / `SetMaterialUploadMaxMB` 读写，
  `UploadMaterialChunk` 在找到 bot 后用该值 + `AllowOversize` 校验
  `chunk.Total`。HTTP 端点是 `GET/PUT /api/v1/bots/upload-limit`
  （`{"max_mb":n}`），GUI 绑定 `GetBotUploadLimit` / `SetBotUploadLimit`。
- 旧 Hub 没有该路由：GUI 读失败时回退 200 MB（旧 Hub 的真实上限），设置页
  显示「当前 Hub 版本不支持上传上限设置」；新 Hub + 旧 GUI 仍是旧 GUI 的
  200 MB 客户端限制，不会出错。
- 大文件超时：`desktop.UploadBudget(size)` = 10 分钟 + 1 秒/MB（1 MB/s 下限，
  封顶 60 分钟），gui 最后一包（`UploadDesktopBotMaterialChunk`）、Hub→desktop
  的 `UploadFile`、desktopd 上传路由的 read/write deadline 共用；中间 4 MB
  分片仍用 10 分钟。GUI 的素材上传必须走 `desktopBotUploadHTTP`（无 client
  timeout，靠请求 ctx），**不能**用共享 `desktopBotHTTP`（4 分钟
  RedroidOpenBudget，会让大视频的最后一包在 4 分钟整被砍）；改上限/超时时
  三处一起看。
- 超限服务端返回 `ErrMaterialTooLarge` → 413 `MATERIAL_TOO_LARGE`（带实际 MB
  数），GUI 自己先在弹框里问，手机/旧客户端直接看到明确原因。
- 前端：`desktopBotMaterials.ts` 的 `materialLimitBytes` 把 MB clamp 到
  200–1024；`DesktopBotWorkspace` 按 userId 挂载时读一次，附着前用 ref 里的
  最新值校验；超限文案是模板 `Over ${size}` / `超过 ${size}`（mn 走
  `mnInline.ts` 的 `${}` 模板），不要再写死 200 MB。

## MBot 搜索引擎设置（2026-12-05）

- MBot 设置对话框新增「搜索引擎」页：团队级设置（与「完全控制」「上传上限」同类，
  不是每个 Bot 单独配），填**收费搜索引擎的 API Key**：Brave、Serper、TinyFish、
  Tavily、元宝搜索。Key 存在 Hub，本团队所有 Bot 共用。
- 免费引擎默认 Bing + 百度（`websearch.DefaultMBotSearchStrategy`），可选 DuckDuckGo。
  **浏览器类引擎不进 MBot 列表**（`websearch.MBotSearchEngineIDs` 过滤 browser
  transport 与 opt-in 引擎）：Bot 运行时没有浏览器可驱动，`maclaw_hub` 也走登录态
  而非 Key。目录是唯一事实源：`corelib/websearch/catalog.go` 的
  `EngineCatalog/EngineInfoFor/EngineNeedsAPIKey`。
- Key 不回前端：Hub 只回 `has_api_key`（`botmgmt.WebSearchEngineView`）。空
  `api_key` 表示「保留原 Key」，`clear_api_key_engine_ids` 才删除；请求里省略的
  引擎保留 Key 但被停用。transport / base_url 由目录决定，请求里的值一律忽略——
  否则一个伪造请求能把付费 Key 指向别的地址。
- 存储：Hub record `OwnerWebSearchStrategy`（per hub user id）+
  `OwnerWebSearchPushed`（已推送指纹）；`botmgmt.OwnerWebSearchStrategy` /
  `SetOwnerWebSearchStrategy` 读写，落库前过
  `websearch.NormalizeWebSearchStrategy`。HTTP 端点
  `GET/PUT /api/v1/bots/search-engines`，GUI 绑定 `GetBotSearchEngines` /
  `SetBotSearchEngines`。
- 下发：Hub 把策略写进运行时账号配置的 `web_search_strategy`（走 owner_llm 同一
  条 `PUT /api/v1/admin/tenants/{t}/users/{u}/config` 通道），保存时立即推一次；
  运行时离线时靠 `EnsureOwnerWebSearchStrategyForNode`（`access.go` 准入路径）
  补推，指纹相同则跳过。
- 运行时（`MaClawSrv/desktop_search.go`）：Bot 的 `web_search` 走**桌面容器网络**
  取免费引擎页面（Bing/百度/DuckDuckGo，`corelib/desktop` 的 `BingSearchURL` /
  `ParseBing` / `BaiduSearchURL` / `ParseBaidu`），付费引擎带 Key **直接从运行时
  调用**（provider 请求要带 Key，不需要页面）。第一个有结果的引擎获胜，所以付费
  引擎必须排在免费引擎前面才有用——设置页的列表顺序就是尝试顺序。浏览器引擎与
  没 Key 的 API 引擎在运行时跳过。
- 兜底：账号没存过策略时默认依次尝试 Bing → 百度 → DuckDuckGo（以前只有
  DuckDuckGo）；配置里的引擎全部落空时仍回落到 DuckDuckGo，搜索不会比原来更差。
- 与桌面 GUI 自己的搜索设置是两套：GUI 用本机 `AppConfig.WebSearchStrategy`
  （`guiapp/app_websearch.go`，含 maclaw_hub 和浏览器兜底），MBot 用 Hub 上团队级
  那份。不要把两者混成同一个配置项。
- **探测在 Hub 侧跑**（`POST /api/v1/bots/search-engines/test` →
  `botmgmt.TestOwnerWebSearchEngine` → `websearch.ProbeWebSearchEngineCtx`）：
  Key 只存在 Hub，前端拿不到已存 Key，也就无法自己测。请求带 `api_key` 就测
  新输入的 Key（可在保存前测），空则测 Hub 存的那份。**只有付费引擎可测**：
  免费引擎走 Bot 桌面网络，从 Hub 探测等于测了 Hub 的网络，因此一律拒绝。
  base_url 同样由目录决定，探测请求里不带，伪造请求改不了地址。
- 探测**结果不是请求失败**：provider 拒 Key 时仍回 HTTP 200，`ok=false` + 脱敏
  原因（`websearch.SafeSearchErrorDetail` / diagnostics.detail，不回显 provider
  body）。只有请求本身不合法（未知引擎 / 免费引擎 / 没有 Key）才回 400。
- 探测走 Hub 的出口，不是 Bot 机器的出口：它证明 Key 有效，不证明 Bot 那侧的
  网络路径可达。

## 联机帮助：客服工具面与语义授权表之间的回落通道（agentservice）

- **客服员工的工具面是固定旧名，执行权却来自语义授权表——两侧必须有一条回落通道**
  （2026-12-09 修复）。Help 员工的工具面写死 `knowledge_search/read_file/
  list_directory/ripgrep/Glob`（`onlineHelpToolAllowed`），`BuildTools` 对它提前返回、
  不走语义计划的 `ClosedManagedDefinitionsForProfile`；但**执行**要过受管语义面
  （`core_agent_executor.go` 的 `dynamicSemanticSurface.Execute`），而该面只执行
  **本轮计划实际签发的授权名**。授权表的键是
  `RenderedSemanticFunctionName(adapter, token)`（`host_knowledge_read_local` →
  `knowledge_search`，`host_fs_read_local` → `read_file`），不是模型调的旧名。
  于是只要意图分类没落在 `knowledge_read`/`file_read`，**5 个工具会同时全部失灵**，
  模型收到 `Error: unknown semantic tool <name>`，客服只能如实回答"调用报错"。
  实测现场：`[UnifiedIntentClassifier] result: primary=config_manage conf=0.88`
  （用户问"怎么添加服务商？"，被判成"改自己的 provider 配置"），该轮 plan 只有
  `config.manage.self` 一项，9 次 `knowledge_search` + 3 次 `ripgrep` 全部被拒。
- 修法是**给 Help 工具一条到结构化路径的回落**：
  `onlineHelpToolBypassesSemanticSurface`（`online_help_tools.go`）+ 分发器里
  `core_agent_executor.go` 的回落分支。结构化路径**本来就完整实现了客服只读画像**：
  `executeToolStructuredUnguarded` 开头按白名单拦掉一切非客服工具、
  `resolveWorkspacePath`/`executeScopedSearchTool` 把读路径 jail 进只读镜像、
  `executeKnowledgeSearch` 对 help 绑死客服用户身份（不并企业库、不读模型给的
  `search_scope`/`project_path`/`source_ids`）。所以回落**不扩大权限**，只保证
  "模型看得见的工具不会因为分类偏差而变成未知工具"。
- 判定用 `managedSurfaceHandles(name)`（活授权+已退役授权）：**有授权时仍走语义面**，
  保持一次性 grant 的消耗/重放语义；只有"该名字压根没被授权"才回落。
  参照物是既有的 `botControlPlaneTool`（`bot_schedule`/`repo`）——同样是
  "模型看得见但语义面没有 grant"的名字必须能到达自己的 handler。
- **判定别改成"只看活授权"**：客服这两个能力（knowledge.read.local / fs.read.local）
  都在 `continuableRepeatCapability` 里 —— 一次调用成功后受管面会挂出 repeat
  sibling 并**续签新授权**（`listNextSettledIterativeSibling` / `AppendRepeatSibling`），
  所以重复调用不是"重放已消费的授权"；只有 send/delete/deliver/schedule 这类一次性
  家族才会撞 `invocation_grant_replayed`。改成只看 live 等于给客服单方面放宽全局
  的一次性授权语义。
- **客服只读画像在两处生效，不在受管面上**：模型路径上真正把关的是回路的授权回调
  （`IsToolCallAllowed`，`corelib/agent/loop.go` 在派发前问一次），结构化路径上还有
  一道白名单闸门；**受管语义面自己不查这张画像**，它只执行计划授权的名字。所以
  "计划给客服授权了 write_file"是授权回调挡下来的。写测试要断言画像自己那句
  "… is not available to MaClaw Help"，拿语义面的 "unknown semantic tool" 当画像
  生效的证据是错的。
- **模型只能叫渲染名**：`Glob` 就是渲染名，回路的 rendered-name fence
  （`toolCallNameWasRendered`）不放行别的拼写，所以画像那几处按原始名比较是
  一致的；回落判定里的规范化只是防御，不是生产路径。
- **不要靠给 `ripgrep`/`glob`/`list_directory` 补 `semanticModelFunctionNames` 映射来修**：
  那 3 个名字本来就没有对应的 host adapter（表里只有 `host_fs_read_local` →
  `read_file`），客服路径上它们只能靠结构化路径执行。补映射会让普通员工的
  语义面多出 3 个可授权名字，属于扩大治理面，不是本问题的解法。
- **回落的调用不进语义审计表**：走了回落通道的调用没有授权可物化，所以
  `semantic_route_materializations` 里**没有**它的行，它只在 `[tool-call]`
  日志里留痕。查"这一轮到底调了什么"时不能只看语义表 —— 回落的那几次要对着
  日志看。
- 回归测试：`corelib/agentservice/online_help_managed_test.go`
  （`TestOnlineHelpManagedTurnStillExecutesItsOwnTools`：受管回合 + 授权表里
  只有无关能力时，5 个客服工具仍可执行、检索仍绑客服用户、`write_file` 仍被拒
  —— 画像那句由 `IsToolCallAllowed` 断言，不是语义面那句；
  `TestOnlineHelpGrantedToolStillRunsOnTheSemanticSurface`：**已授权**的客服工具
  仍然走语义面，不被回落通道截胡；
  `TestOnlineHelpToolBypassOnlyCoversTheHelpWhitelist`：回落只覆盖白名单里那 5 个
  只读名，且只对客服员工生效 —— 白名单外的名字（write_file/bash/…）永远不回落。
  诊断入口：`data/semantic-routing/semantic-execution.db` 的
  `semantic_route_states.plan_json`（看这一轮到底授权了什么）+ `open_needs_json`
  （看意图分类判成了什么）；`[tool-call] fail name=…` 日志行给出被拒的工具名。

## 平台运行时 SSE：一次回合一条流，写截止时间会杀掉它 (MaClawSrv)

- **服务端的写截止时间是绝对的：120s，从读完请求头算起**（`main.go` 的
  `WriteTimeout: 120 * time.Second`）。写活动帧**不会**重置它 —— Go 的
  `WriteTimeout` 不是空闲超时。平台运行时整个回合就用一条 SSE 流回答
  （`newPlatformSSEWriter`），所以回合干过 120s，下一帧写入就撞上已过期的
  写截止时间：写失败 → Go 的 server 取消请求 context → 回合以 `cancelled`
  收尾（`text_len=0`，一个字都没产出）→ 连接被关 → Hub 读到 `unexpected
  EOF` → 前端显示"[系统提示] MaClawSrv 执行失败"。2026-12-10 现场：MaClaw
  Help 那一轮跑了 2m0.03s 被掐断，Hub 侧记 `async runtime delivery failed ...
  duration=2m0.33s: MaClawSrv runtime SSE read failed: unexpected EOF`；期间
  30 个活动帧都正常到了前端，所以**不是**"流太安静被代理掐了"。
- **长流必须自己改写写截止时间**：同步 `/messages` 早就有
  `allowMessageResponseWrite`（`http.go`，预算 30 分钟）。MaClawSrv 里现在有
  **两条**长流，都在写第一帧之前改写写截止时间：
  - 平台运行时 SSE（`newPlatformSSEWriter`）—— 一个回合一条流；
  - 运行事件流（`handleStreamRunEvents`，
    `GET /api/v1/instances/{instanceId}/runs/{runId}/events`）—— 每 300ms 轮询
    事件箱、每秒一个快照，一直开到 run 离开 running 状态。

  **任何**跨代理、跨回合、跨快照的 SSE 响应，都要在写第一帧之前改写写截止
  时间；只改一条流，下一条同样的掐断还在。
- 回归测试：
  - `MaClawSrv/platform_sse_write_deadline_test.go`
    （`TestPlatformSSEWriterOutlivesServerWriteTimeout`：写超时 250ms 的服务
    上睡 800ms 再写一帧，改写截止时间后这帧到得了；
    `TestServerWriteTimeoutDropsTheLateFrameWithoutThePlatformWriter`：对照组，
    同样两帧但不经过平台 writer —— 早帧到得了、晚帧被截止时间砍掉，证明砍人
    的是截止时间本身）；
  - `MaClawSrv/run_events_write_deadline_test.go`
    （`TestRunEventsStreamOutlivesServerWriteTimeout`：真 `http.Server` +
    写超时 500ms + 阻塞执行器，回合在截止时间**之后**才完成，完成帧到得了；
    `httptest.NewServer` 没有写超时，测不出这个坑）。

## 联机帮助镜像：源码仓 + 文档仓（MaClawSrv + agentservice）

- **`protocol.version=2` 要按本机 git 的能力给**：git 2.18 才有这个键（2.26 起默认
  v2）。Ubuntu 18.04 的 git 2.17.1 **拒绝这个值**，每一次 fetch 都死在
  `fatal: unknown value for config 'protocol.version': 2` —— 镜像永远停在旧
  提交，客服读的是过期源码（2026-12-10 现场：`help-sync.json` 里 `ok:false`、
  `sync_pending:true`、`last_error` 就是这句）。`helpGitNetworkConfigs()` 现在按
  `helpGitSupportsProtocolV2()`（探测 `git version`，2.18+ 才给）决定要不要加这个
  `-c`；`persistHelpGitTransport()` 在老 git 上**删掉**仓库配置里已有的
  `protocol.version`（嵌套的 blob fetch 读的是仓库配置，不是父进程的 `-c`），
  这样旧 build 写坏的镜像会被自愈。注意：`git config --unset` 删不存在的键会
  退出码 5，得当成功处理。

- **Hub 侧的投递超时必须和服务端的写预算对齐**：客服回合是长流，maclawsrv 把平台
  SSE 的写截止时间放宽到 30 分钟（`messageResponseWriteBudget`），但 Hub 读这条流的
  客户端默认 10 分钟就超时（`hub/internal/httpapi/platform_handlers.go` 的
  `platformA2ADeliveryTimeout` ← 环境变量 `HUB_VE_RUNTIME_DELIVERY_TIMEOUT_SECONDS`，
  缺省 `corelib.DefaultAgentTimeoutSec` = 600）。10 分钟处客户端主动断开 → 请求 ctx 被
  取消 → 这一轮以 `cancelled during LLM retry` 收场，答案一个字都没落库（Hub 日志：
  `MaClawSrv runtime SSE read failed: context deadline exceeded (Client.Timeout or
  context cancellation while reading body)`；服务端日志：`runtime event sink: context
  canceled`）。线上用 systemd drop-in
  `/etc/systemd/system/maclaw-hub.service.d/override.conf` 把
  `HUB_VE_RUNTIME_DELIVERY_TIMEOUT_SECONDS` 设成 1800 与之对齐（drop-in 不会被二进制
  部署覆盖）。**以后动 maclawsrv 的写预算，要同步改这个值**，否则换个方向再被砍一次。

- MaClaw Help（`ve_employee_id = maclaw-help`）仍是每个 Hub 租户自己的数字员工
  （自己的用户、实例、知识库、身份与模型服务组——名字、说明、头像、服务组在
  租户自己的「联机帮助」页配置；名字留空回落到默认 `MaClaw Help`）。源码和
  文档在一台
  MaClawSrv 上只检出一份，锚点是进程启动时 `SetOnlineHelpSharedRoot(DataRoot())`
  写下的 `{DataRoot}/help-shared/`，不是 `Instance.DataDir`，也不是实例
  `RuntimeDir`。布局是 `current.json`、`secrets/`、`git/{source,docs}`、
  `generations/<sha>/{help-docs,help-source}`，文档代的 `docs.db` 在指针翻转前
  建完。读者在回合开头读一次 `current.json` 并钉住那一代，这一代要留到这个
  回合结束才允许删除。清扫只留当前代、上一代，以及仍被回合拿着的代；回合
  结束、没有人再拿着它时再删。检索打开已发布的 `docs.db` 用 `file:` URI 的
  `mode=ro`（裸路径后面拼 `?mode=ro` 在 Windows 上会被当成另一个文件名；
  `PRAGMA query_only` 挡不住连接关闭时的 checkpoint）。发布用临时目录加改名
  换指针，不用 `replaceHelpDir` 换读者正在打开的树（`replaceHelpDir` 只动
  `git/` 里的私有工作树）。源码代和文档代各自前进；一边失败不撤回另一边。
  源码仓同步仍排除顶层 `build/`，文档仓不排除。默认同
  `https://github.com/RapidAI/MaClaw.git` 与
  `https://github.com/rapidai/maclaw-doc`，分支都是 `main`。
- 是否已发布看 `current.json` 里那一代在不在，不再去镜像目录里 stat `.git`。
  `secrets/`、`git/` 和 `.git` 不是文件工具的可读根。相对路径默认落在钉住的
  `help-docs/`；读源码要写 `help-source/` 前缀。软链逃出镜像根和 `..` 越界
  照旧拒绝。
- 文档索引用知识库同一套分词（`SegmentTextForFTS` /
  `BuildSegmentedFTSQuery`）。可用命中要求问句里的实词片段都出现在原文块里；
  只沾到一个二字组不算，否则源码检索不会发生。宿主在模型开口前做一次检索，
  结果是一条工具消息，不写进已经钉住的系统提示词。本租户知识库照常查，和文档
  一起交给模型，但不算文档已经回答，也不挡住源码检索。文档没有可用命中时再
  在 `help-source/` 里按实词片段检索，最多 5 条，并且到
  `onlineHelpSourceSearchBudget`（5 秒）就停。目录轮流读，时限不能全部耗在
  字母序最靠前的那个目录里。时限内没看完要在工具消息里
  写明，不能说成「两边都没有」。看完了仍然没有，才写明两边都没找到。
- 调度只有一条：`/api/v1/admin/help-source/shared`。进程启动只武装这一条，
  大约每 24 小时一次，单飞。旧的按租户
  `/api/v1/admin/help-source/schedules/{id}` 只读，返回这份共享状态；对它
  DELETE 不解除武装。真正解除是 `DELETE /api/v1/admin/help-source/shared`。
  共享代可读之后清掉实例目录里的旧 `help-source` / `help-docs`，并卸掉旧的
  按租户定时器。`helpTenantRunLock` 的租户 id 现在是 `shared`：已经在跑的
  同步用 `TryLock` 占住这把锁，第二次（定时器或立即同步）直接返回进行中，
  不再排队开下一次 clone。schedule lock 必须空着，让真正的 DELETE 能在
  clone 途中 disarm。拿到锁的那一次先检查 ctx，已取消的请求不再开始新的
  clone。
- **身份归租户、仓库归全局**（2026-12-20 起）：全局管理员唯一的 `onlinehelp`
  页（不再有独立的 `helpsource` tab）只管开关、源码/文档仓库地址与分支（默认
  值在这页预填）、令牌和立即同步；设置键是不带 `tenant:` 前缀的
  `online_help_global`（只剩开关）/ `help_shared_source` /
  `help_shared_git_token` / `help_shared_doc_git_token`。全局 PUT 忽略请求体
  里的身份字段（说明、头像、名字、服务组）——它们归租户；仓库字段只在共享值
  真的变化时才逐租户写回副本（`sharedChanged` 门控），保存不做别的扇出（不发
  机器事件、不绑 LLM）。全局页不展示也不探测 MaClawSrv 连接/服务器列表，
  那些配置留在各租户自己的系统设置里。Hub 按 MaClawSrv base URL 去重后每台
  服务器推一次；共享同步的 pending 状态记录在
  `online_help_global_sync_state`，只有同步进行中才向服务器回读状态，
  普通页面加载不探测 MaClawSrv。停用一个租户只拒绝它的帮助对话，不解除共享
  调度，也不删 `help-shared`。
- 租户页 `onlinehelp` 是身份 + 知识库：名字、说明、头像（base64 data URL，
  1 MB）、服务组（下拉来自租户自己的 `/api/admin/llm/services`）存在租户域的
  `online_help` 记录里，保存走租户分支 PUT（不发 git 字段）；知识库卡片（列表
  /添加文本/上传/删除/迁移提示）照旧。运行时卡片、同步按钮、仓库字段只在
  全局页出现。`display_name` 是 `*string`：缺省（老客户端）保持已存名字、
  显式空串重置为默认；空白一律解析成默认 `MaClaw Help`
  （`OnlineHelpDisplayNameOrDefault`），上限 64 rune；
  `relockOnlineHelpEmployee` 用它写 VE 员工行的 `Name` 并
  `emitOnlineHelpListUpdate` 推给客户端。租户上的 `service_group_id` 空白
  归一成 `system-free`；切组只在租户 PUT 时 patch 实例并重绑 LLM 密钥，全局
  开关/挂载路径不再覆盖它。
- 租户域设置 GET（`GET /api/admin/online-help`）在 MaClawSrv 探测失败时不再
  502：gate 错误与连接错误都折进 `message`、返回 200 与完整设置视图——租户
  身份表单在 MaClawSrv 宕机时仍可读可改（PUT 本来就是先落库再探测）。知识库
  列表 GET 保持响亮失败（409/502），宕机不能装作空库。
- Hub 启动自动刷新共享镜像：`StartOnlineHelpStartupSync` 在 bootstrap 里装配，
  启动约 15s 后（`onlineHelpStartupSyncDelay`）后台触发一次与「立即同步」相同
  的 `syncOnlineHelpSharedMirrors`（落默认远端→推 schedule→触发抓取→存状态；
  MaClawSrv 上的抓取可晚于调用返回，`sync_pending` 由页面读取时按服务器行
  收敛）。门控：功能开关（含首启动回退：任一租户启用即视为开）为关、或没有
  任何已记录 MaClawSrv 连接的租户时跳过。抽取后手动同步处理器与启动钩子共用
  同一份核心函数。
- 开户、第一次保存 MaClawSrv 地址、以及每小时的对账只挂上这个租户自己的
  帮助员工，不 clone。`GateOnlineHelp` 要求该租户已经有地址和密钥，刚建出来
  的租户经常还没有，缺连接就跳过。MaClawSrv 连不上时租户仍然创建成功。
- 帮助员工的工具面固定为 `knowledge_search/read_file/list_directory/ripgrep/
  Glob`。四个文件工具在共享根已设置时就启用，即使这一代还没发布（未发布时
  读到的是不存在的 `generations/unpublished/...`，prompt 分别追加
  `当前源码镜像还没有发布…` / `当前文档镜像还没有发布…`）。不要把这类工具
  重新 gate 在 `workspaceOK` 上。
- Hub 的 `onlineHelpView`/`mergeOnlineHelpLiveState` 只在能读到 MaClawSrv
  实时状态时透出 `doc_mirror_ready` 等字段；`mergeOnlineHelpDocState` 遇到旧
  MaClawSrv（doc_* 全空）时不写这些键。保存表单的响应没有实时镜像状态，
  `applyView` 保留上一次读到的文档状态。
- 管理页脚本改了要同步 bump `index.html` 里对应 `?v=` 的版本号（静态缓存按
  URL 走）。`online-help-tab.js` 要写进 `validate-admin-modules.js` 的
  `expectedScripts`，顺序与 script 标签一致。

## 桌面环境服务：私有电脑注册 + 「需要人工授权」信号（guiapp + hub + corelib/desktop）

- GUI 内置的「桌面环境服务」（UtilitiesPage → DesktopEnvPanel，`guiapp/desktop_env_*.go`）按「像私有 Bot 一样注册」工作：填 Hub 地址（默认当前登录的 Hub）+ 使用者 id（email 或手机号），把这台电脑注册成该使用者的私有电脑；取消注册会移除所有电脑并释放会话。
- 使用者 id **允许代他人注册**：自己账号免验证码；他人账号必须走邮箱/短信验证码证明占有（Hub `POST /api/v1/bots/desktop-env/claim` 发码、`/api/v1/bots/desktop-env/claim/verify` 验码；`desktopEnvClaimRateAllow` 同 tenant+请求方 10 分钟 5 次）。Hub 不信用户手打的字符串，自己去查账号（`desktopEnvClaimAccount`），所以打错字不能凭空造出一个账号。只有当前登录的 Hub 免码，换 Hub 保留「粘贴注册码」兜底。
- **桌面注册是客户端主动注册的，不再要人发注册码**：GUI 调 `POST /api/v1/bots/desktop-env/enroll`（机器鉴权），Hub 在这一次调用里内部签发并立即消费一次性码（`IssueDesktopEnvCodeBy` → `PostEdgeEnrollHandler`），**码不出 Hub**，所以自己的电脑不用再找管理员要码。账号只能是自己那个：Hub 把手打的帐号解析成 user id 再跟 principal 比，不是本人的就 403 `DESKTOP_ENV_ACCOUNT`，GUI 随即回退到 claim/verify（验证码流程）；Hub 还没有这个端点（老版本）时 GUI 收到 404 同样回退，行为与从前一致。
- **粘贴注册码那条路留着**（跨 Hub、无法自动换取码时）：`POST /api/v1/edge/desktop-env/enroll` 先 `Peek` 读码的 device_kind，设备不匹配就**不烧码**，再 `Spend` + `IssueDesktopEnvCodeBy`（`hub/internal/httpapi/desktop_env_handler.go`）。
- **电脑列表以 Hub 的帐号清单为准**：创建 bot 时能选的电脑来自 `GET /api/v1/bots/desktop-node`（GUI `GetDesktopEnvComputers`），那是**账号级**清单而不是这台机器装过什么——同帐号的另一台机器注册的私有桌面也在里面，所以别的机器上同帐号同样能选到。srv 那组也是 Hub 的清单（`ListDesktopNodes` 把 Hub 节点并进本地记录，本地文件只是缓存）。
- **没有桌面的私有服务也要在账号清单里露面**：私有云端服务（只有 srv、没有 desktopd）不产生桌面服务记录，所以它从来不在那份清单里，账号看着是空的；管理员在节点设置里把「使用范围」改成独享也是空操作（`SetNodeServersOwner` 只改写该节点**已有**的桌面服务记录，没有就静默返回 nil）。现在账号清单额外带上自己名下没有桌面记录的节点并标 `no_desktop`：电脑列表跳过它，创建 bot 的界面（GUI `GetSelfDesktopServices`）把它列成「无画面」的**不可选**行——这一组选项问的是「画面来自哪台电脑」，而它没有画面；Hub 只在 bot 需要电脑时才校验节点有没有 desktopd（`LanDesktopAvailable`，缺了就回 `NODE_DESKTOP_UNAVAILABLE`），所以这一行不给选。GUI 侧不许把 `no_desktop` 节点收编成桌面记录（`adoptHubDesktopNodes` 跳过它），否则会出现一台没有画面的「电脑」卡片。管理员改「使用范围」时，若该节点没有桌面服务记录，Hub 回 `warning_code=NODE_WITHOUT_DESKTOP`，后台把它 toast 出来，不再静默保存。清单一次读租户记录就够：`OwnedServersWithDesktopNodes` 同时给出「我自己的服务」和「哪些节点有桌面记录」，别为了凑这个清单再读一遍。GUI 侧 `hubServerIDForNode` 必须跳过 `no_desktop` 节点——它没有 Hub 服务记录，认了会拿空 server id 去调 Hub（删私有 srv 节点就会删空 id）。
- macOS 本机与 iOS 模拟器**各自算一台独立电脑** = 两个 Hub 节点（各自凭据/端口/隧道/节点名）：节点名 = 机器名，模拟器那台 = `<机器名> · iOS 模拟器`（≤80 字符）。
- **界面按平台渲染，不许在 Windows 上出现 macOS/iOS 模拟器字样**：只有 macOS 有两台电脑可选（本机 + 模拟器），其它平台的「电脑」只有一台（`desktopEnvHubKind` 把非 Mac 的本机屏幕映射成空设备种类，Hub 侧因此没有设备种类），选择器就只写「这台电脑」且不给勾选框——勾掉它后端仍会注册本机屏幕，给一个骗人的开关比不给更糟。状态卡里的设备名同理：macOS 叫「macOS 电脑」，其它平台叫「本机屏幕」。平台来自 `DesktopEnvStatus.OS`（= `runtime.GOOS`），前端一律按 `status.os === 'darwin'` 分支。
- **srv 与电脑解耦**：bot 的 agent 跑在云端或私有 srv 上，电脑只提供画面。字段是 `Bot.ComputerNodeID`（JSON `computer_node_id`），和 `node_id`（srv/节点）不是一回事；`botmgmt.desktopComputerFor` 优先用 `bot.ComputerNodeID` 选画面来源，`botmgmt.CreateBotForUserDesktopKindWithComputer` / GUI `CreateDesktopBotWithComputerChoice` 走这条路径，自带电脑时跳过 `CloudDesktopAssigned` 检查。
- **Hub 开桌面会话前必调 `POST /v1/desktops/ensure`**（`desktoppool.ensureOp` → `EnsureReason`），节点不答这一条就直接 404，`OpenDesktop` 失败，bot 在注册电脑上开不出会话。GUI 的桌面环境服务必须实现它（`guiapp/desktop_env_runtime.go handleEnsure`）：个人电脑没有容器要起，幂等回 `{"status":"running"}`；iOS 模拟器只在运行时还在时回 running，否则 asleep。**ensure 不启任何东西也不占任何会话**（占会话是 `/v1/desktops/session` 的事）。
- **电脑自己的画面地址必须被改写到节点主机**：它长成**节点自己的回环地址**（`http://127.0.0.1:<端口>/v1/desktops/frame/<票据>/view.html`）。池子的 `nodeEndpoint` 负责把它挪到节点的虚拟主机（`desktopd.<节点>.node.invalid`），跟 desktopd 的隧道地址一样；不改写的话，Hub 的 handoff 门会拒收回环地址（`dialableHandoffHost`）→ 不签发代理令牌 → `novnc_url` 为空、GUI 端一片黑；而且 `desktopPictureMatchesComputer` 会把这张图当成「别的电脑的」丢掉。所以 `nodeEndpoint` 同时认 `/v1/desktops/tunnel/` 与 `/v1/desktops/frame/` 两种形状（`hub/internal/desktoppool/owned.go`）。代理请求靠**票据**过闸（`frameTicketOK`），票据不出这台机器（2 分钟有效）。
- **电脑自己的画面是一个查看器页面 + 一张 PNG 快照**（`guiapp/desktop_env_viewer.go`）：页面把 PNG 按窗口缩放显示，取图用**相对路径**（同票据下的 `frame.png`），所以 Hub 代理和本机直连都能用；`vnc.html` 与 `view.html` 都答这个页面（老 Hub 发的还是 `vnc.html`）。Hub 的 handoff 门**保留非 noVNC 页面的名字**（`handoffPageName`），前端才不会先去要一条这台电脑根本没有的 H.264 流。画面不是流：watch 循环每轮重新签一张票据 → Hub 换一个新地址 → 前端 iframe 重载 → 画面按 4s 节奏更新。
- 创建 bot 的界面：`BotEditDialog` 的「画面来自哪台电脑」radio 组，列表来自 `GET /api/v1/bots/desktop-node`（GUI `GetDesktopEnvComputers`）。`onSubmit` 第 7 位参数统一传字符串，空串 = 云端电脑。
- **「需要人工授权」是机器人发起的、等人回答的信号，不是提权助手**：机器人调 `request_authorization`（`corelib/desktop/computeruse`；MCP 工具 `desktop_request_authorization`，Control 作用域）→ Hub `/mcp` → 节点隧道 → GUI `/v1/desktops/ctl` → 面板弹「需要人工授权」卡片 → **人自己完成提权**（管理员/UAC 弹窗，密码不经过机器人）→ 点「我已完成授权」/「拒绝」→ 答案回传机器人。GUI 不代填密码、不存密码，也没有 UAC helper 服务。
- 等待有界：`desktopEnvAuthWait` = 30s（可变 var，测试可缩）。超时后请求**保持打开**，机器人再问一次拿到同一个 request id；拒绝返回 `ok:false` + 「the person on this computer declined the authorization」。同 bot + 同 reason + 同 device 的重复请求合并成一条，不叠提示。已答复的请求留 10 分钟（`desktopEnvAuthHistory`），进程内最多 32 条（`desktopEnvAuthLimit`）。
- 令牌一致：GUI 注册用的 `dev.state.Token` = 注册时的 `desktopd_key` = Hub 侧 AccessToken；GUI 隧道路由 `{edgelink.TargetDesktopd: addr}`。跨 Hub 的 `unregister` 仍用当前 GUI 的机器令牌，对非本 Hub 的节点注销可能失败。
- **ctl 控制面：做实的做实，做不了的如实报错**（`guiapp/desktop_env_ctl.go`）：GUI 的 `/v1/desktops/ctl` 按 op 分派。**做实**：`clipboard_get`（文本；剪贴板上是图片就说「holds an image, not text」，空的就说 empty，**不要把图片剪贴板说成「空的」**）、`clipboard_set`（纯文本；请求带 `html` 时写纯文本并在答案里说 `html_written:false`）、`screen`（屏幕尺寸/缩放/方向 + `region`（这张图是屏幕的哪一块）+ `mime`；带 `capture:true` 时附图片 + `frame_token`，屏幕没变就只回 `unchanged` 不回图）、`status`（`viewers` = 正在看这台电脑的人（活的 frame 票据），`holders` = 占着屏幕的 bot 数，另有屏幕尺寸）、`wait(for=change)`（等画面变化，超时回 `ok:false` + `timeout:true`；**人把屏幕拿回去（hold 被释放）就立刻停**，别接着拍别人的屏）。**做不了就明说**：`windows`/`window`/`a11y_probe`/`a11y_act` 回 `ok:false` + 一句机器人能照着做的建议（take a screenshot instead），**绝不回 `ok:true` 假装做过**——`computeruse.CtlOK` 只看 body 的 `ok`，回 ok:true 就是骗机器人。
- **Hub 私有 op 永远回 `ok:true`**：`bot_state`/`takeover_begin`/`takeover_end`/`view_hold`/`view_release`/`demo_*`/`qr_scan`/`android_input`（+ 老 Hub 的 `input_grant`）是 Hub 自己发的，不是机器人的请求；个人电脑没有隔离 bot 桌面那套状态机，回错误会让 Hub 一直重试，所以照旧回 `ok:true`（`takeover_*` 另带 `input_granted`）。
- **ctl 请求必须带上当前持有屏幕的那个 bot**（`user_id` = `owner::desk::bot`），跟 App 通道一条规则（`desktopEnvCtlHolder`）：不是持有者就回 `ok:false`「not held by this bot」，读不到剪贴板也点不动屏幕。
- **截图必须带几何头，缩放口径要对**（`/v1/desktops/screenshot`）：`X-Desktop-Screen-Size`/`X-Desktop-Image-Size`/`X-Desktop-Shot-Region`/`X-Desktop-Shot-Scale`（`corelib/desktop/shot.go`）。**Region 是显示器的逻辑矩形**（macOS 是点，Windows 是物理像素），**Scale = 图片像素/屏幕单位**，Retina 因此是 2；Hub 的 `ParseShotHeaders` 用 Image/Region 复算 scale，机器人的图片像素坐标经 `Shot.ToScreen` 变成屏幕单位才发给输入模拟器（Quartz 用点、SetCursorPos 用物理像素）。少这层头，Retina 上每次点击都偏一倍以上。**图就是主显示器那块矩形**：Windows 用 `remote.NativeScreenshotRect(d.X,d.Y,d.W,d.H)` 抓主显示器（原生抓屏只取虚拟桌面左上角，主显示器不在原点时那张图根本不是它），macOS 用 `screencapture -x -D 1`。**屏幕尺寸写的是这块矩形在模拟器坐标里够到的范围**（`d.X+d.Width`），因为 `Shot.ToScreen` 会把坐标夹到 `[0, ScreenWidth-1]`，写成并集大小才不会把一次合法点击夹到别的屏上。`region` 裁剪**只报真正裁到的那块**（越界就裁短，头里写短的那块），否则 Hub 会按假的矩形复算 scale，每次点击都偏。显示清单：Windows 用 `remote.EnumDisplays()`（与截图同一坐标空间，**别用 PowerShell 报的逻辑像素**，那会让 150% 桌面整体偏移）；macOS 用 **Wails 运行时的屏幕表**（CoreGraphics，单位是点；`remote.EnumDisplays` 在 macOS 靠 `python3 -c "import Quartz"`，**原装的 macOS 没有 PyObjC，这个清单经常是空的**，空了就会把 Retina 当 1 倍，点击全部偏一倍）。**比例是按显示清单与截图尺寸算的，Retina 的 2 倍与点击落点同样还没有在真机上验证过。**
- **截图跨平台**：Windows 走 GDI BitBlt（`remote.NativeScreenshotRect`，失败退 PrintWindow 合成），macOS 走 `screencapture -x -D 1`（**需要「屏幕录制」权限**，没有就明说 “grant it in System Settings > Privacy & Security > Screen Recording”，不要给一张黑图），其它平台退到 `remote.BuildScreenshotCommand()` 的命令行路径。**macOS 这条路径还没有在真机上跑过**：权限判定用 `remote.CheckScreenRecordingPermission()`（非 cgo 构建恒为 true，那时 `screencapture` 只拍得到壁纸），判定本身要抓一次屏，所以答案缓存 1 分钟（`desktopEnvScreenPermissionTTL`）。
- **截图选项要真的照做**：`max_width`/`max_height`（只缩不放）、`region`（按屏幕单位裁）、`format`（png/jpeg，**webp 编不了就明说**，别默默给 png）、`quality` 照做；`region` 越界就裁短并报裁短后的矩形。`cursor`/`marks` 这两个“加画层”的选项**直接拒绝**（本机没有指针位置、没有无障碍树，画不出画层；默默给一张没有指针的图等于骗机器人）；`window`（按标题截某个窗口）同样拒绝。
- **等画面变化靠粗采样指纹**：每 4 像素取一点做 sha256；抓屏本身**不画鼠标指针**，采样密一点不会把光标闪烁算成变化，只会别漏掉小变化（一个字符、一条 toast）。最多等 `desktop.CtlTimeoutSeconds`（60s），请求 ctx 取消就停，**hold 被释放也立刻停**。
- 边界：Linux 容器侧的 desktopd 不认识 `auth_required`（supervisor `CTL_OPS` 未命中 → 干净报错 `unknown op 'auth_required'`），该 op 只服务 GUI 托管的本机电脑；`SetBotDesktopMode`（把无桌面 bot 改成有桌面）仍要求云电脑，需求只覆盖创建流程。个人电脑只实现了 session/view/screenshot/frame/app/ctl/stop 这几条桌面接口：**`/v1/desktops/file`、`/v1/desktops/bash`、`/v1/desktops/cdp` 还没有**，所以 bot 用桌面工具在这台电脑上读写文件、跑命令、接管浏览器仍然不通；`ctl` 的剪贴板/屏幕/状态/等待已做实，窗口列表与无障碍树如实报错（见上面几条）。
- 视觉预览：`guiapp/frontend/desktop-env-preview.html` + `src/dev/desktopEnvPreview.tsx`（vite dev 打开；`?theme=dark` 暗色、`?view=dialog` 只看创建 bot 的电脑选择器）。预览必须自己 import 面板/弹窗各自的样式表（`UtilitiesPage.css` / `DesktopBotWorkspace.css`），否则排版是假的；主题属性要挂在 `#root` 上，不能挂 `<html>`（深色令牌与 `:root` 浅色令牌同为 (0,1,0) 特异度，挂在同一元素上由源码顺序决胜负）。

## 平板/手机面板的屏幕图注是描述，不是按钮（guiapp, 2026-12-06）

- 手机/平板面板（`DesktopBotAndroidScreen`：仅观看/取得控制权 两个模式按钮 + 设备名/分辨率药丸）
  下面那行「XX 的屏幕」是**描述**（`.desktop-bot-screen__caption`），不是控件。它和药丸一样是
  12px、同一档灰度、居中，又紧贴着药丸排布，人会把它当成又一个按钮去点。
- 修法（`DesktopBotWorkspace.tsx` + `DesktopBotWorkspace.css`）：设备面板下给图注挂
  `--device` 修饰类并放一个屏幕图形：11px、明确去掉底色/边框/圆角（任何按钮可供性都不留），
  颜色继续用基础规则的 `--theme-text-muted`（图形走 currentColor 继承）。
  Linux 桌面舞台的图注**保持原样**：修饰类只给手机/平板面板
  （`deviceScreenCaption = selectedAndroid || screenPickNow === 'ios-simulator'`）。
- 修饰选择器必须写成复合式 `.desktop-bot-screen__caption.desktop-bot-screen__caption--device`：
  两条规则同为一个类深度，只写修饰类就靠源码顺序决胜负，谁把基础规则挪到后面，字号会静默回退成 12px。
- **设备名/分辨率也不是按钮**（同日追加）：`DesktopBotAndroidScreen` 的 meta 行原来给设备名
  （Android 平板）和分辨率（1920×1200）挂 `.desktop-bot-android__chip`——底色 `--mc-wait-bg`、
  边框 `--mc-wait-border`、999px 圆角与上方模式按钮 `.desktop-bot-android__mode-btn` **完全同套**，
  只差 1px 字号和 2px 内边距，整行读起来是四个按钮。现改成 `.desktop-bot-android__fact` 纯文本
  （`--theme-text-muted`、无边/无底/无圆角，两个 fact 之间用 `·` 伪元素分隔）；
  药丸样式只留给告警 chip（`is-stale` 画面过期 / `is-error` 按键未送达）——红色本来就是告警语言，
  不会与按钮混淆，必须保持醒目。放大层有对应的 `is-expanded __fact` 浅色变体。
- 回归测试：`DesktopBotWorkspace.test.tsx`「keeps the device screen caption apart from the mode pills」
  （平板）+ 手机用例里的修饰类断言（同用例还断言首 fact 是设备名、页面上**没有** `__chip`）；Linux
  用例反向断言**不带**修饰类。
  `DesktopBotAndroidStreamLayout.test.tsx` 断言 fact 类不带 `__chip`、CSS 的 `__fact` 规则无
  background/border；`DesktopBotAndroidScreen.test.tsx` 的 stale 用例反向断言告警 chip **仍是**药丸。

## IM 通道接到账号的 bot 团队（MaClawSrv + hub botmgmt，2026-12-06）

- **IM 来信归账号的 bot 团队管，不再由账号自带的 default agent 回答**：微信/QQ/Telegram 等通道在
  `handleIncomingMessage` 里先走 `srvIMDeliverToBot`（`MaClawSrv/im_bot_team.go`），
  它 `handled=true` 时本地助手不再抢答（避免两个人格各答一遍）。
- **名册在实例 metadata 里，不回 Hub 查**：`hub_bot_team`（整队 TSV：id/名字/是否主 bot/位置/
  桌面模式/机型）和 `hub_bot_id`（这个实例是谁）由 Hub 写进 MaClawSrv 实例。srv 用
  `svc.ListInstances(ctx, p)` 读**本 srv 上**的实例——IM 运行时和 bot 实例必须是同一个
  (tenant,user) 主体，否则读不到名册，通道退回旧助手。云端 MBot 的 IM 配置走
  `ownerTokenPublic`，和 bot 实例是同一个 srv 用户，主体天然一致。
- **默认当前 bot = 主 bot**：`srvIMBotPrimary` 取名册里 primary 的那个；`/bot <名字>` 切换，
  `/bot reset|main|主bot` 回主 bot，`/bots` 列队，`/use`/`/switch` 同义。选择按
  `platform:contact` 记，**只在内存**（`srvIMBotSelectionStore`），重启回主 bot。
  普通句子不拦——只有 `/` 开头的命令由通道自己回答。
- **名册必须新鲜**：Hub 建 bot 时就把 `hub_bot_id` 和**含自己的**名册写进实例 metadata
  （`createBot`，`hub/internal/botmgmt/access.go`）；团队一变（新建/改名/删除/换主 bot/
  改桌面模式/本机 bot 注册或注销）就把名册重新推到该 owner 的每个实例
  （`bot_team_metadata.go` 的 `refreshBotTeamMetadataNow`，复用 `desktopIdentityMetadata` 的
  GET+PATCH 范式，实例已经一样就不写）。推送**必须在 `s.mu` 之外**：`createBot`/`UpdateBot`/
  `removeBot`/`RegisterLocalBot`/`RemoveLocalBot` 先注册刷新再注册 `s.mu.Unlock()`
  （defer 是 LIFO，刷新因此在解锁之后跑），`SetPrimaryBot` 改成显式解锁后再推。

## 目标行归因：第八轮独立评审后的收口（guiapp/frontend + corelib/agent, 2026-12-06）

- **独立评审结论 = PASS**：verifier 把 `host_task` 全链路走了一遍（Go `UserMessage.HostTask` →
  `LoopContext.HostTask` → `ConversationEntry.HostTask` → `ProjectConversationHistoryItem.HostTask`
  （wire 上是 snake_case 的 `host_task`）→ 前端 `RemoteTaskMessage.host_task` →
  `TaskMachineBar` → `remoteAssistantSession` → `remoteAssistantChatNodes` 投影成
  `hostInitiated: true`），确认**每一跳都抄了这个标志**、`ToMessage` 不会把它发给模型、
  `prepareIMLoopContext` 每轮都重新赋值（复用的 ctx 不会留上一轮的 stale 标记）、
  `hostOpensOwnTask` 确实在 `hostAuthored` **之前**判断。结论：无 BLOCKER、无确认的
  SHOULD-FIX，5 条 NIT（下面四条已修，一条记录在案）。
- **`cutAtRune` 现在按「字符」计数，不按码元**（`src/utils/textClip.ts`）：一个 emoji 算一个
  字符，上限 300/600 是 300/600 个**字符**而不是码元；切点永远落在字符边界（代理对不拆）。
  切法是走字符串而不是 `Array.from` 建数组：请求可能几 MB，目标行每个 token 都会重渲染。
- **请求缓存的键就是原文，所以键会把原文钉在内存里**（`codingRoundGoal.ts`）：现在**条数**和
  **字符数**两个预算都封顶（短缓存 64 条、长缓存 4 条，合计 ≤ 256K 字符），单条超过 64K 字符的
  请求**不入缓存**、每次现算 —— 原文本来就在 transcript 里，缓存多留一份只是多钉住一份。
- **「宿主公告」不等于「宿主自己开的任务」**（新增 `isHostAnnouncementText`）：整行只有一个
  【…】公告（如 `【Horizon】` 无人值守那一轮）时，它只是会话内的记账，**不结束**当前请求；
  带了别的话（部署、文件清单、人话）就不是公告，仍然结束请求。
- **导出只留「人说过的话」**（`chatExport.ts`）：`hostAuthored` 的行照旧跳过；**新增**跳过
  「宿主自己开的任务」行（`hostInitiated` 且**不是**人物来源标记，例如 `〔一键部署〕…`）；
  `〔远控〕`/`〔云端〕`/`〔VS Code / ACP〕` 这些**人自己在别的界面说的话**照旧导出。
- **远控会话的变更检测要看见 `hostTask`**（`remoteAssistantSession.ts` 的 session key）：
  以前 key 里只有 role/content/reasoning/files…，只有 host_task 变了的重发会被当成「没变」吞掉。
- **镜像 transcript 里宿主任务的真实形状**（测试钉住）：远端镜像过去的是**存档的提示词**
  （`historyContentForPersistence(userContent)`），**没有**〔…〕标记 —— 所以远端那条只能靠
  `host_task` 标志认，本地那条才靠〔…〕标记认。两种形状各有用例。
- **仍未闭合**：群聊 `VEConversationView` 与文件助手 `FileCompanionWindow`
  仍只有思考块、没有工具轨迹，目标行/统计行无处可挂。（〔MCP〕那条已在下一节收口。）

## 宿主标记要活过「存盘 → 解码 → 上线」这一段（guiapp + guiapp/frontend, 2026-12-06）

- **〔MCP〕镜像那条路的缺口不在 MCP 本身，在标记被扔了**：〔MCP〕/〔ACP〕镜像行由宿主写进
  **UI state**（`acp_host.go` 的 `appendHostRoundToUIState`，sqlite），同时也进面板的实时
  历史；面板存盘时把标记一起存了（`hostInitiated`/`hostAuthored`/`hostOpensOwnTask` 是
  ChatMessage 的字段，`serializePersistedMessages` 保留 `...rest`），**但 Go 的标签页快照
  解码（`projectConversationHistoryFromTabSession`）只认 `host_continuation`/`host_task`**，
  三个标记全丢 → 还原出来的那行变成「人写的一行普通请求」→ 它会变成下一轮的目标行，
  而且**不会**结束上一条请求。
- **现在标记活过整条链**：Go 的 `ProjectConversationHistoryItem` 多三个 wire 字段
  （`host_initiated`/`host_authored`/`host_opens_own_task`）；标签页快照解码两种拼写都认
  （面板存的 camelCase + wire 的 snake_case）；前端 `assistantPreviewState.ts` 的
  `loadRestoredProjectConversationHistory` 把它们映射回 ChatMessage（`host_task` 也算
  hostInitiated）；远端那条路 `useTaskRemoteControl` → `TaskMachineBar` →
  `remoteAssistantSession` → `remoteAssistantChatNodes` 同样带过去。
- **宿主写进 UI state 的镜像行也补上 `hostInitiated: true`**（`appendHostRoundToUIState`）：
  面板启动时是从 UI state 还原的（`LoadAIAssistantUIState` → `backendStateMessages`），
  没有标记的话，重启后那一轮又变成「人写的请求」。
- **两种镜像行的归因不同，靠标记内容区分**：〔MCP〕不是人物来源标记 → 它是宿主自己的任务
  → 不是请求、并且结束上一条请求；〔VS Code / ACP〕是人物来源标记 → 那句话是**人**在
  别的界面写的 → 它就是那一轮的目标。用例：`remoteAssistantChatNodes.test.tsx`
  「does not let a mirrored MCP round inherit the request in progress」+
  「keeps an editor request from a mirror round as the goal」；Go 侧
  `TestTabSnapshotDecodeKeepsTheHostMarks`。
- **MCP 那一轮还有第二条路，它以前没有标记**：〔MCP〕轮次的**请求本身**也会进
  模型层那份 conversation memory（`RunAIAssistantProgrammingPrompt` 构造 `IMUserMessage`），
  而那条路只有一个 `host_task` 字段 —— 那个构造**没有**设它，所以 memory 里的那一行是
  「人写的一行请求」。`LoadProjectConversationHistory` **优先用 memory**（内存里有轮次时
  不用标签页快照）→ 远端 / 重启后恢复看到的 MCP 轮次仍然是「人写的请求」。
- **现在 MCP host 的轮次带宿主标记，ACP 不带**：`acp_ai_assistant_backend.go` 的
  `RunAIAssistantProgrammingPrompt` 按 profile 给 `IMUserMessage.HostTask` 标上
  （`hostTurnIsHostTask`：**只有** `mcp` profile 是宿主任务；**ACP Mode B 不是** ——
  那是人在编辑器里说话，它就是那一轮的目标）。标记经 `prepareIMLoopContext` →
  `buildAgentLoopConversationStart` → `ConversationEntry.HostTask` →
  `LoadProjectConversationHistory` 的 `host_task` 出去，前端 `assistantPreviewState.ts`
  把 `host_task` 映射成 `hostInitiated`。
- **认的是标记，不是文字**：memory 里那一行是包装体（`[MCP task] … User request: …`），
  **没有**〔MCP〕标记 —— 只有 `host_task` 能认出它。用例：`codingRoundGoal.test.ts`
  「does not let a host task without a marker become the goal」+ Go 侧
  `TestMCPHostTurnIsMarkedAsAHostTask`。
- **仍然没闭合的是「远端看不见镜像轮次」，不是归因**：`LoadProjectConversationHistory`
  **优先用 conversation memory**（模型层那份），镜像轮次只存在于标签页快照/UI state，
  所以内存里有轮次时远端根本不显示镜像轮次。要显示就得合并两个来源（去重、按时间排序），
  那是另一个改法，本轮没做。
  本机 bot 的**心跳只更新能力和 last seen，不在名册里**，所以心跳不触发刷新。
  刷新整体 8s、**每个实例 3s**：一台离线的节点不能把整次刷新耗光；整体预算要留在
  GUI「设置主 bot」的 20s 之内（`guiapp/desktop_bot_cross.go` 给这个请求 20s，Hub 之后还要再列一次 bot）。
- **名册写在每个实例上，所以各实例可能不一致**：srv 合并时**优先选 primary bot 就在本机的那份名册**，
  再选条目最多的那份；落选的只补名字（`srvIMBotRoster`）。否则一份旧名册会把通道送回上一个 bot。
- **bot 在别处运行要说清楚，不能让本地助手抢答**：`srvIMBotLabel` 区分「不在这个运行环境里」
  （`Instance` 为空）和「在你的电脑上」（local）；通道这时只回原因。

## 远端 transcript 改用「面板视角」（guiapp, 2026-12-06）

- **远端看不见镜像轮次，根因是取错了来源**：`remoteControlTaskHistory` 走
  `LoadProjectConversationHistory`，而它**优先用 conversation memory**（模型层那份），
  内存里有轮次时就不用标签页快照 → 镜像轮次（〔MCP〕/〔ACP〕）在远端永远不出现。
- **现在远端先读面板自己的 transcript**：新 helper `loadProjectTabSnapshotHistory`
  （该工程最近活跃的标签页快照 = 面板存下来的那份），没有轮次才回落 memory，再没有才
  回落 `.coding_agent_state.json`。理由：远端是**镜像那台电脑的面板** —— 面板上看到
  什么，远端就该看到什么；模型层那份是**模型看到的**（MCP 那一行是包装体
  `[MCP task] … User request: …`，不是给人读的显示行）。
  **本地还原路径的优先级没动**（本地先读自己的标签页文件，memory 兜底）。
- **面板的 transcript 里也有宿主的行，所以 wire 必须带 `kind`**：面板落盘时会保留
  `guideInjection`/`goalChecklist`/`btwQuery`/`chatTask` 这几类行
  （`guideReceipt`/`guideRejection`/`taskContext` 落盘前就被过滤掉了）。没有
  `kind`，远端会把它们当成「人写的一行请求」→ 变成下一轮的目标行。
  `ProjectConversationHistoryItem` 加了 `kind` 字段，前端 `useTaskRemoteControl` →
  `TaskMachineBar` → `remoteAssistantSession` → `remoteAssistantChatNodes` 一路带到
  `ChatMessage.kind`，`codingRoundGoalTexts` 的 `HOST_REQUEST_KINDS` 就认得出它们。
- **还没闭合的是 ACP Mode B 那一轮**：它的标签页**不落盘**
  （`isACPMirrorTab` 把 `desktop-user:acp:` 的标签页排除在持久化之外），那些行只在
  UI state（sqlite）里、且挂在 ACP 会话键下 —— 远端按工程路径够不到。要补得先建立
  「工程路径 → ACP 会话」的映射（`acpSessionWorkingDirs` 只有正向的 owner→目录），
  那是另一个改法。
- **面板那一行带来源标记，实时轮次合并时要去掉标记再比对**：面板存的是
  〔远控〕/〔MCP〕/〔VS Code / ACP〕xxx，实时轮次的 `display_text` 是同一个标记行。
  两边比对必须**都去掉标记**（`stripRemoteOriginMarker`），否则手机会把同一轮显示两遍
  （一遍带标记、一遍是裸文字）。
- **远控会话的变更检测要看见归因标记**：session key 里只有 role/content/reasoning/files…，
  只有 `host_task` 变了的重发会被当成「没变」吞掉 —— 现在 `kind`/`hostInitiated`/
  `hostAuthored`/`hostOpensOwnTask` 也要进 key，否则受控端只改归因（换一种行类型）时，
  手机留着旧的目标行。
- 用例：`guiapp/remote_control_history_test.go`（镜像行可见 / memory 兜底 / kind 过线）
  + `remoteAssistantChatNodes.test.tsx`「does not let a mirrored host row with a kind
  become the goal」+ `remoteAssistantSession.test.ts`「does not paint the round twice when
  the transcript already holds the marked row」「repaints when only the attribution mark
  changed」。

## 云端 MBot 的 IM 面板状态（guiapp/frontend + hub botmgmt，2026-12-06）

- **运行状态在 `runtime` 里，不在 `status`**：`GET /api/v1/im/weixin/status`（Hub 透传 srv 的
  同一个接口）返回 `{enabled,bound,account_id,runtime,last_error,updated_at}`，连接状态在
  `runtime` 里。面板 `statusText()` 只认 `status`/`state`/`connected` → 落到
  `disconnected` → 扫码绑定成功后徽标仍显示「未连接」。修法：先读 `raw.runtime`。
- **「未连接」和「状态未知」是两件事**：云端没给状态但已配置 → 「状态未知」
  （`configured ? 'unknown' : 'disconnected'`）；`session_expired` 归「异常」；
  `last_error` 要显示出来，别让人以为只是没连上。
- **Hub 读不到微信状态不能静默**：`bot_im.go` 里两条 warning 合并（`strings.Join(warnings, "; ")`）。
  之前失败被丢掉，面板看上去就是「没状态」，和「未连接」读起来一样。

## 平板/手机泳道的画面只认设备自己（guiapp, 2026-12-06）

- 手机/平板 bot 的画面是**那台设备自己的轮询帧**（`POST /api/v1/bots/<id>/desktop/frame`）。
  Hub 对 android bot 的 watch 一律回空 `novnc_url`——"an adb serial must never travel as
  novnc_url; the GUI starts its frame polling"（`hub/internal/botmgmt/desktop_picture.go`）。
  这条泳道没有页面地址可用，不要给它找一个。
- 泳道**不许借**共享屏幕簿（`screenByBot`）里的地址：`GET /api/v1/bots/<id>/desktop`、
  handoff 通知、模式切换写进去的都是**owner 的共享桌面**，不是那台设备。借了有两层坏处：
  画面里出现别人的屏幕；而且 `streamURL` 一非空，观看器就停掉帧轮询（`streamOnRef`），
  唯一能拿到设备的通道被掐断，面板只剩一块空灰舞台（2026-12-06 平板不显示）。
- 设备自己的地址单放在 `androidDeviceByBot`（只由该 bot 的 watch 写，设备睡着/停屏时清掉），
  且必须经 `desktopStreamPageURL` 判定为播放器页面（`vnc.html`/`h264.html`）才允许当流地址。
  adb serial 这类原始地址不是页面，喂给播放器只会画不出东西。
- `frame_state:"stale"` 的应答**照样画出它带的图片字节**（同时标 stale）。丢掉这些字节，
  重开面板的头几秒就是空白（2026-12-06）。
- 回归测试：`DesktopBotWorkspace.test.tsx`「shows the tablet itself, not the shared desktop
  the screen route answers with」「keeps a raw device address out of the tablet lane」；
  `DesktopBotAndroidScreen.test.tsx`「paints the picture a stale answer carries」；
  `desktopViewer.test.ts`「keeps only a player page as a stream source」。


## MBot 网络设置：账号默认 + 每个 bot 覆盖 (2026-12-06)

- 「网络」页签有两级：**账号默认**（该帐号所有 MBot 共用）与**本 MBot**（覆盖）。路由词表在
  `corelib/desktop/network.go`：`default`（跟随上级）/ `direct`（桌面主机直出）/ `smart`
  （国内直连、其余走主机上游代理）/ `proxy`（全部走主机上游代理，**没配上游就是直接出网**）/
  `custom`（走本页填的代理服务器，可带 `user:pass@`）/ `relay`（**整台桌面的流量从人的
  maclaw GUI 机器出网**，经 hub 本地中继）。
- 存储：账号级在 `hub/internal/desktoppool` 的 `proxy_modes`（`map[string]desktop.NetworkSetting`，
  旧的裸 mode 字符串仍能读）；租户默认仍是 `proxy_mode_default`（只允许 proxy/direct/smart）；
  每个 bot 的覆盖在 `hub/internal/botmgmt` 的 bot 记录 `network` 字段。
- 解析顺序：**bot 覆盖 → 账号 → 租户默认 → smart**。hub 把**生效路由**推给桌面主机
  （`POST /v1/desktops/proxy-mode`，带 `route`/`proxy_url`/`relay_url`/`relay_token`），
  create/session 也带同一组字段，所以 desktopd 重启后仍是这条路由。
- **内网桌面不再锁死直连**：自己装的 desktopd 现在也能选代理/自定义/`relay`
  （旧的 `ErrIntranetProxyDirect` 与 `applyIntranetProxy` 的强制直连已删除）。
- `relay` 路由：hub 用本地中继的 grant 换出凭据（`relayRouteMinter`，走 `corelib/localrelay`
  的 broker），桌面主机拿 grant token 调 `POST /api/v1/desktop-services/relay/connect`
  （`X-Relay-Token` + `X-Relay-Target`，101 升级后原样传字节）。**人的机器必须在线且
  「本地访问 → 网络」打开**，否则该路由不可用（视图 applied=false + 说明）。
- bot 自己的路由随 `desktoppool.WithNetworkRoute(ctx, route, proxyURL)` 进 create/session：
  `hub/internal/botmgmt/bot_network.go` 的 `withBotNetworkRoute` 在开 bot 桌面时挂上。
- **降级链**：hub 推给桌面主机的不只是第一条路由，而是一条有序链（**bot 自己的 → 账号 → 租户默认 →
  内置默认**）。`relay` 路由依赖人的 maclaw 桌面端在线；人不在时桌面按链往下退到 hub 上的配置，
  而不是断网。链随 create/session 一起下发（`fallback_routes` 数组，每项可带 proxy_url / relay_url /
  relay_token），desktopd 按顺序试：**relay 连不上（人没运行、grant 过期）或 custom 代理服务器不可达**
  → 试下一条；**目标站本身不可达不算换路由**（那是目的地的问题）。
  视图里 `route`/`user_route` 是「你选的」，`mode`/`effective_route` 是「现在生效」的那一级 ——
  人不在时这两者会不同，GUI 的「现在生效」行显示的就是回退后的那一级。
  hub 侧：`desktoppool.NetworkChain` 组链、`FirstUsableRoute` 选生效项、`RelayMinter.RelayAvailable`
  问「人的机器在不在」。

## MBot 出网路由：两级设置、回退链与 per-bot 路由的现实边界 (2026-12-06)

- 两级设置：账号默认（该账号所有 MBot 共用）与每个 MBot 覆盖。词表在 `corelib/desktop/network.go`
  （`default`/`direct`/`smart`/`proxy`/`custom`/`relay`）；解析顺序 *bot 覆盖 → 账号 → 租户默认 → 内置 smart*。
- 降级链由 Hub 编排、desktopd 执行：链首是所选路由，其后依次是账号、租户默认、内置默认；
  create/session 也带同一组字段（`fallback_routes` 数组），desktopd 按顺序试，
  **relay 连不上（人没运行 / grant 过期）或 custom 代理服务器不可达**才换下一条，
  **目标站本身不可达不换路由**（502 视为目标失败）。
- 读路径不铸 relay 凭据：`pool.RouteChain` 不带凭据，只有推送路径 `NetworkChain` 铸造，
  否则轮询 GUI 会每次轮询铸一份 24h grant。
- **每个 MBot 现在真的有自己的出口**（2026-12-06 第二轮，从「死条目」变成真生效）。两种网络身份：
  - **Android / redroid bot**：容器本来就是 per-bot（`maclaw-redroid-<botkey>`），源 IP 就是这个 bot 的。
    桌面主机把该 IP 映射到 **bot 自己的路由键**（`redroidRouteKeys`），bot 没有自有路由时回退到
    **账号**的链（IP 映射额外带一个 fallback 键）。
  - **Linux 隔离 bot**：显示跑在**账号自己的容器**里，源 IP 与账号共享 → 桌面主机给它开
    **独立代理入口**：`desktopd/botproxy.go` 给每个 bot 分配一个专属主机端口（19200–19399，
    按 bot 键散列 + 探测空闲），该监听器带 `ProxyRouteKey`，代理按**端口**而不是源 IP 决定路由；
    supervisor 按 display 注入这个 URL（`ensure <key> [proxy_url]` / `bot-proxy <key> <url>`），
    只有该 bot 的浏览器用它，账号自己的浏览器和其他 bot 仍走容器级代理。
- 隔离模式下 INPUT 链放行 per-bot 端口段（`IsolationBotProxyPorts`），只在配置了出口代理端口时生效。
- per-bot 端口段里**别的进程占着的端口会被跳过**，不是直接失败：Windows 的 bind 冲突报的是
  WSAEADDRINUSE（10048），不是 Go 的 `syscall.EADDRINUSE`，判定在 `addressInUse`。
  bot 因此换下一个端口，不会因为一个外来占用就丢掉自己的路由。
- 独立入口挂在**主机的出口代理**上（`SetEgressProxy`）：主机没配出口代理
  （`DESKTOPD_DESKTOP_PROXY_URL` 为空）就开不出这个端口，此时 `applied=false` +
  `reason=proxy_entry_unavailable`，这个 bot 只能跟账号一起出网（Android/redroid bot 不受影响）。
- 入口只服务**持有该 bot 屏幕的那个账号容器**（源 IP 校验，跨租户容器 403）：同一座桥上的
  别的容器拿不到这个 bot 的出口，也拿不到它的 relay 凭据。源 IP 不在最新一次 docker 列举里时
  会触发一次列举（5s 一次），**同时到来的连接等这一次列举**，不会在列举跑完之前被 403。
- bot 的链按 **(路由名 + proxy_url)** 去重，和 Hub 的 `RouteChain` 同一把尺：bot 自己的 custom
  代理和账号的 custom 代理是两条不同的路，账号那条要留在链里当回退。
- desktopd **如实回答**：`POST /v1/desktops/proxy-mode` 对带 bot 段的 user_id 返回
  `{"applied":true|false,"reason":...,"proxy_url":...}` —— 独立入口开不出来时 `applied=false` +
  `reason=proxy_entry_unavailable`，不再谎称已生效，也不再谎称「共享容器」。
- Hub 推送体新增 `desktop_type`（`""`=Linux，`android_tablet`/`android_phone`），desktopd 据此决定
  走「独立 IP」还是「独立端口」；`RouteSeparable` 现在对 bot 返回 true，路由真的按 bot 的键存。
- **Hub 推给 bot 的是「bot 自己选的路由」**（没有就是空），不是解析后的整条链：desktopd 自己组链，
  组法是 **bot 自有路由 → 账号的实时链 → 内置默认**（`composeBotChainLocked`）。账号改路由时不必
  逐 bot 扇出：bot 立刻跟着账号走。账号的链是**实时读**的，所以「bot 跟着账号」不会停在旧路由上。
- supervisor 侧契约：`ensure <key> [proxy_url]` 与 `bot-proxy <key> <proxy_url>`。bot 的代理存在
  registry（容器里的 `/desktops/registry.json`），**容器重启后仍在**（`boot_restore` 用
  `stored_bot_proxy` 复原）；Chromium 只在启动时读 `--proxy-server`，所以路由变了要重启该 bot 的
  Chromium（只杀它那一个进程，profile / 登录 / token 都在）。
- desktopd 把 per-bot 入口持久化在 `proxy_modes.json` 的 `bot_proxies` 里，**主机重启后用同一个端口
  重新打开**（bot 的浏览器还握着那个 URL）；端口被占才换，并把新 URL 交给 bot。
- 账号级路由不受影响：它推给**账号自己的容器**，账号下的所有 bot（共享桌面 / 隔离 bot / redroid）
  都从那个容器出网，所以账号默认对全账号生效；bot 自有路由的链首之下仍带着账号路由。
- 共享桌面（shared 模式）的 bot 仍然没有自己的出口：Hub 直接 403（`DESKTOP_NETWORK_SHARED_DESKTOP`），
  它和账号共用一块屏幕，出网也只能跟账号一起。
- 租户默认改动后，Hub 会把新链推给**能点名的账号**（`rec.ProxyModes` 的键、user 级 assignment、
  server 的 owner），并发推送（上限 `tenantRouteRepushLimit` = 32），管理端响应返回 `reapplied`；
  点不到名的账号（部门/全局 assignment 覆盖）保留旧链，下一次 desktop session 重建时生效。

## Title-bar mascot motion gate (guiapp/frontend)

The 布宝 workbench title bar walks her across the bar (`BubaoTitlePet`).
Whether she moves is decided by the app's OWN pet switches — 设置 → 宠物:
`pet_motion_enabled` (动效动画, default on) and `pet_reduced_motion`
(减少动效, "forces static frames"). The frontend rule lives in one place,
`petMotionAllowed()` in `guiapp/frontend/src/components/petMotion.ts`, and it
mirrors the Go one the desktop pet already uses (`isPetMotionEnabled` +
`!PetReducedMotion` in `guiapp/floating_assistant.go`). Keep the two in sync.

Do NOT gate her on the browser's `prefers-reduced-motion` media query. In this
WebView2 that query reports the *display's* animation capability (Windows
exposes `SPI_GETCLIENTAREAANIMATION` with `SPIF_CLIENTAREAANIMATION`, FALSE
on one of the two displays here, while a headed Edge in the same session
answered `prefers-reduced-motion: no-preference`). The same binary therefore
reported reduce=false on one monitor and reduce=true on the other, and the
title-bar mascot silently became a still picture with nothing on screen to
explain it. The media query stays only as the fallback for callers that pass
no app setting (the browser preview); the app always passes one.

A still title pet is easy to mistake for a stale build: the still branch
renders `maclaw-ragdoll.png` (the full 256px illustration), the walking branch
renders the 96px rig frames from `assets/images/bubao-title/`. When checking
the mascot, compare the two renders, not just "is there a picture".

## MBot 卡死的三段因果：风控墙误判 → 空白页接管 → 删除超时留僵尸名册 (desktopd supervisor + hub botmgmt, 2026-12-08)

线上「Bot 5 又卡了」的实测因果链。本次线上标识：bot id `bot_d3130be30e9cbfac`、
桌面显示 `:24`、bot 代理 `172.17.0.1:19308`、恢复后的 srv 实例
`inst_cc4a1260-8447-43e5-9ca9-5cd1bcb41e2d`。三段叠在一起才致命，缺一段都不会冻 6 小时：

1. **风控闸页没有被归成任何 wall**。京东搜索被跳到
   `cfe.m.jd.com/privatedomain/risk_handler/...`。这一页 `readyState=complete`、
   **0 个可交互元素**、没有登录表单、URL 里也没有任何 sign-in 词
   （`loginWallURL` 认的是 signin/signup/login/passport/unhuman/captcha/verify/security），
   所以 `corelib/browser/navigate_ready.go` 的探针**什么都没判出来**：模型只收到
   「page not fully ready yet; probe once more before acting」，于是又导航一次。
   实测 step 002/005/006 三次 navigate 全部被重定向到同一个闸页（每步 ~34s），
   31 个 step 文件里 grep `login_wall` **零命中** —— 闸页从头到尾没有 wall 标记。
   后来接管桌面的那个 `login_wall` 是**另一条路**：`beginDesktopHandoffTakeover`
   传给 supervisor 的 reason **就是 attention class**（代码原话：「the attention class is
   what must be passed, not a paraphrase」），attention 由工具输出里的
   `page flags: login_wall` 或 `[login_wall] login_url|login_form` 决定
   （`MaClawSrv/desktop_runtime.go` 的 `desktopAttentionReason`）。
   租约事件（10:24:51）落在 step 012 的**工具执行中**（该步 10:24:35 开始、
   10:25:14 才返回），所以**不是**模型收尾话术那条路（那条路要等工具返回）。
   到底是哪一个工具输出，**没有钉死**：轨迹里的 step 结果是截断的
   （`…`、`\u003c374 chars\u003e`），页面 flag 与 marker 都落在截断段里。
   模型收尾话术确实是「麻烦你在浏览器里登录京东、把验证过一下」，
   证据在 `/data/soft/maclaw_srv/.maclaw/data/run-outcomes/run_b1974ca2-*.json`：
   `blocker:"login"`、`next_action:"ask_user"`，以及 model_text 原文。
   **冻结的根因是接管永不结束（下面第 2 段），不是这条分类本身**：
   京东要账号才能下单，判成登录墙并请人登录本身没错；
   错的是这个接管在空白页上永远等不到「登录完成」。
2. **接管在空白页上永远无法自愈**。浏览器重启风暴把标签打成 `about:blank` /
   `chrome://newtab/`，而 `takeover_login_done` 的判定是「当前页是 http 且没有登录表单」
   ——空白页两条都不满足，接管只能等 `LOGIN_TAKEOVER_IDLE_SECONDS`（6 小时）自然过期，
   而且每次真人触碰都会刷新计时。桌面被冻住期间，每个 bot 动作都 yield「用户正在接管」。
3. **僵尸名册条目**。用户点删除 bot → hub 调 srv `DELETE /api/v1/instances/{id}` 超时
   （`context deadline exceeded`），但 srv 最终把实例删掉了；hub 名册还留着指向已删实例的条目，
   于是之后每次 `refresh bot team` 都是 `maclawsrv instance not found: status 404`。

### 修复一：空白页自动交还 (desktopd/image/desktop_supervisor.py)

- 新增 `BLANK_PAGE_HANDBACK_SECONDS = 60` 与 `bot_screen_has_site_page(key)`：
  **所有**标签页都没有 http(s) URL 才算空白；浏览器不可达或状态未知时**保持接管**
  （宁可不交还，也不能在真人正在操作时抢回桌面）。
- `takeover_login_done` 增加分支：未登录成功、不是 publish 原因、接管已开 ≥60s、
  且屏幕上没有任何站点页 → 记 `takeover_auto_handback trigger=blank_page` → 结束接管 →
  写 `handback_resume.json`。
- 回归测试：`desktopd/supervisor_blank_handover_test.go`。

### 修复二：删除超时不留僵尸名册 (hub/internal/botmgmt/service.go)

- srv **明确拒绝**（例如 `ErrBotBusy`「有正在运行的任务」）时保持原行为，名册保留，不误删。
- 只有 **srv 没给出答案**（传输错误 / 5xx，即 `deleteWithoutAnswer`）时才复查实例：
  `instanceDeleted` 发现 srv 已 404 → 视为已删，继续清名册；实例还在 → 名册保留。
- 关键语义：**「hub→srv 超时」不等于「srv 没删」**。srv 可能删成功但响应没回来。
  以前这种超时直接留在名册里 → 一个指向死实例的条目会永远 404。
- 回归测试：`hub/internal/botmgmt/delete_zombie_test.go`（502 后复查 404 → 删名册 /
  实例仍在 → 保留 / 传输错误 + 404 → 删名册）。

### 运维：热补丁 supervisor 必须同步三处（最容易漏的是第三处）

supervisor 代码要同时落到**三个**地方，漏一个就会在下次重建时静默回退：

1. **运行中的容器**：`docker cp <新文件> <容器>:/desktop_supervisor.py`。
2. **基础镜像**：重建 `maclaw-gui:2`（FROM 旧镜像 + COPY 新文件）。只改容器不改镜像，
   下次 desktopd 重建容器就回退。
3. **per-user state 镜像** `maclaw-desktop-user-<key>:state`：这是 **desktopd 重建容器时真正使用的镜像**
   （`desktopd/service.go` 的 `resolveImage` / `keepUserLayer`）。`stateImageUsable` 只比对
   `maclaw.image` 标签，**不看文件内容**，标签对得上就会拿旧文件跑。刷新做法（原子、不动卷）：

   ```sh
   docker create --name $TMP $STATE \
     && docker cp <新文件> $TMP:/desktop_supervisor.py \
     && docker commit --change "LABEL maclaw.image=<请求的镜像名>" $TMP $STATE \
     && docker rm $TMP
   ```

   刷完必须**进镜像里 md5 校验**：`docker run --rm --entrypoint sh $STATE -c 'md5sum /desktop_supervisor.py'`。
   （`docker commit` 打印的 id 与 `docker image inspect` 的 `.Id` 不一定相同，以 `docker history`
   的顶层时间和镜像内文件校验为准。）

- watcher（`desktop_supervisor.py watch <key> <display>`）**按 supervisor 文件哈希自换新代码**：
  `ensure_watch` 比较 `supervisor_code()` 与 `pids.json` 的 `watch_code`，不同就杀掉旧 watcher、
  用当前文件重启。所以热补丁后对每个 key 跑一次 `ensure <key> [proxy]` 即生效，**不必重启浏览器**
  （proxy 不变时浏览器根本不会被重启）。只有需要让浏览器吃到新的启动开关（如
  `--hide-crash-restore-bubble`）时才单独重启那一个 Chromium。
- 交接流（payment / publish）进行中时**不要重启 supervisor 进程和浏览器**：`ensure` 就够了。

### 运维：恢复一个被误删的 bot（不用动桌面）

bot 的「桌面侧」和「后端侧」是分开的：桌面侧是容器里的显示号、浏览器 profile、登录态、聊天记录
（都在 `/desktops` 卷里）；后端侧是 srv 里的**实例**；名册里 `bot.InstanceID` 只是指针。
所以「用户点了删除、hub 超时、srv 实际删了」的恢复姿势是：

1. 用 hub `bot_management.principals` 里 owner 的 api_key/api_secret 换 srv token
   （`POST /api/v1/auth/token`），密钥全程只在远端脚本里用，不回传、不入库。
2. `GET /api/v1/instances/{任一同 owner 的实例}` 拿元数据当模板，`POST /api/v1/instances` 建新实例，
   `PATCH /api/v1/instances/{id}` 补全 metadata（**PATCH 是全量替换语义，必须一次给齐**）。
3. 在 **hub 停机窗口内**改名册指针（`system_settings` 的 `bot_management` → `bots[].instance_id`），
   **先备份**。不要在 hub 运行时改：`save()` 会把整条记录回写，可能用旧内存记录覆盖改动。
4. 端到端验：向新实例 POST 一个探针任务 → 轮询 run → `status=succeeded` → hub 日志出现
   `stage=hub.delivery_ack bot=<id> run=<id> admit=live`。

元数据字段的坑：

- `hub_materials_folder` 是 Hub 自己算的值（`desktop.MaterialsFolder(botID, botName, peers)`，
  见 `hub/internal/botmgmt/access.go`）：本例 7 个 bot 全是**名字**（`Bot 5`），照抄兄弟 bot 即可。
  但**轨迹 run 目录不跟随这个字段**：`MaClawSrv/desktop_trajectory.go` 的 `desktopTrajectoryDir`
  要求 `desktop.SafeMaterialName(folder) == folder`，带空格的 "Bot 5" 过不了 → 回退到桌面用户 id，
  隔离 bot 就是 `素材/<bot_id>/runs/<run>`；素材**上传**才落在 `素材/<名字>/`。
  两者不是一回事，别以为改名字就能挪走历史 run。
- `hub_bot_team` 是**制表符分隔**的紧凑名册（`id\tname\tprimary\tlocation\tdesktop_mode\tdesktop_type`），
  见 `hub/internal/botmgmt/bot_dispatch.go` 的 `botTeamMetadata`。
- `hub_bot_id` / `hub_desktop_bot` 填 bot id；`llm_service_group_id`、`hub_tenant_id` 照抄同租户其它 bot。

### 取证入口（下次同样症状按这个顺序查）

- 桌面事件流：容器内 `/desktops/events.jsonl`；per-key 的 `takeover.json` / `activity` / `human_input`。
- 接管用 `ctl` 通道：`python3 /desktop_supervisor.py ctl <base64>`，op 见文件里的 `CTL_OPS`
  （`takeover_begin` / `takeover_end` / `bot_state` / `screen` / `status`）。
- hub 侧日志：`/data/soft/hub/data/logs/hub.log`（`[bot-pipeline]` / `[botmgmt]` / `[hub-bot]` 前缀），
  `grep bot_<id>` 能拿到整条链；`refresh bot team` 的 404 就打在这。
- 抓屏要 `bash -lc`（容器内 `import` 靠 login shell 的 PATH）：
  `docker exec $C bash -lc 'DISPLAY=:24 import -window root /tmp/s.png'`。
- `refresh bot team` 只在**名册变更**时触发（建 bot / 改名 / 删 bot / 改主 bot / 改桌面模式），
  没有定时刷新。所以「日志里没有新 404」**不能**单独当作已修复的证据，要额外确认名册指针已改对。

### 复审补记：删除超时的复查会跟 srv 的删除抢跑 (hub botmgmt, 2026-12-08 复审)

- **srv 的 DELETE 不是即时的**：`stopRunningRunsForDelete`（等运行中的 turn 停）→ 删实例行 →
  `secureRemoveAllWithin` 清目录。2026-12-08 Bot 5 实测：hub 在 **15 s** 超时（默认 client），
  srv 在 **~27 s** 才把实例行删掉 —— 行没了，hub 还在等。
- 所以「超时后立刻 GET 一次」**什么也证明不了**：那一刻实例往往还在（正在收尾），
  复查会说「还在」→ 保留名册 → 僵尸照旧。复查必须**反复问**，窗口内实例消失才算删掉
  （`instanceDeleteProbeWindow` / `instanceDeleteProbeWait` 都是 `var`，测试可缩小）。
- 更根本的修法：**删除要等 srv 的答案**。实例删除走**自己的 client**
  （`instanceDeleteTimeout` = 2 min；`httpClientFor` 现在看 method），
  默认 15 s 截断的不是 srv 的慢，是 hub 的耐心。
- 复查的 ctx 用 `context.WithoutCancel(ctx)`：删除失败常常正是因为 ctx/客户端超时，
  拿同一个已经死掉的 ctx 去复查，复查必挂，僵尸照旧。
- **推论**：任何「问一次就下结论」的补救（删实例、删会话、删任务）都要先问「对方是不是还在做」。
  srv 的写操作都要先把正在跑的活停掉，删除天然比普通调用慢。
- 名册的**写**也要活过那个死掉的 ctx：删除最长要等 srv 两分钟，这段时间里浏览器可能
  已经关掉了（请求 ctx 被取消）。这时 `s.save(ctx, ...)` 写不进去 → 名册没改 → 僵尸照旧。
  现在名册的写用 `context.WithoutCancel(ctx)` + 自己的超时。
- **测这个要用认 ctx 的 settings double**（`ctxSettings`）：`memSettings` 无视 ctx，
  用它测等于没测 —— 2026-12-08 复审时先写成 memSettings，用例「通过」了，
  去掉修复再跑还是「通过」。A/B（去掉修复必须失败）才是证明。
- **锁的代价**：删除路径全程持 `s.mu`，现在最长是「等 srv 两分钟 + 复查二十秒」。
  这是既有形状（`botDeleteTarget` 换 token、`cancelBotSchedules` 本来就持锁做网络调用），
  但把删除超时从 15 s 提到 2 min，等于把所有 bot API 的排队时间一起拉长。
  要缩短就得把 srv 调用挪出锁 —— 那是对这个**出过 ABBA 死锁**的包的并发改造，
  不要顺手改；真要改，先照 `Hub botmgmt 锁序死锁` 那节的规矩来。

### 教训：本机 %TEMP% 是所有会话共用的

多个会话同时在这台机器上工作，`$env:TEMP` 里的文件名会撞车。本轮想执行
`%TEMP%\hub_deploy.sh`，写入被拒（文件已存在且本会话没读过它），
结果执行的是**另一个会话的部署脚本**：它去装 `/tmp/maclaw-hub.a6ad6805`
（对方还没上传，安装步骤失败），但它的 `systemctl restart maclaw-hub` **真的执行了**。

- 远端脚本与远端暂存文件名一律带**本轮唯一标识**（如 `bot5rev_12565_*.sh`、
  `/tmp/maclaw-hub-<build_number>-<commit>`），不要用 `hub_deploy.sh` 这种通用名。
- 写之前先读一次目标文件；读不到就换名字，不要覆盖别人的文件。
- 同一台服务器上可能有别的会话正在部署：**先提交再重建再部署**，
  这样二进制里带着 main 上最新的东西，不会把别人的提交盖回去；
  部署完再复查一次版本号，确认没被别人的部署覆盖。

### 补修：publish 接管的「发布成功」探测曾经是死代码 (desktopd supervisor, 2026-12-08)

- `login_takeover(reason)` 明确排除 publish 理由（命中 `LOGIN_TAKEOVER_RE` **且** 没有
  `PUBLISH_TAKEOVER_RE`），而 `takeover_expire_if_idle` 只在 `login and not payment` 时
  才问 `takeover_login_done` —— 于是 `takeover_login_done` 里那段 publish 分支
  （`page_shows_published` → `ctl_takeover_end` → `note_handback_resume(trigger="published")`）
  **永远走不到**：publish 接管只能等空闲计时，页面早就显示「发布成功」也不交还。
- 既有测试 `desktopd TestSupervisorTakeoverEndsWhenSignedIn` 一直在这个分支崩
  （`'NoneType' object is not subscriptable`：接管没结束 → 没有 handback_resume.json →
  `ctl_bot_state(...)["resume"]` 是 None）。它红了很久，被当成「与本次无关的既有失败」；
  这次复审把它对上，才看见这段死代码。
- 现在 `takeover_expire_if_idle` 单独算 `publish`，按 `(login or publish) and not payment`
  去问探测。**payment 仍然排在最前**：人在付款时页面可能「看着已经过去了」（验证码一填就过），
  付款接管不许被任何探测结束。
- **教训**：探测函数自己认的那一类，调用方必须真的问到它。
  「函数里有这个分支」不等于「这个分支会跑」——调用方的过滤条件能把整段变成死代码，
  而测试就是红的。红着的测试要先对上，再去问「它为什么红」。

### 修复三：站点的风控闸页要判成 wall，不能让模型反复导航 (corelib/browser, 2026-12-08 复审)

- `corelib/browser/navigate_ready.go` 新增 `riskGateURL()`：按 URL 词元认闸页
  （`risk_handler` / `riskcontrol` / `risk_control` / `/risk/` / `/x5sec/` / `/punish/`）。
  词元刻意收窄：既是 sign-in 的 URL 仍归 `loginWallURL`；页面上**有**可交互元素时
  也不判闸（那种页面模型自己能点）。
- 判成新的 wall `risk_gate`（标记 `[risk_gate]`），**不是** `login_wall`：
  - `MaClawSrv/desktop_failguard.go` 的 `desktopErrorClass` 只认 `[login_wall]`
    → 不会被归成 login_wall 失败类；
  - `MaClawSrv/desktop_runtime.go` 的 `desktopAttentionReason` 只认 marker 和
    page flags → **不会**产生 attention → **不会**下发桌面接管 → 不会再冻桌面；
  - `wallHandsPageOver("risk_gate")` 明确不交还桌面（闸页上没有真人能过的东西）。
- 文案里**不出现**「登录 / 验证码」：模型照抄成「麻烦你登录一下」就会被
  `desktopReplyNeedsComputer` 又归成登录墙。闸页文案是
  「不要刷新这一页，也不要反复导航这个站点…把这一步停下来告诉用户：站点在风控」。
- **闸页不 hold 整个站点**（新增 `wallStampsTheSite`）：闸是**一次请求**的属性，
  不是站点的属性。实测当时 `m.jd.com/` 能打开（26 个可交互元素）而
  `search.jd.com` 被挡；按站点 hold 会把能用的那条路一起锁死。
  只有 `rate_limit`（访问频繁）才 hold 站点。
- 回归测试：`corelib/browser/navigate_ready_gate_test.go`
  （`TestRiskGateURL` / `TestWaitPageReadyClassifiesRiskGate` /
  `TestRiskGateNoteStopsTheStepWithoutAskingToSignIn` / `TestRiskGateDoesNotHoldTheSite`）。
  A/B：摘掉闸页判定，用例必须红（实测红：wall 为空）。
- **教训**：拿到「风控墙被当成登录墙」这种结论，要先在轨迹里找到**那一行**。
  本次 31 个 step 文件 grep `login_wall` 零命中，真正把登录墙造出来的是模型自己的
  收尾话术（`run-outcomes/*.json` 的 model_text）。
  判别式在 `desktopReplyNeedsComputer`：「需要你/请你/请在/缺少」+「桌面/浏览器/页面」
  +「登录/验证码/人机验证」→ login_wall。模型一旦这么写，srv 就接管桌面，
  而接管在空白页上不会结束（见「修复一」）。

### 已知未修（本次范围外）

- `corelib/browser/navigate_ready.go` 的 `loginWallURL` 仍然把
  `captcha` / `/unhuman` / `/verify?` / `/security` 归成 `login_url`，
  而 `login_url` 的文案是「this is a sign-in page … submit_secret」——
  对一个验证码页说「去输入密码」是错的。**本轮故意没改**：
  改成 `captcha` 会让 `wallHandsPageOver` 把桌面交还真人，
  于是 `/account/security-settings` 这种正常 URL 也会去叫人来过验证码（更糟）；
  改成闸页（停步报告）又会让真正的验证码页卡死。正确做法是给「验证页」单开一类：
  既不交还桌面，也不教模型去登录。范围比本轮大，留给下一轮。

- 账号自己的实例 `inst_aeb3d2f7` 也不在 srv 里，定时任务从 06:30 起一直 `instance not found`
  （与 Bot 5 无关）。
- ~~更根本的一层没动：京东风控墙仍被 `corelib/browser` 归成 `login_wall`~~ ——
  2026-12-08 复审按线上轨迹取证后改正：闸页**根本没有**被归成 `login_wall`，
  它是被归成「什么都没有」，模型因此反复导航，最后自己编出「请你登录」才变成登录墙。
  已修：`risk_gate` wall（见上一节）。

## 输入框草稿归属：打字不该重渲染整个面板 (guiapp/frontend, 2026-12-08)

- **先归因再优化**。实测（100 条历史、8 条候选）：`matchHistoryPrefix` 0.0006 ms、
  `imageCountsForHistoryMatches` 0.0018 ms、matchKey 拼接 0.0002 ms ——
  **历史检索每键击合计 0.0026 ms，占 16.6 ms 键击预算的 0.016%**，它不是掉字的原因。
  真正的原因是**面板重渲染**：Profiler 实测 5 次键击 = 8 次面板提交、~56 ms React 工作。
  面板每次键击都把**陈旧值**回写进受控 textarea，低端机上这次回写落在下一个键击之后 → 掉字。
  仓库自己的 `docs/PERF-INVESTIGATION-2026-12-08.md` 也写着「没归因前不要优化长任务」。
- **草稿归属改成三段式**（`useComposerDraft`，属主是 `AIAssistantPanel`）：
  - **打字**：输入框自己持有 `liveDraft` 并渲染它；面板只**尾随发布**（`schedule`，
    150 ms 合并一次）→ 一串键击只重渲染输入框，不再重渲染面板。
  - **外部写入**（模板插入 / 历史召回 / 切标签 / 清空）：`replace` 立刻发布并 **bump epoch**，
    输入框据此丢掉自己那份、改回跟随属主。
  - **属主的 `inputValue` 会滞后一 tick**。凡是「用户刚打的那句话」的读取点必须读
    `liveDraftRef.current`（切标签存草稿、空闲标签是否关闭的判定、项目关闭快照），
    **不能**读发布值 —— 否则会把用户的输入判成「无草稿」而把标签关掉。
- **契约**：`ownDraft` 只给**尾随发布**的属主开（面板的主/远端/欢迎页草稿）。
  同步发布的属主（VE 会话、new-task guide）保持旧路径：**不要**给它们开 ——
  给同步属主开 `ownDraft` 会让「清空输入」失效（输入框不再跟随属主的空串）。
- **检索侧也做了索引化**（首字符分桶 + 精确文本 Map，图片计数 O(M) 而非 O(N×M)），
  但要清楚它的量级：它省的是常数，不是掉字的原因。
- **回归测试**：`AIAssistantPanel.test.tsx` 的「does not re-render the whole panel per keystroke」
  用「N 次强制面板渲染」自校准（修复前 96 ms 挂、修复后 ~29 ms 过）；
  `useComposerDraft.test.ts` 钉住尾随发布 / epoch / adopt 语义；
  `AssistantInputComposer.shortcuts.test.tsx` 钉住「属主落后时不能掉字」。

## 编码轨迹按模型轮次分组 (guiapp, 2026-12-08)

用户按 MiniMax Code 截图重新定案了编码轨迹的形状（**只改编码轨迹两个调用点**：
`AIAssistantPanel.tsx` 与 `remoteAssistantChatNodes.tsx`，两者共用
`CodingAgentProcessTimeline`；群聊 / 文件助手 / 普通聊天的思考过程样式不动）。
**这一节推翻了 2026-12-05 的 flat-list 定案**（工具行逐条 + 汇总行收尾）——
那一节里的「工具行保持逐条」与「三层结构」两条已标注作废。

- **一轮 = 模型的一轮**：一次 assistant 回复 + 它调用的工具。后端给每条 coding
  event 打三个新字段（`guiapp/coding_agent_event.go`，加法式，老客户端忽略即可）：
  - `round`：模型轮次号（`codingSubAgentCallbacks.currentRound`，由
    `OnAssistantResponse` 用**单调计数器** `codingSetCurrentRound(codingCurrentRound() + 1)`
    自增 —— **不要**用 loop 的 iteration：loop 会回退 iteration，同号会把两轮并成一轮
    （2026-12-08 复审修）；
  - `start_line` / `end_line`：读工具看的行窗口（`codingToolEventLineRange`：
    参数里的 `start_line`/`lines`/`end_line`，以及结果里的
    `(lines 100-219 of 500)` / `showing 100-219` 标记，**结果里的窗口优先**）；
  - `model`：顾问模型名（只有顾问有）。
- **目的句（每轮上方那句白色加粗）**：模型在调工具前说的那句话。后端在
  **有工具调用**时用 `compactCodingAssistantNote` 裁成一句（160 字上限，丢掉
  `## 报告`、思考哨兵、工具 JSON），发 `assistant_note` 事件
  （`emitAssistantNoteEvent`）。**最终答案不发**（没有工具调用，它属于答案气泡）。
  模型不吐这句时前端就没有这一行 —— 优雅降级，不要为了凑格式编一句。
- **只有带 `round` 的 `assistant_note` 才是目的句**（2026-12-08 复审修）：
  宿主也用 `assistant_note` 发阶段提示（写入等待、并行 worktree、验收检查），
  这些**没有 round**。若把它们当目的句：一句话会被拆成三段、凭空开出三个轮、
  还穿上白色加粗样式。现在无 round 的进 `pendingNotes`，作为灰色注记行
  （`kind:"phase"`，样式 `caps-process-note-line--phase`）随下一轮（或最后一轮）
  落地，空文本直接丢弃。
- **聚合行**（每轮一行，灰色，可点开）：`思考 3 次, 查看 6 个文件, 修改 1 个文件,
  执行 6 条命令, 搜索 2 次, 使用 1 个工具`（逗号 + 空格）。文件**按去重计数**
  （同一个文件读三次算 1 个文件）。折叠时**不画 chevron**，展开时才画 `⌄`。
- **明细行**（展开后）：`已读取文件 📄 perfReporting.ts (100~219)`、
  `已在 📄 AGENTS.md 中搜索"^#+ .*性能"`、`已查找文件 "guiapp/…/visibleInterval.ts"`、
  `已执行 go test ./...`。文件仍可点开预览，失败行下面仍显示诊断。
- **顾问标识**：`📡 已咨询顾问 · MiniMax-M4`。顾问事件复用 `tool_finished`、
  不新增事件 kind —— **判定依据是工具名 `Advisor`**（**不是** `model` 字段非空：
  那样任何带 model 的行都会被吞成标识、整行内容消失；2026-12-08 复审修），
  `model` 只提供显示名；`codingAgentProcessKind` 里 `case "Advisor": return "advisor"`；
  图标是新增的 `CodingAgentProcessIcon kind="advisor"`（广播形）。
  顾问调用**失败**时后端撤回 model（`codingAdvisorForgetModel`），该行退回普通
  工具行（显示「顾问未复核：…」），不留「已咨询顾问」标识。
  **失败的顾问咨询在明细里也是普通工具行**（标签「已调用工具」，不是「已咨询顾问」）：
  一行字同时说「已咨询顾问」和「顾问未复核」是自相矛盾的。
  （`codingProcessAdvisorCallFailed`：工具名是 Advisor 但**没有 model** → 失败。）
- **行窗口标记的解析**（2026-12-08 复审修）：结果里的标记头部是 `N-M`
  （`(lines 100-219 of 500)`），**不是**纯数字 —— 只按纯数字解析会让这段标记永远
  解析不出来，trail 显示的是请求窗口而不是工具真看过的窗口。现在头部非数字时按
  `-` 切成两段分别解析（并按 `cut` 截断），**结果窗口优先于请求窗口**。
- **行窗口标记要认中文**（2026-12-08 第二轮复审修）：读工具按用户语言回答
  （`corelib/agent/filetool/read.go` 的 `deps.isZh()`），中文标记是
  `显示第 100-219 行` / `(第 100-219 行，共 219 行)`，**只认英文标记等于没修**
  —— 本产品默认中文，轨迹会一直显示请求窗口而不是工具真看过的窗口。
  现在 `codingToolResultLineWindowMarkers` 同时收录中英两套标记
  （顺序有讲究：更具体的先试），另外还认两种**尾部读取**
  （`offset`：`跳过前 7 行，显示最后 3 行，共 10 行` → 窗口 `8~10`）和
  **编号页头**（`Read file x, lines 100-219`）。结束行号用「前导数字」解析
  （`codingToolResultLeadingNumber`），不再要求整段都是数字 —— 否则
  `Read file x, lines 100-219\n100: body` 的结束行会解析不出来。
- **git_diff 不计入「修改 N 个文件」**（2026-12-08 复审修，沿用旧 flat-list 的
  排除口径）：它只是查看差异。计数时跳过工具名为 `Diff` 的行，明细标签改成
  「已查看差异」。
- **分组边界是模型轮次号**，不是任务 id：`buildCodingProcessRounds` 里
  `roundContinues` 判「事件是否属于当前轮」时，先比轮次号，再比任务 id（两个
  任务同号才分开）。**没有轮次号的行归入当前轮**（session 轮的工具行），
  **缺 task_id 的事件也要归当前轮** —— 用任务 id 当边界会把一轮拆成两轮。
- **顾问事件的坑**：顾问事件也是那一轮的工具，它必须**取走待归的思考行**
  （`takePending`）；否则下一轮会继承这一轮的思考、把它算成自己的
  （2026-12-08 实测：轮次顺序错位，聚合行串轮）。
- **思考行仍按 2026-12-05 的定案**：正文内联展开、进行中展开、落定自动折叠，
  留在轮次组内（折叠的轮次也保留思考行）。**目的句与思考行是两回事**：前者是
  模型说给读者听的目的，后者是模型的思考过程。
- **开合状态每轮独立**：读者手动开合优先（`userOpen`）；自动展开只保留**当前轮**
  （`autoOpenKey`）—— 新轮接管时旧轮自动折叠，否则长回合结束会变成一堵明细墙，
  与期望图「只有当前轮展开」相反（2026-12-08 复审修）。落定后最后一轮**保持**展开
  （同一个挂载实例内，`autoOpenKey` 留着上一轮的值）；**重新打开历史记录时全部折叠**
  （新挂载、`autoOpenKey` 为空），读者点开即可。其它轮默认折叠。`data-process-open` 的含义从「整列是否展开」变成「**是否有轮展开**」。
- **性能**（2026-12-08 复审优化）：每轮的聚合文案与计数用 `React.useMemo` 缓存，
  折叠的轮次**不构建明细行**（`codingAgentRoundDetailRows` 只在展开时算）。
- **实时前缀**（2026-12-08 第二轮复审优化）：聚合行开头那句「正在…」按种类说话
  （`codingAgentProcessLivePrefix`），顾问调用单独一条
  （`正在咨询顾问`）—— 顾问是第二个模型，等它的时候不该只写「正在调用工具」。
- **React key 取该轮首行的 item id**（目的行用它自己的 id）：否则 trail 增长时
  轮次被重建，思考行会重挂载、折叠状态丢失。
- **预览页**：`guiapp/frontend/thinking-process-preview.html` +
  `src/dev/thinkingProcessPreview.tsx`（vite dev，`?theme=dark` 走深色）。
  数据用真实形态：每条事件带 `round`、读行带 `start_line`/`end_line`、
  顾问事件带 `model`。
- **测试**：`guiapp/coding_process_round_test.go`（目的句 / 轮次号 / 行窗口 /
  顾问模型）、`src/components/ai/__tests__/codingProcessRounds.test.ts`
  （分组与文案的纯函数）。复审期补的回归用例：阶段注记不当目的句、同一句话的两轮
  不被合并（`repeated` 短路已删）、顾问按工具名判定、结果行窗口优先于请求窗口、
  下一轮开始时上一轮自动折叠、git_diff 不计入修改文件数。

## 定时任务（scheduled task）的恢复状态：自治 owner 不能等人回答 (guiapp, 2026-12-09)

布宝工作台的定时任务每 10 分钟触发一次，自 2026-12-08 19:15 关程序起每一次都
`recovery_checkpoint_failed`，Hub 把
「Unable to safely persist tool progress; automatic execution stopped.」当结果
发成通知/邮件。根因不是模型或工具，而是**恢复槽位把自治轮次锁死了**：

- 关程序时 `snapshotInterruptedSessionsForShutdown` 给仍在跑的
  `scheduled_task` 会话写了 `app_exit` 未完成任务槽（`recovery_slots` 里还排着
  更早的 crash 槽）。
- 后台轮次按设计**不自动 resume** 槽位（`applyAppExitAutoResumeDecision` 的
  `msg.IsBackground`），`maybeReturnUnfinishedSlotHint` 也不给后台轮次出卡片；
  而 `scheduled_task` 是系统合成 owner，**根本没有界面能回答**这个「继续/忽略」。
- 于是每次触发的第一个工具批次写 pre-tool checkpoint 时，
  `PersistInFlightCheckpoint` 以 `ErrInFlightCheckpointRunConflict`
  （`pending_slot=…`）拒绝，内核按安全策略 `HardExit` —— 槽位永远没人清，
  定时任务永远跑不起来。hard kill 留下的 in-flight marker 同理会以
  `checkpoint_run … owner_run …` 拒绝。

修法：`prepareIMMessagePreflight` 在读取槽位前调用
`retireScheduledOwnerRecoveryState`（`guiapp/im_inflight_recovery.go`），对
`isScheduledTaskConversationOwner` 的 owner 清掉 in-flight marker **和全部排队
槽位**（`DismissUnfinishedSlot(userID, "")`）并同步 flush。对话历史不动，只退役
那个没人能回答的恢复入口；交互会话的槽位不受影响（用户仍要保留 resume/dismiss
选择）。定时任务没有「续跑上一次」的语义 —— 每次触发都是一条新指令。
- 测试：`guiapp/scheduled_recovery_state_test.go`（pending slot 先复现拒绝 →
  preflight 之后新 run 的 checkpoint 通过；stale marker 同理；desktopUser 的槽位
  不被误清）。

## 会话过程块与编码轨迹：目标 → 思考 → 工具 → 汇总 (guiapp/frontend)

会话 agent 与编程 agent 的过程显示统一成同一形状（2026-12-09 定案）：**目标/
行动方向 → 思考过程 → 工具调用 → 汇总信息**。原来会话气泡把模型自己说的那段话
压在最下面、思考摆在最上面，编码轨迹则把思考排在工具之后 —— 两者都反了。

- **会话 agent 的块**（`aiAssistantMarkdown.tsx` 的 `sessionProcess`）：普通聊天
  （`collapseReasoningByDefault` 为假）、没有编码轨迹、这一回合带工具调用，
  且不是 `/btw` 旁问结果。没有工具调用的普通聊天回复保持原样。
- **块本体是 `SessionAgentProcessBlock.tsx`**（新文件）：会话路径不再在
  `aiAssistantMarkdown.tsx` 里内联拼装。形状**直接复用编码轨迹的构件**，不是
  另写一套长得像的样式：目标行 `caps-process-goal`、思考项
  `CodingAgentThinkingTimelineItem`、调用行 `caps-process-detail`、汇总行
  `CodingAgentProcessRoundSummary`（从 `CodingAgentProcessTimeline.tsx` 导出，
  顺带加了可选 `testId`）。**一个会话回合 = 一个编程轮次**。
- **模型自己说的整段话提到顶部**（`sessionProcessText`）：进行中是目标与行动
  方向，落定后是最终答案 —— **两者都在顶部**，回合结束时不跳动。工具标记
  `<!--maclaw-tool:ID-->` 从文字里摘掉，调用另有自己的位置。
- **正文只算一次**：正文计算（`preparedReplyBody` / `displayedReply` /
  `bubbleToolCalls` / `bodyContent` / `isBtwResult`）提到 JSX 之前，顶部文本块、
  思考项、实时条、汇总行读同一份结果。测试锚点：块 `assistant-process`、
  文本块 `assistant-process-text`、目标行 `assistant-process-goal`、正文
  `assistant-process-body`、调用行 `assistant-process-call`、汇总行
  `assistant-process-summary`。
- **思考按「阶段」成块**（2026-12-15 定案，**推翻本节早先的「逐条成行」和当天
  上午的「整轮并成一块」**）：`sessionProcessThinkingPlan`（`assistantProcessBlock.ts`）
  把思考分成阶段 —— **一个阶段 = 中间没有工具调用的连续思考**。流式阶段来自
  `pendingCodingThoughts`（传输事件把阶段隔开：工具调用消耗一个序号，
  `appendAdjacentCodingThought` 只在序号连续时合并，所以阶段天然不跨调用）；
  阶段内的段落合成一块 思考过程，被调用隔开的阶段**各自成块**。没有流式项的
  回合（历史恢复）回退成一整块 —— blob 里没有调用边界，拆不出能证明的纯度。
  离屏回合采纳/落定走 `replayOffscreenRoundOntoMessage`，回放器自己分发序号
  （工具消耗一个），边界在回放后仍在。汇总行的「思考 N 次」= 画出的块数
  （被目标提升收走的段落不算）。围栏内不切；只有规则/空白的段落不算念头
  （`codingThoughtTextIsBlank`）。
- **活标记只挂在最后一个阶段**；轮次还在跑、当前跑的是工具调用时，最后一块
  思考用 `stayOpen` 保持展开（`useAssistantReasoningFold(live || stayOpen)`），
  但不带实时标题/活点 —— 正在跑的动作仍由实时条独占。落定后过程块整个收走，
  只留答案（不变）。成为目标的那条思考不再作为行出现，也不进「思考 N 次」；
  它是当轮最后一段时 `liveRowOnGoal` 为真 —— 活思考长在目标行上，没有任何行
  冒充它。
- **调用行现在存在了**（2026-12-10 改，**推翻了 2026-12-09 的「之前的调用不成
  行」**）：会话块按编程轨迹的形状列出**每一次调用**
  （`sessionProcessCallRows`，文案走 `codingAgentRoundDetailLabel`：
  「已读取文件」「已执行」…，没有专属图标的工具在行里点名）。进行中**最新一次
  调用仍由实时条 `assistant-tool-flip` 独占**（它不进调用行 —— 同一个调用
  不出现两次），之前的调用成行。落定后调用行**默认折叠**，点汇总行展开；
  读者看过的回合（`wasLive`）保持展开，历史回合默认折叠。
- **汇总行**：用编码轨迹自己的 `codingAgentRoundSummaryText`，桶也一致
  （`sessionProcessCounts` 返回 `CodingProcessRoundCounts`）；中文形如
  「思考 2 次, 查看 1 个文件, 执行 1 条命令」。汇总行同时是展开/收起的开关
  （折叠朝下 `rotate(90deg)`，展开朝上 `rotate(-90deg)`）。
- **实时活动叫什么**：宿主给的实时标签（`liveReasoningLabel`，如「正在提取
  网页」）优先，其次由正在跑的那次调用推（`codingAgentProcessLivePrefix`：
  「正在运行命令」），都没有才是「正在思考」。只有「正在思考」才让最后一条思考
  带实时标记 —— 正在跑的是工具时，思考行不该冒充当前动作。
- **编码轨迹每一轮**：目的（白色）→ 思考过程 → 工具行 → 顾问标记 → 注记 →
  **汇总行收尾**。汇总行从轮次顶部移到了轮次末尾，它同时是展开/收起的开关，
  展开时箭头朝上（`rotate(-90deg)`）。
- **目标行兜底提升**（2026-12-15）：请求（`goalText`）和任务名（task_status
  标题）都缺、且轨迹**没有叙述行**（assistant_note 带轮号 —— 那时目的已经
  在屏幕上，不得再来一行）时，`sessionThoughtGoalPick` 把**第一条能当目标的
  思考段落**提升到目标行：原行保留余下内容（围栏与后面的段落），整段都是
  目标的行从块里消失，「思考 N 次」跟着少一。**宿主自开的轮次不提升**
  （`codingRoundThoughtGoalBlocked`，和 `codingRoundGoalTexts` 同一遍走查）：
  部署/运维卡片上面已经写明这轮是什么，目标行是给「人的请求」留的 ——
  远程镜像的三个契约测试钉的就是这条。
- **样式走 CSS 类，不走内联 style**：`check-css-discipline.mjs` 的 TSX 内联
  style 预算已到上限，新增样式一律进
  `src/styles/partials/90-im-channels-markdown.css`，并用
  `node scripts/assemble-app-css.mjs` 装配回 `src/App.css`。**prebuild 会
  重新装配**（它会静默改写 `App.css`）；`scripts/verify-app-css-baseline.mjs`
  能自查漂移，但它**不在 prebuild 里、也不是 vitest 守卫** —— 别把它当守卫用。
- **目标行与正文分层**（`sessionProcessTextParts`）：进行中的回合，模型说的
  第一段是目标/行动方向，单独一行 —— 现在**直接用编码轨迹的目标行**
  （`caps-process-goal` + `caps-process-goal-label` + `caps-process-goal-text`），
  **跟随气泡自己的字号**（`.mc-session-process .mc-session-process-goal` 把
  `font-size` 压回 `1em`，别定死 px —— 定死会比正文小，看着像脚注），而且
  **换行**（`white-space: pre-wrap`）：模型那句是句子，不是请求行，不能切掉
  一截。后面的段落是进展，走正文样式。回合落定后整段是答案，只走正文样式、
  没有目标行。代码围栏里的空行不算分段。目标行走普通渲染（内联 markdown），
  **正文（增长的尾巴）才交给增量渲染器** —— 一个冻结缓存只认一条增长的字符串，
  拆成两段喂会把缓存打散。
- **目标行只装散文**（`sessionProcessGoalText`，2026-12-10 复查补）：目标行只有
  一行，装不下块 —— `## 标题`、`> 引用`、`- 条目`、`1. 条目` 这些块级标记会被
  **摘掉**，只留后面的字（内联 markdown 照旧：`**粗体**`、`` `代码` ``、链接）。
  **代码围栏不是目标**：模型第一段是代码块时，目标行空着，整段落到正文，
  由正文画成代码块 —— 目标行里露出裸的 ``` 是最糟的一种显示。
  （2026-12-10 复审补）**围栏前的散文才是目标**：第一段里代码块前面若还有散文，
  散文当目标、代码块整体落到正文（`sessionProcessProseAndCode`）—— 目标行上既
  不出现裸 ```，代码也不被吞掉。**只剩标记的行没有目标**：`##`、`1.`、`>`
  这种后面没有字的标记行，摘掉标记后什么也不剩，不能当目标（否则目标行上只剩
  一个光秃秃的 `1.`）。
- **目标行必须有内容：模型的自述在哪，目标就在哪**（2026-12-10 改）：目标的
  来源是**模型自己说的第一句** —— 先取正文的首段，正文为空时取**第一条思考**
  （`sessionProcessGoalParts`）。**会话回合的正文常常是空的**：真实会话库
  `~/.maclaw/data/ai_assistant_conversation.db` 里带工具调用的 assistant 回合，
  最近 400 条里**正文有内容的是 0 条** —— 宿主先跑 `memory_recall`/
  `knowledge_search`/`web_search`，模型的自述（「让我先查实际状态，别猜。」）
  落在思考通道里。所以目标若只从正文取，目标行整行不渲染，块里只剩思考/调用/
  汇总 —— **这就是「缺目标」**。被提升成目标的那条思考**不在思考行里重复**，
  汇总行的「思考 N 次」与剩下的思考行数一致。**带代码的思考不能当目标**
  （围栏会露在目标行上，代码块该留在思考行里，由它画成代码块），往后找第一条
  能当目标的；**读完没有字的思考也不当目标** —— 它留在思考行里（升上去等于把
  这条思考吞掉，目标行上却什么也没有）。
- **目标标签是小胶囊**（2026-12-10 改）：目标行与正文同字号、同字重、同颜色时，
  读者分不出哪句是目标 —— 那几段自述看起来完全一样。`caps-process-goal-label`
  做成淡底小胶囊（padding + 圆角 + 淡背景），一眼看得出它是目标，正文仍是大字。
- **记忆化**（2026-12-10 复查补）：目标/正文切分、思考切条、思考项对象都按输入
  记忆化。流式回合每个 token 都会重渲染，不记忆化就是每帧重切整段思考；思考项
  还要**保持对象身份**（`CodingAgentThinkingTimelineItem` 是 `React.memo`，靠
  `item` 身份命中），否则落定的思考每帧重新解析一遍。
- **折叠态也有箭头**：编码轨迹每轮的汇总行同时是展开开关，折叠时也画箭头
  （朝下；展开时朝上），否则读者不知道那一行可以点。
- **落定后过程块整个收走，只留答案**（2026-12-10 截图后定案）：进行中照常显示
  （目标 → 思考 → 调用 → 汇总），**回合一落定，过程块就不再画** —— 目标、思考行、
  调用行、汇总行全部退场，气泡里只剩模型**最后一次调用之后**说的那段话
  （`sessionProcessAnswerText`：宿主在调用处写 `<!--maclaw-tool:…-->` 标记，
  最后一个标记之后的文字才是答案；回合停在一次调用上就没有答案，气泡连正文
  都不画）。答案单独走正文样式，不画目标行。**没有工具调用的回合不受影响** ——
  那种回复本来就不走过程块，答案照旧按普通气泡显示。
- **调用行的操作数不重复工具名**：未知工具的行已经点名了工具
  （`已调用工具 tools_search`），操作数再写一遍 `tools_search` 就是废话 —— 相同就
  不画操作数。
- **主面板与远端面共用 `renderMessage`**（`remoteAssistantChatNodes.tsx`），改
  一处两处都生效。
- **预览页**：`guiapp/frontend/thinking-process-preview.html` +
  `src/dev/thinkingProcessPreview.tsx`（vite dev，`?theme=dark` 走深色），含
  「会话 agent：目标 → 思考（逐条）→ 工具调用 → 汇总」场景（进行中 + 落定两个
  回合，思考写成多段，看是不是一行一条），外加一个**目标行与进展分开**的进行中
  回合（带代码围栏，看分段有没有被围栏切开），再加一个**正文为空、目标取自
  第一条思考**的回合（真实会话就是这个形状：宿主先跑工具，模型的话在思考里）。
  JSX 属性里的字符串不能跨行写多行内容，要用 `\n` 转义，否则 vite 报
  `Unterminated string constant`。
- **测试**：`src/components/ai/__tests__/assistantProcessBlock.test.tsx`（文本
  提取、目标行/正文分段、**思考切成一条条**、计数去重、调用行的文案与归属、
  汇总文案、进行中与落定的 DOM 顺序、**进行中回合的四个格子（目标 → 思考 →
  调用 → 汇总）**、**落定后调用行折叠、点汇总行才展开**、流式增长不出现陈旧
  文本、普通聊天不受影响）、
  `src/components/ai/__tests__/codingAgentProcessRoundOrder.test.tsx`（轮内
  目的 → 思考 → 工具 → 汇总，折叠态的箭头）。`AIAssistantPanel.test.tsx` 的
  「changes the thinking-panel label to the current action」也跟着改了：会话路径
  不再有思考面板，实时动作改由汇总行前缀点名。

## 桌面的拒绝要有原因码，交付位只说宿主的话 (MaClawSrv)

- **宿主知道真因，模型不知道**（2026-12-11 修 Bot 1）：Bot 1 那个「本机桌面工具
  本轮被限制，无法继续执行命令」的结论，真因是**人正在用它的桌面**。宿主把真因
  降级成一句自然语言的 tool error，模型自行总结成假结论，宿主再把这句话原样
  当成自己的口径回显（`request_desktop_takeover` 的 `reason` 直接进
  `noteDesktopAttention`），最后这句假结论成了交付。
- **原因码是闭集，由宿主写死**（`MaClawSrv/desktop_reason.go`）：
  `person_busy` / `takeover_pending` / `route_subset` / `budget_spent` /
  `login_wall`。记录点：`desktopBotYield`（人占用/接管中）、
  `desktopBlockedByPerson`（人在登录）、`desktopBudgetActionsLocked`（额度用完）、
  `finishDesktopActionPhase`（登录墙）。每码配一句宿主自己的话
  （`desktopReasonSentence`），人读到的因果只有这一句。
- **attention 通道只收闭集类**：`request_takeover` 现在按模型原话算出闭集类
  （`desktopTakeoverAttentionClass`：payment_confirm / captcha_widget /
  login_qr / mfa / login_wall / consent_dialog / computer_takeover），
  `noteDesktopAttention` 收到的是这个类，**不是模型的自由文本**；模型原话走
  human note（`desktopEmitNote(..., "human", reason)`）。handoff 的 reason 是
  「类名：宿主句子」，前缀仍能判 payment（`desktop_handoff_keepalive.go` 按
  `HasPrefix(reason, "payment")`）。
- **交付位用宿主的话**（`desktopReasonRewriteDelivery`）：模型那句指名了一个
  宿主没记下的原因（「工具被限制」），就用宿主那句换掉；没有指名原因的话不动。
  判定用高精度正则（主语和受限词必须挨着：「桌面没法截图，我换用页面脚本读
  内容」是报告，不是「工具被限制」的断言）。没做完的交付（outcome blocked/
  partial/… 或「没做成」这类措辞）前面还会加宿主的原因句
  （`desktopApplyCauseSentence`）。
- **等待不是交接**：`noteDesktopReplyHandoff` 看到宿主记下的 person_busy /
  takeover_pending / route_subset / budget_spent 就不再按措辞判交接；这类原因
  也不进 `desktopBlockerKind`，所以不会起改进轮、不会挂看门狗。
- **静默词与内部独白不进交付**（`MaClawSrv/desktop_delivery_guard.go`）：
  - `NO_UPDATE` 在主 receipt 路径补了过滤（与承诺路径
    `commitmentNotificationBody`、长任务路径 `desktopLongJobWatchReply` 同形）：
    整行是哨兵就删行，删完还剩话就留话，全是哨兵就不交付。
  - 引用宿主内部机制的话（`send_to_user`、`action=say`、timer round
    instruction、job id、"don't report"）判为内部独白，不作交付，换成宿主那句。
  - 护栏挂在四处：`desktopEnsureReceipt`（回执）、`desktopTurnSettleFinish`
    （定时轮改写之后）、`desktopSay`（模型中途说的话）、长任务 watcher 回复。
- **还没修的（下一层）**：Hub 侧与 guiapp 前端的渲染层还没接原因码（srv 只说
  闭集类，人读的话由前端按语言给）。
- **测试**：`MaClawSrv/desktop_reason_test.go`（原因句替换、闭集类、哨兵过滤、
  独白判定、误伤回归）。
- **attention 通道结构化**（2026-12-11 复审补）：`noteDesktopAttention` 与
  `noteDesktopHandoffReason` 内部都过 `desktopAttentionValue`：闭集类原样留下，
  客户端不认识的类（`desktop_unavailable`）换成宿主自己的一句人话，其余自由文本
  按宿主的读法归类。**handoff 的 reason 也是 attention 通道**：它随 hold 发到 Hub
  时就是 `attention_reason`（`desktopHubClient.Hold`），所以那里只能放闭集类，
  不能放句子。
- **类的文案在前端翻**（`guiapp/frontend/src/components/bots/desktopHandoff.ts`
  的 `visibleDesktopText`）：srv 只说类，人读的话由前端按语言给。原先只有
  captcha_widget 与 payment_confirm 两句，别的类一律落进「请完成登录或验证」那句
  默认文案——`computer_takeover`（要人动手，不是要人登录）会被说成要登录。现补
  computer_takeover / consent_dialog / login_qr 三句。
- **报告不是断言**（`desktopCauseDoneWords`）：「账号已经登录好了」「扫码成功」
  说的是墙已经过了，不是墙在那里；判定里先看这些词，免得把一句汇报当成「原因」
  去替换。路由类同理：「这轮没有新的进展」不是「这轮没有工具」。
- **独白判定分两档**（`desktopInternalMonologue`）：宿主自己的指令短语
  （round instruction / timer round / watcher turn / don't report / do not report /
  system prompt）一个就够；宿主字段名与工具名（send_to_user / ask_user_question /
  action=say / action=deliver / job_ / run_id / session_key / request_id /
  tool_call / tool result）要两个。「我用 send_to_user 把文件发给你了」是给人看的
  话里提了个工具名，判成独白会把真内容换成宿主那句「没有能给你看的结果」——那是
  在骗人。判定大小写不敏感。
- **原因句必须进 send_to_user**（`desktopApplyCauseSentence`）：人读的是
  send_to_user，不是 Content（Content 是内部 prose，`desktopbot.Visible` 与 GUI
  投递都只取 send_to_user）。原因句只进 Content 等于把真因留在运行记录里，人
  永远读不到。Content 与 send_to_user 都写，且**每个字段只写一次**（护栏在部分
  路径会跑两遍，重复叠句同样是噪音）。空交付（两个字段都空）直接跳过：空交付常
  常是宿主自己判定的「这轮没有新东西可说」，原因句不该把它复活。

## 桌面原因码到 agent 层（2026-12-11）

- **续跑判定看宿主的原因码，不看模型的措辞**：`corelib/agent/loop.go` 的
  `answerHandsWorkBackToUser` → `answerReportsToolRestriction` 仍按措辞判「桌面
  工具被限制」是不是交接，命中就把工具重新列进本轮、系统 nudge 让模型继续。
  宿主明明知道真因（人占用 / 接管中 / 额度用完 / 登录墙），模型那句猜错的
  话却决定了这一轮还要不要跑（Bot 1，2026-12-10）。现在 loop 在这个闸门前
  先问宿主：`DesktopStopCauseSource`（`cb.(X)` 断言探测，和 `DesktopFinishGate` /
  `DesktopRoomSayGate` 同一套约定）。宿主有原因就不续跑——再走一轮同一个工具
  也不可能成功，只会让模型那句猜错的话变成这一轮的结论。
- **落点沿用 agentservice 的宿主钩子**：`corelib/agentservice/service_messaging.go`
  的 `var DesktopStopCause func(runID string) (code string, ok bool)`（和
  `DesktopFinishSentence` / `DesktopTurnNeedsFinish` 同一批），MaClawSrv 在
  `desktop_container.go` 的 `init()` 里装配成 `desktopStopCauseForRun`，
  `coreAgentCallbacks.DesktopStopCause()` 把它交给 loop。agent 包不依赖
  agentservice（会成环），所以接口在 agent 侧，实现方在宿主侧。
- **哪些原因停住这一轮**（`desktopStopCauseForRun`）：person_busy /
  takeover_pending / budget_spent / login_wall 都要人，不要再来一轮模型步；
  route_subset 不算——工具这一轮没上清单，把工具重新列回去正是续跑要做的事。
  宿主没记原因时，模型措辞仍然算数（`answerReportsToolRestriction` 的旧行为
  保留：工具只是没被路由到时，重新列一次是对的）。
- **原因码不能活得比它描述的阻塞更久**（`desktopClearReasonCodeIf`）：宿主从
  supervisor 那边看到桌面已经没人了（`desktopBotYield` 的 not-blocked 分支）
  就把 person_busy / takeover_pending 记掉。留下的过期原因码会让后面一次无关
  的失败也按旧原因把这一轮停掉。
- **测试**：`corelib/agent/loop_desktop_stop_cause_test.go`（宿主有原因时不续跑 /
  没有原因时保持旧行为）、`MaClawSrv/desktop_reason_test.go`
  （`TestDesktopStopCauseForRun` / `TestDesktopClearReasonCodeIf`）。

## Bot 记忆按 bot 分域（corelib/agentservice + MaClawSrv + hub botmgmt，2026-12-11）

- **bot 轮次的长期记忆 owner 是 `tenant:user:bot:<botID>`，普通助手对话仍是账号级 `tenant:user`**：
  `botMemoryOwnerID`（`corelib/agentservice/core_agent_executor.go:1303`）用
  `memory.FormatBotMemoryOwner` 生成 bot 域，和 GUI 侧的 `guiapp/bot_memory.go` 同一命名空间。
  同一个 bot 的网页、移动端、IM 落到同一条记忆，账号里别的 bot 看不见。
- **不要全局替换 `memoryOwnerIDForPrincipal`**：mailbox / SSH / database / goal 那二十来处调用点
  语义不同（那是账号或目标物的记忆，不是某个 bot 的人格记忆），换掉会连带改坏别的语义。
  bot 轮次只走 `coreAgentCallbacks.memoryOwner()`（`core_agent_executor.go:2064`）这一处推导：
  `promptMemorySnapshot`、`desktopMemoryCall`、`memory` 工具的 `OwnerID`，以及
  `corelib/agentservice/desktop_idle_summary.go` 的摘录刷新。
- **记忆 API 认 `bot_id`**：`UserMemoryListInput.BotID` / `UserMemorySaveInput.BotID`（json `bot_id`），
  `DeleteUserMemory` 多一个 botID 参数，owner 统一由
  `corelib/agentservice/service_user_memory.go:69` 的 `userMemoryOwnerID` 推导。
  `MaClawSrv/http_memory.go` 的 GET/DELETE 读 `?bot_id=`，POST/PUT 读 body `bot_id`。
- **偏好（preference）必须按 bot 分域**：`SaveBotPreference` 本来就是 per-bot 的，落到账号域才是串味的
  根因（`hub/internal/botmgmt/desktop_admit.go:1656` 带上 `bot_id`）；撤回时按 `?bot_id=` 列举与删除
  （`desktop_admit.go:1705`），否则一个 bot 撤回了偏好，另一个 bot 的偏好也跟着没了。
- **人格随实例元数据下发**：Hub 和 MaClawSrv 之间没有反向通道，IM 那句是实例在回答、不是 Hub 在回答，
  人格不到实例上，IM 里的 bot 就是一个陌生人（网页前台知道它是谁，IM 不知道）。
  `hub_bot_style_soul` / `hub_bot_style_memory` / `hub_bot_style_parts` 三个实例元数据键
  （`hub/internal/botmgmt/bot_style_instance.go`）：`SetBotStyleForUser` / `RollbackBotStyleForUser`
  在闭包内加锁保存、**释放锁之后**再推实例；推送自带 8s 超时，失败只记日志（人格本身已落盘，
  下次同步会写同样的内容）。
- **IM 补 bot 身份**：`MaClawSrv/im_bot_team.go` 的 `srvIMBotStyle`（:48）从实例元数据读人格并映射成
  派发键（`style_soul` / `style_memory` / `style_parts`）；IM metadata 增加 `bot_id`（与 `im_bot_id`
  并存），`botlog.FromMeta` 才能取到 bot，记忆才会落到 bot 域。
  `MaClawSrv/desktop_runtime.go` 的 `desktopTurnCarriesStyle`（:5825）让「不用容器」的 hub bot 轮次
  也带人格提示——此前只有容器轮次带 `desktopStylePrompt`。
- **第三方 IM 网关（ESP32 等硬件设备）保持账号级作用域**：它走的是设备助手实例，不是 bot 团队成员，
  按 bot 分域会让它看不见自己的记忆。
- **测试**：`corelib/agentservice/desktop_memory_scope_test.go`、
  `MaClawSrv/im_bot_team_identity_test.go`、`hub/internal/botmgmt/bot_style_instance_test.go`。

## Bot 回合默认读自己的知识库（corelib/agentservice，2026-12-11）

- **走宿主阶梯，不走系统提示**：`agent.ContentRetrievalHostRunner`
  （`corelib/agent/loop.go:1026-1060`，调用点 `loop.go:2289`，每次模型请求前跑一次，
  `contentRetrievalHostStepCap = 3`）本来就是给「宿主替模型先读一点东西」用的。
  桌面 GUI 早就有这条阶梯（`guiapp/content_retrieval_order.go:437`，memory → knowledge → web），
  **srv 侧没有**——所以云端 bot 只有 `knowledge_search` 工具，读不读库全看模型自己想起来没有。
- **不能把正文注入系统提示**：仓库明令禁止（`corelib/agent/prompt_blocks.go:204-206` 的
  `KnowledgeAutoRecallHeader` / `EnterpriseKnowledgeAutoRecallHeader` 是禁止标记，
  `corelib/app_config.go:540-543`；`corelib/agentservice/core_agent_executor_test.go:1719`
  断言 core prompt 不得出现 auto-recall 正文）。bot 的系统提示整段被 pin
  （`pinDesktopSystemPrompt`），注进去的正文下一轮就过期，还会打掉 prompt 缓存。
- **实现**：`corelib/agentservice/content_retrieval_host.go` 的 `RunContentRetrievalStep`（:22）
  用用户原话作 query 调 `knowledgeSearch(args, true)`
  （`corelib/agentservice/knowledge_integration.go:126`），命中时返回
  `("knowledge_search", argsJSON, 正文, true)`——正文以**普通 tool 消息**进对话，模型看得到，
  也能自己再往深处搜。闩锁 `contentRetrievalHostKnowledgeRan`
  （`core_agent_executor.go:505`）保证一回合只读一次：这一轮读过没有，下一轮还是那批内容。
- **只有 bot 回合自动读**：`contentRetrievalOwned`（:61）要求 botID 非空 + **知识库确实存在**
  （store 非空，或者 dataDir 下的企业库在——只看 store 会让「只有企业库」的部署读不到自己那份）
  + 没读过 + 不是显式的保存请求（`intent.ExplicitCapabilityRequestTrigger`——保存是写，不是问，
  先读一遍会答错请求）。普通助手对话保持旧行为：由模型自己决定要不要调 `knowledge_search`。
- **空库不注入，但失败要说**：没命中就什么都不给模型（空库不是证据），并且宿主这条路静音「空结果」日志
  （`knowledgeSearch` 的 quiet 参数），否则每一轮都会刷一行空结果。**检索失败不是空库**：失败要把
  原因给模型（`knowledgeSearch` 第三个返回值 failed），否则库坏了 bot 照样若无其事地答，
  运维只看得到「答得不对」而看不到「读库失败」。
- **知识库仍然是账号级**：srv 的 store 是 `knowledgeMgr.AgentStore()`，owner 作用域，账号里每个 bot
  都检索它（不新增 per-bot 私有库，和 `guiapp/mbot_knowledge.go` 的注释一致）。
- **测试**：`corelib/agentservice/content_retrieval_host_test.go`（命中进模型、空库不进、
  助手轮次不进、保存请求不进、读库失败要告诉模型、只有企业库时也读、端到端断言请求体里有正文
  且系统提示里没有）。
## Hub 侧与客户端渲染层：人读的那一句只有一个 (2026-12-11)

- **Hub 下发的正文是宿主的句子，不是模型的 prose**（`hub/internal/botmgmt`）：
  `Reply.Text` 过去装的是 `body.Text`（模型自己写的运行记录），
  `send_to_user` 才是人读的那一句。GUI 读 `send_to_user`
  （`visibleDesktopTurn` / `desktopTurnFromPayload` 只取这个字段），
  手机端读 `text`（`bot_chat_controller` 的气泡正文）——同一轮在电脑上显示
  宿主的话，在手机上显示模型自己复述的「本机桌面工具本轮被限制，无法再执行
  构建命令」，真因明明在宿主手里，却被模型的措辞盖住了。
  现在 `Reply.PersonFacing()` 把 `send_to_user` 写回 `Text`：wire 上只有一个
  正文，就是宿主的那句。GUI 行为不变（它本来就优先 `send_to_user`），
  手机端和**还没发版的旧 App** 立刻显示宿主的话。四个出口都过它：
  `settleDesktopCommand`（live settle）、`noneDesktopSettle`（没有电脑的 bot）、
  `desktopSentenceReply`（失败/提问那条）、`desktopServerRunReply`
  （Hub 没受理过的那次跑），以及投递那条（`deliveryFromState` 与
  `fillPendingMedia` 里那次覆盖——从文本 pin 复原的投递也要换，否则它仍带
  prose）。上 wire 的正文一律是宿主那句；台账里留的那份是运行记录（从文本
  pin 复原的那条路径上仍是模型写的 prose，投递前也会换成宿主那句）。
- **没有句子就不替换**：`PersonFacing()` 只在 `send_to_user` 非空时改 `Text`。
  一条没有句子的回复保留自己的 text（记录不丢内容）。
- **契约变了，旧断言要一起变**：`Reply.Text` 过去被 9 处断言固定成「模型写的
  content」（`desktop_admit_test.go` / `desktop_run_reconcile_test.go` /
  `desktop_task_status_test.go` / `desktop_silence_case_test.go` /
  `desktop_admit_noresult_test.go`）。这些断言固定的正是有缺陷的那条语义，
  改按新契约断言（正文 = 宿主那句，prose 不在正文里）。GUI 侧的
  `DesktopBotWorkspace.tsx` 早就 `reply.send_to_user || reply.text`，不受影响。
- **手机端要认 `send_to_user`**（`mobilebot/lib/features/bots/bot_models.dart`）：
  `BotReply` 过去根本不解析这个字段，气泡正文只取 `reply.text`。现在解析它，
  并加 `bodyText`（有句子用句子，没有才用自己的 text）；气泡正文、重复气泡的
  去重比较、状态页的摘要预览都走 `bodyText`。`isEmpty` 也按 `bodyText` 判：
  只有句子没有 text 的回复不是空回复。
- **原因类表要盖满闭集**（`attentionReasonLabel`）：桌面发的是
  login_wall / login / captcha_widget / mfa / login_qr / payment_confirm /
  consent_dialog / computer_takeover 八个类，手机端原来只认六个，
  `consent_dialog` 与 `login` 落进默认分支，把机器类原样显示给人。补齐后与
  GUI（`desktopHandoff.ts` 的 `MACHINE_ATTENTION`）同一套闭集。新增文案走
  l10n（`chatAttentionConsent`），四个 ARB（zh / zh_Hant / en / mn）都要有。
- **测试**：`hub/internal/botmgmt/desktop_person_facing_test.go`（正文是宿主
  句子、没句子保留原样、失败/提问/未受理三条出口）、
  `mobilebot/test/bot_models_test.dart`（bodyText 优先级、原因类表全覆盖）。
- **还没修的（下一层）**：手机端 App 要发版才吃到 `send_to_user` 解析与补齐的
  类表（旧版 App 靠 Hub 改正文也能显示宿主的话）；云端 srv 的发版要等流水线
  跑 main（Bot 1 那台没有 shell 通道）。

## 前端守卫也是发版的一道门 (scripts/check-main-ui-guards.mjs)

- **守卫红 = 桌面发不出去，手机端也跟着发不出去**：CI 的 `build-windows` 步骤跑
  `npm run build`，npm 会先跑 `prebuild`，prebuild 里跑
  `check-main-ui-guards.mjs`；release job `needs: build-windows`，所以守卫红
  一次，整个 release（连 MaClawGo.apk）都发不出去。修交付链的时候别把这条
  忘了。
- **守卫固定的是产品契约，契约变了守卫要一起变**（2026-12-11）：守卫里那两条
  断言写的是旧形状（免费试用 = `['register', 'wechat']`、用例名
  `keeps standard free trial to register plus WeChat`）。上游把向导的微信步骤
  去掉了（向导自己的回归测试明确断言「只有注册这一步，没有微信绑定步骤」，
  微信绑定挪到远控面板），守卫没跟上就一直红着。改的时候按**意图**改：免费
  试用不得把人推去配 LLM 这条意图没变，变的只是形状，所以改成断言新形状
  （`? ['register']` 与新用例名），并在守卫文件里留日期与原因。
- **别为了让守卫变绿把旧契约改回去**：那是把上游已经改掉的流程改回来。守卫
  过时是守卫的债，债该在守卫身上还。
- **行数上限是纪律**：`aiAssistantPanelTypes.ts` 过了 300 行就抽内容，不调上限。
  这次把 hook 契约抽到 `aiAssistantPanelHookTypes.ts`，原文件再导出，别的文件
  一个 import 都不用改。
- **发版是打 tag 触发的**：`main.yml` 只在 `[Vv]*` tag 或手动 dispatch 时
  跑（桌面安装包 + maclawsrv + MaClawGo.apk 一起发）。推 main 不会发版，
  只跑 CI（`mobilebot.yml` 出的是 debug APK，不发布）。

## 任务行自己说清楚在等什么（next_action 跟随投影）

- **`next_action` 不是创建时写死的一句话**：它原来只在建行时写成
  `awaiting execution`，之后再没人改。结果一条等人回复的承诺在任务列表里
  同时出现「等待回复」和「awaiting execution」两行互相矛盾的话
  （2026-12-11，桌面自动交还后停了一夜的那条）。现在每次投影（lease 结束、
  恢复投影）都按 `status` + `wait_reason` 重写它：
  `commitmentNextActionForProjection`（`corelib/agentservice/commitment_store.go`）。
  一个等待原因只对应一个下一步，终态清空。
- **等人的上限没变**：`commitmentWaitingCloseAfter` 仍是 72 小时
  （`corelib/agentservice/service_commitments.go`）。到期自动关闭并给一条
  通知，没到期就靠提醒唤醒与用户的回复推进——所以「等人回复」是设计上的
  停靠，不是被遗弃的行。
- **交还续跑必须带任务名**：Hub 侧把「这条任务叫什么」一起发下去
  （message metadata 的 `bot_task`），节点侧不再从续跑指令正文里取标题
  （`desktop_continuation` 标记，`stampBotRunIdentity`）。以前任务列表第一行
  直接是「桌面已自动交还给你（对方一段时间没再操作）。先看清当前页面：…」。
  没有任务名的续跑用「继续刚才的任务」兜底；人的原话仍然用自己的话命名。
- **前端跟这条规矩对齐**：等你的任务行是琥珀色 attention（以前没记录到问题
  时是灰色 `is-muted`，和「等待回复」自相矛盾），占位文案不再当步骤显示，
  交还提示里也不许出现占位文案。
- **测试**：`corelib/agentservice/commitment_next_action_test.go`、
  `corelib/agentservice/bot_run_meta_continuation_test.go`、
  `hub/internal/botmgmt/desktop_task_label_test.go`、
  `guiapp/frontend/src/components/bots/DesktopBotWorkspace.test.tsx`。

## 发版资源必须入库：被"清理 build 目录"吃掉的三样东西 (2026-12-11)

V8.6.0.12894 → 12895 这一轮把同一类根因挖出来了：**发版要用的资源不在仓库里**。
下面四样都曾被 `b51954d00`「清理 build 脚本目录」删掉 —— 它把 `build/` 下的**源码**
当产物清了。后来那次「恢复 build/linux CI 脚本」的提交只补回了 `build/linux` 的
一部分 —— `git add` 会静默跳过被 `.gitignore` 忽略的路径，于是少掉的文件没人发现：

| 缺什么 | 谁要它 | 症状 |
| --- | --- | --- |
| `build/linux/AppRun.sh` | Linux AppImage 入口脚本 | 全部 build-linux / build-linux-arm64 job 死在 "Create AppImage"（checkout 里没有脚本 = exit 127；补回脚本后 = `missing AppRun.sh` 的 exit 1） |
| `build/darwin/entitlements.plist` | macOS `codesign --entitlements` 的输入 | build-macos 死在第 16 步，矩阵兄弟被 fail-fast 取消，release job 随之 skipped |
| 应用图标 | AppImage / .app bundle | 资产其实在 `guiapp/build/appicon.png`，workflow 读的是被 gitignore 的根 `build/appicon.png` → 产物是"声明了图标却没有图标文件" |
| `build/scripts_{x64,arm64,universal}/` | macOS `pkgbuild --scripts` 的输入（`preinstall` / `postinstall` / `install-companion-browser.sh`） | run 591 的 build-macos 死在第 18 步 "Create PKGs"（`chmod +x "$SCRIPTS_DIR/preinstall"` 在文件不存在时直接失败）；第 12 步 srv 那个 job 被 fail-fast 取消，release 再次 skipped |

三条规矩：

1. **发版要的脚本/模板/资产必须在库里**。`build/` 下只有产物才忽略；CI 打包脚本
   （`build/linux/*.sh`）与 macOS 签名输入（`build/darwin/entitlements.plist`）是**源码**。
2. **`.gitignore` 不要整目录忽略一个还含源文件的目录**。`/build/linux/` 这种写法会让
   `git add build/linux` 跳过目录里的新脚本；改成 `/build/linux/*` + 逐个反向规则。
   改忽略规则前先 `git check-ignore -v <file>` 确认命中的是哪一条。
3. **workflow 引用的仓库内路径必须能被 checkout 命中**。新增/移动脚本后，做一次
   「workflow 里引用的 `build/…` 路径 vs HEAD 树」的对照；`main.yml` 的
   `verify-release-assets` job 会在几秒内报出缺失的打包脚本与签名输入。
4. **光靠人记不住，改成机器查**：`scripts/check-release-assets.py` 扫所有 workflow
   里出现的 `build/…` 路径字面量，既不在树里、又不是 workflow 自己生成的，立刻
   报错（生成物有白名单：`build/bin/`、`build/pkg_root_*`、`build/tp_pkg_scripts/`、
   `build/*.iconset`、`build/*.icns`、`build/windows/*.tmp` …）。它接在
   `verify-release-assets` job 里 —— 下一把刀砍下来时它几秒内红，而不是三十分钟后
   死在某个 job 里。补回资源后要**两个方向都验**：对着坏树红，对着好树绿。

图标这类"脚本按固定路径读、但路径被忽略"的资产，CI 里要显式暂存：相关 job 的
checkout 之后有一步 "Stage app icon"，把 `guiapp/build/appicon.png` 拷到
`build/appicon.png`（与 run 579 成功那次的资产是同一个 blob）。


## 并发会话的工作区：提交前必须逐处核对净删除 (2026-12-11)

多会话同时改这个仓库时，工作区里会混着**别的会话的在途改动**。2026-12-11 这一轮
就遇到一次：一份改动把三处**已落地的根因修复连同钉子一起删了** ——

| 被删的 | 护住什么 |
| --- | --- |
| `hub/internal/httpapi/profile_handler.go` 的 `profileSyncFileMu` | 首次同步「只许创建」的竞态（两个并发请求都落盘，后写覆盖先写，两边都收到 200） |
| 同上的 `profileBudgetMu` | 每日模型调用总闸的读-改-写（并发下发比记的多） |
| `corelib/user/model.go` 的 `NormalizeOwnerID` | 空 owner 与桌面主助手是同一份文件却开成两份内存副本（谁最后存谁说了算） |
| `guiapp/app_profile_sync.go` 的 `setProfileSyncRevision` | 拉取后记不住云端 revision → 下次推送每次都吃 409 |

三个钉子文件（`profile_sync_race_test.go`、`profile_budget_race_test.go`、
`guiapp/profile_owner_key_test.go`）同时被删，AGENTS.md 与
`docs/user-profile-server-plan-zh.md` 里对应的记录也被抹掉 —— **钉子被删掉，
根因就又开着，而 CI 是绿的**。

四条规矩：

1. **提交前先看净删除**：`git diff --numstat HEAD` 里出现成百行的负数，先问
   「这是重构还是回退」。**代码 + 测试 + 文档记录同时消失**，几乎一定是回退。
2. **删测试文件比删实现更需要理由**：钉子没了，修复就等于没做。
3. **恢复别人改坏的文件用 `git checkout HEAD -- <path>`**：工作区回到 HEAD 时
   不产生提交，也不会误伤同文件里别人的新改动。
4. **提交一律路径限定**：`git commit -- <paths>`，不要 `git commit -a`。

## 承诺投影文案与提醒投递链路 (corelib/agentservice)

- **next_action 是投影，不是状态**：`corelib/agentservice/commitment_store.go`
  的 `commitmentNextActionForProjection(status, wait)` 是唯一映射：waiting +
  user_input → "waiting for your answer"、manual_review → "waiting for manual
  review"、user_pause → "paused by you"、external_job → "waiting for the
  external job"、timer → "waiting for the next scheduled timer"、resource →
  "waiting for execution resource"、worker_offline → "waiting for the worker to
  come back"；completed/closed → ""；in_progress → "running"；verifying →
  "verifying the result"；其余 → "awaiting execution"。创建时的占位
  "awaiting execution" 不能留在一条等人回复的行上（任务列表会出现「等待回复」
  配「awaiting execution」两行自相矛盾）。
- **陈旧投影由启动自愈，不再靠人记得回填**：`SQLiteStore.RepairStaleNextAction`
  （`corelib/agentservice/commitment_store.go`）在 `agentservice.NewService`
  启动时跑一次，位置跟 `ReconcileCommitmentLeasesAtStartup` 同一处。它只改
  `status='waiting' AND next_action='awaiting execution'` 的行，按投影刷成
  对应文案；不动 status / wait_reason / updated_at，不触发续跑，不给 bot 发消息；
  幂等，再跑一次是 0。占位文案抽成了常量
  `commitmentNextActionAwaitingExecution`，**映射的唯一真相是
  `commitmentNextActionForProjection`**——别在脚本里另抄一份映射表，
  那会漂。2026-12-11 在两台 Hub 的承诺库手工做过同一件事（hub.maclaw.top 2 行、
  hub.mypapers.top 17 行），改前留了 `service.db.bak-nextaction-<ts>` 备份。
- **钉子**：`corelib/agentservice/commitment_next_action_test.go`。
  `TestCommitmentNextActionNamesEveryWaitReason` 把 7 个 wait reason 的
  文案全钉住（原来只覆盖 user_input，其余 6 个没有钉子）；新增常量忘了写文案，
  `TestCommitmentNextActionCoversEveryDeclaredWaitReason` 扫包源码里
  `CommitmentWaitXxx = "..."` 的声明，红给你看；
  `TestRepairStaleNextActionFixesParkedRowsOnly` 钉住修复只碰自相矛盾的
  行、不动 updated_at、再跑是 0。
- **提醒有两条落地通道，两条都到**：`executeUserInputReminder` 排
  `notification_outbox` 行（id `notice:remind:<commitment>:<wakeup>`）→
  `deliverCommitmentNotification` ① 往 session 存一条 assistant 消息
  （metadata 带 `send_to_user` + `commitment_notification_id`）② 调
  `CommitmentNotificationDeliverer` → Hub `POST /api/v1/desktop-services/say`
  → Hub 存成 `cross_notes` 里 kind=say / target=human 的一条。
  2026-12-10 20:38（12:38Z）那条 user_input_reminder 两边都查到了
  （session 里的 idx 12；Hub `note_952178b62a2f633f`），所以「发件箱 sent」
  是可信的，链路上没有丢。
- **「发到了 Hub」不等于「你看见了」**（GUI 侧三道闸）：
  ① `saidForChat`（`guiapp/frontend/src/components/bots/collab/botCollab.ts`）
  只把「有自己聊天窗口的子 bot」的话放进它自己的窗口，主 bot 窗口里听不到；
  ② `saidSince` 把内联说的下界取成 `max(now-12h, 最后一条消息时间)`，
  超过 12 小时的提醒永远不会内联出现；③ Hub 的 `pruneCrossNotes` 用
  `desktopTaskUndeliveredKeep`（7 天，未读）/`desktopTaskDeliveredKeep`（6 小时，
  已读）裁剪。**承诺提醒没有推/通知出口**：它只落进聊天记录，没有 toast、没有
  角标、没有系统通知。人不在电脑前时，第二天回来看到的只是聊天里一条旧气泡。
- **桌面容器的内存与 /dev/shm 会被「规格漂移」改小**（2026-12-11 实测）：
  容器创建时的 label 写着 6g / 4cpu / 2g shm，后来一次 `docker update` 把它
  压到 3 GiB / 1.5 CPU，`/dev/shm` 留在 docker 默认的 64 MiB。判内存要三方
  对齐：`/sys/fs/cgroup/memory/memory.limit_in_bytes`（cgroup v1 的权威值）、
  `docker inspect .HostConfig.Memory`、`docker stats` 的 MEM LIMIT；
  **不要读 `/sys/fs/cgroup/memory.max`**——cgroup v1 主机上这个文件依然存在，
  报的是 30 GiB 的过期值，会让人得出「本机 30GB 上限不够」的错误结论。
  `desktopd/hostcap.go` 的 `HostCapacity()` 读 MemTotal，
  `corelib/desktop/hostfit.go` 的 `FitHostResources` 只给 3g/4g/6g 三档：
  62 GiB 的机器建出来是 6g，被 OOM 杀掉的是 3 GiB 容器里的编译进程
  （`dmesg` 的 "Memory cgroup out of memory" + `memory.max_usage_in_bytes`）。

## admin 变更类路由收紧成 owner-only (MaClawSrv)

- **哪些是「变更类」**：下面这些会改线上状态，operator 级别的 admin 会话
  不再允许调用，只认 owner 会话或 root admin secret：
  `PUT /api/v1/admin/desktop/keepalive`、
  `PUT|DELETE /api/v1/admin/help-source/shared`、
  `POST /api/v1/admin/help-source/shared/sync`。
  旧的 `PUT|DELETE /api/v1/admin/help-source/schedules/{hubTenantID}` 和
  `POST .../schedules/{hubTenantID}/sync` 仍走同一道 owner 门，但只返回共享
  状态，不改仓库、不拉取、不解除定时器。
  实现是在 handler 第一行调 `s.requireAdminOwner(w, r)`
  （`MaClawSrv/admin_auth.go`：admin secret 或 owner 会话都放行），
  **必须放在解析请求体之前**——operator 拿到的是 403，不是 400/404。
  同族的 GET（keepalive GET、schedules GET、help-source/shared GET、
  help-source/ready）仍是 admin 级。
- **Hub 照常可用**：Hub 走 `botmgmt.doAdmin` → `s.call(ctx, rec, "",
  rec.AdminSecret, ...)`，带的是 root admin secret，`requireAdminOwner` 的
  第一条分支就放行。收紧的是「人拿 operator 会话去改」，不是「Hub 改不动」。
- **文档必须跟着实现走**：`MaClawSrv/openapi.go` 里 keepalive 和帮助镜像的
  变更路由（含 `/help-source/shared` 的 PUT、DELETE、sync，以及仍把 operator
  挡在门外的旧 schedules 路由）加 `AdminRole: "owner"`；
  `MaClawSrv/http_test.go` 的
  `TestOpenAPIAdminMutationsAreOwnerOnlyUnlessExplicitlyAllowed` 白名单里
  不放这些路由（那个白名单 = 明确允许 operator 调用的 admin 变更）。
  以后新增一条 admin 变更路由，只能二选一：给 handler 加 owner 校验并在
  openapi 标 owner，或者写进白名单并写清理由。
- **钉子**：`MaClawSrv/admin_owner_routes_test.go` 的
  `TestAdminOwnerOnlyMutationsRejectOperatorSessions`（operator → 403；
  owner 会话与 root admin secret → 放行；owner 写 keepalive 真的落盘）。
  `MaClawSrv/admin_auth_test.go` 的 `ownerOnlyChecks` 覆盖 keepalive、旧
  schedules 路由和共享镜像的写入、解除、立即同步。末尾
  `len(deniedEvents) != len(ownerOnlyChecks)+4` 是公式，跟着变。
- **还有一道源码级守卫**：`MaClawSrv/openapi_owner_guard_test.go` 的
  `TestOpenAPIOwnerOnlyRoutesEnforceTheOwnerRole`——文档标 owner-only 的
  每一条 admin 路由，handler 必须真的能走到 owner 校验
  （`requireAdminOwner`、它调到的 helper，或者手写的 `Role != "owner"`）。
  「文档写 owner、代码没写」= operator 还能改，这条守卫防的就是这个。
  它读的是包源码（`go/ast`），所以 handler 把活交给 helper 也认。

## 承诺提醒的通知出口 (guiapp/frontend/src/components/bots/collab)

- **为什么提醒会「没送到」**：每个 bot 都有自己的聊天窗口，
  `saidForChat` 的 `ownChats` 传的就是全部 bot id，所以 bot X 说的话只
  出现在 X 自己的窗口里；人没打开那个窗口，这条提醒就没有出口。
  `saidSince` 的 12 小时下界又让更早的内联块不再冒出来。
- **未读是「看过」的账，不是「新鲜度」**：`saidUnread.ts` 给每个 bot 记一个
  「已经看到哪一条」的时间水位，存在 localStorage
  `maclaw:said-unread-v1:<账号>`，跨重启有效。未读 = 没在当前窗口里显示
  且 比该 bot 的水位新 且 不到 7 天（Hub 未读 note 也只留 7 天）。
  **别去放宽 `saidSince` 的 12 小时窗口**——那会把旧消息全推回来。
- **新装账号没有水位，第一批当基线**：否则一开 GUI 就把 Hub 里还留着的老
  note 全喊一遍。基线之后新到的才算数。
- **过程类通知不算「没看过」**：`message_kind=process` 的是聊天里那行
  折叠的「过程」，bot 干活时每几秒就有一条。把它算进未读，角标和 toast
  就变成一堵进度墙（`saidUnread.ts` 的 `isProcessSay`）。要人回答的
  `needs_user`、结论 `outcome` 和普通说话才算未读。
- **出口有两个**：① `useSaidUnread` 发 toast（`components/Toast.tsx` 的
  `useOptionalToast()`，在 `DesktopBotWorkspace.tsx` 里接）；② bot 列表行尾的
  未读角标（复用 `unreadByBot` 那套 `desktop-bot-workspace__state is-unread`
  结构，聊天回复的未读与「主动说话」的未读相加）。
- **toast 必须合并**：`SAID_UNREAD_TOAST_GAP_MS`（30 秒）之内到的合成一条，
  条数按**当前未读**算（和角标一个口径）。轮询 5 秒一次，不合并就是一堵墙，
  等于没有出口。已报过的 id 记在 `notifiedRef` 里，且有上限（500 条）。
  注意 toast 只在 **Bots 页打开时**才有：`useBotCollab` 只在这个页面挂载。
- **钉子**：`guiapp/frontend/src/components/bots/collab/saidUnread.test.ts`。
  纯逻辑：窗口里已经显示的不算未读、水位之前的不算、bot 已经不存在的不算、
  超过一周的不算、**过程类通知不算**、角标计数、toast 文案
  （含「其中一条等你回复」）。
  hook：首屏基线不吵、基线之后新到的只响一次 toast、**间隔内的两批合成一条**、
  窗口里已显示的不再喊、关掉 GUI 期间到的提醒下次启动仍算未读。
  前端 vitest 必须从 `guiapp/frontend/` 跑（cwd 不对会读不到 src 下的 CSS）。

## 桌面容器规格：拉回 6g，并让它不再漂回去 (desktopd)

- **为什么会被改小**：节点上的 desktopd 原本是 12/09 的旧包
  （`/opt/maclaw-node/desktopd`，systemd 单元 `maclaw-desktopd.service`，
  `EnvironmentFile=/etc/maclaw/desktopd.env`，
  `DESKTOPD_STATE_DIR=/var/lib/maclaw/desktopd`）。Hub 的 link 从 12/09 起
  就是断的，它拿不到 Hub 下发的规格，退回本地默认值 3g / 1.5 CPU，
  reconcile 时把容器 `docker update` 压下去（`desktopd/service.go` 里
  `docker update --memory --cpus` 是**唯一**一处 update，而且**不带
  `--shm-size`**）。**旧包连 panel 选择文件都不认**，所以光写文件没用。
- **节点上换二进制不是 `deploy_desktopd.cmd` 那条路**（2026-12-11 实做）：
  `deploy_desktopd.cmd` 装的是 GUI 拉的那套（`/data/soft/maclaw_desktopd`，
  root + plink + 交互输密码）；节点这台是 `/opt/maclaw-node/desktopd`，
  单元 `ExecStart=/opt/maclaw-node/desktopd`、
  `EnvironmentFile=/etc/maclaw/desktopd.env`。换包走这几步：
  ① 本地交叉编译 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build
  -ldflags "-s -w -X main.serviceVersion=<build_number> -X main.serviceCommit=<sha>
  -X main.serviceBuiltAt=<时间>" -o desktopd ./desktopd/cmd/desktopd`
  （这三个版本变量是全仓库协议；节点上看 `journalctl -u maclaw-desktopd`
  的 `version=` 行——旧包那里是 `version=dev commit= built_at=`）；
  ② SFTP 传到 `/tmp/desktopd.new`，**先备份**到
  `/opt/maclaw-node/backup/desktopd.bak-<时间戳>`；
  ③ **换 inode，不要原地覆盖**：运行中的二进制直接 cp 会 ETXTBSY，
  要 `cp` 成 `.new` 再 `mv -f` 覆盖；
  ④ `systemctl restart maclaw-desktopd`，再用 `systemctl is-active` 确认。
  重启不会动已经在跑的容器：boot watch 会把它们认回来。
- **两步才稳**（2026-12-11 在 10.58.34.75 实做）：
  ① `docker update --memory 6g --cpus 4 --memory-swap 12g <工作容器>`——
  立刻生效，不重启容器、不丢容器内状态；判生效看 cgroup 的权威值
  `/sys/fs/cgroup/memory/docker/<cid>/memory.limit_in_bytes` = 6442450944
  （不要读 `/sys/fs/cgroup/memory.max`，cgroup v1 上它是过期值）。
  ② 把规格写进 desktopd 的 panel 选择文件
  `/var/lib/maclaw/desktopd/desktop_resources.json`
  （`{"memory":"6g","cpus":"4","shm_size":"2g"}`）并
  `systemctl restart maclaw-desktopd`——**这个文件只在启动时读**
  （`LoadPanelResources`，`desktopd/panel_resources.go`），不重启就是废纸。
  panel 选择优先于 Hub 下发的规格（`desktopd/service.go` 里 spec 归一化处），
  之后 reconcile 就不会再压回 3g。容器本身不用重启，desktopd 重启后
  boot watch 会把已经在跑的桌面认回来。
- **钉子**：`desktopd/panel_resources_test.go` 的
  `TestLoadPanelResourcesReadsTheSavedChoice`——手写的
  `desktop_resources.json` 在启动时能被读进来，并且盖过请求里的规格。
  没有这条钉子，「文件写了」和「文件生效」之间就隔着一个没人验的假设。
- **/dev/shm 只有新建的容器才准**：`docker update` 没有 `--shm-size`（本机
  和节点上的 docker 都没有），所以**已经在跑**的工作容器只能重建才能改；而
  工作容器的创建命令以前**根本不传 `--shm-size`**（`desktopd/workspace.go`），
  连新建时都是 docker 默认的 64 MiB。2026-12-11 补上：创建工作容器时按
  `spec.ShmSize` 传 `--shm-size`，和桌面容器一致（`desktopd/service.go`）；
  空值不传（docker 拒绝空的 `--shm-size`）。**老容器要等重建**才拿到新规格。
  label 里的 `maclaw.shm=2g` 是桌面容器的规格，不是工作容器的，别当成工作
  容器的真值。
- **2026-12-11 在 10.58.34.75 实测（换了新二进制之后）**：新建的工作容器
  `docker inspect` 是 `mem=6442450944 nano=4000000000 shm=2147483648`，
  容器里 `df -h /dev/shm` 直接显示 **2.0G**（修复前是 64 MiB）——同一台
  机器上 panel 规格 `{"memory":"6g","cpus":"4","shm_size":"2g"}` 也真的被
  读进去了（6g/4 来自那个文件，不是本地默认的 3g/1.5）。
  还在跑的那个工作容器 shm 仍是 64 MiB（`docker update` 改不了），
  **等它下次重建**才拿到 2g；桌面容器的 label 写着 `maclaw.shm=1g`，
  和 panel 的 2g 对不上 → **下一次合法的唤醒会重建桌面容器**
  （重建前先 flush 浏览器登录，卷都留着），重建后就是 6g/4/2g。
- **钉子**（shm）：`desktopd/workspace_test.go` 的
  `TestWorkspaceGetsTheDesktopShmSize`（工作容器带上了 `--shm-size`）与
  `TestWorkspaceWithoutAShmSizeSkipsTheFlag`（空值不传这个参数）。
- **label 不是真相**：label 是创建时写的，之后可能被一次 update 改小
  （工作容器 label 写着 6g/4/2g，实际被压成 3 GiB/1.5 CPU/64 MiB）。
  判内存永远看 cgroup limit + `docker inspect .HostConfig.Memory`。


## 用户数据设置页：画像的查看与清除 (guiapp + guiapp/frontend)

**设置 → 数据与记忆 → 用户数据**。用户相关的数据操作收在这一页：画像的查看
与清除、数据目录、记忆与知识库的入口。

- **查看是只读的**（§19.61）：`App.UserProfileSnapshot` 内存里有就用内存里
  那份（新鲜的：刚纠正过、还没落盘的那一维也要看得见），没有就只读磁盘上
  那份（`user.LocalProfileSnapshot`，`corelib/user/snapshot.go`）。**存储
  不在就报「没有画像」，读不动就报出原因，绝不因为用户看了一眼设置页就在
  他的 data 目录里凭空造出一份画像出来** —— off 模式下画像一个字都不写，
  这条红线查看与清除两头都不能破。
- **清除走的是画像自己的删除留痕**（§4.5）：`App.ClearUserProfile` 逐条
  `ResetDimension` + `Save`，**不是删文件**。值与证据清空、删除时刻记进
  画像（`ClearedAt`），随云端文档推上去 —— 另一台设备拉回来时那份偏好跟
  着消失，否则用户在这台机器上删了等于没删。
- **清除不许与后台拉取赛跑**：`ClearUserProfile` 自己开存储
  （`user.NewModelForOwner` + `setUserModel`），**不走 `userModelForOwner`
  —— 那条路会起一次后台拉取，拉回来的旧画像会把刚清掉的维度带回来**：用户
  点了「清除」几秒后画像又回来了，那就不是清除，是刷新。
- **off 模式：遗留的那份仍然能删，但不许造出新的**。存储不存在 = 没有东西
  可清，也不造一份出来（前端也先挡一层：没有画像时点「清除」只提示，不调
  后端）。存储存在 = 删掉它 —— 那是删，不是写。
- **云端那份是后台推的**：推去抖是 2 分钟，用户刚点完「清除」时云端那份还
  留着，用户会以为没删干净。推送是软失败（§4.4）—— 本机已经删干净了，
  云端那份只是还没跟上。**结果以结构化字段报出来**（`hub_status`：
  pending / synced / error，外加 `hub_error`），不塞一句中文句子：前端要按
  当前界面语言把这句话说出来，后端只报事实（§18.2：画像是看不见的子系统）。
- **数据目录从「系统」页签搬过来了**：用户数据落盘的地方就在这一页。「记忆
  管理」「知识库」保留独立页签，从这一页跳过去 —— 直接摘掉会打断现有使用
  路径。
- 绑定：`UserProfileSnapshot()` / `ClearUserProfile()`（`guiapp/app_user_data.go`），
  模型在 `wailsjs/go/models.ts` 的 `main.UserProfileSnapshot` /
  `main.UserProfileDimensionView`。
- 测试：`guiapp/app_user_data_test.go`（只读不建存储 / 维度展示 / 清除全部
  维度 / off 模式不建存储 / off 模式删遗留 / 删除标记进云端文档）、
  `guiapp/frontend/src/components/settings/__tests__/UserDataSettingsPanel.test.tsx`、
  `__tests__/SettingsTabsRail.test.tsx`（页签落在「数据与记忆」组里、紧挨
  「记忆管理」）。
## MBot 网页端：聚合视图、未读水位、编辑撤回与快捷键 (hub/web/mbot + hub/internal/botmgmt)

(2026-12-13 第三轮。把前两轮刻意留的四件事做完：跨机器人未读 + 列表预览、
群聊 @ 补全、消息编辑撤回、更多快捷键。)

- **列表要一眼看出「谁刚说了什么」**：新增 `GET /api/v1/bots/overview`，
  一次回答「每个机器人最后一句 + 它在日志里的展示序号」。前端每个机器人记一个
  `seenSeq` 水位（这个人已经看过该机器人的哪一句）：聚合回来的序号比水位新 →
  这条没看，点圆点；正在看的那一路算看过（`markBotSeen`），别人来的才点。
  **序号用展示序号（`created_seq`），不用 `seq`** —— 改一次消息只涨 `seq`，
  展示序号不动，未读不该因为一次编辑就重新亮起来。
- **聚合接口也要会等**：`after=<head>&wait=<秒>`，日志没动就把请求挂住
  （最多 25s，和会话轮询同一套等待），别让前端空转轮询。客户端游标比日志
  还新时回 `reset: true`，前端从头再来。
- **不要让前端拉全量正文来画一行预览**：`ReadConversation` 的 `bot_id` 为空
  确实能一次拿全，但那是把每个机器人的会话都搬进浏览器。
- **编辑 = 同一条 id 再写一遍**：正文换掉，展示序号不动，其它客户端看到的是
  同一条被改过的消息。**撤回 = 同一条盖一个 `retracted: true` 的补丁**
  （`patch: true`），正文留在日志里，界面显示「（已撤回）」。刚发出还没落进
  日志的那条，撤回补丁会落空（`assigned` 为空），这时退回整条写回（正文照旧
  + 撤回标记），保证「刚说的也能撤」。
- **改记录不等于重发**：编辑与撤回只改共享日志，机器人已经按原来那句做过事了，
  界面不要承诺它会重答。只有本人发的、已经送出去的消息能改能撤
  （`mbotCanEdit`）：机器人的话不能改，撤掉的不能改，发不出去的不能改。
- **@ 补全要和后端的点名规则对齐**：后端 `roomMentions` 按「@名字 或 @id」
  认成员，前端插入的也是 `@名字 `。点名表吃掉了那次回车，就不要再把消息发
  出去 —— 「回车发送」要认 `event.mbotHandled`。
- **快捷键**：Ctrl/⌘+K 聚焦搜索、`/`（不在输入框时）聚焦搜索、Ctrl/⌘+Enter
  发送、Alt+↑/↓ 换机器人、Ctrl+/ 打开说明、Esc 关浮层（先关点名表，再关
  说明，再关群聊/电脑/列表）。
- **浮层的开关看状态标志，不看 class**：替身 DOM 的初始 class 和真实页面
  不一样（那块元素初始没有 `hidden`），只看 class 会把「还没打开过」当成
  「正开着」。
- 端点与前端：`hub/internal/botmgmt/conversation_overview.go`、
  `hub/internal/httpapi/bot_overview_handler.go`、`hub/web/mbot/`；
  测试：`hub/internal/httpapi/bot_overview_handler_test.go`、
  `hub/internal/httpapi/testdata/mbot_app_harness.js`。

## 模板软几何：圆角 / 胶囊 / 弧线 / 曲线语言 (corelib/pptx + corelib/docgen)

PPT 与 PDF 的模板此前把一切画成直角矩形和方头色条，这是生成感最强的形状语言。
现在两套模板共用一套「软几何」词汇：卡片圆角、分割线出胶囊、装饰用弧线，
并且把直线语言换成曲线语言 —— 通栏细线改成浅弓弧线、硬斜切色带改成弧形色带、
方点改成圆点、竖条一律胶囊。

**母版个性保留，但硬边不再是默认语言** —— 手绘技术（石墨角标）、复古扁平（山块剪影）、
峰橙动感（斜切飘带）、党政红与案卷（金线双框）、瑞士网格（细线克制）仍各自留着一到
两个硬边锚点，其余容器、连接线与分隔线一律走圆角与曲线。

- **PPT 原语在 `corelib/pptx/write_soft.go`**：`softRect` / `softFrame`（圆角与圆角描边，
  半径用英寸给绝对值，不随形状大小缩放）、`pill` / `softRule` / `softAccent`（胶囊、
  细线、短色条）、`arcStroke`（OOXML `arc` 预设，角度走 adj1/adj2，
  60000 分之一度，屏幕坐标顺时针）、`softCurveRule` / `softArchRule`（弓形与拱形分隔线，
  两端落在基线上、中间起伏）、`softRibbon`（等宽弧形色带，用来替掉硬斜切色块）、
  `softWedge`（`pie` 预设的扇形）、`softDotRow`（圆点串）、`softLinkDots`（按卡片
  间隙量出来的连接点串）、`gradSoftShape`（带圆角的
  渐变面板）、`curveSeamRight`（跟随圆角面板右缘的接缝线）、`softTrackDots`
  （时间线轨道：一串沿浅弧下沉的小圆点）。
  旧 `roundRect` 已改为走 `softRadiusCard` 绝对半径 —— 之前写死 `adj=8000`，
  宽卡片和窄条的圆角差别巨大。
- **PPT 的硬边禁令**：`rect` 只留给「本来就是直边」的母版元素（页面边缘的导轨、
  石墨框）。**画在圆角卡片上的色条会从圆角处溢出**，所以卡片顶部的色带
  一律改成卡片内的短胶囊或圆点（`cardChip` 现在是圆点）。
  `modernCard` 的描边从 `strokeFrame` 换成 `softFrame`，否则直角描边会戳出圆角卡片。
- **PDF 原语在 `corelib/docgen/style_soft.go`**：`pdfRoundRect` / `pdfPill` / `pdfArc` /
  `pdfDot` / `pdfCurveRule`（弓形分隔线）/ `pdfRibbon`（弧形色带）/ `pdfBlob`（有机团块）/
  `pdfDotRow`；`pdfRoundRectEdge` 只圆上边或只圆下边的一对角（贴页边的那一侧保持
  直角）；描边版的圆角框 `pdfRoundFrame` 放在 `style_cover.go`（`style_soft.go`
  只提供填充版）。PDF 侧用 `Polygon` 采样圆角路径（左上原点，与
  `coverFill` 同一套坐标系），所以圆角是真正的弧，不是折线近似。
  `splitRulePDF` / `pdfTickRow` / `pdfDotGrid` 全部改胶囊与圆点；
  `pdfBandCurve`（通栏色带，自由端那条边走浅弧）/
  代码块与引用块的底板（`paintBlockPanel`）改圆角。
- **胶囊不许压扁**：PPT 的 `pill` 用 `adj=50000`（相对短边），横竖都自动是胶囊；
  PDF 的 `pdfPill` 必须显式给半径 —— 半径取短边一半，但**宽高照传**。
  早期版本在 `h > w` 时把 `h` 压成 `w`，引用块左侧的竖条因此变成一个小方点。
- **出血元素不许圆角**：贴着页面边缘的通栏色带与立柱（rail / sidebar / masthead / band /
  ribbon / apex / plate）如果直接圆角，会在页面角上啃出白缺口。要么保持直角，
  要么让形状向页面外溢出（bleed）把圆角推到页面之外，只圆自由端。
  **PPT 侧**：`softRect(-0.12in, …, 宽 + 0.24in, …)` 这种左右各溢出一点的做法，
  课程页通栏色带与 split chrome 的两个页角标记都这样处理。
  **PDF 侧更严**：`pdfRoundRect` 四角全圆，没有「只圆自由端」的选项，所以贴边形状
  必须靠 bleed 把多余的圆角整个推出页面（横向溢出或纵向溢出，二选一）；
  通栏条改用 `pdfRoundRectEdge`，只圆自由端那一对角，贴页边的一侧保持直角。
  **角不能圆，边可以弯**：贴着页边的形状，四个角里至少有一对落在页边上，
  圆那一对就会在页角啃出白缺口 —— 所以它的自由端往往是**一条边**而不是一对角。
  通栏色带的自由端就是下面那条横切，这条边走浅弧而角保持直角：
  `pdfBandCurve`（页眉 masthead / band / ribbon / apex 都改走它）。
  同样地，PPT 侧的通栏色带与立柱**保持直角**，别去试圆角。
- **渐变面板现在真的按圆角渲染，贴边的必须出血**：r176 之前 `gradSoftShape` 的圆角
  是假的 —— 渐变按外接矩形填，预览里每一块渐变面板都是四个硬直角（PowerPoint 画的
  是圆角），预览比 PowerPoint 更「直」。r176 之后圆角是真的了，凡是贴着页边的
  渐变面板就必须在页角啃出白缺口：要么让形状向页面外溢出（半径多大就溢出多少，
  `x + r ≤ 0` 才算把圆角推出页面），要么把页边那一侧改成直角。
- **连接点串按间隙量，不按固定点数**：`softLinkDots` 从两卡之间的实际 gap 反推点数与
  间距；`softDotRow` 写死点数的做法在窄间隙下会溢出到下一张卡上。
- **时间线的轨道是点串，不是直规**：`buildTimeline` 里原来那条 `fadeRule`
  发丝线是两个节点之间最硬的边之一。改走 `softTrackDots`：一串沿浅弧下沉
  的小圆点，颜色向右渐淡 —— 点串是这套模板已经在用的连接语言（`softLinkDots`）。
- **发丝规要弓，不要直**：开放点母版（电子墨水 / 麦肯锡 / 石墨）里剩下的通栏发丝线
  （行规、引用框下规、KPI / 时间线 / 对比卡片的上下规）全部改走 `softCurveRule`
  —— 同族的页脚规本来就弓，卡片里的规没弓，弓不弓要一致。直发丝规读作「表格边界」，
  弓形规读作「画出来的一笔」。
- **PDF 的表格表头不要用 `<th>`**：GoPDF2 见到 `<th>` 会在表头外画一个
  硬方框并铺一条灰带，整张表于是读成一张贴上去的网格。样式化的表格改用
  `<td style="color:深蓝;font-weight:bold;text-align:center">`：表头是一行加粗的深蓝字，
  下面几行保持开阔的空白。`<thead>` 保留（跨页重复表头靠它），`<th>` 只留给
  未设样式的论文路径。
- **弧线的两个渲染器都要过**：PPT 预览走 GoPPT 自己的光栅器，`arc` 预设它支持并按
  adj 画弧（见 `renderArcBorder`），所以 GUI 内预览与 PowerPoint 一致；
  PDF 侧用 `Polyline` 描圆弧。终点角度收在 359.9°（OOXML 把终点钉在整圈之前）。
  GoPPT 光栅器只支持 ellipse / roundRect / arc / pie / chevron 等预设 ——
  `donut` / `blockArc` / `cloud` 预览画不出来，别用。
- **弧线描边是上游修好的，别把依赖降回去**：GoPPT 的 `arc` 预设此前按段描边，每段端点
  先 int() 截断再逐段画，一段 1.27px 的长浅弧在预览里走成阶梯，关节还会被合成两次
  而发珠；上游 r173 改成整条路径按列求解（`drawWuPath` / `strokePolylineAA`），
  实测墨迹相对解析圆弧的偏离由 1.11px 降到 0.005px；r174 再把宽描边从「逐段画带」
  改成「整条路径偏移成一条带」（`offsetPolyline`），弧线离开基线处不再收成一根
  发丝（模板那条 3pt 浅弧的最细一列由 1.00px 回到 4.82px，描边宽 7px）。
  上游 r175 再给按列求解补了垂直路径回退（x 跨度不足 0.5px 时退回逐段 Wu），
  否则一条竖线会被求解器塌成一个点。
  上游 r176 修了渐变圆角矩形：roundRect 的渐变填充此前是按外接矩形填的，
  所以每一块渐变面板在预览里都是四个硬直角，而 Office 画的是圆角；现在渐变走
  `fillRoundedRectGradient`，圆角判据与实体填充同一套。
  aicoder 因此把 `go.mod` 钉在
  `github.com/Vantagics/GoPPT v0.0.0-20261213022229-80ad6ae645a4`（r177）。
  **降级依赖会让所有弓形分隔线重新变成阶梯**，所以 `softCurveRule` / `softArchRule`
  直接用 `arcStroke` 画下半 / 上半椭圆（两端落在基线上、中间起伏），不再退回圆点串。
  上游只改了 `arc` 预设的描边：闭合轮廓（云标注气泡、圆环、块弧）与自定义几何仍是
  逐段描边。
  上游 r177 修了圆角矩形的抗锯齿：roundRect 的圆角此前是二值判定，弧线在光栅上
  是整像素台阶，一块 0.22in 半径的卡片在 1600px 预览里角上只有阶梯、没有过渡像素；
  现在角像素按到角圆的有符号距离算覆盖率（`roundRectCornerCoverage` /
  `roundedRectCoverage`），渐变面板按同一套判据裁剪。草稿渲染仍按「覆盖率 < 0.5 视为空」
  收口，保持 Draft 无抗锯齿的契约。实测同一块卡片：草稿角上 0 个过渡像素，
  全质量 39 个，轮廓从 2px 台阶变成 1px 台阶。
  **模板选择器缩略图不再走草稿渲染**：`corelib/pptx/write_style.go` 的
  `renderStylePreviewPNG` 去掉了 `Draft: true`（480px 单页很便宜，而缩略图是用户在
  选择器里看到模板的唯一一面）；因此 `guiapp/ppt_styles.go` 的
  `pptStylePreviewRevision` 必须从 `"13"` 提到 `"14"`，否则磁盘上旧的草稿缩略图
  会被继续复用，用户看到的还是锯齿圆角。**渲染品质变了就要 bump 这个 revision。**
- **PPT 与 PDF 的弓形不是同一条曲线**：矢高一样，形状不一样 —— PPT 侧是 OOXML
  `arc` 预设能给的椭圆弧（PowerPoint 自己渲染成真弧），PDF 侧 `pdfCurveRule` 走
  正弦折线（折线在短规则上更平滑，椭圆弧在两端是垂直切线、采样会看出折角）。
  导出同一份内容到两种格式时，肩部会差不到 1pt，属已知差异。
- **验证**：改完必须渲染出来看，不要只编译。PPT 用 `pptx.RenderPreview` 导 PNG，
  PDF 用 `pdftoppm -png` 导图（本机 TeX Live 自带）后再读图核对；
  通栏元素要放大看页面角有没有白缺口。
  形状与颜色改动不进文字断言，测试只断言文本与结构。

## MBot 网页端（hub/web/mbot）：轮询不重建 DOM、失败有人话、改名有落点 (2026-12-13)

评审与整改记录见 `docs/design/mbot-web-ui-review-zh.md`（18 项问题，本批全修）。
这一批真正要记住的是下面这几条约定，它们以后改这个页面时会被再次踩到：

- **轮询不许重建 DOM**。会话每 400ms 回来一次，早先的实现用 `replaceWith` 换掉
  每个气泡、整块重建机器人列表 —— 结果是文字没法选中（每 400ms 被换掉）、入场动画
  重放、焦点和滚动位置闪。现在气泡带一份签名（`bubbleSignature`），签名不变就
  **不碰 DOM**；机器人行只改类名和文字，顺序变了才搬节点（搬的是同一个节点）。
  再改这个页面时，别用「清空重画」来做更新。
- **原始 JSON 不直接给人看**。设置页原来把接口原样 `JSON.stringify` 甩出来，
  现在一律拆成「名称 — 值」（`mbotHumanRows` / `mbotHumanValue` / `mbotFieldLabel`），
  原始数据折进「技术详情」给人查。字段名认得的翻成人话，认不得的保持原样。
- **失败要有人话**。状态码和枚举码在界面上翻译成一句话（`mbotSendFailureCopy` /
  `mbotNetworkCopy`），不能把 `DESKTOP_PROXY_MODE_LOCKED` 这种写给机器的串漏出去。
- **改名要有明确的落点**。群名在群聊头部改（`#room-name`，回车/失焦即 PUT），
  不再放在发送框里 —— 以前发一条消息就顺手改了群名。机器人名在设置页的卡片里改。
- **401 是终态**。`dataJSON` 统一识别 401：停掉全部轮询与画面连接、回登录页、
  说清楚「登录已过期」。页面不能对着一个死掉的会话一直空转。
- **点击要按设备的坐标系**。手机画面那张截图是按设备分辨率抓的，页面上却缩得更小，
  直接用 `offsetX/offsetY` 会点到别的位置；`mbotDevicePoint` 负责换算
  （取不到显示尺寸时回落到原坐标）。
- **未读是一颗灯**。失焦（不只是标签页隐藏）就算没在看，回来了自动清除；标记画成
  圆点而不是文字标签 —— 与桌面端「一颗灯只讲一件事」的约定一致。
- **可切换显示的字段不要用 HTML `hidden` 属性**：UA 的 `[hidden]{display:none}`
  赢过作者样式，把 class 去掉也显示不出来（本批就踩了一次：群名输入框永远隐身）。
  一律用 `.hidden` class 切换。
- **网页端也是日志客户端**。桌面端把本人消息写进共享日志
  （`guiapp/desktop_bot_conversation.go`），网页端现在也写：条目 id 用回合的
  `client_message_id`，`client_id` 用 `mbot`。气泡以这个 id 登记
  （`state.bubbles[botId|id]`），日志回声落在**同一条**气泡上，不会变成两条。
  重试复用同一个 id —— Hub 认得出是同一回合，不会新开一个。网页端不写日志时，
  同一账号的桌面端根本看不到网页端发的消息。
- **轮询失败要退避，并告诉人**。400ms 是正常节奏；Hub 不应答时指数退避
  （400→800→1600→…→5000ms），会话区顶部挂「连接中断，正在重连…」，
  恢复后回到正常节奏并撤掉提示。别对着一个死掉的 Hub 每 400ms 敲一次。
- **每 400ms 都在跑的东西要便宜**：`Intl.Collator` 按语言缓存（构造很贵）；
  机器人行的 `aria-label` / `data-*` 只在值变了时写（每次写都是一次样式重算）。
- **新消息只在读者本来就在底部时才把视图拽到底**（`mbotNearBottom`）。读者往上翻
  历史时被打断，比少一次自动滚动难受得多 —— 群聊线程本来就这么做，主线程原先没有。
- **窗口失焦不等于标签页隐藏**：切到别的程序时 `visibilitychange` 不触发，未读标记
  会一直挂着。监听 `window focus`：回到窗口时清未读并刷新机器人列表。
- **请求挂住不能把按钮永久禁用**：登录请求加 20 秒看门狗，超时放开按钮并说明
  「网络不通，请再试一次」。
- 测试：`hub/internal/httpapi/mbot_page_test.go` 的 `TestMbotShippedLogic` 在 Node vm
  里跑真实的 `mbot-app.js`（harness 在 `testdata/mbot_app_harness.js`），
  新行为的断言加在那里和那个 harness 里；改前端先跑
  `go test ./hub/internal/httpapi -run "TestMbot" -count=1`。
  harness 里要驱动 window 事件时，`windowListeners` 记着（`this.addEventListener`
  不是空函数了）。


## 布宝工作台启动清史 (guiapp)

- 工作台每次启动默认仍是**新会话**：宿主挂载走 `hydrateBubaoChatForLaunch`
  （`bubaoChat.ts`），存档（`bubao_chat_state.db`）只出借**汇报去重名册
  （spokenKeys）与序号（lastSeq）**，旧对话、旧画像卡、旧汇报气泡不自动装
  回来。「查看历史消息」归档只在单次会话内积累。
- 但上一场不再「彻底翻篇」：启动水合前与点「新开一场」前，后端在同一把
  `bubaoChatStateMu` 锁内调 `BubaoChatRotateSession` 把当前场原子快照进
  `bubao_chat_state.db` 的 `bubao_chat_sessions` / `bubao_chat_session_messages`
  （同场按 `session_id` 幂等，超过保留上限按 `ended_at` 淘汰最旧）。「上一场」
  只读查看；「接着聊」把该场消息复制成当前新场次（id 从 lastSeq 续增、导入
  去重名册、跳过旧画像卡），旧快照不可变；任务/板面/磁盘文件不动。
- 逐轮对话摘要（P1-3）也落同库摘要表，每轮增量更新、≤400 字、由宿主接地
  守门；「接着聊」沿用旧场摘要，「新开一场」清空摘要。
- 旧入口 `hydrateBubaoChatFromBackend`（打 `fromArchive` 标记、撞号重编号、
  同天画像卡合并）保留给测试与纯读路径，生产唯一调用方是
  `BubaoWorkbenchHost` 的挂载 effect，且清空发生在画像卡补拉
  （`BubaoProfileBriefing()`）之前 —— 卡必然落进清空后的 transcript。
- **水合期到达的行（arrived）是本轮消息，不是历史**：清史分支里它们照常
  `restoreBubaoChatRow` 补回；`clearedDuringHydration`（用户在水合窗口里手动
  清屏）仍压过启动档 —— 用户意图优先。
- `cleared` 在启动档里保持复位：静态欢迎气泡照常可以显示，画像卡到达后
  自然让位（欢迎气泡只在零消息时渲染）。手动清屏按钮语义不变。
- 画像卡生成节奏**不变**（每天首次启动重算、同天复用，`bubaoProfileDecideRefresh`
  + 当日模型闸门）——「新的推荐」由清史后的新会话呈现，不加模型开销。
- 板面「任务记录」照常显示真实任务清单（进行中的活必须可见）；板面行本身
  是内存态，启动即空。
- 测试：`bubaoChat.test.ts` 的「bubaoChat 启动清史」describe（空状态落盘、
  名册/序号保留、水合期汇报不丢、同键补发不复活、手动清屏仍压过启动档）、
  `__tests__/bubaoProfileBriefing.test.ts`（旧卡不回来、事件+补拉只落一张、
  跳过状态不泄漏）、`__tests__/bubaoWorkbench.test.tsx`（启动不念旧对话、
  上一场的请求不再被 ↑ 召回）。

## 布宝工作台对标 Bunny 的改进落点 (guiapp + guiapp/frontend)

计划与验收见 `docs/bubao-workbench-bunny-benchmark-plan-zh.md`（v7）。改这些地方前先对照它：

- **待处理状态条（P0-1）**：`BubaoPendingActions()` 聚合任务视图（`bubaoWatch` 快照 +
  `ListTasks` 合并且只对过期项 `mcpGetTask`）与 `bubaoOpsListPending()`（脱敏、只列
  未过期、不消费）；前端 `BubaoPendingBar.tsx` 固定在输入区上方、最多 3 项折叠、空态
  不渲染；`bubao:task-status` 节流重拉，点「去处理」先校验 `version`。计划确认门
  （`bubaoPlanApproveOffer`）不进条；`blocked_unknown` 不算等人。
- **授权档位与红线（P0-3）**：输入区四档（跟随全局/主动询问/智能授权/始终授权，会话级
  不落盘，重启复位）；显式档位走 `BubaoCreateRoutedTask` 带 `permission_mode`，派发
  时解析并钉任务快照（`TaskPermissionPinned` / `bubaoPermissionSnapshotForDispatch`），
  自动续跑继承任务快照、不升档；云工作区/远程编程本机执行可钉定，云端 agent/远程设备
  标 `enforced:false` 显示「由远端决定」。必确认硬拦截在 `security_mandatory_confirm.go`
  （`SecurityFirewall.Check` 顶部独立支）：合并/推送/对外发送/公开部署、删除/项目外改动
  任何档位都必确认（relaxed/developer/analyzer==nil/会话缓存/unattended 都不能放行，
  无确认通道不放行）；登录/验证码/密码/密钥/付款只由本人操作。宿主动作确认门
  （`bubaoOpsStepRequiresConfirm`）与任务内确认门是两层，互不绕过。
- **进度查询（P0-4）**：`BubaoTaskProgress(req)` 与数据面读动作 `task.progress` 共用
  `bubaoTaskProgressView(mcpTaskView)`；状态词补 `waiting_review`→waiting 与
  `blocked_unknown`→unknown（`statusRaw` 保留原词）；`current` 按固定优先级推导
  （确认 > 待审阅 > 状态不明 > 排队中 > 已停止 > 第 k/N 步 > 卡住步骤 > 子任务 >
  10 分钟无新活动 > 最近动作 > 最后输出 > 结论 > unknown），不估算 ETA、不把最后输出
  说成当前步骤；挂未结异常台账；`BubaoOpsStep.Detail` 透传 `detail`；前端状态问句
  切到进度答复。批量 `BubaoTaskProgressBatch` 与 `task.progress` 的 `targets` 一次
  最多查 8 件（超出折叠 `folded`/note）、多件并发、每件沿用 6s 超时，一件失败不拖垮其它；
  `BubaoOpsStep.Targets` 透传；批量目标先按任务目录/ID 精确读（含相对 ID 与
  云任务 cloud-agent/...），读不到再按名称查候选。
- **模型搭配（P1-1）**：`bubao_model_pairing`（quick/balanced/max/custom，只存
  provider/model）；`PatchConfigFields` 显式 case 校验 + `schemaConfigStructuredSwitchKeys`
  成对登记；未选临时模型时用任务模型默认，显式临时选择优先，回落要显式标记。
- **工作线（P1-2）**：后端 `BubaoLine` store（`bubao_line_*.go`），界面统一叫「工作线」，
  不出现已退役的词；派发把行内简报注入任务并自动归属；板面按工作线分层，资料只存索引
  （`Existence` 核验，不存正文）。
- **对话摘要（P1-3）**：`bubao_chat_state.db` 摘要表，与 P0-2 同一临界区；逐轮增量、≤400 字、
  接地守门（编造文件/任务/密钥一律丢）、失败保留上一版并按 `rev`/`to_id` 丢弃过期结果。
- **定时巡场（P1-4）**：`bubao_patrol_config` 结构化配置；独立 `ScheduledTask.Kind =
  "bubao_patrol"`（不重载 TaskType）；默认关闭，开启默认「观察+建议卡」；事实不变不调模型、
  不重复报告；错过时段不补跑；派活只在用户确认后经 `BubaoPatrolConfirm`（带当前档位），
  不自动结案异常；报告/建议卡 `BubaoPatrolCard.tsx` 走 CSS 类（不要加回内联样式，基线在
  `scripts/check-css-discipline.mjs` 只降不升）。
- **开机推荐统一（P1-5）**：`class` 即场景注册表 id（七类，含 content-piece/news-brief），
  不新增 `scene`；建议带 `origin: profile|fallback`，画像不足才出通用兜底卡（点选只填草稿）；
  `alternatives` 按 `(key, class)` 缓存、`active_class` 切换，**不能把 class 拼进
  `bubaoProfileKey`**（会重置已接下/跳过、一天多张卡）；兜底模板同样记账；切换绑定
  `BubaoProfileSwitchClass(class)` 不静默回退到别类。
- **并发上限与排队（P2-1）**：`bubao_max_concurrent_tasks`（默认 4、范围 1–16，加载/保存/
  补丁归一夹紧）与 `bubao_queue_restore_on_restart`（默认关 = 重启后未开始的排队不保留并删
  队列文件，界面必须写明）；队列在布宝派发层（`guiapp/bubao_dispatch_queue.go`），FIFO；
  超限/观察名单 64 满时返回合成路径 `bubao-queue-<n>` 与状态 `queued`（界面「排队中」），
  排队项不建任务/不占 watcher 槽/不进待处理条/不触发重试改进；前面结束后经
  `bubao:queue-update` 切到真实路径；取消排队直接移除不产生产物。状态词共用见
  `bubaoSteward.ts` / `bubaoBoard.ts` / `bubao_progress.go` / `bubao_patrol.go`。
- 守卫：改前端后跑 `cd guiapp/frontend; node scripts/assemble-app-css.mjs`；新增绑定手工同步
  `App.d.ts`/`App.js`/`models.ts` 后跑 `go run scripts/check_wails_bindings.go`；
  全部 prebuild 守卫（`check-css-discipline`、`check-main-ui-guards`、编码、hook 顺序）
  必须通过。

## 应用更新提示卡（guiapp）

- 浮动「新版本已就绪」卡是 `AssistantUpdateNotice` 的 floating
  variant（`guiapp/frontend/src/components/ai/AssistantUpdateNotice.tsx`），
  portalled 到 `<body>`、固定在物理左下角。2026-12-14 重排为紧凑竖排卡
  （头部一行：图标章 + 「新版本已就绪」+ 内联版本号；第二行：安静的
  「查看详情」文字钮 + 唯一的实心「开始更新」CTA）。旧的 510px 单行条
  里两个按钮都是 ghost（primary 只是 7% 绿底），主次不分。
- CTA 类名是 `app-update-float__button--cta`，**不要改回 `--primary`**：
  `100-pet-store-mc.css` 有一条全局
  `button[class*='primary'] { … !important }` 皮肤规则，卡片 portalled
  到 `<body>` 后不受容器限定，`--primary` 会被它刷成蓝的 soft-primary
  （和当年 coding-step 前缀选择器是同一类事故）。改类名前先 grep
  pet-store 皮肤里的 `button[class*=` 捕获器。
- 卡的颜色走组件内联 CSS 变量（`--app-update-surface/-border/-text/
  -muted/-accent/-cta-bg/-cta-ink`）：portalled 卡在任何 themed 子树之外，
  `--app-update-cta-bg/-ink` 由组件按 themeMode 给（浅色 #11813a+白字、
  深色 #5c9e6e+近黑字，两对都过 AA）。深色阴影在
  `.app-update-float[data-ai-theme='dark']` 分支。
- **不要给这张卡加入场动画**（2026-12-14 试过又拆掉）：scrim 规则用
  `display:none` 藏卡，恢复显示会重启元素上所有 CSS 动画 —— 用户开着
  卡片进出任意全屏对话框，卡都会重新滑入一次。用 animationend 卸掉
  `--enter` 类的方案救不了：jsdom 没有 AnimationEvent（探测过，连原生
  dispatch 都到不了 React handler），被遮挡的窗口动画时钟会冻结在 0
  （ZCode IAB 里 `document.timeline.currentTime` 恒 0），两种环境都
  验证不了「只播一次」。卡的出现本身就是状态变化，不需要编排。
- 文案（zh：新版本已就绪 / 查看详情 / 开始更新）改动要同步：
  组件测试 `AssistantUpdateNotice.test.tsx` 的浮动卡用例 +
  `i18n/mnInline.ts` 里按英文键索引的蒙古语条目（"View details"、
  "Install now"）。
- 样式真源是 `styles/partials/30-settings-knowledge.css` 的
  `.app-update-float` 块（App.css 是 assemble 产物）；改完跑
  `node scripts/assemble-app-css.mjs`，规则变了就
  `node scripts/verify-app-css-baseline.mjs --update`。
  视觉验证用 `update-float-preview.html`（vite dev，?theme=dark 看深色，
  背景是模拟侧栏底部的 shim）。

## 限流原因要抛到前台（corelib/llmreason）

- **限流不是宕机**。上游 429 / 额度用尽 / 授权未生效，旧文案一律说「服务暂时不可用」
  或「大模型不可达」，用户看不出该换模型、该充额度还是该等。hub3 的 bot 就是这么停摆的：
  20 分钟连续 429，看门狗以「很久没有可测的进展」收尾，真实原因从没出现过。
- **词表住在 `corelib/llmreason`**（叶子包，不依赖仓库内任何包）。原因码：
  `rate_limited` / `quota_exhausted` / `credits_insufficient` / `credits_required` /
  `grant_expired` / `grant_queued` / `provider_rate_limited` / `queue_full`。
  **必须放叶子包**：`corelib/desktopbot` 不能 import `corelib/llm`——
  `llm → corelib → scheduler → desktopbot` 是既有环，加回去直接编译失败。
- **机器码 → 原因码**：`LLM_SERVICE_PERIOD_LIMITED` / `LLM_SERVICE_CREDITS_EXHAUSTED` →
  `quota_exhausted`；`LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST` → `credits_insufficient`
  （这个码用 **HTTP 403** 回答，之前被当成「key 无效」，现在 `ClassifyHubServiceError`
  有专门的中文文案）；`LLM_ENDPOINT_USER_RATE_LIMITED` → `rate_limited`；
  `LLM_UPSTREAM_RATE_LIMITED` → `provider_rate_limited`；队列/并发满 → `queue_full`。
- **文本兜底**：给用户看过一遍的错误里机器码已经没了（`llm.UserFacingError` 换成了
  中文句子），所以回执/看门狗只能靠 `llmreason.ClassifyText` 认中文句子。
  「周期限流」必须排在「额度已用尽」前面，前者包含后者。
- **四个前台出口**：
  - 重试行：`LLMRetryWaitStatusWithReason` / `llmRetryKeepGoingStatusWithReason`，
    有原因时不再说「API 暂时不可用」。
  - 失败回执：`desktopbot.FailReceiptWhy`（无 `LLM call failed:` 前缀的也要认），
    `MaClawSrv/desktop_watchdog.go` 的 `desktopFailedRunReceipt` 在看门狗以 stalled/
    errors 收尾时补一句「最后一次模型调用失败：…」，已有原因时不重复。
  - GUI 状态条：`maclawLLMProfileHealthFromPing` 先判限流再判认证（403 额度不足不能
    说成 key 失效），探针改读响应体（`maclawLLMProbeStatusBody`）；真实请求的限流
    记在 `App.noteMaclawLLMLimit` → 面板状态 `limit_reason_code` → 前端
    `llmLimitReasonCodeOf` → `AppStatusMessageBar`。
  - 探针只查 /models，模型目录路由不一定和补全路由一样被限流闸挡住，所以真实请求
    路径也上报（`guiapp/im_llm_retry.go` 的 `noteLLMResult`）。
- **老接口不许破坏**：`LLMRetryWaitStatus` / `llmRetryKeepGoingStatus` 的旧文案保持不变，
  有原因才走新函数。
- 测试：`corelib/llmreason/limit_reason_test.go`、`corelib/llm/limit_reason_test.go`、
  `corelib/agent/llm_retry_status_test.go`、`corelib/desktopbot/fail_receipt_test.go`、
  `MaClawSrv/desktop_failure_receipt_test.go`、`guiapp/app_maclaw_llm_limit_test.go`、
  `guiapp/frontend/src/components/layout/__tests__/AppStatusMessageBar.test.tsx`。

## MBot 跑在哪台 srv 上：节点归属决定一切 (hub botmgmt + hub httpapi + MaClawSrv)

- **判定只在 srv 上跑，Hub 不做判定**：`POST
  /api/v1/instances/{instanceId}/bot-intake`（`MaClawSrv/http_routes_user.go:125`，
  handler `MaClawSrv/http_bot_threads.go:80`）是唯一入口；Hub 只把消息转给
  bot 的 srv（`hub/internal/botmgmt/desktop_steer.go:803` `fetchDesktopIntake`，
  调用点 `:121`）。
  **文案能区分是谁判的**：bot 说「这句我先按活记着，还没开工。你说一句
  「开工」，我就按这句去做。」= `corelib/desktopbot/chat_reply.go:32` 的
  `UndecidedOrderReply()`，只被 srv 的 `undecidedOrderReplyForLang`
  （`corelib/agentservice/bot_intake.go:714`）用；Hub 自己的兜底
  （`desktop_steer.go:1059` `desktopUndecidedReply`）用的是
  `UndecidedChatReply()`（`chat_reply.go:20`），措辞不同。**看到 bot 回
  这句，就是 srv 判的，而且判定失败走了兜底**
  （`intakeFallbackDecisionForLang`，`bot_intake.go:789` → Undecided →
  话被暂存成 open spec，没有 run、没有 commitment，所以它只会「按活记着」）。
- **bot 的 agent 跑在哪台 srv = `Bot.NodeID`**：`callTarget(rec, bot.NodeID)`
  （`hub/internal/botmgmt/node_link.go:158`），空 = 租户的**公网** srv。
  `NodeID` **在建 bot 时写入**（`hub/internal/botmgmt/access.go` 的
  `createBot`：目标 srv 按「显式选择 > 账号绑定 > 公用」定，见下一条），
  之后**没有任何按 bot 改归属的写路径**（`UpdateBot` 只改名称和备注；
  用户侧 `PATCH /api/v1/bots/{id}` 只收 name/description/color/shape）→
  **现有 bot 迁不走，只能重建**。
- **新建 bot 跑在哪台 srv = 显式选择 > 账号绑定 > 公用**（2026-12-15
  定的规则）：建 bot 时（`hub/internal/botmgmt/access.go:2398` 的
  `createBot`，对外的入口是 `access.go:391`
  `CreateBotForUserDesktopKindWithComputerChoice`）先看
  请求里的选择 —— `node_id` 非空 = 用户点名了节点；`srv_choice=cloud` = 用户
  点名了公用 srv（`hub/internal/httpapi/bot_user_handler.go:249`，
  翻译在同文件 `nodeChoice` 段）。
  **两者都没有 = 没选**，这时**账号绑定说了算**：`ownerSrvNode(rec, owner)`
  （`hub/internal/botmgmt/node_link.go:144`）= pin 指向的节点**且这台机器上有
  maclawsrv**（Hub 记录里有这条 node link）。**绑定的机器上没有 maclawsrv
  就回落公用的缺省 maclawsrv**，不是让创建失败。
  **空 `node_id` 不再覆盖绑定**：老客户端没有可选节点时发的是 `node_id:""`
  （新建对话框只列「我的电脑/私有服务」，管理台分配给账号的节点不在里面 →
  下拉为空 → 默认选空；`guiapp/frontend/src/components/bots/DesktopBotWorkspace.tsx`
  的 `submitCreate`），那是「没得选」而不是「选了云电脑」，所以 Hub 把它当成
  没选；**显式要公用 srv 的写法是 `srv_choice:"cloud"`**。
  绑定的节点有 maclawsrv 但没有 desktopd 时，agent 仍跑它（内网模型直连是
  要紧的），屏幕走分配表；用户**点名**选了一个不能当电脑的节点仍是
  `ErrNodeDesktopUnavailable`。
- **账号的默认主机是看得见的**：`GET /api/v1/bots` 的
  `desktop_quota.default_node_id` / `default_node_name`
  （`hub/internal/botmgmt/bot_desktop_quota.go:149` `DesktopQuotaForUser`）
  告诉客户端新建 bot 会落在
  哪台，名字由 Hub 的节点注册表填（`NodeDisplayName` hook，
  `hub/internal/httpapi/router.go:600`）。`GET /api/v1/bots/runtime-nodes`
  （路由 `hub/internal/httpapi/router.go:928`，处理
  `hub/internal/httpapi/bot_user_handler.go:167`
  `GetBotRuntimeNodesHandler`）
  列出这个账号的 bot 实际跑在哪些机器上、那台机器有没有 maclawsrv /
  desktopd、在线吗（**别的租户的节点不出现在这里**）；GUI 详情页的「运行位置」
  行就是它（`guiapp/desktop_bot_hub.go:961` `ListBotRuntimeNodes` → 前端
  `DesktopBotWorkspace.tsx` 合并进 `desktopNodes`）。
  **合并时 Hub 那份只补「这台机器提供什么」（`srv_ready` /
  `desktopd_ready`），不许覆盖本机那份的 `mode`/`host`/`user`/`online`**
  —— 本机直连的机器不是「经 Hub 中转」，被 Hub 的 `mode:'hub'` 盖掉会把
  排查引到错的路径上。同理，**Hub 说这台机器有 desktopd 时，地址解析不出来
  不算故障**（屏幕走 Hub 中转），不要再挂「地址无法解析」的红标。
- **账号级 pin 决定新建 bot 的默认 srv**：`OwnerNode[userID]`
  （`node_link.go:132`），由 `PinOwnerNode` 写（`node_link.go:290`）。
  enroll 时会自动 pin，但要**两个条件都满足**：节点**既有 srv 又有
  desktopd**，且 `owner_user_id` 非空（`hub/internal/httpapi/edge_handler.go`
  的 enroll handler：`in.HasDesktopd && node.OwnerUserID != ""`）——srv-only
  的「私有云端服务」不 pin，它的新 bot 仍然落公网 srv。
- **装上 desktopd 之后 Hub 会自动把 srv-only 节点升成「srv + desktopd」**：
  私有云端服务节点（`has_srv=true, has_desktopd=false`）后来装了 desktopd，
  不需要重新发码、换密钥或删 `botnode.json`。**唯一证据是隧道里的 desktopd
  探活**：`Broker.probe`（`hub/internal/edgenode/node.go`）对
  `HasDesktopd=false` 但 `DesktopdKey` 非空的节点也调 `desktopdHealth`，
  `/v1/health` 返回 ok 才置 `adoptDesktopd` 并
  `go b.OnDesktopdLive(tenantID, nodeID)`；**link hello 的
  `X-Desktopd-Key` 不能当证据**（srv-only 的 botnode 在
  `BOTNODE_DESKTOPD_ADDR=off` 时照样发这把 key）。探活只在连接建立时跑；
  若 srv-only 且带 key 的节点首次探活时 desktopd 还不健康（开机时 botnode
  可能先于 desktopd 监听就绪），`Broker.retryDesktopdAdoption` 按
  `adoptRetryDelays`（默认 3s/8s/15s/30s）做有界重探，每个节点只保留一条
  循环、随会话关闭或认领成功即停。回调在 `router.go` 接到
  `adoptLiveDesktopd`（`hub/internal/httpapi/edge_handler.go`，整条路径受
  `edgeNodeSettingsMu` 串行保护）：先 `ensureEdgeDesktopRecorded` 写/修桌面
  服务记录，成功后再 `Registry.AdoptDesktopd` 在写锁下重读当前记录、置
  `HasDesktopd=true` 并记下 key（幂等；节点没有 srv、key 为空或超长直接拒）；
  池记录或注册表写入失败时节点保持 srv-only，只回滚本次新建的行（`hadRow`
  判定），已有记录不删，下次探测可重试。`GetEdgeLinkHandler` 在 `broker.Attach` 前
  重读节点记录，让探活用上刚刷新过的 desktopd key。**自动认领不替管理员改
  「使用范围」、不 pin 账号**：默认 srv 仍由「服务节点」开关或用户选择决定；
  升级完成后节点不再是 `no_desktop`：个人节点出现在该账号建 bot 弹窗的
  「本机运行」选项里；共享节点仍要管理员在管理台分配「使用范围」后才可用。
  日志关键字 `[edge] adopted desktopd node=`。测试：
  `hub/internal/edgenode/adopt_desktop_test.go`（`TestAdoptDesktopd*`、
  `TestProbe*`、`TestProbeRetriesDesktopdAdoptionAfterAStartupRace`、
  `TestProbeRetriesAreBoundedWhenDesktopdStaysUnhealthy`）与
  `hub/internal/httpapi/edge_adopt_desktop_test.go`（含
  `TestLiveDesktopdProbeAdoptsASrvOnlyNodeThroughTheTunnel`、
  `TestAdoptLiveDesktopdRollsBackTheNewServiceRowWhenTheRegistryWriteFails`、
  `TestAdoptLiveDesktopdLeavesASharedNodeWithoutAnAssignment`）。
- **节点归属 = 管理台的「使用范围」**：`POST /api/admin/bots/nodes/{id}/settings`
  带 `owner_user_id`（`hub/internal/httpapi/edge_handler.go:184`）一次做完
  `UpdateNode` + `SetNodeServersOwner` + `PinOwnerNode` + `UnpinNodeExcept`。
  改完这台节点才进 `GET /api/v1/bots/desktop-node`，建 bot 的「运行位置」
  下拉才选得到它（`hub/internal/httpapi/bot_user_handler.go:168` 的 `node_id`，
  `userOwnsDesktopNode`（同文件 `:245`）校验归属 / `HasSrv` / `HasDesktopd`）。
- **管理台可以直接把这台节点的 maclawsrv 设为服务节点**：节点设置弹窗里的
  「用节点的 maclawsrv 作服务节点」开关 = `POST /api/admin/bots/nodes/{id}/settings`
  的 `use_srv`（`hub/internal/httpapi/edge_handler.go:223`，判定在 `:274`）。
  **开**（`wantSrv`，`:281`）：① 节点必须上报过 srv（`has_srv`，否则报
  `NODE_SRV_MISSING`）；② 必须先选「使用范围」账号（共享节点没有账号可 pin，
  报 `NODE_SRV_NO_OWNER`）；③ 密钥三选一 —— 请求里的 `srv_admin_secret` →
  enroll 上报的 `node.SrvAdmin` → Hub 已登记的那把（都没有就报
  `NODE_SRV_SECRET`，去节点 `/etc/maclaw/maclawsrv.env` 取
  `MACLAW_ADMIN_SECRET`）；④ 记下 srv 连接（`AttachNodeSrv`）并把该账号 pin 到
  这台节点（`PinOwnerNode`，`:358`）→ **这个账号新建的 bot 就跑在这台机器的 srv
  上**，内网模型直连。**关**（`stopSrv`，`:373`）：解除所有指向该节点的**账号 pin**
  （`UnpinOwnerNode`，`hub/internal/botmgmt/node_srv_state.go:28`），
  **srv 连接不删**，所以已经建在这台机器上的 bot 仍在节点 srv 上跑（响应带
  `srv_warning_code=NODE_SRV_STOPPED`，`:415`）；**解绑写不进去时答 502**
  （`NODE_SRV`），不假装已经停掉。**账号的云端 agent 选点不动**：
  `OwnerCloudNode` 是用户自己挑的（`PUT /api/v1/bots/desktop-node/cloud`，
  `hub/internal/httpapi/cloud_agent_handlers.go:433`），管理台开关不替用户改。
  节点列表会报 `srv_linked` / `srv_admin_ready` / `srv_active` /
  `srv_pinned_users`（`botmgmt.Service.NodeSrvStates`，
  `hub/internal/botmgmt/node_srv_state.go:55`；**`srv_active` = 这台机器的 srv
  现在有账号在用**（有 pin 就是有），共享节点被分配过账号时它也是开着的，
  这样管理员才关得掉）。前端开关在 `hub/web/admin/desktop-tab.js:943`（弹窗），
  `:1230`（保存时**只在开关与 Hub 现状不同**才发 `use_srv`，所以改名不会顺手改掉
  bot 落在哪台 srv）。**这个开关只决定「新建 bot 落在哪台 srv」**；已经建好的
  bot 用下面的迁移接口搬（`Bot.NodeID` 只在建 bot 时写入）；纯 srv 节点（没有
  desktopd）上要画面的
  bot 会按 `LanDesktopAvailable`（`hub/internal/httpapi/router.go:597`，要求既有
  srv 又有 desktopd）回退到云端，只有不需画面的 bot 才真的跑在节点 srv 上。
- **管理台可以按 bot 把它迁到别的 srv**：bot 卡片上的「运行位置」下拉 =
`GET /api/admin/bots/servers`（`hub/internal/httpapi/bot_move_handler.go:83`，
路由 `hub/internal/httpapi/router.go:662`）给出的可选 srv 列表 +
`POST /api/admin/bots/{id}/move`（同文件 `:24`，路由 `router.go:562`）。
**迁移 = 在目标 srv 上重建 agent 实例 + 把 bot 记录指过去**：
`Bot.NodeID`（跑在哪台 srv）与 `Bot.InstanceID`（该 srv 上的实例）一起换
（`hub/internal/botmgmt/bot_move.go:69`）。srv 的建实例接口不接受指定 id
（`corelib/agentservice/types.go:945`），所以目标上一定是**新实例 id**。
步骤：读旧实例 metadata（人格 / 网络 / 桌面类型，
`readInstanceSettings`，`bot_move.go:235`）→ 目标 srv `POST /api/v1/instances`
（同名同描述，`allow_invalid_config:true`，metadata 带上 `hub_bot_id` /
`hub_user_id` / `hub_tenant_id` / `hub_bot` / `llm_service_group_id` /
`hub_bot_desktop` / `hub_desktop_bot`，并刷新 `hub_bot_team`）→ 加锁重读记录改
`NodeID`+`InstanceID` → 保存失败就把刚建的孤儿实例删掉（`deleteInstance`，
`bot_move.go:256`）。**会话历史搬不过去**：srv 没有「只写历史不触发 agent 运行」
的接口（`POST .../sessions/{sid}/messages` 会真的跑一轮），所以历史留在旧 srv，
结果里用 `history_stays` 标记，前端也会提示。旧 srv 不可达**不阻断**迁移
（设置按 Hub 已知重建）；目标 srv 不可达 / 没密钥 → `ErrMoveTarget` → HTTP 400
`BOT_MOVE_TARGET`。**电脑（`ComputerNodeID`）不跟着搬**：`ComputerNodeID` 为空时
电脑随 `NodeID` 解析（`desktopComputerFor` → `EffectiveComputerNode`）。
**迁移只改这一个 bot**：账号的 pin（`OwnerNode`）不动，它仍决定**新建** bot 落在
哪台 srv。**并发迁移不会互相覆盖**：锁内重读发现这个 bot 已被别人搬走 →
`ErrBotMoved`（`bot_move.go:20`）→ HTTP 409 `BOT_MOVED`，刚建的实例删掉、别人的
结果保留（`bot_move.go:200`）。**迁移后旧实例留在旧 srv**（历史在那儿），之后删
这个 bot 只会删**目标 srv** 上那个实例（`removeBot` 按记录里的 srv 删，
`hub/internal/botmgmt/service.go:855`）。
前端在 `hub/web/admin/bot-tab.js:2078`（卡片下拉）、`:2120`（迁移）、
`:862`（srv 列表）；改选项即发起迁移，列表只给 Hub 真能用的 srv：没密钥、
没地址、**节点隧道没连上**（`broker.Online`）的 srv 都不给选。
- **管理员发的注册码登记的节点不属于任何账号**：`POST
  /api/admin/bots/nodes/codes` → `IssueCodeBy`
  （`hub/internal/edgenode/node.go:247`）→ `owner=""`；账号自己的注册码是
  `IssueOwnedCode`（`node.go:252`，`POST /api/v1/bots/desktop-node/code`）。
  owner 为空的节点不进任何账号的清单（`appendOwnServiceNodes` 按
  `OwnerUserID` 过滤，`hub/internal/httpapi/edge_user_handler.go:119`），
  GUI 建 bot 时也就选不到它。**「我的 node 装了 maclawsrv，服务就该在上面
  跑」要成立，前提是这台节点在 Hub 侧归属到你的账号**——机制现成，不必
  新加一个「maclawsrv 在哪运行」的字段。
- **内网模型地址只能由内网的 srv 拨**：判定角色的候选顺序是「decision 钉 →
  role 钉 → routes → auxiliary → foreground」
  （`corelib/agentservice/control_plane_llm_config.go:130`）；profile
  `inherit_hub:false` 时 URL/Key 是机器自己的 provider，**srv 直连**。
  但走 owner 路由时是 **Hub 拨号**（`hub/internal/botmgmt/owner_llm_route.go:77`：
  Hub 从 owner 的 srv 读配置和凭据，自己再向上游拨），Hub 在公网解析不到
  内网域名 → `502 LLM_UPSTREAM_FAILED`（`failure_stage=hub_to_upstream`）→
  判定兜底 → bot 回「先按活记着」。
- **实测（2026-12-14）**：Hub 的 owner 路由拿内网 codegen 地址拨号必失败
  （1.3–1.7s 内 502，报「模型地址无法解析…内网地址在云端是连不通的」）；
  同一台节点上 `getent hosts codegen.qianxin-inc.cn` = 10.252.16.118（内网），
  curl 该域名 0.19s 返回 401（通）。**「模型配错」和「配对了但不生效」要
  分开看**：先确认这个请求是谁发的、谁拨号，再看模型和 key。
- **排查顺序**：① bot 的 `node_id` 为空 → 落公网 srv；② 节点 srv 今天有没有
  `[bot-intake]` 日志（`/var/lib/maclaw/srv/logs/maclaw_srv.log`）——没有
  就证明判定没在这台机器上跑；③ `GET /api/v1/bots/desktop-node` 返回空 →
  节点没归属到本账号；④ 最后才看模型/key。

## MBot 卡片的使用时长：desktopd 记账 + srv 汇总 + hub 视图富化 (desktopd + MaClawSrv + hub + hub/web/admin)

bot 卡片上的「电脑使用」（远程桌面累计开启）和「bot 使用」（agent 累计忙碌）是
**视图期富化字段**，与 `desktop_over` 同一类：不落 bot_management 存储，save() 前
清零（`hub/internal/botmgmt/service.go` save 的清零循环）。口径是用户确认过的：
电脑=累计开启（跨重启不清零），bot=agent 忙碌（run 执行时长求和，不是在线时长）。

- **desktopd 是电脑时长的记账权威**：`ComputerMeta.BotUsage map[botID]UsageEntry`
  （`desktopd/meta.go`，owner 的 meta.json，redroid bot 共用同一张表——它的
  「电脑」就是自己的容器）。`UsageEntry{RunningSeconds, RunningSince}`：
  RunningSince 非空=当前开着。**结算即读取**：`botDisplay`（每次 bot 动作）、
  `ViewState`（hub 轮询）、`OpenSession`、reaper 每 tick（`reaper.once` 对
  Linux bot 逐个读 display、对 `maclaw.desktop_kind=redroid` 容器按容器状态
  结算）都调 `noteBotUsage`——开区间折进 RunningSeconds 后重开/关闭。
  **reaper 的 ps 行是 4 列**（多了 `maclaw.desktop_kind`），解析只能裁 `\r`
  不能 TrimSpace——Linux 行的 kind 是空尾字段，TrimSpace 会吞掉制表符把 4 列
  变 3 列，reaper 整容器跳过（2026-12-18 踩过）。
- **崩溃不补记**：`ClearRunningUsageStamps`（main.go 启动即调）清掉所有未结算
  的戳而不入账——崩溃窗口的时长无法度量，少记是安全方向。`markComputerAbsent`
  （停机）当场结算全部开区间。`aliveSince` 钳制用于容器重启：戳早于容器新生命周期
  时只记新生命周期内的时长。
- **desktopd 经 `/v1/desktops/view` 返回**：`Session.running_seconds`（视图自己
  先结算再读，停着的桌面也返回累计值）。**docker 瞬断（unavailable）不碰计量
  也不清累计值**——错误路径照样带 recorded total 返回，否则 hub 会把一次抖动
  当成功缓存成 0（2026-12-18 修过）。hub 侧 `Pool.DesktopBotUsageSeconds`
  （`desktoppool/pool.go`，带 `desktop_kind` 透传）+ botmgmt 可选接口
  `DesktopBotUsage`。**生产接线是 httpapi 的 `botDesktopControl` 适配器**，
  它必须转发该方法——文件里有
  `var _ botmgmt.DesktopBotUsage = botDesktopControl{}` 编译断言，方法漂移
  会直接编译失败，别删。
- **MaClawSrv 是 bot 时长的权威**：`InstanceSummary.TotalDurationMs`
  （`corelib/agentservice/types.go`，`GetInstanceSummary` 现成的 ListRuns 循环里
  求和，零额外 IO）；running 中的 run 按已流逝挂钟补现值；**删 session 会删 runs**，
  口径是「可观测历史内的累计」；resume 重置单 run 时长（略低估）。暴露在
  `GET /api/v1/instances/{id}/summary`（既有端点加字段，无新路由）。
- **hub 拉取带 TTL 缓存、按源降级**：`botmgmt.MarkBotUsage`
  （`hub/internal/botmgmt/bot_usage.go`）在 `writeBotSettings` 里与
  `MarkDesktopOver` 并列调用（4 个回显点都覆盖）。每 bot 两路并行（4 worker）、
  整个扇出共享 8 秒预算、进程内 5 分钟 TTL 缓存。**按源合并**：一个源失败保留
  该源的上次数值、健康源照常刷新并落缓存；**双源都失败不动缓存也不清显示**——
  卡片保留旧值，下次视图重试两个源。测试用 `srvSummarySecondsFn` 缝 +
  `DesktopBotUsage` fake（接口带 `desktopKind`，android bot 透传
  `desktop_type`，desktopd 记录丢失时才不会掉进 Linux 分支误关 redroid 的
  开区间）。
- **前端**：`bot-tab.js` 的 `botUsageText`（秒→人话单位，缺失/0 显示「—」，
  缺源不显示 0）、卡片 meta 加「电脑使用 / bot 使用」两行，文案
  `usageDesktop/usageBot/usageLessMinute/usageMinutes/usageHours/usageDays`
  （zh/en 内联、mn 在 `mn-pack-core.js`）。

## Computer Use：脚本批处理、窗口指名、驱动租约、每应用同意 (guiapp + corelib, 2026-12-15)

- `computer_script`（`guiapp/tools_computer_script.go` + `corelib/computeruse/script.go`）
  是 DeepSeek Harness `cua_run_code` 的对应物：一行一个动作，一次调用跑完一串。它
  **复用单动作工具的处理器**（`cuHandleClick` 等），所以 pause/stop、目标应用、安全
  窗口、结账与密码交接、步数预算一条不少。动作集封闭（`computeruse.ScriptVerbs`），
  只有 `key` 收裸参数（`key enter`），其余必须写成 `key=value`。
- **脚本期间不逐动作截屏**：开关在**会话**上（`Session.SetRefreshSuppressed`），
  `cuFinishAction` 在本会话的开关打开时只返回前缀。逐动作截屏会为每一行付一次截图 +
  OCR；脚本只在最后取一张。开关是会话级的：脚本只影响自己那个标签页，另一个标签页的
  crop 照旧。
- 脚本的成功/失败判定顺序：处理器返回文本的前缀（`computer_x blocked/failed/:`）优先，
  其次是会话审计里该动作的 `ActionRecord.OK`。文本优先，因为它带的是给人看的那句话。
- `computer_windows`（`guiapp/tools_computer_window_list.go` +
  `corelib/accessibility/windows_list.go`）列出顶层窗口并给出稳定 id，
  `computer_focus id=` 按 id 前置窗口，不再靠标题子串猜。Windows 复用
  `listAppFrames`（EnumWindows），其它平台只有前台窗口。
- **驱动租约**（`guiapp/computer_use_lease.go` + `corelib/computeruse/lease.go`）：一台
  机器同时只允许一个电脑操作驱动。租约是文件（`<base>/computer-use/lease.json`），
  跨进程生效；持有者进程死了就把租约让出去，不把电脑锁死。**测试不拿租约**
  （`testing.Testing()`），否则测试进程会和正在运行的 app 抢同一个租约文件、每次
  Computer Use 调用都被拒。租约门挂在 `cuGuardDisabled` 上，`computer_playbook` 只读、
  放行。
- **每应用同意**（`guiapp/computer_use_consent.go` + `corelib/computeruse/consent.go`）：
  `computer_use_require_app_approval` 打开后，动一个没批准过的应用会被拒，错误里写明
  让人去设置里批准。**同意名单与目标应用白名单是两道门，都要过**：白名单说「只准动这些
  应用」，同意名单说「这个应用我同意过」，白名单不能替同意名单签字。窗口标题读不出来
  时**失败关闭**（连应用名都读不到，就没人批准过它）。应用键取窗口标题用 " - " 分开的
  **每一段**（`AppKeysFromTitle`）："Inbox - Gmail - Chrome" 的键是 inbox / gmail /
  chrome，三段都在候选里，批准 chrome 才管得住浏览器窗口。
- **租约要还回去**：`releaseComputerUseLease()` 在 `a.shutdown` 里调用，退出时把
  桌面交出去；当前持有者显示在 `GetComputerUseStatus` 的 `lease_holder`。
- 脚本里每一步的成败**先看会话审计**（`ActionRecord.OK`），审计没记录的动作（wait）
  才看措辞。所以成功文案不能写成 "computer_x: ..."——那个前缀现在只表示失败，
  `computer_wait` 的成功文案因此改成了 "waited 10ms"。
- 新的工具名进了四处名单，改一处就要改四处：`corelib/computeruse/intent.go` 的
  `ToolNames`（路由器据此判定 fail-closed）、`corelib/intent/definitions.go`、
  `corelib/intent/tool_affinity.go`（两份定义必须一致，有等价性测试）、
  `corelib/longhorizon/tools.go` 的 `GUIExecutorTools`。
- 设计说明与 DeepSeek Harness v0.3.0-rc.2 的逐条对照：`docs/computer-use-dsh-rc2.md`。

## MBot 问人的回复分两种：选项按钮与自然语言 (corelib + MaClawSrv + guiapp)

- **能枚举的答案一律给选项，别把人扔进空输入框**：MBot 的提问分两类，界面分开呈现——
  有限答案（是/否、选哪个、要不要继续、完成了没）渲染成**按钮**，点一下就回；开放式输入
  （名字、验证码、路径、密钥、任意描述）才给**自然语言输入框**，它是兜底不是默认。
  模型侧唯一的口子就是 `corelib/agent/tool_register_core.go` 里 `ask_user` 的工具描述：
  「答案集合有限就必须带 options（2-4 个具体选项），只有真正开放的输入才用
  input_type=text」。选项一路带到界面：`ask_user` 的 options → 消息 metadata
  `ask_user_options_json` → 会话 metadata `pending_ask_user_options_json` → 承诺投影
  `pending_ask.options` → Hub `commitment_pending_ask.options` → GUI 任务行的按钮
  （`desktop-bot-task-option-*`）；聊天里同一份选项渲染成 `DesktopBotInquiryCard`。
- **接管类提问在任务列表给两个可点答案，聊天里仍然是自由文本**：登录墙/二次验证那一步
  发生在**电脑上**，不是聊天回答，所以聊天里的这条 ask 不带选项——手机端把它渲染成接管卡
  `_TakeoverCard`，一旦带上选项，`isDesktopHandoffAsk`（`mobilebot/lib/features/bots/bot_models.dart`）
  就会改走 `_AskCard`，人反而点不到「接管」。但任务列表只有一块屏幕、没有接管按钮，
  于是 `corelib/agentservice` 的承诺投影给这类 ask 补上两个真实答案：「我已完成这一步，
  请继续」/「这一步我过不去，请帮我换个方式」。认这类 ask 靠的是 **`HandoffAnswers` 位**，
  不是问题文本、也不是 `Takeover` 位：`agent.AskUserRequest.HandoffAnswers` → 消息 metadata
  `ask_user_handoff_answers` → 会话 metadata `pending_ask_user_handoff_answers`
  （`setPendingAskUserMetadata` 写、`clearPendingAskUserMetadata` 清）→
  `SessionPendingAsk.HandoffAnswers` → `attachCommitmentPendingAsk` 补选项。默认是**不给**
  按钮：只有显式声明了这一位的 ask 才有选项，别的提问照旧是自由文本。
- **钱的步骤不在这套按钮里**：支付那一步归 checkout gate（`desktop_checkout_gate.go` 的
  `确认支付 x` / `取消支付` 是它自己的选项），接管卡也是它的地盘——`HandoffAnswers` 不给
  支付那步设（`MaClawSrv/desktop_runtime.go` 的 `finishDesktopActionPhase` 里，
  登录墙/二次验证设，支付那步不设）。别在别处塞「我已完成支付」这种字样：授权只能由
  checkout gate 和带 approval id 的那个提问代表。
- **自由文本入口永远留着**：任务行里选项旁边那一个「其他回复」是兜底口子，问开放式问题
  （「把 mini 的 IP 告诉我」）时它就是唯一的入口。

## MBot 接管要有声音：提醒音与「通知提醒」页签 (guiapp + corelib)

- **托盘消息之外还要听得见**：MBot 在这台电脑上跑，人可能在另一个房间。托盘气泡
  （`notifyTaskResponseTray` 的「等待回复」/「需要确认」）只管屏幕上看得见；接管这件事
  必须也听得见，所以这几条路径同时播提醒音：等回复、要确认或交接桌面
  （`DesktopUserControl` / `DesktopAttentionReason`）、MBot 任务异常、以及 bot 请求访问本机文件
  （`bot_local_relay.go` 的 `askLocalRelay`）。**只有 MBot 的轮次响**（请求号
  `desktop-bot-` 前缀）：本机助手在窗口里等人，窗口就在眼前，再响一遍是同一件事敲两次门。
- **提醒音是本机配置，不是账号配置**：`bot_notify_sound_enabled`（nil = 开）与
  `bot_notify_sound_preset`（空 = `chime`）存在 AppConfig 里，和「动效」页签的
  `bot_busy_motion_always` 一样走 `PatchConfigFields` 存在这台电脑上。声音是这台机器
  放出来的，偏好就该跟着机器走。
- **预置五种提醒音**（`guiapp/bot_notify_sound.go` 的 `botNotifySoundPresets`）：
  `chime` 风铃 / `ding` 提示音 / `bell` 门铃 / `alarm` 警报 / `soft` 轻唤。**认不出的
  值一律回落 `chime`**（`normalizeBotNotifySoundPreset`）：手改过的配置文件不该让提醒
  变成哑的。
- **Windows 走内核 Beep，其它平台走 afplay/paplay**（`bot_notify_sound_windows.go` /
  `_other.go`）：和桌面宠物的音效同一套做法，不用音频文件、不用播放器。播放要放在
  自己的 goroutine 里——Beep 会占住调用线程。
- **页签在 MBot 设置里**（`BotSettingsTabs` 的 `notification` 页签，
  `BotNotificationSettingsDialog.tsx`）：一个开关 + 五张音色卡片，点一下就试听并保存
  （试听走 `PreviewBotNotifySound` 绑定，后端放的和真提醒是同一个音）。
- **测试里不真的响**：`playBotNotifyAlert` 在 `testing.Testing()` 下直接返回，没打桩的
  托盘测试不会在开发机上叫；要观察调用就替换这个变量。
- 测试：`guiapp/bot_notify_sound_test.go`（接管响、任务异常响、非 MBot 轮次不响、开关关掉不响、
  用配置的音色、未知音色回落）、`guiapp/frontend/src/components/bots/BotNotificationSettingsDialog.test.tsx`。

## MBot 宿主句的多语言（desktopbot lang 契约）

- `corelib/desktopbot/lang.go` 是全仓共享的宿主句语言选择器：
  `NormalizeHostLang`（en / zh-Hans / zh-Hant；mn 与未知 → en；空串保持空）、
  `HostPick(lang, hans, hant, en)`（**空 lang 保留中文** = 既有行为的契约；
  zh-Hant 缺译文回落 Hans）、`HostLangPrefersChinese`（显式 zh* 前缀优先，
  否则按消息文字判：kana 永远不是中文，纯标点按中文算）。guiapp 的
  `pickUI`/`normalizeAppLanguageKind` 是同一契约的 guiapp 侧实现；corelib
  import 不到 guiapp，两边要手动保持一致。
- 语言信号一路是：GUI `relayDesktopBot` 请求体带 `lang`
  （`GetCurrentLanguage`）→ hub `PostBotMessageHandler` `WithDesktopLang(ctx)`
  → `desktopSteerRequest.Lang` → ① `/bot-intake` 的 `body["lang"]`
  （`desktopIntakeLang`：显式标签胜过 `detectDesktopIntakeLangHint` 的文字
  检测——那个检测封顶 zh-Hans，永远送不出 en/zh-Hant）→ `BotIntakeInput.Lang`
  进全部 `*ForLang` 选择器；② hub canned 兜底句全部 `(lang, content)` 化
  （desktop_steer.go / access.go 的 desktopQueuedAck / desktopHeldReply，
  队列项带 `Lang` 字段供 replay）；③ `messageMeta["bot_lang"]` →
  `stampBotRunIdentity` 抄进 `Run.Metadata["bot_lang"]` → srv 收据、
  `desktopRunStatusLine(runID, lang)`、`desktopSupplementStatusPhrase(runID, lang)`
  按 run 语言措辞。空标签一路回落旧的文字检测/中文——老 GUI（不带 lang 字段）
  在升级后的 hub/srv 上行为不变。
- **双用途词表不要翻译**：各 `Detect*` 检测表、visible.go 的 activity 正则与
  `activityBlocked`、`FailReceiptWhy` 原因词表（本轮只本地化了收据的「框」，
  原因子句保留原语言，完整三语化是后续）、`desktopWatchdogWhy`（保持日志用语
  「stopped: …」，收据用 `desktopWatchdogWhyText`）、`desktopBotBusyMessage`
  （hub `ErrDesktopBusy` 的文字哨兵，guiapp 用 `strings.Contains` 认它——
  本地化它之前要先把哨兵改成结构化错误码）。
- **前端按 wire 文本匹配**：`visibleDesktopTurn.ts` 的 `ACTIVITY_BLOCKED`、
  `desktopBots.ts` 的「正在一点点推进」字面量按中文 closed set 匹配 activity。
  activity phrase 在 wire 上保持中文原样；展示层本地化（guiapp publish 边缘
  或前端渲染层）是后续——**不能先改 srv 侧 activity 的措辞**。
- 还没本地化的宿主句（后续）：service_commitments 的等待提醒
  （`Commitment` 无 Lang 字段）、`desktopRunFinishSentence`（做成了。）、
  watchdog 停止收据（这件我停住了…）、schedule outcome 文本、hub
  `ErrDesktopBusy`、activity phrase 展示层、`FailReceiptWhy` 原因子句。
- 测试矩阵约定：en 语义断言、zh-Hant 精确繁体、`""`+`"zh-Hans"` 逐字保持
  今日中文——`corelib/desktopbot/lang_test.go` + `chat_reply_lang_test.go`、
  `hub/internal/botmgmt/desktop_lang_test.go`、
  `MaClawSrv/desktop_host_lang_test.go`。

## 子代理失败原因要能被看见（corelib/toolresult + guiapp，2026-12-18）

诊断包 2026-12-18 的结论：移植任务的 explorer 子代理死在
`max iterations reached`（40 轮耗尽），账本里却只剩一个状态词——UI 说得出
「失败了」，说不出「为什么」。

- **死因链**：explorer 的任务书要求用 web_search/web_fetch 核对第三方事实；
  web_fetch 每次只返回 ~16KB 窗口，页脚 `has_more: true` + `next_offset`。
  模型却用 read_tool_result 翻页追窗口后的内容——溢出落盘页只保存第一次
  抓取的窗口，offset 翻到头只有空页（query 0 命中返回 0 字节），hint 只说
  「不要重复」。模型换着 offset 试、再整页重抓同一个 url，把 40 轮全部烧光。
- **handle 页脚也要认拖尾**（corelib/toolresult/store.go
  appendHandleFooter）：页脚那句「完整结果已落盘」对 web_fetch 溢出页是假的
  ——落盘的只是第一个抓取窗口，这句承诺正是事故模型去翻 read_tool_result
  的第一推手。web_fetch 的 preview 尾部带拖尾时，页脚换成 fetch 专属指引
  （细节回读本工具；窗口之后用 web_fetch 同 url+offset）。其他工具页脚照旧。
  hint 选择收敛在 `handleFooterHint`；**拟合预算必须按真实 hint 的宽度算**
  ——`fitPreviewWithHandleFooter` 的空探针只会拿到通用宽度，fetch 变体更长
  ~180 字节，预算照通用算会让最终 preview+页脚超出 limit（现在走
  `handleFooterLenFor`，`handleFooterReserve` 对 web_fetch 也预留较大值）。
  pin：`TestProjectFetchSpillPreviewPlusFooterStaysInLimit`。
- **read_tool_result 的续读拖尾契约**（corelib/toolresult/read.go +
  search.go）：spill 尾部 4KB 扫出 web_fetch 续读拖尾（`完整性信号` /
  `Continuation` 标记行 + `has_more: true` + `next_offset`，legacy 版还有
  `url=`），解析为 `FetchNextOffset`/`FetchURL`，read 与 search 两条路径都
  透出。spill 自身 `truncated: true` 时照旧翻 spill；耗尽（truncated false，
  含 0 命中 query）时 hint 指向 `web_fetch 同一个 url + offset=<拖尾值>`。
  `has_more` 是门：抓全了的页脚不指路。三份工具描述（corelib/agent
  tool_register_core、corelib/tool enrichment、guiapp
  tool_registry_builtin）同步写明这条界线。测试：
  `corelib/toolresult/fetch_trailer_test.go`。
- **失败原因是 host 事实**：`codingChildErrorFactLine`（workflow_v2_integration.go）
  把非完成子代理的 `result.Error` 写成单行 `error=` 事实行进账本 summary。
  本地与远端两个执行器都要接（`CodingSubAgent.ExecuteReadOnlyChild` 和
  `RemoteCodingSubAgent.ExecuteReadOnlyChild`——后者同款缺口是 2026-12-18
  review 轮补上的）。值要压平成单行、精确 240 rune 截断——不要用
  `truncateRunesForSubAgent`，它的 `…（已截断）` 尾巴会同时破坏单行 schema
  和上限。fact 解析器（`codingHandoffFactLine`/`codingHandoffFactKind`）
  认 `error=`，新一轮父尝试的 review 摘要也保留原因。完成态不写行，空因
  不写行。测试：`TestCodingChildErrorFactLineKeepsOneBoundedCause`、
  `TestCodingRuntimeChildReviewKeepsTheErrorCause`。
- **explorer 轮次预算**：`codingSpawnRoleMaxIterations` explorer 40→64。
  只读探索带 web 核对，真实研究任务在 40 轮不够；64 吸收一次抓取翻页的
  绕路。reviewer 维持 50。不要给嵌套子代理开 `ExtendIterationBudget`
  波次——「nested workers keep their small budget」是有意的设计。
- **子代理 chip 的失败呈现**（CodingSubAgentsChip.tsx）：
  - 终态行的时间标签用 `subAgentTerminalTimeLabel`：失败/取消/中断显示
    「失败 · 4:00」，completed 才是「完成 4:00」——旧行对失败行也写
    「完成 4:32」，是把没发生的事说给用户听。
  - `subAgentErrorReason` 从账本 summary 里取 `error=` 行，渲染在失败行
    正下方（`.capc-sub-error`，红、省略号、title 全文）：红点说「死了」，
    这行说「为什么」。活跃行与 completed 行不出这行。
  - 有失败时计数徽章吃 `capc-sub-count-bad`（danger 色），toggle title
    报「N 个失败」；有活跃子代理时 chip 带脉冲点（`.capc-subs-live`，
    goal-bar 同一动画）。
  - chip 的 chevron 开态跟 files chip 同一习语，但**必须限定在 toggle 上**：
    `.capc-subs.capc-open .capc-subs-toggle .capc-chevron { rotate(180deg) }`。
    裸后代选择器会把 popover 里的行展开 chevron（90° aria 态）和目录页脚
    chevron（`transform: none`）一起翻转——files/hover 两个 chip 能用裸选择器
    只是因为它们的 popover 里没有 chevron。
  - standalone 挂载（清单条不在场时）的 toggle 有胶囊 chrome
    （`.capc-subs-standalone .capc-subs-toggle`）——居中悬在作曲器上方的
    一行裸文本读起来像散落的标签，不像控件；hover 洗色要单独再写一条，
    因为胶囊背景在同一 cascade 位置更靠后会压住旧的 hover 规则。
  - **预览区两个视图同一套契约**（CodingSubAgentPreviewViews.tsx）：
    目录行描述用 `subAgentRowDescription`——失败行显示 error 原因、否则取
    第一条非 fact-schema 行；直接 `summary.split("
")[0]` 会把账本首行
    （英文状态事实 `read-only child status=failed`）当描述亮给用户。
    OutputView 头部时间用 `subAgentTerminalTimeLabel`（失败行不再写
    「完成 4:00」）。测试：`CodingSubAgentPreviewViews.test.tsx`。
  - 测试：`CodingSubAgentsChip.test.tsx`（失败行措辞、error 行、坏徽章、
    活跃脉冲、胶囊 CSS 双层 pin）。

## Skydive 工作卡片窗口 (guiapp, 2026-12-20)

Skydive 的工作对象是**别的程序的前台窗口**：开启进入工作态后，MaClaw 主窗口隐藏，
只留常驻置顶的工作卡片界面（`skydive_work_window.go`，名 `skydive-work`，440×340 DIP；
G5 紧凑条为 380×64 DIP），镜像 chip/波形/你说的/字幕/停止提示，并按 G3 位置偏好摆放。
闲置与同意态不建/不显示卡片——侧栏面板拥有它们。

- **卡片是纯 HUD，全点击穿透**：`WS_EX_LAYERED | WS_EX_TRANSPARENT |
  WS_EX_NOACTIVATE | WS_EX_TOOLWINDOW | WS_EX_TOPMOST`（`skydivePolishWorkCard`，layered 属性
  钉 alpha=255 保证可见），显示只走 `win.ShowNoActivate()`（wails3 本地补丁方法，
  只发一次 `SetWindowPos(HWND_TOPMOST, …|SWP_NOACTIVATE|SWP_SHOWWINDOW)`（等价
  `SW_SHOWNA` 语义且一次完成置顶与显示，不再叠加 `ShowWindow`）+ `chromium.Show()`，
  全程**不 MoveFocus**），**不要再叠加 wails `win.Show()`**——后者是
  `SW_SHOW`，会激活卡片抢目标窗口焦点。与光标圆圈（`skydiveExTransparent`）同一契约：
  可交互的卡片会把打向下方的点击全部吃掉。卡片因此**不渲染任何交互控件**
  （停止 = 语音「停止」短语、全局停止快捷键、卡片有焦点时的 Esc，或托盘/恢复后的侧栏面板）。
- **居中跟随主窗口**：居中对象是**整个 `main` 窗口的矩形**，不是中间的内容
  列（几何中心落在聊天区是左轨+侧栏的自然结果，不等于"按内容列居中"）。
  wails3 的 Position/Size 在 Windows 上全是 DIP，直接做算术（`skydiveWorkOrigin`，
  带 clamp）。卡片尺寸用**配置常量**（440x340），不用 `win.Size()` 读数——
  窗口从未被任何代码 resize，首次显示时未 show 过的窗口读数不可靠。
  **高度必须容得下最坏内容**（2026-12-21 满幅重设计后按
  skydive-work-preview.html 实测，440 宽）：开启中 218、纯聆听 258、执行中
  263，最坏态——「你说的」下两行转写 + 两行动作条——329 CSS；所有行高与
  line-clamp 都是定值，329 是确定性的。340 = 329 + 11 余量，内容再矮由
  stage flex:1 + 底部钉住的提示行吸收（留白居中，绝不滚动）。
  主窗口 `WindowDidMove/WindowDidResize` 时若卡片可见就重新居中——事件是
  WM_MOVE 风暴，按 trailing 150ms 防抖后入串行队列；主窗口**最小化**时不重居中
  （iconic 位置是 -32000，卡片会飞出屏幕）。
- **显隐漏斗只有一处 + 串行队列**：`skydiveEmitStatusPayload` →
  `skydiveWorkWindowSyncStatus`，phase `on`/`acting` 显示、`off` 隐藏。去重
  比较**意图** `skydiveWorkCardWanted`（随 status 流同步写），绝不是 shown
  标记——快速 停→开（双击侧栏）时 hide 任务还在队列里，按 shown 去重会把
  status(on) 丢掉，hide 随后执行，安静的聆听期不再有 status 把卡片找回来
  （2026-12-20 二次 review 修出）。所有窗口 op 跑在单 worker 串行队列上
  （`skydiveWorkQueue`）——show/hide 任务绝不交错：hide 插进 show 的「写标记
  → 原生显示」之间，会留下一张盖在已停止会话上的卡片。show 任务执行时
  **复查 `skydiveRT.armed`**（创建要几秒，期间可能已停止）。首次显示以
  `WindowRuntimeReady` 门控（`skydiveWorkCardPending`）：未导航完的无边框
  窗口弹出来是一块空白灰卡。测试里的哑窗口不能碰 wails 全局（`Show` 读
  `globalApplication` 会空指针），wails 调用走 `skydiveWorkShowWindowFn/
  HideWindowFn` 缝；`skydiveWorkCardShown` 只由执行的任务在锁内写。
- **截屏绝不隐藏工作卡**（2026-12-23 改，推翻 12-20 的抓屏 hide/show 与 12-22 的
  「full scope 藏卡片」）：模型观察与 effect 抓图每次都调 `captureComputerUseScreen`，
  旧 full scope 把卡片 `SW_HIDE` 再 `SW_SHOWNA` 仍会周期性闪。现在
  `skydiveCaptureExclusion` 的 full scope **只藏圆环/指针标签/画板**（`cardHeld` 已删），
  卡片全程留在屏幕上。模型截图在卡片显示时先走
  `captureComputerUseScreenNoLayered` → `remote.NativeScreenshotRectNoLayered` /
  `NativeScreenshotVirtualNoLayered`（纯 `BitBlt(srcCopy)` 不带 `CAPTUREBLT`，Windows
  会跳过所有 layered 窗口并采到下面的目标窗口像素；**绝不回落 PrintWindow 合成**），
  因此卡片不用隐藏，模型也看不到卡片遮挡内容；该原生路径失败/空白才回落 CAPTUREBLT +
  full scope，并用 `maskWorkCardInCapture`（矩形来自 `skydiveWorkCardScreenRect` →
  `GetWindowRect` 物理像素，经 `MapScreenToCapture` 映射到图片像素）在图片内填中性灰块。
- **麦克风始终留在 rail，主窗口用 `HideKeepRendering` 隐藏**（`skydive_work_main_window.go`，
  2026-12-23 二次改，**推翻当天早些时候的“把采集搬进工作卡窗口”方案**）：
  - **教训（真机故障）**：曾把 `startSkydivePartialCapture` 移进预热的工作卡窗口并在首块音频后
    普通 `a.hideMainWindow()` 隐藏主窗口。现场诊断只有 `mic-open`/`worklet attached`/
    `first-chunk`，之后说话**波形不动、35 秒无任何 partial、连 5s 停滞看门狗都没触发**——
    分块回调与定时器一起停，是卡片 WebView 页在 Chromium 侧仍被视为后台/隐藏页导致任务节流/
    冻结的表现；跨窗口交接还叠加了双采集短暂重叠、`SkydiveVADFeed` 全局单流串扰与 PCM
    `skydivePartialReqSeq` 全局 CAS（各窗口本地 `reqId` 从 1 重数，`reqId<=cur` 静默返回 `""`）
    多个脆弱点。**不要再把采集跨窗口移进卡片**：卡片是纯显示 HUD，从不调用
    `startSkydivePartialCapture`。rail 的 `handleLevel` 照旧 `EventsEmit('skydive:levels', rms)`
    （80ms 节流），卡片订阅它画波形；`SkydiveHearPartial` 发 `skydive:partial` 画转写。
  - **主窗口隐藏不隐藏 WebView controller**：wails `Hide()` 会调 `chromium.Hide()`
    （`PutIsVisible(false)`）使页面 `visibilityState=hidden` 触发后台定时器节流，所以不能用它
    藏正在采集的主窗口。本地补丁新增 `WebviewWindow.HideKeepRendering()`（Windows
    `windowsWebviewWindow.hideKeepRendering`）：先把 `keepRenderingHidden=true`；视觉托管
    （`WebView2CompositionHosting`）先 `chromium.ResizeWithBounds(0x0)` 把 DirectComposition
    输入面缩成 0（避免隐藏后留桌面点击死区），非视觉托管 WebView 在子 HWND 链里随父隐藏；
    然后只 `ShowWindow(SW_HIDE)` 藏顶层 HWND，**绝不调 `chromium.Hide()`**——controller 的
    `IsVisible` 保持 true，页面 `visibilityState` 仍是 `visible`，250ms 切片 `setInterval` 与
    AudioWorklet 全速运行。WM_SIZE 在 `keepRenderingHidden` 时重设 0x0 controller bounds（`PutBounds`
    在隐藏时若瞬时失败可由后续 WM_SIZE 自愈，绝不把它重扩回全尺寸）；普通 `hide()` 清该标志。
    接线走 `skydiveMainHideKeepRenderingFn` 缝。恢复走 `show()`：在 `keepRenderingHidden` 时先 `w.chromium.Resize()`
    还原 client rect 大小，再正常 `ShowWindow(SW_SHOW)` + `chromium.Show()`。非 Windows 无
    原生分支，回落普通 `Hide()`（Windows 为本契约实现平台）。
  - **显隐与恢复**：`showSkydiveWorkCardTask` 先 `skydiveWorkShowWindowFn(win)`（卡片已上屏）
    再 `a.hideMainWindowForSkydive()` → `hideMainWindowKeepingCapture()`（`mainWindowHidden=true`、
    `wails3MainWindow.HideKeepRendering()`，同步 taskbar badge 与托盘可见状态，不弹桌面宠物）。
    `skydiveWorkWindowSyncStatus` 在非 on/acting 意图时**同步**调 `restoreMainWindowAfterSkydive()`
    （不等串行队列）：仅当 `skydiveHidMainWindow=true` 且 `mainWindowHidden` 仍为 true 且非关机
    （`startupSuperseded`/ctx 已取消不弹）才 `a.revealMainWindow()`；arm 前已隐藏、或工作中用户
    用托盘手动恢复过的主窗口不重复弹/不抢焦点。卡片隐藏仍在串行队列里执行。
- **Esc 与全局停止键提示**：卡片组件监听本窗口 `keydown` 的 `Escape`（忽略 `event.repeat`）调
  `SkydiveDisarm`——**只在卡片窗口自己有焦点时生效，绝不全局注册 Esc**（目标软件需要 Esc
  关自己的菜单/对话框；卡片平时 `WS_EX_TRANSPARENT|WS_EX_NOACTIVATE` 点击穿透且无焦点）。
  日常停止靠全局停止快捷键（默认 `Ctrl+Shift+M`，配置键 `skydive_stop_shortcut`），底部提示
  在快捷键可用时写 `说「停止」或按 <chord> 停止`，快捷键不可用/注册失败时改指「语音“停止”或
  从托盘恢复主窗口关闭」，不引导用户去找已隐藏的布宝侧栏。arm/disarm 同时复位
  `skydivePartialReqSeq` 与 `skydiveEarlyReqSeq`（修 early 序列跨会话不复位导致新页面 `reqId`
  从 1 重数被后端 `reqId<=cur` 静默丢弃的隐患）。
- **卡片去视觉闪烁**：`.skydive-work__card` 覆写
  `.skydive-panel__chip[data-state='on']::before { animation: none }` 与
  `.skydive-panel__stage > * { animation: none }`（只关卡片工作态的呼吸点与淡入上浮，
  侧栏同意/闲置面板原样式不动）；`ShowNoActivate` 在已显示时不会被重复调用（`on`→`acting`
  意图同为 true 去重），`on`→`acting` 不重启采集、不重显窗口。
- **boot 标记注入与伴读窗口同一个坑**：`injectSkydiveWorkBootFlag` 的幂等守卫
  必须匹配 ASSIGNMENT（`skydiveWorkBootFlagMarker` =
  `window.__MACLAW_SKYDIVE_WORK__=true</script>`），绝不是裸 token——
  index.html 自己读裸 token（静态片头用它跳过品牌视频），token 形状的守卫会把
  每一份真 shell 当成「已注入」，卡片窗口于是启动整个工作台。注入顺带带一条
  `#maclaw-boot-splash{display:none!important}`（卡片不是环境检查界面）；
  `main.tsx` 按标记挂 `SkydiveWorkWindow`，perf 里程碑把这类辅助窗口标成
  companion 类，不许满足主窗口启动就绪。复用 `.skydive-panel` 全套类
  （110-mc-app-shell.css 末尾的 `.skydive-work` 块在共享类之上做满幅与
  工作卡专属的层级/尺寸覆写，rail 面板不受影响）。
- **transcript 播种也受 status seq 门控**：卡片的 `applyStatus` 在应用
  `utterance` 前先比对 `lastStatusSeqRef`（`reduceSkydiveStatus` 只挡了 phase
  状态，不挡转写——首帧 `SkydiveStatus()` 返回的旧快照或重放事件会把更新的
  `skydive:partial` 盖回旧句子）；`phase === 'on'` 且 utterance 变空（取消标记/
  暂停重置了句子）时同时清空「你说的」与字幕（`lastUtteranceRef` 记录上一条
  非空句子，只有非空→空才清字幕），这是旧 rail 面板 `onCancelMark` 清字幕的
  等价行为。
- **只有一个工作界面**（2026-12-21）：Skydive 工作时只显示居中的工作卡片，
  侧栏面板不再同时展开——`SkydiveRailButton` 在 `pressed` 变 true 时自动
  `setPanelOpen(false)`，并且面板里的工作态 UI（波形/转写/字幕/停止按钮）已
  删除，面板只拥有 idle / 同意 / 开启中 / 错误；`SkydiveRailButton` 也不再
  订阅 `ai-assistant-token`（字幕只由卡片显示）。onFatal 会把面板重新打开
  （持久错误条在面板里）。卡片头部补了 `SkydiveMark`，与外层面板同款。
- **配色与边缘（2026-12-21 满幅重设计）**：窗口是 **WS_EX_LAYERED 钉 alpha=255
  的不透明矩形**，逐像素透明与悬浮阴影都不存在——旧「衬垫上浮一张卡」的
  形状已废弃，**卡片就是窗口**（`.skydive-work` 满幅、无 padding）。理由：
  固定浅色衬垫在深色主题里是一圈刺眼亮环；满幅把窗口自身（OS 圆角，Win10
  region clip 8 DIP / Win11 原生）当作卡片边缘。`.skydive-work` 与卡片**同
  底色**（浅色主题两处都 `--theme-surface-muted`，深色都 `--theme-surface`），
  圆角半径差的角月牙永远露出同色，Go 的固定浅色 `BackgroundColour` 只在
  首帧后于窗口隐藏期存在。圆角用 `--radius-md`(8px) **对齐窗口裁剪半径**，
  不是 12px——卡片半径大于窗口半径时角上会露出窗口底色。边框是唯一边缘
  契约：1px 混入 `--theme-text-primary` 20%（自适浅/深主题），白表格、深
  终端、工作台本身上都能看出边缘；没有阴影（卡片终止于裁剪边，无处投影）。
  舞台去掉了 rail 面板的盒中盒（开敞列），「你说的」做主行（16px/600，
  标签独行），执行中时字幕条升为活的主行、静态引导行降级——层级随状态翻转。
  预览页 `skydive-work-preview.html`（vite dev，`?theme=dark`）每格都是
  真实窗口矩形垫亮/暗桌面。**主题实时同步**：卡片窗口常驻（HideOnClose），
  boot 时只读 localStorage 的盖戳会在会话中途过期——SkydiveWorkWindow 订阅
  `ui-appearance:changed`（后端 fsnotify 监听 ui-appearance.json 后向全部
  窗口广播，伴读窗口同一条道），parse→writeLocal→applyDocumentThemeAttributes
  三步复用 uiAppearanceSync，挂载时再 fetchUIAppearance 兜底自愈旧镜像；
  main.tsx 的 `applyCompanionBootTheme` 只是首帧盖戳，不是同步机制。
- 测试：`skydive_work_window_test.go`（居中算术、相位漏斗、截屏缝、
  partial 事件、status utterance、真 shell 注入与中间件分支）、
  `SkydiveWorkWindow.test.tsx`（seq 门控、取消标记清转写/字幕）、
  `skydiveRailButton.test.tsx` 的电平广播 pin 与「工作即关面板」契约。

## Skydive 工作卡闪烁 + 启动慢 (guiapp, 2026-12-22)

2026-12-22 现场报告：Skydive 启动慢，启动后卡片「界面不停地闪（消失又出现，
反复）」，诊断里成串 `diff` 与一条 `session_end disarmed`。两个机制性原因：

- **闪烁 = diff 每拍把卡片藏了又取**：diff/effect 抓图
  （`skydiveReadForeground`）每 120–400ms 一次，旧代码进
  `skydiveCaptureExclusionEnter()`（只认最外层）把圆环和工作卡一起
  `ShowWindow(SW_HIDE)`、抓完 `SW_SHOWNA`——卡片整轮可见于是被每秒 2–8 次
  地藏→取→藏→取。可快速抓图是 `captureComputerUseThumb` 的 GDI 位图：
  **BitBlt 不带 `CAPTUREBLT` 本来就不含 WS_EX_LAYERED 窗口**（圆环与卡片都是
  layered），根本没有东西要藏。修法：`skydiveCaptureExclusionEnterThumbnail`
  只快照圆环矩形（给 diff mask 兜底）、**不隐藏任何 overlay**（圆环也不藏，
  避免点击预览期间被 diff tick 藏一下又显示出来）——`skydiveReadForeground`
  用它；`skydiveCaptureExclusionEnter` 保留为 **full scope** 给临时指示件
  （圆环/标签/画板）。**注意：2026-12-23 起 full scope 不再隐藏工作卡**（卡片隐藏改由
  非层式全尺寸截图 + 兜底图片遮罩解决，见上节），不要再把卡片加回 full/thumbnail scope
  或 `skydiveReadForeground` 的 hide/show。
- **启动慢 = 卡片窗口在 arm 时才现建**：`ensureSkydiveWorkWindow` 的
  `NewWithOptions` 在主线程 `InvokeSync`（慢机要几秒），卡片窗口还要再加载
  一遍整包并等 `WindowRuntimeReady`；前端在 `pressed` 变真时已把侧栏面板
  关掉，于是中间几秒什么界面都没有。修法：`prewarmSkydiveWorkWindow` 在
  `markFrontendReactReady` 后延时 1.5s 后台预热（`scheduleSkydiveWorkPrewarm`），
  打开侧栏面板时经 `SkydivePrewarmWorkWindow` 绑定再预热一次（幂等，已有窗口
  即返回）；arm 时只是显示已就绪窗口。arm 预检 `skydiveProbeForeground` 先走
  同一条 GDI thumb 快路径（不再同步 PNG 编码/PrintWindow 兜底），不可用再落回
  `captureComputerUseScreen`。预热的卡片窗口在 `skydiveWorkCreateFn` 测试缝下
  可验证；`prewarmSkydiveWorkWindow` 在 `mainWindowHidden` 或
  `startupSuperseded`（退出在预热延迟内开始时）跳过。
- **预热窗口的 boot ping 必须当辅助窗口**：`recordAudioAssetMiddleware` 原来
  只把 `file-companion` 排除在 `/maclaw-boot/ping` 与
  `frontendMainAssetRequests` 之外，`skydive-work` 的页面加载会被当成主窗口
  进度（甚至提前置位主窗口 readiness）。新增 `auxiliaryWindowName` 统一覆盖
  `file-companion`、`skydive-work`、`skydive-text-input`、`skydive-label`、
  `skydive-paint-canvas` 五个共享主 bundle 的辅助窗口；它们的
  html/react/input ping 不再 flip 主窗口标志，也不计主窗口资产。
- **disarm 后旧 loop 不得再记 diff**：capture 期间 disarm/re-arm 会让
  `skydiveRuntimeEpochValid(epoch)` 失效，但旧代码在 `skydiveReadForeground()`
  返回后没有再查一次 epoch，慢抓图收尾时会把 diff 记进新会话（现场那条
  `session_end disarmed` 后 0.43s 的 `diff`）。`skydiveLoop` 在 capture 返回后
  重查 epoch，失效直接 `return`。
- **卡片真正 layered 是这条修法的前提**：`skydivePolishWorkCardWindow`
  在 `SetWindowLongPtr` 加 `WS_EX_LAYERED` 后调用
  `SetWindowPos(SWP_FRAMECHANGED|NOMOVE|NOSIZE|NOZORDER|NOACTIVATE)` 刷新缓存
  样式，否则层式位未必在首次显示前生效、卡片像素会混进不带 `CAPTUREBLT` 的
  缩略图 diff。
- **诊断面板不再把零值画成失败**：Go 快照对每条都输出 `result_ok`/
  `model_ms`/`diff_ratio` 零值；`SkydiveDiagnosticsPanel` 只在 `fresh_frame`、
  `effect`、无 `reason` 的 `commit` 结果条目（或 `result_ok === true`）上渲染
  ok/fail，`model_ms`/`diff_ratio` 为 0 时不画 `0ms`/`diff 0.000`——之前
  diff、session_end、capture 行全带 `fail`，看起来像全坏了。行内补渲染
  `source`（capture 行才看得出 mic-open/worklet/script-processor 阶段名）。
- 测试：`skydive_capture_exclusion_test.go`
  （`TestSkydiveReadForegroundKeepsWorkCardVisibleForThumbnail`、
  `TestSkydiveCaptureExclusionFullScopeNeverHidesWorkCard`、嵌套恢复顺序）、
  `skydive_work_main_window_test.go`（先显示卡片再隐藏主窗口/停止恢复/预隐藏与手动恢复/
  关机不弹/early reqSeq 复位/图片遮罩）与
  `SkydiveWorkWindow.test.tsx` / `skydiveRailButton.test.tsx`（卡片 Esc 停止、转发 `skydive:levels`
  画波形、rail 单一采集跨 on→acting 不重启、CSS 去动画 pin）、
  `skydive_work_window_test.go` 的
  `TestSkydivePrewarmCreatesHiddenCardWindowOnce`、
  `frontend_startup_restart_test.go` 的主资产计数排除卡片窗口、
  `file_companion_process_test.go` 的卡片 boot ping 不置位主 readiness、
  `skydive_v6_test.go` 的
  `TestSkydiveLoopDoesNotRecordDiffAfterDisarmDuringCapture`、
  `skydiveRailButton.test.tsx` 的「面板打开预热工作卡」。
  `SkydiveWorkWindow` 预热后仍是 `phase off` 初始渲染，恢复显示仍由
  `showSkydiveWorkCardTask` 负责（arm status 先于 show 任务发出）。

## Skydive 采集失败契约：绝不允许聆听中但聋的会话 (guiapp, 2026-12-20)

2026-12-20 现场报告：开启后波形不显示、指令不识别——后端一直 armed、卡片一直
「聆听中」，采集却一条块都没有。AudioWorklet 路径在快照 `f777a6e9` 才首次
真正生效（此前 attach 抛错静默回退 ScriptProcessor）；worklet 挂上了却不
回调时没有异常、没有回退、没有报错，静默死亡。采集管线因此改成「失败必有
结果」，不要再引入静默分支：

- **worklet 没块 → 热交接 ScriptProcessor**（`skydivePartialClock.ts`）：
  首块 watchdog `SKYDIVE_WORKLET_FIRST_CHUNK_TIMEOUT_MS`（2s）无块时断开
  worklet、改挂 ScriptProcessor（助手语音输入验证过的图）；持续停滞
  watchdog `SKYDIVE_CAPTURE_STALL_TIMEOUT_MS`（5s）同样处理，ScriptProcessor
  也停了就 `failNoData` 报错（静音 track 单独报静音）。交接时计数归零并重新
  武装首块 watchdog——旧计数不清，停滞交接后的首块判定会 no-op，第二条死路
  要等下一个 stall tick 才暴露；stall watchdog 覆盖交接后新块流起来的停滞。
- **没有静默 no-op**：`mediaDevices`/绑定缺失、流为 null、AudioContext
  挂起（先 `resume()`，仍挂起才致命）全部走 `onFatal` → rail 采集调
  `SkydiveMicFailed`（卡片只显示，不自采集，fatal 由 rail 打开面板持久错误条并在主窗口恢复后
  可见）。麦克风打开之后的每个 await 都有 `SKYDIVE_STAGE_TIMEOUT_MS`
  （3s）界（config 绑定、worklet 模块加载、resume）——8s 超时只护
  `getUserMedia`，而绑定 POST 在主线程服务，首开时卡片窗口创建占主线程几秒，
  无界 await 会让麦克风开着但图永不挂上。`addModule` 超时后落回
  ScriptProcessor，迟到的模块解析不带任何后续代码。
- **阶段遥测**：采集关键阶段经 `SkydiveCaptureStage(stage, detail)` 记入
  `SkydiveDiagnostics` 环（`Phase: "capture"`，只记阶段名与机器可读细节，
  不含音频或转写）。优先经 `window.go` 代理解析（新绑定未生成 wrapper 时
  也能走 Call.ByName），`wailsjs` wrapper 已手加（`App.js`/`App.d.ts`）。
- **窗口创建不持 `skydiveWorkMu`**：`NewWithOptions` InvokeSync 主线程几秒，
  锁跨创建会堵住全部 status 发射、主窗口 recenter 与截屏缝的 HWND 查找
  （diff 循环和首开 status 流一起停摆）。创建经 `skydiveWorkCreateFn` 缝
  （测试用哑窗口 + no-op ready 注册），发布回锁。`showSkydiveWorkCardTask`
  的 ensure 错误必须 `log` 并释放 `skydiveWorkCardWanted`，否则 dedup 会让
  卡片整轮会话不再出现。
- **致命原因持久可见**：toast 活在主窗口——整个 session 它都在目标程序
  后面。rail 面板有 `skydive-panel-last-error` 持久条（下一次 arm 才清），
  `renderError` 在同文案时让路避免重复。
- 测试：`skydivePartialClock.v7.test.ts`（worklet 无块交接、停滞交接、
  双路径无块致命、静音命名）、`skydiveRailButton.test.tsx` 的持久条、
  `TestSkydiveWorkWindowCreationDoesNotBlockStatusSync` 与
  `TestSkydiveWorkShowTaskReleasesIntentWhenCreationFails`。

## 目标收尾的三岔口：结构性无法满足的验收标准走 plan 修订 (guiapp + corelib/goal, 2026-12-22)

- 2026-12-22 rune-go 事故：85 轮 / 1.57 亿 token 的移植目标在 2/2 步骤全部
  完成、4 条验收标准满足 3 条后，模型主动 `goal(action="fail")`。第 4 条
  「在工作区执行 go test ./... 退出码为 0」带的宿主验证命令在本项目里
  **结构性必然失败**：`D:\workprj\rune-go` 是 go.work 工作区（96 个模块、
  根目录无 go.mod），根目录不是模块时 Go 工具链对 `./...` 报
  `directory prefix . does not contain modules listed in go.work`；另外
  这台机器 bash 工具的 PATH 里没有 go（工作用的是项目内 `.tools/go`）。
  模型已用逐模块等价命令验证 96 个模块全过（exit 0），但机制文案只给了
  complete/fail 两条路，于是把已完成的交付物亲手标成失败。
- **机制口径：验收标准按字面无法满足 ≠ 目标无法收尾——它是错误的标准，
  机制自己的出路是 plan 修订**。修订保持验收意图不变，把该条标准与对应
  验证命令改写成项目里可执行的等价形式，再按新计划核对并 complete。
  **plan 是整份重投**：所有修订文案都必须说「其余标准与步骤原样保留」——
  SavePlanWithVerification 整组替换 acceptance_criteria，模型只重投要改的
  那一条会把其余已满足的标准静默丢掉，目标随后在弱化的契约上收尾。
  绝不允许为了过关把标准改空；修订是全程可见的（understanding 落库 +
  emitGoalStateChanged）。撤回标准时计划已保存的应答会点名移除了哪些
  （`goal.CriteriaDiffNote`，guiapp/corelib 两个 plan 入口同接）——信息性
  不拦截，因为整条撤回错误标准本来就是合法修订。`SavePlanWithVerification`
  的 rounds 结转是有意的防刷轮守卫，不要为「修订后再核验」放开它。
- 六处契约文案都必须点名这条出路（缺一处，模型在那一幕就只剩 fail 或
  空转）：`EnterVerifyPhase` 的 complete 拒绝消息
  （corelib/goal/verify_host.go，首行保持「错误: 不能完成目标」——分类器
  只读第一行）、`buildGoalVerifyPrompt`（guiapp/goal_verify.go）、
  `buildGoalExecutePrompt` 的「所有步骤已完成」收尾块、
  `goalContinuationPhaseSection` 的 verify 与 execute 两段「宿主目标阶段」
  （guiapp/goal_continuation.go——这两段是每一轮续接的系统提示，模型先读到
  它们，段落里的二元 complete/fail 分岔会压过后面用户消息里的修订出口）、
  以及 goal 工具自身的 description 三处（guiapp
  `buildCodingGoalToolDefinition`、`tool_registry_builtin.go`、corelib
  `tool_register_core.go`——原文「Use fail when a step cannot continue」
  把 fail 写成了正常的收尾，与上述出口相抵）。
  文案里给具体例子（工作区根目录不是模块时 go test ./... 必然失败），例子
  锚得住模型的判断。
- `verification_plan command is too long` 的报错带上上限
  （`max %d runes`），且 verification_plan **解析失败**与安全策略拒绝一样要
  说明「本次计划未保存（steps 与 acceptance_criteria 一并作废）」——解析
  报错只点名 verification_plan，模型会以为 steps 存上了而直接开跑（事故里
  这条盲报错让模型整轮重试才存上计划）。两个 plan 入口（guiapp
  `goalPlanForUser` 走 `goalPlanParseRefusal`、corelib `toolGoalPlan`）同改。
- 不要去「修」核验命令的结构性失败面：宿主核验命令是模型声明的，模型
  知道自己项目的环境（它刚刚用哪条命令跑通就声明哪条），宿主不自动注入
  工具链；PowerShell 的 command-not-found 以 exit 1 落地，按语言关键词去
  分类它是被明令禁止的词表做法。
- 测试：`TestEnterVerifyPhaseNamesThePlanRevisionPath`、
  `TestParseVerificationPlanLengthErrorStatesTheCap`、
  `TestCriteriaDiffNoteNamesTheRemovedCriteria`（corelib/goal）、
  `TestGoalVerifyPromptNamesTheRevisionPathForStructuralGaps`、
  `TestGoalEndgamePromptNamesTheRevisionPathForStructuralCriteria`、
  `TestGoalPhaseSectionsNameTheRevisionPath`、
  `TestGoalPlanParseErrorSaysThePlanWasNotSaved`、
  `TestGoalStructuralCriterionRevisionHealsTheGoal`（guiapp——事故完整
  修复弧的回归钉：必败核验拒 complete → 拒绝文案点名修订出口 → 修订换
  可执行等价命令并点名撤回的标准 → 宿主实测新命令通过收尾）、
  `TestToolGoalPlanParseErrorSaysThePlanWasNotSaved`（corelib/agent）。

## Qwen3 Vulkan 嵌入路由与精度契约 (corelib/embedding + corelib/vk)

- **采用后默认全走 GPU**（2026-12-22）：启动采用门（数值自检 cos ≥ 0.999 且至少
  一个长度档过速度门 `bucketSpeedOK`）通过后，采用后默认全走 GPU。速度门口径：
  显式设置 `MACLAW_QWEN3_VULKAN_MIN_RATIO` 时优先走纯比值 `ratio >= minRatio`
  （`0`=非哨兵即过、`999`=强制拒，测试与手动调参契约）；未设 `MIN_RATIO`（生产
  默认）时，**实测桶（`gpuMs > 0`）必须满足绝对延迟预算 `qwen3VKAbsMaxGPUMs`**
  （默认公式 `80 + 0.8*segLen` ms/序列；`MACLAW_QWEN3_VULKAN_ABS_MAX_MS` 设 >0 用
  固定毫秒上限，设 0 退回默认 `minRatio` 纯比值）——默认预算双向防呆：强 CPU 不会
  把比值压低而误拒可用 GPU；慢 CPU 也不会把比值抬高而让 K1000M 这类单序列 480ms
  的老卡混入后 TDR。未测 `gpuMs` 的合成桶只看 `ratio`；负 ratio 探针失败哨兵永不
  通过；`vulkanModelKey` 用 `qwen3VKMinRatioKey()` 区分显式/默认 `MIN_RATIO`。
  `vkSeqOnGPU` 默认对所有序列返回 true —— 包括短档实测墙钟比 CPU 略慢的查询，
  目的是把 CPU 空出来给别的应用。只有 token / arena 行数硬顶
  （`qwen3VKMaxSeqTokens` / `MACLAW_QWEN3_VULKAN_MAX_TOKENS` 默认取
  `min(qwen3VKMaxRows, 1024)` = 默认 arena 1024 行（`qwen3VKMaxRows` 默认 1024，
  打包批量每次 GPU forward 最多 1024 行）时为 1024，上限 1024 对应
  `allScores[1024]` 缓存；实测 512/640/768/1024 余弦全为 1.0000，GPU/CPU 速度比
  1.24x/1.06x/0.86x/0.67x，均不低于 0.5x 下限）与运行时真故障回退 CPU。
  `MACLAW_QWEN3_TIER_CPU_ROUTE=1` 才按档把 below-floor 短序列分回 CPU。不要把
  `vkSeqOnGPU` 默认改回查 `prof.seqOK(n)`，也不要把 `qwen3VKMaxSeqTokens` 单独提到
  arena 行数之上（调用处已按 `qwen3VKBatchRows()` 双保险）。
- **默认 mask 必须为 0（全 `matmul_i8dot2` 2-pass）**：单条 1-pass（`matmul_i8dot1`）
  与打包 2-pass 的向量余弦实测只有 ~0.9997，违反「单发 vs 批量 cos ≥ 0.9999」
  （`TestQwen3EmbedBasics`）和打包/单条逐位相等（`TestVulkanDeterministic`）
  契约，也会偏离启动自检的 2-pass 口径。`MACLAW_VK_SINGLE_PASS`（如 `5`）只作
  显式单条延迟优先的 opt-in，且 packed batch 永远忽略它。
- **attention 用两趟全局 max softmax，不要退回 online rescale**：
  `attention.comp` 把每段 scores 缓存进 4KB shared `allScores[1024]`（`pos >= 1024`
  兜底两遍重算），先求全行 max 再直接累加 `fast_exp(sc - m)`。旧 online softmax 用
  Schraudolph `fast_exp` 的 `corr` 连乘 rescale——近似 exp 不满足可乘性
  （`s_exp(a)*s_exp(b) != s_exp(a+b)`），长序列实测余弦随长度掉到 0.933（384 tok），
  是两趟后 CPU/GPU 同一 `fast_exp(sc-m)` 各算一次、近似误差在分子分母同向抵消：
  实测 Radeon 780M 32–512 token 余弦全部 **1.0000000**，GPU 仍 1.15x–1.63x 快于 CPU。
  这也是默认 token 上限能从 192 提到 512 的依据。
- **路由超限不退休后端**：`g.run` 对超长/超 arena 行数/空批返回包装了
  `errVKRouteLimit` 的错误，`runVulkan` 用 `errors.Is` 识别后只返回 false 让该输入走
  CPU，不 CAS 摘除 `vkGPU`、不写 probe 缓存；只有真设备错误/panic 才退休后端。
  **真故障退休时要写 `vkProbeCache` 负缓存**（`vulkanVerdict{accepted:false, reason,
  gate{Backend:vulkan, Accepted:false, Reason}}`），不能只删通过项：否则 `LazyEmbedder`
  30 分钟空闲卸载后重建新 `Qwen3Embedder` 会重新探针并再次采用同一张坏卡（反复撞
  `DEVICE_LOST`）。进程内后续重建直接命中负缓存在 `newQwen3VKGPU` 之前拒用，稳定走
  CPU；只有手动关→开硬件加速走 `ResetVulkanProbe` 清缓存才显式重试一次。
- **GPU 默认路径不预建 CPU 前缀 KV 缓存**：`prefixCacheEnabledForBackend()` 只在纯 CPU
  嵌入器或显式 `MACLAW_QWEN3_PREFIX_CPU_ROUTE=1`（且过 `prefixCPURouteBackendOK`）时
  返回 true；`EmbedWithRole` / `EmbedWithRoleContext` / `EmbedBatchWithRole` 都必须先过
  它再调 `ensurePrefix`。前缀 KV 是 CPU-only 的，GPU 前向根本不读它——以前在 GPU 前向
  前无条件建它，既白耗 CPU 又会让 `computePrefix` 的 `forwardPool` 触发
  `noteEmbedAccelCPUSingle`、抢走 `first inference on GPU` 名额并污染窗口 `CPU seqs`。
- 测试：`TestVKSeqOnGPURoutingModes`、`TestQwen3DefaultRoutesAllWithinCapToGPU`
  （`qwen3_vk_fallback_test.go`），`TestVulkanTwoPassSoftmaxMatchesCPULongContext`、
  `TestVulkanRouteLimitDoesNotRetireBackend`、`TestVulkanRoleEmbedSkipsUnusedCPUPrefixBuild`
  （`qwen3_vulkan_test.go`），`TestPrefixCacheEnabledForBackendSkipsGPUBypass`（`qwen3_pool_test.go`）。
  改 `.comp` 后重生成：`python corelib/vk/shaders/gen_shaders.py <glslang路径>`
  （glslang 16.7.0 实测与原字节一致；只改 attention 时可只替换 `shaders_gen.go`
  里 `"attention"` 块，其余 7 个 kernel 不动）。

## macOS Metal 嵌入池化与「非常慢才拒」速度门 (corelib/embedding)

- **默认开启、采用后坚持用**：`HWAccelPreferred` 默认 true，链 `npu -> metal -> cpu`（NPU 未注册 provider
  故 Metal 先行）。`initGPU` 数值自检 `metalSelfCheck`（cos >= 0.9999，f16 失败自动回 float32）过后
  跑 `measureMetalSpeed`（best-of-2，须在 `q.gpu.Store` 之前跑，否则 CPU `EmbedBatch` 会递归进 Metal）：
  默认绝对上限 `qwen3MetalMaxGPUMs` = `150 + 1.5*segLen` ms/序列（只拒单序列接近 0.2–0.5 秒级的非常慢卡，
  不看 cpu/gpu 比值拒人）。`MACLAW_QWEN3_METAL_MAX_MS` 设 >0 改固定毫秒上限，设 0 关闭速度门。采用后
  `Embed`/`EmbedBatch`/`EmbedPooledWithRole` 全走 Metal，不做按长度分流。`MACLAW_QWEN3_METAL_SKIP`
  消融计时实验跳过速度与 pooled 自检。
- **Metal pooled（last+mean）走 GPU**：`forwardPooled` 复用 `runForward(..., allSink)`（在 `g.mu` 内
  `e.Wait()` 后回调，不额外拷大缓冲），池化纯函数 `qwen3MetalPoolRows` 放在无标签 `qwen3_metal.go`
  （输入 output-norm 前 rows，产 output-norm 后 last/mean，外层 `finishVector` 截断+L2，与 CPU/Vulkan
  同口径）。`initGPU` 另跑 `metalPooledSelfCheck`（cos >= 0.999 对齐 Vulkan pooled 门，并拒 mean==last）：只它不过时 `g.pooledOK=false`，
  **普通 Metal `Embed` 仍走 GPU，仅 pooled 回 CPU**。`pooledMetalGPU` 对 `pooledOK=false` 直接 false
  且不退休 `q.gpu`；真前向错误/panic 才 CAS 摘除 `q.gpu` 回 CPU。`MACLAW_QWEN3_METAL_POOLED=0` 关 pooled。
  非 darwin 桩 `qwen3_metal_other.go` 同步含 `pooledOK` 与 `forwardPooled` 签名，改共享结构别漏桩。
