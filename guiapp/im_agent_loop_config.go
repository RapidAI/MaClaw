package guiapp

import (
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

type agentLoopConfigStart struct {
	Config        corelib.MaclawLLMConfig
	TrialState    *trialReflectState
	MaxIterations int
	Elapsed       time.Duration
}

func (h *IMMessageHandler) prepareAgentLoopConfig(ctx *LoopContext) agentLoopConfigStart {
	startedAt := time.Now()
	cfg := h.resolveAgentLoopLLMConfig(ctx)
	if providerID := strings.TrimSpace(cfg.ProviderID); providerID != "" && h.app != nil {
		if err := h.app.ensureOAuthTokenForProvider(providerID); err != nil {
			log.Printf("[LLM] OAuth token refresh for %s failed: %v", providerID, err)
		} else if key, authType, found := h.app.oauthAccessTokenForConfig(cfg); found && strings.TrimSpace(key) != "" {
			cfg.Key = key
			if strings.TrimSpace(authType) != "" {
				cfg.AuthType = authType
			}
			cfg = h.app.reattachVendorAccountForConfig(cfg)
		}
	} else {
		if err := h.ensureOAuthToken(); err != nil {
			log.Printf("[LLM] OAuth token refresh failed: %v", err)
		}
		cfg = h.resolveAgentLoopLLMConfig(ctx)
	}
	if cfg.IsResponsesAPI() {
		keyPrefix := cfg.Key
		if len(keyPrefix) > 20 {
			keyPrefix = keyPrefix[:20] + "..."
		}
		log.Printf("[LLM] WARNING Responses API config: wire_api=%s key_prefix=%q key_len=%d url=%s", cfg.WireAPI, keyPrefix, len(cfg.Key), cfg.URL)
	}
	trialReflectEnabled := false
	if appCfg, err := h.loadConfig(); err == nil {
		trialReflectEnabled = normalizeUIModeKind(appCfg.UIMode).IsProExplicit() && appCfg.TrialReflectEnabled
	}
	maxIter := h.getMaclawAgentMaxIterations()
	h.loopMaxOverride = 0
	if ctx != nil && ctx.MaxIterations() <= 0 {
		ctx.SetMaxIterations(maxIter)
	}
	return agentLoopConfigStart{
		Config:        cfg,
		TrialState:    newTrialReflectState(trialReflectEnabled),
		MaxIterations: maxIter,
		Elapsed:       time.Since(startedAt),
	}
}
