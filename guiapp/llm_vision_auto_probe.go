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
	resolvedModelVisionProbeMu           sync.Mutex
	resolvedModelVisionProbeAttempt      = map[string]bool{}
	resolvedModelVisionProbeFn           = probeResolvedModelVision
	resolvedModelVisionProbeAllowInTests bool
)

func resolvedModelVisionProbeKey(providerID, model string) string {
	return strings.ToLower(strings.TrimSpace(providerID)) + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

func probeResolvedModelVision(ctx context.Context, cfg corelib.MaclawLLMConfig) visionProbeResult {
	if cfg.IsResponsesAPI() {
		return probeVisionResponsesAPIContext(ctx, cfg)
	}
	return probeVisionSupportContext(ctx, cfg)
}

func clearResolvedModelVisionProbeAttempt(key string) {
	resolvedModelVisionProbeMu.Lock()
	delete(resolvedModelVisionProbeAttempt, key)
	resolvedModelVisionProbeMu.Unlock()
}

// maybeProbeResolvedModelVisionAsync probes once when the model that was just
// resolved has no recorded vision verdict. The probe sends the real image
// through the normal request builder and persists the outcome, so a new or
// changed model becomes image-capable without a model-name allowlist or a
// manual Test & Save. Unknown never blocks the current turn: the model runs
// text/OCR until the persisted verdict is read on the next resolution.
func (a *App) maybeProbeResolvedModelVisionAsync(provider corelib.MaclawLLMProvider, model string, resolved corelib.MaclawLLMConfig) {
	if a == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" || strings.TrimSpace(resolved.URL) == "" || provider.IsHubService {
		return
	}
	// The probe speaks the OpenAI chat or Anthropic messages wire. ACP/CLI
	// providers and Google wires would only produce a repeating inconclusive
	// request on every resolution, so leave their verdicts untouched.
	if isACPLLMProvider(provider) || resolved.IsGoogleProtocol() || resolved.IsGoogleInteractionsProtocol() {
		return
	}
	if !provider.ConnectionTestPassed {
		return
	}
	if testing.Testing() && !resolvedModelVisionProbeAllowInTests {
		return
	}
	_, known, shouldProbe := corelib.ProviderVisionDecision(provider, model)
	if known || !shouldProbe {
		return
	}
	providerID := maclawLLMProviderIDForRead(provider)
	key := resolvedModelVisionProbeKey(providerID, model)
	resolvedModelVisionProbeMu.Lock()
	if resolvedModelVisionProbeAttempt[key] {
		resolvedModelVisionProbeMu.Unlock()
		return
	}
	resolvedModelVisionProbeAttempt[key] = true
	probeFn := resolvedModelVisionProbeFn
	resolvedModelVisionProbeMu.Unlock()
	if probeFn == nil {
		clearResolvedModelVisionProbeAttempt(key)
		return
	}
	// Cap reasoning effort so a thinking-by-default model answers the probe
	// before its timeout instead of stalling on unbounded reasoning.
	probeCfg := skydiveApplyFastReasoningEffort(resolved)
	probeCfg.Model = model
	probeCfg.SupportsVision = false
	providerName := provider.Name
	launchURL, launchProtocol, launchWireAPI := provider.URL, provider.Protocol, provider.WireAPI
	go func() {
		log.Printf("[LLM] vision_probe start provider=%q model=%q", providerName, model)
		result := probeFn(context.Background(), probeCfg)
		if result == visionProbeInconclusive {
			clearResolvedModelVisionProbeAttempt(key)
			log.Printf("[LLM] vision_probe inconclusive provider=%q model=%q", providerName, model)
			return
		}
		supported := result == visionProbeSupported
		// The probe answered with the endpoint captured at resolution time. If
		// the operator repointed the provider while it was in flight, that
		// verdict describes the old endpoint and must not be stored on the new
		// configuration; freeing the slot lets the next resolution re-probe.
		if !a.visionProbeEndpointStillCurrent(providerID, providerName, launchURL, launchProtocol, launchWireAPI) {
			clearResolvedModelVisionProbeAttempt(key)
			log.Printf("[LLM] vision_probe discarded provider=%q model=%q: provider endpoint changed", providerName, model)
			return
		}
		if err := a.saveVisionProbeResult(providerID, providerName, model, supported); err != nil {
			clearResolvedModelVisionProbeAttempt(key)
			log.Printf("[LLM] vision_probe persist failed provider=%q model=%q supported=%t err=%v", providerName, model, supported, err)
			return
		}
		// Once the verdict is persisted the model is known and the known
		// check stops further probes. Drop the dedupe entry so a later
		// provider edit that clears the verdict can probe again without a
		// restart.
		clearResolvedModelVisionProbeAttempt(key)
		log.Printf("[LLM] vision_probe done provider=%q model=%q supported=%t", providerName, model, supported)
	}()
}

func visionProbeEndpointKey(url, protocol, wireAPI string) (string, string, string) {
	return strings.TrimRight(strings.TrimSpace(url), "/"),
		strings.ToLower(strings.TrimSpace(protocol)),
		strings.ToLower(strings.TrimSpace(wireAPI))
}

// visionProbeEndpointStillCurrent reports whether the provider row the async
// probe was launched for still points at the same wire endpoint. A result from
// a replaced endpoint is discarded instead of stamped onto the new provider.
func (a *App) visionProbeEndpointStillCurrent(providerID, providerName, url, protocol, wireAPI string) bool {
	if a == nil {
		return false
	}
	wantURL, wantProtocol, wantWireAPI := visionProbeEndpointKey(url, protocol, wireAPI)
	data := a.GetMaclawLLMProviders()
	var matched *corelib.MaclawLLMProvider
	if providerID != "" {
		for i := range data.Providers {
			if visionProbeProviderMatchID(data.Providers[i], providerID) {
				matched = &data.Providers[i]
				break
			}
		}
	}
	if matched == nil && providerName != "" {
		for i := range data.Providers {
			if visionProbeProviderMatchName(data.Providers[i], providerName) {
				matched = &data.Providers[i]
				break
			}
		}
	}
	if matched == nil {
		return false
	}
	gotURL, gotProtocol, gotWireAPI := visionProbeEndpointKey(matched.URL, matched.Protocol, matched.WireAPI)
	return gotURL == wantURL && gotProtocol == wantProtocol && gotWireAPI == wantWireAPI
}
