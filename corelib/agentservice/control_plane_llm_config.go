package agentservice

import (
	"context"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// ControlPlaneLLMConfig resolves the model for the classifiers that decide
// what a message means: the bot intake (new task, supplement, stop, pause,
// continue, reply, ask, schedule, status), the thread routing, and the spec
// rewrite.
//
// It follows the same source as the bot's own turn — the role assignment the
// owner pinned — and not the flat "current provider". The decision that
// turns 「取消京东任务」 into a stop is made by this model, so a user who
// chose a model for their bot must not have the control plane quietly run on
// another provider: a provider that cannot answer the decision (or an answer
// this client cannot read) turns every message into a new task, and the task
// the person asked to stop keeps running.
//
// The bot's ordinary turn runs on the foreground role (ResolveTurnLLMRole),
// so the classifiers run there too. A pin that cannot be resolved falls back
// to the current provider: a broken profile must not take the decision path
// down with it.
func (s *Service) ControlPlaneLLMConfig(p Principal) (corelib.MaclawLLMConfig, error) {
	if _, err := s.store.GetUser(p.TenantID, p.UserID); err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	cfg, err := s.getOrLoadUserConfig(p.TenantID, p.UserID)
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	turnCfg := s.withFreshOAuthTokens(p, cfg.AppConfig)
	resolved, roleErr := ResolveLLMRole(turnCfg, LLMRoleForeground)
	if roleErr == nil {
		return PinHubBotLLMServiceGroup(resolved), nil
	}
	fallback, fallbackErr := ResolveLLMConfig(effectiveLLMFlatConfig(turnCfg))
	if fallbackErr != nil {
		return corelib.MaclawLLMConfig{}, roleErr
	}
	return PinHubBotLLMServiceGroup(fallback), nil
}

// withFreshOAuthTokens gives a control-plane resolution whose OAuth grant is
// at or past the refresh margin a fresh token before the request. The decision
// classifier runs on every single message, so an expired grant here would turn
// every message into a local-fallback decision until the desktop re-pushes.
// Best-effort: a failed refresh logs and keeps the current token.
func (s *Service) withFreshOAuthTokens(p Principal, cfg corelib.AppConfig) corelib.AppConfig {
	updated, err := s.RefreshTurnOAuthTokens(context.Background(), p, cfg)
	if err != nil {
		log.Printf("[llm-oauth] control-plane oauth refresh for %s/%s did not persist: %v", p.TenantID, p.UserID, err)
	}
	return updated
}

// DecisionLLMConfig resolves the model that decides what a message MEANS.
//
// The decision is its own question — is this a new task, a supplement, the
// answer to the question the bot asked, a chat line, a status question? —
// and it is asked on every single message, before anything else happens.
//
// On 2026-12-12 that question went to the bot's foreground model, and on
// the bot that mattered it never came back: grok-4.7 needs 6-26s even at
// its cheapest setting while the decision budget is 8s plus a 5s late
// pass, so every message fell through to the local fallback. The fallback
// is honest and local, but the model was supposed to answer, and a
// decision the owner never gets to hear is a decision they cannot correct.
//
// So the decision may run on its own model. It is resolved in this order:
//
//  1. the owner's own decision pin (their bot settings, custom mode),
//  2. the Decision role Hub wrote for this bot (an administrator pin),
//  3. the owner's model_routes["intent"] (their own explicit route),
//  4. the owner's auxiliary_llm (their own explicit cheap model),
//  5. the foreground role — exactly what every bot did before.
//
// A user who configured none of those keeps the model they pinned for
// their bot, and a bot whose Decision pin cannot be resolved keeps the
// foreground role too: a broken pin must never take the decision path
// down.
func (s *Service) DecisionLLMConfig(p Principal) (corelib.MaclawLLMConfig, error) {
	if _, err := s.store.GetUser(p.TenantID, p.UserID); err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	cfg, err := s.getOrLoadUserConfig(p.TenantID, p.UserID)
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	turnCfg := s.withFreshOAuthTokens(p, cfg.AppConfig)
	// The owner's own pin (the model they chose for the decision in their
	// bot settings) wins when they run in custom mode; in default mode the
	// owner follows the service.
	if strings.EqualFold(strings.TrimSpace(turnCfg.MaclawGoLLMMode), corelib.MaclawGoLLMModeCustom) {
		if pinned, ok, err := resolveProfileRolePin(turnCfg, LLMRoleDecision); ok && err == nil {
			return PinHubBotLLMServiceGroup(pinned), nil
		}
	}
	// The service (Hub bot management) pinned a model for the decision.
	if decision, ok := decisionLLMFromRolePin(turnCfg); ok {
		return decision, nil
	}
	if decision, ok := decisionLLMFromRoutes(turnCfg); ok {
		return decision, nil
	}
	if decision, ok := decisionLLMFromAuxiliary(turnCfg); ok {
		return decision, nil
	}
	return s.ControlPlaneLLMConfig(p)
}

// DecisionLLMConfigChain resolves the models that may decide what a message
// MEANS, in the order they are tried.
//
// The decision is asked on every message, so the model that answers it has to
// answer inside the budget: grok-4.7 needs 6-26s on this prompt while the
// budget is 8s plus a 5s late pass, and every message then fell through to
// the local fallback (hub3, 2026-12-12) — a person who asked for a 3D
// Flutter game watched the request disappear.
//
// The first entry is the model that decides today, in DecisionLLMConfig's
// own order. The ones behind it answer only when the one before could not:
// the owner's own intent route, then their auxiliary model, then the
// foreground role. A slow model must not end the decision, and a decision
// nobody could make must not end the message.
func (s *Service) DecisionLLMConfigChain(p Principal) ([]corelib.MaclawLLMConfig, error) {
	if _, err := s.store.GetUser(p.TenantID, p.UserID); err != nil {
		return nil, err
	}
	cfg, err := s.getOrLoadUserConfig(p.TenantID, p.UserID)
	if err != nil {
		return nil, err
	}
	turnCfg := s.withFreshOAuthTokens(p, cfg.AppConfig)
	chain := make([]corelib.MaclawLLMConfig, 0, 5)
	add := func(candidate corelib.MaclawLLMConfig, ok bool) {
		if !ok || strings.TrimSpace(candidate.URL) == "" {
			return
		}
		for _, existing := range chain {
			if existing.URL == candidate.URL && existing.Model == candidate.Model && existing.Protocol == candidate.Protocol {
				return
			}
		}
		chain = append(chain, candidate)
	}
	if strings.EqualFold(strings.TrimSpace(turnCfg.MaclawGoLLMMode), corelib.MaclawGoLLMModeCustom) {
		if pinned, ok, err := resolveProfileRolePin(turnCfg, LLMRoleDecision); ok && err == nil {
			add(PinHubBotLLMServiceGroup(pinned), true)
		}
	}
	if decision, ok := decisionLLMFromRolePin(turnCfg); ok {
		add(decision, true)
	}
	if decision, ok := decisionLLMFromRoutes(turnCfg); ok {
		add(decision, true)
	}
	if decision, ok := decisionLLMFromAuxiliary(turnCfg); ok {
		add(decision, true)
	}
	if resolved, roleErr := ResolveLLMRole(turnCfg, LLMRoleForeground); roleErr == nil {
		add(PinHubBotLLMServiceGroup(resolved), true)
	} else if fallback, fallbackErr := ResolveLLMConfig(effectiveLLMFlatConfig(turnCfg)); fallbackErr == nil {
		add(PinHubBotLLMServiceGroup(fallback), true)
	}
	if len(chain) == 0 {
		// Nothing in the chain resolved. The foreground role is the last word,
		// and it carries the error when even that cannot be resolved.
		foreground, foregroundErr := s.ControlPlaneLLMConfig(p)
		if foregroundErr != nil {
			return nil, foregroundErr
		}
		add(foreground, true)
	}
	return chain, nil
}

// decisionLLMFromRolePin resolves the Hub Decision role.
//
// A pin that names a provider that is gone, or a provider with no URL, is
// not used: the decision falls through to the owner's own route, and then
// to the foreground role.
func decisionLLMFromRolePin(cfg corelib.AppConfig) (corelib.MaclawLLMConfig, bool) {
	assignment := cfg.MaclawHubBotRoles.Decision
	if !strings.EqualFold(strings.TrimSpace(assignment.Mode), corelib.MaclawHubBotRolePin) {
		return corelib.MaclawLLMConfig{}, false
	}
	name := strings.TrimSpace(assignment.Provider)
	if name == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	provider, ok := findMaclawProviderByName(cfg.MaclawLLMProviders, name)
	if !ok && (strings.EqualFold(name, OfficialHubLLMProviderName) ||
		strings.EqualFold(name, "maclaw_official_group") || strings.EqualFold(name, "system-free")) {
		provider, ok = findOfficialHubProvider(cfg.MaclawLLMProviders)
	}
	if !ok {
		// A pin that names a provider this account does not have is not
		// used. The decision then follows the owner's own route or the
		// foreground role, exactly as it did before the pin existed.
		return corelib.MaclawLLMConfig{}, false
	}
	resolved, err := ResolveLLMConfig(configWithCurrentProvider(cfg, provider.Name))
	if err != nil || strings.TrimSpace(resolved.URL) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	if strings.TrimSpace(assignment.Model) != "" && !hubPinIgnoresModel(cfg, resolved) {
		resolved = applyHubPinModel(cfg, assignment, resolved)
	}
	return PinHubBotLLMServiceGroup(resolved), true
}

// decisionLLMFromRoutes reads the owner's own route for the decision.
//
// A route that names only a model inherits the primary endpoint, the same
// way the rest of the routing does; a route with its own URL and key is
// self-contained. A masked key (the value the config store shows for a
// secret it holds elsewhere) is not a usable credential.
func decisionLLMFromRoutes(cfg corelib.AppConfig) (corelib.MaclawLLMConfig, bool) {
	for _, key := range []string{"intent", "decision"} {
		route, ok := cfg.ModelRoutes[key]
		if !ok {
			continue
		}
		model := strings.TrimSpace(route.Model)
		url := strings.TrimSpace(route.URL)
		secret := strings.TrimSpace(route.Key)
		if model == "" && url == "" {
			continue
		}
		if url == "" || secret == "" {
			base, err := ResolveLLMConfig(cfg)
			if err != nil {
				continue
			}
			if url == "" {
				url = strings.TrimSpace(base.URL)
			}
			if secret == "" {
				secret = strings.TrimSpace(base.Key)
			}
			if model == "" {
				model = strings.TrimSpace(base.Model)
			}
		}
		if maskedSecretPlaceholder(secret) {
			continue
		}
		built := corelib.MaclawLLMConfig{
			URL:           url,
			Key:           secret,
			Model:         model,
			Protocol:      strings.TrimSpace(route.Protocol),
			ProviderName:  strings.TrimSpace(route.Provider),
			ContextLength: route.ContextLength,
		}
		return corelib.ApplyGlobalThinkingLevel(built, cfg.MaclawLLMThinkingMode), true
	}
	return corelib.MaclawLLMConfig{}, false
}

// decisionLLMFromAuxiliary reads the owner's auxiliary model.
//
// The auxiliary model is the one the owner pointed at for cheap work; the
// decision is cheap work. It needs all three of URL, key and model: a
// partial entry cannot answer.
func decisionLLMFromAuxiliary(cfg corelib.AppConfig) (corelib.MaclawLLMConfig, bool) {
	aux := cfg.AuxiliaryLLM
	url := strings.TrimSpace(aux.URL)
	secret := strings.TrimSpace(aux.Key)
	model := strings.TrimSpace(aux.Model)
	if url == "" || secret == "" || model == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	if maskedSecretPlaceholder(secret) {
		return corelib.MaclawLLMConfig{}, false
	}
	built := corelib.MaclawLLMConfig{
		URL:           url,
		Key:           secret,
		Model:         model,
		Protocol:      strings.TrimSpace(aux.Protocol),
		ContextLength: aux.ContextLength,
	}
	return corelib.ApplyGlobalThinkingLevel(built, cfg.MaclawLLMThinkingMode), true
}
