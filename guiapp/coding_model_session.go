package guiapp

import (
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// resolveCodingRoleConfig materializes the winning slot. A pair that cannot
// be built is dropped and the remaining layers are resolved again, so a
// missing provider falls through to the next layer.
func (a *App) resolveCodingRoleConfig(role string, layers []CodingModelLayer) corelib.MaclawLLMConfig {
	if a == nil {
		return corelib.MaclawLLMConfig{}
	}
	for attempt := 0; attempt < 8; attempt++ {
		choice := ResolveCodingModel(role, layers...)
		if strings.TrimSpace(choice.Provider) == "" || strings.TrimSpace(choice.Model) == "" {
			return corelib.MaclawLLMConfig{}
		}
		cfg, ok := a.materializeCodingChoice(choice)
		if ok {
			return cfg
		}
		log.Printf("[LLM] coding %s model %s/%s unavailable, following the next layer", choice.Layer, choice.Provider, choice.Model)
		next := dropCodingModelChoice(layers, choice, role)
		if len(next) == len(layers) && codingLayersEqual(next, layers) {
			return corelib.MaclawLLMConfig{}
		}
		layers = next
	}
	return corelib.MaclawLLMConfig{}
}

// codingConfigSameModel compares materialized pairs by endpoint and model,
// the facts that decide whether a review is independent.
func codingConfigSameModel(a, b corelib.MaclawLLMConfig) bool {
	au, bu := strings.TrimSpace(a.URL), strings.TrimSpace(b.URL)
	am, bm := strings.TrimSpace(a.Model), strings.TrimSpace(b.Model)
	if au == "" || bu == "" || am == "" || bm == "" {
		return false
	}
	return strings.EqualFold(au, bu) && strings.EqualFold(am, bm)
}

// codingRoleLayer names the pin layer that supplied the role model.
func (h *IMMessageHandler) codingRoleLayer(userID, role string) string {
	if h == nil || h.app == nil {
		return ""
	}
	choice := ResolveCodingModel(role, h.app.codingSessionLayers(strings.TrimSpace(userID), false)...)
	return strings.TrimSpace(choice.Layer)
}

// codingRolesDistinct is the runtime fact: true only when both roles
// materialize and differ on endpoint or model. Same pair, follow, missing
// endpoint or missing model all report false (not independent).
func (h *IMMessageHandler) codingRolesDistinct(userID string) bool {
	if h == nil {
		return false
	}
	review := h.resolveCodingSessionRole(userID, codingModelRoleReview, false)
	coding := h.resolveCodingSessionRole(userID, codingModelRoleCoding, false)
	if strings.TrimSpace(review.URL) == "" || strings.TrimSpace(review.Model) == "" ||
		strings.TrimSpace(coding.URL) == "" || strings.TrimSpace(coding.Model) == "" {
		return false
	}
	return !codingConfigSameModel(review, coding)
}

func codingLayersEqual(a, b []CodingModelLayer) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Review != b[i].Review || a[i].Coding != b[i].Coding {
			return false
		}
	}
	return true
}

func (a *App) materializeCodingChoice(choice CodingModelChoice) (corelib.MaclawLLMConfig, bool) {
	if choice.ByName {
		cfg, ok := a.mcpMaterializeNamedModel(choice.Provider, choice.Model)
		if !ok || strings.TrimSpace(cfg.Model) == "" {
			return corelib.MaclawLLMConfig{}, false
		}
		cfg.Profile = maclawLLMProfileCoding
		cfg.RouteSource = mcpCallerModelRoute
		return cfg, true
	}
	provider, ok := a.lookupTaskLLMProvider(choice.Provider)
	if !ok {
		return corelib.MaclawLLMConfig{}, false
	}
	cfg := a.materializeMaclawLLMSelection(maclawLLMProfileCoding, provider, choice.Model)
	if strings.TrimSpace(cfg.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return cfg, true
}

// codingSessionLayers is the live order for one coding session: this MCP
// round, then the task pin (persisted, then the in-memory MCP pin for a role
// the persisted pin left empty), then model assignment.
func (a *App) codingSessionLayers(userID string, noInit bool) []CodingModelLayer {
	if a == nil {
		return nil
	}
	var layers []CodingModelLayer
	if layer, ok := a.codingRoundLayer(userID); ok {
		layers = append(layers, layer)
	}
	path := projectPathFromSessionOwnerID(userID)
	if layer, ok := a.codingTaskLayer(path, noInit, true); ok {
		layers = append(layers, layer)
	}
	if layer, ok := a.codingAssignmentLayer(); ok {
		layers = append(layers, layer)
	}
	return layers
}

// codingPersistedLayers is the composer order. The live MCP round and the
// in-memory pin are not part of the stored task choice.
func (a *App) codingPersistedLayers(projectPath string, noInit bool) []CodingModelLayer {
	if a == nil {
		return nil
	}
	var layers []CodingModelLayer
	if layer, ok := a.codingTaskLayer(projectPath, noInit, false); ok {
		layers = append(layers, layer)
	}
	if layer, ok := a.codingAssignmentLayer(); ok {
		layers = append(layers, layer)
	}
	return layers
}

func (a *App) codingRoundLayer(userID string) (CodingModelLayer, bool) {
	path := projectPathFromSessionOwnerID(strings.TrimSpace(userID))
	if a == nil || path == "" {
		return CodingModelLayer{}, false
	}
	a.mcpRunsMu.Lock()
	rec := a.mcpRuns[path]
	var provider, model, codingProvider, codingModel string
	if rec != nil {
		provider = firstNonEmpty(rec.ProviderEffective, rec.Provider)
		model = firstNonEmpty(rec.ModelEffective, rec.Model)
		codingProvider = firstNonEmpty(rec.CodingProviderEffective, rec.CodingProvider)
		codingModel = firstNonEmpty(rec.CodingModelEffective, rec.CodingModel)
	}
	a.mcpRunsMu.Unlock()
	review := codingModelSlot(provider, model, true)
	coding := codingModelSlot(codingProvider, codingModel, true)
	if !review.Set && !coding.Set {
		return CodingModelLayer{}, false
	}
	return CodingModelLayer{Name: codingModelLayerRound, Review: review, Coding: coding}, true
}

func (a *App) codingTaskLayer(projectPath string, noInit, includeMemory bool) (CodingModelLayer, bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return CodingModelLayer{}, false
	}
	var reviewID, reviewModel, codingID, codingModel string
	var reviewPinned, codingPinned bool
	if noInit {
		reviewID, reviewModel, reviewPinned = a.readTaskLLMPinIfStoreOpen(projectPath)
		codingID, codingModel, codingPinned = a.readTaskCodingLLMPinIfStoreOpen(projectPath)
	} else {
		reviewID, reviewModel, reviewPinned = a.readTaskLLMPin(projectPath)
		codingID, codingModel, codingPinned = a.readTaskCodingLLMPin(projectPath)
	}
	review := CodingModelSlot{}
	if reviewPinned {
		review = codingModelSlot(reviewID, reviewModel, false)
	}
	coding := CodingModelSlot{}
	if codingPinned {
		coding = codingModelSlot(codingID, codingModel, false)
	}
	if includeMemory {
		if pin, ok := a.mcpPinNames(projectPath); ok {
			if !review.Set {
				review = codingModelSlot(pin.ProviderName, pin.Model, true)
			}
			if !coding.Set && pin.CodingSet {
				coding = codingModelSlot(pin.CodingProviderName, pin.CodingModel, true)
			}
		}
	}
	if !review.Set && !coding.Set {
		return CodingModelLayer{}, false
	}
	return CodingModelLayer{Name: codingModelLayerTask, Review: review, Coding: coding}, true
}

// codingAssignmentLayer is the model-assignment row. Coding is the primary
// programming pick: a pinned CodingImplement wins, an empty one follows the
// assistant. A pinned review row (Coding with inherit_assistant false) is
// explicit; when the operator inherits the assistant the review slot stays
// unset here so the resolver's follow rule makes review follow coding — a
// materialize failure then drops the coding slot and review falls through,
// which is exactly the follow behavior the failure path wants.
func (a *App) codingAssignmentLayer() (CodingModelLayer, bool) {
	if a == nil {
		return CodingModelLayer{}, false
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return CodingModelLayer{}, false
	}
	loaded := a.maclawLLMProvidersFromConfig(&cfg)
	profiles, err := effectiveMaclawLLMProfiles(cfg, loaded.Providers, loaded.Current)
	if err != nil {
		return CodingModelLayer{}, false
	}
	coding := codingModelSlot(profiles.CodingImplement.ProviderID, profiles.CodingImplement.Model, false)
	review := CodingModelSlot{}
	if !profiles.Coding.InheritAssistant {
		review = codingModelSlot(profiles.Coding.ProviderID, profiles.Coding.Model, false)
	}
	if !coding.Set {
		if resolved, _, resolveErr := a.materializeEffectiveMaclawLLMProfile(maclawLLMProfileAssistant, cfg, loaded.Providers, loaded.Current, profiles); resolveErr == nil {
			coding = codingModelSlot(resolved.ProviderID, resolved.Model, false)
		}
	}
	// Review stays unset when the row inherits the assistant: the resolver's
	// follow rule makes review track coding for this layer.
	if !review.Set && !coding.Set {
		return CodingModelLayer{}, false
	}
	return CodingModelLayer{Name: codingModelLayerAssignment, Review: review, Coding: coding}, true
}
