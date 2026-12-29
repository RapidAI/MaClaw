package guiapp

import (
	"context"
	"log"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

var (
	skydiveVisionProbeMu      sync.Mutex
	skydiveVisionProbeAttempt = map[string]bool{}
	skydiveVisionProbeFn      = probeVisionSupportContext
)

func skydiveVisionProbeKey(providerID, model string) string {
	return strings.ToLower(strings.TrimSpace(providerID)) + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

// skydiveMaybeProbeVisionAsync detects the vision capability of a Skydive
// model whose provider has never probed that specific model ID (for example,
// when the Skydive profile overrides a provider's default model). Without
// this, ProviderVisionDecision reports known=false/probe=true and runtime
// resolution silently collapses unknown into SupportsVision=false, starving
// capable multimodal models of screenshots and disabling pixel actions.
func skydiveMaybeProbeVisionAsync(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig) {
	if a == nil {
		return
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" || strings.TrimSpace(cfg.URL) == "" {
		return
	}
	if isACPLLMConfig(cfg) || cfg.IsGoogleProtocol() || cfg.IsGoogleInteractionsProtocol() {
		return
	}
	if testing.Testing() && skydiveVisionProbeFn == nil {
		return
	}
	providers := a.GetMaclawLLMProviders().Providers
	var matched corelib.MaclawLLMProvider
	found := false
	if pid := strings.TrimSpace(cfg.ProviderID); pid != "" {
		matched, found = resolveMaclawLLMProviderByID(providers, pid)
	}
	if !found && strings.TrimSpace(cfg.ProviderName) != "" {
		for _, p := range providers {
			if visionProbeProviderMatchName(p, cfg.ProviderName) {
				matched = p
				found = true
				break
			}
		}
	}
	if !found || matched.IsHubService {
		return
	}
	_, _, shouldProbe := corelib.ProviderVisionDecision(matched, model)
	if !shouldProbe {
		return
	}
	providerID := maclawLLMProviderIDForRead(matched)
	key := skydiveVisionProbeKey(providerID, model)
	skydiveVisionProbeMu.Lock()
	if skydiveVisionProbeAttempt[key] {
		skydiveVisionProbeMu.Unlock()
		return
	}
	skydiveVisionProbeAttempt[key] = true
	skydiveVisionProbeMu.Unlock()

	probeFn := skydiveVisionProbeFn
	if probeFn == nil {
		return
	}
	// Cap reasoning effort during vision probing so thinking-by-default models
	// (e.g. deepseek-v4.1-flash) do not stall past the 30s probe timeout and
	// return inconclusive instead of persisting their true capability.
	probeCfg := skydiveApplyFastReasoningEffort(cfg)
	providerName := matched.Name
	go func() {
		log.Printf("[skydive] vision_probe start provider=%q model=%q", providerName, model)
		result := probeFn(ctx, probeCfg)
		if result == visionProbeInconclusive {
			// Allow a retry on a later arm after transient network/provider issues.
			skydiveVisionProbeMu.Lock()
			delete(skydiveVisionProbeAttempt, key)
			skydiveVisionProbeMu.Unlock()
			log.Printf("[skydive] vision_probe inconclusive provider=%q model=%q", providerName, model)
			return
		}
		supported := result == visionProbeSupported
		if err := a.saveVisionProbeResult(providerID, providerName, model, supported); err != nil {
			skydiveVisionProbeMu.Lock()
			delete(skydiveVisionProbeAttempt, key)
			skydiveVisionProbeMu.Unlock()
			log.Printf("[skydive] vision_probe persist failed provider=%q model=%q supported=%t err=%v", providerName, model, supported, err)
			return
		}
		log.Printf("[skydive] vision_probe done provider=%q model=%q supported=%t", providerName, model, supported)
	}()
}
