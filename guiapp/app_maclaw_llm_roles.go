package guiapp

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

const (
	maclawLLMRoleForeground  = "foreground"
	maclawLLMRoleBackground  = "background"
	maclawLLMRoleComputerUse = "computer_use"
	// maclawLLMRoleDecision is the model that decides what a message
	// means: a new task, a supplement, an answer, or a chat line.
	maclawLLMRoleDecision = "decision"
)

// MaclawLLMRoleSummary is the effective loop role shown in model settings.
// It carries no URL or credential.
type MaclawLLMRoleSummary struct {
	Role           string `json:"role"`
	Model          string `json:"model,omitempty"`
	InheritHub     bool   `json:"inherit_hub"`
	ProviderID     string `json:"provider_id,omitempty"`
	ProviderName   string `json:"provider_name,omitempty"`
	SupportsVision bool   `json:"supports_vision"`
	Configured     bool   `json:"configured"`
}

// ResolveMaclawLLMRole resolves one loop role.
// A local pin (inherit_hub false plus a model) wins when no Hub bot-model
// cache is present. A pin that also names a provider runs on that provider; a
// legacy model-only pin stays on the Hub provider when one exists. Otherwise
// the assistant the person selected owns every loop role, MaClaw 官方 left on
// auto included. Auto, and a band that is the same band as the Hub snapshot,
// dial that snapshot on the official provider. An explicit band that differs
// from the snapshot dials the chosen model. A cached bot role applies only
// when that assistant selection does not resolve, and then it replaces local
// role pins. The status card uses the same decision.
func (a *App) ResolveMaclawLLMRole(role string) (corelib.MaclawLLMConfig, error) {
	role = strings.ToLower(strings.TrimSpace(role))
	switch role {
	case maclawLLMRoleForeground, maclawLLMRoleBackground, maclawLLMRoleComputerUse,
		maclawLLMRoleDecision:
	default:
		return corelib.MaclawLLMConfig{}, fmt.Errorf("unknown LLM role %q", role)
	}
	if a == nil {
		return corelib.MaclawLLMConfig{}, fmt.Errorf("app is nil")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	state := a.maclawLLMProvidersFromConfig(&cfg)
	return a.resolveLoopRole(role, cfg, state.Providers, state.Current)
}

// resolveLoopRole is the decision the chat loop and the status card share.
// A resolved assistant selection owns the provider, including MaClaw 官方
// left on auto. A cached bot model replaces local role pins only when that
// selection does not resolve.
func (a *App) resolveLoopRole(role string, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (corelib.MaclawLLMConfig, error) {
	// Owner and bot view stay on this snapshot. configuredRemoteUserID and a
	// cold desktopBotLLMChoice each load config again, so a newer disk write
	// could pair this assistant with a different bot model.
	owner := strings.TrimSpace(cfg.RemoteUserID)
	if choice, ok := a.desktopBotLLMChoiceFromConfig(owner, cfg); ok {
		if assistant, owned := a.assistantOwnedRole(role, cfg, providers, current); owned {
			return assistant, nil
		}
		return a.resolveMaclawLLMRoleFromChoice(role, choice, cfg, providers, current)
	}
	return a.resolveMaclawLLMRoleFromConfig(role, cfg, providers, current)
}

// assistantOwnedRole is the assistant switch applied before a bot-model cache.
// A resolved selection owns the provider: MaClaw 官方 left on auto is that
// selection, not an empty one. Auto and a same-band official model still dial
// the Hub snapshot, on this provider. Desktop computer use runs text-primary
// (OmniParser + OCR) when that model cannot see, so a missing vision probe is
// not a reason to leave the provider.
func (a *App) assistantOwnedRole(role string, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (corelib.MaclawLLMConfig, bool) {
	profiles, err := effectiveMaclawLLMProfiles(cfg, providers, current)
	if err != nil || profiles == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	snapshot := normalizeDesktopRoleModel(hubRoleModel(cfg.HubRoleModels, role))
	provider, model, selErr := effectiveMaclawLLMProfileSelection(maclawLLMProfileAssistant, cfg, providers, current, profiles)
	if selErr != nil {
		return corelib.MaclawLLMConfig{}, false
	}
	// The assistant row owns the provider. hubSnapshotDial only replaces the
	// model, and only on the official service: auto and a same-band short
	// name dial that role's Hub snapshot. A third-party auto keeps its own
	// model. A cached bot must not become the service because of auto.
	dial := model
	if snapped, ok := hubSnapshotDial(provider, model, snapshot); ok {
		dial = snapped
	}
	return a.materializeResolvedRole(role, provider, dial), true
}

// resolveMaclawLLMRoleFromConfig resolves one role from the config and provider
// rows the caller already loaded. The settings panel uses this so the
// effective model line cannot observe a later snapshot than the draft.
func (a *App) resolveMaclawLLMRoleFromConfig(role string, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (corelib.MaclawLLMConfig, error) {
	profiles, profilesErr := effectiveMaclawLLMProfiles(cfg, providers, current)
	assignment := corelib.MaclawLLMRoleAssignment{}
	if profiles != nil {
		assignment = maclawLLMRoleAssignment(*profiles, role)
	}
	if !assignment.InheritsHub() {
		model := normalizeDesktopRoleModel(assignment.Model)
		if model == "" {
			return corelib.MaclawLLMConfig{}, fmt.Errorf("LLM role %q has no model", role)
		}
		resolved, pinErr := a.materializePinnedRole(role, assignment, providers, profiles)
		if pinErr != nil {
			return corelib.MaclawLLMConfig{}, pinErr
		}
		return resolved, nil
	}
	snapshot := normalizeDesktopRoleModel(hubRoleModel(cfg.HubRoleModels, role))
	if profiles != nil {
		provider, model, selErr := effectiveMaclawLLMProfileSelection(maclawLLMProfileAssistant, cfg, providers, current, profiles)
		if selErr == nil {
			// Official auto dials the snapshot on the assistant's own row,
			// the same row assistantOwnedRole uses when a bot cache exists.
			if dial, ok := hubSnapshotDial(provider, model, snapshot); ok {
				return a.materializeResolvedRole(role, provider, dial), nil
			}
			if assistantSelectionOwnsRole(provider, model, snapshot) {
				// Every role is whatever the current assistant is, computer use
				// included. Official auto borrows vision; a third-party auto model
				// keeps the probe stored on its provider. Desktop computer use
				// runs text-primary (OmniParser + OCR) when that model cannot see,
				// so the Hub snapshot must never replace the person's provider for
				// a desktop task.
				return ensureHubAutoRoleVision(a.materializeMaclawLLMSelection(role, provider, model), providerIsHubService(provider)), nil
			}
		}
	}
	if snapshot != "" {
		if provider, ok := findHubServiceProvider(providers); ok {
			return a.materializeResolvedRole(role, provider, snapshot), nil
		}
	}
	if profilesErr != nil {
		return corelib.MaclawLLMConfig{}, profilesErr
	}
	assistant, provider, err := a.materializeEffectiveMaclawLLMProfile(maclawLLMProfileAssistant, cfg, providers, current, profiles)
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	assistant.Profile = role
	// Lost entitlement clears the Hub snapshot, so every role falls back here.
	// Only the official provider borrows vision for auto.
	return ensureHubAutoRoleVision(assistant, providerIsHubService(provider)), nil
}

// resolveMaclawLLMRoleFromChoice follows the Hub-stored bot model. Local
// role pins are ignored once that view has been read. The caller reaches
// here only when the assistant does not own the role, and passes the config
// it already loaded so a panel draft is not replaced by a later disk read.
func (a *App) resolveMaclawLLMRoleFromChoice(role string, choice DesktopBotLLM, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (corelib.MaclawLLMConfig, error) {
	mode := strings.TrimSpace(choice.Choice)
	if mode == "" {
		mode = strings.TrimSpace(choice.Mode)
	}
	if mode == "custom" {
		if spec, explicit := explicitDesktopBotRole(choice, role); explicit {
			return a.materializeDesktopHubRole(role, spec, providers)
		}
	}
	if spec, ok := effectiveDesktopBotRole(choice, role); ok {
		if resolved, matErr := a.materializeDesktopHubRole(role, spec, providers); matErr == nil {
			return resolved, nil
		}
	}
	cleared := cfg
	if cleared.MaclawLLMProfiles != nil {
		profiles := *cleared.MaclawLLMProfiles
		profiles.Foreground = corelib.MaclawLLMRoleAssignment{}
		profiles.Background = corelib.MaclawLLMRoleAssignment{}
		profiles.ComputerUse = corelib.MaclawLLMRoleAssignment{}
		cleared.MaclawLLMProfiles = &profiles
	}
	return a.resolveMaclawLLMRoleFromConfig(role, cleared, providers, current)
}

func explicitDesktopBotRole(choice DesktopBotLLM, role string) (DesktopBotLLMRole, bool) {
	if choice.Roles == nil {
		return DesktopBotLLMRole{}, false
	}
	spec := choice.Roles.Foreground
	switch role {
	case maclawLLMRoleBackground:
		spec = choice.Roles.Background
	case maclawLLMRoleComputerUse:
		spec = choice.Roles.ComputerUse
	case maclawLLMRoleGrounder:
		spec = choice.Roles.Grounder
	case maclawLLMRoleDecision:
		// The decision row is the owner's own choice for the classifier.
		// Reading the foreground row here showed the conversation model
		// instead of the one they pinned (review 2026-12-13).
		spec = choice.Roles.Decision
	}
	if spec.Inherit || spec.Unused {
		return spec, false
	}
	if spec.Official && strings.TrimSpace(spec.Model) != "" {
		return spec, true
	}
	if strings.TrimSpace(spec.Name) != "" && strings.TrimSpace(spec.Model) != "" {
		return spec, true
	}
	return spec, false
}

func effectiveDesktopBotRole(choice DesktopBotLLM, role string) (DesktopBotLLMRole, bool) {
	if choice.Effective == nil {
		return DesktopBotLLMRole{}, false
	}
	spec := choice.Effective.Foreground
	switch role {
	case maclawLLMRoleBackground:
		spec = choice.Effective.Background
	case maclawLLMRoleComputerUse:
		spec = choice.Effective.ComputerUse
	case maclawLLMRoleGrounder:
		spec = choice.Effective.Grounder
	case maclawLLMRoleDecision:
		spec = choice.Effective.Decision
	}
	if spec.Unused || spec.Inherit {
		return spec, false
	}
	if spec.Official && strings.TrimSpace(spec.Model) != "" {
		return spec, true
	}
	if strings.TrimSpace(spec.Name) != "" && strings.TrimSpace(spec.Model) != "" {
		return spec, true
	}
	return spec, false
}

func (a *App) materializeDesktopHubRole(role string, spec DesktopBotLLMRole, providers []corelib.MaclawLLMProvider) (corelib.MaclawLLMConfig, error) {
	model := normalizeDesktopRoleModel(spec.Model)
	if spec.Official || strings.TrimSpace(spec.Name) == "" {
		provider, ok := findHubServiceProvider(providers)
		if !ok {
			return corelib.MaclawLLMConfig{}, fmt.Errorf("LLM role %q has no Hub provider", role)
		}
		return a.materializeResolvedRole(role, provider, model), nil
	}
	for _, provider := range providers {
		if !corelib.MaclawLLMProviderNameEqual(provider.Name, spec.Name) {
			continue
		}
		// A named provider without a local key cannot be called from here.
		// The caller falls back to the Hub gateway path.
		if strings.TrimSpace(provider.Key) == "" {
			return corelib.MaclawLLMConfig{}, fmt.Errorf("LLM role %q provider %s has no local key", role, spec.Name)
		}
		return a.materializeResolvedRole(role, provider, model), nil
	}
	return corelib.MaclawLLMConfig{}, fmt.Errorf("LLM role %q provider %s is not on this computer", role, spec.Name)
}

func maclawLLMRoleAssignment(profiles corelib.MaclawLLMProfiles, role string) corelib.MaclawLLMRoleAssignment {
	switch role {
	case maclawLLMRoleBackground:
		return profiles.Background
	case maclawLLMRoleComputerUse:
		return profiles.ComputerUse
	case maclawLLMRoleDecision:
		// The decision has its own assignment. Reading it as the
		// foreground one showed the conversation model on the decision
		// row, so a pin the owner made was invisible (review 2026-12-13).
		return profiles.Decision
	default:
		return profiles.Foreground
	}
}

func hubRoleModel(roles corelib.MaclawLLMHubRoleModels, role string) string {
	switch role {
	case maclawLLMRoleBackground:
		return roles.Background
	case maclawLLMRoleComputerUse:
		return roles.ComputerUse
	default:
		return roles.Foreground
	}
}

func normalizeDesktopRoleModel(model string) string {
	model = strings.TrimSpace(model)
	if strings.EqualFold(model, "default") || strings.EqualFold(model, hubServiceAutoModel) {
		return hubServiceAutoModel
	}
	return model
}

// providerIsHubService reports the MaClaw official catalog row. A third-party
// URL that merely contains /api/llm/v1 is not official: that path shape is
// also how IsHubManagedLLMEndpoint recognizes Hub routing.
func providerIsHubService(provider corelib.MaclawLLMProvider) bool {
	return provider.IsHubService || isHubServiceProviderName(provider.Name)
}

// ResolveHubLLMRole is the Hub's shared model for one role, ignoring the
// person's own settings. Callers use it only as the last attempt after the
// person's own model failed.
func (a *App) ResolveHubLLMRole(role string) (corelib.MaclawLLMConfig, error) {
	if a == nil {
		return corelib.MaclawLLMConfig{}, fmt.Errorf("app is nil")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	state := a.maclawLLMProvidersFromConfig(&cfg)
	provider, ok := findHubServiceProvider(state.Providers)
	if !ok {
		return corelib.MaclawLLMConfig{}, fmt.Errorf("no Hub service provider")
	}
	model := normalizeDesktopRoleModel(hubRoleModel(cfg.HubRoleModels, role))
	if model == "" {
		model = hubServiceAutoModel
	}
	return a.materializeResolvedRole(role, provider, model), nil
}

// assistantSelectionOwnsRole reports which model an inherited loop role dials.
// It does not decide the provider. A resolved assistant selection owns the
// provider. hubSnapshotDial is the only path that substitutes a Hub snapshot,
// and it does that on the official row the person selected.
//
// Any non-official provider dials its own model. On the official provider, an
// explicit model other than auto wins over the Hub band. Auto keeps the band.
// mid and official-mid are the same band: the assignment UI stores the short
// name, while Hub's snapshot stores the official-* id.
func assistantSelectionOwnsRole(provider corelib.MaclawLLMProvider, model, snapshot string) bool {
	if !providerIsHubService(provider) {
		return true
	}
	chosen := normalizeDesktopRoleModel(model)
	if chosen == "" || chosen == hubServiceAutoModel {
		return false
	}
	return !sameDesktopRoleModel(chosen, snapshot)
}

// hubSnapshotDial is the Hub band an official auto (or same-band short name)
// sends. The provider stays the assistant row. A third-party provider, an
// explicit band that differs from the snapshot, and an empty snapshot keep
// the selected model.
func hubSnapshotDial(provider corelib.MaclawLLMProvider, model, snapshot string) (string, bool) {
	if !providerIsHubService(provider) || snapshot == "" {
		return "", false
	}
	if assistantSelectionOwnsRole(provider, model, snapshot) {
		return "", false
	}
	// The assignment UI stores high; Hub's snapshot usually stores
	// official-high. A short snapshot still leaves as the canonical id.
	// A non-band snapshot (worker-model) stays as written.
	if band := canonicalOfficialBand(snapshot); band != "" {
		return band, true
	}
	return snapshot, true
}

func sameDesktopRoleModel(a, b string) bool {
	left := normalizeDesktopRoleModel(a)
	right := normalizeDesktopRoleModel(b)
	if strings.EqualFold(left, right) {
		return true
	}
	leftBand := canonicalOfficialBand(left)
	rightBand := canonicalOfficialBand(right)
	return leftBand != "" && leftBand == rightBand
}

func canonicalOfficialBand(model string) string {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "low", "official-low":
		return "official-low"
	case "mid", "official-mid":
		return "official-mid"
	case "high", "official-high":
		return "official-high"
	case "auto", "default":
		return hubServiceAutoModel
	default:
		return ""
	}
}

func findHubServiceProvider(providers []corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool) {
	for _, provider := range providers {
		if providerIsHubService(provider) {
			return provider, true
		}
	}
	return corelib.MaclawLLMProvider{}, false
}

// materializePinnedRole resolves a role that does not follow Hub. A pin that
// names a provider runs on it. A legacy model-only pin keeps the earlier
// behaviour: the Hub provider when one is configured, otherwise the
// assistant profile's provider.
func (a *App) materializePinnedRole(role string, assignment corelib.MaclawLLMRoleAssignment, providers []corelib.MaclawLLMProvider, profiles *corelib.MaclawLLMProfiles) (corelib.MaclawLLMConfig, error) {
	model := normalizeDesktopRoleModel(assignment.Model)
	if providerID := strings.TrimSpace(assignment.ProviderID); providerID != "" {
		provider, ok := resolveMaclawLLMProviderByID(providers, providerID)
		if !ok {
			return corelib.MaclawLLMConfig{}, fmt.Errorf("LLM role %q references an unavailable provider", role)
		}
		return a.materializeResolvedRole(role, provider, model), nil
	}
	if provider, ok := findHubServiceProvider(providers); ok {
		return a.materializeResolvedRole(role, provider, model), nil
	}
	providerID := ""
	if profiles != nil {
		providerID = profiles.Assistant.ProviderID
	}
	provider, ok := resolveMaclawLLMProviderByID(providers, providerID)
	if !ok {
		return corelib.MaclawLLMConfig{}, fmt.Errorf("LLM role %q has no provider", role)
	}
	return a.materializeResolvedRole(role, provider, model), nil
}

func (a *App) materializeResolvedRole(role string, provider corelib.MaclawLLMProvider, model string) corelib.MaclawLLMConfig {
	model = constrainOpenCodeModel(provider, corelib.MigrateZhipuCodingModel(provider.Name, normalizeDesktopRoleModel(model)))
	return ensureHubAutoRoleVision(a.materializeMaclawLLMSelection(role, provider, model), providerIsHubService(provider))
}

// ensureHubAutoRoleVision attaches images when the MaClaw official provider
// will choose the model. Picture-PDF pages and screenshots are sent only after
// SupportsVision is set; Hub's auto route then sees the image parts and can
// stay on a vision model. A third-party auto model keeps its probed flag,
// including one whose URL contains /api/llm/v1. A pinned text model does too.
func ensureHubAutoRoleVision(cfg corelib.MaclawLLMConfig, official bool) corelib.MaclawLLMConfig {
	if cfg.SupportsVision || !official {
		return cfg
	}
	model := strings.TrimSpace(cfg.Model)
	if !strings.EqualFold(model, "auto") && !strings.EqualFold(model, "default") {
		return cfg
	}
	cfg.SupportsVision = true
	return cfg
}

func normalizeMaclawLLMRoleAssignment(role *corelib.MaclawLLMRoleAssignment) {
	if role == nil {
		return
	}
	role.ProviderID = strings.TrimSpace(role.ProviderID)
	role.Model = normalizeDesktopRoleModel(role.Model)
	if role.Model == "" {
		return
	}
	if strings.EqualFold(role.Model, "auto") {
		role.Model = hubServiceAutoModel
	}
}

func validateMaclawLLMRoleAssignment(name string, role corelib.MaclawLLMRoleAssignment, providers []corelib.MaclawLLMProvider) error {
	if role.InheritsHub() {
		return nil
	}
	if strings.TrimSpace(role.Model) == "" {
		return fmt.Errorf("%s model is required when it does not follow Hub", name)
	}
	if providerID := strings.TrimSpace(role.ProviderID); providerID != "" {
		if _, ok := resolveMaclawLLMProviderByID(providers, providerID); !ok {
			return fmt.Errorf("%s references an unavailable provider", name)
		}
	}
	return nil
}

func (a *App) maclawLLMRoleSummary(role string, assignment corelib.MaclawLLMRoleAssignment, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) MaclawLLMRoleSummary {
	summary := MaclawLLMRoleSummary{Role: role, InheritHub: assignment.InheritsHub()}
	resolved, err := a.resolveLoopRole(role, cfg, providers, current)
	if err != nil || strings.TrimSpace(resolved.Model) == "" {
		return summary
	}
	summary.Model = resolved.Model
	summary.ProviderID = resolved.ProviderID
	summary.ProviderName = resolved.ProviderName
	summary.SupportsVision = resolved.SupportsVision
	summary.Configured = true
	return summary
}

// syncHubRoleModels stores the Hub role snapshot. A lost entitlement clears it
// so inherit falls back to the assistant profile. Local inherit_hub:false pins
// are left on the profile.
func syncHubRoleModels(cfg *corelib.AppConfig, status HubLLMServiceStatus, keep bool) bool {
	if cfg == nil {
		return false
	}
	next := corelib.MaclawLLMHubRoleModels{}
	if keep {
		next = corelib.MaclawLLMHubRoleModels{
			Foreground:  strings.TrimSpace(status.RoleModels.Foreground),
			Background:  strings.TrimSpace(status.RoleModels.Background),
			ComputerUse: strings.TrimSpace(status.RoleModels.ComputerUse),
		}
	}
	if cfg.HubRoleModels == next {
		return false
	}
	cfg.HubRoleModels = next
	return true
}
