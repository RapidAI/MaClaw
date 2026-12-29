package guiapp

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func resetResolvedModelVisionProbeTestState(t *testing.T, fn func(context.Context, corelib.MaclawLLMConfig) visionProbeResult) {
	t.Helper()
	prevFn := resolvedModelVisionProbeFn
	prevAllow := resolvedModelVisionProbeAllowInTests
	resolvedModelVisionProbeMu.Lock()
	prevAttempts := resolvedModelVisionProbeAttempt
	resolvedModelVisionProbeAttempt = map[string]bool{}
	resolvedModelVisionProbeMu.Unlock()
	resolvedModelVisionProbeFn = fn
	resolvedModelVisionProbeAllowInTests = true
	t.Cleanup(func() {
		resolvedModelVisionProbeMu.Lock()
		resolvedModelVisionProbeFn = prevFn
		resolvedModelVisionProbeAttempt = prevAttempts
		resolvedModelVisionProbeMu.Unlock()
		resolvedModelVisionProbeAllowInTests = prevAllow
	})
}

func seedUnknownVisionProviderForTest(t *testing.T) (*App, corelib.MaclawLLMProvider) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	provider := corelib.MaclawLLMProvider{
		ID:                   "llmp_codegen",
		Name:                 "CodeGen",
		URL:                  "https://codegen.example/api/v1",
		Model:                "vendor/deepseek-v4-flash",
		Models:               []string{"vendor/deepseek-v4-flash", "deepseek-flash"},
		ConnectionTestPassed: true,
		IsCustom:             true,
		VisionModels:         []string{"deepseek-flash"},
		VisionTestedModels:   []string{"deepseek-flash"},
	}
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders:       []corelib.MaclawLLMProvider{provider},
		MaclawLLMCurrentProvider: "CodeGen",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "llmp_codegen", Model: "vendor/deepseek-v4-flash"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return app, provider
}

func waitForPersistedModelVision(t *testing.T, app *App, model string, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		provider, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
		if ok {
			sees, known, probe := corelib.ProviderVisionDecision(provider, model)
			if sees == want && known && !probe {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("model %q vision verdict was not persisted as %v", model, want)
}

func TestResolveMaclawLLMProfileProbesUnknownModelVision(t *testing.T) {
	app, _ := seedUnknownVisionProviderForTest(t)

	var calls atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	done := make(chan struct{}, 2)
	resetResolvedModelVisionProbeTestState(t, func(_ context.Context, cfg corelib.MaclawLLMConfig) visionProbeResult {
		calls.Add(1)
		if cfg.Model != "vendor/deepseek-v4-flash" {
			t.Errorf("probe model = %q, want vendor/deepseek-v4-flash", cfg.Model)
		}
		started <- struct{}{}
		<-release
		done <- struct{}{}
		return visionProbeSupported
	})

	resolved, err := app.ResolveMaclawLLMProfile(maclawLLMProfileAssistant)
	if err != nil {
		t.Fatalf("ResolveMaclawLLMProfile: %v", err)
	}
	if resolved.Model != "vendor/deepseek-v4-flash" || resolved.SupportsVision {
		t.Fatalf("resolved = model:%q vision:%v, want unknown false", resolved.Model, resolved.SupportsVision)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("auto vision probe did not start")
	}
	// A second resolution while the first probe is in flight dedupes.
	if _, err := app.ResolveMaclawLLMProfile(maclawLLMProfileAssistant); err != nil {
		t.Fatalf("second ResolveMaclawLLMProfile: %v", err)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("auto vision probe did not finish")
	}
	waitForPersistedModelVision(t, app, "vendor/deepseek-v4-flash", true)

	after, err := app.ResolveMaclawLLMProfile(maclawLLMProfileAssistant)
	if err != nil {
		t.Fatalf("ResolveMaclawLLMProfile after probe: %v", err)
	}
	if !after.SupportsVision {
		t.Fatal("persisted vision verdict was not read by the next resolution")
	}
	// A persisted verdict is known now; resolution must not probe again.
	if _, err := app.ResolveMaclawLLMProfile(maclawLLMProfileAssistant); err != nil {
		t.Fatalf("ResolveMaclawLLMProfile after verdict: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("probe calls = %d, want 1 after a persisted verdict", got)
	}
}

func TestMaybeProbeResolvedModelVisionSkipsNonProbeableProtocols(t *testing.T) {
	app, _ := seedUnknownVisionProviderForTest(t)
	base, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
	if !ok {
		t.Fatal("seeded provider missing")
	}
	var calls atomic.Int32
	resetResolvedModelVisionProbeTestState(t, func(context.Context, corelib.MaclawLLMConfig) visionProbeResult {
		calls.Add(1)
		return visionProbeSupported
	})
	for _, protocol := range []string{"google", "gemini", "google_interactions", "acp"} {
		provider := base
		provider.Protocol = protocol
		resolved := app.materializeMaclawLLMProvider(provider)
		resolved.Model = "vendor/deepseek-v4-flash"
		app.maybeProbeResolvedModelVisionAsync(provider, resolved.Model, resolved)
	}
	time.Sleep(50 * time.Millisecond)
	if got := calls.Load(); got != 0 {
		t.Fatalf("probe calls = %d, want 0 for non-probeable protocols", got)
	}
}

func TestMaybeProbeResolvedModelVisionRetriesAfterInconclusive(t *testing.T) {
	app, provider := seedUnknownVisionProviderForTest(t)
	var calls atomic.Int32
	resetResolvedModelVisionProbeTestState(t, func(context.Context, corelib.MaclawLLMConfig) visionProbeResult {
		if calls.Add(1) == 1 {
			return visionProbeInconclusive
		}
		return visionProbeSupported
	})

	resolved := app.materializeMaclawLLMProvider(provider)
	resolved.Model = "vendor/deepseek-v4-flash"
	app.maybeProbeResolvedModelVisionAsync(provider, "vendor/deepseek-v4-flash", resolved)
	key := resolvedModelVisionProbeKey("llmp_codegen", "vendor/deepseek-v4-flash")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resolvedModelVisionProbeMu.Lock()
		still := resolvedModelVisionProbeAttempt[key]
		resolvedModelVisionProbeMu.Unlock()
		if !still {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.maybeProbeResolvedModelVisionAsync(provider, "vendor/deepseek-v4-flash", resolved)
	waitForPersistedModelVision(t, app, "vendor/deepseek-v4-flash", true)
	if got := calls.Load(); got != 2 {
		t.Fatalf("probe calls = %d, want 2 after an inconclusive result", got)
	}
}

func TestMaybeProbeResolvedModelVisionDiscardsStaleEndpointResult(t *testing.T) {
	app, provider := seedUnknownVisionProviderForTest(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	resetResolvedModelVisionProbeTestState(t, func(context.Context, corelib.MaclawLLMConfig) visionProbeResult {
		started <- struct{}{}
		<-release
		return visionProbeSupported
	})

	resolved := app.materializeMaclawLLMProvider(provider)
	resolved.Model = "vendor/deepseek-v4-flash"
	app.maybeProbeResolvedModelVisionAsync(provider, "vendor/deepseek-v4-flash", resolved)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("auto vision probe did not start")
	}
	// Repoint the provider while the probe is in flight: the old endpoint's
	// verdict must not be written onto the new endpoint.
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	for i := range cfg.MaclawLLMProviders {
		if cfg.MaclawLLMProviders[i].ID == "llmp_codegen" {
			cfg.MaclawLLMProviders[i].URL = "https://replacement.example/api/v1"
		}
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	close(release)
	key := resolvedModelVisionProbeKey("llmp_codegen", "vendor/deepseek-v4-flash")
	deadline := time.Now().Add(3 * time.Second)
	released := false
	for time.Now().Before(deadline) {
		resolvedModelVisionProbeMu.Lock()
		still := resolvedModelVisionProbeAttempt[key]
		resolvedModelVisionProbeMu.Unlock()
		if !still {
			released = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !released {
		t.Fatal("stale probe did not clear its in-flight slot")
	}
	after, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
	if !ok {
		t.Fatal("provider missing after repoint")
	}
	if sees, known, probe := corelib.ProviderVisionDecision(after, "vendor/deepseek-v4-flash"); sees || known || !probe {
		t.Fatalf("stale verdict persisted onto repointed endpoint: sees=%v known=%v probe=%v provider=%+v", sees, known, probe, after)
	}
}
