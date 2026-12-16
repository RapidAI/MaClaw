package llm

import (
	"context"
	"net/http"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

func TestApplyWorkloadHintHeaders_HubManagedSendsHints(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://hub.example.com/api/llm/v1/chat/completions", nil)
	cfg := corelib.MaclawLLMConfig{
		URL:   "https://hub.example.com/api/llm/v1",
		Model: "auto",
	}.WithHubWorkloadHints("fast", "coding", "implementation")

	ApplyWorkloadHintHeaders(req, cfg)

	if got := req.Header.Get(llmpool.TaskTypeHeader); got != "fast" {
		t.Fatalf("task type = %q", got)
	}
	if got := req.Header.Get(llmpool.WorkflowTypeHeader); got != "coding" {
		t.Fatalf("workflow type = %q", got)
	}
	if got := req.Header.Get(llmpool.PhaseKindHeader); got != "implementation" {
		t.Fatalf("phase kind = %q", got)
	}
	if got := req.Header.Get(llmpool.WorkloadClassHeader); got != "" {
		t.Fatalf("desktop must not invent P0 class, got %q", got)
	}
}

func TestApplyWorkloadHintHeaders_HubBotPinsServiceGroup(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://hub.example.com/api/llm/v1/chat/completions", nil)
	cfg := corelib.MaclawLLMConfig{
		URL:            "https://hub.example.com/api/llm/v1",
		Model:          "auto",
		ServiceGroupID: "system-free",
	}

	ApplyWorkloadHintHeaders(req, cfg)

	if got := req.Header.Get(llmpool.ServiceGroupIDHeader); got != "system-free" {
		t.Fatalf("service group = %q", got)
	}
}

func TestApplyWorkloadHintHeaders_ThirdPartyNeverSends(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", nil)
	cfg := corelib.MaclawLLMConfig{
		URL:              "https://api.openai.com/v1",
		Model:            "gpt-4o",
		TaskTypeHint:     "fast",
		WorkflowTypeHint: "coding",
		PhaseKindHint:    "implementation",
		ServiceGroupID:   "system-free",
		OwnerModelRoute:  true,
	}

	ApplyWorkloadHintHeaders(req, cfg)

	if got := req.Header.Get(llmpool.TaskTypeHeader); got != "" {
		t.Fatalf("third-party sent task hint %q", got)
	}
	if got := req.Header.Get(llmpool.ServiceGroupIDHeader); got != "" {
		t.Fatalf("third-party sent service group %q", got)
	}
	if got := req.Header.Get(llmpool.WorkflowTypeHeader); got != "" {
		t.Fatalf("third-party sent workflow hint %q", got)
	}
	if got := req.Header.Get(llmpool.OwnerModelRouteHeader); got != "" {
		t.Fatalf("third-party sent owner model route %q", got)
	}
}

func TestApplyWorkloadHintHeaders_OwnerModelRouteIsOptIn(t *testing.T) {
	base := corelib.MaclawLLMConfig{
		URL:   "https://hub.example.com/api/llm/v1",
		Model: "auto",
	}.WithHubWorkloadHints("fast", "", "")

	plain, _ := http.NewRequest(http.MethodPost, "https://hub.example.com/api/llm/v1/chat/completions", nil)
	ApplyWorkloadHintHeaders(plain, base)
	if got := plain.Header.Get(llmpool.OwnerModelRouteHeader); got != "" {
		t.Fatalf("plain request sent owner model route %q", got)
	}

	optedIn, _ := http.NewRequest(http.MethodPost, "https://hub.example.com/api/llm/v1/chat/completions", nil)
	ApplyWorkloadHintHeaders(optedIn, base.WithOwnerModelRoute())
	if got := optedIn.Header.Get(llmpool.OwnerModelRouteHeader); got != "1" {
		t.Fatalf("opt-in header = %q, want 1", got)
	}
	if got := optedIn.Header.Get(llmpool.TaskTypeHeader); got != "fast" {
		t.Fatalf("task hint = %q", got)
	}
}

func TestApplyWorkloadHintHeaders_OwnerModelRouteOnConcreteHubModel(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://hub.example.com/api/llm/v1/chat/completions", nil)
	cfg := corelib.MaclawLLMConfig{
		URL:             "https://hub.example.com/api/llm/v1",
		Model:           "claude-sonnet-4.5",
		OwnerModelRoute: true,
	}

	ApplyWorkloadHintHeaders(req, cfg)

	if got := req.Header.Get(llmpool.OwnerModelRouteHeader); got != "1" {
		t.Fatalf("owner model route = %q, want 1", got)
	}
	if got := req.Header.Get(llmpool.TaskTypeHeader); got != "" {
		t.Fatalf("concrete model sent task hint %q", got)
	}
}

func TestNewOpenAIChatRequest_AttachesHubHints(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{
		URL:   "https://hub.example.com/api/llm/v1",
		Model: "auto",
		Key:   "k",
	}.WithHubWorkloadHints("reasoning", "business_plan", "document_planning")

	req, _, _, err := NewOpenAIChatRequest(context.Background(), cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "hi"}},
		OpenAIChatRequestOptions{Stream: false})
	if err != nil {
		t.Fatalf("NewOpenAIChatRequest: %v", err)
	}
	if got := req.Header.Get(llmpool.WorkflowTypeHeader); got != "business_plan" {
		t.Fatalf("workflow type = %q", got)
	}
	if got := req.Header.Get(llmpool.PhaseKindHeader); got != "document_planning" {
		t.Fatalf("phase kind = %q", got)
	}
	if got := req.Header.Get(llmpool.TaskTypeHeader); got != "reasoning" {
		t.Fatalf("task type = %q", got)
	}
}
