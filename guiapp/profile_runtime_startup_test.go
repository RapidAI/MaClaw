package guiapp

// 启动阶梯：DOM 就绪与 HTML 到位**两条路**，画像运行时的那三样都要起。
//
// `finishDomReady` 有一个提前返回（index.html 的 boot ping 还没到就
// return —— about:blank 先完成导航）。真正进 index.html 那次导航会再来一遍，
// **前提是 ping 那时已经到**；ping 迟到或干脆没到时，那条路上就再没有第二
// 次机会：那三样一次都没起过 —— 症状是静默的：
//
//   - shadow 对照记录永远不落盘 → 切 on 的核对面（§17.1 / §19.43 步骤 2）
//     永远是空的，读起来像「shadow 一次都没跑过」；
//   - 布宝开机画像卡不生成；
//   - 布宝的 watcher 不启动。

import (
	"os"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// preventLocalRelay keeps the local relay from really starting inside the
// test process: it writes into the test home and would race the TempDir
// cleanup (「directory is not empty」).
func preventLocalRelay(t *testing.T) {
	t.Helper()
	localRelayState.mu.Lock()
	wasStarted := localRelayState.started
	localRelayState.started = true
	localRelayState.mu.Unlock()
	t.Cleanup(func() {
		localRelayState.mu.Lock()
		localRelayState.started = wasStarted
		localRelayState.mu.Unlock()
	})
}

// 画像运行时那三样不许在 HTML 到位之前起：DOM 就绪那条路的提前返回要
// 原样保留（它等的是 about:blank 那次导航）。
func TestProfileRuntimeWaitsForTheHTML(t *testing.T) {
	calls := 0
	original := startProfileRuntimeSteps
	startProfileRuntimeSteps = func(a *App) { calls++ }
	t.Cleanup(func() { startProfileRuntimeSteps = original })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	preventLocalRelay(t)
	app.startupEnvironmentCheckOnce.Do(func() {})
	app.frontendEnvCheckDone.Store(true)

	app.frontendHTMLReady.Store(false)
	app.domReady(app.ctx)
	if calls != 0 {
		t.Fatalf("the post-HTML steps started before the HTML was ready: %d", calls)
	}
}

// HTML 到位那条路（boot ping 或绑定上报）必须把它们起起来 —— 原来只有
// DOM 就绪那条路起，而那条路会提前返回。
func TestProfileRuntimeStartsWhenTheHTMLBecomesReady(t *testing.T) {
	calls := 0
	original := startProfileRuntimeSteps
	startProfileRuntimeSteps = func(a *App) { calls++ }
	t.Cleanup(func() { startProfileRuntimeSteps = original })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startupEnvironmentCheckOnce.Do(func() {})
	app.frontendEnvCheckDone.Store(true)

	app.markFrontendHTMLReady()
	if calls != 1 {
		t.Fatalf("the html-ready path did not start the post-HTML steps: %d", calls)
	}
}

// 效果不是「起了一个空壳」：HTML 到位之后，shadow 对照记录真的落盘 ——
// 切 on 的核对面要靠它。
func TestProfileShadowRecordsLandWhenTheHTMLBecomesReady(t *testing.T) {
	user.SetShadowSink(nil)
	t.Cleanup(func() { user.SetShadowSink(nil) })
	original := startProfileRuntimeSteps
	startProfileRuntimeSteps = func(a *App) { a.startProfileShadowLog() }
	t.Cleanup(func() { startProfileRuntimeSteps = original })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startupEnvironmentCheckOnce.Do(func() {})
	app.frontendEnvCheckDone.Store(true)

	app.markFrontendHTMLReady()

	user.RecordShadow(user.ShadowEvent{
		Kind:    user.ShadowKindPromptProfile,
		Payload: "本该注入的画像",
	})
	if _, err := os.Stat(profileShadowLogPath(app)); err != nil {
		t.Fatalf("the shadow log was not written after the HTML became ready: %v", err)
	}
}

// DOM 就绪那条路照旧起它们（HTML 已经到位时的正常路径）：一处起、两处调。
func TestProfileRuntimeStillStartsOnTheDomReadyPath(t *testing.T) {
	calls := 0
	original := startProfileRuntimeSteps
	startProfileRuntimeSteps = func(a *App) { calls++ }
	t.Cleanup(func() { startProfileRuntimeSteps = original })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	preventLocalRelay(t)
	app.startupEnvironmentCheckOnce.Do(func() {})
	app.frontendEnvCheckDone.Store(true)
	app.frontendHTMLReady.Store(true)

	app.domReady(app.ctx)
	if calls != 1 {
		t.Fatalf("the dom-ready path did not start the post-HTML steps: %d", calls)
	}
}
