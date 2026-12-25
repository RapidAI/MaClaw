package llm

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
)

// ACPRequestHandler executes a chat request against a local ACP/CLI provider.
// guiapp registers its concrete implementation at init time so every caller in
// corelib (including the shared agent loop) routes protocol="acp" / acp://
// requests without attempting an HTTP POST.
type ACPRequestHandler func(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, tools []map[string]interface{}, onToken, onReasoning TokenCallback) (*Response, error)

var (
	acpHandlerMu sync.RWMutex
	acpHandler   ACPRequestHandler
)

// RegisterACPRequestHandler installs the process-wide handler for ACP/CLI LLM requests.
func RegisterACPRequestHandler(fn ACPRequestHandler) {
	acpHandlerMu.Lock()
	acpHandler = fn
	acpHandlerMu.Unlock()
}

// IsACPConfig reports whether cfg targets a local ACP/CLI provider.
func IsACPConfig(cfg corelib.MaclawLLMConfig) bool {
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "acp") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.URL)), "acp://")
}

func doRegisteredACPRequest(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, tools []map[string]interface{}, onToken, onReasoning TokenCallback) (*Response, error) {
	acpHandlerMu.RLock()
	fn := acpHandler
	acpHandlerMu.RUnlock()
	if fn == nil {
		return nil, fmt.Errorf("ACP/CLI provider handler is not registered for %s", cfg.URL)
	}
	return fn(ctx, cfg, messages, tools, onToken, onReasoning)
}
