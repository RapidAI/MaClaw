package guiapp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝模型搭配（P1-1）：把「助手模型 × 任务模型」保存成一组可复用的搭配。
//
// 预设只是**保存下来的组合标签**，不是按名字猜出来的型号：保存时写入的是
// 从已配置且可用服务商里选出的具体 {provider, model}。运行时只按这两半解析：
// 助手模型 pairing.assistant → MaclawLLMProfiles.Bubao pin → 官方 auto；
// 任务模型 输入区临时选择 → pairing.task → 应用当前服务商默认。
// 搭配只作用于布宝自己，不改全局默认模型。
const (
	bubaoModelPairingPresetQuick    = "quick"
	bubaoModelPairingPresetBalanced = "balanced"
	bubaoModelPairingPresetMax      = "max"
	bubaoModelPairingPresetCustom   = "custom"
)

func bubaoModelPairingPresetValid(preset string) bool {
	switch preset {
	case bubaoModelPairingPresetQuick, bubaoModelPairingPresetBalanced, bubaoModelPairingPresetMax, bubaoModelPairingPresetCustom:
		return true
	}
	return false
}

func normalizeBubaoModelPairing(p corelib.BubaoModelPairingConfig) corelib.BubaoModelPairingConfig {
	return corelib.BubaoModelPairingConfig{
		Preset: strings.ToLower(strings.TrimSpace(p.Preset)),
		Assistant: corelib.BubaoModelPairingEntry{
			Provider: strings.TrimSpace(p.Assistant.Provider),
			Model:    strings.TrimSpace(p.Assistant.Model),
		},
		Task: corelib.BubaoModelPairingEntry{
			Provider: strings.TrimSpace(p.Task.Provider),
			Model:    strings.TrimSpace(p.Task.Model),
		},
	}
}

// validateBubaoModelPairing checks the pairing shape. An empty pairing clears
// the saved value and is always allowed; otherwise the preset must be one of
// the four known labels and both halves must name something usable.
func validateBubaoModelPairing(p corelib.BubaoModelPairingConfig) error {
	p = normalizeBubaoModelPairing(p)
	if !p.Assigned() {
		return nil
	}
	if !bubaoModelPairingPresetValid(p.Preset) {
		return fmt.Errorf("bubao_model_pairing preset must be quick|balanced|max|custom, got %q", p.Preset)
	}
	if !p.Assistant.Assigned() {
		return fmt.Errorf("bubao_model_pairing requires an assistant provider/model")
	}
	if p.Assistant.Provider == "" && p.Assistant.Model != "" && !strings.EqualFold(p.Assistant.Model, "auto") {
		return fmt.Errorf("bubao_model_pairing assistant needs a provider")
	}
	if !p.Task.Assigned() {
		return fmt.Errorf("bubao_model_pairing requires a task provider/model")
	}
	if p.Task.Provider == "" {
		return fmt.Errorf("bubao_model_pairing task needs a provider")
	}
	return nil
}

// applyBubaoModelPairingPatch is the explicit PatchConfigFields branch for
// bubao_model_pairing. The structured field must validate through this branch
// (the generic schema branch would overwrite the struct without validation).
func applyBubaoModelPairingPatch(cfg *corelib.AppConfig, value interface{}) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	if value == nil {
		cfg.BubaoModelPairing = corelib.BubaoModelPairingConfig{}
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("config field %q has invalid value: %w", "bubao_model_pairing", err)
	}
	var next corelib.BubaoModelPairingConfig
	if err := json.Unmarshal(raw, &next); err != nil {
		return fmt.Errorf("config field %q must be an object: %w", "bubao_model_pairing", err)
	}
	next = normalizeBubaoModelPairing(next)
	if err := validateBubaoModelPairing(next); err != nil {
		return err
	}
	cfg.BubaoModelPairing = next
	return nil
}

// bubaoTaskModelPairingFunc returns the saved pairing during task dispatch.
// Tests replace it so dispatch resolution runs offline.
var bubaoTaskModelPairingFunc func(a *App) corelib.BubaoModelPairingConfig

func bubaoTaskModelPairingForApp(a *App) corelib.BubaoModelPairingConfig {
	if bubaoTaskModelPairingFunc != nil {
		return normalizeBubaoModelPairing(bubaoTaskModelPairingFunc(a))
	}
	if a == nil {
		return corelib.BubaoModelPairingConfig{}
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.BubaoModelPairingConfig{}
	}
	return normalizeBubaoModelPairing(cfg.BubaoModelPairing)
}

// bubaoFindProviderByIDOrName matches a stored provider string against the
// catalog by ID, legacy ID, or display name (case-insensitive).
func bubaoFindProviderByIDOrName(providers []corelib.MaclawLLMProvider, key string) (corelib.MaclawLLMProvider, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return corelib.MaclawLLMProvider{}, false
	}
	if row, ok := resolveMaclawLLMProviderByID(providers, key); ok {
		return row, true
	}
	for _, row := range providers {
		if strings.EqualFold(strings.TrimSpace(row.Name), key) ||
			strings.EqualFold(corelib.MaclawLLMLegacyProviderID(row.Name), key) {
			return row, true
		}
	}
	return corelib.MaclawLLMProvider{}, false
}

// bubaoPairingAssistantProfile turns pairing.assistant into the profile shape
// ResolveBubaoAssistantModel understands. A provider stored by name resolves
// to the catalog row's ID; an unknown provider is kept so the resolver falls
// back explicitly instead of silently ignoring the pairing.
func bubaoPairingAssistantProfile(pairing corelib.BubaoModelPairingConfig, providers []corelib.MaclawLLMProvider) *corelib.MaclawLLMProfile {
	entry := pairing.Assistant
	provider := strings.TrimSpace(entry.Provider)
	model := strings.TrimSpace(entry.Model)
	if provider == "" && model == "" {
		return nil
	}
	if provider != "" {
		if row, ok := bubaoFindProviderByIDOrName(providers, provider); ok {
			provider = maclawLLMProviderIDForRead(row)
		}
	}
	return &corelib.MaclawLLMProfile{ProviderID: provider, Model: model}
}

// ResolveBubaoPairingAssistantModel applies the assistant priority:
// pairing.assistant (when set) → the saved MaclawLLMProfiles.Bubao pin →
// MaClaw official auto. Fallback marking stays with ResolveBubaoAssistantModel.
func ResolveBubaoPairingAssistantModel(pairing corelib.BubaoModelPairingConfig, profile *corelib.MaclawLLMProfile, providers []corelib.MaclawLLMProvider, availability string) BubaoModelChoice {
	if chosen := bubaoPairingAssistantProfile(pairing, providers); chosen != nil {
		return ResolveBubaoAssistantModel(chosen, providers, availability)
	}
	return ResolveBubaoAssistantModel(profile, providers, availability)
}

// bubaoResolveDispatchTaskModel applies the task priority: an explicit
// per-task pick (next task only) → pairing.task → the app's current provider
// default. Pairing fallback is explicit: the pick keeps *_requested and marks
// FellBack so the board says the task fell back.
func (a *App) bubaoResolveDispatchTaskModel(provider, model string) bubaoTaskModelPick {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" && model == "" {
		pairing := bubaoTaskModelPairingForApp(a)
		if pairing.Task.Assigned() {
			pick := a.bubaoResolveTaskModel(pairing.Task.Provider, pairing.Task.Model)
			pick.FromPairing = true
			pick.PairingPreset = pairing.Preset
			return pick
		}
	}
	return a.bubaoResolveTaskModel(provider, model)
}

// bubaoModelPairingBandCandidates maps each preset to the official capability
// bands it prefers, best tier first. A band is only used when the catalog
// actually offers it; Model resolution never invents a model name.
var bubaoModelPairingBandCandidates = map[string][]string{
	bubaoModelPairingPresetQuick:    {"low", "official-low", "auto"},
	bubaoModelPairingPresetBalanced: {"mid", "official-mid", "auto"},
	bubaoModelPairingPresetMax:      {"high", "official-high", "auto"},
}

// bubaoModelPairingPresetSuggestions builds the concrete combos the three
// preset cards offer, from configured/available providers only. The official
// service contributes its capability bands when the catalog lists them; any
// other setup falls back to the current provider default without guessing a
// model from its name.
func bubaoModelPairingPresetSuggestions(providers []corelib.MaclawLLMProvider, current string) []corelib.BubaoModelPairingConfig {
	hub, hasHub := bubaoHubProvider(providers)
	hubKey := ""
	if hasHub {
		hubKey = maclawLLMProviderIDForRead(hub)
	}
	defaultTaskName, defaultTaskModel := bubaoDefaultTaskModelFrom(providers, current)
	assistant := corelib.BubaoModelPairingEntry{}
	if hasHub {
		for _, candidate := range []string{"auto", ""} {
			if name, model, err := mcpResolveProviderModel(providers, current, hubKey, candidate); err == nil {
				assistant = corelib.BubaoModelPairingEntry{Provider: name, Model: model}
				break
			}
		}
	}
	if !assistant.Assigned() && defaultTaskName != "" {
		assistant = corelib.BubaoModelPairingEntry{Provider: defaultTaskName, Model: defaultTaskModel}
	}
	out := make([]corelib.BubaoModelPairingConfig, 0, 3)
	for _, preset := range []string{bubaoModelPairingPresetQuick, bubaoModelPairingPresetBalanced, bubaoModelPairingPresetMax} {
		task := corelib.BubaoModelPairingEntry{}
		if hasHub {
			for _, candidate := range bubaoModelPairingBandCandidates[preset] {
				if name, model, err := mcpResolveProviderModel(providers, current, hubKey, candidate); err == nil {
					task = corelib.BubaoModelPairingEntry{Provider: name, Model: model}
					break
				}
			}
		}
		if !task.Assigned() && defaultTaskName != "" {
			task = corelib.BubaoModelPairingEntry{Provider: defaultTaskName, Model: defaultTaskModel}
		}
		if !task.Assigned() && assistant.Assigned() {
			task = assistant
		}
		if !assistant.Assigned() && task.Assigned() {
			assistant = task
		}
		out = append(out, corelib.BubaoModelPairingConfig{
			Preset:    preset,
			Assistant: assistant,
			Task:      task,
		})
	}
	return out
}

// bubaoModelPairingTaskView resolves one task half against the catalog and
// reports the fallback explicitly.
func bubaoModelPairingTaskView(providers []corelib.MaclawLLMProvider, current string, entry corelib.BubaoModelPairingEntry) map[string]any {
	pick := bubaoResolveTaskModelFrom(providers, current, entry.Provider, entry.Model)
	view := map[string]any{
		"provider":           pick.Provider,
		"model":              pick.Model,
		"provider_requested": pick.RequestedProvider,
		"model_requested":    pick.RequestedModel,
		"fell_back":          pick.FellBack,
		"available":          !pick.FellBack,
	}
	if pick.Reason != "" {
		view["model_fell_back_reason"] = pick.Reason
	}
	return view
}

// bubaoModelPairingView is the settings/workbench read model for the saved
// pairing: resolved assistant, resolved task, availability, and the three
// concrete preset suggestions.
func bubaoModelPairingView(pairing corelib.BubaoModelPairingConfig, profile *corelib.MaclawLLMProfile, providers []corelib.MaclawLLMProvider, current, availability string) map[string]any {
	pairing = normalizeBubaoModelPairing(pairing)
	saved := pairing.Assigned()

	assistantAvailability := availability
	if assistantAvailability == "" && pairing.Assistant.Assigned() {
		if row, ok := bubaoFindProviderByIDOrName(providers, pairing.Assistant.Provider); ok && !bubaoProviderIsHub(row) {
			if !mcpProviderVisible(row, current, mcpProviderModels(row)) {
				assistantAvailability = "unavailable"
			}
		}
	}
	choice := ResolveBubaoPairingAssistantModel(pairing, profile, providers, assistantAvailability)

	taskView := bubaoModelPairingTaskView(providers, current, pairing.Task)
	if !saved || !pairing.Task.Assigned() {
		if name, model := bubaoDefaultTaskModelFrom(providers, current); name != "" {
			taskView["provider"] = name
			taskView["model"] = model
		}
	}

	presets := make([]map[string]any, 0, 3)
	for _, suggestion := range bubaoModelPairingPresetSuggestions(providers, current) {
		presetTask := bubaoModelPairingTaskView(providers, current, suggestion.Task)
		presetChoice := ResolveBubaoPairingAssistantModel(suggestion, nil, providers, "")
		presets = append(presets, map[string]any{
			"preset":             suggestion.Preset,
			"assistant":          suggestion.Assistant,
			"task":               suggestion.Task,
			"assistant_resolved": bubaoChoiceMap(presetChoice),
			"task_resolved":      presetTask,
			"available":          !presetChoice.FellBack && presetTask["fell_back"] != true,
		})
	}

	stored := map[string]any{
		"preset":    pairing.Preset,
		"assistant": pairing.Assistant,
		"task":      pairing.Task,
	}
	assistantAvailable := !choice.FellBack
	taskAvailable := taskView["fell_back"] != true
	return map[string]any{
		"saved":     saved,
		"available": assistantAvailable && taskAvailable,
		"pairing":   stored,
		"assistant": bubaoChoiceMap(choice),
		"task":      taskView,
		"presets":   presets,
	}
}

// ResolveBubaoModelPairing returns 布宝's saved model pairing, its resolved
// assistant/task pairs (with explicit fallback markers), and the concrete
// preset suggestions built from the configured provider catalog.
func (a *App) ResolveBubaoModelPairing() (map[string]any, error) {
	if a == nil {
		return bubaoModelPairingView(corelib.BubaoModelPairingConfig{}, nil, nil, "", ""), nil
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}
	providers, current := bubaoProviderCatalogFunc(a)
	if len(providers) == 0 {
		providers = cfg.MaclawLLMProviders
	}
	if strings.TrimSpace(current) == "" {
		current = cfg.MaclawLLMCurrentProvider
	}
	var profile *corelib.MaclawLLMProfile
	if cfg.MaclawLLMProfiles != nil {
		profile = cfg.MaclawLLMProfiles.Bubao
	}
	return bubaoModelPairingView(cfg.BubaoModelPairing, profile, providers, current, ""), nil
}
