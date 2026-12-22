package guiapp

import (
	"strings"
	"testing"
	"time"
)

func TestSkydiveModelTimeoutForSpeed(t *testing.T) {
	base := 45 * time.Second
	if got := skydiveModelTimeoutForSpeed("slow", base); got != 90*time.Second {
		t.Fatalf("slow = %v, want 90s", got)
	}
	if got := skydiveModelTimeoutForSpeed("balanced", base); got != base {
		t.Fatalf("balanced = %v, want %v", got, base)
	}
	if got := skydiveModelTimeoutForSpeed("fast", base); got != 27*time.Second {
		t.Fatalf("fast = %v, want 27s", got)
	}
	if got := skydiveModelTimeoutForSpeed("", base); got != base {
		t.Fatalf("empty = %v, want base %v", got, base)
	}
	if got := skydiveModelTimeoutForSpeed("turbo", base); got != base {
		t.Fatalf("unknown = %v, want base %v", got, base)
	}
	if got := skydiveModelTimeoutForSpeed("fast", 15*time.Second); got != 9*time.Second {
		t.Fatalf("fast partial = %v, want 9s", got)
	}
}

func TestSkydiveMouseSpeedSettle(t *testing.T) {
	if got := skydiveMouseSpeedSettle("slow"); got != 160*time.Millisecond {
		t.Fatalf("slow = %v, want 160ms", got)
	}
	if got := skydiveMouseSpeedSettle("normal"); got != 80*time.Millisecond {
		t.Fatalf("normal = %v, want 80ms", got)
	}
	if got := skydiveMouseSpeedSettle("fast"); got != 16*time.Millisecond {
		t.Fatalf("fast = %v, want 16ms", got)
	}
	if got := skydiveMouseSpeedSettle(""); got != 80*time.Millisecond {
		t.Fatalf("empty = %v, want 80ms", got)
	}
	if got := skydiveMouseSpeedSettle("ludicrous"); got != 80*time.Millisecond {
		t.Fatalf("unknown = %v, want 80ms", got)
	}
}

func TestPatchConfigFieldsSkydiveSettingsRoundTrip(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"skydive_model_speed":         "fast",
		"skydive_mouse_speed":         "slow",
		"skydive_custom_instructions": "先看再点，优先用菜单而不是快捷键",
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.SkydiveModelSpeed != "fast" || patched.SkydiveMouseSpeed != "slow" ||
		patched.SkydiveCustomInstructions != "先看再点，优先用菜单而不是快捷键" {
		t.Fatalf("patched = %+v", patched)
	}
	reloaded, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if reloaded.SkydiveModelSpeed != "fast" || reloaded.SkydiveMouseSpeed != "slow" ||
		reloaded.SkydiveCustomInstructions != "先看再点，优先用菜单而不是快捷键" {
		t.Fatalf("reloaded = %+v", reloaded)
	}
	// Empty resets to the default rather than being rejected.
	patched, err = app.PatchConfigFields(map[string]interface{}{"skydive_model_speed": "", "skydive_mouse_speed": " "})
	if err != nil {
		t.Fatalf("empty reset error = %v", err)
	}
	if patched.SkydiveModelSpeed != "" || patched.SkydiveMouseSpeed != "" {
		t.Fatalf("reset patched = %+v", patched)
	}
	if skydiveModelSpeedFor(app) != skydiveModelSpeedDefault {
		t.Fatal("cleared model speed must fall back to balanced")
	}
	for _, bad := range []map[string]interface{}{
		{"skydive_model_speed": "turbo"},
		{"skydive_model_speed": "normal"},
		{"skydive_mouse_speed": "medium"},
		{"skydive_mouse_speed": "balanced"},
		{"skydive_custom_instructions": strings.Repeat("长", skydiveCustomInstructionsMaxRunes+1)},
	} {
		if _, err := app.PatchConfigFields(bad); err == nil {
			t.Fatalf("invalid patch %v must be rejected", bad)
		}
	}
}

func TestSkydiveSettingsForDefaultWhenUnset(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	if got := skydiveModelSpeedFor(app); got != skydiveModelSpeedDefault {
		t.Fatalf("model speed = %q, want default %q", got, skydiveModelSpeedDefault)
	}
	if got := skydiveMouseSpeedFor(app); got != skydiveMouseSpeedDefault {
		t.Fatalf("mouse speed = %q, want default %q", got, skydiveMouseSpeedDefault)
	}
	if got := skydiveCustomInstructionsFor(app); got != "" {
		t.Fatalf("custom instructions = %q, want empty", got)
	}
	if got := skydiveModelSpeedFor(nil); got != skydiveModelSpeedDefault {
		t.Fatalf("nil-app model speed = %q, want default", got)
	}
	if got := skydiveMouseSpeedFor(nil); got != skydiveMouseSpeedDefault {
		t.Fatalf("nil-app mouse speed = %q, want default", got)
	}
	if got := skydiveCustomInstructionsFor(nil); got != "" {
		t.Fatalf("nil-app custom instructions = %q, want empty", got)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"skydive_model_speed": "slow", "skydive_mouse_speed": "fast", "skydive_custom_instructions": "小心点"}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	if got := skydiveModelSpeedFor(app); got != "slow" {
		t.Fatalf("model speed = %q, want slow", got)
	}
	if got := skydiveMouseSpeedFor(app); got != "fast" {
		t.Fatalf("mouse speed = %q, want fast", got)
	}
	if got := skydiveCustomInstructionsFor(app); got != "小心点" {
		t.Fatalf("custom instructions = %q, want 小心点", got)
	}
}

func TestSkydiveRecentBeatsPromptCustomInstructions(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{"skydive_custom_instructions": "优先用菜单"}); err != nil {
		t.Fatalf("patch: %v", err)
	}
	skydiveRT.mu.Lock()
	prev := skydiveRT.app
	skydiveRT.app = app
	skydiveRT.mu.Unlock()
	defer func() {
		skydiveRT.mu.Lock()
		skydiveRT.app = prev
		skydiveRT.mu.Unlock()
	}()
	block := skydiveRecentBeatsPrompt()
	if !strings.HasPrefix(block, "操作者自定义指令：优先用菜单") {
		t.Fatalf("custom instructions missing from prompt: %q", block)
	}
	// Clearing the setting restores the untouched inner block.
	if _, err := app.PatchConfigFields(map[string]interface{}{"skydive_custom_instructions": ""}); err != nil {
		t.Fatalf("clear patch: %v", err)
	}
	if block := skydiveRecentBeatsPrompt(); block != skydiveRecentBeatsPromptInner() {
		t.Fatalf("cleared prompt = %q, want inner %q", block, skydiveRecentBeatsPromptInner())
	}
}

func TestSkydiveResetMemoryClearsMemory(t *testing.T) {
	skydiveV6Arm(t)
	skydiveMemorySetGoal(t, "打开设置")
	skydiveRecordBeatOutcome(skydiveSourceVoice, "打开设置", skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"ref": "e1"}}, "clicked", true)
	skydiveRT.mu.Lock()
	skydiveRT.failedSigs = map[string]int{"sig": 2}
	skydiveRT.escalated = true
	skydiveRT.watchItems = []string{"x"}
	skydiveRT.mu.Unlock()
	if err := (&App{}).SkydiveResetMemory(); err != nil {
		t.Fatalf("SkydiveResetMemory() error = %v", err)
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if len(skydiveRT.recentBeats) != 0 || len(skydiveRT.recentSigs) != 0 ||
		len(skydiveRT.failedSigs) != 0 || skydiveRT.escalated || skydiveRT.lastOutcome != "" ||
		len(skydiveRT.watchItems) != 0 || skydiveRT.noEffectStreak != 0 {
		t.Fatalf("memory not cleared: beats=%d sigs=%d failed=%v escalated=%v outcome=%q watch=%v streak=%d",
			len(skydiveRT.recentBeats), len(skydiveRT.recentSigs), skydiveRT.failedSigs, skydiveRT.escalated, skydiveRT.lastOutcome, skydiveRT.watchItems, skydiveRT.noEffectStreak)
	}
	if skydiveRT.goal != "打开设置" {
		t.Fatalf("goal = %q, want preserved", skydiveRT.goal)
	}
}
