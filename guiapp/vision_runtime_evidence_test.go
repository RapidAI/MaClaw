package guiapp

import (
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestNoteRuntimeVisionRejectedPersistsNegativeEvidence(t *testing.T) {
	app, _ := seedUnknownVisionProviderForTest(t)
	model := "vendor/deepseek-v4-flash"

	// Before any evidence the model is unknown and probe-eligible.
	provider, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
	if !ok {
		t.Fatal("seeded provider missing")
	}
	if sees, known, probe := corelib.ProviderVisionDecision(provider, model); known || !probe || sees {
		t.Fatalf("before rejection decision = sees:%v known:%v probe:%v, want unknown probe-eligible", sees, known, probe)
	}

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

	// Repeated refusals for the same provider+model are one piece of evidence.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			noteRuntimeVisionRejected(corelib.MaclawLLMConfig{
				ProviderID:   "llmp_codegen",
				ProviderName: "CodeGen",
				Model:        model,
			})
		}()
	}
	wg.Wait()

	// The refusal becomes recorded negative evidence, not another unknown.
	deadline := time.Now().Add(3 * time.Second)
	for {
		provider, ok := resolveMaclawLLMProviderByID(app.GetMaclawLLMProviders().Providers, "llmp_codegen")
		if ok {
			sees, known, probe := corelib.ProviderVisionDecision(provider, model)
			if known && !sees && !probe {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("runtime rejection was not persisted for %q", model)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
