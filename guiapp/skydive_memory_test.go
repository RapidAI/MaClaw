package guiapp

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func skydiveMemorySetGoal(t *testing.T, goal string) {
	t.Helper()
	skydiveRT.mu.Lock()
	skydiveRT.goal = goal
	skydiveRT.mu.Unlock()
}

func TestSkydiveRecentBeatsPromptGoalLeads(t *testing.T) {
	skydiveV6Arm(t)
	skydiveMemorySetGoal(t, "把这份文档另存为到桌面")
	skydiveRecordBeatOutcome(skydiveSourceVoice, "另存为", skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, "clicked", true)
	block := skydiveRecentBeatsPrompt()
	if !strings.HasPrefix(block, "\n最近几步") || !strings.Contains(block, "本轮目标：把这份文档另存为到桌面") {
		t.Fatalf("goal line missing or misplaced: %q", block)
	}
	if utf8.RuneCountInString(block) > skydiveRecentBeatsPromptRunes {
		t.Fatalf("block over budget: %d", utf8.RuneCountInString(block))
	}
}
func TestSkydiveRecentBeatsPromptGoalOnlyHasNoHeader(t *testing.T) {
	skydiveV6Arm(t)
	skydiveMemorySetGoal(t, "打开设置")
	if block := skydiveRecentBeatsPrompt(); block != "本轮目标：打开设置" {
		t.Fatalf("goal-only block = %q", block)
	}
}

func TestSkydiveGoalOffSuppressesGoalLine(t *testing.T) {
	t.Setenv("MACLAW_SKYDIVE_GOAL", "off")
	skydiveV6Arm(t)
	skydiveMemorySetGoal(t, "打开设置")
	if block := skydiveRecentBeatsPrompt(); block != "" {
		t.Fatalf("goal leaked with GOAL=off: %q", block)
	}
}

func TestSkydiveRecentBeatsPromptDegradesOlderBeats(t *testing.T) {
	skydiveV6Arm(t)
	tools := []string{"computer_scroll", "computer_click", "computer_type", "computer_key", "computer_click"}
	for i := 0; i < 10; i++ {
		ok := i%2 == 0
		// Short beats (no args) so the six full lines fit the budget and
		// the degraded line is observable; the typed-text leak check
		// lives in TestSkydiveRecentBeatsExcludeTypedText.
		skydiveRecordBeatOutcome(skydiveSourceVoice, "说的话", skydiveToolCall{Tool: tools[i%len(tools)]}, "ok", ok)
	}
	skydiveRT.mu.Lock()
	n := len(skydiveRT.recentBeats)
	skydiveRT.mu.Unlock()
	if n != 10 {
		t.Fatalf("recentBeats=%d want 10 (storage max %d)", n, skydiveRecentBeatsMax)
	}
	block := skydiveRecentBeatsPrompt()
	if utf8.RuneCountInString(block) > skydiveRecentBeatsPromptRunes {
		t.Fatalf("block over budget: %d runes", utf8.RuneCountInString(block))
	}
	idx := strings.Index(block, "更早做过：")
	if idx < 0 {
		t.Fatalf("degraded line missing: %q", block)
	}
	degraded := block[idx:]
	if strings.Contains(degraded, "文本") || strings.Contains(degraded, "操作者说") {
		t.Fatalf("degraded line leaked raw text: %q", degraded)
	}
	if names := strings.Split(strings.TrimPrefix(degraded, "更早做过："), "、"); len(names) > 4 {
		t.Fatalf("degraded line has %d names, want <= 4", len(names))
	}
}
func TestSkydiveDegradedBeatsLineSkipsFailedAndDedupes(t *testing.T) {
	mk := func(tool string, ok bool) skydiveBeatRecord {
		return skydiveBeatRecord{Tool: tool, ResultOK: ok}
	}
	older := []skydiveBeatRecord{
		mk("computer_click", true),
		mk("computer_click", false),
		mk("computer_scroll", true),
		mk("computer_click", true),
	}
	if got := skydiveDegradedBeatsLine(older); got != "更早做过：computer_scroll、computer_click" {
		t.Fatalf("degraded = %q", got)
	}
	if got := skydiveDegradedBeatsLine([]skydiveBeatRecord{mk("computer_click", false)}); got != "" {
		t.Fatalf("all-failed degraded = %q", got)
	}
}
