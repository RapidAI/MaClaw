package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// BubaoModelChoice is the model 布宝 will call. Official auto is the
// default. FellBack is true only when a non-hub pin could not be used.
type BubaoModelChoice struct {
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	Model        string `json:"model"`
	Official     bool   `json:"official"`
	FellBack     bool   `json:"fell_back"`
}

func bubaoChoiceMap(choice BubaoModelChoice) map[string]any {
	return map[string]any{
		"provider_id":   choice.ProviderID,
		"provider_name": choice.ProviderName,
		"model":         choice.Model,
		"official":      choice.Official,
		"fell_back":     choice.FellBack,
	}
}

func bubaoNamedHub(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	if isHubServiceProviderName(name) {
		return true
	}
	return strings.EqualFold(name, agentservice.OfficialHubLLMProviderName)
}

func bubaoProviderIsHub(provider corelib.MaclawLLMProvider) bool {
	return provider.IsHubService || bubaoNamedHub(provider.Name)
}

func bubaoIDIsHub(providers []corelib.MaclawLLMProvider, providerID string) bool {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return false
	}
	if provider, ok := resolveMaclawLLMProviderByID(providers, providerID); ok {
		return bubaoProviderIsHub(provider)
	}
	return bubaoNamedHub(providerID)
}

func bubaoHubProvider(providers []corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool) {
	for _, provider := range providers {
		if bubaoProviderIsHub(provider) {
			return provider, true
		}
	}
	return corelib.MaclawLLMProvider{}, false
}

func bubaoOfficialChoice(providers []corelib.MaclawLLMProvider, model string, fellBack bool) BubaoModelChoice {
	if model == "" {
		model = "auto"
	}
	if provider, ok := bubaoHubProvider(providers); ok {
		name := strings.TrimSpace(provider.Name)
		if name == "" {
			name = "MaClaw 官方"
		}
		return BubaoModelChoice{
			ProviderID:   maclawLLMProviderIDForRead(provider),
			ProviderName: name,
			Model:        model,
			Official:     true,
			FellBack:     fellBack,
		}
	}
	return BubaoModelChoice{
		ProviderName: "MaClaw 官方",
		Model:        model,
		Official:     true,
		FellBack:     fellBack,
	}
}

// ResolveBubaoAssistantModel picks 布宝's model. A nil or official-auto row
// stays on MaClaw official auto. A hub band such as high stays on that band
// even when the service is rate-limited. A different provider is used only
// while it is ready; rate-limit, unavailability, or a missing provider falls
// back to official auto. The profile pointer is never rewritten.
func ResolveBubaoAssistantModel(profile *corelib.MaclawLLMProfile, providers []corelib.MaclawLLMProvider, availability string) BubaoModelChoice {
	if profile == nil {
		return bubaoOfficialChoice(providers, "auto", false)
	}
	providerID := strings.TrimSpace(profile.ProviderID)
	model := strings.TrimSpace(profile.Model)
	if providerID == "" && (model == "" || strings.EqualFold(model, "auto")) {
		return bubaoOfficialChoice(providers, "auto", false)
	}
	if bubaoIDIsHub(providers, providerID) {
		kept := model
		if kept == "" {
			kept = "auto"
		}
		return bubaoOfficialChoice(providers, kept, false)
	}
	ready := availability == "" || availability == "ready"
	if ready && providerID != "" && model != "" {
		if provider, ok := resolveMaclawLLMProviderByID(providers, providerID); ok {
			return BubaoModelChoice{
				ProviderID:   maclawLLMProviderIDForRead(provider),
				ProviderName: strings.TrimSpace(provider.Name),
				Model:        model,
				Official:     false,
				FellBack:     false,
			}
		}
	}
	return bubaoOfficialChoice(providers, "auto", true)
}

// ResolveBubaoAssistantModel loads the saved 布宝 row and resolves it.
// A nil App answers official auto and does not call LoadConfig.
func (a *App) ResolveBubaoAssistantModel(availability string) (map[string]any, error) {
	if a == nil {
		return bubaoChoiceMap(ResolveBubaoAssistantModel(nil, nil, availability)), nil
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}
	var profile *corelib.MaclawLLMProfile
	providers := cfg.MaclawLLMProviders
	if cfg.MaclawLLMProfiles != nil {
		profile = cfg.MaclawLLMProfiles.Bubao
	}
	// 助手模型优先级：模型搭配 pairing.assistant → 原有 pin → 官方 auto。
	return bubaoChoiceMap(ResolveBubaoPairingAssistantModel(cfg.BubaoModelPairing, profile, providers, availability)), nil
}

// normalizeBubaoProfile drops an official-auto row so an untouched save
// stays nil. A hub band other than auto, and any other provider, is kept.
// InheritAssistant is always cleared: 布宝 does not follow 会话 Agent.
func normalizeBubaoProfile(profile *corelib.MaclawLLMProfile, providers []corelib.MaclawLLMProvider) *corelib.MaclawLLMProfile {
	if profile == nil {
		return nil
	}
	providerID := strings.TrimSpace(profile.ProviderID)
	model := strings.TrimSpace(profile.Model)
	if providerID == "" && (model == "" || strings.EqualFold(model, "auto")) {
		return nil
	}
	if bubaoIDIsHub(providers, providerID) && strings.EqualFold(model, "auto") {
		return nil
	}
	return &corelib.MaclawLLMProfile{
		ProviderID:       providerID,
		Model:            model,
		InheritAssistant: false,
	}
}
