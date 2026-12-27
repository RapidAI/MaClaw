package guiapp

import (
	"strings"
	"testing"
)

func TestSkydiveParseRowDSLTable(t *testing.T) {
	calls, bad := skydiveParseRowDSL("click 10 20\nscroll down\nkey ctrl+c\ntype \"hello \\\"world\\\"\"")
	if bad != 0 {
		t.Fatalf("bad line %d", bad)
	}
	if len(calls) != 4 {
		t.Fatalf("calls = %d, want 4", len(calls))
	}
	if calls[0].Tool != "computer_click" || calls[0].Args["x"] != 10 || calls[0].Args["y"] != 20 {
		t.Fatalf("click = %+v", calls[0])
	}
	if calls[1].Tool != "computer_scroll" || calls[1].Args["delta_y"] != 3 {
		t.Fatalf("scroll = %+v", calls[1])
	}
	if calls[2].Tool != "computer_key" || calls[2].Args["key"] != "ctrl+c" {
		t.Fatalf("key = %+v", calls[2])
	}
	if calls[3].Tool != "computer_type" || calls[3].Args["text"] != "hello \"world\"" {
		t.Fatalf("type = %+v", calls[3])
	}
}

func TestSkydiveParseRowDSLRefFocusDragSay(t *testing.T) {
	calls, bad := skydiveParseRowDSL("# comment\nsay 打开记事本\nclick ref:e1\nfocus 记事本\ndrag 1 2 3 4")
	if bad != 0 {
		t.Fatalf("bad line %d", bad)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(calls))
	}
	if calls[0].Args["ref"] != "e1" || calls[0].Say != "打开记事本" {
		t.Fatalf("click = %+v", calls[0])
	}
	if calls[1].Args["title"] != "记事本" {
		t.Fatalf("focus = %+v", calls[1])
	}
	if calls[2].Args["x1"] != 1 || calls[2].Args["y2"] != 4 {
		t.Fatalf("drag = %+v", calls[2])
	}
}

func TestSkydiveParseRowDSLBADLineNumbers(t *testing.T) {
	if _, bad := skydiveParseRowDSL("click 1 2\nteleport 9 9"); bad != 2 {
		t.Fatalf("unknown verb bad line = %d, want 2", bad)
	}
	if _, bad := skydiveParseRowDSL("scroll"); bad != 1 {
		t.Fatalf("empty scroll bad line = %d, want 1", bad)
	}
	if _, bad := skydiveParseRowDSL("type hello"); bad != 1 {
		t.Fatalf("unquoted type bad line = %d, want 1", bad)
	}
	if _, bad := skydiveParseRowDSL("click x y"); bad != 1 {
		t.Fatalf("non-numeric click bad line = %d, want 1", bad)
	}
}

func TestSkydiveParseActionsDispatch(t *testing.T) {
	if calls := skydiveParseActions("scroll 3\nscroll 3"); len(calls) != 2 || calls[0].Tool != "computer_scroll" {
		t.Fatalf("DSL batch = %+v", calls)
	}
	if calls := skydiveParseActions("[{\"tool\":\"computer_scroll\",\"args\":{\"delta_y\":3}},{\"tool\":\"computer_scroll\",\"args\":{\"delta_y\":3}}]"); len(calls) != 2 {
		t.Fatalf("JSON array = %+v", calls)
	}
	if calls := skydiveParseActions("{\"tool\":\"computer_click\",\"x\":5,\"y\":6}"); len(calls) != 1 || calls[0].Args["x"] != 5 {
		t.Fatalf("single JSON = %+v", calls)
	}
	if calls := skydiveParseActions("bogus verb here"); calls != nil {
		t.Fatalf("bad DSL produced calls: %+v", calls)
	}
}

func TestSkydiveParseActionsDSLOff(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "off")
	if calls := skydiveParseActions("scroll 3"); calls != nil {
		t.Fatalf("DSL off produced calls: %+v", calls)
	}
	if calls := skydiveParseActions("{\"tool\":\"computer_scroll\"}"); len(calls) != 1 {
		t.Fatalf("JSON should still parse with DSL off: %+v", calls)
	}
}

func TestSkydivePromptsFollowDSLSwitch(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "off")
	if got := skydiveVoicePrompt("打开设置"); !strings.Contains(got, "只输出 JSON") {
		t.Fatal("DSL off voice prompt lost JSON instruction")
	}
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	if got := skydiveVoicePrompt("打开设置"); !strings.Contains(got, "一行一个动作") {
		t.Fatal("DSL on voice prompt missing row instruction")
	}
	if got := skydiveWakePrompt(); !strings.Contains(got, "一行一个动作") {
		t.Fatal("DSL on wake prompt missing row instruction")
	}
}

// A type line whose text contains braces must go through the row DSL, not
// the JSON-object path: JSON dispatch is keyed on a leading '{'.
func TestSkydiveParseActionsTypeTextWithBraces(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	calls := skydiveParseActions("type \"def f() { return 1 }\"")
	if len(calls) != 1 || calls[0].Tool != "computer_type" || calls[0].Args["text"] != "def f() { return 1 }" {
		t.Fatalf("braces in type text misrouted: %+v", calls)
	}
	// A leading '{' still takes the JSON path.
	calls = skydiveParseActions("{\"tool\":\"computer_click\",\"ref\":\"e1\"}")
	if len(calls) != 1 || calls[0].Tool != "computer_click" || calls[0].Args["ref"] != "e1" {
		t.Fatalf("leading-brace JSON lost: %+v", calls)
	}
}

func TestSkydiveFirstActionHonorsDSL(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	if got := skydiveFirstAction("scroll down"); got.Tool != "computer_scroll" || got.Args["delta_y"] != 3 {
		t.Fatalf("DSL scroll: %+v", got)
	}
	if got := skydiveFirstAction("click ref:e1"); got.Tool != "computer_click" || got.Args["ref"] != "e1" {
		t.Fatalf("DSL click: %+v", got)
	}
	if got := skydiveFirstAction(""); got.Tool != "none" {
		t.Fatalf("empty reply: %+v", got)
	}
	t.Setenv("MACLAW_SKYDIVE_DSL", "off")
	if got := skydiveFirstAction("Sure thing: {\"tool\":\"computer_click\",\"ref\":\"e9\"}"); got.Tool != "computer_click" || got.Args["ref"] != "e9" {
		t.Fatalf("JSON-only prose-wrapped object lost: %+v", got)
	}
}

// DSL prompts derive the batch cap from MACLAW_SKYDIVE_BATCH_MAX and drop
// the batch sentence when batching is switched off.
func TestSkydiveDSLPromptsReflectBatchConfig(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	t.Setenv("MACLAW_SKYDIVE_BATCH_MAX", "2")
	if got := skydiveWakePrompt(); !strings.Contains(got, "最多 2 个") {
		t.Fatal("wake prompt ignored BATCH_MAX")
	}
	if got := skydiveVoicePrompt("滚动一下"); !strings.Contains(got, "最多 2 个") {
		t.Fatal("voice prompt ignored BATCH_MAX")
	}
	t.Setenv("MACLAW_SKYDIVE_BATCH", "off")
	if got := skydiveWakePrompt(); strings.Contains(got, "连写多行") {
		t.Fatal("wake prompt still advertises batching with BATCH off")
	}
	if got := skydiveVoicePrompt("滚动一下"); strings.Contains(got, "连写多行") {
		t.Fatal("voice prompt still advertises batching with BATCH off")
	}
}

func TestSkydiveDSLObserveMapsToFocusOrNone(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	cases := []struct {
		raw    string
		tool   string
		window string
	}{
		{raw: `computer_observe window="Microsoft Edge"`, tool: "computer_focus", window: "Microsoft Edge"},
		{raw: `observe window="Notepad"`, tool: "computer_focus", window: "Notepad"},
		{raw: `computer_observe title="Word"`, tool: "computer_focus", window: "Word"},
		{raw: `computer_observe "蓝信"`, tool: "computer_focus", window: "蓝信"},
		{raw: `computer_observe`, tool: "none", window: ""},
		{raw: `observe`, tool: "none", window: ""},
	}
	for _, tc := range cases {
		calls := skydiveParseActions(tc.raw)
		if len(calls) != 1 {
			t.Fatalf("%q: got %d calls (%+v), want 1", tc.raw, len(calls), calls)
		}
		if calls[0].Tool != tc.tool {
			t.Fatalf("%q: tool=%q, want %q", tc.raw, calls[0].Tool, tc.tool)
		}
		if tc.window != "" {
			if calls[0].Args["window"] != tc.window || calls[0].Args["title"] != tc.window {
				t.Fatalf("%q: args=%+v, want window/title=%q", tc.raw, calls[0].Args, tc.window)
			}
		}
	}
	if prompt := skydiveVoicePrompt("打开Word"); !strings.Contains(prompt, "不要输出 computer_observe") {
		t.Fatalf("voice prompt missing DSL observe guidance: %s", prompt)
	}
	if prompt := skydiveWakePrompt(); !strings.Contains(prompt, "不要输出 computer_observe") {
		t.Fatalf("wake prompt missing DSL observe guidance: %s", prompt)
	}
}

func TestSkydiveDSLNormalizesToolStyleArgsAndEmbeddedFence(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	calls, bad := skydiveParseRowDSL(strings.Join([]string{
		`computer_focus window="Microsoft Edge"`,
		`click ref="e1"`,
		`computer_type text="hello world"`,
		`computer_key key="ctrl+s"`,
		`select ref="e2"`,
		`scroll_into_view ref="e3"`,
	}, "\n"))
	if bad != 0 || len(calls) != 6 {
		t.Fatalf("bad=%d calls=%+v", bad, calls)
	}
	if calls[0].Tool != "computer_focus" || calls[0].Args["window"] != "Microsoft Edge" || calls[0].Args["title"] != "Microsoft Edge" {
		t.Fatalf("focus=%+v", calls[0])
	}
	if calls[1].Tool != "computer_click" || calls[1].Args["ref"] != "e1" {
		t.Fatalf("click=%+v", calls[1])
	}
	if calls[2].Tool != "computer_type" || calls[2].Args["text"] != "hello world" {
		t.Fatalf("type=%+v", calls[2])
	}
	if calls[3].Tool != "computer_key" || calls[3].Args["key"] != "ctrl+s" {
		t.Fatalf("key=%+v", calls[3])
	}
	if calls[4].Tool != "computer_select" || calls[4].Args["ref"] != "e2" {
		t.Fatalf("select=%+v", calls[4])
	}
	if calls[5].Tool != "computer_scroll_into_view" || calls[5].Args["ref"] != "e3" {
		t.Fatalf("scroll_into_view=%+v", calls[5])
	}
	if _, bad := skydiveParseRowDSL(`focus window=""`); bad != 1 {
		t.Fatalf("empty focus window bad=%d, want 1", bad)
	}
	fenced := skydiveParseActions("好的，我先切换到 Word：\n```text\nfocus window=\"Word\"\n```")
	if len(fenced) != 1 || fenced[0].Tool != "computer_focus" || fenced[0].Args["window"] != "Word" {
		t.Fatalf("embedded fence fallback failed: %+v", fenced)
	}
	implicitSay := skydiveParseActions("先打开文件对话框，找一下马卡龙相关文档。\nkey ctrl+o")
	if len(implicitSay) != 1 || implicitSay[0].Tool != "computer_key" || implicitSay[0].Args["key"] != "ctrl+o" || implicitSay[0].Say == "" {
		t.Fatalf("implicit line-1 say fallback failed: %+v", implicitSay)
	}
	if strings.Contains(skydiveWakePrompt(), "快捷键用 key") {
		t.Fatal("wake prompt must not advertise key/type")
	}
	if !strings.Contains(skydiveVoicePrompt("新建"), "快捷键用 key") {
		t.Fatal("voice prompt must advertise key/type")
	}
}

func TestSkydiveDSLOpenAndLaunch(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_DSL", "on")
	for _, raw := range []string{
		`open Word`,
		`launch app="Word"`,
		`computer_launch name="Word"`,
	} {
		calls := skydiveParseActions(raw)
		if len(calls) != 1 || calls[0].Tool != "computer_launch" || calls[0].Args["app"] != "Word" {
			t.Fatalf("%q: got %+v, want computer_launch Word", raw, calls)
		}
	}
	if _, bad := skydiveParseRowDSL(`open ""`); bad != 1 {
		t.Fatalf("empty open bad=%d, want 1", bad)
	}
	if !skydiveToolAllowedForSource(skydiveSourceVoice, "computer_launch") {
		t.Fatal("voice source must allow computer_launch")
	}
	if skydiveToolAllowedForSource(skydiveSourcePartial, "computer_launch") {
		t.Fatal("partial source must not allow computer_launch")
	}
	if skydiveResolveAppAlias("Word。") != "winword.exe" || skydiveResolveAppAlias("记事本") != "notepad.exe" {
		t.Fatalf("app alias resolution broken: word=%q notepad=%q", skydiveResolveAppAlias("Word。"), skydiveResolveAppAlias("记事本"))
	}
	if got := skydiveCaption(skydiveToolCall{Tool: "computer_launch", Args: map[string]interface{}{"app": "Word"}}); got != "打开 Word" {
		t.Fatalf("caption=%q, want 打开 Word", got)
	}
	origLaunch := skydiveLaunchAppFn
	t.Cleanup(func() { skydiveLaunchAppFn = origLaunch })
	launched := ""
	skydiveLaunchAppFn = func(app string) (string, error) {
		launched = app
		return `C:\fake\WINWORD.EXE`, nil
	}
	out := skydiveLaunchApp(map[string]interface{}{"app": "NonExistentWindowForLaunchTest"})
	if launched != "NonExistentWindowForLaunchTest" || skydiveToolOutFailed(out) {
		t.Fatalf("launch fallback failed: launched=%q out=%q", launched, out)
	}
}

func TestSkydiveObserveCacheHitsAndInvalidates(t *testing.T) {
	skydiveV6Arm(t)
	origRoot := skydiveForegroundRoot
	origRect := skydiveForegroundRectFn
	t.Cleanup(func() {
		skydiveForegroundRoot = origRoot
		skydiveForegroundRectFn = origRect
	})
	curRoot := uintptr(0x1234)
	curRect := skydiveRect{X: 0, Y: 0, W: 800, H: 600}
	skydiveForegroundRoot = func() uintptr { return curRoot }
	skydiveForegroundRectFn = func() (int, int, int, int, bool) {
		return curRect.X, curRect.Y, curRect.W, curRect.H, true
	}

	skydiveRT.mu.Lock()
	epoch := skydiveRT.epoch
	skydiveRT.mu.Unlock()
	skydiveStoreObserveCache(epoch, "蓝信", "obs-body", "", 0, 0, curRoot, curRect, skydiveNowFn())

	obs, _, _, _, _, _, _, ok := skydiveTakeCachedObserve(epoch, "蓝信", skydiveSourceVoice)
	if !ok || obs != "obs-body" {
		t.Fatalf("expected observe cache hit, got ok=%t obs=%q", ok, obs)
	}
	// Window change misses cache.
	curRoot = uintptr(0x5678)
	if _, _, _, _, _, _, _, ok := skydiveTakeCachedObserve(epoch, "蓝信", skydiveSourceVoice); ok {
		t.Fatal("window root change should miss observe cache")
	}
	// Restore root, then a visual screen diff clears the observe cache.
	curRoot = uintptr(0x1234)
	skydiveRememberDiff(0.05, skydiveRect{X: 10, Y: 10, W: 100, H: 100})
	if _, _, _, _, _, _, _, ok := skydiveTakeCachedObserve(epoch, "蓝信", skydiveSourceVoice); ok {
		t.Fatal("visual diff should invalidate observe cache")
	}
	// Re-store and verify explicit invalidation (as after foreground action) clears cache.
	skydiveStoreObserveCache(epoch, "蓝信", "obs-body", "", 0, 0, curRoot, curRect, skydiveNowFn())
	skydiveInvalidateObserveCache()
	if _, _, _, _, _, _, _, ok := skydiveTakeCachedObserve(epoch, "蓝信", skydiveSourceVoice); ok {
		t.Fatal("invalidated observe cache should miss")
	}
}

func TestSkydiveParseActions_MultilineTypePayload(t *testing.T) {
	raw := "say 正在记事本中输入马卡龙的简历\r\ntype \"马卡龙的简历\r\n姓名：马卡龙\r\n职业：\t甜点师\""
	calls := skydiveParseActions(raw)
	if len(calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1 (%+v)", len(calls), calls)
	}
	if calls[0].Tool != "computer_type" {
		t.Fatalf("tool = %q, want computer_type", calls[0].Tool)
	}
	wantText := "马卡龙的简历\n姓名：马卡龙\n职业：\t甜点师"
	if got, _ := calls[0].Args["text"].(string); got != wantText {
		t.Fatalf("text = %q, want %q", got, wantText)
	}
	if calls[0].Say == "" {
		t.Fatal("expected Say to be preserved on multiline type action")
	}
}

func TestSkydiveParseActions_GluedProseBeforeVerb(t *testing.T) {
	cases := []struct {
		raw      string
		wantTool string
		wantWin  string
	}{
		{"切换到 Word 文档，准备输入简历。focus 文档1 - Word", "computer_focus", "文档1 - Word"},
		{"正在切换到 Word 创建新文档focus 文档1 - Word", "computer_focus", "文档1 - Word"},
		{"切换到 Word 窗口继续输入。focus Word", "computer_focus", "Word"},
		{"不要 click 这里，改切窗口\nfocus Word", "computer_focus", "Word"},
	}
	for _, tc := range cases {
		calls := skydiveParseActions(tc.raw)
		if len(calls) != 1 {
			t.Fatalf("raw=%q: len(calls) = %d, want 1", tc.raw, len(calls))
		}
		if calls[0].Tool != tc.wantTool {
			t.Fatalf("raw=%q: tool = %q, want %q", tc.raw, calls[0].Tool, tc.wantTool)
		}
		if got, _ := calls[0].Args["window"].(string); got != tc.wantWin {
			t.Fatalf("raw=%q: window = %q, want %q", tc.raw, got, tc.wantWin)
		}
	}
}
