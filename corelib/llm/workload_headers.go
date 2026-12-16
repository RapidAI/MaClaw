package llm

import (
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

// WorkloadHintHeaderValues returns the L1 hint headers that may leave this
// client. Direct third-party URLs yield an empty map even if leftover fields
// remain on the config snapshot. The owner-model-route opt-in rides along
// because it is a request-level routing hint for Hub, not a third-party
// credential; it needs its own URL check so a Hub official provider row with
// a concrete model still opts in.
func WorkloadHintHeaderValues(cfg corelib.MaclawLLMConfig) map[string]string {
	sendHints := cfg.ShouldSendWorkloadHints()
	sendOwnerRoute := cfg.OwnerModelRoute && corelib.IsHubLLMEndpointURL(cfg.URL)
	if !sendHints && !sendOwnerRoute {
		return nil
	}
	out := make(map[string]string, 6)
	setHint := func(key, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		out[key] = value
	}
	if sendHints {
		setHint(llmpool.WorkloadClassHeader, cfg.WorkloadClassHint)
		setHint(llmpool.WorkflowTypeHeader, cfg.WorkflowTypeHint)
		setHint(llmpool.PhaseKindHeader, cfg.PhaseKindHint)
		setHint(llmpool.TaskTypeHeader, cfg.TaskTypeHint)
		// Service group is optional. Empty leaves Hub on the viewer's entitlements,
		// which is how the GUI bills. A set value is a pin to that one group.
		setHint(llmpool.ServiceGroupIDHeader, cfg.ServiceGroupID)
	}
	if sendOwnerRoute {
		out[llmpool.OwnerModelRouteHeader] = "1"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ApplyWorkloadHintHeaderMap writes V1.1 desktop/workflow L1 hints onto headers.
func ApplyWorkloadHintHeaderMap(header http.Header, cfg corelib.MaclawLLMConfig) {
	if header == nil {
		return
	}
	for key, value := range WorkloadHintHeaderValues(cfg) {
		header.Set(key, value)
	}
}

// ApplyWorkloadHintHeaders attaches V1.1 desktop/workflow L1 hints when the
// request already targets a Hub or HubCenter endpoint.
func ApplyWorkloadHintHeaders(req *http.Request, cfg corelib.MaclawLLMConfig) {
	if req == nil {
		return
	}
	ApplyWorkloadHintHeaderMap(req.Header, cfg)
}
