package guiapp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func setupVisionOCRTestApp(t *testing.T, url string, supportsVision bool, protocol string) *App {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	if protocol == "" {
		protocol = "openai"
	}
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			Name: "Vision Test", URL: url, Key: "k", Model: "test-model",
			Protocol: protocol, SupportsVision: supportsVision, IsCustom: true,
		}},
		MaclawLLMCurrentProvider: "Vision Test",
	}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	return app
}

func TestVisionRecognizeImage_RejectsNonVisionModel(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	app := setupVisionOCRTestApp(t, srv.URL, false, "openai")
	if _, err := app.visionRecognizeImage("aGVsbG8=", "prompt"); err == nil {
		t.Fatal("visionRecognizeImage() = nil error for a non-vision model, want error")
	} else if !errors.Is(err, browser.ErrVisionUnsupported) {
		t.Fatalf("error = %v, want wrapped ErrVisionUnsupported (breaker must ignore it)", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("non-vision model triggered %d HTTP requests, want 0", requests.Load())
	}
}

func TestVisionRecognizeImage_OpenAISendsImageBlock(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":" recognized text "}}]}`))
	}))
	defer srv.Close()

	app := setupVisionOCRTestApp(t, srv.URL, true, "openai")
	got, err := app.visionRecognizeImage("aGVsbG8=", "read this screenshot")
	if err != nil {
		t.Fatalf("visionRecognizeImage() error = %v", err)
	}
	if got != "recognized text" {
		t.Fatalf("visionRecognizeImage() = %q, want %q", got, "recognized text")
	}
	if !strings.Contains(body, `"image_url"`) || !strings.Contains(body, "data:image/png;base64,aGVsbG8=") {
		t.Fatalf("request missing OpenAI image block: %s", body)
	}
	if !strings.Contains(body, "read this screenshot") {
		t.Fatalf("request missing prompt: %s", body)
	}
}

func TestVisionRecognizeImage_AnthropicSendsImageBlock(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"anthropic recognized"}]}`))
	}))
	defer srv.Close()

	app := setupVisionOCRTestApp(t, srv.URL, true, "anthropic")
	got, err := app.visionRecognizeImage("aGVsbG8=", "read this screenshot")
	if err != nil {
		t.Fatalf("visionRecognizeImage() error = %v", err)
	}
	if got != "anthropic recognized" {
		t.Fatalf("visionRecognizeImage() = %q, want %q", got, "anthropic recognized")
	}
	if !strings.Contains(body, `"image"`) || !strings.Contains(body, "aGVsbG8=") {
		t.Fatalf("request missing Anthropic image block: %s", body)
	}
}

func TestOCRConfiguredEnabled(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	// No config file → default true.
	if !ocrConfiguredEnabled() {
		t.Fatal("ocrConfiguredEnabled() = false without config, want default true")
	}

	// Old config without the flag → default true.
	if err := os.MkdirAll(filepath.Join(tmpHome, ".maclaw"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmpHome, ".maclaw", "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !ocrConfiguredEnabled() {
		t.Fatal("ocrConfiguredEnabled() = false for config without ocr_enabled, want true")
	}

	// Explicitly disabled → false.
	if err := os.WriteFile(cfgPath, []byte(`{"ocr_enabled":false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if ocrConfiguredEnabled() {
		t.Fatal("ocrConfiguredEnabled() = true with ocr_enabled=false, want false")
	}
}

type stubLocalOCRProvider struct{ calls int }

func (s *stubLocalOCRProvider) Recognize(string) ([]browser.OCRResult, error) {
	s.calls++
	return []browser.OCRResult{{Text: "native"}}, nil
}
func (s *stubLocalOCRProvider) IsAvailable() bool { return true }
func (s *stubLocalOCRProvider) Close()            {}

func writeOCREnabledConfig(t *testing.T, enabled bool) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	if err := os.MkdirAll(filepath.Join(tmpHome, ".maclaw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpHome, ".maclaw", "config.json"),
		[]byte(fmt.Sprintf(`{"ocr_enabled":%v}`, enabled)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConfigGatedOCRProvider_AlwaysAvailableWhenModelReady(t *testing.T) {
	writeOCREnabledConfig(t, false)
	stub := &stubLocalOCRProvider{}
	gated := &configGatedOCRProvider{inner: stub}

	if !gated.IsAvailable() {
		t.Fatal("IsAvailable = false when local OCR model is ready; foundational OCR cannot be disabled by ocr_enabled=false")
	}
	got, err := gated.Recognize("png")
	if err != nil {
		t.Fatalf("Recognize failed with ocr_enabled=false: %v", err)
	}
	if len(got) != 1 || got[0].Text != "native" || stub.calls != 1 {
		t.Fatalf("Recognize = %+v (calls=%d), want delegated result", got, stub.calls)
	}
}

func TestConfigGatedOCRProvider_EnabledDelegates(t *testing.T) {
	writeOCREnabledConfig(t, true)
	stub := &stubLocalOCRProvider{}
	gated := &configGatedOCRProvider{inner: stub}

	if !gated.IsAvailable() {
		t.Fatal("IsAvailable = false with ocr_enabled=true")
	}
	got, err := gated.Recognize("png")
	if err != nil {
		t.Fatalf("Recognize: %v", err)
	}
	if len(got) != 1 || got[0].Text != "native" || stub.calls != 1 {
		t.Fatalf("Recognize = %+v (calls=%d), want delegated result", got, stub.calls)
	}
}

func TestWarmComputerUseOCR_DoesNotSkipOnLegacyDisabledToggle(t *testing.T) {
	writeOCREnabledConfig(t, false)
	out := warmComputerUseOCR()
	note, _ := out["note"].(string)
	if strings.Contains(note, "disabled") {
		t.Fatalf("warmComputerUseOCR must not skip on legacy ocr_enabled=false: %v", out)
	}
}

func TestVisionRecognizeImage_RespectsSkydiveNonVisionOverride(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Global main model supports vision, but Skydive is pinned to a text-only model.
	app := setupVisionOCRTestApp(t, srv.URL, true, "openai")
	stub := &stubLocalOCRProvider{}
	provider := newVisionFirstOCRProvider(app, stub)

	var (
		got []browser.OCRResult
		err error
	)
	callWithSkydiveVision(false, func() {
		got, err = provider.Recognize("aGVsbG8=")
	})
	if err != nil {
		t.Fatalf("Recognize() error = %v, want local fallback success", err)
	}
	if len(got) != 1 || got[0].Text != "native" || stub.calls != 1 {
		t.Fatalf("Recognize() = %+v (local calls=%d), want local OCR result", got, stub.calls)
	}
	if requests.Load() != 0 {
		t.Fatalf("Skydive non-vision override still triggered %d remote vision-OCR requests, want 0", requests.Load())
	}
}

func TestVisionRecognizeImage_RespectsTurnNonVisionOverride(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	app := setupVisionOCRTestApp(t, srv.URL, true, "openai")
	globalComputerUse.mu.Lock()
	prevKnown := globalComputerUse.turnVisionKnown
	prevTurn := globalComputerUse.turnVision
	globalComputerUse.turnVisionKnown = true
	globalComputerUse.turnVision = false
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.turnVisionKnown = prevKnown
		globalComputerUse.turnVision = prevTurn
		globalComputerUse.mu.Unlock()
	})

	_, err := app.visionRecognizeImage("aGVsbG8=", "prompt")
	if !errors.Is(err, browser.ErrVisionUnsupported) {
		t.Fatalf("visionRecognizeImage() err = %v, want ErrVisionUnsupported", err)
	}
	if requests.Load() != 0 {
		t.Fatalf("non-vision turn triggered %d HTTP requests, want 0", requests.Load())
	}
}

func TestVisionRecognizeImage_HonorsObserveContextCancel(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	app := setupVisionOCRTestApp(t, srv.URL, true, "openai")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		callWithObserveContext(ctx, func() {
			_, err := app.visionRecognizeImage("aGVsbG8=", "read")
			errCh <- err
		})
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for vision-OCR request to start")
	}
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("visionRecognizeImage() err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("visionRecognizeImage() did not abort promptly after observe context cancel")
	}
}

func TestSkydiveObserveRefusalReason(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"skydive: security window is not observed", skydiveReasonSecurityWindow},
		{"skydive: observe timed out", skydiveReasonObserveTimeout},
		{"skydive: observe busy", skydiveReasonObserveBusy},
		{"computer_observe: could not bring \"foo\" to the foreground", ""},
	}
	for _, tc := range cases {
		if got := skydiveObserveRefusalReason(tc.msg); got != tc.want {
			t.Errorf("skydiveObserveRefusalReason(%q) = %q, want %q", tc.msg, got, tc.want)
		}
	}

	// Clearing transient observe reasons must clear observe_timeout/observe_busy
	// when armed, without touching unrelated reasons like partial_budget.
	skydiveRT.mu.Lock()
	prevArmed, prevReason, prevApp := skydiveRT.armed, skydiveRT.reason, skydiveRT.app
	skydiveRT.armed = true
	skydiveRT.app = nil
	skydiveRT.reason = skydiveReasonObserveTimeout
	skydiveRT.mu.Unlock()
	t.Cleanup(func() {
		skydiveRT.mu.Lock()
		skydiveRT.armed, skydiveRT.reason, skydiveRT.app = prevArmed, prevReason, prevApp
		skydiveRT.mu.Unlock()
	})

	skydiveClearTransientObserveReason()
	skydiveRT.mu.Lock()
	if skydiveRT.reason != "" {
		skydiveRT.mu.Unlock()
		t.Fatalf("reason after clear = %q, want empty", skydiveRT.reason)
	}
	skydiveRT.reason = skydiveReasonPartialBudget
	skydiveRT.mu.Unlock()

	skydiveClearTransientObserveReason()
	skydiveRT.mu.Lock()
	got := skydiveRT.reason
	skydiveRT.mu.Unlock()
	if got != skydiveReasonPartialBudget {
		t.Fatalf("unrelated reason was cleared: got %q, want %q", got, skydiveReasonPartialBudget)
	}
}

func TestVisionRecognizeImage_SkydiveVisionTrueOverridesTurnNonVision(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"skydive vision ok"}}]}`))
	}))
	defer srv.Close()

	app := setupVisionOCRTestApp(t, srv.URL, true, "openai")
	globalComputerUse.mu.Lock()
	prevKnown := globalComputerUse.turnVisionKnown
	prevTurn := globalComputerUse.turnVision
	globalComputerUse.turnVisionKnown = true
	globalComputerUse.turnVision = false
	globalComputerUse.mu.Unlock()
	t.Cleanup(func() {
		globalComputerUse.mu.Lock()
		globalComputerUse.turnVisionKnown = prevKnown
		globalComputerUse.turnVision = prevTurn
		globalComputerUse.mu.Unlock()
	})

	var (
		got string
		err error
	)
	callWithSkydiveVision(true, func() {
		got, err = app.visionRecognizeImage("aGVsbG8=", "read")
	})
	if err != nil {
		t.Fatalf("visionRecognizeImage() error = %v, want nil when Skydive override is true", err)
	}
	if got != "skydive vision ok" {
		t.Fatalf("visionRecognizeImage() = %q, want %q", got, "skydive vision ok")
	}
}

func TestIsASRSilenceHallucination(t *testing.T) {
	for _, phantom := range []string{"The.", "the", "Yeah.", "You.", "嗯。", "a", "."} {
		if !isASRSilenceHallucination(phantom) {
			t.Errorf("isASRSilenceHallucination(%q) = false, want true", phantom)
		}
	}
	for _, real := range []string{"打开计算器。", "打开word。", "输入马卡龙简历。", "scroll down", "fix", "git", "确认"} {
		if isASRSilenceHallucination(real) {
			t.Errorf("isASRSilenceHallucination(%q) = true, want false", real)
		}
	}
}

func TestSkydiveFinishUtterance_DoesNotCancelInFlightDuplicateOrNoise(t *testing.T) {
	app := skydiveV6Arm(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	skydiveRT.mu.Lock()
	skydiveRT.voiceRunning = true
	skydiveRT.voiceActiveKey = skydivePartialTextKey("打开计算器。")
	skydiveRT.actorCtx = ctx
	skydiveRT.actorCancel = cancel
	skydiveRT.mu.Unlock()
	t.Cleanup(func() {
		skydiveRT.mu.Lock()
		skydiveRT.voiceRunning = false
		skydiveRT.voiceActiveKey = ""
		skydiveRT.mu.Unlock()
	})

	// Ambient noise / phantom "The." must not cancel the running voice decision.
	if err := app.SkydiveFinishUtterance("The."); err != nil {
		t.Fatalf("SkydiveFinishUtterance(noise) err = %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("noise finish canceled in-flight voice decision")
	}

	// Repeating the exact same command while the model is still thinking must
	// not cancel and restart it.
	if err := app.SkydiveFinishUtterance("打开计算器"); err != nil {
		t.Fatalf("SkydiveFinishUtterance(dup) err = %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("duplicate utterance canceled in-flight voice decision")
	}

	// A genuinely different command must cancel the previous in-flight voice call.
	if err := app.SkydiveFinishUtterance("打开word。"); err != nil {
		t.Fatalf("SkydiveFinishUtterance(new) err = %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("new distinct utterance did not cancel previous in-flight voice decision")
	}
}

func TestSkydiveResolveAppAlias_UWPApps(t *testing.T) {
	for _, name := range []string{"时钟", "计时器", "闹钟", "clock", "timer", "alarm"} {
		if got := skydiveResolveAppAlias(name); got != "ms-clock:" {
			t.Errorf("skydiveResolveAppAlias(%q) = %q, want %q", name, got, "ms-clock:")
		}
	}
	if got := skydiveResolveAppAlias("设置"); got != "ms-settings:" {
		t.Errorf("skydiveResolveAppAlias(设置) = %q, want ms-settings:", got)
	}
}

func TestSkydiveScopeCheckAllowsLaunchAndFocusWhenOldWindowHidden(t *testing.T) {
	prevState := skydiveWindowStateFn
	skydiveWindowStateFn = func(uintptr) (skydiveRect, bool, bool, bool) {
		return skydiveRect{}, false, false, true // old window hidden
	}
	t.Cleanup(func() { skydiveWindowStateFn = prevState })

	beat := &skydiveBeat{
		foregroundRoot: 0x1234,
		observedRect:   skydiveRect{X: 0, Y: 0, W: 800, H: 600},
	}
	for _, tool := range []string{"computer_launch", "computer_focus"} {
		ok, reason := skydiveScopeCheckReason(beat, skydiveToolCall{Tool: tool})
		if !ok || reason != "" {
			t.Fatalf("scope check blocked %s when old window hidden: ok=%t reason=%q", tool, ok, reason)
		}
	}
}

func TestSkydiveIsSelfHUDWindow(t *testing.T) {
	for _, hud := range []string{"MaClaw Skydive", "MaClaw Skydive Label", "MaClaw Skydive Paint", "Skydive"} {
		if !skydiveIsSelfHUDWindow(hud) {
			t.Errorf("skydiveIsSelfHUDWindow(%q) = false, want true", hud)
		}
	}
	for _, other := range []string{"文档1 - Word", "无标题 - Notepad", "Debugging Skydiev Maclaw ...", "MaClaw"} {
		if skydiveIsSelfHUDWindow(other) {
			t.Errorf("skydiveIsSelfHUDWindow(%q) = true, want false", other)
		}
	}
}

func TestSkydiveFinishUtterance_NoiseDoesNotCorruptGoalOrInFlightState(t *testing.T) {
	app := skydiveV6Arm(t)
	oldAt := time.Now().Add(-5 * time.Minute)
	skydiveRT.mu.Lock()
	skydiveRT.goal = "打开记事本"
	skydiveRT.utteranceAt = oldAt
	skydiveRT.noopStreak = 3
	skydiveRT.voiceRunning = true
	skydiveRT.voiceActiveKey = "打开记事本"
	skydiveRT.mu.Unlock()
	t.Cleanup(func() {
		skydiveRT.mu.Lock()
		skydiveRT.voiceRunning = false
		skydiveRT.voiceActiveKey = ""
		skydiveRT.mu.Unlock()
	})

	for _, noise := range []string{"", "嗯。", "The.", "打开."} {
		if err := app.SkydiveFinishUtterance(noise); err != nil {
			t.Fatalf("SkydiveFinishUtterance(%q) err = %v", noise, err)
		}
	}
	skydiveRT.mu.Lock()
	gotAt := skydiveRT.utteranceAt
	gotStreak := skydiveRT.noopStreak
	gotGoal := skydiveRT.goal
	skydiveRT.mu.Unlock()
	if !gotAt.Equal(oldAt) {
		t.Fatalf("noise finish during voice refreshed utteranceAt from %v to %v", oldAt, gotAt)
	}
	if gotStreak != 3 {
		t.Fatalf("noise finish during voice reset noopStreak to %d, want 3", gotStreak)
	}
	if gotGoal != "打开记事本" {
		t.Fatalf("noise finish corrupted goal to %q, want %q", gotGoal, "打开记事本")
	}

	// Even when idle, noise finishes must never overwrite goal.
	skydiveRT.mu.Lock()
	skydiveRT.voiceRunning = false
	skydiveRT.voiceActiveKey = ""
	skydiveRT.mu.Unlock()
	if err := app.SkydiveFinishUtterance("打开."); err != nil {
		t.Fatalf("SkydiveFinishUtterance(idle bare verb) err = %v", err)
	}
	skydiveRT.mu.Lock()
	gotGoal = skydiveRT.goal
	skydiveRT.mu.Unlock()
	if gotGoal != "打开记事本" {
		t.Fatalf("idle noise finish corrupted goal to %q, want %q", gotGoal, "打开记事本")
	}
}

func TestSkydiveWorkCardDefaultTopRightCompact(t *testing.T) {
	if got := skydiveWorkPositionModeGet(); got != skydiveWorkPositionTopRight {
		t.Fatalf("default work card position = %q, want %q", got, skydiveWorkPositionTopRight)
	}
	if !skydiveWorkCompactGet() {
		t.Fatal("default work card compact = false, want true")
	}
	w, h := skydiveWorkCardSize(true)
	x, y, ok := skydiveWorkPlacement(skydiveWorkPositionTopRight, nil, 1920, 1080, 100, 100, 1200, 800, w, h)
	if !ok {
		t.Fatal("skydiveWorkPlacement(top_right) returned ok=false")
	}
	if x != 1920-w-16 || y != 16 {
		t.Fatalf("top_right placement = (%d,%d), want (%d,%d)", x, y, 1920-w-16, 16)
	}
}

func TestSkydivePromptHidesZoomWithoutImage(t *testing.T) {
	noImgVoice := skydiveVoicePromptWithVision("打开计算器", false)
	if strings.Contains(noImgVoice, "zoom ") {
		t.Fatalf("voice prompt without image must not advertise zoom: %s", noImgVoice)
	}
	noImgWake := skydiveWakePromptWithVision(false)
	if strings.Contains(noImgWake, "zoom ") {
		t.Fatalf("wake prompt without image must not advertise zoom: %s", noImgWake)
	}
	withImgVoice := skydiveVoicePromptWithVision("打开计算器", true)
	if !strings.Contains(withImgVoice, "zoom ") {
		t.Fatalf("voice prompt with image should advertise zoom")
	}
}

func TestSkydiveBareVerbFragmentsIgnoredAsNoise(t *testing.T) {
	for _, frag := range []string{"打开.", "打开。", "关闭", "输入", "open"} {
		if !skydivePartialTextIsNoise(skydivePartialTextKey(frag)) {
			t.Errorf("bare verb fragment %q should be treated as noise", frag)
		}
	}
	if skydivePartialTextIsNoise(skydivePartialTextKey("打开记事本。")) {
		t.Error("complete command '打开记事本。' must not be treated as noise")
	}
	for _, alias := range []string{"记事本", "记事板", "记事版", "计事本"} {
		if got := skydiveResolveAppAlias(alias); got != "notepad.exe" {
			t.Errorf("skydiveResolveAppAlias(%q) = %q, want notepad.exe", alias, got)
		}
	}
}
