package guiapp

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestNoteRuntimeVisionRejectedRecordsAgainAfterEvidenceCleared(t *testing.T) {
	app, _ := seedUnknownVisionProviderForTest(t)
	model := "vendor/deepseek-v4-flash"

	prevAllow := visionRuntimeEvidenceAllowInTests
	visionRuntimeEvidenceAllowInTests = true
	prevApp := visionRuntimeEvidenceApp.Swap(app)
	visionRuntimeEvidenceMu.Lock()
	prevPending := visionRuntimeEvidencePending
	visionRuntimeEvidencePending = map[string]bool{}
	visionRuntimeEvidenceMu.Unlock()
	t.Cleanup(func() {
		visionRuntimeEvidenceApp.CompareAndSwap(app, prevApp)
		visionRuntimeEvidenceAllowInTests = prevAllow
		visionRuntimeEvidenceMu.Lock()
		visionRuntimeEvidencePending = prevPending
		visionRuntimeEvidenceMu.Unlock()
	})

	cfg := corelib.MaclawLLMConfig{ProviderID: "llmp_codegen", ProviderName: "CodeGen", Model: model}
	waitDecision := func(known, sees bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			provider, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
			if ok {
				s, k, probe := corelib.ProviderVisionDecision(provider, model)
				if k == known && s == sees && !probe {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("decision for %q did not become known=%v sees=%v", model, known, sees)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitPendingClear := func() {
		t.Helper()
		key := visionRuntimeEvidenceKey("llmp_codegen", "CodeGen", model)
		deadline := time.Now().Add(3 * time.Second)
		for {
			visionRuntimeEvidenceMu.Lock()
			pending := visionRuntimeEvidencePending[key]
			visionRuntimeEvidenceMu.Unlock()
			if !pending {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("runtime evidence dedupe key was not released after persist")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	noteRuntimeVisionRejected(cfg)
	waitDecision(true, false)
	waitPendingClear()

	// Clear the recorded negative; a later refusal must record fresh evidence.
	if _, err := app.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		for i := range cfg.MaclawLLMProviders {
			p := &cfg.MaclawLLMProviders[i]
			if p.ID == "llmp_codegen" {
				p.VisionTestedModels = nil
				p.VisionModels = nil
				p.SupportsVision = false
				// The default model's legacy boolean would otherwise read as a
				// known negative; an auto row makes it unknown/probe-eligible.
				p.VisionByModel = append(p.VisionByModel, corelib.ModelVision{Model: model, Override: "auto"})
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatalf("clear vision evidence: %v", err)
	}
	provider, _ := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
	if sees, known, probe := corelib.ProviderVisionDecision(provider, model); known || sees || !probe {
		t.Fatalf("cleared model should be unknown/probe, got sees:%v known:%v probe:%v", sees, known, probe)
	}

	noteRuntimeVisionRejected(cfg)
	waitDecision(true, false)
}
