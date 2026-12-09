package guiapp

import (
	"log"
	"time"

	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

const dumpFrontendDOMJS = `(function(){
  try {
    var root = document.getElementById('root');
    var app = document.getElementById('App');
    var splash = document.getElementById('maclaw-boot-splash');
    var css = [];
    var ls = document.querySelectorAll('link[rel="stylesheet"]');
    for (var i = 0; i < ls.length; i++) {
      var n = -1;
      try { if (ls[i].sheet && ls[i].sheet.cssRules) n = ls[i].sheet.cssRules.length; } catch (e) {}
      css.push((ls[i].media||'') + ':' + n);
    }
    var text = ((root && root.innerText) || '').replace(/\s+/g, ' ').slice(0, 160);
    var q = 'stage=dom&root=' + (root ? root.childElementCount : -1) +
      '&rootH=' + (root ? root.offsetHeight : -1) +
      '&app=' + (app ? '1' : '0') +
      '&appH=' + (app ? app.offsetHeight : 0) +
      '&splash=' + (splash ? '1' : '0') +
      '&css=' + encodeURIComponent(css.join(',')) +
      '&go=' + ((window.go && window.go.main && window.go.main.App) ? '1' : '0') +
      '&rt=' + (typeof window.runtime) +
      '&wails=' + (typeof window.wails) +
      '&gok=' + encodeURIComponent(window.go ? Object.keys(window.go).join('.') : '') +
      '&err=' + encodeURIComponent(String(window.__MACLAW_LAST_ERROR || '')) +
      '&text=' + encodeURIComponent(text);
    fetch('/maclaw-boot/ping?' + q);
  } catch (e) {
    try { fetch('/maclaw-boot/ping?stage=dom&err=' + encodeURIComponent(String(e))); } catch (e2) {}
  }
})();`

const promotePastEnvCheckSplashJS = `(function(){
  try { if (window.go && window.go.guiapp && !window.go.main) window.go.main = window.go.guiapp; } catch (e) {}
  window.__MACLAW_ENV_CHECK_DONE = true;
  try { window.dispatchEvent(new Event('maclaw-env-check-done')); } catch (e) {}
  var ls = document.querySelectorAll('link[rel="stylesheet"]');
  for (var i = 0; i < ls.length; i++) { ls[i].media = 'all'; }
  function hide() {
    var splash = document.getElementById('maclaw-boot-splash');
    if (!splash) return true;
    if (document.getElementById('App')) { splash.remove(); return true; }
    return false;
  }
  if (hide()) return;
  var n = 0;
  var t = setInterval(function(){
    n++;
    if (hide() || n >= 80) clearInterval(t);
  }, 100);
})();`

// promotePastEnvCheckSplash leaves the compact HTML splash even if React missed
// the Wails env-check-done event (it often fires before App's useEffect subscribes).
func (a *App) promotePastEnvCheckSplash(reason string) {
	if a == nil || !a.frontendEnvCheckPromoted.CompareAndSwap(false, true) {
		return
	}
	bootLog("promote past env-check splash reason=%s reactReady=%v", reason, a.frontendReactReady.Load())
	if a.ctx == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			bootLog("promote past env-check splash panic %v", r)
		}
	}()
	runtime.WindowExecJS(a.ctx, promotePastEnvCheckSplashJS)
	if !a.mainWindowHidden.Load() {
		runtime.WindowShow(a.ctx)
	}
	go func() {
		time.Sleep(800 * time.Millisecond)
		// The environment-check window must stay at its compact startup size
		// until React swaps the splash for the workbench: completeWindowTransition
		// owns that resize and lands it in the same tick as the swap. Growing the
		// window here made the operator watch the small splash balloon into the
		// main geometry while the check was still running (the promote watchdog
		// also fires on its 8s timeout during long installs).
		// The diagnostics captures below still need the real main geometry.
		if !uiScreenshotsEnabled() {
			return
		}
		size := a.GetAdaptiveWindowSize()
		a.ResizeWindow(size["width"], size["height"])
		syncWebViewClientSize()
		bootLog("delayed ResizeWindow after wails bind %dx%d", size["width"], size["height"])
		time.Sleep(700 * time.Millisecond)
		runtime.WindowExecJS(a.ctx, dumpFrontendDOMJS)
		captureMainWindowPNG("t1.5s")
		syncWebViewClientSize()
		time.Sleep(2500 * time.Millisecond)
		runtime.WindowExecJS(a.ctx, dumpFrontendDOMJS)
		captureMainWindowPNG("t4s")
		syncWebViewClientSize()
	}()
}

func (a *App) watchEnvCheckPromote() {
	if a == nil {
		return
	}
	go func() {
		for i := 0; i < 40; i++ {
			time.Sleep(200 * time.Millisecond)
			if a.frontendEnvCheckPromoted.Load() {
				return
			}
			if a.frontendEnvCheckDone.Load() {
				a.promotePastEnvCheckSplash("watchdog-done")
				return
			}
		}
		bootLog("env-check promote watchdog timeout react=%v done=%v", a.frontendReactReady.Load(), a.frontendEnvCheckDone.Load())
		a.promotePastEnvCheckSplash("watchdog-timeout")
	}()
}

// frontendPaintRecoverDelay is how long a click launch leaves the new
// WebView alone. The event loop is already running, and creating the
// WebView2 environment commonly takes longer than the old 1.5s tick. That
// tick used to elapse while startup still held the UI thread, so the window
// did not exist yet. Acting at 1.5s now resizes and reloads a window whose
// splash document is still on its way.
var frontendPaintRecoverDelay = startupSplashYieldLimit

// stuckFrontendWatchTick / retry and escalation budget for a startup whose
// WebView never loads index.html at all.
//
// The ladder below used to be single-shot: it injected the compact splash and
// forced ONE navigation at ~4.5s, then returned for the rest of the process
// lifetime. On a slow machine (the reported case: an aging Windows 10 box)
// WebView2 can still be bringing its request pipeline up at that moment. The
// forced navigation is then swallowed, the injected splash stays on screen
// forever, and killing + reopening the app — the operator's workaround —
// loads instantly because the second launch rides warm caches.
//
// Keep watching instead. Asset-server progress is the discriminator: a slow
// but live load must never be re-navigated under itself, and a navigation
// that never reached the asset server at all leaves it completely silent.
var (
	stuckFrontendWatchTick     = time.Second
	stuckFrontendRetryGap      = 20 * time.Second
	stuckFrontendRestartGap    = 90 * time.Second
	stuckFrontendRestartMinAge = 45 * time.Second
	// Hard ceiling for a watchdog that never sees the document, independent of
	// asset progress. Each retry that reaches the asset server resets the
	// silence clock, so a pathological "index.html served, boot ping never
	// arrives" loop would otherwise retry forever.
	stuckFrontendHardRestartAge = 5 * time.Minute
)

// stuckFrontendRelaunchHook is the last-resort relaunch. Tests replace it.
var stuckFrontendRelaunchHook = func(a *App) bool {
	return relaunchAfterStuckFrontendStartup(a)
}

// recoverBlankWebViewHook is the blank-window probe. Tests replace it.
var recoverBlankWebViewHook = func(reason string) {
	recoverBlankWebView(reason)
}

// watchFrontendPaint recovers a blank about:blank WebView (no asset requests,
// no OnDomReady) by injecting the env-check splash and retrying navigation.
func (a *App) watchFrontendPaint() {
	if a == nil || a.mainWindowHidden.Load() {
		return
	}
	// Independent of the recovery ladder below, which returns as soon as the
	// document reports itself ready. A wedged GPU compositor can load every
	// asset and still never present a frame, so "ready but never painted" needs
	// its own observation point.
	a.watchFirstPaintForGPUFailure()
	go a.runFrontendPaintWatch()
}

func (a *App) splashDocumentArrived() bool {
	return a.frontendHTMLReady.Load() || firstPaintMark.Load() > 0 || a.startupSuperseded.Load()
}

func (a *App) runFrontendPaintWatch() {
	watchStarted := time.Now()
	bootLog("watchFrontendPaint goroutine start ctx_nil=%v", a.ctx == nil)
	if a.splashPaintsDuringStartup.Load() {
		deadline := time.Now().Add(frontendPaintRecoverDelay)
		for time.Now().Before(deadline) {
			if a.splashDocumentArrived() {
				bootLog("watchFrontendPaint: splash document is up, skipping blank recovery")
				return
			}
			pause := 20 * time.Millisecond
			if remain := time.Until(deadline); remain < pause {
				pause = remain
			}
			if pause <= 0 {
				break
			}
			time.Sleep(pause)
		}
		if a.splashDocumentArrived() {
			bootLog("watchFrontendPaint: splash document is up, skipping blank recovery")
			return
		}
		bootLog("watchFrontendPaint: splash document missing after %s", frontendPaintRecoverDelay)
	}
	recoverBlankWebViewHook("immediate")
	time.Sleep(1500 * time.Millisecond)
	bootLog("watch 1.5s tick navReady=%v htmlReady=%v", a.frontendDOMReady.Load(), a.frontendHTMLReady.Load())
	if a.frontendHTMLReady.Load() {
		return
	}
	log.Printf("[startup] WebView DOM not ready after 1.5s err=dom-timeout; injecting boot splash")
	recoverBlankWebViewHook("1.5s")
	w, h := envCheckWindowSize()
	bootLog("WindowShow/SetSize %dx%d", w, h)
	if a.mainWindowHidden.Load() {
		return
	}
	runtime.WindowShow(a.ctx)
	runtime.WindowSetSize(a.ctx, w+2, h+2)
	runtime.WindowSetSize(a.ctx, w, h)
	bootLog("WindowExecJS inject splash")
	runtime.WindowExecJS(a.ctx, frontendBootSplashInjectJS)
	time.Sleep(3 * time.Second)
	bootLog("watch 4.5s tick navReady=%v htmlReady=%v", a.frontendDOMReady.Load(), a.frontendHTMLReady.Load())
	if a.frontendHTMLReady.Load() {
		return
	}
	// Only a blank MAIN window that never requested a single asset matches the
	// WebView2 GPU-compositor failure mode. A slow machine requests assets and
	// then paints late; recording that as a GPU failure would disable
	// acceleration on exactly the hardware that benefits from it most. The
	// companion shares the asset server, so only its own requests (filtered by
	// the window-name header in the middleware) are excluded here.
	if served := frontendMainAssetRequests.Load(); served == 0 {
		recordWebviewGPUFailure(defaultWebviewUserDataPath(), "paint-watch-zero-asset-requests")
	} else {
		bootLog("paint watchdog: %d main-window asset requests served but no HTML-ready; not a GPU failure", served)
	}
	log.Printf("[startup] WebView still not ready err=dom-timeout; reloading asset host")
	runtime.WindowExecJS(a.ctx, frontendStartupNavigateJS)
	bootLog("forced location.replace http://wails.localhost/")
	// A click launch is the only mode with a user staring at this splash. For
	// every other mode the window is shown later and a slow document will
	// arrive on its own; keep the old give-up semantics there.
	if a.splashPaintsDuringStartup.Load() {
		a.watchStuckFrontendStartup(watchStarted)
	}
}

// frontendStartupNavigateJS re-enters the app document. Shared by the forced
// retry and the stuck-startup watchdog.
const frontendStartupNavigateJS = `window.location.replace('http://wails.localhost/');`

// frontendStartupReady is true once any renderer evidence exists. html-ready
// is the boot ping, first-paint is the bundle's perf report; either proves the
// document pipeline works, even when the other signal was lost.
func (a *App) frontendStartupReady() bool {
	return a != nil && (a.frontendHTMLReady.Load() || a.frontendReactReady.Load() || firstPaintMark.Load() > 0)
}

// frontendStartupRecoveryAction is the stuck-watchdog decision.
type frontendStartupRecoveryAction int

const (
	frontendStartupWait frontendStartupRecoveryAction = iota
	frontendStartupRetry
	frontendStartupRelaunch
)

// frontendStuckStartupAction decides what the watchdog does next.
//
// assetIdle is how long the main window's request pipeline has served nothing
// (the navigation never reached it, or it wedged); retryIdle is the spacing
// between our own forced navigations. A live-but-slow load keeps producing
// asset requests, so it stays in frontendStartupWait and is never restarted
// under itself. The hard age still escalates a startup that shows asset
// progress forever without ever reporting a document.
func frontendStuckStartupAction(elapsed, assetIdle, retryIdle time.Duration) frontendStartupRecoveryAction {
	silent := assetIdle >= stuckFrontendRestartGap
	tooOld := elapsed >= stuckFrontendHardRestartAge
	if elapsed >= stuckFrontendRestartMinAge && (silent || tooOld) {
		return frontendStartupRelaunch
	}
	if assetIdle >= stuckFrontendRetryGap && retryIdle >= stuckFrontendRetryGap {
		return frontendStartupRetry
	}
	return frontendStartupWait
}

// watchStuckFrontendStartup keeps retrying a startup whose splash document
// never arrived, instead of leaving the injected splash behind for the rest of
// the process lifetime.
//
// Recovery order: re-inject the splash + navigate again while the asset server
// is silent; once it has been silent through the restart budget, relaunch the
// process (guarded by a cooldown marker in frontend_startup_restart.go) — the
// operator's proven kill-and-reopen workaround. The relaunch waits for the
// data-directory migration/config load to finish so a wedged WebView cannot
// turn into an interrupted migration.
func (a *App) watchStuckFrontendStartup(watchStarted time.Time) {
	lastAssets := frontendMainAssetRequests.Load()
	lastProgress := time.Now()
	lastRetry := time.Now()
	restartAttempted := false
	for {
		time.Sleep(stuckFrontendWatchTick)
		if a.frontendStartupReady() || a.startupSuperseded.Load() || a.mainWindowHidden.Load() {
			return
		}
		served := frontendMainAssetRequests.Load()
		if served != lastAssets {
			lastAssets = served
			lastProgress = time.Now()
		}
		assetIdle := time.Since(lastProgress)
		retryIdle := time.Since(lastRetry)
		action := frontendStuckStartupAction(time.Since(watchStarted), assetIdle, retryIdle)
		if action == frontendStartupRelaunch && !restartAttempted && a.startupConfigReady.Load() {
			// The check above ran before this tick's bookkeeping; never quit a
			// frontend that reported ready in the same iteration.
			if a.frontendStartupReady() {
				return
			}
			restartAttempted = true
			bootLog("frontend startup stuck: no document after %s (asset idle %s, served=%d); relaunching app",
				time.Since(watchStarted).Round(time.Second), assetIdle.Round(time.Second), served)
			if stuckFrontendRelaunchHook(a) {
				return
			}
		}
		// A relaunch that is unavailable (cooldown marker, migration still
		// running, test process) falls through to navigation retries. Only a
		// config-ready process may be relaunched: an interrupted data-dir
		// migration is worse than a stuck splash the operator can close.
		if retryIdle < stuckFrontendRetryGap || assetIdle < stuckFrontendRetryGap {
			continue
		}
		bootLog("frontend startup: retry navigation after %s without asset progress (elapsed=%s served=%d)",
			assetIdle.Round(time.Second), time.Since(watchStarted).Round(time.Second), served)
		runtime.WindowExecJS(a.ctx, frontendBootSplashInjectJS)
		runtime.WindowExecJS(a.ctx, frontendStartupNavigateJS)
		lastRetry = time.Now()
	}
}

const frontendBootSplashInjectJS = `(function(){if(document.getElementById('maclaw-boot-splash'))return;try{document.body.style.margin='0';document.body.style.background='#f3f5f7';document.body.innerHTML='<div id="maclaw-boot-splash" style="position:fixed;inset:0;display:flex;align-items:center;justify-content:center;font-family:Segoe UI,sans-serif;background:#f3f5f7;color:#1c1c1e"><div style="width:min(400px,92%);padding:24px 28px;border-radius:28px;background:#fff;box-shadow:0 18px 48px rgba(15,23,42,.08);text-align:center"><h1 style="margin:8px 0 6px;font-size:1.4rem">正在准备环境</h1><p style="margin:0;color:#8e8e93;font-size:.86rem">正在准备运行环境，请稍候</p></div></div>';}catch(e){}})();`

// firstPaintGPUFailureGrace is how long a loaded document may go without
// presenting a frame before compositing is treated as broken.
//
// A healthy renderer reports first paint within a couple of seconds; the grace
// is deliberately far beyond that so a slow machine is never mistaken for a
// broken compositor. The cost of a false positive is only "software rendering
// from now on", which is what these machines used before GPU was enabled.
const firstPaintGPUFailureGrace = 20 * time.Second

// watchFirstPaintForGPUFailure records a GPU compositing failure when the page
// loads but never paints.
func (a *App) watchFirstPaintForGPUFailure() {
	if a == nil || !perfProbeEnabled() {
		// Without the renderer-side marks there is no signal to read; guessing
		// would disable acceleration for everyone.
		return
	}
	go func() {
		deadline := time.Now().Add(firstPaintGPUFailureGrace)
		for time.Now().Before(deadline) {
			if firstPaintMark.Load() > 0 {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		// Only a document that actually loaded assets is evidence of a paint
		// failure rather than an early navigation problem.
		if !a.frontendHTMLReady.Load() || frontendAssetRequests.Load() == 0 {
			bootLog("first-paint watchdog: no paint, but document never loaded (htmlReady=%v assets=%d); not blaming GPU",
				a.frontendHTMLReady.Load(), frontendAssetRequests.Load())
			return
		}
		bootLog("first-paint watchdog: no frame after %s despite htmlReady=true assets=%d; recording GPU failure",
			firstPaintGPUFailureGrace, frontendAssetRequests.Load())
		// 渲染端上报通道已实证（绑定修复后 firstPaintMark 正常置位），
		// GPU 自愈标记恢复 v2 全语义。
		recordWebviewGPUFailure(defaultWebviewUserDataPath(), "no-first-paint")
	}()
}
