package guiapp

import (
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// A model that actually refuses an image at runtime is evidence about the
// model, not only about this turn. The probe can be fooled by a gateway that
// accepts the tiny probe image yet rejects real screenshots, and a model can
// be swapped behind the same name. Recording the refusal into the provider's
// tested-model record makes the next turn resolve the model as unsupported
// and use the OCR path instead of paying for another rejected image call.
// Unknown stays unknown: only an explicit refusal (llm.ImageInputRejected)
// reaches agent.NoteVisionRejected; transport/quota errors do not.
var (
	visionRuntimeEvidenceApp atomic.Pointer[App]
	visionRuntimeEvidenceMu  sync.Mutex
	// Pending keys dedupe concurrent refusals for one provider+model so a
	// burst of rejected calls does not race the config store.
	visionRuntimeEvidencePending = map[string]bool{}
	// Tests run with the hook disabled by default; this flag enables it.
	visionRuntimeEvidenceAllowInTests bool
)

func init() {
	agent.NoteVisionRejected = noteRuntimeVisionRejected
}

func visionRuntimeEvidenceKey(providerID, providerName, model string) string {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	if provider == "" {
		provider = "name:" + strings.ToLower(strings.TrimSpace(providerName))
	}
	return provider + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

func clearVisionRuntimeEvidencePending(providerID, providerName, model string) {
	visionRuntimeEvidenceMu.Lock()
	delete(visionRuntimeEvidencePending, visionRuntimeEvidenceKey(providerID, providerName, model))
	if strings.TrimSpace(providerID) != "" && strings.TrimSpace(providerName) != "" {
		delete(visionRuntimeEvidencePending, visionRuntimeEvidenceKey("", providerName, model))
	}
	visionRuntimeEvidenceMu.Unlock()
}

func currentVisionRuntimeEvidenceApp() *App {
	return visionRuntimeEvidenceApp.Load()
}

func noteRuntimeVisionRejected(cfg corelib.MaclawLLMConfig) {
	if testing.Testing() && !visionRuntimeEvidenceAllowInTests {
		return
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return
	}
	providerID := strings.TrimSpace(cfg.ProviderID)
	providerName := strings.TrimSpace(cfg.ProviderName)
	if providerID == "" && providerName == "" {
		return
	}
	app := currentVisionRuntimeEvidenceApp()
	if app == nil {
		return
	}
	key := visionRuntimeEvidenceKey(providerID, providerName, model)
	visionRuntimeEvidenceMu.Lock()
	if visionRuntimeEvidencePending[key] {
		visionRuntimeEvidenceMu.Unlock()
		return
	}
	visionRuntimeEvidencePending[key] = true
	visionRuntimeEvidenceMu.Unlock()
	go func() {
		if err := app.saveVisionProbeResult(providerID, providerName, model, false); err != nil {
			visionRuntimeEvidenceMu.Lock()
			delete(visionRuntimeEvidencePending, key)
			visionRuntimeEvidenceMu.Unlock()
			log.Printf("[LLM] runtime image rejection persist failed provider=%q model=%q err=%v", providerName, model, err)
			return
		}
		// The write is done, so the burst dedupe no longer needs this key.
		// If the negative verdict is later cleared or re-probed inconclusive,
		// the next real refusal must be able to record evidence again.
		visionRuntimeEvidenceMu.Lock()
		delete(visionRuntimeEvidencePending, key)
		visionRuntimeEvidenceMu.Unlock()
		log.Printf("[LLM] runtime image rejection recorded provider=%q model=%q; later turns use the OCR path", providerName, model)
	}()
}
