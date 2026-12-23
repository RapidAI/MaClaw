package guiapp

// Main is the sole desktop entry point. The companion is a secondary window
// in the same process and shares this bootstrap with the main window.

import (
	"context"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"time"

	goruntime "runtime"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	wruntime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// eventsCtxKey mirrors the value key the v2 runtime installs so the
// emitEvent guard (a.ctx.Value("events")) keeps working unchanged.
const eventsCtxKey = "events"

// withEventsCtx reproduces the v2 startup context: the emitEvent funnel
// checks ctx.Value("events") for non-nil before emitting.
func withEventsCtx(ctx context.Context) context.Context {
	return context.WithValue(ctx, eventsCtxKey, struct{}{})
}

// runMainWindowStartup is the visible-window startup body. ServiceStartup
// schedules it off the main goroutine so the WebView can paint the boot
// splash first. Tests replace it to prove that return does not wait for
// the body.
var runMainWindowStartup = func(a *App, ctx context.Context) {
	a.startup(ctx)
}

// ServiceStartup makes *App a wails3 service. A hidden or quit launch still
// runs its startup body here. A normal click schedules that body beside the
// event loop so the boot splash can paint first.
func (a *App) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	if a.mainWindowHidden.Load() {
		ctx = withEventsCtx(ctx)
		if a.darwinDocumentLatchOpen() {
			a.darwinLatchedStartup(ctx)
		} else {
			a.fileCompanionStartup(ctx)
		}
		a.markSecondInstanceReady()
		return nil
	}
	ctx = withEventsCtx(ctx)
	// `MaClaw.exe --quit` with nothing already running must exit before the
	// window is shown. That path stays on this goroutine; it returns as soon
	// as it sees the flag.
	if secondInstanceRequestsQuit(os.Args[1:]) {
		mainWindowStartOnce.Do(func() {
			runMainWindowStartup(a, ctx)
		})
		markMainWindowStarted()
		a.markSecondInstanceReady()
		return nil
	}
	// The native event loop, and therefore the WebView and the boot splash,
	// start only after ServiceStartup returns. Running startup here used to
	// hold that loop for the whole body. On a warm launch that body spent
	// ~8s inside ensureIMHandler loading the embedding model, and the
	// "环境准备中" splash did not appear until ~18s. The heavy body now runs
	// beside the loop and yields until the splash has painted.
	a.ctx = ctx
	a.splashPaintsDuringStartup.Store(true)
	scheduled := false
	mainWindowStartOnce.Do(func() {
		scheduled = true
		bootLog("scheduling main-window startup off the UI thread so the splash can paint")
		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					bootLog("main-window startup panic: %v\n%s", rec, debug.Stack())
				}
				markMainWindowStarted()
				a.markSecondInstanceReady()
			}()
			runMainWindowStartup(a, ctx)
		}()
	})
	if !scheduled && a.mainStarted() {
		// A previous call already finished the body. Release anything that
		// queued behind this one. An in-flight body closes the gate itself.
		a.markSecondInstanceReady()
	}
	return nil
}

// mainWindowCloseShouldHide reports whether a macOS main-window close (the
// native red traffic light) should run the title-bar hide flow. Wails also
// closes every window during application shutdown; a close observed after the
// app context is cancelled, or for a window that is already hidden, is not a
// user hide.
func mainWindowCloseShouldHide(a *App) bool {
	if a == nil || a.mainWindowHidden.Load() {
		return false
	}
	return a.ctx == nil || a.ctx.Err() == nil
}

// darwinDockReopenShouldRevealMain reports whether clicking the Dock icon
// should run the app's own reveal path. Wails' built-in reopen handler only
// looks at whether any window is visible (the desktop pet panel counts even
// while the workbench is hidden), and its Show() shortcut leaves
// mainWindowHidden stale; the next native close then skips its hide actions
// and tray state keeps treating the visible window as hidden. Follow the
// app's own state instead. A companion takeover keeps its contract: the
// companion hands the workbench back when it is dismissed, so a Dock click
// must not pop the workbench over the visible companion. A pending
// companion-only main window has no visible main yet and always promotes.
func darwinDockReopenShouldRevealMain(a *App) bool {
	if a == nil {
		return false
	}
	if a.mainWindowPending.Load() {
		return true
	}
	return a.mainWindowHidden.Load() && !a.companionHidMainWindow.Load()
}

// ServiceShutdown routes into the existing shutdown hook.
func (a *App) ServiceShutdown() {
	if a.ctx == nil {
		return
	}
	a.shutdown(a.ctx)
}

// Main is the application entry point (wails3 runtime).
func Main(v string) {
	if v != "" {
		version = v
	}
	args := os.Args
	if handleCLIInfo(args) {
		return
	}
	// `MaClaw mcp` is the stdio proxy for the inbound MCP server. It must
	// exit before the window, the log file, and the dictionary load.
	if isMCPStdioCommand(args) {
		os.Exit(runMCPStdioProxy(os.Stdin, os.Stdout))
	}
	// console-buffer attaches to a client console. It must return before
	// NewApp and ensureHiddenHostConsole, or AttachConsole fails.
	if isConsoleBufferCommand(args) {
		os.Exit(runConsoleBufferCommand(args))
	}
	// Preamble mirrors main.go's v2 Main line-for-line (the v2 path is gone;
	// keep them from drifting if anything is ever re-ported).
	isTUI := isTUISubcommand(args)

	// --- Log to file: ~/.maclaw/logs/maclaw.log ---
	corelib.SyncLogDetailEnabledFromDefaultConfig()
	initLogFile()
	if isTUI {
		setLogFallback(false, nil)
	}

	// --- Program log for programming tool output ---
	programLogger.Init()

	// The toast-identity worker patches the Start Menu shortcut's AUMID in a
	// child process so a neutered shell-link COM environment can only kill the
	// child. Must exit before NewApp, the dictionary prewarm and the window.
	if isToastIdentityWorkerCommand(args) {
		// COM STA is per-thread and the runtime may migrate the goroutine;
		// pin the thread before the ShellLink apartment is initialized.
		goruntime.LockOSThread()
		os.Exit(runToastIdentityWorker(args[2:]))
	}

	if isCompanionPaperHostArgv(args) {
		os.Exit(runCompanionPaperHost(args))
	}
	if goruntime.GOOS != "darwin" && companionPaperFromArgs(args) {
		os.Exit(0)
	}
	skill.MigrateSkillsDir()

	if isTUI {
		// TUI has no splash. The segmenter dictionary starts before the prompt.
		// LoadDict takes seconds.
		bm25.PrewarmDict()
		runTUIMode(nil)
		return
	}
	// The gse dictionary takes 2-3s to load and stays resident at ~192MiB.
	// The BM25 index needs it while the memory store is built, and that build
	// sits on the startup critical path: prepareHubClientSync -> IM handler ->
	// memory store -> index rebuild. Starting the load here — before the
	// window and the WebView2 pipeline come up — overlaps it with the boot
	// instead of paying for it after the splash frame. The dictionary, the
	// tokens and the index are unchanged; only the start time moves.
	//
	// A quit-only launch has nothing to index, so it must not pay for it.
	if len(args) > 1 && !secondInstanceRequestsQuit(args[1:]) {
		bm25.PrewarmDict()
	}
	app := NewApp()
	if len(args) > 1 {
		if args[1] == "remote-smoke" {
			os.Exit(runRemoteSmoke(app, args[2:]))
		}
		if args[1] == "generate-mobile-pwa-shell" {
			os.Exit(runMobilePWAShellGenerator(app, args[2:]))
		}
		if args[1] == "generate-android-pwa-shell" {
			os.Exit(runAndroidPWAShellGenerator(app, args[2:]))
		}
	}
	app.applyInitialLanguage()
	app.setPendingReferralHandoff(referralHandoffFromArgs(args))
	if launch := cloudWorkspaceShareFromArgs(args); launch.Token != "" {
		app.setPendingCloudWorkspaceShare(launch)
	}
	if gift := creditGiftFromArgs(args); gift.Code != "" {
		app.setPendingCreditGift(gift)
	}
	for _, arg := range args[1:] {
		if arg == "init" {
			app.IsInitMode = true
		}
		if arg == "autostart" {
			app.IsAutoStart = true
		}
	}
	app.platformStartup()
	cleanStaleLock()

	envCheckWidth, envCheckHeight := envCheckWindowSize()
	startMaximised := shouldMaximiseMainWindowForPrimaryScreen()

	// A cold companion launch keeps the main window hidden until requested.
	// GPU self-heal parity with v2 (main.go WebviewGpuIsDisabled): the paint
	// watchdog records a marker after a blank window; the next launch disables
	// WebView2 hardware acceleration. v3.1.0 exposes no Windows GPU toggle in
	// application.Options, so use the WebView2 loader's supported env var,
	// which create_core_webview2_environment reads at environment creation.
	// v2 parity (main.go): clear WebView2 caches when the embedded frontend
	// fingerprint changes — stale caches on upgraded installs white-screen.
	// Both windows share the brand-scoped WebView2 profile.
	webviewUserDataPath := defaultWebviewUserDataPath()
	clearWebviewAssetCacheIfNeeded(webviewUserDataPath)
	renderMode := resolveWebviewRenderMode(webviewUserDataPath)
	gpuDisabled := !renderMode.gpuActive
	// The paint watchdog may only blame GPU compositing when acceleration was
	// actually in use this launch (recordWebviewGPUFailure consults this flag),
	// so a remembered --disable-gpu / RDP launch never records another GPU
	// failure for an unrelated slow start.
	noteWebviewGPUActive(renderMode.gpuActive)
	// The opening title on the environment-check screen plays once with sound
	// before any click. WebView2's default autoplay policy drops that audio.
	// The Go loader clears WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS immediately
	// before it creates the environment, so every switch has to ride the COM
	// AdditionalBrowserArgs channel, which applies to every window in this
	// process. The file companion does not load this video.
	browserArgs := []string{
		"--autoplay-policy=no-user-gesture-required",
	}
	// The presentation mode comes from the GPU policy: it decides whether
	// WebView2 composites on the GPU, and whether the content may reach the
	// screen as a DirectComposition overlay plane (see webview_render_mode.go).
	browserArgs = append(browserArgs, renderMode.args...)
	// WebView2 merges --disable-features with its own built-in list and
	// the last switch on the command line wins, so the feature list has
	// to be the LAST switch handed over. HideCursorWhileTyping lets
	// Chromium hide the pointer while typing, and WebView2 152+ shipped
	// it with an unbalanced hide that leaves the pointer invisible over
	// the whole app while the app keeps working
	// (MicrosoftEdge/WebView2Feedback#5687). The wails3 window also
	// watches the pointer sprite and repairs an empty one, so this
	// switch is the belt to that pair of braces.
	browserArgs = append(browserArgs,
		"--disable-features=msSmartScreenProtection,HideCursorWhileTyping")
	visualHosting := useVisualHostingWails3()
	bootLog("wails3 renderMode=%s gpuDisabled=%v visualHosting=%v remote=%v", renderMode.name, gpuDisabled, visualHosting, perfSessionIsRemote())
	launch := classifyDesktopLaunch(args)
	companionLaunch := launch.Mode == desktopLaunchFileCompanion
	mainPending := companionLaunch || launch.StartHidden
	if launch.StartHidden {
		app.armDarwinDocumentLatch()
	}
	app.mainWindowHidden.Store(mainPending)
	app.mainWindowPending.Store(mainPending)
	winWidth, winHeight := envCheckWidth, envCheckHeight
	if companionLaunch {
		switch {
		case launch.Quit:
		case launch.Notice != "":
			app.seedFileCompanionNotice(launch.Notice)
		case launch.Library:
			app.seedFileCompanionLibrary()
		case launch.Place:
			app.seedFileCompanionPlace(launch.Paths)
		default:
			app.seedFileCompanionPaths(launch.Paths)
		}
		startMaximised = false
	}

	v3app := application.New(application.Options{
		Name: brand.Current().WindowTitle,
		// Visual hosting over RDP (official wails3 RDP fix); no-op off RDP.

		Services: []application.Service{
			application.NewService(app),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
			Middleware: func(next http.Handler) http.Handler {
				return fileCompanionAssetMiddleware(app, next)
			},
		},
		Windows: application.WindowsOptions{
			// Brand-scoped WebView2 profile — identical to the v2 layout
			// (%APPDATA%/<BinaryName.exe>), so a promoted install inherits
			// the user's existing profile instead of a fresh default.
			WebviewUserDataPath:   webviewUserDataPath,
			AdditionalBrowserArgs: browserArgs,
			// WebView2 152+ honours the Windows "hide pointer while typing"
			// option, and it shipped with an unbalanced hide: the pointer
			// can stay invisible over the whole app while the app keeps
			// working exactly as before
			// (MicrosoftEdge/WebView2Feedback#5687). The reader's own
			// fullscreen button is enough to trigger it. The feature buys a
			// desktop app nothing, so keep it off. The same switch also
			// rides the app level browserArgs above, which is the copy that
			// wins: WebView2 merges --disable-features with its own list
			// and the last switch on the command line is the one in force.
			DisabledFeatures: []string{"HideCursorWhileTyping"},
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceUniqueID(),
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				app.dispatchSecondInstanceLaunch(data.Args[1:], data.WorkingDir)
			},
		},
	})
	wruntime.SetApplication(v3app)
	runningWails3App = v3app

	// v2 EditMenu parity: without an application EditMenu, Ctrl+A in a
	// WebView2 input selects the whole page instead of the input text. The
	// Windows application menu is not rendered as a visible bar; it exists
	// for the editing accelerators (same effect as the v2 setupTray attach).
	editMenu := v3app.NewMenu()
	editMenu.AddRole(application.EditMenu)
	v3app.Menu.SetApplicationMenu(editMenu)

	winOpts := application.WebviewWindowOptions{
		Name:           "main",
		Title:          brand.Current().WindowTitle,
		Width:          winWidth,
		Height:         winHeight,
		Frameless:      true,
		Hidden:         mainPending,
		EnableFileDrop: true,
		// Voice capture (assistant voice input, the Skydive rail capture, IM
		// voice recording) runs from this page's getUserMedia. Without an
		// entry the backends fall back to their native prompts: on macOS that
		// is WebKit's own sheet — and WKWebView auto-denies the request
		// outright when the bundle lacks NSMicrophoneUsageDescription
		// (generated by build_maclinux.sh). Allow matches the consent copy
		// the Skydive panel shows before arming; the OS TCC prompt still
		// fires once on first use. On Windows this becomes an explicit
		// WebView2 SetPermission for the same kind.
		Permissions: map[application.PermissionType]application.Permission{
			application.PermissionMicrophone: application.PermissionAllow,
		},
		// Match the brand-stage boot splash (#070b14): the first native
		// frame, the static index.html splash, and the intro clip all read
		// as one continuous dark surface. The workbench paints its own
		// background once React mounts.
		BackgroundColour: application.RGBA{Red: 7, Green: 11, Blue: 20, Alpha: 255},
		Windows: application.WindowsWindow{
			// Windows 11 keeps native DWM rounding (see main.go v2 comment);
			// Windows 10 disables the decorations it cannot render.
			DisableFramelessWindowDecorations: !app.IsNativeRoundedCorners(),
			// Windows 10 has no DWM rounding at all, so the frameless window
			// clips itself (and the WebView2 widget chain) to a rounded-rect
			// region instead. Windows 11 stays on the native DWM corners.
			FramelessCornerRadius: framelessCornerRadiusForPlatform(),
			// THE fix for the RDP white screen: v3.1.0's app-level
			// UseVisualHosting option is a no-op (its env var has no consumer
			// in this version — verified against the vendored source). The
			// live switch is per-window composition hosting
			// (ICoreWebView2CompositionController + DirectComposition).
			WebView2CompositionHosting: visualHosting,
		},
	}
	applyPlatformWindowChrome(&winOpts)
	win := v3app.Window.NewWithOptions(winOpts)
	wruntime.SetMainWindow(win)
	setWails3MainWindow(win)
	registerMainWindowFileDrop(win, func(name string, data any) {
		v3app.Event.Emit(name, data)
	})
	// The skydive work card stays centered over the workbench while it is
	// on screen; these hooks re-center it when the main window moves or
	// resizes mid-session.
	skydiveWatchMainWindowForWorkCard(win)
	if mainPending {
		win.SetURL("/?maclaw-window=main-pending")
	}
	if goruntime.GOOS == "darwin" {
		// The native red traffic light hides through HideOnClose; run the same
		// hide action as the title-bar button so App state (hidden flag, pet,
		// taskbar/tray bookkeeping) stays in step.
		win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
			// Wails closes every window during shutdown; only a user close
			// should run the hide flow (and its desktop-pet handoff).
			if !mainWindowCloseShouldHide(app) {
				return
			}
			app.WindowHide()
		})
	}

	// Tray: start after the single-instance lock is accepted (wails3 tag
	// dispatches to the reused systray fork loop on Windows).
	bootLog("wails3 window %dx%d frameless=%v startMaximised=%v mode=%s", winWidth, winHeight, winOpts.Frameless, startMaximised, launch.Mode)
	setupTray3(app, args[1:])

	// --desktop-stage=<full-player-url> is the smoke-test entry for the pop-out
	// binding. The URL must come from the caller: unlike the original spike,
	// there is no meaningful local /h264.html to open without a hub handoff
	// token and viewer query.
	for _, arg := range args {
		if stageURL := strings.TrimPrefix(arg, "--desktop-stage="); stageURL != arg && stageURL != "" {
			go func(raw string) {
				time.Sleep(2 * time.Second) // let the main window settle first
				if err := app.OpenDesktopStageWindow(raw); err != nil {
					log.Printf("[desktop-stage] smoke open rejected: %v", err)
				}
			}(stageURL)
		}
	}

	// v2 OnDomReady equivalent.
	win.OnWindowEvent(events.Common.WindowRuntimeReady, func(event *application.WindowEvent) {
		go func() {
			if app.mainWindowHidden.Load() {
				return
			}
			app.domReady(app.ctx)
		}()
	})

	// A Finder launch stays hidden until its file batch commits: an empty
	// batch shows the main window, while a document batch opens the companion.
	if companionLaunch {
		if !launch.Quit {
			go func() { _ = app.ShowFileCompanion() }()
		}
	} else if !launch.StartHidden {
		if app.IsAutoStart {
			win.Hide()
		} else if startMaximised {
			win.Maximise()
		}
	}

	if goruntime.GOOS == "darwin" {
		v3app.Event.OnApplicationEvent(events.Common.ApplicationOpenedWithFile, func(event *application.ApplicationEvent) {
			if event != nil && event.Context() != nil {
				app.darwinOnFileOpen(event.Context().Filename())
			}
		})
		v3app.Event.OnApplicationEvent(events.Mac.ApplicationDidFinishLaunching, func(*application.ApplicationEvent) {
			app.darwinOnLaunchFileBatch(nil)
		})
		v3app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(event *application.ApplicationEvent) {
			if event == nil || event.Context() == nil {
				return
			}
			if darwinDockReopenShouldRevealMain(app) {
				go app.revealMainWindow()
			}
		})
	}

	log.Printf("[boot] wails3 event loop starting")
	v3app.Run()

	finishDesktopExit()
}

// secondInstanceLaunch is one queued handoff from a rejected second process.
type secondInstanceLaunch struct {
	args       []string
	workingDir string
}

// dispatchSecondInstanceLaunch queues a handoff until ServiceStartup has set
// a.ctx and the windows exist. Wails 3 starts the single-instance listener
// inside application.New, so a callback can arrive before either is ready;
// onSecondInstanceLaunch3 would then drop a main activation (nil ctx) or fail
// to create the companion window. Quit is exempt: requestAppQuit handles a nil
// context by terminating immediately, and an exit must not wait for startup.
func (a *App) dispatchSecondInstanceLaunch(args []string, workingDir string) {
	if a == nil {
		return
	}
	if secondInstanceRequestsQuit(args) {
		onSecondInstanceLaunch3(a, args, workingDir)
		return
	}
	a.secondInstanceMu.Lock()
	if !a.secondInstanceReady {
		a.secondInstanceQueue = append(a.secondInstanceQueue, secondInstanceLaunch{args: args, workingDir: workingDir})
		a.secondInstanceMu.Unlock()
		return
	}
	a.secondInstanceMu.Unlock()
	onSecondInstanceLaunch3(a, args, workingDir)
}

// markSecondInstanceReady replays queued launches in arrival order. The queue
// stays closed until it drains, so a handoff arriving mid-drain is appended
// rather than overtaking an older one.
func (a *App) markSecondInstanceReady() {
	if a == nil {
		return
	}
	for {
		a.secondInstanceMu.Lock()
		if len(a.secondInstanceQueue) == 0 {
			a.secondInstanceReady = true
			a.secondInstanceMu.Unlock()
			return
		}
		next := a.secondInstanceQueue[0]
		a.secondInstanceQueue = a.secondInstanceQueue[1:]
		a.secondInstanceMu.Unlock()
		log.Printf("[single-instance] replaying queued launch: %v", next.args)
		onSecondInstanceLaunch3(a, next.args, next.workingDir)
	}
}

// onSecondInstanceLaunch3 ports the v2 OnSecondInstanceLaunch body; args must
// already exclude the executable path (v3 SecondInstanceData.Args[0] is the
// second instance's own exe path).
func onSecondInstanceLaunch3(app *App, args []string, workingDir string) {
	if app == nil {
		return
	}
	// `MaClaw.exe --quit` (or `quit`) is a tray-independent way to end the
	// app: quit instead of activating the window.
	if secondInstanceRequestsQuit(args) {
		log.Printf("[exit-lifecycle] quit requested by command line")
		requestAppQuit(app.ctx)
		return
	}
	launch := classifyDesktopLaunchForOSInDir(append([]string{"maclaw"}, args...), goruntime.GOOS, workingDir)
	if launch.Mode == desktopLaunchFileCompanion {
		if launch.Notice != "" {
			app.presentCompanionPaperNotice(launch.Notice)
			return
		}
		if launch.Library {
			app.requestFileCompanionLibraryView()
			app.revealFileCompanionWindow()
			return
		}
		launchDir := workingDir
		if goruntime.GOOS == "darwin" {
			launchDir = ""
		}
		paths := make([]string, 0, len(launch.Paths))
		for _, path := range launch.Paths {
			if doc, ok := fileCompanionDocumentArg(path, launchDir); ok {
				paths = append(paths, doc)
			}
		}
		app.enqueueFileCompanionOpen(paths, launch.Place)
		app.revealFileCompanionWindow()
		if len(paths) == 0 {
			app.notifyFileCompanionShow()
		}
		return
	}
	shouldShowWindow := true
	for _, arg := range args {
		if arg == "init" {
			go app.CheckEnvironment(true)
		}
		if arg == "autostart" {
			shouldShowWindow = false
		}
	}
	if handoff := referralHandoffFromArgs(args); handoff.Handoff != "" {
		app.setPendingReferralHandoff(handoff)
	}
	if launch := cloudWorkspaceShareFromArgs(args); launch.Token != "" {
		app.setPendingCloudWorkspaceShare(launch)
	}
	if gift := creditGiftFromArgs(args); gift.Code != "" {
		app.setPendingCreditGift(gift)
	}
	if companionPaperFromArgs(args) {
		shouldShowWindow = false
	}
	if !shouldShowWindow || app.ctx == nil {
		return
	}
	go app.revealMainWindow()
}
