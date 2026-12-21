package guiapp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// skydiveWatchArm stubs the observe and single-action model seams, arms
// the app and returns it. The model stub returns a fixed call.
func skydiveWatchArm(t *testing.T, call skydiveToolCall) *App {
	t.Helper()
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	skydiveAskModel = func(context.Context, *App, string, string, string, int, int) (skydiveToolCall, error) {
		return call, nil
	}
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	return app
}

func skydiveWatchSetUtterance(t *testing.T, app *App, text string) {
	t.Helper()
	if err := app.SkydiveFinishUtterance(text); err != nil {
		t.Fatal(err)
	}
}

func TestSkydiveWatchFillNoneBranch(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "none"})
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 || got[0] != "盯着下载进度" {
		t.Fatalf("watchItems=%v, want [盯着下载进度]", got)
	}
}

func TestSkydiveWatchFillDeduplicates(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "none"})
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 {
		t.Fatalf("watchItems=%v, want exactly one entry", got)
	}
}

func TestSkydiveWatchFillEmptyBatchReply(t *testing.T) {
	withSkydiveArmHooks(t)
	skydiveForegroundForTest(t, "Notepad")
	skydiveObserveForWake = func(string) (string, string, int, int) { return "seen", "", 0, 0 }
	prevBatch := skydiveAskModelBatch
	t.Cleanup(func() { skydiveAskModelBatch = prevBatch })
	skydiveAskModelBatch = func(context.Context, *App, string, string, string, int, int, string) ([]skydiveToolCall, error) {
		return nil, nil
	}
	app := &App{}
	if _, err := app.SkydiveArm("", false); err != nil {
		t.Fatal(err)
	}
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 || got[0] != "盯着下载进度" {
		t.Fatalf("watchItems=%v, want [盯着下载进度]", got)
	}
}

func TestSkydiveWatchFillSkipsActionedUtterance(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "none"})
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	// The sentence was already acted on before this wake ran.
	skydiveMarkActionTime()
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("watchItems=%v, want empty for an already-acted utterance", got)
	}
}

func TestSkydiveWatchFillSkipsCommittedAction(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Say: "已点击"})
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	skydiveWatchSetUtterance(t, app, "打开设置里的蓝牙")
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("watchItems=%v, want empty after a committed action", got)
	}
}

func TestSkydiveWatchFillSkipsDone(t *testing.T) {
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return `{"continue": true}`, false, nil
	}
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Done: true})
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("watchItems=%v, want empty for a Done verdict", got)
	}
}

func TestSkydiveWatchFillRepeatBranch(t *testing.T) {
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return `{"continue": true}`, false, nil
	}
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app) // commits the click; no fill
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("watchItems=%v after commit, want empty", got)
	}
	skydiveRunWake(app) // same call again: repeat branch fills
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 || got[0] != "盯着下载进度" {
		t.Fatalf("watchItems=%v after repeat, want [盯着下载进度]", got)
	}
}

func TestSkydiveWatchPromptBlock(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"盯着下载进度", "盯着会议室"}
	skydiveRT.mu.Unlock()
	prompt := skydiveWakePrompt()
	if !strings.Contains(prompt, "当前监视事项") || !strings.Contains(prompt, "盯着下载进度") || !strings.Contains(prompt, "盯着会议室") {
		t.Fatalf("wake prompt missing watch block: %q", prompt)
	}
}

// skydiveWatchSeedCleanup arms with a click+say model, seeds two watch
// items, and installs a cleanup stub. Returns the app and a call counter.
func skydiveWatchSeedCleanup(t *testing.T, cleanupReply string) (*App, *atomic.Int64) {
	t.Helper()
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Say: "下载完成了"})
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	var calls atomic.Int64
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		calls.Add(1)
		return cleanupReply, false, nil
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"盯着下载进度", "盯着会议室"}
	skydiveRT.mu.Unlock()
	return app, &calls
}

func TestSkydiveWatchCleanupRemovesResolved(t *testing.T) {
	app, calls := skydiveWatchSeedCleanup(t, `{"resolved_items":["盯着下载进度"],"remaining_active_watches":["盯着会议室"],"should_keep_watching":true}`)
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if calls.Load() != 1 {
		t.Fatalf("cleanup calls=%d, want 1", calls.Load())
	}
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 || got[0] != "盯着会议室" {
		t.Fatalf("watchItems=%v, want [盯着会议室]", got)
	}
	ends := skydiveDiagEntriesByPhase("watch_cleanup")
	if len(ends) == 0 || ends[len(ends)-1].WatchItemsBefore != 2 || ends[len(ends)-1].WatchItemsAfter != 1 {
		t.Fatalf("watch_cleanup diag=%+v, want before=2 after=1", ends)
	}
}

func TestSkydiveWatchCleanupParseFailureKeepsList(t *testing.T) {
	app, calls := skydiveWatchSeedCleanup(t, "not json at all")
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if calls.Load() != 1 {
		t.Fatalf("cleanup calls=%d, want 1", calls.Load())
	}
	if got := skydiveWatchItemsSnapshot(); len(got) != 2 {
		t.Fatalf("watchItems=%v, want list kept on parse failure", got)
	}
}

func TestSkydiveWatchCleanupOffSkipsCall(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_WATCH_CLEANUP", "off")
	app, calls := skydiveWatchSeedCleanup(t, `{"resolved_items":["盯着下载进度"]}`)
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if calls.Load() != 0 {
		t.Fatalf("cleanup calls=%d, want 0 when disabled", calls.Load())
	}
	if got := skydiveWatchItemsSnapshot(); len(got) != 2 {
		t.Fatalf("watchItems=%v, want list untouched when disabled", got)
	}
}

func TestSkydiveWatchOffSkipsFillAndPromptBlock(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_WATCH_CLEANUP", "off")
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "none"})
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("watchItems=%v, want empty when the feature is off", got)
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"盯着下载进度"}
	skydiveRT.mu.Unlock()
	if got := skydiveWatchPromptBlock(); got != "" {
		t.Fatalf("prompt block=%q, want empty when the feature is off", got)
	}
}

func TestSkydiveWatchCleanupSkipsNoSay(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}})
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	var calls atomic.Int64
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		calls.Add(1)
		return `{"resolved_items":[]}`, false, nil
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"盯着下载进度"}
	skydiveRT.mu.Unlock()
	skydiveWatchSetUtterance(t, app, "打开设置里的蓝牙")
	skydiveRunWake(app)
	if calls.Load() != 0 {
		t.Fatalf("cleanup calls=%d, want 0 without a say", calls.Load())
	}
}

func TestSkydiveParseWatchCleanupAliases(t *testing.T) {
	result, ok := parseSkydiveWatchCleanup(`{"resolved":["a"],"remaining":["b"],"keep_watching":false}`)
	if !ok || len(result.Resolved) != 1 || result.Resolved[0] != "a" {
		t.Fatalf("alias parse: result=%+v ok=%v", result, ok)
	}
	if _, ok := parseSkydiveWatchCleanup("garbage"); ok {
		t.Fatal("garbage parsed as cleanup answer")
	}
}

func TestSkydiveWatchCleanupSendsNoObserved(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Say: "下载完成了"})
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	var gotObserved, gotImage string
	var gotW, gotH int
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(_ context.Context, _ *App, _, observed, image string, w, h int) (string, bool, error) {
		gotObserved, gotImage, gotW, gotH = observed, image, w, h
		return `{"resolved_items":[]}`, false, nil
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"盯着下载进度"}
	skydiveRT.mu.Unlock()
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if gotObserved != "" || gotImage != "" || gotW != 0 || gotH != 0 {
		t.Fatalf("cleanup received observed=%q image=%q %dx%d, want none", gotObserved, gotImage, gotW, gotH)
	}
}

func TestSkydiveWatchCleanupModelErrorKeepsList(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}, Say: "下载完成了"})
	skydiveToolDispatch = func(skydiveToolCall) string { return "clicked" }
	t.Cleanup(func() { skydiveToolDispatch = nil })
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		return "", false, errors.New("boom")
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"盯着下载进度", "盯着会议室"}
	skydiveRT.mu.Unlock()
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if got := skydiveWatchItemsSnapshot(); len(got) != 2 {
		t.Fatalf("watchItems=%v after cleanup error, want list kept", got)
	}
}

func TestSkydiveWatchFillCapEvictsOldest(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"一", "二", "三", "四", "五", "六"}
	skydiveRT.actionAt = time.Time{}
	skydiveRT.mu.Unlock()
	skydiveWatchFill(&skydiveBeat{source: skydiveSourceWake, utterance: "七", utteranceAt: time.Now()})
	got := skydiveWatchItemsSnapshot()
	if len(got) != skydiveWatchMaxItems || got[0] != "二" || got[len(got)-1] != "七" {
		t.Fatalf("watchItems=%v, want oldest evicted and newest appended", got)
	}
}

func TestSkydiveWatchDisarmClearsList(t *testing.T) {
	app := skydiveWatchArm(t, skydiveToolCall{Tool: "none"})
	skydiveWatchSetUtterance(t, app, "盯着下载进度")
	skydiveRunWake(app)
	if len(skydiveWatchItemsSnapshot()) != 1 {
		t.Fatal("watch list not filled before disarm")
	}
	if _, err := app.SkydiveDisarm(); err != nil {
		t.Fatal(err)
	}
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("watchItems=%v, want cleared on disarm", got)
	}
}

func TestSkydiveWatchFillRedactsCredentials(t *testing.T) {
	skydiveV6Arm(t)
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = nil
	skydiveRT.actionAt = time.Time{}
	skydiveRT.mu.Unlock()
	skydiveWatchFill(&skydiveBeat{source: skydiveSourceWake, utterance: "盯着下载，密码是 hunter2", utteranceAt: time.Now()})
	got := skydiveWatchItemsSnapshot()
	if len(got) != 1 || strings.Contains(got[0], "hunter2") || !strings.Contains(got[0], "盯着下载") {
		t.Fatalf("watchItems=%v, want credential masked and context kept", got)
	}
}

func TestSkydiveWatchCleanupEmptyListNoCall(t *testing.T) {
	app := skydiveV6Arm(t)
	var calls atomic.Int64
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		calls.Add(1)
		return `{"resolved_items":[]}`, false, nil
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = nil
	skydiveRT.mu.Unlock()
	skydiveWatchCleanup(app, &skydiveBeat{source: skydiveSourceWake}, skydiveToolCall{Tool: "computer_click", Say: "已点击"})
	if calls.Load() != 0 {
		t.Fatalf("cleanup calls=%d, want 0 for an empty watch list", calls.Load())
	}
}

func TestSkydiveWatchCleanupStaleWritebackSuppressed(t *testing.T) {
	app := skydiveV6Arm(t)
	prevCheck := skydiveAskTextModel
	t.Cleanup(func() { skydiveAskTextModel = prevCheck })
	skydiveAskTextModel = func(context.Context, *App, string, string, string, int, int) (string, bool, error) {
		// The epoch moves while the call is in flight: the answer
		// must not prune the newer list.
		skydiveRT.mu.Lock()
		skydiveRT.actorGen++
		skydiveRT.watchItems = []string{"新事项"}
		skydiveRT.mu.Unlock()
		return `{"resolved_items":["旧事项"]}`, false, nil
	}
	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"旧事项"}
	skydiveRT.mu.Unlock()
	skydiveWatchCleanup(app, &skydiveBeat{source: skydiveSourceWake}, skydiveToolCall{Tool: "computer_click", Say: "已点击"})
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 || got[0] != "新事项" {
		t.Fatalf("watchItems=%v, want stale write-back suppressed", got)
	}
}
