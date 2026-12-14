package httpapi

import (
	"net/http"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// A WorkBuddy upstream is not a plain OpenAI chat endpoint: it takes a
// streaming request only and needs the conversation headers of its edition.
// The Hub therefore calls it through the transport that translates the call,
// so an owner whose model runs there is served instead of refused.
func TestUpstreamClientSpeaksTheUpstreamDialect(t *testing.T) {
	workbuddyCfg := corelib.MaclawLLMConfig{
		URL:   "https://www.workbuddy.ai/v2",
		Key:   "wb-token",
		Model: "deepseek-v4.1-flash",
	}
	plainCfg := corelib.MaclawLLMConfig{
		URL:   "https://api.example.com/v1",
		Key:   "plain-token",
		Model: "some-model",
	}

	if _, ok := llmProviderUpstreamHTTPClient(workbuddyCfg).Transport.(*workbuddy.Transport); !ok {
		t.Fatalf("a WorkBuddy upstream must be called through its own transport")
	}
	if _, ok := llmProviderUpstreamStreamHTTPClient(workbuddyCfg).Transport.(*workbuddy.Transport); !ok {
		t.Fatalf("a streaming WorkBuddy call must be called through its own transport")
	}
	if _, ok := llmProviderUpstreamHTTPClient(plainCfg).Transport.(*workbuddy.Transport); ok {
		t.Fatalf("an ordinary upstream must not be translated")
	}
	if _, ok := llmProviderUpstreamStreamHTTPClient(plainCfg).Transport.(*workbuddy.Transport); ok {
		t.Fatalf("an ordinary streaming upstream must not be translated")
	}
}

// The cached clients are shared, so one dialect must not be handed to an
// upstream of another dialect.
func TestUpstreamClientCacheKeepsDialectsApart(t *testing.T) {
	workbuddyCfg := corelib.MaclawLLMConfig{URL: "https://www.workbuddy.ai/v2", Key: "wb-token", Model: "m"}
	plainCfg := corelib.MaclawLLMConfig{URL: "https://api.example.com/v1", Key: "plain-token", Model: "m"}

	first := llmProviderUpstreamHTTPClient(workbuddyCfg)
	second := llmProviderUpstreamHTTPClient(plainCfg)
	if first == second {
		t.Fatalf("the two dialects must not share one client")
	}
	if _, ok := first.Transport.(*workbuddy.Transport); !ok {
		t.Fatalf("the WorkBuddy client lost its transport")
	}
	if _, ok := second.Transport.(*workbuddy.Transport); ok {
		t.Fatalf("the plain client gained a transport")
	}
	var _ *http.Client = first
}
