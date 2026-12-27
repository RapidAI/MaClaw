package guiapp

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestSkydiveToolOutFailedRecognizesProvideRefusal(t *testing.T) {
	for _, msg := range []string{
		"computer_drag: provide from_ref (or enable pixel click for from_x/from_y)",
		"computer_drag: control labels are from before the last action; call computer_observe again",
		"computer_find: query is required",
	} {
		if !skydiveToolOutFailed(msg) {
			t.Fatalf("refusal %q must be classified as failure", msg)
		}
	}
	if skydiveToolOutFailed("dragged (100,100)->(200,200)") {
		t.Fatal("dragged success output must not be classified as failure")
	}
}

func TestSkydivePromptHidesPixelVerbsWithoutImage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prompt string
	}{
		{"voice", skydiveVoicePromptWithVision("画一只彩色的猫", false)},
		{"wake", skydiveWakePromptWithVision(false)},
	} {
		verbIdx := strings.Index(tc.prompt, "一行一个动作，每行一个动词：")
		if verbIdx < 0 {
			t.Fatalf("%s prompt missing action verb line: %s", tc.name, tc.prompt)
		}
		verbLine := tc.prompt[verbIdx:]
		for _, forbidden := range []string{"click X Y", "scroll X Y", "drag X1 Y1 X2 Y2"} {
			if strings.Contains(verbLine, forbidden) {
				t.Fatalf("%s verb line without image must not advertise %q: %s", tc.name, forbidden, verbLine)
			}
		}
		if !strings.Contains(verbLine, "drag from_ref to_ref") {
			t.Fatalf("%s verb line without image should advertise drag from_ref to_ref: %s", tc.name, verbLine)
		}
	}

	withImg := skydiveVoicePromptWithVision("画一只彩色的猫", true)
	if !strings.Contains(withImg, "drag X1 Y1 X2 Y2") {
		t.Fatalf("voice prompt with image should advertise drag X1 Y1 X2 Y2: %s", withImg)
	}
}

func TestSkydiveMaybeProbeVisionAsyncPersistsUntestedAssignedModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MACLAW_DATA_DIR", home)

	app := NewApp()
	provider := corelib.MaclawLLMProvider{
		ID:                 "wb-global",
		Name:               "WorkBuddy 国际版",
		URL:                "https://www.workbuddy.ai/v2",
		Model:              "hy4.1-flash",
		SupportsVision:     true,
		VisionModels:       []string{"hy4.1-flash"},
		VisionTestedModels: []string{"hy4.1-flash"},
		Protocol:           "openai",
	}
	if _, err := app.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		cfg.MaclawLLMProviders = []corelib.MaclawLLMProvider{provider}
		return true
	}); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	prevProbe := skydiveVisionProbeFn
	skydiveVisionProbeMu.Lock()
	prevAttempt := skydiveVisionProbeAttempt
	skydiveVisionProbeAttempt = map[string]bool{}
	skydiveVisionProbeMu.Unlock()
	t.Cleanup(func() {
		skydiveVisionProbeFn = prevProbe
		skydiveVisionProbeMu.Lock()
		skydiveVisionProbeAttempt = prevAttempt
		skydiveVisionProbeMu.Unlock()
	})

	var calls atomic.Int32
	var gotEffort string
	done := make(chan struct{}, 2)
	skydiveVisionProbeFn = func(_ context.Context, probeCfg corelib.MaclawLLMConfig) visionProbeResult {
		gotEffort = probeCfg.ReasoningEffort
		calls.Add(1)
		defer func() { done <- struct{}{} }()
		return visionProbeSupported
	}

	cfg := corelib.MaclawLLMConfig{
		ProviderID:      "wb-global",
		ProviderName:    "WorkBuddy 国际版",
		URL:             "https://www.workbuddy.ai/v2",
		Model:           "deepseek-v4.1-flash",
		Protocol:        "openai",
		ReasoningEffort: "high",
	}
	skydiveMaybeProbeVisionAsync(context.Background(), app, cfg)
	// Second call while already probed/in-flight must be deduplicated.
	skydiveMaybeProbeVisionAsync(context.Background(), app, cfg)

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for vision probe")
	}
	if gotEffort != "low" {
		t.Fatalf("probe reasoning effort = %q, want low", gotEffort)
	}

	// Wait briefly for saveVisionProbeResult after done signal.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "wb-global")
		if ok {
			sees, known, probe := corelib.ProviderVisionDecision(p, "deepseek-v4.1-flash")
			if sees && known && !probe {
				if calls.Load() != 1 {
					t.Fatalf("probe calls = %d, want 1", calls.Load())
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("deepseek-v4.1-flash vision result was not persisted")
}

func TestSkydiveMaybeProbeVisionAsyncRetriesAfterInconclusive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MACLAW_DATA_DIR", home)

	app := NewApp()
	provider := corelib.MaclawLLMProvider{
		ID:                 "wb-global",
		Name:               "WorkBuddy 国际版",
		URL:                "https://www.workbuddy.ai/v2",
		Model:              "hy4.1-flash",
		SupportsVision:     true,
		VisionModels:       []string{"hy4.1-flash"},
		VisionTestedModels: []string{"hy4.1-flash"},
		Protocol:           "openai",
	}
	if _, err := app.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		cfg.MaclawLLMProviders = []corelib.MaclawLLMProvider{provider}
		return true
	}); err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	prevProbe := skydiveVisionProbeFn
	skydiveVisionProbeMu.Lock()
	prevAttempt := skydiveVisionProbeAttempt
	skydiveVisionProbeAttempt = map[string]bool{}
	skydiveVisionProbeMu.Unlock()
	t.Cleanup(func() {
		skydiveVisionProbeFn = prevProbe
		skydiveVisionProbeMu.Lock()
		skydiveVisionProbeAttempt = prevAttempt
		skydiveVisionProbeMu.Unlock()
	})

	done := make(chan struct{}, 2)
	var calls atomic.Int32
	skydiveVisionProbeFn = func(context.Context, corelib.MaclawLLMConfig) visionProbeResult {
		n := calls.Add(1)
		defer func() { done <- struct{}{} }()
		if n == 1 {
			return visionProbeInconclusive
		}
		return visionProbeSupported
	}

	cfg := corelib.MaclawLLMConfig{
		ProviderID:   "wb-global",
		ProviderName: "WorkBuddy 国际版",
		URL:          "https://www.workbuddy.ai/v2",
		Model:        "deepseek-v4.1-flash",
		Protocol:     "openai",
	}
	skydiveMaybeProbeVisionAsync(context.Background(), app, cfg)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first vision probe")
	}

	// Wait until inconclusive clears the dedupe entry, then retry.
	key := skydiveVisionProbeKey("wb-global", "deepseek-v4.1-flash")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		skydiveVisionProbeMu.Lock()
		stillSet := skydiveVisionProbeAttempt[key]
		skydiveVisionProbeMu.Unlock()
		if !stillSet {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	skydiveMaybeProbeVisionAsync(context.Background(), app, cfg)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for retry vision probe")
	}
	if calls.Load() != 2 {
		t.Fatalf("probe calls = %d, want 2", calls.Load())
	}
}
