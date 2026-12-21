package agentservice

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestFailoverLLMProviderRotatesOn429AndCoolsDown(t *testing.T) {
	providerFailoverCooldowns.Range(func(k, _ any) bool { providerFailoverCooldowns.Delete(k); return true })
	app := corelib.AppConfig{MaclawLLMCurrentProvider: "A", MaclawLLMProviders: []corelib.MaclawLLMProvider{
		{Name: "A", URL: "https://a.example/v1", Key: "ka", Model: "m"},
		{Name: "NoKey", URL: "https://n.example/v1", Model: "m"},
		{Name: "B", URL: "https://b.example/v1", Key: "kb", Model: "m"},
	}}
	cur, err := ResolveLLMConfig(app)
	if err != nil {
		t.Fatal(err)
	}
	cb := &coreAgentCallbacks{appCfg: app, llmCfg: cur}
	e429 := &llm.HTTPStatusError{StatusCode: 429, Body: []byte(`{"retry_after_seconds":120}`)}
	next, ok := cb.FailoverLLMProvider(context.Background(), cur, e429)
	if !ok || next.ProviderName != "B" || cb.llmCfg.ProviderName != "B" {
		t.Fatalf("want B, got %v %+v", ok, next.ProviderName)
	}
	until, _ := providerFailoverCooldowns.Load(providerCooldownKey("https://a.example/v1", "m"))
	if d := time.Until(until.(time.Time)); d < 110*time.Second {
		t.Fatalf("Retry-After not respected: %v", d)
	}
	// B is now also 429: A is still cooling down, so nothing is left.
	if _, ok := cb.FailoverLLMProvider(context.Background(), next, &llm.HTTPStatusError{StatusCode: 429}); ok {
		t.Fatal("expected no provider while A cools down")
	}
}

func TestFailoverLLMProviderRotatesOnTransportFailure(t *testing.T) {
	providerFailoverCooldowns.Range(func(k, _ any) bool { providerFailoverCooldowns.Delete(k); return true })
	app := corelib.AppConfig{MaclawLLMCurrentProvider: "A", MaclawLLMProviders: []corelib.MaclawLLMProvider{
		{Name: "A", URL: "https://a.example/v1", Key: "ka", Model: "m"},
		{Name: "B", URL: "https://b.example/v1", Key: "kb", Model: "m"},
	}}
	cur, err := ResolveLLMConfig(app)
	if err != nil {
		t.Fatal(err)
	}
	cb := &coreAgentCallbacks{appCfg: app, llmCfg: cur}
	next, ok := cb.FailoverLLMProvider(context.Background(), cur, errors.New("dial tcp: connection refused"))
	if !ok || next.ProviderName != "B" || cb.llmCfg.ProviderName != "B" {
		t.Fatalf("want B after a transport failure, got %v %+v", ok, next)
	}
}

func TestStoreProviderFailoverCooldownPrunesExpiredAndCapsSize(t *testing.T) {
	providerFailoverCooldowns.Range(func(k, _ any) bool { providerFailoverCooldowns.Delete(k); return true })
	t.Cleanup(func() {
		providerFailoverCooldowns.Range(func(k, _ any) bool { providerFailoverCooldowns.Delete(k); return true })
	})

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	providerFailoverCooldowns.Store("https://expired.example/v1|m", now.Add(-time.Second))

	for i := 0; i < providerFailoverCooldownMaxEntries+20; i++ {
		key := providerCooldownKey("https://p.example/"+time.Duration(i).String(), "m")
		storeProviderFailoverCooldown(key, now.Add(time.Minute), now)
	}

	if _, ok := providerFailoverCooldowns.Load("https://expired.example/v1|m"); ok {
		t.Fatal("expired cooldown entry was not pruned")
	}
	live := 0
	providerFailoverCooldowns.Range(func(_, _ any) bool {
		live++
		return true
	})
	if live > providerFailoverCooldownMaxEntries {
		t.Fatalf("providerFailoverCooldowns size = %d, want <= %d", live, providerFailoverCooldownMaxEntries)
	}
}
