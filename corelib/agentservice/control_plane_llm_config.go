package agentservice

import (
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
	resolved, roleErr := ResolveLLMRole(cfg.AppConfig, LLMRoleForeground)
	if roleErr == nil {
		return PinHubBotLLMServiceGroup(resolved), nil
	}
	fallback, fallbackErr := ResolveLLMConfig(effectiveLLMFlatConfig(cfg.AppConfig))
	if fallbackErr != nil {
		return corelib.MaclawLLMConfig{}, roleErr
	}
	return PinHubBotLLMServiceGroup(fallback), nil
}
