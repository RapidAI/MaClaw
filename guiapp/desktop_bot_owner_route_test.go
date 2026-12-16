package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

// A desktop-bot reading/ack is a product feature, not the Agent turn, so its
// classify request opts into Hub's owner-model route.
func TestDesktopBotUnderstandClassifyRequestOptsIntoOwnerModelRoute(t *testing.T) {
	req := desktopBotUnderstandClassifyRequest(desktopBotUnderstandRequest{})
	if !req.OwnerModelRoute {
		t.Fatal("desktop bot classify request did not opt into the owner model route")
	}
	fallbackReq := desktopBotUnderstandClassifyRequest(desktopBotUnderstandRequest{fallback: true})
	if !fallbackReq.OwnerModelRoute {
		t.Fatal("desktop bot fallback classify request did not opt into the owner model route")
	}
	hubReq := desktopBotUnderstandClassifyRequest(desktopBotUnderstandRequest{hub: true})
	if hubReq.OwnerModelRoute {
		t.Fatal("desktop bot Hub-shared-model last resort must not opt into the owner model route")
	}

	cfg := corelib.MaclawLLMConfig{
		URL:   "https://hub.example/api/llm/v1",
		Model: "auto",
	}.WithHubWorkloadHints("intent", "", "").WithOwnerModelRoute()
	if got := llm.WorkloadHintHeaderValues(cfg)[llmpool.OwnerModelRouteHeader]; got != "1" {
		t.Fatalf("owner model route header value = %q, want 1", got)
	}
}
