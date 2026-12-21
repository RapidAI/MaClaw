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
